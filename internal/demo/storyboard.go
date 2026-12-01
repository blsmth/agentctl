package demo

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

// Reply is a window's scripted turns. The YAML is either a list of entries
// (one turn, triggered by the typed prompt) or a list of turns, each with
// its own trigger and entries.
type Reply struct {
	Turns []Turn `json:"turns,omitempty"`
}

// Turn is one scripted turn of a window.
type Turn struct {
	Trigger Trigger      `yaml:"trigger" json:"trigger"`
	Entries []ReplyEntry `yaml:"entries" json:"entries"`
}

// Trigger is what starts a turn: the next typed Enter (After empty, the YAML
// scalar "prompt"), or the end of every worker script After names.
type Trigger struct {
	// After names worker scripts by key or agent (every script with that
	// key or agent). WriteWorld resolves it to keys for the pane.
	After []string `yaml:"after" json:"after,omitempty"`
}

// IsPrompt reports whether the turn waits for a typed prompt.
func (t Trigger) IsPrompt() bool { return len(t.After) == 0 }

// UnmarshalYAML accepts "prompt" or {after: name | [names]}.
func (t *Trigger) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind == yaml.ScalarNode {
		if n.Value != "prompt" {
			return fmt.Errorf("line %d: trigger %q is not prompt or {after: ...}", n.Line, n.Value)
		}
		*t = Trigger{}
		return nil
	}
	var p struct {
		After stringList `yaml:"after"`
	}
	if err := strictNode(n, &p); err != nil {
		return err
	}
	if len(p.After) == 0 {
		return fmt.Errorf("line %d: trigger.after: name at least one worker", n.Line)
	}
	t.After = p.After
	return nil
}

// stringList is a YAML string or list of strings.
type stringList []string

func (s *stringList) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind == yaml.ScalarNode {
		*s = []string{n.Value}
		return nil
	}
	var l []string
	if err := n.Decode(&l); err != nil {
		return err
	}
	*s = l
	return nil
}

// UnmarshalYAML accepts the one-turn form (a list of entries) and the
// multi-turn form (a list of {trigger, entries}); mixing them is an error.
func (r *Reply) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind != yaml.SequenceNode {
		return fmt.Errorf("line %d: reply must be a list of entries or of turns", n.Line)
	}
	turns := 0
	for _, item := range n.Content {
		if isTurnNode(item) {
			turns++
		}
	}
	switch {
	case turns == 0:
		var es []ReplyEntry
		if err := strictNode(n, &es); err != nil {
			return err
		}
		r.Turns = nil
		if len(es) > 0 {
			r.Turns = []Turn{{Entries: es}}
		}
		return nil
	case turns != len(n.Content):
		return fmt.Errorf("line %d: reply mixes entries and turns; use a list of {trigger, entries} turns", n.Line)
	}
	var ts []Turn
	if err := strictNode(n, &ts); err != nil {
		return err
	}
	r.Turns = ts
	return nil
}

// isTurnNode reports whether a reply item is a turn (has trigger or
// entries) rather than an entry.
func isTurnNode(n *yaml.Node) bool {
	if n.Kind != yaml.MappingNode {
		return false
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		if k := n.Content[i].Value; k == "trigger" || k == "entries" {
			return true
		}
	}
	return false
}

// IsZero reports whether the window has no scripted turn.
func (r Reply) IsZero() bool { return len(r.Turns) == 0 }

// entries are every turn's entries in order.
func (r Reply) entries() []ReplyEntry {
	var out []ReplyEntry
	for _, t := range r.Turns {
		out = append(out, t.Entries...)
	}
	return out
}

// validateTurns checks each turn's entries and that the first turn is
// prompt-triggered; worker names in after are checked by the scene.
func (r Reply) validateTurns() error {
	for i, t := range r.Turns {
		if len(t.Entries) == 0 {
			return fmt.Errorf("turns[%d].entries: at least one entry is required", i)
		}
		if i == 0 && !t.Trigger.IsPrompt() {
			return fmt.Errorf("turns[0].trigger: the first turn is started by the typed prompt (trigger: prompt)")
		}
		if err := validateReply(t.Entries); err != nil {
			if len(r.Turns) == 1 {
				return err
			}
			return fmt.Errorf("turns[%d].%w", i, err)
		}
	}
	return nil
}

