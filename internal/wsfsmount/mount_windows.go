//go:build windows && (amd64 || arm64)

package wsfsmount

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows/registry"

	"kong/internal/kongproto"
	"kong/internal/wsfsclient"
)

const (
	statusSuccess             uintptr = 0x00000000
	statusAccessDenied        uintptr = 0xC0000022
	statusObjectNameNotFound  uintptr = 0xC0000034
	statusObjectNameCollision uintptr = 0xC0000035
	statusObjectPathNotFound  uintptr = 0xC000003A
	statusEndOfFile           uintptr = 0xC0000011
	statusDeviceNotReady      uintptr = 0xC00000A3
	statusDirectoryNotEmpty   uintptr = 0xC0000101
	statusNotADirectory       uintptr = 0xC0000103
	statusFileIsADirectory    uintptr = 0xC00000BA
	statusInvalidParameter    uintptr = 0xC000000D
	statusDiskFull            uintptr = 0xC000007F
	statusNotSupported        uintptr = 0xC00000BB

	fileAttrReadOnly          uint32 = 0x00000001
	fileAttrHidden            uint32 = 0x00000002
	fileAttrDirectory         uint32 = 0x00000010
	fileAttrArchive           uint32 = 0x00000020
	fileAttrNotContentIndexed uint32 = 0x00002000

	winFileDirectoryFile uint32 = 0x00000001
	winCleanupDeleteFlag uint32 = 0x00000001

	winfspVolumeParamsSize = 504
	// Byte offsets of the fields Kong sets in FSP_FSCTL_VOLUME_PARAMS.
	// Version, the three sizes and VolumeCreationTime come first, then
	// VolumeSerialNumber, TransactTimeout, IrpTimeout and IrpCapacity,
	// which stay at their defaults of 0.
	winfspVolumeFileInfoTimeoutOff = 32
	winfspVolumeFlagsOff           = 36
	winfspVolumeFileSystemNameOff  = 424
	// FSP_FILE_SYSTEM_INTERFACE has 33 callbacks followed by Reserved[31].
	winfspInterfacePtrs = 33 + 31
)

var (
	winfspMu        sync.Mutex
	winfspDLL       *syscall.LazyDLL
	procFspCreate   *syscall.LazyProc
	procFspSetMount *syscall.LazyProc
	procFspStart    *syscall.LazyProc
	procFspStop     *syscall.LazyProc
	procFspDelete   *syscall.LazyProc
	procFspAddDir   *syscall.LazyProc
	winfspLoadedErr error
)

// winfspDLLName is the WinFsp runtime DLL for this processor.
func winfspDLLName() string {
	if runtime.GOARCH == "arm64" {
		return "winfsp-a64.dll"
	}
	return "winfsp-x64.dll"
}

// winfspInstallDirs returns the directories the WinFsp installer recorded.
// The installer is a 32-bit package, so the 32-bit registry view is checked
// first, which is the one WinFsp's own loader reads.
func winfspInstallDirs() []string {
	var dirs []string
	for _, view := range []uint32{registry.WOW64_32KEY, registry.WOW64_64KEY} {
		key, err := registry.OpenKey(registry.LOCAL_MACHINE, `SOFTWARE\WinFsp`, registry.QUERY_VALUE|view)
		if err != nil {
			continue
		}
		dir, _, err := key.GetStringValue("InstallDir")
		_ = key.Close()
		if dir = strings.TrimSpace(dir); err == nil && dir != "" {
			dirs = append(dirs, dir)
		}
	}
	return dirs
}

// winfspDLLCandidates lists the installed copies of the WinFsp runtime. The
// DLL only works together with the kernel driver that its installer
// registers, so every candidate is an absolute path. A file with the same
// name found through the DLL search path would load without that driver.
func winfspDLLCandidates() []string {
	dllName := winfspDLLName()
	var out []string
	for _, dir := range winfspInstallDirs() {
		out = append(out, filepath.Join(dir, "bin", dllName))
	}
	for _, env := range []string{"ProgramFiles(x86)", "ProgramFiles"} {
		if pf := os.Getenv(env); pf != "" {
			out = append(out, filepath.Join(pf, "WinFsp", "bin", dllName))
		}
	}
	return out
}

