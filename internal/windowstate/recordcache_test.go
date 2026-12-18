package windowstate

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
	"time"
)

// cacheFixture returns a cache over a temp windows dir whose clock is pinned
// well after base, so records stamped at base are past racyWindow.
func cacheFixture(t *testing.T) (*RecordCache, string, *time.Time) {
	t.Helper()
	dir := t.TempDir()
	clock := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	c := NewRecordCache()
	c.now = func() time.Time { return clock }
	return c, dir, &clock
}

// writeAt writes body to path by rename-over (a new inode, like the real
// writer) or in place, then sets its mtime.
func writeAt(t *testing.T, path, body string, mtime time.Time, inPlace bool) {
	t.Helper()
	if inPlace {
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_TRUNC, 0)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.WriteString(body); err != nil {
			t.Fatal(err)
		}
		f.Close() //nolint:errcheck
	} else {
		if err := os.WriteFile(path+".tmp", []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(path+".tmp", path); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chtimes(path, mtime, mtime); err != nil {
		t.Fatal(err)
	}
}

func TestRecordCacheReparsesOnlyChanges(t *testing.T) {
	c, dir, clock := cacheFixture(t)
	old := clock.Add(-time.Hour)
	p := filepath.Join(dir, "@1.json")
	writeAt(t, p, `{"state":"idle"}`, old, false)
	writeAt(t, filepath.Join(dir, "@2.json"), `{"state":"working"}`, old, false)

	first := c.Scan(dir)
	if len(first) != 2 || c.parses.Load() != 2 {
		t.Fatalf("first scan: %d records, %d parses", len(first), c.parses.Load())
	}
	if got := c.Scan(dir); got["@1"].Gen != first["@1"].Gen || c.parses.Load() != 2 {
		t.Fatalf("unchanged scan parsed (%d parses)", c.parses.Load())
	}
	if r, err := c.Read(p); err != nil || r.Gen != first["@1"].Gen || c.parses.Load() != 2 {
		t.Fatalf("unchanged Read: %v, gen %d, %d parses", err, r.Gen, c.parses.Load())
	}
	if c.AllFrom(dir)["@2"].State != "working" || c.parses.Load() != 2 {
		t.Fatal("AllFrom parsed an unchanged record")
	}

	for _, tt := range []struct {
		name, body string
		mtime      time.Duration // from old
		inPlace    bool
	}{
		{"size", `{"state":"blocked"}`, 0, true},
		{"mtime", `{"state":"done!!!"}`, time.Second, true},
		{"inode", `{"state":"done???"}`, time.Second, false}, // same size and mtime as before
	} {
		t.Run(tt.name, func(t *testing.T) {
			before := c.parses.Load()
			gen := c.Scan(dir)["@1"].Gen
			writeAt(t, p, tt.body, old.Add(tt.mtime), tt.inPlace)
			r, err := c.Read(p)
			if err != nil {
				t.Fatal(err)
			}
			if r.Gen == gen || c.parses.Load() != before+1 {
				t.Fatalf("not re-parsed: gen %d -> %d, parses %d -> %d", gen, r.Gen, before, c.parses.Load())
			}
			if want := tt.body[10 : len(tt.body)-2]; r.State.State != want {
				t.Fatalf("state = %q, want %q", r.State.State, want)
			}
		})
	}
}

// A rewrite of the same size onto the same inode within one mtime tick keeps
// the stat identical: inside racyWindow the cache compares bytes.
func TestRecordCacheRacyRewrite(t *testing.T) {
	c, dir, clock := cacheFixture(t)
	p := filepath.Join(dir, "@1.json")
	m := clock.Add(-time.Second) // recent: within racyWindow of the check
	writeAt(t, p, `{"state":"idle"}`, m, false)
	if c.Scan(dir)["@1"].State.State != "idle" {
		t.Fatal("first scan")
	}
	writeAt(t, p, `{"state":"busy"}`, m, true)
	if got := c.Scan(dir)["@1"].State.State; got != "busy" {
		t.Fatalf("racy rewrite missed: state %q", got)
	}
	// Re-checked bytes that match keep the parse.
	parses := c.parses.Load()
	*clock = clock.Add(time.Minute)
	c.Scan(dir)
	c.Scan(dir)
	if c.parses.Load() != parses {
		t.Fatal("unchanged racy record re-parsed")
	}
}

func TestRecordCacheEvicts(t *testing.T) {
	c, dir, clock := cacheFixture(t)
	old := clock.Add(-time.Hour)
	p := filepath.Join(dir, "@1.json")
	writeAt(t, p, `{"state":"idle"}`, old, false)
	writeAt(t, filepath.Join(dir, "@2.json"), `{"state":"idle"}`, old, false)
	c.Scan(dir)

	t.Run("deleted file", func(t *testing.T) {
		if err := os.Remove(p); err != nil {
			t.Fatal(err)
		}
		if _, ok := c.Scan(dir)["@1"]; ok {
			t.Fatal("deleted record still returned")
		}
		if _, ok := c.dirs[dir].entries["@1.json"]; ok {
			t.Fatal("deleted record still cached")
		}
		if _, err := c.Read(p); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("Read of deleted = %v", err)
		}
	})
	t.Run("deleted dir", func(t *testing.T) {
		if err := os.RemoveAll(dir); err != nil {
			t.Fatal(err)
		}
		if got := c.Scan(dir); len(got) != 0 {
			t.Fatalf("scan of deleted dir = %v", got)
		}
		if _, ok := c.dirs[dir]; ok {
			t.Fatal("deleted dir still cached")
		}
	})
	t.Run("idle dir", func(t *testing.T) {
		other := t.TempDir()
		c.Scan(other)
		*clock = clock.Add(dirIdleTTL + 2*time.Minute)
		c.Scan(t.TempDir())
		if _, ok := c.dirs[other]; ok {
			t.Fatal("idle dir not swept")
		}
	})
}

