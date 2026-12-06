//go:build !ios && !android

package kongd

import (
	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	"os"
	"strings"
	"testing"
)

func TestServerStopRefusesWhileDesktopShared(t *testing.T) {
	env := newRemoteHostTestEnv(t, true)
	srv, err := NewServer(daemonctl.Config{StateDir: t.TempDir()}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Shutdown()
	srv.remoteHost = env.mgr

	subj := env.localUI(env.mgr)
	res := mustStart(t, env.mgr, subj, kongproto.RemoteHostCaptureOptions{Target: kongproto.RemoteHostTarget{Kind: "display", DisplayID: 1}})
	if err := env.mgr.AttachViewer(newViewer(env.mgr, res.SessionID, subj)); err != nil {
		t.Fatal(err)
	}
	if apiErr := srv.stopBlockedLocked(false); apiErr == nil || apiErr.Code != kongproto.ErrCodeConflict {
		t.Fatalf("stop guard = %+v, want conflict", apiErr)
	}
	if apiErr := srv.stopBlockedLocked(true); apiErr != nil {
		t.Fatalf("forced stop guard = %+v", apiErr)
	}
}

func TestServerRefusesCorruptPersistentState(t *testing.T) {
	t.Parallel()
	cfg, err := daemonctl.ResolveConfig(daemonctl.Config{StateDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if err := putRawConfigInDB(cfg.StateDir, nodeConfigKey, "{broken"); err != nil {
		t.Fatal(err)
	}
	if _, err := NewServer(cfg, nil); err == nil || !strings.Contains(err.Error(), "read node config") {
		t.Fatal("corrupt state ignored", err)
	}
	if _, err := os.Stat(cfg.SocketPath); !os.IsNotExist(err) {
		t.Fatal("listener created despite load failure", err)
	}
	if _, err := os.Stat(cfg.RuntimePath()); !os.IsNotExist(err) {
		t.Fatal("running status published despite load failure", err)
	}
}
