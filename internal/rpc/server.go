// Package rpc implements the google.firestore.v1.Firestore gRPC service on
// top of Kor's store. Firestore SDKs connect to it via
// FIRESTORE_EMULATOR_HOST or a custom host setting — no application changes.
package rpc

import (
	"context"
	"time"

	pb "cloud.google.com/go/firestore/apiv1/firestorepb"
	rpcstatus "google.golang.org/genproto/googleapis/rpc/status"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/emptypb"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/omelas-tech/kor/internal/query"
	"github.com/omelas-tech/kor/internal/rules"
	"github.com/omelas-tech/kor/internal/store"
)

// KeepTimesHeader on a Commit to the trusted endpoint keeps the create_time and
// update_time of the documents in it (kor import).
const KeepTimesHeader = "x-kor-keep-times"

// Server implements pb.FirestoreServer.
type Server struct {
	pb.UnimplementedFirestoreServer
	store  *store.Store
	hub    *hub
	shared sharer
	sec    *security // nil on the trusted endpoint
}

// writeGuard returns the commit guard for the caller (nil when trusted).
func (s *Server) writeGuard(ctx context.Context) (store.Guard, error) {
	if s.sec == nil {
		return nil, nil
	}
	a, _, err := s.sec.identity(ctx)
	if err != nil {
		return nil, err
	}
	return s.sec.guard(a), nil
}

// New returns a Firestore service backed by st.
func New(st *store.Store) *Server {
	return &Server{store: st, hub: newHub(st, nil)}
}

// Register attaches the service to a gRPC server.
func (s *Server) Register(g *grpc.Server) {
	pb.RegisterFirestoreServer(g, s)
}

// Commit applies writes atomically, optionally as a transaction commit with
// read-version verification.
func (s *Server) Commit(ctx context.Context, req *pb.CommitRequest) (*pb.CommitResponse, error) {
	var (
		results    []*pb.WriteResult
		commitTime time.Time
		err        error
	)
	guard, err := s.writeGuard(ctx)
	if err != nil {
		return nil, err
	}
	if txn := req.GetTransaction(); len(txn) > 0 {
		results, commitTime, err = s.store.CommitTxnGuarded(ctx, txn, req.GetWrites(), guard)
	} else if s.sec == nil && len(metadata.ValueFromIncomingContext(ctx, KeepTimesHeader)) > 0 {
		results, commitTime, err = s.store.CommitImported(ctx, req.GetWrites())
	} else {
		results, commitTime, err = s.store.CommitGuarded(ctx, req.GetWrites(), guard)
	}
	if err != nil {
		return nil, err
	}
	return &pb.CommitResponse{
		WriteResults: results,
		CommitTime:   timestamppb.New(commitTime),
	}, nil
}

// BeginTransaction starts an optimistic transaction.
func (s *Server) BeginTransaction(ctx context.Context, req *pb.BeginTransactionRequest) (*pb.BeginTransactionResponse, error) {
	if s.sec != nil {
		if _, _, err := s.sec.identity(ctx); err != nil {
			return nil, err
		}
	}
	id, err := s.beginTxn(req.GetOptions())
	if err != nil {
		return nil, err
	}
	return &pb.BeginTransactionResponse{Transaction: id}, nil
}

// beginTxn starts a transaction. Only trusted callers may hold locks: on the
// client endpoint a stranger could otherwise stall other people's writes.
func (s *Server) beginTxn(opts *pb.TransactionOptions) ([]byte, error) {
	switch {
	case s.sec != nil:
		return s.store.BeginUnlockedTxn()
	case len(opts.GetReadWrite().GetRetryTransaction()) > 0:
		return s.store.BeginRetryTxn(), nil
	default:
		return s.store.BeginTxn(), nil
	}
}

// Rollback discards a transaction.
func (s *Server) Rollback(ctx context.Context, req *pb.RollbackRequest) (*emptypb.Empty, error) {
	s.store.RollbackTxn(req.GetTransaction())
	return &emptypb.Empty{}, nil
}

