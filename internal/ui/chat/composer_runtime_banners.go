package chat

import (
	"kong/internal/client/gateway"
	"context"
	"sort"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
	"kong/locales"
)

type claudeMCPAuthPromptState struct {
	SessionID   string
	ServerName  string
	AuthURL     string
	callbackURL string
	busy        bool
	errMsg      string
}

type claudeSessionPromptsState struct {
	dismissedCompact map[string]int64                     // sessionID -> session.UpdatedAt dismissed
	McpAuthPrompts   map[string]*claudeMCPAuthPromptState // sessionID+"\x00"+serverName -> pending external MCP OAuth prompt
}

func ClaudeMCPAuthPromptKey(sessionID, serverName string) string {
	return strings.TrimSpace(sessionID) + "\x00" + strings.TrimSpace(serverName)
}

func (a *Controller) ClaudeMCPAuthPromptsForSession(sessionID string) []*claudeMCPAuthPromptState {
	sid := strings.TrimSpace(sessionID)
	if sid == "" || len(a.State.ClaudePrompts.McpAuthPrompts) == 0 {
		return nil
	}
	var out []*claudeMCPAuthPromptState
	for _, p := range a.State.ClaudePrompts.McpAuthPrompts {
		if p != nil && p.SessionID == sid {
			out = append(out, p)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return strings.ToLower(out[i].ServerName) < strings.ToLower(out[j].ServerName)
	})
	return out
}

func (a *Controller) RecordClaudeMCPAuthRequired(sessionID, serverName string) {
	sid := strings.TrimSpace(sessionID)
	srv := strings.TrimSpace(serverName)
	if sid == "" || srv == "" {
		return
	}
	if a.State.ClaudePrompts.McpAuthPrompts == nil {
		a.State.ClaudePrompts.McpAuthPrompts = make(map[string]*claudeMCPAuthPromptState)
	}
	k := ClaudeMCPAuthPromptKey(sid, srv)
	if cur := a.State.ClaudePrompts.McpAuthPrompts[k]; cur != nil {
		return
	}
	a.State.ClaudePrompts.McpAuthPrompts[k] = &claudeMCPAuthPromptState{SessionID: sid, ServerName: srv}
}

func (a *Controller) mcpDriverForSession(sessionID string) string {
	if a != nil {
		if sess, ok := a.AgentFindSession(sessionID); ok {
			if eff := strings.TrimSpace(sess.EffectiveEngine()); eff != "" {
				return eff
			}
		}
	}
	return agentproto.EngineClaude
}

func (a *Controller) startClaudeMCPAuthForServer(serverID, sessionID, serverName string, services ui.Services) {
	entSID, rawSessionID := kit.SplitServerEntityID(sessionID)
	sid := pathfmt.NormalizeServerID(serverID)
	if sid == gateway.LocalServerID && entSID != gateway.LocalServerID {
		sid = entSID
	}
	k := ClaudeMCPAuthPromptKey(sessionID, serverName)
	prompt := a.State.ClaudePrompts.McpAuthPrompts[k]
	if prompt == nil {
		return
	}
	prompt.busy = true
	prompt.errMsg = ""
	a.Host.InvalidateAllWindows()

	finish := func(authURL string, err error) {
		apply := func() {
			p := a.State.ClaudePrompts.McpAuthPrompts[k]
			if p == nil {
				return
			}
			p.busy = false
			if err != nil {
				p.errMsg = err.Error()
			} else {
				p.AuthURL = strings.TrimSpace(authURL)
				if p.AuthURL != "" && a.Host.RuntimeReady() {
					services.OpenURL(p.AuthURL)
				}
			}
			a.Host.InvalidateAllWindows()
		}
		a.Host.RunOnCodexBinaryMain(apply)
	}

	if !a.gwMgr.HasControlBackendFor(sid) {
		finish("", nil)
		return
	}
	driver := a.mcpDriverForSession(sessionID)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		var out struct {
			AuthURL string `json:"auth_url"`
		}
		_, err := a.gwMgr.CallServerNode(ctx, sid, "provider.mcp.authenticate", map[string]any{
			"driver":      driver,
			"session_id":  rawSessionID,
			"server_name": serverName,
		}, &out)
		finish(out.AuthURL, err)
	}()
}

func (a *Controller) submitClaudeMCPOAuthCallbackForServer(serverID, sessionID, serverName, callbackURL string) {
	entSID, rawSessionID := kit.SplitServerEntityID(sessionID)
	sid := pathfmt.NormalizeServerID(serverID)
	if sid == gateway.LocalServerID && entSID != gateway.LocalServerID {
		sid = entSID
	}
	cbURL := strings.TrimSpace(callbackURL)
	if cbURL == "" {
		return
	}
	k := ClaudeMCPAuthPromptKey(sessionID, serverName)
	prompt := a.State.ClaudePrompts.McpAuthPrompts[k]
	if prompt != nil {
		prompt.busy = true
		prompt.errMsg = ""
		a.Host.InvalidateAllWindows()
	}

	finish := func(err error) {
		apply := func() {
			if err != nil {
				if p := a.State.ClaudePrompts.McpAuthPrompts[k]; p != nil {
					p.busy = false
					p.errMsg = err.Error()
				}
			} else {
				delete(a.State.ClaudePrompts.McpAuthPrompts, k)
			}
			a.Host.InvalidateAllWindows()
		}
		a.Host.RunOnCodexBinaryMain(apply)
	}

	if !a.gwMgr.HasControlBackendFor(sid) {
		finish(nil)
		return
	}
	driver := a.mcpDriverForSession(sessionID)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		_, err := a.gwMgr.CallServerNode(ctx, sid, "provider.mcp.oauth_callback", map[string]any{
			"driver":       driver,
			"session_id":   rawSessionID,
			"server_name":  serverName,
			"callback_url": cbURL,
		}, nil)
		finish(err)
	}()
}

