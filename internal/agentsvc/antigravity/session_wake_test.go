//go:build !ios && !android

package antigravity

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestAntigravitySessionWakeOnDoneAndBackgroundDeferral(t *testing.T) {
	t.Run("normal_turn_completion_wakes_parent", func(t *testing.T) {
		ctx := context.Background()
		peer := newMockACPPeer(t)
		svc, _ := setupIsolatedAntigravityService(t, peer, nil)
		if _, err := mustAgyDriver(t, svc).configureAuth(ctx, agentproto.AntigravityAuthConfig{
			Method: agentproto.AntigravityAuthGeminiAPIKey,
			APIKey: "AIzaSyWakeNormal",
		}); err != nil {
			t.Fatalf("configureAuth: %v", err)
		}

		wakeCh := make(chan string, 1)
		peer.mu.Lock()
		peer.promptHandler = func(c *mockACPPeerConn, sessionID string, blocks []map[string]any) (string, error) {
			prompt := ""
			if len(blocks) > 0 {
				prompt, _ = blocks[0]["text"].(string)
			}
			if strings.Contains(prompt, agentproto.TurnItemSourceSessionWake) {
				select {
				case wakeCh <- prompt:
				default:
				}
				return "end_turn", nil
			}
			c.sendUpdate(sessionID, map[string]any{
				"sessionUpdate": "agent_message_chunk",
				"content":       map[string]any{"type": "text", "text": "Antigravity child summary"},
			})
			return "end_turn", nil
		}
		peer.mu.Unlock()

		proj, _, err := svc.AddProject("AgyWakeNormal", t.TempDir())
		if err != nil {
			t.Fatalf("AddProject: %v", err)
		}
		parent, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
			ProjectID:   proj.ID,
			Title:       "Agy Parent",
			Engine:      agentproto.EngineAntigravity,
			Model:       "gemini-4-carbon",
			RuntimeMode: agentproto.RuntimeModeWorkspaceWrite,
		})
		if err != nil {
			t.Fatalf("CreateSession parent: %v", err)
		}

		raw, err := svc.HandleSessionStartMCP(ctx, parent.ID, json.RawMessage(`{"title":"Agy Child","prompt":"Child task","wake_when_done":true}`))
		if err != nil {
			t.Fatalf("HandleSessionStartMCP: %v", err)
		}
		var started struct {
			SessionID string `json:"session_id"`
		}
		_ = json.Unmarshal(raw, &started)

		var gotWake string
		select {
		case gotWake = <-wakeCh:
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for parent session_wake from Antigravity child")
		}
		if !strings.Contains(gotWake, "Antigravity child summary") {
			t.Fatalf("expected child assistant summary in wake prompt, got %q", gotWake)
		}

		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			child, _, ok := svc.FindSession(started.SessionID)
			if ok && child.Lineage.WakeParentSessionID == "" {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		child, _, _ := svc.FindSession(started.SessionID)
		t.Fatalf("expected WakeParentSessionID cleared after Antigravity wake, got %+v", child.Lineage)
	})

	t.Run("normalizes_system_wake_start_steer_and_persisted_items", func(t *testing.T) {
		ctx := context.Background()
		var evMu sync.Mutex
		var events []agentproto.SessionEvent
		peer := newMockACPPeer(t)
		svc, _ := setupIsolatedAntigravityService(t, peer, func(ev agentproto.SessionEvent) {
			evMu.Lock()
			events = append(events, ev)
			evMu.Unlock()
		})
		if _, err := mustAgyDriver(t, svc).configureAuth(ctx, agentproto.AntigravityAuthConfig{
			Method: agentproto.AntigravityAuthGeminiAPIKey,
			APIKey: "AIzaSyWakeNormalize",
		}); err != nil {
			t.Fatalf("configureAuth: %v", err)
		}

		peer.mu.Lock()
		peer.promptHandler = func(c *mockACPPeerConn, sessionID string, _ []map[string]any) (string, error) {
			c.sendUpdate(sessionID, map[string]any{
				"sessionUpdate": "agent_message_chunk",
				"content":       map[string]any{"type": "text", "text": "Handled system wake."},
			})
			return "end_turn", nil
		}
		peer.mu.Unlock()

		proj, _, err := svc.AddProject("AgyNormWake", t.TempDir())
		if err != nil {
			t.Fatalf("AddProject: %v", err)
		}
		parent, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
			ProjectID:   proj.ID,
			Title:       "Agy Parent",
			Engine:      agentproto.EngineAntigravity,
			Model:       "gemini-4-carbon",
			RuntimeMode: agentproto.RuntimeModeWorkspaceWrite,
		})
		if err != nil {
			t.Fatalf("CreateSession parent: %v", err)
		}

		wakePrompt := agentproto.FormatSystemEventPrompt(agentproto.SystemEventEnvelope{
			Kind:            agentproto.TurnItemSourceSessionWake,
			Status:          agentproto.SubagentStatusCompleted,
			Title:           "Child WT2",
			SourceSessionID: "sess-wt2",
			Detail:          agentproto.SubagentStatusCompleted,
			Body:            "Child summary body",
		})
		_, turnID, err := svc.StartTurnWithOptions(ctx, parent.ID, wakePrompt, agentproto.TurnOptions{SkipTranslation: true})
		if err != nil {
			t.Fatalf("StartTurnWithOptions: %v", err)
		}

		deadline := time.Now().Add(4 * time.Second)
		for time.Now().Before(deadline) {
			cur, _, _ := svc.FindSession(parent.ID)
			if cur.Status == "idle" {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}

		hyd, err := svc.HydrateSession(ctx, parent.ID)
		if err != nil {
			t.Fatalf("HydrateSession: %v", err)
		}
		if len(hyd.Turns) != 1 || len(hyd.Turns[0].Items) == 0 {
			t.Fatalf("expected 1 hydrated turn with items, got %+v", hyd.Turns)
		}
		firstItem := hyd.Turns[0].Items[0]
		if firstItem.Kind != agentproto.TurnItemKindNotification ||
			firstItem.Source != agentproto.TurnItemSourceSessionWake ||
			firstItem.Phase != "" ||
			firstItem.Text != "Child WT2" ||
			firstItem.Query != "sess-wt2" {
			t.Fatalf("expected hydrated first item normalized to notification, got %+v", firstItem)
		}
		for _, it := range hyd.Turns[0].Items {
			if it.Kind == "user" || strings.Contains(it.Text, "<kong_system_event>") {
				t.Fatalf("unexpected raw user system event in Antigravity persisted history: %+v", it)
			}
		}

		evMu.Lock()
		defer evMu.Unlock()
		var sawCompleted bool
		for _, ev := range events {
			if ev.SessionID != parent.ID || ev.TurnID != turnID {
				continue
			}
			if (ev.Type == "item_started" || ev.Type == "item_completed") && ev.Item != nil {
				if ev.Item.Kind == "user" || strings.Contains(ev.Text, "<kong_system_event>") {
					t.Fatalf("unexpected raw user item event on Antigravity stream: %+v", ev)
				}
			}
			if ev.Type == "turn_completed" {
				sawCompleted = true
				for _, it := range ev.TurnItems {
					if it.Kind == "user" || strings.Contains(it.Text, "<kong_system_event>") {
						t.Fatalf("unexpected raw user item in Antigravity turn_completed TurnItems: %+v", it)
					}
				}
			}
		}
		if !sawCompleted {
			t.Fatalf("expected turn_completed event for Antigravity turn %s", turnID)
		}
	})

	t.Run("defers_wake_until_detached_background_wakeup_settles", func(t *testing.T) {
		ctx := context.Background()
		peer := newMockACPPeer(t)
		svc, _ := setupIsolatedAntigravityService(t, peer, nil)
		drv := mustAgyDriver(t, svc)
		if _, err := drv.configureAuth(ctx, agentproto.AntigravityAuthConfig{
			Method: agentproto.AntigravityAuthGeminiAPIKey,
			APIKey: "AIzaSyWakeBgDefer",
		}); err != nil {
			t.Fatalf("configureAuth: %v", err)
		}

		var childID string
		childTurnDone := make(chan struct{})
		wakeCh := make(chan string, 1)
		peer.mu.Lock()
		peer.promptHandler = func(c *mockACPPeerConn, sessionID string, blocks []map[string]any) (string, error) {
			prompt := ""
			if len(blocks) > 0 {
				prompt, _ = blocks[0]["text"].(string)
			}
			if strings.Contains(prompt, agentproto.TurnItemSourceSessionWake) {
				select {
				case wakeCh <- prompt:
				default:
				}
				return "end_turn", nil
			}
			drv.agy.rt.mu.Lock()
			meta := drv.agy.rt.loadedSessions[sessionID]
			meta.pendingWakeupSessionID = childID
			meta.pendingWakeupUntil = time.Now().Add(time.Minute)
			drv.agy.rt.loadedSessions[sessionID] = meta
			drv.agy.rt.mu.Unlock()
			c.sendUpdate(sessionID, map[string]any{
				"sessionUpdate": "agent_message_chunk",
				"content":       map[string]any{"type": "text", "text": "Antigravity bg summary"},
			})
			return "end_turn", nil
		}
		peer.mu.Unlock()

		proj, _, err := svc.AddProject("AgyWakeBg", t.TempDir())
		if err != nil {
			t.Fatalf("AddProject: %v", err)
		}
		parent, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
			ProjectID:   proj.ID,
			Title:       "Agy BG Parent",
			Engine:      agentproto.EngineAntigravity,
			Model:       "gemini-4-carbon",
			RuntimeMode: agentproto.RuntimeModeWorkspaceWrite,
		})
		if err != nil {
			t.Fatalf("CreateSession parent: %v", err)
		}
		child, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
			ProjectID:   proj.ID,
			Title:       "Agy BG Child",
			Engine:      agentproto.EngineAntigravity,
			Model:       "gemini-4-carbon",
			RuntimeMode: agentproto.RuntimeModeWorkspaceWrite,
			Lineage: &agentproto.SessionLineage{
				Kind:                agentproto.LineageKindRoot,
				WakeParentSessionID: parent.ID,
			},
		})
		if err != nil {
			t.Fatalf("CreateSession child: %v", err)
		}
		childID = child.ID

		if _, _, err := svc.StartTurnWithOptions(ctx, child.ID, "Child bg task", agentproto.TurnOptions{SkipTranslation: true}); err != nil {
			t.Fatalf("StartTurn child: %v", err)
		}

		go func() {
			deadline := time.Now().Add(5 * time.Second)
			for time.Now().Before(deadline) {
				cur, _, ok := svc.FindSession(child.ID)
				if ok && cur.Status == "idle" {
					close(childTurnDone)
					return
				}
				time.Sleep(10 * time.Millisecond)
			}
		}()

		select {
		case <-childTurnDone:
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for child foreground turn to settle")
		}

		select {
		case unexpected := <-wakeCh:
			t.Fatalf("parent woken prematurely while child still has pending Antigravity wakeup: %q", unexpected)
		case <-time.After(60 * time.Millisecond):
		}
		if cur, _, ok := svc.FindSession(child.ID); !ok || cur.Lineage.WakeParentSessionID != parent.ID {
			t.Fatalf("expected WakeParentSessionID preserved while background wakeup is pending, got %+v", cur.Lineage)
		}

		drv.agy.rt.mu.Lock()
		for tid, meta := range drv.agy.rt.loadedSessions {
			if meta.pendingWakeupSessionID == child.ID {
				meta.clearPendingWakeup()
				drv.agy.rt.loadedSessions[tid] = meta
			}
		}
		drv.agy.rt.wakeupFlushPending++
		drv.agy.rt.mu.Unlock()
		drv.finishExpiredAntigravityWakeups([]string{child.ID})

		var gotWake string
		select {
		case gotWake = <-wakeCh:
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for Antigravity parent wake after background wakeup settled")
		}
		if !strings.Contains(gotWake, "Antigravity bg summary") {
			t.Fatalf("expected persisted assistant summary in wake prompt, got %q", gotWake)
		}
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			cur, _, ok := svc.FindSession(child.ID)
			if ok && cur.Lineage.WakeParentSessionID == "" {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		cur, _, _ := svc.FindSession(child.ID)
		t.Fatalf("expected WakeParentSessionID cleared after delayed Antigravity wake, got %+v", cur.Lineage)
	})
}

