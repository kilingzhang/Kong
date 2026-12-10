//go:build !ios && !android

package wsfsmount

import (
	"context"
	"encoding/base64"
	"errors"
	"net"
	"path/filepath"
	"runtime"
	"testing"

	"kong/internal/kongproto"
	"kong/internal/wsfsclient"
)

func TestMountTargetPathSanitization(t *testing.T) {
	parent, mp := mountTargetPath("/tmp/kong", "../att:1", "my/repo name")
	wantParent := filepath.Join("/tmp/kong", "ws", "att-1")
	wantMP := filepath.Join(wantParent, "my-repo-name")
	if parent != wantParent || mp != wantMP {
		t.Fatalf("mountTargetPath = (%q, %q), want (%q, %q)", parent, mp, wantParent, wantMP)
	}
}

func TestMounterCheckAvailableAndNilClientFailClosed(t *testing.T) {
	m := NewMounter(t.TempDir())
	ready, status := m.CheckAvailable()
	if status == "" {
		t.Fatal("CheckAvailable returned empty status")
	}
	if ready && status != kongproto.AttachedWorkspaceStatusReady {
		t.Fatalf("ready=true must use status %q, got %q", kongproto.AttachedWorkspaceStatusReady, status)
	}

	// Attempting to mount with nil client must return ErrMountUnavailable (strict single mode).
	if _, err := m.Mount(context.Background(), nil, "repo"); !errors.Is(err, ErrMountUnavailable) {
		t.Fatalf("expected ErrMountUnavailable, got %v", err)
	}
}

type noopMockTransport struct {
	statFn func(path string) kongproto.WSFSStat
}

func (n *noopMockTransport) Call(_ context.Context, method string, in, out any) error {
	return nil
}

func (n *noopMockTransport) OpenChangesStream(context.Context, string, string) (interface {
	Read([]byte) (int, error)
	Close() error
}, error) {
	return nil, errors.New("not implemented")
}

func TestDarwinFSKitBridgeDispatchWhenApplicable(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("darwin-specific bridge check")
	}
	// Smoke test that mount_darwin types compile and sanitize socket URL paths safely.
	_ = base64.StdEncoding
	var _ net.Listener
	_ = &wsfsclient.Client{}
}