// WorkerScript is what a dispatched worker plays: the fake claude a
// dispatch starts finds the first script whose agent (and prompt_contains
// and project, when set) match, plays its entries as a turn with the real
// hooks firing, and ends in End.
type WorkerScript struct {
	// Key names the script in a turn's trigger.after; default: the agent.
	Key   string `yaml:"key" json:"key"`
	Agent string `yaml:"agent" json:"agent"`
	// PromptContains must occur in the dispatch prompt (any case).
	PromptContains string `yaml:"prompt_contains" json:"prompt_contains,omitempty"`
	// Project is the project the worker runs in (its checkout or a
	// worktree of it), for `dispatch --dir` workers.
	Project string `yaml:"project" json:"project,omitempty"`

	// Title and Kind are the window's short title, as the title pipeline
	// would write it (titles are off in the demo).
	Title string `yaml:"title" json:"title,omitempty"`
	Kind  string `yaml:"kind" json:"kind,omitempty"`
	// PR is the PR the worker opens: its link record is written when the
	// script ends.
	PR int `yaml:"pr" json:"pr,omitempty"`
	// End is the state the window is left in: done (default, ✓), idle or
	// blocked (Permission is drawn and the permission hooks fire).
	End        string       `yaml:"end" json:"end"`
	Permission *Permission  `yaml:"permission" json:"permission,omitempty"`
	Model      string       `yaml:"model" json:"model,omitempty"`
	Entries    []ReplyEntry `yaml:"entries" json:"entries"`
}

var validEnds = []string{"done", "idle", "blocked"}

func (s *Scene) applyWorkerDefaults() {
	for i := range s.Workers {
		w := &s.Workers[i]
		if w.Key == "" {
			w.Key = w.Agent
		}
		if w.End == "" {
			w.End = "done"
		}
		if w.Model == "" {
			w.Model = "claude-opus-5-5"
		}
		if w.Permission != nil && w.Permission.Title == "" {
			w.Permission.Title = "Bash command"
		}
	}
}

// validateWorkers checks the worker scripts and every window's turn
// triggers against them.
func (s *Scene) validateWorkers(projects map[string]bool) []error {
	var errs []error
	add := func(format string, a ...any) { errs = append(errs, fmt.Errorf(format, a...)) }
	keys := map[string]bool{}
	for i, w := range s.Workers {
		f := fmt.Sprintf("workers[%d]", i)
		if w.Key != "" {
			f = fmt.Sprintf("workers[%d] (%s)", i, w.Key)
		}
		if w.Agent == "" {
			add("%s.agent: required (the agent a dispatch names)", f)
		} else if !nameRE.MatchString(w.Agent) {
			add("%s.agent: %q must be lowercase letters, digits and dashes", f, w.Agent)
		}
		switch {
		case w.Key == "":
		case !keyRE.MatchString(w.Key):
			add("%s.key: %q must be letters, digits, - or _", f, w.Key)
		case keys[w.Key]:
			add("%s.key: duplicate key %q (set key: on scripts that share an agent)", f, w.Key)
		}
		keys[w.Key] = true
		if w.Project != "" && !projects[w.Project] {
			add("%s.project: unknown project %q", f, w.Project)
		}
		if !slices.Contains(validEnds, w.End) {
			add("%s.end: %q is not one of %s", f, w.End, strings.Join(validEnds, ", "))
		}
		if w.End == "blocked" && w.Permission == nil {
			add("%s.permission: required with end blocked (the dialog the pane draws)", f)
		}
		if w.End != "blocked" && w.Permission != nil {
			add("%s.permission: only valid with end blocked", f)
		}
		if w.PR < 0 {
			add("%s.pr: %d is not a PR number", f, w.PR)
		}
		if len(w.Entries) == 0 {
			add("%s.entries: at least one entry is required", f)
		}
		if err := validateReply(w.Entries); err != nil {
			add("%s.%v", f, err)
		}
	}
	for i, w := range s.Windows {
		for j, t := range w.Reply.Turns {
			for _, name := range t.Trigger.After {
				if len(s.afterKeys([]string{name})) == 0 {
					add("windows[%d] (%s).reply.turns[%d].trigger.after: no worker script with key or agent %q", i, w.Key, j, name)
				}
			}
		}
	}
	return errs
}

