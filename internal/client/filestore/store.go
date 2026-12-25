// Package filestore keeps on this device's disk what arrived of the files of
// other computers, part by part, also of files that never arrived whole. What
// is here is not asked for again as long as the file is the same version.
package filestore

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	// writeDownAfter is how long the note of what is here waits for more to
	// arrive. An app that is killed loses that much.
	writeDownAfter = time.Second
	// tidyEach is how much arrives between two looks at the limits.
	tidyEach      = 64 << 20
	tidyEachFiles = 500
	// strayAge is when data that no note speaks of was left behind.
	strayAge = time.Hour
	// usedStep is how exactly the last use is known.
	usedStep = time.Minute

	noteExt = ".json"
	dataExt = ".data"
)

// Limits are how much a Store keeps. What was used longest ago goes first.
type Limits struct {
	Bytes int64
	Files int
}

// Key names a file, or something made from one, on one computer.
type Key struct {
	Node, Path string
	// Form names what was made from the file, "" for the file itself.
	Form string
}

func (k Key) name() string {
	sum := sha256.Sum256([]byte(k.Node + "\x00" + k.Path + "\x00" + k.Form))
	return fmt.Sprintf("%x", sum[:16])
}

// Store keeps files in a folder of its own.
type Store struct {
	dir string

	mu      sync.Mutex
	limits  Limits
	entries map[string]*entry
	arrived int64 // bytes and files since the last tidying
	files   int

	// disk is held while an entry comes to the disk or goes from it, so that
	// the note or content of an older version never replaces a newer one's.
	disk  sync.Mutex
	after func(time.Duration, func())
}

// note is what the disk says of an entry.
type note struct {
	Tag  string
	Size int64
	// Data is the name of the file with the content.
	Data  string
	Parts []Part
	Meta  json.RawMessage `json:",omitempty"`
	// Stamp is the caller's own mark of the version (Store.Complete).
	Stamp string `json:",omitempty"`
}

// entry is one version of a file. The Store's mu guards it.
type entry struct {
	note
	name    string
	used    time.Time
	gone    bool // another version took its place, or it had to go
	waiting bool // for its note to be written
}

// New returns a store in dir, which it makes once something arrives.
func New(dir string, limits Limits) *Store {
	return &Store{
		dir: dir, limits: limits, entries: map[string]*entry{},
		after: func(d time.Duration, f func()) { time.AfterFunc(d, f) },
	}
}

// look returns what there is of key, nil for nothing.
func (s *Store) look(key Key) *entry {
	name := key.name()
	s.mu.Lock()
	e := s.entries[name]
	s.mu.Unlock()
	if e == nil {
		raw, err := os.ReadFile(filepath.Join(s.dir, name+noteExt))
		if err != nil {
			return nil
		}
		read := &entry{name: name}
		if json.Unmarshal(raw, &read.note) != nil || read.Tag == "" || read.Data != filepath.Base(read.Data) {
			return nil
		}
		s.mu.Lock()
		if e = s.entries[name]; e == nil {
			e = read
			s.entries[name] = e
		}
		s.mu.Unlock()
	}
	s.use(e)
	return e
}

// use remembers that e was needed now.
func (s *Store) use(e *entry) {
	now := time.Now()
	s.mu.Lock()
	known := now.Sub(e.used) < usedStep
	if !known {
		e.used = now
	}
	s.mu.Unlock()
	if !known {
		_ = os.Chtimes(filepath.Join(s.dir, e.name+noteExt), now, now)
	}
}

// open opens the content of e. It fails when somebody emptied the folder.
func (s *Store) open(e *entry) (*os.File, error) {
	s.mu.Lock()
	var end int64
	if len(e.Parts) > 0 {
		end = e.Parts[len(e.Parts)-1].To
	}
	path := filepath.Join(s.dir, e.Data)
	s.mu.Unlock()
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	if info, err := f.Stat(); err != nil || info.Size() < end {
		_ = f.Close()
		return nil, errors.New("filestore: the content is cut short")
	}
	return f, nil
}

// forget drops e and its content.
func (s *Store) forget(e *entry) {
	s.disk.Lock()
	defer s.disk.Unlock()
	s.drop(e)
}

// drop is forget for a caller that holds disk.
func (s *Store) drop(e *entry) {
	s.mu.Lock()
	if e.gone {
		s.mu.Unlock()
		return
	}
	e.gone = true
	if s.entries[e.name] == e {
		delete(s.entries, e.name)
	}
	data := e.Data
	s.mu.Unlock()
	_ = os.Remove(filepath.Join(s.dir, e.name+noteExt))
	// A system that does not delete open files leaves it to Tidy.
	_ = os.Remove(filepath.Join(s.dir, data))
}

