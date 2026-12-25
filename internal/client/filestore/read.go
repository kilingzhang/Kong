package filestore

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"

	"kong/internal/kongrpc"
)

// askThrough is how much that is here is asked for once more, rather than
// asking twice for what lies on either side of it.
const askThrough = 32 << 10

// Fetch reads a file, or a part of it, from its computer, as
// kongrpc.Client.ReadNodeFile does.
type Fetch func(ctx context.Context, ask kongrpc.FileAsk, dst io.Writer) (kongrpc.FileSent, error)

// Skipper is a reader that only wants a file to be here. It is told how much
// is, in place of getting that.
type Skipper interface{ Skip(n int64) error }

// errOtherVersion says that what is here is of no use any more.
var errOtherVersion = errors.New("filestore: another version")

// Read writes the part of the file that ask names to dst: what is here from
// the disk, and the rest from fetch, which it keeps. The file's computer always
// says first that the file still is this version, in the same request that
// brings what is missing. Only a caller that names the version it wants gets
// what is here without that.
func (s *Store) Read(ctx context.Context, key Key, ask kongrpc.FileAsk, dst io.Writer, fetch Fetch) (kongrpc.FileSent, error) {
	e := s.look(key)
	if e == nil || ask.Known == e.Tag || ask.Version != "" && ask.Version != e.Tag {
		return s.fetchNew(ctx, key, ask, dst, fetch)
	}
	sent, err := s.readKept(ctx, key, e, ask, dst, fetch)
	if !errors.Is(err, errOtherVersion) {
		return sent, err
	}
	s.forget(e)
	return s.fetchNew(ctx, key, ask, dst, fetch)
}

// fetchNew reads from fetch alone, and keeps what comes.
func (s *Store) fetchNew(ctx context.Context, key Key, ask kongrpc.FileAsk, dst io.Writer, fetch Fetch) (kongrpc.FileSent, error) {
	var w *writer
	begin := ask.Begin
	ask.Begin = func(sent kongrpc.FileSent) error {
		if sent.Tag != "" && sent.Size >= 0 {
			w = s.writer(key, sent.Tag, sent.Size, min(ask.From, sent.Size))
		}
		if begin != nil {
			return begin(sent)
		}
		return nil
	}
	defer func() { w.close() }()
	return fetch(ctx, ask, writeFunc(func(p []byte) (int, error) {
		_, _ = w.Write(p)
		return dst.Write(p)
	}))
}

type writeFunc func(p []byte) (int, error)

func (f writeFunc) Write(p []byte) (int, error) { return f(p) }

func (s *Store) readKept(ctx context.Context, key Key, e *entry, ask kongrpc.FileAsk, dst io.Writer, fetch Fetch) (kongrpc.FileSent, error) {
	f, err := s.open(e)
	if err != nil {
		return kongrpc.FileSent{}, errOtherVersion
	}
	defer f.Close()
	s.mu.Lock()
	sent := kongrpc.FileSent{Tag: e.Tag, Size: e.Size}
	at := min(ask.From, sent.Size)
	to := sent.Size
	if ask.First > 0 {
		to = min(to, at+ask.First)
	}
	gaps := missing(e.Parts, at, to, askThrough)
	s.mu.Unlock()

	if len(gaps) == 0 && ask.Version == "" {
		same := ask
		same.Known = sent.Tag
		if got, err := s.fetchNew(ctx, key, same, dst, fetch); err != nil || !got.Unchanged {
			return got, err
		}
	}
	begun := false
	begin := func() error {
		if begun || ask.Begin == nil {
			begun = true
			return nil
		}
		begun = true
		return ask.Begin(sent)
	}
	fromDisk := func(upTo int64) error {
		n := upTo - at
		if n <= 0 {
			return nil
		}
		at = upTo
		if fill, ok := dst.(Skipper); ok {
			sent.Written += n
			return fill.Skip(n)
		}
		wrote, err := io.Copy(dst, io.NewSectionReader(f, upTo-n, n))
		sent.Written += wrote
		if err == nil && wrote < n {
			err = io.ErrUnexpectedEOF
		}
		return err
	}
	for _, gap := range gaps {
		w := s.writer(key, sent.Tag, sent.Size, gap.From)
		got, err := fetch(ctx, kongrpc.FileAsk{
			Node: ask.Node, Path: ask.Path, From: gap.From, First: gap.To - gap.From, Version: sent.Tag,
			Begin: func(got kongrpc.FileSent) error {
				if got.Tag != sent.Tag || got.Size != sent.Size {
					return errOtherVersion
				}
				if err := begin(); err != nil {
					return err
				}
				return fromDisk(gap.From)
			},
		}, writeFunc(func(p []byte) (int, error) {
			_, _ = w.Write(p)
			return dst.Write(p)
		}))
		w.close()
		sent.Written += got.Written
		switch {
		case !begun && ask.Version == "" && (errors.Is(err, kongrpc.ErrFileChanged) || errors.Is(err, kongrpc.ErrOnlyWhole)):
			return kongrpc.FileSent{}, errOtherVersion
		case err != nil && begun && errors.Is(err, errOtherVersion):
			return sent, kongrpc.ErrFileChanged
		case err != nil:
			return sent, err
		case got.Written < gap.To-gap.From:
			return sent, io.ErrUnexpectedEOF
		}
		at = gap.To
	}
	if err := begin(); err != nil {
		return sent, err
	}
	return sent, fromDisk(to)
}

