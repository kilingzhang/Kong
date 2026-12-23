//go:build windows && (amd64 || arm64)

package wsfsmount

import (
	"context"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"

	"kong/internal/kongproto"
	"kong/internal/wsfsclient"
)

const (
	statusSuccess             uintptr = 0x00000000
	statusAccessDenied        uintptr = 0xC0000022
	statusObjectNameNotFound  uintptr = 0xC0000034
	statusObjectNameCollision uintptr = 0xC0000035
	statusObjectPathNotFound  uintptr = 0xC000003A
	statusDeviceNotReady      uintptr = 0xC00000A3
	statusDirectoryNotEmpty   uintptr = 0xC0000101
	statusNotADirectory       uintptr = 0xC0000103
	statusFileIsADirectory    uintptr = 0xC00000BA
	statusInvalidParameter    uintptr = 0xC000000D
	statusUnsuccessful        uintptr = 0xC0000001
	statusDiskFull            uintptr = 0xC000007F
	statusNotSupported        uintptr = 0xC00000BB
	statusDeletePending       uintptr = 0xC0000056
	statusEndOfFile           uintptr = 0xC000000FF

	fileAttrReadOnly          uint32 = 0x00000001
	fileAttrHidden            uint32 = 0x00000002
	fileAttrDirectory         uint32 = 0x00000010
	fileAttrArchive           uint32 = 0x00000020
	fileAttrNormal            uint32 = 0x00000080
	fileAttrNotContentIndexed uint32 = 0x00002000
	fileAttrInvalid           uint32 = 0xFFFFFFFF

	winFileDirectoryFile uint32 = 0x00000001
	winCleanupDeleteFlag uint32 = 0x00000001

	winfspVolumeParamsSize = 504
	// The interface has 32 named callbacks and Reserved[31]. One spare word
	// follows, so a newer WinFsp that reads one more slot finds a zero and
	// not the bytes after the array.
	winfspInterfacePtrs = 32 + 31 + 1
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

// winfspDLLCandidates lists where the WinFsp runtime DLL can live. The DLL
// only works together with the WinFsp kernel driver, which only the WinFsp
// installer registers, so Kong looks at the installed copy and never ships the
// DLL on its own.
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

func winfspDLLName() string {
	if runtime.GOARCH == "arm64" {
		return "winfsp-a64.dll"
	}
	return "winfsp-x64.dll"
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
	winfspLoadedErr = fmt.Errorf("winfsp runtime %s is not installed", winfspDLLName())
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

type winFileCtx struct {
	mu       sync.Mutex
	rel      string
	isDir    bool
	readOnly bool
	// deleted is set when the file was removed while this handle stayed
	// open. Its later writes go to a file that no longer has a name, so
	// they are accepted and dropped instead of creating the path again.
	deleted    bool
	dirListing []kongproto.WSFSDirEntry
	wb         *wsfsclient.WriteBuffer
}

// path is the workspace path of an open file. It changes when the file is
// renamed while open.
func (fc *winFileCtx) path() string {
	fc.mu.Lock()
	defer fc.mu.Unlock()
	return fc.rel
}

// markDeleted records that the file was removed while the handle stayed
// open.
func (fc *winFileCtx) markDeleted() {
	fc.mu.Lock()
	fc.deleted = true
	// Nothing can be sent for this file any more, so the writes still
	// waiting in the handle are dropped with it.
	fc.wb = nil
	fc.mu.Unlock()
}

func (fc *winFileCtx) isDeleted() bool {
	fc.mu.Lock()
	defer fc.mu.Unlock()
	return fc.deleted
}

// buffer is the handle's write buffer. It is nil once the file is deleted.
func (fc *winFileCtx) buffer() *wsfsclient.WriteBuffer {
	fc.mu.Lock()
	defer fc.mu.Unlock()
	return fc.wb
}

// moveTo makes the handle follow its file to newRel after a rename. Writes
// waiting for the old name must have been sent before.
func (fc *winFileCtx) moveTo(newRel string, wb *wsfsclient.WriteBuffer) {
	fc.mu.Lock()
	fc.rel = newRel
	fc.wb = wb
	fc.mu.Unlock()
}

func (fc *winFileCtx) isReadOnly() bool {
	fc.mu.Lock()
	defer fc.mu.Unlock()
	return fc.readOnly
}

func (fc *winFileCtx) setReadOnly(readOnly bool) {
	fc.mu.Lock()
	fc.readOnly = readOnly
	fc.mu.Unlock()
}

// pendingExtent is the end of the writes waiting in this handle.
func (fc *winFileCtx) pendingExtent() int64 {
	wb := fc.buffer()
	if wb == nil {
		return 0
	}
	return wb.PendingExtent()
}

func (fc *winFileCtx) listing() []kongproto.WSFSDirEntry {
	fc.mu.Lock()
	defer fc.mu.Unlock()
	return fc.dirListing
}

func (fc *winFileCtx) setListing(entries []kongproto.WSFSDirEntry) {
	fc.mu.Lock()
	fc.dirListing = entries
	fc.mu.Unlock()
}

// Three entry points take more words than a Go function should take as
// parameters, so each is made once, here, and shared by every mount. WinFsp
// passes a fixed list of words in a fixed order, so a list can be neither
// shortened nor bundled, and the count has to match exactly: a wrong one
// moves every word after the fourth onto the wrong stack slot. Each entry
// point only hands the words to its handler.
var (
	winCreateEntry = syscall.NewCallback(func(fsPtr uintptr, fileNamePtr unsafe.Pointer, createOpts, _ uintptr, fileAttrs uintptr, _, _ unsafe.Pointer, pCtxPtr, fileInfoPtr unsafe.Pointer) uintptr {
		return handleWinCreate(winCreateArgs{
			fsPtr:       fsPtr,
			fileNamePtr: fileNamePtr,
			createOpts:  createOpts,
			fileAttrs:   fileAttrs,
			pCtxPtr:     pCtxPtr,
			fileInfoPtr: fileInfoPtr,
		})
	})
	winWriteEntry = syscall.NewCallback(func(fsPtr, ctxID uintptr, bufPtr unsafe.Pointer, offset, length, writeToEnd, constrainedIO uintptr, pBytesPtr, fileInfoPtr unsafe.Pointer) uintptr {
		// These two are BOOLEAN on the C ABI: one byte inside an eight-byte
		// slot whose rest is not defined.
		return handleWinWrite(winWriteArgs{
			fsPtr:         fsPtr,
			ctxID:         ctxID,
			bufPtr:        bufPtr,
			offset:        int64(offset),
			length:        int(uint32(length)),
			writeToEnd:    byte(writeToEnd) != 0,
			constrainedIO: byte(constrainedIO) != 0,
			pBytesPtr:     pBytesPtr,
			fileInfoPtr:   fileInfoPtr,
		})
	})
	winSetBasicInfoEntry = syscall.NewCallback(func(fsPtr, ctxID, fileAttrs uintptr, _, lastAccessTime, lastWriteTime, _ uintptr, fileInfoPtr unsafe.Pointer) uintptr {
		return handleWinSetBasicInfo(winSetBasicInfoArgs{
			fsPtr:          fsPtr,
			ctxID:          ctxID,
			fileAttrs:      fileAttrs,
			lastAccessTime: lastAccessTime,
			lastWriteTime:  lastWriteTime,
			fileInfoPtr:    fileInfoPtr,
		})
	})
)

func winGetVolumeInfoCB(fsPtr uintptr, volInfoPtr unsafe.Pointer) uintptr {
	w := lookupWinFS(fsPtr)
	if w == nil || volInfoPtr == nil {
		return statusDeviceNotReady
	}
	b := unsafe.Slice((*byte)(volInfoPtr), 88)
	binary.LittleEndian.PutUint64(b[0:8], 64<<30) // 64 GiB virtual capacity
	binary.LittleEndian.PutUint64(b[8:16], 32<<30)
	label := utf16.Encode([]rune(w.repoName))
	if len(label) > 31 {
		label = label[:31]
	}
	binary.LittleEndian.PutUint16(b[16:18], uint16(len(label)*2))
	for i, ch := range label {
		binary.LittleEndian.PutUint16(b[18+i*2:20+i*2], ch)
	}
	return statusSuccess
}

func winGetSecurityByNameCB(fsPtr uintptr, fileNamePtr, pAttrsPtr, _ unsafe.Pointer, pSecSizePtr unsafe.Pointer) uintptr {
	w := lookupWinFS(fsPtr)
	if w == nil {
		return statusDeviceNotReady
	}
	rel := winUTF16ToRel(fileNamePtr)
	st, err := w.client.Stat(context.Background(), rel)
	if err != nil {
		return w.mapLookupErr(context.Background(), rel, err)
	}
	if pAttrsPtr != nil {
		attrs := fileAttrArchive | fileAttrNotContentIndexed
		if st.Kind == kongproto.WSFSKindDir {
			attrs = fileAttrDirectory | fileAttrNotContentIndexed
		}
		if st.ReadOnly {
			attrs |= fileAttrReadOnly
		}
		*(*uint32)(pAttrsPtr) = attrs
	}
	if pSecSizePtr != nil {
		*(*uintptr)(pSecSizePtr) = 0
	}
	return statusSuccess
}

type winCreateArgs struct {
	fsPtr       uintptr
	fileNamePtr unsafe.Pointer
	createOpts  uintptr
	fileAttrs   uintptr
	pCtxPtr     unsafe.Pointer
	fileInfoPtr unsafe.Pointer
}

// handleWinCreate answers Create, which WinFsp calls with nine words: file
// system, name, create options, granted access, file attributes, security
// descriptor, allocation size, file context and file information. The
// granted access, the security descriptor and the allocation size are not
// used: the workspace host keeps no access list and has no allocation size.
func handleWinCreate(req winCreateArgs) uintptr {
	w := lookupWinFS(req.fsPtr)
	if w == nil {
		return statusDeviceNotReady
	}
	rel := winUTF16ToRel(req.fileNamePtr)
	isDir := uint32(req.createOpts)&winFileDirectoryFile != 0 || uint32(req.fileAttrs)&fileAttrDirectory != 0
	ctx := context.Background()
	if isDir {
		if err := w.client.Mkdir(ctx, rel, 0o755, false); err != nil {
			return w.mapLookupErr(ctx, rel, err)
		}
	} else {
		wb := w.client.NewWriteBuffer(rel, true, true, true, nil)
		if err := w.client.FlushWriteBuffer(ctx, wb); err != nil {
			return w.mapLookupErr(ctx, rel, err)
		}
	}
	st, err := w.client.Stat(ctx, rel)
	if err != nil {
		return mapErrToNTStatus(err)
	}
	fc := &winFileCtx{
		rel:      rel,
		isDir:    isDir,
		readOnly: st.ReadOnly,
		wb:       w.client.NewWriteBuffer(rel, false, false, false, nil),
	}
	*(*uintptr)(req.pCtxPtr) = w.putCtx(fc)
	if req.fileInfoPtr != nil {
		fillWinFileInfo(unsafe.Slice((*byte)(req.fileInfoPtr), 72), rel, st)
	}
	return statusSuccess
}

func winOpenCB(fsPtr uintptr, fileNamePtr unsafe.Pointer, createOpts, _ uintptr, pCtxPtr, fileInfoPtr unsafe.Pointer) uintptr {
	w := lookupWinFS(fsPtr)
	if w == nil {
		return statusDeviceNotReady
	}
	rel := winUTF16ToRel(fileNamePtr)
	st, err := w.client.Stat(context.Background(), rel)
	if err != nil {
		return w.mapLookupErr(context.Background(), rel, err)
	}
	isDir := st.Kind == kongproto.WSFSKindDir
	if uint32(createOpts)&winFileDirectoryFile != 0 && !isDir {
		return statusNotADirectory
	}
	fc := &winFileCtx{
		rel:      rel,
		isDir:    isDir,
		readOnly: st.ReadOnly,
		wb:       w.client.NewWriteBuffer(rel, false, false, false, nil),
	}
	*(*uintptr)(pCtxPtr) = w.putCtx(fc)
	if fileInfoPtr != nil {
		fillWinFileInfo(unsafe.Slice((*byte)(fileInfoPtr), 72), rel, st)
	}
	return statusSuccess
}

// winOverwriteCB answers Overwrite. The last two parameters are the
// allocation size and the file information to fill.
func winOverwriteCB(fsPtr, ctxID, _ uintptr, replaceFileAttributes, _ uintptr, fileInfoPtr unsafe.Pointer) uintptr {
	w := lookupWinFS(fsPtr)
	if w == nil {
		return statusDeviceNotReady
	}
	fc := w.getCtx(ctxID)
	if fc == nil {
		return statusInvalidParameter
	}
	_ = replaceFileAttributes
	ctx := context.Background()
	if fc.isDir {
		return statusFileIsADirectory
	}
	if fc.isDeleted() {
		return statusDeletePending
	}
	if fc.isReadOnly() {
		return statusAccessDenied
	}
	// The overwrite replaces the whole file, so writes still waiting in
	// this handle are dropped instead of being sent and cut off.
	fc.moveTo(fc.path(), w.client.NewWriteBuffer(fc.path(), false, false, false, nil))
	if err := w.client.Truncate(ctx, fc.path(), 0); err != nil {
		return mapErrToNTStatus(err)
	}
	w.fillFileInfo(ctx, fc, fileInfoPtr)
	return statusSuccess
}

func winCleanupCB(fsPtr, ctxID uintptr, _ unsafe.Pointer, flags uintptr) uintptr {
	w := lookupWinFS(fsPtr)
	if w == nil {
		return 0
	}
	fc := w.getCtx(ctxID)
	if fc == nil {
		return 0
	}
	ctx := context.Background()
	if fc.isDeleted() {
		return statusSuccess
	}
	rel := fc.path()
	// This is the last point at which the writes of a closing program are
	// sent. Windows has no way to report a failure from here, so the
	// program is not told.
	_ = w.client.FlushWriteBuffer(ctx, fc.buffer())
	if uint32(flags)&winCleanupDeleteFlag == 0 || rel == "." {
		return statusSuccess
	}
	if isVirtualGitPath(rel) {
		return statusAccessDenied
	}
	if err := w.client.Remove(ctx, rel, false); err != nil {
		return mapErrToNTStatus(err)
	}
	// Handles that stay open on the removed file must not bring it back.
	for _, open := range w.openFiles(rel) {
		open.markDeleted()
	}
	return statusSuccess
}

func winCloseCB(fsPtr, ctxID uintptr) uintptr {
	w := lookupWinFS(fsPtr)
	if w == nil {
		return 0
	}
	if fc := w.delCtx(ctxID); fc != nil {
		// One more try for writes that could not be sent at cleanup. A
		// deleted file has nothing left to send.
		_ = w.client.FlushWriteBuffer(context.Background(), fc.buffer())
	}
	return 0
}

func handleWinRead(fsPtr, ctxID uintptr, bufPtr unsafe.Pointer, offset int64, length int, pBytesPtr unsafe.Pointer) uintptr {
	w := lookupWinFS(fsPtr)
	if w == nil {
		return statusDeviceNotReady
	}
	fc := w.getCtx(ctxID)
	if fc == nil {
		return statusInvalidParameter
	}
	if pBytesPtr != nil {
		*(*uint32)(pBytesPtr) = 0
	}
	if fc.isDir {
		return statusInvalidParameter
	}
	if fc.isDeleted() {
		return statusDeletePending
	}
	// Writes made through the mount go to the workspace host in batches,
	// which are not there yet. They are sent before anything is read
	// back, or the program would read what was there before its write.
	if err := w.flushOpenWrites(fc.path()); err != nil {
		return mapErrToNTStatus(err)
	}
	if length <= 0 {
		return statusSuccess
	}
	if offset < 0 {
		return statusInvalidParameter
	}
	if st, err := w.fileStat(context.Background(), fc); err == nil && offset >= st.Size {
		// The driver expects this answer for a read past the end of the
		// file, as a local disk reports it.
		return statusEndOfFile
	}
	data, _, err := w.client.ReadAt(context.Background(), fc.path(), offset, length)
	if err != nil {
		return mapErrToNTStatus(err)
	}
	dst := unsafe.Slice((*byte)(bufPtr), length)
	n := copy(dst, data)
	if pBytesPtr != nil {
		*(*uint32)(pBytesPtr) = uint32(n)
	}
	return statusSuccess
}

// winWriteArgs carries the WinFsp write callback's ABI arguments so the
// handler stays readable and the C callback stays a thin closure.
type winWriteArgs struct {
	fsPtr         uintptr
	ctxID         uintptr
	bufPtr        unsafe.Pointer
	offset        int64
	length        int
	writeToEnd    bool
	constrainedIO bool
	pBytesPtr     unsafe.Pointer
	fileInfoPtr   unsafe.Pointer
}

func handleWinWrite(args winWriteArgs) uintptr {
	w := lookupWinFS(args.fsPtr)
	if w == nil {
		return statusDeviceNotReady
	}
	fc := w.getCtx(args.ctxID)
	if fc == nil {
		return statusInvalidParameter
	}
	if args.pBytesPtr != nil {
		*(*uint32)(args.pBytesPtr) = 0
	}
	if fc.isDir {
		return statusAccessDenied
	}
	if fc.isDeleted() {
		// The name is gone and nothing can be stored for it. The data is
		// reported as written, so a program is not stopped by a file it
		// removed itself.
		if args.pBytesPtr != nil {
			*(*uint32)(args.pBytesPtr) = uint32(args.length)
		}
		return statusSuccess
	}
	rel := fc.path()
	if fc.isReadOnly() || isVirtualGitPath(rel) {
		return statusAccessDenied
	}
	if args.length == 0 {
		return statusSuccess
	}
	offset := args.offset
	length := args.length
	if args.writeToEnd || args.constrainedIO {
		st, err := w.fileStat(context.Background(), fc)
		if err != nil {
			return mapErrToNTStatus(err)
		}
		if args.writeToEnd {
			offset = st.Size
		}
		if args.constrainedIO {
			// A constrained write must leave the file size as it is.
			if offset >= st.Size {
				return statusSuccess
			}
			length = min(length, int(st.Size-offset))
		}
	}
	src := unsafe.Slice((*byte)(args.bufPtr), length)
	if err := w.client.StageWrite(context.Background(), fc.buffer(), offset, src); err != nil {
		return mapErrToNTStatus(err)
	}
	if args.pBytesPtr != nil {
		*(*uint32)(args.pBytesPtr) = uint32(length)
	}
	w.fillFileInfo(context.Background(), fc, args.fileInfoPtr)
	return statusSuccess
}

func winFlushCB(fsPtr, ctxID uintptr, fileInfoPtr unsafe.Pointer) uintptr {
	w := lookupWinFS(fsPtr)
	if w == nil {
		return statusDeviceNotReady
	}
	// WinFsp passes no file context when the whole volume is flushed.
	if ctxID == 0 {
		return w.flushAllOpenWrites()
	}
	fc := w.getCtx(ctxID)
	if fc == nil {
		return statusInvalidParameter
	}
	if fc.isDeleted() {
		return statusSuccess
	}
	ctx := context.Background()
	if err := w.client.FlushWriteBuffer(ctx, fc.buffer()); err != nil {
		return mapErrToNTStatus(err)
	}
	if !fc.isDir {
		// Writes wait in the workspace host's own cache, as on a local
		// disk. A flush is what makes them reach the disk there.
		if err := w.client.Sync(ctx, fc.path()); err != nil {
			return mapErrToNTStatus(err)
		}
	}
	w.fillFileInfo(ctx, fc, fileInfoPtr)
	return statusSuccess
}

func winGetFileInfoCB(fsPtr, ctxID uintptr, fileInfoPtr unsafe.Pointer) uintptr {
	w := lookupWinFS(fsPtr)
	if w == nil {
		return statusDeviceNotReady
	}
	fc := w.getCtx(ctxID)
	if fc == nil {
		return statusInvalidParameter
	}
	ctx := context.Background()
	if _, err := w.fileStat(ctx, fc); err != nil {
		return mapErrToNTStatus(err)
	}
	w.fillFileInfo(ctx, fc, fileInfoPtr)
	return statusSuccess
}

// winFileTimeToUnixMs converts a Windows file time to Unix milliseconds.
// ok is false for the value Windows sends to leave a time as it is.
func winFileTimeToUnixMs(fileTime uint64) (ms int64, ok bool) {
	if fileTime == 0 {
		return 0, false
	}
	if fileTime > 1<<62 {
		// Windows also sends -1 to ask for the current time.
		return time.Now().UnixMilli(), true
	}
	return int64(fileTime/10000) - 11644473600000, true
}

// winSetBasicInfoArgs carries the words of SetBasicInfo that Kong answers
// to. The creation time and the change time are left out, because the
// workspace host keeps no such times.
type winSetBasicInfoArgs struct {
	fsPtr          uintptr
	ctxID          uintptr
	fileAttrs      uintptr
	lastAccessTime uintptr
	lastWriteTime  uintptr
	fileInfoPtr    unsafe.Pointer
}

// handleWinSetBasicInfo applies the read-only attribute and the times a
// program sets. The creation time and the hidden or system attributes have
// no place on the workspace host, which keeps Unix permission bits and two
// times.
func handleWinSetBasicInfo(args winSetBasicInfoArgs) uintptr {
	w := lookupWinFS(args.fsPtr)
	if w == nil {
		return statusDeviceNotReady
	}
	fc := w.getCtx(args.ctxID)
	if fc == nil {
		return statusInvalidParameter
	}
	if fc.isDeleted() {
		return statusDeletePending
	}
	rel := fc.path()
	if isVirtualGitPath(rel) {
		return statusAccessDenied
	}
	ctx := context.Background()
	var req wsfsclient.SetAttrRequest
	if uint32(args.fileAttrs) != fileAttrInvalid {
		st, err := w.client.Stat(ctx, rel)
		if err != nil {
			return mapErrToNTStatus(err)
		}
		// Of the attributes, only the read-only bit can be kept.
		mode := st.Mode
		if uint32(args.fileAttrs)&fileAttrReadOnly != 0 {
			mode &^= 0o222
		} else {
			mode |= 0o200
		}
		req.Mode = &mode
	}
	if ms, ok := winFileTimeToUnixMs(uint64(args.lastAccessTime)); ok {
		req.AccessTimeUnixMs = &ms
	}
	if ms, ok := winFileTimeToUnixMs(uint64(args.lastWriteTime)); ok {
		req.ModTimeUnixMs = &ms
	}
	st, err := w.client.SetAttr(ctx, rel, req)
	if err != nil {
		return mapErrToNTStatus(err)
	}
	fc.setReadOnly(st.ReadOnly)
	if args.fileInfoPtr != nil {
		fillWinFileInfo(unsafe.Slice((*byte)(args.fileInfoPtr), 72), rel, st)
	}
	return statusSuccess
}

func winSetFileSizeCB(fsPtr, ctxID, newSize, setAlloc uintptr, fileInfoPtr unsafe.Pointer) uintptr {
	w := lookupWinFS(fsPtr)
	if w == nil {
		return statusDeviceNotReady
	}
	fc := w.getCtx(ctxID)
	if fc == nil {
		return statusInvalidParameter
	}
	if fc.isDeleted() {
		return statusSuccess
	}
	ctx := context.Background()
	// The writes waiting in this handle were made before this change and
	// are subject to it. Sent afterwards, they would bring back what the
	// new size cuts off.
	if err := w.client.FlushWriteBuffer(ctx, fc.buffer()); err != nil {
		return mapErrToNTStatus(err)
	}
	st, err := w.client.Stat(ctx, fc.path())
	if err != nil {
		return mapErrToNTStatus(err)
	}
	// The workspace host has no allocation size. Raising it changes
	// nothing there; one that drops below the file end cuts the file, as
	// it does on NTFS.
	setAllocationSize := byte(setAlloc) != 0
	if fc.isDir || (setAllocationSize && int64(newSize) >= st.Size) {
		w.fillFileInfo(ctx, fc, fileInfoPtr)
		return statusSuccess
	}
	if err := w.client.Truncate(ctx, fc.path(), int64(newSize)); err != nil {
		return mapErrToNTStatus(err)
	}
	w.fillFileInfo(ctx, fc, fileInfoPtr)
	return statusSuccess
}

func winCanDeleteCB(fsPtr, ctxID uintptr, fileNamePtr unsafe.Pointer) uintptr {
	w := lookupWinFS(fsPtr)
	if w == nil {
		return statusDeviceNotReady
	}
	rel := winUTF16ToRel(fileNamePtr)
	if rel == "." || isVirtualGitPath(rel) {
		return statusAccessDenied
	}
	fc := w.getCtx(ctxID)
	if fc == nil {
		return statusInvalidParameter
	}
	if fc.isReadOnly() {
		return statusAccessDenied
	}
	if fc.isDir {
		// The cached listing can be a few seconds old. A directory that
		// just received a file must not pass as empty, so it is read again.
		w.client.InvalidatePaths([]string{rel})
		entries, err := w.client.ReaddirPlus(context.Background(), rel)
		if err != nil {
			return mapErrToNTStatus(err)
		}
		if len(entries) > 0 {
			return statusDirectoryNotEmpty
		}
	}
	return statusSuccess
}

// winRenameCB moves a file or directory to a new name. Handles open on the
// old name follow the file, and handles open on a replaced name lose their
// file, as they do on a local disk.
func winRenameCB(fsPtr, ctxID uintptr, fileNamePtr, newFileNamePtr unsafe.Pointer, replaceIfExists uintptr) uintptr {
	w := lookupWinFS(fsPtr)
	if w == nil {
		return statusDeviceNotReady
	}
	oldRel := winUTF16ToRel(fileNamePtr)
	newRel := winUTF16ToRel(newFileNamePtr)
	if oldRel == "." || newRel == "." || isVirtualGitPath(oldRel) || isVirtualGitPath(newRel) {
		return statusAccessDenied
	}
	if oldRel == newRel {
		return statusSuccess
	}
	replace := byte(replaceIfExists) != 0
	ctx := context.Background()
	var replaced []*winFileCtx
	if replace {
		replaced = w.openFiles(newRel)
	}
	// The writes waiting in handles of the old name belong to the file
	// being moved and go out under its old name.
	if err := w.flushOpenWrites(oldRel); err != nil {
		return mapErrToNTStatus(err)
	}
	if err := w.client.Rename(ctx, oldRel, newRel, replace); err != nil {
		return mapErrToNTStatus(err)
	}
	for _, open := range w.openFiles(oldRel) {
		open.moveTo(newRel, w.client.NewWriteBuffer(newRel, false, false, false, nil))
	}
	for _, open := range replaced {
		open.markDeleted()
	}
	return statusSuccess
}

func winReadDirectoryCB(fsPtr, ctxID uintptr, _, markerPtr, bufPtr unsafe.Pointer, length uintptr, pBytesPtr unsafe.Pointer) uintptr {
	w := lookupWinFS(fsPtr)
	if w == nil {
		return statusDeviceNotReady
	}
	fc := w.getCtx(ctxID)
	if fc == nil {
		return statusInvalidParameter
	}
	if pBytesPtr != nil {
		*(*uint32)(pBytesPtr) = 0
	}
	marker := ""
	marker = winUTF16ToString(markerPtr)
	// Windows asks for a directory in several calls when its buffer runs
	// out, each resuming after the last name it received. Every call of
	// one enumeration answers from the same listing: one read again in
	// between could skip or repeat a name.
	entries := fc.listing()
	if marker == "" || entries == nil {
		fresh, err := w.winDirectoryListing(fc)
		if err != nil {
			return mapErrToNTStatus(err)
		}
		entries = fresh
		fc.setListing(fresh)
	}
	pastMarker := marker == ""
	full := false
	for _, ent := range entries {
		if !pastMarker {
			if ent.Name == marker {
				pastMarker = true
			}
			continue
		}
		raw := winDirInfoBytes(fc.path(), ent)
		added, _, _ := procFspAddDir.Call(uintptr(unsafe.Pointer(&raw[0])), uintptr(bufPtr), uintptr(uint32(length)), uintptr(pBytesPtr))
		if byte(added) == 0 {
			// The function answers with a C BOOLEAN: only the low byte of
			// the register is its answer, and the rest is not defined.
			// The buffer is full. Windows asks again with the last name.
			full = true
			break
		}
	}
	if !full {
		// The end marker lets the driver answer the next call at once.
		_, _, _ = procFspAddDir.Call(0, uintptr(bufPtr), uintptr(uint32(length)), uintptr(pBytesPtr))
	}
	return statusSuccess
}

// winDirInfoBytes packs one directory entry the way WinFsp passes it to the
// driver: a 104-byte header with the file information at offset 8, followed
// by the name. dirRel is the directory the entry belongs to.
func winDirInfoBytes(dirRel string, ent kongproto.WSFSDirEntry) []byte {
	nameU16 := utf16.Encode([]rune(ent.Name))
	raw := make([]byte, 104+len(nameU16)*2)
	binary.LittleEndian.PutUint16(raw[0:2], uint16(len(raw)))
	fillWinFileInfo(raw[8:80], winEntryPath(dirRel, ent.Name), ent.Stat)
	for i, ch := range nameU16 {
		binary.LittleEndian.PutUint16(raw[104+i*2:106+i*2], ch)
	}
	return raw
}

// winEntryPath is the workspace path of name inside dirRel. The "." and ".."
// entries name the directory and the one above it.
func winEntryPath(dirRel, name string) string {
	switch name {
	case ".":
		return dirRel
	case "..":
		if cut := strings.LastIndex(dirRel, "/"); cut > 0 {
			return dirRel[:cut]
		}
		return "."
	}
	if dirRel == "." {
		return name
	}
	return dirRel + "/" + name
}

// winDirectoryListing lists a directory for ReadDirectory. A directory below
// the mount root starts with its own dot entry and its parent's, which
// Windows programs expect from every directory but a volume root.
func (w *winFspFS) winDirectoryListing(fc *winFileCtx) ([]kongproto.WSFSDirEntry, error) {
	ctx := context.Background()
	rel := fc.path()
	entries, err := w.client.ReaddirPlus(ctx, rel)
	if err != nil {
		return nil, err
	}
	if rel == "." {
		return entries, nil
	}
	self, err := w.client.Stat(ctx, rel)
	if err != nil {
		return nil, err
	}
	parentRel := "."
	if cut := strings.LastIndex(rel, "/"); cut > 0 {
		parentRel = rel[:cut]
	}
	parent, err := w.client.Stat(ctx, parentRel)
	if err != nil {
		return nil, err
	}
	self.Name, self.Kind = ".", kongproto.WSFSKindDir
	parent.Name, parent.Kind = "..", kongproto.WSFSKindDir
	return append([]kongproto.WSFSDirEntry{{Name: ".", Stat: self}, {Name: "..", Stat: parent}}, entries...), nil
}

// CleanOrphanMounts removes stale mount directories under <stateDir>/ws on startup.
func CleanOrphanMounts(stateDir string) {
	// WinFsp takes a mount away with the program that made it.
	cleanMountPoints(stateDir, func(string) {})
}