// writer puts what arrives of one version in its place.
type writer struct {
	s  *Store
	e  *entry
	f  *os.File
	at int64
}

// writer makes room for the version tag of key, whose whole content is size
// long, from at on. Another version of it goes. It returns nil where there is
// no room: nothing depends on something being kept.
func (s *Store) writer(key Key, tag string, size, at int64) *writer {
	s.disk.Lock()
	defer s.disk.Unlock()
	if e := s.look(key); e != nil {
		if e.Tag == tag && e.Size == size {
			// Content that somebody deleted must not come back with holes.
			if f, err := os.OpenFile(filepath.Join(s.dir, e.Data), os.O_WRONLY, 0); err == nil {
				return &writer{s: s, e: e, f: f, at: at}
			}
		}
		s.drop(e)
	}
	mark, name := sha256.Sum256([]byte(tag)), key.name()
	e := &entry{name: name, used: time.Now(), note: note{
		Tag: tag, Size: size, Data: fmt.Sprintf("%s-%x%s", name, mark[:6], extOf(key.Path)),
	}}
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return nil
	}
	f, err := os.OpenFile(filepath.Join(s.dir, e.Data), os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return nil
	}
	allowHoles(f)
	s.mu.Lock()
	s.entries[name] = e
	s.files++
	s.mu.Unlock()
	s.changed(e)
	return &writer{s: s, e: e, f: f, at: at}
}

// Write keeps p and never fails: what cannot be kept is asked for again.
func (w *writer) Write(p []byte) (int, error) {
	if w == nil || w.f == nil || len(p) == 0 {
		return len(p), nil
	}
	n := int64(len(p))
	w.s.mu.Lock()
	stop := w.e.gone || w.at+n > w.e.Size || held(w.e.Parts)+n > w.s.limits.Bytes/2
	w.s.mu.Unlock()
	if !stop {
		_, err := w.f.WriteAt(p, w.at)
		stop = err != nil
	}
	if stop {
		w.close()
		return len(p), nil
	}
	w.s.mu.Lock()
	w.e.Parts = with(w.e.Parts, Part{w.at, w.at + n})
	w.s.arrived += n
	w.s.mu.Unlock()
	w.at += n
	w.s.changed(w.e)
	return len(p), nil
}

func (w *writer) close() {
	if w != nil && w.f != nil {
		_ = w.f.Close()
		w.f = nil
	}
}

// changed has the note of e written soon.
func (s *Store) changed(e *entry) {
	s.mu.Lock()
	first := !e.waiting
	e.waiting = true
	s.mu.Unlock()
	if first {
		s.after(writeDownAfter, func() { s.writeDown(e) })
	}
}

// writeDown writes the note of e. The content is on the disk before the note
// says so, whatever happens to the computer in between.
func (s *Store) writeDown(e *entry) {
	s.mu.Lock()
	e.waiting = false
	now := e.note
	now.Parts = slices.Clone(e.Parts)
	s.mu.Unlock()
	if raw, err := json.Marshal(now); err == nil && s.settle(now.Data) == nil {
		s.disk.Lock()
		s.mu.Lock()
		gone := e.gone
		s.mu.Unlock()
		path := filepath.Join(s.dir, e.name+noteExt)
		if !gone && os.WriteFile(path+".new", raw, 0o600) == nil {
			_ = os.Rename(path+".new", path)
		}
		s.disk.Unlock()
	}

	s.mu.Lock()
	due := s.arrived >= min(tidyEach, max(s.limits.Bytes/4, 1)) || s.files >= tidyEachFiles
	if due {
		s.arrived, s.files = 0, 0
	}
	s.mu.Unlock()
	if due {
		s.Tidy()
	}
}

