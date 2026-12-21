package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeExec records the commands, prints two lines per command, and fails the
// command whose first argument is in fail. Commands wait on gate when set.
type fakeExec struct {
	mu   sync.Mutex
	ran  [][]string
	fail string
	gate chan struct{}
}

func (f *fakeExec) run(_ context.Context, _ string, args []string, line func(string)) error {
	f.mu.Lock()
	f.ran = append(f.ran, args)
	f.mu.Unlock()
	if f.gate != nil {
		<-f.gate
	}
	line("out " + args[0])
	line("more " + args[0])
	if args[0] == f.fail {
		return errors.New("exit status 1")
	}
	return nil
}

func waitIdle(t *testing.T, r *runner) state {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if s := r.state(); s.Busy == nil {
			return s
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("action did not finish")
	return state{}
}

var threeSteps = []step{{title: "Jeden…", args: []string{"a"}}, {title: "Dwa…", args: []string{"b"}}, {title: "Trzy…", args: []string{"c"}}}

func finishWith(err error, failed int) *result {
	if err != nil {
		return &result{Kind: "err", Title: "padł krok", Text: threeSteps[failed].title}
	}
	return &result{Kind: "ok", Title: "ok"}
}

func TestRunnerRunsAllSteps(t *testing.T) {
	f := &fakeExec{}
	r := newRunner(".", f.run)
	if err := r.start("save", threeSteps, finishWith); err != nil {
		t.Fatal(err)
	}
	s := waitIdle(t, r)
	if len(f.ran) != 3 || s.Result == nil || s.Result.Kind != "ok" {
		t.Fatalf("ran %v, result %+v", f.ran, s.Result)
	}
	// Each step: its title, then its two output lines.
	if len(r.log) != 9 || !strings.HasSuffix(r.log[0], "== Jeden…") || !strings.HasSuffix(r.log[2], "more a") {
		t.Fatalf("log = %q", r.log)
	}
}

func TestRunnerStopsAtFailure(t *testing.T) {
	f := &fakeExec{fail: "b"}
	r := newRunner(".", f.run)
	r.start("publish", threeSteps, finishWith) //nolint:errcheck
	s := waitIdle(t, r)
	if len(f.ran) != 2 {
		t.Fatalf("ran %v; the step after the failure must not run", f.ran)
	}
	if s.Result.Kind != "err" || s.Result.Text != "Dwa…" {
		t.Fatalf("result %+v", s.Result)
	}
}

func TestRunnerOneActionAtATime(t *testing.T) {
	f := &fakeExec{gate: make(chan struct{})}
	r := newRunner(".", f.run)
	if err := r.start("publish", threeSteps, finishWith); err != nil {
		t.Fatal(err)
	}
	if err := r.start("save", threeSteps, finishWith); !errors.Is(err, errBusy) {
		t.Fatalf("second action: err = %v, want errBusy", err)
	}
	if s := r.state(); s.Busy == nil || *s.Busy != "publish" {
		t.Fatalf("while publishing: %+v", s)
	}
	close(f.gate)
	waitIdle(t, r)
	if err := r.start("save", threeSteps, finishWith); err != nil {
		t.Fatalf("after the first finished: %v", err)
	}
	waitIdle(t, r)
}

func TestRunnerLogIsCapped(t *testing.T) {
	r := newRunner(".", nil)
	for i := 0; i < maxLog+50; i++ {
		r.addLog("x")
	}
	if len(r.log) != maxLog {
		t.Fatalf("log has %d lines", len(r.log))
	}
}

func TestBusyActionIsRefused(t *testing.T) {
	f := &fakeExec{gate: make(chan struct{})}
	r := newRunner(".", f.run)
	r.start("publish", threeSteps, finishWith) //nolint:errcheck
	defer func() { close(f.gate); waitIdle(t, r) }()
	s := newServer(testPort, "tok123", r, testCfg)
	rec := do(t, s, "POST", "/api/action/save", "127.0.0.1:8090", map[string]string{"X-Olamundo-Token": "tok123"})
	if rec.Code != 409 {
		t.Fatalf("action while busy = %d, want 409", rec.Code)
	}
}

func TestEventsReplayLogAndState(t *testing.T) {
	r := newRunner(".", nil)
	r.addLog("earlier line")
	s := newServer(testPort, "tok123", r, testCfg)
	srv := httptest.NewServer(s.routes())
	defer srv.Close()
	req := httptest.NewRequest("GET", srv.URL+"/api/events", nil)
	req.RequestURI = ""
	req.Host = "127.0.0.1:8090"
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	resp, err := srv.Client().Do(req.WithContext(ctx))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	sc := bufio.NewScanner(resp.Body)
	var got []string
	for sc.Scan() && len(got) < 4 {
		if l := sc.Text(); l != "" {
			got = append(got, l)
		}
	}
	want := []string{"event: log", "earlier line", "event: state", `"wp":"unknown"`}
	for i, w := range want {
		if i >= len(got) || !strings.Contains(got[i], w) {
			t.Fatalf("events = %q, want lines containing %q", got, want)
		}
	}
}

func TestScanLines(t *testing.T) {
	sc := bufio.NewScanner(bytes.NewReader([]byte("a\nb\r\nc 10%\rc 50%\rd")))
	sc.Split(scanLines)
	var got []string
	for sc.Scan() {
		got = append(got, sc.Text())
	}
	if strings.Join(got, "|") != "a|b|c 10%|c 50%|d" {
		t.Fatalf("lines = %q", got)
	}
}

// A page that doesn't read while thousands of lines arrive (a crawl) still
// gets the state change that follows them.
func TestStateIsNeverDropped(t *testing.T) {
	r := newRunner(".", nil)
	sb, _, cancel := r.subscribe()
	defer cancel()
	for i := 0; i < 5000; i++ {
		r.addLog("[INFO] Saved page")
	}
	r.setWP("running")
	select {
	case <-sb.wake:
	default:
		t.Fatal("state change lost behind the log lines")
	}
	if r.state().WP != "running" {
		t.Fatal("state not updated")
	}
}

// Right after an action, the state is probed again: the page must not show
// the buttons (or the message) of the state before it.
func TestStateProbedAfterAction(t *testing.T) {
	f := &fakeExec{}
	r := newRunner(".", f.run)
	r.wp = "off"
	r.probe = func(context.Context) string { return "running" }
	r.start("save", threeSteps, finishWith) //nolint:errcheck
	if s := waitIdle(t, r); s.WP != "running" {
		t.Fatalf("after the action wp = %s", s.WP)
	}
}

// "Kopiuj logi" gets the whole last action, not just the last 500 lines.
func TestActionLogIsWhole(t *testing.T) {
	r := newRunner(".", func(_ context.Context, _ string, _ []string, line func(string)) error {
		for i := 0; i < 2000; i++ {
			line("[INFO] Saved asset")
		}
		return nil
	})
	r.start("publish", threeSteps[:1], finishWith) //nolint:errcheck
	waitIdle(t, r)
	if got := len(r.actionLog()); got != 2001 { // the step title + 2000 lines
		t.Fatalf("action log has %d lines", got)
	}
	if len(r.log) != maxLog {
		t.Fatalf("recent log has %d lines", len(r.log))
	}
}

// Each action starts with an empty log, and connected pages are told to
// empty theirs before its first line.
func TestActionClearsLog(t *testing.T) {
	r := newRunner(".", (&fakeExec{}).run)
	r.addLog("from the last action")
	sb, _, cancel := r.subscribe()
	defer cancel()
	r.start("save", threeSteps, finishWith) //nolint:errcheck
	waitIdle(t, r)
	if first := <-sb.logs; first != clearLog {
		t.Fatalf("first event = %q, want clear", first)
	}
	for _, l := range r.log {
		if strings.Contains(l, "from the last action") {
			t.Fatalf("old line kept: %q", r.log)
		}
	}
}

// Docker compose's container states and the make hint never reach the log.
func TestNoiseIsHidden(t *testing.T) {
	r := newRunner(".", nil)
	for _, l := range []string{"Container db Running", "Container db Healthy", "Container olamundo-preview Created",
		"Dalej: make serve (podgląd na tym komputerze), potem make publish", "Container db Error response", "kept"} {
		r.addLog(l)
	}
	if len(r.log) != 2 || !strings.HasSuffix(r.log[0], "Container db Error response") || !strings.HasSuffix(r.log[1], "kept") {
		t.Fatalf("log = %q", r.log)
	}
}
