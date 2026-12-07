//go:build linux || windows

package main

import (
	"context"
	"runtime"
	"time"
)

// watchNative is watch for this machine, lite, without the probe.
func watchNative(ctx context.Context, i int, interval time.Duration, out chan<- frameMsg) {
	wait := interval / 4 // the second round soon, as the probe has it
	for {
		if !send(ctx, out, frameMsg{host: i, status: "live", sample: parseSample(nativeSections(), time.Now())}) {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		wait = interval
	}
}

// unameArch is the machine as uname -m says it.
func unameArch() string {
	switch runtime.GOARCH {
	case "amd64":
		return "x86_64"
	case "arm64":
		return "aarch64"
	}
	return runtime.GOARCH
}
