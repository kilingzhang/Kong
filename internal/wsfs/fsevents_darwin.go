//go:build darwin && !ios

package wsfs

import (
	"errors"
	"fmt"
	"os"
	"sync"
	"sync/atomic"
	"syscall"
	"unsafe"

	"github.com/ebitengine/purego"
)

// The system's own record of the changes in a whole folder tree, called
// FSEvents. It needs no file handle for what is in the tree, however large that
// is.

const (
	fseMustScanSubDirs = 0x1
	fseUserDropped     = 0x2
	fseKernelDropped   = 0x4
	fseRootChanged     = 0x20
	fseCreated         = 0x100
	fseRemoved         = 0x200
	fseRenamed         = 0x800
	fseModified        = 0x1000

	fseCreateNoDefer    = 0x2
	fseCreateWatchRoot  = 0x4
	fseCreateFileEvents = 0x10

	fseSinceNow     = ^uint64(0)
	cfStringUTF8    = 0x08000100
	fseStreamDelay  = 0.01
	fseContextBytes = 5
)

type fseSymbols struct {
	cfString    func(alloc uintptr, text string, encoding uint32) uintptr
	cfArray     func(alloc uintptr, values *uintptr, count int, callbacks uintptr) uintptr
	cfRelease   func(ref uintptr)
	create      func(alloc, callback uintptr, context *[fseContextBytes]uintptr, paths uintptr, since uint64, latency float64, flags uint32) uintptr
	setQueue    func(stream, queue uintptr)
	start       func(stream uintptr) bool
	stop        func(stream uintptr)
	invalidate  func(stream uintptr)
	release     func(stream uintptr)
	newQueue    func(label string, attr uintptr) uintptr
	freeQueue   func(queue uintptr)
	syncOnQueue func(queue, context, work uintptr)
	arrayCalls  uintptr
	callback    uintptr
	nothing     uintptr
}

var loadFSE = sync.OnceValues(func() (*fseSymbols, error) {
	s := &fseSymbols{}
	services, err := purego.Dlopen("/System/Library/Frameworks/CoreServices.framework/CoreServices", purego.RTLD_LAZY|purego.RTLD_GLOBAL)
	if err != nil {
		return nil, err
	}
	system, err := purego.Dlopen("/usr/lib/libSystem.B.dylib", purego.RTLD_LAZY|purego.RTLD_GLOBAL)
	if err != nil {
		return nil, err
	}
	for name, function := range map[string]any{
		"CFStringCreateWithCString":     &s.cfString,
		"CFArrayCreate":                 &s.cfArray,
		"CFRelease":                     &s.cfRelease,
		"FSEventStreamCreate":           &s.create,
		"FSEventStreamSetDispatchQueue": &s.setQueue,
		"FSEventStreamStart":            &s.start,
		"FSEventStreamStop":             &s.stop,
		"FSEventStreamInvalidate":       &s.invalidate,
		"FSEventStreamRelease":          &s.release,
	} {
		symbol, err := purego.Dlsym(services, name)
		if err != nil {
			return nil, fmt.Errorf("load %s: %w", name, err)
		}
		purego.RegisterFunc(function, symbol)
	}
	for name, function := range map[string]any{
		"dispatch_queue_create": &s.newQueue,
		"dispatch_release":      &s.freeQueue,
		"dispatch_sync_f":       &s.syncOnQueue,
	} {
		symbol, err := purego.Dlsym(system, name)
		if err != nil {
			return nil, fmt.Errorf("load %s: %w", name, err)
		}
		purego.RegisterFunc(function, symbol)
	}
	if s.arrayCalls, err = purego.Dlsym(services, "kCFTypeArrayCallBacks"); err != nil {
		return nil, err
	}
	// A callback is never freed, so all streams share one and are told apart by
	// their number.
	s.callback = purego.NewCallback(fseReport)
	s.nothing = purego.NewCallback(func(uintptr) {})
	return s, nil
})

// fseStream reports what changes below some folders until it is closed.
type fseStream struct {
	symbols       *fseSymbols
	stream, queue uintptr
	id            uintptr
	root          string
	report        func(path string, flags uint32)

	// waiting holds what the system reported until it is passed on. The system
	// drops reports when one is not taken within some microseconds.
	mu      sync.Mutex
	waiting []fseChange
	closed  bool
	ready   chan struct{}
	done    chan struct{}
}

