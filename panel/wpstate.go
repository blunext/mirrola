package main

import (
	"context"
	"os/exec"
	"strings"
	"time"
)

// probeWP asks Docker whether the wordpress container runs: "running" or
// "off" (also when Docker itself isn't running). While an action runs, the
// page shows "starting"/"stopping" from the action instead.
func probeWP(ctx context.Context) string {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "docker", "inspect", "-f", "{{.State.Running}}", "wordpress")
	hideWindow(cmd)
	out, err := cmd.Output()
	if err == nil && strings.TrimSpace(string(out)) == "true" {
		return "running"
	}
	return "off"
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
