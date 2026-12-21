package main

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"
)

// testActions: actions on one (testCfg) with a fake Docker, WordPress
// running, engine up.
func testActions(f *fakeExec) *panelActions {
	a := newActions(newRunner(".", f.run), testCfg)
	a.run.wp = "running"
	a.engineUp = func(context.Context) bool { return true }
	a.background = func(_ string, args []string, _ func(string)) (<-chan error, error) {
		f.mu.Lock()
		f.ran = append(f.ran, append([]string{"BG"}, args...))
		f.mu.Unlock()
		return make(chan error), nil
	}
	a.waitURL = func(context.Context, string, <-chan error) error { return nil }
	a.answers = func(string) bool { return false }
	return a
}

func cmds(f *fakeExec) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var got []string
	for _, args := range f.ran {
		got = append(got, strings.Join(args, " "))
	}
	return strings.Join(got, "\n")
}

// failingExec runs f but fails the command whose joined args end in suffix,
// after printing out.
func failingExec(f *fakeExec, suffix string, out ...string) execFunc {
	return func(ctx context.Context, dir string, args []string, line func(string)) error {
		err := f.run(ctx, dir, args, line)
		if strings.HasSuffix(strings.Join(args, " "), suffix) {
			for _, l := range out {
				line(l)
			}
			return errors.New("exit status 1")
		}
		return err
	}
}

// Every action needs WordPress running; starting and stopping it are no
// actions of the panel any more.
func TestActionsNeedTheRightState(t *testing.T) {
	for _, c := range []struct {
		wp, action string
		ok         bool
	}{
		{"off", "save", false},
		{"unknown", "save", false},
		{"off", "preview", false},
		{"unknown", "publish", false},
		{"off", "publish", false},
		{"running", "save", true},
		{"running", "preview", true},
		{"running", "publish", true},
	} {
		f := &fakeExec{}
		a := testActions(f)
		a.run.wp = c.wp
		err := a.do(c.action)
		if c.ok != (err == nil) {
			t.Errorf("wp %s, %s: err = %v", c.wp, c.action, err)
		}
		if err != nil && !errors.As(err, new(stateError)) {
			t.Errorf("wp %s, %s: err %v is not a stateError", c.wp, c.action, err)
		}
		if err == nil {
			waitIdle(t, a.run)
		} else if len(f.ran) != 0 {
			t.Errorf("wp %s, %s: refused but ran %v", c.wp, c.action, f.ran)
		}
	}
}

func TestSave(t *testing.T) {
	f := &fakeExec{}
	a := testActions(f)
	if err := a.do("save"); err != nil {
		t.Fatal(err)
	}
	s := waitIdle(t, a.run)
	if cmds(f) != "compose run --rm -e RESTIC_PROGRESS_FPS=1 -T --build tools snapshot" || s.Result.Kind != "ok" {
		t.Fatalf("ran %v, result %+v", f.ran, s.Result)
	}
	f = &fakeExec{fail: "compose"}
	a = testActions(f)
	a.do("save") //nolint:errcheck
	if s := waitIdle(t, a.run); s.Result.Kind != "err" || s.Result.Title != "Nie udało się zrobić backupu" {
		t.Fatalf("failed save: result %+v", s.Result)
	}
}

// The backup went through, only the retention after it failed: the work is
// saved, so it is a warning.
func TestPruneFailureIsAWarning(t *testing.T) {
	f := &fakeExec{}
	a := testActions(f)
	a.run.exec = failingExec(f, "tools snapshot", "== Retencja", "Fatal: unable to create lock")
	a.do("save") //nolint:errcheck
	s := waitIdle(t, a.run)
	if cmds(f) != "compose run --rm -e RESTIC_PROGRESS_FPS=1 -T --build tools snapshot" || s.Result.Kind != "warn" ||
		!strings.Contains(s.Result.Text, "Stare backupy") {
		t.Fatalf("ran:\n%s\nresult %+v", cmds(f), s.Result)
	}
}

