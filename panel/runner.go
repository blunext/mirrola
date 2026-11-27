package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// maxLog is how many log lines the panel keeps (and replays to a page that
// connects later).
const maxLog = 500

var errBusy = errors.New("busy")

// step is one command of an action: docker with these arguments, run in the
// repo's wordpress/ directory (like the Makefile does).
type step struct {
	title string // shown while it runs, e.g. "Zapisuję w chmurze…"
	args  []string
	// fn, when set, runs instead of docker (e.g. starting the engine).
	fn func(ctx context.Context, line func(string)) error
}

// execFunc runs one command and hands every output line (stdout and stderr)
// to line. Tests replace it.
type execFunc func(ctx context.Context, dir string, args []string, line func(string)) error

// runner runs one action at a time and keeps what the page shows: the
// running action, its progress, the last result and the log.
type runner struct {
	dir  string
	exec execFunc

	mu       sync.Mutex
	busy     string
	progress *progress
	result   *result
	log      []string
	subs     map[chan event]struct{}
	wp       string // last known WordPress state, see probeWP
}

// event goes to the page over /api/events: a state change or a log line.
type event struct {
	kind string // "state" | "log"
	data any
}

func newRunner(dir string, ex execFunc) *runner {
	return &runner{dir: dir, exec: ex, subs: map[chan event]struct{}{}, wp: "off"}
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
	r.busy, r.result = name, nil
	r.progress = &progress{Kind: "spin", Title: steps[0].title}
	r.mu.Unlock()
	r.broadcastState()

	go func() {
		var err error
		failed := -1
		for i, s := range steps {
			r.setProgress(&progress{Kind: "spin", Title: s.title})
			r.addLog("== " + s.title)
			if s.fn != nil {
				err = s.fn(context.Background(), r.addLog)
			} else {
				err = r.exec(context.Background(), r.dir, s.args, r.addLog)
			}
			if err != nil {
				failed = i
				r.addLog("BŁĄD: " + err.Error())
				break
			}
		}
		res := finish(err, failed)
		r.mu.Lock()
		r.busy, r.progress, r.result = "", nil, res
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

func (r *runner) addLog(line string) {
	line = time.Now().Format("15:04:05") + "  " + line
	r.mu.Lock()
	r.log = append(r.log, line)
	if len(r.log) > maxLog {
		r.log = r.log[len(r.log)-maxLog:]
	}
	r.mu.Unlock()
	r.send(event{"log", line})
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

func (r *runner) state() state {
	r.mu.Lock()
	defer r.mu.Unlock()
	s := state{WP: r.wp, Progress: r.progress, Result: r.result}
	if r.busy != "" {
		b := r.busy
		s.Busy = &b
		// While starting or ending, the pill says so whatever Docker reports.
		switch b {
		case "start":
			s.WP = "starting"
		case "end":
			s.WP = "stopping"
		}
	}
	return s
}

func (r *runner) broadcastState() { r.send(event{"state", r.state()}) }

// send never blocks: a page that doesn't keep up loses events (it gets the
// full state with the next one anyway).
func (r *runner) send(e event) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for ch := range r.subs {
		select {
		case ch <- e:
		default:
		}
	}
}

// subscribe returns a channel of events, starting with the current state and
// the log so far; cancel stops it.
func (r *runner) subscribe() (ch chan event, history []string, cancel func()) {
	ch = make(chan event, 256)
	r.mu.Lock()
	r.subs[ch] = struct{}{}
	history = append([]string(nil), r.log...)
	r.mu.Unlock()
	return ch, history, func() {
		r.mu.Lock()
		delete(r.subs, ch)
		r.mu.Unlock()
	}
}

// dockerExec runs docker for real, merging stdout and stderr line by line.
// Progress lines ending in \r (restic, git) count as lines too.
func dockerExec(ctx context.Context, dir string, args []string, line func(string)) error {
	cmd := exec.CommandContext(ctx, "docker", args...)
	cmd.Dir = dir
	hideWindow(cmd)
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
