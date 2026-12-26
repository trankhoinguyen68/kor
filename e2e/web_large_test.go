package e2e

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	pb "cloud.google.com/go/firestore/apiv1/firestorepb"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	"github.com/omelas-tech/kor/internal/web"
)

// A 2 MB document of Vietnamese text from a browser: as REST JSON, and on the
// WebChannel write stream, where URL encoding makes it three times larger.
func TestLargeDocumentFromTheWeb(t *testing.T) {
	startKord(t)
	client := newClient(t)
	conn, err := grpc.NewClient(os.Getenv("FIRESTORE_EMULATOR_HOST"), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	srv := httptest.NewServer(web.Handler(pb.NewFirestoreClient(conn), web.Options{Origins: []string{"*"}}))
	defer srv.Close()

	const db = "projects/kor-e2e/databases/(default)"
	text := strings.Repeat("đơn hàng ", 170_000)
	set := func(id, s string) map[string]any {
		return map[string]any{"update": map[string]any{"name": db + "/documents/big/" + id,
			"fields": map[string]any{"t": map[string]any{"stringValue": s}}}}
	}
	post := func(path, contentType, body string) (int, string) {
		t.Helper()
		res, err := http.Post(srv.URL+path, contentType, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(b[:min(len(b), 300)])
	}
	stored := func(id string) bool {
		snap, _ := client.Doc("big/" + id).Get(context.Background())
		return snap.Exists() && snap.Data()["t"] == text
	}

	body, _ := json.Marshal(map[string]any{"writes": []any{set("rest", text)}})
	if code, msg := post("/v1/"+db+"/documents:commit", "application/json", string(body)); code != 200 || !stored("rest") {
		t.Errorf("REST commit: %d %s", code, msg)
	}
	if code, msg := post("/v1/"+db+"/documents:commit", "application/json", strings.Repeat(" ", 49<<20)); code != 400 || !strings.Contains(msg, "larger than") {
		t.Errorf("an endless body: %d %s", code, msg)
	}

	hello, _ := json.Marshal(map[string]any{"database": db})
	batch, _ := json.Marshal(map[string]any{"writes": []any{set("chan1", text), set("chan2", text), set("chan3", text)}})
	form := url.Values{"count": {"2"}, "ofs": {"0"}, "req0___data__": {string(hello)}, "req1___data__": {string(batch)}}.Encode()
	if len(form) < 10<<20 {
		t.Fatalf("the form is only %d bytes", len(form))
	}
	if code, msg := post("/google.firestore.v1.Firestore/Write/channel?VER=8&RID=1", "application/x-www-form-urlencoded", form); code != 200 {
		t.Fatalf("WebChannel: %d %s", code, msg)
	}
	for deadline := time.Now().Add(20 * time.Second); !stored("chan1") || !stored("chan3"); time.Sleep(100 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the WebChannel write never arrived")
		}
	}
}
