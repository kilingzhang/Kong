//go:build windows && (amd64 || arm64)

// The workspace as a mounted Windows volume: the open files it keeps, the
// WinFsp instance, how it is mounted, and how names, times and errors are
// translated between the workspace protocol and WinFsp.

package wsfsmount

import (
	"context"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"

	"kong/internal/kongproto"
	"kong/internal/wsfsclient"
)

// isVirtualGitPath matches the .git directory of the workspace, which the
// workspace host presents as a few read-only entries. Its neighbors such
// as .github and .gitignore are ordinary paths.
func isVirtualGitPath(rel string) bool {
	return rel == ".git" || strings.HasPrefix(rel, ".git/")
}

// openFiles lists the open handles whose path is rel.
func (w *winFspFS) openFiles(rel string) []*winFileCtx {
	w.ctxMu.Lock()
	defer w.ctxMu.Unlock()
	var out []*winFileCtx
	for _, fc := range w.openCtxs {
		if fc.path() == rel {
			out = append(out, fc)
		}
	}
	return out
}

// fileStat is the state of the handle's file as Windows should see it. The
// size covers the writes still waiting in open handles, because Windows
// would otherwise take the file as shorter than what was written to it.
func (w *winFspFS) fileStat(ctx context.Context, fc *winFileCtx) (kongproto.WSFSStat, error) {
	rel := fc.path()
	st, err := w.client.Stat(ctx, rel)
	if err != nil {
		return kongproto.WSFSStat{}, err
	}
	for _, open := range w.openFiles(rel) {
		st.Size = max(st.Size, open.pendingExtent())
	}
	return st, nil
}

// fillFileInfo writes the file information of fc into the callback's result.
// It leaves the result alone when the file cannot be described.
func (w *winFspFS) fillFileInfo(ctx context.Context, fc *winFileCtx, fileInfoPtr unsafe.Pointer) {
	if fileInfoPtr == nil {
		return
	}
	st, err := w.fileStat(ctx, fc)
	if err != nil {
		return
	}
	fillWinFileInfo(unsafe.Slice((*byte)(fileInfoPtr), 72), fc.path(), st)
}

// flushOpenWrites sends the writes waiting in every open handle of rel.
func (w *winFspFS) flushOpenWrites(rel string) error {
	for _, open := range w.openFiles(rel) {
		if err := w.client.FlushWriteBuffer(context.Background(), open.buffer()); err != nil {
			return err
		}
	}
	return nil
}

// flushAllOpenWrites sends the writes waiting in every open handle to the
// workspace host and on to its disk. It answers the flush of a whole volume,
// which names no single file.
func (w *winFspFS) flushAllOpenWrites() uintptr {
	w.ctxMu.Lock()
	open := make([]*winFileCtx, 0, len(w.openCtxs))
	for _, fc := range w.openCtxs {
		open = append(open, fc)
	}
	w.ctxMu.Unlock()
	ctx := context.Background()
	for _, fc := range open {
		if err := w.client.FlushWriteBuffer(ctx, fc.buffer()); err != nil {
			return mapErrToNTStatus(err)
		}
		if !fc.isDir && !fc.isDeleted() {
			if err := w.client.Sync(ctx, fc.path()); err != nil {
				return mapErrToNTStatus(err)
			}
		}
	}
	return statusSuccess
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

	ctxMu     sync.Mutex
	nextCtxID uintptr
	openCtxs  map[uintptr]*winFileCtx
}

func newWinFspFS(client *wsfsclient.Client, repoName, mountRoot string) *winFspFS {
	fs := &winFspFS{
		client:    client,
		att:       client.Attachment(),
		repoName:  repoName,
		mountRoot: mountRoot,
		nextCtxID: 1,
		openCtxs:  make(map[uintptr]*winFileCtx),
	}
	fs.initVolumeParams()
	fs.initInterfaceCallbacks()
	return fs
}

