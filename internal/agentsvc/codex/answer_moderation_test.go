//go:build !ios && !android

package codex

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
)

func TestRestrictedAnswerSource(t *testing.T) {
	t.Parallel()

	version := uint8(1)
	cases := []struct {
		name       string
		moderation *protocol.AgentMessageModeration
		wantSource string
	}{
		{
			name: "unmoderated answer",
			moderation: &protocol.AgentMessageModeration{
				Display: &protocol.AgentMessageDisplay{Mode: protocol.AgentMessageDisplayModeShow, Version: &version},
			},
		},
		{
			name:       "legacy show action",
			moderation: &protocol.AgentMessageModeration{Moderated: true, Display: &protocol.AgentMessageDisplay{Action: "show"}},
		},
		{
			name: "display hide",
			moderation: &protocol.AgentMessageModeration{
				Display: &protocol.AgentMessageDisplay{Mode: protocol.AgentMessageDisplayModeHide, Version: &version},
			},
			wantSource: agentproto.TurnItemSourceAnswerHidden,
		},
		{
			name: "display hide with a wellbeing replacement",
			moderation: &protocol.AgentMessageModeration{
				Display: &protocol.AgentMessageDisplay{
					Mode:        protocol.AgentMessageDisplayModeHide,
					Version:     &version,
					Replacement: &protocol.AnswerReplacement{Kind: "wellbeingPromptHelpline"},
				},
			},
			wantSource: agentproto.TurnItemSourceAnswerWellbeing,
		},
		{
			name: "display hide with a replacement of another kind",
			moderation: &protocol.AgentMessageModeration{
				Display: &protocol.AgentMessageDisplay{
					Mode:        protocol.AgentMessageDisplayModeHide,
					Version:     &version,
					Replacement: &protocol.AnswerReplacement{Kind: "futureReplacement"},
				},
			},
			wantSource: agentproto.TurnItemSourceAnswerHidden,
		},
		{
			name:       "display block",
			moderation: &protocol.AgentMessageModeration{Display: &protocol.AgentMessageDisplay{Mode: protocol.AgentMessageDisplayModeBlock, Version: &version}},
			wantSource: agentproto.TurnItemSourceAnswerBlocked,
		},
		{
			name:       "unreadable instruction keeps the answer restricted",
			moderation: &protocol.AgentMessageModeration{Moderated: true},
			wantSource: agentproto.TurnItemSourceAnswerHidden,
		},
		{
			name:       "unknown mode stays restricted",
			moderation: &protocol.AgentMessageModeration{Display: &protocol.AgentMessageDisplay{Mode: "futureMode", Version: &version}},
			wantSource: agentproto.TurnItemSourceAnswerHidden,
		},
		{
			name:       "legacy hide action",
			moderation: &protocol.AgentMessageModeration{Display: &protocol.AgentMessageDisplay{Action: "hide"}},
			wantSource: agentproto.TurnItemSourceAnswerHidden,
		},
		{
			name:       "legacy block action",
			moderation: &protocol.AgentMessageModeration{Display: &protocol.AgentMessageDisplay{Action: "block"}},
			wantSource: agentproto.TurnItemSourceAnswerBlocked,
		},
		{
			name: "legacy unknown action on a moderated answer",
			moderation: &protocol.AgentMessageModeration{
				Moderated: true,
				Display:   &protocol.AgentMessageDisplay{Action: "futureAction"},
			},
			wantSource: agentproto.TurnItemSourceAnswerHidden,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			source, restricted := restrictedAnswerSource(tc.moderation)
			if tc.wantSource == "" {
				if restricted {
					t.Fatalf("expected the answer to be presented, got restricted source %q", source)
				}
				return
			}
			if !restricted || source != tc.wantSource {
				t.Fatalf("restricted source = %q, %v; want %q, true", source, restricted, tc.wantSource)
			}
		})
	}

	if source, restricted := restrictedAnswerSource(nil); restricted || source != "" {
		t.Fatalf("an answer without moderation must be presented, got %q, %v", source, restricted)
	}
	if _, restricted := restrictedAnswerSource(&protocol.AgentMessageModeration{}); restricted {
		t.Fatal("moderation {moderated: false} without a display instruction must not restrict the answer")
	}
}

