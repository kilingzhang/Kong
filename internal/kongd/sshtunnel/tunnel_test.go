package sshtunnel

import (
	"net"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestServeStdioConnCancelsHungSubprocessOnSocketClose(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell fixture")
	}
	dir := t.TempDir()
	fakeSSH := filepath.Join(dir, "fake-ssh")
	if err := os.WriteFile(fakeSSH, []byte("#!/bin/sh\nsleep 30\n"), 0o755); err != nil {
		t.Fatalf("write fake-ssh: %v", err)
	}

	tun := &Tunnel{
		target:   Target{Host: "127.0.0.1"},
		sshBin:   fakeSSH,
		closedCh: make(chan struct{}),
	}
	a, b := net.Pipe()
	done := make(chan struct{})
	go func() {
		tun.serveStdioConn(a, "kong __internal dial-stdio")
		close(done)
	}()

	time.Sleep(50 * time.Millisecond)
	_ = b.Close()

	select {
	case <-done:
	case <-time.After(3 * time.Second):
		close(tun.closedCh)
		t.Fatal("serveStdioConn hung after client socket closed")
	}
}
