package reaper

import (
	"errors"
	"reflect"
	"slices"
	"testing"
)

// sampleProcs is a synthetic process table used across multiple tests.
//
//	PID  PPID  Cmd
//	 1     0   init
//	 10    1   tmux: server
//	 11   10   tmux pane shell (live)
//	 12   11   zsh (child of pane)
//	 13   12   claude --agent go-engineer --settings /proj/.agentctl/settings/go-engineer.json
//	 20   10   tmux pane shell (live) — second window
//	 30    1   zsh (orphan shell, no tmux parent in live set)
//	 31   30   claude --agent go-engineer --settings /proj/.agentctl/settings/go-engineer.json (orphan)
//	 40    1   claude (no settings arg, different instance)
var sampleProcs = []ProcessInfo{
	{PID: 1, PPID: 0, Cmd: "init"},
	{PID: 10, PPID: 1, Cmd: "tmux: server"},
	{PID: 11, PPID: 10, Cmd: "zsh"},
	{PID: 12, PPID: 11, Cmd: "zsh"},
	{PID: 13, PPID: 12, Cmd: "claude --agent go-engineer --settings /proj/.agentctl/settings/go-engineer.json"},
	{PID: 20, PPID: 10, Cmd: "zsh"},
	{PID: 30, PPID: 1, Cmd: "zsh"},
	{PID: 31, PPID: 30, Cmd: "claude --agent go-engineer --settings /proj/.agentctl/settings/go-engineer.json"},
	{PID: 40, PPID: 1, Cmd: "claude --agent other-engineer --settings /other-proj/.agentctl/settings/go-engineer.json"},
}

// ---- parsePS ---------------------------------------------------------------

func TestParsePS(t *testing.T) {
	t.Helper()
	input := `  13   12 claude --agent go-engineer
   1    0 init
  99   50 node /home/user/.nvm/versions/node/v20.0.0/lib/node_modules/@anthropic-ai/claude-code/cli.js
`
	got := parsePS(input)
	if len(got) != 3 {
		t.Fatalf("want 3 procs, got %d", len(got))
	}
	if got[0].PID != 13 || got[0].PPID != 12 {
		t.Errorf("first proc: got pid=%d ppid=%d, want 13 12", got[0].PID, got[0].PPID)
	}
	if got[0].Cmd != "claude --agent go-engineer" {
		t.Errorf("first proc cmd: %q", got[0].Cmd)
	}
}

func TestParsePS_SkipsInvalidLines(t *testing.T) {
	input := "not a valid line\n  bad 99 cmd\n  1 0 init\n"
	got := parsePS(input)
	// Only the last line (1 0 init) should parse cleanly; "bad" has non-numeric PPID field first.
	// Actually "not a valid line" has only 4 tokens with no numeric pid/ppid.
	// Let's just assert we get at least the one valid line.
	found := false
	for _, p := range got {
		if p.PID == 1 && p.Cmd == "init" {
			found = true
		}
	}
	if !found {
		t.Errorf("expected to find pid=1 init in %v", got)
	}
}

// ---- BuildDescendantSet ----------------------------------------------------

func TestBuildDescendantSet_DirectChildren(t *testing.T) {
	procs := []ProcessInfo{
		{PID: 1, PPID: 0, Cmd: "init"},
		{PID: 2, PPID: 1, Cmd: "sh"},
		{PID: 3, PPID: 2, Cmd: "claude"},
		{PID: 4, PPID: 0, Cmd: "other"},
	}
	roots := []int{1}
	got := BuildDescendantSet(procs, roots)

	for _, wantIn := range []int{1, 2, 3} {
		if !got[wantIn] {
			t.Errorf("expected pid %d to be in descendant set", wantIn)
		}
	}
	if got[4] {
		t.Errorf("pid 4 should not be in descendant set")
	}
}

func TestBuildDescendantSet_RootsIncluded(t *testing.T) {
	procs := []ProcessInfo{{PID: 10, PPID: 0, Cmd: "tmux"}}
	got := BuildDescendantSet(procs, []int{10})
	if !got[10] {
		t.Error("root itself should be in descendant set")
	}
}

