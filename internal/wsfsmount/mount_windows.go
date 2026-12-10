//go:build windows

package wsfsmount

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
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

	fileAttrReadOnly          uint32 = 0x00000001
	fileAttrHidden            uint32 = 0x00000002
	fileAttrDirectory         uint32 = 0x00000010
	fileAttrArchive           uint32 = 0x00000020
	fileAttrNormal            uint32 = 0x00000080
	fileAttrNotContentIndexed uint32 = 0x00002000

	winFileDirectoryFile uint32 = 0x00000001
	winCleanupDeleteFlag uint32 = 0x00000001

	winfspVolumeParamsSize = 504
	winfspInterfacePtrs    = 32 + 31 // 32 named slots + Reserved[31]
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

func winfspDLLCandidates() []string {
	dllName := "winfsp-x64.dll"
	if runtime.GOARCH == "arm64" {
		dllName = "winfsp-a64.dll"
	}
	var out []string
	if exe, err := os.Executable(); err == nil {
		exeDir := filepath.Dir(exe)
		out = append(out, filepath.Join(exeDir, "drivers", "windows", "winfsp", dllName))
		out = append(out, filepath.Join(exeDir, dllName))
	}
	if pf := os.Getenv("ProgramFiles"); pf != "" {
		out = append(out, filepath.Join(pf, "WinFsp", "bin", dllName))
	}
	if pfx86 := os.Getenv("ProgramFiles(x86)"); pfx86 != "" {
		out = append(out, filepath.Join(pfx86, "WinFsp", "bin", dllName))
	}
	out = append(out, dllName)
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
	winfspLoadedErr = fmt.Errorf("winfsp runtime DLL unavailable")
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
	rel      string
	isDir    bool
	readOnly bool
	wb       *wsfsclient.WriteBuffer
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
	inoSeq    atomic.Uint64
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
	binary.LittleEndian.PutUint32(b[24:28], 1000) // FileInfoTimeout (ms)
	// Flags bitfield at byte 28:
	// CaseSensitiveSearch(0)=0, CasePreservedNames(1)=1, UnicodeOnDisk(2)=1,
	// PassQueryDirectoryPattern(11)=1, SupportsPosixUnlinkRename(25)=1.
	flags := uint32(1<<1 | 1<<2 | 1<<11 | 1<<25)
	binary.LittleEndian.PutUint32(b[28:32], flags)
	// Prefix at offset 32 (empty for directory mount), FileSystemName at offset 416 (16 WCHARs -> 32 bytes).
	fsName := utf16.Encode([]rune("KongWSFS"))
	for i := 0; i < len(fsName) && i < 15; i++ {
		binary.LittleEndian.PutUint16(b[416+i*2:418+i*2], fsName[i])
	}
}

