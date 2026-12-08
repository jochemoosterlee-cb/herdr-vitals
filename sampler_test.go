package main

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"
)

func TestAMinuteIsItsMean(t *testing.T) {
	var m minute
	base := time.Date(2026, 10, 20, 12, 0, 0, 0, time.UTC).Unix()
	for i, cpu := range []float64{10, 20, 90} { // 12:00:00, :20, :40
		if _, ended := m.add(point{T: base + int64(i*20), CPU: cpu, Mem: 50}); ended {
			t.Fatal("a minute ended inside itself")
		}
	}
	done, ended := m.add(point{T: base + 61, CPU: 5})
	if !ended || done.T != base || done.CPU != 40 || done.CPUMax != 90 || done.Mem != 50 {
		t.Fatalf("%+v %v", done, ended)
	}
}

func TestADayAcrossTheWidth(t *testing.T) {
	now := time.Date(2026, 10, 20, 12, 0, 0, 0, time.UTC)
	ps := []point{
		{T: now.Add(-23 * time.Hour).Unix(), CPU: 30},
		{T: now.Add(-1 * time.Minute).Unix(), CPU: 70},
		{T: now.Add(-2 * time.Minute).Unix(), CPU: 50},
		{T: now.Add(-48 * time.Hour).Unix(), CPU: 99}, // older than a day: not shown
	}
	cols := dayColumns(ps, 24, now, func(p point) float64 { return p.CPU })
	if cols[0] != -1 || cols[1] != 30 || cols[23] != 70 {
		t.Errorf("%v", cols)
	}
	empty := 0
	for _, c := range cols {
		if c == -1 {
			empty++
		}
	}
	if empty != 22 {
		t.Errorf("%d columns empty, want 22: where the sampler wasn't", empty)
	}
}

// Said once; not again until it's eased well off; then again.
func TestAlertsSayItOnce(t *testing.T) {
	t.Setenv("HERDR_PLUGIN_STATE_DIR", t.TempDir())
	var said []string
	a := loadAlerts()
	a.notify = func(_, body string) { said = append(said, body) }
	tg := target{Name: "atlas"}
	s := &sample{At: time.Now(), MemTotal: 100 * gib, MemAvail: 5 * gib,
		Disks: []disk{{Mount: "/data", Size: 100 * gib, Used: 95 * gib, Avail: 5 * gib}}}
	v := vitals{Mem: 95}
	fills := map[string]time.Duration{"/data": 6 * time.Hour}
	a.check(tg, s, v, nil, fills)
	a.check(tg, s, v, nil, fills)
	if len(said) != 3 {
		t.Fatalf("said %q", said)
	}
	for _, want := range []string{"memory at 95%", "/data is 95% full", "/data will be full in ~6h"} {
		if !strings.Contains(strings.Join(said, "|"), want) {
			t.Errorf("didn't say %q: %q", want, said)
		}
	}
	// Down to 85%: below the line, but not well below. Nothing new.
	a.check(tg, s, vitals{Mem: 85}, nil, fills)
	// Well below, then back up: said again.
	a.check(tg, s, vitals{Mem: 60}, nil, fills)
	a.check(tg, s, vitals{Mem: 93}, nil, fills)
	if n := strings.Count(strings.Join(said, "|"), "memory at"); n != 2 {
		t.Errorf("memory said %d times: %q", n, said)
	}
	// What's been said outlives a restart.
	b := loadAlerts()
	b.notify = func(_, body string) { said = append(said, "again: "+body) }
	b.check(tg, s, vitals{Mem: 93}, nil, fills)
	if strings.Contains(strings.Join(said, "|"), "again:") {
		t.Errorf("said again after a restart: %q", said)
	}
}

// CPU is said only when it's been flat out the whole two minutes, not for a
// spike, nor before there's two minutes to go by.
func TestCPUAlertsWantTwoMinutes(t *testing.T) {
	t.Setenv("HERDR_PLUGIN_STATE_DIR", t.TempDir())
	var said []string
	a := loadAlerts()
	a.notify = func(_, body string) { said = append(said, body) }
	now := time.Now()
	var recent []point
	for i := 30; i >= 0; i-- { // a minute: not enough to go by
		recent = append(recent, point{T: now.Add(-time.Duration(i) * 2 * time.Second).Unix(), CPU: 97})
	}
	s := &sample{At: now}
	a.check(target{Name: "x"}, s, vitals{}, recent, nil)
	if len(said) != 0 {
		t.Fatalf("said after a minute: %q", said)
	}
	for i := 90; i > 30; i-- {
		recent = append([]point{{T: now.Add(-time.Duration(i) * 2 * time.Second).Unix(), CPU: 96}}, recent...)
	}
	a.check(target{Name: "x"}, s, vitals{}, recent, nil)
	if len(said) != 1 || !strings.Contains(said[0], "CPU at 9") {
		t.Errorf("said %q", said)
	}
}

