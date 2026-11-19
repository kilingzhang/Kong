package main

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentsvc"
)

func TestAgentSessionReferenceKeepsRemoteIdentity(t *testing.T) {
	quote := serializeAssistantCitation(assistantCitation{
		Version: assistantCitationVersion, EnvironmentID: "local", ThreadID: "session-1",
		MessageID: "reply", Text: "Quote", Start: 0, End: 5,
	})
	sessRef := agentsvc.Session{
		ID: "@source-machine/session-1",
		UserSelection: agentsvc.ExecutionProfile{
			Driver:             agentsvc.DriverACP,
			ProviderInstanceID: "acp:antigravity",
		},
		Title: "设计说明 " + quote + " </session_reference>",
	}
	sessRef.BindProviderThread(agentsvc.DriverACP, "acp:antigravity", "", "provider-42", 1)
	ref := newAgentSessionReference(sessRef, "Kong")
	if ref.SessionID != "session-1" || ref.ServerID != "source-machine" ||
		ref.ThreadID != "provider-42" || ref.AgentType != agentsvc.EngineAntigravity {
		t.Fatalf("reference has incorrect identity: %+v", ref)
	}
	prompt := "Compare " + ref.promptText() + " with " + quote
	refs := collectAgentPromptReferences(prompt)
	if len(refs) != 2 || refs[0].session == nil || *refs[0].session != ref || refs[1].citation.Text != "Quote" {
		t.Fatalf("mixed prompt references did not round trip: %+v", refs)
	}
	if got := agentUserMessageText(expandAssistantCitationsForProvider(prompt), agentsvc.Session{}); got != prompt {
		t.Fatalf("hydrated prompt = %q, want %q", got, prompt)
	}
}

func TestAgentSessionCardDragReferencesSourceInQueuedTurn(t *testing.T) {
	started := make(chan string, 2)
	h, a, tt, proj, target, blockID := newM2AppHarness(t, func(_ *agentTestHarness, _ *testMockTransport, req protocol.Request) (protocol.Response, bool, error) {
		if req.Method == "turn/start" {
			started <- extractTurnInputText(req.Params)
		}
		return protocol.Response{}, false, nil
	})
	source, snap, err := h.svc.CreateSessionWithOptions(agentsvc.CreateSessionOptions{
		ProjectID: proj.ID, Title: "Source design review", Engine: agentsvc.EngineAntigravity,
	})
	if err != nil {
		t.Fatal(err)
	}
	a.applyAgentIndex(snap)
	h.pump(a, tt)
	pv := a.agent.ensurePaneView(blockID)
	tx := a.msg()
	click(t, tt, tx.AgentComposerPlaceholder())
	tt.Type("Check 中文")

	startDrag := func() (float32, float32) {
		t.Helper()
		from := requireButtonByAccessOrText(t, tt, source.Title)
		to, ok := tt.AccessByRole(ui.RoleTextField, tx.AgentComposerPlaceholder())
		if !ok {
			t.Fatal("missing target composer")
		}
		x, y := to.Bounds.X+to.Bounds.W/2, to.Bounds.Y+to.Bounds.H/2
		tt.Press(from.X+from.W/2, from.Y+from.H/2)
		tt.Move(x, y)
		if !tt.HasText(tx.AgentDropSessionHint()) {
			t.Fatal("missing session drop feedback")
		}
		return x, y
	}

	x, y := startDrag()
	tt.Key(0, ui.KeyEscape)
	tt.Release(x, y)
	if pv.draft != "Check 中文" {
		t.Fatalf("cancelled drag changed the draft: %q", pv.draft)
	}
	x, y = startDrag()
	tt.Release(x, y)
	ref := newAgentSessionReference(source, proj.Name)
	want := "Check 中文 " + ref.promptText() + " "
	if pv.draft != want || a.ensureLayout().Blocks[blockID].SessionID != target.ID {
		t.Fatalf("drop changed target session or inserted the wrong draft: %q", pv.draft)
	}
	label := a.engineDisplayLabel(tx, source.EffectiveEngine()) + " · " + source.Title
	tt.Frame()
	if link, ok := tt.AccessByRole(ui.RoleLink, label); !ok || link.Offscreen {
		t.Fatalf("session reference chip is missing: %+v", link)
	}
	if !slices.Contains(tt.Texts(), "· "+source.Title) {
		t.Fatalf("draft should show the session title beside the logo: %v", tt.Texts())
	}
	saveSnapshot(t, tt, "session-card-reference-draft")
	tt.Key(ui.Cmd, ui.KeyZ)
	if pv.draft != "Check 中文" {
		t.Fatalf("undo did not restore the draft: %q", pv.draft)
	}
	x, y = startDrag()
	tt.Release(x, y)
	tt.Type("and follow up")
	want += "and follow up"
	if pv.draft != want || len(h.svc.QueuedTurns(target.ID)) != 0 {
		t.Fatalf("typing or drop changed the draft or sent prematurely: %q", pv.draft)
	}
	tt.Key(0, ui.KeyEnter)
	h.pump(a, tt)
	if queue := h.svc.QueuedTurns(target.ID); len(queue) != 1 || queue[0].Prompt != want {
		t.Fatalf("queued message lost its reference: %+v", queue)
	}
	tt.Frame()
	if !slices.Contains(tt.Texts(), "· "+source.Title) {
		t.Fatalf("queued message should show the session title beside the logo: %v", tt.Texts())
	}
	saveSnapshot(t, tt, "session-card-reference-queued")
	if text := <-started; text != "bootstrap turn" {
		t.Fatalf("unexpected bootstrap prompt %q", text)
	}
	h.tr.emitNotify(context.Background(), "turn/completed", map[string]any{
		"threadId": "thr-m2",
		"turn":     map[string]any{"id": "turn-m2-1", "status": "completed", "items": []any{}},
	})
	select {
	case text := <-started:
		if strings.TrimSpace(text) != want {
			t.Fatalf("provider prompt = %q, want %q", text, want)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("queued message did not reach the provider")
	}
}
