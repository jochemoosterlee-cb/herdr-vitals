package main

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// The sampler reads every machine all the time, lightly (no processes, no
// temperatures: see script), so that:
//
//   - whatever opens next opens on full graphs (store.go),
//   - there's a day of history to look back on (z in the details),
//   - you're told when a machine runs low on CPU, memory or disk (alerts.go),
//   - and disks are written down for when they'll be full (disklog.go)
//     whether the monitor is open or not.
//
// Nothing to look after: herdr's startup hook starts it, and so does opening
// the monitor if it isn't running. A lock keeps it to one. It goes when herdr
// does, and when its program is rebuilt or updated it starts again as the
// new one.

func samplerLock() string { return filepath.Join(stateDir(), "sampler.lock") }

// lockSampler takes the sampler's lock, if no one has it: the file, held
// open for as long as the lock is wanted (Go opens it close-on-exec, so it's
// let go of on a restart). Nil if it's held.
func lockSampler() *os.File {
	if os.MkdirAll(stateDir(), 0o700) != nil {
		return nil
	}
	f, err := os.OpenFile(samplerLock(), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil
	}
	if !lockFile(f) {
		f.Close()
		return nil
	}
	return f
}

// samplerRunning is whether the sampler has its lock.
func samplerRunning() bool {
	f := lockSampler()
	if f == nil {
		return true
	}
	f.Close()
	return false
}

