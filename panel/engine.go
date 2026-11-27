package main

import (
	"context"
	"errors"
	"os/exec"
	"runtime"
	"time"
)

// The Docker engine comes from Docker Desktop or Rancher Desktop (the
// owner's Mac). Neither has to run all the time: "Zacznij pracę" starts it
// and "Zakończ pracę" stops it again, but only when the panel started it
// (other containers may need it otherwise).

// Within the step limit (limitCompose).
const engineWait = 3 * time.Minute

// engineUp reports whether the Docker engine answers.
func engineUp(ctx context.Context) bool {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "docker", "info", "--format", "{{.ServerVersion}}")
	hideWindow(cmd)
	return cmd.Run() == nil
}

// hasDockerDesktop reports whether docker has Docker Desktop's "desktop"
// command (Rancher Desktop's docker hasn't), checked quietly so its absence
// doesn't land in the log as "unknown command".
func hasDockerDesktop(ctx context.Context) bool {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "docker", "desktop", "version")
	hideWindow(cmd)
	return cmd.Run() == nil
}

// tryCmd runs a command (if it exists) and reports whether it succeeded.
func tryCmd(ctx context.Context, line func(string), name string, args ...string) bool {
	path, err := exec.LookPath(name)
	if err != nil {
		return false
	}
	cmd := exec.CommandContext(ctx, path, args...)
	hideWindow(cmd)
	out, err := cmd.CombinedOutput()
	if len(out) > 0 {
		line(string(out))
	}
	return err == nil
}

// startEngine starts the engine when it isn't running and waits for it.
// started says whether it had to.
func startEngine(ctx context.Context, line func(string)) (started bool, err error) {
	if engineUp(ctx) {
		line("Docker już działa.")
		return false, nil
	}
	switch {
	case hasDockerDesktop(ctx) && tryCmd(ctx, line, "docker", "desktop", "start"):
		line("Uruchomiono Docker Desktop.")
	case tryCmd(ctx, line, "rdctl", "start"):
		line("Uruchomiono Rancher Desktop.")
	case openApp(ctx, line):
		line("Otworzono aplikację Dockera.")
	default:
		return false, errors.New("nie znalazłem Docker Desktop ani Rancher Desktop")
	}
	deadline := time.Now().Add(engineWait)
	for time.Now().Before(deadline) {
		if engineUp(ctx) {
			line("Docker gotowy.")
			return true, nil
		}
		select {
		case <-ctx.Done():
			return true, ctx.Err()
		case <-time.After(3 * time.Second):
		}
	}
	return true, errors.New("Docker nie wystartował w ciągu 3 minut")
}

// openApp is the last resort when neither CLI is there.
func openApp(ctx context.Context, line func(string)) bool {
	switch runtime.GOOS {
	case "darwin":
		return tryCmd(ctx, line, "open", "-a", "Docker") || tryCmd(ctx, line, "open", "-a", "Rancher Desktop")
	case "windows":
		// A GUI program: started, not waited for (it keeps running).
		cmd := exec.Command(`C:\Program Files\Docker\Docker\Docker Desktop.exe`)
		if cmd.Start() != nil {
			return false
		}
		go cmd.Wait() //nolint:errcheck // only reaps the process
		return true
	}
	return false
}

// stopEngine stops Docker Desktop or Rancher Desktop.
func stopEngine(ctx context.Context, line func(string)) error {
	if (hasDockerDesktop(ctx) && tryCmd(ctx, line, "docker", "desktop", "stop")) || tryCmd(ctx, line, "rdctl", "shutdown") {
		return nil
	}
	return errors.New("nie umiem wyłączyć Dockera (ani docker desktop, ani rdctl)")
}
