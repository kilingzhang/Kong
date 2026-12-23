//go:build !ios && !android

package claude

import (
	"context"
	"slices"
	"strings"
	"testing"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
)

func setClaudeAnchors(t *testing.T, rt claudeForkRuntime, sessionID, nativeID string, ends ...string) {
	t.Helper()
	hist := claudeForkHist(t, rt, sessionID)
	for i, end := range ends {
		if end != "" {
			hist.Turns[i].Anchor = &agentproto.NativeAnchor{ThreadID: nativeID, End: end}
		}
	}
	rt.svc.SaveLocalHistory(agentsvc.LocalHistoryNamespaceClaude, sessionID, hist)
}

// The chat can hold more turns than Claude's saved conversation: a reply that crashed before it was
// saved, or a conversation that restarted after its file was deleted. Undoing the last message must
// not resume at that message's own answer.
func TestClaudeRollbackNeverResumesAtARemovedAnswer(t *testing.T) {
	for _, tc := range []struct {
		name       string
		transcript [][2]string
		anchors    []string
		wantResume string
	}{
		{"the kept reply was never saved", [][2]string{{"u1", "a1"}, {"u3", "a3"}}, []string{"a1", "a2", "a3"}, ""},
		{"the conversation restarted", [][2]string{{"u3", "a3"}}, []string{"", "", "a3"}, ""},
		{"an unsaved reply before the kept one", [][2]string{{"u2", "a2"}, {"u3", "a3"}}, []string{"a1", "a2", "a3"}, "a2"},
		{"old turns without a position", [][2]string{{"u1", "a1"}, {"u2", "a2"}, {"u3", "a3"}}, nil, "a2"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake := &fakeClaudeCLI{}
			rt := newClaudeForkRuntime(t, fake)
			writeClaudeTurnTranscript(t, rt.cfgDir, "native", tc.transcript...)
			sess := seedClaudeNativeSession(t, rt, "native", [2]string{"u1", "a1"}, [2]string{"u2", "a2"}, [2]string{"u3", "a3"})
			setClaudeAnchors(t, rt, sess.ID, "native", tc.anchors...)

			res, err := rt.svc.RollbackSession(context.Background(), sess.ID, 1)
			if err != nil {
				t.Fatal(err)
			}
			if len(res.Turns) != 2 {
				t.Fatalf("kept %d turns, want 2", len(res.Turns))
			}
			runClaudeRuntimeTurn(t, rt, sess.ID, "Go on")
			args, text := fakeSpawnArgs(fake)[0], fakeLastUserText(fake)
			if got := flagValue(args, "--resume-session-at"); got != tc.wantResume {
				t.Fatalf("resumed at %q, want %q", got, tc.wantResume)
			}
			if tc.wantResume != "" {
				return
			}
			if flagValue(args, "--resume") != "" {
				t.Fatalf("resumed a conversation that holds the removed turn: %v", args)
			}
			if !strings.Contains(text, "Question 2") || strings.Contains(text, "Question 3") {
				t.Fatalf("the summary must hold exactly the kept turns: %q", text)
			}
		})
	}
}

// Rolling a forked chat back to its start leaves nothing on screen, so nothing may be remembered.
func TestClaudeForkRolledBackToItsStartForgetsTheParent(t *testing.T) {
	fake := &fakeClaudeCLI{}
	rt := newClaudeForkRuntime(t, fake)
	writeClaudeTurnTranscript(t, rt.cfgDir, "parent-native", [2]string{"u1", "a1"})
	parent := seedClaudeNativeSession(t, rt, "parent-native", [2]string{"u1", "a1"})
	forked, _, err := rt.svc.ForkSession(context.Background(), agentproto.ForkSessionOptions{SessionID: parent.ID})
	if err != nil {
		t.Fatal(err)
	}
	runClaudeRuntimeTurn(t, rt, forked.ID, "In the fork")
	if _, err := rt.svc.RollbackSession(context.Background(), forked.ID, 2); err != nil {
		t.Fatal(err)
	}
	runClaudeRuntimeTurn(t, rt, forked.ID, "Start over")
	spawns := fakeSpawnArgs(fake)
	last := spawns[len(spawns)-1]
	if flagValue(last, "--resume") != "" || slices.Contains(last, "--fork-session") || fakeLastUserText(fake) != "Start over" {
		t.Fatalf("expected a conversation without any history, got %v %q", last, fakeLastUserText(fake))
	}
}

