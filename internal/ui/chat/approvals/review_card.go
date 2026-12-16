package approvals

import (
	"encoding/json"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/kongproto"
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
	command, rest, runs := remoteCommand(req)
	switch {
	case inPage:
		ctrl.renderBrowserStep(c, rc, step)
	case runs:
		rc.Req = command
		ctrl.renderCommandDetails(c, rc)
		ctrl.renderInputRows(c, rc, rest)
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
			name := plainName(req.ToolName)
			if server := strings.TrimSpace(req.ServerName); server != "" && !isConfirmCtrlMCPNamespace(server) && server != name {
				name = strings.TrimSuffix(server+" · "+name, " · ")
			}
			ui.Text(c, name).FontSize(ctrl.host.ScaledDocFont(12.5)).FontWeight(500).TextColor(rc.Palette.Text).SingleLine().Ellipsis("…").MinWidth(0).Shrink(1)
		})
		ctrl.renderReviewScroll(c, rc, func() { ctrl.renderReviewInputs(c, rc) })
	}
}

func (ctrl *Controller) renderReviewScroll(c *ui.Context, rc reqRenderCtx, content func()) {
	ui.Scroll(c.Key("req-review-args-"+rc.Req.ID)).FillWidth().MaxHeight(160).MinWidth(0).TrackScroll(rc.Deck.scrollForCommand(rc.Req.ID)).
		ScrollbarAxes(false, true).ScrollbarStyle(kit.AgentReqScrollbarStyle(rc.Tones)).Children(content)
}

// plainName writes the name of a tool or of an input as words: "send_email"
// and "sendEmail" are "Send email".
func plainName(name string) string {
	var words []rune
	for _, r := range name {
		switch last := len(words) - 1; {
		case r == '_' || r == '-':
			r = ' '
		case last >= 0 && unicode.IsUpper(r) && unicode.IsLower(words[last]):
			words, r = append(words, ' '), unicode.ToLower(r)
		}
		words = append(words, r)
	}
	plain := strings.Join(strings.Fields(string(words)), " ")
	if plain == "" {
		return name
	}
	first, size := utf8.DecodeRuneInString(plain)
	return string(unicode.ToUpper(first)) + plain[size:]
}

// remoteCommand reads a command a bot wants to run on another computer. The
// card shows it as any other command, with the rest of its inputs below.
func remoteCommand(req agentproto.PendingRequest) (command agentproto.PendingRequest, rest []reviewInput, ok bool) {
	if req.ToolName != "remote_exec" || !isConfirmCtrlMCPNamespace(req.ServerName) {
		return req, nil, false
	}
	var in kongproto.RemoteExecInput
	if json.Unmarshal([]byte(req.ToolArguments), &in) != nil || len(in.Command) == 0 {
		return req, nil, false
	}
	inputs, ok := reviewInputs(req.ToolArguments)
	if !ok {
		return req, nil, false
	}
	words := make([]string, len(in.Command))
	for i, word := range in.Command {
		words[i] = word
		if len(in.Command) > 1 && (word == "" || strings.ContainsAny(word, " \t\n\"'`$&|;<>()*?[]#~\\")) {
			words[i] = "'" + strings.ReplaceAll(word, "'", `'\''`) + "'"
		}
	}
	req.Command, req.Cwd = strings.Join(words, " "), in.Cwd
	for _, x := range inputs {
		switch x.name {
		case "command", "cwd", "timeout_ms", "max_output_bytes":
			continue
		case "host":
			if req.Review != nil && req.Review.Computer != nil {
				continue // the card's title names the computer
			}
		}
		rest = append(rest, x)
	}
	return req, rest, true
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
		var list []string
		if strings.HasPrefix(in.value, "[") && json.Unmarshal(value, &list) == nil && len(list) > 0 &&
			!slices.ContainsFunc(list, func(s string) bool { return strings.TrimSpace(s) == "" || strings.Contains(s, "\n") }) {
			in.value = strings.Join(list, "\n") // one a line, so none passes for two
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
	ctrl.renderInputRows(c, rc, inputs)
}

func (ctrl *Controller) renderInputRows(c *ui.Context, rc reqRenderCtx, inputs []reviewInput) {
	if len(inputs) == 0 {
		return
	}
	for i := range inputs {
		inputs[i].name = plainName(inputs[i].name)
	}
	ctrl.renderReviewRows(c, rc, inputs, "", ctrl.host.ScaledDocFont(12))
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
