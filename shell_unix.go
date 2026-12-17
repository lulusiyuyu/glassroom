//go:build !windows

package main

import "os/exec"

// shell runs a --exec command with sh.
func shell(cmd string) *exec.Cmd { return exec.Command("sh", "-c", cmd) }
