// kord is the Kor server daemon: a Firestore wire-protocol-compatible
// document database backed by PostgreSQL.
//
// Point any Firestore SDK at it:
//
//	FIRESTORE_EMULATOR_HOST=localhost:6565 ./your-app
package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"math"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	firestorepb "cloud.google.com/go/firestore/apiv1/firestorepb"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/keepalive"

	"github.com/omelas-tech/kor/internal/auth"
	"github.com/omelas-tech/kor/internal/feed"
	"github.com/omelas-tech/kor/internal/limit"
	"github.com/omelas-tech/kor/internal/rpc"
	"github.com/omelas-tech/kor/internal/rules"
	"github.com/omelas-tech/kor/internal/store"
	"github.com/omelas-tech/kor/internal/web"
)

// indexReloadInterval trades staleness for load. Index changes are rare and
// administrative, so a few seconds of lag costs nothing, while the query itself
// is one small read against a table with a handful of rows.
const indexReloadInterval = 30 * time.Second

// vectorCatchUpInterval bounds how many changes a vector query can find waiting
// for it. Queries apply what is left themselves, so this is about latency only.
const vectorCatchUpInterval = 5 * time.Second

// pruneInterval is how often events past -changelog-retention are deleted.
const pruneInterval = time.Hour

// ttlInterval is how often documents past their TTL are deleted. Firestore takes
// up to a day.
const ttlInterval = 10 * time.Minute

// drainTimeout is how long each endpoint lets requests in flight finish. Two
// endpoints have to fit in the 10 s Docker waits before it kills the process.
const drainTimeout = 3 * time.Second

