//go:build !windows

package main

import (
	"context"
	"time"
)

// The thermal zones are read on Windows only: Linux has /sys's, in the
// probe's temp section already.
func thermalLines(now time.Time) []string { return nil }

func keepThermal(ctx context.Context) {}

// keptCPUTemp: the probe's round has the temperature itself, where it reads one.
func keptCPUTemp(now time.Time) float64 { return 0 }
