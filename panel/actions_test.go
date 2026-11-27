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