func main() {
	listen := flag.String("listen", envOr("KORD_LISTEN", "127.0.0.1:6565"), "address to serve gRPC on")
	dsn := flag.String("pg-dsn", os.Getenv("KORD_PG_DSN"), "PostgreSQL DSN (required)")
	logLevel := flag.String("log", envOr("KORD_LOG", "info"), "log level: debug|info|warn|error")
	metricsAddr := flag.String("metrics", envOr("KORD_METRICS", "127.0.0.1:6566"), "Prometheus /metrics address (empty = disabled)")
	allowPublic := flag.Bool("i-know-this-is-unauthenticated", envOr("KORD_ALLOW_PUBLIC_BIND", "") != "",
		"permit binding a non-loopback address. kord has NO authentication: any client that can reach the port has full read/write on every document.")
	clientListen := flag.String("client-listen", os.Getenv("KORD_CLIENT_LISTEN"),
		"address for the client endpoint (Firebase client SDKs): every request authenticated by ID token and decided by -rules. Empty = disabled")
	rulesFile := flag.String("rules", os.Getenv("KORD_RULES"), "firestore.rules file the client endpoint enforces (reloaded when it changes)")
	project := flag.String("project", os.Getenv("KORD_PROJECT"), "Firebase project id whose ID tokens the client endpoint accepts")
	tlsCert := flag.String("client-tls-cert", os.Getenv("KORD_CLIENT_TLS_CERT"), "TLS certificate for the client endpoint")
	tlsKey := flag.String("client-tls-key", os.Getenv("KORD_CLIENT_TLS_KEY"), "TLS key for the client endpoint")
	webListen := flag.String("client-web-listen", os.Getenv("KORD_CLIENT_WEB_LISTEN"),
		"address for the browser transports (Firestore REST + WebChannel), HTTP/1.1 on loopback behind a TLS proxy. Forwards to -client-listen. Empty = disabled")
	webOrigins := flag.String("client-web-origins", os.Getenv("KORD_CLIENT_WEB_ORIGINS"),
		"comma-separated browser origins allowed to call -client-web-listen (e.g. https://example.com)")
	absentFields := flag.Bool("rules-list-absent-fields", os.Getenv("KORD_RULES_LIST_ABSENT_FIELDS") == "1",
		"client endpoint: in queries, rules see resource.data fields the query does not filter on as absent (as the Firestore emulator does); results are still checked one by one")
	unsigned := flag.Bool("accept-unsigned-test-tokens", false,
		"TESTS ONLY: accept unsigned (alg none) ID tokens, as the Firebase emulators issue. Anyone can then act as any user. Requires a loopback -client-listen")
	behindProxy := flag.Bool("client-behind-proxy", os.Getenv("KORD_CLIENT_BEHIND_PROXY") == "1",
		"let -client-listen and -client-web-listen bind a non-loopback address without TLS. Only for a private network whose one way in is a proxy that terminates TLS and sets X-Forwarded-For")
	clientRate := flag.Float64("client-rate", envFloat("KORD_CLIENT_RATE", 200),
		"requests per second one address may make on the client endpoint (bursts of five times that), told apart by X-Forwarded-For. 0 = unlimited")
	retention := flag.String("changelog-retention", envOr("KORD_CHANGELOG_RETENTION", "0"),
		"delete change-feed events older than this (e.g. 168h; at least 1h). A trigger runtime that is down for longer misses events. 0 = keep everything")
	autoIndex := flag.Bool("auto-index", envOr("KORD_AUTO_INDEX", "1") == "1",
		"build an index for a query that keeps reading a whole large collection")
	flag.Parse()

	var level slog.Level
	if err := level.UnmarshalText([]byte(*logLevel)); err != nil {
		level = slog.LevelInfo
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level}))
	if *dsn == "" {
		log.Error("missing -pg-dsn / KORD_PG_DSN")
		os.Exit(2)
	}

	keepChanges, err := parseRetention(*retention)
	if err != nil {
		log.Error("bad -changelog-retention / KORD_CHANGELOG_RETENTION", "err", err)
		os.Exit(2)
	}

	// Refuse a non-loopback bind unless the operator opted in explicitly.
	//
	// kord has no authentication, so reachability IS authorization: anyone who
	// can open a TCP connection gets full read/write on every document, with no
	// identity and no per-collection rules. That makes the listen address a
	// security control, not a config value — and a one-character edit
	// ("127.0.0.1" -> "0.0.0.0") the difference between a private database and
	// a public one. Documentation cannot catch that; refusing to boot can.
	//
	// The opt-out is deliberately unpleasant to type, and names the risk rather
	// than the mechanism, so nobody sets it without reading what it means.
	if !*allowPublic {
		if err := requireLoopback(*listen); err != nil {
			log.Error("refusing to start", "addr", *listen, "err", err,
				"remedy", "bind 127.0.0.1, put kord behind a private network, or pass -i-know-this-is-unauthenticated")
			os.Exit(2)
		}
	} else if host, _, e := net.SplitHostPort(*listen); e == nil && !isLoopbackHost(host) {
		log.Warn("SERVING UNAUTHENTICATED ON A NON-LOOPBACK ADDRESS — every client that can reach this port has full read/write on all data",
			"addr", *listen)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	st, err := store.Open(ctx, *dsn)
	if err != nil {
		log.Error("open store", "err", err)
		os.Exit(1)
	}
	defer st.Close()

	// Composite index definitions live in Postgres, so the CLI can register and
	// backfill them against a running server. Reloading on a ticker rather than
	// only at boot means enabling an index does not require a restart — and,
	// more importantly, that a backfill finishing elsewhere takes effect on its
	// own, instead of leaving an index that is complete in the database but
	// still considered pending here.
	//
	// A failure to load is logged, not fatal: indexes are an optimisation, and
	// the general query path serves every query correctly without them.
	if n, err := st.LoadIndexes(ctx); err != nil {
		log.Warn("loading composite indexes", "err", err, "ready", n)
	} else if n > 0 {
		log.Info("composite indexes loaded", "ready", n)
	}
	if *autoIndex {
		go st.AutoIndex(ctx, log)
	}
	// Vector indexes load in the background; queries that need one wait for it.
	if err := st.LoadVectorIndexes(ctx); err != nil {
		log.Warn("loading vector indexes", "err", err)
	}
	go func() {
		t := time.NewTicker(vectorCatchUpInterval)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if err := st.CatchUpVectorIndexes(ctx); err != nil && ctx.Err() == nil {
					log.Warn("following changes for vector indexes", "err", err)
				}
			}
		}
	}()
	go func() {
		t := time.NewTicker(indexReloadInterval)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if _, err := st.LoadIndexes(ctx); err != nil {
					log.Warn("reloading composite indexes", "err", err)
				}
				if err := st.LoadVectorIndexes(ctx); err != nil {
					log.Warn("reloading vector indexes", "err", err)
				}
				// Picks up feed-image registrations made by the CLI.
				if _, err := st.LoadFeedImages(ctx); err != nil {
					log.Warn("reloading feed image collections", "err", err)
				}
			}
		}
	}()

	go func() {
		t := time.NewTicker(ttlInterval)
		defer t.Stop()
		for {
			if n, err := st.DeleteExpired(ctx, time.Now()); err != nil && ctx.Err() == nil {
				log.Warn("deleting expired documents", "err", err)
			} else if n > 0 {
				log.Info("expired documents deleted", "documents", n)
			}
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
		}
	}()

	if keepChanges > 0 {
		go func() {
			t := time.NewTicker(pruneInterval)
			defer t.Stop()
			for {
				if n, err := st.PruneChanges(ctx, keepChanges); err != nil && ctx.Err() == nil {
					log.Warn("pruning the change feed", "err", err)
				} else if n > 0 {
					log.Info("change feed pruned", "events", n, "older_than", keepChanges)
				}
				select {
				case <-ctx.Done():
					return
				case <-t.C:
				}
			}
		}()
	}

	lis, err := net.Listen("tcp", *listen)
	if err != nil {
		log.Error("listen", "addr", *listen, "err", err)
		os.Exit(1)
	}

	g := grpc.NewServer(rpc.ServerOptions(log)...)
	trusted := rpc.New(st)
	trusted.Register(g)

	limiter := limit.Default(*clientRate)
	if *clientListen != "" {
		stopClient, err := serveClient(ctx, log, trusted, *clientListen, *rulesFile, *project, *tlsCert, *tlsKey, *unsigned, *absentFields, *behindProxy, limiter)
		if err != nil {
			log.Error("refusing to start the client endpoint", "err", err)
			os.Exit(2)
		}
		defer stopClient()
		if *webListen != "" {
			stopWeb, err := serveWeb(log, *webListen, *clientListen, *tlsCert != "", *webOrigins, *behindProxy, limiter)
			if err != nil {
				log.Error("refusing to start the browser transports", "err", err)
				os.Exit(2)
			}
			defer stopWeb()
		}
	} else if *webListen != "" {
		log.Error("-client-web-listen needs -client-listen")
		os.Exit(2)
	}
	rpc.StartStatsReporter(ctx, log, time.Minute)
	if *metricsAddr != "" {
		metricsSrv, err := rpc.ServeMetrics(*metricsAddr, st.Pool.Ping, feed.Handler(st, log))
		if err != nil {
			log.Error("metrics + change-feed API", "addr", *metricsAddr, "err", err)
			os.Exit(1)
		}
		defer metricsSrv.Close()
		log.Info("metrics + change-feed API listening", "addr", *metricsAddr,
			"feed_images", st.FeedImageCollections())
	}

	go func() {
		<-ctx.Done()
		log.Info("shutting down")
		stopServer(g, drainTimeout)
	}()

	log.Info("kord serving", "addr", lis.Addr().String())
	if err := g.Serve(lis); err != nil {
		log.Error("serve", "err", err)
		os.Exit(1)
	}
}

