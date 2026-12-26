package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"slices"
	"strings"
	"time"

	apiv1 "cloud.google.com/go/firestore/apiv1"
	pb "cloud.google.com/go/firestore/apiv1/firestorepb"
	"google.golang.org/api/option"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/wrapperspb"
)

// Whole-database copy: every document at every depth, subcollections included.
//
// It pages through the kindless "all descendants" query (the one
// recursiveDelete uses), ordered by __name__, and writes the documents to Kor
// exactly as they were read, so every value keeps its type. Document names stay
// the same, which keeps reference values pointing where they did.

func wantsAll(args []string) bool {
	return slices.Contains(args, "-all") || slices.Contains(args, "--all")
}

type allFlags struct {
	copyFlags
	stateFile, resumeAfter string
}

func parseAllFlags(name string, args []string) allFlags {
	fs := flag.NewFlagSet(name, flag.ExitOnError)
	var f allFlags
	fs.Bool("all", true, "the whole database, subcollections included")
	fs.StringVar(&f.project, "project", "", "source GCP project id (required)")
	databaseFlag(fs, &f.copyFlags)
	fs.StringVar(&f.korAddr, "kor", "127.0.0.1:6565", "kord gRPC address")
	fs.StringVar(&f.creds, "creds", os.Getenv("GOOGLE_APPLICATION_CREDENTIALS"), "service account JSON for the source project")
	if name == "import" {
		fs.StringVar(&f.stateFile, "state", "", "path to a cursor state file (written per batch, read on start)")
		fs.StringVar(&f.resumeAfter, "resume-after", "", "resume after this document path, e.g. users/abc (overrides state file)")
	}
	_ = fs.Parse(args)
	if f.project == "" {
		fs.Usage()
		os.Exit(2)
	}
	return f
}

func (f allFlags) documentsRoot() string {
	return "projects/" + f.project + "/databases/" + f.database + "/documents"
}

func rawSource(ctx context.Context, f allFlags) *apiv1.Client {
	var opts []option.ClientOption
	if host := os.Getenv("FIRESTORE_EMULATOR_HOST"); host != "" {
		opts = append(opts, option.WithEndpoint(host), option.WithoutAuthentication(),
			option.WithGRPCDialOption(grpc.WithTransportCredentials(insecure.NewCredentials())))
	} else if f.creds != "" {
		opts = append(opts, option.WithCredentialsFile(f.creds))
	}
	c, err := apiv1.NewClient(ctx, opts...)
	if err != nil {
		log.Fatalf("source client: %v", err)
	}
	return c
}

func rawKor(ctx context.Context, f allFlags) *apiv1.Client {
	conn, err := grpc.NewClient(f.korAddr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		log.Fatalf("dial kor: %v", err)
	}
	c, err := apiv1.NewClient(ctx, option.WithGRPCConn(conn))
	if err != nil {
		log.Fatalf("kor client: %v", err)
	}
	return c
}

const allPageSize = 300

// sourcePage reads up to allPageSize documents named after the cursor. Short
// queries keep clear of Firestore's deadline on long streams; a failed page is
// read again.
func sourcePage(ctx context.Context, src *apiv1.Client, root, after string) ([]*pb.Document, error) {
	q := &pb.StructuredQuery{
		From: []*pb.StructuredQuery_CollectionSelector{{AllDescendants: true}},
		OrderBy: []*pb.StructuredQuery_Order{{
			Field:     &pb.StructuredQuery_FieldReference{FieldPath: "__name__"},
			Direction: pb.StructuredQuery_ASCENDING,
		}},
		Limit: wrapperspb.Int32(allPageSize),
	}
	if after != "" {
		q.StartAt = &pb.Cursor{Values: []*pb.Value{{ValueType: &pb.Value_ReferenceValue{ReferenceValue: after}}}}
	}
	var err error
	for attempt := 1; attempt <= 6; attempt++ {
		var docs []*pb.Document
		docs, err = runPage(ctx, src, &pb.RunQueryRequest{
			Parent:    root,
			QueryType: &pb.RunQueryRequest_StructuredQuery{StructuredQuery: q},
		})
		if err == nil {
			return docs, nil
		}
		log.Printf("read page failed (attempt %d): %v", attempt, err)
		time.Sleep(time.Duration(attempt) * time.Second)
	}
	return nil, err
}

func runPage(ctx context.Context, c *apiv1.Client, req *pb.RunQueryRequest) ([]*pb.Document, error) {
	stream, err := c.RunQuery(ctx, req)
	if err != nil {
		return nil, err
	}
	var docs []*pb.Document
	for {
		resp, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			return docs, nil
		}
		if err != nil {
			return nil, err
		}
		if d := resp.GetDocument(); d != nil {
			docs = append(docs, d)
		}
	}
}

