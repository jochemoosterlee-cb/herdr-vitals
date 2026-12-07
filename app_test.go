package main

import (
	"bytes"
	"context"
	"encoding/json"
	"math/rand"
	"os"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"
)

// The app mod pins the version it downloads; this build says it's that one.
func TestAppVersionIsThePlugins(t *testing.T) {
	toml, err := os.ReadFile("herdr-plugin.toml")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`(?m)^version = "([^"]+)"`).FindSubmatch(toml)
	if m == nil || string(m[1]) != appVersion {
		t.Fatalf("appVersion %q, herdr-plugin.toml %q", appVersion, m)
	}
	js, err := os.ReadFile("app/mods/vitals/main.js")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(js), `const VITALS_VERSION = "`+appVersion+`"`) {
		t.Fatalf("app/mods/vitals/main.js doesn't pin %s", appVersion)
	}
}

func appRun(t *testing.T, req string) map[string]any {
	t.Helper()
	var out bytes.Buffer
	if err := runApp(context.Background(), withDefaults(config{}), []string{req}, &out); err != nil {
		t.Fatal(err)
	}
	var res map[string]any
	if err := json.Unmarshal(out.Bytes(), &res); err != nil {
		t.Fatalf("%v: %s", err, out.String())
	}
	return res
}

// A demo machine reads as a real one would: each core, a couple of minutes
// to draw, its disks; a machine that's down says so.
func TestAppDemoReading(t *testing.T) {
	t.Setenv("HERDR_PLUGIN_STATE_DIR", t.TempDir())
	names := appRun(t, `{"op":"machines"}`)["machines"].([]any)
	if len(names) < 3 {
		t.Fatalf("machines %v", names)
	}
	r := appRun(t, `{"op":"now","demo":true,"machine":"atlas"}`)
	if r["host"] != "atlas" || r["warming"] != false || len(r["perCore"].([]any)) != int(r["cores"].(float64)) {
		t.Fatalf("atlas: %v %v %v", r["host"], r["warming"], r["cores"])
	}
	if len(r["history"].([]any)) < 100 || len(r["disks"].([]any)) == 0 {
		t.Fatalf("history %d, disks %d", len(r["history"].([]any)), len(r["disks"].([]any)))
	}
	for _, d := range demoMachines {
		if d.down != "" || d.auth != "" {
			if res := appRun(t, `{"op":"now","demo":true,"machine":"`+d.Name+`"}`); res["error"] == nil {
				t.Fatalf("%s should say it's not answering", d.Name)
			}
		}
	}
}

// A first reading has nothing to tell CPU from (on Linux); the next has
// each core.
func TestAppDescribeWarmsUp(t *testing.T) {
	d := demoMachines[0]
	st := &demoState{cores: make([]cpuTimes, d.cores), procs: make([]float64, len(d.procs))}
	a := d.round(st, newRand(), nowFixed(), 1e9)
	b := d.round(st, newRand(), nowFixed().Add(1e9), 1e9)
	if r := describe(a, nil, nil, nil, 0); !r.Warming || len(r.PerCore) != 0 {
		t.Fatal("a first reading should be warming up")
	}
	if r := describe(b, a, nil, nil, 0); r.Warming || len(r.PerCore) != d.cores || r.CPU <= 0 {
		t.Fatalf("second: warming %v cores %d cpu %v", r.Warming, len(r.PerCore), r.CPU)
	}
}

func newRand() *rand.Rand { return rand.New(rand.NewSource(1)) }
func nowFixed() time.Time { return time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC) }

// For the details: the busiest processes, the last day and when a disk
// fills, as the popup has them; none of it unless asked.
func TestAppDetails(t *testing.T) {
	t.Setenv("HERDR_PLUGIN_STATE_DIR", t.TempDir())
	r := appRun(t, `{"op":"now","demo":true,"machine":"gpu-box","top":5,"day":true}`)
	top := r["top"].([]any)
	if len(top) == 0 || len(top) > 5 || top[0].(map[string]any)["name"] == "" {
		t.Fatalf("top %v", top)
	}
	if len(r["day"].([]any)) < 600 {
		t.Fatalf("day %d", len(r["day"].([]any)))
	}
	full := ""
	for _, d := range r["disks"].([]any) {
		if f, ok := d.(map[string]any)["full"].(string); ok {
			full = f
		}
	}
	if full == "" {
		t.Fatalf("no disk filling on gpu-box: %v", r["disks"])
	}
	plain := appRun(t, `{"op":"now","demo":true,"machine":"gpu-box"}`)
	if len(plain["top"].([]any)) != 0 || plain["day"] != nil {
		t.Fatalf("not asked for: top %v, day %v", plain["top"], plain["day"] != nil)
	}
	ai := appRun(t, `{"op":"ai","demo":true}`)
	accts := ai["accounts"].([]any)
	if len(accts) != 3 || len(accts[0].(map[string]any)["limits"].([]any)) == 0 || len(accts[0].(map[string]any)["usage"].([]any)) != 288 {
		t.Fatalf("accounts %v", accts)
	}
}

// This machine's processes, read natively, come out with a rate from the
// second reading.
func TestNativeProcs(t *testing.T) {
	if !nativeLite() {
		t.Skip("read with the probe here")
	}
	a := parseSample(map[string][]string{"os": {runtime.GOOS}, "procs": nativeProcs()}, time.Now())
	if len(a.Procs) < 5 {
		t.Fatalf("%d processes", len(a.Procs))
	}
	self := false
	for _, p := range a.Procs {
		if p.PID == os.Getpid() {
			self = p.RSS > 0 && p.Threads > 0 && p.Name != ""
		}
	}
	if !self {
		t.Fatal("this test isn't among them, with its memory, threads and name")
	}
}