func (a *Controller) reconnectClaudeMCPServerForServer(serverID, sessionID, serverName string) {
	entSID, rawSessionID := kit.SplitServerEntityID(sessionID)
	sid := pathfmt.NormalizeServerID(serverID)
	if sid == gateway.LocalServerID && entSID != gateway.LocalServerID {
		sid = entSID
	}
	k := ClaudeMCPAuthPromptKey(sessionID, serverName)
	if prompt := a.State.ClaudePrompts.McpAuthPrompts[k]; prompt != nil {
		prompt.busy = true
		prompt.errMsg = ""
		a.Host.InvalidateAllWindows()
	}
	finish := func(err error) {
		apply := func() {
			if err != nil {
				if p := a.State.ClaudePrompts.McpAuthPrompts[k]; p != nil {
					p.busy = false
					p.errMsg = err.Error()
				}
			} else {
				delete(a.State.ClaudePrompts.McpAuthPrompts, k)
			}
			a.Host.InvalidateAllWindows()
		}
		a.Host.RunOnCodexBinaryMain(apply)
	}
	if !a.gwMgr.HasControlBackendFor(sid) {
		finish(nil)
		return
	}
	driver := a.mcpDriverForSession(sessionID)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		_, err := a.gwMgr.CallServerNode(ctx, sid, "provider.mcp.reconnect", map[string]any{
			"driver":      driver,
			"session_id":  rawSessionID,
			"server_name": serverName,
		}, nil)
		finish(err)
	}()
}

func (a *Controller) StopClaudeTaskForSession(blockID, taskID string) {
	blk := a.Host.EnsureLayout().Blocks[blockID]
	if blk == nil || strings.TrimSpace(blk.SessionID) == "" || strings.TrimSpace(taskID) == "" {
		return
	}
	sid, rawSessionID := kit.SplitServerEntityID(blk.SessionID)
	if !a.gwMgr.HasControlBackendFor(sid) {
		return
	}
	driver := agentproto.EngineClaude
	if sess, ok := a.AgentFindSession(blk.SessionID); ok {
		if eff := strings.TrimSpace(sess.EffectiveEngine()); eff != "" {
			driver = eff
		}
	}
	a.gwMgr.RunAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		_ = a.chatPort().StopTask(ctx, sid, driver, rawSessionID, taskID)
	})
}

func (a *Controller) renderClaudeComposerBanner(
	c *ui.Context, p kit.Palette, tones kit.AgentTones, tx locales.Messages,
	blk *kit.UIBlock, serverID string,
) {
	sid := pathfmt.NormalizeServerID(serverID)
	st, loaded := a.Host.ClaudeStatusForServer(sid)
	binSt := a.gwMgr.CurrentExternalCLIBinaryState(agentproto.EngineClaude)
	installed := st.Installed
	if !loaded && sid == gateway.LocalServerID {
		installed = binSt.Installed
		if !a.State.BinExtB.ExtBinaryLoaded[agentproto.EngineClaude] {
			return
		}
	}

	blkKey := "draft"
	if blk != nil && blk.ID != "" {
		blkKey = blk.ID
	}

	if !installed && sid == gateway.LocalServerID {
		a.renderClaudeMissingBinaryBanner(c, p, tx, blkKey, binSt)
		return
	}
	if !loaded {
		return
	}

	phase := st.AuthState.Phase
	if phase == agentproto.ClaudeAuthPhaseStarting || phase == agentproto.ClaudeAuthPhaseWaiting {
		a.renderClaudeWaitingAuthBanner(c, p, tx, sid, blkKey, st)
		return
	}

	if st.AuthStatus == agentproto.ClaudeAuthStatusUnauthenticated {
		tone := kit.ResolvePillTone("warning", p)
		banner := ui.Row(c.Key("claude-signin-banner-"+blkKey)).FillWidth().MinHeight(36).Padding(6, 10, 6, 12).Gap(8).AlignItems(ui.Center).MinWidth(0)
		kit.ApplyPillSurface(banner, c, p, 18, false, a.Host.Material() == 0)
		banner.Children(func() {
			kit.RenderPillStatusGlyph(c, "claude-signin-glyph-"+blkKey, tone.GlyphKind, tone.IndicatorColor, c.Theme().Dark, p, a.Host.AgentMotionDisabled(c))
			ui.Text(c, tx.ClaudeStatusAuthRequired()).FontSize(12.5).FontWeight(500).TextColor(tone.TitleColor).Grow(1).MinWidth(0)
			signBtn := ui.ButtonBase(c.Key("claude-banner-signin-"+blkKey)).Height(24).Padding(0, 10).Radius(12).Center().Shrink(0).
				Background(p.Accent).Label(tx.ClaudeBannerSignInAction())
			signBtn.Children(func() {
				ui.Text(c, tx.ClaudeBannerSignInAction()).FontSize(11.5).FontWeight(500).TextColor(p.AccentOnSolid).SingleLine()
			})
			signBtn.OnClick(func() {
				a.Host.RunClaudeRPCForServer(sid, "provider.auth.login", map[string]any{"driver": agentproto.EngineClaude}, 20*time.Second)
			})
			refBtn := ui.ButtonBase(c.Key("claude-banner-refresh-"+blkKey)).Height(24).Padding(0, 10).Radius(12).Center().Shrink(0).
				Background(p.Hover).Border(0.5, p.Border).Label(tx.ClaudeBannerRefreshAction())
			refBtn.Children(func() {
				ui.Text(c, tx.ClaudeBannerRefreshAction()).FontSize(11.5).FontWeight(500).TextColor(p.Text).SingleLine()
			})
			refBtn.OnClick(func() {
				a.Host.RefreshClaudeStatusForServerAsync(sid, true)
			})
		})
		return
	}

	if blk != nil {
		pv := a.State.EnsurePaneView(blk.ID)
		effModel, _, _, _ := a.AgentResolvePaneTurnOptions(blk, pv)
		if reason := a.Host.ClaudeSendBlockReason(tx, sid, agentproto.EngineClaude, effModel); reason != "" {
			a.RenderAgentNoticeBanner(c, p, "warning", reason)
			return
		}
		if blk.SessionID != "" && a.renderClaudeMCPAuthBanners(c, p, tx, sid, blkKey, blk.SessionID) {
			return
		}
		if blk.SessionID != "" && st.Config.IdleCompactionMode != agentproto.ClaudeIdleCompactionNever {
			a.renderClaudeStaleCompactionBanner(c, p, tx, blkKey, blk.SessionID, st)
		}
	}
	_ = tones
}

