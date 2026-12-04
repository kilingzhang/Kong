//go:build !ios && !android

package antigravity

import (
	"context"
	"encoding/json"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestParseAntigravityTranscriptRestoresInlineAttachments(t *testing.T) {
	dir := t.TempDir()
	transcriptPath := filepath.Join(dir, "transcript.jsonl")
	row := map[string]any{
		"step_index": 1,
		"type":       "USER_INPUT",
		"content":    "Check this screen\n\n[Image: /tmp/screen-a.png]\n[File: /tmp/design.pdf]",
		"created_at": time.Now().UTC().Format(time.RFC3339Nano),
	}
	raw, _ := json.Marshal(row)
	if err := os.WriteFile(transcriptPath, append(raw, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
	turns := parseAntigravityTranscriptJSONL(transcriptPath, "conv-1")
	if len(turns) != 1 || len(turns[0].Items) != 1 {
		t.Fatalf("unexpected turns: %+v", turns)
	}
	u := turns[0].Items[0]
	if u.Text != "Check this screen" {
		t.Fatalf("text = %q, want Check this screen", u.Text)
	}
	if len(u.Media) != 2 || u.Media[0].Kind != agentproto.MediaKindLocalImage || u.Media[0].Path != "/tmp/screen-a.png" || u.Media[1].Path != "/tmp/design.pdf" {
		t.Fatalf("media = %+v", u.Media)
	}
}

func TestAntigravityThreadReadDoesNotDuplicateActiveTurn(t *testing.T) {
	for _, k := range []string{"KONG_SERVER_SOCK", "KONG_SERVER", "KONG_STATE_DIR"} {
		t.Setenv(k, "")
	}
	stateDir := t.TempDir()
	projDir := t.TempDir()
	extAppDir := t.TempDir()
	threadID := "33333333-4444-4555-8666-777777777777"

	logDir := filepath.Join(extAppDir, "brain", threadID, ".system_generated", "logs")
	if err := os.MkdirAll(logDir, 0o755); err != nil {
		t.Fatal(err)
	}
	row, _ := json.Marshal(map[string]any{
		"step_index": 1,
		"type":       "USER_INPUT",
		"content":    "Investigate duplicate user bubble",
		"created_at": time.Now().UTC().Format(time.RFC3339Nano),
	})
	if err := os.WriteFile(filepath.Join(logDir, "transcript.jsonl"), append(row, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}

	svc, err := agentsvc.New(agentsvc.Options{StateDir: stateDir})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	drv := NewDriver(Options{Service: svc})
	svc.RegisterDriver(drv)
	defer func() {
		_ = drv.Close()
		_ = svc.Close()
	}()

	proj, _, err := svc.AddProject("ActiveAgy", projDir)
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Engine:    agentproto.EngineAntigravity,
	})
	if err != nil {
		t.Fatalf("CreateSessionWithOptions: %v", err)
	}
	sess, _, err = svc.Store().UpdateSession(sess.ID, func(st *agentproto.Session) {
		st.Status = "running"
		st.BindProviderThread(agentsvc.DriverAntigravity, "antigravity:default", "", threadID, time.Now().UnixMilli())
	})
	if err != nil {
		t.Fatalf("UpdateSession: %v", err)
	}
	svc.SaveLocalHistory(agentsvc.LocalHistoryNamespaceAntigravity, sess.ID, agentsvc.PersistedSessionHistory{
		SessionID:          sess.ID,
		ThreadID:           threadID,
		ExternalAppDataDir: extAppDir,
	})

	turnID := "turn-agy-live-1"
	p := svc.BeginTurnStart(sess.ID)
	if p == nil {
		t.Fatal("expected BeginTurnStart to return pending start")
	}
	_ = svc.FinishTurnStart(sess.ID, p, turnID)
	if gotTurn := svc.ActiveTurnForSession(sess.ID); gotTurn != turnID {
		t.Fatalf("ActiveTurnForSession = %q, want %q", gotTurn, turnID)
	}
	liveUser := agentproto.TurnItem{
		ID:          "user-1",
		Kind:        "user",
		Text:        "Investigate duplicate user bubble",
		StartedAtMs: time.Now().UnixMilli(),
		Status:      "completed",
	}
	svc.EmitSessionEvent(agentproto.SessionEvent{
		Type:      "turn_started",
		SessionID: sess.ID,
		ThreadID:  threadID,
		TurnID:    turnID,
		Status:    "running",
	})
	svc.EmitSessionEvent(agentproto.SessionEvent{
		Type:      "item_completed",
		SessionID: sess.ID,
		ThreadID:  threadID,
		TurnID:    turnID,
		ItemID:    liveUser.ID,
		Text:      liveUser.Text,
		Status:    "user",
		Item:      &liveUser,
	})

	hyd, err := svc.HydrateSession(context.Background(), sess.ID)
	if err != nil {
		t.Fatalf("HydrateSession: %v", err)
	}
	if len(hyd.Turns) != 1 || hyd.Turns[0].TurnID != turnID {
		t.Fatalf("Antigravity HydrateSession got %d turns (%+v), want 1 live turn", len(hyd.Turns), hyd.Turns)
	}
	readRes, err := svc.ReadThreadHistory(context.Background(), sess.ID, agentsvc.ThreadReadRequest{
		ThreadID: sess.ID,
		View:     "messages",
	})
	if err != nil {
		t.Fatalf("ReadThreadHistory: %v", err)
	}
	if readRes.Thread.TurnCount != 1 || len(readRes.Items) != 1 {
		t.Fatalf("Antigravity ReadThreadHistory got %d turns / %d items (%+v), want 1 live turn", readRes.Thread.TurnCount, len(readRes.Items), readRes)
	}
}

func TestParseAntigravityTranscriptCachesStatAndStreamsOversizedLines(t *testing.T) {
	dir := t.TempDir()
	transcriptPath := filepath.Join(dir, "transcript.jsonl")
	hugePayload := strings.Repeat("x", 9*1024*1024) // > 8 MiB bufio.Scanner limit
	row1, _ := json.Marshal(map[string]any{
		"step_index": 1,
		"type":       "USER_INPUT",
		"content":    "Turn 1 prompt",
		"created_at": time.Now().UTC().Format(time.RFC3339Nano),
	})
	rowHuge, _ := json.Marshal(map[string]any{
		"step_index": 2,
		"type":       "PLANNER_RESPONSE",
		"content":    hugePayload,
	})
	row2, _ := json.Marshal(map[string]any{
		"step_index": 3,
		"type":       "USER_INPUT",
		"content":    "Turn 2 after huge line",
		"created_at": time.Now().UTC().Add(time.Second).Format(time.RFC3339Nano),
	})
	row2Ans, _ := json.Marshal(map[string]any{
		"step_index": 4,
		"type":       "PLANNER_RESPONSE",
		"content":    "Turn 2 reply intact",
	})
	var sb strings.Builder
	sb.Write(row1)
	sb.WriteByte('\n')
	sb.Write(rowHuge)
	sb.WriteByte('\n')
	sb.Write(row2)
	sb.WriteByte('\n')
	sb.Write(row2Ans)
	sb.WriteByte('\n')
	if err := os.WriteFile(transcriptPath, []byte(sb.String()), 0o644); err != nil {
		t.Fatal(err)
	}

	turns1 := parseAntigravityTranscriptJSONL(transcriptPath, "conv-big")
	if len(turns1) != 2 || len(turns1[1].Items) < 2 || turns1[1].Items[1].Text != "Turn 2 reply intact" {
		t.Fatalf("expected 2 turns with intact turn after >9 MiB line, got %+v", turns1)
	}
	// Mutating returned turns must not pollute the cache entry.
	turns1[1].Items[1].Text = "mutated-by-caller"
	turnsCached := parseAntigravityTranscriptJSONL(transcriptPath, "conv-big")
	if len(turnsCached) != 2 || turnsCached[1].Items[1].Text != "Turn 2 reply intact" {
		t.Fatalf("cache hit polluted by caller mutation: %+v", turnsCached)
	}

	// Updating file content/mtime must invalidate cache cleanly.
	row3, _ := json.Marshal(map[string]any{
		"step_index": 5,
		"type":       "USER_INPUT",
		"content":    "Turn 3 appended",
		"created_at": time.Now().UTC().Add(2 * time.Second).Format(time.RFC3339Nano),
	})
	sb.Write(row3)
	sb.WriteByte('\n')
	if err := os.WriteFile(transcriptPath, []byte(sb.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(2 * time.Second)
	_ = os.Chtimes(transcriptPath, future, future)

	turnsUpdated := parseAntigravityTranscriptJSONL(transcriptPath, "conv-big")
	if len(turnsUpdated) != 3 || turnsUpdated[2].Items[0].Text != "Turn 3 appended" {
		t.Fatalf("expected updated transcript to invalidate cache and load 3 turns, got %+v", turnsUpdated)
	}
}

func TestAntigravityRewindPrunesSchedulerEventsAndClearsState(t *testing.T) {
	for _, k := range []string{"KONG_SERVER_SOCK", "KONG_SERVER", "KONG_STATE_DIR"} {
		t.Setenv(k, "")
	}
	svc, err := agentsvc.New(agentsvc.Options{StateDir: t.TempDir()})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	drv := NewDriver(Options{Service: svc})
	svc.RegisterDriver(drv)
	defer func() {
		_ = drv.Close()
		_ = svc.Close()
	}()

	proj, _, err := svc.AddProject("AgyRewindProj", t.TempDir())
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Engine:    agentproto.EngineAntigravity,
	})
	if err != nil {
		t.Fatalf("CreateSessionWithOptions: %v", err)
	}
	now := time.Now().UnixMilli()
	sess, _, err = svc.Store().UpdateSession(sess.ID, func(st *agentproto.Session) {
		st.BindProviderThread(agentproto.DriverACP, "acp:antigravity", "", "agy-thr-rb", now)
		st.AwaitingInput = true
		st.PendingHandoff = &agentproto.PendingHandoffState{FromEngine: agentproto.EngineCodex, ToEngine: agentproto.EngineAntigravity}
		st.MessageCount = 2
	})
	if err != nil {
		t.Fatalf("UpdateSession: %v", err)
	}
	svc.SaveLocalHistory(agentsvc.LocalHistoryNamespaceAntigravity, sess.ID, agentsvc.PersistedSessionHistory{
		SessionID: sess.ID,
		ThreadID:  "agy-thr-rb",
		Turns: []agentproto.HydrateTurn{
			{
				TurnID:      "agy-turn-1",
				Status:      "completed",
				StartedAtMs: now - 2000,
				Items: []agentproto.TurnItem{
					{ID: "u1", Kind: "user", Text: "First"},
					{ID: "a1", Kind: "assistant", Text: "Reply 1"},
				},
			},
			{
				TurnID:      "agy-turn-2",
				Status:      "completed",
				StartedAtMs: now - 1000,
				Items: []agentproto.TurnItem{
					{ID: "u2", Kind: "user", Text: "Second"},
					{ID: "a2", Kind: "assistant", Text: "Reply 2"},
				},
			},
		},
	})
	svc.EmitSessionEvent(agentproto.SessionEvent{Type: "token_usage_updated", SessionID: sess.ID})
	preSeq := svc.SessionLastSeq(sess.ID)
	svc.EmitSchedulerEvent(sess.ID, agentproto.SchedulerEventMeta{
		Module:       "goal",
		EventKind:    "goal_set",
		Title:        "drop-agy-turn2-card",
		TargetTurnID: "agy-turn-2",
		CreatedAtMs:  now - 900,
	})

	hyd, err := svc.RollbackSession(context.Background(), sess.ID, 1)
	if err != nil {
		t.Fatalf("RollbackSession: %v", err)
	}
	if len(hyd.Turns) != 1 || hyd.Turns[0].TurnID != "agy-turn-1" {
		t.Fatalf("expected [agy-turn-1], got %+v", hyd.Turns)
	}
	if hyd.Session.ActiveNativeThreadID() != "" {
		t.Fatalf("expected native Antigravity thread cleared after rewind, got %q", hyd.Session.ActiveNativeThreadID())
	}
	if hyd.Session.SideChat == nil || !strings.Contains(hyd.Session.SideChat.ContextDigest, "rewind_history") {
		t.Fatalf("expected portable rewind_history ContextDigest, got %+v", hyd.Session.SideChat)
	}
	if hyd.Session.AwaitingInput || hyd.Session.PendingHandoff != nil || hyd.Session.MessageCount != 1 {
		t.Fatalf("unexpected post-rewind session metadata: %+v", hyd.Session)
	}
	if hyd.LastSeq <= preSeq {
		t.Fatalf("expected monotonic LastSeq > %d, got %d", preSeq, hyd.LastSeq)
	}
	for _, it := range hyd.Turns[0].Items {
		if strings.Contains(it.Text, "drop-agy-turn2-card") {
			t.Fatalf("expected dropped Antigravity turn scheduler card pruned, got %+v", it)
		}
	}
}
