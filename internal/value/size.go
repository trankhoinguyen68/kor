package value

import (
	"fmt"
	"strings"

	pb "cloud.google.com/go/firestore/apiv1/firestorepb"
)

// Limits on a document, in bytes, counted the way Firestore counts them. A write
// that goes over fails, and takes its whole commit with it.
//
// The document limit is twice Firestore's 1 MiB, on purpose: a document that has
// grown a little past Firestore's limit keeps working here. It cannot be copied
// back to Firestore.
const (
	MaxDocumentSize  = 2 << 20
	maxPropertySize  = MaxDocumentSize - 89 // one string or bytes value; Firestore keeps the same 89 bytes
	maxFieldNameSize = 1500
	maxSegmentSize   = 1500 // one collection or document id
)

// CheckLimits reports whether a document is small enough to store. name is its
// full resource name.
func CheckLimits(name string, fields map[string]*pb.Value) error {
	for seg := range strings.SplitSeq(relativeName(name), "/") {
		if len(seg) > maxSegmentSize {
			return fmt.Errorf("the key path element name is longer than %d bytes", maxSegmentSize)
		}
	}
	size, err := mapSize(fields)
	if err != nil {
		return err
	}
	if size += nameSize(name) + 32; size > MaxDocumentSize {
		return fmt.Errorf("cannot be written because its size (%d bytes) exceeds the maximum allowed size of %d bytes",
			size, MaxDocumentSize)
	}
	return nil
}

// relativeName is a resource name without projects/P/databases/D/documents/.
func relativeName(name string) string {
	if _, rel, ok := strings.Cut(name, "/documents/"); ok {
		return rel
	}
	return name
}

func nameSize(name string) int {
	rel := relativeName(name)
	return len(rel) + 1 + 16 // each segment counts its length plus one
}

func mapSize(fields map[string]*pb.Value) (int, error) {
	n := 0
	for k, v := range fields {
		if len(k) > maxFieldNameSize {
			return 0, fmt.Errorf("the property name is longer than %d bytes", maxFieldNameSize)
		}
		s, err := valueSize(k, v)
		if err != nil {
			return 0, err
		}
		n += len(k) + 1 + s
	}
	return n, nil
}

// valueSize follows https://firebase.google.com/docs/firestore/storage-size.
// Empty arrays and maps take one byte, as the emulator counts them.
func valueSize(field string, v *pb.Value) (int, error) {
	switch t := v.GetValueType().(type) {
	case *pb.Value_StringValue:
		if len(t.StringValue) > maxPropertySize {
			return 0, tooLong(field)
		}
		return len(t.StringValue) + 1, nil
	case *pb.Value_BytesValue:
		if len(t.BytesValue) > maxPropertySize {
			return 0, tooLong(field)
		}
		return len(t.BytesValue), nil
	case *pb.Value_IntegerValue, *pb.Value_DoubleValue, *pb.Value_TimestampValue:
		return 8, nil
	case *pb.Value_GeoPointValue:
		return 16, nil
	case *pb.Value_ReferenceValue:
		return nameSize(t.ReferenceValue), nil
	case *pb.Value_ArrayValue:
		n := 0
		for _, el := range t.ArrayValue.GetValues() {
			s, err := valueSize(field, el)
			if err != nil {
				return 0, err
			}
			n += s
		}
		return max(n, 1), nil
	case *pb.Value_MapValue:
		if isVector(t.MapValue) {
			return 8 * len(t.MapValue.GetFields()["value"].GetArrayValue().GetValues()), nil
		}
		n, err := mapSize(t.MapValue.GetFields())
		return max(n, 1), err
	default: // null and booleans
		return 1, nil
	}
}

func tooLong(field string) error {
	return fmt.Errorf("the value of property %q is longer than %d bytes", field, maxPropertySize)
}
