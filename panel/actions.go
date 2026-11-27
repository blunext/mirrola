package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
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
	// background starts a long-running docker command (the preview server)
	// and waitURL waits until a page answers; tests replace them.
	background func(dir string, args []string) error
	waitURL    func(ctx context.Context, url string) error
	// previewOn: the preview server may be running; the next action stops
	// it first (a crawl must never run under it).
	previewOn atomic.Bool
}

func newActions(run *runner) *panelActions {
	return &panelActions{run: run, startEngine: startEngine, stopEngine: stopEngine,
		background: dockerBackground, waitURL: waitURL}
}

// do starts the named action; errBusy while another one runs, errUnknown
// for an action that doesn't exist (yet).
func (a *panelActions) do(name string) error {
	switch name {
	case "start":
		return a.start()
	case "save":
		return a.save()
	case "preview":
		return a.preview()
	case "end":
		return a.end()
	case "publish":
		return a.publish()
	}
	return errUnknown
}

// startAction runs steps as action name, with the preview server stopped
// first when it may be running. failed in finish counts only the action's
// own steps.
func (a *panelActions) startAction(name string, steps []step, finish func(err error, failed int) *result) error {
	if !a.previewOn.Load() {
		return a.run.start(name, steps, finish)
	}
	all := append([]step{{title: "Zamykam podgląd…", fn: a.stopPreview}}, steps...)
	return a.run.start(name, all, func(err error, failed int) *result {
		if failed == 0 {
			return &result{Kind: "err", Title: "Nie udało się zamknąć podglądu", Text: tryAgain}
		}
		if failed > 0 {
			failed--
		}
		return finish(err, failed)
	})
}

// previewName is the preview server's container (docker rm -f stops it).
const previewName = "olamundo-preview"

// stopPreview removes the preview server's container; one that isn't there
// is fine.
func (a *panelActions) stopPreview(ctx context.Context, line func(string)) error {
	var out []string
	err := a.run.exec(ctx, a.run.dir, []string{"rm", "-f", previewName}, func(l string) { out = append(out, l) })
	if err != nil && !strings.Contains(strings.Join(out, "\n"), "No such container") {
		for _, l := range out {
			line(l)
		}
		return err
	}
	a.previewOn.Store(false)
	return nil
}

// crawlStep is make crawl (the script empties the site repo, crawls the
// local WordPress into it and leaves the marker make publish requires).
var crawlStep = step{title: "Robię kopię strony…", args: compose("run", "--rm", "-T", "--build", "tools", "crawl")}

// preview: "Pokaż, jak będzie wyglądać" = make crawl, then make serve in the
// background; the result links to it.
func (a *panelActions) preview() error {
	steps := []step{
		crawlStep,
		{title: "Uruchamiam podgląd…", fn: func(ctx context.Context, line func(string)) error {
			// A preview left over from an earlier panel run (or a crash).
			if err := a.stopPreview(ctx, line); err != nil {
				return err
			}
			if err := a.background(a.run.dir, compose("run", "--rm", "-T", "--name", previewName,
				"-p", "127.0.0.1:8081:8081", "tools", "serve")); err != nil {
				return err
			}
			a.previewOn.Store(true)
			return a.waitURL(ctx, previewURL)
		}},
	}
	return a.startAction("preview", steps, func(err error, failed int) *result {
		if err == nil {
			return &result{Kind: "ok", Title: "Podgląd gotowy", Text: "Tak będzie wyglądać strona po wysłaniu.",
				URL: previewURL, URLLabel: "Otwórz podgląd ↗"}
		}
		title := "Nie udało się zrobić kopii strony"
		if failed == 1 {
			title = "Nie udało się uruchomić podglądu"
		}
		return &result{Kind: "err", Title: title, Text: "Nic nie zostało wysłane na olamundo.pl. " + tryAgain}
	})
}

// dockerBackground starts docker and doesn't wait for it (its output is
// dropped: the preview server logs every request).
func dockerBackground(dir string, args []string) error {
	cmd := exec.Command("docker", args...)
	cmd.Dir = dir
	hideWindow(cmd)
	if err := cmd.Start(); err != nil {
		return err
	}
	go cmd.Wait() //nolint:errcheck // only reaps the process
	return nil
}

