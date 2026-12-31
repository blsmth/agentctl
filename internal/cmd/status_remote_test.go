package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/blsmth/agentctl/internal/cliout"
	"github.com/blsmth/agentctl/internal/fleet"
	"github.com/blsmth/agentctl/internal/state"
)

var remoteNow = time.Date(2026, 12, 17, 15, 30, 0, 0, time.UTC)

// remoteGroup is a host's group as hosts.RemoteGroups returns it.
func remoteGroup(host string, hs *fleet.HostState, ws ...fleet.Window) fleet.Group {
	g := fleet.Group{Host: host, HostState: hs, Session: "agentctl-agentctl", Project: "agentctl", ProjectDir: "/home/me/code/agentctl"}
	for _, w := range ws {
		w.Host = host
		g.Rows = append(g.Rows, fleet.RowFromWindow(w))
	}
	return g
}

func remoteWin(id, agent, state, handle, label string) fleet.Window {
	return fleet.Window{Session: "agentctl-agentctl", Project: "agentctl", WindowID: id, Agent: agent, State: state,
		Handle: handle, Label: label, Activity: "Editing x.go", Mode: "dispatch", ContextPct: 12}
}

// stubRemote installs the remote seams for one test.
func stubRemote(t *testing.T, groups []fleet.Group, api remoteAPI) {
	t.Helper()
	oldGroups, oldNames, oldClient, oldNow, oldTZ, oldIDs := remoteGroupsFn, hostNamesFn, remoteClientFn, statusNow, statusTZ, hostControllerIDsFn
	t.Cleanup(func() {
		remoteGroupsFn, hostNamesFn, remoteClientFn, statusNow, statusTZ, hostControllerIDsFn = oldGroups, oldNames, oldClient, oldNow, oldTZ, oldIDs
	})
	remoteGroupsFn = func() []fleet.Group { return groups }
	hostNamesFn = func() []string { return []string{"homelab", "nas"} }
	remoteClientFn = func(string) (remoteAPI, error) {
		if api == nil {
			return nil, errors.New("no client")
		}
		return api, nil
	}
	hostControllerIDsFn = func() map[string]string { return map[string]string{"homelab": "ctl-laptop"} }
	statusNow = func() time.Time { return remoteNow }
	statusTZ = time.UTC
}

func TestStatusTableRemoteGolden(t *testing.T) {
	stubRemote(t, nil, nil)
	local := fleet.Group{Session: "agentctl-proj", Project: "proj"}
	local.Rows = []fleet.Row{{Session: "agentctl-proj", Project: "proj", AgentState: state.AgentState{
		WindowID: "@5", Name: "lead", State: "idle", Done: true, LastToolDetail: "Reviewing", Nick: "proud-raven"}}}
	live := remoteGroup("homelab", nil,
		remoteWin("@12", "go-engineer", "working", "a3f9", "#42 · Fix thing"),
		remoteWin("@14", "code-reviewer", "blocked", "", "review #43"))
	down := remoteGroup("nas", &fleet.HostState{Since: time.Date(2026, 12, 17, 14, 2, 0, 0, time.UTC), Error: "dial tcp 10.0.0.9:8443: connect: connection refused"},
		remoteWin("@3", "qa", "idle", "77c1", "qa pass"))
	groups := []fleet.Group{local, live, down}

	rows := statusRowsFromGroups(groups, StatusOptions{})
	var buf bytes.Buffer
	out := cliout.StripWriter(&buf)
	printStatusTable(out, rows, StatusOptions{})
	printHostNotes(out, hostNotes(groups, remoteNow))
	checkGolden(t, "status_remote.golden", buf.Bytes())
}

func TestStatusRemoteJSONRow(t *testing.T) {
	w := remoteWin("@12", "go-engineer", "working", "a3f9", "#42 · Fix thing")
	w.RemoteParent = fleet.RemoteParent{ControllerID: "ctl-laptop", Window: "@7", SessionID: "sess-lead", Agent: "lead"}
	g := remoteGroup("homelab", nil, w)
	rows := statusRowsFromGroups([]fleet.Group{g}, StatusOptions{})
	if len(rows) != 1 {
		t.Fatalf("rows = %d", len(rows))
	}
	data, err := json.Marshal(rows[0].jsonRow())
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	if got["host"] != "homelab" || got["handle"] != "homelab:a3f9" || got["window_id"] != "@12" || got["label"] != "#42 · Fix thing" {
		t.Errorf("json = %s", data)
	}
	rp, _ := got["remote_parent"].(map[string]any)
	if rp["controller_id"] != "ctl-laptop" || rp["window"] != "@7" {
		t.Errorf("remote_parent = %v", got["remote_parent"])
	}
}

