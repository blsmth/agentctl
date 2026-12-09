package artifacts

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestEdit(t *testing.T) {
	long := strings.Repeat("é", MaxTitleRunes+1)
	tests := []struct {
		name               string
		title, description *string
		wantTitle, wantSlg string
		wantDesc           string
		wantErr            string
	}{
		{name: "nil fields change nothing", wantTitle: "R", wantSlg: "r", wantDesc: "orig"},
		{name: "title trimmed", title: new("  Q3 report  "), wantTitle: "Q3 report", wantSlg: "q3-report", wantDesc: "orig"},
		{name: "description only", description: new(" line one\nline two "), wantTitle: "R", wantSlg: "r", wantDesc: "line one\nline two"},
		{name: "description cleared", description: new(""), wantTitle: "R", wantSlg: "r"},
		{name: "both", title: new("New"), description: new("d"), wantTitle: "New", wantSlg: "new", wantDesc: "d"},
		{name: "empty title", title: new("   "), wantErr: "title is empty"},
		{name: "long title", title: &long, wantErr: "title exceeds"},
		{name: "newline in title", title: new("a\nb"), wantErr: "title contains a control character"},
		{name: "tab in description", description: new("a\tb"), wantErr: "description contains a control character"},
		{name: "long description", description: new(strings.Repeat("x", MaxDescriptionRunes+1)), wantErr: "description exceeds"},
		{name: "invalid utf-8", title: new("a\xffb"), wantErr: "not valid UTF-8"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newStore(t)
			m, err := s.Add(AddOptions{Source: Source{Path: write(t, t.TempDir()+"/r.md", "# R\n")}, Description: "orig"})
			if err != nil {
				t.Fatal(err)
			}
			got, err := s.Edit(m.ID, tt.title, tt.description)
			if tt.wantErr != "" {
				if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("err = %v, want ErrInvalid with %q", err, tt.wantErr)
				}
				if stored, _ := s.Get(m.ID); stored.Title != m.Title || stored.Description != m.Description {
					t.Errorf("rejected edit was stored: %+v", stored)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			stored, err := s.Get(m.ID)
			if err != nil {
				t.Fatal(err)
			}
			for _, x := range []Meta{got, stored} {
				if x.Title != tt.wantTitle || x.Slug != tt.wantSlg || x.Description != tt.wantDesc {
					t.Errorf("meta = title %q slug %q desc %q", x.Title, x.Slug, x.Description)
				}
				if !x.Updated.Equal(m.Updated) || len(x.Revs) != 1 {
					t.Errorf("edit changed retention: updated %v revs %d", x.Updated, len(x.Revs))
				}
			}
		})
	}
}

func TestEditUnknownAndBadID(t *testing.T) {
	s := newStore(t)
	addOne(t, s)
	for _, id := range []string{"aaaaaaaaaa", "../x", ""} {
		if _, err := s.Edit(id, new("x"), nil); !errors.Is(err, ErrNotFound) {
			t.Errorf("Edit(%q) = %v, want ErrNotFound", id, err)
		}
	}
}

func TestEditKeepsUpdatedAndTouchesStamp(t *testing.T) {
	now := time.Date(2026, 11, 23, 12, 0, 0, 0, time.UTC)
	dir := filepath.Join(t.TempDir(), "artifacts")
	s := &Store{Dir: func() (string, error) { return dir, nil }, Now: func() time.Time { return now }}
	m := addOne(t, s)
	now = now.Add(48 * time.Hour)
	stamp := filepath.Join(dir, changesDirName, "stamp")
	if err := os.Remove(stamp); err != nil {
		t.Fatal(err)
	}
	got, err := s.Edit(m.ID, new("Renamed"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if !got.Updated.Equal(m.Updated) {
		t.Errorf("Updated = %v, want %v", got.Updated, m.Updated)
	}
	if _, err := os.Stat(stamp); err != nil {
		t.Errorf("edit did not touch the stamp: %v", err)
	}
	// Retention still counts from the last revision, not the rename.
	pruned, err := s.Prune(24*time.Hour, true)
	if err != nil || len(pruned) != 1 {
		t.Errorf("prune after rename = %v %v", pruned, err)
	}
}

// Edit and Pin both rewrite meta.json under the store lock: neither loses
// the other's change.
func TestEditConcurrentWithPin(t *testing.T) {
	s := newStore(t)
	m := addOne(t, s)
	const n = 20
	var wg sync.WaitGroup
	wg.Go(func() {
		for i := range n {
			if _, err := s.Edit(m.ID, nil, new(fmt.Sprint("d", i))); err != nil {
				t.Error(err)
			}
		}
	})
	wg.Go(func() {
		for i := range n {
			if _, err := s.Pin(m.ID, i%2 == 0); err != nil {
				t.Error(err)
			}
		}
		if _, err := s.Pin(m.ID, true); err != nil {
			t.Error(err)
		}
	})
	wg.Wait()
	got, err := s.Get(m.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !got.Pinned || got.Description != fmt.Sprint("d", n-1) {
		t.Errorf("lost an update: pinned %v description %q", got.Pinned, got.Description)
	}
}
