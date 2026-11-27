package main

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// testActions: actions on a fake Docker, WordPress running, engine up.
func testActions(f *fakeExec, engineErr error) *panelActions {
	a := newActions(newRunner(".", f.run))
	a.run.wp = "running"
	a.startEngine = func(context.Context, func(string)) (bool, error) { return true, engineErr }
	a.stopEngine = func(context.Context, func(string)) error { return nil }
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

// offActions: the same with WordPress stopped (what "Zacznij pracę" needs).
func offActions(f *fakeExec, engineErr error) *panelActions {
	a := testActions(f, engineErr)
	a.run.wp = "off"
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

func TestStartRunsMakeStartsCommands(t *testing.T) {
	f := &fakeExec{}
	a := offActions(f, nil)
	if err := a.do("start"); err != nil {
		t.Fatal(err)
	}
	s := waitIdle(t, a.run)
	want := "compose stop wordpress\n" +
		"compose run --rm -T --build tools-restore start\n" +
		"compose up -d --wait --wait-timeout 300 wordpress"
	if cmds(f) != want {
		t.Fatalf("commands:\n%s\nwant:\n%s", cmds(f), want)
	}
	if s.Result.Kind != "ok" || s.Result.URL != wpAdmin {
		t.Fatalf("result %+v", s.Result)
	}
	if !a.engineStarted.Load() {
		t.Error("engine started by the panel was not recorded")
	}
}

func TestStartFailures(t *testing.T) {
	// Docker doesn't come up: nothing else runs.
	f := &fakeExec{}
	a := offActions(f, errors.New("no docker"))
	a.do("start") //nolint:errcheck
	if s := waitIdle(t, a.run); len(f.ran) != 0 || s.Result.Title != "Nie udało się włączyć Dockera" {
		t.Fatalf("ran %v, result %+v", f.ran, s.Result)
	}
	// The restore fails: WordPress is not started.
	f = &fakeExec{}
	a = offActions(f, nil)
	a.run.exec = failingExec(f, "tools-restore start")
	a.do("start") //nolint:errcheck
	s := waitIdle(t, a.run)
	if len(f.ran) != 2 || s.Result.Title != "Nie udało się pobrać ostatniego zapisu z chmury" {
		t.Fatalf("ran %v, result %+v", f.ran, s.Result)
	}
}

// "Zacznij pracę" restores the snapshot over the local WordPress: refused
// unless WordPress is known to be off. The other actions need it running.
func TestActionsNeedTheRightState(t *testing.T) {
	for _, c := range []struct {
		wp, action string
		ok         bool
	}{
		{"off", "start", true},
		{"running", "start", false},
		{"unknown", "start", false},
		{"off", "save", false},
		{"unknown", "publish", false},
		{"off", "end", false},
		{"running", "save", true},
	} {
		f := &fakeExec{}
		a := testActions(f, nil)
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
	a := testActions(f, nil)
	if err := a.do("save"); err != nil {
		t.Fatal(err)
	}
	s := waitIdle(t, a.run)
	if cmds(f) != "compose run --rm -T --build tools snapshot" || s.Result.Kind != "ok" {
		t.Fatalf("ran %v, result %+v", f.ran, s.Result)
	}
	f = &fakeExec{fail: "compose"}
	a = testActions(f, nil)
	a.do("save") //nolint:errcheck
	if s := waitIdle(t, a.run); s.Result.Kind != "err" || s.Result.Title != "Nie udało się zapisać w chmurze" {
		t.Fatalf("failed save: result %+v", s.Result)
	}
}

// The backup went through, only the retention after it failed: the work is
// saved, so it is a warning, and "Zakończ pracę" goes on to stop WordPress.
func TestPruneFailureIsAWarning(t *testing.T) {
	f := &fakeExec{}
	a := testActions(f, nil)
	a.run.exec = failingExec(f, "tools snapshot", "== Retencja", "Fatal: unable to create lock")
	a.do("end") //nolint:errcheck
	s := waitIdle(t, a.run)
	if cmds(f) != "compose run --rm -T --build tools snapshot\ncompose stop" || s.Result.Kind != "warn" ||
		!strings.Contains(s.Result.Text, "Stare zapisy") {
		t.Fatalf("ran:\n%s\nresult %+v", cmds(f), s.Result)
	}
}

func TestPreviewThenNextActionStopsIt(t *testing.T) {
	f := &fakeExec{}
	a := testActions(f, nil)
	if err := a.do("preview"); err != nil {
		t.Fatal(err)
	}
	s := waitIdle(t, a.run)
	want := "compose run --rm -T --build tools crawl\n" +
		"rm -f olamundo-preview\n" +
		"BG compose run --rm -T --name olamundo-preview -p 127.0.0.1:8081:8081 tools serve"
	if cmds(f) != want || s.Result.Kind != "ok" || s.Result.URL != previewURL || !a.previewOn.Load() {
		t.Fatalf("commands:\n%s\nresult %+v, previewOn %v", cmds(f), s.Result, a.previewOn.Load())
	}
	// The next action closes the preview first.
	f.ran = nil
	a.do("save") //nolint:errcheck
	s = waitIdle(t, a.run)
	if cmds(f) != "rm -f olamundo-preview\ncompose run --rm -T --build tools snapshot" || s.Result.Kind != "ok" || a.previewOn.Load() {
		t.Fatalf("after preview, save ran:\n%s\nresult %+v", cmds(f), s.Result)
	}
	// And only once.
	f.ran = nil
	a.do("save") //nolint:errcheck
	waitIdle(t, a.run)
	if cmds(f) != "compose run --rm -T --build tools snapshot" {
		t.Fatalf("second save ran:\n%s", cmds(f))
	}
}

// Docker quit while the preview was on: closing it must not block every
// action (no container runs without Docker), and "Zacznij pracę" starts
// Docker before anything that needs it.
func TestPreviewOnButDockerDown(t *testing.T) {
	f := &fakeExec{}
	a := offActions(f, nil)
	a.previewOn.Store(true)
	up := false
	a.engineUp = func(context.Context) bool { return up }
	a.startEngine = func(context.Context, func(string)) (bool, error) { up = true; return true, nil }
	a.do("start") //nolint:errcheck
	s := waitIdle(t, a.run)
	if s.Result.Kind != "ok" || a.previewOn.Load() {
		t.Fatalf("result %+v, previewOn %v", s.Result, a.previewOn.Load())
	}
	if !strings.HasPrefix(cmds(f), "rm -f olamundo-preview\ncompose stop wordpress") {
		t.Fatalf("ran:\n%s", cmds(f))
	}

	// Docker down for good: the preview step passes, the action itself fails.
	f = &fakeExec{fail: "compose"}
	a = testActions(f, nil)
	a.previewOn.Store(true)
	a.engineUp = func(context.Context) bool { return false }
	a.do("save") //nolint:errcheck
	if s := waitIdle(t, a.run); s.Result.Title != "Nie udało się zapisać w chmurze" || a.previewOn.Load() {
		t.Fatalf("result %+v", s.Result)
	}
}

func TestPreviewFailures(t *testing.T) {
	f := &fakeExec{fail: "compose"}
	a := testActions(f, nil)
	a.do("preview") //nolint:errcheck
	s := waitIdle(t, a.run)
	if len(f.ran) != 1 || s.Result.Title != "Nie udało się zrobić kopii strony" || a.previewOn.Load() {
		t.Fatalf("ran %v, result %+v", f.ran, s.Result)
	}
	// Something else already serves port 8081 (e.g. make serve).
	f = &fakeExec{}
	a = testActions(f, nil)
	a.answers = func(string) bool { return true }
	a.do("preview") //nolint:errcheck
	s = waitIdle(t, a.run)
	if s.Result.Title != "Nie udało się uruchomić podglądu" || strings.Contains(cmds(f), "BG") || a.previewOn.Load() {
		t.Fatalf("ran:\n%s\nresult %+v", cmds(f), s.Result)
	}
}

func TestEnd(t *testing.T) {
	// Docker was already running: it is left alone.
	f := &fakeExec{}
	a := testActions(f, nil)
	if err := a.do("end"); err != nil {
		t.Fatal(err)
	}
	s := waitIdle(t, a.run)
	if cmds(f) != "compose run --rm -T --build tools snapshot\ncompose stop" || s.Result.Kind != "ok" {
		t.Fatalf("ran:\n%s\nresult %+v", cmds(f), s.Result)
	}

	// The panel started Docker: it stops it again.
	f = &fakeExec{}
	a = testActions(f, nil)
	stopped := 0
	a.stopEngine = func(context.Context, func(string)) error { stopped++; return nil }
	a.engineStarted.Store(true)
	a.do("end") //nolint:errcheck
	if s := waitIdle(t, a.run); stopped != 1 || a.engineStarted.Load() || s.Result.Kind != "ok" {
		t.Fatalf("stopped %d, engineStarted %v, result %+v", stopped, a.engineStarted.Load(), s.Result)
	}

	// The snapshot fails: nothing is stopped.
	f = &fakeExec{fail: "compose"}
	a = testActions(f, nil)
	a.engineStarted.Store(true)
	stopped = 0
	a.stopEngine = func(context.Context, func(string)) error { stopped++; return nil }
	a.do("end") //nolint:errcheck
	if s := waitIdle(t, a.run); len(f.ran) != 1 || stopped != 0 || s.Result.Title != "Nie udało się zapisać w chmurze" {
		t.Fatalf("ran %v, stopped %d, result %+v", f.ran, stopped, s.Result)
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
	a := testActions(f, nil)
	a.run.exec = publishExec(f, "", "Wypuszczono abc1234; Pages buduje olamundo.pl.")
	if err := a.do("publish"); err != nil {
		t.Fatal(err)
	}
	s := waitIdle(t, a.run)
	want := "compose run --rm -T --build tools snapshot\n" +
		"compose run --rm -T --build tools crawl\n" +
		"compose run --rm -T --build tools publish\n" +
		"compose run --rm -T --build tools release"
	if cmds(f) != want || s.Result.Kind != "ok" || s.Result.URL != siteURL || !strings.HasPrefix(s.Result.Title, "Gotowe") {
		t.Fatalf("ran:\n%s\nresult %+v", cmds(f), s.Result)
	}
}

func TestPublishWarningsAndNothingNew(t *testing.T) {
	f := &fakeExec{}
	a := testActions(f, nil)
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
	a = testActions(f, nil)
	a.run.exec = publishExec(f, "[WARN] 1 link(s) skipped, dead", "Nic do wypuszczenia: main = development.")
	a.do("publish") //nolint:errcheck
	s = waitIdle(t, a.run)
	if s.Result.Kind != "warn" || s.Result.Title != "Nic nowego do wysłania" || !strings.Contains(s.Result.Text, "1 link prowadzi") {
		t.Fatalf("result %+v", s.Result)
	}

	f = &fakeExec{}
	a = testActions(f, nil)
	a.run.exec = publishExec(f, "", "Nic do wypuszczenia: main = development.")
	a.do("publish") //nolint:errcheck
	if s := waitIdle(t, a.run); s.Result.Kind != "ok" || s.Result.Title != "Nic nowego do wysłania" {
		t.Fatalf("result %+v", s.Result)
	}
}

func TestPublishFailures(t *testing.T) {
	f := &fakeExec{}
	a := testActions(f, nil)
	a.run.exec = failingExec(f, "tools crawl")
	a.do("publish") //nolint:errcheck
	s := waitIdle(t, a.run)
	if len(f.ran) != 2 || s.Result.Kind != "err" || !strings.Contains(s.Result.Text, "zapisana w chmurze") {
		t.Fatalf("ran %v, result %+v", f.ran, s.Result)
	}

	// release fails before pushing: the site didn't change.
	f = &fakeExec{}
	a = testActions(f, nil)
	a.run.exec = failingExec(f, "tools release", "BŁĄD: main nie jest przodkiem development")
	a.do("publish") //nolint:errcheck
	if s := waitIdle(t, a.run); !strings.Contains(s.Result.Text, "się nie zmieniła") {
		t.Fatalf("result %+v", s.Result)
	}

	// release fails after "Wypuszczam na": the push may have gone through.
	f = &fakeExec{}
	a = testActions(f, nil)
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