func (w *winFspFS) initVolumeParams() {
	b := &w.volumeParams
	binary.LittleEndian.PutUint16(b[0:2], winfspVolumeParamsSize)
	binary.LittleEndian.PutUint16(b[2:4], 4096)   // SectorSize
	binary.LittleEndian.PutUint16(b[4:6], 1)      // SectorsPerAllocationUnit
	binary.LittleEndian.PutUint16(b[6:8], 255)    // MaxComponentLength
	binary.LittleEndian.PutUint32(b[32:36], 1000) // FileInfoTimeout (ms)
	// Flags bitfield at byte 36:
	// CaseSensitiveSearch(0)=0, CasePreservedNames(1)=1, UnicodeOnDisk(2)=1,
	// FlushAndPurgeOnCleanup(14)=1, UmFileContextIsUserContext2(16)=1,
	// SupportsPosixUnlinkRename(29)=1.
	// Without the flush-and-purge flag Windows keeps a closed file's contents
	// in its cache and serves them again on the next open, hiding an edit
	// made on the workspace host.
	flags := uint32(1<<1 | 1<<2 | 1<<14 | 1<<16 | 1<<29)
	binary.LittleEndian.PutUint32(b[36:40], flags)
	// Prefix at offset 40 (empty for directory mount), FileSystemName at offset 424 (16 WCHARs -> 32 bytes).
	fsName := utf16.Encode([]rune("KongWSFS"))
	for i := 0; i < len(fsName) && i < 15; i++ {
		binary.LittleEndian.PutUint16(b[424+i*2:426+i*2], fsName[i])
	}
}

func (w *winFspFS) initInterfaceCallbacks() {
	// Indices match exact field order in WinFsp 2.x FSP_FILE_SYSTEM_INTERFACE:
	// 0:GetVolumeInfo, 1:SetVolumeLabel, 2:GetSecurityByName, 3:Create, 4:Open, 5:Overwrite,
	// 6:Cleanup, 7:Close, 8:Read, 9:Write, 10:Flush, 11:GetFileInfo, 12:SetBasicInfo,
	// 13:SetFileSize, 14:CanDelete, 15:Rename, 16:GetSecurity, 17:SetSecurity, 18:ReadDirectory
	w.ifacePtrs[0] = syscall.NewCallback(winGetVolumeInfoCB)
	w.ifacePtrs[2] = syscall.NewCallback(winGetSecurityByNameCB)
	// Create, Write and SetBasicInfo take more words than a Go function
	// should take as parameters, so they are made once, where they are
	// declared, and shared by every mount. The others are named functions:
	// a closure made at every mount would be a new function each time and
	// use up one of the limited callback slots.
	w.ifacePtrs[3] = winCreateEntry
	w.ifacePtrs[4] = syscall.NewCallback(winOpenCB)
	w.ifacePtrs[5] = syscall.NewCallback(winOverwriteCB)
	w.ifacePtrs[6] = syscall.NewCallback(winCleanupCB)
	w.ifacePtrs[7] = syscall.NewCallback(winCloseCB)
	w.ifacePtrs[8] = syscall.NewCallback(winReadCB)
	w.ifacePtrs[9] = winWriteEntry
	w.ifacePtrs[10] = syscall.NewCallback(winFlushCB)
	w.ifacePtrs[11] = syscall.NewCallback(winGetFileInfoCB)
	w.ifacePtrs[12] = winSetBasicInfoEntry
	w.ifacePtrs[13] = syscall.NewCallback(winSetFileSizeCB)
	w.ifacePtrs[14] = syscall.NewCallback(winCanDeleteCB)
	w.ifacePtrs[15] = syscall.NewCallback(winRenameCB)
	w.ifacePtrs[18] = syscall.NewCallback(winReadDirectoryCB)
}

