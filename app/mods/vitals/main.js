// How a machine is doing, live, in a window that stays beside your work.
// Compact: its CPU as a graphic equalizer (a band a core, lit segment by
// segment, green, then yellow, then red, with a peak that holds and falls),
// its memory and its disks. More: the TUI popup's details, as it draws
// them: the CPU over the last minutes and each core, load and memory beside
// network, disk traffic and GPUs, every filesystem and when it fills, and
// the busiest processes; with z the last day, t every process, a the
// agents' AI usage and limits, d the dev processes still running (dev
// servers, test runners, shells left behind; orphans first, each a Stop).
// The machine the agent you're in runs on, first; the others a click away
// in the top bar, or ← →.
//
// With props `{ bar: true }` it's a line for a layout's status bar instead:
// this machine's CPU, memory, network and disks, small, and a click opens
// the window; and how many dev processes are orphaned, when any are, a
// click on that opening the window on them. The window and the bar share a reading when both are shown.
//
// The readings are herdr-vitals' (`app`), the TUI plugin's own code, run on
// the machine shown. The mod fetches the herdr-vitals release it needs onto
// each machine it asks, the first time.

import { View, div } from "gpui-kit";
import { v_flex, h_flex, Popup } from "gpui-base";
import { agents, machines, spaces, exec, theme, props, closeOverlay, nextCommand, window, run, checking } from "herdr";
import { tones, tint, levelColor, bytes, bytesOf, icon, key, chip, MONO } from "./look.js";

// The herdr-vitals this mod is part of (its release; the repo's tests hold it
// to herdr-plugin.toml's version).
export const VITALS_VERSION = "0.3.1";

// Puts that release on a machine, once: into a folder of its own version, so
// it never touches a herdr-vitals installed for the TUI (it shares its
// sampler and history). Checked against the release's checksums before it's
// used. Prints the binary's path.
const PROVISION = String.raw`
v=$1
dest="$HOME/.local/share/herdr-vitals/app/$v"
bin="$dest/herdr-vitals"
[ -x "$bin" ] && { printf '%s' "$bin"; exit 0; }
case "$(uname -s)" in Darwin) os=darwin ;; Linux) os=linux ;; *) echo "no herdr-vitals for $(uname -s)" >&2; exit 1 ;; esac
case "$(uname -m)" in x86_64|amd64) arch=amd64 ;; arm64|aarch64) arch=arm64 ;; *) echo "no herdr-vitals for $(uname -m)" >&2; exit 1 ;; esac
name="herdr-vitals_$v""_$os""_$arch.tar.gz"
url="https://github.com/mrolafsson/herdr-vitals/releases/download/v$v"
tmp=$(mktemp -d) || exit 1
trap 'rm -rf "$tmp"' EXIT
curl -fsSL "$url/$name" -o "$tmp/$name" && curl -fsSL "$url/checksums.txt" -o "$tmp/sums" || { echo "couldn't download herdr-vitals $v" >&2; exit 1; }
want=$(grep " $name\$" "$tmp/sums" | cut -d' ' -f1)
if command -v sha256sum >/dev/null 2>&1; then have=$(sha256sum "$tmp/$name" | cut -d' ' -f1); else have=$(shasum -a 256 "$tmp/$name" | cut -d' ' -f1); fi
[ -n "$want" ] && [ "$want" = "$have" ] || { echo "herdr-vitals $v didn't match its checksum" >&2; exit 1; }
tar -xzf "$tmp/$name" -C "$tmp" herdr-vitals || exit 1
mkdir -p "$dest" && mv "$tmp/herdr-vitals" "$bin.new" && chmod 755 "$bin.new" && mv "$bin.new" "$bin" || exit 1
printf '%s' "$bin"
`;

// The same for Windows, where there's no sh: PowerShell, and the release's
// zip. Only single quotes in it, so it goes through as one argument.
const PROVISION_WINDOWS = String.raw`
$ErrorActionPreference = 'Stop'; $ProgressPreference = 'SilentlyContinue'
$v = '__VERSION__'
$dest = Join-Path $env:USERPROFILE ('.local\share\herdr-vitals\app\' + $v)
$bin = Join-Path $dest 'herdr-vitals.exe'
if (Test-Path -LiteralPath $bin) { [Console]::Out.Write($bin); exit 0 }
$arch = $env:PROCESSOR_ARCHITECTURE; if ($env:PROCESSOR_ARCHITEW6432) { $arch = $env:PROCESSOR_ARCHITEW6432 }
switch ($arch) { 'AMD64' { $a = 'amd64' } 'ARM64' { $a = 'arm64' } default { [Console]::Error.WriteLine('no herdr-vitals for ' + $arch); exit 1 } }
$name = 'herdr-vitals_' + $v + '_windows_' + $a + '.zip'
$url = 'https://github.com/mrolafsson/herdr-vitals/releases/download/v' + $v
$tmp = Join-Path ([IO.Path]::GetTempPath()) ([guid]::NewGuid().ToString())
New-Item -ItemType Directory -Path $tmp | Out-Null
try {
  [Net.ServicePointManager]::SecurityProtocol = [Net.SecurityProtocolType]::Tls12
  try {
    Invoke-WebRequest -UseBasicParsing -Uri ($url + '/' + $name) -OutFile (Join-Path $tmp $name)
    Invoke-WebRequest -UseBasicParsing -Uri ($url + '/checksums.txt') -OutFile (Join-Path $tmp 'sums')
  } catch { [Console]::Error.WriteLine('couldn''t download herdr-vitals ' + $v); exit 1 }
  $line = Get-Content (Join-Path $tmp 'sums') | Where-Object { $_.EndsWith(' ' + $name) } | Select-Object -First 1
  $want = if ($line) { ($line -split ' ')[0] } else { '' }
  $have = (Get-FileHash -Algorithm SHA256 -LiteralPath (Join-Path $tmp $name)).Hash.ToLower()
  if (-not $want -or $want -ne $have) { [Console]::Error.WriteLine('herdr-vitals ' + $v + ' didn''t match its checksum'); exit 1 }
  Expand-Archive -LiteralPath (Join-Path $tmp $name) -DestinationPath (Join-Path $tmp 'x')
  New-Item -ItemType Directory -Force -Path $dest | Out-Null
  Move-Item -Force -LiteralPath (Join-Path $tmp 'x\herdr-vitals.exe') -Destination ($bin + '.new')
  Move-Item -Force -LiteralPath ($bin + '.new') -Destination $bin
  [Console]::Out.Write($bin)
} finally { Remove-Item -Recurse -Force -LiteralPath $tmp -ErrorAction SilentlyContinue }
`;

// A machine's herdr-vitals: its path, and whether it's Windows (run as is,
// no sh). This one is Windows if the app says so; another, if it has no sh.
const binaries = new Map();
function binary(machine) {
  const k = machine ?? "";
  if (!binaries.has(k)) {
    const found = (r, windows) => {
      if (r.code !== 0 || !r.stdout.trim()) throw new Error(r.stderr.trim().split("\n").pop() || `herdr-vitals: exit ${r.code}`);
      return { path: r.stdout.trim(), windows };
    };
    const onWindows = () => exec("powershell.exe", ["-NoProfile", "-NonInteractive", "-Command", PROVISION_WINDOWS.replace("__VERSION__", VITALS_VERSION)],
      { on: machine, timeout: 120000 }).then((r) => found(r, true));
    const p = machine == null && window()?.platform === "windows"
      ? onWindows()
      : exec("sh", ["-c", PROVISION, "sh", VITALS_VERSION], { on: machine }).then((r) => found(r, false), () => onWindows());
    p.catch(() => binaries.delete(k));
    binaries.set(k, p);
  }
  return binaries.get(k);
}

// One request to herdr-vitals on a machine (null: this one).
async function ask(req, machine) {
  const bin = await binary(machine);
  const r = bin.windows
    ? await exec(bin.path, ["app", JSON.stringify(req)], { on: machine })
    : await exec("sh", ["-c", 'exec "$0" app "$1"', bin.path, JSON.stringify(req)], { on: machine });
  let res;
  try {
    res = JSON.parse(r.stdout);
  } catch {
    throw new Error(r.stderr.trim().split("\n").pop() || `herdr-vitals: exit ${r.code}`);
  }
  if (res?.error) throw new Error(res.error);
  return res;
}

// The last reading of each machine, shared by every copy of this mod (the
// window and the status bar's), so a copy that wants one a moment old takes
// the other's rather than asking again.
const latest = new Map();
async function readNow(req, machine) {
  const r = await ask(req, machine);
  if (!req.demo) latest.set(machine ?? "", { at: Date.now(), r });
  return r;
}

// How often a machine is read while it's shown; the bar, a little less.
const EVERY_MS = 2000;
const BAR_EVERY_MS = 2500;
// The agents' AI usage and limits, while they're shown (their limits are
// asked of Anthropic every few minutes at most, by herdr-vitals).
const AI_EVERY_MS = 15000;
// The last day, while it's shown: a point a minute, so asked again now and then.
const DAY_EVERY_MS = 60000;
// The dev processes, while they're shown (or the bar is): no oftener than this.
const DEV_EVERY_MS = 5000;
// "Stop all orphaned" waits this long for its second click.
const ARM_MS = 4000;