func (a *Controller) renderClaudeMissingBinaryBanner(c *ui.Context, p kit.Palette, tx locales.Messages, blkKey string, binSt agentproto.ProviderBinaryState) {
	tone := kit.ResolvePillTone("warning", p)
	active := kit.BinaryPhaseActive(binSt.Phase)
	msg := tx.ClaudeStatusMissingBinary()
	if active && strings.TrimSpace(binSt.ProgressLine) != "" {
		msg = msg + " · " + strings.TrimSpace(binSt.ProgressLine)
	}
	banner := ui.Row(c.Key("claude-missing-bin-banner-"+blkKey)).FillWidth().MinHeight(36).Padding(6, 10, 6, 12).Gap(10).AlignItems(ui.Center).MinWidth(0)
	kit.ApplyPillSurface(banner, c, p, 18, false, a.Host.Material() == 0)
	banner.Children(func() {
		kit.RenderPillStatusGlyph(c, "claude-missing-bin-glyph-"+blkKey, tone.GlyphKind, tone.IndicatorColor, c.Theme().Dark, p, a.Host.AgentMotionDisabled(c))
		ui.Text(c, pathfmt.ShortenHomeInText(msg)).FontSize(12.5).FontWeight(500).TextColor(tone.TitleColor).Grow(1).MinWidth(0)
		if !active {
			instBtn := ui.ButtonBase(c.Key("claude-banner-install-"+blkKey)).Height(24).Padding(0, 10).Radius(12).Center().Shrink(0).
				Background(p.Accent).Label(tx.ClaudeBannerInstallAction())
			instBtn.Children(func() {
				ui.Text(c, tx.ClaudeBannerInstallAction()).FontSize(11.5).FontWeight(500).TextColor(p.AccentOnSolid).SingleLine()
			})
			instBtn.OnClick(func() {
				a.gwMgr.InstallExternalCLIBinaryAsync(agentproto.EngineClaude)
			})
		}
	})
}

func (a *Controller) renderClaudeWaitingAuthBanner(c *ui.Context, p kit.Palette, tx locales.Messages, sid, blkKey string, st agentproto.ClaudeStatus) {
	tone := kit.ResolvePillTone("info", p)
	services := c.Services()
	msg := tx.ClaudeStatusStartingAuth()
	if st.AuthState.Phase == agentproto.ClaudeAuthPhaseWaiting {
		msg = tx.ClaudeStatusWaitingAuth()
	}
	banner := ui.Row(c.Key("claude-wait-auth-banner-"+blkKey)).FillWidth().MinHeight(36).Padding(6, 10, 6, 12).Gap(8).AlignItems(ui.Center).MinWidth(0)
	kit.ApplyPillSurface(banner, c, p, 18, false, a.Host.Material() == 0)
	banner.Children(func() {
		kit.RenderPillStatusGlyph(c, "claude-wait-auth-glyph-"+blkKey, tone.GlyphKind, tone.IndicatorColor, c.Theme().Dark, p, a.Host.AgentMotionDisabled(c))
		ui.Text(c, msg).FontSize(12.5).FontWeight(500).TextColor(tone.TitleColor).Grow(1).MinWidth(0)
		if authURL := strings.TrimSpace(st.AuthState.AuthorizationURL); authURL != "" {
			openBtn := ui.ButtonBase(c.Key("claude-wait-open-"+blkKey)).Height(24).Padding(0, 10).Radius(12).Center().Shrink(0).
				Background(p.Accent).Label(tx.AgyBannerOpenLinkAction())
			openBtn.Children(func() {
				ui.Text(c, tx.AgyBannerOpenLinkAction()).FontSize(11.5).FontWeight(500).TextColor(p.AccentOnSolid).SingleLine()
			})
			openBtn.OnClick(func() { services.OpenURL(authURL) })
		}
		cancelBtn := ui.ButtonBase(c.Key("claude-wait-cancel-"+blkKey)).Height(24).Padding(0, 10).Radius(12).Center().Shrink(0).
			Background(p.Hover).Border(0.5, p.Border).Label(tx.CodexBinCancelAction())
		cancelBtn.Children(func() {
			ui.Text(c, tx.CodexBinCancelAction()).FontSize(11.5).FontWeight(500).TextColor(p.Text).SingleLine()
		})
		cancelBtn.OnClick(func() {
			a.Host.RunClaudeRPCForServer(sid, "provider.auth.cancel", map[string]any{"driver": agentproto.EngineClaude}, 10*time.Second)
		})
	})
}