func TestConvertRestrictedAnswerKeepsNoText(t *testing.T) {
	t.Parallel()

	started, completed := int64(1000), int64(1500)
	item := &protocol.AgentMessageThreadItem{
		ID:            "msg-1",
		Text:          "the raw answer that must not be presented",
		StartedAtMs:   &started,
		CompletedAtMs: &completed,
		Moderation: &protocol.AgentMessageModeration{
			Moderated: true,
			Display: &protocol.AgentMessageDisplay{
				Mode:    protocol.AgentMessageDisplayModeBlock,
				Version: uint8Ptr(1),
				Reason:  &protocol.BlockReason{Kind: "protection", ProtectionType: "self_harm"},
			},
		},
	}
	ti, ok := convertThreadItem(item)
	if !ok {
		t.Fatal("expected the restricted answer to convert")
	}
	if !agentproto.IsRestrictedAnswer(ti) || ti.Source != agentproto.TurnItemSourceAnswerBlocked {
		t.Fatalf("restricted item = %+v", ti)
	}
	if ti.Text != "" || ti.Phase != "" || ti.Citations != nil || ti.HasDetail {
		t.Fatalf("restricted item must carry no answer content: %+v", ti)
	}
	if ti.ID != "msg-1" || ti.StartedAtMs != started || ti.CompletedAtMs != completed || ti.DurationMs != 500 || ti.Status != "completed" {
		t.Fatalf("restricted item must keep identity, timing and completion: %+v", ti)
	}
}

func TestRestrictedAnswerCompletionAndTurnItemsCarryNoText(t *testing.T) {
	tmp := t.TempDir()
	repoDir := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}

	tr := &mockTransport{}
	m2BaseTransportHandlers(repoDir, tr, nil)
	evCh := make(chan agentproto.SessionEvent, 256)
	svc, _ := newCodexDriverService(t, agentsvc.Options{
		StateDir:       filepath.Join(tmp, "state"),
		OnSessionEvent: func(ev agentproto.SessionEvent) { evCh <- ev },
	}, tr, "/opt/homebrew/bin/codex")

	proj, _, err := svc.AddProject("Moderated-Answer", repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSession(proj.ID, "Moderated answer", "gpt-5.4", "medium")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.StartTurn(context.Background(), sess.ID, "go", "gpt-5.4", "medium"); err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	tr.emitNotify(ctx, protocol.NotifyItemStarted, map[string]any{
		"threadId":    "thr-m2",
		"turnId":      "turn-m2-1",
		"startedAtMs": int64(1000),
		"item": map[string]any{
			"type":  "agentMessage",
			"id":    "msg-mod-1",
			"text":  "",
			"phase": "final_answer",
		},
	})
	started := batch1SessionEventWait(t, evCh, func(ev agentproto.SessionEvent) bool {
		return ev.Type == "item_started" && ev.ItemID == "msg-mod-1"
	})
	if started.Item == nil || started.Item.Kind != "assistant" {
		t.Fatalf("the answer must stream as a normal assistant item: %+v", started.Item)
	}
	tr.emitNotify(ctx, protocol.NotifyAgentMessageDelta, map[string]any{
		"threadId": "thr-m2",
		"turnId":   "turn-m2-1",
		"itemId":   "msg-mod-1",
		"delta":    "raw answer that moderation hides",
	})
	batch1SessionEventWait(t, evCh, func(ev agentproto.SessionEvent) bool {
		return ev.Type == "agent_delta" && ev.ItemID == "msg-mod-1"
	})

	moderatedWireItem := func() map[string]any {
		return map[string]any{
			"type":        "agentMessage",
			"id":          "msg-mod-1",
			"text":        "raw answer that moderation hides",
			"phase":       "final_answer",
			"startedAtMs": int64(1000),
			"moderation": map[string]any{
				"moderated": true,
				"display": map[string]any{
					"mode":    "hide",
					"version": 1,
					"replacement": map[string]any{
						"kind": "wellbeingPromptHelpline",
					},
				},
			},
		}
	}
	tr.emitNotify(ctx, protocol.NotifyItemCompleted, map[string]any{
		"threadId":      "thr-m2",
		"turnId":        "turn-m2-1",
		"completedAtMs": int64(1500),
		"item":          moderatedWireItem(),
	})
	completed := batch1SessionEventWait(t, evCh, func(ev agentproto.SessionEvent) bool {
		return ev.Type == "item_completed" && ev.ItemID == "msg-mod-1"
	})
	if completed.Item == nil || !agentproto.IsRestrictedAnswer(*completed.Item) {
		t.Fatalf("completed item must be a restricted notification: %+v", completed.Item)
	}
	if completed.Item.Source != agentproto.TurnItemSourceAnswerWellbeing || completed.Text != "" || completed.Item.Text != "" {
		t.Fatalf("restricted completion leaked answer text: event text %q, item %+v", completed.Text, completed.Item)
	}

	tr.emitNotify(ctx, protocol.NotifyTurnCompleted, map[string]any{
		"threadId": "thr-m2",
		"turn": map[string]any{
			"id":     "turn-m2-1",
			"status": "completed",
			"items":  []any{moderatedWireItem()},
		},
	})
	turnDone := batch1SessionEventWait(t, evCh, func(ev agentproto.SessionEvent) bool {
		return ev.Type == "turn_completed" && ev.TurnID == "turn-m2-1"
	})
	if agentproto.FinalAssistantReply(turnDone.TurnItems) != "" {
		t.Fatalf("turn items leaked the restricted answer: %q", agentproto.FinalAssistantReply(turnDone.TurnItems))
	}
	for _, item := range turnDone.TurnItems {
		if item.ID != "msg-mod-1" {
			continue
		}
		if !agentproto.IsRestrictedAnswer(item) || strings.Contains(item.Text, "raw answer") {
			t.Fatalf("turn item must stay a text-less restricted notification: %+v", item)
		}
		return
	}
	t.Fatalf("turn items do not include the restricted answer: %+v", turnDone.TurnItems)
}

