package main

import (
	"bytes"
	"crypto/subtle"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

//go:embed panel.html
var pageHTML []byte

// Placeholders in panel.html, replaced with the process's token and this
// computer's addresses (WordPress, preview; see siteConfig).
const (
	tokenPlaceholder   = "__OLAMUNDO_TOKEN__"
	wpPlaceholder      = "__OLAMUNDO_WP__"
	previewPlaceholder = "__OLAMUNDO_PREVIEW__"
)

// The actions the page may ask for; nothing else from the browser reaches
// a command. Starting and stopping WordPress is not one of them: on one it
// runs all the time (make start/stop is the owner's).
var actions = map[string]bool{"save": true, "preview": true, "publish": true}

type server struct {
	hosts   map[string]bool // accepted Host headers
	origins map[string]bool // accepted Origin headers
	token   string
	page    []byte
	run     *runner
	acts    *panelActions
}

func newServer(port int, token string, run *runner, cfg siteConfig) *server {
	s := &server{hosts: map[string]bool{}, origins: map[string]bool{}, token: token, run: run, acts: newActions(run, cfg)}
	for _, h := range []string{cfg.host, "127.0.0.1", "localhost"} {
		hp := fmt.Sprintf("%s:%d", h, port)
		s.hosts[hp] = true
		s.origins["http://"+hp] = true
	}
	// Behind the HTTPS proxy the browser sends the bare name (port 443).
	if ph := cfg.panelHost(); ph != "" {
		s.hosts[ph] = true
		s.origins["https://"+ph] = true
	}
	page := bytes.ReplaceAll(pageHTML, []byte(tokenPlaceholder), []byte(token))
	page = bytes.ReplaceAll(page, []byte(wpPlaceholder), []byte(cfg.wpURL()))
	s.page = bytes.ReplaceAll(page, []byte(previewPlaceholder), []byte(cfg.previewURL()))
	return s
}

func (s *server) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", s.handlePage)
	mux.HandleFunc("GET /api/state", s.handleState)
	mux.HandleFunc("GET /api/events", s.handleEvents)
	mux.HandleFunc("GET /api/log", s.handleLog)
	mux.HandleFunc("POST /api/action/{name}", s.handleAction)
	return s.guard(mux)
}

// guard rejects requests that didn't come from this panel's own page:
//   - Host must be WP_HOST:port, 127.0.0.1:port, localhost:port or, with
//     PROXY_DOMAIN, panel.<PROXY_DOMAIN> (through the HTTPS proxy), so a site
//     that points its own name at the panel's address (DNS rebinding) can't
//     read the page or the API (so the bare IP of one is refused too);
//   - anything but GET must carry the token and, when the browser sends one,
//     this panel's Origin (cross-site request forgery).
func (s *server) guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.hosts[r.Host] {
			http.Error(w, "zły adres", http.StatusForbidden)
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			if o := r.Header.Get("Origin"); o != "" && !s.origins[o] {
				http.Error(w, "zła strona", http.StatusForbidden)
				return
			}
			if subtle.ConstantTimeCompare([]byte(r.Header.Get("X-Olamundo-Token")), []byte(s.token)) != 1 {
				http.Error(w, "brak tokenu", http.StatusForbidden)
				return
			}
		}
		h := w.Header()
		h.Set("Cache-Control", "no-store")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		// Inline CSS and JS only (one file); no framing, no other origins.
		h.Set("Content-Security-Policy", "default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; "+
			"connect-src 'self'; img-src 'self' data:; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
		next.ServeHTTP(w, r)
	})
}

func (s *server) handlePage(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Write(s.page) //nolint:errcheck
}

// state is what the page renders; see panel.html.
type state struct {
	WP       string    `json:"wp"`   // off | running | unknown (wpstate.go)
	Busy     *string   `json:"busy"` // the running action, or null
	Progress *progress `json:"progress"`
	Result   *result   `json:"result"`
}

type progress struct {
	Kind  string `json:"kind"` // pct | count | spin
	Value int    `json:"value"`
	Title string `json:"title"`
	Sub   string `json:"sub,omitempty"`
	Note  string `json:"note,omitempty"`
}

type result struct {
	Kind     string `json:"kind"` // ok | warn | err
	Title    string `json:"title"`
	Text     string `json:"text,omitempty"`
	URL      string `json:"url,omitempty"`
	URLLabel string `json:"urlLabel,omitempty"`
}

func (s *server) handleState(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.run.state())
}

// handleEvents streams Server-Sent Events: "log" (the log so far, then each
// new line) and "state" (now, then on every change).
func (s *server) handleEvents(w http.ResponseWriter, r *http.Request) {
	fl, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "brak strumienia", http.StatusInternalServerError)
		return
	}
	sb, history, cancel := s.run.subscribe()
	defer cancel()
	w.Header().Set("Content-Type", "text/event-stream")
	for _, l := range history {
		writeEvent(w, event{"log", l})
	}
	writeEvent(w, event{"state", s.run.state()})
	fl.Flush()
	ping := time.NewTicker(25 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case l := <-sb.logs:
			// Whatever else is queued goes in the same write.
			writeLog(w, l)
			for more := true; more; {
				select {
				case l = <-sb.logs:
					writeLog(w, l)
				default:
					more = false
				}
			}
			fl.Flush()
		case <-sb.wake:
			writeEvent(w, event{"state", s.run.state()})
			fl.Flush()
		case <-ping.C:
			fmt.Fprint(w, ": ping\n\n")
			fl.Flush()
		}
	}
}

// writeLog sends a log line, or "clear" for clearLog.
func writeLog(w io.Writer, l string) {
	if l == clearLog {
		writeEvent(w, event{"clear", nil})
		return
	}
	writeEvent(w, event{"log", l})
}

// writeEvent writes one SSE event; the data is always one line of JSON.
func writeEvent(w io.Writer, e event) {
	b, _ := json.Marshal(e.data)
	fmt.Fprintf(w, "event: %s\ndata: %s\n\n", e.kind, b)
}

// handleLog is the whole log of the last action, for "Kopiuj logi" (the
// page itself keeps only the last lines).
func (s *server) handleLog(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	io.WriteString(w, strings.Join(s.run.actionLog(), "\n")) //nolint:errcheck
}

func (s *server) handleAction(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if !actions[name] {
		http.NotFound(w, r)
		return
	}
	// Busy first, also for an action that doesn't exist yet; the runner
	// checks again when it starts (two clicks at once).
	err := errBusy
	if s.run.state().Busy == nil {
		err = s.acts.do(name)
	}
	switch {
	case err == nil:
		writeJSON(w, http.StatusAccepted, map[string]string{})
	case errors.Is(err, errBusy):
		writeJSON(w, http.StatusConflict, map[string]string{"error": "Poczekaj, aż skończy się poprzednia akcja."})
	case errors.As(err, new(stateError)):
		writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
	case errors.Is(err, errUnknown):
		http.NotFound(w, r)
	default:
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
	}
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v) //nolint:errcheck
}
