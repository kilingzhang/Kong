//go:build darwin && !ios

package wsfsmount

import (
	"maps"
	"strings"
	"sync"
	"time"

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
	// corrected holds the state of the host each file was last brought in step
	// with. A file that is not here has to be corrected on the next report.
	corrected map[string]fskitCorrected
}

// fskitCorrected is what the kernel holds of a file since it was corrected.
type fskitCorrected struct {
	size          int64
	modTimeUnixMs int64
	at            time.Time
}

// fskitSameTimeSpan is how long after a correction a second change of the file
// may still carry the same date. Some file systems count in steps of 2 seconds.
const fskitSameTimeSpan = 3 * time.Second

// inStep reports whether the kernel already holds this state of a file, so
// that a report about it asks for nothing. A host reports every missed change
// at once after a break in the connection, and most files are as they were.
func (k *fskitKinds) inStep(virtualPath string, st kongproto.WSFSStat) bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	was, ok := k.corrected[virtualPath]
	return ok && was.size == st.Size && was.modTimeUnixMs == st.ModTimeUnixMs && time.Since(was.at) > fskitSameTimeSpan
}

// setInStep remembers the state a file was corrected to.
func (k *fskitKinds) setInStep(virtualPath string, st kongproto.WSFSStat) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.corrected == nil || len(k.corrected) >= fskitKindLimit {
		k.corrected = make(map[string]fskitCorrected)
	}
	k.corrected[virtualPath] = fskitCorrected{st.Size, st.ModTimeUnixMs, time.Now()}
}

// outOfStep makes sure that the next report about a file corrects it.
func (k *fskitKinds) outOfStep(virtualPath string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	delete(k.corrected, virtualPath)
}

// told takes note of a state of a file the kernel heard of outside a correction.
func (k *fskitKinds) told(virtualPath string, st kongproto.WSFSStat) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if was, ok := k.corrected[virtualPath]; ok && (was.size != st.Size || was.modTimeUnixMs != st.ModTimeUnixMs) {
		delete(k.corrected, virtualPath)
	}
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
	delete(k.corrected, virtualPath)
	if kind == kongproto.WSFSKindDir {
		maps.DeleteFunc(k.byPath, func(path, _ string) bool { return strings.HasPrefix(path, virtualPath+"/") })
		maps.DeleteFunc(k.corrected, func(path string, _ fskitCorrected) bool { return strings.HasPrefix(path, virtualPath+"/") })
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