func TestPreviewThenNextActionStopsIt(t *testing.T) {
	f := &fakeExec{}
	a := testActions(f)
	if err := a.do("preview"); err != nil {
		t.Fatal(err)
	}
	s := waitIdle(t, a.run)
	want := "compose run --rm -T --build tools crawl\n" +
		"rm -f olamundo-preview\n" +
		"BG compose run --rm -T --name olamundo-preview -p 0.0.0.0:8081:8081 tools serve"
	if cmds(f) != want || s.Result.Kind != "ok" || s.Result.URL != "http://olamundo.home.arpa:8081/" || !a.previewOn.Load() {
		t.Fatalf("commands:\n%s\nresult %+v, previewOn %v", cmds(f), s.Result, a.previewOn.Load())
	}
	// The log ends with the address to open.
	if last := a.run.log[len(a.run.log)-1]; !strings.HasSuffix(last, "== Podgląd gotowy: http://olamundo.home.arpa:8081/") {
		t.Fatalf("last log line = %q", last)
	}
	// The next action closes the preview first.
	f.ran = nil
	a.do("save") //nolint:errcheck
	s = waitIdle(t, a.run)
	if cmds(f) != "rm -f olamundo-preview\ncompose run --rm -e RESTIC_PROGRESS_FPS=1 -T --build tools snapshot" || s.Result.Kind != "ok" || a.previewOn.Load() {
		t.Fatalf("after preview, save ran:\n%s\nresult %+v", cmds(f), s.Result)
	}
	// And only once.
	f.ran = nil
	a.do("save") //nolint:errcheck
	waitIdle(t, a.run)
	if cmds(f) != "compose run --rm -e RESTIC_PROGRESS_FPS=1 -T --build tools snapshot" {
		t.Fatalf("second save ran:\n%s", cmds(f))
	}
}

// Docker quit while the preview was on: closing it must not block every
// action (no container runs without Docker); the action itself fails.
func TestPreviewOnButDockerDown(t *testing.T) {
	f := &fakeExec{fail: "compose"}
	a := testActions(f)
	a.previewOn.Store(true)
	a.engineUp = func(context.Context) bool { return false }
	a.do("save") //nolint:errcheck
	if s := waitIdle(t, a.run); s.Result.Title != "Nie udało się zrobić backupu" || a.previewOn.Load() {
		t.Fatalf("result %+v", s.Result)
	}
}

func TestPreviewFailures(t *testing.T) {
	f := &fakeExec{fail: "compose"}
	a := testActions(f)
	a.do("preview") //nolint:errcheck
	s := waitIdle(t, a.run)
	if len(f.ran) != 1 || s.Result.Title != "Nie udało się zrobić kopii strony" || a.previewOn.Load() {
		t.Fatalf("ran %v, result %+v", f.ran, s.Result)
	}
	// Something else already serves port 8081 (e.g. make serve).
	f = &fakeExec{}
	a = testActions(f)
	a.answers = func(string) bool { return true }
	a.do("preview") //nolint:errcheck
	s = waitIdle(t, a.run)
	if s.Result.Title != "Nie udało się uruchomić podglądu" || strings.Contains(cmds(f), "BG") || a.previewOn.Load() {
		t.Fatalf("ran:\n%s\nresult %+v", cmds(f), s.Result)
	}
}

// publishExec is fakeExec plus the output lines a real publish prints.
func publishExec(f *fakeExec, crawlOut, releaseOut string) execFunc {
	return func(ctx context.Context, dir string, args []string, line func(string)) error {
		joined := strings.Join(args, " ")
		if strings.HasSuffix(joined, "tools crawl") && crawlOut != "" {
			for _, l := range strings.Split(crawlOut, "\n") {
				line(l)
			}
		}
		if strings.HasSuffix(joined, "tools release") && releaseOut != "" {
			line(releaseOut)
		}
		return f.run(ctx, dir, args, line)
	}
}