// This machine's dev processes, as last read by a copy (the bar's count
// takes the window's when it's fresh); how many windows are open; and the
// screen a window opened from the bar starts on.
const devLatest = { at: 0, r: null };
let windowsOpen = 0;
let openOn = null;

// How long ago, in a word.
const ago = (h) => (h < 1 ? `${Math.max(1, Math.round(h * 60))} min` : h < 48 ? `${Math.round(h)} h` : `${Math.round(h / 24)} days`);

// The equalizer: as many bands as fit (a core each; more cores than bands
// share one), each this many segments tall; where yellow and red start.
const MAX_BANDS = 24;
// A Mac's bands, the last readings of all its cores: fewer, so wider.
const HISTORY_BANDS = 20;
const SEGMENTS = 16;
const WARN_AT = 10;
const HOT_AT = 14;
// A peak holds this many readings, then falls a segment a reading.
const PEAK_HOLD = 2;
// The window: compact this wide, as tall as what's in it; the details wider,
// as the popup's two columns, and this tall (and they scroll).
const COMPACT_W = 480;
const DETAIL_W = 820;
const DETAIL_H = 740;
// The meters: as many segments, each this wide.
const METER_SEGMENTS = 22;
const METER_SEG_W = 7;
// The graphs: a column a reading, this wide, side by side as an area.
const COL_W = 4;
const COL_GAP = 0;
// The processes listed, at most: the details' busiest, and the whole list's.
const BUSIEST = 5;
const PROC_ROWS = 80;

// A disk by its last part: "/", "Data", "OrbStack", "C:".
const diskName = (mount) => (mount === "/" ? "/" : mount.split("/").filter(Boolean).pop() ?? mount);

const machineOf = (address) => (address?.includes("/") ? address.split("/")[0] : null);

// Each graph's colour, as the popup's: CPU blue, load teal, memory mauve,
// disks green, network peach (the terminal's yellow; warnings take the
// theme's own "working"), GPUs green, AI usage mauve, temperature teal.
function hues(t) {
  return { cpu: t.ansi4, load: t.ansi6, mem: t.ansi5, disk: t.ansi2, net: t.ansi3, gpu: t.ansi2, usage: t.ansi5, temp: t.ansi6 };
}
const pctLevel = (v) => (v >= 90 ? "hot" : v >= 80 ? "warn" : "ok");
const loadLevel = (v) => (v >= 1.5 ? "hot" : v >= 1 ? "warn" : "ok");
const calm = () => "ok";
// A temperature's level, °C: from TEMP_AT.warn it wants a look, from .hot
// you. herdr-vitals' own (tempWarnC, tempHotC), which each reading says;
// these until one has.
const TEMP_AT = { warn: 95, hot: 100 };
const tempLevel = (c) => (c >= TEMP_AT.hot ? "hot" : c >= TEMP_AT.warn ? "warn" : "ok");
const takeTempAt = (r) => {
  if (r?.tempWarn > 0 && r?.tempHot > 0) Object.assign(TEMP_AT, { warn: r.tempWarn, hot: r.tempHot });
};
// What a temperature graph reaches to.
const TEMP_TOP = 110;
const deg = (c) => `${Math.round(c)}°`;
// The bar holds a temperature this long when a reading comes without it
// (the window's compact one has no GPUs).
const TEMP_HOLD_MS = 30000;
// The bar's small graphs: this many readings.
const SPARK_N = 8;
// A reading's colour: its hue while calm, yellow or red when it wants a look.
const levelHue = (o, hue, l) => (l === "hot" ? o.fix : l === "warn" ? o.work : hue);
const pct = (v) => `${Math.round(v ?? 0)}%`;
const perSec = (b) => bytes(b, true);

// The last day over n columns, oldest on the left: each the most its
// minutes reached (pick), or -1 where the sampler wasn't running.
function dayColumns(ps, n, pick) {
  const cols = new Array(n).fill(-1);
  const now = Date.now() / 1000;
  const from = now - 24 * 3600;
  const span = (24 * 3600) / n;
  for (const p of ps ?? []) {
    if (p.t < from) continue;
    const c = Math.min(n - 1, Math.floor((p.t - from) / span));
    cols[c] = Math.max(cols[c], pick(p));
  }
  return cols;
}

// Values spread over n columns, each the value its part of them falls in.
const spread = (vs, n) => (vs.length ? Array.from({ length: n }, (_, i) => vs[Math.floor((i * vs.length) / n)]) : []);

const colsFor = (w) => Math.max(1, Math.floor((w + COL_GAP) / (COL_W + COL_GAP)));

export default class Vitals extends View {
  init(_props, cx) {
    const p = props() ?? {};
    this.bar = Boolean(p.bar);
    this.demo = Boolean(p.demo);
    this.reading = null;
    this.err = "";
    this.peaks = [];
    this.cpuHist = []; // this machine's CPU, a reading at a time, for a Mac's bands
    this.gpuHist = []; // the first GPU's, the same: the sampler keeps none
    this.tempHist = []; // the CPU's temperature, the same
    this.demoMachines = [];
    if (this.bar) {
      // The bar: this machine, always. Nothing to read in a check.
      this.machine = null;
      this.devOrphans = 0;
      // The last CPU and GPU temperatures: { c, at }.
      this.cpuT = null;
      this.gpuT = null;
      if (checking()) return;
      this.readBar(cx);
      cx.timer.every(BAR_EVERY_MS, (cx) => this.readBar(cx));
      return;
    }
    // Compact: the CPU, memory and every disk together; else the details.
    this.compact = localStorage.getItem("compact") === "1";
    // The details show: "detail", "procs" (every process) or "ai" (the
    // agents' usage and limits); with the day, the last day.
    this.view = "detail";
    this.day = false;
    this.dayPts = null;
    this.dayAt = 0;
    this.byMem = false;
    this.ai = null;
    this.aiErr = "";
    this.aiAt = 0;
    // The dev processes: their last reading, protected ones shown or not,
    // the groups opened to their processes, "stop all" armed until when,
    // and what the last stop said.
    this.dev = null;
    this.devErr = "";
    this.devAt = 0;
    this.devProtected = localStorage.getItem("devProtected") === "1";
    this.devOpen = new Set();
    this.devArmed = 0;
    this.devMsg = null;
    // Opened from the bar's orphans: on the dev processes.
    if (openOn) {
      this.view = openOn;
      this.compact = false;
      openOn = null;
    }
    // Keys, once the window's been clicked: z, t, a, ← →, r (esc is
    // keys.json's vitals.close: back, then close).
    this.h = cx.focus_handle();
    // The machine the agent you're in runs on; else the shown space's.
    const focused = agents().find((a) => a.focused);
    const space = spaces().find((s) => s.active);
    this.machine = focused ? machineOf(focused.address) : space?.machine ?? null;
    if (checking()) return;
    windowsOpen++;

    cx.spawn(async (cx) => {
      if (this.demo) await this.startDemo(cx);
      this.read(cx);
    });
    cx.timer.every(EVERY_MS, (cx) => this.read(cx));

    // Key bindings and `herdr-app do`: vitals.close (back, then close),
    // vitals.demo, vitals.next / vitals.prev for the machine shown,
    // vitals.day, vitals.procs, vitals.agents, vitals.reconnect, vitals.compact,
    // vitals.dev (the dev processes, or back), vitals.devopen (them).
    cx.spawn(async (cx) => {
      for (;;) {
        const c = await nextCommand();
        if (c === "close") this.back();
        else if (c === "demo") {
          this.demo = !this.demo;
          this.reset();
          if (this.demo) await this.startDemo(cx);
          else this.machine = null;
          this.read(cx);
        } else this.command(c, cx);
        cx.notify();
      }
    });
  }

  // A key's or a command's doing; false if it isn't one.
  command(c, cx) {
    switch (c) {
      case "next":
      case "prev":
        this.step(c === "next" ? 1 : -1, cx);
        break;
      case "day":
        this.day = !this.day;
        this.read(cx, true);
        break;
      case "procs":
        this.show(this.view === "procs" ? "detail" : "procs", cx);
        break;
      case "agents":
        this.show(this.view === "ai" ? "detail" : "ai", cx);
        break;
      case "dev":
        this.show(this.view === "dev" ? "detail" : "dev", cx);
        break;
      case "devopen":
        this.show("dev", cx);
        break;
      case "protected":
        this.devProtected = !this.devProtected;
        localStorage.setItem("devProtected", this.devProtected ? "1" : "0");
        break;
      case "reconnect":
        // Asked again from the start: the machine's herdr-vitals found again,
        // and a fresh reading.
        binaries.delete(this.demo ? "" : this.machine ?? "");
        this.reset();
        this.ai = null;
        this.read(cx, true);
        break;
      case "compact":
        this.compact = !this.compact;
        localStorage.setItem("compact", this.compact ? "1" : "0");
        this.read(cx, true);
        break;
      case "bymem":
        this.byMem = true;
        break;
      case "bycpu":
        this.byMem = false;
        break;
      default:
        return false;
    }
    return true;
  }

  // Esc: the dropdown, then back to the details, then the window closes.
  back() {
    if (this.picking) this.picking = false;
    else if (!this.compact && this.view !== "detail") this.view = "detail";
    else this.shut();
  }