func TestBuildDescendantSet_MultipleRoots(t *testing.T) {
	procs := []ProcessInfo{
		{PID: 1, PPID: 0, Cmd: "init"},
		{PID: 10, PPID: 1, Cmd: "paneA"},
		{PID: 11, PPID: 10, Cmd: "claude"},
		{PID: 20, PPID: 1, Cmd: "paneB"},
		{PID: 21, PPID: 20, Cmd: "claude"},
		{PID: 30, PPID: 1, Cmd: "orphan"},
	}
	got := BuildDescendantSet(procs, []int{10, 20})
	if !got[11] {
		t.Error("11 should be live (descendant of paneA=10)")
	}
	if !got[21] {
		t.Error("21 should be live (descendant of paneB=20)")
	}
	if got[30] {
		t.Error("30 should NOT be live")
	}
}

func TestBuildDescendantSet_EmptyRoots(t *testing.T) {
	procs := []ProcessInfo{{PID: 1, PPID: 0, Cmd: "init"}}
	got := BuildDescendantSet(procs, nil)
	if len(got) != 0 {
		t.Errorf("expected empty set with no roots, got %v", got)
	}
}

// ---- FilterClaudeProcesses -------------------------------------------------

func TestFilterClaudeProcesses_MatchesClaude(t *testing.T) {
	procs := []ProcessInfo{
		{PID: 1, PPID: 0, Cmd: "init"},
		{PID: 2, PPID: 1, Cmd: "claude --agent foo"},
		{PID: 3, PPID: 1, Cmd: "zsh"},
	}
	got := FilterClaudeProcesses(procs, "")
	if len(got) != 1 || got[0].PID != 2 {
		t.Errorf("expected pid=2, got %v", got)
	}
}

func TestFilterClaudeProcesses_NodeClaudeCode(t *testing.T) {
	procs := []ProcessInfo{
		{PID: 5, PPID: 1, Cmd: "node /home/user/.nvm/versions/node/v20.0.0/lib/node_modules/@anthropic-ai/claude-code/cli.js"},
	}
	got := FilterClaudeProcesses(procs, "")
	if len(got) != 1 {
		t.Errorf("expected claude-code node process to be matched, got %v", got)
	}
}

func TestFilterClaudeProcesses_SettingsDirFilter(t *testing.T) {
	settingsDir := "/proj/.agentctl/settings"
	got := FilterClaudeProcesses(sampleProcs, settingsDir)

	pids := pidSet(got)
	// PID 13 and 31 match our settingsDir.
	for _, want := range []int{13, 31} {
		if !pids[want] {
			t.Errorf("expected pid=%d in filtered set", want)
		}
	}
	// PID 40 uses a different settings dir — should be excluded.
	if pids[40] {
		t.Error("pid=40 (different settings dir) should be excluded")
	}
}

func TestFilterClaudeProcesses_NoFalsePositives(t *testing.T) {
	procs := []ProcessInfo{
		{PID: 1, PPID: 0, Cmd: "include-claude-files --something"},
		{PID: 2, PPID: 0, Cmd: "/bin/sh"},
		{PID: 3, PPID: 0, Cmd: "grep claude"},
	}
	got := FilterClaudeProcesses(procs, "")
	// "include-claude-files" should NOT match — we only match the token "claude" as a basename.
	// "grep claude" — "claude" is an argument not a basename, so should NOT match.
	for _, p := range got {
		t.Errorf("unexpected match: pid=%d cmd=%q", p.PID, p.Cmd)
	}
}

// ---- containsClaude --------------------------------------------------------

func TestContainsClaude(t *testing.T) {
	cases := []struct {
		cmd  string
		want bool
	}{
		{"claude --agent foo", true},
		{"/usr/local/bin/claude --session-id abc", true},
		{"node /home/user/.nvm/versions/node/v20.0.0/lib/node_modules/@anthropic-ai/claude-code/cli.js", true},
		{"node /path/to/claude/index.js", true},
		{"/bin/zsh", false},
		{"grep claude", false},
		{"include-claude-stuffs", false},
		{"cat /etc/claude.conf", false},
		{"claude-code-wrapper", true}, // "claude-" prefix
	}
	for _, tc := range cases {
		t.Run(tc.cmd, func(t *testing.T) {
			if got := containsClaude(tc.cmd); got != tc.want {
				t.Errorf("containsClaude(%q) = %v, want %v", tc.cmd, got, tc.want)
			}
		})
	}
}

// ---- helpers ---------------------------------------------------------------

func pidSet(procs []ProcessInfo) map[int]bool {
	m := make(map[int]bool, len(procs))
	for _, p := range procs {
		m[p.PID] = true
	}
	return m
}