// afterKeys resolves trigger.after names to worker keys: a name stands for
// every script whose key or agent it is (a key defaults to the agent, so a
// bare agent name covers all of that agent's scripts). Unknown names
// resolve to nothing.
func (s *Scene) afterKeys(names []string) []string {
	var out []string
	for _, n := range names {
		for _, w := range s.Workers {
			if (w.Key == n || w.Agent == n) && !slices.Contains(out, w.Key) {
				out = append(out, w.Key)
			}
		}
	}
	return out
}

// resolveAfter returns w with every trigger.after resolved to worker keys.
func (s *Scene) resolveAfter(w Window) Window {
	if w.Reply.IsZero() {
		return w
	}
	turns := make([]Turn, len(w.Reply.Turns))
	for i, t := range w.Reply.Turns {
		t.Trigger.After = s.afterKeys(t.Trigger.After)
		turns[i] = t
	}
	w.Reply = Reply{Turns: turns}
	return w
}

// Storyboard files under the demo root: the resolved worker scripts the fake
// claude reads, and one file per ended worker script that waiting turns
// watch.
const (
	workersFile = "workers.json"
	endedDir    = "ended"
	// storyboardEnv is the env var the claude shim sets to the storyboard
	// dir (not AGENTCTL_-prefixed: nothing in agentctl reads it).
	storyboardEnv = "DEMO_STORYBOARD_DIR"
)

// writeWorkers writes the scene's worker scripts for the fake claude.
func writeWorkers(dir string, ws []WorkerScript) error {
	if ws == nil {
		ws = []WorkerScript{}
	}
	data, err := json.MarshalIndent(ws, "", "  ")
	if err != nil {
		return fmt.Errorf("encoding worker scripts: %w", err)
	}
	if err := os.MkdirAll(filepath.Join(dir, endedDir), 0o700); err != nil {
		return fmt.Errorf("creating storyboard dir: %w", err)
	}
	return writeFile(filepath.Join(dir, workersFile), append(data, '\n'), 0o600)
}

// readWorkers reads the worker scripts; a missing file is no scripts.
func readWorkers(dir string) ([]WorkerScript, error) {
	if dir == "" {
		return nil, nil
	}
	data, err := os.ReadFile(filepath.Join(dir, workersFile))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("reading worker scripts: %w", err)
	}
	var ws []WorkerScript
	if err := json.Unmarshal(data, &ws); err != nil {
		return nil, fmt.Errorf("parsing worker scripts: %w", err)
	}
	return ws, nil
}

// workerLaunch is what the fake claude knows about the dispatch that
// started it.
type workerLaunch struct {
	agent, project, prompt string
}

// matchWorker returns the first script for the launch, or false.
func matchWorker(ws []WorkerScript, l workerLaunch) (WorkerScript, bool) {
	for _, w := range ws {
		if w.Agent != l.agent {
			continue
		}
		if w.Project != "" && w.Project != l.project {
			continue
		}
		if w.PromptContains != "" && !strings.Contains(strings.ToLower(l.prompt), strings.ToLower(w.PromptContains)) {
			continue
		}
		return w, true
	}
	return WorkerScript{}, false
}

// projectOf is the demo project dir lives in: the first element under
// ~/code ("" when dir is elsewhere).
func projectOf(home, dir string) string {
	rel := abbreviateHome(dir, home)
	if r, err := filepath.Rel(filepath.Clean(home), filepath.Clean(dir)); err == nil && !strings.HasPrefix(r, "..") {
		rel = "~/" + filepath.ToSlash(r)
	}
	rest, ok := strings.CutPrefix(rel, "~/code/")
	if !ok {
		return ""
	}
	p, _, _ := strings.Cut(rest, "/")
	return p
}

