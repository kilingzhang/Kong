package chat

import (
	"strings"
	"testing"

	"kong/internal/agentproto"
	"kong/locales"
)

func TestAgentSessionPreviewInfoCarriesReplyMarkdownOnlyForReplies(t *testing.T) {
	host := newFakeChatHost()
	ctrl, _ := newTestChatController(host)
	ctrl.State.Index = agentproto.IndexSnapshot{
		Projects: []agentproto.Project{{ID: "proj-1", Name: "Kong", RootPath: "/tmp/kong"}},
		Sessions: []agentproto.Session{{ID: "sess-1", ProjectID: "proj-1", Title: "Traffic Audit", Status: "idle", HasUnread: true}},
	}
	sv := ctrl.State.EnsureSessionView("sess-1")
	const reply = "**先说明计算方式**：示例机网卡上的收发都会统计\n\n- 入 26.2 GB\n- 出 26.3 GB"
	sv.Items = []*AgentRenderItem{
		{ID: "u1", Kind: "user", Text: "为什么流量异常"},
		{ID: "a1", Kind: "assistant", Text: reply, Completed: true},
	}

	prev := ctrl.AgentSessionPreviewInfo("sess-1")
	if prev.StatusKind != "idle" || prev.SnippetMarkdown != reply {
		t.Fatalf("an unread reply must carry its Markdown source, got %+v", prev)
	}
	if prev.Snippet != "**先说明计算方式**：示例机网卡上的收发都会统计 - 入 26.2 GB - 出 26.3 GB" {
		t.Fatalf("plain snippet must stay collapsed for text-only surfaces, got %q", prev.Snippet)
	}

	sv.PendingRequests = []agentproto.PendingRequest{{ID: "req-1", Command: "go test ./..."}}
	prev = ctrl.AgentSessionPreviewInfo("sess-1")
	if prev.StatusKind != "pending" || prev.SnippetMarkdown != "" || prev.Snippet != "$ go test ./..." {
		t.Fatalf("a pending command must stay plain text, got %+v", prev)
	}
}

func TestAgentSessionPreviewInfoUsesDigestMarkdownWithoutTranscript(t *testing.T) {
	host := newFakeChatHost()
	ctrl, _ := newTestChatController(host)
	const digest = "**先说明计算方式**：示例机网卡上的收发都会统计\n\n- 入 26.2 GB\n- 出 26.3 GB"
	ctrl.State.Index = agentproto.IndexSnapshot{
		Projects: []agentproto.Project{{ID: "proj-1", Name: "Kong", RootPath: "/tmp/kong"}},
		Sessions: []agentproto.Session{
			{ID: "sess-digest", ProjectID: "proj-1", Title: "Traffic Audit", Status: "idle", HasUnread: true,
				Triage: &agentproto.SessionTriageState{Tier: agentproto.TriageTierReview, Summary: "先说明计算方式：示例机网卡上的收发都会统计 · 入 26.2 GB · 出 26.3 GB", SummaryMarkdown: digest}},
			{ID: "sess-legacy", ProjectID: "proj-1", Title: "Legacy Digest", Status: "idle", HasUnread: true,
				Triage: &agentproto.SessionTriageState{Tier: agentproto.TriageTierFYI, Summary: "账本。**先说明计算方式**：srv · （监控窗口）** · - 网卡：入 **26.2 GB**"}},
			{ID: "sess-running", ProjectID: "proj-1", Title: "Running Elsewhere", Status: "running",
				Triage: &agentproto.SessionTriageState{Summary: "previous reply", SummaryMarkdown: "previous **reply**"}},
		},
	}

	prev := ctrl.AgentSessionPreviewInfo("sess-digest")
	if prev.StatusKind != "idle" || prev.SnippetMarkdown != digest ||
		prev.Snippet != "先说明计算方式：示例机网卡上的收发都会统计 · 入 26.2 GB · 出 26.3 GB" {
		t.Fatalf("an unloaded session must preview its digest as Markdown, got %+v", prev)
	}

	prev = ctrl.AgentSessionPreviewInfo("sess-legacy")
	if prev.SnippetMarkdown != "" || strings.Contains(prev.Snippet, "**") || prev.Snippet != "账本。先说明计算方式：srv · （监控窗口） · - 网卡：入 26.2 GB" {
		t.Fatalf("a legacy digest must show plain text without Markdown markers, got %+v", prev)
	}

	prev = ctrl.AgentSessionPreviewInfo("sess-running")
	if prev.StatusKind != "running" || prev.SnippetMarkdown != "previous **reply**" {
		t.Fatalf("a running session without a visible step must fall back to its digest, got %+v", prev)
	}

	// Loaded items are newer than the digest and take over.
	sv := ctrl.State.EnsureSessionView("sess-digest")
	sv.Items = []*AgentRenderItem{{ID: "a1", Kind: "assistant", Text: "newer reply", Completed: true}}
	prev = ctrl.AgentSessionPreviewInfo("sess-digest")
	if prev.SnippetMarkdown != "newer reply" {
		t.Fatalf("loaded items must win over the persisted digest, got %+v", prev)
	}
}