// TestFindWindowIgnoresRemote: an unqualified @12 never resolves to a remote
// window with the same tmux ID (acting on it would target this machine).
func TestFindWindowIgnoresRemote(t *testing.T) {
	g := remoteGroup("homelab", nil, remoteWin("@12", "go-engineer", "working", "a3f9", "x"))
	rows := statusRowsFromGroups([]fleet.Group{g}, StatusOptions{})
	for _, ref := range []string{"@12", "12", "go-engineer"} {
		if sr, err := findWindow(rows, ref); err == nil {
			t.Errorf("findWindow(%q) resolved the remote row %+v", ref, sr.row)
		}
	}
}

func TestStatusFiltersApplyToRemoteRows(t *testing.T) {
	g := remoteGroup("homelab", nil,
		remoteWin("@12", "go-engineer", "working", "a3f9", "x"),
		remoteWin("@14", "qa", "blocked", "b1b2", "y"))
	if rows := statusRowsFromGroups([]fleet.Group{g}, StatusOptions{Blocked: true}); len(rows) != 1 || rows[0].row.WindowID != "@14" {
		t.Errorf("--blocked = %v", ids(rows))
	}
	if rows := statusRowsFromGroups([]fleet.Group{g}, StatusOptions{Session: "nomatch"}); len(rows) != 0 {
		t.Errorf("--session nomatch = %v", ids(rows))
	}
}

func TestChildRowsRemote(t *testing.T) {
	stubRemote(t, nil, nil)
	parent := fleet.Row{Session: "agentctl-p", AgentState: state.AgentState{WindowID: "@7", Name: "lead", SessionID: "sess-lead"}}
	local := fleet.Group{Session: "agentctl-p", Project: "p", Rows: []fleet.Row{parent}}
	child := func(id string, rp fleet.RemoteParent) fleet.Window {
		w := remoteWin(id, "go-engineer", "working", "", "")
		w.RemoteParent = rp
		return w
	}
	mine := fleet.RemoteParent{ControllerID: "ctl-laptop", Window: "@7", SessionID: "sess-lead", Agent: "lead"}
	otherCtl := mine
	otherCtl.ControllerID = "ctl-other"
	otherWin := mine
	otherWin.Window = "@8"
	otherSess := mine
	otherSess.SessionID = "sess-old"
	noSess := mine
	noSess.SessionID = ""
	remote := remoteGroup("homelab", nil,
		child("@20", mine), child("@21", otherCtl), child("@22", otherWin), child("@23", otherSess), child("@24", noSess), child("@25", fleet.RemoteParent{}))
	// Same remote_parent, but on a host where this machine has another ID.
	nas := remoteGroup("nas", nil, child("@30", mine))
	groups := []fleet.Group{local, remote, nas}
	rows := statusRowsFromGroups(groups, StatusOptions{})
	got, err := childRows(rows, groups, StatusOptions{ChildrenOf: "@7"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].row.WindowID != "@20" || got[0].group.Host != "homelab" {
		t.Fatalf("remote children = %v", ids(got))
	}
}

func TestIsRemoteChildOf(t *testing.T) {
	rp := fleet.RemoteParent{ControllerID: "c", Window: "@1", SessionID: "s"}
	tests := []struct {
		name               string
		rp                 fleet.RemoteParent
		ctl, parent, psess string
		want               bool
	}{
		{"match", rp, "c", "@1", "s", true},
		{"parent session unknown", rp, "c", "@1", "", true},
		{"no controller id on record", rp, "", "@1", "s", false},
		{"other controller", rp, "d", "@1", "s", false},
		{"other window", rp, "c", "@2", "s", false},
		{"session mismatch", rp, "c", "@1", "t", false},
		{"no session recorded", fleet.RemoteParent{ControllerID: "c", Window: "@1"}, "c", "@1", "", false},
		{"empty", fleet.RemoteParent{}, "", "", "", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := isRemoteChildOf(tc.rp, tc.ctl, tc.parent, tc.psess); got != tc.want {
				t.Errorf("got %v", got)
			}
		})
	}
}

