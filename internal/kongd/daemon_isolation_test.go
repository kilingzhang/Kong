package kongd

import (
	"context"
	"errors"
	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	"kong/internal/pathfmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func isolationTempDir(t *testing.T, prefix string) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", prefix+"*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

// buildKongCLIForIsolationTest builds a real kong program with no Tailscale.
// A real program is not a test binary, so with Tailscale its server would
// join the developer's own tailnet and be added to their devices as another
// computer.
func buildKongCLIForIsolationTest(t *testing.T) string {
	t.Helper()
	kongBin := filepath.Join(isolationTempDir(t, "kbin-"), "kong")
	repoRoot, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("go", "build", "-tags", "kong_no_tailscale", "-o", kongBin, "./cmd/kong")
	cmd.Dir = repoRoot
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build ./cmd/kong: %v\n%s", err, string(out))
	}
	return kongBin
}

func TestServerRefusesSocketOutsideItsStateDir(t *testing.T) {
	dir := isolationTempDir(t, "kown-")
	otherDir := isolationTempDir(t, "kownB-")
	cases := []struct {
		name    string
		state   string
		socket  string
		wantErr bool
	}{
		{"default socket", dir, filepath.Join(dir, "server.sock"), false},
		{"custom name inside state dir", dir, filepath.Join(dir, "s.sock"), false},
		{"short fallback", dir, filepath.Join(os.TempDir(), "kong-"+kongproto.Sha256Hex(dir)[:16]+".sock"), false},
		{"another state dir's socket", otherDir, filepath.Join(dir, "server.sock"), true},
	}
	for _, tc := range cases {
		srv := &Server{cfg: daemonctl.Config{StateDir: tc.state, SocketPath: tc.socket}}
		err := srv.validateSocketOwnership()
		if tc.wantErr && !errors.Is(err, daemonctl.ErrForeignServer) {
			t.Fatalf("%s: got %v, want ErrForeignServer", tc.name, err)
		}
		if !tc.wantErr && err != nil {
			t.Fatalf("%s: unexpected error %v", tc.name, err)
		}
	}
}

func TestSameStateDirTreatsSymlinkedSpellingsAsOne(t *testing.T) {
	dir := isolationTempDir(t, "ksame-")
	link := filepath.Join(isolationTempDir(t, "klinks-"), "alias")
	if err := os.Symlink(dir, link); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	if !pathfmt.SameStateDir(dir, link) {
		t.Fatalf("expected %q and %q to name the same state dir", dir, link)
	}
	other := isolationTempDir(t, "kother-")
	if pathfmt.SameStateDir(dir, other) {
		t.Fatal("expected different state dirs to stay distinct")
	}
	if pathfmt.SameStateDir(dir, "") || pathfmt.SameStateDir("", dir) {
		t.Fatal("expected an empty path to never match")
	}
}

// TestDaemonGuardsRefuseForeignStateDir reproduces the leak that killed the
// daily server: a caller with an isolated state dir names the production
// socket explicitly. Start and Stop must both refuse, and the daemon that
// already serves the socket must keep running.
func TestDaemonGuardsRefuseForeignStateDir(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the kong CLI")
	}
	kongBin := buildKongCLIForIsolationTest(t)
	dirA := isolationTempDir(t, "kguardA-")
	dirB := isolationTempDir(t, "kguardB-")
	if _, err := loadOrCreateHostID(dirA); err != nil {
		t.Fatal(err)
	}
	if _, err := loadOrCreateHostID(dirB); err != nil {
		t.Fatal(err)
	}

	cfgA := daemonctl.Config{StateDir: dirA, Executable: kongBin, DetachMode: "setsid"}
	res, err := daemonctl.Start(context.Background(), cfgA)
	if err != nil {
		t.Fatalf("start server A: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = daemonctl.Stop(ctx, cfgA, daemonctl.StopOptions{Force: true})
	})

	// B points at A's socket by path only, the way an inherited
	// KONG_SERVER_SOCK does when KONG_STATE_DIR is isolated.
	cfgB := daemonctl.Config{
		StateDir:   dirB,
		SocketPath: res.Status.SocketPath,
		Endpoint:   res.Status.Endpoint,
		Executable: kongBin,
		DetachMode: "setsid",
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if _, err := daemonctl.Start(ctx, cfgB); !errors.Is(err, daemonctl.ErrForeignServer) {
		t.Fatalf("Start with a foreign state dir: got %v, want ErrForeignServer", err)
	}
	if err := daemonctl.Stop(ctx, cfgB, daemonctl.StopOptions{Force: true}); !errors.Is(err, daemonctl.ErrForeignServer) {
		t.Fatalf("Stop with a foreign state dir: got %v, want ErrForeignServer", err)
	}

	st, err := daemonctl.Status(ctx, cfgA)
	if err != nil || !st.Running {
		t.Fatalf("server A should still be running: status=%+v err=%v", st, err)
	}
	if !pathfmt.SameStateDir(st.StateDir, dirA) {
		t.Fatalf("status should report its own state dir: got %q want %q", st.StateDir, dirA)
	}
}
