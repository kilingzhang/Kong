package approvals

import (
	"slices"
	"strings"
	"testing"

	"kong/internal/agentproto"
	"kong/locales"
)

func TestBuildUserInputAnswersAndMultiSelect(t *testing.T) {
	qIdx := 0
	activeID := "req-1"
	scope := false
	submitting := false
	answers := map[string][]string{"q1": {"Staging", "Prod"}, "q_opt": nil}
	otherSel := map[string]bool{"q1": true}
	otherText := map[string]string{"q1": "Canary"}
	var multiSel map[string]bool

	draft := DraftState{
		QuestionIdx:   &qIdx,
		ActiveID:      &activeID,
		ScopeSession:  &scope,
		DraftAnswers:  &answers,
		OtherSelected: &otherSel,
		OtherText:     &otherText,
		MultiSelect:   &multiSel,
		Submitting:    &submitting,
	}
	req := agentproto.PendingRequest{
		Kind: agentproto.PendingRequestUserInput,
		Questions: []agentproto.PendingQuestion{
			{
				ID:            "q1",
				IsMultiSelect: true,
				IsOther:       true,
				Options:       []agentproto.PendingQuestionOption{{Label: "Staging"}, {Label: "Prod"}},
			},
			{
				ID:       "q_opt",
				Optional: true,
				Options:  []agentproto.PendingQuestionOption{{Label: "canary"}},
			},
			{
				ID:       "q_req",
				Optional: false,
			},
		},
	}

	got := BuildUserInputAnswers(req, draft)
	if !slices.Equal(got["q1"], []string{"Staging", "Prod", "Canary"}) {
		t.Fatalf("multi-select answers = %v", got["q1"])
	}
	if _, exists := got["q_opt"]; exists {
		t.Fatalf("expected unanswered optional key q_opt omitted, got %v", got)
	}
	if v, exists := got["q_req"]; !exists || len(v) != 0 {
		t.Fatalf("expected unanswered required key q_req preserved as empty slice, got %v", got)
	}

	draft.setMultiSelect("q1", false)
	got = BuildUserInputAnswers(req, draft)
	if !slices.Equal(got["q1"], []string{"Canary"}) {
		t.Fatalf("single-select override answers = %v", got["q1"])
	}
}

func TestMaskAnsweredUserInput(t *testing.T) {
	questions := []agentproto.PendingQuestion{
		{ID: "q_secret", IsSecret: true},
		{ID: "q_plain", Options: []agentproto.PendingQuestionOption{{Label: "A"}}},
	}
	qsCopy, masked := MaskAnsweredUserInput(questions, map[string][]string{
		"q_secret": {"my-token"},
		"q_plain":  {" A ", ""},
	})
	if len(qsCopy) != 2 || masked["q_secret"][0] != "••••••" {
		t.Fatalf("unexpected masked output: qs=%+v masked=%+v", qsCopy, masked)
	}
	if !slices.Equal(masked["q_plain"], []string{"A"}) {
		t.Fatalf("unexpected trimmed plain answer: %+v", masked["q_plain"])
	}
}

func TestMergePendingRequestItemFallback(t *testing.T) {
	cmdReq := MergePendingRequestItemFallback(agentproto.PendingRequest{
		Kind: agentproto.PendingRequestCommandExecution,
	}, nil, "go test ./...", "/tmp/repo")
	if cmdReq.Command != "go test ./..." || cmdReq.Cwd != "/tmp/repo" {
		t.Fatalf("unexpected command fallback merge: %+v", cmdReq)
	}

	fcReq := MergePendingRequestItemFallback(agentproto.PendingRequest{
		Kind: agentproto.PendingRequestFileChange,
		Changes: []agentproto.FileChangeSummary{
			{Path: "a.go"},
		},
	}, []agentproto.FileChangeSummary{
		{Path: "a.go", Kind: "update", Diff: "@@ -1 +1 @@\n-old\n+new", Additions: 1, Deletions: 1},
	}, "", "")
	if fcReq.Changes[0].Diff == "" || fcReq.Changes[0].Kind != "update" || fcReq.Changes[0].Additions != 1 {
		t.Fatalf("unexpected file change fallback merge: %+v", fcReq.Changes[0])
	}
}

func TestBuildDynamicToolAnswersAndMcpValidation(t *testing.T) {
	answers := map[string][]string{"output": {"ok"}}
	other := map[string]bool{}
	draft := DraftState{DraftAnswers: &answers, OtherSelected: &other}
	got := BuildDynamicToolAnswers(draft)
	if !slices.Equal(got["output"], []string{"ok"}) {
		t.Fatalf("unexpected dynamic tool output: %+v", got)
	}

	tx := locales.In("en")
	minVal := 1.0
	maxVal := 10.0
	req := agentproto.PendingRequest{
		ID:   "mcp-1",
		Kind: agentproto.PendingRequestMcpElicitation,
		ElicitationFields: []agentproto.ElicitationField{
			{Name: "count", Type: "integer", Required: true, MinValue: &minVal, MaxValue: &maxVal},
			{Name: "flag", Type: "boolean"},
		},
	}
	if isMcpFormValid(tx, req, draft) {
		t.Fatalf("expected missing required count to fail form validation")
	}
	answers["count"] = []string{"5"}
	if !isMcpFormValid(tx, req, draft) {
		t.Fatalf("expected valid form once count=5 provided")
	}
}

func TestSubagentAttributionBadgeShowsDisplayText(t *testing.T) {
	tx := locales.In("en")
	wire := `<session_reference>{"session_id":"s-0","thread_id":"t-0","agent_type":"codex","server_id":"local","title":"排查设备卡死"}</session_reference>`
	got := subagentAttributionBadge(tx, wire)
	if strings.Contains(got, "<session_reference>") || !strings.Contains(got, "排查设备卡死") {
		t.Fatalf("subagentAttributionBadge() = %q, want the referenced session title", got)
	}
	if fallback := subagentAttributionBadge(tx, "  "); !strings.Contains(fallback, tx.AgentSubagentLabel()) {
		t.Fatalf("subagentAttributionBadge() = %q, want the generic subagent label", fallback)
	}
}