// stopServer lets requests finish, then closes what is left: a Listen stream
// lasts until its client goes away, so waiting for all of them never ends.
func stopServer(g *grpc.Server, wait time.Duration) {
	t := time.AfterFunc(wait, g.Stop)
	defer t.Stop()
	g.GracefulStop()
}

// parseRetention reads -changelog-retention; 0 means keep everything.
func parseRetention(v string) (time.Duration, error) {
	d, err := time.ParseDuration(v)
	if err != nil {
		return 0, err
	}
	if d != 0 && d < store.MinChangeRetention {
		return 0, fmt.Errorf("%s is shorter than the minimum, %s", d, store.MinChangeRetention)
	}
	return d, nil
}

func envFloat(key string, def float64) float64 {
	if v, err := strconv.ParseFloat(os.Getenv(key), 64); err == nil {
		return v
	}
	return def
}

// localAddr is how this process reaches a listener of its own.
func localAddr(addr string) string {
	if host, port, err := net.SplitHostPort(addr); err == nil {
		if ip := net.ParseIP(host); host == "" || (ip != nil && ip.IsUnspecified()) {
			return net.JoinHostPort("127.0.0.1", port)
		}
	}
	return addr
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

// requireLoopback rejects any listen address reachable from off-host.
//
// The unspecified addresses (0.0.0.0, ::, and an empty host as in ":6565") are
// the dangerous ones: they bind every interface including the public one, and
// they are exactly what someone reaches for when a container or a private
// network makes loopback inconvenient.
func requireLoopback(addr string) error {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("cannot parse listen address %q: %w", addr, err)
	}
	if host == "" {
		return fmt.Errorf("listen address %q binds every interface; use 127.0.0.1", addr)
	}
	if isLoopbackHost(host) {
		return nil
	}
	return fmt.Errorf("listen host %q is not loopback and kord has no authentication", host)
}