  show(view, cx) {
    this.view = view;
    if (view !== "detail" && this.compact) {
      this.compact = false;
      localStorage.setItem("compact", "0");
    }
    this.read(cx, true);
  }

  onKey(e, cx) {
    const m = e.modifiers ?? {};
    if (m.control || m.alt || m.platform || this.compact) return;
    const c = { z: "day", t: "procs", a: "agents", d: "dev", r: "reconnect", left: "prev", right: "next", m: "bymem", c: "bycpu",
      ...(this.view === "dev" ? { p: "protected" } : {}) }[e.key];
    if (!c) return;
    this.command(c, cx);
    cx.stop_propagation();
    cx.notify();
  }

  async startDemo(cx) {
    this.demoMachines = (await ask({ op: "machines" }, null).catch(() => ({ machines: [] }))).machines;
    this.machine = this.demoMachines[0] ?? null;
    cx.notify();
  }

  reset() {
    this.reading = null;
    this.peaks = [];
    this.cpuHist = [];
    this.gpuHist = [];
    this.tempHist = [];
    this.dayPts = null;
    this.err = "";
  }

  shut() {
    const o = props()?.overlay;
    if (o) closeOverlay(o);
  }

  async close() {
    if (!this.bar && !checking()) windowsOpen = Math.max(0, windowsOpen - 1);
  }

  // The machines in the top bar: this one and every connected one; the
  // demo's made-up ones in the demo.
  machineList() {
    if (this.demo) return this.demoMachines.map((name) => ({ key: name, label: name, remote: true }));
    return [{ key: null, label: "this computer", remote: false },
      ...machines().filter((m) => m.name).map((m) => ({ key: m.name, label: m.name, remote: true, down: m.layout === "unavailable" }))];
  }

  pick(key, cx) {
    if (key === this.machine) return;
    this.machine = key;
    this.reset();
    this.ai = null;
    this.dev = null;
    this.devErr = "";
    this.devMsg = null;
    this.read(cx, true);
    cx.notify();
  }

  step(d, cx) {
    const list = this.machineList();
    const i = Math.max(0, list.findIndex((m) => m.key === this.machine));
    this.pick(list[(i + d + list.length) % list.length].key, cx);
  }

  // What a reading asks for: in the details, the busiest processes and the
  // GPUs, and the day now and then while it's shown; every process in the
  // list of them. Compact, only the machine.
  request() {
    const req = this.demo ? { op: "now", demo: true, machine: this.machine } : { op: "now" };
    if (this.compact) return req;
    if (this.view === "procs") return { ...req, top: 1000 };
    req.top = BUSIEST;
    req.gpu = true;
    if (this.day && (!this.dayPts || Date.now() - this.dayAt > DAY_EVERY_MS)) req.day = true;
    return req;
  }

  read(cx, now = false) {
    if (this.view === "ai" && !this.compact && (now || Date.now() - this.aiAt > AI_EVERY_MS)) this.readAI(cx);
    // The dev processes need no reading of the machine: only theirs.
    if (this.view === "dev" && !this.compact) {
      if (now || (window()?.visible !== false && Date.now() - this.devAt >= DEV_EVERY_MS)) this.readDev(cx);
      return;
    }
    if (this.reading_) return;
    this.reading_ = true;
    const machine = this.machine;
    const req = this.request();
    cx.spawn(async (cx) => {
      try {
        const r = await readNow(req, this.demo ? null : machine);
        if (machine !== this.machine) return;
        this.take(r);
        this.err = "";
      } catch (e) {
        if (machine === this.machine) this.err = String(e?.message ?? e);
      } finally {
        this.reading_ = false;
      }
      cx.notify();
    });
  }

  readAI(cx) {
    if (this.aiReading) return;
    this.aiReading = true;
    this.aiAt = Date.now();
    const machine = this.machine;
    cx.spawn(async (cx) => {
      try {
        const res = await ask(this.demo ? { op: "ai", demo: true } : { op: "ai" }, this.demo ? null : machine);
        if (machine === this.machine) {
          this.ai = res;
          this.aiErr = "";
        }
      } catch (e) {
        if (machine === this.machine) this.aiErr = String(e?.message ?? e);
      } finally {
        this.aiReading = false;
      }
      cx.notify();
    });
  }

  // The dev processes on the machine shown (herdr-vitals reads them on
  // Windows; elsewhere it says so).
  readDev(cx) {
    if (this.devReading) return;
    this.devReading = true;
    this.devAt = Date.now();
    const machine = this.machine;
    cx.spawn(async (cx) => {
      try {
        if (this.demo) throw new Error("No dev processes in the demo.");
        const r = await ask({ op: "dev" }, machine);
        if (machine === this.machine) {
          this.dev = r;
          this.devErr = "";
        }
        if (machine == null) Object.assign(devLatest, { at: Date.now(), r });
      } catch (e) {
        const m = String(e?.message ?? e);
        if (machine === this.machine) this.devErr = /no op/.test(m) ? "This machine's herdr-vitals doesn't read dev processes (Windows only, for now)." : m;
      } finally {
        this.devReading = false;
      }
      cx.notify();
    });
  }

  // Stops these groups (pid and start time each, so a reused pid is never
  // hit; herdr-vitals reads them again first and never stops a protected one).
  stopDev(keys, what, cx) {
    if (!keys.length) return;
    const machine = this.machine;
    this.devMsg = { text: `Stopping ${what}…`, bad: false };
    cx.spawn(async (cx) => {
      try {
        const { results } = await ask({ op: "devstop", keys }, machine);
        const failed = results.filter((r) => !r.ok);
        this.devMsg = failed.length
          ? { text: `Not stopped: ${failed.map((r) => `${r.label || r.key} (${r.message})`).join("; ")}`, bad: true }
          : { text: `Stopped ${what}.`, bad: false };
      } catch (e) {
        this.devMsg = { text: `Couldn't stop: ${e?.message ?? e}`, bad: true };
      }
      devLatest.at = 0;
      cx.notify();
      this.readDev(cx);
    });
  }

  // The bar's count of orphaned dev processes: the window's reading when
  // it's fresh, else a light one of its own, no oftener than DEV_EVERY_MS.
  readBarDev(cx) {
    if (devLatest.r && Date.now() - devLatest.at < DEV_EVERY_MS) {
      this.devOrphans = devLatest.r.orphans ?? 0;
      return;
    }
    if (this.devReading || Date.now() - (this.devAt ?? 0) < DEV_EVERY_MS) return;
    this.devReading = true;
    this.devAt = Date.now();
    cx.spawn(async (cx) => {
      try {
        const r = await ask({ op: "dev", lite: true }, null);
        this.devOrphans = r.orphans ?? 0;
      } catch {
        this.devOrphans = 0;
      } finally {
        this.devReading = false;
      }
      cx.notify();
    });
  }

  // The bar's reading: the window's, if it read this machine a moment ago.
  readBar(cx) {
    if (window()?.visible === false) return;
    this.readBarDev(cx);
    if (this.reading_) return;
    const l = latest.get("");
    if (l && Date.now() - l.at < BAR_EVERY_MS) {
      this.takeBar(l.r);
      cx.notify();
      return;
    }
    this.reading_ = true;
    cx.spawn(async (cx) => {
      try {
        // With the GPUs, for the GPU's temperature: herdr-vitals asks
        // nvidia-smi no oftener than every 10 s, and the bar reads only
        // while the window shows.
        this.takeBar(await readNow({ op: "now", gpu: true }, null));
        this.err = "";
      } catch (e) {
        this.err = String(e?.message ?? e);
      } finally {
        this.reading_ = false;
      }
      cx.notify();
    });
  }

  // The bar's reading, and its temperatures, held a while when a reading
  // comes without them.
  takeBar(r) {
    takeTempAt(r);
    this.reading = r;
    const now = Date.now();
    if (r.tempC > 0) this.cpuT = { c: r.tempC, at: now };
    if (r.gpus?.length) this.gpuT = r.gpus[0].Temp > 0 ? { c: r.gpus[0].Temp, at: now } : null;
    if (this.cpuT && now - this.cpuT.at > TEMP_HOLD_MS) this.cpuT = null;
    if (this.gpuT && now - this.gpuT.at > TEMP_HOLD_MS) this.gpuT = null;
  }

  // A reading in: the bands' levels, and each band's peak, held a moment
  // then falling.
  take(r) {
    takeTempAt(r);
    if (!this.cpuHist.length && r.history?.length) this.cpuHist = r.history.map((p) => p.c).slice(-HISTORY_BANDS);
    if (!r.warming) this.cpuHist.push(r.cpu);
    if (this.cpuHist.length > HISTORY_BANDS) this.cpuHist = this.cpuHist.slice(-HISTORY_BANDS);
    if (r.gpus?.length) this.gpuHist = [...this.gpuHist, r.gpus[0].Util].slice(-240);
    // Only for when the sampler has kept no temperatures yet.
    if (r.tempC > 0) this.tempHist = [...this.tempHist, r.tempC].slice(-240);
    if (r.day) {
      this.dayPts = r.day;
      this.dayAt = Date.now();
    }
    this.reading = r;
    const levels = this.bands().map((v) => Math.round((Math.max(0, Math.min(100, v)) / 100) * SEGMENTS));
    this.peaks = levels.map((lit, i) => {
      const pk = this.peaks[i] ?? { at: 0, hold: 0 };
      if (lit >= pk.at) return { at: lit, hold: PEAK_HOLD };
      if (pk.hold > 0) return { at: pk.at, hold: pk.hold - 1 };
      return { at: Math.max(lit, pk.at - 1), hold: 0 };
    });
  }

