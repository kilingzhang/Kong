//go:build windows && (amd64 || arm64)

package wsfsmount

import "unsafe"

// The WinFsp 2.x C ABI passes the read/write offset as a single UINT64 on
// 64-bit Windows.

func winReadCB(fsPtr, ctxID uintptr, bufPtr unsafe.Pointer, offset, length uintptr, pBytesPtr unsafe.Pointer) uintptr {
	return handleWinRead(fsPtr, ctxID, bufPtr, int64(offset), int(uint32(length)), pBytesPtr)
}
