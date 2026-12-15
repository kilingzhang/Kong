package approvals

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

// IsReviewCard reports a request Auto Review left to the user. Kong's own
// confirmations keep their cards.
func IsReviewCard(req agentproto.PendingRequest) bool {
	return req.Review != nil && !isControlMCPConfirmation(req)
}

// ReviewLabels are the words on a review card's two answers.
func ReviewLabels(tx locales.Messages, req agentproto.PendingRequest) (allow, deny string) {
	allow, deny = tx.BotsReviewAllow(), tx.BotsReviewDeny()
	r := req.Review
	if r == nil {
		return allow, deny
	}
	if r.Rule != "" || r.Computer != nil {
		allow = tx.AgentReqAllowOnce()
	}
	switch {
	case r.Computer != nil:
		deny = tx.BotsReviewDenyOnce()
	case r.AskRule != "":
		deny = tx.BotsReviewNotNow()
	case req.Kind == agentproto.PendingRequestCommandExecution:
		deny = tx.BotsReviewSkip()
	}
	return allow, deny
}

// ReviewWarning says what to look out for.
func ReviewWarning(tx locales.Messages, warning string) string {
	switch warning {
	case agentproto.BotReviewCannotUndo:
		return tx.BotsReviewCannotUndo()
	case agentproto.BotReviewSecurity:
		return tx.BotsReviewSecurity()
	case agentproto.BotReviewSharesData:
		return tx.BotsReviewSharesData()
	}
	return ""
}

// renderReviewBody shows what a bot wants to do, why it asks, and the answers.
func (ctrl *Controller) renderReviewBody(c *ui.Context, rc reqRenderCtx) {
	p, tones, tx, req, r := rc.Palette, rc.Tones, rc.Tx, rc.Req, rc.Req.Review
	note := func(key, text string) {
		if text != "" {
			ui.Text(c.Key(key), text).FontSize(ctrl.host.ScaledDocFont(11.5)).LineHeight(1.4).TextColor(tones.Tertiary).FillWidth().MinWidth(0).Selectable()
		}
	}
	ui.Column(c.Key("req-review-body-"+req.ID)).FillWidth().Padding(5, 14, 10, 14).Gap(8).MinWidth(0).Children(func() {
		why := strings.TrimSpace(kit.FirstNonEmptyString(r.Why, req.Reason))
		if why != "" {
			ui.Text(c.Key("req-review-why-"+req.ID), why).FontSize(ctrl.host.ScaledDocFont(12.5)).LineHeight(1.45).TextColor(tones.Secondary).FillWidth().MinWidth(0).Selectable()
		}
		ctrl.renderReviewDetails(c, rc)
		for _, w := range r.Warnings {
			if text := ReviewWarning(tx, w); text != "" {
				renderSessionScopeWarningRow(c, p, "req-review-"+w+"-"+req.ID, text)
			}
		}
		switch {
		case r.Computer != nil:
			note("req-review-computer-"+req.ID, tx.BotsComputerAskNote())
		case r.AskRule != "":
			note("req-review-ask-"+req.ID, tx.BotsReviewStoppedByRule(r.AskRule))
		case r.Rule != "":
			note("req-review-rule-"+req.ID, tx.BotsReviewAlwaysSaves(r.Rule))
		}
		if r.ExpiresAtMs > 0 {
			note("req-review-closes-"+req.ID, tx.BotsReviewClosesAt(time.UnixMilli(r.ExpiresAtMs).Format("15:04")))
		}
		ctrl.renderReviewAnswers(c, rc)
	})
}

