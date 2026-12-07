package main

// Dev processes: what's still running on this machine from development work
// (dev servers, test runners, background shells, a gcloud call that never
// returned), grouped a process tree each, with the project it works in, the
// ports it listens on, its age, memory and who started it; orphans (whoever
// started them is gone) first. The app's Vitals lists them and stops a group
// (`taskkill /T /F` on its top, named by pid and start time so a pid Windows
// reused is never hit) or a Docker container.
//
// The rules are those of the dev-processes page this came from, as they
// were: what counts as dev work, what's a terminal you opened yourself, and
// what is never stopped (Claude Code, the MCP servers of a running Claude
// session, VS Code), with Herdr and herdr-vitals added to the last.
//
// Windows only, for now: the reading is in devprocs_windows.go.

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"sort"
	"strings"
	"time"
)

// devOldHours: a group running this long is marked.
const devOldHours = 6

// devProc is a process as read: the rest (its command line, program, working
// folder) is asked of the devSource only when it's needed.
type devProc struct {
	PID     int
	PPID    int
	Name    string
	Created int64 // FILETIME: 100 ns since 1601
	Mem     uint64
	Ports   []int
}

// devPEB is what a process's own memory says: its working folder and a few
// npm variables.
type devPEB struct {
	Cwd, InitCwd, Pkg, Pwd string
}

// devSource reads what the process list doesn't have, one process at a time.
type devSource interface {
	cmd(p *devProc) string
	path(p *devProc) string
	peb(p *devProc) devPEB
}

type devMember struct {
	PID   int    `json:"pid,omitempty"`
	ID    string `json:"id,omitempty"` // a container's
	Name  string `json:"name"`
	Cmd   string `json:"cmd"`
	Ports []int  `json:"ports"`
}

// devGroup is a tree of dev processes (or a container), as the mod lists it.
type devGroup struct {
	PID         int         `json:"pid,omitempty"`
	Key         string      `json:"key"`
	Docker      string      `json:"docker,omitempty"`
	Label       string      `json:"label"`
	Command     string      `json:"command"`
	Project     string      `json:"project,omitempty"`
	ProjectFrom string      `json:"projectFrom,omitempty"`
	Ports       []int       `json:"ports"`
	AgeHours    float64     `json:"ageHours"`
	MemMB       *int64      `json:"memMb"`
	Count       int         `json:"count"`
	Parent      string      `json:"parent,omitempty"`
	Orphan      bool        `json:"orphan"`
	Old         bool        `json:"old"`
	StartedBy   string      `json:"startedBy"`
	Protection  string      `json:"protection,omitempty"`
	Members     []devMember `json:"members"`
}

type devAnswer struct {
	At       int64      `json:"at"` // unix ms
	OldHours int        `json:"oldHours"`
	Groups   []devGroup `json:"groups"`
	Orphans  int        `json:"orphans"` // orphaned groups that may be stopped
}

type devResult struct {
	Key     string `json:"key"`
	Label   string `json:"label,omitempty"`
	OK      bool   `json:"ok"`
	Message string `json:"message"`
}

// --- What counts ----------------------------------------------------------

func setOf(names ...string) map[string]bool {
	m := map[string]bool{}
	for _, n := range names {
		m[n] = true
	}
	return m
}

// Programs that development work starts and that tend to be left behind.
var devNames = setOf("node.exe", "cmd.exe", "bash.exe", "sh.exe", "powershell.exe", "pwsh.exe", "python.exe", "pythonw.exe",
	"esbuild.exe", "chrome.exe", "java.exe", "deno.exe", "bun.exe", "ruby.exe", "go.exe", "cargo.exe",
	"docker.exe", "dotnet.exe", "git.exe", "ssh.exe", "conhost.exe")

// Local servers and tunnels, by name.
var devServerNames = setOf("php.exe", "php-cgi.exe", "postgres.exe", "pg_ctl.exe", "mysqld.exe", "mariadbd.exe", "redis-server.exe",
	"memurai.exe", "mongod.exe", "nginx.exe", "httpd.exe", "caddy.exe", "hugo.exe", "ngrok.exe", "cloudflared.exe",
	"minio.exe", "mailpit.exe", "mailhog.exe", "uvicorn.exe", "gunicorn.exe", "flask.exe", "kubectl.exe",
	"terraform.exe", "wrangler.exe", "firebase.exe", "supabase.exe", "stripe.exe", "act.exe")

