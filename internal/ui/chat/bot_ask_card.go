package chat

import (
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	approvalsui "kong/internal/ui/chat/approvals"
	"kong/internal/ui/kit"
)

// What a bot wants from the user is part of the conversation: a question, or
// an action Auto Review left to them, stands at the end of the chat until they
// answer it there or write something else. Nothing covers the input.

// renderBotAsks draws everything the bot waits for, oldest first. The forms of
// apps come one at a time.
func (a *Controller) renderBotAsks(c *ui.Context, rc *chatPaneRenderCtx) {
	deck := a.approvalDeckArgs(AgentComposerDeckArgs{T: rc.T, P: rc.P, Tones: rc.Tones, Tx: rc.Tx, Blk: rc.Blk, Pv: rc.Pv, Sv: rc.Sv, DisableMotion: a.Host.AgentMotionDisabled(c)})
	form := false
	for _, req := range deck.PendingRequests {
		isForm := req.Kind == agentproto.PendingRequestMcpElicitation && req.Review == nil
		if isForm && form {
			continue
		}
		form = form || isForm
		ui.Column(c.Key("bot-ask-" + req.ID)).FillWidth().MinWidth(0).Children(func() {
			switch {
			case isForm:
				args := deck
				args.PendingRequests = []agentproto.PendingRequest{req}
				ui.Column(c.Key("form")).FillWidth().MaxWidth(kit.BotCardWidth).MinWidth(0).AlignSelf(ui.Center).Children(func() {
					a.Host.Approvals().RenderDockedUserInput(c, args)
				})
			case len(req.Questions) > 0:
				a.renderBotQuestion(c, rc, req)
			default:
				a.renderBotAsk(c, rc, deck, req)
			}
		})
	}
}

// renderBotQuestion asks the user something. A tap on an answer sends it, and
// only several questions, or one with several answers, have a button for that.
// Whatever the user writes below the chat answers it as well.
func (a *Controller) renderBotQuestion(c *ui.Context, rc *chatPaneRenderCtx, req agentproto.PendingRequest) {
	tx, p, size := rc.Tx, rc.P, a.cardText(c)
	whole := ui.Column(c.Key("bot-question-" + req.ID)).FillWidth().MinWidth(0)
	picks := *ui.Local(whole, "picks", func() map[string][]string { return map[string][]string{} })
	busy := a.State.ReqInFlight[req.ID]
	respond := func(action string) {
		a.Host.TouchHapticSelection(c)
		a.AgentRespondRequest(rc.Sess.ID, req.ID, agentproto.RequestDecision{Action: action, Answers: picks, HandlerAttribution: "user"})
	}
	single := len(req.Questions) == 1 && !req.Questions[0].IsMultiSelect
	options, ready, writes := false, true, false
	for _, q := range req.Questions {
		options = options || len(q.Options) > 0
		ready = ready && (q.Optional || len(q.Options) == 0 || len(picks[q.ID]) > 0)
		writes = writes || q.AllowsTypedAnswer()
	}
	pick := func(q agentproto.PendingQuestion, label string) {
		switch i := slices.Index(picks[q.ID], label); {
		case i >= 0 && !single:
			picks[q.ID] = slices.Delete(picks[q.ID], i, i+1)
		case q.IsMultiSelect:
			picks[q.ID] = append(picks[q.ID], label)
		default:
			picks[q.ID] = []string{label}
		}
		if single {
			respond("accept")
			return
		}
		a.Host.TouchHapticSelection(c)
		c.Services().Invalidate()
	}
	card := botCard{key: "bot-question-card-" + req.ID}
	card.body = func() {
		for i, q := range req.Questions {
			ui.Column(c.Key(i)).FillWidth().MinWidth(0).Gap(9).Children(func() {
				ui.Text(c, strings.TrimSpace(kit.FirstNonEmptyString(q.Question, q.Header))).FontSize(size + 1).FontWeight(600).LineHeight(1.35).TextColor(p.Text).FillWidth().MinWidth(0).Selectable()
				if len(q.Options) == 0 {
					return
				}
				wide := slices.ContainsFunc(q.Options, func(o agentproto.PendingQuestionOption) bool { return strings.TrimSpace(o.Description) != "" })
				ui.Row(c.Key("options")).FillWidth().MinWidth(0).Wrap().Gap(6).Children(func() {
					for j, o := range q.Options {
						b := a.botAnswerButton(c, rc, j, o, slices.Contains(picks[q.ID], o.Label)).Disabled(busy).OnClick(func() { pick(q, o.Label) })
						if wide {
							b.FillWidth()
						}
					}
				})
			})
		}
	}
	hint := ""
	switch {
	case writes && options:
		hint = tx.BotsAskWriteInstead()
	case writes:
		hint = tx.BotsAskWrite()
	}
	card.buttons = func() {
		if options && !single {
			kit.ChatButton(c, "bot-question-send", tx.AgentSubmit(), true).Disabled(busy || !ready).OnClick(func() { respond("accept") })
		}
		ui.Text(c, hint).FontSize(size - 1).LineHeight(1.35).TextColor(rc.Tones.Tertiary).Grow(1).Basis(0).MinWidth(0)
		skip := ui.ButtonBase(c.Key("bot-question-skip")).Label(tx.AgentSkip()).Height(28).Padding(0, 8).Margin(0, -8, 0, 0).Radius(8).Center().Shrink(0).Disabled(busy)
		tone := rc.Tones.Secondary
		if kit.TouchHover(c, skip) || skip.Pressed() {
			skip.Background(p.Text.Alpha(.06))
			tone = p.Text
		}
		skip.Children(func() { ui.Text(c, tx.AgentSkip()).FontSize(size).FontWeight(500).TextColor(tone).SingleLine() })
		skip.OnClick(func() { respond("decline") })
	}
	whole.Children(func() {
		a.renderBotCard(c, botTimelineRowArgs{T: rc.T, P: p, Tones: rc.Tones, Tx: tx, Session: rc.Sess, Item: &AgentRenderItem{}}, card)
	})
}