func loadWinFsp() error {
	winfspMu.Lock()
	defer winfspMu.Unlock()
	if winfspDLL != nil {
		return winfspLoadedErr
	}
	for _, cand := range winfspDLLCandidates() {
		dll := syscall.NewLazyDLL(cand)
		if err := dll.Load(); err != nil {
			continue
		}
		pCreate := dll.NewProc("FspFileSystemCreate")
		pMount := dll.NewProc("FspFileSystemSetMountPoint")
		pStart := dll.NewProc("FspFileSystemStartDispatcher")
		pStop := dll.NewProc("FspFileSystemStopDispatcher")
		pDel := dll.NewProc("FspFileSystemDelete")
		pAddDir := dll.NewProc("FspFileSystemAddDirInfo")
		if err := pCreate.Find(); err != nil {
			continue
		}
		winfspDLL = dll
		procFspCreate = pCreate
		procFspSetMount = pMount
		procFspStart = pStart
		procFspStop = pStop
		procFspDelete = pDel
		procFspAddDir = pAddDir
		winfspLoadedErr = nil
		return nil
	}
	winfspLoadedErr = fmt.Errorf("WinFsp runtime %s is not installed", winfspDLLName())
	return winfspLoadedErr
}

type windowsWinFspMounter struct {
	stateDir string
}

func newPlatformMounter(stateDir string) Mounter {
	return &windowsWinFspMounter{stateDir: stateDir}
}

func (m *windowsWinFspMounter) CheckAvailable() (bool, string) {
	if err := loadWinFsp(); err != nil {
		return false, kongproto.AttachedWorkspaceStatusWinFspMissing
	}
	return true, kongproto.AttachedWorkspaceStatusReady
}

// isVirtualGitPath matches the .git directory of the workspace, which the
// workspace host presents as a few read-only entries. Its neighbors such as
// .github and .gitignore are ordinary paths.
func isVirtualGitPath(rel string) bool {
	return rel == ".git" || strings.HasPrefix(rel, ".git/")
}

// winFileCtx is one open file, shared by every handle on it. Writes wait in
// wb and go to the workspace host in batches, so the file also remembers
// where they end: Windows is told that size, because one it does not know
// about is cut off when it flushes its own cache.
type winFileCtx struct {
	rel      string
	isDir    bool
	readOnly bool
	wb       *wsfsclient.WriteBuffer

	// id is the file context WinFsp is told, and refs counts the handles
	// whose Open answered this file and are not closed yet. Both are
	// guarded by the file system's ctxMu.
	id   uintptr
	refs int

	mu         sync.Mutex
	pendingEnd int64
}

func newWinFileCtx(client *wsfsclient.Client, rel string, isDir, readOnly bool) *winFileCtx {
	return &winFileCtx{
		rel:      rel,
		isDir:    isDir,
		readOnly: readOnly,
		wb:       client.NewWriteBuffer(rel, false, false, false, nil),
	}
}

// stage keeps one write in the file and records where it ends.
func (fc *winFileCtx) stage(ctx context.Context, client *wsfsclient.Client, offset int64, data []byte) error {
	fc.mu.Lock()
	defer fc.mu.Unlock()
	if err := client.StageWrite(ctx, fc.wb, offset, data); err != nil {
		return err
	}
	fc.pendingEnd = max(fc.pendingEnd, offset+int64(len(data)))
	return nil
}

// flush sends the writes waiting in the file.
func (fc *winFileCtx) flush(ctx context.Context, client *wsfsclient.Client) error {
	fc.mu.Lock()
	defer fc.mu.Unlock()
	if err := client.FlushWriteBuffer(ctx, fc.wb); err != nil {
		return err
	}
	fc.pendingEnd = 0
	return nil
}

// path returns the file's name on the workspace host. It changes when the
// file is renamed, so it is read under the same lock.
func (fc *winFileCtx) path() string {
	fc.mu.Lock()
	defer fc.mu.Unlock()
	return fc.rel
}

// stat returns the file's metadata with a size that covers the writes still
// waiting in the file.
func (fc *winFileCtx) stat(ctx context.Context, client *wsfsclient.Client) (kongproto.WSFSStat, error) {
	fc.mu.Lock()
	st, err := client.Stat(ctx, fc.rel)
	end := fc.pendingEnd
	fc.mu.Unlock()
	if err == nil && end > st.Size {
		st.Size = end
	}
	return st, err
}

