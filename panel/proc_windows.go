package main

import (
	"os/exec"
	"syscall"
)

// hideWindow: the panel is built without a console on Windows, and every
// console program it starts (docker) would otherwise open its own window.
func hideWindow(cmd *exec.Cmd) {
	const createNoWindow = 0x08000000
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: createNoWindow}
}
