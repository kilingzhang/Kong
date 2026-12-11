//go:build windows && (amd64 || arm64)

package wsfsmount

import (
	"context"
	"encoding/binary"
	"strings"
	"syscall"
	"unicode/utf16"
	"unsafe"

	"kong/internal/kongproto"
	"kong/internal/wsfsclient"
)

// Three callbacks take more words than a Go function should take as
// parameters, so each is made once here and shared by every mount. WinFsp
// passes a fixed list of words in a fixed order, so the count has to match
// exactly: a wrong one moves every later word onto the wrong stack slot. On
// 64-bit Windows every C argument of these callbacks is one word, including
// the 32-bit and 8-bit ones, whose upper bytes are not defined.
var (
	winCreateEntryFn = func(fsPtr uintptr, fileNamePtr unsafe.Pointer, createOpts, _ uintptr, fileAttrs uintptr, _, _ unsafe.Pointer, pCtxPtr, fileInfoPtr unsafe.Pointer) uintptr {
		return handleWinCreate(winCreateArgs{
			fsPtr:       fsPtr,
			fileNamePtr: fileNamePtr,
			createOpts:  createOpts,
			fileAttrs:   fileAttrs,
			pCtxPtr:     pCtxPtr,
			fileInfoPtr: fileInfoPtr,
		})
	}
	winWriteEntryFn = func(fsPtr, ctxID uintptr, bufPtr unsafe.Pointer, offset, length, writeToEnd, constrainedIO uintptr, pBytesPtr, fileInfoPtr unsafe.Pointer) uintptr {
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
	}
	winSetBasicInfoEntryFn = func(fsPtr, ctxID, _, _, _, _, _ uintptr, fileInfoPtr unsafe.Pointer) uintptr {
		return winGetFileInfoCB(fsPtr, ctxID, fileInfoPtr)
	}

	winCreateEntry       = syscall.NewCallback(winCreateEntryFn)
	winWriteEntry        = syscall.NewCallback(winWriteEntryFn)
	winSetBasicInfoEntry = syscall.NewCallback(winSetBasicInfoEntryFn)
)