var (
	winInstancesMu sync.RWMutex
	//archlint:allow ARCH-GLOBAL-MAP WinFsp C callbacks pass only fsPtr; entries are removed on Unmount
	winInstances = make(map[uintptr]*winFspFS)
)

type winFspFS struct {
	client       *wsfsclient.Client
	att          kongproto.WorkspaceAttachment
	repoName     string
	mountRoot    string
	fsPtr        uintptr
	ifacePtrs    [winfspInterfacePtrs]uintptr
	volumeParams [winfspVolumeParamsSize]byte

	// WinFsp asks for the context of a file node, not of a handle: for as
	// long as a name is open, every Open of it has to answer the context of
	// the first one, and the driver keeps that one however later Opens
	// answer. ctxs holds each context by its number and byPath the context
	// a name has now.
	ctxMu     sync.Mutex
	nextCtxID uintptr
	ctxs      map[uintptr]*winFileCtx
	byPath    map[string]*winFileCtx

	// dirs keeps the last listing of each directory Windows asked for.
	// dirMu guards the map and the usedAt field of its listings.
	dirMu      sync.Mutex
	dirs       map[string]*dirListing
	dirEntries int
}

func newWinFspFS(client *wsfsclient.Client, repoName, mountRoot string) *winFspFS {
	fs := &winFspFS{
		client:    client,
		att:       client.Attachment(),
		repoName:  repoName,
		mountRoot: mountRoot,
		nextCtxID: 1,
		ctxs:      make(map[uintptr]*winFileCtx),
		byPath:    make(map[string]*winFileCtx),
		dirs:      make(map[string]*dirListing),
	}
	fs.initVolumeParams()
	fs.initInterfaceCallbacks()
	return fs
}

func (w *winFspFS) initVolumeParams() {
	b := &w.volumeParams
	binary.LittleEndian.PutUint16(b[0:2], winfspVolumeParamsSize)
	binary.LittleEndian.PutUint16(b[2:4], 4096) // SectorSize
	binary.LittleEndian.PutUint16(b[4:6], 1)    // SectorsPerAllocationUnit
	binary.LittleEndian.PutUint16(b[6:8], 255)  // MaxComponentLength
	binary.LittleEndian.PutUint32(b[winfspVolumeFileInfoTimeoutOff:winfspVolumeFileInfoTimeoutOff+4], 1000)
	// Flags bitfield, one bit per field of FSP_FSCTL_VOLUME_PARAMS:
	// CasePreservedNames is bit 1, UnicodeOnDisk is bit 2 and
	// FlushAndPurgeOnCleanup is bit 14. Without the last one Windows keeps
	// the contents of a closed file in its cache and serves them again on
	// the next open, hiding an edit made on the workspace host.
	flags := uint32(1<<1 | 1<<2 | 1<<14)
	binary.LittleEndian.PutUint32(b[winfspVolumeFlagsOff:winfspVolumeFlagsOff+4], flags)
	// Prefix stays empty for a directory mount. FileSystemName is 16 WCHARs.
	fsName := utf16.Encode([]rune("KongWSFS"))
	for i := 0; i < len(fsName) && i < 15; i++ {
		binary.LittleEndian.PutUint16(b[winfspVolumeFileSystemNameOff+i*2:winfspVolumeFileSystemNameOff+i*2+2], fsName[i])
	}
}