  // What the bands show: each core (several to a band past MAX_BANDS); on a
  // Mac, which doesn't say a core's share, the last readings of all of them.
  bands() {
    const r = this.reading;
    if (!r) return [];
    const cores = r.perCore ?? [];
    if (cores.length) {
      const per = Math.ceil(cores.length / MAX_BANDS);
      const out = [];
      for (let i = 0; i < cores.length; i += per) {
        const g = cores.slice(i, i + per);
        out.push(g.reduce((a, b) => a + b, 0) / g.length);
      }
      return out;
    }
    return this.cpuHist.slice();
  }

  // ── drawing: compact ───────────────────────────────────────────────────

  // The equalizer: segments lit from the bottom, coloured by height, the
  // unlit ones faint; a band's peak cap a brighter segment above.
  equalizer(o, w) {
    const bands = this.bands();
    const n = Math.max(1, bands.length || HISTORY_BANDS);
    const gap = n > 24 ? 2 : 3;
    const bw = Math.max(4, Math.floor((w - gap * (n - 1)) / n));
    const segH = 5;
    const segGap = 2;
    const colorAt = (s) => (s >= HOT_AT ? o.fix : s >= WARN_AT ? o.work : o.review);
    return h_flex().flex_none().items_end().gap(gap).h(SEGMENTS * (segH + segGap)).children(
      Array.from({ length: n }, (_, b) => {
        const v = bands[b];
        const lit = v == null ? 0 : Math.round((Math.max(0, Math.min(100, v)) / 100) * SEGMENTS);
        const peak = this.peaks[b]?.at ?? 0;
        return v_flex().flex_none().w(bw).gap(segGap).children(
          Array.from({ length: SEGMENTS }, (_, k) => {
            const s = SEGMENTS - 1 - k; // top first
            const on = s < lit;
            // The peak: where it got to a moment ago, a faded segment that
            // holds, then falls back to the band.
            const cap = !on && peak > 0 && s === peak - 1;
            return div().w_full().h(segH).rounded(1.5).bg(on ? colorAt(s) : cap ? tint(colorAt(s), 0.4) : tint(o.line, 0.45));
          }),
        );
      }),
    );
  }

  // A horizontal meter: segments lit left to right, by the reading's level.
  // Every meter the same: as many segments, each as wide, so rows line up.
  meter(o, pct, { color = null } = {}) {
    const lit = Math.round((Math.max(0, Math.min(100, pct ?? 0)) / 100) * METER_SEGMENTS);
    const at = (i) => color ?? (i >= METER_SEGMENTS * 0.9 ? o.fix : i >= METER_SEGMENTS * 0.8 ? o.work : o.review);
    return h_flex().flex_none().gap(2).h(10).children(
      Array.from({ length: METER_SEGMENTS }, (_, i) => div().flex_none().w(METER_SEG_W).h_full().rounded(1.5).bg(i < lit ? at(i) : tint(o.line, 0.45))),
    );
  }

  // A row: what it is, its meter, its reading, and a dim note.
  row(o, label, meter, value, sub) {
    return h_flex().flex_none().gap(10).items_center().h(22)
      .child(div().flex_none().w(70).truncate().text_size(11.5).text_color(o.dim).child(label))
      .child(meter)
      .child(div().flex_none().w(72).text_size(11.5).font_family(MONO).text_color(o.fg).child(value))
      .when(Boolean(sub), (el) => el.child(div().flex_1().min_w(0).truncate().text_size(11).text_color(o.dim).child(sub)));
  }

  section(o, title, ic) {
    return h_flex().flex_none().gap(6).items_center().pt(6)
      .child(icon(ic, o.dim, 12))
      .child(div().text_size(10.5).font_semibold().text_color(o.dim).child(title.toUpperCase()))
      .child(div().flex_1().h(1).bg(o.line));
  }

  // The CPU now: the equalizer, and how busy beside it.
  cpuNow(o, r, w) {
    const cpuSub = r && (r.os === "linux" || r.os === "windows") ? `user ${Math.round(r.user)} · sys ${Math.round(r.system)}${r.iowait >= 1 ? ` · io ${Math.round(r.iowait)}` : ""}` : "";
    return h_flex().flex_none().gap(14).items_end()
      .child(this.equalizer(o, w - 92))
      .child(v_flex().flex_none().w(78).gap(2).items_end()
        .child(div().text_size(30).font_semibold().font_family(MONO).text_color(r ? levelColor(o, pctLevel(r.cpu)) : o.dim)
          .child(r && !r.warming ? `${Math.round(r.cpu)}` : "–"))
        .child(div().text_size(11).text_color(o.dim).child("% busy"))
        .child(div().text_size(10.5).text_color(o.dim).child(cpuSub)));
  }

  compactBody(o, r) {
    const w = COMPACT_W - 32;
    const used = (r?.disks ?? []).reduce((a, d) => a + d.used, 0);
    const size = (r?.disks ?? []).reduce((a, d) => a + d.size, 0);
    return [
      this.headLine(o, r, false),
      ...(this.err ? [div().text_size(12).text_color(o.fix).child(this.err)] : []),
      this.section(o, r?.perCore?.length ? `CPU · ${r.perCore.length} cores` : `CPU · the last ${(HISTORY_BANDS * EVERY_MS) / 1000} seconds`, "pulse"),
      this.cpuNow(o, r, w),
      div().flex_none().h(6),
      this.row(o, "Memory", this.meter(o, r?.mem), r ? pct(r.mem) : "", r ? bytesOf(r.memUsed, r.memTotal) : ""),
      ...(size > 0 ? [this.row(o, "Disk", this.meter(o, (100 * used) / size), pct((100 * used) / size), bytesOf(used, size))] : []),
    ];
  }

  // ── drawing: the details, as the popup's ───────────────────────────────

  // What it is, and how it's doing in a word.
  headLine(o, r, about) {
    const levelCol = levelColor(o, r?.level);
    const what = r ? (about ? [r.release || r.os, r.kernel, r.arch, `${r.cores} cores`, r.uptime && `up ${r.uptime}`] : [r.release || r.os, `${r.cores} cores`, `up ${r.uptime}`]) : [];
    return h_flex().flex_none().gap(8).items_center()
      .child(div().flex_none().text_size(15).font_semibold().text_color(o.fg).child(r?.host ?? (this.err ? "Not answering" : "Reading…")))
      .when(Boolean(r), (el) => el.child(h_flex().flex_none().h(20).px(7).gap(5).items_center().rounded(5).bg(tint(levelCol, 0.15))
        .child(div().w(6).h(6).rounded_full().bg(levelCol))
        .child(div().text_size(10.5).font_semibold().text_color(levelCol).child(r.level === "ok" ? "OK" : `${r.level.toUpperCase()} ${r.why}`))))
      .child(div().flex_1())
      .when(Boolean(r), (el) => el.child(div().min_w(0).truncate().text_size(11.5).text_color(o.dim).child(what.filter(Boolean).join(" · "))));
  }

  // A graph's heading: its name, its reading in the graph's colour (its
  // level's, when it wants a look), more about it dim.
  heading(o, name, value, more, color) {
    return h_flex().flex_none().h(18).gap(8).items_center()
      .child(div().flex_none().text_size(10.5).font_semibold().text_color(o.muted).child(name))
      .child(div().flex_none().font_family(MONO).text_size(12).font_semibold().text_color(color).child(value))
      .child(div().flex_1().min_w(0).truncate().text_size(11).text_color(o.dim).child(more ?? ""));
  }

  // The rule over a graph, in its colour but quieter, saying what reaches
  // its top.
  ceiling(o, hue, label) {
    return h_flex().flex_none().h(12).gap(6).items_center()
      .child(div().flex_1().h(1).bg(tint(hue, 0.4)))
      .child(div().flex_none().font_family(MONO).text_size(10).text_color(o.dim).child(label));
  }

  // A graph: a column a value, the newest on the right, its top bright and
  // the rest soft; a moment that wanted a look yellow, one that wanted you
  // red. A gap (-1) is where there's nothing.
  graph(o, vals, w, h, top, hue, levelOf) {
    const n = colsFor(w);
    const vs = vals.slice(-n);
    const empty = (k) => div().flex_none().w(COL_W).h(1).bg(tint(o.line, k));
    return h_flex().flex_none().w(w).h(h).items_end().gap(COL_GAP).children([
      ...Array.from({ length: n - vs.length }, () => empty(0.7)),
      ...vs.map((v) => {
        if (v == null || v < 0) return empty(0.25);
        const ph = top > 0 ? Math.min(h, (v / top) * h) : 0;
        if (ph < 0.5) return empty(0.7);
        const c = levelHue(o, hue, levelOf(v));
        const hh = Math.max(1, Math.round(ph));
        if (hh <= 2) return div().flex_none().w(COL_W).h(hh).bg(c);
        return v_flex().flex_none().w(COL_W).h(hh).child(div().flex_none().h(2).bg(c)).child(div().flex_1().bg(tint(c, 0.32)));
      }),
    ]);
  }

