package rpc

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestStatusError(t *testing.T) {
	for _, c := range []struct {
		err  error
		want codes.Code
	}{
		{nil, codes.OK},
		{status.Error(codes.NotFound, "x"), codes.NotFound},
		{fmt.Errorf("wrapped: %w", status.Error(codes.Aborted, "x")), codes.Aborted},
		{fmt.Errorf("store: %w", &pgconn.PgError{Code: "40P01"}), codes.Aborted},
		{&pgconn.PgError{Code: "57P01"}, codes.Unavailable},
		{&pgconn.PgError{Code: "53100"}, codes.ResourceExhausted},
		{&pgconn.PgError{Code: "XX000"}, codes.Unknown},
		{fmt.Errorf("store: %w", context.Canceled), codes.Canceled},
		{errors.New("connection reset"), codes.Unknown},
	} {
		if got := status.Code(statusError(c.err)); got != c.want {
			t.Errorf("%v: %v, want %v", c.err, got, c.want)
		}
	}
}