func (a *Controller) renderClaudeMCPAuthBanners(c *ui.Context, p kit.Palette, tx locales.Messages, sid, blkKey, sessionID string) bool {
	prompts := a.ClaudeMCPAuthPromptsForSession(sessionID)
	if len(prompts) == 0 {
		return false
	}
	if sv := a.State.Sessions[sessionID]; sv != nil && len(sv.PendingRequests) > 0 {
		if ResolvePendingRequestItemFallback(sv, sv.PendingRequests[0]).Kind == agentproto.PendingRequestMcpElicitation {
			return false
		}
	}
	t := c.Theme()
	surf := a.Host.AgentSurfaces(t, p)
	tones := a.Host.AgentChatTones(t, p)
	services := c.Services()
	for _, mcpPrompt := range prompts {
		prompt := mcpPrompt
		pKey := blkKey + "-" + prompt.ServerName
		banner := ui.Row(c.Key("claude-mcp-auth-banner-"+pKey)).FillWidth().MinHeight(38).
			Padding(6, 10, 6, 12).Gap(8).Radius(12).
			Background(surf.PopoverBg).Border(0.75, tones.CardBorder).
			Shadow(0, 2, 10, 0, ui.RGBA(0, 0, 0, .04)).
			AlignItems(ui.Center).MinWidth(0)
		banner.Children(func() {
			kit.AgentMcpIcon.StandardView(c, p.Accent).Shrink(0)
			msg := tx.ClaudeBannerMCPAuthFmt(prompt.ServerName)
			if prompt.errMsg != "" {
				msg = msg + " · " + prompt.errMsg
			}
			ui.Text(c, msg).FontSize(12.5).FontWeight(500).TextColor(p.Text).Grow(1).MinWidth(0)
			if prompt.AuthURL == "" {
				signBtn := ui.ButtonBase(c.Key("claude-mcp-signin-"+pKey)).Height(24).Padding(0, 10).Radius(7).Center().Shrink(0).
					Disabled(prompt.busy).Label(tx.ClaudeBannerMCPAuthSignIn())
				signFG := p.AccentOnSolid
				if prompt.busy {
					signBtn.Background(p.Text.Alpha(0.07)).Border(0.5, tones.CardBorder.Alpha(0.6))
					signFG = tones.Tertiary
				} else if signBtn.Pressed() {
					signBtn.Background(p.Accent.Alpha(0.84))
				} else if signBtn.Hovered() {
					signBtn.Background(p.Accent.Alpha(0.92))
				} else {
					signBtn.Background(p.Accent)
				}
				signBtn.Children(func() {
					ui.Text(c, tx.ClaudeBannerMCPAuthSignIn()).FontSize(11.5).FontWeight(500).TextColor(signFG).SingleLine()
				})
				signBtn.OnClick(func() {
					a.startClaudeMCPAuthForServer(sid, sessionID, prompt.ServerName, services)
				})

				recBtn := ui.ButtonBase(c.Key("claude-mcp-reconnect-"+pKey)).Height(24).Padding(0, 10).Radius(7).Center().Shrink(0).
					Disabled(prompt.busy).Label(tx.ClaudeBannerMCPReconnectAction())
				recBg := p.SurfaceSubtle
				if !prompt.busy {
					if recBtn.Pressed() {
						recBg = p.Pressed
					} else if recBtn.Hovered() {
						recBg = p.Hover
					}
				}
				recBtn.Background(recBg).Border(0.5, tones.CardBorder)
				recBtn.Children(func() {
					ui.Text(c, tx.ClaudeBannerMCPReconnectAction()).FontSize(11.5).FontWeight(500).TextColor(p.Text).SingleLine()
				})
				recBtn.OnClick(func() {
					a.reconnectClaudeMCPServerForServer(sid, sessionID, prompt.ServerName)
				})
			} else {
				openBtn := ui.ButtonBase(c.Key("claude-mcp-open-"+pKey)).Height(24).Padding(0, 10).Radius(7).Center().Shrink(0).
					Label(tx.AgyBannerOpenLinkAction())
				openBg := p.SurfaceSubtle
				if openBtn.Pressed() {
					openBg = p.Pressed
				} else if openBtn.Hovered() {
					openBg = p.Hover
				}
				openBtn.Background(openBg).Border(0.5, tones.CardBorder)
				openBtn.Children(func() {
					ui.Text(c, tx.AgyBannerOpenLinkAction()).FontSize(11.5).FontWeight(500).TextColor(p.Text).SingleLine()
				})
				openBtn.OnClick(func() { services.OpenURL(prompt.AuthURL) })

				cbIn := ui.TextInputBase(c.Key("claude-mcp-cb-"+pKey), &prompt.callbackURL).
					Width(190).Height(24).Padding(0, 8).Radius(7).
					FontSize(11.5).TextColor(p.Text).PlaceholderColor(p.Muted).
					Background(p.SurfaceSubtle).Border(0.5, tones.CardBorder).
					Placeholder(tx.ClaudeBannerMCPAuthCallbackPlaceholder()).
					Label(tx.ClaudeBannerMCPAuthFinish())
				submitCB := func() {
					a.submitClaudeMCPOAuthCallbackForServer(sid, sessionID, prompt.ServerName, prompt.callbackURL)
				}
				cbIn.OnSubmit(submitCB)

				finDis := prompt.busy || strings.TrimSpace(prompt.callbackURL) == ""
				finBtn := ui.ButtonBase(c.Key("claude-mcp-finish-"+pKey)).Height(24).Padding(0, 10).Radius(7).Center().Shrink(0).
					Disabled(finDis).Label(tx.ClaudeBannerMCPAuthFinish())
				finFG := p.AccentOnSolid
				if finDis {
					finBtn.Background(p.Text.Alpha(0.07)).Border(0.5, tones.CardBorder.Alpha(0.6))
					finFG = tones.Tertiary
				} else if finBtn.Pressed() {
					finBtn.Background(p.Accent.Alpha(0.84))
				} else if finBtn.Hovered() {
					finBtn.Background(p.Accent.Alpha(0.92))
				} else {
					finBtn.Background(p.Accent)
				}
				finBtn.Children(func() {
					ui.Text(c, tx.ClaudeBannerMCPAuthFinish()).FontSize(11.5).FontWeight(500).TextColor(finFG).SingleLine()
				})
				finBtn.OnClick(submitCB)
			}
			disBtn := ui.ButtonBase(c.Key("claude-mcp-dismiss-"+pKey)).Height(24).Padding(0, 8).Radius(7).Center().Shrink(0).
				Label(tx.ClaudeBannerDismissAction())
			if disBtn.Pressed() {
				disBtn.Background(p.Pressed)
			} else if disBtn.Hovered() {
				disBtn.Background(p.Hover)
			}
			disBtn.Children(func() {
				ui.Text(c, tx.ClaudeBannerDismissAction()).FontSize(11.5).FontWeight(500).TextColor(tones.Secondary).SingleLine()
			})
			disBtn.OnClick(func() {
				delete(a.State.ClaudePrompts.McpAuthPrompts, ClaudeMCPAuthPromptKey(sessionID, prompt.ServerName))
				a.Host.InvalidateAllWindows()
			})
		})
	}
	return true
}

