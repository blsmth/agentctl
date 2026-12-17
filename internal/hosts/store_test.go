package hosts

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func sampleHost(name string) Host {
	return Host{
		Name:          name,
		URL:           "https://homelab.local:8443",
		ControllerID:  "abc123",
		Token:         "secret-token-value",
		Scopes:        []string{ScopeRead, ScopeAct},
		PairedAt:      time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC),
		RemoteVersion: "v1.2.3",
	}
}

func TestStoreRoundTripAndPerms(t *testing.T) {
	state := t.TempDir()
	s := NewStore(state)
	h := sampleHost("homelab")
	if err := s.Save(h); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(filepath.Join(state, "serve", "hosts", "homelab.json"))
	if err != nil {
		t.Fatal(err)
	}
	if perm := fi.Mode().Perm(); perm != 0o600 {
		t.Errorf("record mode = %04o, want 0600", perm)
	}
	di, err := os.Stat(s.Dir())
	if err != nil {
		t.Fatal(err)
	}
	if perm := di.Mode().Perm(); perm != 0o700 {
		t.Errorf("hosts dir mode = %04o, want 0700", perm)
	}
	got, err := s.Load("homelab")
	if err != nil {
		t.Fatal(err)
	}
	if got.Token != h.Token || got.URL != h.URL || !slices.Equal(got.Scopes, h.Scopes) || !got.PairedAt.Equal(h.PairedAt) {
		t.Errorf("Load = %+v, want %+v", got, h)
	}
	if !s.Exists("homelab") || s.Exists("other") {
		t.Error("Exists is wrong")
	}
	if err := s.Remove("homelab"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Load("homelab"); !errors.Is(err, ErrNotFound) {
		t.Errorf("Load after Remove: err = %v, want ErrNotFound", err)
	}
	if err := s.Remove("homelab"); !errors.Is(err, ErrNotFound) {
		t.Errorf("second Remove: err = %v, want ErrNotFound", err)
	}
}

// TestStoreTightensLooseDir: an existing hosts dir with loose permissions
// is tightened to 0700 on Save.
func TestStoreTightensLooseDir(t *testing.T) {
	s := NewStore(t.TempDir())
	if err := os.MkdirAll(s.Dir(), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := s.Save(sampleHost("homelab")); err != nil {
		t.Fatal(err)
	}
	di, err := os.Stat(s.Dir())
	if err != nil {
		t.Fatal(err)
	}
	if perm := di.Mode().Perm(); perm != 0o700 {
		t.Errorf("hosts dir mode = %04o, want 0700", perm)
	}
}

func TestStoreRefusesUnsafeRecords(t *testing.T) {
	tests := []struct {
		name    string
		prepare func(t *testing.T, s *Store, path string)
		wantErr string
	}{
		{
			name: "group readable",
			prepare: func(t *testing.T, _ *Store, path string) {
				if err := os.Chmod(path, 0o640); err != nil {
					t.Fatal(err)
				}
			},
			wantErr: "readable by others",
		},
		{
			name: "world readable",
			prepare: func(t *testing.T, _ *Store, path string) {
				if err := os.Chmod(path, 0o604); err != nil {
					t.Fatal(err)
				}
			},
			wantErr: "readable by others",
		},
		{
			name: "symlink",
			prepare: func(t *testing.T, _ *Store, path string) {
				target := path + ".real"
				if err := os.Rename(path, target); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(target, path); err != nil {
					t.Fatal(err)
				}
			},
			wantErr: "not a regular file",
		},
		{
			name: "renamed record",
			prepare: func(t *testing.T, _ *Store, path string) {
				data, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				data = []byte(strings.Replace(string(data), `"name": "homelab"`, `"name": "other"`, 1))
				if err := os.WriteFile(path, data, 0o600); err != nil {
					t.Fatal(err)
				}
			},
			wantErr: `names host "other"`,
		},
		{
			name: "no token",
			prepare: func(t *testing.T, _ *Store, path string) {
				data, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				data = []byte(strings.Replace(string(data), `"token": "secret-token-value"`, `"token": ""`, 1))
				if err := os.WriteFile(path, data, 0o600); err != nil {
					t.Fatal(err)
				}
			},
			wantErr: "no controller token",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := NewStore(t.TempDir())
			if err := s.Save(sampleHost("homelab")); err != nil {
				t.Fatal(err)
			}
			tt.prepare(t, s, filepath.Join(s.Dir(), "homelab.json"))
			_, err := s.Load("homelab")
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("Load err = %v, want it to contain %q", err, tt.wantErr)
			}
			if strings.Contains(err.Error(), "secret-token-value") {
				t.Fatalf("error leaks the token: %v", err)
			}
			list, lerr := s.List()
			if len(list) != 0 || lerr == nil {
				t.Errorf("List = %v, %v; want the record left out with an error", list, lerr)
			}
		})
	}
}

