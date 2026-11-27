package main

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"
)

const testPort = 8090

func do(t *testing.T, s *server, method, path, host string, hdr map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, nil)
	req.Host = host
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	s.routes().ServeHTTP(rec, req)
	return rec
}

func TestPageHasToken(t *testing.T) {
	s := newServer(testPort, "tok123", newRunner(".", nil))
	if bytes.Contains(s.page, []byte(tokenPlaceholder)) || !bytes.Contains(s.page, []byte("tok123")) {
		t.Fatal("page still has the placeholder or lacks the token")
	}
	rec := do(t, s, "GET", "/", "127.0.0.1:8090", nil)
	if rec.Code != 200 {
		t.Fatalf("GET / = %d", rec.Code)
	}
	if rec.Header().Get("Content-Security-Policy") == "" {
		t.Error("no CSP header")
	}
}

func TestGuard(t *testing.T) {
	s := newServer(testPort, "tok123", newRunner(".", nil))
	good := map[string]string{"X-Olamundo-Token": "tok123", "Origin": "http://127.0.0.1:8090"}
	cases := []struct {
		name   string
		method string
		path   string
		host   string
		hdr    map[string]string
		want   int
	}{
		{"page", "GET", "/", "127.0.0.1:8090", nil, 200},
		{"page via localhost", "GET", "/", "localhost:8090", nil, 200},
		{"rebinding host", "GET", "/", "evil.example:8090", nil, 403},
		{"other port", "GET", "/api/state", "127.0.0.1:9999", nil, 403},
		{"state", "GET", "/api/state", "127.0.0.1:8090", nil, 200},
		{"action without token", "POST", "/api/action/start", "127.0.0.1:8090", nil, 403},
		{"action wrong token", "POST", "/api/action/start", "127.0.0.1:8090", map[string]string{"X-Olamundo-Token": "nope"}, 403},
		{"action foreign origin", "POST", "/api/action/start", "127.0.0.1:8090",
			map[string]string{"X-Olamundo-Token": "tok123", "Origin": "https://evil.example"}, 403},
		{"unknown action", "POST", "/api/action/rm", "127.0.0.1:8090", good, 404},
		{"unknown path", "GET", "/etc/passwd", "127.0.0.1:8090", nil, 404},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := do(t, s, c.method, c.path, c.host, c.hdr).Code; got != c.want {
				t.Errorf("%s %s (Host %s) = %d, want %d", c.method, c.path, c.host, got, c.want)
			}
		})
	}
}

// With the right token (and Origin, or none), an action is accepted.
func TestActionAccepted(t *testing.T) {
	for _, hdr := range []map[string]string{
		{"X-Olamundo-Token": "tok123", "Origin": "http://127.0.0.1:8090"},
		{"X-Olamundo-Token": "tok123"},
	} {
		f := &fakeExec{}
		run := newRunner(".", f.run)
		run.wp = "running"
		s := newServer(testPort, "tok123", run)
		if got := do(t, s, "POST", "/api/action/save", "127.0.0.1:8090", hdr).Code; got != http.StatusAccepted {
			t.Fatalf("headers %v: %d, want 202", hdr, got)
		}
		waitIdle(t, run)
	}
}
