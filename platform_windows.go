package main

import (
	"errors"
	"os"
	"os/exec"
	"syscall"

	"golang.org/x/sys/windows"
)

// readProcessEnv: another process's environment isn't to be had on Windows
// without reading its memory. The agents' accounts are found without it.
func readProcessEnv(pid int) (map[string]string, error) {
	return nil, errors.New("a process's environment isn't readable on Windows")
}

// processExe is the program a process runs.
func processExe(pid int) (string, error) {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return "", err
	}
	defer windows.CloseHandle(h)
	buf := make([]uint16, windows.MAX_LONG_PATH)
	n := uint32(len(buf))
	if err := windows.QueryFullProcessImageName(h, 0, &buf[0], &n); err != nil {
		return "", err
	}
	return windows.UTF16ToString(buf[:n]), nil
}

// openFiles: not listed on Windows.
func openFiles(pid int) []string { return nil }

// samplerUnit: on Windows the sampler starts as is, detached.
func samplerUnit(self, logPath string) *exec.Cmd { return nil }

// lockFile takes f's lock, if no one has it: whether it did. Windows lets
// it go when the file is closed or the process ends.
func lockFile(f *os.File) bool {
	var ol windows.Overlapped
	return windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &ol) == nil
}

// startDetached starts a program, its output to out, with no console and
// in a process group of its own, so it outlives whoever started it; out of
// their job too, where the job allows it (the app's exec may end a job's
// processes when it's done).
func startDetached(path string, args []string, out *os.File) (*os.Process, error) {
	var err error
	for _, breakaway := range []uint32{windows.CREATE_BREAKAWAY_FROM_JOB, 0} {
		cmd := exec.Command(path, args...)
		cmd.Stdout, cmd.Stderr = out, out
		cmd.SysProcAttr = &syscall.SysProcAttr{
			CreationFlags: windows.CREATE_NEW_PROCESS_GROUP | windows.DETACHED_PROCESS | breakaway,
			HideWindow:    true,
		}
		// A job that doesn't allow breaking away refuses the start: then as is.
		if err = cmd.Start(); err == nil {
			return cmd.Process, nil
		}
	}
	return nil, err
}

// become runs another program in this one's place, as near as Windows has
// it (there's no exec): with this console and environment, and exits as
// it does. It only returns if it couldn't start it.
func become(path string, argv, env []string) error {
	cmd := exec.Command(path, argv[1:]...)
	cmd.Env, cmd.Stdin, cmd.Stdout, cmd.Stderr = env, os.Stdin, os.Stdout, os.Stderr
	if err := cmd.Start(); err != nil {
		return err
	}
	_ = cmd.Wait()
	os.Exit(cmd.ProcessState.ExitCode())
	return nil
}

// hideConsole keeps a console program this starts from opening a window
// of its own, where this one has no console to lend it.
func hideConsole(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW, HideWindow: true}
}