type fseChange struct {
	path  string
	flags uint32
}

// maxWaitingChanges bounds what waits to be passed on. What comes on top is told
// as lost.
const maxWaitingChanges = 500000

var (
	fseStreams sync.Map // uintptr to *fseStream
	fseNextID  atomic.Uintptr
)

// fseReport is called by the system, for one stream at a time.
func fseReport(_, info, count uintptr, paths **byte, flags *uint32, _ uintptr) {
	found, ok := fseStreams.Load(info)
	if !ok || count == 0 {
		return
	}
	s := found.(*fseStream)
	names := unsafe.Slice(paths, count)
	s.mu.Lock()
	for i, flag := range unsafe.Slice(flags, count) {
		if len(s.waiting) >= maxWaitingChanges {
			s.waiting = append(s.waiting[:0], fseChange{path: s.root, flags: fseUserDropped})
			break
		}
		s.waiting = append(s.waiting, fseChange{path: cString(names[i]), flags: flag})
	}
	s.mu.Unlock()
	select {
	case s.ready <- struct{}{}:
	default:
	}
}

// passOn hands the reports over in their order, until the stream is closed.
func (s *fseStream) passOn() {
	defer close(s.done)
	for range s.ready {
		s.mu.Lock()
		changes := s.waiting
		s.waiting = nil
		s.mu.Unlock()
		for _, change := range changes {
			s.report(change.path, change.flags)
		}
	}
}

func cString(p *byte) string {
	n := 0
	for *(*byte)(unsafe.Add(unsafe.Pointer(p), n)) != 0 {
		n++
	}
	return string(unsafe.Slice(p, n))
}

// newFSEStream begins to report on the folders. The first one is the project.
func newFSEStream(folders []string, report func(path string, flags uint32)) (*fseStream, error) {
	symbols, err := loadFSE()
	if err != nil {
		return nil, err
	}
	s := &fseStream{
		symbols: symbols, id: fseNextID.Add(1), root: folders[0], report: report,
		ready: make(chan struct{}, 1), done: make(chan struct{}),
	}
	names := make([]uintptr, 0, len(folders))
	for _, folder := range folders {
		name := symbols.cfString(0, folder, cfStringUTF8)
		if name == 0 {
			return nil, fmt.Errorf("the system does not take the path %q", folder)
		}
		defer symbols.cfRelease(name)
		names = append(names, name)
	}
	paths := symbols.cfArray(0, &names[0], len(names), symbols.arrayCalls)
	defer symbols.cfRelease(paths)
	context := [fseContextBytes]uintptr{1: s.id}
	s.stream = symbols.create(0, symbols.callback, &context, paths, fseSinceNow, fseStreamDelay,
		fseCreateNoDefer|fseCreateWatchRoot|fseCreateFileEvents)
	if s.stream == 0 {
		return nil, errors.New("the system does not report changes here")
	}
	s.queue = symbols.newQueue("kong.wsfs.changes", 0)
	go s.passOn()
	fseStreams.Store(s.id, s)
	symbols.setQueue(s.stream, s.queue)
	if !symbols.start(s.stream) {
		s.close()
		return nil, errors.New("the system does not start to report changes")
	}
	return s, nil
}

// close ends the stream. No report comes after it returns.
func (s *fseStream) close() {
	s.mu.Lock()
	again := s.closed
	s.closed = true
	s.mu.Unlock()
	if again {
		return
	}
	s.symbols.stop(s.stream)
	s.symbols.invalidate(s.stream)
	// Waits for a report that is under way.
	s.symbols.syncOnQueue(s.queue, 0, s.symbols.nothing)
	fseStreams.Delete(s.id)
	s.symbols.release(s.stream)
	s.symbols.freeQueue(s.queue)
	close(s.ready)
	<-s.done
}

// realCasePath is the path of a folder as the system itself writes it, which is
// how it names what changed.
func realCasePath(dir string) (string, error) {
	f, err := os.Open(dir)
	if err != nil {
		return "", err
	}
	defer f.Close()
	var buf [1024]byte
	_, _, errno := syscall.Syscall(syscall.SYS_FCNTL, f.Fd(), syscall.F_GETPATH, uintptr(unsafe.Pointer(&buf[0])))
	if errno != 0 {
		return "", errno
	}
	return cString(&buf[0]), nil
}