func TestPublish(t *testing.T) {
	f := &fakeExec{}
	a := testActions(f)
	a.run.exec = publishExec(f, "", "Wypuszczono abc1234; Pages buduje olamundo.pl.")
	if err := a.do("publish"); err != nil {
		t.Fatal(err)
	}
	s := waitIdle(t, a.run)
	want := "compose run --rm -e RESTIC_PROGRESS_FPS=1 -T --build tools snapshot\n" +
		"compose run --rm -T --build tools crawl\n" +
		"compose run --rm -T --build tools publish\n" +
		"compose run --rm -T --build tools release"
	if cmds(f) != want || s.Result.Kind != "ok" || s.Result.URL != siteURL || !strings.HasPrefix(s.Result.Title, "Gotowe") {
		t.Fatalf("ran:\n%s\nresult %+v", cmds(f), s.Result)
	}
}

func TestPublishWarningsAndNothingNew(t *testing.T) {
	f := &fakeExec{}
	a := testActions(f)
	a.run.exec = publishExec(f,
		"[WARN] 3 output collision(s); only the first URL was saved for each:\n"+
			"[WARN] 2 link(s) skipped, dead or redirecting to another host (fix them in WordPress, or use -strict to fail):",
		"Wypuszczono abc1234; Pages buduje olamundo.pl.")
	a.do("publish") //nolint:errcheck
	s := waitIdle(t, a.run)
	if s.Result.Kind != "warn" || !strings.HasPrefix(s.Result.Title, "Gotowe") ||
		!strings.Contains(s.Result.Text, "2 linki prowadzą donikąd") || !strings.Contains(s.Result.Text, "3 adresy") {
		t.Fatalf("result %+v", s.Result)
	}

	// Nothing new, but dead links: the title must not say something was sent.
	f = &fakeExec{}
	a = testActions(f)
	a.run.exec = publishExec(f, "[WARN] 1 link(s) skipped, dead", "Nic do wypuszczenia: main = development.")
	a.do("publish") //nolint:errcheck
	s = waitIdle(t, a.run)
	if s.Result.Kind != "warn" || s.Result.Title != "Nic nowego do wysłania" || !strings.Contains(s.Result.Text, "1 link prowadzi") {
		t.Fatalf("result %+v", s.Result)
	}

	f = &fakeExec{}
	a = testActions(f)
	a.run.exec = publishExec(f, "", "Nic do wypuszczenia: main = development.")
	a.do("publish") //nolint:errcheck
	if s := waitIdle(t, a.run); s.Result.Kind != "ok" || s.Result.Title != "Nic nowego do wysłania" {
		t.Fatalf("result %+v", s.Result)
	}
}

func TestPublishFailures(t *testing.T) {
	f := &fakeExec{}
	a := testActions(f)
	a.run.exec = failingExec(f, "tools crawl")
	a.do("publish") //nolint:errcheck
	s := waitIdle(t, a.run)
	if len(f.ran) != 2 || s.Result.Kind != "err" || !strings.Contains(s.Result.Text, "ma backup") {
		t.Fatalf("ran %v, result %+v", f.ran, s.Result)
	}

	// release fails before pushing: the site didn't change.
	f = &fakeExec{}
	a = testActions(f)
	a.run.exec = failingExec(f, "tools release", "BŁĄD: main nie jest przodkiem development")
	a.do("publish") //nolint:errcheck
	if s := waitIdle(t, a.run); !strings.Contains(s.Result.Text, "się nie zmieniła") {
		t.Fatalf("result %+v", s.Result)
	}

	// release fails after "Wypuszczam na": the push may have gone through.
	f = &fakeExec{}
	a = testActions(f)
	a.run.exec = failingExec(f, "tools release", "Wypuszczam na main (olamundo.pl):", "fatal: unable to access")
	a.do("publish") //nolint:errcheck
	if s := waitIdle(t, a.run); !strings.Contains(s.Result.Text, "Nie wiem na pewno") {
		t.Fatalf("result %+v", s.Result)
	}
}

func TestPlural(t *testing.T) {
	for n, want := range map[int]string{1: "link", 2: "linki", 4: "linki", 5: "linków", 12: "linków", 22: "linki", 25: "linków"} {
		if got := plural(n, "link", "linki", "linków"); got != want {
			t.Errorf("plural(%d) = %s, want %s", n, got, want)
		}
	}
}

