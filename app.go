package main

// The Herdr app's Vitals mod runs this binary as `herdr-vitals app JSON` on
// each machine it shows: one request in, one JSON answer out. A reading is
// this machine now, against the one the mod asked for last (so a reading a
// second apart gives each core's share of that second), with the sampler's
// last minutes to draw from, its disks and when they fill, and how the
// machine's doing in a word. The work is the popup's own code.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// appVersion is this build's version, as herdr-plugin.toml has it (a test
// holds them together): the mod checks it's the one it pinned.
const appVersion = "0.3.1"

type appRequest struct {
	Op      string `json:"op"` // now, machines, ai, dev, devstop
	Demo    bool   `json:"demo,omitempty"`
	Machine string `json:"machine,omitempty"` // the demo's: which made-up machine
	// What a "now" adds to the reading, for the details: the busiest this
	// many processes (none are read without it), the sampler's last day,
	// and the GPUs (nvidia-smi, which takes a while: kept 10 seconds; the
	// status bar asks too, for the GPU's temperature).
	Top int  `json:"top,omitempty"`
	Day bool `json:"day,omitempty"`
	GPU bool `json:"gpu,omitempty"`
	// A "dev" is the dev processes; lite, for a count: no working folders
	// read, no containers asked. A "devstop" stops the groups of these keys.
	Lite bool     `json:"lite,omitempty"`
	Keys []string `json:"keys,omitempty"`
}

// appDisk is a filesystem as the mod draws it.
type appDisk struct {
	Mount     string  `json:"mount"`
	Size      uint64  `json:"size"`
	Used      uint64  `json:"used"`
	Free      uint64  `json:"free"`
	Pct       float64 `json:"pct"`
	Level     string  `json:"level"`               // ok, warn, hot
	Full      string  `json:"full,omitempty"`      // when it will be, at the rate it's filling: "~2d"
	FullLevel string  `json:"fullLevel,omitempty"` // and how soon that is
}

// appProc is a process as the mod lists it.
type appProc struct {
	PID     int     `json:"pid"`
	Name    string  `json:"name"`
	CPU     float64 `json:"cpu"` // % of a core
	RSS     uint64  `json:"rss"`
	Threads int     `json:"threads"`
	Level   string  `json:"level"`
}

// appReading is a machine now.
type appReading struct {
	Host      string     `json:"host"`
	OS        string     `json:"os"`
	Release   string     `json:"release"`
	Kernel    string     `json:"kernel"`
	Arch      string     `json:"arch"`
	Cores     int        `json:"cores"`
	Uptime    string     `json:"uptime"`
	Warming   bool       `json:"warming"` // no reading before this one to tell CPU from
	CPU       float64    `json:"cpu"`
	User      float64    `json:"user"`
	System    float64    `json:"system"`
	IOWait    float64    `json:"iowait"`
	PerCore   []float64  `json:"perCore"` // each core, 0–100 (Linux)
	Load      [3]float64 `json:"load"`
	LoadCore  float64    `json:"loadPerCore"`
	Mem       float64    `json:"mem"`
	MemTotal  uint64     `json:"memTotal"`
	MemUsed   uint64     `json:"memUsed"`
	Swap      float64    `json:"swap"`
	SwapTotal uint64     `json:"swapTotal"`
	SwapUsed  uint64     `json:"swapUsed"`
	NetRx     float64    `json:"netRx"` // bytes a second
	NetTx     float64    `json:"netTx"`
	HasDiskIO bool       `json:"hasDiskIO"`
	DiskRead  float64    `json:"diskRead"`
	DiskWrite float64    `json:"diskWrite"`
	TempC     float64    `json:"tempC"`
	TempWarn  float64    `json:"tempWarn"` // from these °C a temperature wants a look (tempLevel)
	TempHot   float64    `json:"tempHot"`  // and from these, you
	GPUs      []gpu      `json:"gpus"`
	Disks     []appDisk  `json:"disks"`
	History   []point    `json:"history"`       // the sampler's last minutes, oldest first
	Day       []point    `json:"day,omitempty"` // its last day, a point a minute (asked for)
	Top       []appProc  `json:"top"`           // the busiest processes (asked for), busiest first
	Processes int        `json:"processes"`
	Threads   int        `json:"threads"`
	Level     string     `json:"level"` // ok, warn, hot: the worst of it
	Why       string     `json:"why"`   // what that is: "cpu", "/data full 2d"
}

func levelWord(l level) string {
	switch l {
	case levelHot:
		return "hot"
	case levelWarn:
		return "warn"
	}
	return "ok"
}