func TestAgentSessionPreviewInfoRunningStepCarriesMarkdown(t *testing.T) {
	host := newFakeChatHost()
	ctrl, _ := newTestChatController(host)
	ctrl.State.Index = agentproto.IndexSnapshot{
		Projects: []agentproto.Project{{ID: "proj-1", Name: "Kong", RootPath: "/tmp/kong"}},
		Sessions: []agentproto.Session{{ID: "sess-running", ProjectID: "proj-1", Title: "Running", Status: "running"}},
	}
	sv := ctrl.State.EnsureSessionView("sess-running")
	const thought = "**Inspecting** `sidebar.go`"
	sv.Items = []*AgentRenderItem{{
		ID: "thought-1", Kind: "thought", Status: "running",
		ThoughtText: thought,
	}}

	prev := ctrl.AgentSessionPreviewInfo("sess-running")
	if prev.StatusKind != "running" || prev.SnippetMarkdown != thought {
		t.Fatalf("a visible running thought must carry its Markdown source, got %+v", prev)
	}
}

func TestAgentSessionPreviewInfoStructuredPendingPlanAndLegacyTierIgnored(t *testing.T) {
	host := newFakeChatHost()
	ctrl, _ := newTestChatController(host)
	ctrl.State.Index = agentproto.IndexSnapshot{
		Projects: []agentproto.Project{{ID: "proj-1", Name: "Kong", RootPath: "/tmp/kong"}},
		Sessions: []agentproto.Session{
			{ID: "sess-unclassified", ProjectID: "proj-1", Title: "Unclassified", Status: "idle", HasUnread: true},
			{
				ID: "sess-legacy-decision", ProjectID: "proj-1", Title: "Legacy Decision", Status: "idle", HasUnread: true,
				Triage: &agentproto.SessionTriageState{Tier: agentproto.TriageTierDecision},
			},
			{
				ID: "sess-plan-ready", ProjectID: "proj-1", Title: "Plan Ready", Status: "idle", HasUnread: true,
				Triage: &agentproto.SessionTriageState{PlanReady: true},
			},
			{
				ID: "sess-approval", ProjectID: "proj-1", Title: "Pending Approval", Status: "running", PendingCount: 1, PendingApprovalCount: 1,
				TopPending: &agentproto.PendingRequestSummary{ID: "req-cmd", Kind: agentproto.PendingRequestCommandExecution, Command: "go test ./...", CanQuickApprove: true},
			},
			{
				ID: "sess-input", ProjectID: "proj-1", Title: "Awaiting Input", Status: "running", PendingCount: 1, PendingApprovalCount: 0,
				TopPending: &agentproto.PendingRequestSummary{ID: "req-ask", Kind: agentproto.PendingRequestUserInput, Reason: "Which branch?", CanQuickApprove: false},
			},
		},
	}

	tx := locales.In("en")
	for _, id := range []string{"sess-unclassified", "sess-legacy-decision"} {
		got := ctrl.AgentSessionPreviewInfo(id)
		if got.StatusKind != "idle" || got.StatusTitle != tx.SidebarUnreadResult() {
			t.Fatalf("%s: expected idle / %q regardless of legacy Tier, got %+v", id, tx.SidebarUnreadResult(), got)
		}
	}
	plan := ctrl.AgentSessionPreviewInfo("sess-plan-ready")
	if plan.StatusKind != "plan_ready" || plan.StatusTitle != tx.SidebarStatusPlanReady() {
		t.Fatalf("plan-ready preview = %+v, want plan_ready / %q", plan, tx.SidebarStatusPlanReady())
	}
	appr := ctrl.AgentSessionPreviewInfo("sess-approval")
	if appr.StatusKind != "pending" || appr.StatusTitle != tx.SidebarPreviewPending() || !appr.CanQuickApprove {
		t.Fatalf("approval preview = %+v", appr)
	}
	inp := ctrl.AgentSessionPreviewInfo("sess-input")
	if inp.StatusKind != "pending" || inp.StatusTitle != tx.SidebarStatusAwaitingInput() || inp.CanQuickApprove {
		t.Fatalf("input preview = %+v", inp)
	}
}

func TestSettledPreviewStatusFollowsStructuredState(t *testing.T) {
	host := newFakeChatHost()
	ctrl, _ := newTestChatController(host)
	tx := locales.In("en")
	cases := []struct {
		unread    bool
		planReady bool
		wantKind  string
		wantTitle string
	}{
		{unread: false, planReady: true, wantKind: "idle", wantTitle: tx.SidebarPreviewLatestReply()},
		{unread: true, planReady: false, wantKind: "idle", wantTitle: tx.SidebarUnreadResult()},
		{unread: true, planReady: true, wantKind: "plan_ready", wantTitle: tx.SidebarStatusPlanReady()},
	}
	for _, tc := range cases {
		kind, title := ctrl.settledPreviewStatus(tc.unread, tc.planReady)
		if kind != tc.wantKind || title != tc.wantTitle {
			t.Errorf("settledPreviewStatus(unread=%v, planReady=%v) = %q/%q, want %q/%q",
				tc.unread, tc.planReady, kind, title, tc.wantKind, tc.wantTitle)
		}
	}
}