// Everyday apps that also keep a port open from the user folder; never dev work.
var devEverydayApps = regexp.MustCompile(`(?i)^(code|claude|slack|spotify|teams|ms-teams|discord|onedrive|dropbox|zoom|figma|figma_agent|notion|chrome|msedge|firefox|brave|steam|1password|googledrivefs|whatsapp|signal|telegram|obsidian|postman|cursor|windsurf)\.exe$`)

var devShells = setOf("powershell.exe", "pwsh.exe", "cmd.exe", "bash.exe", "sh.exe", "wsl.exe")
var devTerminalApps = setOf("code.exe", "cursor.exe", "windowsterminal.exe", "openconsole.exe", "explorer.exe", "herdr-core.exe")

// Herdr's own programs: never listed as work, never stopped.
var devHerdrNames = setOf("herdr-app.exe", "herdr-core.exe", "hc.exe", "herdr-vitals.exe")

// Programs whose working folder says nothing about a project: walking up the tree stops there.
var devTreeTops = regexp.MustCompile(`(?i)^(explorer|services|svchost|wininit|code|cursor|windowsterminal|openconsole|herdr-core)\.exe$`)

var (
	reServerMjs   = regexp.MustCompile(`(?i)\bserver\.mjs\b`)
	reDevProcDir  = regexp.MustCompile(`(?i)[\\/]dev-processes[\\/]`)
	reToolChrome  = regexp.MustCompile(`(?i)--remote-debugging-(port|pipe)|chrome-devtools-mcp|puppeteer|playwright|ms-playwright`)
	reVSCode      = regexp.MustCompile(`(?i)\\Microsoft VS Code\\`)
	reVSCodeExt   = regexp.MustCompile(`(?i)\\\.vscode\\extensions\\`)
	reMCP         = regexp.MustCompile(`(?i)\bmcp\b|-mcp(@|\b)|mcp-server|modelcontextprotocol`)
	reInner       = regexp.MustCompile(`\beval '((?:[^']|'\\'')*)'`)
	reQuotedPath  = regexp.MustCompile(`"([^"]*\\)([^"\\]+)"`)
	reBarePath    = regexp.MustCompile(`(?:[A-Za-z]:)?(?:\\[^\\\s"]+)+\\([^\\\s"]+)`)
	reSpaces      = regexp.MustCompile(`\s+`)
	reDeskWin     = regexp.MustCompile(`(?i)\\Desktop\\([^\\"/\s]+)`)
	reDeskUnix    = regexp.MustCompile(`(?i)/c/Users/[^/]+/Desktop/([^/"\s]+)`)
	reDeskScratch = regexp.MustCompile(`(?i)c--Users-[^-]+-Desktop-([^/\\"\s]+?)[/\\]`)
	reDeskDir     = regexp.MustCompile(`(?i)\\Desktop\\([^\\]+)`)
	reUnixDrive   = regexp.MustCompile(`(?i)^/([a-z])/`)
	reHomeSkip    = regexp.MustCompile(`(?i)^(AppData|\.[^\\]+)(\\|$)`)
	reBrowser     = regexp.MustCompile(`(?i)^(chrome|msedge|firefox|brave)\.exe$`)
	reComposeProj = regexp.MustCompile(`com\.docker\.compose\.project=([^,]+)`)
	reDockerPort  = regexp.MustCompile(`:(\d+)->`)
	reDockerZone  = regexp.MustCompile(` [A-Z]{2,5}$`)
)