// Part is the bytes of a file from From up to To.
type Part struct{ From, To int64 }

// Held returns the parts of a file that are here, in order. It never waits for the disk, and knows only of what was used since the
// app started (Look).
func (s *Store) Held(key Key) []Part {
	name := key.name()
	s.mu.Lock()
	defer s.mu.Unlock()
	if e := s.entries[name]; e != nil {
		return slices.Clone(e.Parts)
	}
	return nil
}

// Look has Held know of key.
func (s *Store) Look(key Key) { s.look(key) }

// Complete returns the path of the whole content of key, "" while some of it
// is missing. A stamp stands for the version that the caller knows of: with
// mark, this version gets it, and else only a version that has it counts.
func (s *Store) Complete(key Key, stamp string, mark bool) string {
	e := s.look(key)
	if e == nil {
		return ""
	}
	s.mu.Lock()
	whole := held(e.Parts) == e.Size && (mark || e.Stamp == stamp)
	marked := whole && e.Stamp != stamp
	if marked {
		e.Stamp = stamp
	}
	s.mu.Unlock()
	if !whole {
		return ""
	}
	f, err := s.open(e)
	if err != nil {
		s.forget(e)
		return ""
	}
	_ = f.Close()
	if marked {
		s.changed(e)
	}
	return filepath.Join(s.dir, e.Data)
}

// Keep keeps something small that arrived whole, with what else there is to
// say about it.
func (s *Store) Keep(key Key, tag string, meta any, content []byte) {
	raw, err := json.Marshal(meta)
	if tag == "" || err != nil {
		return
	}
	w := s.writer(key, tag, int64(len(content)), 0)
	if w == nil {
		return
	}
	defer w.close()
	s.mu.Lock()
	w.e.Meta = raw
	s.mu.Unlock()
	_, _ = w.Write(content)
	s.changed(w.e)
}

// Kept returns what Keep kept, and its tag, "" for nothing.
func (s *Store) Kept(key Key, meta any) (tag string, content []byte) {
	e := s.look(key)
	if e == nil {
		return "", nil
	}
	s.mu.Lock()
	tag, size, raw, whole := e.Tag, e.Size, bytes.Clone(e.Meta), held(e.Parts) == e.Size
	path := filepath.Join(s.dir, e.Data)
	s.mu.Unlock()
	if !whole {
		return "", nil
	}
	content, err := os.ReadFile(path)
	if err != nil || int64(len(content)) != size || meta != nil && len(raw) > 0 && json.Unmarshal(raw, meta) != nil {
		s.forget(e)
		return "", nil
	}
	return tag, content
}
