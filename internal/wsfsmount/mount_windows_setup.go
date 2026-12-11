//go:build windows && (amd64 || arm64)

package wsfsmount

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"kong/internal/kongproto"
)

const (
	// winfspMSIName is the file the Windows installer places in
	// <install dir>\drivers\winfsp.
	winfspMSIName = "winfsp.msi"
	// winfspReleasePage lists official WinFsp installers, for a Kong build that
	// does not carry one.
	winfspReleasePage = "https://winfsp.dev/rel/"
	// shellExecuteStarted is the lowest value ShellExecuteW returns for a
	// program it started.
	shellExecuteStarted = 33
)

var procShellExecuteW = windows.NewLazySystemDLL("shell32.dll").NewProc("ShellExecuteW")

// winfspInstallDirs returns the install directories the WinFsp installer
// recorded. The installer is a 32-bit package, so the 32-bit registry view is
// checked first, which is the one WinFsp's own loader reads.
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

// bundledWinFspMSIPath finds the WinFsp installer that ships with Kong. The
// staged Kong Server helper runs from the state directory, so the launcher
// passes the path in KONG_WINFSP_MSI_PATH; the desktop app and an unstaged
// helper find it beside their own executable.
func bundledWinFspMSIPath() (string, bool) {
	isMSI := func(path string) bool {
		if !strings.EqualFold(filepath.Base(path), winfspMSIName) {
			return false
		}
		info, err := os.Stat(path)
		return err == nil && !info.IsDir()
	}
	if env := strings.TrimSpace(os.Getenv(kongproto.EnvWinFspMSIPath)); env != "" && isMSI(env) {
		return env, true
	}
	if exe, err := os.Executable(); err == nil {
		if msi := filepath.Join(filepath.Dir(exe), "drivers", "winfsp", winfspMSIName); isMSI(msi) {
			return msi, true
		}
	}
	return "", false
}

// OpenMountSetup installs the WinFsp driver Kong mounts remote workspaces
// with. It starts the bundled installer through the UAC prompt and returns
// once the installer window is up; callers re-check CheckAvailable afterwards.
// A build without the bundled installer opens the official WinFsp download
// page instead.
func OpenMountSetup() error {
	msi, ok := bundledWinFspMSIPath()
	if !ok {
		return shellOpen("open", winfspReleasePage, "")
	}
	// The installer is started with the rights of an administrator, so it is
	// named by its full path: a program of the same name placed in a folder
	// of the search path must not be the one that gets them.
	msiexec := filepath.Join(os.Getenv("SystemRoot"), "System32", "msiexec.exe")
	args := fmt.Sprintf(`/i "%s" /passive /norestart`, msi)
	err := shellOpen("runas", msiexec, args)
	if errors.Is(err, windows.ERROR_CANCELLED) {
		return ErrMountSetupCanceled
	}
	return err
}

func shellOpen(verb, file, args string) error {
	verbPtr, err := windows.UTF16PtrFromString(verb)
	if err != nil {
		return err
	}
	filePtr, err := windows.UTF16PtrFromString(file)
	if err != nil {
		return err
	}
	var argsPtr *uint16
	if args != "" {
		if argsPtr, err = windows.UTF16PtrFromString(args); err != nil {
			return err
		}
	}
	ret, _, lastErr := procShellExecuteW.Call(
		0,
		uintptr(unsafe.Pointer(verbPtr)),
		uintptr(unsafe.Pointer(filePtr)),
		uintptr(unsafe.Pointer(argsPtr)),
		0,
		uintptr(windows.SW_SHOWNORMAL),
	)
	if ret >= shellExecuteStarted {
		return nil
	}
	// ShellExecuteW reports a failure twice: in its return value, and in the
	// last error, which a later successful call inside it may have cleared.
	// The last error says which failure it was, so it is preferred.
	var errno syscall.Errno
	if errors.As(lastErr, &errno) && errno != 0 {
		return errno
	}
	return fmt.Errorf("Windows did not start %q (ShellExecute %d)", file, ret)
}