// workerEnded is the record a worker writes when its script ends.
type workerEnded struct {
	Key     string `json:"key"`
	Agent   string `json:"agent"`
	Project string `json:"project"`
	End     string `json:"end"`
	Result  string `json:"result"` // the script's last say
	PR      int    `json:"pr,omitempty"`
}

// notice is the one line a waiting turn draws for the ended worker.
func (e workerEnded) notice() string {
	who := e.Agent
	if e.Project != "" {
		who += " (" + e.Project + ")"
	}
	text := e.Result
	if text == "" {
		text = "finished its turn"
		if e.End == "blocked" {
			text = "is waiting on a permission prompt"
		}
	}
	return who + ": " + text
}

func endedPath(dir, key string) string { return filepath.Join(dir, endedDir, key+".json") }

// writeEnded records that a worker script ended (atomically, so a reader
// never sees half a file).
func writeEnded(dir string, e workerEnded) error {
	if dir == "" {
		return nil
	}
	data, err := json.Marshal(e)
	if err != nil {
		return err
	}
	path := endedPath(dir, e.Key)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// readEnded returns the ended records of keys, in order, and whether all of
// them have ended.
func readEnded(dir string, keys []string) ([]workerEnded, bool) {
	var out []workerEnded
	for _, k := range keys {
		data, err := os.ReadFile(endedPath(dir, k))
		if err != nil {
			return nil, false
		}
		var e workerEnded
		if err := json.Unmarshal(data, &e); err != nil {
			return nil, false
		}
		out = append(out, e)
	}
	return out, true
}

// lastSay is the last say of entries.
func lastSay(es []ReplyEntry) string {
	for i := len(es) - 1; i >= 0; i-- {
		if es[i].Say != "" {
			return es[i].Say
		}
	}
	return ""
}

// fallbackTitle is a short title for a worker with no script, from its
// prompt: the first clause, at most five words, so the hub row does not
// show the whole prompt.
func fallbackTitle(prompt string) string {
	p := stubPrompt(prompt)
	if i := strings.IndexAny(p, ".,;:(\n"); i > 0 {
		p = p[:i]
	}
	words := strings.Fields(p)
	if len(words) > 5 {
		words = words[:5]
	}
	small := map[string]bool{"a": true, "an": true, "the": true, "to": true, "and": true, "of": true, "for": true, "with": true, "in": true, "on": true}
	for len(words) > 1 && small[strings.ToLower(words[len(words)-1])] {
		words = words[:len(words)-1]
	}
	for i, w := range words {
		if i > 0 && small[strings.ToLower(w)] {
			continue
		}
		r := []rune(w)
		r[0] = []rune(strings.ToUpper(string(r[0])))[0]
		words[i] = string(r)
	}
	return strings.Join(words, " ")
}

// startedDir holds one record per worker script whose window has started,
// so a view: step can find the window a dispatch opened.
const startedDir = "started"

// workerStarted is where a worker script's window is.
type workerStarted struct {
	Key      string `json:"key"`
	WindowID string `json:"window_id"`
}

func startedPath(dir, key string) string { return filepath.Join(dir, startedDir, key+".json") }

// writeStarted records the worker's window (atomically).
func writeStarted(dir string, s workerStarted) error {
	if dir == "" || s.WindowID == "" {
		return nil
	}
	data, err := json.Marshal(s)
	if err != nil {
		return err
	}
	path := startedPath(dir, s.Key)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// readStarted returns the worker's window record, if it has started.
func readStarted(dir, key string) (workerStarted, bool) {
	data, err := os.ReadFile(startedPath(dir, key))
	if err != nil {
		return workerStarted{}, false
	}
	var s workerStarted
	if json.Unmarshal(data, &s) != nil || s.WindowID == "" {
		return workerStarted{}, false
	}
	return s, true
}