func runApp(ctx context.Context, cfg config, args []string, stdout io.Writer) error {
	if len(args) != 1 {
		return errors.New("app needs one JSON request")
	}
	var req appRequest
	if err := json.Unmarshal([]byte(args[0]), &req); err != nil {
		return fmt.Errorf("app: %w", err)
	}
	out, err := appAnswer(ctx, cfg, req)
	if err != nil {
		out = map[string]any{"error": err.Error()}
	}
	return json.NewEncoder(stdout).Encode(out)
}

func appAnswer(ctx context.Context, cfg config, req appRequest) (any, error) {
	now := time.Now()
	switch req.Op {
	case "machines":
		// The demo's machines, for its top bar.
		names := []string{}
		for _, d := range demoMachines {
			names = append(names, d.Name)
		}
		return map[string]any{"machines": names, "version": appVersion}, nil
	case "now":
		if req.Demo {
			return demoReading(req, now)
		}
		if os.MkdirAll(stateDir(), 0o700) == nil {
			_ = os.WriteFile(appAlivePath(), nil, 0o600)
		}
		ensureSampler(cfg)
		return readingNow(ctx, cfg, req, now)
	case "ai":
		if req.Demo {
			return appAIOf(demoUsage(now), now), nil
		}
		return appAIOf(newCollector().collect(ctx, now), now), nil
	case "dev":
		return devNow(ctx, req.Lite)
	case "devstop":
		if len(req.Keys) == 0 {
			return nil, errors.New("nothing to stop")
		}
		results, err := devStop(ctx, req.Keys)
		if err != nil {
			return nil, err
		}
		return map[string]any{"results": results}, nil
	}
	return nil, fmt.Errorf("no op %q", req.Op)
}

// appAlivePath is touched by each reading the app asks for, so the sampler
// it started keeps going while it's in use, where there's no herdr TUI.
func appAlivePath() string { return filepath.Join(stateDir(), "app-alive") }

// appKeepsSampler is how long the sampler keeps going after the app's last
// reading.
const appKeepsSampler = 10 * time.Minute

func appReadLately(now time.Time) bool {
	fi, err := os.Stat(appAlivePath())
	return err == nil && now.Sub(fi.ModTime()) < appKeepsSampler
}

// prevPath keeps the reading the mod asked for last, for the next to be
// told against.
func prevPath() string { return filepath.Join(stateDir(), "app-prev.json") }

// readingNow reads this machine once: straight from /proc on Linux (or the
// system's calls on Windows), with one round of the probe on macOS. Its
// processes only when they're asked for: on a Mac that's a fuller round.
func readingNow(ctx context.Context, cfg config, req appRequest, now time.Time) (*appReading, error) {
	var s *sample
	if nativeLite() {
		sec := nativeSections()
		if req.Top > 0 {
			sec["procs"] = nativeProcs()
		}
		if req.GPU {
			sec["gpu"] = gpuLines(ctx, now)
		}
		if _, ok := sec["temp"]; !ok {
			// Windows' thermal zones (the CPU's temperature, near enough).
			if t := thermalLines(now); t != nil {
				sec["temp"] = t
			}
		}
		s = parseSample(sec, now)
	} else {
		var err error
		if s, err = probeOnce(ctx, req.Top == 0); err != nil {
			return nil, err
		}
	}
	var prev *sample
	if data, err := os.ReadFile(prevPath()); err == nil {
		var p sample
		if json.Unmarshal(data, &p) == nil && now.Sub(p.At) < 30*time.Second && now.After(p.At) {
			prev = &p
		}
	}
	if data, err := json.Marshal(s); err == nil && os.MkdirAll(stateDir(), 0o700) == nil {
		_ = os.WriteFile(prevPath()+".tmp", data, 0o600)
		_ = os.Rename(prevPath()+".tmp", prevPath())
	}
	this := target{Name: "this", Origin: "this"}
	ps := freshRecent(this, cfg.interval(), now)
	r := describe(s, prev, ps, openDiskLog(this).fills(now), req.Top)
	if req.Day {
		r.Day = readPoints(this, "day")
	}
	return r, nil
}

// gpuLines is nvidia-smi's line a GPU, where there's nvidia-smi: kept a
// few seconds, as asking it takes a while (and wakes a laptop's GPU).
func gpuLines(ctx context.Context, now time.Time) []string {
	path := gpuCachePath()
	if fi, err := os.Stat(path); err == nil && now.Sub(fi.ModTime()) < gpuKept {
		data, _ := os.ReadFile(path)
		return strings.Fields(strings.ReplaceAll(string(data), " ", ""))
	}
	smi, err := exec.LookPath("nvidia-smi")
	if err != nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, smi, "--query-gpu=utilization.gpu,memory.used,memory.total,temperature.gpu", "--format=csv,noheader,nounits")
	hideConsole(cmd)
	out, _ := cmd.Output()
	_ = os.WriteFile(path, out, 0o600)
	return strings.Fields(strings.ReplaceAll(string(out), " ", ""))
}