// RunQuery executes a structured query and streams results.
func (s *Server) RunQuery(req *pb.RunQueryRequest, stream pb.Firestore_RunQueryServer) error {
	if req.GetReadTime() != nil {
		return status.Error(codes.Unimplemented, "kor: read-time reads not implemented yet")
	}
	txnID := req.GetTransaction()
	if s.sec != nil {
		// Client SDKs never query inside a transaction.
		if len(txnID) > 0 || req.GetNewTransaction() != nil {
			return status.Error(codes.Unimplemented, "kor: queries inside transactions are not supported on the client endpoint")
		}
		return s.runQuerySecured(req, stream)
	}
	q, err := query.Parse(req.GetParent(), req.GetStructuredQuery())
	if err != nil {
		return err
	}
	// The server SDKs open a transaction with its first read, so the id can
	// be asked for here and goes back on the first response.
	var newTxn []byte
	if req.GetNewTransaction() != nil {
		var err error
		if newTxn, err = s.beginTxn(req.GetNewTransaction()); err != nil {
			return err
		}
		txnID = newTxn
	}
	readTime := timestamppb.New(time.Now().UTC().Truncate(time.Microsecond))
	sent := 0
	run := s.store.RunQuery
	if len(txnID) > 0 {
		run = func(ctx context.Context, q *query.Query, yield func(*store.Doc) error) error {
			return s.store.RunTxnQuery(ctx, txnID, q, yield)
		}
	}
	err = run(stream.Context(), q, func(doc *store.Doc) error {
		d, err := docProto(doc)
		if err != nil {
			return err
		}
		d.Fields = q.ResultFields(d.Fields, doc.Distance)
		resp := &pb.RunQueryResponse{Document: d, ReadTime: readTime}
		if sent == 0 {
			resp.Transaction = newTxn
		}
		sent++
		return stream.Send(resp)
	})
	if err != nil {
		return err
	}
	if sent == 0 {
		// Empty result: a document-less response carries the read time.
		return stream.Send(&pb.RunQueryResponse{ReadTime: readTime, Transaction: newTxn})
	}
	return nil
}

// RunAggregationQuery supports count() (with up_to); sum/avg return
// UNIMPLEMENTED until a consumer exists.
func (s *Server) RunAggregationQuery(req *pb.RunAggregationQueryRequest, stream pb.Firestore_RunAggregationQueryServer) error {
	if req.GetReadTime() != nil {
		return status.Error(codes.Unimplemented, "kor: read-time reads not implemented yet")
	}
	txnID := req.GetTransaction()
	if s.sec != nil && (len(txnID) > 0 || req.GetNewTransaction() != nil) {
		return status.Error(codes.Unimplemented, "kor: aggregations inside transactions are not supported on the client endpoint")
	}
	saq := req.GetStructuredAggregationQuery()
	var q *query.Query
	var err error
	if s.sec != nil {
		_, q, err = s.authorizeQuery(stream.Context(), req.GetParent(), saq.GetStructuredQuery(), false)
	} else {
		q, err = query.Parse(req.GetParent(), saq.GetStructuredQuery())
	}
	if err != nil {
		return err
	}
	var upTo int64
	aliases := make([]string, 0, len(saq.GetAggregations()))
	for _, agg := range saq.GetAggregations() {
		c, ok := agg.GetOperator().(*pb.StructuredAggregationQuery_Aggregation_Count_)
		if !ok {
			return status.Error(codes.Unimplemented, "kor: only count() aggregations are implemented")
		}
		aliases = append(aliases, agg.GetAlias())
		if v := c.Count.GetUpTo(); v != nil {
			if upTo == 0 || v.GetValue() > upTo {
				upTo = v.GetValue()
			}
		}
	}
	var newTxn []byte
	if req.GetNewTransaction() != nil {
		var err error
		if newTxn, err = s.beginTxn(req.GetNewTransaction()); err != nil {
			return err
		}
		txnID = newTxn
	}
	var n int64
	if len(txnID) > 0 {
		n, err = s.store.RunTxnCount(stream.Context(), txnID, q, upTo)
	} else {
		n, err = s.store.RunCount(stream.Context(), q, upTo)
	}
	if err != nil {
		return err
	}
	fields := map[string]*pb.Value{}
	for _, alias := range aliases {
		fields[alias] = &pb.Value{ValueType: &pb.Value_IntegerValue{IntegerValue: n}}
	}
	return stream.Send(&pb.RunAggregationQueryResponse{
		Result:      &pb.AggregationResult{AggregateFields: fields},
		ReadTime:    timestamppb.New(time.Now().UTC().Truncate(time.Microsecond)),
		Transaction: newTxn,
	})
}

