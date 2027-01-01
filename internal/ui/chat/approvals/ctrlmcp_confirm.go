package approvals

import (
	"encoding/json"
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

func isConfirmCtrlMCPNamespace(raw string) bool {
	s := strings.ToLower(strings.TrimSpace(raw))
	return s == "kong-ctrlmcp" || s == "kong" || strings.HasPrefix(s, "kong-ctrlmcp_")
}

func isCanonicalConfirmControlTool(name string) bool {
	switch name {
	case "session_delete", "schedule_delete", "session_update", agentproto.CtrlMCPToolRemoteControl:
		return true
	default:
		return false
	}
}

func normalizeConfirmControlTool(rawServer, rawNamespace, rawTool string) (string, bool) {
	name := strings.ToLower(strings.TrimSpace(rawTool))
	if name == "" {
		return "", false
	}
	stripped := false
	for _, pfx := range []string{"mcp__kong__", "mcp__kong-ctrlmcp__", "kong-ctrlmcp:", "kong-ctrlmcp/", "kong-ctrlmcp."} {
		if strings.HasPrefix(name, pfx) {
			name = strings.TrimPrefix(name, pfx)
			stripped = true
			break
		}
	}
	if !stripped && strings.HasPrefix(name, "mcp_kong-ctrlmcp_") {
		rest := strings.TrimPrefix(name, "mcp_kong-ctrlmcp_")
		if isCanonicalConfirmControlTool(rest) {
			name = rest
			stripped = true
		} else if idx := strings.IndexByte(rest, '_'); idx > 0 && idx+1 < len(rest) && isCanonicalConfirmControlTool(rest[idx+1:]) {
			name = rest[idx+1:]
			stripped = true
		}
		if !stripped {
			return "", false
		}
	}
	if !stripped && !isConfirmCtrlMCPNamespace(rawServer) && !isConfirmCtrlMCPNamespace(rawNamespace) {
		return "", false
	}
	if !isCanonicalConfirmControlTool(name) {
		return "", false
	}
	return name, true
}

func isControlMCPConfirmation(req agentproto.PendingRequest) bool {
	if req.Kind != agentproto.PendingRequestPermissions {
		return false
	}
	_, ok := normalizeConfirmControlTool(req.ServerName, req.ToolNamespace, req.ToolName)
	return ok
}

func parseControlMCPConfirmArgs(raw string) map[string]any {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed[0] != '{' {
		return nil
	}
	var m map[string]any
	if json.Unmarshal([]byte(trimmed), &m) != nil {
		return nil
	}
	return m
}

func confirmArgStringSlice(m map[string]any, key string) []string {
	if m == nil {
		return nil
	}
	raw, ok := m[key].([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
			out = append(out, strings.TrimSpace(s))
		}
	}
	return out
}

func controlMCPConfirmationTitle(tx locales.Messages, req agentproto.PendingRequest) (string, bool) {
	if req.Kind != agentproto.PendingRequestPermissions {
		return "", false
	}
	toolName, ok := normalizeConfirmControlTool(req.ServerName, req.ToolNamespace, req.ToolName)
	if !ok {
		return "", false
	}
	args := parseControlMCPConfirmArgs(req.ToolArguments)
	switch toolName {
	case "session_delete":
		n := len(confirmArgStringSlice(args, "session_ids"))
		if n <= 0 {
			n = 1
		}
		return tx.CtrlConfirmDeleteSessionsTitleFmt(n), true
	case "schedule_delete":
		return tx.CtrlConfirmDeleteScheduleTitle(), true
	case "session_update":
		return tx.CtrlConfirmRaiseModeTitle(), true
	case agentproto.CtrlMCPToolRemoteControl:
		return tx.CtrlConfirmRemoteControlTitle(), true
	default:
		return "", false
	}
}

// confirm asks before an agent deletes something of the user's, or gives itself
// more rights.
func (cd card) confirm() (yes, no func()) {
	p, tones, tx, req := cd.p, cd.tones, cd.tx, cd.req
	tool, ok := normalizeConfirmControlTool(req.ServerName, req.ToolNamespace, req.ToolName)
	if !ok {
		tool = strings.ToLower(strings.TrimSpace(req.ToolName))
	}
	args := parseControlMCPConfirmArgs(req.ToolArguments)
	size := cd.host.ScaledCardMonoFont(kit.FontCaption)
	chips := func(content func()) {
		ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(6), s.Align(s.Center), s.MinWidth(0)).Children(content)
	}
	chip := func(ground, edge s.Color, text string, look ...s.Attr) {
		ui.Box().Style(s.Padding(3, 8), s.Radius(6), s.Background(ground), s.BorderWidth(0.5), s.BorderColor(edge), s.NoShrink(true)).Children(func() {
			ui.Text(text).Style(s.FontWeight(kit.WeightMedium), s.SingleLine(true)).Style(look...)
		})
	}
	gone := func(id string) {
		chip(p.DangerContainer, p.Danger.Alpha(0.28), id, s.Font(cd.mono), s.FontSize(size), s.TextColor(p.DangerOnContainer))
	}
	label, deletes := tx.AgentReqAllowOnce(), false
	body(8, func() {
		cd.reason(kit.FontLabel)
		switch tool {
		case agentproto.CtrlMCPToolRemoteControl:
			label = tx.CtrlConfirmRemoteControlButton()
			ui.Text(tx.CtrlConfirmRemoteControlBody()).Style(s.FontSize(cd.host.ScaledDocFont(kit.FontLabel)), s.TextColor(tones.Secondary), s.Width(s.Fill), s.MinWidth(0))
		case "session_delete":
			label, deletes = tx.CtrlConfirmDeleteSessionsButton(), true
			if ids := confirmArgStringSlice(args, "session_ids"); len(ids) > 0 {
				chips(func() {
					for _, id := range ids[:min(len(ids), 6)] {
						gone(id)
					}
					if more := len(ids) - 6; more > 0 {
						chip(cd.surf.SegmentTrackBg, tones.CardBorder, "+"+strconv.Itoa(more), s.FontSize(kit.FontCaption), s.FontWeight(s.Weight(400)), s.TextColor(tones.Secondary))
					}
				})
			}
			if force, _ := args["force_worktree_cleanup"].(bool); force {
				ui.Row().Style(s.Padding(4, 8), s.Radius(6), s.Gap(6), s.Align(s.Center),
					s.Background(p.WarningContainer), s.BorderWidth(0.5), s.BorderColor(p.Warning.Alpha(0.32))).Children(func() {
					kit.InfoIcon.StandardView(p.WarningOnContainer).Style(s.NoShrink(true))
					ui.Text(tx.CtrlConfirmDeleteWorktreeWarn()).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightMedium), s.TextColor(p.WarningOnContainer), s.Width(s.Fill), s.MinWidth(0))
				})
			}
		case "schedule_delete":
			label, deletes = tx.CtrlConfirmDeleteScheduleButton(), true
			if id, _ := args["scheduled_task_id"].(string); strings.TrimSpace(id) != "" {
				chips(func() { gone(strings.TrimSpace(id)) })
			}
		case "session_update":
			label = tx.CtrlConfirmRaiseModeButton()
			if mode, _ := args["runtime_mode"].(string); strings.TrimSpace(mode) != "" {
				chips(func() {
					chip(p.WarningContainer, p.Warning.Alpha(0.32), tx.CtrlConfirmTargetModeFmt(strings.TrimSpace(mode)), s.FontSize(kit.FontLabel), s.TextColor(p.WarningOnContainer))
				})
			}
		}
		yes = func() { cd.allow(agentproto.RequestDecision{Action: "accept"}) }
		live.From(live.Of(cd.busy), func(busy bool) {
			ui.Row().Style(s.Width(s.Fill), s.Margin(3, 0, 0, 0), s.Wrap(true), s.Gap(6), s.Align(s.Center)).Children(func() {
				kit.AgentReqActionButton(kit.AgentReqButtonOpts{
					Palette: p, Tones: tones, Surface: cd.surf, Label: tx.AgentReqDecline(), Disabled: busy, OnClick: cd.decline,
				}).Style(s.Margin(0, 0, 0, -7)).Children(func() {
					ui.Text(tx.AgentReqDecline()).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightMedium), s.TextColor(tones.Secondary), s.SingleLine(true))
					cd.escapeKey()
				})
				ui.Box().Style(s.Grow(1), s.MinWidth(4))
				btn := kit.AgentReqActionButton(kit.AgentReqButtonOpts{
					Palette: p, Tones: tones, Surface: cd.surf, Label: label, Primary: !deletes, Danger: deletes, Disabled: busy, OnClick: yes,
				}).Children(func() {
					ui.Text(label).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightStrong), s.TextColor(p.AccentOnSolid), s.SingleLine(true))
					cd.returnKey()
				})
				if deletes {
					btn.Style(s.Background(p.Danger), s.Hover(s.Background(p.Danger)), s.Pressed(s.Background(p.Danger)))
				}
				cd.isPrimary(btn)
			})
		})
	})
	return yes, cd.decline
}
