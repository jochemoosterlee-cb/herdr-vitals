# Changelog

## Unreleased

- **Windows**, for the app's Vitals: herdr-vitals reads Windows with its own
  calls (each core, memory, the page files as swap, network, fixed drives),
  and the mod fetches the release's zip with PowerShell. Windows has no load
  average: no Load meter there.
- **The popup's details in the app's Vitals** (More): the CPU over the last
  minutes with each core, load and memory beside network, disk traffic and
  GPUs, every filesystem with what's free and when it will be full, and the
  busiest processes, laid out as the popup has them. `z` the last day, `t`
  every process, `a` the agents' AI usage and limits, `←` `→` the next
  machine, `r` reconnect, `esc` back. Compact stays as it was.
- **A status bar line:** the Vitals mod as a layout block with
  `{ "bar": true }`: this machine's CPU, memory, network and disks in one
  line; a click opens the window.
- **Temperatures:** the status bar line says "CPU 66° · GPU 53°" (orange
  from 95 °C, red from 100, the warning level too: a laptop's CPU peaks at
  90–100 °C on a single core's turbo, harmlessly; each only where there's
  one to read), and the details have the CPU's and GPU's temperatures over
  the last minutes beside memory, and over the last day with `z`: the
  sampler keeps them with the rest (`tc`, `tcx`, `tg` in its points; files
  without them still load). The GPU's is kept only while the app reads it
  anyway (nvidia-smi's 10-second cache): no more nvidia-smi, and a laptop's
  GPU isn't kept awake for it; gaps where no one looked. On Windows the CPU's is the hottest ACPI thermal
  zone (`\Thermal Zone Information(*)\Temperature`, no admin needed): near
  the CPU, not a core's own. The sampler opens that query when the app first
  reads and then reads it every 5 seconds while it runs; the bar asks nvidia-smi through
  herdr-vitals' 10-second cache. What doesn't fit the bar whole is left out,
  network and disks first.
- **`herdr-vitals app` answers more:** `top` (the busiest processes, read only
  when asked: natively on Linux and Windows), `day`, `gpu`, and `op: "ai"`;
  disks say when they'll be full.

## 0.3.1 - 2026-11-04

- The volumes cryptexd mounts on macOS (Metal's toolchain, among others)
  aren't listed as disks: they're always nearly full, and not where your
  files are. Thanks, @LeandroMAcosta!

## 0.3.0 - 2026-11-01

- **In the Herdr app.** A Vitals mod (in `app/`): ⌘⌥V opens a window that
  stays beside your work, on the machine of the agent you're in, any other
  a dropdown away. Its CPU as a graphic equalizer, a band a core (on a Mac,
  the last 40 seconds), with peaks that hold and fall; memory, swap, load
  and network as meters; its disks; a word on how it's doing. Compact for
  the CPU, memory and disk at a glance. A reading every 2 seconds while
  it's open. It fetches the herdr-vitals it needs onto each machine by
  itself. `sh install.sh --app` installs it (`--tui` the plugin; no flag,
  both).
- **`herdr-vitals app JSON`**: what the mod runs, a reading of this machine
  against the last one asked for, from the plugin's own code.
- The sampler starts as a systemd user unit of its own on Linux, so it
  outlives herdr-core's commands; and keeps going while the app's Vitals
  reads a machine with no herdr TUI.
- macOS's recovery volume and Xcode's simulator runtimes aren't listed as
  disks: they're always nearly full, and not where your files are.

## 0.2.0 - 2026-10-20

- **Your agents' AI usage and limits** (`a`): every account your Claude and
  Codex agents run on, as graphs on one clock: its session, week and
  per-model (Fable) limits and when they reset, its agents' tokens a
  minute, and how full each limit has been; then every agent's session on
  the same clock. The last three hours, or with `z` the day. `enter` goes
  to an agent. No clauth needed; with it, its names and its idle accounts.
- **On the machines' screen:** an AI card among the machines, or with one
  machine, the accounts in its details (every limit, or each week, as room
  allows). The header names the account nearest a limit.
- **A toast at 80% of an account's limit**, and at 95%, until it resets.
- **Screens scroll** when they don't fit: the details and the Agents screen
  (↑↓, PgUp/PgDn, Home/End, the wheel), saying what's above and below.
- **Easier to read in a pane:** small graphs, the name on its own line,
  gauges whose fill reads by shape as well as colour.
- **The pane's key closes it** again however it was opened.
- Usage graphs are smoothed over five minutes, and a rare burst (a session
  resumed, its context cached at once) runs off the top rather than
  flattening the rest.
- An account Anthropic turns away is asked again when it says, not later.

## 0.1.0 - 2026-10-20

First release.

- **A card for every machine:** this one, herdr's saved machines and any in
  `config.json`, with CPU, load a core, memory, swap, GPUs, disks, disk and
  network traffic and the busiest process. Details on Enter: graphs framed
  by what reaches their top, each core, every filesystem.
- **Disks before they're full:** when each filesystem will be, at the rate
  it's been filling.
- **Toasts when a machine runs low:** CPU above 90% for two minutes, memory
  above 90%, a disk 90% full or full within a day. Each once, until it eases
  off.
- **A sampler in the background**, started with herdr, one at a time, gone
  when herdr goes, so the monitor opens on full graphs; about 0.1% of a
  core for this machine, read straight from `/proc`.
- **The last day:** `z` in the details, a point a minute.
- **Every process, the whole screen:** `t`, by CPU or memory.
- **A popup or a pane** beside yours (`herdr-vitals.pane`, again to close);
  a pane a line high is one line of every machine's load.
- **With herdr-recap:** its header shows this machine's CPU and memory
  (`herdr-vitals stream`), and a click opens this popup and comes back.
- Linux and macOS, here and over ssh, with nothing to install on servers.