// ensureSampler starts the sampler, detached, if it isn't running and is
// wanted. Two at once is harmless: the second finds the lock taken and goes.
func ensureSampler(cfg config) {
	if !*cfg.Background || samplerRunning() {
		return
	}
	self, err := os.Executable()
	if err != nil {
		return
	}
	log, err := os.OpenFile(filepath.Join(stateDir(), "sampler.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer log.Close()
	// Where systemd-run is (Linux), a unit of its own: the app runs this
	// through herdr-core, a service that ends whatever a command leaves
	// behind, a new session included.
	if unit := samplerUnit(self, filepath.Join(stateDir(), "sampler.log")); unit != nil {
		_ = unit.Run()
		return
	}
	if p, err := startDetached(self, []string{"sampler"}, log); err == nil {
		_ = p.Release()
	}
}

// sampleCollector keeps the agents' logs read so far, across the sampler's
// rounds, so each look reads only what's new.
var sampleCollector = newCollector()

// sampled is what the sampler keeps of one machine.
type sampled struct {
	t      target
	prev   *sample
	recent []point
	day    []point
	minute minute
	dlog   *diskLog
}

// runSampler reads every machine until herdr goes (or ctx ends).
func runSampler(ctx context.Context) error {
	lock := lockSampler()
	if lock == nil {
		return nil // one is running
	}
	defer lock.Close()
	// The CPU's temperature, for the app's readings (Windows).
	go keepThermal(ctx)
	self, _ := os.Executable()
	started := modTime(self)
	alerts := loadAlerts()

	for ctx.Err() == nil {
		cfg, _ := loadConfig()
		if !*cfg.Background {
			return nil
		}
		// A round of watching, until the machines to watch may have changed
		// (a minute: herdr's saved machines, the config) or it's time to go.
		reason := sampleFor(ctx, cfg, alerts, time.Minute)
		switch {
		case reason == "herdr gone":
			return nil
		case modTime(self) != started:
			// Rebuilt or updated: become the new program. The lock goes with
			// this one (close-on-exec) and the new one takes it.
			lock.Close()
			return become(self, []string{self, "sampler"}, os.Environ())
		}
	}
	return nil
}

func modTime(path string) time.Time {
	fi, err := os.Stat(path)
	if err != nil {
		return time.Time{}
	}
	return fi.ModTime()
}

// sampleFor watches cfg's machines for about d, keeping what they say, and
// says why it stopped: "" when d is up, "herdr gone" when herdr is.
func sampleFor(ctx context.Context, cfg config, alerts *alerts, d time.Duration) string {
	ctx, cancel := context.WithCancel(ctx)
	// Every watcher gone, its probe ended and waited for, before this
	// returns: else a restart (exec) would leave their shells as zombies.
	var wg sync.WaitGroup
	defer wg.Wait()
	defer cancel()
	ts := targets(cfg)
	out := make(chan frameMsg, 64)
	hosts := make([]*sampled, len(ts))
	for i, t := range ts {
		hosts[i] = &sampled{t: t, recent: readPoints(t, "recent"), day: readPoints(t, "day"), dlog: openDiskLog(t)}
		wg.Add(1)
		go func() {
			defer wg.Done()
			watch(ctx, i, t, cfg.interval(), true, out)
		}()
	}
	done := time.After(d)
	alive := time.NewTicker(30 * time.Second)
	defer alive.Stop()
	// The accounts the agents are on: their limits, every few minutes.
	accountsDue := time.After(0)
	misses := 0
	for {
		select {
		case <-ctx.Done():
			return ""
		case <-done:
			return ""
		case <-accountsDue:
			accountsDue = time.After(limitsEvery)
			if *cfg.Alerts && *cfg.AIAlerts {
				u := sampleCollector.collect(ctx, time.Now())
				alerts.checkAccounts(u.Accounts, time.Now())
			}
		case <-alive.C:
			// herdr gone three times running (a minute and a half): go too;
			// unless the Herdr app's Vitals has read this machine lately.
			if herdrCall("ping", nil, nil) != nil && !appReadLately(time.Now()) {
				if misses++; misses >= 3 {
					return "herdr gone"
				}
			} else {
				misses = 0
			}
		case f := <-out:
			if f.sample != nil {
				hosts[f.host].take(f.sample, cfg, alerts)
			}
		}
	}
}

// take keeps a round of a machine: its point, its minute, its disks, and
// whether it calls for a toast.
func (h *sampled) take(s *sample, cfg config, a *alerts) {
	prev := h.prev
	if prev != nil && s.At.Sub(prev.At) > 3*cfg.interval()+10*time.Second {
		prev = nil
	}
	h.prev = s
	if prev == nil && s.OS != "darwin" {
		return // no rates yet
	}
	v := derive(prev, s)
	p := pointOf(s.At, v)
	p.CPUTemp, p.GPUTemp = sampledTemps(h.t, s)
	h.recent = append(h.recent, p)
	if len(h.recent) > recentKept {
		h.recent = h.recent[len(h.recent)-recentKept:]
	}
	_ = writePoints(h.t, "recent", h.recent)
	if m, ended := h.minute.add(p); ended {
		h.day = append(h.day, m)
		cutoff := s.At.Add(-dayWindow).Unix()
		for len(h.day) > 0 && (h.day[0].T < cutoff || len(h.day) > dayKept) {
			h.day = h.day[1:]
		}
		_ = writePoints(h.t, "day", h.day)
	}
	h.dlog.note(s)
	if *cfg.Alerts {
		a.check(h.t, s, v, h.recent, h.dlog.fills(s.At))
	}
}

// sampledTemps is a machine's CPU and GPU temperatures for its point, 0
// where there's none to be had cheaply. The sampler starts nothing for
// them:
//
//   - the CPU's is the round's own where the probe read one; on Windows
//     this machine's, the thermal zone the sampler reads every few seconds
//     anyway (keepThermal: one query kept open, a few milliseconds a read).
//   - the GPU's is the round's own where the probe asked nvidia-smi (a
//     machine over ssh); for this machine it's only the app's 10-second
//     nvidia-smi cache, and only while that's fresh: while the app's window
//     or status bar is reading the GPU. Asking nvidia-smi more, or while no
//     one looks, would keep a laptop's GPU awake; so the GPU's history has
//     gaps where no one was looking.
func sampledTemps(t target, s *sample) (cpu, gpu float64) {
	cpu = s.TempC
	if cpu <= 0 && t.local() {
		cpu = keptCPUTemp(s.At)
	}
	for _, g := range s.GPUs {
		gpu = max(gpu, g.Temp)
	}
	if len(s.GPUs) == 0 && t.local() {
		gpu = cachedGPUTemp(s.At)
	}
	return round1(cpu), round1(gpu)
}
