//go:build !windows

package main

import "errors"

// The dev processes are read on Windows only, for now.
func devRead() ([]*devProc, devSource, error) {
	return nil, nil, errors.New("dev processes are read on Windows only")
}

func devKill(pid int) (bool, string) { return false, "dev processes are stopped on Windows only" }