func TestOneSamplerAtATime(t *testing.T) {
	t.Setenv("HERDR_PLUGIN_STATE_DIR", t.TempDir())
	if samplerRunning() {
		t.Fatal("running before it's started")
	}
	held := lockSampler()
	if held == nil {
		t.Fatal("couldn't take the lock")
	}
	if !samplerRunning() || lockSampler() != nil {
		t.Error("a second took the lock")
	}
	held.Close()
	if samplerRunning() {
		t.Error("the lock outlived its holder")
	}
}

// The monitor opens on the sampler's graphs, if they're fresh; stale ones
// would hide a gap.
func TestGraphsStartFromTheSampler(t *testing.T) {
	t.Setenv("HERDR_PLUGIN_STATE_DIR", t.TempDir())
	tg := target{Name: "x", SSH: "me@x"}
	now := time.Now()
	var ps []point
	for i := 100; i > 0; i-- {
		ps = append(ps, point{T: now.Add(-time.Duration(i) * 2 * time.Second).Unix(), CPU: float64(i)})
	}
	if err := writePoints(tg, "recent", ps); err != nil {
		t.Fatal(err)
	}
	var h history
	h.seed(freshRecent(tg, 2*time.Second, now))
	if len(h.CPU.vals) != 100 || h.CPU.vals[99] != 1 {
		t.Errorf("seeded %d", len(h.CPU.vals))
	}
	if got := freshRecent(tg, 2*time.Second, now.Add(time.Minute)); got != nil {
		t.Error("a minute-old history counted as fresh")
	}
}

// A minute's temperature is over the points that had one; none, a gap.
func TestAMinutesTemperature(t *testing.T) {
	var m minute
	base := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC).Unix()
	m.add(point{T: base, CPUTemp: 80, GPUTemp: 50})
	m.add(point{T: base + 20, CPUTemp: 96})
	m.add(point{T: base + 40})
	done, _ := m.add(point{T: base + 61})
	if done.CPUTemp != 88 || done.CPUTempMax != 96 || done.GPUTemp != 50 {
		t.Fatalf("%+v", done)
	}
	done, _ = m.add(point{T: base + 121})
	if done.CPUTemp != 0 || done.CPUTempMax != 0 || done.GPUTemp != 0 {
		t.Fatalf("a minute without temperatures got %+v", done)
	}
}

// Files from before temperatures still load; points without one leave it out.
func TestPointsWithoutTemperatures(t *testing.T) {
	var ps []point
	if err := json.Unmarshal([]byte(`[{"t":1,"c":10,"l":0,"m":50,"n":0,"d":0}]`), &ps); err != nil || len(ps) != 1 || ps[0].CPU != 10 || ps[0].CPUTemp != 0 {
		t.Fatalf("%v %+v", err, ps)
	}
	data, _ := json.Marshal(point{T: 1, CPU: 10})
	if strings.Contains(string(data), "tc") || strings.Contains(string(data), "tg") {
		t.Errorf("%s", data)
	}
}

// The GPU's temperature only from the app's nvidia-smi cache while it's
// fresh: the sampler never asks nvidia-smi.
func TestSampledTemps(t *testing.T) {
	t.Setenv("HERDR_PLUGIN_STATE_DIR", t.TempDir())
	now := time.Now()
	local := target{Name: "this", Origin: "this"}
	if c, g := sampledTemps(local, &sample{At: now, TempC: 71.26}); c != 71.3 || g != 0 {
		t.Fatalf("%v %v", c, g)
	}
	if err := os.WriteFile(gpuCachePath(), []byte("12, 300, 8188, 54\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, g := sampledTemps(local, &sample{At: now}); g != 54 {
		t.Fatalf("fresh cache: %v", g)
	}
	if _, g := sampledTemps(local, &sample{At: now.Add(time.Minute)}); g != 0 {
		t.Fatalf("stale cache: %v", g)
	}
	if _, g := sampledTemps(local, &sample{At: now, GPUs: []gpu{{Temp: 61}, {Temp: 66}}}); g != 66 {
		t.Fatalf("the round's own: %v", g)
	}
}

func TestTemperatureLevels(t *testing.T) {
	for c, want := range map[float64]level{94: levelOK, 95: levelWarn, 96: levelWarn, 99.9: levelWarn, 100: levelHot, 101: levelHot} {
		if got := tempLevel(c); got != want {
			t.Errorf("%v°C: %v, want %v", c, got, want)
		}
	}
}

// 94 °C on a laptop's turbo is nothing to say; 96 is a look, 101 hot.
func TestTemperatureInHealth(t *testing.T) {
	for c, want := range map[float64]level{94: levelOK, 96: levelWarn, 101: levelHot} {
		s := &sample{TempC: c, MemTotal: 100, MemAvail: 80}
		var h history
		l, why := health(s, derive(nil, s), &h, nil)
		if l != want || (want != levelOK && why != "temperature") {
			t.Errorf("%v°C: %v %q, want %v", c, l, why, want)
		}
		s = &sample{GPUs: []gpu{{Temp: c}}, MemTotal: 100, MemAvail: 80}
		if l, _ := health(s, derive(nil, s), &h, nil); l != want {
			t.Errorf("GPU %v°C: %v, want %v", c, l, want)
		}
	}
}
