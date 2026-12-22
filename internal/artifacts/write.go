package artifacts

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// AddOptions are the inputs of Add.
type AddOptions struct {
	Source
	Title, Description string
	Kind, Entry        string
	Pin                bool
	// NoNotify asks serve not to push a notification for this artifact.
	NoNotify bool
	Origin   Origin
	// Key is a stable machine-wide handle (see ValidKey); only PutByKey uses it.
	Key string
}

// UpdateOptions are the inputs of Update. The kind and entry are re-inferred
// from the new source (stdin reuses the current entry name).
type UpdateOptions struct {
	Source
	Note, Title string
}

// Add publishes a new artifact with revision 1.
func (s *Store) Add(o AddOptions) (Meta, error) {
	root, err := s.root(true)
	if err != nil {
		return Meta{}, err
	}
	st, err := stage(root, o.Source, o.Kind, o.Entry, "")
	if err != nil {
		return Meta{}, err
	}
	defer func() { _ = os.RemoveAll(st.dir) }() // no-op once renamed
	unlock, err := s.lock(root)
	if err != nil {
		return Meta{}, err
	}
	defer unlock()
	return addLocked(root, st, o, s.now())
}

// addLocked stores a staged revision as a new artifact. The caller holds the
// store lock and owns st.dir cleanup.
func addLocked(root string, st *staged, o AddOptions, now time.Time) (Meta, error) {
	if err := checkCapacity(root, st.size, 0); err != nil {
		return Meta{}, err
	}

	id := NewID()
	for {
		if _, err := os.Lstat(filepath.Join(root, id)); os.IsNotExist(err) {
			break
		}
		id = NewID()
	}
	title := strings.TrimSpace(o.Title)
	if title == "" {
		title = st.title
	}
	m := Meta{
		ID: id, Key: o.Key, Slug: slugify(title), Title: title, Description: o.Description,
		Kind: st.kind, Entry: st.entry, Created: now, Updated: now,
		Revs:   []Revision{{N: 1, Created: now, Size: st.size}},
		Pinned: o.Pin, NoNotify: o.NoNotify,
		ProjectDir: o.Origin.ProjectDir, Project: o.Origin.Project, Agent: o.Origin.Agent,
		WindowID: o.Origin.WindowID, Session: o.Origin.Session, SessionID: o.Origin.SessionID,
		Branch: o.Origin.Branch, Account: o.Origin.Account,
	}
	revDir := filepath.Join(st.dir, "rev")
	if err := os.MkdirAll(revDir, 0o700); err != nil {
		return Meta{}, err
	}
	if err := os.Rename(st.content(), filepath.Join(revDir, "1")); err != nil {
		return Meta{}, fmt.Errorf("storing artifact: %w", err)
	}
	if err := writeMeta(st.dir, m); err != nil {
		return Meta{}, err
	}
	// The artifact becomes visible only here, complete.
	if err := os.Rename(st.dir, filepath.Join(root, id)); err != nil {
		return Meta{}, fmt.Errorf("storing artifact: %w", err)
	}
	touchChanged(root)
	return m, nil
}

// Update adds a revision to an existing artifact, dropping the oldest ones
// beyond MaxRevs.
func (s *Store) Update(id string, o UpdateOptions) (Meta, error) {
	cur, err := s.Get(id)
	if err != nil {
		return Meta{}, err
	}
	root, err := s.root(true)
	if err != nil {
		return Meta{}, err
	}
	st, err := stage(root, o.Source, "", "", cur.Entry)
	if err != nil {
		return Meta{}, err
	}
	defer func() { _ = os.RemoveAll(st.dir) }()
	unlock, err := s.lock(root)
	if err != nil {
		return Meta{}, err
	}
	defer unlock()
	m, err := readMeta(root, id) // re-read: it may have changed or been removed
	if err != nil {
		return Meta{}, err
	}
	return updateLocked(root, m, st, o, s.now())
}

// updateLocked stores a staged revision on m. The caller holds the store lock
// and owns st.dir cleanup.
func updateLocked(root string, m Meta, st *staged, o UpdateOptions, now time.Time) (Meta, error) {
	id := m.ID
	if err := checkCapacity(root, st.size, droppedBytes(m.Revs)); err != nil {
		return Meta{}, err
	}

	adir := filepath.Join(root, id)
	n := m.Latest() + 1
	if orphan := maxRevDir(adir); orphan >= n { // a crash left a rev dir behind
		n = orphan + 1
	}
	if err := os.MkdirAll(filepath.Join(adir, "rev"), 0o700); err != nil {
		return Meta{}, err
	}
	if err := os.Rename(st.content(), filepath.Join(adir, "rev", strconv.Itoa(n))); err != nil {
		return Meta{}, fmt.Errorf("storing revision: %w", err)
	}
	m.Revs = append(m.Revs, Revision{N: n, Created: now, Size: st.size, Note: o.Note})
	for len(m.Revs) > MaxRevs {
		m.Revs = m.Revs[1:]
	}
	m.Kind, m.Entry, m.Updated = st.kind, st.entry, now
	if t := strings.TrimSpace(o.Title); t != "" {
		m.Title, m.Slug = t, slugify(t)
	}
	if err := writeMeta(adir, m); err != nil {
		_ = os.RemoveAll(filepath.Join(adir, "rev", strconv.Itoa(n)))
		return Meta{}, err
	}
	dropUnreferenced(adir, m)
	touchChanged(root)
	return m, nil
}

