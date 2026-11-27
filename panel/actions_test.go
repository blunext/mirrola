package main

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func testActions(f *fakeExec, engineErr error) *panelActions {
	a := newActions(newRunner(".", f.run))
	a.startEngine = func(context.Context, func(string)) (bool, error) { return true, engineErr }
	a.stopEngine = func(context.Context, func(string)) error { return nil }
	a.background = func(_ string, args []string) error {
		f.mu.Lock()
		f.ran = append(f.ran, append([]string{"BG"}, args...))
		f.mu.Unlock()
		return nil
	}
	a.waitURL = func(context.Context, string) error { return nil }
	return a
}

func TestStartRunsMakeStartsCommands(t *testing.T) {
	f := &fakeExec{}
	a := testActions(f, nil)
	if err := a.do("start"); err != nil {
		t.Fatal(err)
	}
	s := waitIdle(t, a.run)
	var got []string
	for _, args := range f.ran {
		got = append(got, strings.Join(args, " "))
	}
	want := []string{
		"compose stop wordpress",
		"compose run --rm -T --build tools-restore start",
		"compose up -d --wait wordpress",
	}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("commands:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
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
	a := testActions(f, errors.New("no docker"))
	a.do("start") //nolint:errcheck
	if s := waitIdle(t, a.run); len(f.ran) != 0 || s.Result.Title != "Nie udało się włączyć Dockera" {
		t.Fatalf("ran %v, result %+v", f.ran, s.Result)
	}
	// The restore fails: WordPress is not started.
	f = &fakeExec{fail: "compose"}
	a = testActions(f, nil)
	a.do("start") //nolint:errcheck
	s := waitIdle(t, a.run)
	if len(f.ran) != 1 || s.Result.Kind != "err" {
		t.Fatalf("ran %v, result %+v", f.ran, s.Result)
	}
}

func TestSave(t *testing.T) {
	f := &fakeExec{}
	a := testActions(f, nil)
	if err := a.do("save"); err != nil {
		t.Fatal(err)
	}
	s := waitIdle(t, a.run)
	if len(f.ran) != 1 || strings.Join(f.ran[0], " ") != "compose run --rm -T --build tools snapshot" || s.Result.Kind != "ok" {
		t.Fatalf("ran %v, result %+v", f.ran, s.Result)
	}
	f = &fakeExec{fail: "compose"}
	a = testActions(f, nil)
	a.do("save") //nolint:errcheck
	if s := waitIdle(t, a.run); s.Result.Kind != "err" {
		t.Fatalf("failed save: result %+v", s.Result)
	}
}

func cmds(f *fakeExec) string {
	var got []string
	for _, args := range f.ran {
		got = append(got, strings.Join(args, " "))
	}
	return strings.Join(got, "\n")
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

func TestPreviewCrawlFails(t *testing.T) {
	f := &fakeExec{fail: "compose"}
	a := testActions(f, nil)
	a.do("preview") //nolint:errcheck
	s := waitIdle(t, a.run)
	if len(f.ran) != 1 || s.Result.Title != "Nie udało się zrobić kopii strony" || a.previewOn.Load() {
		t.Fatalf("ran %v, result %+v", f.ran, s.Result)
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
			line(crawlOut)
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

func TestPublishDeadLinksAndNothingNew(t *testing.T) {
	f := &fakeExec{}
	a := testActions(f, nil)
	a.run.exec = publishExec(f,
		"[WARN] 2 link(s) skipped, dead or redirecting to another host (fix them in WordPress, or use -strict to fail):",
		"Nic do wypuszczenia: main = development.")
	a.do("publish") //nolint:errcheck
	s := waitIdle(t, a.run)
	if s.Result.Kind != "warn" || s.Result.Title != "Wysłane, ale 2 linki prowadzą donikąd" {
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

func TestPublishStopsAtFailure(t *testing.T) {
	f := &fakeExec{}
	a := testActions(f, nil)
	a.run.exec = func(ctx context.Context, dir string, args []string, line func(string)) error {
		f.run(ctx, dir, args, line) //nolint:errcheck
		if strings.HasSuffix(strings.Join(args, " "), "tools crawl") {
			return errors.New("exit status 1")
		}
		return nil
	}
	a.do("publish") //nolint:errcheck
	s := waitIdle(t, a.run)
	if len(f.ran) != 2 || s.Result.Kind != "err" || !strings.Contains(s.Result.Text, "zapisana w chmurze") {
		t.Fatalf("ran %v, result %+v", f.ran, s.Result)
	}
}

func TestPlural(t *testing.T) {
	for n, want := range map[int]string{1: "link", 2: "linki", 4: "linki", 5: "linków", 12: "linków", 22: "linki", 25: "linków"} {
		if got := plural(n, "link", "linki", "linków"); got != want {
			t.Errorf("plural(%d) = %s, want %s", n, got, want)
		}
	}
}
