package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
)

// shell runs a --exec command with cmd.exe, passing the line exactly as written: Go's usual
// argument quoting (\") is not something cmd.exe understands.
func shell(cmd string) *exec.Cmd {
	comspec := os.Getenv("ComSpec")
	if comspec == "" {
		comspec = filepath.Join(os.Getenv("SystemRoot"), "System32", "cmd.exe")
	}
	c := exec.Command(comspec)
	c.SysProcAttr = &syscall.SysProcAttr{CmdLine: `cmd /S /C "` + cmd + `"`}
	return c
}