// renderReviewDetails shows the action itself with everything it gets.
func (ctrl *Controller) renderReviewDetails(c *ui.Context, rc reqRenderCtx) {
	req := rc.Req
	step, inPage := browserStep(req)
	switch {
	case inPage:
		ctrl.renderBrowserStep(c, rc, step)
	case req.Kind == agentproto.PendingRequestCommandExecution:
		ctrl.renderCommandDetails(c, rc)
	case req.Kind == agentproto.PendingRequestFileChange:
		ctrl.renderFileChangeDetails(c, rc)
	case req.Permissions != nil:
		ctrl.renderPermissionDetails(c, rc)
	case req.ToolName == "" && req.ServerName == "":
	default:
		ui.Row(c.Key("req-review-tool-" + req.ID)).FillWidth().MinWidth(0).Gap(6).AlignItems(ui.Center).Children(func() {
			kit.ExtensionIcon.StandardView(c, rc.Tones.Secondary).Shrink(0)
			name := req.ToolName
			if server := strings.TrimSpace(req.ServerName); server != "" && !isConfirmCtrlMCPNamespace(server) && server != name {
				name = strings.TrimSuffix(server+" · "+name, " · ")
			}
			ui.Text(c, name).Font(ctrl.host.MonoFontFamily()).FontSize(ctrl.host.ScaledCardMonoFont(12)).FontWeight(500).TextColor(rc.Palette.Text).SingleLine().Ellipsis("…").MinWidth(0).Shrink(1)
		})
		ctrl.renderReviewScroll(c, rc, func() { ctrl.renderReviewInputs(c, rc) })
	}
}

func (ctrl *Controller) renderReviewScroll(c *ui.Context, rc reqRenderCtx, content func()) {
	ui.Scroll(c.Key("req-review-args-"+rc.Req.ID)).FillWidth().MaxHeight(160).MinWidth(0).TrackScroll(rc.Deck.scrollForCommand(rc.Req.ID)).
		ScrollbarAxes(false, true).ScrollbarStyle(kit.AgentReqScrollbarStyle(rc.Tones)).Children(content)
}

// reviewInput is one thing a tool call gets.
type reviewInput struct{ name, value string }

// reviewInputs splits the arguments of a tool call into their fields, in the
// order the bot wrote them. ok is false when they are not an object.
func reviewInputs(raw string) (out []reviewInput, ok bool) {
	dec := json.NewDecoder(strings.NewReader(raw))
	if open, err := dec.Token(); err != nil || open != json.Delim('{') {
		return nil, false
	}
	for dec.More() {
		name, err := dec.Token()
		if err != nil {
			return nil, false
		}
		var value json.RawMessage
		if dec.Decode(&value) != nil {
			return nil, false
		}
		in := reviewInput{name: name.(string), value: string(value)}
		if strings.HasPrefix(in.value, `"`) && json.Unmarshal(value, &in.value) != nil {
			return nil, false
		}
		out = append(out, in)
	}
	if _, err := dec.Token(); err != nil || dec.More() {
		return nil, false
	}
	return out, true
}

// renderReviewInputs shows the inputs of a tool call one by one.
func (ctrl *Controller) renderReviewInputs(c *ui.Context, rc reqRenderCtx) {
	inputs, ok := reviewInputs(rc.Req.ToolArguments)
	if !ok {
		ctrl.renderToolArguments(c, rc)
		return
	}
	if len(inputs) > 0 {
		ctrl.renderReviewRows(c, rc, inputs, ctrl.host.MonoFontFamily(), ctrl.host.ScaledCardMonoFont(11.5))
	}
}

// renderReviewRows shows names and values. Each name has its own column, so a
// value cannot pass for another input.
func (ctrl *Controller) renderReviewRows(c *ui.Context, rc reqRenderCtx, inputs []reviewInput, font string, size float32) {
	p, tones, tx, req := rc.Palette, rc.Tones, rc.Tx, rc.Req
	nameW := float32(112)
	if kit.IsPhoneWorkspace(c) {
		nameW = 84
	}
	text := func(key, text string, color ui.Color) ui.Element {
		return kit.RenderApprovalText(c, p, tones, tx, kit.ApprovalTextRenderOpts{
			Key: key + "-" + req.ID, Text: text, Font: font, FontSize: size, TextColor: color,
		})
	}
	box := ui.Column(c.Key("req-review-inputs-"+req.ID)).FillWidth().MinWidth(0).Padding(8, 10).Gap(5)
	kit.AgentPixelBracketSurface(box, rc.dark(), p, tones, false)
	box.Children(func() {
		for i, in := range inputs {
			ui.Row(c.Key(i)).FillWidth().MinWidth(0).Gap(10).AlignItems(ui.Start).Children(func() {
				ui.Row(c).Width(nameW).Shrink(0).Children(func() { text("req-review-input", in.name, tones.Tertiary) })
				ui.Row(c).Grow(1).Shrink(1).MinWidth(0).Children(func() { text("req-review-value", in.value, p.Text) })
			})
		}
	})
}

