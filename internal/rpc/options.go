package rpc

import (
	"context"
	"errors"
	"log/slog"

	"github.com/jackc/pgx/v5/pgconn"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// MaxMessageSize is the largest request kord takes. Firestore takes 10 MiB;
// gRPC's own default, 4 MiB, is less than two of the largest documents.
const MaxMessageSize = 20 << 20

// ServerOptions is what every kord gRPC server runs with.
func ServerOptions(log *slog.Logger) []grpc.ServerOption {
	logUnary, logStream := UnaryLogging(log), StreamLogging(log)
	return []grpc.ServerOption{
		grpc.MaxRecvMsgSize(MaxMessageSize),
		grpc.ChainUnaryInterceptor(logUnary, func(ctx context.Context, req any, _ *grpc.UnaryServerInfo, h grpc.UnaryHandler) (any, error) {
			resp, err := h(ctx, req)
			return resp, statusError(err)
		}),
		grpc.ChainStreamInterceptor(logStream, func(srv any, ss grpc.ServerStream, _ *grpc.StreamServerInfo, h grpc.StreamHandler) error {
			return statusError(h(srv, ss))
		}),
	}
}

// statusError gives a database error the code Firestore would use, which is
// what tells the SDKs whether to try again. Errors with a status keep it, and an
// error that says nothing about whether the write happened stays UNKNOWN.
func statusError(err error) error {
	if err == nil {
		return nil
	}
	if _, ok := status.FromError(err); ok {
		return err
	}
	code := codes.Unknown
	var pgErr *pgconn.PgError
	var connErr *pgconn.ConnectError
	switch {
	case errors.Is(err, context.Canceled):
		code = codes.Canceled
	case errors.Is(err, context.DeadlineExceeded):
		code = codes.DeadlineExceeded
	case errors.As(err, &connErr):
		code = codes.Unavailable
	case errors.As(err, &pgErr):
		switch pgErr.Code {
		case "40001", "40P01", "55P03": // serialization failure, deadlock, lock not available
			code = codes.Aborted
		case "57P01", "57P02", "57P03", "53300": // shutting down, starting up, too many connections
			code = codes.Unavailable
		case "53100", "53200": // disk full, out of memory
			code = codes.ResourceExhausted
		case "54000", "22021", "22P05": // name too long for an index, NUL in a name
			code = codes.InvalidArgument
		}
	}
	return status.Error(code, err.Error())
}