func (w *winFspFS) initInterfaceCallbacks() {
	// Indices match the field order of WinFsp's FSP_FILE_SYSTEM_INTERFACE:
	// 0:GetVolumeInfo, 2:GetSecurityByName, 3:Create, 4:Open, 5:Overwrite,
	// 6:Cleanup, 7:Close, 8:Read, 9:Write, 10:Flush, 11:GetFileInfo,
	// 12:SetBasicInfo, 13:SetFileSize, 14:CanDelete, 15:Rename,
	// 18:ReadDirectory. Kong leaves SetVolumeLabel, GetSecurity, SetSecurity
	// and everything after ReadDirectory unset, which tells WinFsp the
	// volume does not support them.
	w.ifacePtrs[0] = syscall.NewCallback(winGetVolumeInfoCB)
	w.ifacePtrs[2] = syscall.NewCallback(winGetSecurityByNameCB)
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
	ctx := context.Background()
	rel := w.resolveCase(ctx, winUTF16ToRel(fileNamePtr))
	st, err := w.client.Stat(ctx, rel)
	if err != nil {
		return mapErrToNTStatus(err)
	}
	if pAttrsPtr != nil {
		*(*uint32)(pAttrsPtr) = winFileAttributes(st)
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
	if req.pCtxPtr == nil {
		return statusInvalidParameter
	}
	ctx := context.Background()
	rel := w.resolveCase(ctx, winUTF16ToRel(req.fileNamePtr))
	isDir := uint32(req.createOpts)&winFileDirectoryFile != 0 || uint32(req.fileAttrs)&fileAttrDirectory != 0
	if isDir {
		if err := w.client.Mkdir(ctx, rel, 0o755, false); err != nil {
			return mapErrToNTStatus(err)
		}
	} else {
		// Create is only sent for a name that does not exist yet, so the
		// file is made exclusively and an older one is never replaced.
		wb := w.client.NewWriteBuffer(rel, true, true, true, nil)
		if err := w.client.FlushWriteBuffer(ctx, wb); err != nil {
			return mapErrToNTStatus(err)
		}
	}
	st, err := w.client.Stat(ctx, rel)
	if err != nil {
		return mapErrToNTStatus(err)
	}
	fc := w.addCtx(newWinFileCtx(w.client, rel, isDir, st.ReadOnly))
	*(*uintptr)(req.pCtxPtr) = fc.id
	w.fillFileInfo(ctx, fc, req.fileInfoPtr)
	w.created(rel, st)
	return statusSuccess
}

func winOpenCB(fsPtr uintptr, fileNamePtr unsafe.Pointer, createOpts, _ uintptr, pCtxPtr, fileInfoPtr unsafe.Pointer) uintptr {
	w := lookupWinFS(fsPtr)
	if w == nil {
		return statusDeviceNotReady
	}
	if pCtxPtr == nil {
		return statusInvalidParameter
	}
	ctx := context.Background()
	rel := w.resolveCase(ctx, winUTF16ToRel(fileNamePtr))
	// Writes still waiting in an open file belong to its size.
	if err := w.flushOpenWrites(rel); err != nil {
		return mapErrToNTStatus(err)
	}
	st, err := w.client.Stat(ctx, rel)
	if err != nil {
		return mapErrToNTStatus(err)
	}
	isDir := st.Kind == kongproto.WSFSKindDir
	if uint32(createOpts)&winFileDirectoryFile != 0 && !isDir {
		return statusNotADirectory
	}
	fc := w.openCtx(rel, isDir, st.ReadOnly)
	*(*uintptr)(pCtxPtr) = fc.id
	w.fillFileInfo(ctx, fc, fileInfoPtr)
	return statusSuccess
}

// winOverwriteCB answers Overwrite, which WinFsp calls with six words. The
// file attributes, the flag for replacing them and the allocation size are
// not used.
func winOverwriteCB(fsPtr, ctxID, _ uintptr, _, _ uintptr, fileInfoPtr unsafe.Pointer) uintptr {
	w := lookupWinFS(fsPtr)
	if w == nil {
		return statusDeviceNotReady
	}
	fc := w.getCtx(ctxID)
	if fc == nil {
		return statusInvalidParameter
	}
	if fc.isDir {
		return statusFileIsADirectory
	}
	if fc.readOnly {
		return statusAccessDenied
	}
	ctx := context.Background()
	rel := fc.path()
	if err := fc.flush(ctx, w.client); err != nil {
		return mapErrToNTStatus(err)
	}
	if err := w.client.Truncate(ctx, rel, 0); err != nil {
		return mapErrToNTStatus(err)
	}
	w.fillFileInfo(ctx, fc, fileInfoPtr)
	w.written(rel)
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
	rel := fc.path()
	// This is the last point at which the writes of a closing program are
	// sent. Windows has no way to report a failure from here.
	_ = fc.flush(ctx, w.client)
	if uint32(flags)&winCleanupDeleteFlag == 0 || rel == "." || isVirtualGitPath(rel) {
		return 0
	}
	if err := w.client.Remove(ctx, rel, false); err == nil {
		w.deleted(rel)
		if fc.isDir {
			w.forgetDirs(rel)
		}
	}
	return 0
}

func winCloseCB(fsPtr, ctxID uintptr) uintptr {
	w := lookupWinFS(fsPtr)
	if w == nil {
		return 0
	}
	if fc := w.closeCtx(ctxID); fc != nil {
		// One more try for writes that could not be sent at cleanup.
		_ = fc.flush(context.Background(), w.client)
	}
	return 0
}

// winReadCB answers Read, which WinFsp calls with six words: file system,
// file context, buffer, offset, length and bytes transferred.
func winReadCB(fsPtr, ctxID uintptr, bufPtr unsafe.Pointer, offset, length uintptr, pBytesPtr unsafe.Pointer) uintptr {
	return handleWinRead(fsPtr, ctxID, bufPtr, int64(offset), int(uint32(length)), pBytesPtr)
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
	if fc.isDir || length <= 0 {
		return statusSuccess
	}
	if offset < 0 || bufPtr == nil {
		return statusInvalidParameter
	}
	ctx := context.Background()
	rel := fc.path()
	// Writes go to the workspace host in batches, so the ones still waiting
	// in the file are sent first: a read must not return what was there
	// before them.
	if err := w.flushOpenWrites(rel); err != nil {
		return mapErrToNTStatus(err)
	}
	st, err := w.client.Stat(ctx, rel)
	if err != nil {
		return mapErrToNTStatus(err)
	}
	if offset >= st.Size {
		// The answer a local disk gives for a read past the end of a file.
		return statusEndOfFile
	}
	data, _, err := w.client.ReadAt(ctx, rel, offset, length)
	if err != nil {
		return mapErrToNTStatus(err)
	}
	n := copy(unsafe.Slice((*byte)(bufPtr), length), data)
	if pBytesPtr != nil {
		*(*uint32)(pBytesPtr) = uint32(n)
	}
	return statusSuccess
}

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

// handleWinWrite answers Write, whose nine words are unpacked by
// winWriteEntryFn: file system, file context, buffer, offset, length, the
// write-to-end-of-file flag, the constrained-I/O flag, bytes transferred and
// file information.
func handleWinWrite(req winWriteArgs) uintptr {
	w := lookupWinFS(req.fsPtr)
	if w == nil {
		return statusDeviceNotReady
	}
	fc := w.getCtx(req.ctxID)
	if fc == nil {
		return statusInvalidParameter
	}
	if req.pBytesPtr != nil {
		*(*uint32)(req.pBytesPtr) = 0
	}
	if fc.isDir || fc.readOnly {
		return statusAccessDenied
	}
	if req.length == 0 {
		return statusSuccess
	}
	if req.bufPtr == nil {
		return statusInvalidParameter
	}
	offset, length := req.offset, req.length
	rel := fc.path()
	if req.writeToEnd || req.constrainedIO {
		// A write to the end arrives with -1 as its offset, and a
		// constrained write must leave the file size as it is, so both
		// need the current size. The size is only known once the writes
		// waiting in the file have been sent.
		if err := fc.flush(context.Background(), w.client); err != nil {
			return mapErrToNTStatus(err)
		}
		st, err := w.client.Stat(context.Background(), rel)
		if err != nil {
			return mapErrToNTStatus(err)
		}
		if req.writeToEnd {
			offset = st.Size
		}
		if req.constrainedIO {
			if offset < 0 || offset >= st.Size {
				return statusSuccess
			}
			length = min(length, int(st.Size-offset))
		}
	}
	if offset < 0 {
		return statusInvalidParameter
	}
	src := unsafe.Slice((*byte)(req.bufPtr), length)
	if err := fc.stage(context.Background(), w.client, offset, src); err != nil {
		return mapErrToNTStatus(err)
	}
	w.written(rel)
	if req.pBytesPtr != nil {
		*(*uint32)(req.pBytesPtr) = uint32(length)
	}
	w.fillFileInfo(context.Background(), fc, req.fileInfoPtr)
	return statusSuccess
}

func winFlushCB(fsPtr, ctxID uintptr, fileInfoPtr unsafe.Pointer) uintptr {
	w := lookupWinFS(fsPtr)
	if w == nil {
		return statusDeviceNotReady
	}
	ctx := context.Background()
	// WinFsp passes no file context when the whole volume is flushed.
	if ctxID == 0 {
		if err := w.flushAllOpenWrites(); err != nil {
			return mapErrToNTStatus(err)
		}
		return statusSuccess
	}
	fc := w.getCtx(ctxID)
	if fc == nil {
		return statusInvalidParameter
	}
	if err := fc.flush(ctx, w.client); err != nil {
		return mapErrToNTStatus(err)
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
	rel := fc.path()
	st, err := fc.stat(context.Background(), w.client)
	if err != nil {
		return mapErrToNTStatus(err)
	}
	if fileInfoPtr != nil {
		fillWinFileInfo(unsafe.Slice((*byte)(fileInfoPtr), 72), st, rel == wsfsclient.VirtualNoIndexFile)
	}
	return statusSuccess
}

// winSetFileSizeCB answers SetFileSize, which WinFsp calls with five words.
func winSetFileSizeCB(fsPtr, ctxID, newSize, setAlloc uintptr, fileInfoPtr unsafe.Pointer) uintptr {
	w := lookupWinFS(fsPtr)
	if w == nil {
		return statusDeviceNotReady
	}
	fc := w.getCtx(ctxID)
	if fc == nil {
		return statusInvalidParameter
	}
	ctx := context.Background()
	rel := fc.path()
	// The writes waiting in this handle were made before this change and
	// are subject to it. Sent afterwards, they would bring back what the
	// new size cuts off.
	if err := fc.flush(ctx, w.client); err != nil {
		return mapErrToNTStatus(err)
	}
	st, err := w.client.Stat(ctx, rel)
	if err != nil {
		return mapErrToNTStatus(err)
	}
	size := int64(newSize)
	// The workspace host keeps no allocation size. Raising it changes
	// nothing there; one that drops below the file end cuts the file, as it
	// does on NTFS.
	if size < 0 {
		return statusInvalidParameter
	}
	if fc.isDir || (byte(setAlloc) != 0 && size >= st.Size) {
		w.fillFileInfo(ctx, fc, fileInfoPtr)
		return statusSuccess
	}
	if fc.readOnly {
		return statusAccessDenied
	}
	if err := w.client.Truncate(ctx, rel, size); err != nil {
		return mapErrToNTStatus(err)
	}
	w.fillFileInfo(ctx, fc, fileInfoPtr)
	w.written(rel)
	return statusSuccess
}

// winCanDeleteCB answers CanDelete, which WinFsp calls with three words. The
// name it passes is not used: WinFsp spells names its own way, and the open
// file knows the name the host has.
func winCanDeleteCB(fsPtr, ctxID uintptr, _ unsafe.Pointer) uintptr {
	w := lookupWinFS(fsPtr)
	if w == nil {
		return statusDeviceNotReady
	}
	fc := w.getCtx(ctxID)
	if fc == nil {
		return statusInvalidParameter
	}
	rel := fc.path()
	if rel == "." || isVirtualGitPath(rel) {
		return statusAccessDenied
	}
	if fc.readOnly {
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

// winRenameCB answers Rename, which WinFsp calls with five words.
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
	// ReplaceIfExists is a C BOOLEAN: only the low byte is defined.
	replace := byte(replaceIfExists) != 0
	ctx := context.Background()
	oldRel = w.resolveCase(ctx, oldRel)
	newRel = w.resolveCase(ctx, newRel)
	if strings.EqualFold(oldRel, newRel) {
		// Only the case of the name changes. The last part of the new name
		// is the spelling Windows was asked for.
		dir, _ := parentAndName(newRel)
		_, name := parentAndName(winUTF16ToRel(newFileNamePtr))
		newRel = name
		if dir != "." {
			newRel = dir + "/" + name
		}
		if newRel == oldRel {
			return statusSuccess
		}
	}
	// The writes waiting in the old name belong to the file being moved
	// and go out under that name. A file that the move replaces must not
	// receive writes afterwards either.
	if err := w.flushOpenWrites(oldRel); err != nil {
		return mapErrToNTStatus(err)
	}
	if replace {
		if err := w.flushOpenWrites(newRel); err != nil {
			return mapErrToNTStatus(err)
		}
	}
	if err := w.client.Rename(ctx, oldRel, newRel, replace); err != nil {
		return mapErrToNTStatus(err)
	}
	// The open file follows its name, so that later writes find it.
	fc := w.getCtx(ctxID)
	if fc != nil {
		w.moveCtx(fc, newRel)
	}
	w.deleted(oldRel)
	if st, err := w.client.Stat(ctx, newRel); err == nil {
		w.created(newRel, st)
	}
	if fc != nil && fc.isDir {
		w.movedDir(oldRel, newRel)
	}
	return statusSuccess
}

// winReadDirectoryCB answers ReadDirectory, which WinFsp calls with seven
// words. The pattern is not passed on: Windows matches it itself.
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
	entries, err := w.readDir(context.Background(), fc.path())
	if err != nil {
		return mapErrToNTStatus(err)
	}
	// A call that ran out of buffer resumes after the last name it got.
	marker := winUTF16ToRel(markerPtr)
	pastMarker := marker == "."
	bufLen := uintptr(uint32(length))
	full := false
	for _, ent := range entries {
		if !pastMarker {
			if ent.Name == marker {
				pastMarker = true
			}
			continue
		}
		// FSP_FSCTL_DIR_INFO is a 104-byte header with the file
		// information at offset 8, followed by the name without a
		// terminator.
		nameU16 := utf16.Encode([]rune(ent.Name))
		raw := make([]byte, 104+len(nameU16)*2)
		binary.LittleEndian.PutUint16(raw[0:2], uint16(len(raw)))
		fillWinFileInfo(raw[8:80], ent.Stat, ent.Name == wsfsclient.VirtualNoIndexFile)
		for i, ch := range nameU16 {
			binary.LittleEndian.PutUint16(raw[104+i*2:106+i*2], ch)
		}
		added, _, _ := procFspAddDir.Call(uintptr(unsafe.Pointer(&raw[0])), uintptr(bufPtr), bufLen, uintptr(pBytesPtr))
		// The answer is a C BOOLEAN: only the low byte is defined.
		if byte(added) == 0 {
			full = true
			break
		}
	}
	if !full {
		// A null entry marks the end of the listing.
		_, _, _ = procFspAddDir.Call(0, uintptr(bufPtr), bufLen, uintptr(pBytesPtr))
	}
	return statusSuccess
}