  chart(o, { name, value, more, hue, level = "ok", w, vals, h, top, label, levelOf = calm }) {
    return v_flex().flex_none().w(w).gap(2)
      .child(this.heading(o, name, value, more, levelHue(o, hue, level)))
      .child(this.ceiling(o, hue, this.day ? `${label} · 24h` : label))
      .child(this.graph(o, vals, w, h, top, hue, levelOf));
  }

  // A graph's values: the sampler's last minutes, or with the day on, its
  // last day, a column the most its minutes got.
  series(r, w, pick, dayPick = pick) {
    if (this.day) return dayColumns(this.dayPts, colsFor(w), dayPick);
    return (r.history ?? []).map(pick);
  }

  // Each core now, a small bar each.
  coreStrip(o, hue, cores, w) {
    const n = cores.length;
    const cw = Math.max(3, Math.min(12, Math.floor((w - 44) / n) - 2));
    return h_flex().flex_none().gap(8).items_center()
      .child(div().flex_none().w(36).text_size(10.5).text_color(o.dim).child("cores"))
      .child(h_flex().flex_1().min_w(0).flex_wrap().gap(2).children(cores.map((v) => {
        const lit = Math.round((Math.max(0, Math.min(100, v)) / 100) * 12);
        return v_flex().flex_none().w(cw).h(12).justify_end().bg(tint(o.line, 0.35)).rounded(1)
          .child(div().w_full().h(lit).rounded(1).bg(levelHue(o, hue, pctLevel(v))));
      })));
  }

  // When the day's graph's parts were.
  timeAxis(o) {
    return h_flex().flex_none().justify_between().text_size(10).font_family(MONO).text_color(o.dim)
      .children(["24h ago", "18h", "12h", "6h", "now"].map((s) => div().child(s)));
  }

  // The CPU across the width, its cores under it; then load and memory
  // beside network, disk traffic and the GPUs.
  graphs(o, H, r, w) {
    const colW = Math.floor((w - 24) / 2);
    let cpuMore = "";
    if (r.os !== "darwin") cpuMore = `user ${pct(r.user)} · system ${pct(r.system)}${r.os === "linux" ? ` · iowait ${pct(r.iowait)}` : ""}`;
    if (r.tempC > 0) cpuMore = [cpuMore, `${Math.round(r.tempC)}°C`].filter(Boolean).join(" · ");
    const out = [this.chart(o, { name: "CPU", value: r.warming ? "–" : pct(r.cpu), more: cpuMore, hue: H.cpu, level: pctLevel(r.cpu), w,
      vals: this.series(r, w, (p) => p.c, (p) => Math.max(p.c, p.cx ?? 0)), h: 64, top: 100, label: "100%", levelOf: pctLevel })];
    if (this.day) out.push(this.timeAxis(o));
    else if ((r.perCore ?? []).length > 1) out.push(this.coreStrip(o, H.cpu, r.perCore, w));

    const left = [];
    if (r.os !== "windows") {
      // Windows has no load average.
      left.push(this.chart(o, { name: "LOAD", value: `${(r.loadPerCore ?? 0).toFixed(2)} a core`, more: r.load.map((l) => l.toFixed(2)).join(" "),
        hue: H.load, level: loadLevel(r.loadPerCore), w: colW, vals: this.series(r, colW, (p) => p.l, (p) => Math.max(p.l, p.lx ?? 0)),
        h: 40, top: 2, label: "2.00", levelOf: loadLevel }));
    }
    let memMore = bytesOf(r.memUsed, r.memTotal);
    if (r.swapTotal > 0) memMore += ` · swap ${bytesOf(r.swapUsed ?? 0, r.swapTotal)}`;
    left.push(this.chart(o, { name: "MEMORY", value: pct(r.mem), more: memMore, hue: H.mem, level: pctLevel(r.mem), w: colW,
      vals: this.series(r, colW, (p) => p.m), h: 40, top: 100, label: "100%", levelOf: pctLevel }));
    // The CPU's temperature (on Windows the hottest ACPI thermal zone, the
    // one the firmware cools by: near the CPU, not a core's own), and the
    // GPU's under it, from the sampler's points like the rest (tc, tg; the
    // GPU's only kept while it's read, so it has gaps). Before the sampler
    // has kept any, the CPU's readings since the window opened.
    const hasTemps = (ps) => (ps ?? []).some((p) => p.tc > 0);
    if (r.tempC > 0 || (this.day ? hasTemps(this.dayPts) : hasTemps(r.history))) {
      const g = r.gpus?.[0];
      const more = [g?.Temp > 0 ? `GPU ${Math.round(g.Temp)}°C` : "", r.os === "windows" ? "thermal zone" : ""].filter(Boolean).join(" · ");
      const tl = r.tempC > 0 ? tempLevel(r.tempC) : "ok";
      const temp = (k) => (p) => (p[k] > 0 ? p[k] : -1);
      const cpuVals = this.day || hasTemps(r.history) ? this.series(r, colW, temp("tc"), (p) => Math.max(temp("tc")(p), temp("tcx")(p))) : this.tempHist;
      const gpuVals = this.series(r, colW, temp("tg"));
      const parts = [this.chart(o, { name: "TEMPERATURE", value: r.tempC > 0 ? `CPU ${Math.round(r.tempC)}°C` : "CPU –", more, hue: H.temp,
        level: tl, w: colW, vals: cpuVals, h: 40, top: TEMP_TOP, label: `${TEMP_TOP}°C`, levelOf: tempLevel })];
      if (gpuVals.some((v) => v > 0)) {
        parts.push(this.ceiling(o, H.gpu, `GPU · ${TEMP_TOP}°C`), this.graph(o, gpuVals, colW, 24, TEMP_TOP, H.gpu, tempLevel));
      }
      left.push(v_flex().flex_none().w(colW).gap(2).children(parts));
    }

    // Traffic has no ceiling of its own: the graph's top is the most of
    // what it shows, and the rule says what that was.
    const right = [];
    const netVals = this.series(r, colW, (p) => p.n);
    const netTop = Math.max(64 * 1024, ...netVals);
    right.push(this.chart(o, { name: "NETWORK", value: `↓ ${perSec(r.netRx)}`, more: `↑ ${perSec(r.netTx)}`, hue: H.net, w: colW,
      vals: netVals, h: 40, top: netTop, label: perSec(netTop) }));
    if (r.hasDiskIO) {
      const ioVals = this.series(r, colW, (p) => p.d);
      const ioTop = Math.max(1 << 20, ...ioVals);
      right.push(this.chart(o, { name: "DISK IO", value: `read ${perSec(r.diskRead)}`, more: `write ${perSec(r.diskWrite)}`, hue: H.disk, w: colW,
        vals: ioVals, h: 40, top: ioTop, label: perSec(ioTop) }));
    }
    (r.gpus ?? []).forEach((g, i) => {
      const name = r.gpus.length > 1 ? `GPU ${i}` : "GPU";
      const more = `${(g.MemUsed / 1024).toFixed(1)}G of ${(g.MemTotal / 1024).toFixed(0)}G · ${Math.round(g.Temp)}°C`;
      const ls = [pctLevel(g.Util), tempLevel(g.Temp)];
      const l = ls.includes("hot") ? "hot" : ls.includes("warn") ? "warn" : "ok";
      // The sampler keeps no GPU history: no day of it.
      if (i === 0 && !this.day) {
        right.push(this.chart(o, { name, value: pct(g.Util), more, hue: H.gpu, level: l, w: colW, vals: this.gpuHist, h: 40, top: 100,
          label: "100%", levelOf: pctLevel }));
      } else right.push(this.heading(o, name, pct(g.Util), more, levelHue(o, H.gpu, l)));
    });
    out.push(div().flex_none().h(4));
    out.push(h_flex().flex_none().gap(24).items_start()
      .child(v_flex().flex_none().w(colW).gap(12).children(left))
      .child(v_flex().flex_none().w(colW).gap(12).children(right)));
    return out;
  }

  // A gauge: a bar filled to pct, in a colour.
  gauge(o, p, w, color) {
    const fill = Math.round((Math.max(0, Math.min(100, p ?? 0)) / 100) * w);
    return div().flex_none().w(w).h(8).rounded(2).bg(tint(o.line, 0.45))
      .child(div().h_full().w(p > 0 ? Math.max(2, fill) : 0).rounded(2).bg(color));
  }

  listTitle(o, name, note) {
    return h_flex().flex_none().h(18).gap(8).items_center()
      .child(div().flex_none().text_size(10.5).font_semibold().text_color(o.muted).child(name))
      .when(Boolean(note), (el) => el.child(div().min_w(0).truncate().text_size(11).text_color(o.dim).child(note)));
  }

