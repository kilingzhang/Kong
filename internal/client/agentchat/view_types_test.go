package agentchat

import (
	"testing"

	"kong/internal/agentproto"
	"kong/locales"
)

func TestSessionCoreIndexAndLookup(t *testing.T) {
	sv := &SessionCore{}
	it1 := &RenderItem{ID: "item-1", TurnID: "turn-1", Kind: "user", Text: "hi"}
	it2 := &RenderItem{ID: "item-1", TurnID: "turn-2", Kind: "assistant", Text: "hello"}
	sv.IndexRenderItem(it1)
	sv.IndexRenderItem(it2)
	if it1.UIKey != "item-1" || it2.UIKey != "turn-2:item-1" {
		t.Fatalf("unexpected UIKeys: %q / %q", it1.UIKey, it2.UIKey)
	}
	if got := sv.LookupRenderItem("turn-1", "item-1"); got != it1 {
		t.Fatalf("turn-1 lookup mismatch: got %+v", got)
	}
	if got := sv.LookupRenderItem("turn-2", "item-1"); got != it2 {
		t.Fatalf("turn-2 lookup mismatch: got %+v", got)
	}
	sv.UnindexRenderItemID("turn-1", "item-1")
	if got := sv.LookupRenderItem("turn-1", "item-1"); got != nil {
		t.Fatalf("expected unindexed turn-1 item to be nil, got %+v", got)
	}
}

func TestMaskAnsweredUserInputRedactsSecret(t *testing.T) {
	qs, masked := MaskAnsweredUserInput([]agentproto.PendingQuestion{
		{ID: "q-pub", Header: "Public"},
		{ID: "q-sec", Header: "Secret", IsSecret: true},
	}, map[string][]string{
		"q-pub": {"  ok "},
		"q-sec": {"super-secret"},
	})
	if len(qs) != 2 || masked["q-pub"][0] != "ok" || masked["q-sec"][0] != "••••••" {
		t.Fatalf("unexpected mask output: qs=%+v masked=%+v", qs, masked)
	}
}

func TestScanSkillNamespaceAlias(t *testing.T) {
	skills := []agentproto.SkillMeta{
		{Name: "slides:outline", Enabled: true},
		{Name: "slides:using-slides", Enabled: true},
	}
	if tokens := ScanSkillTokens("$slides", skills); len(tokens) != 1 || tokens[0].Name != "slides:using-slides" {
		t.Fatalf("$slides resolved to %+v, want slides:using-slides", tokens)
	}
	if tokens := ScanSkillTokens("$outline", skills); len(tokens) != 1 || tokens[0].Name != "slides:outline" {
		t.Fatalf("$outline resolved to %+v, want slides:outline", tokens)
	}
}

func TestScanSkillTokensAndSummarizeTurnError(t *testing.T) {
	tokens := ScanSkillTokens("run $slides:plan please", []agentproto.SkillMeta{
		{Name: "slides:plan", Enabled: true, Description: "Plan steps"},
	})
	if len(tokens) != 1 || tokens[0].Name != "slides:plan" || tokens[0].Desc != "Plan steps" {
		t.Fatalf("unexpected skill tokens: %+v", tokens)
	}
	tx := locales.In("en")
	if got := SummarizeTurnError(tx, "connection refused http://127.0.0.1:8080/v1"); got == "" {
		t.Fatalf("expected non-empty gateway error summary")
	}
}
