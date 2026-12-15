package artifactkit

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// Cheatsheet is the compact block reference generated from the schema. It is
// inlined into the artifacts SKILL.md (a root-package test keeps it in sync)
// and printed by `agentctl artifact blocks`.
func Cheatsheet() string {
	var b strings.Builder
	b.WriteString("Spec: JSON object. Closed: unknown fields/types are errors. `*` required, `a|b` enum, `[...]` array of objects, `T[]` array of T, `~` supports **bold** `code` [label](url).\n")
	b.WriteString("Types: str (default), num, bool, sn = str/num, cur = ISO code, date = YYYY-MM-DD or RFC 3339, url = http(s), img = path/https/data URI, nums = numbers/null, rows = objects keyed by column. `?` after a type: null ok.\n")
	b.WriteString("top: " + fieldList(topSchema, nil) + "\n")
	b.WriteString("every block: type* (a name below), break_before:bool, " + fieldList(commonFields, nil) + ", emphasis:strong|quiet (strong needs a title; not decisions, section, hero, sources) (span, collapsed, tab: not decisions or section; a hero takes span only)\n")
	skip := append(slices.Clone(commonFields), field{name: "break_before"}, emphasisField)
	for _, typ := range blockOrder {
		b.WriteString(typ + ": " + fieldList(blockSchemas[typ], skip) + "\n")
	}
	return b.String()
}

// BlockHelp describes one block type field by field, or reports the known
// types when typ is not one.
func BlockHelp(typ string) (string, error) {
	schema, ok := blockSchemas[typ]
	if !ok {
		return "", fmt.Errorf("unknown block type %q (one of %s)", typ, strings.Join(blockOrder, ", "))
	}
	var b strings.Builder
	b.WriteString(typ + " block (* = required)\n")
	b.WriteString("  type*: \"" + typ + "\"\n")
	writeFields(&b, orderFields(schema), "  ")
	return b.String(), nil
}

func writeFields(b *strings.Builder, fs []field, indent string) {
	for _, f := range fs {
		req := ""
		if f.req || f.star {
			req = "*"
		}
		if f.reqWith != "" {
			req = " (required with " + f.reqWith + ")"
		}
		fmt.Fprintf(b, "%s%s%s: %s\n", indent, f.name, req, typeDesc(f))
		if f.t == tArr {
			writeFields(b, orderFields(f.of), indent+"  ")
		}
	}
}

// orderFields lists required fields first, keeping schema order otherwise.
func orderFields(fs []field) []field {
	out := slices.Clone(fs)
	slices.SortStableFunc(out, func(a, b field) int {
		switch ra, rb := a.req || a.star, b.req || b.star; {
		case ra && !rb:
			return -1
		case !ra && rb:
			return 1
		}
		return 0
	})
	return out
}

func fieldList(fs []field, skip []field) string {
	var parts []string
	for _, f := range orderFields(fs) {
		if f.hide {
			continue
		}
		if slices.ContainsFunc(skip, func(s field) bool { return s.name == f.name }) {
			continue
		}
		parts = append(parts, short(f))
	}
	return strings.Join(parts, ", ")
}

// short renders one field for the one-line form: name*, name:type, name:a|b,
// name[nested fields].
func short(f field) string {
	s := f.name
	if f.req || f.star {
		s += "*"
	}
	if f.reqWith != "" {
		s += "(req with " + f.reqWith + ")"
	}
	switch f.t {
	case tStr:
		if f.inline {
			s += ":~"
		}
		if f.max > 0 {
			s += ":str<=" + strconv.Itoa(f.max)
		}
	case tArr:
		return s + "[" + fieldList(f.of, nil) + "]"
	case tObj:
		return s + "{" + fieldList(f.of, nil) + "}"
	default:
		s += ":" + typeDesc(f)
		if f.note != "" {
			s += " (" + f.note + ")"
		}
	}
	return s
}

func typeDesc(f field) string {
	var s string
	switch f.t {
	case tStr:
		s = "str"
		if f.inline {
			s = "str~"
		}
	case tStrNum:
		s = "sn"
	case tNum:
		s = "num"
	case tBool:
		s = "bool"
	case tEnum:
		s = strings.Join(f.enum, "|")
	case tCur:
		s = "cur"
	case tURL:
		s = "url"
	case tStrs:
		s = "str[]"
	case tNums:
		s = "nums"
	case tRows:
		s = "rows"
	case tArr:
		s = "array of objects"
	case tISODate:
		s = "date"
	case tImgSrc:
		s = "img"
	case tObj:
		s = "object"
	case tMap:
		s = "object of objects"
	case tPosInt:
		s = "int"
	case tDateTime:
		s = "datetime"
	case tStale:
		s = "36h|7d"
	case tCells:
		s = "cells"
	}
	if f.nul {
		s += "?"
	}
	return s
}

// BlockTypes returns the closed set of block types in reference order.
func BlockTypes() []string { return slices.Clone(blockOrder) }
