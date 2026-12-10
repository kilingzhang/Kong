//go:build darwin && !ios

package wsfsmount

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"kong/internal/kongproto"
	"kong/internal/wsfsclient"
)

const fskitBundleID = "com.kilingzhang.kong.fskit"

type darwinFSKitMounter struct {
	stateDir string
}

func newPlatformMounter(stateDir string) Mounter {
	return &darwinFSKitMounter{stateDir: stateDir}
}

// CheckAvailable checks whether the KongFSKitExtension appex is registered and
// enabled via macOS pluginkit / FSKit.
func (m *darwinFSKitMounter) CheckAvailable() (bool, string) {
	if override := strings.TrimSpace(os.Getenv("KONG_FSKIT_TEST_SOCKET")); override != "" {
		return true, kongproto.AttachedWorkspaceStatusReady
	}
	out, err := exec.Command("pluginkit", "-m", "-v", "-i", fskitBundleID).CombinedOutput()
	text := string(out)
	if err != nil || !strings.Contains(text, fskitBundleID) {
		return false, kongproto.AttachedWorkspaceStatusFSKitMissing
	}
	// Disabled extensions show `- ` or `(disabled)` in pluginkit output; `+ ` indicates enabled.
	if strings.Contains(text, "\n-") || strings.HasPrefix(strings.TrimSpace(text), "-") || strings.Contains(strings.ToLower(text), "disabled") {
		return false, kongproto.AttachedWorkspaceStatusFSKitDisabled
	}
	if !strings.Contains(text, "+") {
		return false, kongproto.AttachedWorkspaceStatusFSKitDisabled
	}
	return true, kongproto.AttachedWorkspaceStatusReady
}

type fskitBridgeReq struct {
	Op        string `json:"op"` // "stat" | "readdir" | "read" | "write" | "mkdir" | "rename" | "remove" | "truncate"
	Path      string `json:"path"`
	NewPath   string `json:"new_path,omitempty"`
	Offset    int64  `json:"offset,omitempty"`
	Length    int    `json:"length,omitempty"`
	DataB64   string `json:"data_b64,omitempty"`
	Mode      uint32 `json:"mode,omitempty"`
	Create    bool   `json:"create,omitempty"`
	Truncate  bool   `json:"truncate,omitempty"`
	Exclusive bool   `json:"exclusive,omitempty"`
	Recursive bool   `json:"recursive,omitempty"`
	Size      int64  `json:"size,omitempty"`
}

type fskitBridgeResp struct {
	OK      bool                     `json:"ok"`
	Error   string                   `json:"error,omitempty"`
	Stat    *kongproto.WSFSStat      `json:"stat,omitempty"`
	Entries []kongproto.WSFSDirEntry `json:"entries,omitempty"`
	DataB64 string                   `json:"data_b64,omitempty"`
	EOF     bool                     `json:"eof,omitempty"`
}

func (m *darwinFSKitMounter) Mount(ctx context.Context, client *wsfsclient.Client, repoName string) (*MountHandle, error) {
	if client == nil {
		return nil, wrapUnavailable(kongproto.AttachedWorkspaceStatusFSKitMissing, "wsfs client is nil")
	}
	if ok, st := m.CheckAvailable(); !ok {
		return nil, wrapUnavailable(st, "KongFSKitExtension is not available or disabled in System Settings -> General -> Login Items & Extensions -> File System Extensions")
	}

	att := client.Attachment()
	parentDir, targetPath := mountTargetPath(m.stateDir, att.AttachmentID, repoName)
	if err := os.MkdirAll(targetPath, 0o700); err != nil {
		return nil, err
	}

	sockPath := filepath.Join(parentDir, "fskit.sock")
	_ = os.Remove(sockPath)
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		_ = os.RemoveAll(parentDir)
		return nil, fmt.Errorf("listen fskit bridge socket: %w", err)
	}
	_ = os.Chmod(sockPath, 0o600)

	bridge := &fskitSocketBridge{
		client:   client,
		listener: ln,
		handles:  make(map[string]*wsfsclient.WriteBuffer),
	}
	go bridge.serve()

	// Mount kongws:// Unix-socket backed volume with MNT_DONTBROWSE (`nobrowse`) when invoked outside test override.
	mounted := false
	if strings.TrimSpace(os.Getenv("KONG_FSKIT_TEST_SOCKET")) == "" {
		urlStr := "kongws://" + urlEscapeSocket(sockPath)
		cmd := exec.CommandContext(ctx, "mount", "-t", "kongws", "-o", "nobrowse", urlStr, targetPath)
		if out, mErr := cmd.CombinedOutput(); mErr != nil {
			_ = bridge.close()
			_ = os.RemoveAll(parentDir)
			return nil, wrapUnavailable(kongproto.AttachedWorkspaceStatusFSKitDisabled, fmt.Sprintf("fskit mount failed: %v (%s)", mErr, strings.TrimSpace(string(out))))
		}
		mounted = true
	}

	return &MountHandle{
		AttachmentID: att.AttachmentID,
		MountRoot:    targetPath,
		Client:       client,
		unmountFn: func(force bool) error {
			var uErr error
			if mounted {
				args := []string{targetPath}
				if force {
					args = []string{"-f", targetPath}
				}
				uErr = exec.Command("umount", args...).Run()
				if uErr != nil && !force {
					uErr = exec.Command("diskutil", "unmount", "force", targetPath).Run()
				}
			}
			_ = bridge.close()
			_ = os.RemoveAll(parentDir)
			return uErr
		},
	}, nil
}

func urlEscapeSocket(sock string) string {
	return strings.ReplaceAll(sock, "/", "%2F")
}

