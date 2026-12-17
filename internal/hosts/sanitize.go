package hosts

import (
	"reflect"
	"strings"

	"github.com/charmbracelet/x/ansi"
)

// A host and its agents are untrusted text sources: anything one sends that
// reaches this machine's terminal (a row's label, recap or activity, an
// error message, pane text) could carry escape sequences that retitle the
// window, rewrite the screen or paste into the prompt. Everything the
// laptop prints from a host goes through Clean or CleanText first.

// Clean makes s safe to print on one line: escape sequences (CSI, OSC, DCS,
// and the like) are removed whole, tabs and line breaks become a space, and
// every other C0/C1 control character is dropped.
func Clean(s string) string { return clean(s, false) }

// CleanText is Clean for multi-line text (pane contents): it keeps newlines
// and tabs.
func CleanText(s string) string { return clean(s, true) }

func clean(s string, multiline bool) string {
	if s == "" {
		return s
	}
	s = ansi.Strip(s)
	if !needsClean(s, multiline) {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch {
		case r == '\n' || r == '\t':
			if multiline {
				b.WriteRune(r)
			} else {
				b.WriteByte(' ')
			}
		case r == '\r':
			if !multiline {
				b.WriteByte(' ')
			}
		case r < 0x20, r == 0x7f, r >= 0x80 && r <= 0x9f:
			// dropped
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

func needsClean(s string, multiline bool) bool {
	for _, r := range s {
		switch {
		case r == '\n' || r == '\t':
			if !multiline {
				return true
			}
		case r < 0x20, r == 0x7f, r >= 0x80 && r <= 0x9f:
			return true
		}
	}
	return false
}

// CleanStrings applies Clean to every string reachable from v, which must
// be a non-nil pointer: string fields, slices, arrays, maps' values and
// nested structs. It is how a whole host window is made printable without
// naming each field (a field added later is covered too).
func CleanStrings(v any) {
	rv := reflect.ValueOf(v)
	if rv.Kind() != reflect.Pointer || rv.IsNil() {
		return
	}
	cleanValue(rv.Elem())
}

func cleanValue(v reflect.Value) {
	switch v.Kind() {
	case reflect.String:
		if v.CanSet() {
			v.SetString(Clean(v.String()))
		}
	case reflect.Pointer, reflect.Interface:
		if !v.IsNil() {
			cleanValue(v.Elem())
		}
	case reflect.Struct:
		for i := range v.NumField() {
			if v.Type().Field(i).IsExported() {
				cleanValue(v.Field(i))
			}
		}
	case reflect.Slice, reflect.Array:
		for i := range v.Len() {
			cleanValue(v.Index(i))
		}
	case reflect.Map:
		for _, k := range v.MapKeys() {
			e := reflect.New(v.Type().Elem()).Elem()
			e.Set(v.MapIndex(k))
			cleanValue(e)
			v.SetMapIndex(k, e)
		}
	}
}
