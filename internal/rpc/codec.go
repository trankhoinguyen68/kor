package rpc

import (
	"google.golang.org/grpc/encoding"
	"google.golang.org/grpc/mem"
	"google.golang.org/protobuf/proto"
)

// Firestore returns the fields of a document, and the keys of every map in it,
// in the same order on every read. Code relies on that: comparing
// JSON.stringify of two reads of one document is a common way to ask whether it
// changed. Go serialises protobuf maps in random order unless asked not to, so
// the gRPC codec asks.
type stableCodec struct{ encoding.CodecV2 }

func (c stableCodec) Marshal(v any) (mem.BufferSlice, error) {
	m, ok := v.(proto.Message)
	if !ok {
		return c.CodecV2.Marshal(v)
	}
	b, err := proto.MarshalOptions{Deterministic: true}.Marshal(m)
	if err != nil {
		return nil, err
	}
	return mem.BufferSlice{mem.SliceBuffer(b)}, nil
}

// Runs after gRPC has registered its own "proto" codec, which it replaces.
func init() {
	encoding.RegisterCodecV2(stableCodec{encoding.GetCodecV2("proto")})
}
