//go:build !ios && !android

package main

import (
	"image/color"
	"math"
	"regexp"
	"slices"
	"testing"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/ui/kit"
)

// cardEdges measures the card around a text of its first line in a window of
// the given width: from the empty stripe above the text outwards, as long as
// the card's own color goes on. The round corners take a little off both ends.
func cardEdges(t *testing.T, s *botsScene, width float32, text string) (left, right float32) {
	t.Helper()
	at, ok := s.tt.Find(text)
	if !ok {
		t.Fatalf("%q does not show, texts=%q", text, s.tt.Texts())
	}
	img := s.tt.Image()
	scale := float32(img.Bounds().Dx()) / width
	x, y := int((at.X+1)*scale), int((at.Y-11)*scale)
	bg := color.RGBAModel.Convert(img.At(x, y))
	from, to := x, x
	for from > 0 && color.RGBAModel.Convert(img.At(from-1, y)) == bg {
		from--
	}
	for to < img.Bounds().Dx()-1 && color.RGBAModel.Convert(img.At(to+1, y)) == bg {
		to++
	}
	return float32(from) / scale, float32(to+1) / scale
}

// TestBotCardsStandInTheMiddle has every card for the user to act on in the
// middle of the chat, between what the Bot says and what the user says.
func TestBotCardsStandInTheMiddle(t *testing.T) {
	shows := func(kind string, d agentproto.BotEventDetail) func(s *botsScene) {
		return func(s *botsScene) {
			turn := agentproto.HydrateTurn{TurnID: "t3", Status: "completed", Items: []agentproto.TurnItem{
				userWrites("t3-user", "Can you take care of Saturday?", s.at(10, 12)),
				botSays("t3-last", "I need one thing from you.", s.at(10, 14)),
				botShows("card", kind, s.at(10, 15), d),
			}}
			openDesktopBotChat(s.a, s.gw, s.tt, "", turn)
		}
	}
	asks := func(req agentproto.PendingRequest) func(s *botsScene) {
		return func(s *botsScene) {
			openDesktopBotChat(s.a, s.gw, s.tt, "", s.morning()[:1]...)
			s.asks(req)
		}
	}
	for name, card := range map[string]struct {
		open func(s *botsScene)
		text string
	}{
		"question": {asks(agentproto.PendingRequest{ID: "q", Kind: agentproto.PendingRequestUserInput, Questions: []agentproto.PendingQuestion{{
			ID: "when", Question: "When should you meet?", Options: []agentproto.PendingQuestionOption{{Label: "At 3"}, {Label: "At 5"}}}}}), "When should you meet?"},
		"approval": {asks(agentproto.PendingRequest{ID: "cmd", Kind: agentproto.PendingRequestCommandExecution, Command: "git push",
			Review: &agentproto.RequestReview{Title: "Push 3 commits"}}), "Push 3 commits"},
		"app": {shows(agentproto.BotEventConnect, agentproto.BotEventDetail{Connect: &agentproto.BotConnectCard{
			AppID: "gmail", AccountID: "a1", Name: "Gmail", CatalogID: "gmail"}}), "Gmail"},
		"draft": {shows(agentproto.BotEventDraft, agentproto.BotEventDetail{Draft: &agentproto.BotDraft{
			ID: "dr", App: "Gmail", CatalogID: "gmail", Kind: agentproto.BotDraftEmail, State: agentproto.BotDraftSent,
			To: []string{"mira@example.com"}, Subject: "Saturday at 3", Body: "It works."}}), "Saturday at 3"},
		"key": {shows(agentproto.BotEventSecret, agentproto.BotEventDetail{Secret: &agentproto.BotSecretAsk{
			ID: "k", Name: "WEATHER_KEY", Saved: true}}), "WEATHER_KEY"},
		"device": {shows(agentproto.BotEventDevice, agentproto.BotEventDetail{Device: &agentproto.BotDeviceAsk{
			ID: "d", App: "calendar", ClientID: "mac-1", Device: "studio", Platform: "macos", Allowed: true}}), "Calendar on studio"},
		"offer": {shows(agentproto.BotEventOffer, agentproto.BotEventDetail{Offer: &agentproto.BotOffer{
			ID: "o", Kind: agentproto.BotOfferWork, Title: "Sort the receipts", Detail: "There are 14.", State: agentproto.BotOfferOpen}}), "Sort the receipts"},
		"browser": {shows(agentproto.BotEventHandover, agentproto.BotEventDetail{Handover: &agentproto.BotHandover{
			ID: "h", SessionID: "chat-b1", Reason: "Pay for 3 nights", Site: "www.booking.com", State: agentproto.BotAskDone}}), "Your turn on booking.com"},
		"session": {func(s *botsScene) {
			openDesktopBotChat(s.a, s.gw, s.tt, "", agentproto.HydrateTurn{TurnID: "t1", Status: "completed", Items: []agentproto.TurnItem{
				userWrites("t1-user", "The release script fails again.", s.at(9, 0)),
				{ID: "t1-proposal", Kind: agentproto.TurnItemKindSessionProposal, Status: "completed", CompletedAtMs: s.at(9, 1), SessionProposal: &agentproto.SessionProposalMeta{
					ProposalID: "p1", Status: agentproto.SessionProposalPending, Title: "Fix the release script", TLDR: "Read the notes first.",
				}},
			}})
		}, "Fix the release script"},
	} {
		check := func(t *testing.T, s *botsScene, window, want float32) {
			s.a.prefs.Interface.Language = "en"
			s.tt.SetLocale("en")
			card.open(s)
			s.frames(6)
			left, right := cardEdges(t, s, window, card.text)
			// The time of the conversation stands in the middle of the chat.
			times := s.tt.Texts()
			i := slices.IndexFunc(times, regexp.MustCompile(`^Today \d\d:\d\d$`).MatchString)
			if i < 0 {
				t.Fatalf("the chat shows no time, texts=%q", times)
			}
			at, _ := s.tt.Find(times[i])
			if off := (left+right)/2 - (at.X + at.W/2); math.Abs(float64(off)) > 1 {
				t.Errorf("the card goes from %v to %v, %v off the middle", left, right, off)
			}
			if w := right - left; w < want-30 || w > want {
				t.Errorf("the card is %v wide, want %v", w, want)
			}
		}
		t.Run(name+"/mac", func(t *testing.T) { check(t, newBotsScene(t, 1180, 760, nil), 1180, kit.BotCardWidth) })
		t.Run(name+"/phone", func(t *testing.T) { check(t, newPhoneBotsScene(t, nil), 390, 390-2*16) })
	}
}

// TestNewBotCardStandsInTheMiddleOfThePhone is the same for the card that asks
// for the name and the look of a new Bot.
func TestNewBotCardStandsInTheMiddleOfThePhone(t *testing.T) {
	s := newPhoneBotsScene(t, nil)
	s.a.botsUI().MeetNew()
	s.frames(6)
	name, ok := s.tt.AccessByRole(ui.RoleTextField, s.a.msg().BotsFieldName())
	if !ok || math.Abs(float64(name.Bounds.X+name.Bounds.W/2-390/2)) > 1 {
		t.Errorf("the card is not in the middle: %v", name.Bounds)
	}
}