func (w *winFspFS) initInterfaceCallbacks() {
	// Indices match exact field order in WinFsp 2.x FSP_FILE_SYSTEM_INTERFACE:
	// 0:GetVolumeInfo, 1:SetVolumeLabel, 2:GetSecurityByName, 3:Create, 4:Open, 5:Overwrite,
	// 6:Cleanup, 7:Close, 8:Read, 9:Write, 10:Flush, 11:GetFileInfo, 12:SetBasicInfo,
	// 13:SetFileSize, 14:CanDelete, 15:Rename, 16:GetSecurity, 17:SetSecurity, 18:ReadDirectory
	w.ifacePtrs[0] = syscall.NewCallback(winGetVolumeInfoCB)
	w.ifacePtrs[2] = syscall.NewCallback(winGetSecurityByNameCB)
	w.ifacePtrs[3] = syscall.NewCallback(func(fsPtr uintptr, fileNamePtr unsafe.Pointer, createOpts, _, fileAttrs uintptr, _, _ unsafe.Pointer, pCtxPtr, fileInfoPtr unsafe.Pointer) uintptr {
		return handleWinCreate(winCreateArgs{
			fsPtr:       fsPtr,
			fileNamePtr: fileNamePtr,
			createOpts:  createOpts,
			fileAttrs:   fileAttrs,
			pCtxPtr:     pCtxPtr,
			fileInfoPtr: fileInfoPtr,
		})
	})
	w.ifacePtrs[4] = syscall.NewCallback(winOpenCB)
	w.ifacePtrs[5] = syscall.NewCallback(winOverwriteCB)
	w.ifacePtrs[6] = syscall.NewCallback(winCleanupCB)
	w.ifacePtrs[7] = syscall.NewCallback(winCloseCB)
	w.ifacePtrs[8] = syscall.NewCallback(winReadCB)
	w.ifacePtrs[9] = syscall.NewCallback(func(fsPtr, ctxID uintptr, bufPtr unsafe.Pointer, offLow, offHigh, length, _, _ uintptr, pBytesPtr, fileInfoPtr unsafe.Pointer) uintptr {
		return handleWinWrite(winWriteArgs{
			fsPtr:       fsPtr,
			ctxID:       ctxID,
			bufPtr:      bufPtr,
			offLow:      offLow,
			offHigh:     offHigh,
			length:      length,
			pBytesPtr:   pBytesPtr,
			fileInfoPtr: fileInfoPtr,
		})
	})
	w.ifacePtrs[10] = syscall.NewCallback(winFlushCB)
	w.ifacePtrs[11] = syscall.NewCallback(winGetFileInfoCB)
	w.ifacePtrs[12] = syscall.NewCallback(func(fsPtr, ctxID, _, _, _, _, _ uintptr, fileInfoPtr unsafe.Pointer) uintptr {
		return winGetFileInfoCB(fsPtr, ctxID, fileInfoPtr)
	})
	w.ifacePtrs[13] = syscall.NewCallback(winSetFileSizeCB)
	w.ifacePtrs[14] = syscall.NewCallback(winCanDeleteCB)
	w.ifacePtrs[15] = syscall.NewCallback(winRenameCB)
	w.ifacePtrs[18] = syscall.NewCallback(winReadDirectoryCB)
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

func fillWinFileInfo(buf []byte, st kongproto.WSFSStat, isNoIndex bool) {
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
	msg := strings.ToLower(err.Error())
	switch {
	case strings.Contains(msg, "not_found"), strings.Contains(msg, "no such file"), strings.Contains(msg, "not found"):
		return statusObjectNameNotFound
	case strings.Contains(msg, "permission"), strings.Contains(msg, "read-only"), strings.Contains(msg, "refused"):
		return statusAccessDenied
	case strings.Contains(msg, "exist"), strings.Contains(msg, "conflict"):
		return statusObjectNameCollision
	default:
		return statusDeviceNotReady
	}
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
		return mapErrToNTStatus(err)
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
			return mapErrToNTStatus(err)
		}
	} else {
		wb := w.client.NewWriteBuffer(rel, true, true, true, nil)
		if err := w.client.FlushWriteBuffer(ctx, wb); err != nil {
			return mapErrToNTStatus(err)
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
		fillWinFileInfo(unsafe.Slice((*byte)(req.fileInfoPtr), 72), st, rel == wsfsclient.VirtualNoIndexFile)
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
		return mapErrToNTStatus(err)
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
		fillWinFileInfo(unsafe.Slice((*byte)(fileInfoPtr), 72), st, rel == wsfsclient.VirtualNoIndexFile)
	}
	return statusSuccess
}