func (m *windowsWinFspMounter) Mount(_ context.Context, client *wsfsclient.Client, repoName string) (*MountHandle, error) {
	if client == nil {
		return nil, wrapUnavailable(kongproto.AttachedWorkspaceStatusWinFspMissing, "wsfs client is nil")
	}
	if ok, st := m.CheckAvailable(); !ok {
		return nil, wrapUnavailable(st, "WinFsp runtime DLL not installed")
	}

	att := client.Attachment()
	baseDir := strings.TrimSpace(m.stateDir)
	if baseDir == "" {
		if localApp := strings.TrimSpace(os.Getenv("LOCALAPPDATA")); localApp != "" {
			baseDir = filepath.Join(localApp, "Kong")
		}
	}
	parentDir, targetPath := mountTargetPath(baseDir, att.AttachmentID, repoName)
	if err := os.MkdirAll(parentDir, 0o700); err != nil {
		return nil, err
	}
	_ = os.RemoveAll(targetPath)

	wfs := newWinFspFS(client, repoName, targetPath)
	devPathPtr, _ := syscall.UTF16PtrFromString("WinFsp.Disk")
	var fsPtr uintptr

	r0, _, _ := procFspCreate.Call(
		uintptr(unsafe.Pointer(devPathPtr)),
		uintptr(unsafe.Pointer(&wfs.volumeParams[0])),
		uintptr(unsafe.Pointer(&wfs.ifacePtrs[0])),
		uintptr(unsafe.Pointer(&fsPtr)),
	)
	if r0 != statusSuccess || fsPtr == 0 {
		_ = os.RemoveAll(parentDir)
		return nil, wrapUnavailable(kongproto.AttachedWorkspaceStatusWinFspMissing, fmt.Sprintf("FspFileSystemCreate failed: 0x%X", r0))
	}
	wfs.fsPtr = fsPtr
	winInstancesMu.Lock()
	winInstances[fsPtr] = wfs
	winInstancesMu.Unlock()

	mpPtr, _ := syscall.UTF16PtrFromString(targetPath)
	if r1, _, _ := procFspSetMount.Call(fsPtr, uintptr(unsafe.Pointer(mpPtr))); r1 != statusSuccess {
		winInstancesMu.Lock()
		delete(winInstances, fsPtr)
		winInstancesMu.Unlock()
		_, _, _ = procFspDelete.Call(fsPtr)
		_ = os.RemoveAll(parentDir)
		return nil, fmt.Errorf("FspFileSystemSetMountPoint(%s) failed: 0x%X", targetPath, r1)
	}
	if r2, _, _ := procFspStart.Call(fsPtr, 0); r2 != statusSuccess {
		winInstancesMu.Lock()
		delete(winInstances, fsPtr)
		winInstancesMu.Unlock()
		_, _, _ = procFspDelete.Call(fsPtr)
		_ = os.RemoveAll(parentDir)
		return nil, fmt.Errorf("FspFileSystemStartDispatcher failed: 0x%X", r2)
	}

	return &MountHandle{
		AttachmentID: att.AttachmentID,
		MountRoot:    targetPath,
		Client:       client,
		unmountFn: func(_ bool) error {
			_, _, _ = procFspStop.Call(fsPtr)
			winInstancesMu.Lock()
			delete(winInstances, fsPtr)
			winInstancesMu.Unlock()
			_, _, _ = procFspDelete.Call(fsPtr)
			_ = os.RemoveAll(parentDir)
			return nil
		},
	}, nil
}

func lookupWinFS(fsPtr uintptr) *winFspFS {
	winInstancesMu.RLock()
	fs := winInstances[fsPtr]
	winInstancesMu.RUnlock()
	return fs
}

// pathKey is the name a file is filed under. Windows matches names without
// regard to case and treats two spellings of a name as the same file.
func pathKey(rel string) string {
	return strings.ToLower(rel)
}

// dirRefreshInterval is how long a directory listing answers Windows before
// the workspace host is asked for the directory again.
const dirRefreshInterval = time.Second

// maxDirListings and maxDirEntries bound the listings kept at once.
const (
	maxDirListings = 1024
	maxDirEntries  = 200_000
)

// dirListing is what a directory held when the workspace host last listed
// it, with the changes made through this mount added since. Windows asks for
// a whole directory again after each change in it, and listing it costs the
// host one stat per entry. Amending the listing keeps making n files in one
// directory from asking for that directory n times.
type dirListing struct {
	mu      sync.Mutex
	usedAt  time.Time
	entries []kongproto.WSFSDirEntry
	// listedAt is when the workspace host last listed the directory.
	listedAt time.Time
	// resized holds the names written since their size and time were last
	// asked for.
	resized map[string]bool
}

// parentAndName splits a path into its directory and its last name.
func parentAndName(rel string) (dir, name string) {
	if i := strings.LastIndexByte(rel, '/'); i >= 0 {
		return rel[:i], rel[i+1:]
	}
	return ".", rel
}