// gpuKept is how long a GPU reading is used again.
const gpuKept = 10 * time.Second

func gpuCachePath() string { return filepath.Join(stateDir(), "app-gpu.txt") }

// cachedGPUTemp is the hottest GPU in the app's nvidia-smi cache, if the app
// has asked for it lately (it's refreshed every gpuKept while it's read); 0
// if it hasn't, or there's no GPU. It never runs nvidia-smi itself.
func cachedGPUTemp(now time.Time) float64 {
	fi, err := os.Stat(gpuCachePath())
	if err != nil || now.Sub(fi.ModTime()) > gpuKept+5*time.Second || fi.ModTime().After(now.Add(time.Second)) {
		return 0
	}
	data, err := os.ReadFile(gpuCachePath())
	if err != nil {
		return 0
	}
	s := parseSample(map[string][]string{"gpu": strings.Fields(strings.ReplaceAll(string(data), " ", ""))}, now)
	hottest := 0.0
	for _, g := range s.GPUs {
		hottest = max(hottest, g.Temp)
	}
	return hottest
}

// describe is a reading, from it and the one before, with the busiest top
// processes.
func describe(s, prev *sample, ps []point, fills map[string]time.Duration, top int) *appReading {
	v := derive(prev, s)
	var h history
	h.seed(ps)
	h.record(v)
	lv, why := health(s, v, &h, fills)
	r := &appReading{
		Host: clean(s.Hostname, false), OS: s.OS, Release: clean(s.Release, false), Kernel: clean(s.Kernel, false), Arch: s.Arch,
		Cores: s.Cores, Uptime: uptimeText(s.Uptime), Warming: prev == nil && s.OS != "darwin",
		CPU: round1(v.CPU), User: round1(v.User), System: round1(v.System), IOWait: round1(v.IOWait), PerCore: []float64{},
		Load: s.Load, LoadCore: math.Round(v.LoadPerCore*100) / 100,
		Mem: round1(v.Mem), MemTotal: s.MemTotal, MemUsed: s.MemTotal - min(s.MemAvail, s.MemTotal), Swap: round1(v.Swap),
		SwapTotal: s.SwapTotal, SwapUsed: s.SwapUsed,
		NetRx: v.NetRx, NetTx: v.NetTx, HasDiskIO: s.HasDiskIO, DiskRead: v.DiskRead, DiskWrite: v.DiskWrite, TempC: s.TempC, GPUs: s.GPUs,
		TempWarn: tempWarnC, TempHot: tempHotC,
		Disks: []appDisk{}, History: ps, Top: []appProc{}, Processes: s.Processes, Threads: s.Threads,
		Level: levelWord(lv), Why: why,
	}
	if r.GPUs == nil {
		r.GPUs = []gpu{}
	}
	if r.History == nil {
		r.History = []point{}
	}
	if len(r.History) > 180 {
		r.History = r.History[len(r.History)-180:]
	}
	for _, c := range v.Cores {
		r.PerCore = append(r.PerCore, round1(c))
	}
	for i, p := range v.Top {
		if i >= top {
			break
		}
		r.Top = append(r.Top, appProc{PID: p.PID, Name: clean(p.Name, false), CPU: round1(p.CPU), RSS: p.RSS, Threads: p.Threads,
			Level: levelWord(procLevel(p.CPU, s.Cores))})
	}
	for _, d := range s.Disks {
		// macOS's sealed system volume shares its space with the Data volume,
		// where your files are: that one is the one to watch.
		if s.OS == "darwin" && d.Mount == "/" && hasMount(s, "/System/Volumes/Data") {
			continue
		}
		ad := appDisk{Mount: clean(d.Mount, false), Size: d.Size, Used: d.Used, Free: d.Avail, Pct: round1(diskPct(d)), Level: levelWord(pctLevel(diskPct(d)))}
		if left, ok := fills[d.Mount]; ok {
			ad.Full, ad.FullLevel = fillText(left), levelWord(fillLevel(left))
		}
		r.Disks = append(r.Disks, ad)
	}
	return r
}

func hasMount(s *sample, mount string) bool {
	for _, d := range s.Disks {
		if d.Mount == mount {
			return true
		}
	}
	return false
}

// probeOnce is one round of the probe here: macOS, with no /proc.
func probeOnce(ctx context.Context, lite bool) (*sample, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "sh", "-s")
	cmd.Stdin = strings.NewReader(script(2*time.Second, lite))
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	var s *sample
	_ = readFrames(stdout, func(sec map[string][]string) {
		if s == nil {
			s = parseSample(sec, time.Now())
			cancel()
		}
	})
	_ = cmd.Wait()
	if s == nil {
		return nil, errors.New("the probe didn't answer")
	}
	return s, nil
}