func TestMeters(t *testing.T) {
	for line, want := range map[string]string{
		"[0:03] 51.00%  51 files/dirs 9.727 MiB, total 102 files/dirs 19.073 MiB": "pct 51 hide",
		"[1:02:03] 7.5%  3 files": "pct 7 hide",
		"[0:01] 100 files 19.073 MiB, total 100 files 19.073 MiB, 0 errors": "spin 0 hide",
		"Summary: Restored 302 files/dirs (57.220 MiB) in 0:00":             "-",
		"== Baza": "-",
	} {
		kind, v, hide, ok := resticMeter(line)
		got := "-"
		if ok {
			got = kind + " " + strconv.Itoa(v)
			if hide {
				got += " hide"
			}
		}
		if got != want {
			t.Errorf("resticMeter(%q) = %s, want %s", line, got, want)
		}
	}
	m := pageMeter()
	m("[INFO] Saved page: http://localhost:8000/ -> index.html")
	m("[INFO] Saved asset: x -> y")
	if kind, v, hide, ok := m("[INFO] Saved page: http://localhost:8000/a/ -> a/index.html"); kind != "count" || v != 2 || hide || !ok {
		t.Errorf("pageMeter: %s %d %v %v", kind, v, hide, ok)
	}
}

func TestPhases(t *testing.T) {
	done := []string{"Backup", "Kopia strony", "Opublikowano"}
	todo := []string{"Backup", "Kopia strony", "Publikacja"}
	if got := phases(1, done, todo); got != "✓ Backup   ● Kopia strony   ○ Publikacja" {
		t.Errorf("phases(1) = %q", got)
	}
}

// The page sees the progress while a step runs: restic's percentage
// (without its status lines in the log) and the crawler's page count.
func TestProgressReachesState(t *testing.T) {
	gate := make(chan struct{})
	seen := make(chan *progress, 10)
	r := newRunner(".", func(_ context.Context, _ string, _ []string, line func(string)) error {
		line("[0:03] 51.00%  51 files/dirs")
		<-gate
		return nil
	})
	r.start("save", []step{{title: "Pobieram…", meter: resticMeter, args: []string{"x"}}}, finishWith) //nolint:errcheck
	for i := 0; i < 200; i++ {
		if p := r.state().Progress; p != nil && p.Kind == "pct" {
			seen <- p
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	close(gate)
	waitIdle(t, r)
	select {
	case p := <-seen:
		if p.Value != 51 || p.Title != "Pobieram…" {
			t.Fatalf("progress %+v", p)
		}
	default:
		t.Fatal("no percentage reached the state")
	}
	for _, l := range r.log {
		if strings.Contains(l, "51.00%") {
			t.Fatalf("status line in the log: %q", l)
		}
	}
}

// A step past its limit is stopped, the tools containers are cleaned up,
// and the message says what happened (restic may have left its lock).
func TestStepTimeout(t *testing.T) {
	f := &fakeExec{}
	a := testActions(f)
	cleaned := 0
	a.run.onTimeout = func(func(string)) { cleaned++ }
	a.run.exec = func(ctx context.Context, _ string, _ []string, _ func(string)) error {
		<-ctx.Done() // hangs until the limit
		return ctx.Err()
	}
	var pruneFailed bool
	save := a.saveStep(&pruneFailed)
	save.timeout = 20 * time.Millisecond
	a.run.start("save", []step{save}, func(err error, _ int) *result { //nolint:errcheck
		return &result{Kind: "err", Title: "x", Text: timeoutText(err)}
	})
	s := waitIdle(t, a.run)
	if cleaned != 1 || !strings.Contains(s.Result.Text, "trwało dłużej niż") || !strings.Contains(s.Result.Text, "pół godziny") {
		t.Fatalf("cleaned %d, result %+v", cleaned, s.Result)
	}
}

func TestMinutes(t *testing.T) {
	if got := minutes(90 * time.Second); got != "1,5 min" {
		t.Errorf("minutes(90s) = %q", got)
	}
	if got := minutes(limitSnapshot); got != "15 min" {
		t.Errorf("minutes(limitSnapshot) = %q", got)
	}
}