  // Every filesystem: how full, what's free, and when it won't be, if it's
  // filling.
  filesystems(o, H, r, w) {
    const rows = (r.disks ?? []).map((d) => h_flex().flex_none().h(20).gap(8).items_center()
      .child(div().flex_none().w(64).truncate().font_family(MONO).text_size(11.5).text_color(o.fg).child(diskName(d.mount)))
      .child(this.gauge(o, d.pct, Math.max(40, w - 64 - 40 - 150 - 24), levelHue(o, H.disk, d.level)))
      .child(div().flex_none().w(40).flex().justify_end().font_family(MONO).text_size(11.5).text_color(levelHue(o, o.fg, d.level)).child(pct(d.pct)))
      .child(h_flex().flex_none().w(150).gap(6).text_size(11)
        .child(div().text_color(o.dim).child(`${bytes(d.free ?? d.size - d.used)} free`))
        .when(Boolean(d.full), (el) => el.child(div().font_semibold().text_color(levelColor(o, d.fullLevel)).child(`full ${d.full}`)))));
    return v_flex().flex_none().w(w).gap(2)
      .child(this.listTitle(o, "FILESYSTEMS"))
      .children(rows.length ? rows : [div().text_size(11).text_color(o.dim).child("None worth showing.")]);
  }

  // A process: its CPU (a core is 100%), memory, threads, pid and name;
  // with a bar of what it's sorted by, as a share of the most on the list.
  procRow(o, H, p, w, bar = null) {
    const cell = (wd, text, color = o.dim) => div().flex_none().w(wd).flex().justify_end().font_family(MONO).text_size(11).text_color(color).child(text);
    return h_flex().flex_none().h(19).gap(8).items_center()
      .when(Boolean(bar), (el) => el.child(this.gauge(o, bar?.pct, 120, bar?.color)))
      .child(cell(54, pct(p.cpu), levelHue(o, o.fg, p.level)))
      .child(cell(60, bytes(p.rss), o.fg))
      .child(cell(36, p.threads ? String(p.threads) : ""))
      .child(cell(56, String(p.pid)))
      .child(div().flex_1().min_w(0).truncate().text_size(11.5).text_color(o.fg).child(p.name));
  }

  procHead(o, bar) {
    const cell = (wd, text, on, cmd) => div().id(`sort-${text}`).flex_none().w(wd).flex().justify_end().text_size(10.5).font_semibold()
      .text_color(on ? o.fg : o.dim).when(Boolean(cmd), (el) => el.cursor_pointer().on_click((_e, cx) => {
        this.command(cmd, cx);
        cx.notify();
      })).child(text);
    return h_flex().flex_none().h(18).gap(8).items_center()
      .when(bar, (el) => el.child(div().flex_none().w(120)))
      .child(cell(54, "CPU", bar && !this.byMem, bar && "bycpu"))
      .child(cell(60, "MEM", bar && this.byMem, bar && "bymem"))
      .child(cell(36, "THR"))
      .child(cell(56, "PID"))
      .child(div().flex_1().pl(2).text_size(10.5).font_semibold().text_color(o.dim).child("PROCESS"));
  }

  busiest(o, H, r, w) {
    const top = (r.top ?? []).slice(0, BUSIEST);
    return v_flex().flex_none().w(w).gap(2)
      .child(this.listTitle(o, "BUSIEST", "t for every process"))
      .child(this.procHead(o, false))
      .children(top.length ? top.map((p) => this.procRow(o, H, p, w))
        : [div().text_size(11).text_color(o.dim).child("Reading… a process needs two readings for its CPU.")]);
  }

  detailBody(o, H, r, w) {
    const colW = Math.floor((w - 24) / 2);
    if (!r) return [this.headLine(o, r, true), ...(this.err ? [div().text_size(12).text_color(o.fix).child(this.err)] : [])];
    return [
      this.headLine(o, r, true),
      ...(this.err ? [div().text_size(12).text_color(o.fix).child(this.err)] : []),
      div().flex_none().h(2),
      ...this.graphs(o, H, r, w),
      div().flex_none().h(6),
      h_flex().flex_none().gap(24).items_start()
        .child(this.filesystems(o, H, r, colW))
        .child(this.busiest(o, H, r, colW)),
    ];
  }

  // Every process, by CPU or memory.
  procsBody(o, H, r, w) {
    if (!r) return [this.headLine(o, r, true)];
    const sum = [`${(r.processes ?? 0).toLocaleString()} processes`];
    if (r.threads > 0) sum.push(`${r.threads.toLocaleString()} threads`);
    sum.push(`CPU ${pct(r.cpu)} of ${r.cores} cores`, `memory ${bytesOf(r.memUsed, r.memTotal)}`);
    const ps = (r.top ?? []).slice();
    if (this.byMem) ps.sort((a, b) => b.rss - a.rss);
    // The bars: a share of the most on the list; a core at least, so an
    // idle machine's stay short.
    const most = this.byMem ? Math.max(1, ...ps.map((p) => p.rss)) : Math.max(100, ...ps.map((p) => p.cpu));
    return [
      this.headLine(o, r, true),
      ...(this.err ? [div().text_size(12).text_color(o.fix).child(this.err)] : []),
      div().text_size(11.5).text_color(o.dim).child(sum.join(" · ")),
      div().flex_none().h(4),
      this.procHead(o, true),
      ...(ps.length ? ps.slice(0, PROC_ROWS).map((p) => this.procRow(o, H, p, w, {
        pct: (100 * (this.byMem ? p.rss : p.cpu)) / most,
        color: this.byMem ? H.mem : levelHue(o, H.cpu, p.level),
      })) : [div().text_size(11).text_color(o.dim).child("Reading… a process needs two readings for its CPU.")]),
    ];
  }

  // The agents' accounts: each limit, how fast its agents are using it, and
  // the agents on it.
  aiBody(o, H, w) {
    const ai = this.ai;
    const head = h_flex().flex_none().gap(8).items_center()
      .child(div().text_size(15).font_semibold().text_color(o.fg).child("AI usage and limits"))
      .child(div().flex_1())
      .child(div().text_size(11.5).text_color(o.dim).child(this.day ? "the last day" : "the last 3 hours"));
    if (!ai) return [head, div().text_size(12).text_color(this.aiErr ? o.fix : o.dim).child(this.aiErr || "Reading…")];
    const span = this.day ? 288 : 36; // five-minute values
    const out = [head];
    if (this.aiErr) out.push(div().text_size(12).text_color(o.fix).child(this.aiErr));
    if (!ai.accounts.length) out.push(div().text_size(12).text_color(o.dim).child("No Claude or Codex login found on this machine."));
    for (const a of ai.accounts) {
      const lc = levelColor(o, a.level);
      out.push(div().flex_none().h(4));
      out.push(h_flex().flex_none().gap(8).items_center()
        .child(div().flex_none().text_size(13).font_semibold().text_color(o.fg).child(a.name))
        .child(div().flex_none().text_size(11.5).text_color(o.dim).child([a.kind === "codex" ? "Codex" : "Claude", a.plan].filter((x) => x && x !== a.name).join(" · ")))
        .when(a.level !== "ok", (el) => el.child(h_flex().flex_none().h(18).px(6).gap(4).items_center().rounded(5).bg(tint(lc, 0.15))
          .child(div().text_size(10.5).font_semibold().text_color(lc).child(a.level.toUpperCase()))))
        .child(div().flex_1())
        .when(Boolean(a.credits), (el) => el.child(div().text_size(11).text_color(o.dim).child(a.credits)))
        .when(Boolean(a.ago), (el) => el.child(div().text_size(11).text_color(o.dim).child(`as of ${a.ago}`))));
      if (a.err) out.push(div().text_size(11.5).text_color(o.fix).child(a.err));
      for (const l of a.limits) {
        out.push(h_flex().flex_none().h(20).gap(8).items_center()
          .child(div().flex_none().w(70).truncate().text_size(11.5).text_color(l.active ? o.fg : o.dim).child(l.label))
          .child(this.gauge(o, l.percent, 260, levelColor(o, l.level)))
          .child(div().flex_none().w(44).flex().justify_end().font_family(MONO).text_size(11.5).text_color(levelHue(o, o.fg, l.level)).child(pct(l.percent)))
          .child(div().flex_1().min_w(0).truncate().text_size(11).text_color(o.dim).child(`resets ${l.resets}${l.active ? " · the one that binds now" : ""}`)));
      }
      // How fast its agents are using it: only where the agents are known.
      const usage = spread((a.usage ?? []).slice(-span), colsFor(w));
      const utop = Math.max(1000, ...usage);
      if (ai.agents.length) out.push(this.chart(o, { name: "TOKENS A MINUTE", value: Math.round(a.rate ?? 0).toLocaleString(), more: "its agents, now", hue: H.usage, w,
        vals: usage, h: 36, top: utop, label: `${Math.round(utop).toLocaleString()}/min` }));
      const rows = ai.agents.filter((g) => g.account === a.key);
      for (const g of rows) {
        const sc = { working: o.work, blocked: o.need, done: o.review }[g.status] ?? o.dim;
        out.push(h_flex().flex_none().h(19).gap(8).items_center()
          .child(div().flex_none().w(6).h(6).rounded_full().bg(sc))
          .child(div().flex_1().min_w(0).truncate().text_size(11.5).text_color(o.fg).child(g.title))
          .child(div().flex_none().text_size(11).text_color(o.dim).child([g.space, g.model].filter(Boolean).join(" · ")))
          .child(div().flex_none().w(70).flex().justify_end().font_family(MONO).text_size(11).text_color(o.fg).child(`${Math.round(g.rate).toLocaleString()}/min`)));
      }
    }
    if (!ai.agents.length && ai.accounts.length) {
      out.push(div().flex_none().h(4));
      out.push(div().text_size(11).text_color(o.dim).child("Each agent's own usage comes from herdr's TUI, which isn't running here: these are the accounts' limits."));
    }
    return out;
  }

