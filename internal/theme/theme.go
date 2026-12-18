package theme

import (
	"embed"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"

	"github.com/blsmth/agentctl/internal/config"
	"github.com/blsmth/agentctl/internal/logging"
)

// Theme holds the full color palette for a UI theme.
type Theme struct {
	Name string `json:"name"`

	Base    string `json:"base"`    // darkest bg
	Surface string `json:"surface"` // elevated surface, row highlight
	Overlay string `json:"overlay"` // borders, rules
	Muted   string `json:"muted"`   // dim text, hints
	Subtle  string `json:"subtle"`  // secondary text
	Text    string `json:"text"`    // primary text
	Bright  string `json:"bright"`  // headings, bold

	Accent string `json:"accent"` // primary interactive
	Green  string `json:"green"`  // success / working
	Yellow string `json:"yellow"` // warning / blocked
	Red    string `json:"red"`    // error / danger

	Blue string `json:"blue"` // tool calls, info highlights
	Sky  string `json:"sky"`  // section headers, secondary info
	Info string `json:"info"` // tertiary informational, badges

	Orange string `json:"orange,omitempty"` // warning-warm, between yellow and red

	// Metric bar semantic colors — used by chrome_bar.go renderMetricsLine().
	// All have resolve() fallbacks, so existing user themes work without changes.
	TokenInput   string `json:"token_input,omitempty"`   // color for input token counts (default: Subtle)
	TokenOutput  string `json:"token_output,omitempty"`  // color for output token counts (default: Green)
	CacheGood    string `json:"cache_good,omitempty"`    // cache hit rate ≥60% (default: Green)
	CacheWarn    string `json:"cache_warn,omitempty"`    // cache hit rate 30-59% (default: Yellow)
	CacheBad     string `json:"cache_bad,omitempty"`     // cache hit rate <30% (default: Red)
	TurnNormal   string `json:"turn_normal,omitempty"`   // turns 1-20 (default: Text)
	TurnWarn     string `json:"turn_warn,omitempty"`     // turns 21-50 (default: Yellow)
	TurnHot      string `json:"turn_hot,omitempty"`      // turns >50 (default: Orange)
	MetricHot    string `json:"metric_hot,omitempty"`    // generic "something is expensive" (default: Orange)
	MetricDanger string `json:"metric_danger,omitempty"` // generic "something is alarming" (default: Red)
}

// resolve fills empty fields with sensible fallbacks so that themes that
// predate newer fields remain fully functional.
func (t *Theme) resolve() {
	if t.Blue == "" {
		t.Blue = t.Accent
	}
	if t.Sky == "" {
		t.Sky = t.Blue
	}
	if t.Info == "" {
		t.Info = t.Subtle
	}
	if t.Orange == "" {
		t.Orange = t.Yellow
	}
	if t.TokenInput == "" {
		t.TokenInput = t.Subtle
	}
	if t.TokenOutput == "" {
		t.TokenOutput = t.Green
	}
	if t.CacheGood == "" {
		t.CacheGood = t.Green
	}
	if t.CacheWarn == "" {
		t.CacheWarn = t.Yellow
	}
	if t.CacheBad == "" {
		t.CacheBad = t.Red
	}
	if t.TurnNormal == "" {
		t.TurnNormal = t.Text
	}
	if t.TurnWarn == "" {
		t.TurnWarn = t.Yellow
	}
	if t.TurnHot == "" {
		t.TurnHot = t.Orange
	}
	if t.MetricHot == "" {
		t.MetricHot = t.Orange
	}
	if t.MetricDanger == "" {
		t.MetricDanger = t.Red
	}
}

// hexColourRe matches #rgb and #rrggbb.
var hexColourRe = regexp.MustCompile(`^#(?:[0-9a-fA-F]{3}|[0-9a-fA-F]{6})$`)

// namedColours are the colour names tmux accepts besides hex and colourN.
var namedColours = map[string]bool{
	"default": true, "terminal": true,
	"black": true, "red": true, "green": true, "yellow": true,
	"blue": true, "magenta": true, "cyan": true, "white": true,
	"brightblack": true, "brightred": true, "brightgreen": true, "brightyellow": true,
	"brightblue": true, "brightmagenta": true, "brightcyan": true, "brightwhite": true,
}

// validColour reports whether c is a colour value a theme may hold: #rgb or
// #rrggbb, colourN or colorN (0-255), a tmux colour name, default or
// terminal. Theme colours are spliced into tmux styles and status formats
// (#[fg=...]), which tmux format-expands, so anything else (a ',', ']' or a
// '#(' job) could change the style or run a shell command. They cannot be
// format-escaped instead: "##rrggbb" is not a colour.
func validColour(c string) bool {
	if hexColourRe.MatchString(c) || namedColours[strings.ToLower(c)] {
		return true
	}
	lc := strings.ToLower(c)
	for _, p := range []string{"colour", "color"} {
		if n, ok := strings.CutPrefix(lc, p); ok && n != "" && len(n) <= 3 {
			v, err := strconv.Atoi(n)
			return err == nil && v >= 0 && v <= 255 && strconv.Itoa(v) == n
		}
	}
	return false
}

