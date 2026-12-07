//go:build !windows

package main

import (
	"os"
	"os/exec"
	"syscall"
)

// lockFile takes f's lock, if no one has it: whether it did.
func lockFile(f *os.File) bool {
	return syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) == nil
}

// startDetached starts a program, its output to out, in a session of its
// own, so it outlives whoever started it: herdr may end a hook's process
// group once the hook returns.
func startDetached(path string, args []string, out *os.File) (*os.Process, error) {
	cmd := exec.Command(path, args...)
	cmd.Stdout, cmd.Stderr = out, out
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return cmd.Process, nil
}

// become replaces this program with another (exec). It only returns if it
// couldn't.
func become(path string, argv, env []string) error {
	return syscall.Exec(path, argv, env)
}

// hideConsole: only Windows opens a console window for a program.
func hideConsole(cmd *exec.Cmd) {}