func searchDirEntry(entries []kongproto.WSFSDirEntry, name string) (int, bool) {
	return slices.BinarySearchFunc(entries, name, func(e kongproto.WSFSDirEntry, n string) int {
		return strings.Compare(e.Name, n)
	})
}

// set puts an entry in the listing. The host lists names in strings.Compare
// order, and so does this.
func (l *dirListing) set(ent kongproto.WSFSDirEntry) {
	i, found := searchDirEntry(l.entries, ent.Name)
	if found {
		l.entries[i] = ent
		return
	}
	l.entries = slices.Insert(l.entries, i, ent)
}

func (l *dirListing) delete(name string) {
	i, found := searchDirEntry(l.entries, name)
	if found {
		l.entries = slices.Delete(l.entries, i, i+1)
	}
}

// listing returns the listing of dir. Past maxDirListings the one unused
// the longest is dropped; one that is being read right now is left alone.
func (w *winFspFS) listing(dir string) *dirListing {
	key := pathKey(dir)
	w.dirMu.Lock()
	defer w.dirMu.Unlock()
	l := w.dirs[key]
	if l == nil {
		if len(w.dirs) >= maxDirListings {
			w.trimDirListings()
		}
		l = &dirListing{}
		w.dirs[key] = l
	}
	l.usedAt = time.Now()
	return l
}

// created enters in its directory a name the mount just made.
func (w *winFspFS) created(rel string, st kongproto.WSFSStat) {
	dir, name := parentAndName(rel)
	l := w.listing(dir)
	l.mu.Lock()
	defer l.mu.Unlock()
	l.set(kongproto.WSFSDirEntry{Name: name, Stat: st})
}

// forgetDirs takes a directory and the ones below it out of the listings,
// after the mount removed or renamed them.
func (w *winFspFS) forgetDirs(rel string) {
	prefix := pathKey(rel) + "/"
	w.dirMu.Lock()
	for k := range w.dirs {
		if k == pathKey(rel) || strings.HasPrefix(k, prefix) {
			delete(w.dirs, k)
		}
	}
	w.dirMu.Unlock()
}

// movedDir lets the listings of a directory and of the ones below it follow
// their names, after the mount renamed the directory.
func (w *winFspFS) movedDir(oldRel, newRel string) {
	oldKey := pathKey(oldRel)
	prefix := oldKey + "/"
	newKey := pathKey(newRel)
	w.dirMu.Lock()
	for k, l := range w.dirs {
		if k != oldKey && !strings.HasPrefix(k, prefix) {
			continue
		}
		delete(w.dirs, k)
		w.dirs[newKey+strings.TrimPrefix(k, oldKey)] = l
	}
	w.dirMu.Unlock()
}

// deleted takes out of its directory a name the mount just removed.
func (w *winFspFS) deleted(rel string) {
	dir, name := parentAndName(rel)
	l := w.listing(dir)
	l.mu.Lock()
	defer l.mu.Unlock()
	l.delete(name)
}

// written notes that a file changed, so that its size and time are asked
// for again before its directory is next listed.
func (w *winFspFS) written(rel string) {
	dir, name := parentAndName(rel)
	l := w.listing(dir)
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.listedAt.IsZero() {
		// The first listing of the directory is still to come.
		return
	}
	if l.resized == nil {
		l.resized = make(map[string]bool)
	}
	l.resized[name] = true
}

// withDir hands fn the listing of dir under its lock. The workspace host is
// asked only when its last answer is older than dirRefreshInterval; until
// then the listing carries the changes made through this mount.
func (w *winFspFS) withDir(ctx context.Context, dir string, fn func(entries []kongproto.WSFSDirEntry)) error {
	l := w.listing(dir)
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.listedAt.IsZero() || time.Since(l.listedAt) >= dirRefreshInterval {
		entries, err := w.client.ReaddirPlus(ctx, dir)
		if err != nil {
			return err
		}
		w.dirEntriesResized(len(l.entries), len(entries))
		l.entries = entries
		l.listedAt = time.Now()
	}
	for name := range l.resized {
		delete(l.resized, name)
		i, found := searchDirEntry(l.entries, name)
		if !found {
			continue
		}
		child := name
		if dir != "." {
			child = dir + "/" + name
		}
		if st, err := w.client.Stat(ctx, child); err == nil {
			l.entries[i].Stat = st
		}
	}
	fn(l.entries)
	return nil
}