type agyTestExtBridge struct {
	mu      sync.Mutex
	settled []agentsvc.ExtensionSettledInput
}

func (b *agyTestExtBridge) HasActiveExtensions() bool { return true }
func (b *agyTestExtBridge) EnabledSkillDirs(string, string) []agentsvc.ExtensionSkillDirSpec {
	return nil
}
func (b *agyTestExtBridge) ClaudePluginViewDirs(string, string) []string { return nil }
func (b *agyTestExtBridge) RunBeforeTurnStart(context.Context, agentsvc.ExtensionBeforeTurnInput) ([]agentsvc.ExtensionContextBlock, error) {
	return nil, nil
}
func (b *agyTestExtBridge) NotifyStepObserved(agentsvc.ExtensionStepInput)        {}
func (b *agyTestExtBridge) NotifyApprovalRequest(agentsvc.ExtensionApprovalInput) {}
func (b *agyTestExtBridge) NotifyTurnSettled(in agentsvc.ExtensionSettledInput) {
	b.mu.Lock()
	b.settled = append(b.settled, in)
	b.mu.Unlock()
}
func (b *agyTestExtBridge) EnsureSessionMonitors(string, string, string) {}

func TestAntigravityPostTurnSettlesExtensionsAndDrainsBgQueue(t *testing.T) {
	t.Run("ordinary_turn_notifies_extension_and_drains_midturn_inbox", func(t *testing.T) {
		ctx := context.Background()
		peer := newMockACPPeer(t)
		svc, _ := setupIsolatedAntigravityService(t, peer, nil)
		if _, err := mustAgyDriver(t, svc).configureAuth(ctx, agentproto.AntigravityAuthConfig{
			Method: agentproto.AntigravityAuthGeminiAPIKey,
			APIKey: "AIzaSyAgyExtSettle",
		}); err != nil {
			t.Fatalf("configureAuth: %v", err)
		}
		bridge := &agyTestExtBridge{}
		svc.SetExtensionBridge(bridge)

		root := t.TempDir()
		proj, _, err := svc.AddProject("AgyExt", root)
		if err != nil {
			t.Fatalf("AddProject: %v", err)
		}
		sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
			ProjectID:   proj.ID,
			Title:       "Agy Ordinary",
			Engine:      agentproto.EngineAntigravity,
			Model:       "gemini-4-carbon",
			RuntimeMode: agentproto.RuntimeModeWorkspaceWrite,
		})
		if err != nil {
			t.Fatalf("CreateSession: %v", err)
		}

		promptsCh := make(chan string, 4)
		peer.mu.Lock()
		peer.promptHandler = func(c *mockACPPeerConn, sessionID string, blocks []map[string]any) (string, error) {
			prompt := ""
			if len(blocks) > 0 {
				prompt, _ = blocks[0]["text"].(string)
			}
			promptsCh <- prompt
			if !strings.Contains(prompt, "kong_extension_event") {
				canceled, cancel := context.WithCancel(ctx)
				cancel()
				if _, delivErr := svc.DeliverExtensionEvent(canceled, "Artideck", agentproto.DeliverExtensionEventInput{
					Protocol:    1,
					Host:        "kong",
					Session:     sess.ID,
					Project:     root,
					Artifact:    "document/spec",
					Type:        "ryugi-answers",
					WakeMessage: "Mid-turn feedback note",
					Event:       json.RawMessage(fmt.Sprintf(`{"type":"ryugi-answers","project":%q,"artifact":"document/spec","submit":"mid","questions":1}`, root)),
				}); !errors.Is(delivErr, context.Canceled) {
					t.Errorf("expected context.Canceled from mid-turn DeliverExtensionEvent, got %v", delivErr)
				}
			}
			return "end_turn", nil
		}
		peer.mu.Unlock()

		if _, _, err := svc.StartTurnWithOptions(ctx, sess.ID, "First turn", agentproto.TurnOptions{SkipTranslation: true}); err != nil {
			t.Fatalf("StartTurn: %v", err)
		}

		var got []string
		deadline := time.Now().Add(5 * time.Second)
		for len(got) < 2 && time.Now().Before(deadline) {
			select {
			case p := <-promptsCh:
				got = append(got, p)
			case <-time.After(50 * time.Millisecond):
			}
		}
		if len(got) != 2 || !strings.Contains(got[1], "Mid-turn feedback note") {
			t.Fatalf("expected second turn to drain pending extension inbox automatically, got %q", got)
		}
		bridge.mu.Lock()
		settledLen := len(bridge.settled)
		bridge.mu.Unlock()
		if settledLen < 1 {
			t.Fatalf("expected ExtensionRuntimeBridge.NotifyTurnSettled called on ordinary Antigravity turn, got %d", settledLen)
		}
	})

	t.Run("expired_wakeup_and_detached_bg_drain_queued_turns", func(t *testing.T) {
		ctx := context.Background()
		peer := newMockACPPeer(t)
		svc, _ := setupIsolatedAntigravityService(t, peer, nil)
		drv := mustAgyDriver(t, svc)
		if _, err := drv.configureAuth(ctx, agentproto.AntigravityAuthConfig{
			Method: agentproto.AntigravityAuthGeminiAPIKey,
			APIKey: "AIzaSyAgyBgQueue",
		}); err != nil {
			t.Fatalf("configureAuth: %v", err)
		}

		var sid string
		promptsCh := make(chan string, 6)
		turn1ArmedWakeup := make(chan struct{})
		peer.mu.Lock()
		peer.promptHandler = func(c *mockACPPeerConn, sessionID string, blocks []map[string]any) (string, error) {
			prompt := ""
			if len(blocks) > 0 {
				prompt, _ = blocks[0]["text"].(string)
			}
			promptsCh <- prompt
			if strings.Contains(prompt, "Arm wakeup turn") {
				drv.agy.rt.mu.Lock()
				meta := drv.agy.rt.loadedSessions[sessionID]
				meta.pendingWakeupSessionID = sid
				meta.pendingWakeupUntil = time.Now().Add(time.Minute)
				drv.agy.rt.loadedSessions[sessionID] = meta
				drv.agy.rt.mu.Unlock()
				close(turn1ArmedWakeup)
			}
			return "end_turn", nil
		}
		peer.mu.Unlock()

		proj, _, err := svc.AddProject("AgyBgQueue", t.TempDir())
		if err != nil {
			t.Fatalf("AddProject: %v", err)
		}
		sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
			ProjectID:   proj.ID,
			Title:       "Agy Queue Session",
			Engine:      agentproto.EngineAntigravity,
			Model:       "gemini-4-carbon",
			RuntimeMode: agentproto.RuntimeModeWorkspaceWrite,
		})
		if err != nil {
			t.Fatalf("CreateSession: %v", err)
		}
		sid = sess.ID

		if _, _, err := svc.StartTurnWithOptions(ctx, sid, "Arm wakeup turn", agentproto.TurnOptions{SkipTranslation: true}); err != nil {
			t.Fatalf("StartTurn: %v", err)
		}
		<-turn1ArmedWakeup
		<-promptsCh

		if _, err := svc.EnqueueTurn(ctx, agentproto.StartTurnOptions{
			SessionID:       sid,
			Prompt:          "Queued after wakeup",
			SkipTranslation: true,
		}); err != nil {
			t.Fatalf("EnqueueTurn 1: %v", err)
		}
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			cur, _, _ := svc.FindSession(sid)
			if cur.Status == "idle" {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}

		// Expire the pending wakeup and verify it drains the queued turn.
		drv.agy.rt.mu.Lock()
		for tid, meta := range drv.agy.rt.loadedSessions {
			if meta.pendingWakeupSessionID == sid {
				meta.clearPendingWakeup()
				drv.agy.rt.loadedSessions[tid] = meta
			}
		}
		drv.agy.rt.wakeupFlushPending++
		drv.agy.rt.mu.Unlock()
		drv.finishExpiredAntigravityWakeups([]string{sid})

		select {
		case p := <-promptsCh:
			if !strings.Contains(p, "Queued after wakeup") {
				t.Fatalf("expected queued turn after expired wakeup, got %q", p)
			}
		case <-time.After(4 * time.Second):
			t.Fatal("timed out waiting for queued turn to drain after expired Antigravity wakeup")
		}

		deadline = time.Now().Add(3 * time.Second)
		var threadID string
		for time.Now().Before(deadline) {
			cur, _, _ := svc.FindSession(sid)
			if cur.Status == "idle" {
				threadID = cur.ActiveNativeThreadID()
				break
			}
			time.Sleep(10 * time.Millisecond)
		}

		ref := &agyDetachedToolRef{
			sessionID:  sid,
			threadID:   threadID,
			turnID:     "turn-detached",
			toolCallID: "tool-bg-1",
		}
		drv.agy.rt.mu.Lock()
		if drv.agy.rt.detachedTools == nil {
			drv.agy.rt.detachedTools = make(map[string]map[string]*agyDetachedToolRef)
		}
		if drv.agy.rt.detachedTools[ref.threadID] == nil {
			drv.agy.rt.detachedTools[ref.threadID] = make(map[string]*agyDetachedToolRef)
		}
		drv.agy.rt.detachedTools[ref.threadID][ref.toolCallID] = ref
		drv.agy.rt.mu.Unlock()

		if _, err := svc.EnqueueTurn(ctx, agentproto.StartTurnOptions{
			SessionID:       sid,
			Prompt:          "Queued after detached tool",
			SkipTranslation: true,
		}); err != nil {
			t.Fatalf("EnqueueTurn 2: %v", err)
		}
		settledItem := agentproto.TurnItem{ID: ref.toolCallID, Kind: "command", Status: "interrupted"}
		drv.commitAntigravityDetachedUpdate(agyDetachedUpdateCommitArgs{
			ref:        ref,
			sessionID:  sid,
			threadID:   ref.threadID,
			turnID:     ref.turnID,
			toolCallID: ref.toolCallID,
			merged:     settledItem,
			settled:    true,
		})

		select {
		case p := <-promptsCh:
			if !strings.Contains(p, "Queued after detached tool") {
				t.Fatalf("expected queued turn after detached tool completion, got %q", p)
			}
		case <-time.After(4 * time.Second):
			t.Fatal("timed out waiting for queued turn to drain after detached tool completion")
		}
	})
}