// waitURL waits up to 30 s for url to answer.
func waitURL(ctx context.Context, url string) error {
	client := &http.Client{Timeout: 2 * time.Second}
	for range 30 {
		if resp, err := client.Get(url); err == nil {
			resp.Body.Close()
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
	return errors.New("podgląd nie odpowiada na " + url)
}

type unknownAction struct{}

func (unknownAction) Error() string { return "Ta akcja jeszcze nie działa (panel w budowie)." }

var errUnknown error = unknownAction{}

// saveStep is make snapshot (also part of publishing and ending the work).
var saveStep = step{title: "Zapisuję w chmurze…", args: compose("run", "--rm", "-T", "--build", "tools", "snapshot")}

const tryAgain = "Spróbuj jeszcze raz. Jeśli znowu się nie uda, kliknij „Kopiuj logi” i wyślij je administratorowi."

// save: "Zapisz teraz" = make snapshot; WordPress keeps running.
func (a *panelActions) save() error {
	return a.startAction("save", []step{saveStep}, func(err error, _ int) *result {
		if err == nil {
			return &result{Kind: "ok", Title: "Zapisano w chmurze", Text: "Możesz pisać dalej."}
		}
		return &result{Kind: "err", Title: "Nie udało się zapisać w chmurze",
			Text: "Twoja praca jest dalej w lokalnym WordPressie, nic nie przepadło. " + tryAgain}
	})
}

// deadLinksRe matches the crawler's summary of skipped links (crawler.go).
var deadLinksRe = regexp.MustCompile(`^\[WARN\] (\d+) link\(s\) skipped`)

// publish: "Wyślij na olamundo.pl" = make snapshot, make crawl, make publish
// and make release in one go (the owner waived the preview-before-release
// rule for the panel only; make stays step by step). Without STRICT: dead
// links don't stop it, they show as a warning.
func (a *panelActions) publish() error {
	dead, unchanged := 0, false
	crawl := crawlStep
	crawl.watch = func(l string) {
		if m := deadLinksRe.FindStringSubmatch(l); m != nil {
			dead, _ = strconv.Atoi(m[1])
		}
	}
	steps := []step{
		saveStep,
		crawl,
		{title: "Wysyłam podgląd…", args: compose("run", "--rm", "-T", "--build", "tools", "publish")},
		{title: "Publikuję na olamundo.pl…", args: compose("run", "--rm", "-T", "--build", "tools", "release"),
			watch: func(l string) { unchanged = unchanged || strings.HasPrefix(l, "Nic do wypuszczenia") }},
	}
	return a.startAction("publish", steps, func(err error, failed int) *result {
		if err != nil {
			text := map[int]string{
				0: "Nie udało się zapisać w chmurze. Nic nie zostało wysłane, Twoja praca jest dalej w lokalnym WordPressie.",
				1: "Strona nie została wysłana, ale Twoja praca jest zapisana w chmurze.",
				2: "Strona nie została wysłana, ale Twoja praca jest zapisana w chmurze.",
				3: "Twoja praca jest zapisana w chmurze, ale strona na olamundo.pl się nie zmieniła.",
			}[failed]
			return &result{Kind: "err", Title: "Coś poszło nie tak", Text: text + " " + tryAgain}
		}
		res := &result{Kind: "ok", Title: "Gotowe! Strona jest już na olamundo.pl",
			Text: "Zmiana pojawi się na stronie w ciągu minuty, dwóch. Możesz pisać dalej albo zakończyć pracę.",
			URL:  siteURL, URLLabel: "Otwórz olamundo.pl ↗"}
		if unchanged {
			res.Title, res.Text = "Nic nowego do wysłania", "Strona na olamundo.pl jest już aktualna. Twoja praca jest zapisana w chmurze."
		}
		if dead > 0 {
			res.Kind = "warn"
			res.Title = fmt.Sprintf("Wysłane, ale %d %s %s donikąd", dead,
				plural(dead, "link", "linki", "linków"), plural(dead, "prowadzi", "prowadzą", "prowadzi"))
			res.Text = "Strona jest na olamundo.pl. Linki są wypisane w logach; popraw je przy okazji w WordPressie."
		}
		return res
	})
}

// plural picks the Polish form for n: 1 link, 2–4 linki, 5+ linków (12–14 linków).
func plural(n int, one, few, many string) string {
	if n == 1 {
		return one
	}
	if d, t := n%10, n%100; d >= 2 && d <= 4 && (t < 12 || t > 14) {
		return few
	}
	return many
}

// end: "Zakończ pracę" = make stop answering "t": snapshot, then stop the
// stack; a failed snapshot stops nothing. Docker is stopped too, but only
// when this panel started it.
func (a *panelActions) end() error {
	steps := []step{
		saveStep,
		{title: "Wyłączam WordPressa…", args: compose("stop")},
	}
	stopDocker := a.engineStarted.Load()
	if stopDocker {
		steps = append(steps, step{title: "Wyłączam Dockera…", fn: func(ctx context.Context, line func(string)) error {
			if err := a.stopEngine(ctx, line); err != nil {
				return err
			}
			a.engineStarted.Store(false)
			return nil
		}})
	}
	return a.startAction("end", steps, func(err error, failed int) *result {
		switch {
		case err == nil:
			return &result{Kind: "ok", Title: "Praca zapisana, WordPress wyłączony", Text: "Możesz wyłączyć komputer."}
		case failed == 0:
			return &result{Kind: "err", Title: "Nie udało się zapisać w chmurze",
				Text: "Nic nie zostało wyłączone, Twoja praca jest dalej w lokalnym WordPressie. " + tryAgain}
		case failed == 1:
			return &result{Kind: "err", Title: "Zapisano w chmurze, ale nie udało się wyłączyć WordPressa", Text: tryAgain}
		default:
			return &result{Kind: "warn", Title: "Praca zapisana, WordPress wyłączony",
				Text: "Tylko Docker nie dał się wyłączyć; nic złego się nie stanie. Możesz wyłączyć komputer."}
		}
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
	return a.startAction("start", steps, func(err error, failed int) *result {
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
