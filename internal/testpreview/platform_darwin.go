package testpreview

import (
	"crypto/sha256"
	_ "embed"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

//go:embed native/Preview.swift
var swiftSource []byte

//go:embed native/SystemPiP.h
var pipHeader []byte

func start() (*session, error) {
	if ci := strings.ToLower(os.Getenv("CI")); ci != "" && ci != "0" && ci != "false" {
		fmt.Fprintln(os.Stderr, "testpreview: CI session; running assertions without a desktop preview")
		return nil, nil
	}
	app, err := buildHelper()
	if err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp("/tmp", "mygo-pip-")
	if err != nil {
		return nil, err
	}
	cleanup := func() { _ = os.RemoveAll(dir) }
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: filepath.Join(dir, "frames.sock"), Net: "unix"})
	if err != nil {
		cleanup()
		return nil, err
	}
	defer listener.Close()
	if out, err := exec.Command("/usr/bin/open", "-n", "-g", app, "--args", filepath.Join(dir, "frames.sock")).CombinedOutput(); err != nil {
		cleanup()
		return nil, fmt.Errorf("testpreview: launch helper: %w: %s", err, out)
	}
	_ = listener.SetDeadline(time.Now().Add(20 * time.Second))
	conn, err := listener.AcceptUnix()
	if err != nil {
		cleanup()
		return nil, fmt.Errorf("testpreview: desktop helper did not connect: %w", err)
	}
	s := &session{conn: conn, decoder: json.NewDecoder(conn), cleanup: cleanup}
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	var ready receipt
	if err := s.decoder.Decode(&ready); err != nil {
		conn.Close()
		cleanup()
		return nil, fmt.Errorf("testpreview: helper startup: %w", err)
	}
	if ready.Event != "ready" || ready.Error != "" {
		conn.Close()
		cleanup()
		return nil, fmt.Errorf("testpreview: helper startup: %+v", ready)
	}
	s.pid = ready.PID
	return s, nil
}

func buildHelper() (string, error) {
	cache, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(append(append(append([]byte{}, swiftSource...), pipHeader...), []byte(runtime.GOARCH)...))
	root := filepath.Join(cache, "Kong", "test-preview", fmt.Sprintf("%x", digest[:12]))
	app := filepath.Join(root, "MyGo Test Preview.app")
	binary := filepath.Join(app, "Contents", "MacOS", "MyGoTestPreview")
	if info, err := os.Stat(binary); err == nil && info.Mode()&0111 != 0 {
		return app, nil
	}
	if err := os.MkdirAll(filepath.Dir(root), 0700); err != nil {
		return "", err
	}
	stage, err := os.MkdirTemp(filepath.Dir(root), "build-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(stage)
	stagedApp := filepath.Join(stage, "MyGo Test Preview.app")
	binDir := filepath.Join(stagedApp, "Contents", "MacOS")
	if err := os.MkdirAll(binDir, 0700); err != nil {
		return "", err
	}
	source := filepath.Join(stage, "Preview.swift")
	if err := os.WriteFile(source, swiftSource, 0600); err != nil {
		return "", err
	}
	plist := `<?xml version="1.0" encoding="UTF-8"?><plist version="1.0"><dict>
<key>CFBundleExecutable</key><string>MyGoTestPreview</string>
<key>CFBundleIdentifier</key><string>dev.kong.mygo-test-preview</string>
<key>CFBundleName</key><string>MyGo Test Preview</string>
<key>CFBundlePackageType</key><string>APPL</string>
<key>LSMinimumSystemVersion</key><string>15.0</string>
<key>LSUIElement</key><true/>
<key>NSPrincipalClass</key><string>NSApplication</string>
</dict></plist>`
	if err := os.WriteFile(filepath.Join(stagedApp, "Contents", "Info.plist"), []byte(plist), 0600); err != nil {
		return "", err
	}
	header := filepath.Join(stage, "SystemPiP.h")
	if err := os.WriteFile(header, pipHeader, 0600); err != nil {
		return "", err
	}
	fmt.Fprintln(os.Stderr, "testpreview: building macOS system PiP helper")
	arch := runtime.GOARCH
	if arch == "amd64" {
		arch = "x86_64"
	}
	if out, err := exec.Command("/usr/bin/xcrun", "swiftc", "-target", arch+"-apple-macos15.0", "-swift-version", "5", "-O", "-import-objc-header", header, "-F/System/Library/PrivateFrameworks", "-framework", "PIP", source, "-o", filepath.Join(binDir, "MyGoTestPreview")).CombinedOutput(); err != nil {
		return "", fmt.Errorf("testpreview: Swift build: %w\n%s", err, out)
	}
	if out, err := exec.Command("/usr/bin/codesign", "--force", "--sign", "-", stagedApp).CombinedOutput(); err != nil {
		return "", fmt.Errorf("testpreview: sign helper: %w: %s", err, out)
	}
	if err := os.Rename(stage, root); err != nil {
		if _, exists := os.Stat(binary); exists != nil {
			return "", err
		}
	}
	return app, nil
}