func (a *Controller) renderClaudeStaleCompactionBanner(c *ui.Context, p kit.Palette, tx locales.Messages, blkKey, sessionID string, st agentproto.ClaudeStatus) {
	sess, ok := a.AgentFindSession(sessionID)
	if !ok || sess.EffectiveEngine() != agentproto.EngineClaude || sess.HasActiveWork() {
		return
	}
	sv := a.State.Sessions[sessionID]
	var ctxTok int64
	if sv != nil && sv.TokenUsage != nil {
		ctxTok = sv.TokenUsage.LastInputTokens
		if ctxTok <= 0 {
			ctxTok = sv.TokenUsage.InputTokens
		}
	}
	if ctxTok < agentproto.ClaudeCompactionSuggestionMinTokens || sess.UpdatedAt <= 0 {
		return
	}
	dismissedAt := a.State.ClaudePrompts.dismissedCompact[sessionID]
	if dismissedAt == sess.UpdatedAt || time.Since(time.UnixMilli(sess.UpdatedAt)) < a.Host.ClaudePromptCacheTTL(st) {
		return
	}
	tone := kit.ResolvePillTone("info", p)
	msg := tx.ClaudeBannerStaleCompactFmt(a.Host.FormatClaudeCompactTokenCount(ctxTok))
	banner := ui.Row(c.Key("claude-stale-compact-banner-"+blkKey)).FillWidth().MinHeight(36).Padding(6, 10, 6, 12).Gap(8).AlignItems(ui.Center).MinWidth(0)
	kit.ApplyPillSurface(banner, c, p, 18, false, a.Host.Material() == 0)
	banner.Children(func() {
		kit.RenderPillStatusGlyph(c, "claude-stale-compact-glyph-"+blkKey, tone.GlyphKind, tone.IndicatorColor, c.Theme().Dark, p, a.Host.AgentMotionDisabled(c))
		ui.Text(c, msg).FontSize(12.5).FontWeight(500).TextColor(tone.TitleColor).Grow(1).MinWidth(0)
		cmpBtn := ui.ButtonBase(c.Key("claude-banner-compact-"+blkKey)).Height(24).Padding(0, 10).Radius(12).Center().Shrink(0).
			Background(p.Accent).Label(tx.ClaudeBannerCompactAction())
		cmpBtn.Children(func() {
			ui.Text(c, tx.ClaudeBannerCompactAction()).FontSize(11.5).FontWeight(500).TextColor(p.AccentOnSolid).SingleLine()
		})
		cmpBtn.OnClick(func() {
			if a.State.ClaudePrompts.dismissedCompact == nil {
				a.State.ClaudePrompts.dismissedCompact = make(map[string]int64)
			}
			a.State.ClaudePrompts.dismissedCompact[sessionID] = sess.UpdatedAt
			a.agentCompactSession(sessionID)
		})
		keepBtn := ui.ButtonBase(c.Key("claude-banner-keep-"+blkKey)).Height(24).Padding(0, 10).Radius(12).Center().Shrink(0).
			Background(p.Hover).Border(0.5, p.Border).Label(tx.ClaudeBannerKeepAction())
		keepBtn.Children(func() {
			ui.Text(c, tx.ClaudeBannerKeepAction()).FontSize(11.5).FontWeight(500).TextColor(p.Text).SingleLine()
		})
		keepBtn.OnClick(func() {
			if a.State.ClaudePrompts.dismissedCompact == nil {
				a.State.ClaudePrompts.dismissedCompact = make(map[string]int64)
			}
			a.State.ClaudePrompts.dismissedCompact[sessionID] = sess.UpdatedAt
			a.Host.InvalidateAllWindows()
		})
	})
}

