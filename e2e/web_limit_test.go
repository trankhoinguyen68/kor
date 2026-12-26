package e2e

import (
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	pb "cloud.google.com/go/firestore/apiv1/firestorepb"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	"github.com/omelas-tech/kor/internal/limit"
	"github.com/omelas-tech/kor/internal/web"
)

// One address that floods the browser endpoint is refused; others are not.
func TestWebLimitsPerAddress(t *testing.T) {
	startKord(t)
	conn, err := grpc.NewClient(os.Getenv("FIRESTORE_EMULATOR_HOST"), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	srv := httptest.NewServer(web.Handler(pb.NewFirestoreClient(conn), web.Options{Origins: []string{"*"},
		Limiter: &limit.Limiter{Rate: 0.001, Burst: 10, Streams: 2}}))
	defer srv.Close()

	post := func(from, path, body string) int {
		t.Helper()
		req, _ := http.NewRequest("POST", srv.URL+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if from != "" {
			req.Header.Set("X-Forwarded-For", from)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.StatusCode
	}
	open := func(from string) int {
		return post(from, "/google.firestore.v1.Firestore/Listen/channel?VER=8&RID=1", "count=0")
	}
	begin := func(from string) int {
		return post(from, "/v1/projects/kor-e2e/databases/(default)/documents:beginTransaction", "{}")
	}

	if a, b, c := open("203.0.113.1"), open("6.6.6.6, 203.0.113.1"), open("203.0.113.1"); a != 200 || b != 200 || c != 429 {
		t.Errorf("sessions: %d %d %d, want 200 200 429", a, b, c)
	}
	for i := range 7 {
		if code := begin("203.0.113.1"); code != 200 {
			t.Fatalf("request %d: %d", i, code)
		}
	}
	if code := begin("203.0.113.1"); code != 429 {
		t.Errorf("over the limit: %d", code)
	}
	if a, b := begin("203.0.113.2"), begin(""); a != 200 || b != 200 {
		t.Errorf("others: %d %d", a, b)
	}
}
