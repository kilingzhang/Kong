package chat

import (
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	approvalsui "kong/internal/ui/chat/approvals"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// What a bot wants from the user is part of the conversation: a question, or
// an action that needs their OK, stands at the end of the chat until they
// answer it there or write something else. Nothing covers the input.

// isForm reports a request with the form of an app.
func isForm(req agentproto.PendingRequest) bool {
	return req.Kind == agentproto.PendingRequestMcpElicitation && req.Card == nil
}

// botAsks draws everything the bot waits for, oldest first. The forms of apps
// come one at a time.
func (cp chatPane) botAsks() {
	all := func() []agentproto.PendingRequest {
		var out []agentproto.PendingRequest
		form := false
		for _, req := range cp.Sv.PendingRequests {
			if isForm(req) {
				if form {
					continue
				}
				form = true
			}
			out = append(out, req)
		}
		return out
	}
	live.Each(all, func(req agentproto.PendingRequest) string { return req.ID }, func(id string, req func() agentproto.PendingRequest) {
		ui.Column().Style(s.MinWidth(0)).Children(func() {
			live.From(req, func(req agentproto.PendingRequest) {
				switch {
				case isForm(req):
					deck := cp.asks()
					deck.PendingRequests = live.Just([]agentproto.PendingRequest{req})
					ui.Column().Style(s.Width(s.Fill), s.MaxWidth(kit.BotCardWidth), s.MinWidth(0), s.AlignSelf(s.Center)).Children(func() {
						cp.Host.Approvals().RenderDockedUserInput(deck)
					})
				case len(req.Questions) > 0:
					picks := live.Keep("bot-picks-"+id, func() map[string][]string { return map[string][]string{} })
					botQuestion{cp, req, *picks}.render()
				default:
					cp.botAsk(req)
				}
			})
		})
	})
}

// botQuestion asks the user something. A tap on an answer sends it, and only
// several questions, or one with several answers, have a button for that.
// Whatever the user writes below the chat answers it as well.
type botQuestion struct {
	chatPane
	Req   agentproto.PendingRequest
	picks map[string][]string
}

func (q botQuestion) single() bool {
	return len(q.Req.Questions) == 1 && !q.Req.Questions[0].IsMultiSelect
}

func (q botQuestion) options() bool {
	return slices.ContainsFunc(q.Req.Questions, func(one agentproto.PendingQuestion) bool { return len(one.Options) > 0 })
}

func (q botQuestion) busy() bool { return q.State.ReqInFlight[q.Req.ID] }

func (q botQuestion) ready() bool {
	return !slices.ContainsFunc(q.Req.Questions, func(one agentproto.PendingQuestion) bool {
		return !one.Optional && len(one.Options) > 0 && len(q.picks[one.ID]) == 0
	})
}

func (q botQuestion) respond(action string) {
	kit.PlayTouchHapticSelection()
	q.AgentRespondRequest(q.sid(), q.Req.ID, agentproto.RequestDecision{Action: action, Answers: q.picks, HandlerAttribution: "user"})
}

func (q botQuestion) pick(one agentproto.PendingQuestion, label string) {
	switch i := slices.Index(q.picks[one.ID], label); {
	case i >= 0 && !q.single():
		q.picks[one.ID] = slices.Delete(q.picks[one.ID], i, i+1)
	case one.IsMultiSelect:
		q.picks[one.ID] = append(q.picks[one.ID], label)
	default:
		q.picks[one.ID] = []string{label}
	}
	if q.single() {
		q.respond("accept")
		return
	}
	kit.PlayTouchHapticSelection()
}

func (q botQuestion) render() {
	q.botCard(botCard{
		key: "bot-question-card-" + q.Req.ID, says: live.Just(botCardSays{}),
		body: func() {
			for _, one := range q.Req.Questions {
				q.question(one)
			}
		},
		foot: q.foot,
	})
}

func (q botQuestion) question(one agentproto.PendingQuestion) {
	ui.Column().Style(s.MinWidth(0), s.Gap(9)).Children(func() {
		ui.Text(strings.TrimSpace(kit.FirstNonEmptyString(one.Question, one.Header))).Selectable().
			Style(s.FontSize(kit.Larger(q.cardText())), s.FontWeight(kit.WeightStrong), s.LineHeight(1.35), s.TextColor(q.P.Text), s.MinWidth(0))
		if len(one.Options) == 0 {
			return
		}
		wide := slices.ContainsFunc(one.Options, func(o agentproto.PendingQuestionOption) bool { return strings.TrimSpace(o.Description) != "" })
		ui.Row().Style(s.MinWidth(0), s.Wrap(true), s.Gap(6)).Children(func() {
			for _, o := range one.Options {
				b := q.answer(o, live.Of(func() bool { return slices.Contains(q.picks[one.ID], o.Label) }))
				b.Disabled(live.Of(q.busy)).OnClick(func() { q.pick(one, o.Label) })
				if wide {
					b.Style(s.Width(s.Fill))
				}
			}
		})
	})
}

func (q botQuestion) foot() {
	tx, p, size := q.Tx, q.P, q.cardText()
	writes := slices.ContainsFunc(q.Req.Questions, func(one agentproto.PendingQuestion) bool { return one.AllowsTypedAnswer() })
	hint := ""
	switch {
	case writes && q.options():
		hint = tx.BotsAskWriteInstead()
	case writes:
		hint = tx.BotsAskWrite()
	}
	if q.options() && !q.single() {
		kit.ChatButton("bot-question-send", tx.AgentSubmit(), true).
			Disabled(live.Of(func() bool { return q.busy() || !q.ready() })).
			OnClick(func() { q.respond("accept") })
	}
	ui.Text(hint).Style(s.FontSize(kit.Smaller(size)), s.LineHeight(1.35), s.TextColor(q.Tones.Tertiary), s.Grow(1), s.Basis(0), s.MinWidth(0))
	lit := s.Background(p.Text.Alpha(.06))
	skip := ui.ButtonBase().Label(tx.AgentSkip()).Disabled(live.Of(q.busy)).
		Style(s.Height(28), s.Padding(0, 8), s.MarginRight(-8), s.Radius(8), s.NoShrink(true), kit.Hovered(lit), s.Pressed(lit))
	over, down := kit.Over(skip), kit.Down(skip)
	skip.Children(func() {
		ui.Text(tx.AgentSkip()).Style(s.FontSize(size), s.FontWeight(kit.WeightMedium), s.SingleLine(true), s.TextColor(func() s.Color {
			if over() || down() {
				return p.Text
			}
			return q.Tones.Secondary
		}))
	})
	skip.OnClick(func() { q.respond("decline") })
}

// answer is one answer to a question, with what it means.
func (q botQuestion) answer(o agentproto.PendingQuestionOption, picked func() bool) ui.Element {
	p, size := q.P, q.cardText()
	look := func(fill, line s.Color) s.Attr { return s.Of(s.Background(fill), s.BorderColor(line)) }
	b := ui.ButtonBase().Label(o.Label).Style(
		s.MinHeight(size*1.4+14), s.Padding(7, 13), s.Radius(12), s.MinWidth(0), s.MaxWidth(s.Percent(100)),
		s.Align(s.Start), s.Justify(s.Start), s.BorderWidth(1), look(p.Text.Alpha(.05), p.Border),
		kit.Hovered(look(p.Text.Alpha(.08), p.BorderStrong)), s.Pressed(look(p.Text.Alpha(.12), p.Border)),
		kit.Holds(picked, look(p.AccentContainer, p.Accent)))
	kit.ApplyHoverColorTransition(b)
	kit.ApplyTouchPressScale(b, .98, kit.MotionContextDisabled())
	return b.Children(func() {
		ui.Column().Style(s.MinWidth(0), s.Shrink(1), s.Gap(1)).Children(func() {
			ui.Text(o.Label).Style(s.FontSize(size), s.FontWeight(kit.WeightMedium), s.LineHeight(1.35), s.TextColor(func() s.Color {
				if picked() {
					return p.AccentOnContainer
				}
				return p.Text
			}))
			if d := strings.TrimSpace(o.Description); d != "" {
				ui.Text(d).Style(s.FontSize(kit.Smaller(size)), s.LineHeight(1.4), s.TextColor(q.Tones.Secondary))
			}
		})
	})
}

// botAsk shows an action that needs the user's OK: what it is, why the bot asks,
// and the answers.
func (cp chatPane) botAsk(req agentproto.PendingRequest) {
	tx, r := cp.Tx, agentproto.RequestCard{}
	if req.Card != nil {
		r = *req.Card
	}
	says := botCardSays{
		title: kit.FirstNonEmptyString(strings.TrimSpace(r.Title), approvalsui.RequestTitle(tx, req)),
		text:  strings.TrimSpace(kit.FirstNonEmptyString(r.Why, req.Reason)),
	}
	if r.Computer != nil {
		says.note = tx.BotsComputerAskNote()
	}
	answer := func(key, label string, primary bool, d agentproto.RequestDecision) cardButton {
		return cardButton{"bot-ask-" + key, label, primary, func() bool { return cp.State.ReqInFlight[req.ID] }, func() {
			d.HandlerAttribution = "user"
			cp.AgentRespondRequest(cp.sid(), req.ID, d)
		}}
	}
	allow, deny := botAskLabels(tx, req, r)
	answers := []cardButton{answer("allow", allow, true, agentproto.RequestDecision{Action: "accept"})}
	if r.Computer != nil {
		answers = append(answers, answer("always", tx.BotsCardAlwaysAllow(), false, agentproto.RequestDecision{Action: "accept", AlwaysAllow: true}))
	}
	answers = append(answers, answer("deny", deny, false, agentproto.RequestDecision{Action: "decline"}))
	if r.Computer != nil {
		answers = append(answers, answer("never", tx.BotsCardNever(), false, agentproto.RequestDecision{Action: "decline", NeverAllow: true}))
	}
	cp.botCard(botCard{
		key: "bot-ask-card-" + req.ID, says: live.Just(says),
		body:    func() { cp.Host.Approvals().RenderRequestDetails(cp.asks(), req) },
		buttons: live.Just(answers),
	})
}

// botAskLabels are the words on a card's yes and no.
func botAskLabels(tx locales.Messages, req agentproto.PendingRequest, r agentproto.RequestCard) (allow, deny string) {
	allow, deny = tx.BotsCardAllow(), tx.BotsCardDeny()
	if r.Computer != nil {
		allow = tx.AgentReqAllowOnce()
	}
	switch {
	case r.Computer != nil:
		deny = tx.BotsCardDenyOnce()
	case req.Kind == agentproto.PendingRequestCommandExecution:
		deny = tx.BotsCardSkip()
	}
	return allow, deny
}