func (a *Controller) renderRuntimeSetupBanners(
	c *ui.Context, p kit.Palette, tones kit.AgentTones, tx locales.Messages,
	blk *kit.UIBlock, effEngine, serverID string,
) {
	sid := pathfmt.NormalizeServerID(serverID)
	normEngine := agentproto.NormalizeEngine(effEngine)
	if normEngine == agentproto.EngineClaude {
		a.renderClaudeComposerBanner(c, p, tones, tx, blk, sid)
		return
	}
	if blk != nil && blk.SessionID != "" && a.Host.ProviderCapabilitiesForServer(sid, normEngine).SupportsMCPOAuth {
		blkKey := "draft"
		if blk.ID != "" {
			blkKey = blk.ID
		}
		if a.renderClaudeMCPAuthBanners(c, p, tx, sid, blkKey, blk.SessionID) {
			return
		}
	}
	if normEngine == agentproto.EngineFake {
		return
	}
	if kit.IsSecondaryOptionalCLIDriver(normEngine) {
		st, loaded := a.gwMgr.ExternalCLIBinaryStateForServer(sid, normEngine)
		if loaded && st.Installed && st.AuthStatus == agentproto.ExternalCLIAuthUnauthenticated {
			a.renderSecondaryCLIAuthBanner(c, p, tx, sid, normEngine)
		}
		return
	}
	if normEngine != agentproto.EngineAntigravity {
		if sid == gateway.LocalServerID {
			if a.State.ProviderStat.DaemonLoaded {
				if a.State.ProviderStat.Daemon.CodexPath == "" {
					a.renderCodexMissingBinaryBanner(c, p, tx)
				} else if a.State.ProviderStat.Daemon.Account.RequiresOpenaiAuth && !a.State.ProviderStat.Daemon.Account.SignedIn {
					a.RenderAgentNoticeBanner(c, p, "warning", tx.CodexStatusAuthRequired())
				}
			}
			if a.State.ProviderStat.DaemonErr != "" {
				a.renderAgentDaemonErrBanner(c, p, tx)
			}
		}
		return
	}

	agySt, loaded := a.AntigravityStatusForServer(sid)
	if !loaded {
		return
	}
	if !agySt.Installed {
		if sid == gateway.LocalServerID {
			a.renderAntigravityMissingBinaryBanner(c, p, tx)
		} else {
			a.RenderAgentNoticeBanner(c, p, "warning", tx.AgyStatusMissingBinary())
		}
		return
	}
	phase := agySt.AuthState.Phase
	if phase == agentproto.AntigravityAuthPhaseStarting || phase == agentproto.AntigravityAuthPhaseWaiting || phase == agentproto.AntigravityAuthPhaseVerifying {
		a.renderAntigravityWaitingAuthBanner(c, p, tones, tx, blk, sid, agySt)
		return
	}
	if !agySt.Account.SignedIn {
		a.renderAntigravitySignInBanner(c, p, tx, sid, agySt)
		return
	}
	if agySt.Error != "" {
		a.RenderAgentNoticeBanner(c, p, "warning", pathfmt.ShortenHomeInText(agySt.Error))
		return
	}
	if blk != nil {
		pv := a.State.EnsurePaneView(blk.ID)
		effModel, _, _, _ := a.AgentResolvePaneTurnOptions(blk, pv)
		if reason := a.Host.AntigravitySendBlockReason(tx, sid, effEngine, effModel); reason != "" {
			a.RenderAgentNoticeBanner(c, p, "warning", reason)
		}
	}
}

func secondaryCLILoginCommand(engine string) string {
	switch agentproto.NormalizeEngine(engine) {
	case agentproto.EngineCursor:
		return "cursor-agent login"
	case agentproto.EngineGrok:
		return "grok login"
	case agentproto.EngineOpenCode:
		return "opencode auth login"
	case agentproto.EnginePi:
		return "pi (/login)"
	case agentproto.EngineKimi:
		return "kimi login"
	default:
		return ""
	}
}

func (a *Controller) renderSecondaryCLIAuthBanner(c *ui.Context, p kit.Palette, tx locales.Messages, serverID, engine string) {
	tone := kit.ResolvePillTone("warning", p)
	label := a.Host.EngineDisplayLabel(tx, engine)
	cmd := secondaryCLILoginCommand(engine)
	msg := tx.ExtCliAuthRequiredBannerFmt(label, cmd)
	banner := ui.Row(c.Key("ext-cli-auth-banner-"+serverID+"-"+engine)).FillWidth().MinHeight(36).Padding(6, 10, 6, 12).Gap(8).AlignItems(ui.Center).MinWidth(0)
	kit.ApplyPillSurface(banner, c, p, 18, false, a.Host.Material() == 0)
	banner.Children(func() {
		kit.RenderPillStatusGlyph(c, "ext-cli-auth-glyph-"+engine, tone.GlyphKind, tone.IndicatorColor, c.Theme().Dark, p, a.Host.AgentMotionDisabled(c))
		ui.Text(c, pathfmt.ShortenHomeInText(msg)).FontSize(12.5).FontWeight(500).TextColor(tone.TitleColor).Grow(1).MinWidth(0)

		refreshBtn := ui.ButtonBase(c.Key("ext-cli-auth-refresh-"+serverID+"-"+engine)).Height(24).Padding(0, 10).Radius(12).Center().Shrink(0).
			Background(p.Hover).Border(0.5, p.Border).Label(tx.ClaudeBannerRefreshAction())
		refreshBtn.Children(func() {
			ui.Text(c, tx.ClaudeBannerRefreshAction()).FontSize(11.5).FontWeight(500).TextColor(p.Text).SingleLine()
		})
		refreshBtn.OnClick(func() {
			a.gwMgr.RefreshExternalCLIBinariesForServerAsync(serverID)
			a.gwMgr.RefreshExternalEngineModelsAsync(serverID, engine, true)
		})

		settingsBtn := ui.ButtonBase(c.Key("ext-cli-auth-settings-"+serverID+"-"+engine)).Height(24).Padding(0, 10).Radius(12).Center().Shrink(0).
			Background(p.Hover).Border(0.5, p.Border).Label(tx.AgyBannerSettingsAction())
		settingsBtn.Children(func() {
			ui.Text(c, tx.AgyBannerSettingsAction()).FontSize(11.5).FontWeight(500).TextColor(p.Text).SingleLine()
		})
		settingsBtn.OnClick(func() {
			a.Host.OpenSettingsCategory("agents")
		})
	})
}