func TestStoreListAndNames(t *testing.T) {
	s := NewStore(t.TempDir())
	if list, err := s.List(); err != nil || len(list) != 0 {
		t.Fatalf("List of a missing dir = %v, %v", list, err)
	}
	for _, n := range []string{"zeta", "alpha"} {
		if err := s.Save(sampleHost(n)); err != nil {
			t.Fatal(err)
		}
	}
	// A loose record is reported, the others still listed; stray files are
	// ignored.
	if err := s.Save(sampleHost("loose")); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(s.Dir(), "loose.json"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, stray := range []string{".zeta.json.123.tmp", "notes.txt", "Bad.json"} {
		if err := os.WriteFile(filepath.Join(s.Dir(), stray), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	list, err := s.List()
	if err == nil || !strings.Contains(err.Error(), "loose") {
		t.Errorf("List err = %v, want the loose record reported", err)
	}
	var names []string
	for _, h := range list {
		names = append(names, h.Name)
	}
	if !slices.Equal(names, []string{"alpha", "zeta"}) {
		t.Errorf("List names = %v", names)
	}
	if got := s.Names(); !slices.Equal(got, []string{"alpha", "zeta"}) {
		t.Errorf("Names = %v", got)
	}
	if h, ref, ok := s.ParseRef("alpha:@4"); !ok || h != "alpha" || ref != "@4" {
		t.Errorf("Store.ParseRef = %q %q %v", h, ref, ok)
	}
}

func TestStoreSaveValidates(t *testing.T) {
	s := NewStore(t.TempDir())
	bad := []Host{
		{Name: "local", URL: "https://x", Token: "t", Scopes: []string{"read"}},
		{Name: "ok", URL: "http://x", Token: "t", Scopes: []string{"read"}},
		{Name: "ok", URL: "https://x", Scopes: []string{"read"}},
		{Name: "ok", URL: "https://x", Token: "t"},
		{Name: "ok", URL: "https://x", Token: "t", Scopes: []string{"read"}, CAPEM: "nope"},
	}
	for i, h := range bad {
		if err := s.Save(h); err == nil {
			t.Errorf("case %d: Save(%+v) accepted", i, h)
		}
	}
	if _, err := os.Stat(s.Dir()); err == nil {
		entries, _ := os.ReadDir(s.Dir())
		if len(entries) != 0 {
			t.Errorf("invalid records were written: %v", entries)
		}
	}
}

func TestLastEvent(t *testing.T) {
	state := t.TempDir()
	if _, ok := LastEvent(state, "homelab"); ok {
		t.Fatal("LastEvent without a cache reported ok")
	}
	dir := filepath.Join(state, "hosts", "homelab")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "fleet.json"), []byte(`{"fetched_at":"2026-12-17T10:00:00Z","connected":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	got, ok := LastEvent(state, "homelab")
	if !ok || !got.Equal(time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)) {
		t.Errorf("LastEvent = %v, %v", got, ok)
	}
}