func TestHostNote(t *testing.T) {
	since := time.Date(2026, 12, 17, 14, 2, 0, 0, time.UTC)
	tests := []struct {
		name    string
		hs      fleet.HostState
		hasRows bool
		want    string
	}{
		{"unreachable", fleet.HostState{Since: since}, true, "homelab unreachable since 14:02 (last known rows)"},
		{"unreachable with error, no rows", fleet.HostState{Since: since, Error: "refused"}, false, "homelab unreachable since 14:02: refused"},
		{"never reached", fleet.HostState{Error: "not reached yet"}, false, "homelab unreachable: not reached yet"},
		{"stale", fleet.HostState{Connected: true, Since: since, Error: "no update for 2m"}, true, "homelab: no update since 14:02 (last known rows)"},
		{"yesterday", fleet.HostState{Since: since.Add(-24 * time.Hour)}, true, "homelab unreachable since Wed 16 Dec 14:02 (last known rows)"},
		{"revoked", fleet.HostState{Revoked: true, Since: since, Error: "401"}, true, "homelab refused this machine's credential since 14:02 (last known rows); pair it again with `agentctl host add`"},
	}
	old := statusTZ
	statusTZ = time.UTC
	t.Cleanup(func() { statusTZ = old })
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := hostNote("homelab", tc.hs, tc.hasRows, remoteNow); got != tc.want {
				t.Errorf("got  %q\nwant %q", got, tc.want)
			}
		})
	}
}

// fakeAPI answers the host window routes.
type fakeAPI struct {
	paths []string
	body  map[string]string
}

func (f *fakeAPI) Do(_ context.Context, method, path string, _, out any) error {
	f.paths = append(f.paths, method+" "+path)
	p, _, _ := strings.Cut(path, "?")
	if body, ok := f.body[p]; ok {
		return json.Unmarshal([]byte(body), out)
	}
	return errors.New("404")
}

func TestRemoteDetailAndPeek(t *testing.T) {
	g := remoteGroup("homelab", nil, remoteWin("@12", "go-engineer", "working", "a3f9", "#42 · Fix thing"))
	api := &fakeAPI{body: map[string]string{
		"/v1/sessions/agentctl-agentctl/windows/12/pane": `{"text":"\u001b[1mhello\u001b[0m\nworld\n","verdict":"working"}`,
		"/v1/sessions/agentctl-agentctl/windows/12":      `{"window_id":"@12","session":"agentctl-agentctl","project":"agentctl","agent":"go-engineer","state":"working","handle":"a3f9","label":"#42 · Fix thing","branch":"agent/x","detail":{"summary":"Fixing the thing"}}`,
	}}
	stubRemote(t, []fleet.Group{g}, api)

	var buf bytes.Buffer
	if err := runRemoteDetail(&buf, "homelab", "a3f9", false); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"homelab:a3f9", "#42 · Fix thing", "agentctl-agentctl", "agent/x", "Fixing the thing"} {
		if !strings.Contains(ansi.Strip(buf.String()), want) {
			t.Errorf("detail missing %q:\n%s", want, buf.String())
		}
	}

	buf.Reset()
	if err := runRemoteDetail(&buf, "homelab", "@12", true); err != nil {
		t.Fatal(err)
	}
	var j map[string]any
	if err := json.Unmarshal(buf.Bytes(), &j); err != nil || j["host"] != "homelab" || j["window_id"] != "@12" {
		t.Errorf("detail json = %s (%v)", buf.String(), err)
	}

	buf.Reset()
	if err := runRemotePeek(&buf, "homelab", "12", 5, false); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), "hello\nworld") {
		t.Errorf("peek = %q", buf.String())
	}
	if last := api.paths[len(api.paths)-1]; last != "GET /v1/sessions/agentctl-agentctl/windows/12/pane?lines=5" {
		t.Errorf("peek path = %q", last)
	}

	if err := runRemotePeek(&buf, "homelab", "@99", 5, false); err == nil || !strings.Contains(err.Error(), "no window @99 on homelab") {
		t.Errorf("unknown window err = %v", err)
	}
}