func winOverwriteCB(fsPtr, ctxID, fileAttrs uintptr, replaceIfExists, _ uintptr, fileInfoPtr unsafe.Pointer) uintptr {
	w := lookupWinFS(fsPtr)
	if w == nil {
		return statusDeviceNotReady
	}
	fc := w.getCtx(ctxID)
	if fc == nil {
		return statusInvalidParameter
	}
	_ = fileAttrs
	_ = replaceIfExists
	if err := w.client.Truncate(context.Background(), fc.rel, 0); err != nil {
		return mapErrToNTStatus(err)
	}
	if fileInfoPtr != nil {
		if st, err := w.client.Stat(context.Background(), fc.rel); err == nil {
			fillWinFileInfo(unsafe.Slice((*byte)(fileInfoPtr), 72), st, false)
		}
	}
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
	_ = w.client.FlushWriteBuffer(context.Background(), fc.wb)
	if uint32(flags)&winCleanupDeleteFlag != 0 && fc.rel != "." {
		_ = w.client.Remove(context.Background(), fc.rel, false)
	}
	return 0
}

func winCloseCB(fsPtr, ctxID uintptr) uintptr {
	w := lookupWinFS(fsPtr)
	if w == nil {
		return 0
	}
	if fc := w.delCtx(ctxID); fc != nil {
		_ = w.client.FlushWriteBuffer(context.Background(), fc.wb)
	}
	return 0
}

func winReadCB(fsPtr, ctxID uintptr, bufPtr unsafe.Pointer, offLow, offHigh, length uintptr, pBytesPtr unsafe.Pointer) uintptr {
	_ = offHigh
	w := lookupWinFS(fsPtr)
	if w == nil {
		return statusDeviceNotReady
	}
	fc := w.getCtx(ctxID)
	if fc == nil {
		return statusInvalidParameter
	}
	offset := int64(offLow)
	if runtime.GOARCH == "386" {
		offset = int64(uint64(uint32(offHigh))<<32 | uint64(uint32(offLow)))
	}
	_ = w.client.FlushWriteBuffer(context.Background(), fc.wb)
	data, _, err := w.client.ReadAt(context.Background(), fc.rel, offset, int(length))
	if err != nil {
		return mapErrToNTStatus(err)
	}
	dst := unsafe.Slice((*byte)(bufPtr), int(length))
	n := copy(dst, data)
	if pBytesPtr != nil {
		*(*uint32)(pBytesPtr) = uint32(n)
	}
	return statusSuccess
}

type winWriteArgs struct {
	fsPtr       uintptr
	ctxID       uintptr
	bufPtr      unsafe.Pointer
	offLow      uintptr
	offHigh     uintptr
	length      uintptr
	pBytesPtr   unsafe.Pointer
	fileInfoPtr unsafe.Pointer
}

func handleWinWrite(req winWriteArgs) uintptr {
	w := lookupWinFS(req.fsPtr)
	if w == nil {
		return statusDeviceNotReady
	}
	fc := w.getCtx(req.ctxID)
	if fc == nil {
		return statusInvalidParameter
	}
	offset := int64(req.offLow)
	if runtime.GOARCH == "386" {
		offset = int64(uint64(uint32(req.offHigh))<<32 | uint64(uint32(req.offLow)))
	}
	src := unsafe.Slice((*byte)(req.bufPtr), int(req.length))
	if err := w.client.StageWrite(context.Background(), fc.wb, offset, src); err != nil {
		return mapErrToNTStatus(err)
	}
	if req.pBytesPtr != nil {
		*(*uint32)(req.pBytesPtr) = uint32(len(src))
	}
	if req.fileInfoPtr != nil {
		if st, err := w.client.Stat(context.Background(), fc.rel); err == nil {
			fillWinFileInfo(unsafe.Slice((*byte)(req.fileInfoPtr), 72), st, false)
		}
	}
	return statusSuccess
}

func winFlushCB(fsPtr, ctxID uintptr, fileInfoPtr unsafe.Pointer) uintptr {
	w := lookupWinFS(fsPtr)
	if w == nil {
		return statusDeviceNotReady
	}
	fc := w.getCtx(ctxID)
	if fc == nil {
		return statusInvalidParameter
	}
	if err := w.client.FlushWriteBuffer(context.Background(), fc.wb); err != nil {
		return mapErrToNTStatus(err)
	}
	if fileInfoPtr != nil {
		if st, err := w.client.Stat(context.Background(), fc.rel); err == nil {
			fillWinFileInfo(unsafe.Slice((*byte)(fileInfoPtr), 72), st, false)
		}
	}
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
	st, err := w.client.Stat(context.Background(), fc.rel)
	if err != nil {
		return mapErrToNTStatus(err)
	}
	if fileInfoPtr != nil {
		fillWinFileInfo(unsafe.Slice((*byte)(fileInfoPtr), 72), st, fc.rel == wsfsclient.VirtualNoIndexFile)
	}
	return statusSuccess
}

