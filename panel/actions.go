package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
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

const siteURL = "https://olamundo.pl/"

// previewCheck is where the panel itself checks the preview: on this
// computer, whatever WP_HOST resolves to (WP_BIND is 127.0.0.1 or 0.0.0.0,
// both answer here).
const previewCheck = "http://127.0.0.1:8081/"

func compose(args ...string) []string { return append([]string{"compose"}, args...) }

// panelActions builds each action's steps and its result texts.
type panelActions struct {
	run *runner
	// previewURL is the preview as the authors' browsers reach it
	// (http://<WP_HOST>:8081/, or https://podglad.<PROXY_DOMAIN>/ behind the
	// lab's HTTPS proxy); bind is where its port listens (WP_BIND).
	previewURL string
	bind       string
	// engineUp: whether Docker answers (wpstate.go); tests replace it.
	engineUp func(context.Context) bool
	// background starts a long-running docker command (the preview server)
	// and waitURL waits until a page answers; tests replace them.
	background func(dir string, args []string, line func(string)) (<-chan error, error)
	waitURL    func(ctx context.Context, url string, exited <-chan error) error
	answers    func(url string) bool
	// previewOn: the preview server may be running; the next action stops
	// it first (a crawl must never run under it). main sets it at start-up,
	// so a preview left over from an earlier run is removed too.
	previewOn atomic.Bool
}

func newActions(run *runner, cfg siteConfig) *panelActions {
	run.onTimeout = stopTools
	return &panelActions{run: run, previewURL: cfg.previewURL() + "/", bind: cfg.bind, engineUp: engineUp,
		background: dockerBackground, waitURL: waitURL, answers: answers}
}

// Limits for steps that may hang (restic waiting on the network or a lock,
// git push over SSH): about three times what they take (a crawl of the
// local WordPress takes 3–4 minutes; only git uses the internet then).
const (
	limitSnapshot = 15 * time.Minute
	limitCrawl    = 12 * time.Minute
	limitGit      = 5 * time.Minute
	limitShort    = time.Minute
)

// stopTools stops the blog's tools containers left running by a step that
// timed out (killing docker compose run leaves its container running); the
// preview server is not one of them.
func stopTools(line func(string)) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	docker := func(args ...string) ([]byte, error) {
		return exec.CommandContext(ctx, "docker", args...).Output()
	}
	out, err := docker("ps", "-q", "--filter", "label=com.docker.compose.project=wordpress",
		"--filter", "label=com.docker.compose.oneoff=True")
	if err != nil {
		line("Nie mogę sprawdzić kontenerów narzędzi: " + err.Error())
		return
	}
	for _, id := range strings.Fields(string(out)) {
		name, _ := docker("inspect", "-f", "{{.Name}}", id)
		if strings.Trim(strings.TrimSpace(string(name)), "/") == previewName {
			continue
		}
		line("Zatrzymuję kontener " + id)
		docker("rm", "-f", id) //nolint:errcheck
	}
}

// timeoutText explains a timed-out step; restic may leave its lock in R2.
func timeoutText(err error) string {
	var te timeoutError
	if !errors.As(err, &te) {
		return ""
	}
	text := "Krok " + te.Error() + "."
	if te.title == "Robię backup…" {
		text += " Backup może przez około pół godziny nie działać."
	}
	return text + " "
}

// stateError: the action makes no sense in the current WordPress state
// (the page doesn't offer it then; this guards the API itself).
type stateError string

func (e stateError) Error() string { return string(e) }

// do starts the named action; errBusy while another one runs, errUnknown
// for an action that doesn't exist, a stateError when WordPress isn't
// running (every action needs it; starting it is the owner's job).
func (a *panelActions) do(name string) error {
	if !actions[name] {
		return errUnknown
	}
	switch a.run.wpState() {
	case "running":
	case "unknown":
		return stateError("Sprawdzam, czy WordPress działa; spróbuj za chwilę.")
	default:
		return stateError("WordPress nie działa; daj znać administratorowi.")
	}
	switch name {
	case "save":
		return a.save()
	case "preview":
		return a.preview()
	case "publish":
		return a.publish()
	}
	return errUnknown
}

// previewStep closes the preview server, when it may be running, before an
// action (nil when nothing to close).
func (a *panelActions) previewStep() []step {
	if !a.previewOn.Load() {
		return nil
	}
	return []step{{title: "Zamykam podgląd…", fn: a.stopPreview, timeout: limitShort}}
}

// previewName is the preview server's container (docker rm -f stops it).
const previewName = "olamundo-preview"