// readDir lists dir in a slice of its own.
func (w *winFspFS) readDir(ctx context.Context, dir string) ([]kongproto.WSFSDirEntry, error) {
	var out []kongproto.WSFSDirEntry
	err := w.withDir(ctx, dir, func(entries []kongproto.WSFSDirEntry) {
		out = slices.Clone(entries)
	})
	return out, err
}

// dirEntriesResized counts the entries of a listing that was replaced, and
// drops listings when the bounds are exceeded.
func (w *winFspFS) dirEntriesResized(from, to int) {
	w.dirMu.Lock()
	w.dirEntries += to - from
	w.trimDirListings()
	w.dirMu.Unlock()
}

// trimDirListings drops the listings unused the longest until at most
// maxDirListings listings with maxDirEntries entries are left. A listing
// that is being used right now is left alone.
func (w *winFspFS) trimDirListings() {
	type candidate struct {
		key  string
		used time.Time
		size int
	}
	var candidates []candidate
	for k, l := range w.dirs {
		if !l.mu.TryLock() {
			continue
		}
		size := len(l.entries)
		l.mu.Unlock()
		candidates = append(candidates, candidate{key: k, used: l.usedAt, size: size})
	}
	slices.SortFunc(candidates, func(a, b candidate) int { return a.used.Compare(b.used) })
	for _, c := range candidates {
		if w.dirEntries <= maxDirEntries && len(w.dirs) <= maxDirListings {
			break
		}
		delete(w.dirs, c.key)
		w.dirEntries -= c.size
	}
}

// resolveCase spells a path the way the workspace host does. Windows matches
// names without regard to case, and WinFsp hands over the directories of a
// new name in upper case, while the host may tell two spellings of a name
// apart. Each part of the path is looked up in the listing of the directory
// above it; from the first part that has no match on, the spelling WinFsp
// sent is kept, which is what a new name is made with.
func (w *winFspFS) resolveCase(ctx context.Context, rel string) string {
	if rel == "." || rel == "" {
		return rel
	}
	parts := strings.Split(rel, "/")
	dir := "."
	for i, part := range parts {
		found := ""
		err := w.withDir(ctx, dir, func(entries []kongproto.WSFSDirEntry) {
			for _, ent := range entries {
				if strings.EqualFold(ent.Name, part) {
					found = ent.Name
					break
				}
			}
		})
		if err != nil {
			break
		}
		if found == "" {
			break
		}
		parts[i] = found
		if dir == "." {
			dir = found
		} else {
			dir += "/" + found
		}
	}
	return strings.Join(parts, "/")
}

// openFile returns the open file of rel, or nil when the name has none.
func (w *winFspFS) openFile(rel string) *winFileCtx {
	w.ctxMu.Lock()
	fc := w.byPath[pathKey(rel)]
	w.ctxMu.Unlock()
	return fc
}

// flushOpenWrites sends the writes waiting in the file of rel.
func (w *winFspFS) flushOpenWrites(rel string) error {
	fc := w.openFile(rel)
	if fc == nil {
		return nil
	}
	return fc.flush(context.Background(), w.client)
}

// flushAllOpenWrites sends the writes waiting in every open file.
func (w *winFspFS) flushAllOpenWrites() error {
	w.ctxMu.Lock()
	files := make([]*winFileCtx, 0, len(w.ctxs))
	for _, fc := range w.ctxs {
		files = append(files, fc)
	}
	w.ctxMu.Unlock()
	for _, fc := range files {
		if err := fc.flush(context.Background(), w.client); err != nil {
			return err
		}
	}
	return nil
}

// fillFileInfo writes the handle's file information to the FSP_FSCTL_FILE_INFO
// WinFsp asked for. A failed lookup leaves the structure alone.
func (w *winFspFS) fillFileInfo(ctx context.Context, fc *winFileCtx, fileInfoPtr unsafe.Pointer) {
	if fileInfoPtr == nil {
		return
	}
	st, err := fc.stat(ctx, w.client)
	if err != nil {
		return
	}
	fillWinFileInfo(unsafe.Slice((*byte)(fileInfoPtr), 72), st, fc.path() == wsfsclient.VirtualNoIndexFile)
}