func TestRestrictedAnswerWireItemDecodesThroughSDKAdmission(t *testing.T) {
	t.Parallel()

	raw := `{"threadId":"thr","turnId":"turn-1","completedAtMs":1500,"item":{"type":"agentMessage","id":"msg-1","text":"raw","phase":"final_answer",` +
		`"moderation":{"moderated":true,"display":{"mode":"hide","version":1,"replacement":{"kind":"wellbeingPromptHelpline"}}}}}`
	var notif protocol.ItemCompletedNotification
	if err := json.Unmarshal([]byte(raw), &notif); err != nil {
		t.Fatalf("decode item/completed: %v", err)
	}
	item, ok := notif.Item.Value.(*protocol.AgentMessageThreadItem)
	if !ok || item == nil || item.Moderation == nil {
		t.Fatalf("expected a moderated agentMessage item, got %#v", notif.Item.Value)
	}
	if _, restricted := restrictedAnswerSource(item.Moderation); !restricted {
		t.Fatalf("wire moderation must restrict the answer: %+v", item.Moderation)
	}
}

// A presentation instruction the client cannot read used to fail decoding, so
// neither item/completed nor turn/completed reached the driver. The turn then
// stayed running with the streamed text still on screen. Such an instruction now
// restricts the answer and the turn ends normally.
func TestUnreadableDisplayInstructionHidesAnswerAndEndsTurn(t *testing.T) {
	const rawText = "raw answer that an unreadable instruction hides"
	for _, tc := range []struct {
		name    string
		wireMod string
	}{
		{name: "unknown mode", wireMod: `,"moderation":{"moderated":true,"display":{"mode":"future","version":1,"futureHint":"new"}}`},
		{name: "unsupported version", wireMod: `,"moderation":{"moderated":false,"display":{"mode":"show","version":2,"trustedContacts":"skip"}}`},
		{name: "display of the wrong type", wireMod: `,"moderation":{"moderated":true,"display":"hidden"}`},
		{name: "moderation of the wrong type", wireMod: `,"moderation":"hidden"`},
		{name: "moderated is null", wireMod: `,"moderation":{"moderated":null,"display":{"mode":"show","version":1,"trustedContacts":"skip"}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tmp := t.TempDir()
			repoDir := filepath.Join(tmp, "repo")
			if err := os.MkdirAll(repoDir, 0o755); err != nil {
				t.Fatal(err)
			}
			tr := &mockTransport{}
			m2BaseTransportHandlers(repoDir, tr, nil)

			var (
				diagMu        sync.Mutex
				handlerErrors []string
			)
			evCh := make(chan agentproto.SessionEvent, 256)
			svc, _ := newCodexDriverService(t, agentsvc.Options{
				StateDir: filepath.Join(tmp, "state"),
				Diag: func(category, event string, fields map[string]any) {
					if category != "agent" || event != "sdk.handler_error" {
						return
					}
					diagMu.Lock()
					handlerErrors = append(handlerErrors, fmt.Sprint(fields["method"], ": ", fields["error"]))
					diagMu.Unlock()
				},
				OnSessionEvent: func(ev agentproto.SessionEvent) { evCh <- ev },
			}, tr, "/opt/homebrew/bin/codex")

			proj, _, err := svc.AddProject("Unreadable-Display", repoDir)
			if err != nil {
				t.Fatal(err)
			}
			sess, _, err := svc.CreateSession(proj.ID, "Unreadable display", "gpt-5.4", "medium")
			if err != nil {
				t.Fatal(err)
			}
			if _, _, err := svc.StartTurn(context.Background(), sess.ID, "go", "gpt-5.4", "medium"); err != nil {
				t.Fatal(err)
			}

			ctx := context.Background()
			tr.emitNotify(ctx, protocol.NotifyItemStarted, map[string]any{
				"threadId":    "thr-m2",
				"turnId":      "turn-m2-1",
				"startedAtMs": int64(1000),
				"item": map[string]any{
					"type":  "agentMessage",
					"id":    "msg-unreadable-1",
					"text":  "",
					"phase": "final_answer",
				},
			})
			batch1SessionEventWait(t, evCh, func(ev agentproto.SessionEvent) bool {
				return ev.Type == "item_started" && ev.ItemID == "msg-unreadable-1"
			})
			tr.emitNotify(ctx, protocol.NotifyAgentMessageDelta, map[string]any{
				"threadId": "thr-m2",
				"turnId":   "turn-m2-1",
				"itemId":   "msg-unreadable-1",
				"delta":    rawText,
			})
			batch1SessionEventWait(t, evCh, func(ev agentproto.SessionEvent) bool {
				return ev.Type == "agent_delta" && ev.ItemID == "msg-unreadable-1"
			})

			rawItem := json.RawMessage(`{"type":"agentMessage","id":"msg-unreadable-1","text":"` + rawText + `","phase":"final_answer","startedAtMs":1000` + tc.wireMod + `}`)
			tr.emitNotify(ctx, protocol.NotifyItemCompleted, map[string]any{
				"threadId":      "thr-m2",
				"turnId":        "turn-m2-1",
				"completedAtMs": int64(1500),
				"item":          rawItem,
			})
			completed := batch1SessionEventWait(t, evCh, func(ev agentproto.SessionEvent) bool {
				return ev.Type == "item_completed" && ev.ItemID == "msg-unreadable-1"
			})
			if completed.Item == nil || !agentproto.IsRestrictedAnswer(*completed.Item) {
				t.Fatalf("the unreadable instruction must restrict the answer: %+v", completed.Item)
			}
			if completed.Item.Source != agentproto.TurnItemSourceAnswerHidden {
				t.Fatalf("restricted source = %q, want %q", completed.Item.Source, agentproto.TurnItemSourceAnswerHidden)
			}
			if completed.Text != "" || completed.Item.Text != "" {
				t.Fatalf("restricted completion leaked answer text: %q, %+v", completed.Text, completed.Item)
			}

			tr.emitNotify(ctx, protocol.NotifyTurnCompleted, map[string]any{
				"threadId": "thr-m2",
				"turn": map[string]any{
					"id":     "turn-m2-1",
					"status": "completed",
					"items":  []any{rawItem},
				},
			})
			turnDone := batch1SessionEventWait(t, evCh, func(ev agentproto.SessionEvent) bool {
				return ev.Type == "turn_completed" && ev.TurnID == "turn-m2-1"
			})
			if agentproto.FinalAssistantReply(turnDone.TurnItems) != "" {
				t.Fatalf("turn items leaked the restricted answer: %q", agentproto.FinalAssistantReply(turnDone.TurnItems))
			}

			diagMu.Lock()
			defer diagMu.Unlock()
			if len(handlerErrors) != 0 {
				t.Fatalf("an unreadable instruction must not report a handler error, got %v", handlerErrors)
			}
		})
	}
}

func uint8Ptr(v uint8) *uint8 { return &v }
