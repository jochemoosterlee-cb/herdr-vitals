package main

import (
	"testing"
	"time"
)

type fakeDevSource struct {
	cmds  map[int]string
	paths map[int]string
	pebs  map[int]devPEB
}

func (f fakeDevSource) cmd(p *devProc) string  { return f.cmds[p.PID] }
func (f fakeDevSource) path(p *devProc) string { return f.paths[p.PID] }
func (f fakeDevSource) peb(p *devProc) devPEB  { return f.pebs[p.PID] }

// A FILETIME this many hours before now.
func ftAgo(now time.Time, h float64) int64 {
	return now.Add(-time.Duration(h*float64(time.Hour))).UnixNano()/100 + 116444736000000000
}

func TestDevGroups(t *testing.T) {
	now := time.Now()
	procs := []*devProc{
		{PID: 10, PPID: 1, Name: "herdr-app.exe", Created: ftAgo(now, 30)},
		{PID: 11, PPID: 10, Name: "herdr-core.exe", Created: ftAgo(now, 30)},
		{PID: 12, PPID: 11, Name: "pwsh.exe", Created: ftAgo(now, 20)},                    // a terminal you opened
		{PID: 13, PPID: 12, Name: "node.exe", Created: ftAgo(now, 8), Ports: []int{5173}}, // pnpm dev in it
		{PID: 20, PPID: 12, Name: "claude.exe", Created: ftAgo(now, 10)},
		{PID: 21, PPID: 20, Name: "node.exe", Created: ftAgo(now, 9)},                      // an MCP server
		{PID: 22, PPID: 20, Name: "bash.exe", Created: ftAgo(now, 0.1)},                    // a Claude shell
		{PID: 30, PPID: 999, Name: "node.exe", Created: ftAgo(now, 2), Ports: []int{4799}}, // orphaned
		{PID: 31, PPID: 30, Name: "conhost.exe", Created: ftAgo(now, 2)},
		{PID: 40, PPID: 50, Name: "node.exe", Created: ftAgo(now, 3)}, // its parent's pid reused since
		{PID: 50, PPID: 1, Name: "explorer.exe", Created: ftAgo(now, 1)},
		{PID: 60, PPID: 10, Name: "powershell.exe", Created: ftAgo(now, 0.01)}, // a mod's exec
		{PID: 70, PPID: 999, Name: "code.exe", Created: ftAgo(now, 5), Ports: []int{9000}},
		{PID: 71, PPID: 70, Name: "node.exe", Created: ftAgo(now, 5)},
	}
	src := fakeDevSource{
		cmds: map[int]string{
			13: `"C:\Program Files\nodejs\node.exe" C:\Users\me\Desktop\shop\node_modules\vite\bin\vite.js dev`,
			21: `node.exe npx-cli.js -y @upstash/context7-mcp@latest`,
			22: `bash -c "source x; eval 'npm test' < /dev/null"`,
			30: `node -e "require('http').createServer().listen(4799)"`,
			40: `node server.js`,
			71: `"C:\Users\me\AppData\Local\Programs\Microsoft VS Code\Code.exe" --type=extensionHost`,
		},
		paths: map[int]string{70: `C:\Users\me\AppData\Local\Programs\Microsoft VS Code\Code.exe`},
		pebs:  map[int]devPEB{30: {Cwd: `C:\Users\me\Desktop\demo`}},
	}
	s := newDevScan(procs, src, 4242, `C:\Users\me`)
	gs := s.groups(now, true)
	by := map[int]devGroup{}
	for _, g := range gs {
		by[g.PID] = g
	}
	if _, ok := by[12]; ok {
		t.Error("a terminal you opened yourself is listed")
	}
	if g := by[13]; g.Label != "Vite dev server" || g.Project != "shop" || g.Orphan || g.StartedBy != "a terminal (herdr)" || !g.Old {
		t.Errorf("vite: %+v", g)
	}
	if g := by[21]; g.Protection != "Claude Code tools (MCP)" {
		t.Errorf("MCP: %+v", g)
	}
	if g := by[22]; g.Label != "Shell command (Claude Code)" || g.Command != "npm test" || g.Protection != "" {
		t.Errorf("claude shell: %+v", g)
	}
	if g := by[30]; !g.Orphan || g.Project != "demo" || g.ProjectFrom != "working folder" || len(g.Ports) != 1 || g.Ports[0] != 4799 || g.Count != 2 {
		t.Errorf("orphan: %+v", g)
	}
	if g := by[40]; !g.Orphan {
		t.Errorf("a parent started after its child is another process: %+v", g)
	}
	if g := by[60]; g.Protection != "Herdr" {
		t.Errorf("a mod's exec: %+v", g)
	}
	if g := by[71]; g.Protection != "VS Code" {
		t.Errorf("VS Code: %+v", g)
	}
	if _, ok := by[70]; ok {
		t.Error("an everyday app with a port is listed")
	}
	// Unprotected orphans come first; protected last.
	if gs[0].Protection != "" || !gs[0].Orphan || gs[len(gs)-1].Protection == "" {
		t.Errorf("order: %v first, %v last", gs[0].Label, gs[len(gs)-1].Label)
	}
}

func TestDevHelpers(t *testing.T) {
	if got := shortCmd(`"C:\Program Files\nodejs\node.exe" C:\a\b\server.mjs --port 1`); got != "node.exe server.mjs --port 1" {
		t.Errorf("shortCmd: %q", got)
	}
	if vsCode(`C:\Users\me\.vscode\extensions\anthropic.claude-code-2.0\x.js`) {
		t.Error("Claude Code's extension counted as VS Code")
	}
	if !vsCode(`C:\Users\me\.vscode\extensions\ms-python\x.js`) {
		t.Error("an extension not counted as VS Code")
	}
	if got := projectOfDir(`/c/Users/me/Desktop/atlas/web`, `C:\Users\me`); got != "atlas" {
		t.Errorf("projectOfDir: %q", got)
	}
	if got := projectOfDir(`C:\Users\me\AppData\Local\x`, `C:\Users\me`); got != "" {
		t.Errorf("projectOfDir AppData: %q", got)
	}
	if got := projectOf([]string{`bash -c "eval 'cd /c/Users/me/Desktop/cortex && npm run dev'"`}); got != "cortex" {
		t.Errorf("projectOf: %q", got)
	}
}