func runImportAll(args []string) {
	f := parseAllFlags("import", args)
	ctx := context.Background()
	src, dst := rawSource(ctx, f), rawKor(ctx, f)
	defer src.Close()
	defer dst.Close()

	root := f.documentsRoot()
	after := ""
	if f.resumeAfter != "" {
		after = root + "/" + strings.Trim(f.resumeAfter, "/")
	} else if f.stateFile != "" {
		if b, err := os.ReadFile(f.stateFile); err == nil && len(b) > 0 {
			after = strings.TrimSpace(string(b))
			log.Printf("resuming after %q from state file", after)
		}
	}

	// A commit stays well under the message limits of old and new kords.
	const batchDocs, batchBytes = 200, 2 << 20
	var writes []*pb.Write
	size, copied, start := 0, 0, time.Now()
	collections := map[string]int{}
	flush := func() {
		if len(writes) == 0 {
			return
		}
		if _, err := dst.Commit(ctx, &pb.CommitRequest{
			Database: "projects/" + f.project + "/databases/" + f.database,
			Writes:   writes,
		}); err != nil {
			log.Fatalf("write to kor after %d documents: %v (re-run with -state to resume)", copied, err)
		}
		copied += len(writes)
		if f.stateFile != "" {
			_ = os.WriteFile(f.stateFile, []byte(writes[len(writes)-1].GetUpdate().GetName()), 0o644)
		}
		writes, size = nil, 0
	}
	for {
		docs, err := sourcePage(ctx, src, root, after)
		if err != nil {
			log.Fatalf("read source after %q: %v", after, err)
		}
		for _, d := range docs {
			n := proto.Size(d)
			if len(writes) >= batchDocs || (len(writes) > 0 && size+n > batchBytes) {
				flush()
			}
			writes = append(writes, &pb.Write{Operation: &pb.Write_Update{
				Update: &pb.Document{Name: d.GetName(), Fields: d.GetFields()},
			}})
			size += n
			collections[collectionPattern(d.GetName(), root)]++
			after = d.GetName()
		}
		flush()
		if len(docs) < allPageSize {
			break
		}
		if copied%3000 == 0 {
			log.Printf("copied %d documents (%.0f/s)", copied, float64(copied)/time.Since(start).Seconds())
		}
	}
	printCollections(collections)
	log.Printf("DONE: copied %d documents from %s/%s in %s", copied, f.project, f.database, time.Since(start).Round(time.Second))
}

func runVerifyAll(args []string) {
	f := parseAllFlags("verify", args)
	ctx := context.Background()
	src, dst := rawSource(ctx, f), rawKor(ctx, f)
	defer src.Close()
	defer dst.Close()

	root := f.documentsRoot()
	after := ""
	checked, missing, mismatch := 0, 0, 0
	for {
		docs, err := sourcePage(ctx, src, root, after)
		if err != nil {
			log.Fatalf("read source after %q: %v", after, err)
		}
		// Kor is asked for each document by name, so the comparison does not
		// depend on the two sides ordering names alike.
		for start := 0; start < len(docs); start += 20 {
			chunk := docs[start:min(start+20, len(docs))]
			got := korDocs(ctx, dst, f, chunk)
			for _, d := range chunk {
				checked++
				k, ok := got[d.GetName()]
				switch {
				case !ok:
					missing++
					log.Printf("missing: %s", strings.TrimPrefix(d.GetName(), root+"/"))
				case !proto.Equal(&pb.Document{Fields: d.GetFields()}, &pb.Document{Fields: k.GetFields()}):
					mismatch++
					log.Printf("different: %s", strings.TrimPrefix(d.GetName(), root+"/"))
				}
			}
		}
		if len(docs) < allPageSize {
			break
		}
		after = docs[len(docs)-1].GetName()
	}
	log.Printf("DONE: checked %d documents, missing=%d mismatch=%d", checked, missing, mismatch)
	if missing+mismatch > 0 {
		os.Exit(1)
	}
}

func korDocs(ctx context.Context, dst *apiv1.Client, f allFlags, docs []*pb.Document) map[string]*pb.Document {
	names := make([]string, len(docs))
	for i, d := range docs {
		names[i] = d.GetName()
	}
	stream, err := dst.BatchGetDocuments(ctx, &pb.BatchGetDocumentsRequest{
		Database:  "projects/" + f.project + "/databases/" + f.database,
		Documents: names,
	})
	if err != nil {
		log.Fatalf("read kor: %v", err)
	}
	out := map[string]*pb.Document{}
	for {
		resp, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			return out
		}
		if err != nil {
			log.Fatalf("read kor: %v", err)
		}
		if d := resp.GetFound(); d != nil {
			out[d.GetName()] = d
		}
	}
}

// collectionPattern turns a document name into its collection path with the
// document ids replaced, e.g. users/*/posts.
func collectionPattern(name, root string) string {
	segs := strings.Split(strings.TrimPrefix(name, root+"/"), "/")
	segs = segs[:len(segs)-1]
	for i := 1; i < len(segs); i += 2 {
		segs[i] = "*"
	}
	return strings.Join(segs, "/")
}

func printCollections(counts map[string]int) {
	keys := make([]string, 0, len(counts))
	for k := range counts {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		fmt.Printf("  %8d  %s\n", counts[k], k)
	}
}
