package agentproto

import "testing"

func TestBotKeepsItsMode(t *testing.T) {
	chat := Session{BotID: "bot_1", Lineage: SessionLineage{Kind: LineageKindBot}, RuntimeMode: RuntimeModeReadOnly}
	own := Session{RuntimeMode: RuntimeModeReadOnly}
	if got := chat.RuntimeModeFor(RuntimeModeFullAccess); got != RuntimeModeReadOnly {
		t.Errorf("a turn raised a bot's chat to %s", got)
	}
	if got := own.RuntimeModeFor(RuntimeModeFullAccess); got != RuntimeModeFullAccess {
		t.Errorf("the user's own choice for a session became %s", got)
	}
}

func TestClonePendingRequestCopiesCard(t *testing.T) {
	r := PendingRequest{ID: "1", Card: &RequestCard{Title: "a", Computer: &CardComputer{Name: "Mac"}}}
	cp := ClonePendingRequest(r)
	cp.Card.Title, cp.Card.Computer.Name = "b", "c"
	if r.Card.Title != "a" || r.Card.Computer.Name != "Mac" {
		t.Fatal("the copy shares the card")
	}
}

func TestBotCardOffersNoProjectRule(t *testing.T) {
	req := PendingRequest{ID: "r", Kind: PendingRequestCommandExecution, Command: "go test ./..."}
	if sum := SummarizePendingRequestForIndex(req); !sum.CanRememberRule {
		t.Fatalf("summary = %+v, want a rule on offer without a card", sum)
	}
	req.Card = &RequestCard{Title: "Run the tests"}
	sum := SummarizePendingRequestForIndex(req)
	if sum.CanRememberRule || sum.RulePattern != "" || !sum.CanQuickApprove || sum.Reason != "Run the tests" {
		t.Fatalf("summary = %+v", sum)
	}
}

func TestPlainName(t *testing.T) {
	for name, want := range map[string]string{"send_email": "Send email", "htmlBody": "Html body", "to": "To", "create-page": "Create page", "_": "_", "URL": "URL"} {
		if got := PlainName(name); got != want {
			t.Errorf("%q reads %q, want %q", name, got, want)
		}
	}
}
