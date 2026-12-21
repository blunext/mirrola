package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// maxLog is how many log lines the panel keeps (and replays to a page that
// connects later); maxActionLog caps the full log of the last action, which
// "Kopiuj logi" copies (a crawl prints a line per file).
const (
	maxLog       = 500
	maxActionLog = 50000
)

var errBusy = errors.New("busy")

// step is one command of an action: docker with these arguments, run in the
// repo's wordpress/ directory (like the Makefile does).
type step struct {
	title string // shown while it runs, e.g. "Robię backup…"
	args  []string
	// fn, when set, runs instead of docker (e.g. starting the preview).
	fn func(ctx context.Context, line func(string)) error
	// watch, when set, also sees every output line (e.g. to count dead links).
	watch func(string)
	// meter, when set, reads progress from an output line: kind "pct" or
	// "count" and its value; hide drops the line from the log (restic's
	// status lines, one a second).
	meter func(line string) (kind string, value int, hide, ok bool)
	// sub is shown under the title, e.g. "✓ Backup  ● Kopia strony  ○ Publikacja".
	sub string
	// timeout, when set, ends a step that hangs (the runner's onTimeout
	// then stops its container: killing docker compose doesn't).
	timeout time.Duration
}

// timeoutError: a step ran past its limit and was stopped.
type timeoutError struct {
	title string
	limit time.Duration
}

func (e timeoutError) Error() string {
	return fmt.Sprintf("„%s” trwało dłużej niż %s i zostało przerwane", strings.TrimSuffix(e.title, "…"), minutes(e.limit))
}

// minutes writes a limit the Polish way: "10 min", "7,5 min".
func minutes(d time.Duration) string {
	return strings.Replace(strconv.FormatFloat(d.Minutes(), 'f', -1, 64), ".", ",", 1) + " min"
}

// execFunc runs one command and hands every output line (stdout and stderr)
// to line. Tests replace it.
type execFunc func(ctx context.Context, dir string, args []string, line func(string)) error

// runner runs one action at a time and keeps what the page shows: the
// running action, its progress, the last result and the log.
type runner struct {
	dir  string
	exec execFunc
	// probe, when set, reads the WordPress state right after each action,
	// so the page never shows the buttons of the state before it.
	probe func(context.Context) string
	// onTimeout, when set, cleans up after a step that ran past its limit.
	onTimeout func(line func(string))

	mu       sync.Mutex
	busy     string
	progress *progress
	result   *result
	log      []string
	full     []string // the whole log of the last (or running) action
	subs     map[*sub]struct{}
	wp       string // last known WordPress state, see probeWP
}

// event goes to the page over /api/events: a state change or a log line.
type event struct {
	kind string // "state" | "log"
	data any
}

func newRunner(dir string, ex execFunc) *runner {
	return &runner{dir: dir, exec: ex, subs: map[*sub]struct{}{}, wp: "unknown"}
}

// start runs steps in the background, one after another, stopping at the
// first failure; finish turns the outcome (nil, or the error and the index
// of the failed step) into the result the page shows. It refuses with
// errBusy while another action runs.
func (r *runner) start(name string, steps []step, finish func(err error, failed int) *result) error {
	r.mu.Lock()
	if r.busy != "" {
		r.mu.Unlock()
		return errBusy
	}
	r.busy, r.result, r.full = name, nil, nil
	r.progress = &progress{Kind: "spin", Title: steps[0].title}
	// Each action starts with an empty log, on every connected page too.
	r.log = nil
	for sb := range r.subs {
		select {
		case sb.logs <- clearLog:
		default:
		}
	}
	r.mu.Unlock()
	r.broadcastState()

	go func() {
		var err error
		failed := -1
		for i, s := range steps {
			r.setProgress(&progress{Kind: "spin", Title: s.title, Sub: s.sub})
			r.addLog("== " + s.title)
			line := func(l string) {
				if s.watch != nil {
					s.watch(l)
				}
				if s.meter != nil {
					if kind, v, hide, ok := s.meter(l); ok {
						r.setMeter(kind, v)
						if hide {
							return
						}
					}
				}
				r.addLog(l)
			}
			ctx, cancel := context.Background(), context.CancelFunc(func() {})
			if s.timeout > 0 {
				ctx, cancel = context.WithTimeout(ctx, s.timeout)
			}
			if s.fn != nil {
				err = s.fn(ctx, line)
			} else {
				err = r.exec(ctx, r.dir, s.args, line)
			}
			if ctx.Err() == context.DeadlineExceeded {
				err = timeoutError{s.title, s.timeout}
				if r.onTimeout != nil {
					r.onTimeout(r.addLog)
				}
			}
			cancel()
			if err != nil {
				failed = i
				r.addLog("BŁĄD: " + err.Error())
				break
			}
		}
		res := finish(err, failed)
		wp := ""
		if r.probe != nil {
			wp = r.probe(context.Background())
		}
		r.mu.Lock()
		r.busy, r.progress, r.result = "", nil, res
		if wp != "" {
			r.wp = wp
		}
		r.mu.Unlock()
		r.broadcastState()
	}()
	return nil
}

func (r *runner) setProgress(p *progress) {
	r.mu.Lock()
	r.progress = p
	r.mu.Unlock()
	r.broadcastState()
}