// botAnswerButton is one answer to a question, with what it means.
func (a *Controller) botAnswerButton(c *ui.Context, rc *chatPaneRenderCtx, key any, o agentproto.PendingQuestionOption, picked bool) ui.Element {
	p, size := rc.P, a.cardText(c)
	b := ui.ButtonBase(c.Key(key)).Label(o.Label).MinHeight(size*1.4+14).Padding(7, 13).Radius(12).MinWidth(0).MaxWidthPercent(100).AlignItems(ui.Start).Justify(ui.Start)
	fill, line := p.Text.Alpha(.05), p.Border
	switch {
	case picked:
		fill, line = p.AccentContainer, p.Accent
	case b.Pressed():
		fill = p.Text.Alpha(.12)
	case kit.TouchHover(c, b):
		fill, line = p.Text.Alpha(.08), p.BorderStrong
	}
	b.Background(fill).Border(1, line)
	kit.ApplyHoverColorTransition(c, b)
	kit.ApplyTouchPressScale(c, b, .98, a.Host.AgentMotionDisabled(c))
	b.Children(func() {
		ui.Column(c).MinWidth(0).Shrink(1).Gap(1).Children(func() {
			tone := p.Text
			if picked {
				tone = p.AccentOnContainer
			}
			ui.Text(c, o.Label).FontSize(size).FontWeight(500).LineHeight(1.35).TextColor(tone)
			if d := strings.TrimSpace(o.Description); d != "" {
				ui.Text(c, d).FontSize(size - 1).LineHeight(1.4).TextColor(rc.Tones.Secondary)
			}
		})
	})
	return b
}

// renderBotAsk shows an action that needs the user's OK: what it is, why the
// bot asks, and the answers.
func (a *Controller) renderBotAsk(c *ui.Context, rc *chatPaneRenderCtx, deck approvalsui.DeckRenderArgs, req agentproto.PendingRequest) {
	tx := rc.Tx
	r := agentproto.RequestReview{}
	if req.Review != nil {
		r = *req.Review
	}
	card := botCard{
		key:   "bot-ask-card-" + req.ID,
		title: kit.FirstNonEmptyString(strings.TrimSpace(r.Title), approvalsui.RequestTitle(tx, req)),
		text:  strings.TrimSpace(kit.FirstNonEmptyString(r.Why, req.Reason)),
		body:  func() { a.Host.Approvals().RenderRequestDetails(c, deck, req) },
	}
	switch {
	case r.Computer != nil:
		card.note = tx.BotsComputerAskNote()
	case r.AskRule != "":
		card.note = tx.BotsReviewStoppedByRule(r.AskRule)
	case r.Rule != "":
		card.note = tx.BotsReviewAlwaysSaves(r.Rule)
	}
	button := func(key, label string, primary bool, d agentproto.RequestDecision) {
		kit.ChatButton(c, key, label, primary).Disabled(a.State.ReqInFlight[req.ID]).OnClick(func() {
			a.Host.TouchHapticSelection(c)
			d.HandlerAttribution = "user"
			a.AgentRespondRequest(rc.Sess.ID, req.ID, d)
		})
	}
	card.buttons = func() {
		allow, deny := botAskLabels(rc, req, r)
		button("bot-ask-allow", allow, true, agentproto.RequestDecision{Action: "accept"})
		if r.Rule != "" || r.Computer != nil {
			button("bot-ask-always", tx.BotsReviewAlwaysAllow(), false, agentproto.RequestDecision{Action: "accept", AlwaysAllow: true})
		}
		button("bot-ask-deny", deny, false, agentproto.RequestDecision{Action: "decline"})
		if r.Computer != nil {
			button("bot-ask-never", tx.BotsReviewNever(), false, agentproto.RequestDecision{Action: "decline", NeverAllow: true})
		}
		if r.AskRule != "" {
			kit.ChatButton(c, "bot-ask-edit-rule", tx.BotsReviewRuleEdit(), false).OnClick(func() { a.Host.OpenBotReview(r.AskRuleID) })
		}
	}
	a.renderBotCard(c, botTimelineRowArgs{T: rc.T, P: rc.P, Tones: rc.Tones, Tx: tx, Session: rc.Sess, Item: &AgentRenderItem{}}, card)
}

// botAskLabels are the words on a card's yes and no.
func botAskLabels(rc *chatPaneRenderCtx, req agentproto.PendingRequest, r agentproto.RequestReview) (allow, deny string) {
	allow, deny = rc.Tx.BotsReviewAllow(), rc.Tx.BotsReviewDeny()
	if r.Rule != "" || r.Computer != nil {
		allow = rc.Tx.AgentReqAllowOnce()
	}
	switch {
	case r.Computer != nil:
		deny = rc.Tx.BotsReviewDenyOnce()
	case r.AskRule != "":
		deny = rc.Tx.BotsReviewNotNow()
	case req.Kind == agentproto.PendingRequestCommandExecution:
		deny = rc.Tx.BotsReviewSkip()
	}
	return allow, deny
}
