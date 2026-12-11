package companion

import (
	"slices"
	"strings"
	"testing"

	"kong/internal/agentproto"
	"kong/locales"
)

func TestParseSideChatCommand(t *testing.T) {
	prompt, ok := ParseSideChatCommand("  /BTW  line 1\nline 2  ")
	if !ok || prompt != "line 1\nline 2" {
		t.Fatalf("expected /btw match, got ok=%v prompt=%q", ok, prompt)
	}
	if _, ok := ParseSideChatCommand("/btwist nope"); ok {
		t.Fatalf("unexpected match on /btwist")
	}
}

func TestSubagentAndWorkflowHelpers(t *testing.T) {
	if got := SubagentMiddleTruncate("abcdefghijklmnopqrstuvwxyz", 11); got != "abcd...wxyz" {
		t.Fatalf("unexpected middle truncate %q", got)
	}
	tx := locales.In("en")
	if got := SubagentStatusLabel(tx, agentproto.SubagentStatusRunning); got != tx.AgentSubagentStatusRunning() {
		t.Fatalf("unexpected status label %q", got)
	}
	if eng := SubagentEffectiveEngine(agentproto.SubagentStateMeta{SubagentID: "antigravity:1"}, nil); eng != agentproto.EngineAntigravity {
		t.Fatalf("expected antigravity engine, got %q", eng)
	}
	if eng := SubagentEffectiveEngine(agentproto.SubagentStateMeta{SubagentID: "claude:1"}, nil); eng != agentproto.EngineClaude {
		t.Fatalf("expected claude engine, got %q", eng)
	}

	wf := &agentproto.SubagentWorkflowMeta{
		Agents: []agentproto.SubagentWorkflowAgent{
			{State: "completed"},
			{State: "running"},
		},
	}
	sess := agentproto.Session{
		ProviderSubagent: &agentproto.ProviderSubagentMeta{TaskType: "local_workflow", Workflow: wf},
	}
	if !IsWorkflowSession(sess) {
		t.Fatalf("expected workflow session true")
	}
	done, total := WorkflowProgressCounts(wf)
	if done != 1 || total != 2 {
		t.Fatalf("expected 1/2, got %d/%d", done, total)
	}
	if got := FormatSubagentDisplayTitle(agentproto.SubagentStateMeta{Role: "Reviewer"}, nil); got == "" {
		t.Fatalf("expected non-empty display title")
	}

	if got := WorktreeHandoffNotificationLabel(tx, &RenderItem{Source: agentproto.TurnItemSourceWorktreeHandoff, Text: "feat/mcp"}); got != tx.WtHandoffContinuedBranchFmt("feat/mcp") {
		t.Fatalf("unexpected branch handoff label %q", got)
	}
	if got := WorktreeHandoffNotificationLabel(tx, &RenderItem{Source: agentproto.TurnItemSourceWorktreeHandoff}); got != tx.WtHandoffContinued() {
		t.Fatalf("unexpected default handoff label %q", got)
	}
}

type fakeSideChatCompanionHost struct {
	Host
	blocks          map[string]BlockRef
	sessions        map[string]agentproto.Session
	syncAttachCalls int
	switched        []string
	resetSwitched   []string
}

func (h *fakeSideChatCompanionHost) FocusWorkspaceBlock(string, string) bool { return true }
func (h *fakeSideChatCompanionHost) BlockByID(id string) (BlockRef, bool) {
	b, ok := h.blocks[id]
	return b, ok
}
func (h *fakeSideChatCompanionHost) SwitchBlockSession(blockID, sessionID string) {
	b := h.blocks[blockID]
	b.SessionID = sessionID
	h.blocks[blockID] = b
	h.switched = append(h.switched, sessionID)
}
func (h *fakeSideChatCompanionHost) ResetAndSwitchBlockSession(blockID, sessionID string) {
	b := h.blocks[blockID]
	b.SessionID = sessionID
	h.blocks[blockID] = b
	h.resetSwitched = append(h.resetSwitched, sessionID)
}
func (h *fakeSideChatCompanionHost) SetBlockSideChatTabs(blockID string, tabs []string) {
	b := h.blocks[blockID]
	b.SideChatTabs = slices.Clone(tabs)
	h.blocks[blockID] = b
}
func (h *fakeSideChatCompanionHost) FindSession(sessionID string) (agentproto.Session, bool) {
	s, ok := h.sessions[sessionID]
	return s, ok
}
func (h *fakeSideChatCompanionHost) ClearWindowZoom(string)   {}
func (h *fakeSideChatCompanionHost) FocusPaneComposer(string) {}
func (h *fakeSideChatCompanionHost) SyncAgentAttachments()    { h.syncAttachCalls++ }
func (h *fakeSideChatCompanionHost) InvalidateAllWindows()    {}

