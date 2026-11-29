package main

import (
	chat "kong/internal/ui/chat"
	companionui "kong/internal/ui/chat/companion"
	"kong/internal/ui/kit"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestAgentPendingOpsLifecycle(t *testing.T) {
	a := newApp()
	key := chat.AgentPendingOpKey(chat.AgentPendingFork, "sess-1")
	if key != "fork:sess-1" {
		t.Fatalf("unexpected pending op key %q", key)
	}
	if a.chatCtrl().AgentPendingOpActive(nil, key) {
		t.Fatal("expected a fresh key to be idle")
	}
	if a.chatCtrl().BeginAgentPendingOp("", time.Minute, "") {
		t.Fatal("expected an empty key to be rejected")
	}
	if !a.chatCtrl().BeginAgentPendingOp(key, time.Minute, "turn-1") {
		t.Fatal("expected the first fork to start")
	}
	if !a.chatCtrl().AgentPendingOpActive(nil, key) {
		t.Fatal("expected the fork to report as running")
	}
	if got := a.chatCtrl().AgentPendingOpDetail(key); got != "turn-1" {
		t.Fatalf("unexpected pending detail %q", got)
	}
	if a.chatCtrl().BeginAgentPendingOp(key, time.Minute, "turn-2") {
		t.Fatal("expected a duplicate fork to be rejected")
	}

	other := chat.AgentPendingOpKey(chat.AgentPendingRewind, "sess-1")
	if !a.chatCtrl().BeginAgentPendingOp(other, time.Minute, "") {
		t.Fatal("expected a different op in the same session to start")
	}
	a.chatCtrl().FinishAgentPendingOp(key)
	if a.chatCtrl().AgentPendingOpActive(nil, key) {
		t.Fatal("expected finishing to clear the fork")
	}
	if !a.chatCtrl().AgentPendingOpActive(nil, other) {
		t.Fatal("expected finishing one op to leave another running")
	}
	a.chatCtrl().FinishAgentPendingOp(other)

	expired := chat.AgentPendingOpKey(chat.AgentPendingSync, "proj-1")
	if !a.chatCtrl().BeginAgentPendingOp(expired, 2*time.Millisecond, "") {
		t.Fatal("expected the sync op to start")
	}
	time.Sleep(5 * time.Millisecond)
	if a.chatCtrl().AgentPendingOpActive(nil, expired) {
		t.Fatal("expected a stale op to expire")
	}
	if _, ok := a.chatCtrl().State.PendingOps[expired]; ok {
		t.Fatal("expected the expired record to be dropped")
	}
}

func TestAgentActionNoticeLifecycle(t *testing.T) {
	a := newApp()
	if a.chatCtrl().State.ActionNotices == nil {
		t.Fatal("expected the action notice map to be initialized")
	}
	if got := a.chatCtrl().AgentActionNoticeActive(nil, "sess-1"); got != "" {
		t.Fatalf("expected no notice for an idle session, got %q", got)
	}
	a.chatCtrl().ShowAgentActionFailure("", "ignored")
	a.chatCtrl().ShowAgentActionFailure("sess-1", "   \n  ")
	if len(a.chatCtrl().State.ActionNotices) != 0 {
		t.Fatalf("expected empty input to be ignored, got %+v", a.chatCtrl().State.ActionNotices)
	}

	a.chatCtrl().ShowAgentActionFailure("sess-1", "rpc  error:   first line\nsecond line")
	if got := a.chatCtrl().AgentActionNoticeActive(nil, "sess-1"); got != "rpc error: first line" {
		t.Fatalf("unexpected notice text %q", got)
	}

	long := strings.Repeat("x", chat.AgentActionNoticeMaxRunes+40)
	a.chatCtrl().ShowAgentActionFailure("sess-2", long)
	got := a.chatCtrl().AgentActionNoticeActive(nil, "sess-2")
	if utf8.RuneCountInString(got) != chat.AgentActionNoticeMaxRunes {
		t.Fatalf("expected a %d-rune notice, got %d (%q)", chat.AgentActionNoticeMaxRunes, utf8.RuneCountInString(got), got)
	}
	if !strings.HasSuffix(got, "…") {
		t.Fatalf("expected the long notice to end with an ellipsis, got %q", got)
	}

	a.chatCtrl().State.ActionNotices["sess-2"] = chat.AgentActionNotice{Text: "stale", Until: time.Now().Add(-time.Millisecond)}
	if got := a.chatCtrl().AgentActionNoticeActive(nil, "sess-2"); got != "" {
		t.Fatalf("expected an expired notice to be hidden, got %q", got)
	}
	if _, ok := a.chatCtrl().State.ActionNotices["sess-2"]; ok {
		t.Fatal("expected the expired notice to be dropped")
	}

	a.chatCtrl().ShowAgentActionFailure("sess-1", "fork failed")
	retryKey := chat.AgentPendingOpKey(chat.AgentPendingFork, "sess-1")
	if !a.chatCtrl().BeginAgentPendingOp(retryKey, time.Minute, "") {
		t.Fatal("expected the retry to start")
	}
	if got := a.chatCtrl().AgentActionNoticeActive(nil, "sess-1"); got != "" {
		t.Fatalf("expected a retry to clear the previous failure, got %q", got)
	}
	a.chatCtrl().FinishAgentPendingOp(retryKey)

	a.chatCtrl().ShowAgentActionFailure("sess-1", "fork failed")
	a.chatCtrl().ClearAgentActionNotices()
	if got := a.chatCtrl().AgentActionNoticeActive(nil, "sess-1"); got != "" {
		t.Fatalf("expected clearing to drop notices, got %q", got)
	}
}

func TestAgentPendingSideChatChipClearsAfterCompletion(t *testing.T) {
	_, a, tt, _, parent, _ := newM2AppHarness(t, nil)
	for _, motion := range []kit.MotionMode{kit.MotionSnappy, kit.MotionOff} {
		a.motion = int(motion)
		key := chat.AgentPendingOpKey(chat.AgentPendingSideChat, parent.ID)
		a.chatCtrl().BeginAgentPendingOp(key, companionui.SideChatOpTimeout, "")
		label := a.msg().AgentSideChatStarting()
		tt.Frame()
		tt.Advance(250 * time.Millisecond)
		if !tt.HasText(label) {
			t.Fatalf("motion %d: the pending side chat chip is missing", motion)
		}
		a.chatCtrl().FinishAgentPendingOp(key)
		tt.Frame()
		tt.Advance(250 * time.Millisecond)
		if tt.HasText(label) {
			t.Fatalf("motion %d: the completed side chat chip is still in the view", motion)
		}
	}
}
