package writes

import (
	pb "cloud.google.com/go/firestore/apiv1/firestorepb"
	"google.golang.org/protobuf/encoding/protowire"
)

// Client SDKs commit a transaction with a "verify" write for each document it
// read and did not write: no change, only the precondition. It is field 5 of
// google.firestore.v1.Write, which the published protos (and so the Go types)
// leave out, so it travels here as an unknown field.
const verifyField protowire.Number = 5

// VerifyName returns the document a verify write names.
func VerifyName(w *pb.Write) (string, bool) {
	if w.GetOperation() != nil {
		return "", false
	}
	b := w.ProtoReflect().GetUnknown()
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return "", false
		}
		b = b[n:]
		if num == verifyField && typ == protowire.BytesType {
			v, n := protowire.ConsumeString(b)
			return v, n >= 0 && v != ""
		}
		if n = protowire.ConsumeFieldValue(num, typ, b); n < 0 {
			return "", false
		}
		b = b[n:]
	}
	return "", false
}

// SetVerify makes w a verify write of name.
func SetVerify(w *pb.Write, name string) {
	w.Operation = nil
	w.ProtoReflect().SetUnknown(protowire.AppendString(protowire.AppendTag(nil, verifyField, protowire.BytesType), name))
}
