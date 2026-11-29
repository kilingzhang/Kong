package main

import (
	"context"
	"kong/internal/agentproto"
	"kong/internal/citation"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentsvc"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
)

func TestAgentSessionReferenceKeepsRemoteIdentity(t *testing.T) {
	quote := citation.Serialize(citation.Citation{
		Version: citation.Version, EnvironmentID: "local", ThreadID: "session-1",
		MessageID: "reply", Text: "Quote", Start: 0, End: 5,
	})
	sessRef := agentproto.Session{
		ID: "@source-machine/session-1",
		UserSelection: agentproto.ExecutionProfile{
			Driver:             agentproto.DriverACP,
			ProviderInstanceID: "acp:antigravity",
		},
		Title: "设计说明 " + quote + " </session_reference>",
	}
	sessRef.BindProviderThread(agentproto.DriverACP, "acp:antigravity", "", "provider-42", 1)
	ref := newAgentSessionReference(sessRef, "Kong")
	if ref.SessionID != "session-1" || ref.ServerID != "source-machine" ||
		ref.ThreadID != "provider-42" || ref.AgentType != agentproto.EngineAntigravity {
		t.Fatalf("reference has incorrect identity: %+v", ref)
	}
	prompt := "Compare " + ref.promptText() + " with " + quote
	refs := collectAgentPromptReferences(prompt)
	if len(refs) != 2 || refs[0].session == nil || *refs[0].session != ref || refs[1].citation.Text != "Quote" {
		t.Fatalf("mixed prompt references did not round trip: %+v", refs)
	}
	if got := agentUserMessageText(citation.ExpandForProvider(prompt), agentproto.Session{}); got != prompt {
		t.Fatalf("hydrated prompt = %q, want %q", got, prompt)
	}
}

