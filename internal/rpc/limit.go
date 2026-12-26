package rpc

import (
	"context"
	"strings"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/omelas-tech/kor/internal/limit"
)

// LimitCallers bounds what each caller of the client endpoint may ask. Calls
// from kord's own browser gateway carry no address: it has counted them.
func LimitCallers(l *limit.Limiter) []grpc.ServerOption {
	caller := func(ctx context.Context) string {
		md, _ := metadata.FromIncomingContext(ctx)
		return limit.Key(strings.Join(md.Get("x-forwarded-for"), ","))
	}
	refused := status.Error(codes.ResourceExhausted, "too many requests from this address")
	return []grpc.ServerOption{
		grpc.ChainUnaryInterceptor(func(ctx context.Context, req any, _ *grpc.UnaryServerInfo, h grpc.UnaryHandler) (any, error) {
			if !l.Allow(caller(ctx)) {
				return nil, refused
			}
			return h(ctx, req)
		}),
		grpc.ChainStreamInterceptor(func(srv any, ss grpc.ServerStream, _ *grpc.StreamServerInfo, h grpc.StreamHandler) error {
			key := caller(ss.Context())
			if !l.Allow(key) {
				return refused
			}
			closed, ok := l.Open(key)
			if !ok {
				return status.Error(codes.ResourceExhausted, "too many open streams from this address")
			}
			defer closed()
			return h(srv, ss)
		}),
	}
}
