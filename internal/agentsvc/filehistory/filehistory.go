//go:build !ios && !android

// Package filehistory records the files of a worktree before and after each
// turn, so a rollback can take back exactly what the removed turns changed.
//
// The records live in a private Git store below Kong's state directory. The
// project's own repository is only read. See docs/specs/rollback.md 4.5.
package filehistory

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"kong/internal/pathfmt"
)

const (
	journalExt = ".json"
	keepFor    = 30 * 24 * time.Hour
)

// Turn is what one turn did to a worktree. A turn without Before was seen but
// not recorded.
type Turn struct {
	ID        string `json:"id"`
	SessionID string `json:"session_id"`
	TurnID    string `json:"turn_id,omitempty"` // empty until the agent accepted the turn
	Before    string `json:"before,omitempty"`
	After     string `json:"after,omitempty"`
	Head      string `json:"head,omitempty"` // the project's commit when the turn started
	StartedMs int64  `json:"started_ms"`
	EndedMs   int64  `json:"ended_ms,omitempty"`
	// Open means the turn, or work it left running, may still change files.
	Open bool `json:"open,omitempty"`
	// UndoneBy is the restore that took this turn's changes back.
	UndoneBy string `json:"undone_by,omitempty"`
}

// Restore is one file rollback. It stays in the journal until it can no
// longer be reversed.
type Restore struct {
	ID        string   `json:"id"`
	SessionID string   `json:"session_id"`
	Turns     []string `json:"turns"`
	Files     int      `json:"files"`
	From      string   `json:"from"` // the worktree before it
	To        string   `json:"to"`
	// Writing is set while files are being written, and Reversing when they are
	// written back.
	Writing   bool   `json:"writing,omitempty"`
	Reversing bool   `json:"reversing,omitempty"`
	BackFrom  string `json:"back_from,omitempty"`
	BackTo    string `json:"back_to,omitempty"`
}

// Journal is the record of one worktree.
type Journal struct {
	Root     string    `json:"root"`
	Common   string    `json:"common"` // the project's shared Git folder
	Turns    []Turn    `json:"turns,omitempty"`
	Restores []Restore `json:"restores,omitempty"`
	Last     string    `json:"last,omitempty"` // the newest snapshot; the index depends on it
}

// OpenTurn is the turn of a session that may still change files.
func (j *Journal) OpenTurn(sessionID string) *Turn {
	for i := range slices.Backward(j.Turns) {
		if t := &j.Turns[i]; t.Open && t.SessionID == sessionID {
			return t
		}
	}
	return nil
}

// RestoreFor is the newest restore of a session that can still be reversed.
func (j *Journal) RestoreFor(sessionID string) *Restore {
	for i := range slices.Backward(j.Restores) {
		if j.Restores[i].SessionID == sessionID {
			return &j.Restores[i]
		}
	}
	return nil
}

// DropRestore ends the chance to reverse a restore.
func (j *Journal) DropRestore(id string) {
	j.Restores = slices.DeleteFunc(j.Restores, func(r Restore) bool { return r.ID == id })
}

// KeepOnly ends the chance to reverse any other restore of a session.
func (j *Journal) KeepOnly(sessionID, id string) {
	j.Restores = slices.DeleteFunc(j.Restores, func(r Restore) bool { return r.SessionID == sessionID && r.ID != id })
}

// MarkUndone says which restore took the turns back. An empty id says that
// their changes are in the worktree again.
func (j *Journal) MarkUndone(turns []string, id string) {
	for i := range j.Turns {
		if slices.Contains(turns, j.Turns[i].ID) {
			j.Turns[i].UndoneBy = id
		}
	}
}

func (j *Journal) trees() map[string]bool {
	out := map[string]bool{j.Last: true}
	for _, t := range j.Turns {
		out[t.Before], out[t.After] = true, true
	}
	for _, r := range j.Restores {
		out[r.From], out[r.To], out[r.BackFrom], out[r.BackTo] = true, true, true, true
	}
	return out
}

// Store holds the records of every worktree on this computer.
type Store struct {
	dir string

	making    sync.Mutex
	mu        sync.Mutex
	worktrees map[string]*Worktree
}

// Worktree is one recorded worktree. Its methods belong inside Do.
type Worktree struct {
	root, common, store, index, journal, id string

	lock     chan struct{}
	making   *sync.Mutex // held while a repository's store is made
	lockWait time.Duration
	ready    bool
	tooSlow  bool
}

func New(stateDir string) *Store {
	return &Store{dir: filepath.Join(stateDir, "file-history"), worktrees: map[string]*Worktree{}}
}

func shortHash(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:10])
}

// Open finds the records of the linked worktree at root, which is an absolute
// path without symlinks. It fails for a folder that is not a linked worktree.
func (s *Store) Open(ctx context.Context, root string) (*Worktree, error) {
	s.mu.Lock()
	w := s.worktrees[root]
	s.mu.Unlock()
	if w != nil {
		return w, nil
	}
	if st, err := os.Lstat(filepath.Join(root, ".git")); err != nil || st.IsDir() {
		return nil, errors.New("this folder is not a Git worktree")
	}
	common, err := mustGit(ctx, root, nil, "", "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return nil, err
	}
	return s.worktree(root, filepath.Clean(strings.TrimSpace(common))), nil
}