// winSetBasicInfoCB delegates to winGetFileInfoCB inside initInterfaceCallbacks.

func winSetFileSizeCB(fsPtr, ctxID, newSize, setAlloc uintptr, fileInfoPtr unsafe.Pointer) uintptr {
	_ = setAlloc
	w := lookupWinFS(fsPtr)
	if w == nil {
		return statusDeviceNotReady
	}
	fc := w.getCtx(ctxID)
	if fc == nil {
		return statusInvalidParameter
	}
	if err := w.client.Truncate(context.Background(), fc.rel, int64(newSize)); err != nil {
		return mapErrToNTStatus(err)
	}
	if fileInfoPtr != nil {
		if st, err := w.client.Stat(context.Background(), fc.rel); err == nil {
			fillWinFileInfo(unsafe.Slice((*byte)(fileInfoPtr), 72), st, false)
		}
	}
	return statusSuccess
}

func winCanDeleteCB(fsPtr, ctxID uintptr, fileNamePtr unsafe.Pointer) uintptr {
	w := lookupWinFS(fsPtr)
	if w == nil {
		return statusDeviceNotReady
	}
	rel := winUTF16ToRel(fileNamePtr)
	if rel == "." || strings.HasPrefix(rel, ".git") {
		return statusAccessDenied
	}
	fc := w.getCtx(ctxID)
	if fc != nil && fc.readOnly {
		return statusAccessDenied
	}
	if fc != nil && fc.isDir {
		entries, err := w.client.ReaddirPlus(context.Background(), rel)
		if err == nil && len(entries) > 0 {
			return statusDirectoryNotEmpty
		}
	}
	return statusSuccess
}

func winRenameCB(fsPtr, _ uintptr, fileNamePtr, newFileNamePtr unsafe.Pointer, replaceIfExists uintptr) uintptr {
	w := lookupWinFS(fsPtr)
	if w == nil {
		return statusDeviceNotReady
	}
	oldRel := winUTF16ToRel(fileNamePtr)
	newRel := winUTF16ToRel(newFileNamePtr)
	if err := w.client.Rename(context.Background(), oldRel, newRel, replaceIfExists != 0); err != nil {
		return mapErrToNTStatus(err)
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
	entries, err := w.client.ReaddirPlus(context.Background(), fc.rel)
	if err != nil {
		return mapErrToNTStatus(err)
	}
	marker := ""
	if markerPtr != nil {
		marker = winUTF16ToRel(markerPtr)
		if marker == "." {
			marker = ""
		}
	}
	pastMarker := marker == ""
	for _, ent := range entries {
		if !pastMarker {
			if ent.Name == marker {
				pastMarker = true
			}
			continue
		}
		nameU16 := utf16.Encode([]rune(ent.Name))
		dirInfoSize := 104 + len(nameU16)*2
		raw := make([]byte, dirInfoSize)
		binary.LittleEndian.PutUint16(raw[0:2], uint16(dirInfoSize))
		fillWinFileInfo(raw[8:80], ent.Stat, ent.Name == wsfsclient.VirtualNoIndexFile)
		for i, ch := range nameU16 {
			binary.LittleEndian.PutUint16(raw[104+i*2:106+i*2], ch)
		}
		added, _, _ := procFspAddDir.Call(uintptr(unsafe.Pointer(&raw[0])), uintptr(bufPtr), length, uintptr(pBytesPtr))
		if added == 0 {
			break
		}
	}
	return statusSuccess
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
