package artifacts

import (
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Edit limits, in characters (runes).
const (
	// MaxTitleRunes bounds a title set with Edit.
	MaxTitleRunes = 200
	// MaxDescriptionRunes bounds a description set with Edit.
	MaxDescriptionRunes = 2000
)

// ErrInvalid is returned (wrapped) when an edit's input is rejected; the
// message says why and carries no artifact id, so it can be shown as is.
var ErrInvalid = errors.New("invalid artifact edit")

// Edit renames an artifact and/or replaces its description; a nil field is
// left unchanged. The title is trimmed and must be non-empty, at most
// MaxTitleRunes and free of control characters; the slug follows it as it
// does on Update. The description is trimmed, at most MaxDescriptionRunes,
// and may hold newlines but no other control character ("" clears it).
//
// Edit does not touch Updated or add a revision: a rename must not reset an
// artifact's retention. A keyed artifact can be renamed, but the next
// `render --key` run sets the title from its spec again.
func (s *Store) Edit(id string, title, description *string) (Meta, error) {
	var t, d string
	if title != nil {
		t = strings.TrimSpace(*title)
		switch {
		case t == "":
			return Meta{}, fmt.Errorf("%w: title is empty", ErrInvalid)
		case !utf8.ValidString(t):
			return Meta{}, fmt.Errorf("%w: title is not valid UTF-8", ErrInvalid)
		case utf8.RuneCountInString(t) > MaxTitleRunes:
			return Meta{}, fmt.Errorf("%w: title exceeds %d characters", ErrInvalid, MaxTitleRunes)
		case hasControl(t, false):
			return Meta{}, fmt.Errorf("%w: title contains a control character", ErrInvalid)
		}
	}
	if description != nil {
		d = strings.TrimSpace(*description)
		switch {
		case !utf8.ValidString(d):
			return Meta{}, fmt.Errorf("%w: description is not valid UTF-8", ErrInvalid)
		case utf8.RuneCountInString(d) > MaxDescriptionRunes:
			return Meta{}, fmt.Errorf("%w: description exceeds %d characters", ErrInvalid, MaxDescriptionRunes)
		case hasControl(d, true):
			return Meta{}, fmt.Errorf("%w: description contains a control character", ErrInvalid)
		}
	}
	var out Meta
	err := s.modify(id, func(m *Meta) error {
		if title != nil {
			m.Title, m.Slug = t, slugify(t)
		}
		if description != nil {
			m.Description = d
		}
		out = *m
		return nil
	})
	if err != nil {
		return Meta{}, err
	}
	return out, nil
}

// hasControl reports whether s holds a control character (a newline is
// allowed when newline is set).
func hasControl(s string, newline bool) bool {
	for _, r := range s {
		if r == '\n' && newline {
			continue
		}
		if unicode.IsControl(r) {
			return true
		}
	}
	return false
}
