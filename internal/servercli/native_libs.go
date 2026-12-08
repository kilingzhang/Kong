//go:build !ios && !android

package servercli

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// ensureBundledNativeLib pins envName to a bundled library adjacent to the
// running binary (Contents/{Resources,Frameworks} on macOS or . / lib on Windows)
// when not already specified.
func ensureBundledNativeLib(envName, darwinLib, winLib string) {
	if strings.TrimSpace(os.Getenv(envName)) != "" {
		return
	}
	var libName string
	var subdirs []string
	switch runtime.GOOS {
	case "darwin":
		libName = darwinLib
		subdirs = []string{"Resources", "Frameworks"}
	case "windows":
		libName = winLib
		subdirs = []string{"", "lib"}
	default:
		return
	}
	if libName == "" {
		return
	}
	exe, err := os.Executable()
	if err != nil || exe == "" {
		return
	}
	bases := []string{filepath.Dir(exe), filepath.Dir(filepath.Dir(exe))}
	if realExe, rErr := filepath.EvalSymlinks(exe); rErr == nil && realExe != exe {
		bases = append(bases, filepath.Dir(realExe), filepath.Dir(filepath.Dir(realExe)))
	}
	for _, base := range bases {
		for _, sub := range subdirs {
			cand := filepath.Join(base, sub, libName)
			if info, sErr := os.Stat(cand); sErr == nil && !info.IsDir() {
				_ = os.Setenv(envName, cand)
				return
			}
		}
	}
}

// ensureBundledIrohLib pins MYGO_NATIVE_IROHP2P to the enclosing app bundle's
// libIrohp2p.dylib when running from Contents/Helpers/kong (outside Contents/MacOS)
// so standalone CLI invocations on any machine find the signed library cleanly.
func ensureBundledIrohLib() {
	ensureBundledNativeLib("MYGO_NATIVE_IROHP2P", "libIrohp2p.dylib", "Irohp2p.dll")
}

// ensureBundledWinHostLib pins MYGO_NATIVE_WINHOST to Winhost.dll adjacent to
// Kong.exe or kong.exe on Windows.
func ensureBundledWinHostLib() {
	ensureBundledNativeLib("MYGO_NATIVE_WINHOST", "", "Winhost.dll")
}