// demoReading is a made-up machine now: the demo's own, run from two
// minutes ago to now a second at a time, so its waves carry on from one
// reading to the next.
func demoReading(req appRequest, now time.Time) (any, error) {
	i := 0
	for k, d := range demoMachines {
		if d.Name == req.Machine {
			i = k
		}
	}
	d := demoMachines[i]
	if d.down != "" || d.auth != "" {
		return nil, errors.New(d.Name + ": " + d.down + d.auth)
	}
	rng := rand.New(rand.NewSource(now.Unix()*31 + int64(i)))
	st := &demoState{cores: make([]cpuTimes, d.cores), procs: make([]float64, len(d.procs)), t: float64(now.Unix() % 100000)}
	var prev, cur *sample
	var ps []point
	start := now.Add(-120 * time.Second)
	for k := 0; k <= 120; k++ {
		prev, cur = cur, d.round(st, rng, start.Add(time.Duration(k)*time.Second), time.Second)
		if prev != nil {
			ps = append(ps, pointOf(cur.At, derive(prev, cur)))
		}
	}
	r := describe(cur, prev, ps[:len(ps)-1], demoFills[i], req.Top)
	if req.Day {
		r.Day = demoDay(i, now)
	}
	return r, nil
}

// appAI is the agents' AI usage and limits, as the mod draws them.
type appAI struct {
	Accounts []appAccount `json:"accounts"`
	Agents   []appAgent   `json:"agents"`
}

type appLimit struct {
	Label   string  `json:"label"`
	Percent float64 `json:"percent"`
	Level   string  `json:"level"`
	Resets  string  `json:"resets"` // "in 2h 10m"
	Active  bool    `json:"active,omitempty"`
	Model   bool    `json:"model,omitempty"`
}

type appAccount struct {
	Key     string     `json:"key"`
	Kind    string     `json:"kind"`
	Name    string     `json:"name"`
	Plan    string     `json:"plan,omitempty"`
	Level   string     `json:"level"`
	Limits  []appLimit `json:"limits"`
	Credits string     `json:"credits,omitempty"`
	Ago     string     `json:"ago"` // as of
	Err     string     `json:"err,omitempty"`
	Rate    float64    `json:"rate"` // its agents' tokens a minute now
	// Its agents' tokens a minute over the last day, a value each five
	// minutes, oldest first; and how full each limit was, over the day.
	Usage   []float64       `json:"usage"`
	History []appLimitPoint `json:"history"`
}

type appLimitPoint struct {
	T int64              `json:"t"`
	P map[string]float64 `json:"p"`
}

type appAgent struct {
	Title   string  `json:"title"`
	Agent   string  `json:"agent"`
	Status  string  `json:"status"`
	Space   string  `json:"space"`
	Model   string  `json:"model"`
	Work    int64   `json:"work"`
	Cached  int64   `json:"cached"`
	Rate    float64 `json:"rate"`
	Account string  `json:"account"`
}

// appAIOf is the agents' usage and limits now, for the mod.
func appAIOf(u aiUsage, now time.Time) appAI {
	out := appAI{Accounts: []appAccount{}, Agents: []appAgent{}}
	for _, a := range u.Accounts {
		var rows []agentRow
		rate := 0.0
		for _, r := range u.Agents {
			if r.Account == a.Key {
				rows = append(rows, r)
				rate += r.Rate
			}
		}
		aa := appAccount{Key: a.Key, Kind: a.Kind, Name: clean(a.Name, false), Plan: clean(a.Plan, false), Level: levelWord(a.level()),
			Limits: []appLimit{}, Credits: clean(a.Credits, false), Err: clean(a.Err, false), Rate: math.Round(rate),
			Usage: usageColumns(sumMinutes(rows), 24*12, 24*time.Hour), History: []appLimitPoint{}}
		if !a.At.IsZero() {
			aa.Ago = agoText(a.At, now)
		}
		for _, l := range shownLimits(a.Limits) {
			aa.Limits = append(aa.Limits, appLimit{Label: l.Label, Percent: round1(l.Percent), Level: levelWord(limitLevel(l)),
				Resets: resetText(l.ResetsAt, now), Active: l.Active, Model: l.Model})
		}
		for i, v := range aa.Usage {
			aa.Usage[i] = math.Round(v)
		}
		for _, p := range u.History[a.Key] {
			aa.History = append(aa.History, appLimitPoint{T: p.T, P: p.P})
		}
		out.Accounts = append(out.Accounts, aa)
	}
	for _, r := range u.Agents {
		out.Agents = append(out.Agents, appAgent{Title: clean(r.Info.title(), false), Agent: r.Info.Agent, Status: r.Info.Status,
			Space: clean(r.Space, false), Model: modelText(r.Model), Work: r.Work, Cached: r.Cached, Rate: math.Round(r.Rate), Account: r.Account})
	}
	return out
}