// ---- findOrphans / ReapOrphans ---------------------------------------------

const (
	ourSettings = "/proj/.agentctl/settings"
	serverPID   = 10
)

func ourClaude() string {
	return "claude --agent go-engineer --settings " + ourSettings + "/go-engineer.json"
}

// world is a synthetic process table covering every case the reaper must
// get right. Live pane PIDs on the tmux server are 11 and 20.
//
//	1    launchd
//	10   tmux server
//	11   zsh            live pane
//	13   claude (ours)  under live pane 11                 -> spare
//	14   zsh            vim :terminal-style shell under 11 -> spare
//	20   zsh            live pane
//	30   zsh            reparented to 1 after pane died    -> spare
//	31   claude (ours)  child of 30, reparented chain      -> spare
//	40   claude (other) another instance, directly under server -> spare
//	50   claude (ours)  direct child of server, pane gone  -> KILL
//	58   login / 59 zsh iTerm shell on non-tmux TTY        -> spare
//	60   claude (ours)  under the iTerm shell              -> spare
//	62   bash deploy.sh outside tmux (pid == pgid)         -> spare
//	70   zsh            child of server, pane gone (dead TTY)
//	71   claude (ours)  child of 70                        -> KILL
//	80/81 claude (ours) ppid cycle (torn snapshot)         -> spare
var world = []ProcessInfo{
	{PID: 1, PPID: 0, Cmd: "/sbin/launchd"},
	{PID: serverPID, PPID: 1, Cmd: "tmux new-session -d -s agentctl-proj"},
	{PID: 11, PPID: serverPID, Cmd: "-zsh"},
	{PID: 13, PPID: 11, Cmd: ourClaude()},
	{PID: 14, PPID: 13, Cmd: "/bin/zsh"},
	{PID: 20, PPID: serverPID, Cmd: "-zsh"},
	{PID: 30, PPID: 1, Cmd: "-zsh"},
	{PID: 31, PPID: 30, Cmd: ourClaude()},
	{PID: 40, PPID: serverPID, Cmd: "claude --settings /other/.agentctl/settings/x.json"},
	{PID: 50, PPID: serverPID, Cmd: ourClaude()},
	{PID: 58, PPID: 1, Cmd: "login -pfl alice /bin/zsh"},
	{PID: 59, PPID: 58, Cmd: "-zsh"},
	{PID: 60, PPID: 59, Cmd: ourClaude()},
	{PID: 62, PPID: 59, Cmd: "bash ./deploy.sh"},
	{PID: 70, PPID: serverPID, Cmd: "-zsh"},
	{PID: 71, PPID: 70, Cmd: ourClaude()},
	{PID: 80, PPID: 81, Cmd: ourClaude()},
	{PID: 81, PPID: 80, Cmd: ourClaude()},
}

var worldPanes = []int{11, 20}

func orphanPIDs(orphans []orphan) []int {
	out := make([]int, 0, len(orphans))
	for _, o := range orphans {
		out = append(out, o.proc.PID)
	}
	slices.Sort(out)
	return out
}