func (s *Store) worktree(root, common string) *Worktree {
	s.mu.Lock()
	defer s.mu.Unlock()
	if w := s.worktrees[root]; w != nil {
		return w
	}
	id := shortHash(root)
	dir := filepath.Join(s.dir, shortHash(common))
	w := &Worktree{root: root, common: common, id: id, lock: make(chan struct{}, 1), making: &s.making, lockWait: 5 * time.Second,
		store: filepath.Join(dir, "files.git"), index: filepath.Join(dir, id+".index"), journal: filepath.Join(dir, id+journalExt)}
	s.worktrees[root] = w
	return w
}

// Do runs f with the worktree's journal and saves the journal when f succeeds.
// Nothing else reads or changes the records meanwhile.
func (w *Worktree) Do(ctx context.Context, f func(j *Journal) error) error {
	select {
	case w.lock <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	defer func() { <-w.lock }()
	j, err := w.load()
	if err != nil {
		return err
	}
	before, _ := json.Marshal(j)
	if err := f(j); err != nil {
		return err
	}
	if after, _ := json.Marshal(j); string(after) == string(before) {
		return nil
	}
	return w.Save(j)
}

func (w *Worktree) load() (*Journal, error) {
	j := &Journal{Root: w.root, Common: w.common}
	raw, err := os.ReadFile(w.journal)
	if errors.Is(err, os.ErrNotExist) {
		return j, nil
	}
	if err == nil {
		err = json.Unmarshal(raw, j)
	}
	return j, err
}

// Save writes the journal now, for a step that a restart has to know about.
func (w *Worktree) Save(j *Journal) error {
	raw, err := json.Marshal(j)
	if err != nil {
		return err
	}
	return pathfmt.WriteFileAtomic(w.journal, raw, 0o600)
}

// Root is the worktree's folder.
func (w *Worktree) Root() string { return w.root }

// Known reports whether the worktree has records.
func (w *Worktree) Known() bool {
	_, err := os.Stat(w.journal)
	return err == nil
}

// All lists the worktrees that have records.
func (s *Store) All() []*Worktree {
	paths, _ := filepath.Glob(filepath.Join(s.dir, "*", "*"+journalExt))
	var out []*Worktree
	for _, path := range paths {
		raw, err := os.ReadFile(path)
		var j Journal
		if err != nil || json.Unmarshal(raw, &j) != nil || j.Root == "" {
			continue
		}
		if w := s.worktree(j.Root, j.Common); w.journal == path {
			out = append(out, w)
		}
	}
	return out
}

// Sweep deletes the records of worktrees that are gone and of turns that are
// too old or belong to a deleted session.
func (s *Store) Sweep(ctx context.Context, now time.Time, sessionExists func(string) bool) {
	stores := map[string]bool{}
	for _, w := range s.All() {
		if ctx.Err() != nil {
			return
		}
		if _, err := os.Stat(filepath.Join(w.root, ".git")); errors.Is(err, os.ErrNotExist) {
			_ = w.Do(ctx, func(*Journal) error {
				w.dropRefs(ctx, nil)
				_ = os.Remove(w.index)
				_ = os.Remove(w.journal)
				return errGone
			})
			stores[w.store] = true
			continue
		}
		_ = w.Do(ctx, func(j *Journal) error {
			j.Restores = slices.DeleteFunc(j.Restores, func(r Restore) bool { return !sessionExists(r.SessionID) })
			// Another session's turn still says that it used the worktree.
			j.Turns = slices.DeleteFunc(j.Turns, func(t Turn) bool {
				return !t.Open && now.Sub(time.UnixMilli(t.StartedMs)) > keepFor
			})
			for i := range j.Turns {
				if !sessionExists(j.Turns[i].SessionID) {
					j.Turns[i].Before, j.Turns[i].After, j.Turns[i].Open = "", "", false
				}
			}
			w.dropRefs(ctx, j.trees())
			return nil
		})
		stores[w.store] = true
	}
	for store := range stores {
		dir := filepath.Dir(store)
		if left, _ := filepath.Glob(filepath.Join(dir, "*"+journalExt)); len(left) == 0 {
			s.mu.Lock()
			for root, w := range s.worktrees {
				if w.store == store {
					delete(s.worktrees, root)
				}
			}
			s.mu.Unlock()
			_ = os.RemoveAll(dir)
			continue
		}
		_, _ = mustGit(ctx, store, []string{"GIT_DIR=" + store}, "", "gc", "--auto", "--quiet")
	}
}

var errGone = errors.New("the worktree is gone")

func (w *Worktree) dropRefs(ctx context.Context, keep map[string]bool) {
	prefix := refRoot + w.id + "/"
	out, err := w.gitStore(ctx, "", "for-each-ref", "--format=%(refname)", prefix)
	if err != nil {
		return
	}
	var del strings.Builder
	for ref := range strings.FieldsSeq(out) {
		if !keep[strings.TrimPrefix(ref, prefix)] {
			del.WriteString("delete " + ref + "\n")
		}
	}
	if del.Len() > 0 {
		_, _ = w.gitStore(ctx, del.String(), "update-ref", "--stdin")
	}
}

// gitStore runs Git on the store alone, also when the worktree is gone.
func (w *Worktree) gitStore(ctx context.Context, stdin string, args ...string) (string, error) {
	return mustGit(ctx, w.store, w.storeEnv(w.index), stdin, args...)
}
