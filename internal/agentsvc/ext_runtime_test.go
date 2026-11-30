//go:build !ios && !android

package agentsvc

import (
	"testing"
)

// Extension delivery resolves an unambiguous active session. A session that has
// settled its turn but is still finishing background work or awaiting a wakeup
// must count as active rather than falling back to the most recently updated idle one.
func TestResolveSessionContextCountsBackgroundWork(t *testing.T) {
	svc := newCheckoutTestService(t)
	project, _, err := svc.AddProject("Resolve", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	backgroundSess, _, err := svc.store.CreateSession(project.ID, "", "fake-model", "medium")
	if err != nil {
		t.Fatal(err)
	}
	idleSess, _, err := svc.store.CreateSession(project.ID, "", "fake-model", "medium")
	if err != nil {
		t.Fatal(err)
	}
	// Make the plain idle session the most recently updated fallback candidate.
	svc.store.mu.Lock()
	for i := range svc.store.sessions {
		if svc.store.sessions[i].ID == idleSess.ID {
			svc.store.sessions[i].UpdatedAt += 60_000
		}
	}
	svc.store.mu.Unlock()

	provider := &lifecycleProviderSession{crossEngineSteerMockSession: &crossEngineSteerMockSession{}}
	provider.wake.Store(true)
	svc.providers.providerMu.Lock()
	svc.providers.providerSessions[backgroundSess.ID] = &managedProviderSession{ps: provider}
	svc.providers.providerMu.Unlock()

	resolved := svc.ResolveSessionContextForCwd(project.RootPath)
	if resolved.SessionID != backgroundSess.ID {
		t.Fatalf("resolved session = %q, want background-work session %q", resolved.SessionID, backgroundSess.ID)
	}

	provider.wake.Store(false)
	resolved = svc.ResolveSessionContextForCwd(project.RootPath)
	if resolved.SessionID != idleSess.ID {
		t.Fatalf("resolved session after wakeup cleared = %q, want recent idle %q", resolved.SessionID, idleSess.ID)
	}
}