// isLoopbackHost reports whether host resolves only to loopback. A hostname
// that resolves anywhere else is treated as non-loopback.
func isLoopbackHost(host string) bool {
	if ip := net.ParseIP(host); ip != nil {
		return ip.IsLoopback()
	}
	if host == "localhost" {
		return true
	}
	ips, err := net.LookupIP(host)
	if err != nil || len(ips) == 0 {
		return false
	}
	for _, ip := range ips {
		if !ip.IsLoopback() {
			return false
		}
	}
	return true
}

// serveClient starts the authenticated client endpoint on its own listener.
// It shares the store and change hub with the trusted endpoint but is a
// separate gRPC server, so nothing reachable on it bypasses the rules.
func serveClient(ctx context.Context, log *slog.Logger, trusted *rpc.Server, addr, rulesFile, project, cert, key string, unsigned, absentFields, behindProxy bool, limiter *limit.Limiter) (func(), error) {
	if rulesFile == "" || project == "" {
		return nil, fmt.Errorf("-client-listen needs -rules and -project")
	}
	loopback := requireLoopback(addr) == nil
	if unsigned && !loopback {
		return nil, fmt.Errorf("-accept-unsigned-test-tokens on non-loopback %s would let anyone act as any user", addr)
	}
	if !loopback && !behindProxy && (cert == "" || key == "") {
		// ID tokens are bearer credentials: in clear text they are stolen.
		return nil, fmt.Errorf("client endpoint %s is off-host: give -client-tls-cert/-client-tls-key or terminate TLS in front of a loopback bind (-client-behind-proxy inside a private network)", addr)
	}
	rs, mtime, err := loadRules(rulesFile)
	if err != nil {
		return nil, err
	}
	var opts []auth.Option
	if unsigned {
		opts = append(opts, auth.AcceptUnsignedTokens())
		log.Warn("CLIENT ENDPOINT ACCEPTS UNSIGNED TOKENS — any caller can claim any identity (tests only)")
	}
	client := rpc.NewClient(trusted, rs, auth.New(project, nil, opts...), project, log)
	client.SetListAbsentFields(absentFields)

	// Mobile clients hold streams open for hours behind NATs.
	sopts := append(rpc.ServerOptions(log), rpc.LimitCallers(limiter)...)
	sopts = append(sopts,
		grpc.KeepaliveEnforcementPolicy(keepalive.EnforcementPolicy{MinTime: 10 * time.Second, PermitWithoutStream: true}))
	if cert != "" {
		creds, err := credentials.NewServerTLSFromFile(cert, key)
		if err != nil {
			return nil, fmt.Errorf("client TLS: %w", err)
		}
		sopts = append(sopts, grpc.Creds(creds))
	}
	g := grpc.NewServer(sopts...)
	client.Register(g)
	lis, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}
	go func() {
		if err := g.Serve(lis); err != nil {
			log.Error("client endpoint", "err", err)
		}
	}()
	go func() {
		t := time.NewTicker(5 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				fi, err := os.Stat(rulesFile)
				if err != nil || fi.ModTime().Equal(mtime) {
					continue
				}
				next, m, err := loadRules(rulesFile)
				if err != nil {
					// Keep enforcing the last good ruleset; a typo must not open
					// or close the whole database.
					log.Error("rules reload failed; keeping the previous ruleset", "file", rulesFile, "err", err)
					mtime = fi.ModTime()
					continue
				}
				client.SetRules(next)
				mtime = m
				log.Info("rules reloaded", "file", rulesFile)
			}
		}
	}()
	log.Info("client endpoint serving", "addr", lis.Addr().String(), "project", project, "rules", rulesFile, "tls", cert != "")
	return func() { stopServer(g, drainTimeout) }, nil
}