  // ── the dev processes ──────────────────────────────────────────────────

  // A button: a word, red when it stops things; dimmed and dead when off.
  button(o, id, label, click, { danger = false, off = false } = {}) {
    const c = danger ? o.fix : o.fg;
    return h_flex().id(id).flex_none().h(22).px(9).items_center().rounded(5).border_1()
      .border_color(off ? o.line : danger ? tint(o.fix, 0.5) : o.line)
      .text_size(11.5).text_color(off ? o.dim : c)
      .when(!off, (el) => el.cursor_pointer().hover((s) => s.bg(danger ? tint(o.fix, 0.14) : o.raised))
        .on_mouse_down("left", (_e, cx) => cx.stop_propagation())
        .on_click((_e, cx) => {
          cx.stop_propagation();
          click(cx);
          cx.notify();
        }))
      .child(label);
  }

  // Every dev process tree still running: orphans first, each with what it
  // is, its project, ports and age, who started it and a Stop; protected
  // ones (Claude Code, its MCP servers, VS Code, Herdr, this) only when
  // asked for, and never a Stop.
  devBody(o, w) {
    const d = this.dev;
    const all = d?.groups ?? [];
    const groups = all.filter((g) => this.devProtected || !g.protection);
    const orphans = all.filter((g) => g.orphan && !g.protection);
    const hidden = all.length - groups.length;
    const armed = Date.now() < this.devArmed;
    const status = d
      ? `${all.filter((g) => !g.protection).length} running${hidden ? `, ${hidden} protected hidden` : ""} · updated ${new Date(d.at).toLocaleTimeString()}`
      : this.devErr ? "" : "Reading…";
    const toggle = h_flex().id("dev-protected").flex_none().h(22).gap(6).items_center().cursor_pointer()
      .on_mouse_down("left", (_e, cx) => cx.stop_propagation())
      .on_click((_e, cx) => {
        this.command("protected", cx);
        cx.notify();
      })
      .child(h_flex().w(13).h(13).items_center().justify_center().rounded(3).border_1().border_color(this.devProtected ? o.accent : o.line)
        .when(this.devProtected, (el) => el.bg(o.accent).child(icon("check", o.surface, 10))))
      .child(div().text_size(11.5).text_color(o.muted).child("show protected"));
    const stopAll = this.button(o, "dev-stop-orphans",
      orphans.length ? (armed ? `Click again: stop ${orphans.length}` : `Stop all orphaned (${orphans.length})`) : "Stop all orphaned",
      (cx) => {
        if (!armed) {
          this.devArmed = Date.now() + ARM_MS;
          cx.timer.after(ARM_MS, (cx) => cx.notify());
          return;
        }
        this.devArmed = 0;
        this.stopDev(orphans.map((g) => g.key), `${orphans.length} orphaned group${orphans.length === 1 ? "" : "s"}`, cx);
      }, { danger: true, off: !orphans.length });
    const out = [
      h_flex().flex_none().gap(10).items_center()
        .child(div().flex_none().text_size(15).font_semibold().text_color(o.fg).child("Dev processes"))
        .child(div().flex_1().min_w(0).truncate().text_size(11.5).text_color(o.dim).child(status))
        .child(toggle)
        .child(stopAll),
    ];
    if (this.devErr) out.push(div().text_size(12).text_color(o.fix).child(this.devErr));
    if (this.devMsg) out.push(div().text_size(11.5).text_color(this.devMsg.bad ? o.fix : o.review).child(this.devMsg.text));
    if (!d) return out;
    if (!groups.length) {
      out.push(div().flex_none().mt(6).p(24).rounded(8).border_1().border_color(o.line).flex().justify_center()
        .text_size(12).text_color(o.dim).child("Nothing left running. All clear."));
      return out;
    }
    for (const g of groups) out.push(this.devGroup(o, g, w, d.oldHours ?? 6));
    return out;
  }

  devGroup(o, g, w, oldHours) {
    const opened = this.devOpen.has(g.key);
    const chips = [];
    if (g.project) chips.push(chip(o, `dev-proj-${g.key}`, [g.project]));
    for (const p of g.ports) chips.push(chip(o, `dev-port-${g.key}-${p}`, [`:${p}`], { color: o.accent, mono: true }));
    if (g.orphan) chips.push(chip(o, `dev-orphan-${g.key}`, ["orphaned"], { color: o.work }));
    else if (g.ageHours >= oldHours) chips.push(chip(o, `dev-old-${g.key}`, [`running ${ago(g.ageHours)}`], { color: o.work }));
    if (g.protection) chips.push(chip(o, `dev-prot-${g.key}`, [`protected: ${g.protection}`]));
    const meta = [g.orphan ? "its starter has stopped" : `started by ${g.startedBy}`, `${ago(g.ageHours)} ago`];
    if (g.memMb != null) meta.push(`${g.memMb} MB`);
    if (g.pid) meta.push(`pid ${g.pid}`);
    return v_flex().id(`dev-${g.key}`).flex_none().w(w).gap(3).px(12).py(8).rounded(7).border_1().border_color(o.line)
      .bg(g.orphan && !g.protection ? tint(o.work, 0.06) : tint(o.sunk, 0.35))
      .when(g.orphan && !g.protection, (el) => el.border_l_2().border_color(o.work))
      .when(Boolean(g.protection), (el) => el.opacity(0.75))
      .child(h_flex().flex_none().gap(8).items_center()
        .child(div().flex_none().text_size(13).font_semibold().text_color(o.fg).child(g.label))
        .child(h_flex().flex_1().min_w(0).gap(5).items_center().overflow_hidden().children(chips))
        .child(this.button(o, `dev-stop-${g.key}`, "Stop", (cx) => this.stopDev([g.key], g.label, cx), { danger: true, off: Boolean(g.protection) })))
      .child(div().flex_none().truncate().font_family(MONO).text_size(11).text_color(o.muted).child(g.command || ""))
      .child(h_flex().flex_none().gap(8).items_center()
        .child(div().flex_1().min_w(0).truncate().text_size(11).text_color(o.dim).child(meta.join(" · ")))
        .child(h_flex().id(`dev-more-${g.key}`).flex_none().gap(4).items_center().cursor_pointer()
          .on_mouse_down("left", (_e, cx) => cx.stop_propagation())
          .on_click((_e, cx) => {
            if (opened) this.devOpen.delete(g.key);
            else this.devOpen.add(g.key);
            cx.notify();
          })
          .child(div().text_size(11).text_color(o.dim).child(`${g.count} process${g.count === 1 ? "" : "es"}`))
          .child(icon(opened ? "collapse" : "expand", o.dim, 10))))
      .when(opened, (el) => el.children(g.members.map((m) => div().flex_none().truncate().font_family(MONO).text_size(10.5).text_color(o.dim)
        .child(`${m.pid || m.id} ${m.name}${m.ports?.length ? ` :${m.ports.join(",")}` : ""}  ${m.cmd}`))));
  }

  // The keys, as the popup's footer has them: each a click too.
  footer(o) {
    const k = (keys, label, cmd) => key(o, keys, label, (cx) => {
      if (cmd === "close") this.back();
      else this.command(cmd, cx);
      cx.notify();
    }, `key-${cmd}`);
    return h_flex().flex_none().h(36).px(16).gap(16).items_center().border_t_1().border_color(o.line).bg(tint(o.sunk, 0.6))
      .child(k(["esc"], this.view === "detail" ? "close" : "back", "close"))
      .child(k(["z"], this.day ? "last minutes" : "last day", "day"))
      .child(k(["←", "→"], "machines", "next"))
      .child(k(["t"], this.view === "procs" ? "details" : "processes", "procs"))
      .child(k(["a"], this.view === "ai" ? "details" : "agents", "agents"))
      .child(k(["d"], this.view === "dev" ? "details" : "dev processes", "dev"))
      .child(k(["r"], "reconnect", "reconnect"));
  }

