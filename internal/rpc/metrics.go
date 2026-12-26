package rpc

import (
	"context"
	"io"
	"net"
	"net/http"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

var rpcDuration = promauto.NewHistogramVec(
	prometheus.HistogramOpts{
		Name:    "kord_rpc_duration_seconds",
		Help:    "Firestore RPC latency served by kord, by full method and status code.",
		Buckets: []float64{0.0005, 0.001, 0.0025, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5},
	},
	[]string{"method", "code"},
)

// ServeMetrics exposes Prometheus metrics and /healthz on addr (bind loopback
// only), plus any extra handlers (the change-feed API) on the same admin
// listener. healthy says whether kord can serve. Returns the server so callers
// can Close it, or an error if the address cannot be bound.
func ServeMetrics(addr string, healthy func(context.Context) error, extra ...http.Handler) (*http.Server, error) {
	mux := http.NewServeMux()
	mux.Handle("/metrics", promhttp.Handler())
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		defer cancel()
		if err := healthy(ctx); err != nil {
			http.Error(w, err.Error(), http.StatusServiceUnavailable)
			return
		}
		_, _ = io.WriteString(w, "ok\n")
	})
	for _, h := range extra {
		mux.Handle("/feed/", h)
	}
	lis, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}
	srv := &http.Server{Handler: mux}
	go func() { _ = srv.Serve(lis) }()
	return srv, nil
}