func TestAgentSessionCardDragReferencesSourceInQueuedTurn(t *testing.T) {
	started := make(chan string, 2)
	h, a, tt, proj, target, blockID := newM2AppHarness(t, func(_ *agentTestHarness, _ *testMockTransport, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, bool, error) {
		if req.Method == "turn/start" {
			started <- extractTurnInputText(req.Params)
		}
		return agentsvc.MockJSONRPCResponse{}, false, nil
	})
	source, snap, err := h.svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID, Title: "Source design review", Engine: agentproto.EngineAntigravity,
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
	ref := a.buildAgentSessionReference(source, proj.Name)
	want := "Check 中文 " + ref.promptText() + " "
	if pv.draft != want || a.wsCtrl().EnsureLayout().Blocks[blockID].SessionID != target.ID {
		t.Fatalf("drop changed target session or inserted the wrong draft: %q", pv.draft)
	}
	label := a.settingsCtrl().EngineDisplayLabel(tx, source.EffectiveEngine()) + " · " + source.Title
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

func TestAgentSessionReferenceCanonicalHostIDAndCrossHostResolve(t *testing.T) {
	const (
		localHostID = "hostid:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
		peerBHostID = "hostid:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
		userCHostID = "hostid:cccccccccccccccccccccccccccccccc"
	)
	a := newApp()
	a.server.Status.HostID = localHostID
	a.gw.Nodes = map[string]*meshNodeState{
		"host:peer-b": {
			Summary: kongrpc.MeshNodeSummary{
				ID:     "host:peer-b",
				HostID: peerBHostID,
			},
			InMesh: true,
		},
	}
	a.gw.Hosts = []kongproto.HostRecord{
		{
			ID:     "host:user-c",
			HostID: userCHostID,
			Label:  "User C",
		},
	}
	a.applyAgentIndex(agentproto.IndexSnapshot{
		Sessions: []agentproto.Session{
			{ID: "sess-local", ProjectID: "proj-local", Title: "Local"},
			{ID: "@host:peer-b/sess-remote", ProjectID: "@host:peer-b/proj-remote", Title: "Remote B"},
			{ID: "@host:user-c/sess-c", ProjectID: "@host:user-c/proj-c", Title: "Remote C"},
		},
	})

	localRef := a.buildAgentSessionReference(agentproto.Session{
		ID:            "sess-local",
		UserSelection: agentproto.ExecutionProfile{Driver: agentproto.DriverClaude},
		Title:         "Local",
	}, "Kong")
	if localRef.ServerID != localHostID {
		t.Fatalf("local reference server_id = %q, want %q", localRef.ServerID, localHostID)
	}

	peerBRef := a.buildAgentSessionReference(agentproto.Session{
		ID:            "@host:peer-b/sess-remote",
		UserSelection: agentproto.ExecutionProfile{Driver: agentproto.DriverCodex},
		Title:         "Remote B",
	}, "Kong")
	if peerBRef.ServerID != peerBHostID {
		t.Fatalf("peer B reference server_id = %q, want %q", peerBRef.ServerID, peerBHostID)
	}

	userCRef := a.buildAgentSessionReference(agentproto.Session{
		ID:            "@host:user-c/sess-c",
		UserSelection: agentproto.ExecutionProfile{Driver: agentproto.DriverACP, ProviderInstanceID: "acp:antigravity"},
		Title:         "Remote C",
	}, "Kong")
	if userCRef.ServerID != userCHostID {
		t.Fatalf("user C reference server_id = %q, want %q", userCRef.ServerID, userCHostID)
	}

	rawDraft := "Check " +
		`<session_reference>{"session_id":"sess-local","agent_type":"claude","server_id":"local","title":"Local"}</session_reference>` +
		" and " +
		`<session_reference>{"session_id":"sess-remote","agent_type":"codex","server_id":"host:peer-b","title":"Remote B"}</session_reference>` +
		" and " + userCRef.promptText() + " done"
	canon := a.canonicalizeSessionReferences(rawDraft)
	refs := collectAgentPromptReferences(canon)
	if len(refs) != 3 {
		t.Fatalf("expected 3 canonical references, got %d (%q)", len(refs), canon)
	}
	if refs[0].session.ServerID != localHostID || refs[1].session.ServerID != peerBHostID || refs[2].session.ServerID != userCHostID {
		t.Fatalf("canonicalized server_ids = [%q %q %q], want [%q %q %q]",
			refs[0].session.ServerID, refs[1].session.ServerID, refs[2].session.ServerID,
			localHostID, peerBHostID, userCHostID)
	}
	if got := a.canonicalizeSessionReferences(canon); got != canon {
		t.Fatalf("canonicalizing already-canonical text changed output: %q", got)
	}
	if unchanged := "plain prose without refs"; a.canonicalizeSessionReferences(unchanged) != unchanged {
		t.Fatalf("plain text changed unexpectedly")
	}

	if got := a.resolveAgentSessionReferenceTarget(&agentSessionReference{SessionID: "sess-local", ServerID: localHostID}); got != "sess-local" {
		t.Fatalf("resolve local HostID = %q, want sess-local", got)
	}
	if got := a.resolveAgentSessionReferenceTarget(&agentSessionReference{SessionID: "sess-remote", ServerID: peerBHostID}); got != "@host:peer-b/sess-remote" {
		t.Fatalf("resolve peer B HostID = %q, want @host:peer-b/sess-remote", got)
	}
	if got := a.resolveAgentSessionReferenceTarget(&agentSessionReference{SessionID: "sess-c", ServerID: userCHostID}); got != "@host:user-c/sess-c" {
		t.Fatalf("resolve user C HostID = %q, want @host:user-c/sess-c", got)
	}
	// Legacy prompt created with relative "local" referencing a session now indexed under a peer.
	if got := a.resolveAgentSessionReferenceTarget(&agentSessionReference{SessionID: "sess-remote", ServerID: localServerID}); got != "@host:peer-b/sess-remote" {
		t.Fatalf("legacy local fallback = %q, want @host:peer-b/sess-remote", got)
	}
}

func TestAgentSessionCardDragEmitsCanonicalHostIDAndClickFocuses(t *testing.T) {
	const localHostID = "hostid:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	h, a, tt, proj, _, blockID := newM2AppHarness(t, func(_ *agentTestHarness, _ *testMockTransport, _ agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, bool, error) {
		return agentsvc.MockJSONRPCResponse{}, false, nil
	})
	a.server.Status.HostID = localHostID

	source, snap, err := h.svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Title:     "Canonical Host Source",
		Engine:    agentproto.EngineClaude,
	})
	if err != nil {
		t.Fatal(err)
	}
	a.applyAgentIndex(snap)
	h.pump(a, tt)

	tx := a.msg()
	from := requireButtonByAccessOrText(t, tt, source.Title)
	to, ok := tt.AccessByRole(ui.RoleTextField, tx.AgentComposerPlaceholder())
	if !ok {
		t.Fatal("missing target composer")
	}
	x, y := to.Bounds.X+to.Bounds.W/2, to.Bounds.Y+to.Bounds.H/2
	tt.Press(from.X+from.W/2, from.Y+from.H/2)
	tt.Move(x, y)
	tt.Release(x, y)

	pv := a.agent.ensurePaneView(blockID)
	refs := collectAgentPromptReferences(pv.draft)
	if len(refs) != 1 || refs[0].session == nil {
		t.Fatalf("expected 1 dropped reference in draft, got %q", pv.draft)
	}
	if refs[0].session.ServerID != localHostID {
		t.Fatalf("dropped reference server_id = %q, want %q", refs[0].session.ServerID, localHostID)
	}

	tt.Frame()
	label := a.settingsCtrl().EngineDisplayLabel(tx, source.EffectiveEngine()) + " · " + source.Title
	link, ok := tt.AccessByRole(ui.RoleLink, label)
	if !ok || link.Offscreen {
		t.Fatalf("expected rendered session reference chip %q, got %+v", label, link)
	}
	cx, cy := link.Bounds.X+link.Bounds.W/2, link.Bounds.Y+link.Bounds.H/2
	tt.Press(cx, cy)
	tt.Release(cx, cy)
	tt.Frame()
	if got := a.wsCtrl().EnsureLayout().Blocks[blockID].SessionID; got != source.ID {
		t.Fatalf("clicking chip focused session %q, want %q", got, source.ID)
	}
}