// BatchWrite applies writes non-atomically, returning a status per write.
// This is what BulkWriter uses; partial failure is expected and reported
// per-entry rather than failing the RPC.
func (s *Server) BatchWrite(ctx context.Context, req *pb.BatchWriteRequest) (*pb.BatchWriteResponse, error) {
	if s.sec != nil {
		// BulkWriter is a server-SDK API; no client SDK sends BatchWrite.
		return nil, errDenied
	}
	resp := &pb.BatchWriteResponse{}
	for _, w := range req.GetWrites() {
		results, _, err := s.store.Commit(ctx, []*pb.Write{w})
		if err != nil {
			resp.WriteResults = append(resp.WriteResults, &pb.WriteResult{})
			resp.Status = append(resp.Status, statusProto(err))
			continue
		}
		resp.WriteResults = append(resp.WriteResults, results[0])
		resp.Status = append(resp.Status, statusProto(nil))
	}
	return resp, nil
}

// GetDocument returns a single document (REST-oriented; server SDKs use
// BatchGetDocuments).
func (s *Server) GetDocument(ctx context.Context, req *pb.GetDocumentRequest) (*pb.Document, error) {
	if req.GetReadTime() != nil {
		return nil, status.Error(codes.Unimplemented, "kor: read-time reads not implemented yet")
	}
	var caller map[string]any
	if s.sec != nil {
		var err error
		if caller, _, err = s.sec.identity(ctx); err != nil {
			return nil, err
		}
		if err := s.sec.checkName(req.GetName()); err != nil {
			return nil, err
		}
	}
	docs, err := s.getDocuments(ctx, req.GetTransaction(), []string{req.GetName()})
	if err != nil {
		return nil, err
	}
	doc, ok := docs[req.GetName()]
	if s.sec != nil && !s.sec.canGet(ctx, s.store, caller, req.GetName(), doc, rules.NewBudget(10)) {
		return nil, errDenied
	}
	if !ok {
		return nil, status.Errorf(codes.NotFound, "document not found: %s", req.GetName())
	}
	return docProto(doc)
}

// getDocuments reads documents, as part of a transaction when txnID is set.
func (s *Server) getDocuments(ctx context.Context, txnID []byte, names []string) (map[string]*store.Doc, error) {
	if len(txnID) == 0 {
		return s.store.GetDocuments(ctx, names)
	}
	s.store.LockTxnReads(ctx, txnID, names)
	return s.store.TxnGet(ctx, txnID, names)
}

