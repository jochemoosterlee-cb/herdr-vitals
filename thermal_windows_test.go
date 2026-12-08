package main

import (
	"os"
	"testing"
	"time"
)

// The thermal zones, where there are any, are believable; the hottest is
// kept in the state folder, a reading takes it from there while it's
// fresh, and a sample takes it as its temperature.
func TestThermalZones(t *testing.T) {
	q := openThermal()
	if q != nil {
		zones := q.zones()
		for _, c := range zones {
			if c < -73 || c > 147 {
				t.Errorf("zone at %v °C", c)
			}
		}
		t.Logf("thermal zones %v", zones)
		q.close()
	}
	t.Setenv("HERDR_PLUGIN_STATE_DIR", t.TempDir())
	now := time.Now()
	lines := thermalLines(now) // none kept: read here
	if _, err := os.Stat(thermalPath()); err != nil {
		t.Fatalf("not kept: %v", err)
	}
	if q != nil && len(lines) != 1 {
		t.Errorf("hottest %v", lines)
	}
	writeThermal([]float64{40, 85.5})
	if got := thermalLines(time.Now()); len(got) != 1 || got[0] != "85500" {
		t.Errorf("kept reading %v", got)
	}
	s := parseSample(map[string][]string{"temp": {"85500"}}, now)
	if s.TempC != 85.5 || tempLevel(s.TempC) != levelWarn {
		t.Errorf("temp %v, level %v", s.TempC, tempLevel(s.TempC))
	}
}
