package agentproto

import (
	"fmt"
	"strings"
	"testing"
)

func TestBotReviewRules(t *testing.T) {
	var set BotReviewSettings
	var err error
	for i := range MaxBotReviewRules {
		if set, err = set.WithRule(BotReviewRule{ID: fmt.Sprint("a", i), Text: fmt.Sprint(" rule ", i), Action: BotReviewAllow, CreatedAtMs: int64(i)}); err != nil {
			t.Fatal(err)
		}
	}
	if set.Rules[0].Text != "rule 0" {
		t.Fatalf("text = %q, want it trimmed", set.Rules[0].Text)
	}
	if _, err := set.WithRule(BotReviewRule{ID: "more", Text: "x", Action: BotReviewAllow}); err == nil {
		t.Fatal("more rules than the limit")
	}
	withAsk, err := set.WithRule(BotReviewRule{ID: "ask", Text: "x", Action: BotReviewAskFirst})
	if err != nil {
		t.Fatalf("the other kind has its own limit: %v", err)
	}
	if _, err := withAsk.WithRule(BotReviewRule{ID: "ask", Text: "x", Action: BotReviewAllow}); err == nil {
		t.Fatal("a rule moved to a full list")
	}
	changed, err := set.WithRule(BotReviewRule{ID: "a3", Text: "new", Action: BotReviewAllow, CreatedAtMs: 99})
	if err != nil || len(changed.Rules) != MaxBotReviewRules || changed.Rules[3].Text != "new" || changed.Rules[3].CreatedAtMs != 3 || set.Rules[3].Text != "rule 3" {
		t.Fatalf("changed = %+v, %v", changed.Rules[3], err)
	}
	always, err := set.WithAlwaysAllow(BotReviewRule{ID: "new", Text: "Delete build folders"})
	if err != nil || len(always.Rules) != MaxBotReviewRules || always.Allows("rule 0") || !always.Allows("Delete build folders") {
		t.Fatalf("a full list must lose its oldest Allow rule: %+v, %v", always.Rules, err)
	}
	if same, err := always.WithAlwaysAllow(BotReviewRule{ID: "again", Text: "Delete build folders"}); err != nil || len(same.Rules) != len(always.Rules) {
		t.Fatalf("the same rule was saved twice: %v", err)
	}
	if got := always.WithoutRule("new"); got.Allows("Delete build folders") || !always.Allows("Delete build folders") {
		t.Fatal("removing a rule changes a copy")
	}
	for name, bad := range map[string][]BotReviewRule{
		"no id":       {{Text: "x", Action: BotReviewAllow}},
		"same id":     {{ID: "1", Text: "x", Action: BotReviewAllow}, {ID: "1", Text: "y", Action: BotReviewAllow}},
		"no text":     {{ID: "1", Text: " ", Action: BotReviewAllow}},
		"no action":   {{ID: "1", Text: "x"}},
		"a long text": {{ID: "1", Text: strings.Repeat("x", MaxBotReviewRuleRunes+1), Action: BotReviewAllow}},
	} {
		if (BotReviewSettings{Rules: bad}).Validate() == nil {
			t.Errorf("%s is fine", name)
		}
	}
	if err := withAsk.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestBotReviewLoosensOnly(t *testing.T) {
	ask := BotReviewRule{ID: "1", Text: "x", Action: BotReviewAskFirst}
	allow := BotReviewRule{ID: "2", Text: "y", Action: BotReviewAllow}
	edited := allow
	edited.Text = "z"
	set := func(rules ...BotReviewRule) BotReviewSettings { return BotReviewSettings{Rules: rules} }
	for _, tc := range []struct {
		name     string
		from, to BotReviewSettings
		want     bool
	}{
		{"nothing", set(ask), set(ask), true},
		{"one more Allow", set(ask), set(ask, allow), true},
		{"one more Ask first", set(allow), set(allow, ask), false},
		{"an edit", set(allow), set(edited), false},
		{"one less", set(ask, allow), set(allow), false},
		{"off", set(ask), BotReviewSettings{Off: true, Rules: []BotReviewRule{ask}}, false},
	} {
		if got := tc.from.LoosensOnly(tc.to); got != tc.want {
			t.Errorf("%s = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestBotChatsAreAlwaysReviewed(t *testing.T) {
	chat := Session{BotID: "bot_1", Lineage: SessionLineage{Kind: LineageKindBot}, RuntimeMode: RuntimeModeReviewed}
	work := Session{BotID: "bot_1", RuntimeMode: RuntimeModeReviewed}
	own := Session{RuntimeMode: RuntimeModeReviewed}
	if got := chat.RuntimeModeFor(RuntimeModeFullAccess); got != RuntimeModeReviewed {
		t.Errorf("a client raised a bot's chat to %s", got)
	}
	if got := work.RuntimeModeFor(""); got != RuntimeModeReviewed {
		t.Errorf("a bot's work fell back to %s", got)
	}
	if got := work.RuntimeModeFor(RuntimeModeFullAccess); got != RuntimeModeFullAccess {
		t.Errorf("the user's own choice for a session became %s", got)
	}
	if !chat.Reviewed() || !work.Reviewed() || own.Reviewed() {
		t.Error("Auto Review answers for bots only")
	}
	if !(RuntimeModeRank(RuntimeModeAuto) < RuntimeModeRank(RuntimeModeReviewed) && RuntimeModeRank(RuntimeModeReviewed) < RuntimeModeRank(RuntimeModeFullAccess)) {
		t.Error("reviewed work must not be able to start work nobody reviews")
	}
}

func TestClonePendingRequestCopiesReview(t *testing.T) {
	r := PendingRequest{ID: "1", Review: &RequestReview{Title: "a", Warnings: []string{BotReviewSecurity}}}
	cp := ClonePendingRequest(r)
	cp.Review.Title, cp.Review.Warnings[0] = "b", "c"
	if r.Review.Title != "a" || r.Review.Warnings[0] != BotReviewSecurity {
		t.Fatal("the copy shares the review")
	}
}

func TestReviewedRequestOffersNoProjectRule(t *testing.T) {
	req := PendingRequest{ID: "r", Kind: PendingRequestCommandExecution, Command: "go test ./..."}
	if sum := SummarizePendingRequestForIndex(req); !sum.CanRememberRule {
		t.Fatalf("summary = %+v, want a rule on offer without a review", sum)
	}
	req.Review = &RequestReview{Title: "Run the tests", Warnings: []string{BotReviewSharesData}}
	sum := SummarizePendingRequestForIndex(req)
	if sum.CanRememberRule || sum.RulePattern != "" || !sum.CanQuickApprove || sum.Reason != "Run the tests" || sum.RiskLevel != ApprovalRiskHigh {
		t.Fatalf("summary = %+v", sum)
	}
}
