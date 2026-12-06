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
	if prev.StatusKind != "review" || prev.SnippetMarkdown != digest ||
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

func TestAgentSessionPreviewInfoLoopAlertDistinguishesPausedAndObserved(t *testing.T) {
	host := newFakeChatHost()
	ctrl, _ := newTestChatController(host)
	ctrl.State.Index = agentproto.IndexSnapshot{
		Projects: []agentproto.Project{{ID: "proj-1", Name: "Kong", RootPath: "/tmp/kong"}},
		Sessions: []agentproto.Session{
			{
				ID: "sess-paused", ProjectID: "proj-1", Title: "Paused Loop", Status: "idle", HasUnread: true,
				Triage: &agentproto.SessionTriageState{
					Tier:      agentproto.TriageTierDecision,
					LoopAlert: &agentproto.SessionLoopAlert{Kind: agentproto.LoopAlertRepeatFileEdit, Reason: "loop", PausedTurn: true},
				},
			},
			{
				ID: "sess-observed", ProjectID: "proj-1", Title: "Observed Loop", Status: "idle", HasUnread: true,
				Triage: &agentproto.SessionTriageState{
					Tier:      agentproto.TriageTierDecision,
					LoopAlert: &agentproto.SessionLoopAlert{Kind: agentproto.LoopAlertRepeatFileEdit, Reason: "loop"},
				},
			},
		},
	}

	tx := locales.In("en")
	paused := ctrl.AgentSessionPreviewInfo("sess-paused")
	if paused.StatusKind != "loop" || paused.StatusTitle != tx.SidebarLoopPausedTitle() || !paused.CanRetry {
		t.Fatalf("paused loop preview = %+v", paused)
	}
	observed := ctrl.AgentSessionPreviewInfo("sess-observed")
	if observed.StatusKind != "loop" || observed.StatusTitle != tx.SidebarLoopObservedTitle() || observed.CanRetry {
		t.Fatalf("observed loop preview = %+v", observed)
	}
}

func TestAgentSessionPreviewInfoClaimsADecisionOnlyForADecisionTier(t *testing.T) {
	host := newFakeChatHost()
	ctrl, _ := newTestChatController(host)
	ctrl.State.Index = agentproto.IndexSnapshot{
		Projects: []agentproto.Project{{ID: "proj-1", Name: "Kong", RootPath: "/tmp/kong"}},
		Sessions: []agentproto.Session{
			{ID: "sess-unclassified", ProjectID: "proj-1", Title: "Unclassified", Status: "idle", HasUnread: true},
			{
				ID: "sess-decision", ProjectID: "proj-1", Title: "Needs A Choice", Status: "idle", HasUnread: true,
				Triage: &agentproto.SessionTriageState{Tier: agentproto.TriageTierDecision},
			},
		},
	}

	tx := locales.In("en")
	unclassified := ctrl.AgentSessionPreviewInfo("sess-unclassified")
	if unclassified.StatusKind != "idle" || unclassified.StatusTitle != tx.SidebarUnreadResult() {
		t.Fatalf("an unread reply the server has not classified must not claim a decision, got %+v", unclassified)
	}
	decision := ctrl.AgentSessionPreviewInfo("sess-decision")
	if decision.StatusKind != "decision" || decision.StatusTitle != tx.SidebarStatusDecision() {
		t.Fatalf("a decision tier must still be announced, got %+v", decision)
	}
}

func TestSettledPreviewStatusFollowsTheClassifiedTier(t *testing.T) {
	host := newFakeChatHost()
	ctrl, _ := newTestChatController(host)
	tx := locales.In("en")
	cases := []struct {
		unread     bool
		triageTier string
		wantKind   string
		wantTitle  string
	}{
		{unread: false, triageTier: agentproto.TriageTierDecision, wantKind: "idle", wantTitle: tx.SidebarPreviewLatestReply()},
		{unread: true, wantKind: "idle", wantTitle: tx.SidebarUnreadResult()},
		{unread: true, triageTier: agentproto.TriageTierDecision, wantKind: "decision", wantTitle: tx.SidebarStatusDecision()},
		{unread: true, triageTier: agentproto.TriageTierReview, wantKind: "review", wantTitle: tx.SidebarStatusReview()},
		{unread: true, triageTier: agentproto.TriageTierFYI, wantKind: "fyi", wantTitle: tx.SidebarStatusFyi()},
	}
	for _, tc := range cases {
		kind, title := ctrl.settledPreviewStatus(tc.unread, tc.triageTier)
		if kind != tc.wantKind || title != tc.wantTitle {
			t.Errorf("settledPreviewStatus(unread=%v, tier=%q) = %q/%q, want %q/%q",
				tc.unread, tc.triageTier, kind, title, tc.wantKind, tc.wantTitle)
		}
	}
}
