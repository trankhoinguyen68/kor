package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"math"
	"os"
	"slices"
	"strings"
	"time"

	apiv1 "cloud.google.com/go/firestore/apiv1"
	pb "cloud.google.com/go/firestore/apiv1/firestorepb"
	"google.golang.org/api/option"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/wrapperspb"

	"github.com/omelas-tech/kor/internal/rpc"
	"github.com/omelas-tech/kor/internal/value"
)

// Whole-database copy: every document at every depth, subcollections included.
//
// It pages through the kindless "all descendants" query (the one
// recursiveDelete uses), ordered by __name__, and writes the documents exactly
// as they were read, so every value keeps its type. Document names stay the
// same, which keeps reference values pointing where they did.
//
// The same copy runs both ways. Into Kor, documents also keep their create and
// update times. Firestore sets those itself, so on the way back only documents
// that differ are written: the rest keep the times they have there.

func wantsAll(args []string) bool {
	return slices.Contains(args, "-all") || slices.Contains(args, "--all")
}

type allFlags struct {
	copyFlags
	stateFile, resumeAfter string
	prune, dryRun          bool
	rate                   int
}

func parseAllFlags(name string, args []string) allFlags {
	fs := flag.NewFlagSet(name, flag.ExitOnError)
	var f allFlags
	fs.Bool("all", true, "the whole database, subcollections included")
	fs.StringVar(&f.project, "project", "", "GCP project id (required)")
	databaseFlag(fs, &f.copyFlags)
	fs.StringVar(&f.korAddr, "kor", "127.0.0.1:6565", "kord gRPC address")
	fs.StringVar(&f.creds, "creds", os.Getenv("GOOGLE_APPLICATION_CREDENTIALS"), "service account JSON for the project")
	if name != "verify" {
		fs.BoolVar(&f.prune, "prune", false, "afterwards, delete documents the source does not have")
		fs.BoolVar(&f.dryRun, "dry-run", false, "read and report, write nothing")
		fs.StringVar(&f.stateFile, "state", "", "path to a cursor state file (written per batch, read on start)")
		fs.StringVar(&f.resumeAfter, "resume-after", "", "resume after this document path, e.g. users/abc (overrides state file)")
	}
	if name == "export" {
		fs.IntVar(&f.rate, "rate", 400, "max documents written per second (0 = unlimited)")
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
	conn, err := grpc.NewClient(f.korAddr, grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithDefaultCallOptions(grpc.MaxCallRecvMsgSize(math.MaxInt32)))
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
	copyAll(metadata.AppendToOutgoingContext(ctx, rpc.KeepTimesHeader, "1"), f, src, dst, true)
}

func runExportAll(args []string) {
	f := parseAllFlags("export", args)
	ctx := context.Background()
	src, dst := rawKor(ctx, f), rawSource(ctx, f)
	defer src.Close()
	defer dst.Close()
	copyAll(ctx, f, src, dst, false)
}

// copyAll makes dst hold what src holds. Documents that are already the same are
// left alone. With toKor, the same includes the create and update times.
func copyAll(ctx context.Context, f allFlags, src, dst *apiv1.Client, toKor bool) {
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
	if f.dryRun {
		log.Print("dry run: nothing is written")
	}

	// A commit stays well under the message limits of old and new kords.
	const batchDocs, batchBytes = 200, 2 << 20
	lim := newLimiter(f.rate)
	var writes []*pb.Write
	size, read, written, tooLarge, start := 0, 0, 0, 0, time.Now()
	collections := map[string]int{}
	durable := after // every document up to here is in dst
	flush := func() {
		if len(writes) == 0 {
			return
		}
		if !f.dryRun {
			lim.wait(len(writes))
			if err := commit(ctx, dst, f, writes); err != nil {
				log.Fatalf("write after %d documents: %v (run again with -resume-after %q)",
					written, err, strings.TrimPrefix(durable, root+"/"))
			}
		}
		written += len(writes)
		writes, size = nil, 0
	}
	for {
		docs, err := sourcePage(ctx, src, root, after)
		if err != nil {
			log.Fatalf("read source: %v (run again with -resume-after %q)", err, strings.TrimPrefix(durable, root+"/"))
		}
		have := map[string]*pb.Document{}
		for start := 0; start < len(docs); start += 20 {
			for name, d := range fetchDocs(ctx, dst, f, docs[start:min(start+20, len(docs))]) {
				have[name] = d
			}
		}
		for _, d := range docs {
			read++
			collections[collectionPattern(d.GetName(), root)]++
			after = d.GetName()
			if got, ok := have[d.GetName()]; ok && sameFields(d, got) && (!toKor || sameTimes(d, got)) {
				continue
			}
			if !toKor {
				if n, err := value.DocumentSize(d.GetName(), d.GetFields()); err != nil || n > 1<<20 {
					tooLarge++
					log.Printf("TOO LARGE for Firestore (%d bytes), not copied: %s", n, strings.TrimPrefix(d.GetName(), root+"/"))
					continue
				}
			}
			u := &pb.Document{Name: d.GetName(), Fields: d.GetFields()}
			if toKor {
				u.CreateTime, u.UpdateTime = d.GetCreateTime(), d.GetUpdateTime()
			}
			n := proto.Size(u)
			if len(writes) >= batchDocs || (len(writes) > 0 && size+n > batchBytes) {
				flush()
			}
			writes = append(writes, &pb.Write{Operation: &pb.Write_Update{Update: u}})
			size += n
		}
		flush()
		durable = after
		if f.stateFile != "" && !f.dryRun {
			_ = os.WriteFile(f.stateFile, []byte(after), 0o644)
		}
		if len(docs) < allPageSize {
			break
		}
		if read%3000 == 0 {
			log.Printf("read %d documents, wrote %d (%.0f/s)", read, written, float64(read)/time.Since(start).Seconds())
		}
	}
	// Done: left behind, it would make the next run start from the end.
	if f.stateFile != "" && !f.dryRun {
		_ = os.Remove(f.stateFile)
	}
	printCollections(collections)

	extra := 0
	if f.prune {
		extra = pruneAll(ctx, f, src, dst, lim)
	}
	log.Printf("DONE: read %d documents of %s/%s, wrote %d, deleted %d in %s",
		read, f.project, f.database, written, extra, time.Since(start).Round(time.Second))
	if tooLarge > 0 {
		log.Fatalf("%d documents are over Firestore's 1 MiB limit and were not copied", tooLarge)
	}
}

// pruneAll deletes from dst the documents src does not have.
func pruneAll(ctx context.Context, f allFlags, src, dst *apiv1.Client, lim *limiter) int {
	// The wrong project or database would otherwise empty dst.
	if first, err := sourcePage(ctx, src, f.documentsRoot(), ""); err != nil {
		log.Fatalf("read source: %v", err)
	} else if len(first) == 0 {
		log.Fatal("the source is empty; refusing to delete everything")
	}
	deleted, verb := 0, "deleted"
	if f.dryRun {
		verb = "would delete"
	}
	eachExtra(ctx, f, src, dst, func(names []string) {
		if !f.dryRun {
			writes := make([]*pb.Write, len(names))
			for i, name := range names {
				writes[i] = &pb.Write{Operation: &pb.Write_Delete{Delete: name}}
			}
			lim.wait(len(names))
			if err := commit(ctx, dst, f, writes); err != nil {
				log.Fatalf("delete after %d documents: %v", deleted, err)
			}
		}
		deleted += len(names)
		for _, name := range names {
			log.Printf("%s: %s", verb, strings.TrimPrefix(name, f.documentsRoot()+"/"))
		}
	})
	return deleted
}

// eachExtra finds the documents dst has and src does not, asking src for each by
// name so that the comparison does not depend on both ordering names alike.
func eachExtra(ctx context.Context, f allFlags, src, dst *apiv1.Client, found func(names []string)) {
	after := ""
	for {
		docs, err := sourcePage(ctx, dst, f.documentsRoot(), after)
		if err != nil {
			log.Fatalf("read destination after %q: %v", after, err)
		}
		if len(docs) == 0 {
			return
		}
		after = docs[len(docs)-1].GetName()
		var names []string
		for start := 0; start < len(docs); start += 100 {
			chunk := docs[start:min(start+100, len(docs))]
			there := fetchNames(ctx, src, f, chunk)
			for _, d := range chunk {
				if _, ok := there[d.GetName()]; !ok {
					names = append(names, d.GetName())
				}
			}
		}
		if len(names) > 0 {
			found(names)
		}
		if len(docs) < allPageSize {
			return
		}
	}
}

func commit(ctx context.Context, c *apiv1.Client, f allFlags, writes []*pb.Write) error {
	_, err := c.Commit(ctx, &pb.CommitRequest{
		Database: "projects/" + f.project + "/databases/" + f.database,
		Writes:   writes,
	})
	return err
}

func sameFields(a, b *pb.Document) bool {
	return proto.Equal(&pb.Document{Fields: a.GetFields()}, &pb.Document{Fields: b.GetFields()})
}

func sameTimes(a, b *pb.Document) bool {
	return a.GetCreateTime().AsTime().Equal(b.GetCreateTime().AsTime()) &&
		a.GetUpdateTime().AsTime().Equal(b.GetUpdateTime().AsTime())
}

func runVerifyAll(args []string) {
	f := parseAllFlags("verify", args)
	ctx := context.Background()
	src, dst := rawSource(ctx, f), rawKor(ctx, f)
	defer src.Close()
	defer dst.Close()

	root := f.documentsRoot()
	after := ""
	checked, missing, mismatch, times, extra := 0, 0, 0, 0, 0
	report := func(what, name string) { log.Printf("%s: %s", what, strings.TrimPrefix(name, root+"/")) }
	for {
		docs, err := sourcePage(ctx, src, root, after)
		if err != nil {
			log.Fatalf("read source after %q: %v", after, err)
		}
		// Kor is asked for each document by name, so the comparison does not
		// depend on the two sides ordering names alike.
		for start := 0; start < len(docs); start += 20 {
			chunk := docs[start:min(start+20, len(docs))]
			got := fetchDocs(ctx, dst, f, chunk)
			for _, d := range chunk {
				checked++
				k, ok := got[d.GetName()]
				switch {
				case !ok:
					missing++
					report("missing", d.GetName())
				case !sameFields(d, k):
					mismatch++
					report("different", d.GetName())
				case !sameTimes(d, k):
					if times++; times <= 20 {
						report("different create or update time", d.GetName())
					}
				}
			}
		}
		if len(docs) < allPageSize {
			break
		}
		after = docs[len(docs)-1].GetName()
	}
	eachExtra(ctx, f, src, dst, func(names []string) {
		extra += len(names)
		for _, name := range names {
			report("only in kor", name)
		}
	})
	log.Printf("DONE: checked %d documents, missing=%d mismatch=%d extra=%d times=%d", checked, missing, mismatch, extra, times)
	if missing+mismatch+extra+times > 0 {
		os.Exit(1)
	}
}

// fetchDocs reads the same-named documents from c, by name.
func fetchDocs(ctx context.Context, c *apiv1.Client, f allFlags, docs []*pb.Document) map[string]*pb.Document {
	return fetch(ctx, c, f, docs, nil)
}

// fetchNames is fetchDocs without the fields: it only says which exist.
func fetchNames(ctx context.Context, c *apiv1.Client, f allFlags, docs []*pb.Document) map[string]*pb.Document {
	return fetch(ctx, c, f, docs, &pb.DocumentMask{})
}

func fetch(ctx context.Context, c *apiv1.Client, f allFlags, docs []*pb.Document, mask *pb.DocumentMask) map[string]*pb.Document {
	req := &pb.BatchGetDocumentsRequest{Database: "projects/" + f.project + "/databases/" + f.database, Mask: mask}
	for _, d := range docs {
		req.Documents = append(req.Documents, d.GetName())
	}
	var err error
	for attempt := 1; attempt <= 6; attempt++ {
		var out map[string]*pb.Document
		if out, err = fetchOnce(ctx, c, req); err == nil {
			return out
		}
		log.Printf("read documents failed (attempt %d): %v", attempt, err)
		time.Sleep(time.Duration(attempt) * time.Second)
	}
	log.Fatalf("read documents: %v", err)
	return nil
}

func fetchOnce(ctx context.Context, c *apiv1.Client, req *pb.BatchGetDocumentsRequest) (map[string]*pb.Document, error) {
	stream, err := c.BatchGetDocuments(ctx, req)
	if err != nil {
		return nil, err
	}
	out := map[string]*pb.Document{}
	for {
		resp, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		if err != nil {
			return nil, err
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
