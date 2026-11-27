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
