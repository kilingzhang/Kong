package approvals

import (
	"encoding/json"
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

// reviewWarning says what to look out for.
func reviewWarning(tx locales.Messages, warning string) string {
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

// RenderRequestDetails shows the action a bot asks about with everything it
// gets, and what to look out for. Its card is in the bot's chat.
func (ctrl *Controller) RenderRequestDetails(c *ui.Context, args DeckRenderArgs, req agentproto.PendingRequest) {
	st := ctrl.host.DeckState(args.BlockID, true)
	if st == nil {
		return
	}
	rc := reqRenderCtx{
		Theme: args.Theme, Palette: args.Palette, Tones: args.Tones, Surface: ctrl.host.Surfaces(args.Theme, args.Palette), Tx: args.Tx,
		BlockID: args.BlockID, Draft: args.Draft, Deck: st, Req: req, SessionID: args.SessionID, DisableMotion: args.DisableMotion,
	}
	ctrl.renderReviewDetails(c, rc)
	if req.Review == nil {
		return
	}
	for _, w := range req.Review.Warnings {
		if text := reviewWarning(args.Tx, w); text != "" {
			renderSessionScopeWarningRow(c, args.Palette, "req-review-"+w+"-"+req.ID, text)
		}
	}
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
