package main

import (
	"context"
	"os/exec"
	"strings"
	"time"
)

// probeWP asks Docker whether the wordpress container runs: "running",
// "off" (stopped, never created, or Docker itself not running), or
// "unknown" when Docker runs but doesn't answer clearly (an error, a
// timeout). The buttons are offered only for "running".
func probeWP(ctx context.Context) string {
	tctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(tctx, "docker", "inspect", "-f", "{{.State.Running}}", "wordpress")
	out, err := cmd.CombinedOutput()
	text := strings.TrimSpace(string(out))
	switch {
	case err == nil && text == "true":
		return "running"
	case err == nil && text == "false":
		return "off"
	case strings.Contains(text, "No such object") || strings.Contains(text, "No such container"):
		return "off"
	case !engineUp(ctx):
		return "off"
	}
	return "unknown"
}

// engineUp reports whether the Docker engine answers.
func engineUp(ctx context.Context) bool {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return exec.CommandContext(ctx, "docker", "info", "--format", "{{.ServerVersion}}").Run() == nil
}

// watchWP keeps the runner's WordPress state current (WordPress can also be
// started or stopped outside the panel, e.g. with make).
func watchWP(ctx context.Context, r *runner, probe func(context.Context) string, every time.Duration) {
	for {
		r.setWP(probe(ctx))
		select {
		case <-ctx.Done():
			return
		case <-time.After(every):
		}
	}
}
