//go:build !ios && !android

package wsfs

import (
	"errors"
	"io/fs"
	"os"
	"slices"
	"sync"
)

// maxReadOnlyCreated bounds the files a lease remembers for writesReadOnly.
const maxReadOnlyCreated = 256

// readOnlyCreated holds the files the agent runner created without permission
// to write, oldest first. The program that creates such a file may write to it
// until it closes it, which is how Git stores an object. Here every write opens
// the file anew and would be refused.
type readOnlyCreated struct {
	mu    sync.Mutex
	paths []string
}

func (r *readOnlyCreated) add(path string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if slices.Contains(r.paths, path) {
		return
	}
	if len(r.paths) >= maxReadOnlyCreated {
		r.paths = slices.Delete(r.paths, 0, 1)
	}
	r.paths = append(r.paths, path)
}

// forget ends the exception for a file whose permissions were changed: from
// then on they say who may write to it.
func (r *readOnlyCreated) forget(path string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if i := slices.Index(r.paths, path); i >= 0 {
		r.paths = slices.Delete(r.paths, i, i+1)
	}
}

// moved follows a file to its new name. Whatever had that name is gone.
func (r *readOnlyCreated) moved(from, to string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if i := slices.Index(r.paths, to); i >= 0 {
		r.paths = slices.Delete(r.paths, i, i+1)
	}
	if i := slices.Index(r.paths, from); i >= 0 {
		r.paths[i] = to
	}
}

// openForWrite opens the target of a write. A read-only file that the runner
// created itself is opened as well.
func (l *Lease) openForWrite(t resolvedTarget, flags int, perm fs.FileMode) (*os.File, error) {
	f, err := t.openFile(flags, perm)
	if err == nil {
		if flags&os.O_CREATE != 0 && perm&0o200 == 0 {
			l.readOnly.add(t.absHostPath)
		}
		return f, nil
	}
	if !errors.Is(err, fs.ErrPermission) {
		return nil, err
	}
	// One request at a time: another one could take the permission away
	// again before this one has opened the file.
	l.readOnly.mu.Lock()
	defer l.readOnly.mu.Unlock()
	info, statErr := lstatTarget(t)
	if statErr != nil || !info.Mode().IsRegular() || info.Mode()&0o200 != 0 || !slices.Contains(l.readOnly.paths, t.absHostPath) {
		return nil, err
	}
	own := info.Mode().Perm()
	if chmodErr := t.chmod(own | 0o200); chmodErr != nil {
		return nil, err
	}
	defer func() { _ = t.chmod(own) }()
	return t.openFile(flags, perm)
}

func (t resolvedTarget) openFile(flags int, perm fs.FileMode) (*os.File, error) {
	if t.isWildcard {
		return os.OpenFile(t.absHostPath, flags, perm)
	}
	return t.root.OpenFile(t.rel, flags, perm)
}

func (t resolvedTarget) chmod(perm fs.FileMode) error {
	if t.isWildcard {
		return os.Chmod(t.absHostPath, perm)
	}
	return t.root.Chmod(t.rel, perm)
}