// baseDir holds the mount points.
func (m *windowsWinFspMounter) baseDir() string {
	if dir := strings.TrimSpace(m.stateDir); dir != "" {
		return dir
	}
	if localApp := strings.TrimSpace(os.Getenv("LOCALAPPDATA")); localApp != "" {
		return filepath.Join(localApp, "Kong")
	}
	return ""
}

// TargetPath implements Mounter.
func (m *windowsWinFspMounter) TargetPath(attachmentID, repoName string) string {
	_, target := mountTargetPath(m.baseDir(), attachmentID, repoName)
	return target
}

func (m *windowsWinFspMounter) Mount(_ context.Context, client *wsfsclient.Client, repoName string) (*MountHandle, error) {
	if client == nil {
		return nil, wrapUnavailable(kongproto.AttachedWorkspaceStatusWinFspMissing, "wsfs client is nil")
	}
	client.TuneForOSMount()
	if ok, st := m.CheckAvailable(); !ok {
		return nil, wrapUnavailable(st, "WinFsp runtime DLL not installed")
	}

	att := client.Attachment()
	parentDir, targetPath := mountTargetPath(m.baseDir(), att.AttachmentID, repoName)
	if err := os.MkdirAll(parentDir, 0o700); err != nil {
		return nil, err
	}
	// WinFsp makes the mount point itself. A directory that is already
	// there is refused with a name collision, so a leftover of an earlier
	// run is removed first.
	if err := os.Remove(targetPath); err != nil && !os.IsNotExist(err) {
		return nil, err
	}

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
		removeMountPoint(parentDir, targetPath)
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
		removeMountPoint(parentDir, targetPath)
		return nil, fmt.Errorf("FspFileSystemSetMountPoint(%s) failed: 0x%X", targetPath, r1)
	}
	if r2, _, _ := procFspStart.Call(fsPtr, 0); r2 != statusSuccess {
		winInstancesMu.Lock()
		delete(winInstances, fsPtr)
		winInstancesMu.Unlock()
		_, _, _ = procFspDelete.Call(fsPtr)
		removeMountPoint(parentDir, targetPath)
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
			removeMountPoint(parentDir, targetPath)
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

func winUTF16ToRel(ptr unsafe.Pointer) string {
	if ptr == nil {
		return "."
	}
	s := winUTF16ToString(ptr)
	s = strings.Trim(strings.ReplaceAll(s, `\`, "/"), "/")
	if s == "" {
		return "."
	}
	return s
}

// winUTF16ToString reads a zero-terminated UTF-16 parameter. Unlike
// winUTF16ToRel it keeps an empty string empty, which matters for a pattern
// or a marker: neither is a path.
func winUTF16ToString(ptr unsafe.Pointer) string {
	if ptr == nil {
		return ""
	}
	u16 := unsafe.Slice((*uint16)(ptr), 4096)
	n := 0
	for n < len(u16) && u16[n] != 0 {
		n++
	}
	return syscall.UTF16ToString(u16[:n])
}

func unixMsToWinFileTime(ms int64) uint64 {
	if ms <= 0 {
		ms = time.Now().UnixMilli()
	}
	// Windows FILETIME epoch starts 1601-01-01 (11644473600 seconds before 1970-01-01) in 100ns ticks.
	return uint64(ms+11644473600000) * 10000
}

func fillWinFileInfo(buf []byte, rel string, st kongproto.WSFSStat) {
	if len(buf) < 72 {
		return
	}
	attrs := fileAttrArchive | fileAttrNotContentIndexed
	if st.Kind == kongproto.WSFSKindDir {
		attrs = fileAttrDirectory | fileAttrNotContentIndexed
	}
	if st.ReadOnly {
		attrs |= fileAttrReadOnly
	}
	if rel == wsfsclient.VirtualNoIndexFile {
		attrs |= fileAttrHidden
	}
	sz := uint64(max(st.Size, 0))
	alloc := (sz + 4095) &^ 4095
	ft := unixMsToWinFileTime(st.ModTimeUnixMs)
	access := ft
	if st.AccessTimeUnixMs > 0 {
		access = unixMsToWinFileTime(st.AccessTimeUnixMs)
	}
	binary.LittleEndian.PutUint32(buf[0:4], attrs)
	binary.LittleEndian.PutUint32(buf[4:8], 0)
	binary.LittleEndian.PutUint64(buf[8:16], alloc)
	binary.LittleEndian.PutUint64(buf[16:24], sz)
	binary.LittleEndian.PutUint64(buf[24:32], ft)
	binary.LittleEndian.PutUint64(buf[32:40], access)
	binary.LittleEndian.PutUint64(buf[40:48], ft)
	binary.LittleEndian.PutUint64(buf[48:56], ft)
	binary.LittleEndian.PutUint64(buf[56:64], winFileIndex(rel))
	binary.LittleEndian.PutUint32(buf[64:68], 0)
	binary.LittleEndian.PutUint32(buf[68:72], 0)
}

// winFileIndex is the number Windows shows as a file's identity, which
// programs read to tell whether two names or handles are the same file. It
// is derived from the path, so that it needs no table, and from the path
// without regard to case, because Windows looks names up that way. A file
// gets another number when it is renamed.
func winFileIndex(rel string) uint64 {
	const (
		offset64 = 14695981039346656037
		prime64  = 1099511628211
	)
	index := uint64(offset64)
	for i := 0; i < len(rel); i++ {
		c := rel[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		index ^= uint64(c)
		index *= prime64
	}
	return index
}

func mapErrToNTStatus(err error) uintptr {
	if err == nil {
		return statusSuccess
	}
	switch wsfsclient.ClassifyError(err) {
	case wsfsclient.ErrorKindNotFound:
		return statusObjectNameNotFound
	case wsfsclient.ErrorKindExist:
		return statusObjectNameCollision
	case wsfsclient.ErrorKindPermission:
		return statusAccessDenied
	case wsfsclient.ErrorKindNotEmpty:
		return statusDirectoryNotEmpty
	case wsfsclient.ErrorKindIsDirectory:
		return statusFileIsADirectory
	case wsfsclient.ErrorKindNotDirectory:
		return statusNotADirectory
	case wsfsclient.ErrorKindInvalid:
		return statusInvalidParameter
	case wsfsclient.ErrorKindLinkDown:
		return statusDeviceNotReady
	case wsfsclient.ErrorKindNoSpace:
		return statusDiskFull
	case wsfsclient.ErrorKindUnsupported:
		return statusNotSupported
	default:
		return statusUnsuccessful
	}
}

// mapLookupErr reports a path that was not found the way Windows words it: a
// missing parent directory is a path that does not exist, and a missing last
// component a file that does not exist.
func (w *winFspFS) mapLookupErr(ctx context.Context, rel string, err error) uintptr {
	status := mapErrToNTStatus(err)
	cut := strings.LastIndex(rel, "/")
	if status != statusObjectNameNotFound || cut <= 0 {
		return status
	}
	if _, parentErr := w.client.Stat(ctx, rel[:cut]); parentErr != nil {
		return statusObjectPathNotFound
	}
	return status
}

func (w *winFspFS) putCtx(fc *winFileCtx) uintptr {
	w.ctxMu.Lock()
	id := w.nextCtxID
	w.nextCtxID++
	w.openCtxs[id] = fc
	w.ctxMu.Unlock()
	return id
}

func (w *winFspFS) getCtx(id uintptr) *winFileCtx {
	w.ctxMu.Lock()
	fc := w.openCtxs[id]
	w.ctxMu.Unlock()
	return fc
}

func (w *winFspFS) delCtx(id uintptr) *winFileCtx {
	w.ctxMu.Lock()
	fc := w.openCtxs[id]
	delete(w.openCtxs, id)
	w.ctxMu.Unlock()
	return fc
}