func TestRecordCacheFailures(t *testing.T) {
	c, dir, clock := cacheFixture(t)
	old := clock.Add(-time.Hour)
	p := filepath.Join(dir, "@1.json")

	writeAt(t, p, `{"state":`, old, false) // half-written
	if _, ok := c.Scan(dir)["@1"]; ok {
		t.Fatal("unparseable record returned")
	}
	if _, err := c.Read(p); err == nil {
		t.Fatal("Read of unparseable record succeeded")
	}
	writeAt(t, p, `{"state":"idle"}`, old, false)
	if c.Scan(dir)["@1"].State.State != "idle" {
		t.Fatal("record not read after it became valid")
	}

	if os.Geteuid() != 0 {
		writeAt(t, p, `{"state":"blocked"}`, old.Add(time.Second), false)
		if err := os.Chmod(p, 0); err != nil {
			t.Fatal(err)
		}
		if _, ok := c.Scan(dir)["@1"]; ok {
			t.Fatal("unreadable record returned")
		}
		if _, err := c.Read(p); err == nil {
			t.Fatal("Read of unreadable record succeeded")
		}
	}

	target := filepath.Join(t.TempDir(), "x.json")
	writeAt(t, target, `{"state":"idle"}`, old, false)
	if err := os.Symlink(target, filepath.Join(dir, "@9.json")); err != nil {
		t.Fatal(err)
	}
	if _, ok := c.Scan(dir)["@9"]; ok {
		t.Fatal("symlinked record followed")
	}
	if _, err := c.Read(filepath.Join(dir, "@9.json")); err == nil {
		t.Fatal("Read followed a symlinked record")
	}
}

func TestRecordCacheReturnsCopies(t *testing.T) {
	c, dir, clock := cacheFixture(t)
	writeAt(t, filepath.Join(dir, "@1.json"),
		`{"state":"idle","active_subagents":{"a":"2026-12-18T00:00:00Z"},"remote_parent":{"window":"@5"},`+
			`"pending_verdict":{"pr":7},"review":{"pr":8}}`,
		clock.Add(-time.Hour), false)
	got := c.Scan(dir)["@1"].State
	if got.PendingVerdict == nil || got.Review == nil {
		t.Fatalf("fixture did not parse: %+v", got)
	}
	got.ActiveSubagents["b"] = time.Time{}
	got.RemoteParent.Window = "@6"
	got.PendingVerdict.Alerted = true // what markAttentionAlerted does
	got.Review.PR = 9
	again := c.Scan(dir)["@1"].State
	if len(again.ActiveSubagents) != 1 || again.RemoteParent.Window != "@5" ||
		again.PendingVerdict.Alerted || again.Review.PR != 8 {
		t.Fatalf("caller's change reached the cache: %+v", again)
	}
}

// TestShareSafeCoversReferenceFields fails when WindowState grows a map,
// slice or pointer field shareSafe does not copy, or a pointee that holds
// one itself (copyPtr copies one level).
func TestShareSafeCoversReferenceFields(t *testing.T) {
	var ws WindowState
	v := reflect.ValueOf(&ws).Elem()
	for i := range v.NumField() {
		f, sf := v.Field(i), v.Type().Field(i)
		if !sf.IsExported() {
			continue
		}
		switch f.Kind() {
		case reflect.Map:
			f.Set(reflect.MakeMap(f.Type()))
		case reflect.Slice:
			f.Set(reflect.MakeSlice(f.Type(), 1, 1))
		case reflect.Pointer:
			f.Set(reflect.New(f.Type().Elem()))
			el := f.Type().Elem()
			for j := range el.NumField() {
				switch el.Field(j).Type.Kind() {
				case reflect.Map, reflect.Slice, reflect.Pointer:
					t.Errorf("%s.%s is a reference: copyPtr would share it", sf.Name, el.Field(j).Name)
				}
			}
		}
	}
	cp := reflect.ValueOf(ws.shareSafe())
	for i := range v.NumField() {
		f, sf := v.Field(i), v.Type().Field(i)
		switch f.Kind() {
		case reflect.Map, reflect.Slice, reflect.Pointer:
			if sf.IsExported() && f.Pointer() == cp.Field(i).Pointer() {
				t.Errorf("shareSafe shares %s with the cache", sf.Name)
			}
		}
	}
}

// Run with -race: scans and reads of one dir from many goroutines while a
// writer renames records over.
func TestRecordCacheConcurrent(t *testing.T) {
	c := NewRecordCache()
	dir := t.TempDir()
	for i := range 5 {
		writeAt(t, filepath.Join(dir, fmt.Sprintf("@%d.json", i)), `{"state":"idle"}`, time.Now(), false)
	}
	var writer, readers sync.WaitGroup
	stop := make(chan struct{})
	writer.Go(func() {
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			default:
			}
			p := filepath.Join(dir, fmt.Sprintf("@%d.json", i%5))
			body := fmt.Sprintf(`{"state":"s%d"}`, i)
			if err := os.WriteFile(p+".tmp", []byte(body), 0o600); err == nil {
				os.Rename(p+".tmp", p) //nolint:errcheck
			}
		}
	})
	for g := range 8 {
		readers.Go(func() {
			for range 200 {
				if g%2 == 0 {
					for _, r := range c.Scan(dir) {
						_ = r.State.State
					}
				} else {
					c.Read(filepath.Join(dir, "@1.json")) //nolint:errcheck
				}
			}
		})
	}
	readers.Wait()
	close(stop)
	writer.Wait()
	if got := c.Scan(dir); len(got) != 5 {
		t.Fatalf("records = %d, want 5", len(got))
	}
}