type fskitSocketBridge struct {
	client   *wsfsclient.Client
	listener net.Listener

	mu      sync.Mutex
	closed  bool
	handles map[string]*wsfsclient.WriteBuffer
}

func (b *fskitSocketBridge) close() error {
	b.mu.Lock()
	b.closed = true
	clear(b.handles)
	b.mu.Unlock()
	return b.listener.Close()
}

func (b *fskitSocketBridge) serve() {
	for {
		conn, err := b.listener.Accept()
		if err != nil {
			return
		}
		go b.handleConn(conn)
	}
}

func (b *fskitSocketBridge) handleConn(conn net.Conn) {
	defer conn.Close()
	sc := bufio.NewScanner(conn)
	sc.Buffer(make([]byte, 0, 64<<10), 8<<20)
	enc := json.NewEncoder(conn)

	for sc.Scan() {
		var req fskitBridgeReq
		if err := json.Unmarshal(sc.Bytes(), &req); err != nil {
			_ = enc.Encode(fskitBridgeResp{OK: false, Error: err.Error()})
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		resp := b.dispatch(ctx, req)
		cancel()
		if err := enc.Encode(resp); err != nil {
			return
		}
	}
}

func (b *fskitSocketBridge) dispatch(ctx context.Context, req fskitBridgeReq) fskitBridgeResp {
	switch req.Op {
	case "stat":
		st, err := b.client.Stat(ctx, req.Path)
		if err != nil {
			return fskitBridgeResp{Error: err.Error()}
		}
		return fskitBridgeResp{OK: true, Stat: &st}
	case "readdir":
		entries, err := b.client.ReaddirPlus(ctx, req.Path)
		if err != nil {
			return fskitBridgeResp{Error: err.Error()}
		}
		return fskitBridgeResp{OK: true, Entries: entries}
	case "read":
		data, eof, err := b.client.ReadAt(ctx, req.Path, req.Offset, req.Length)
		if err != nil {
			return fskitBridgeResp{Error: err.Error()}
		}
		return fskitBridgeResp{OK: true, DataB64: base64.StdEncoding.EncodeToString(data), EOF: eof}
	case "write":
		raw, err := base64.StdEncoding.DecodeString(req.DataB64)
		if err != nil {
			return fskitBridgeResp{Error: err.Error()}
		}
		var modePtr *uint32
		if req.Mode != 0 {
			m := req.Mode
			modePtr = &m
		}
		wb := b.client.NewWriteBuffer(req.Path, req.Create, req.Truncate, req.Exclusive, modePtr)
		if err := b.client.StageWrite(ctx, wb, req.Offset, raw); err != nil {
			return fskitBridgeResp{Error: err.Error()}
		}
		if err := b.client.FlushWriteBuffer(ctx, wb); err != nil {
			return fskitBridgeResp{Error: err.Error()}
		}
		return fskitBridgeResp{OK: true}
	case "truncate":
		if err := b.client.Truncate(ctx, req.Path, req.Size); err != nil {
			return fskitBridgeResp{Error: err.Error()}
		}
		return fskitBridgeResp{OK: true}
	case "mkdir":
		if err := b.client.Mkdir(ctx, req.Path, req.Mode, false); err != nil {
			return fskitBridgeResp{Error: err.Error()}
		}
		return fskitBridgeResp{OK: true}
	case "rename":
		if err := b.client.Rename(ctx, req.Path, req.NewPath, true); err != nil {
			return fskitBridgeResp{Error: err.Error()}
		}
		return fskitBridgeResp{OK: true}
	case "remove":
		if err := b.client.Remove(ctx, req.Path, req.Recursive); err != nil {
			return fskitBridgeResp{Error: err.Error()}
		}
		return fskitBridgeResp{OK: true}
	default:
		return fskitBridgeResp{Error: fmt.Sprintf("unsupported op %q", req.Op)}
	}
}

// OpenFileSystemExtensionsSettings registers a bundled KongFSKitExtension
// if present and opens macOS System Settings -> Login Items & Extensions.
func OpenFileSystemExtensionsSettings() error {
	if exe, err := os.Executable(); err == nil {
		// Try standard app layout: Kong.app/Contents/MacOS/<bin> -> ../Extensions/KongFSKitExtension.appex
		appex := filepath.Clean(filepath.Join(filepath.Dir(exe), "..", "Extensions", "KongFSKitExtension.appex"))
		if _, statErr := os.Stat(appex); statErr == nil {
			_ = exec.Command("pluginkit", "-a", appex).Run()
		}
	}
	//archlint:allow ARCH-TCC macOS Login Items & Extensions pane is outside TCC permissionflow
	if err := exec.Command("open", "x-apple.systempreferences:com.apple.LoginItems-Settings.extension").Start(); err == nil {
		return nil
	}
	//archlint:allow ARCH-TCC macOS Extensions pane fallback is outside TCC permissionflow
	return exec.Command("open", "x-apple.systempreferences:com.apple.ExtensionsPreferences").Start()
}

// CleanOrphanMounts unmounts leftover FSKit mounts in <stateDir>/ws on startup.
func CleanOrphanMounts(stateDir string) {
	wsDir := filepath.Join(strings.TrimSpace(stateDir), "ws")
	entries, err := os.ReadDir(wsDir)
	if err != nil {
		return
	}
	for _, ent := range entries {
		attDir := filepath.Join(wsDir, ent.Name())
		if subEntries, err := os.ReadDir(attDir); err == nil {
			for _, sub := range subEntries {
				mp := filepath.Join(attDir, sub.Name())
				_ = syscall.Unmount(mp, 0)
			}
		}
		_ = os.RemoveAll(attDir)
	}
}
