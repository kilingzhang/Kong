package hostsys

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

// SingleInstanceGuard ensures at most one interactive desktop app instance
// runs per state directory and wakes the active instance on duplicate launches.
type SingleInstanceGuard struct {
	mu              sync.Mutex
	ln              net.Listener
	sockPath        string
	onActivate      func()
	pendingActivate bool
	releaseOS       func()
	released        bool
}

// DefaultSingleInstanceScopeDir returns the canonical directory key used to
// scope desktop single-instance ownership.
func DefaultSingleInstanceScopeDir() string {
	if v := strings.TrimSpace(os.Getenv("KONG_STATE_DIR")); v != "" {
		return v
	}
	if v := strings.TrimSpace(os.Getenv("KONG_USER_DATA_DIR")); v != "" {
		return v
	}
	if cfgDir, err := os.UserConfigDir(); err == nil && strings.TrimSpace(cfgDir) != "" {
		return filepath.Join(cfgDir, "Kong")
	}
	return "default"
}

func singleInstanceScopeHash(scopeKey string) string {
	norm := strings.TrimSpace(scopeKey)
	if norm == "" {
		norm = "default"
	} else {
		norm = filepath.Clean(norm)
		if runtime.GOOS == "windows" {
			norm = strings.ToLower(norm)
		}
	}
	sum := sha256.Sum256([]byte(norm))
	return hex.EncodeToString(sum[:8])
}

func singleInstanceSocketPath(hash string) string {
	p := filepath.Join(os.TempDir(), "ka-"+hash+".sock")
	if runtime.GOOS != "windows" && len(p) >= 95 {
		return filepath.Join("/tmp", "ka-"+hash+".sock")
	}
	return p
}

// SetActivateHandler registers the callback run when another launch asks this
// instance to show itself. Any activation received before registration runs at once.
func (g *SingleInstanceGuard) SetActivateHandler(fn func()) {
	if g == nil {
		return
	}
	var runNow func()
	g.mu.Lock()
	g.onActivate = fn
	if g.pendingActivate && !g.released && fn != nil {
		g.pendingActivate = false
		runNow = fn
	}
	g.mu.Unlock()
	if runNow != nil {
		runNow()
	}
}

func (g *SingleInstanceGuard) triggerActivate() {
	if g == nil {
		return
	}
	var fn func()
	g.mu.Lock()
	if !g.released {
		if g.onActivate != nil {
			fn = g.onActivate
		} else {
			g.pendingActivate = true
		}
	}
	g.mu.Unlock()
	if fn != nil {
		fn()
	}
}

// Release closes the activation listener and releases the OS single-instance lock.
func (g *SingleInstanceGuard) Release() {
	if g == nil {
		return
	}
	g.mu.Lock()
	if g.released {
		g.mu.Unlock()
		return
	}
	g.released = true
	g.onActivate = nil
	ln := g.ln
	g.ln = nil
	sockPath := g.sockPath
	releaseOS := g.releaseOS
	g.releaseOS = nil
	g.mu.Unlock()

	if ln != nil {
		_ = ln.Close()
	}
	if sockPath != "" {
		_ = os.Remove(sockPath)
	}
	if releaseOS != nil {
		releaseOS()
	}
}

func newPrimarySingleInstanceGuard(sockPath string, releaseOS func()) *SingleInstanceGuard {
	g := &SingleInstanceGuard{
		sockPath:  sockPath,
		releaseOS: releaseOS,
	}
	_ = g.startActivationListener(sockPath)
	return g
}

func (g *SingleInstanceGuard) startActivationListener(sockPath string) error {
	if sockPath == "" {
		return nil
	}
	_ = os.Remove(sockPath)
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		return err
	}
	if runtime.GOOS != "windows" {
		_ = os.Chmod(sockPath, 0600)
	}
	g.mu.Lock()
	if g.released {
		g.mu.Unlock()
		_ = ln.Close()
		_ = os.Remove(sockPath)
		return nil
	}
	g.ln = ln
	g.mu.Unlock()

	go func() {
		for {
			conn, aErr := ln.Accept()
			if aErr != nil {
				if errors.Is(aErr, net.ErrClosed) {
					return
				}
				g.mu.Lock()
				done := g.released
				g.mu.Unlock()
				if done {
					return
				}
				return
			}
			g.handleActivationConn(conn)
		}
	}()
	return nil
}

func (g *SingleInstanceGuard) handleActivationConn(conn net.Conn) {
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(time.Second))
	line, err := bufio.NewReader(conn).ReadString('\n')
	if err != nil && !strings.HasPrefix(strings.TrimSpace(line), "activate") {
		return
	}
	if strings.TrimSpace(line) != "activate" {
		return
	}
	_, _ = conn.Write([]byte("ok\n"))
	g.triggerActivate()
}

func trySignalExistingInstance(sockPath string, timeout time.Duration) bool {
	if sockPath == "" {
		return false
	}
	conn, err := net.DialTimeout("unix", sockPath, timeout)
	if err != nil {
		return false
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(timeout))
	if _, err := conn.Write([]byte("activate\n")); err != nil {
		return false
	}
	reply, err := bufio.NewReader(conn).ReadString('\n')
	if err != nil {
		return false
	}
	return strings.TrimSpace(reply) == "ok"
}