// setMeter updates the running step's progress (the title stays).
func (r *runner) setMeter(kind string, v int) {
	r.mu.Lock()
	if r.progress == nil {
		r.mu.Unlock()
		return
	}
	p := *r.progress
	p.Kind, p.Value = kind, v
	r.progress = &p
	r.mu.Unlock()
	r.broadcastState()
}

// clearLog, sent in place of a log line, tells the page to empty its log
// (a real line always starts with the time, so never matches).
const clearLog = ""

// noise are lines nobody needs to read: docker compose reporting the state
// of each container it starts ("Container db Healthy") and the script's
// hint for make users ("Dalej: make serve …").
var noise = regexp.MustCompile(`^(Container \S+ (Running|Waiting|Healthy|Creating|Created|Recreate|Recreated|Starting|Started|Stopping|Stopped|Removing|Removed)|Dalej: make )`)

func (r *runner) addLog(line string) {
	if noise.MatchString(line) {
		return
	}
	line = time.Now().Format("15:04:05") + "  " + line
	r.mu.Lock()
	r.log = append(r.log, line)
	if len(r.log) > maxLog {
		r.log = r.log[len(r.log)-maxLog:]
	}
	if r.busy != "" && len(r.full) < maxActionLog {
		r.full = append(r.full, line)
	}
	for sb := range r.subs {
		select {
		case sb.logs <- line:
		default: // the page can't keep up: it loses this line (a reload replays the log)
		}
	}
	r.mu.Unlock()
}

// setWP records the WordPress state (from probeWP) and tells the page when
// it changed.
func (r *runner) setWP(wp string) {
	r.mu.Lock()
	changed := r.wp != wp
	r.wp = wp
	r.mu.Unlock()
	if changed {
		r.broadcastState()
	}
}

// wpState is the last known WordPress state, as probed.
func (r *runner) wpState() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.wp
}

// actionLog is the whole log of the last action (or the recent log when no
// action ran yet).
func (r *runner) actionLog() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.full != nil {
		return append([]string(nil), r.full...)
	}
	return append([]string(nil), r.log...)
}

func (r *runner) state() state {
	r.mu.Lock()
	defer r.mu.Unlock()
	s := state{WP: r.wp, Progress: r.progress, Result: r.result}
	if r.busy != "" {
		b := r.busy
		s.Busy = &b
	}
	return s
}

// sub is one connected page. Log lines may be dropped when it can't keep up;
// a state change never is: wake only says "the state changed", and the page
// is then sent the current state (several changes collapse into one).
type sub struct {
	logs chan string
	wake chan struct{}
}

// broadcastState never blocks: a wake already pending covers this change too.
func (r *runner) broadcastState() {
	r.mu.Lock()
	defer r.mu.Unlock()
	for sb := range r.subs {
		select {
		case sb.wake <- struct{}{}:
		default:
		}
	}
}

// subscribe registers a page and returns the log so far; cancel removes it.
func (r *runner) subscribe() (sb *sub, history []string, cancel func()) {
	sb = &sub{logs: make(chan string, 1024), wake: make(chan struct{}, 1)}
	r.mu.Lock()
	r.subs[sb] = struct{}{}
	history = append([]string(nil), r.log...)
	r.mu.Unlock()
	return sb, history, func() {
		r.mu.Lock()
		delete(r.subs, sb)
		r.mu.Unlock()
	}
}

// dockerExec runs docker for real, merging stdout and stderr line by line.
// Progress lines ending in \r (restic, git) count as lines too.
func dockerExec(ctx context.Context, dir string, args []string, line func(string)) error {
	cmd := exec.CommandContext(ctx, "docker", args...)
	cmd.Dir = dir
	// After a kill (timeout), don't wait for the output forever.
	cmd.WaitDelay = 10 * time.Second
	pr, pw := io.Pipe()
	cmd.Stdout, cmd.Stderr = pw, pw
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("nie mogę uruchomić docker: %w", err)
	}
	done := make(chan struct{})
	go func() {
		sc := bufio.NewScanner(pr)
		sc.Buffer(make([]byte, 64*1024), 1024*1024)
		sc.Split(scanLines)
		for sc.Scan() {
			if t := strings.TrimRight(sc.Text(), " \t"); t != "" {
				line(t)
			}
		}
		if err := sc.Err(); err != nil {
			line("(dalsza część wyjścia pominięta: " + err.Error() + ")")
		}
		io.Copy(io.Discard, pr) //nolint:errcheck // drain after a too-long line
		close(done)
	}()
	err := cmd.Wait()
	pw.Close()
	<-done
	if err != nil {
		return fmt.Errorf("docker %s: %w", strings.Join(args, " "), err)
	}
	return nil
}

// scanLines splits on \n, \r\n and a lone \r.
func scanLines(data []byte, atEOF bool) (int, []byte, error) {
	if i := bytes.IndexAny(data, "\r\n"); i >= 0 {
		if data[i] == '\r' && i+1 < len(data) && data[i+1] == '\n' {
			return i + 2, data[:i], nil
		}
		if data[i] == '\r' && i+1 == len(data) && !atEOF {
			return 0, nil, nil // maybe \r\n split across reads
		}
		return i + 1, data[:i], nil
	}
	if atEOF && len(data) > 0 {
		return len(data), data, nil
	}
	return 0, nil, nil
}
