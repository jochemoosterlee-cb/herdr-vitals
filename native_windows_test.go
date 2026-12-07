package main

import (
	"runtime"
	"testing"
	"time"
)

// Read with the system's own calls, this machine comes out as a sample
// like Linux's: each core, memory, a fixed drive, and CPU from two rounds.
func TestNativeWindows(t *testing.T) {
	a := parseSample(nativeSections(), time.Now())
	time.Sleep(200 * time.Millisecond)
	b := parseSample(nativeSections(), time.Now())
	if b.OS != "windows" || b.Hostname == "" || b.Release == "" || b.Arch == "" {
		t.Fatalf("os %q host %q release %q arch %q", b.OS, b.Hostname, b.Release, b.Arch)
	}
	if b.Cores != runtime.NumCPU() || len(b.PerCore) != b.Cores {
		t.Errorf("cores %d (%d listed), NumCPU %d", b.Cores, len(b.PerCore), runtime.NumCPU())
	}
	if b.MemTotal == 0 || b.MemAvail == 0 || b.MemAvail > b.MemTotal {
		t.Errorf("memory %d of %d available", b.MemAvail, b.MemTotal)
	}
	if b.SwapUsed > b.SwapTotal {
		t.Errorf("swap %d of %d", b.SwapUsed, b.SwapTotal)
	}
	if len(b.Disks) == 0 || b.Disks[0].Size == 0 {
		t.Errorf("disks %v", b.Disks)
	}
	if b.Uptime <= 0 {
		t.Errorf("uptime %v", b.Uptime)
	}
	v := derive(a, b)
	if v.CPU < 0 || v.CPU > 100 || len(v.Cores) != b.Cores {
		t.Errorf("cpu %v, %d cores", v.CPU, len(v.Cores))
	}
}
