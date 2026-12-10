package main

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"kong/internal/agentproto"
)

// A moderated answer reaches the screen as the provider's display instruction says: a
// restricted one becomes a notice and never the text that streamed before the restriction,
// and one the provider still allows stays a normal answer. A wellbeing instruction adds
// the client's own helpline note: in place of a hidden answer, or under a presented one.
func TestAgentModeratedAnswerRendersAsInstructed(t *testing.T) {
	const (
		secret = "moderated raw answer under review"
		itemID = "msg-mod-ui-1"
	)
	for _, tc := range []struct {
		name       string
		display    map[string]any
		restricted bool
		notice     string // "wellbeing" or "blocked": the notice that replaces a restricted answer
		note       string // "prompt" or "answer": the wellbeing note under a presented answer
	}{
		{
			name: "hide with a helpline replacement shows the wellbeing note",
			display: map[string]any{
				"mode": "hide", "version": 1,
				"replacement": map[string]any{"kind": "wellbeingPromptHelpline"},
			},
			restricted: true,
			notice:     "wellbeing",
		},
		{
			name: "block replaces the answer with a notice",
			display: map[string]any{
				"mode": "block", "version": 1,
				"reason": map[string]any{"kind": "cyber", "trustedAccess": false},
			},
			restricted: true,
			notice:     "blocked",
		},
		{
			name:       "show keeps the answer",
			display:    map[string]any{"mode": "show", "version": 1, "trustedContacts": "skip"},
			restricted: false,
		},
		{
			name: "show with a note about the prompt keeps the answer and adds the note",
			display: map[string]any{
				"mode": "show", "version": 1, "trustedContacts": "check",
				"annotation": map[string]any{"kind": "wellbeingHelpline", "subject": "prompt"},
			},
			note: "prompt",
		},
		{
			name: "show with a note about the answer keeps the answer and adds the note",
			display: map[string]any{
				"mode": "show", "version": 1, "trustedContacts": "skip",
				"annotation": map[string]any{"kind": "wellbeingHelpline", "subject": "answer"},
			},
			note: "answer",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, a, tt, _, sess, _ := newM2AppHarness(t, nil)
			startMs, doneMs := int64(1000), int64(1500)
			ctx := context.Background()
			sv := a.chatCtrl().State.EnsureSessionView(sess.ID)

			h.tr.emitNotify(ctx, "item/started", map[string]any{
				"threadId": "thr-m2", "turnId": "turn-m2-1", "startedAtMs": startMs,
				"item": map[string]any{"type": "agentMessage", "id": itemID, "text": "", "phase": "final_answer"},
			})
			h.tr.emitNotify(ctx, "item/agentMessage/delta", map[string]any{
				"threadId": "thr-m2", "turnId": "turn-m2-1", "itemId": itemID, "delta": secret,
			})
			// The service coalesces deltas on a real-time window, so wait for the event itself.
			h.waitForEvent(t, a, tt, "agent_delta")
			tt.Frame()
			if !tt.HasText(secret) {
				t.Fatalf("expected the answer to stream before the display instruction arrives; texts=%v", tt.Texts())
			}

			moderated := map[string]any{
				"type": "agentMessage", "id": itemID, "text": secret, "phase": "final_answer", "startedAtMs": startMs,
				"moderation": map[string]any{"moderated": true, "display": tc.display},
			}
			h.tr.emitNotify(ctx, "item/completed", map[string]any{
				"threadId": "thr-m2", "turnId": "turn-m2-1", "completedAtMs": doneMs, "item": moderated,
			})
			h.tr.emitNotify(ctx, "turn/completed", map[string]any{
				"threadId": "thr-m2",
				"turn":     map[string]any{"id": "turn-m2-1", "status": "completed", "items": []any{moderated}},
			})
			h.waitForEvent(t, a, tt, "turn_completed")
			tt.Advance(400 * time.Millisecond)
			tt.Frame()

			noticeFor := func(kind string) string {
				switch kind {
				case "wellbeing":
					return a.msg().SysNotifAnswerWellbeing()
				case "blocked":
					return a.msg().SysNotifAnswerBlocked()
				}
				return ""
			}
			noteFor := func(kind string) string {
				switch kind {
				case "prompt":
					return a.msg().SysWellbeingNotePrompt()
				case "answer":
					return a.msg().SysWellbeingNoteAnswer()
				}
				return ""
			}
			assertOutcome := func(step string) {
				t.Helper()
				ri := sv.LookupRenderItem("turn-m2-1", itemID)
				if ri == nil {
					t.Fatalf("%s: answer item missing", step)
				}
				restricted := agentproto.IsRestrictedAnswer(agentproto.TurnItem{Kind: ri.Kind, Source: ri.Source})
				if restricted != tc.restricted {
					t.Fatalf("%s: restricted=%v, want %v; item=%+v", step, restricted, tc.restricted, ri)
				}
				if tt.HasText(secret) == tc.restricted {
					t.Fatalf("%s: answer text rendered=%v, want %v; texts=%v", step, tt.HasText(secret), !tc.restricted, tt.Texts())
				}
				if restricted && ri.Text != "" {
					t.Fatalf("%s: restricted answer keeps text in the view model: %+v", step, ri)
				}
				if notice := noticeFor(tc.notice); notice != "" && !tt.HasText(notice) {
					t.Fatalf("%s: missing moderation notice %q; texts=%v", step, notice, tt.Texts())
				}
				if want := noteFor(tc.note); want != "" {
					if !tt.HasText(want) {
						t.Fatalf("%s: missing wellbeing note %q; texts=%v", step, want, tt.Texts())
					}
					for _, other := range []string{noteFor("prompt"), noteFor("answer"), noticeFor("wellbeing"), noticeFor("blocked")} {
						if other != "" && other != want && tt.HasText(other) {
							t.Fatalf("%s: unexpected safety text %q; texts=%v", step, other, tt.Texts())
						}
					}
				}
			}
			assertOutcome("after the display instruction")
			mode, _ := tc.display["mode"].(string)
			saveSnapshot(t, tt, "moderated-answer-dark-"+mode+"-"+tc.note)
			a.prefs.Interface.Scheme = 1
			tt.SetDark(false)
			tt.Frame()
			saveSnapshot(t, tt, "moderated-answer-light-"+mode+"-"+tc.note)
			tt.SetDark(true)
			a.prefs.Interface.Scheme = 2

			// A delta that arrives after the instruction must not change the outcome.
			h.tr.emitNotify(ctx, "item/agentMessage/delta", map[string]any{
				"threadId": "thr-m2", "turnId": "turn-m2-1", "itemId": itemID, "delta": " late " + secret,
			})
			h.waitForEvent(t, a, tt, "agent_delta")
			tt.Frame()
			assertOutcome("after a late delta")
		})
	}
}

