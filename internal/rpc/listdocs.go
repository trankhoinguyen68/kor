package rpc

import (
	"context"

	pb "cloud.google.com/go/firestore/apiv1/firestorepb"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/omelas-tech/kor/internal/query"
)

// A response has to fit in one gRPC message, so long collections are paged.
const maxListPage = 300

// ListDocuments backs listDocuments() in the server SDKs.
func (s *Server) ListDocuments(ctx context.Context, req *pb.ListDocumentsRequest) (*pb.ListDocumentsResponse, error) {
	if s.sec != nil {
		return nil, errDenied // client SDKs list with queries
	}
	switch {
	case req.GetCollectionId() == "":
		return nil, status.Error(codes.Unimplemented, "kor: ListDocuments needs a collection id")
	case req.GetTransaction() != nil || req.GetReadTime() != nil:
		return nil, status.Error(codes.Unimplemented, "kor: ListDocuments in a transaction or at a read time is not implemented")
	case req.GetOrderBy() != "" && req.GetOrderBy() != "__name__":
		return nil, status.Error(codes.Unimplemented, "kor: ListDocuments orders by name only")
	}
	size := int(req.GetPageSize())
	if size <= 0 || size > maxListPage {
		size = maxListPage
	}
	prefix := req.GetParent() + "/" + req.GetCollectionId() + "/"
	ids, err := s.store.ListDocumentIDs(ctx, prefix, req.GetPageToken(), size+1, req.GetShowMissing())
	if err != nil {
		return nil, err
	}
	resp := &pb.ListDocumentsResponse{}
	if len(ids) > size {
		ids = ids[:size]
		resp.NextPageToken = ids[size-1]
	}
	names := make([]string, len(ids))
	for i, id := range ids {
		names[i] = prefix + id
	}
	docs, err := s.store.GetDocuments(ctx, names)
	if err != nil {
		return nil, err
	}
	var mask *query.Query
	if m := req.GetMask(); m != nil {
		sq := &pb.StructuredQuery{
			From:   []*pb.StructuredQuery_CollectionSelector{{CollectionId: req.GetCollectionId()}},
			Select: &pb.StructuredQuery_Projection{},
		}
		for _, path := range m.GetFieldPaths() {
			sq.Select.Fields = append(sq.Select.Fields, &pb.StructuredQuery_FieldReference{FieldPath: path})
		}
		// An empty mask asks for no fields; an empty projection would mean all.
		if len(sq.Select.Fields) == 0 {
			sq.Select.Fields = []*pb.StructuredQuery_FieldReference{{FieldPath: "__name__"}}
		}
		if mask, err = query.Parse(req.GetParent(), sq); err != nil {
			return nil, err
		}
	}
	for _, name := range names {
		doc, ok := docs[name]
		if !ok {
			// show_missing: a name with nothing but subcollections. One deleted
			// since the ids were read is left out otherwise.
			if req.GetShowMissing() {
				resp.Documents = append(resp.Documents, &pb.Document{Name: name})
			}
			continue
		}
		d, err := docProto(doc)
		if err != nil {
			return nil, err
		}
		if mask != nil {
			d.Fields = mask.ResultFields(d.Fields, 0)
		}
		resp.Documents = append(resp.Documents, d)
	}
	return resp, nil
}
