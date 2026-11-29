package agentchat

import (
	"kong/internal/agentproto"
	"testing"
)

func TestReducerHelpers(t *testing.T) {
	reqs := []agentproto.PendingRequest{
		{ID: "r2", Kind: "command", CreatedAt: 20},
		{ID: "r1", Kind: agentproto.PendingRequestUserInput, CreatedAt: 10},
		{ID: "r0", Kind: "file_change", CreatedAt: 20},
	}
	if got := CountPendingApprovals(reqs); got != 2 {
		t.Fatalf("CountPendingApprovals = %d, want 2", got)
	}
	SortPendingRequests(reqs)
	if reqs[0].ID != "r1" || reqs[1].ID != "r0" || reqs[2].ID != "r2" {
		t.Fatalf("unexpected SortPendingRequests order: %+v", reqs)
	}

	rawGoal := "Active goal set. Begin working toward the objective and call goal_complete({summary, evidence}) once verified: ship release"
	if got := NormalizeGoalUserPromptDisplay(rawGoal); got != "/goal ship release" {
		t.Fatalf("NormalizeGoalUserPromptDisplay = %q", got)
	}

	pruned := PruneMentions("check @main.go please", []agentproto.MentionInput{
		{Name: "main.go", Path: "/repo/main.go"},
		{Name: "unused.go", Path: "/repo/unused.go"},
		{Name: "main.go", Path: "/repo/main.go"},
	})
	if len(pruned) != 1 || pruned[0].Name != "main.go" {
		t.Fatalf("unexpected PruneMentions: %+v", pruned)
	}

	cleaned := CleanSkills([]agentproto.SkillInput{
		{Name: " foo ", Path: "/a"},
		{Name: "foo", Path: "/a"},
		{Name: " ", Path: " "},
	})
	if len(cleaned) != 1 || cleaned[0].Name != "foo" {
		t.Fatalf("unexpected CleanSkills: %+v", cleaned)
	}

	att, mx, detail, ok := ParseReconnectProgress("Reconnecting... 2/5 (network reset)")
	if !ok || att != 2 || mx != 5 || detail != "(network reset)" {
		t.Fatalf("ParseReconnectProgress = (%d, %d, %q, %v)", att, mx, detail, ok)
	}
}

func TestDraftHelpers(t *testing.T) {
	if got := SessionDraftKey(" s1 "); got != "sess:s1" {
		t.Fatalf("SessionDraftKey = %q", got)
	}
	if got := UnboundDraftKey(""); got != "draft:_default" {
		t.Fatalf("UnboundDraftKey empty = %q", got)
	}
	v := true
	d1 := PersistedDraft{
		Key:                    "sess:s1",
		Draft:                  "hello",
		AlwaysThinkingOverride: &v,
		Attachments:            []string{"/a"},
		ReqDraftAnswers:        map[string][]string{"q1": {"yes"}},
		UpdatedAtMs:            100,
	}
	d2 := CloneDraft(d1)
	if !DraftsEqual(d1, d2) || !DraftHasRequestContent(d2) {
		t.Fatal("cloned draft should be equal and have request content")
	}
	d2.Attachments[0] = "/b"
	if DraftsEqual(d1, d2) {
		t.Fatal("mutating cloned slice should diverge from original")
	}
	entries := map[string]PersistedDraft{
		"a": {Key: "a", UpdatedAtMs: 10},
		"b": {Key: "b", UpdatedAtMs: 30},
		"c": {Key: "c", UpdatedAtMs: 20},
	}
	PruneOldestDrafts(entries, 2)
	if _, exists := entries["a"]; exists || len(entries) != 2 {
		t.Fatalf("expected oldest draft pruned, got %+v", entries)
	}
}