func TestParseHostRef(t *testing.T) {
	stubRemote(t, nil, nil)
	tests := []struct {
		ref, host, rest string
		ok              bool
	}{
		{"homelab:@12", "homelab", "@12", true},
		{"nas:a3f9", "nas", "a3f9", true},
		{"agentctl-x:@3", "", "agentctl-x:@3", false},
		{"@12", "", "@12", false},
		{"homelab:", "", "homelab:", false},
	}
	for _, tc := range tests {
		host, rest, ok := parseHostRef(tc.ref)
		if host != tc.host || rest != tc.rest || ok != tc.ok {
			t.Errorf("parseHostRef(%q) = %q %q %v", tc.ref, host, rest, ok)
		}
	}
}

// TestRemoteTextIsCleanedBeforePrinting: a host's detail and pane text carry
// escape sequences that must not reach this machine's terminal (the raw
// output, not the style-stripped test writer, is checked).
func TestRemoteTextIsCleanedBeforePrinting(t *testing.T) {
	g := remoteGroup("homelab", nil, remoteWin("@12", "go-engineer", "working", "a3f9", "#42 · Fix thing"))
	api := &fakeAPI{body: map[string]string{
		"/v1/sessions/agentctl-agentctl/windows/12/pane": `{"text":"ok\u001b]0;pwn\u0007\nnext\u001b[2J\u0007\u009b\n","verdict":"working"}`,
		"/v1/sessions/agentctl-agentctl/windows/12":      `{"window_id":"@12","session":"agentctl-agentctl","project":"agentctl","agent":"go\u001b]0;x\u0007-engineer","state":"working","label":"lbl\u001b[31m","branch":"b\u0007r","detail":{"summary":"sum\u001b]52;c;AAAA\u0007mary"}}`,
	}}
	stubRemote(t, []fleet.Group{g}, api)
	for name, run := range map[string]func(w *bytes.Buffer) error{
		"detail": func(w *bytes.Buffer) error { return runRemoteDetail(w, "homelab", "@12", false) },
		"peek":   func(w *bytes.Buffer) error { return runRemotePeek(w, "homelab", "@12", 5, false) },
	} {
		var buf bytes.Buffer
		if err := run(&buf); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if strings.ContainsAny(strings.ReplaceAll(buf.String(), "\x1b[", ""), "\x07\u009b") || strings.Contains(buf.String(), "\x1b]") || strings.Contains(buf.String(), "pwn") {
			t.Errorf("%s printed host escapes: %q", name, buf.String())
		}
	}
	var buf bytes.Buffer
	_ = runRemoteDetail(&buf, "homelab", "@12", false)
	if !strings.Contains(ansi.Strip(buf.String()), "summary") {
		t.Errorf("detail lost its text: %q", buf.String())
	}
}

// A row of a down host must read as last known without colour: the state
// carries a "?", a live host's does not.
func TestStatusStaleRowMarkedWithoutColour(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	stubRemote(t, nil, nil)
	live := remoteGroup("homelab", nil, remoteWin("@12", "go-engineer", "working", "a3f9", "live one"))
	down := remoteGroup("nas", &fleet.HostState{Since: time.Date(2026, 12, 17, 14, 2, 0, 0, time.UTC)},
		remoteWin("@3", "qa", "working", "77c1", "down one"))
	var buf bytes.Buffer
	printStatusTable(cliout.StripWriter(&buf), statusRowsFromGroups([]fleet.Group{live, down}, StatusOptions{}), StatusOptions{})
	for line := range strings.SplitSeq(buf.String(), "\n") {
		switch {
		case strings.Contains(line, "live one") && strings.Contains(line, "working?"):
			t.Errorf("live row marked stale: %q", line)
		case strings.Contains(line, "down one") && !strings.Contains(line, "working?"):
			t.Errorf("stale row not marked: %q", line)
		}
	}
}
