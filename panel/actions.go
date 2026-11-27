package main

import (
	"context"
	"sync/atomic"
)

// The panel's actions: the same docker compose commands as the Makefile
// (run in wordpress/), the logic itself stays in wordpress/tools/olamundo.sh.
// -T: no pseudo-terminal (there is none); --build: the tools image is
// rebuilt when the scripts or the crawler changed, a no-op otherwise.

const (
	wpAdmin    = "http://localhost:8000/wp-admin/"
	previewURL = "http://localhost:8081/"
	siteURL    = "https://olamundo.pl/"
)

func compose(args ...string) []string { return append([]string{"compose"}, args...) }

// panelActions builds each action's steps and its result texts.
type panelActions struct {
	run *runner
	// engineStarted: this panel started Docker, so "Zakończ pracę" may
	// stop it again.
	engineStarted atomic.Bool
	// startEngine and stopEngine (engine.go); tests replace them.
	startEngine func(context.Context, func(string)) (bool, error)
	stopEngine  func(context.Context, func(string)) error
}

func newActions(run *runner) *panelActions {
	return &panelActions{run: run, startEngine: startEngine, stopEngine: stopEngine}
}

// do starts the named action; errBusy while another one runs, errUnknown
// for an action that doesn't exist (yet).
func (a *panelActions) do(name string) error {
	switch name {
	case "start":
		return a.start()
	case "save":
		return a.save()
	}
	return errUnknown
}

type unknownAction struct{}

func (unknownAction) Error() string { return "Ta akcja jeszcze nie działa (panel w budowie)." }

var errUnknown error = unknownAction{}

// saveStep is make snapshot (also part of publishing and ending the work).
var saveStep = step{title: "Zapisuję w chmurze…", args: compose("run", "--rm", "-T", "--build", "tools", "snapshot")}

const tryAgain = "Spróbuj jeszcze raz. Jeśli znowu się nie uda, kliknij „Kopiuj logi” i wyślij je administratorowi."

// save: "Zapisz teraz" = make snapshot; WordPress keeps running.
func (a *panelActions) save() error {
	return a.run.start("save", []step{saveStep}, func(err error, _ int) *result {
		if err == nil {
			return &result{Kind: "ok", Title: "Zapisano w chmurze", Text: "Możesz pisać dalej."}
		}
		return &result{Kind: "err", Title: "Nie udało się zapisać w chmurze",
			Text: "Twoja praca jest dalej w lokalnym WordPressie, nic nie przepadło. " + tryAgain}
	})
}

// start: "Zacznij pracę" = make start, with Docker started first if needed.
func (a *panelActions) start() error {
	steps := []step{
		{title: "Włączam Dockera…", fn: func(ctx context.Context, line func(string)) error {
			started, err := a.startEngine(ctx, line)
			if started {
				a.engineStarted.Store(true)
			}
			return err
		}},
		{title: "Zatrzymuję WordPressa…", args: compose("stop", "wordpress")},
		{title: "Pobieram ostatni zapis z chmury…", args: compose("run", "--rm", "-T", "--build", "tools-restore", "start")},
		{title: "Uruchamiam WordPressa…", args: compose("up", "-d", "--wait", "wordpress")},
	}
	return a.run.start("start", steps, func(err error, failed int) *result {
		if err == nil {
			return &result{Kind: "ok", Title: "WordPress działa",
				Text: "Pisz w wp-admin. Co jakiś czas kliknij „Zapisz teraz”.", URL: wpAdmin, URLLabel: "Otwórz wp-admin ↗"}
		}
		text := tryAgain
		title := "Nie udało się zacząć pracy"
		switch failed {
		case 0:
			title = "Nie udało się włączyć Dockera"
		case 2:
			title = "Nie udało się pobrać ostatniego zapisu z chmury"
		}
		return &result{Kind: "err", Title: title, Text: text}
	})
}
