//go:build !ios && !android

package antigravity

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
)

func agyBranchChat(t *testing.T, forkPoints bool) (*agentsvc.Service, *mockACPPeer, agentproto.Session) {
	t.Helper()
	peer := newMockACPPeer(t)
	peer.initCapabilities = map[string]any{"sessionCapabilities": map[string]any{
		"resume": map[string]any{}, "list": map[string]any{}, "fork": map[string]any{},
	}}
	peer.memory = map[string][]mockAgyMessage{}
	peer.forkPoints = forkPoints
	peer.promptHandler = peer.remember
	svc, stateDir := setupIsolatedAntigravityService(t, peer, nil)
	writeMockAntigravityToken(t, stateDir)
	proj, _, err := svc.AddProject("proj", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{ProjectID: proj.ID, Engine: agentproto.EngineAntigravity})
	if err != nil {
		t.Fatal(err)
	}
	return svc, peer, sess
}

func agySay(t *testing.T, svc *agentsvc.Service, sessionID, text string) agentproto.Session {
	t.Helper()
	if _, _, err := svc.StartTurn(context.Background(), sessionID, text, "", ""); err != nil {
		t.Fatalf("StartTurn(%s): %v", text, err)
	}
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		cur, _, _ := svc.FindSession(sessionID)
		hyd, err := svc.HydrateSession(context.Background(), sessionID)
		if err == nil && cur.Status == "idle" && len(hyd.Turns) > 0 {
			last := hyd.Turns[len(hyd.Turns)-1]
			if last.Status == "completed" && len(last.Items) > 0 && strings.Contains(last.Items[0].Text, text) {
				return cur
			}
		}
	}
	t.Fatalf("turn %q did not finish", text)
	return agentproto.Session{}
}

func (p *mockACPPeer) knows(threadID, text string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.ContainsFunc(p.memory[threadID], func(m mockAgyMessage) bool { return strings.Contains(m.text, text) })
}

func TestAntigravityRollbackBranchesTheConversation(t *testing.T) {
	svc, peer, sess := agyBranchChat(t, true)
	agySay(t, svc, sess.ID, "word-alpha")
	agySay(t, svc, sess.ID, "word-bravo")
	old := agySay(t, svc, sess.ID, "word-charlie").ActiveNativeThreadID()

	res, err := svc.RollbackSession(context.Background(), sess.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	branch := res.Session.ActiveNativeThreadID()
	if branch == "" || branch == old {
		t.Fatalf("active thread = %q, want a branch of %q", branch, old)
	}
	if res.Session.SideChat != nil && res.Session.SideChat.ContextDigest != "" {
		t.Fatal("a branch needs no summary")
	}
	agySay(t, svc, sess.ID, "word-delta")
	if !peer.knows(branch, "word-alpha") || !peer.knows(branch, "word-bravo") || peer.knows(branch, "word-charlie") || !peer.knows(branch, "word-delta") {
		t.Fatalf("branch knows %+v", peer.memory[branch])
	}
	if !peer.knows(old, "word-charlie") || peer.knows(old, "word-delta") {
		t.Fatalf("the original changed: %+v", peer.memory[old])
	}

	// A branch can be rolled back again, past where it was made.
	res, err = svc.RollbackSession(context.Background(), sess.ID, 2)
	if err != nil {
		t.Fatal(err)
	}
	second := res.Session.ActiveNativeThreadID()
	if second == "" || second == branch || second == old {
		t.Fatalf("second branch = %q", second)
	}
	if !peer.knows(second, "word-alpha") || peer.knows(second, "word-bravo") || peer.knows(second, "word-delta") {
		t.Fatalf("second branch knows %+v", peer.memory[second])
	}
}

// An agy without fork points copies the whole conversation and reports success.
func TestAntigravityRollbackRefusesABranchThatKeepsEverything(t *testing.T) {
	svc, peer, sess := agyBranchChat(t, false)
	agySay(t, svc, sess.ID, "word-alpha")
	agySay(t, svc, sess.ID, "word-bravo")
	res, err := svc.RollbackSession(context.Background(), sess.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	if id := res.Session.ActiveNativeThreadID(); id != "" {
		t.Fatalf("kept thread %q, which still knows %+v", id, peer.memory[id])
	}
	if res.Session.SideChat == nil || !strings.Contains(res.Session.SideChat.ContextDigest, "word-alpha") || strings.Contains(res.Session.SideChat.ContextDigest, "word-bravo") {
		t.Fatalf("summary = %+v", res.Session.SideChat)
	}
}
