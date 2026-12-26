package main

import (
	"context"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"cloud.google.com/go/firestore"
	apiv1 "cloud.google.com/go/firestore/apiv1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"

	"github.com/omelas-tech/kor/internal/pgtest"
	"github.com/omelas-tech/kor/internal/rpc"
	"github.com/omelas-tech/kor/internal/store"
)

func TestMain(m *testing.M) { pgtest.Main(m) }

// newKord serves an empty database and returns its address.
func newKord(t *testing.T) string {
	t.Helper()
	st, err := store.Open(context.Background(), pgtest.DSN(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(st.Close)
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	g := grpc.NewServer(rpc.ServerOptions(slog.Default())...)
	rpc.New(st).Register(g)
	go func() { _ = g.Serve(lis) }()
	t.Cleanup(g.Stop)
	return lis.Addr().String()
}

func sdk(t *testing.T, addr string) *firestore.Client {
	t.Helper()
	t.Setenv("FIRESTORE_EMULATOR_HOST", addr)
	c, err := firestore.NewClient(context.Background(), "p")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

// TestWholeDatabaseBothWays copies a database into Kor twice, with changes and
// deletes in between, and back.
func TestWholeDatabaseBothWays(t *testing.T) {
	ctx := context.Background()
	googleAddr, korAddr := newKord(t), newKord(t)
	google, kor := sdk(t, googleAddr), sdk(t, korAddr)

	set := func(c *firestore.Client, path string, v any) {
		t.Helper()
		if _, err := c.Doc(path).Set(ctx, map[string]any{"v": v}); err != nil {
			t.Fatal(err)
		}
	}
	remove := func(c *firestore.Client, path string) {
		t.Helper()
		if _, err := c.Doc(path).Delete(ctx); err != nil {
			t.Fatal(err)
		}
	}
	get := func(c *firestore.Client, path string) *firestore.DocumentSnapshot {
		t.Helper()
		snaps, err := c.GetAll(ctx, []*firestore.DocumentRef{c.Doc(path)})
		if err != nil {
			t.Fatal(err)
		}
		return snaps[0]
	}

	f := allFlags{copyFlags: copyFlags{project: "p", database: "(default)", korAddr: korAddr}, prune: true,
		stateFile: filepath.Join(t.TempDir(), "state")}
	raw := func(addr string) *apiv1.Client {
		c := rawKor(ctx, allFlags{copyFlags: copyFlags{korAddr: addr}})
		t.Cleanup(func() { c.Close() })
		return c
	}
	googleRaw, korRaw := raw(googleAddr), raw(korAddr)
	keep := metadata.AppendToOutgoingContext(ctx, rpc.KeepTimesHeader, "1")
	in := func() { copyAll(keep, f, googleRaw, korRaw, true) }
	out := func() { copyAll(ctx, f, korRaw, googleRaw, false) }

	set(google, "a/1", 1)
	time.Sleep(2 * time.Millisecond)
	set(google, "a/1", 2) // update time differs from create time
	set(google, "a/missing/deep/1", 1)
	set(google, "b/gone", 1)
	big := string(make([]byte, 0))
	for range 40 {
		big += "0123456789012345678901234567890123456789"
	}
	for i := range 700 { // more than two pages
		set(google, "many/"+time.Unix(int64(i), 0).UTC().Format("150405"), big)
	}
	in()
	remove(google, "b/gone")
	set(google, "a/1", 3)
	set(google, "a/2", 1)
	in() // the state file of the finished run must not stop this one
	if _, err := os.Stat(f.stateFile); !os.IsNotExist(err) {
		t.Errorf("state file left behind: %v", err)
	}

	for _, p := range []string{"a/1", "a/2", "a/missing/deep/1", "many/000000", "many/001139"} {
		g, k := get(google, p), get(kor, p)
		if !k.Exists() || g.Data()["v"] != k.Data()["v"] {
			t.Errorf("%s: %v, want %v", p, k.Data(), g.Data())
		} else if !g.CreateTime.Equal(k.CreateTime) || !g.UpdateTime.Equal(k.UpdateTime) {
			t.Errorf("%s: times %v %v, want %v %v", p, k.CreateTime, k.UpdateTime, g.CreateTime, g.UpdateTime)
		}
	}
	if get(kor, "b/gone").Exists() {
		t.Error("b/gone survived")
	}

	// Life goes on in Kor, then back.
	set(kor, "a/1", 4)
	set(kor, "c/new", 1)
	remove(kor, "a/2")
	untouched := get(google, "many/000000").UpdateTime
	dry := f
	dry.dryRun = true
	copyAll(ctx, dry, korRaw, googleRaw, false)
	if !get(google, "a/2").Exists() || get(google, "c/new").Exists() {
		t.Error("the dry run wrote")
	}
	out()
	if get(google, "a/1").Data()["v"] != int64(4) || !get(google, "c/new").Exists() || get(google, "a/2").Exists() {
		t.Error("the changes did not make it back")
	}
	if !get(google, "many/000000").UpdateTime.Equal(untouched) {
		t.Error("an unchanged document was written again")
	}
}

func TestConnectWithPoolSettings(t *testing.T) {
	dsn := pgtest.DSN(t)
	sep := "?"
	if strings.Contains(dsn, "?") {
		sep = "&"
	}
	conn, err := pgConnect(context.Background(), dsn+sep+"pool_max_conns=20")
	if err != nil {
		t.Fatal(err)
	}
	conn.Close(context.Background())
}