  // The title bar, what you drag the window by: the name, and the machine
  // shown as a dropdown: a click lists them all, a pick shows it.
  topBar(t, o) {
    const stop = (el) => el.on_mouse_down("left", (_e, cx) => cx.stop_propagation());
    const list = this.machineList();
    const cur = list.find((m) => m.key === this.machine) ?? list[0];
    const trigger = stop(h_flex().id("machine").flex_none().h(24).pl(8).pr(6).gap(6).items_center().rounded(6).cursor_pointer()
      .border_1().border_color(this.picking ? o.accent : o.line).when(Boolean(this.picking), (el) => el.bg(o.raised))
      .hover((s) => s.bg(o.raised))
      .on_click((_e, cx) => {
        this.picking = !this.picking;
        cx.notify();
      }))
      .child(icon(cur?.remote ? "server" : "laptop", o.muted, 12))
      .child(div().font_family(MONO).text_size(11.5).text_color(o.fg).child(cur?.label ?? "…"))
      .child(icon("chevron", o.dim, 11));
    const options = v_flex().w(220).p(4).gap(1).rounded(8).border_1().border_color(o.line).bg(o.surface).shadow_md()
      .on_mouse_down_out((_e, cx) => {
        this.picking = false;
        cx.notify();
      })
      .children(list.map((m) => {
        const on = m.key === this.machine;
        return stop(h_flex().id(`m-${m.key ?? "here"}`).h(28).px(8).gap(8).items_center().rounded(5).cursor_pointer()
          .when(on, (el) => el.bg(tint(o.accent, 0.16)))
          .when(!on, (el) => el.hover((s) => s.bg(o.raised)))
          .on_click((_e, cx) => {
            this.picking = false;
            this.pick(m.key, cx);
            cx.notify();
          }))
          .child(icon(m.remote ? "server" : "laptop", on ? o.fg : o.dim, 12))
          .child(div().flex_1().min_w(0).truncate().font_family(MONO).text_size(11.5).text_color(m.down ? o.dim : o.fg).child(m.label))
          .when(Boolean(m.down), (el) => el.child(div().text_size(10.5).text_color(o.dim).child("offline")))
          .when(on, (el) => el.child(icon("check", o.accent, 12)));
      }));
    return h_flex().flex_none().h(38).px(12).gap(8).items_center().border_b_1().border_color(o.line).bg(tint(o.sunk, 0.6))
      .child(icon("pulse", o.accent, 14))
      .child(div().flex_none().text_size(12.5).font_semibold().text_color(o.fg).child("Vitals"))
      .child(Popup.new("machines", trigger).anchor("top_left").when(Boolean(this.picking), (el) => el.content(options)))
      .child(div().flex_1())
      .when(this.demo, (el) => el.child(div().flex_none().text_size(11).text_color(o.dim).child("demo")))
      // Compact or the details: a click switches, and it's kept.
      .child(stop(h_flex().id("size").flex_none().h(22).px(6).gap(4).items_center().rounded(5).cursor_pointer()
        .hover((s) => s.bg(t.hover)).on_click((_e, cx) => {
          this.command("compact", cx);
          cx.notify();
        }))
        .child(icon(this.compact ? "expand" : "collapse", o.muted, 12))
        .child(div().text_size(11).text_color(o.muted).child(this.compact ? "More" : "Less")))
      .child(stop(h_flex().id("close").flex_none().w(22).h(22).items_center().justify_center().rounded(5).cursor_pointer()
        .hover((s) => s.bg(t.hover)).on_click(() => this.shut()))
        .child(icon("cross", o.muted, 12)));
  }

  // ── the status bar's line ──────────────────────────────────────────────

  // A small graph: the last few readings, a thin column each.
  spark(o, vals, top, hue, levelOf) {
    const vs = vals.slice(-SPARK_N);
    return h_flex().flex_none().h(12).items_end().gap(1).children([
      ...Array.from({ length: SPARK_N - vs.length }, () => div().flex_none().w(2).h(1).bg(tint(o.line, 0.7))),
      ...vs.map((v) => div().flex_none().w(2).h(Math.max(1, Math.min(12, Math.round((v / top) * 12)))).bg(levelHue(o, hue, levelOf(v)))),
    ]);
  }

  // The bar's line, in order of what matters: CPU, memory, temperatures,
  // the word when it isn't OK, then network and disks. It's narrow (500 px,
  // with the orphans' chip in it too): what doesn't fit whole is left out,
  // by a guess at each group's width, rather than cut off at the edge.
  renderBar() {
    const t = theme();
    const o = tones(t);
    const H = hues(t);
    const r = this.reading;
    const hist = r?.history ?? [];
    const lc = levelColor(o, r?.level);
    const label = (s) => div().flex_none().text_size(10.5).font_semibold().text_color(o.dim).child(s);
    const value = (s, color) => div().flex_none().font_family(MONO).text_size(11).text_color(color).child(s);
    const group = (...kids) => h_flex().flex_none().gap(5).items_center().children(kids);
    // Widths, guessed (a little over, measured at the app's 0.8 zoom, where
    // a 500 px block is 400 wide): a label's letter, a value's, the spark, the gaps.
    const lw = (s) => s.length * 6.2;
    const vw = (s) => s.length * 5.8;
    const SPARK_W = SPARK_N * 3 - 1;
    const GAP = 10;
    let room = (this.size?.width ?? 400) - 20 - 12; // padding, the icon
    const kids = [];
    const put = (w, el) => {
      if (w + GAP > room) return;
      room -= w + GAP;
      kids.push(el);
    };
    if (this.devOrphans > 0) {
      const text = `${this.devOrphans} orphaned`;
      // Orphaned dev processes, only when there are: a click opens them.
      put(24 + text.length * 5.4, h_flex().id("vitals-bar-dev").flex_none().h(18).px(6).gap(4).items_center().rounded(4)
        .bg(tint(o.work, 0.15)).cursor_pointer().hover((s) => s.bg(tint(o.work, 0.28)))
        .on_mouse_down("left", (_e, cx) => cx.stop_propagation())
        .on_click((_e, cx) => {
          cx.stop_propagation();
          if (windowsOpen > 0) run("vitals.devopen");
          else {
            openOn = "dev";
            run("mod.open", { name: "vitals" });
          }
        })
        .child(div().w(6).h(6).rounded_full().bg(o.work))
        .child(div().text_size(10.5).font_semibold().text_color(o.work).child(text)));
    }
    if (r) {
      const cpu = r.warming ? "–" : pct(r.cpu);
      put(lw("CPU") + SPARK_W + vw(cpu) + 10, group(label("CPU"), this.spark(o, hist.map((p) => p.c), 100, H.cpu, pctLevel),
        value(cpu, levelHue(o, o.fg, pctLevel(r.cpu)))));
      put(lw("MEM") + SPARK_W + vw(pct(r.mem)) + 10, group(label("MEM"), this.spark(o, hist.map((p) => p.m), 100, H.mem, pctLevel),
        value(pct(r.mem), levelHue(o, o.fg, pctLevel(r.mem)))));
      // Temperatures: each only where there's one to read.
      const temps = [["CPU", this.cpuT], ["GPU", this.gpuT]].filter(([, x]) => x);
      if (temps.length) {
        const parts = temps.flatMap(([name, x], i) => [
          ...(i ? [div().flex_none().text_color(o.dim).child("·")] : []),
          label(name), value(deg(x.c), levelHue(o, o.fg, tempLevel(x.c)))]);
        put(temps.reduce((a, [name, x], i) => a + (i ? 15 : 0) + lw(name) + vw(deg(x.c)) + 5, 0), group(...parts));
      }
      if (r.level !== "ok") {
        const why = `${r.level.toUpperCase()} ${r.why}`;
        put(lw(why), div().flex_none().text_size(10.5).font_semibold().text_color(lc).child(why));
      }
      const rx = `↓${bytes(r.netRx)}`;
      const tx = `↑${bytes(r.netTx)}`;
      put(lw("NET") + vw(rx) + vw(tx) + 10, group(label("NET"), value(rx, o.fg), value(tx, o.fg)));
      for (const d of (r.disks ?? []).slice(0, 3)) {
        const name = diskName(d.mount);
        put(lw(name) + vw(pct(d.pct)) + 5 + (d.full ? vw(`full ${d.full}`) + 5 : 0), group(label(name),
          value(pct(d.pct), levelHue(o, o.fg, d.level)),
          ...(d.full ? [value(`full ${d.full}`, levelColor(o, d.fullLevel))] : [])));
      }
    }
    return h_flex().id("vitals-bar").size_full().px(10).gap(GAP).items_center().overflow_hidden().bg(t.chrome).border_t(1).border_color(t.border)
      .text_size(11.8).text_color(t.muted).cursor_pointer()
      .on_size_change((size, cx) => {
        if (this.size?.width !== size.width) {
          this.size = size;
          cx.notify();
        }
      })
      .on_click(() => run("mod.open", { name: "vitals" }))
      .child(icon("pulse", r ? lc : o.dim, 12))
      .when(!r, (el) => el.child(div().text_color(this.err ? o.fix : o.dim).truncate().child(this.err ? "Vitals: not answering" : "Vitals…")))
      .children(kids);
  }

  render() {
    if (this.bar) return this.renderBar();
    const t = theme();
    const o = tones(t);
    const H = hues(t);
    const r = this.reading;
    const c = this.compact;
    const W = c ? COMPACT_W : DETAIL_W;
    const w = W - 32;
    const body = c ? this.compactBody(o, r)
      : this.view === "procs" ? this.procsBody(o, H, r, w)
      : this.view === "ai" ? this.aiBody(o, H, w)
      : this.view === "dev" ? this.devBody(o, w)
      : this.detailBody(o, H, r, w);
    return v_flex()
      .id("vitals")
      .w(W)
      .when(!c, (el) => el.h(DETAIL_H))
      .bg(t.popover)
      .text_size(12.5)
      .track_focus(this.h)
      .on_key_down((e, cx) => this.onKey(e, cx))
      // A click in the window gives it the keys; the press still drags it.
      .on_mouse_down("left", () => this.h.focus())
      .child(this.topBar(t, o))
      // Everything under the top bar scrolls, so a short window still reaches
      // the bottom.
      .child(v_flex().id(`vitals-body-${c ? "c" : this.view}`).when(!c, (el) => el.flex_1().min_h(0).overflow_y_scrollbar()).px(16).py(12).gap(8)
        .children(body))
      .when(!c, (el) => el.child(this.footer(o)));
  }
}
