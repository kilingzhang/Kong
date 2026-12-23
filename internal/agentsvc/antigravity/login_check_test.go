//go:build !ios && !android

package antigravity

import (
	"errors"
	"os"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
)

func TestRefusedLoginAsksToSignInAgain(t *testing.T) {
	stateDir := t.TempDir()
	writeMockAntigravityToken(t, stateDir)
	peer := newMockACPPeer(t)
	svc, err := agentsvc.New(agentsvc.Options{StateDir: stateDir, Version: "test", PurePATHOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	drv := NewDriver(Options{Service: svc, ConnFactory: peer.factory()})
	svc.RegisterDriver(drv)
	t.Cleanup(func() { _ = drv.Close(); _ = svc.Close() })

	account := func() agentproto.AccountStatus {
		drv.agy.rt.mu.Lock()
		defer drv.agy.rt.mu.Unlock()
		return drv.computeAntigravityAccountLocked()
	}
	answer := func(err error) {
		peer.mu.Lock()
		peer.authHandler = func(*mockACPPeerConn, string, agentproto.AntigravitySpawnSpec) error { return err }
		peer.mu.Unlock()
		drv.agy.quota.mu.Lock()
		drv.agy.quota.loginCheckedAt = time.Time{}
		drv.agy.quota.mu.Unlock()
		drv.verifyLogin(t.Context())
	}

	answer(nil)
	if got := account(); !got.SignedIn || got.LoginExpired {
		t.Fatalf("working login: %+v", got)
	}
	answer(errors.New("server is busy"))
	if got := account(); !got.SignedIn || got.LoginExpired {
		t.Fatalf("a passing server error signed the user out: %+v", got)
	}
	answer(errors.New("Authentication required"))
	if got := account(); got.SignedIn || !got.LoginExpired {
		t.Fatalf("refused login still counts as signed in: %+v", got)
	}

	// A new login writes new files, which ends the refusal.
	writeMockAntigravityToken(t, stateDir)
	later := time.Now().Add(time.Minute)
	if err := os.Chtimes(drv.antigravityACPDataDir()+"/acp_token.json", later, later); err != nil {
		t.Fatal(err)
	}
	if got := account(); !got.SignedIn || got.LoginExpired {
		t.Fatalf("new login is not accepted: %+v", got)
	}
}
