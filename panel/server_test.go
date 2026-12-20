package main

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"
)

const testPort = 8090

// testCfg is one: WordPress at olamundo.home.arpa, ports on all interfaces.
var testCfg = siteConfig{host: "olamundo.home.arpa", bind: "0.0.0.0"}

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

func TestPageHasTokenAndAddresses(t *testing.T) {
	s := newServer(testPort, "tok123", newRunner(".", nil), testCfg)
	for _, p := range []string{tokenPlaceholder, wpPlaceholder, previewPlaceholder} {
		if bytes.Contains(s.page, []byte(p)) {
			t.Errorf("page still has %s", p)
		}
	}
	for _, want := range []string{"tok123", `href="http://olamundo.home.arpa:8000/wp-admin/"`,
		"'http://olamundo.home.arpa:8000/'", "'http://olamundo.home.arpa:8081/'"} {
		if !bytes.Contains(s.page, []byte(want)) {
			t.Errorf("page lacks %s", want)
		}
	}
	if bytes.Contains(s.page, []byte("localhost:8000")) || bytes.Contains(s.page, []byte("localhost:8081")) {
		t.Error("page still names localhost")
	}
	// The removed actions have no buttons.
	for _, gone := range []string{`data-action="start"`, `data-action="end"`, "Zacznij pracę", "Zakończ pracę"} {
		if bytes.Contains(s.page, []byte(gone)) {
			t.Errorf("page still has %s", gone)
		}
	}
	rec := do(t, s, "GET", "/", "olamundo.home.arpa:8090", nil)
	if rec.Code != 200 {
		t.Fatalf("GET / = %d", rec.Code)
	}
	if rec.Header().Get("Content-Security-Policy") == "" {
		t.Error("no CSP header")
	}
}

func TestGuard(t *testing.T) {
	s := newServer(testPort, "tok123", newRunner(".", nil), testCfg)
	good := map[string]string{"X-Olamundo-Token": "tok123", "Origin": "http://olamundo.home.arpa:8090"}
	cases := []struct {
		name   string
		method string
		path   string
		host   string
		hdr    map[string]string
		want   int
	}{
		{"page via WP_HOST", "GET", "/", "olamundo.home.arpa:8090", nil, 200},
		{"page via 127.0.0.1", "GET", "/", "127.0.0.1:8090", nil, 200},
		{"page via localhost", "GET", "/", "localhost:8090", nil, 200},
		{"bare IP of one", "GET", "/", "10.13.60.20:8090", nil, 403},
		{"rebinding host", "GET", "/", "evil.example:8090", nil, 403},
		{"WP_HOST without port", "GET", "/", "olamundo.home.arpa", nil, 403},
		{"other port", "GET", "/api/state", "olamundo.home.arpa:9999", nil, 403},
		{"state", "GET", "/api/state", "olamundo.home.arpa:8090", nil, 200},
		{"action without token", "POST", "/api/action/save", "olamundo.home.arpa:8090", nil, 403},
		{"action wrong token", "POST", "/api/action/save", "olamundo.home.arpa:8090", map[string]string{"X-Olamundo-Token": "nope"}, 403},
		{"action foreign origin", "POST", "/api/action/save", "olamundo.home.arpa:8090",
			map[string]string{"X-Olamundo-Token": "tok123", "Origin": "https://evil.example"}, 403},
		{"origin of the bare IP", "POST", "/api/action/save", "olamundo.home.arpa:8090",
			map[string]string{"X-Olamundo-Token": "tok123", "Origin": "http://10.13.60.20:8090"}, 403},
		{"removed action start", "POST", "/api/action/start", "olamundo.home.arpa:8090", good, 404},
		{"removed action end", "POST", "/api/action/end", "olamundo.home.arpa:8090", good, 404},
		{"unknown action", "POST", "/api/action/rm", "olamundo.home.arpa:8090", good, 404},
		{"unknown path", "GET", "/etc/passwd", "olamundo.home.arpa:8090", nil, 404},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := do(t, s, c.method, c.path, c.host, c.hdr).Code; got != c.want {
				t.Errorf("%s %s (Host %s) = %d, want %d", c.method, c.path, c.host, got, c.want)
			}
		})
	}
}

// With the right token (and this panel's Origin under any of its names, or
// none), an action is accepted.
func TestActionAccepted(t *testing.T) {
	for _, hdr := range []map[string]string{
		{"X-Olamundo-Token": "tok123", "Origin": "http://olamundo.home.arpa:8090"},
		{"X-Olamundo-Token": "tok123", "Origin": "http://127.0.0.1:8090"},
		{"X-Olamundo-Token": "tok123"},
	} {
		f := &fakeExec{}
		run := newRunner(".", f.run)
		run.wp = "running"
		s := newServer(testPort, "tok123", run, testCfg)
		if got := do(t, s, "POST", "/api/action/save", "olamundo.home.arpa:8090", hdr).Code; got != http.StatusAccepted {
			t.Fatalf("headers %v: %d, want 202", hdr, got)
		}
		waitIdle(t, run)
	}
}

// WordPress off: the action is refused with a message for the author.
func TestActionWhileWordPressOff(t *testing.T) {
	f := &fakeExec{}
	run := newRunner(".", f.run)
	run.wp = "off"
	s := newServer(testPort, "tok123", run, testCfg)
	rec := do(t, s, "POST", "/api/action/publish", "olamundo.home.arpa:8090", map[string]string{"X-Olamundo-Token": "tok123"})
	if rec.Code != http.StatusConflict || !bytes.Contains(rec.Body.Bytes(), []byte("administratorowi")) || len(f.ran) != 0 {
		t.Fatalf("code %d, body %s, ran %v", rec.Code, rec.Body.String(), f.ran)
	}
}
