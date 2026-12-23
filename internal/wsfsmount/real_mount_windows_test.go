//go:build windows && (amd64 || arm64)

package wsfsmount_test

import (
	"errors"
	"os"
	"sync"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"kong/internal/wsfsmount"
)

// realMountMemoryLimit is the most memory the test process may commit while a
// real WinFsp mount answers Windows.
//
// WinFsp passes the length of a read or a write as a 32-bit value inside a
// 64-bit word, so one wrong read of that word turns a small request into a
// huge allocation. A test run without a limit once used up the whole commit
// charge of the machine it ran on, which then stopped responding. The limit
// is far above what the tests need and far below what can trouble a machine:
// such an allocation now fails inside this process.
const realMountMemoryLimit = 4 << 30

var (
	memoryLimitOnce sync.Once
	// memoryLimitJob is kept open, because the limit holds only while the
	// process belongs to the job.
	memoryLimitJob windows.Handle
	memoryLimitErr error
)

// limitTestProcessMemory holds the test process to realMountMemoryLimit. It
// fails the test when the limit cannot be applied, because a real WinFsp
// mount must not run without it.
func limitTestProcessMemory(t *testing.T) {
	t.Helper()
	memoryLimitOnce.Do(func() {
		job, err := windows.CreateJobObject(nil, nil)
		if err != nil {
			memoryLimitErr = err
			return
		}
		memoryLimitJob = job
		var info windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
		info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_PROCESS_MEMORY
		info.ProcessMemoryLimit = realMountMemoryLimit
		_, err = windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
			uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info)))
		if err != nil {
			memoryLimitErr = err
			return
		}
		memoryLimitErr = windows.AssignProcessToJobObject(job, windows.CurrentProcess())
	})
	if memoryLimitErr != nil {
		t.Fatalf("the real WinFsp tests run only under a memory limit on the test process: %v", memoryLimitErr)
	}
}

// TestRealWinFspMount needs a machine with WinFsp installed and is skipped by
// default:
//
//	KONG_REAL_WINFSP_MOUNT=1 go test ./internal/wsfsmount -run TestRealWinFspMount -v -count=1
func TestRealWinFspMount(t *testing.T) {
	if os.Getenv("KONG_REAL_WINFSP_MOUNT") != "1" {
		t.Skip("set KONG_REAL_WINFSP_MOUNT=1 on a Windows machine with WinFsp installed")
	}
	limitTestProcessMemory(t)
	mounter := wsfsmount.NewMounter(t.TempDir())
	ready, status := mounter.CheckAvailable()
	if !ready {
		t.Fatalf("WinFsp is not available: status=%q", status)
	}
	t.Logf("CheckAvailable: ready, status=%q", status)
	runRealMountRoundTrip(t, mounter)
}

// TestRealWinFspMountsAgain needs what TestRealWinFspMount needs.
func TestRealWinFspMountsAgain(t *testing.T) {
	if os.Getenv("KONG_REAL_WINFSP_MOUNT") != "1" {
		t.Skip("set KONG_REAL_WINFSP_MOUNT=1 on a Windows machine with WinFsp installed")
	}
	limitTestProcessMemory(t)
	mounter := wsfsmount.NewMounter(t.TempDir())
	requireRealMounter(t, mounter, "WinFsp")
	runRealMountAgain(t, mounter)
}

// TestRealWinFspReportedChanges needs what TestRealWinFspMount needs. Run it
// with KONG_REAL_WINFSP_MOUNT=1 and -run TestRealWinFspReportedChanges.
func TestRealWinFspReportedChanges(t *testing.T) {
	if os.Getenv("KONG_REAL_WINFSP_MOUNT") != "1" {
		t.Skip("set KONG_REAL_WINFSP_MOUNT=1 on a Windows machine with WinFsp installed")
	}
	limitTestProcessMemory(t)
	mounter := wsfsmount.NewMounter(t.TempDir())
	requireRealMounter(t, mounter, "WinFsp")
	runRealMountReportedChanges(t, mounter)
}

// TestRealWinFspSetup validates OpenMountSetup, the action behind the "Install
// WinFsp" button. Run it on a Windows machine where WinFsp is not installed and
// point KONG_WINFSP_MSI_PATH at the bundled winfsp.msi:
//
//	KONG_REAL_WINFSP_SETUP=1 KONG_WINFSP_MSI_PATH=C:\path\winfsp.msi go test ./internal/wsfsmount -run TestRealWinFspSetup -v
func TestRealWinFspSetup(t *testing.T) {
	if os.Getenv("KONG_REAL_WINFSP_SETUP") != "1" {
		t.Skip("set KONG_REAL_WINFSP_SETUP=1 on a Windows machine without WinFsp installed")
	}
	mounter := wsfsmount.NewMounter(t.TempDir())
	if ready, _ := mounter.CheckAvailable(); ready {
		t.Fatal("WinFsp is already installed; uninstall it before running this test")
	}
	if err := wsfsmount.OpenMountSetup(); err != nil {
		t.Fatalf("OpenMountSetup: %v", err)
	}
	waitFor(t, 90*time.Second, func() error {
		if ready, status := mounter.CheckAvailable(); ready {
			t.Logf("WinFsp became ready: status=%q", status)
			return nil
		}
		return errors.New("WinFsp is not ready yet")
	})
}