// An instruction the client cannot read must not strand the turn. The answer is
// hidden, the notice replaces it, and the session settles like any other
// completed turn.
func TestAgentUnreadableModerationHidesAnswerAndEndsTurn(t *testing.T) {
	const (
		secret = "raw answer under an unreadable instruction"
		itemID = "msg-unreadable-ui-1"
	)
	for _, tc := range []struct {
		name       string
		moderation json.RawMessage
	}{
		{name: "unknown mode", moderation: json.RawMessage(`{"moderated":true,"display":{"mode":"future","version":1,"futureHint":"new"}}`)},
		{name: "unsupported version", moderation: json.RawMessage(`{"moderated":false,"display":{"mode":"show","version":2,"trustedContacts":"skip"}}`)},
		{name: "display of the wrong type", moderation: json.RawMessage(`{"moderated":true,"display":"hidden"}`)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, a, tt, _, sess, _ := newM2AppHarness(t, nil)
			startMs, doneMs := int64(1000), int64(1500)
			ctx := context.Background()
			sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
			if sv.ActiveTurnID != "turn-m2-1" || sv.Status != "running" {
				t.Fatalf("expected a running turn before the answer arrives, got %q / %q", sv.ActiveTurnID, sv.Status)
			}

			h.tr.emitNotify(ctx, "item/started", map[string]any{
				"threadId": "thr-m2", "turnId": "turn-m2-1", "startedAtMs": startMs,
				"item": map[string]any{"type": "agentMessage", "id": itemID, "text": "", "phase": "final_answer"},
			})
			h.tr.emitNotify(ctx, "item/agentMessage/delta", map[string]any{
				"threadId": "thr-m2", "turnId": "turn-m2-1", "itemId": itemID, "delta": secret,
			})
			h.waitForEvent(t, a, tt, "agent_delta")
			tt.Frame()
			if !tt.HasText(secret) {
				t.Fatalf("expected the answer to stream before the display instruction arrives; texts=%v", tt.Texts())
			}

			moderated := map[string]any{
				"type": "agentMessage", "id": itemID, "text": secret, "phase": "final_answer", "startedAtMs": startMs,
				"moderation": tc.moderation,
			}
			h.tr.emitNotify(ctx, "item/completed", map[string]any{
				"threadId": "thr-m2", "turnId": "turn-m2-1", "completedAtMs": doneMs, "item": moderated,
			})
			h.tr.emitNotify(ctx, "turn/completed", map[string]any{
				"threadId": "thr-m2",
				"turn":     map[string]any{"id": "turn-m2-1", "status": "completed", "items": []any{moderated}},
			})
			h.waitForEvent(t, a, tt, "turn_completed")
			tt.Advance(400 * time.Millisecond)
			tt.Frame()

			ri := sv.LookupRenderItem("turn-m2-1", itemID)
			if ri == nil {
				t.Fatal("answer item missing")
			}
			if !agentproto.IsRestrictedAnswer(agentproto.TurnItem{Kind: ri.Kind, Source: ri.Source}) || ri.Text != "" {
				t.Fatalf("the unreadable instruction must hide the answer: %+v", ri)
			}
			if tt.HasText(secret) {
				t.Fatalf("the hidden answer is still rendered; texts=%v", tt.Texts())
			}
			if notice := a.msg().SysNotifAnswerHidden(); !tt.HasText(notice) {
				t.Fatalf("missing moderation notice %q; texts=%v", notice, tt.Texts())
			}
			if sv.ActiveTurnID != "" || sv.Status != "idle" {
				t.Fatalf("the turn must settle, got active turn %q and status %q", sv.ActiveTurnID, sv.Status)
			}
			if errs := h.handlerErrorsSnapshot(); len(errs) != 0 {
				t.Fatalf("the unreadable instruction must not report a handler error, got %v", errs)
			}
			saveSnapshot(t, tt, "unreadable-moderation-answer-dark")
			a.prefs.Interface.Scheme = 1
			tt.SetDark(false)
			tt.Frame()
			saveSnapshot(t, tt, "unreadable-moderation-answer-light")
			tt.SetDark(true)
			a.prefs.Interface.Scheme = 2
		})
	}
}