// What a tree is doing, from the command lines in it.
var devLabels = []struct {
	re    *regexp.Regexp
	label string
}{
	{regexp.MustCompile(`(?i)astro(\.js|\.mjs)?["\s]+dev|dev-edit\.mjs`), "Astro dev server"},
	{regexp.MustCompile(`(?i)\bvite(\.js)?["\s]`), "Vite dev server"},
	{regexp.MustCompile(`(?i)vitest`), "Vitest"},
	{regexp.MustCompile(`(?i)playwright[^\n]*test`), "Playwright tests"},
	{regexp.MustCompile(`(?i)next[^\n]*\bdev\b`), "Next.js dev server"},
	{regexp.MustCompile(`(?i)website-editor[\\/]server|server[\\/]server\.mjs`), "Website editor wrapper"},
	{regexp.MustCompile(`(?i)gsutil`), "gsutil"},
	{regexp.MustCompile(`(?i)gcloud\.py|google-cloud-sdk`), "gcloud"},
	{regexp.MustCompile(`(?i)chrome-devtools-mcp`), "Chrome DevTools MCP"},
	{regexp.MustCompile(`(?i)--remote-debugging|puppeteer|ms-playwright`), "Browser started by a tool"},
	{regexp.MustCompile(`(?i)shadcn[^\n]*mcp`), "shadcn MCP"},
	{regexp.MustCompile(`(?i)context7`), "Context7 MCP"},
	{regexp.MustCompile(`(?i)postgres|pg_ctl`), "PostgreSQL"},
	{regexp.MustCompile(`(?i)mysqld|mariadbd`), "MySQL / MariaDB"},
	{regexp.MustCompile(`(?i)redis-server|memurai`), "Redis"},
	{regexp.MustCompile(`(?i)mongod`), "MongoDB"},
	{regexp.MustCompile(`(?i)ngrok`), "ngrok tunnel"},
	{regexp.MustCompile(`(?i)cloudflared`), "Cloudflare tunnel"},
	{regexp.MustCompile(`(?i)firebase[^\n]*emulators`), "Firebase emulators"},
	{regexp.MustCompile(`(?i)wrangler`), "Wrangler (Cloudflare)"},
	{regexp.MustCompile(`(?i)http\.server|http-server|serve\b`), "Static file server"},
	{regexp.MustCompile(`(?i)tsc[^\n]*--watch|--watch`), "Watcher"},
	{regexp.MustCompile(`(?i)pnpm|npm-cli|npx-cli|yarn`), "npm / pnpm script"},
}

func lowerName(p *devProc) string { return strings.ToLower(p.Name) }

// devScan is one reading of the process list, with what's been asked of it.
type devScan struct {
	src      devSource
	procs    []*devProc
	byPID    map[int]*devProc
	children map[int][]*devProc
	self     int
	home     string
	cmds     map[int]string
	paths    map[int]string
	interest map[int]bool
}

func newDevScan(procs []*devProc, src devSource, self int, home string) *devScan {
	s := &devScan{src: src, procs: procs, byPID: map[int]*devProc{}, children: map[int][]*devProc{}, self: self, home: home,
		cmds: map[int]string{}, paths: map[int]string{}, interest: map[int]bool{}}
	for _, p := range procs {
		s.byPID[p.PID] = p
	}
	for _, p := range procs {
		if par := s.parent(p); par != nil {
			s.children[par.PID] = append(s.children[par.PID], p)
		}
	}
	return s
}

// parent is the process that started p, if it's still running: a process
// with p's parent's pid that started after p is another one that got its pid.
func (s *devScan) parent(p *devProc) *devProc {
	par := s.byPID[p.PPID]
	if par == nil || par == p || (par.Created > p.Created && p.Created > 0) {
		return nil
	}
	return par
}

func (s *devScan) cmd(p *devProc) string {
	if c, ok := s.cmds[p.PID]; ok {
		return c
	}
	c := s.src.cmd(p)
	s.cmds[p.PID] = c
	return c
}

func (s *devScan) path(p *devProc) string {
	if c, ok := s.paths[p.PID]; ok {
		return c
	}
	c := s.src.path(p)
	s.paths[p.PID] = c
	return c
}

// isUserShell: a shell you opened yourself (a VS Code, Windows Terminal or
// Herdr tab) isn't a leftover, but what runs in it is.
func (s *devScan) isUserShell(p *devProc) bool {
	par := s.parent(p)
	return devShells[lowerName(p)] && par != nil && devTerminalApps[lowerName(par)]
}

// isToolChrome: a Chrome only counts when a tool started it.
func (s *devScan) isToolChrome(p *devProc) bool { return reToolChrome.MatchString(s.cmd(p)) }