// Validate checks every colour field: each must be empty (filled by resolve)
// or a validColour. The error names the first bad field by its JSON key.
func (t Theme) Validate() error {
	v := reflect.ValueOf(t)
	for i := range v.NumField() {
		f := v.Type().Field(i)
		key, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if key == "name" || f.Type.Kind() != reflect.String {
			continue
		}
		if c := v.Field(i).String(); c != "" && !validColour(c) {
			return fmt.Errorf("theme %q: %s: %q is not a colour (want #rgb, #rrggbb, colourN, a tmux colour name, default or terminal)", t.Name, key, c)
		}
	}
	return nil
}

//go:embed builtin/*.json
var builtinFS embed.FS

var (
	loadOnce sync.Once
	builtins map[string]Theme
	// generation counts theme set loads, so Current's cache never outlives
	// the set it was resolved from.
	generation atomic.Uint64
	// loadErrs holds why themes were rejected by the last load.
	loadErrs []error
)

// LoadErrors returns why theme files were rejected (bad JSON is skipped
// silently, as before; a bad colour is reported here and in the log). A
// rejected theme is not available, so selecting it falls back to the
// default theme.
func LoadErrors() []error {
	themes()
	return slices.Clone(loadErrs)
}

// defaultTheme is the fallback when no theme is configured or matched.
const defaultTheme = "catppuccin-mocha"

// loadThemes initialises the builtins map by parsing embedded JSON files, then
// overlays any user-defined themes found in ~/.config/agentctl/themes/*.json.
// User themes take precedence on name collision.
func loadThemes() {
	generation.Add(1)
	builtins = make(map[string]Theme)
	loadErrs = nil
	add := func(src string, t Theme) {
		if err := t.Validate(); err != nil {
			err = fmt.Errorf("rejecting theme file %s: %w", src, err)
			loadErrs = append(loadErrs, err)
			logging.Log("theme: %v", err)
			return
		}
		t.resolve()
		builtins[t.Name] = t
	}

	entries, err := builtinFS.ReadDir("builtin")
	if err == nil {
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
				continue
			}
			data, err := builtinFS.ReadFile("builtin/" + e.Name())
			if err != nil {
				continue
			}
			var t Theme
			if err := json.Unmarshal(data, &t); err != nil {
				continue
			}
			if t.Name == "" {
				t.Name = strings.TrimSuffix(e.Name(), ".json")
			}
			add("builtin/"+e.Name(), t)
		}
	}

	// Overlay user-defined themes.
	globalDir, err := config.GlobalDir()
	if err == nil {
		userDir := filepath.Join(globalDir, "themes")
		files, err := os.ReadDir(userDir)
		if err == nil {
			for _, f := range files {
				if f.IsDir() || !strings.HasSuffix(f.Name(), ".json") {
					continue
				}
				data, err := os.ReadFile(filepath.Join(userDir, f.Name()))
				if err != nil {
					continue
				}
				var t Theme
				if err := json.Unmarshal(data, &t); err != nil {
					continue
				}
				if t.Name == "" {
					t.Name = strings.TrimSuffix(f.Name(), ".json")
				}
				add(filepath.Join(userDir, f.Name()), t)
			}
		}
	}
}

func themes() map[string]Theme {
	loadOnce.Do(loadThemes)
	return builtins
}

// current caches Current's answer. Current runs on every chrome bar frame and
// every hub render, and config.Load reads and parses both config files, so
// the theme is resolved again only when a config layer's identity (size,
// mtime, inode) or the loaded theme set changes.
var current struct {
	mu    sync.Mutex
	key   string
	theme Theme
}

// Current returns the active theme based on the global config.
// Falls back to catppuccin-mocha if the configured theme is unknown or unset.
// A config edit takes effect on the next call.
func Current() Theme {
	all := themes()
	key := configKey()
	current.mu.Lock()
	if current.key == key {
		t := current.theme
		current.mu.Unlock()
		return t
	}
	current.mu.Unlock()

	t := pick(all, config.Load().Theme)
	current.mu.Lock()
	current.key, current.theme = key, t
	current.mu.Unlock()
	return t
}

// pick returns the named theme, else the default, else any theme.
func pick(all map[string]Theme, name string) Theme {
	if t, ok := all[name]; ok {
		return t
	}
	if t, ok := all[defaultTheme]; ok {
		return t
	}
	// Last-resort: return first available theme.
	for _, t := range all {
		return t
	}
	return Theme{Name: defaultTheme}
}

// configKey fingerprints the config layers and the loaded theme set. A
// missing file is part of the key too, so creating it is noticed.
func configKey() string {
	var sb strings.Builder
	sb.WriteString(strconv.FormatUint(generation.Load(), 10))
	for _, p := range config.LayerPaths() {
		sb.WriteByte('|')
		sb.WriteString(p)
		fi, err := os.Stat(p)
		if err != nil {
			sb.WriteString(":-")
			continue
		}
		sb.WriteByte(':')
		sb.WriteString(strconv.FormatInt(fi.Size(), 10))
		sb.WriteByte(':')
		sb.WriteString(strconv.FormatInt(fi.ModTime().UnixNano(), 10))
		if st, ok := fi.Sys().(*syscall.Stat_t); ok {
			sb.WriteByte(':')
			sb.WriteString(strconv.FormatUint(uint64(st.Ino), 10)) //nolint:unconvert // differs per OS
		}
	}
	return sb.String()
}

// ByName returns the theme with the given name and whether it was found.
func ByName(name string) (Theme, bool) {
	t, ok := themes()[name]
	return t, ok
}

// Names returns a sorted list of all available theme names (built-ins + user themes).
func Names() []string {
	all := themes()
	names := make([]string, 0, len(all))
	for name := range all {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}