// BatchGetDocuments streams found/missing results for the requested names,
// recording read versions when a transaction is attached.
func (s *Server) BatchGetDocuments(req *pb.BatchGetDocumentsRequest, stream pb.Firestore_BatchGetDocumentsServer) error {
	if req.GetReadTime() != nil {
		return status.Error(codes.Unimplemented, "kor: read-time reads not implemented yet")
	}
	txnID := req.GetTransaction()
	var newTxn []byte
	if req.GetNewTransaction() != nil {
		var err error
		if newTxn, err = s.beginTxn(req.GetNewTransaction()); err != nil {
			return err
		}
		txnID = newTxn
	}

	var caller map[string]any
	if s.sec != nil {
		var err error
		if caller, _, err = s.sec.identity(stream.Context()); err != nil {
			return err
		}
		for _, name := range req.GetDocuments() {
			if err := s.sec.checkName(name); err != nil {
				return err
			}
		}
	}
	docs, err := s.getDocuments(stream.Context(), txnID, req.GetDocuments())
	if err != nil {
		return err
	}
	if s.sec != nil {
		// Decide every document before answering any: a partly answered
		// getAll would leak the documents ahead of the first denial.
		limit := 10
		if len(req.GetDocuments()) > 1 {
			limit = 20
		}
		b := rules.NewBudget(limit)
		for _, name := range req.GetDocuments() {
			if !s.sec.canGet(stream.Context(), s.store, caller, name, docs[name], b) {
				return errDenied
			}
		}
	}

	readTime := timestamppb.New(time.Now().UTC().Truncate(time.Microsecond))
	first := true
	for _, name := range req.GetDocuments() {
		resp := &pb.BatchGetDocumentsResponse{ReadTime: readTime}
		if first {
			resp.Transaction = newTxn
			first = false
		}
		if doc, ok := docs[name]; ok {
			d, err := docProto(doc)
			if err != nil {
				return err
			}
			resp.Result = &pb.BatchGetDocumentsResponse_Found{Found: d}
		} else {
			resp.Result = &pb.BatchGetDocumentsResponse_Missing{Missing: name}
		}
		if err := stream.Send(resp); err != nil {
			return err
		}
	}
	return nil
}

// ListCollectionIds lists the ids of the collections under a parent.
func (s *Server) ListCollectionIds(ctx context.Context, req *pb.ListCollectionIdsRequest) (*pb.ListCollectionIdsResponse, error) {
	if s.sec != nil {
		return nil, errDenied // admin-only in Firestore too
	}
	ids, err := s.store.ListCollectionIDs(ctx, req.GetParent())
	if err != nil {
		return nil, err
	}
	return &pb.ListCollectionIdsResponse{CollectionIds: ids}, nil
}

func docProto(doc *store.Doc) (*pb.Document, error) {
	fields := doc.Fields
	if fields == nil {
		fields = map[string]*pb.Value{}
	}
	return &pb.Document{
		Name:       doc.Name,
		Fields:     fields,
		CreateTime: timestamppb.New(doc.CreateTime),
		UpdateTime: timestamppb.New(doc.UpdateTime),
	}, nil
}

func statusProto(err error) *rpcstatus.Status {
	if err == nil {
		return &rpcstatus.Status{Code: int32(codes.OK)}
	}
	st, _ := status.FromError(err)
	return st.Proto()
}

// runQuerySecured answers a query on the client endpoint: decided before it
// runs, and every result re-checked before any is sent.
func (s *Server) runQuerySecured(req *pb.RunQueryRequest, stream pb.Firestore_RunQueryServer) error {
	ctx := stream.Context()
	caller, q, err := s.authorizeQuery(ctx, req.GetParent(), req.GetStructuredQuery(), true)
	if err != nil {
		return err
	}
	var docs []*store.Doc
	if err := s.store.RunQuery(ctx, q, func(doc *store.Doc) error {
		docs = append(docs, doc)
		return nil
	}); err != nil {
		return err
	}
	for _, d := range docs {
		if !s.sec.canListDoc(ctx, s.store, caller, q, d) {
			s.sec.log.Warn("rules: query passed but a result failed its concrete check", "parent", req.GetParent(), "doc", d.Name)
			return errDenied
		}
	}
	readTime := timestamppb.New(time.Now().UTC().Truncate(time.Microsecond))
	for _, doc := range docs {
		d, err := docProto(doc)
		if err != nil {
			return err
		}
		d.Fields = q.ResultFields(d.Fields, doc.Distance)
		if err := stream.Send(&pb.RunQueryResponse{Document: d, ReadTime: readTime}); err != nil {
			return err
		}
	}
	if len(docs) == 0 {
		return stream.Send(&pb.RunQueryResponse{ReadTime: readTime})
	}
	return nil
}