func (a *Controller) renderAntigravityMissingBinaryBanner(c *ui.Context, p kit.Palette, tx locales.Messages) {
	binSt := a.Host.CurrentAntigravityBinaryState()
	active := kit.BinaryPhaseActive(binSt.Phase)
	hasControlBackend := a.gwMgr.HasControlBackendFor(gateway.LocalServerID)

	tone := kit.ResolvePillTone("warning", p)
	msg := tx.AgyStatusMissingBinary()
	if active {
		msg = msg + " · " + kit.AgyBinStatusSummary(tx, binSt)
	} else if errMsg := kit.AgyBinErrorMessage(tx, binSt); errMsg != "" && binSt.Phase == agentproto.BinaryPhaseFailed {
		msg = errMsg
	}

	banner := ui.Row(c.Key("agy-missing-bin-banner")).FillWidth().MinHeight(36).Padding(6, 10, 6, 12).Gap(10).AlignItems(ui.Center).MinWidth(0)
	kit.ApplyPillSurface(banner, c, p, 18, false, a.Host.Material() == 0)
	banner.Children(func() {
		kit.RenderPillStatusGlyph(c, "agy-missing-bin-glyph", tone.GlyphKind, tone.IndicatorColor, c.Theme().Dark, p, a.Host.AgentMotionDisabled(c))
		ui.Text(c, pathfmt.ShortenHomeInText(msg)).FontSize(12.5).FontWeight(500).TextColor(tone.TitleColor).Grow(1).MinWidth(0)

		if binSt.Phase == agentproto.BinaryPhaseDownloading || binSt.Phase == agentproto.BinaryPhaseUpdating {
			cancelBtn := ui.ButtonBase(c.Key("agy-banner-cancel-btn")).Height(24).Padding(0, 10).Radius(12).Center().Shrink(0).
				Background(p.Hover).Border(0.5, p.Border).Label(tx.CodexBinCancelAction()).
				Disabled(a.State.BinExtA.AgyBinaryReqBusy)
			cancelBtn.Children(func() {
				ui.Text(c, tx.CodexBinCancelAction()).FontSize(11.5).FontWeight(500).TextColor(p.Text).SingleLine()
			})
			cancelBtn.OnClick(a.gwMgr.CancelAntigravityBinaryInstallAsync)
			return
		}

		if hasControlBackend && binSt.CanInstallManaged {
			lbl := tx.AgyBinInstallAction()
			if binSt.Phase == agentproto.BinaryPhaseFailed || binSt.Phase == agentproto.BinaryPhaseCancelled {
				lbl = tx.CodexBinRetryAction()
			}
			installBtn := ui.ButtonBase(c.Key("agy-banner-install-btn")).Height(24).Padding(0, 10).Radius(12).Center().Shrink(0).
				Background(p.Accent).Label(lbl).Disabled(a.State.BinExtA.AgyBinaryReqBusy || active)
			installBtn.Children(func() {
				ui.Text(c, lbl).FontSize(11.5).FontWeight(500).TextColor(p.AccentOnSolid).SingleLine()
			})
			installBtn.OnClick(func() {
				a.gwMgr.InstallAntigravityBinaryAsync(false)
			})
		}

		settingsBtn := ui.ButtonBase(c.Key("agy-banner-settings-btn")).Height(24).Padding(0, 10).Radius(12).Center().Shrink(0).
			Background(p.Hover).Border(0.5, p.Border).Label(tx.AgyBannerSettingsAction())
		settingsBtn.Children(func() {
			ui.Text(c, tx.AgyBannerSettingsAction()).FontSize(11.5).FontWeight(500).TextColor(p.Text).SingleLine()
		})
		settingsBtn.OnClick(func() {
			a.Host.OpenSettingsCategory("agents")
		})
	})
}

func (a *Controller) renderAntigravitySignInBanner(c *ui.Context, p kit.Palette, tx locales.Messages, serverID string, st agentproto.AntigravityStatus) {
	tone := kit.ResolvePillTone("warning", p)
	banner := ui.Row(c.Key("agy-auth-req-banner-"+serverID)).FillWidth().MinHeight(36).Padding(6, 10, 6, 12).Gap(8).AlignItems(ui.Center).MinWidth(0)
	kit.ApplyPillSurface(banner, c, p, 18, false, a.Host.Material() == 0)
	banner.Children(func() {
		kit.RenderPillStatusGlyph(c, "agy-auth-req-glyph", tone.GlyphKind, tone.IndicatorColor, c.Theme().Dark, p, a.Host.AgentMotionDisabled(c))
		msg := tx.AgyStatusAuthRequired()
		if st.AuthState.Phase == agentproto.AntigravityAuthPhaseFailed && strings.TrimSpace(st.AuthState.Message) != "" {
			msg = st.AuthState.Message
		}
		ui.Text(c, pathfmt.ShortenHomeInText(msg)).FontSize(12.5).FontWeight(500).TextColor(tone.TitleColor).Grow(1).MinWidth(0)

		signInBtn := ui.ButtonBase(c.Key("agy-banner-signin-btn-"+serverID)).Height(24).Padding(0, 10).Radius(12).Center().Shrink(0).
			Background(p.Accent).Label(tx.AgyBannerSignInAction()).Disabled(a.State.ProviderStat.AgySettings.Busy)
		signInBtn.Children(func() {
			ui.Text(c, tx.AgyBannerSignInAction()).FontSize(11.5).FontWeight(500).TextColor(p.AccentOnSolid).SingleLine()
		})
		signInBtn.OnClick(func() {
			a.Host.RunAntigravityAuthRPCForServer(serverID, "provider.auth.login", map[string]any{"driver": agentproto.EngineAntigravity}, 20*time.Second)
		})

		settingsBtn := ui.ButtonBase(c.Key("agy-banner-auth-settings-"+serverID)).Height(24).Padding(0, 10).Radius(12).Center().Shrink(0).
			Background(p.Hover).Border(0.5, p.Border).Label(tx.AgyBannerSettingsAction())
		settingsBtn.Children(func() {
			ui.Text(c, tx.AgyBannerSettingsAction()).FontSize(11.5).FontWeight(500).TextColor(p.Text).SingleLine()
		})
		settingsBtn.OnClick(func() {
			a.Host.OpenSettingsCategory("agents")
		})
	})
}