func loadRules(path string) (*rules.Ruleset, time.Time, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return nil, time.Time{}, err
	}
	src, err := os.ReadFile(path)
	if err != nil {
		return nil, time.Time{}, err
	}
	rs, err := rules.Parse(string(src))
	if err != nil {
		return nil, time.Time{}, err
	}
	return rs, fi.ModTime(), nil
}

// serveWeb runs the browser transports. They hold no authority of their own:
// every request becomes a gRPC call on the client endpoint carrying the
// caller's ID token, so rules and authentication are exactly the SDKs'.
func serveWeb(log *slog.Logger, addr, clientAddr string, clientTLS bool, origins string, behindProxy bool, limiter *limit.Limiter) (func(), error) {
	if err := requireLoopback(addr); err != nil && !behindProxy {
		return nil, fmt.Errorf("-client-web-listen speaks plain HTTP; keep it on loopback behind a TLS proxy: %w", err)
	}
	if clientTLS {
		return nil, fmt.Errorf("-client-web-listen forwards over loopback and needs a plain -client-listen (terminate TLS in the proxy)")
	}
	var list []string
	for _, o := range strings.Split(origins, ",") {
		if o = strings.TrimSpace(o); o != "" {
			list = append(list, o)
		}
	}
	if len(list) == 0 {
		return nil, fmt.Errorf("-client-web-origins is empty: no browser could call it")
	}
	conn, err := grpc.NewClient(localAddr(clientAddr), grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithDefaultCallOptions(grpc.MaxCallRecvMsgSize(math.MaxInt32)))
	if err != nil {
		return nil, err
	}
	srv := &http.Server{
		Addr:              addr,
		Handler:           web.Handler(firestorepb.NewFirestoreClient(conn), web.Options{Origins: list, Log: log, Limiter: limiter}),
		ReadHeaderTimeout: 10 * time.Second,
	}
	lis, err := net.Listen("tcp", addr)
	if err != nil {
		conn.Close()
		return nil, err
	}
	go func() {
		if err := srv.Serve(lis); err != nil && err != http.ErrServerClosed {
			log.Error("browser transports", "err", err)
		}
	}()
	log.Info("browser transports serving", "addr", lis.Addr().String(), "forward_to", clientAddr, "origins", list)
	return func() { srv.Close(); conn.Close() }, nil
}
