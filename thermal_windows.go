package main

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// The CPU's temperature on Windows, without admin rights or a driver: the
// ACPI thermal zones, as the performance counters have them
// (\Thermal Zone Information(*)\Temperature, in Kelvin). It's the zone the
// firmware cools by, near the CPU on a laptop, not a core's own sensor; with
// several zones, the hottest is taken. WMI's MSAcpi_ThermalZoneTemperature
// wants admin; this doesn't.
//
// A process's first counter costs PDH a quarter of a second of CPU; a
// reading after that, a few milliseconds. So the sampler, which runs while
// the app reads, keeps one query open and writes the temperature to a file
// every few seconds, while the app is being read; each of the app's
// readings (a process of its own) takes it from there.

var (
	pdhDLL                         = windows.NewLazySystemDLL("pdh.dll")
	procPdhOpenQueryW              = pdhDLL.NewProc("PdhOpenQueryW")
	procPdhAddEnglishCounterW      = pdhDLL.NewProc("PdhAddEnglishCounterW")
	procPdhCollectQueryData        = pdhDLL.NewProc("PdhCollectQueryData")
	procPdhGetFormattedCounterArrW = pdhDLL.NewProc("PdhGetFormattedCounterArrayW")
	procPdhCloseQuery              = pdhDLL.NewProc("PdhCloseQuery")
)

const (
	pdhFmtDouble = 0x00000200
	pdhMoreData  = 0x800007D2
)

// pdhItem is PDH_FMT_COUNTERVALUE_ITEM_W with a double (64-bit Windows).
type pdhItem struct {
	Name    *uint16
	CStatus uint32
	_       uint32
	Value   float64
}

// thermalQuery is an open query of every thermal zone's temperature.
type thermalQuery struct{ q, c uintptr }

func openThermal() *thermalQuery {
	if pdhDLL.Load() != nil {
		return nil
	}
	var t thermalQuery
	if r, _, _ := procPdhOpenQueryW.Call(0, 0, uintptr(unsafe.Pointer(&t.q))); r != 0 {
		return nil
	}
	path, _ := windows.UTF16PtrFromString(`\Thermal Zone Information(*)\Temperature`)
	if r, _, _ := procPdhAddEnglishCounterW.Call(t.q, uintptr(unsafe.Pointer(path)), 0, uintptr(unsafe.Pointer(&t.c))); r != 0 {
		t.close()
		return nil
	}
	return &t
}

func (t *thermalQuery) close() { procPdhCloseQuery.Call(t.q) }

// zones is each thermal zone's temperature now, in °C.
func (t *thermalQuery) zones() []float64 {
	if r, _, _ := procPdhCollectQueryData.Call(t.q); r != 0 {
		return nil
	}
	var size, n uint32
	if r, _, _ := procPdhGetFormattedCounterArrW.Call(t.c, pdhFmtDouble, uintptr(unsafe.Pointer(&size)), uintptr(unsafe.Pointer(&n)), 0); r != pdhMoreData || size == 0 {
		return nil
	}
	buf := make([]uint64, (size+7)/8) // 8-aligned, for the doubles
	if r, _, _ := procPdhGetFormattedCounterArrW.Call(t.c, pdhFmtDouble, uintptr(unsafe.Pointer(&size)), uintptr(unsafe.Pointer(&n)), uintptr(unsafe.Pointer(&buf[0]))); r != 0 {
		return nil
	}
	var out []float64
	for _, it := range unsafe.Slice((*pdhItem)(unsafe.Pointer(&buf[0])), n) {
		// Valid or new data; a zone that says 0 K (or nonsense) has no sensor.
		if it.CStatus > 1 || it.Value < 200 || it.Value > 420 {
			continue
		}
		out = append(out, it.Value-273.15)
	}
	return out
}

// cpuTempKept is how often the sampler reads the temperature; cpuTempStale,
// how old the file may get before a reading reads it itself (no sampler).
const (
	cpuTempKept  = 5 * time.Second
	cpuTempStale = 30 * time.Second
)

func thermalPath() string { return filepath.Join(stateDir(), "app-temp.txt") }

// writeThermal keeps the hottest zone, in millidegrees, as the probe's temp
// section has it; nothing where there's no zone.
func writeThermal(zones []float64) []string {
	var hottest float64
	for _, z := range zones {
		hottest = max(hottest, z)
	}
	var lines []string
	if hottest > 0 {
		lines = []string{strconv.Itoa(int(hottest * 1000))}
	}
	if os.MkdirAll(stateDir(), 0o700) == nil {
		tmp := thermalPath() + "." + strconv.Itoa(os.Getpid())
		if os.WriteFile(tmp, []byte(strings.Join(lines, "\n")), 0o600) == nil {
			_ = os.Rename(tmp, thermalPath())
		}
	}
	return lines
}

// thermalLines is the CPU's temperature for a reading: the sampler's, or
// where it hasn't written one for a while, read here (and kept for the
// next).
func thermalLines(now time.Time) []string {
	if fi, err := os.Stat(thermalPath()); err == nil && now.Sub(fi.ModTime()) < cpuTempStale && !fi.ModTime().After(now.Add(time.Second)) {
		data, _ := os.ReadFile(thermalPath())
		return strings.Fields(string(data))
	}
	t := openThermal()
	if t == nil {
		return writeThermal(nil)
	}
	defer t.close()
	return writeThermal(t.zones())
}

// keptThermal is the sampler's last reading, for its history.
var keptThermal struct {
	sync.Mutex
	c  float64
	at time.Time
}

// keptCPUTemp is the sampler's last reading of the temperature, if it's a
// recent one; 0 if not.
func keptCPUTemp(now time.Time) float64 {
	keptThermal.Lock()
	defer keptThermal.Unlock()
	if now.Sub(keptThermal.at) > 3*cpuTempKept {
		return 0
	}
	return keptThermal.c
}

// keepThermal is the sampler's: the temperature every few seconds. Its
// query is opened when the app first reads this machine (a quarter of a
// second's CPU, once); from then on it's read for as long as the sampler
// runs, for the history (a few milliseconds a read), and written for the
// app's readings while the app has read in the last few seconds (its
// window or status bar shown).
func keepThermal(ctx context.Context) {
	var t *thermalQuery
	tried := false
	defer func() {
		if t != nil {
			t.close()
		}
	}()
	tick := time.NewTicker(cpuTempKept)
	defer tick.Stop()
	for {
		fi, err := os.Stat(appAlivePath())
		alive := err == nil && time.Since(fi.ModTime()) < 3*cpuTempKept
		if alive && t == nil && !tried {
			tried, t = true, openThermal()
		}
		switch {
		case t != nil:
			zones := t.zones()
			hottest := 0.0
			for _, z := range zones {
				hottest = max(hottest, z)
			}
			keptThermal.Lock()
			keptThermal.c, keptThermal.at = hottest, time.Now()
			keptThermal.Unlock()
			if alive {
				writeThermal(zones)
			}
		case alive:
			writeThermal(nil) // none to read: the app's readings needn't try
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}