// stopPreview removes the preview server's container. One that isn't there
// is fine, and so is a Docker that isn't running (no container runs then):
// otherwise a Docker that quit would make every action fail here.
func (a *panelActions) stopPreview(ctx context.Context, line func(string)) error {
	if !a.engineUp(ctx) {
		a.previewOn.Store(false)
		return nil
	}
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

func tools(cmd string) []string { return compose("run", "--rm", "-T", "--build", "tools", cmd) }

// resticProgress: restic prints its progress without a terminal too when
// RESTIC_PROGRESS_FPS is set ("[0:03] 51.00%  51 files/dirs …").
func withResticProgress(args []string) []string {
	// compose run -e NAME=value goes before the service name.
	out := append([]string(nil), args[:3]...) // compose run --rm
	out = append(out, "-e", "RESTIC_PROGRESS_FPS=1")
	return append(out, args[3:]...)
}

var resticPctRe = regexp.MustCompile(`^\[\d+:\d+(?::\d+)?\] +(\d+(?:\.\d+)?)%`)

// resticMeter turns restic's status lines into a percentage; they don't go
// to the log (one a second).
func resticMeter(l string) (string, int, bool, bool) {
	if m := resticPctRe.FindStringSubmatch(l); m != nil {
		f, _ := strconv.ParseFloat(m[1], 64)
		return "pct", int(f), true, true
	}
	// Status lines without a percentage (backup while scanning).
	if strings.HasPrefix(l, "[") && strings.Contains(l, " files ") && strings.Contains(l, "errors") {
		return "spin", 0, true, true
	}
	return "", 0, false, false
}

// pageMeter counts the pages the crawler saved.
func pageMeter() func(string) (string, int, bool, bool) {
	n := 0
	return func(l string) (string, int, bool, bool) {
		if strings.HasPrefix(l, "[INFO] Saved page:") {
			n++
			return "count", n, false, true
		}
		return "", 0, false, false
	}
}

// phases marks where a multi-part action is: done ✓, now ●, later ○.
func phases(now int, done, todo []string) string {
	parts := make([]string, len(todo))
	for i := range todo {
		switch {
		case i < now:
			parts[i] = "✓ " + done[i]
		case i == now:
			parts[i] = "● " + todo[i]
		default:
			parts[i] = "○ " + todo[i]
		}
	}
	return strings.Join(parts, "   ")
}

// The crawler's summaries (crawler.go) that turn a success into a warning.
var (
	deadLinksRe  = regexp.MustCompile(`^\[WARN\] (\d+) link\(s\) skipped`)
	collisionsRe = regexp.MustCompile(`^\[WARN\] (\d+) output collision`)
)

// crawlWatch counts what the crawler warned about.
type crawlWatch struct{ dead, collisions int }

// crawlStep is make crawl (the script empties the site repo, crawls the
// local WordPress into it and leaves the marker make publish requires).
func crawlStep(w *crawlWatch) step {
	return step{title: "Robię kopię strony…", args: tools("crawl"), meter: pageMeter(), timeout: limitCrawl, watch: func(l string) {
		if m := deadLinksRe.FindStringSubmatch(l); m != nil {
			w.dead, _ = strconv.Atoi(m[1])
		}
		if m := collisionsRe.FindStringSubmatch(l); m != nil {
			w.collisions, _ = strconv.Atoi(m[1])
		}
	}}
}

// warnings are sentences for the result text.
func (w *crawlWatch) warnings() []string {
	var out []string
	if w.dead > 0 {
		out = append(out, fmt.Sprintf("%d %s %s donikąd (lista w logach); popraw je przy okazji w WordPressie.", w.dead,
			plural(w.dead, "link", "linki", "linków"), plural(w.dead, "prowadzi", "prowadzą", "prowadzi")))
	}
	if w.collisions > 0 {
		out = append(out, fmt.Sprintf("%d %s o tej samej nazwie pliku (lista w logach); daj znać administratorowi.", w.collisions,
			plural(w.collisions, "adres", "adresy", "adresów")))
	}
	return out
}

// saveStep is make snapshot (also part of publishing and ending the work).
// The script first backs up, then applies retention ("== Retencja"): a
// failure there means the work IS saved, only old snapshots weren't pruned
// (e.g. a stale lock), so the step succeeds and *pruneFailed is set.
func (a *panelActions) saveStep(pruneFailed *bool) step {
	return step{title: "Robię backup…", meter: resticMeter, timeout: limitSnapshot, fn: func(ctx context.Context, line func(string)) error {
		retention := false
		err := a.run.exec(ctx, a.run.dir, withResticProgress(tools("snapshot")), func(l string) {
			if strings.HasPrefix(l, "== Retencja") {
				retention = true
			}
			line(l)
		})
		if err != nil && retention {
			line("UWAGA: zapis się udał; nie udało się tylko usunąć starych zapisów (retencja).")
			*pruneFailed = true
			return nil
		}
		return err
	}}
}

const (
	tryAgain  = "Spróbuj jeszcze raz. Jeśli znowu się nie uda, kliknij „Kopiuj logi” i wyślij je administratorowi."
	pruneNote = "Stare backupy nie zostały uprzątnięte; daj znać administratorowi (to nie jest pilne)."
)

// withWarnings turns res into a warning when there is something to add.
func withWarnings(res *result, warnings []string) *result {
	if len(warnings) > 0 {
		res.Kind = "warn"
		res.Text = strings.TrimSpace(res.Text + " Uwaga: " + strings.Join(warnings, " "))
	}
	return res
}

// save: "Zapisz teraz" = make snapshot; WordPress keeps running.
func (a *panelActions) save() error {
	var pruneFailed bool
	steps := append(a.previewStep(), a.saveStep(&pruneFailed))
	return a.run.start("save", steps, func(err error, failed int) *result {
		if err == nil {
			res := &result{Kind: "ok", Title: "Backup zrobiony", Text: "Możesz pisać dalej."}
			if pruneFailed {
				return withWarnings(res, []string{pruneNote})
			}
			return res
		}
		if steps[failed].fn != nil && steps[failed].title == "Zamykam podgląd…" {
			return &result{Kind: "err", Title: "Nie udało się zamknąć podglądu", Text: timeoutText(err) + tryAgain}
		}
		return &result{Kind: "err", Title: "Nie udało się zrobić backupu",
			Text: timeoutText(err) + "Twoja praca jest dalej w WordPressie, nic nie przepadło. " + tryAgain}
	})
}

// preview: "Pokaż, jak będzie wyglądać" = make crawl, then make serve in the
// background; the result links to it.
func (a *panelActions) preview() error {
	var w crawlWatch
	steps := append(a.previewStep(), crawlStep(&w), step{title: "Uruchamiam podgląd…", timeout: limitShort, fn: func(ctx context.Context, line func(string)) error {
		// A preview left over from an earlier panel run (or a crash).
		if err := a.stopPreview(ctx, line); err != nil {
			return err
		}
		if a.answers(previewCheck) {
			return errors.New("port 8081 jest zajęty przez inny program (np. make serve); zamknij go i spróbuj jeszcze raz")
		}
		exited, err := a.background(a.run.dir, compose("run", "--rm", "-T", "--name", previewName,
			"-p", a.bind+":8081:8081", "tools", "serve"), func(l string) {
			// The server's own "Serving … on http://localhost:8081" names
			// the address inside the container, not the one to open.
			if !strings.HasPrefix(l, "Serving ") {
				a.run.addLog("podgląd: " + l)
			}
		})
		if err != nil {
			return err
		}
		a.previewOn.Store(true)
		if err := a.waitURL(ctx, previewCheck, exited); err != nil {
			return err
		}
		line("== Podgląd gotowy: " + a.previewURL)
		return nil
	}})
	return a.run.start("preview", steps, func(err error, failed int) *result {
		if err == nil {
			return withWarnings(&result{Kind: "ok", Title: "Podgląd gotowy", Text: "Tak będzie wyglądać strona po wysłaniu.",
				URL: a.previewURL, URLLabel: "Otwórz podgląd ↗"}, w.warnings())
		}
		title := map[string]string{
			"Zamykam podgląd…":    "Nie udało się zamknąć poprzedniego podglądu",
			"Robię kopię strony…": "Nie udało się zrobić kopii strony",
			"Uruchamiam podgląd…": "Nie udało się uruchomić podglądu",
		}[steps[failed].title]
		return &result{Kind: "err", Title: title, Text: timeoutText(err) + "Nic nie zostało wysłane na olamundo.pl. " + tryAgain}
	})
}

// dockerBackground starts docker without waiting for it: its output goes
// to line, and exited reports when (and how) it ended.
func dockerBackground(dir string, args []string, line func(string)) (<-chan error, error) {
	cmd := exec.Command("docker", args...)
	cmd.Dir = dir
	pr, pw := io.Pipe()
	cmd.Stdout, cmd.Stderr = pw, pw
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	go func() {
		sc := bufio.NewScanner(pr)
		sc.Split(scanLines)
		for sc.Scan() {
			if t := strings.TrimSpace(sc.Text()); t != "" {
				line(t)
			}
		}
		io.Copy(io.Discard, pr) //nolint:errcheck
	}()
	exited := make(chan error, 1)
	go func() {
		err := cmd.Wait()
		pw.Close()
		if err == nil {
			err = errors.New("podgląd się zakończył")
		}
		exited <- err
	}()
	return exited, nil
}

// answers reports whether something already serves url.
func answers(url string) bool {
	client := &http.Client{Timeout: 2 * time.Second}
	resp, err := client.Get(url)
	if err != nil {
		return false
	}
	resp.Body.Close()
	return true
}

// waitURL waits up to 30 s for url to answer; it fails at once when the
// server process exits (e.g. the port was taken).
func waitURL(ctx context.Context, url string, exited <-chan error) error {
	for range 30 {
		if answers(url) {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case err := <-exited:
			return fmt.Errorf("podgląd nie wystartował: %w", err)
		case <-time.After(time.Second):
		}
	}
	return errors.New("podgląd nie odpowiada na " + url)
}

var errUnknown = errors.New("nieznana akcja")

// publish: "Wyślij na olamundo.pl" = make snapshot, make crawl, make publish
// and make release in one go (the owner waived the preview-before-release
// rule for the panel only; make stays step by step). Without STRICT: dead
// links don't stop it, they show as a warning.
func (a *panelActions) publish() error {
	var (
		w                            crawlWatch
		pruneFailed, unchanged, push bool
	)
	steps := append(a.previewStep(),
		a.saveStep(&pruneFailed),
		crawlStep(&w),
		step{title: "Wysyłam podgląd…", args: tools("publish"), timeout: limitGit},
		step{title: "Publikuję na olamundo.pl…", args: tools("release"), timeout: limitGit, watch: func(l string) {
			unchanged = unchanged || strings.HasPrefix(l, "Nic do wypuszczenia")
			// Printed right before the push to main: from here on the
			// site may change even if the step then fails.
			push = push || strings.HasPrefix(l, "Wypuszczam na")
		}},
	)
	// Where publishing is, under the title: saved, copy, publication.
	done := []string{"Backup", "Kopia strony", "Opublikowano"}
	todo := []string{"Backup", "Kopia strony", "Publikacja"}
	for i := range steps {
		phase := map[string]int{"Zamykam podgląd…": 0, "Robię backup…": 0, "Robię kopię strony…": 1}[steps[i].title]
		if steps[i].title == "Wysyłam podgląd…" || steps[i].title == "Publikuję na olamundo.pl…" {
			phase = 2
		}
		steps[i].sub = phases(phase, done, todo)
	}
	return a.run.start("publish", steps, func(err error, failed int) *result {
		if err != nil {
			text := map[string]string{
				"Zamykam podgląd…":          "Nic nie zostało wysłane.",
				"Robię backup…":             "Nie udało się zrobić backupu. Nic nie zostało wysłane, Twoja praca jest dalej w WordPressie.",
				"Robię kopię strony…":       "Strona nie została wysłana, ale Twoja praca ma backup.",
				"Wysyłam podgląd…":          "Strona na olamundo.pl się nie zmieniła, ale Twoja praca ma backup.",
				"Publikuję na olamundo.pl…": "Twoja praca ma backup, ale strona na olamundo.pl się nie zmieniła.",
			}[steps[failed].title]
			if steps[failed].title == "Publikuję na olamundo.pl…" && push {
				text = "Twoja praca ma backup. Nie wiem na pewno, czy strona na olamundo.pl się zmieniła: zajrzyj na nią za kilka minut."
			}
			return &result{Kind: "err", Title: "Coś poszło nie tak", Text: timeoutText(err) + text + " " + tryAgain}
		}
		res := &result{Kind: "ok", Title: "Gotowe! Wysłane na olamundo.pl",
			Text: "Strona zaktualizuje się w ciągu minuty, dwóch. Możesz pisać dalej.",
			URL:  siteURL, URLLabel: "Otwórz olamundo.pl ↗"}
		if unchanged {
			res.Title, res.Text = "Nic nowego do wysłania", "Strona na olamundo.pl jest już aktualna. Twoja praca ma backup."
		}
		warnings := w.warnings()
		if pruneFailed {
			warnings = append(warnings, pruneNote)
		}
		return withWarnings(res, warnings)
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
