package main

import (
	companionui "kong/internal/ui/chat/companion"
	"kong/internal/ui/kit"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestAgentPendingOpsLifecycle(t *testing.T) {
	a := newApp()
	key := agentPendingOpKey(agentPendingFork, "sess-1")
	if key != "fork:sess-1" {
		t.Fatalf("unexpected pending op key %q", key)
	}
	if a.agentPendingOpActive(nil, key) {
		t.Fatal("expected a fresh key to be idle")
	}
	if a.beginAgentPendingOp("", time.Minute, "") {
		t.Fatal("expected an empty key to be rejected")
	}
	if !a.beginAgentPendingOp(key, time.Minute, "turn-1") {
		t.Fatal("expected the first fork to start")
	}
	if !a.agentPendingOpActive(nil, key) {
		t.Fatal("expected the fork to report as running")
	}
	if got := a.agentPendingOpDetail(key); got != "turn-1" {
		t.Fatalf("unexpected pending detail %q", got)
	}
	if a.beginAgentPendingOp(key, time.Minute, "turn-2") {
		t.Fatal("expected a duplicate fork to be rejected")
	}

	other := agentPendingOpKey(agentPendingRewind, "sess-1")
	if !a.beginAgentPendingOp(other, time.Minute, "") {
		t.Fatal("expected a different op in the same session to start")
	}
	a.finishAgentPendingOp(key)
	if a.agentPendingOpActive(nil, key) {
		t.Fatal("expected finishing to clear the fork")
	}
	if !a.agentPendingOpActive(nil, other) {
		t.Fatal("expected finishing one op to leave another running")
	}
	a.finishAgentPendingOp(other)

	expired := agentPendingOpKey(agentPendingSync, "proj-1")
	if !a.beginAgentPendingOp(expired, 2*time.Millisecond, "") {
		t.Fatal("expected the sync op to start")
	}
	time.Sleep(5 * time.Millisecond)
	if a.agentPendingOpActive(nil, expired) {
		t.Fatal("expected a stale op to expire")
	}
	if _, ok := a.agent.pendingOps[expired]; ok {
		t.Fatal("expected the expired record to be dropped")
	}
}

func TestAgentActionNoticeLifecycle(t *testing.T) {
	a := newApp()
	if a.agent.actionNotices == nil {
		t.Fatal("expected the action notice map to be initialized")
	}
	if got := a.agentActionNoticeActive(nil, "sess-1"); got != "" {
		t.Fatalf("expected no notice for an idle session, got %q", got)
	}
	a.showAgentActionFailure("", "ignored")
	a.showAgentActionFailure("sess-1", "   \n  ")
	if len(a.agent.actionNotices) != 0 {
		t.Fatalf("expected empty input to be ignored, got %+v", a.agent.actionNotices)
	}

	a.showAgentActionFailure("sess-1", "rpc  error:   first line\nsecond line")
	if got := a.agentActionNoticeActive(nil, "sess-1"); got != "rpc error: first line" {
		t.Fatalf("unexpected notice text %q", got)
	}

	long := strings.Repeat("x", agentActionNoticeMaxRunes+40)
	a.showAgentActionFailure("sess-2", long)
	got := a.agentActionNoticeActive(nil, "sess-2")
	if utf8.RuneCountInString(got) != agentActionNoticeMaxRunes {
		t.Fatalf("expected a %d-rune notice, got %d (%q)", agentActionNoticeMaxRunes, utf8.RuneCountInString(got), got)
	}
	if !strings.HasSuffix(got, "…") {
		t.Fatalf("expected the long notice to end with an ellipsis, got %q", got)
	}

	a.agent.actionNotices["sess-2"] = agentActionNotice{text: "stale", until: time.Now().Add(-time.Millisecond)}
	if got := a.agentActionNoticeActive(nil, "sess-2"); got != "" {
		t.Fatalf("expected an expired notice to be hidden, got %q", got)
	}
	if _, ok := a.agent.actionNotices["sess-2"]; ok {
		t.Fatal("expected the expired notice to be dropped")
	}

	a.showAgentActionFailure("sess-1", "fork failed")
	retryKey := agentPendingOpKey(agentPendingFork, "sess-1")
	if !a.beginAgentPendingOp(retryKey, time.Minute, "") {
		t.Fatal("expected the retry to start")
	}
	if got := a.agentActionNoticeActive(nil, "sess-1"); got != "" {
		t.Fatalf("expected a retry to clear the previous failure, got %q", got)
	}
	a.finishAgentPendingOp(retryKey)

	a.showAgentActionFailure("sess-1", "fork failed")
	a.clearAgentActionNotices()
	if got := a.agentActionNoticeActive(nil, "sess-1"); got != "" {
		t.Fatalf("expected clearing to drop notices, got %q", got)
	}
}

func TestAgentPendingSideChatChipClearsAfterCompletion(t *testing.T) {
	_, a, tt, _, parent, _ := newM2AppHarness(t, nil)
	for _, motion := range []kit.MotionMode{kit.MotionSnappy, kit.MotionOff} {
		a.motion = int(motion)
		key := agentPendingOpKey(agentPendingSideChat, parent.ID)
		a.beginAgentPendingOp(key, companionui.SideChatOpTimeout, "")
		label := a.msg().AgentSideChatStarting()
		tt.Frame()
		tt.Advance(250 * time.Millisecond)
		if !tt.HasText(label) {
			t.Fatalf("motion %d: the pending side chat chip is missing", motion)
		}
		a.finishAgentPendingOp(key)
		tt.Frame()
		tt.Advance(250 * time.Millisecond)
		if tt.HasText(label) {
			t.Fatalf("motion %d: the completed side chat chip is still in the view", motion)
		}
	}
}