func winUTF16ToRel(ptr unsafe.Pointer) string {
	if ptr == nil {
		return "."
	}
	u16 := unsafe.Slice((*uint16)(ptr), 4096)
	n := 0
	for n < len(u16) && u16[n] != 0 {
		n++
	}
	s := syscall.UTF16ToString(u16[:n])
	s = strings.Trim(strings.ReplaceAll(s, `\`, "/"), "/")
	if s == "" {
		return "."
	}
	return s
}

func unixMsToWinFileTime(ms int64) uint64 {
	if ms <= 0 {
		ms = time.Now().UnixMilli()
	}
	// Windows FILETIME epoch starts 1601-01-01 (11644473600 seconds before 1970-01-01) in 100ns ticks.
	return uint64(ms+11644473600000) * 10000
}

func winFileAttributes(st kongproto.WSFSStat) uint32 {
	attrs := fileAttrArchive | fileAttrNotContentIndexed
	if st.Kind == kongproto.WSFSKindDir {
		attrs = fileAttrDirectory | fileAttrNotContentIndexed
	}
	if st.ReadOnly {
		attrs |= fileAttrReadOnly
	}
	return attrs
}

func fillWinFileInfo(buf []byte, st kongproto.WSFSStat, isNoIndex bool) {
	if len(buf) < 72 {
		return
	}
	attrs := winFileAttributes(st)
	if isNoIndex {
		attrs |= fileAttrHidden
	}
	sz := uint64(max(st.Size, 0))
	alloc := (sz + 4095) &^ 4095
	ft := unixMsToWinFileTime(st.ModTimeUnixMs)
	binary.LittleEndian.PutUint32(buf[0:4], attrs)
	binary.LittleEndian.PutUint32(buf[4:8], 0)
	binary.LittleEndian.PutUint64(buf[8:16], alloc)
	binary.LittleEndian.PutUint64(buf[16:24], sz)
	binary.LittleEndian.PutUint64(buf[24:32], ft)
	binary.LittleEndian.PutUint64(buf[32:40], ft)
	binary.LittleEndian.PutUint64(buf[40:48], ft)
	binary.LittleEndian.PutUint64(buf[48:56], ft)
	binary.LittleEndian.PutUint64(buf[56:64], 0)
	binary.LittleEndian.PutUint32(buf[64:68], 0)
	binary.LittleEndian.PutUint32(buf[68:72], 0)
}

func mapErrToNTStatus(err error) uintptr {
	if err == nil {
		return statusSuccess
	}
	// The workspace host reports a reason as text, with an error code when
	// the call went over the network. The text is read from the sentence
	// after the last ": ", so that a path such as "docs/missing.md" cannot
	// decide. A reason that is not known becomes "device not ready", which
	// tells Windows that the volume cannot answer right now.
	var apiErr *kongproto.APIError
	if errors.As(err, &apiErr) && apiErr != nil {
		switch strings.TrimSpace(apiErr.Code) {
		case kongproto.ErrCodeNotFound:
			return statusObjectNameNotFound
		case kongproto.ErrCodeConflict:
			return statusObjectNameCollision
		case kongproto.ErrCodeRefused:
			return statusAccessDenied
		case kongproto.ErrCodeMethodNotFound, kongproto.ErrCodeUnsupportedByPeer:
			return statusNotSupported
		}
		if kongproto.IsTransportErrorCode(apiErr.Code) {
			return statusDeviceNotReady
		}
	}
	reason := strings.ToLower(err.Error())
	if idx := strings.LastIndex(reason, ": "); idx >= 0 {
		reason = reason[idx+2:]
	}
	has := func(phrases ...string) bool {
		for _, phrase := range phrases {
			if strings.Contains(reason, phrase) {
				return true
			}
		}
		return false
	}
	// On Windows "directory not empty" also satisfies os.ErrExist, so it is
	// matched before the reason for a name that is already taken.
	switch {
	case has("directory not empty", "directory is not empty"):
		return statusDirectoryNotEmpty
	case has("is a directory"):
		return statusFileIsADirectory
	case has("not a directory", "directory name is invalid"):
		return statusNotADirectory
	case has("no such file", "file does not exist", "not_found", "not found",
		"cannot find the path", "cannot find the file", "the system cannot find"):
		return statusObjectNameNotFound
	case has("file exists", "already exists", "conflict"):
		return statusObjectNameCollision
	case has("permission denied", "operation not permitted", "access is denied",
		"privilege is not held", "read-only", "refused"):
		return statusAccessDenied
	case has("no space left", "not enough space", "insufficient disk space",
		"disk full", "there is not enough room"):
		return statusDiskFull
	case has("is offline", "link_lost", "timed out", "timeout", "deadline exceeded",
		"connection refused", "network is unreachable", "broken pipe",
		"workspace host link unavailable", "workspace host"):
		return statusDeviceNotReady
	case has("invalid argument", "invalid workspace path", "escapes authorized root"):
		return statusInvalidParameter
	case errors.Is(err, os.ErrNotExist):
		return statusObjectNameNotFound
	case errors.Is(err, os.ErrExist):
		return statusObjectNameCollision
	case errors.Is(err, os.ErrPermission):
		return statusAccessDenied
	case errors.Is(err, context.DeadlineExceeded):
		return statusDeviceNotReady
	default:
		return statusDeviceNotReady
	}
}

// addCtx files a new context for its file and counts the Open that asked
// for it. A context left under the same name loses the name: the driver
// asked for a new file with it.
func (w *winFspFS) addCtx(fc *winFileCtx) *winFileCtx {
	w.ctxMu.Lock()
	fc.id = w.nextCtxID
	w.nextCtxID++
	fc.refs = 1
	w.ctxs[fc.id] = fc
	w.byPath[pathKey(fc.rel)] = fc
	w.ctxMu.Unlock()
	return fc
}

// openCtx answers the context of rel for one more handle: the one the file
// already has while it is open, else a new one.
func (w *winFspFS) openCtx(rel string, isDir, readOnly bool) *winFileCtx {
	w.ctxMu.Lock()
	fc := w.byPath[pathKey(rel)]
	if fc == nil {
		fc = newWinFileCtx(w.client, rel, isDir, readOnly)
		fc.id = w.nextCtxID
		w.nextCtxID++
		fc.refs = 0
		w.ctxs[fc.id] = fc
		w.byPath[pathKey(rel)] = fc
	}
	fc.refs++
	w.ctxMu.Unlock()
	return fc
}

func (w *winFspFS) getCtx(id uintptr) *winFileCtx {
	w.ctxMu.Lock()
	fc := w.ctxs[id]
	w.ctxMu.Unlock()
	return fc
}

// closeCtx takes back one handle of a context, and with the last one the
// context and the file's claim on its name.
func (w *winFspFS) closeCtx(id uintptr) *winFileCtx {
	w.ctxMu.Lock()
	fc := w.ctxs[id]
	if fc != nil {
		fc.refs--
		if fc.refs <= 0 {
			delete(w.ctxs, id)
			if w.byPath[pathKey(fc.rel)] == fc {
				delete(w.byPath, pathKey(fc.rel))
			}
		}
	}
	w.ctxMu.Unlock()
	return fc
}

// moveCtx lets a context follow its file to a new name. The context of a
// file that was replaced by the rename loses its name here; its handles
// still find it by number until they close.
func (w *winFspFS) moveCtx(fc *winFileCtx, newRel string) {
	w.ctxMu.Lock()
	defer w.ctxMu.Unlock()
	if w.byPath[pathKey(fc.rel)] == fc {
		delete(w.byPath, pathKey(fc.rel))
	}
	fc.mu.Lock()
	fc.rel = newRel
	// The buffer that waits for writes belongs to the old name.
	fc.wb = w.client.NewWriteBuffer(newRel, false, false, false, nil)
	fc.mu.Unlock()
	w.byPath[pathKey(newRel)] = fc
}

// OpenFileSystemExtensionsSettings is macOS-only.
func OpenFileSystemExtensionsSettings() error {
	return errors.ErrUnsupported
}

// CleanOrphanMounts removes stale mount directories under <stateDir>/ws on startup.
func CleanOrphanMounts(stateDir string) {
	wsDir := filepath.Join(strings.TrimSpace(stateDir), "ws")
	_ = os.RemoveAll(wsDir)
}
