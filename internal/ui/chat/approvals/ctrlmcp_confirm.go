package approvals

import (
	"encoding/json"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

func isConfirmCtrlMCPNamespace(raw string) bool {
	s := strings.ToLower(strings.TrimSpace(raw))
	return s == "kong-ctrlmcp" || s == "kong" || strings.HasPrefix(s, "kong-ctrlmcp_")
}

func isCanonicalConfirmControlTool(name string) bool {
	switch name {
	case "session_delete", "schedule_delete", "session_update", "kong_api":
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
	case "kong_api":
		return tx.CtrlConfirmKongChangeTitle(), true
	default:
		return "", false
	}
}

func (ctrl *Controller) renderControlMCPConfirmBody(c *ui.Context, rc reqRenderCtx) {
	dark, p, tones, surf, tx, st, req, sessionID, submitting, disableMotion :=
		rc.dark(), rc.Palette, rc.Tones, rc.Surface, rc.Tx, rc.Deck, rc.Req, rc.SessionID, rc.Submitting, rc.DisableMotion
	toolName, ok := normalizeConfirmControlTool(req.ServerName, req.ToolNamespace, req.ToolName)
	if !ok {
		toolName = strings.ToLower(strings.TrimSpace(req.ToolName))
	}
	args := parseControlMCPConfirmArgs(req.ToolArguments)
	monoFont := ctrl.host.MonoFontFamily()
	monoSmall := ctrl.host.ScaledCardMonoFont(11)

	confirmLabel := tx.AgentReqAllowOnce()
	isDangerAction := false
	switch toolName {
	case "session_delete":
		confirmLabel = tx.CtrlConfirmDeleteSessionsButton()
		isDangerAction = true
	case "schedule_delete":
		confirmLabel = tx.CtrlConfirmDeleteScheduleButton()
		isDangerAction = true
	case "session_update":
		confirmLabel = tx.CtrlConfirmRaiseModeButton()
	case "kong_api":
		confirmLabel = tx.CtrlConfirmKongChangeButton()
	}

	ui.Column(c.Key("req-ctrlmcp-body-"+req.ID)).FillWidth().Padding(5, 14, 10, 14).Gap(8).MinWidth(0).Children(func() {
		ctrl.renderApprovalReason(c, rc, "req-ctrlmcp-reason-"+req.ID, 12)

		switch toolName {
		case "session_delete":
			ids := confirmArgStringSlice(args, "session_ids")
			if len(ids) > 0 {
				ui.Row(c.Key("ctrlmcp-del-ids-"+req.ID)).FillWidth().Wrap().Gap(6).AlignItems(ui.Center).MinWidth(0).Children(func() {
					limit := min(len(ids), 6)
					for i := 0; i < limit; i++ {
						ui.Box(c.Key("ctrlmcp-del-id-"+strconv.Itoa(i))).Padding(3, 8).Radius(6).
							Background(p.DangerContainer).Border(0.5, p.Danger.Alpha(0.28)).Shrink(0).Children(func() {
							ui.Text(c, ids[i]).Font(monoFont).FontSize(monoSmall).FontWeight(500).
								TextColor(p.DangerOnContainer).SingleLine()
						})
					}
					if len(ids) > limit {
						ui.Box(c.Key("ctrlmcp-del-more")).Padding(3, 8).Radius(6).
							Background(surf.SegmentTrackBg).Border(0.5, tones.CardBorder).Shrink(0).Children(func() {
							ui.Text(c, "+"+strconv.Itoa(len(ids)-limit)).FontSize(11).TextColor(tones.Secondary).SingleLine()
						})
					}
				})
			}
			if forceWT, _ := args["force_worktree_cleanup"].(bool); forceWT {
				ui.Row(c.Key("ctrlmcp-del-wt-warn-"+req.ID)).Padding(4, 8).Radius(6).Gap(6).AlignItems(ui.Center).
					Background(p.WarningContainer).Border(0.5, p.Warning.Alpha(0.32)).Children(func() {
					kit.InfoIcon.StandardView(c, p.WarningOnContainer).Shrink(0)
					ui.Text(c, tx.CtrlConfirmDeleteWorktreeWarn()).FontSize(11.5).FontWeight(500).
						TextColor(p.WarningOnContainer).FillWidth().MinWidth(0)
				})
			}

		case "schedule_delete":
			if taskID, _ := args["scheduled_task_id"].(string); strings.TrimSpace(taskID) != "" {
				ui.Row(c.Key("ctrlmcp-sched-id-"+req.ID)).FillWidth().Wrap().Gap(6).Children(func() {
					ui.Box(c).Padding(3, 8).Radius(6).
						Background(p.DangerContainer).Border(0.5, p.Danger.Alpha(0.28)).Shrink(0).Children(func() {
						ui.Text(c, strings.TrimSpace(taskID)).Font(monoFont).FontSize(monoSmall).FontWeight(500).
							TextColor(p.DangerOnContainer).SingleLine()
					})
				})
			}

		case "session_update":
			if mode, _ := args["runtime_mode"].(string); strings.TrimSpace(mode) != "" {
				ui.Row(c.Key("ctrlmcp-mode-"+req.ID)).FillWidth().Wrap().Gap(6).Children(func() {
					ui.Box(c).Padding(3, 8).Radius(6).
						Background(p.WarningContainer).Border(0.5, p.Warning.Alpha(0.32)).Shrink(0).Children(func() {
						ui.Text(c, tx.CtrlConfirmTargetModeFmt(strings.TrimSpace(mode))).
							FontSize(11.5).FontWeight(500).TextColor(p.WarningOnContainer).SingleLine()
					})
				})
			}

		case "kong_api":
			// The reason above says what changes; the chip names the operation.
			if method, _ := args["method"].(string); strings.TrimSpace(method) != "" {
				label := strings.TrimSpace(method)
				if host, _ := args["host"].(string); strings.TrimSpace(host) != "" {
					label += " · " + strings.TrimSpace(host)
				}
				ui.Row(c.Key("ctrlmcp-kong-"+req.ID)).FillWidth().Wrap().Gap(6).Children(func() {
					ui.Box(c).Padding(3, 8).Radius(6).
						Background(surf.SegmentTrackBg).Border(0.5, tones.CardBorder).Shrink(0).Children(func() {
						ui.Text(c, label).Font(monoFont).FontSize(monoSmall).FontWeight(500).
							TextColor(tones.Secondary).SingleLine()
					})
				})
			}
		}

		ui.Row(c.Key("req-ctrlmcp-footer-"+req.ID)).FillWidth().Margin(3, 0, 0, 0).Wrap().Gap(6).AlignItems(ui.Center).Children(func() {
			decBtn := kit.AgentReqActionButton(c, kit.AgentReqButtonOpts{
				Palette: p, Tones: tones, Surface: surf,
				Key: "ctrlmcp-decline-" + req.ID, Label: tx.AgentReqDecline(),
				Disabled: submitting, DisableMotion: disableMotion,
				OnClick: func() {
					ctrl.host.RespondRequest(sessionID, req.ID, agentproto.RequestDecision{
						Action:             "decline",
						HandlerAttribution: "user",
					})
				},
			}).Margin(0, 0, 0, -7)
			decBtn.Children(func() {
				ui.Text(c, tx.AgentReqDecline()).FontSize(12).FontWeight(500).TextColor(tones.Secondary).SingleLine()
				kit.AgentRenderKeycap(c, dark, p, tones, "Esc", false)
			})

			ui.Box(c).Grow(1).MinWidth(4)

			confirmBtn := kit.AgentReqActionButton(c, kit.AgentReqButtonOpts{
				Palette: p, Tones: tones, Surface: surf,
				Key: "ctrlmcp-confirm-" + req.ID, Label: confirmLabel,
				Primary: !isDangerAction, Danger: isDangerAction,
				Disabled: submitting, DisableMotion: disableMotion,
				OnClick: func() {
					if st != nil {
						st.triggerBurst(c, disableMotion)
					}
					ctrl.host.RespondRequest(sessionID, req.ID, agentproto.RequestDecision{
						Action:             "accept",
						HandlerAttribution: "user",
					})
				},
			})
			confirmFg := p.AccentOnSolid
			if isDangerAction {
				confirmBtn.Background(p.Danger)
				confirmFg = p.AccentOnSolid
			}
			confirmBtn.Children(func() {
				ui.Text(c, confirmLabel).FontSize(12).FontWeight(600).TextColor(confirmFg).SingleLine()
				kit.AgentRenderKeycap(c, dark, p, tones, "↩", true)
			})
		})
	})
}