func TestRankedAttentionSessionsFollowsStructuredPriority(t *testing.T) {
	host := newFakeChatHost()
	ctrl, _ := newTestChatController(host)
	ctrl.State.Index = agentproto.IndexSnapshot{
		Projects: []agentproto.Project{{ID: "proj-1", Name: "Kong", RootPath: "/tmp/kong"}},
		Sessions: []agentproto.Session{
			{ID: "sess-unread-fyi", ProjectID: "proj-1", Title: "Legacy FYI", Status: "idle", HasUnread: true, UpdatedAt: 600, Triage: &agentproto.SessionTriageState{Tier: agentproto.TriageTierFYI}},
			{ID: "sess-unread", ProjectID: "proj-1", Title: "Unread", Status: "idle", HasUnread: true, UpdatedAt: 500},
			{ID: "sess-plan", ProjectID: "proj-1", Title: "Plan Ready", Status: "idle", HasUnread: true, UpdatedAt: 400, Triage: &agentproto.SessionTriageState{PlanReady: true}},
			{ID: "sess-error", ProjectID: "proj-1", Title: "Error", Status: "error", HasUnread: true, UpdatedAt: 300},
			{ID: "sess-stall", ProjectID: "proj-1", Title: "Stall", Status: "idle", HasUnread: true, BackgroundTaskCount: 1, BackgroundTaskStalledSinceMs: 1, UpdatedAt: 250},
			{ID: "sess-input", ProjectID: "proj-1", Title: "Input", Status: "running", PendingCount: 1, PendingApprovalCount: 0, UpdatedAt: 200, TopPending: &agentproto.PendingRequestSummary{ID: "req-in", Kind: agentproto.PendingRequestUserInput}},
			{ID: "sess-approval", ProjectID: "proj-1", Title: "Approval", Status: "running", PendingCount: 1, PendingApprovalCount: 1, UpdatedAt: 100, TopPending: &agentproto.PendingRequestSummary{ID: "req-ap", Kind: agentproto.PendingRequestCommandExecution, CanQuickApprove: true}},
		},
	}

	got := ctrl.RankedAttentionSessions()
	wantOrder := []string{"sess-approval", "sess-input", "sess-stall", "sess-error", "sess-plan", "sess-unread-fyi", "sess-unread"}
	if len(got) != len(wantOrder) {
		t.Fatalf("RankedAttentionSessions len = %d, want %d: %+v", len(got), len(wantOrder), got)
	}
	for i, wantID := range wantOrder {
		if got[i].ID != wantID {
			t.Fatalf("RankedAttentionSessions[%d] = %q, want %q (full order: %+v)", i, got[i].ID, wantID, got)
		}
	}
}

func TestAgentSessionPreviewInfoHidesFragmentReferences(t *testing.T) {
	const marker = "\ue200visualize\ue202{\"path\":\"/tmp/q4.html\",\"mode\":\"wide\",\"title\":\"Q4\"}\ue201"
	host := newFakeChatHost()
	ctrl, _ := newTestChatController(host)
	ctrl.State.Index = agentproto.IndexSnapshot{
		Projects: []agentproto.Project{{ID: "proj-1", Name: "Kong", RootPath: "/tmp/kong"}},
		Sessions: []agentproto.Session{
			{ID: "sess-live", ProjectID: "proj-1", Title: "Q4 revenue", Status: "idle", HasUnread: true},
			{
				ID: "sess-digest", ProjectID: "proj-1", Title: "Q4 digest", Status: "idle", HasUnread: true,
				Triage: &agentproto.SessionTriageState{
					Summary:         "Here is Q4 revenue. " + marker,
					SummaryMarkdown: "Here is Q4 revenue.\n\n" + marker,
				},
			},
		},
	}
	sv := ctrl.State.EnsureSessionView("sess-live")
	sv.Items = []*AgentRenderItem{
		{ID: "u1", Kind: "user", Text: "Show me Q4 revenue by region."},
		{ID: "a1", Kind: "assistant", Completed: true,
			Text: "Here is Q4 revenue by region.\n\n" + marker + "\n\nThe table breaks it down."},
	}

	preview := ctrl.AgentSessionPreviewInfo("sess-live")
	for _, text := range []string{preview.Snippet, preview.SnippetMarkdown} {
		if strings.Contains(text, "visualize") || strings.Contains(text, "\ue200") {
			t.Fatalf("a live preview must not carry a fragment reference, got %q", text)
		}
	}
	if !strings.Contains(preview.Snippet, "Here is Q4 revenue by region.") ||
		!strings.Contains(preview.Snippet, "The table breaks it down.") {
		t.Fatalf("a live preview must keep the answer text around the reference, got %q", preview.Snippet)
	}

	preview = ctrl.AgentSessionPreviewInfo("sess-digest")
	for _, text := range []string{preview.Snippet, preview.SnippetMarkdown} {
		if strings.Contains(text, "visualize") || strings.Contains(text, "\ue200") {
			t.Fatalf("a digest preview must not carry a fragment reference, got %q", text)
		}
	}
}