func (ctrl *Controller) renderReviewAnswers(c *ui.Context, rc reqRenderCtx) {
	p, tones, tx, st, req := rc.Palette, rc.Tones, rc.Tx, rc.Deck, rc.Req
	r := req.Review
	dark := rc.dark()
	allow, deny := ReviewLabels(tx, req)
	button := func(key, label string, primary, danger bool, onClick func()) ui.Element {
		return kit.AgentReqActionButton(c, kit.AgentReqButtonOpts{
			Palette: p, Tones: tones, Surface: rc.Surface, Key: key + "-" + req.ID, Label: label,
			Primary: primary, Danger: danger, Disabled: rc.Submitting, DisableMotion: rc.DisableMotion, OnClick: onClick,
		})
	}
	answer := func(d agentproto.RequestDecision) func() {
		return func() {
			if d.Action == "accept" {
				st.triggerBurst(c, rc.DisableMotion)
			}
			d.HandlerAttribution = "user"
			ctrl.host.RespondRequest(rc.SessionID, req.ID, d)
		}
	}
	plain := func(key, label string, onClick func()) {
		button(key, label, false, false, onClick).Children(func() {
			ui.Text(c, label).FontSize(12).FontWeight(500).TextColor(p.Text).SingleLine()
		})
	}
	ui.Row(c.Key("req-review-actions-"+req.ID)).FillWidth().Margin(3, 0, 0, 0).Wrap().Gap(6).AlignItems(ui.Center).Children(func() {
		no := button("req-review-deny", deny, false, true, answer(agentproto.RequestDecision{Action: "decline"})).Margin(0, 0, 0, -7)
		no.Children(func() {
			fg := tones.Secondary
			if !rc.Submitting && (no.Hovered() || no.Pressed()) {
				fg = p.DangerOnContainer
			}
			ui.Text(c, deny).FontSize(12).FontWeight(500).TextColor(fg).SingleLine()
			kit.AgentRenderKeycap(c, dark, p, tones, "Esc", false)
		})
		ui.Box(c).Grow(1).MinWidth(4)
		ui.Row(c.Key("req-review-yes-" + req.ID)).Wrap().Gap(6).AlignItems(ui.Center).Justify(ui.End).Shrink(1).MinWidth(0).Children(func() {
			switch {
			case r.Computer != nil:
				plain("req-review-never", tx.BotsReviewNever(), answer(agentproto.RequestDecision{Action: "decline", NeverAllow: true}))
			case r.AskRule != "":
				plain("req-review-edit-rule", tx.BotsReviewRuleEdit(), func() { ctrl.host.OpenBotReview(r.AskRuleID) })
			case req.Kind == agentproto.PendingRequestCommandExecution:
				plain("req-review-manage", tx.BotsReviewManage(), func() { ctrl.host.OpenBotReview("") })
			}
			if r.Rule != "" || r.Computer != nil {
				plain("req-review-always", tx.BotsReviewAlwaysAllow(), answer(agentproto.RequestDecision{Action: "accept", AlwaysAllow: true}))
			}
			yes := button("req-review-allow", allow, true, false, answer(agentproto.RequestDecision{Action: "accept"}))
			yes.Draw(func(_ *ui.Painter, b ui.Rect) {
				if st != nil && !st.approvalAnim.animatingOut {
					st.primaryBtnBounds = b
				}
			})
			yes.Children(func() {
				ui.Text(c, allow).FontSize(12).FontWeight(600).TextColor(p.AccentOnSolid).SingleLine()
				kit.AgentRenderKeycap(c, dark, p, tones, "↩", true)
			})
		})
	})
}
