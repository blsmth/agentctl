package windowstate

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func pruneFixture(t *testing.T) (runtimeDir, dir string) {
	t.Helper()
	runtimeDir = t.TempDir()
	dir = filepath.Join(runtimeDir, "windows")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return runtimeDir, dir
}

func touch(t *testing.T, path, data string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

func TestPruneSidecars(t *testing.T) {
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	old := now.Add(-2 * TombstoneTTL).Format(time.RFC3339Nano)
	fresh := now.Add(-TombstoneTTL / 2).Format(time.RFC3339Nano)
	rt, dir := pruneFixture(t)

	touch(t, filepath.Join(dir, "@1.json.lock"), "") // orphan lock
	touch(t, filepath.Join(dir, "@1.gone"), old)     // expired tombstone
	touch(t, filepath.Join(dir, "@2.json"), "{}")    // live record
	touch(t, filepath.Join(dir, "@2.json.lock"), "")
	touch(t, filepath.Join(dir, "@3.json.lock"), "") // orphan lock, fresh tombstone
	touch(t, filepath.Join(dir, "@3.gone"), fresh)
	touch(t, filepath.Join(dir, "@4.gone"), old) // tombstone alone
	touch(t, filepath.Join(dir, "@5.gone"), fresh)
	touch(t, filepath.Join(dir, "@6.json.lock"), "") // held
	held, err := os.OpenFile(filepath.Join(dir, "@6.json.lock"), os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close() //nolint:errcheck
	if err := syscall.Flock(int(held.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "victim")
	touch(t, target, "x")
	if err := os.Symlink(target, filepath.Join(dir, "@7.json.lock")); err != nil {
		t.Fatal(err)
	}

	res := PruneSidecars(rt, now)

	for path, want := range map[string]bool{
		"@1.json.lock": false, "@1.gone": false,
		"@2.json": true, "@2.json.lock": true,
		"@3.json.lock": false, "@3.gone": true,
		"@4.gone": false, "@5.gone": true,
		"@6.json.lock": true,
		"@7.json.lock": true,
	} {
		if got := exists(filepath.Join(dir, path)); got != want {
			t.Errorf("%s exists = %v, want %v", path, got, want)
		}
	}
	if !exists(target) {
		t.Error("symlink target removed")
	}
	if res.Locks != 2 || res.Tombstones != 2 {
		t.Errorf("result = %+v, want 2 locks and 2 tombstones", res)
	}
}

// TestLockSurvivesPrune: a writer waiting on a lock that prune unlinks must
// retry on the new file, not run holding an orphan.
func TestLockSurvivesPrune(t *testing.T) {
	rt, dir := pruneFixture(t)
	s := store{root: rt, dir: dir}
	lockPath := filepath.Join(dir, "@9.json.lock")
	touch(t, lockPath, "")

	f, err := os.OpenFile(lockPath, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close() //nolint:errcheck
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	got := make(chan func(), 1)
	go func() {
		unlock, err := s.lockWindow("@9")
		if err != nil {
			t.Error(err)
			got <- func() {}
			return
		}
		got <- unlock
	}()
	// Unlink while the waiter is (about to be) blocked on the old inode.
	if err := os.Remove(lockPath); err != nil {
		t.Fatal(err)
	}
	syscall.Flock(int(f.Fd()), syscall.LOCK_UN) //nolint:errcheck
	unlock := <-got
	defer unlock()
	if !exists(lockPath) {
		t.Error("waiter holds an orphaned lock: path is gone")
	}
}