// settle waits until the content data is on the disk.
func (s *Store) settle(data string) error {
	f, err := os.OpenFile(filepath.Join(s.dir, data), os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	return errors.Join(f.Sync(), f.Close())
}

// Flush writes down at once what arrived.
func (s *Store) Flush() {
	s.mu.Lock()
	var due []*entry
	for _, e := range s.entries {
		if e.waiting {
			due = append(due, e)
		}
	}
	s.mu.Unlock()
	for _, e := range due {
		s.writeDown(e)
	}
}

// SetLimits changes how much s keeps. Tidy deletes what is too much then.
func (s *Store) SetLimits(limits Limits) {
	s.mu.Lock()
	s.limits = limits
	s.mu.Unlock()
}

// Used is how many bytes s keeps.
func (s *Store) Used() (total int64) {
	found, _ := os.ReadDir(s.dir)
	for _, k := range s.notes(found) {
		total += k.held
	}
	return total
}

// Clear deletes everything s keeps.
func (s *Store) Clear() {
	s.disk.Lock()
	defer s.disk.Unlock()
	s.mu.Lock()
	all := slices.Collect(maps.Values(s.entries))
	s.mu.Unlock()
	for _, e := range all {
		s.drop(e)
	}
	// Nothing new comes to the folder while disk is held.
	found, _ := os.ReadDir(s.dir)
	for _, file := range found {
		_ = os.Remove(filepath.Join(s.dir, file.Name()))
	}
}

// kept is what a note on the disk says.
type kept struct {
	name string
	note note
	used time.Time
	held int64
}

// notes reads the notes among the files found in the folder.
func (s *Store) notes(found []os.DirEntry) (all []kept) {
	for _, file := range found {
		name, isNote := strings.CutSuffix(file.Name(), noteExt)
		if !isNote {
			continue
		}
		k := kept{name: name}
		info, err := file.Info()
		raw, readErr := os.ReadFile(filepath.Join(s.dir, file.Name()))
		if err != nil || readErr != nil || json.Unmarshal(raw, &k.note) != nil {
			continue
		}
		k.used, k.held = info.ModTime(), held(k.note.Parts)
		all = append(all, k)
	}
	return all
}

// Tidy deletes what was used longest ago beyond the limits, and data that no
// note speaks of.
func (s *Store) Tidy() {
	found, err := os.ReadDir(s.dir)
	if err != nil {
		return
	}
	spoken := map[string]bool{}
	s.mu.Lock()
	limits := s.limits
	for _, e := range s.entries {
		spoken[e.Data] = true
	}
	s.mu.Unlock()
	all := s.notes(found)
	var total int64
	for _, k := range all {
		spoken[k.note.Data] = true
		total += k.held
	}
	for _, file := range found {
		if strings.HasSuffix(file.Name(), noteExt) || spoken[file.Name()] {
			continue
		}
		if info, err := file.Info(); err == nil && !info.IsDir() && time.Since(info.ModTime()) > strayAge {
			_ = os.Remove(filepath.Join(s.dir, file.Name()))
		}
	}
	slices.SortFunc(all, func(a, b kept) int { return a.used.Compare(b.used) })
	for left := len(all); len(all) > 0 && (total > limits.Bytes || left > limits.Files); left-- {
		old := all[0]
		all = all[1:]
		total -= old.held
		s.mu.Lock()
		e := s.entries[old.name]
		s.mu.Unlock()
		if e == nil {
			e = &entry{name: old.name, note: old.note}
		}
		s.forget(e)
	}
}

// extOf is the ending that the copy of path gets: players and viewers of the
// system go by it.
func extOf(path string) string {
	ext := strings.ToLower(filepath.Ext(strings.TrimSpace(path)))
	if len(ext) < 2 || len(ext) > 10 || ext == noteExt {
		return dataExt
	}
	for _, ch := range ext[1:] {
		if (ch < 'a' || ch > 'z') && (ch < '0' || ch > '9') {
			return dataExt
		}
	}
	return ext
}

// with is parts, in order and apart from each other, with one more.
func with(parts []Part, more Part) []Part {
	i, _ := slices.BinarySearchFunc(parts, more.From, func(p Part, from int64) int {
		if p.To < from {
			return -1
		}
		return 1
	})
	j := i
	for ; j < len(parts) && parts[j].From <= more.To; j++ {
		more.From, more.To = min(more.From, parts[j].From), max(more.To, parts[j].To)
	}
	return slices.Replace(parts, i, j, more)
}

func held(parts []Part) (n int64) {
	for _, p := range parts {
		n += p.To - p.From
	}
	return n
}

// missing is what parts lack between from and to. A part shorter than bridge
// between two gaps counts as missing, since asking twice takes longer.
func missing(parts []Part, from, to, bridge int64) (gaps []Part) {
	at := from
	for _, p := range parts {
		if p.To <= at {
			continue
		}
		if p.From >= to {
			break
		}
		if p.From > at {
			gaps = append(gaps, Part{at, p.From})
		}
		at = p.To
	}
	if at < to {
		gaps = append(gaps, Part{at, to})
	}
	joined := gaps[:0]
	for _, gap := range gaps {
		if last := len(joined) - 1; last >= 0 && gap.From-joined[last].To < bridge {
			joined[last].To = gap.To
			continue
		}
		joined = append(joined, gap)
	}
	return joined
}
