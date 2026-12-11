//go:build windows && (amd64 || arm64)

package wsfsmount

import (
	"encoding/binary"
	"reflect"
	"syscall"
	"testing"

	"kong/internal/wsfsclient"
)

// WinFsp passes every callback a fixed list of words and reads the answer
// from fixed slots. A callback that takes the wrong number of words reads
// each later argument from the wrong slot: Read once took its length from a
// pointer, turned a 23-byte request into a two-terabyte one and used up the
// memory of the machine it ran on.
//
// The numbers below are the parameter counts of FSP_FILE_SYSTEM_INTERFACE
// in winfsp.h (WinFsp 2.2). On 64-bit Windows every C argument of these
// callbacks occupies exactly one word.
func TestWinFspCallbacksTakeOneWordPerCArgument(t *testing.T) {
	fs := &winFspFS{}
	fs.initInterfaceCallbacks()
	cases := []struct {
		name   string
		slot   int
		fn     any
		shared uintptr
		words  int
	}{
		{"GetVolumeInfo", 0, winGetVolumeInfoCB, 0, 2},
		{"GetSecurityByName", 2, winGetSecurityByNameCB, 0, 5},
		{"Create", 3, winCreateEntryFn, winCreateEntry, 9},
		{"Open", 4, winOpenCB, 0, 6},
		{"Overwrite", 5, winOverwriteCB, 0, 6},
		{"Cleanup", 6, winCleanupCB, 0, 4},
		{"Close", 7, winCloseCB, 0, 2},
		{"Read", 8, winReadCB, 0, 6},
		{"Write", 9, winWriteEntryFn, winWriteEntry, 9},
		{"Flush", 10, winFlushCB, 0, 3},
		{"GetFileInfo", 11, winGetFileInfoCB, 0, 3},
		{"SetBasicInfo", 12, winSetBasicInfoEntryFn, winSetBasicInfoEntry, 8},
		{"SetFileSize", 13, winSetFileSizeCB, 0, 5},
		{"CanDelete", 14, winCanDeleteCB, 0, 3},
		{"Rename", 15, winRenameCB, 0, 5},
		{"ReadDirectory", 18, winReadDirectoryCB, 0, 7},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			typ := reflect.TypeOf(tc.fn)
			if typ.Kind() != reflect.Func {
				t.Fatalf("%s is not a function", tc.name)
			}
			if got := typ.NumIn(); got != tc.words {
				t.Fatalf("%s takes %d words, want %d", tc.name, got, tc.words)
			}
			for i := 0; i < typ.NumIn(); i++ {
				if kind := typ.In(i).Kind(); kind != reflect.Uintptr && kind != reflect.UnsafePointer {
					t.Fatalf("%s argument %d is %s, want one word", tc.name, i, kind)
				}
			}
			if typ.NumOut() != 1 || typ.Out(0).Kind() != reflect.Uintptr {
				t.Fatalf("%s must return one uintptr", tc.name)
			}
			if tc.shared != 0 {
				if fs.ifacePtrs[tc.slot] != tc.shared {
					t.Fatalf("slot %d does not hold the shared entry", tc.slot)
				}
				return
			}
			if fs.ifacePtrs[tc.slot] != syscall.NewCallback(tc.fn) {
				t.Fatalf("slot %d does not hold %s", tc.slot, tc.name)
			}
		})
	}
	// Slots Kong leaves empty tell WinFsp the operation is unsupported.
	for _, slot := range []int{1, 16, 17, 19} {
		if fs.ifacePtrs[slot] != 0 {
			t.Fatalf("slot %d must stay empty", slot)
		}
	}
}

// The offsets come from FSP_FSCTL_VOLUME_PARAMS in fsctl.h: the file
// information timeout follows IrpCapacity, the flags follow it, and the file
// system name follows the 192-WCHAR prefix.
func TestWinFspVolumeParamsFieldsSitAtTheirOffsets(t *testing.T) {
	fs := &winFspFS{}
	fs.initVolumeParams()
	b := fs.volumeParams
	if got := binary.LittleEndian.Uint16(b[0:2]); got != winfspVolumeParamsSize {
		t.Fatalf("Version = %d, want %d", got, winfspVolumeParamsSize)
	}
	if got := binary.LittleEndian.Uint32(b[24:32]); got != 0 {
		t.Fatalf("IrpTimeout and IrpCapacity = %#x, want the WinFsp defaults of 0", got)
	}
	if got := binary.LittleEndian.Uint32(b[32:36]); got != 1000 {
		t.Fatalf("FileInfoTimeout = %d, want 1000", got)
	}
	flags := binary.LittleEndian.Uint32(b[36:40])
	if want := uint32(1<<1 | 1<<2 | 1<<14); flags != want {
		t.Fatalf("Flags = %#b, want %#b", flags, want)
	}
	if got := winUTF16Bytes(b[40:424]); got != "" {
		t.Fatalf("Prefix = %q, want it empty for a directory mount", got)
	}
	if got := winUTF16Bytes(b[424:456]); got != "KongWSFS" {
		t.Fatalf("FileSystemName = %q, want KongWSFS", got)
	}
}

func winUTF16Bytes(b []byte) string {
	var out []rune
	for i := 0; i+1 < len(b); i += 2 {
		if r := rune(binary.LittleEndian.Uint16(b[i : i+2])); r != 0 {
			out = append(out, r)
		}
	}
	return string(out)
}

// Every mount registers the same callback entries. One made per mount would
// spend one of the limited callback slots each time.
func TestWinFspMountsShareCallbackEntries(t *testing.T) {
	client := wsfsclient.New(wsfsclient.Options{})
	first := newWinFspFS(client, "repo", t.TempDir())
	second := newWinFspFS(client, "repo", t.TempDir())
	if first.ifacePtrs != second.ifacePtrs {
		t.Fatal("two mounts registered different callback entries")
	}
}