// A fork of a chat that was rolled back and not continued ends where the chat ends, not where
// Claude's file does.
func TestClaudeForkAfterRollbackLeavesOutRemovedTurns(t *testing.T) {
	fake := &fakeClaudeCLI{}
	rt := newClaudeForkRuntime(t, fake)
	writeClaudeTurnTranscript(t, rt.cfgDir, "native", [2]string{"u1", "a1"}, [2]string{"u2", "a2"})
	parent := seedClaudeNativeSession(t, rt, "native", [2]string{"u1", "a1"}, [2]string{"u2", "a2"})
	if _, err := rt.svc.RollbackSession(context.Background(), parent.ID, 1); err != nil {
		t.Fatal(err)
	}
	forked, _, err := rt.svc.ForkSession(context.Background(), agentproto.ForkSessionOptions{SessionID: parent.ID})
	if err != nil {
		t.Fatal(err)
	}
	if p := claudeForkHist(t, rt, forked.ID).PendingNativeFork; p == nil || p.ResumeAt != "a1" {
		t.Fatalf("fork point = %+v, want a1", p)
	}
}

func TestClaudeTurnRecordsItsPosition(t *testing.T) {
	fake := &fakeClaudeCLI{}
	rt := newClaudeForkRuntime(t, fake)
	sess := seedClaudeNativeSession(t, rt, "native")
	runClaudeRuntimeTurn(t, rt, sess.ID, "Hello")
	hist := claudeForkHist(t, rt, sess.ID)
	if a := hist.Turns[len(hist.Turns)-1].Anchor; a == nil || a.ThreadID == "" || a.Start == "" {
		t.Fatalf("anchor = %+v", a)
	}
}

// A running reply is not in the saved history yet. Rolling it back removes that message only, also
// when no message is named.
func TestClaudeRollbackWhileReplying(t *testing.T) {
	for _, named := range []bool{true, false} {
		fake := &fakeClaudeCLI{}
		rt := newClaudeForkRuntime(t, fake)
		writeClaudeTurnTranscript(t, rt.cfgDir, "native", [2]string{"u1", "a1"}, [2]string{"u2", "a2"})
		sess := seedClaudeNativeSession(t, rt, "native", [2]string{"u1", "a1"}, [2]string{"u2", "a2"})
		setClaudeAnchors(t, rt, sess.ID, "native", "a1", "a2")
		fake.mu.Lock()
		fake.emitAskUserOnTurn = true // the reply waits for an answer
		fake.mu.Unlock()
		_, turnID, err := rt.svc.StartTurnWithOptions(context.Background(), sess.ID, "Still running", agentproto.TurnOptions{Engine: agentproto.EngineClaude, Model: "claude-sonnet-4-6"})
		if err != nil {
			t.Fatal(err)
		}
		if named {
			_, err = rt.svc.RevertSession(context.Background(), sess.ID, turnID, "")
		} else {
			_, err = rt.svc.RollbackSession(context.Background(), sess.ID, 1)
		}
		if err != nil {
			t.Fatalf("named %v: %v", named, err)
		}
		if turns := claudeForkHist(t, rt, sess.ID).Turns; len(turns) != 2 {
			t.Fatalf("named %v: %d turns are left, want 2", named, len(turns))
		}
		fake.mu.Lock()
		fake.emitAskUserOnTurn = false
		fake.mu.Unlock()
		runClaudeRuntimeTurn(t, rt, sess.ID, "Go on")
		spawns := fakeSpawnArgs(fake)
		if got := flagValue(spawns[len(spawns)-1], "--resume-session-at"); got != "a2" {
			t.Fatalf("named %v: resumed at %q, want a2", named, got)
		}
	}
}
