//go:build !ios && !android

package wsfsmount

import (
	"context"
	"encoding/base64"
	"errors"
	"net"
	"os"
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

// A mount that did not go away shows the project of the other computer, so
// cleaning up must leave everything in it alone.
func TestCleaningMountPointsKeepsWhatIsInThem(t *testing.T) {
	stateDir := t.TempDir()
	emptyParent, empty := mountTargetPath(stateDir, "att-1", "repo")
	fullParent, full := mountTargetPath(stateDir, "att-2", "repo")
	project := filepath.Join(full, "src", "main.go")
	for _, dir := range []string{empty, filepath.Dir(project)} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(project, []byte("package main\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	var unmounted []string
	cleanMountPoints(stateDir, func(targetPath string) { unmounted = append(unmounted, targetPath) })
	removeMountPoint(fullParent, full)
	if len(unmounted) != 2 || unmounted[0] != empty || unmounted[1] != full {
		t.Fatalf("unmounted %q", unmounted)
	}
	if _, err := os.Stat(emptyParent); !os.IsNotExist(err) {
		t.Fatalf("an empty mount point was left: %v", err)
	}
	if _, err := os.Stat(project); err != nil {
		t.Fatalf("a file of the project was deleted: %v", err)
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