func (a *Controller) renderAntigravityWaitingAuthBanner(
	c *ui.Context, p kit.Palette, tones kit.AgentTones, tx locales.Messages,
	blk *kit.UIBlock, serverID string, st agentproto.AntigravityStatus,
) {
	services := c.Services()
	authURL := strings.TrimSpace(st.AuthState.AuthorizationURL)
	if authURL != "" && a.Host.RuntimeReady() && a.State.ProviderStat.AntigravityAutoOpened != authURL {
		a.State.ProviderStat.AntigravityAutoOpened = authURL
		services.OpenURL(authURL)
	}

	blkKey := "draft"
	if blk != nil && blk.ID != "" {
		blkKey = blk.ID
	}

	card := ui.Column(c.Key("agy-waiting-auth-card-"+blkKey)).FillWidth().Padding(8, 12).Gap(8).MinWidth(0)
	kit.ApplyPillSurface(card, c, p, 14, false, a.Host.Material() == 0)
	card.Children(func() {
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).MinWidth(0).Children(func() {
			kit.RenderPixelOrbitSpinner(c, 11, c.Theme().Dark, p, a.Host.AgentMotionDisabled(c))
			msg := tx.AgyStatusWaitingAuth()
			switch st.AuthState.Phase {
			case agentproto.AntigravityAuthPhaseStarting:
				msg = tx.AgyStatusStartingAuth()
			case agentproto.AntigravityAuthPhaseVerifying:
				msg = tx.AgyStatusVerifyingAuth()
			}
			ui.Text(c, msg).FontSize(12.5).FontWeight(500).TextColor(p.Text).Grow(1).MinWidth(0)

			if authURL != "" {
				openBtn := ui.ButtonBase(c.Key("agy-wait-open-"+blkKey)).Height(24).Padding(0, 10).Radius(12).Center().Shrink(0).
					Background(p.Accent).Label(tx.AgyBannerOpenLinkAction())
				openBtn.Children(func() {
					ui.Text(c, tx.AgyBannerOpenLinkAction()).FontSize(11.5).FontWeight(500).TextColor(p.AccentOnSolid).SingleLine()
				})
				openBtn.OnClick(func() {
					services.OpenURL(authURL)
				})

				copyBtn := ui.ButtonBase(c.Key("agy-wait-copy-"+blkKey)).Height(24).Padding(0, 10).Radius(12).Center().Shrink(0).
					Background(p.Hover).Border(0.5, p.Border).Label(tx.AgyBannerCopyLinkAction())
				copyBtn.Children(func() {
					ui.Text(c, tx.AgyBannerCopyLinkAction()).FontSize(11.5).FontWeight(500).TextColor(p.Text).SingleLine()
				})
				copyBtn.OnClick(func() {
					services.WriteClipboard(authURL)
				})
			}

			cancelBtn := ui.ButtonBase(c.Key("agy-wait-cancel-"+blkKey)).Height(24).Padding(0, 10).Radius(12).Center().Shrink(0).
				Background(p.Hover).Border(0.5, p.Border).Label(tx.CodexBinCancelAction())
			cancelBtn.Children(func() {
				ui.Text(c, tx.CodexBinCancelAction()).FontSize(11.5).FontWeight(500).TextColor(p.Text).SingleLine()
			})
			cancelBtn.OnClick(func() {
				a.Host.RunAntigravityAuthRPCForServer(serverID, "provider.auth.cancel", map[string]any{"driver": agentproto.EngineAntigravity}, 10*time.Second)
			})
		})

		if st.AuthState.Phase == agentproto.AntigravityAuthPhaseWaiting {
			ui.Row(c.Key("agy-wait-cb-row-" + blkKey)).FillWidth().Gap(6).AlignItems(ui.Center).MinWidth(0).Children(func() {
				in := ui.TextInputBase(c.Key("agy-wait-cb-in-"+blkKey), &a.State.ProviderStat.AntigravityCallbackIn).
					Grow(1).MinWidth(0).Height(26).Padding(0, 8).Radius(7).
					FontSize(12).TextColor(p.Text).PlaceholderColor(tones.Tertiary).
					Background(p.SurfaceSubtle).Border(0.5, p.Border).
					Placeholder(tx.AgyBannerCallbackPlaceholder()).Label(tx.AgyBannerCallbackPlaceholder())
				submitCallback := func() {
					cb := strings.TrimSpace(a.State.ProviderStat.AntigravityCallbackIn)
					if cb == "" {
						return
					}
					a.Host.RunAntigravityAuthRPCForServer(serverID, "provider.auth.callback", map[string]any{"driver": agentproto.EngineAntigravity, "callback_url": cb}, 15*time.Second)
				}
				in.OnSubmit(submitCallback)

				subBtn := ui.ButtonBase(c.Key("agy-wait-cb-submit-"+blkKey)).Height(26).Padding(0, 10).Radius(7).Center().Shrink(0).
					Background(p.Accent).Label(tx.AgyBannerSubmitCallbackAction()).
					Disabled(strings.TrimSpace(a.State.ProviderStat.AntigravityCallbackIn) == "" || a.State.ProviderStat.AgySettings.Busy)
				subBtn.Children(func() {
					ui.Text(c, tx.AgyBannerSubmitCallbackAction()).FontSize(11.5).FontWeight(500).TextColor(p.AccentOnSolid).SingleLine()
				})
				subBtn.OnClick(submitCallback)
			})
		}
		if a.State.ProviderStat.AgySettings.FeedbackErr != "" {
			ui.Text(c, pathfmt.ShortenHomeInText(a.State.ProviderStat.AgySettings.FeedbackErr)).FontSize(11.5).TextColor(p.Danger).Selectable()
		}
	})
}
