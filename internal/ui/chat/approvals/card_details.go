package approvals

import (
	"encoding/json"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
)

// RenderRequestDetails shows the action a bot asks about with everything it
// gets. Its card is in the bot's chat.
func (ctrl *Controller) RenderRequestDetails(args DeckRenderArgs, req agentproto.PendingRequest) {
	ctrl.card(args, req).details()
}

// details shows the action itself with everything it gets.
func (cd card) details() {
	req := cd.req
	command, rest, runs := remoteCommand(req)
	switch {
	case runs:
		cd.req = command
		cd.commandDetails()
		cd.inputs(rest)
	case req.Kind == agentproto.PendingRequestCommandExecution:
		cd.commandDetails()
	case req.Kind == agentproto.PendingRequestFileChange:
		cd.fileChangeDetails()
	case req.Permissions != nil:
		cd.permissionDetails()
	case req.ToolName == "" && req.ServerName == "":
	default:
		// A card whose title already asks about this tool does not name it again.
		if r := req.Card; r == nil || r.Title == "" || r.Computer != nil {
			ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(6), s.Align(s.Center)).Children(func() {
				kit.ExtensionIcon.StandardView(cd.tones.Secondary).Style(s.NoShrink(true))
				name := agentproto.PlainName(req.ToolName)
				if server := strings.TrimSpace(req.ServerName); server != "" && !isConfirmCtrlMCPNamespace(server) && server != name {
					name = strings.TrimSuffix(server+" · "+name, " · ")
				}
				ui.Text(name).Style(s.FontSize(cd.host.ScaledDocFont(kit.FontBody)), s.FontWeight(kit.WeightMedium), s.TextColor(cd.p.Text),
					s.SingleLine(true), s.Ellipsis("…"), s.MinWidth(0), s.Shrink(1))
			})
		}
		cd.scroll(160).Children(func() {
			if inputs, ok := cardInputs(req.ToolArguments); ok {
				cd.inputs(inputs)
			} else {
				cd.toolArguments()
			}
		})
	}
}

// remoteCommand reads a command a bot wants to run on another computer. The
// card shows it as any other command, with the rest of its inputs below.
func remoteCommand(req agentproto.PendingRequest) (command agentproto.PendingRequest, rest []cardInput, ok bool) {
	if req.ToolName != "remote_exec" || !isConfirmCtrlMCPNamespace(req.ServerName) {
		return req, nil, false
	}
	var in kongproto.RemoteExecInput
	if json.Unmarshal([]byte(req.ToolArguments), &in) != nil || len(in.Command) == 0 {
		return req, nil, false
	}
	inputs, ok := cardInputs(req.ToolArguments)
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
			if req.Card != nil && req.Card.Computer != nil {
				continue // the card's title names the computer
			}
		}
		rest = append(rest, x)
	}
	return req, rest, true
}

// cardInput is one thing a tool call gets.
type cardInput struct{ name, value string }

// cardInputs splits the arguments of a tool call into their fields, in the
// order the bot wrote them. ok is false when they are not an object.
func cardInputs(raw string) (out []cardInput, ok bool) {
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
		in := cardInput{name: name.(string), value: string(value)}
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

// inputs shows what a tool call gets, each with its name in a column of its own,
// so that a value cannot pass for another input.
func (cd card) inputs(inputs []cardInput) {
	if len(inputs) == 0 {
		return
	}
	nameW := float32(112)
	if kit.IsPhoneWorkspace() {
		nameW = 84
	}
	size := cd.host.ScaledDocFont(kit.FontLabel)
	text := func(text string, col s.Color) {
		kit.RenderApprovalText(cd.p, cd.tones, cd.tx, kit.ApprovalTextRenderOpts{Key: "text", Text: text, FontSize: size, TextColor: col})
	}
	box := ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.Padding(8, 10), s.Gap(5))
	kit.AgentPixelBracketSurface(box, cd.dark, cd.p, cd.tones, false)
	box.Children(func() {
		for _, in := range inputs {
			ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(10), s.Align(s.Start)).Children(func() {
				ui.Row().Style(s.Width(nameW), s.NoShrink(true)).Children(func() { text(agentproto.PlainName(in.name), cd.tones.Tertiary) })
				ui.Row().Style(s.Grow(1), s.Shrink(1), s.MinWidth(0)).Children(func() { text(in.value, cd.p.Text) })
			})
		}
	})
}
