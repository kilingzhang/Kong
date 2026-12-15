//go:build darwin && !ios

package wsfsmount

import (
	"maps"
	"strings"
	"sync"

	"kong/internal/kongproto"
)

// fskitKindLimit bounds the paths a mount remembers. At the limit it drops the
// files, and the folders only when they alone are too many.
const fskitKindLimit = 1 << 16

// fskitKindMissing stands for a name the kernel was told does not exist.
const fskitKindMissing = "missing"

// fskitKinds holds what the kernel was told about each path, which is what it
// goes on believing. A path that is not here needs no correction, unless the
// list had to drop some.
type fskitKinds struct {
	mu      sync.Mutex
	byPath  map[string]string
	dropped bool
}

// of returns what the kernel takes a path for, or nothing for a path it never
// asked about. Without sure it may have asked all the same.
func (k *fskitKinds) of(virtualPath string) (kind string, sure bool) {
	k.mu.Lock()
	defer k.mu.Unlock()
	kind = k.byPath[virtualPath]
	return kind, kind != "" || !k.dropped
}

// note remembers an answer to the kernel. The first one about a name counts: the
// kernel does not change its mind about what it knows, only about what is
// missing.
func (k *fskitKinds) note(virtualPath, kind string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if known := k.byPath[virtualPath]; known == "" || known == fskitKindMissing {
		k.setLocked(virtualPath, kind)
	}
}

// created remembers what a program made of a path.
func (k *fskitKinds) created(virtualPath, kind string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.dropLocked(virtualPath)
	k.setLocked(virtualPath, kind)
}

func (k *fskitKinds) setLocked(virtualPath, kind string) {
	if k.byPath == nil {
		k.byPath = make(map[string]string)
	}
	if len(k.byPath) >= fskitKindLimit {
		k.dropped = true
		maps.DeleteFunc(k.byPath, func(_, kind string) bool { return kind != kongproto.WSFSKindDir })
		if len(k.byPath) >= fskitKindLimit {
			clear(k.byPath)
		}
	}
	k.byPath[virtualPath] = kind
}

// moved follows a path, and everything below it, to its new name.
func (k *fskitKinds) moved(from, to string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	kind := k.byPath[from]
	below := make(map[string]string)
	if kind == kongproto.WSFSKindDir {
		for path, kind := range k.byPath {
			if rest, ok := strings.CutPrefix(path, from+"/"); ok && kind != fskitKindMissing {
				below[to+"/"+rest] = kind
			}
		}
	}
	k.dropLocked(from)
	k.dropLocked(to)
	if kind != "" {
		k.setLocked(to, kind)
	}
	for path, kind := range below {
		k.setLocked(path, kind)
	}
}

// drop follows the kernel in forgetting a path and everything below it.
func (k *fskitKinds) drop(virtualPath string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.dropLocked(virtualPath)
}

func (k *fskitKinds) dropLocked(virtualPath string) {
	kind := k.byPath[virtualPath]
	delete(k.byPath, virtualPath)
	if kind == kongproto.WSFSKindDir {
		maps.DeleteFunc(k.byPath, func(path, _ string) bool { return strings.HasPrefix(path, virtualPath+"/") })
	}
}

// dropMissing forgets that a name is missing.
func (k *fskitKinds) dropMissing(virtualPath string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.byPath[virtualPath] == fskitKindMissing {
		delete(k.byPath, virtualPath)
	}
}

// missing lists the names the kernel holds to be missing.
func (k *fskitKinds) missing() (names []string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	for virtualPath, kind := range k.byPath {
		if kind == fskitKindMissing {
			names = append(names, virtualPath)
		}
	}
	return names
}