// keyRE is the shape of an artifact key: a lowercase slug, 1-64 characters.
var keyRE = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)

// ValidKey reports whether key is an acceptable artifact key.
func ValidKey(key string) bool { return keyRE.MatchString(key) }

// CheckKeyProject guards both baseline reads and the locked revision write.
// Display names alone cannot establish ownership, even on legacy records.
func (m Meta) CheckKeyProject(origin Origin) error {
	if !filepath.IsAbs(m.ProjectDir) || !filepath.IsAbs(origin.ProjectDir) {
		return fmt.Errorf("cannot verify project ownership of artifact key %q, choose another key", m.Key)
	}
	if keyProjectDir(m.ProjectDir) != keyProjectDir(origin.ProjectDir) {
		return fmt.Errorf("artifact key %q belongs to another project, choose another key", m.Key)
	}
	return nil
}

// ProjectDir is already the project root. Linked checkouts outside the
// usual .worktrees directory can also have been recorded by their own path.
func keyProjectDir(dir string) string {
	if resolved, err := filepath.EvalSymlinks(dir); err == nil {
		dir = resolved
	}
	git := filepath.Join(dir, ".git")
	if info, err := os.Lstat(git); err != nil || !info.Mode().IsRegular() {
		return filepath.Clean(dir)
	}
	data, err := os.ReadFile(git)
	gitDir, ok := strings.CutPrefix(strings.TrimSpace(string(data)), "gitdir: ")
	if err != nil || !ok || gitDir == "" {
		return dir
	}
	if !filepath.IsAbs(gitDir) {
		gitDir = filepath.Join(dir, gitDir)
	}
	data, err = os.ReadFile(filepath.Join(gitDir, "commondir"))
	if err != nil {
		return dir
	}
	common := strings.TrimSpace(string(data))
	if !filepath.IsAbs(common) {
		common = filepath.Join(gitDir, common)
	}
	if root, err := filepath.EvalSymlinks(common); err == nil && filepath.Base(root) == ".git" {
		return filepath.Dir(root)
	}
	return dir
}

// PutByKey publishes under a stable key: the first call creates the artifact
// from add (honouring its Pin, NoNotify and Description), each same-project call
// adds a revision from upd to the artifact that carries the key and ignores
// those creation-only fields. Keys are unique in the whole store. The lookup
// and the write happen under one lock, so concurrent calls with one key make
// one artifact with several revisions. created reports which path ran.
func (s *Store) PutByKey(key string, add AddOptions, upd UpdateOptions) (m Meta, created bool, err error) {
	if !ValidKey(key) {
		return Meta{}, false, fmt.Errorf("invalid key %q: use 1-64 characters of a-z, 0-9, '.', '_' or '-', starting with a letter or digit", key)
	}
	root, err := s.root(true)
	if err != nil {
		return Meta{}, false, err
	}
	st, err := stage(root, add.Source, add.Kind, add.Entry, "")
	if err != nil {
		return Meta{}, false, err
	}
	defer func() { _ = os.RemoveAll(st.dir) }()
	unlock, err := s.lock(root)
	if err != nil {
		return Meta{}, false, err
	}
	defer unlock()
	all, err := listAll(root)
	if err != nil {
		return Meta{}, false, err
	}
	for _, cur := range all {
		if cur.Key != key {
			continue
		}
		if err := cur.CheckKeyProject(add.Origin); err != nil {
			return Meta{}, false, err
		}
		if cur.Kind != st.kind {
			return Meta{}, false, fmt.Errorf("artifact with key %q is a %s artifact; this publishes %s", key, cur.Kind, st.kind)
		}
		m, err := updateLocked(root, cur, st, upd, s.now())
		return m, false, err
	}
	add.Key = key
	if !filepath.IsAbs(add.Origin.ProjectDir) {
		return Meta{}, false, fmt.Errorf("cannot publish by key without a project directory")
	}
	add.Origin.ProjectDir = keyProjectDir(add.Origin.ProjectDir)
	m, err = addLocked(root, st, add, s.now())
	return m, err == nil, err
}

// droppedBytes is the content size of the revisions an update drops: adding
// one more to revs keeps only the newest MaxRevs.
func droppedBytes(revs []Revision) int64 {
	var n int64
	for i := 0; i < len(revs)+1-MaxRevs && i < len(revs); i++ {
		n += revs[i].Size
	}
	return n
}

// maxRevDir is the highest numeric dir under <adir>/rev (0 when none).
func maxRevDir(adir string) int {
	ents, _ := os.ReadDir(filepath.Join(adir, "rev"))
	max := 0
	for _, e := range ents {
		if n, err := strconv.Atoi(e.Name()); err == nil && n > max {
			max = n
		}
	}
	return max
}

// dropUnreferenced removes rev dirs meta no longer lists (dropped by the cap,
// or left by a crash).
func dropUnreferenced(adir string, m Meta) {
	ents, _ := os.ReadDir(filepath.Join(adir, "rev"))
	for _, e := range ents {
		if n, err := strconv.Atoi(e.Name()); err != nil || !m.HasRev(n) {
			_ = os.RemoveAll(filepath.Join(adir, "rev", e.Name()))
		}
	}
}