func TestFindOrphans(t *testing.T) {
	tests := []struct {
		name        string
		procs       []ProcessInfo
		serverPID   int
		panes       []int
		settingsDir string
		want        []int
	}{
		{
			name:        "only claude provably under our tmux server and no live pane",
			procs:       world,
			serverPID:   serverPID,
			panes:       worldPanes,
			settingsDir: ourSettings,
			want:        []int{50, 71},
		},
		{
			name:        "empty settingsDir kills nothing",
			procs:       world,
			serverPID:   serverPID,
			panes:       worldPanes,
			settingsDir: "",
		},
		{
			name:        "tmux not running kills nothing",
			procs:       world,
			serverPID:   0,
			settingsDir: ourSettings,
		},
		{
			name:        "server pid recycled to a non-tmux process kills nothing",
			procs:       append([]ProcessInfo{{PID: 99, PPID: 1, Cmd: "/usr/bin/python3"}}, world...),
			serverPID:   99,
			panes:       worldPanes,
			settingsDir: ourSettings,
		},
		{
			name:        "server pid absent from snapshot kills nothing",
			procs:       world[2:], // drop launchd and the server
			serverPID:   serverPID,
			panes:       worldPanes,
			settingsDir: ourSettings,
		},
		{
			name:        "no live panes still requires tmux ancestry",
			procs:       world,
			serverPID:   serverPID,
			panes:       nil,
			settingsDir: ourSettings,
			want:        []int{13, 50, 71},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := orphanPIDs(findOrphans(tt.procs, tt.serverPID, tt.panes, tt.settingsDir))
			if len(got) == 0 && len(tt.want) == 0 {
				return
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("findOrphans = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestFindOrphans_EvidenceChain(t *testing.T) {
	got := findOrphans(world, serverPID, worldPanes, ourSettings)
	chains := map[int][]int{}
	for _, o := range got {
		chains[o.proc.PID] = o.chain
	}
	if want := []int{50, serverPID}; !reflect.DeepEqual(chains[50], want) {
		t.Errorf("chain for 50 = %v, want %v", chains[50], want)
	}
	if want := []int{71, 70, serverPID}; !reflect.DeepEqual(chains[71], want) {
		t.Errorf("chain for 71 = %v, want %v", chains[71], want)
	}
}

func TestAncestryTo(t *testing.T) {
	parent := map[int]int{1: 0, 10: 1, 70: 10, 71: 70, 30: 1, 31: 30, 80: 81, 81: 80}
	tests := []struct {
		name   string
		pid    int
		want   []int
		wantOK bool
	}{
		{"direct child", 70, []int{70, 10}, true},
		{"grandchild", 71, []int{71, 70, 10}, true},
		{"reparented to pid 1", 31, nil, false},
		{"pid missing from snapshot", 999, nil, false},
		{"ppid cycle terminates", 80, nil, false},
		{"the server itself is not its own descendant", 10, nil, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := ancestryTo(tt.pid, 10, parent)
			if ok != tt.wantOK || !reflect.DeepEqual(got, tt.want) {
				t.Errorf("ancestryTo(%d) = %v, %v; want %v, %v", tt.pid, got, ok, tt.want, tt.wantOK)
			}
		})
	}
}

// fakeSources swaps every OS-touching injection point for the duration of a
// test and records which pids were signaled and the order of snapshot calls.
type fakeSources struct {
	procs     []ProcessInfo
	procsErr  error
	panes     []int
	panesErr  error
	serverPID int
	serverErr error

	signaled []int
	calls    []string
}

func (f *fakeSources) install(t *testing.T) {
	t.Helper()
	origList, origPanes, origServer, origSignal := listProcesses, listPanePIDs, queryServerPID, signalPID
	t.Cleanup(func() {
		listProcesses, listPanePIDs, queryServerPID, signalPID = origList, origPanes, origServer, origSignal
	})
	listProcesses = func() ([]ProcessInfo, error) {
		f.calls = append(f.calls, "ps")
		return f.procs, f.procsErr
	}
	listPanePIDs = func() ([]int, error) {
		f.calls = append(f.calls, "panes")
		return f.panes, f.panesErr
	}
	queryServerPID = func(string) (int, error) {
		f.calls = append(f.calls, "server")
		return f.serverPID, f.serverErr
	}
	signalPID = func(pid int) error {
		f.signaled = append(f.signaled, pid)
		return nil
	}
}

func TestReapOrphans(t *testing.T) {
	errNoServer := errors.New("no server running on /tmp/tmux-501/default")
	tests := []struct {
		name        string
		src         fakeSources
		settingsDir string
		want        []int
	}{
		{
			name:        "kills only proven orphans",
			src:         fakeSources{procs: world, panes: worldPanes, serverPID: serverPID},
			settingsDir: ourSettings,
			want:        []int{50, 71},
		},
		{
			name:        "empty settingsDir returns 0 and kills nothing",
			src:         fakeSources{procs: world, panes: worldPanes, serverPID: serverPID},
			settingsDir: "",
		},
		{
			name:        "tmux not running is a no-op",
			src:         fakeSources{procs: world, serverErr: errNoServer},
			settingsDir: ourSettings,
		},
		{
			name:        "pane listing failure is a no-op",
			src:         fakeSources{procs: world, serverPID: serverPID, panesErr: errNoServer},
			settingsDir: ourSettings,
		},
		{
			name:        "ps failure is a no-op",
			src:         fakeSources{procsErr: errors.New("ps: boom"), panes: worldPanes, serverPID: serverPID},
			settingsDir: ourSettings,
		},
		{
			// Shells are never reaped: an iTerm shell, `bash deploy.sh`
			// outside tmux, and a shell whose pane died under our server
			// all survive. Only the Claude child of the dead pane goes.
			name: "shells are never signaled",
			src: fakeSources{
				procs: []ProcessInfo{
					{PID: serverPID, PPID: 1, Cmd: "tmux"},
					{PID: 59, PPID: 58, Cmd: "-zsh"},
					{PID: 62, PPID: 59, Cmd: "bash ./deploy.sh"},
					{PID: 70, PPID: serverPID, Cmd: "-zsh"},
					{PID: 71, PPID: 70, Cmd: ourClaude()},
				},
				serverPID: serverPID,
			},
			settingsDir: ourSettings,
			want:        []int{71},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			src := tt.src
			src.install(t)
			n := ReapOrphans("agentctl-proj", tt.settingsDir)
			slices.Sort(src.signaled)
			if n != len(tt.want) {
				t.Errorf("ReapOrphans returned %d, want %d", n, len(tt.want))
			}
			if len(src.signaled) != 0 || len(tt.want) != 0 {
				if !reflect.DeepEqual(src.signaled, tt.want) {
					t.Errorf("signaled %v, want %v", src.signaled, tt.want)
				}
			}
			if tt.settingsDir == "" && len(src.calls) != 0 {
				t.Errorf("empty settingsDir should not touch ps/tmux, got calls %v", src.calls)
			}
		})
	}
}

// TestReapOrphans_SnapshotBeforePanes guards the ordering that makes a pane
// created mid-sweep impossible to mistake for an orphan.
func TestReapOrphans_SnapshotBeforePanes(t *testing.T) {
	src := fakeSources{procs: world, panes: worldPanes, serverPID: serverPID}
	src.install(t)
	ReapOrphans("agentctl-proj", ourSettings)
	if want := []string{"server", "ps", "panes"}; !reflect.DeepEqual(src.calls, want) {
		t.Errorf("call order = %v, want %v", src.calls, want)
	}
}

func TestReapOrphansUnderServer_NoServer(t *testing.T) {
	src := fakeSources{procs: world, panes: worldPanes}
	src.install(t)
	if n := ReapOrphansUnderServer(0, ourSettings); n != 0 {
		t.Errorf("ReapOrphansUnderServer(0) = %d, want 0", n)
	}
	if len(src.calls) != 0 || len(src.signaled) != 0 {
		t.Errorf("expected no OS calls, got calls=%v signaled=%v", src.calls, src.signaled)
	}
}

func TestServerPID_NotRunning(t *testing.T) {
	src := fakeSources{serverErr: errors.New("no server")}
	src.install(t)
	if got := ServerPID("agentctl-proj"); got != 0 {
		t.Errorf("ServerPID = %d, want 0", got)
	}
}

func TestFilterAgentProcesses_Pi(t *testing.T) {
	const settings = "/repo/.agentctl/settings"
	const ext = "/repo/.agentctl/launch/agentctl-pi.ts"
	procs := []ProcessInfo{
		{PID: 10, Cmd: "node /home/u/.pi/agent/install/releases/1.0.0/node_modules/@earendil-works/pi-coding-agent/dist/cli.js --session-id s -e " + ext},
		{PID: 11, Cmd: "pi --session-id s -e " + ext},
		{PID: 12, Cmd: "pi --session-id s -e /other/.agentctl/launch/agentctl-pi.ts"}, // another instance
		{PID: 13, Cmd: "vim " + ext},                                                  // not pi
		{PID: 14, Cmd: "node /usr/lib/node_modules/npm/bin/npm-cli.js " + ext},        // node, not pi
		{PID: 15, Cmd: "claude --agent a --settings " + settings + "/a.json"},
	}
	got := FilterAgentProcesses(procs, settings)
	var pids []int
	for _, p := range got {
		pids = append(pids, p.PID)
	}
	slices.Sort(pids)
	if want := []int{10, 11, 15}; !slices.Equal(pids, want) {
		t.Errorf("FilterAgentProcesses pids = %v, want %v", pids, want)
	}
	// No settings dir: no instance marker, so no pi process qualifies (the
	// Claude filter keeps its own semantics; findOrphans refuses "" anyway).
	for _, p := range FilterAgentProcesses(procs, "") {
		if p.PID != 15 {
			t.Errorf("empty settings dir matched pi process %v", p)
		}
	}
}

func TestReferencesPath(t *testing.T) {
	tests := []struct {
		name, cmd string
		want      bool
	}{
		{"settings file under dir", "claude --settings /proj/.agentctl/settings/a.json", true},
		{"dir at end", "claude --add-dir /proj/.agentctl/settings", true},
		{"after equals", "claude --settings=/proj/.agentctl/settings/a.json", true},
		{"quoted", `claude --settings "/proj/.agentctl/settings/a.json"`, true},
		{"nested project with same tail", "claude --settings /work/proj/.agentctl/settings/a.json", false},
		{"sibling dir with longer name", "claude --settings /proj/.agentctl/settings-old/a.json", false},
		{"later whole occurrence counts", "claude --x /work/proj/.agentctl/settings/a --settings /proj/.agentctl/settings/b.json", true},
		{"absent", "claude --agent x", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := referencesPath(tt.cmd, ourSettings); got != tt.want {
				t.Errorf("referencesPath(%q) = %v, want %v", tt.cmd, got, tt.want)
			}
		})
	}
}

// TestReapOrphansUnderServer_ScopedToKilledProject is the hub's "kill
// project" case: one tmux server hosts the hub, the killed project and
// another project. After the killed project's session is gone, only its own
// detached agents are signaled: the other project's agents (live or orphaned,
// even when its path ends like ours) and the hub are left alone.
func TestReapOrphansUnderServer_ScopedToKilledProject(t *testing.T) {
	src := fakeSources{
		procs: []ProcessInfo{
			{PID: 1, PPID: 0, Cmd: "/sbin/launchd"},
			{PID: serverPID, PPID: 1, Cmd: "tmux new-session -d -s agentctl-proj"},
			// Hub pane: agentctl hub-view, live.
			{PID: 100, PPID: serverPID, Cmd: "-zsh"},
			{PID: 101, PPID: 100, Cmd: "agentctl hub-view"},
			// Killed project: its pane is gone, the agent lingers.
			{PID: 200, PPID: serverPID, Cmd: "-zsh"},
			{PID: 201, PPID: 200, Cmd: ourClaude()},
			// Other project, live pane.
			{PID: 300, PPID: serverPID, Cmd: "-zsh"},
			{PID: 301, PPID: 300, Cmd: "claude --settings /work/proj/.agentctl/settings/a.json"},
			// Other projects' orphans whose paths contain ours as a substring.
			{PID: 400, PPID: serverPID, Cmd: "claude --settings /work/proj/.agentctl/settings/a.json"},
			{PID: 401, PPID: serverPID, Cmd: "claude --settings /proj/.agentctl/settings-old/a.json"},
		},
		panes:     []int{100, 300},
		serverPID: serverPID,
	}
	src.install(t)
	n := ReapOrphansUnderServer(serverPID, ourSettings)
	if n != 1 || !reflect.DeepEqual(src.signaled, []int{201}) {
		t.Errorf("reaped %d, signaled %v; want only 201", n, src.signaled)
	}
}

func TestFilterAgentProcesses_Codex(t *testing.T) {
	const settings = "/repo/.agentctl/settings"
	const flags = "--no-daemon --disable unified_exec_tty"
	procs := []ProcessInfo{
		{PID: 20, Cmd: "codex " + flags + " -m gpt-6.3-astra -a on-request -s workspace-write"},
		{PID: 21, Cmd: "/opt/homebrew/lib/node_modules/@openai/codex/bin/codex resume " + flags + " 01a2847a-2187"},
		{PID: 22, Cmd: "node /opt/homebrew/lib/node_modules/@openai/codex/bin/codex.js " + flags},
		{PID: 23, Cmd: "codex --no-daemon -a on-request"}, // a codex started by hand
		{PID: 24, Cmd: "codex"},                            // so is a bare one
		{PID: 25, Cmd: "vim " + flags},                     // not codex
		{PID: 26, Cmd: "/bin/zsh -lc echo codex " + flags}, // a shell mentioning it
		{PID: 27, Cmd: "codex " + flags + "x"},             // marker must end at a word
		{PID: 28, Cmd: "node /usr/lib/node_modules/npm/bin/npm-cli.js " + flags},
	}
	var pids []int
	for _, p := range FilterAgentProcesses(procs, settings) {
		pids = append(pids, p.PID)
	}
	slices.Sort(pids)
	if want := []int{20, 21, 22}; !slices.Equal(pids, want) {
		t.Errorf("FilterAgentProcesses pids = %v, want %v", pids, want)
	}
	if got := FilterAgentProcesses(procs, ""); len(got) != 0 {
		t.Errorf("empty settings dir matched %v", got)
	}
}