func (s *devScan) isDev(p *devProc) bool {
	name := lowerName(p)
	if name == "chrome.exe" {
		return s.isToolChrome(p)
	}
	if devNames[name] || devServerNames[name] {
		return true
	}
	if len(p.Ports) == 0 || devEverydayApps.MatchString(p.Name) {
		return false
	}
	path := s.path(p)
	return len(path) > 9 && strings.EqualFold(path[1:9], `:\Users\`)
}

func (s *devScan) interesting(p *devProc) bool {
	if v, ok := s.interest[p.PID]; ok {
		return v
	}
	v := s.isDev(p) && !s.isUserShell(p)
	s.interest[p.PID] = v
	return v
}

// vsCode: a VS Code process or one of its extensions' (not Claude Code's).
func vsCode(cmd string) bool {
	if reVSCode.MatchString(cmd) {
		return true
	}
	for _, m := range reVSCodeExt.FindAllStringIndex(cmd, -1) {
		if !strings.HasPrefix(strings.ToLower(cmd[m[1]:]), "anthropic.claude-code") {
			return true
		}
	}
	return false
}

// protectionOf: what a process belongs to that's never stopped, or "".
func (s *devScan) protectionOf(p *devProc) string {
	name := lowerName(p)
	if p.PID == s.self {
		return "this app"
	}
	if devHerdrNames[name] {
		return "Herdr"
	}
	// What a Herdr mod runs (its exec), Herdr's own doing.
	if par := s.parent(p); par != nil && lowerName(par) == "herdr-app.exe" {
		return "Herdr"
	}
	cmd := s.cmd(p)
	// The dev-processes page this came from (node server.mjs in its folder):
	// the same app, in a page.
	if name == "node.exe" && reServerMjs.MatchString(cmd) &&
		(reDevProcDir.MatchString(cmd) || reDevProcDir.MatchString(s.src.peb(p).Cwd+`\`)) {
		return "Dev processes page"
	}
	if vsCode(cmd) && name != "claude.exe" {
		return "VS Code"
	}
	if name == "claude.exe" {
		return "Claude Code"
	}
	if reMCP.MatchString(cmd) {
		// An MCP server belongs to a running Claude session, until that session is gone.
		seen := map[int]bool{}
		for up := s.parent(p); up != nil && !seen[up.PID]; up = s.parent(up) {
			seen[up.PID] = true
			if lowerName(up) == "claude.exe" {
				return "Claude Code tools (MCP)"
			}
		}
	}
	return ""
}

func describeDev(cmds []string) string {
	all := strings.Join(cmds, "\n")
	for _, r := range devLabels {
		if r.re.MatchString(all) {
			return r.label
		}
	}
	for _, c := range cmds {
		if _, ok := innerCommand(c); ok {
			return "Shell command (Claude Code)"
		}
	}
	return ""
}

// innerCommand is what a Claude Code shell runs: its wrapper ends in `eval '<command>'`.
func innerCommand(cmd string) (string, bool) {
	m := reInner.FindStringSubmatch(cmd)
	if m == nil {
		return "", false
	}
	return strings.ReplaceAll(strings.ReplaceAll(m[1], `'\''`, "'"), `\"`, `"`), true
}

// shortCmd is a command line, shorter: program paths down to their file
// name, a Claude shell to what it runs.
func shortCmd(cmd string) string {
	if in, ok := innerCommand(cmd); ok {
		cmd = in
	}
	cmd = reQuotedPath.ReplaceAllString(cmd, "${2}")
	cmd = reBarePath.ReplaceAllString(cmd, "${1}")
	cmd = strings.TrimSpace(reSpaces.ReplaceAllString(cmd, " "))
	if r := []rune(cmd); len(r) > 220 {
		cmd = string(r[:220])
	}
	return cmd
}

// projectOf: a folder on the Desktop, from a tree's command lines.
func projectOf(cmds []string) string {
	for _, cmd := range cmds {
		in, ok := innerCommand(cmd)
		if !ok {
			in = cmd
		}
		for _, re := range []*regexp.Regexp{reDeskWin, reDeskUnix, reDeskScratch} {
			if m := re.FindStringSubmatch(in); m != nil {
				return m[1]
			}
		}
	}
	return ""
}

// projectOfDir: a folder on the Desktop, or else the folder itself when it
// lies in the user folder.
func projectOfDir(dir, home string) string {
	if dir == "" {
		return ""
	}
	d := reUnixDrive.ReplaceAllString(dir, "${1}:/")
	d = strings.TrimRight(strings.ReplaceAll(d, "/", `\`), `\`)
	if m := reDeskDir.FindStringSubmatch(d); m != nil {
		return m[1]
	}
	home = strings.TrimRight(home, `\`)
	if home == "" || !strings.HasPrefix(strings.ToLower(d), strings.ToLower(home)+`\`) {
		return ""
	}
	rest := d[len(home)+1:]
	if reHomeSkip.MatchString(rest) {
		return ""
	}
	parts := strings.Split(rest, `\`)
	return parts[len(parts)-1]
}

func filetimeToTime(ft int64) time.Time {
	return time.Unix(0, (ft-116444736000000000)*100)
}

// groups is every dev tree, protected ones too, orphans first. With peb,
// a tree whose command lines name no project is asked its working folder.
func (s *devScan) groups(now time.Time, peb bool) []devGroup {
	var out []devGroup
	for _, root := range s.procs {
		if !s.interesting(root) {
			continue
		}
		if par := s.parent(root); par != nil && s.interesting(par) {
			continue
		}
		var members []*devProc
		seen := map[int]bool{}
		var walk func(p *devProc)
		walk = func(p *devProc) {
			if seen[p.PID] || !s.interesting(p) {
				return
			}
			seen[p.PID] = true
			members = append(members, p)
			for _, c := range s.children[p.PID] {
				walk(c)
			}
		}
		walk(root)
		// conhost alone is noise.
		allConhost := true
		for _, m := range members {
			if lowerName(m) != "conhost.exe" {
				allConhost = false
			}
		}
		if allConhost {
			continue
		}
		parent := s.parent(root)
		// What your own browser starts (a password manager's native host) is not development work.
		if parent != nil && reBrowser.MatchString(parent.Name) && !s.isToolChrome(parent) {
			continue
		}
		g := devGroup{PID: root.PID, Key: fmt.Sprintf("%d:%d", root.PID, root.Created), Count: len(members), Ports: []int{}, Members: []devMember{}}
		var cmds []string
		var mem uint64
		ports := map[int]bool{}
		for _, m := range members {
			if g.Protection == "" {
				g.Protection = s.protectionOf(m)
			}
			cmds = append(cmds, s.cmd(m))
			mem += m.Mem
			for _, pt := range m.Ports {
				ports[pt] = true
			}
			mp := append([]int{}, m.Ports...)
			g.Members = append(g.Members, devMember{PID: m.PID, Name: m.Name, Cmd: shortCmd(s.cmd(m)), Ports: mp})
		}
		for pt := range ports {
			g.Ports = append(g.Ports, pt)
		}
		sort.Ints(g.Ports)
		g.Label = describeDev(cmds)
		if g.Label == "" {
			g.Label = strings.Split(shortCmd(s.cmd(root)), " ")[0]
		}
		if g.Label == "" {
			g.Label = root.Name
		}
		shown := root
		if _, ok := innerCommand(s.cmd(root)); !ok {
			for _, m := range members {
				if lowerName(m) == "node.exe" {
					shown = m
					break
				}
			}
		}
		g.Command = shortCmd(s.cmd(shown))
		if g.Project = projectOf(cmds); g.Project != "" {
			g.ProjectFrom = "command line"
		}
		if root.Created > 0 {
			g.AgeHours = max(0, now.Sub(filetimeToTime(root.Created)).Hours())
		}
		mb := int64((mem + 524288) / 1048576)
		g.MemMB = &mb
		g.Orphan = parent == nil
		g.Old = g.AgeHours >= devOldHours
		switch {
		case parent == nil:
			g.StartedBy = "gone"
		case lowerName(parent) == "claude.exe":
			g.StartedBy = "Claude Code"
		case s.isUserShell(parent):
			what := "Windows"
			if gp := s.parent(parent); gp != nil {
				switch lowerName(gp) {
				case "code.exe":
					what = "VS Code"
				case "herdr-core.exe":
					what = "herdr"
				}
			}
			g.StartedBy = "a terminal (" + what + ")"
		case strings.EqualFold(parent.Name, "code.exe"):
			g.StartedBy = "VS Code"
		default:
			g.StartedBy = parent.Name
		}
		if parent != nil {
			g.Parent = parent.Name
		}
		// This app's own tree is never listed.
		if seen[s.self] {
			continue
		}
		if peb && g.Project == "" {
			s.fillProject(&g, members, root)
		}
		out = append(out, g)
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if (a.Protection != "") != (b.Protection != "") {
			return a.Protection == ""
		}
		if a.Orphan != b.Orphan {
			return a.Orphan
		}
		return a.AgeHours > b.AgeHours
	})
	return out
}

// fillProject: for a tree whose command lines name no project, the working
// folder and npm variables of its processes, and then of the programs above
// it (the Claude session or terminal that started it).
func (s *devScan) fillProject(g *devGroup, members []*devProc, root *devProc) {
	chain := append([]*devProc{}, members...)
	n := 0
	for up := s.parent(root); up != nil && n < 6 && !devTreeTops.MatchString(up.Name); up = s.parent(up) {
		chain = append(chain, up)
		n++
	}
	var infos []devPEB
	for _, p := range chain {
		infos = append(infos, s.src.peb(p))
	}
	for _, i := range infos {
		for _, d := range []string{i.InitCwd, i.Pwd, i.Cwd} {
			if pr := projectOfDir(d, s.home); pr != "" {
				g.Project, g.ProjectFrom = pr, "working folder"
				return
			}
		}
	}
	for _, i := range infos {
		if i.Pkg != "" {
			g.Project, g.ProjectFrom = i.Pkg, "npm package name"
			return
		}
	}
}

// --- Docker ------------------------------------------------------------------

// dockerGroups: the running containers, when Docker is installed and its
// engine answers; otherwise none.
func dockerGroups(ctx context.Context, now time.Time) []devGroup {
	docker, err := exec.LookPath("docker")
	if err != nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, docker, "ps", "--format", "{{json .}}")
	hideConsole(cmd)
	out, err := cmd.Output()
	if err != nil {
		return nil
	}
	var gs []devGroup
	for _, line := range strings.Split(string(out), "\n") {
		var c struct{ ID, Image, Names, Status, Ports, Labels, Command, CreatedAt string }
		if strings.TrimSpace(line) == "" || json.Unmarshal([]byte(line), &c) != nil {
			continue
		}
		g := devGroup{Key: "docker:" + c.ID, Docker: c.ID, Label: "Docker: " + c.Image, Command: c.Names + " · " + c.Status,
			Ports: []int{}, Count: 1, StartedBy: "Docker"}
		if m := reComposeProj.FindStringSubmatch(c.Labels); m != nil {
			g.Project = m[1]
		}
		ports := map[int]bool{}
		for _, m := range reDockerPort.FindAllStringSubmatch(c.Ports, -1) {
			var p int
			fmt.Sscan(m[1], &p)
			ports[p] = true
		}
		for p := range ports {
			g.Ports = append(g.Ports, p)
		}
		sort.Ints(g.Ports)
		if t, err := time.Parse("2006-01-02 15:04:05 -0700", reDockerZone.ReplaceAllString(c.CreatedAt, "")); err == nil {
			g.AgeHours = max(0, now.Sub(t).Hours())
		}
		g.Members = []devMember{{ID: c.ID, Name: c.Image, Cmd: c.Command, Ports: g.Ports}}
		gs = append(gs, g)
	}
	return gs
}

func dockerStop(ctx context.Context, id string) (bool, string) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "docker", "stop", id)
	hideConsole(cmd)
	out, err := cmd.CombinedOutput()
	return err == nil, strings.TrimSpace(string(out))
}

// --- The app's ops -------------------------------------------------------------

// devNow is the dev processes now. Lite (the status bar's count): no working
// folders read and no containers asked.
func devNow(ctx context.Context, lite bool) (*devAnswer, error) {
	now := time.Now()
	procs, src, err := devRead()
	if err != nil {
		return nil, err
	}
	s := newDevScan(procs, src, os.Getpid(), os.Getenv("USERPROFILE"))
	gs := s.groups(now, !lite)
	if !lite {
		gs = append(gs, dockerGroups(ctx, now)...)
	}
	a := &devAnswer{At: now.UnixMilli(), OldHours: devOldHours, Groups: gs}
	if a.Groups == nil {
		a.Groups = []devGroup{}
	}
	for _, g := range gs {
		if g.Orphan && g.Protection == "" {
			a.Orphans++
		}
	}
	return a, nil
}

// devStop stops the groups named by keys (pid:start, so a reused pid is
// never hit), read again first. Never a protected one.
func devStop(ctx context.Context, keys []string) ([]devResult, error) {
	docker := false
	for _, k := range keys {
		docker = docker || strings.HasPrefix(k, "docker:")
	}
	now := time.Now()
	procs, src, err := devRead()
	if err != nil {
		return nil, err
	}
	s := newDevScan(procs, src, os.Getpid(), os.Getenv("USERPROFILE"))
	gs := s.groups(now, false)
	if docker {
		gs = append(gs, dockerGroups(ctx, now)...)
	}
	results := []devResult{}
	for _, k := range keys {
		var g *devGroup
		for i := range gs {
			if gs[i].Key == k {
				g = &gs[i]
				break
			}
		}
		r := devResult{Key: k}
		switch {
		case g == nil:
			r.Message = "Not running any more."
		case g.Protection != "":
			r.Label, r.Message = g.Label, "Protected: "+g.Protection+"."
		case g.Docker != "":
			r.Label = g.Label
			r.OK, r.Message = dockerStop(ctx, g.Docker)
		default:
			r.Label = g.Label
			r.OK, r.Message = devKill(g.PID)
		}
		results = append(results, r)
	}
	return results, nil
}