func TestActivateSideChatTabAndPruneSideChatTabsSyncAttachments(t *testing.T) {
	host := &fakeSideChatCompanionHost{
		blocks: map[string]BlockRef{
			"blk-comp": {
				ID:           "blk-comp",
				SessionID:    "side-1",
				SideChatTabs: []string{"side-1", "side-live"},
			},
		},
		sessions: map[string]agentproto.Session{
			"side-1": {
				ID:      "side-1",
				Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindSideChatFleeting, ParentSessionID: "root-1"},
			},
			"side-live": {
				ID:      "side-live",
				Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindSideChatFleeting, ParentSessionID: "root-1"},
			},
		},
	}
	ctrl := NewController(host)

	// Calling ActivateSideChatTab when blk.SessionID already equals sessionID must still sync attachments
	// (e.g. when OpenSubagentPane switches parent workspace via BindWorkspaceChat before ActivateSideChatTab).
	if got := ctrl.ActivateSideChatTab("win-1", "blk-comp", "side-1"); got != "blk-comp" {
		t.Fatalf("expected ActivateSideChatTab to return blk-comp, got %q", got)
	}
	if host.syncAttachCalls != 1 {
		t.Fatalf("expected SyncAgentAttachments called once on ActivateSideChatTab, got %d", host.syncAttachCalls)
	}

	// Removing the active tab during PruneSideChatTabs switches to the surviving tab and syncs attachments.
	delete(host.sessions, "side-1")
	if empty := ctrl.PruneSideChatTabs("blk-comp"); empty {
		t.Fatal("expected PruneSideChatTabs to keep side-live")
	}
	if got := host.blocks["blk-comp"].SessionID; got != "side-live" {
		t.Fatalf("expected fallback tab side-live, got %q", got)
	}
	if len(host.resetSwitched) != 1 || host.resetSwitched[0] != "side-live" {
		t.Fatalf("expected ResetAndSwitchBlockSession(side-live), got %v", host.resetSwitched)
	}
	if host.syncAttachCalls != 2 {
		t.Fatalf("expected SyncAgentAttachments called after PruneSideChatTabs switch, got %d", host.syncAttachCalls)
	}
}

func TestSubagentTitlesShowReferencedSessionNotWirePayload(t *testing.T) {
	wire := `<session_reference>{"session_id":"s-0","thread_id":"t-0","agent_type":"codex","server_id":"local","title":"排查设备卡死"}</session_reference>`
	sess := agentproto.Session{ID: "sess-sub", Title: wire}
	if got := FormatSubagentSessionTitle(sess); got != "排查设备卡死" {
		t.Fatalf("FormatSubagentSessionTitle() = %q, want the referenced session title", got)
	}
	title, roleTag := FormatSubagentTimelineTitle(agentproto.SubagentStateMeta{Title: wire}, &sess, nil)
	if title != "排查设备卡死" || roleTag != "" {
		t.Fatalf("FormatSubagentTimelineTitle() = (%q, %q), want the referenced session title", title, roleTag)
	}
	metaTitle, _ := FormatSubagentTimelineTitle(agentproto.SubagentStateMeta{Role: "Explore"}, &sess, nil)
	if metaTitle != "排查设备卡死" {
		t.Fatalf("FormatSubagentTimelineTitle() from session title = %q, want the referenced session title", metaTitle)
	}
	if strings.Contains(FormatSubagentSessionTitle(sess)+title+metaTitle, "<session_reference>") {
		t.Fatal("subagent titles leaked the wire payload")
	}
}
