package chat

import (
	"context"
	"errors"
	"kong/internal/client/gateway"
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

func anchorBlockForBanner(blkKey string) string {
	if blkKey == "" || blkKey == "draft" {
		return ""
	}
	return blkKey
}

func (a *Controller) startClaudeMCPAuthForServer(blockID, serverID, sessionID, serverName string) {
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
					a.AgentOpenInternalURL(blockID, sid, p.AuthURL)
				}
			}
			a.Host.InvalidateAllWindows()
		}
		a.Host.RunOnCodexBinaryMain(apply)
	}

	if !a.gwMgr.HasControlBackendFor(sid) {
		finish("", errors.New(a.Host.Msg().ServerDisconnected()))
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
		finish(errors.New(a.Host.Msg().ServerDisconnected()))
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
		finish(errors.New(a.Host.Msg().ServerDisconnected()))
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
		a.Host.QueueToast("error", a.Host.Msg().ServerDisconnected(), "")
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
		if err := a.chatPort().StopTask(ctx, sid, driver, rawSessionID, taskID); err != nil {
			a.AgentRunMain(func() {
				a.Host.QueueErrorToast(err)
				a.Host.InvalidateAllWindows()
			})
		}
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
		a.renderAgentPillNotice(c, p, agentPillNotice{
			key: "claude-signin-banner-" + blkKey + "-" + sid, status: "warning", message: tx.ClaudeStatusAuthRequired(),
		}, func() {
			disableMotion := a.Host.AgentMotionDisabled(c)
			kit.NoticeActionButton(c, kit.NoticeActionButtonOpts{
				Palette:       p,
				Key:           "claude-banner-signin-" + blkKey,
				Label:         tx.ClaudeBannerSignInAction(),
				Variant:       kit.NoticeActionAccentSolid,
				DisableMotion: disableMotion,
				OnClick: func() {
					a.Host.RunClaudeRPCForServer(sid, "provider.auth.login", map[string]any{"driver": agentproto.EngineClaude}, 20*time.Second)
				},
			})
			kit.NoticeActionButton(c, kit.NoticeActionButtonOpts{
				Palette:       p,
				Key:           "claude-banner-refresh-" + blkKey,
				Label:         tx.ClaudeBannerRefreshAction(),
				Variant:       kit.NoticeActionNeutral,
				DisableMotion: disableMotion,
				OnClick: func() {
					a.Host.RefreshClaudeStatusForServerAsync(sid, true)
				},
			})
		})
		return
	}

	if blk != nil {
		pv := a.State.EnsurePaneView(blk.ID)
		effModel, _, _, _ := a.AgentResolvePaneTurnOptions(blk, pv)
		if reason := a.Host.ClaudeSendBlockReason(tx, sid, agentproto.EngineClaude, effModel); reason != "" {
			a.RenderAgentNoticeBanner(c, p, "claude-send-blocked-"+sid, "warning", reason)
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
	active := kit.BinaryPhaseActive(binSt.Phase)
	msg := tx.ClaudeStatusMissingBinary()
	if active && strings.TrimSpace(binSt.ProgressLine) != "" {
		msg = msg + " · " + strings.TrimSpace(binSt.ProgressLine)
	}
	a.renderAgentPillNotice(c, p, agentPillNotice{
		key: "claude-missing-bin-banner-" + blkKey, status: "warning", message: msg, occurrence: string(binSt.Phase),
	}, func() {
		if !active {
			kit.NoticeActionButton(c, kit.NoticeActionButtonOpts{
				Palette:       p,
				Key:           "claude-banner-install-" + blkKey,
				Label:         tx.ClaudeBannerInstallAction(),
				Variant:       kit.NoticeActionAccentSolid,
				DisableMotion: a.Host.AgentMotionDisabled(c),
				OnClick: func() {
					a.gwMgr.InstallExternalCLIBinaryAsync(agentproto.EngineClaude)
				},
			})
		}
	})
}

func (a *Controller) renderClaudeWaitingAuthBanner(c *ui.Context, p kit.Palette, tx locales.Messages, sid, blkKey string, st agentproto.ClaudeStatus) {
	msg := tx.ClaudeStatusStartingAuth()
	if st.AuthState.Phase == agentproto.ClaudeAuthPhaseWaiting {
		msg = tx.ClaudeStatusWaitingAuth()
	}
	a.renderAgentPillNotice(c, p, agentPillNotice{
		key: "claude-wait-auth-banner-" + blkKey + "-" + sid, status: "info", message: msg,
		occurrence: string(st.AuthState.Phase) + "|" + st.AuthState.AuthorizationURL,
	}, func() {
		disableMotion := a.Host.AgentMotionDisabled(c)
		if authURL := strings.TrimSpace(st.AuthState.AuthorizationURL); authURL != "" {
			kit.NoticeActionButton(c, kit.NoticeActionButtonOpts{
				Palette:       p,
				Key:           "claude-wait-open-" + blkKey,
				Label:         tx.AgyBannerOpenLinkAction(),
				Variant:       kit.NoticeActionAccentSolid,
				DisableMotion: disableMotion,
				OnClick:       func() { a.AgentOpenInternalURL(anchorBlockForBanner(blkKey), sid, authURL) },
			})
		}
		kit.NoticeActionButton(c, kit.NoticeActionButtonOpts{
			Palette:       p,
			Key:           "claude-wait-cancel-" + blkKey,
			Label:         tx.CodexBinCancelAction(),
			Variant:       kit.NoticeActionNeutral,
			DisableMotion: disableMotion,
			OnClick: func() {
				a.Host.RunClaudeRPCForServer(sid, "provider.auth.cancel", map[string]any{"driver": agentproto.EngineClaude}, 10*time.Second)
			},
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
	disableMotion := a.Host.AgentMotionDisabled(c)
	compact := a.Host.Viewport().IsCompactOrShort() || kit.UsesTouchControls(c)
	rowH := kit.NoticeRowHeight(c)
	for _, mcpPrompt := range prompts {
		prompt := mcpPrompt
		pKey := blkKey + "-" + prompt.ServerName
		msg := tx.ClaudeBannerMCPAuthFmt(prompt.ServerName)
		if prompt.errMsg != "" {
			msg = msg + " · " + prompt.errMsg
		}
		stacked := prompt.AuthURL != "" || compact
		var banner ui.Element
		if stacked {
			banner = ui.Column(c.Key("claude-mcp-auth-banner-"+pKey)).FillWidth().Padding(6, 8, 7, 12).Gap(6).MinWidth(0)
			kit.ApplyNoticeSurface(banner, c, kit.NoticeSurfaceOpts{Palette: p, CardBorder: tones.CardBorder, BaseBg: surf.PopoverBg, Tone: kit.NoticeToneNeutral, Radius: 16})
		} else {
			banner = ui.Row(c.Key("claude-mcp-auth-banner-"+pKey)).FillWidth().MinHeight(rowH).Padding(4, 6, 4, 12).Gap(7).AlignItems(ui.Center).MinWidth(0)
			kit.ApplyNoticeSurface(banner, c, kit.NoticeSurfaceOpts{Palette: p, CardBorder: tones.CardBorder, BaseBg: surf.PopoverBg, Tone: kit.NoticeToneNeutral, Radius: rowH / 2})
		}
		renderDismiss := func() {
			kit.NoticeActionButton(c, kit.NoticeActionButtonOpts{
				Palette:       p,
				CardBorder:    tones.CardBorder,
				Key:           "claude-mcp-dismiss-" + pKey,
				Label:         tx.ClaudeBannerDismissAction(),
				Variant:       kit.NoticeActionNeutral,
				DisableMotion: disableMotion,
				OnClick: func() {
					delete(a.State.ClaudePrompts.McpAuthPrompts, ClaudeMCPAuthPromptKey(sessionID, prompt.ServerName))
					a.Host.InvalidateAllWindows()
				},
			})
		}
		renderAuthActions := func() {
			if prompt.AuthURL == "" {
				kit.NoticeActionButton(c, kit.NoticeActionButtonOpts{
					Palette:       p,
					CardBorder:    tones.CardBorder,
					Key:           "claude-mcp-signin-" + pKey,
					Label:         tx.ClaudeBannerMCPAuthSignIn(),
					Variant:       kit.NoticeActionAccentSolid,
					Disabled:      prompt.busy,
					DisableMotion: disableMotion,
					OnClick: func() {
						a.startClaudeMCPAuthForServer(anchorBlockForBanner(blkKey), sid, sessionID, prompt.ServerName)
					},
				})
				kit.NoticeActionButton(c, kit.NoticeActionButtonOpts{
					Palette:       p,
					CardBorder:    tones.CardBorder,
					Key:           "claude-mcp-reconnect-" + pKey,
					Label:         tx.ClaudeBannerMCPReconnectAction(),
					Variant:       kit.NoticeActionNeutral,
					Disabled:      prompt.busy,
					DisableMotion: disableMotion,
					OnClick: func() {
						a.reconnectClaudeMCPServerForServer(sid, sessionID, prompt.ServerName)
					},
				})
				return
			}
			cbH := float32(24)
			if kit.UsesTouchControls(c) {
				cbH = 28
			}
			cbIn := ui.TextInputBase(c.Key("claude-mcp-cb-"+pKey), &prompt.callbackURL).
				Grow(1).MinWidth(120).Height(cbH).Padding(0, 10).Radius(cbH / 2).
				FontSize(11.5).TextColor(p.Text).PlaceholderColor(p.Muted).
				Background(p.SurfaceSubtle).Border(0.5, tones.CardBorder).
				Placeholder(tx.ClaudeBannerMCPAuthCallbackPlaceholder()).
				Label(tx.ClaudeBannerMCPAuthFinish())
			submitCB := func() {
				a.submitClaudeMCPOAuthCallbackForServer(sid, sessionID, prompt.ServerName, prompt.callbackURL)
			}
			cbIn.OnSubmit(submitCB)
			kit.NoticeActionButton(c, kit.NoticeActionButtonOpts{
				Palette:       p,
				CardBorder:    tones.CardBorder,
				Key:           "claude-mcp-open-" + pKey,
				Label:         tx.AgyBannerOpenLinkAction(),
				Variant:       kit.NoticeActionNeutral,
				DisableMotion: disableMotion,
				OnClick:       func() { a.AgentOpenInternalURL(anchorBlockForBanner(blkKey), sid, prompt.AuthURL) },
			})
			kit.NoticeActionButton(c, kit.NoticeActionButtonOpts{
				Palette:       p,
				CardBorder:    tones.CardBorder,
				Key:           "claude-mcp-finish-" + pKey,
				Label:         tx.ClaudeBannerMCPAuthFinish(),
				Variant:       kit.NoticeActionAccentSolid,
				Disabled:      prompt.busy || strings.TrimSpace(prompt.callbackURL) == "",
				DisableMotion: disableMotion,
				OnClick:       submitCB,
			})
		}
		banner.Children(func() {
			if !stacked {
				kit.AgentMcpIcon.StandardView(c, p.Accent).Shrink(0)
				ui.Text(c, msg).FontSize(12).FontWeight(500).TextColor(p.Text).Grow(1).MinWidth(0)
				renderAuthActions()
				renderDismiss()
				return
			}
			ui.Row(c).FillWidth().MinWidth(0).Gap(7).AlignItems(ui.Center).Children(func() {
				kit.AgentMcpIcon.StandardView(c, p.Accent).Shrink(0)
				ui.Text(c, msg).FontSize(12).FontWeight(500).TextColor(p.Text).Grow(1).MinWidth(0)
				renderDismiss()
			})
			row2 := ui.Row(c).FillWidth().MinWidth(0).Gap(6).AlignItems(ui.Center).Wrap()
			if prompt.AuthURL == "" {
				row2.Justify(ui.End)
			}
			row2.Children(renderAuthActions)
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
	if sv == nil || sv.Compacting {
		return
	}
	ctxTok := agentSnapshotContextTokens(sv.TokenUsage)
	if ctxTok < agentproto.ClaudeCompactionSuggestionMinTokens || sess.UpdatedAt <= 0 {
		return
	}
	dismissedAt := a.State.ClaudePrompts.dismissedCompact[sessionID]
	if dismissedAt == sess.UpdatedAt || time.Since(time.UnixMilli(sess.UpdatedAt)) < a.Host.ClaudePromptCacheTTL(st) {
		return
	}
	if lastContextActionWasCompaction(sv.Items) {
		return
	}
	t := c.Theme()
	surf := a.Host.AgentSurfaces(t, p)
	tones := a.Host.AgentChatTones(t, p)
	disableMotion := a.Host.AgentMotionDisabled(c)
	tone := kit.ResolvePillTone("info", p)
	msg := tx.ClaudeBannerStaleCompactFmt(a.Host.FormatClaudeCompactTokenCount(ctxTok))
	stacked := a.Host.Viewport().IsCompactOrShort() || kit.UsesTouchControls(c)
	rowH := kit.NoticeRowHeight(c)
	renderActions := func() {
		kit.NoticeActionButton(c, kit.NoticeActionButtonOpts{
			Palette:       p,
			CardBorder:    tones.CardBorder,
			Key:           "claude-banner-compact-" + blkKey,
			Label:         tx.ClaudeBannerCompactAction(),
			Variant:       kit.NoticeActionAccentSolid,
			DisableMotion: disableMotion,
			OnClick: func() {
				if a.State.ClaudePrompts.dismissedCompact == nil {
					a.State.ClaudePrompts.dismissedCompact = make(map[string]int64)
				}
				a.State.ClaudePrompts.dismissedCompact[sessionID] = sess.UpdatedAt
				a.agentCompactSession(sessionID)
			},
		})
		kit.NoticeActionButton(c, kit.NoticeActionButtonOpts{
			Palette:       p,
			CardBorder:    tones.CardBorder,
			Key:           "claude-banner-keep-" + blkKey,
			Label:         tx.ClaudeBannerKeepAction(),
			Variant:       kit.NoticeActionNeutral,
			DisableMotion: disableMotion,
			OnClick: func() {
				if a.State.ClaudePrompts.dismissedCompact == nil {
					a.State.ClaudePrompts.dismissedCompact = make(map[string]int64)
				}
				a.State.ClaudePrompts.dismissedCompact[sessionID] = sess.UpdatedAt
				a.Host.InvalidateAllWindows()
			},
		})
	}
	if !stacked {
		banner := ui.Row(c.Key("claude-stale-compact-banner-"+blkKey)).FillWidth().MinHeight(rowH).Padding(4, 6, 4, 12).Gap(7).AlignItems(ui.Center).MinWidth(0)
		style := kit.ApplyNoticeSurface(banner, c, kit.NoticeSurfaceOpts{Palette: p, CardBorder: tones.CardBorder, BaseBg: surf.PopoverBg, Tone: kit.NoticeToneNeutral, Radius: rowH / 2})
		banner.Children(func() {
			kit.RenderPillStatusGlyph(c, "claude-stale-compact-glyph-"+blkKey, tone.GlyphKind, tone.IndicatorColor, t.Dark, p, disableMotion)
			ui.Text(c, msg).FontSize(12).FontWeight(500).TextColor(style.Text).Grow(1).MinWidth(0)
			renderActions()
		})
		return
	}
	banner := ui.Column(c.Key("claude-stale-compact-banner-"+blkKey)).FillWidth().Padding(6, 8, 7, 12).Gap(6).MinWidth(0)
	style := kit.ApplyNoticeSurface(banner, c, kit.NoticeSurfaceOpts{Palette: p, CardBorder: tones.CardBorder, BaseBg: surf.PopoverBg, Tone: kit.NoticeToneNeutral, Radius: 16})
	banner.Children(func() {
		ui.Row(c).FillWidth().MinWidth(0).Gap(7).AlignItems(ui.Center).Children(func() {
			kit.RenderPillStatusGlyph(c, "claude-stale-compact-glyph-"+blkKey, tone.GlyphKind, tone.IndicatorColor, t.Dark, p, disableMotion)
			ui.Text(c, msg).FontSize(12).FontWeight(500).TextColor(style.Text).Grow(1).MinWidth(0)
		})
		ui.Row(c).FillWidth().MinWidth(0).Gap(6).AlignItems(ui.Center).Justify(ui.End).Wrap().Children(renderActions)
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
					a.RenderAgentNoticeBanner(c, p, "codex-auth-required", "warning", tx.CodexStatusAuthRequired())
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
			a.RenderAgentNoticeBanner(c, p, "agy-missing-bin-"+sid, "warning", tx.AgyStatusMissingBinary())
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
		a.RenderAgentNoticeBanner(c, p, "agy-runtime-error-"+sid, "warning", agySt.Error)
		return
	}
	if blk != nil {
		pv := a.State.EnsurePaneView(blk.ID)
		effModel, _, _, _ := a.AgentResolvePaneTurnOptions(blk, pv)
		if reason := a.Host.AntigravitySendBlockReason(tx, sid, effEngine, effModel); reason != "" {
			a.RenderAgentNoticeBanner(c, p, "agy-send-blocked-"+sid, "warning", reason)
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
	label := a.Host.EngineDisplayLabel(tx, engine)
	cmd := secondaryCLILoginCommand(engine)
	msg := tx.ExtCliAuthRequiredBannerFmt(label, cmd)
	a.renderAgentPillNotice(c, p, agentPillNotice{
		key: "ext-cli-auth-banner-" + serverID + "-" + engine, status: "warning", message: msg,
	}, func() {
		disableMotion := a.Host.AgentMotionDisabled(c)
		kit.NoticeActionButton(c, kit.NoticeActionButtonOpts{
			Palette:       p,
			Key:           "ext-cli-auth-refresh-" + serverID + "-" + engine,
			Label:         tx.ClaudeBannerRefreshAction(),
			Variant:       kit.NoticeActionNeutral,
			DisableMotion: disableMotion,
			OnClick: func() {
				a.gwMgr.RefreshExternalCLIBinariesForServerAsync(serverID)
				a.gwMgr.RefreshExternalEngineModelsAsync(serverID, engine, true)
			},
		})
		kit.NoticeActionButton(c, kit.NoticeActionButtonOpts{
			Palette:       p,
			Key:           "ext-cli-auth-settings-" + serverID + "-" + engine,
			Label:         tx.AgyBannerSettingsAction(),
			Variant:       kit.NoticeActionNeutral,
			DisableMotion: disableMotion,
			OnClick: func() {
				a.Host.OpenSettingsCategory("agents")
			},
		})
	})
}

func (a *Controller) renderAntigravityMissingBinaryBanner(c *ui.Context, p kit.Palette, tx locales.Messages) {
	binSt := a.Host.CurrentAntigravityBinaryState()
	active := kit.BinaryPhaseActive(binSt.Phase)
	hasControlBackend := a.gwMgr.HasControlBackendFor(gateway.LocalServerID)

	msg := tx.AgyStatusMissingBinary()
	occurrence := string(binSt.Phase)
	if active {
		msg = msg + " · " + kit.AgyBinStatusSummary(tx, binSt)
	} else if errMsg := kit.AgyBinErrorMessage(tx, binSt); errMsg != "" && binSt.Phase == agentproto.BinaryPhaseFailed {
		msg = errMsg
		occurrence = errMsg
	}

	a.renderAgentPillNotice(c, p, agentPillNotice{
		key: "agy-missing-bin-banner", status: "warning", message: msg, occurrence: occurrence,
	}, func() {
		disableMotion := a.Host.AgentMotionDisabled(c)
		if binSt.Phase == agentproto.BinaryPhaseDownloading || binSt.Phase == agentproto.BinaryPhaseUpdating {
			kit.NoticeActionButton(c, kit.NoticeActionButtonOpts{
				Palette:       p,
				Key:           "agy-banner-cancel-btn",
				Label:         tx.CodexBinCancelAction(),
				Variant:       kit.NoticeActionNeutral,
				Disabled:      a.State.BinExtA.AgyBinaryReqBusy,
				DisableMotion: disableMotion,
				OnClick:       a.gwMgr.CancelAntigravityBinaryInstallAsync,
			})
			return
		}

		if hasControlBackend && binSt.CanInstallManaged {
			lbl := tx.AgyBinInstallAction()
			if binSt.Phase == agentproto.BinaryPhaseFailed || binSt.Phase == agentproto.BinaryPhaseCancelled {
				lbl = tx.CodexBinRetryAction()
			}
			kit.NoticeActionButton(c, kit.NoticeActionButtonOpts{
				Palette:       p,
				Key:           "agy-banner-install-btn",
				Label:         lbl,
				Variant:       kit.NoticeActionAccentSolid,
				Disabled:      a.State.BinExtA.AgyBinaryReqBusy || active,
				DisableMotion: disableMotion,
				OnClick: func() {
					a.gwMgr.InstallAntigravityBinaryAsync(false)
				},
			})
		}

		kit.NoticeActionButton(c, kit.NoticeActionButtonOpts{
			Palette:       p,
			Key:           "agy-banner-settings-btn",
			Label:         tx.AgyBannerSettingsAction(),
			Variant:       kit.NoticeActionNeutral,
			DisableMotion: disableMotion,
			OnClick: func() {
				a.Host.OpenSettingsCategory("agents")
			},
		})
	})
}

func (a *Controller) renderAntigravitySignInBanner(c *ui.Context, p kit.Palette, tx locales.Messages, serverID string, st agentproto.AntigravityStatus) {
	msg := tx.AgyStatusAuthRequired()
	if st.AuthState.Phase == agentproto.AntigravityAuthPhaseFailed && strings.TrimSpace(st.AuthState.Message) != "" {
		msg = st.AuthState.Message
	}
	a.renderAgentPillNotice(c, p, agentPillNotice{
		key: "agy-auth-req-banner-" + serverID, status: "warning", message: msg,
	}, func() {
		disableMotion := a.Host.AgentMotionDisabled(c)
		kit.NoticeActionButton(c, kit.NoticeActionButtonOpts{
			Palette:       p,
			Key:           "agy-banner-signin-btn-" + serverID,
			Label:         tx.AgyBannerSignInAction(),
			Variant:       kit.NoticeActionAccentSolid,
			Disabled:      a.State.ProviderStat.AgySettings.Busy,
			DisableMotion: disableMotion,
			OnClick: func() {
				a.Host.RunAntigravityAuthRPCForServer(serverID, "provider.auth.login", map[string]any{"driver": agentproto.EngineAntigravity}, 20*time.Second)
			},
		})
		kit.NoticeActionButton(c, kit.NoticeActionButtonOpts{
			Palette:       p,
			Key:           "agy-banner-auth-settings-" + serverID,
			Label:         tx.AgyBannerSettingsAction(),
			Variant:       kit.NoticeActionNeutral,
			DisableMotion: disableMotion,
			OnClick: func() {
				a.Host.OpenSettingsCategory("agents")
			},
		})
	})
}

func (a *Controller) renderAntigravityWaitingAuthBanner(
	c *ui.Context, p kit.Palette, tones kit.AgentTones, tx locales.Messages,
	blk *kit.UIBlock, serverID string, st agentproto.AntigravityStatus,
) {
	services := c.Services()
	blkID := ""
	if blk != nil {
		blkID = blk.ID
	}
	authURL := strings.TrimSpace(st.AuthState.AuthorizationURL)
	if authURL != "" && a.Host.RuntimeReady() && a.State.ProviderStat.AntigravityAutoOpened != authURL {
		a.State.ProviderStat.AntigravityAutoOpened = authURL
		a.AgentOpenInternalURL(blkID, serverID, authURL)
	}

	blkKey := "draft"
	if blk != nil && blk.ID != "" {
		blkKey = blk.ID
	}

	card := ui.Column(c.Key("agy-waiting-auth-card-"+blkKey+"-"+serverID)).FillWidth().Padding(7, 8, 7, 12).Gap(6).MinWidth(0)
	dismiss := kit.NoticeDismissAction(card, string(st.AuthState.Phase)+"|"+authURL)
	if dismiss == nil {
		return
	}
	t := c.Theme()
	surf := a.Host.AgentSurfaces(t, p)
	disableMotion := a.Host.AgentMotionDisabled(c)
	stacked := a.Host.Viewport().IsCompactOrShort() || kit.UsesTouchControls(c)
	style := kit.ApplyNoticeSurface(card, c, kit.NoticeSurfaceOpts{
		Palette:    p,
		CardBorder: tones.CardBorder,
		BaseBg:     surf.PopoverBg,
		Tone:       kit.NoticeToneNeutral,
		Radius:     16,
	})
	msg := tx.AgyStatusWaitingAuth()
	switch st.AuthState.Phase {
	case agentproto.AntigravityAuthPhaseStarting:
		msg = tx.AgyStatusStartingAuth()
	case agentproto.AntigravityAuthPhaseVerifying:
		msg = tx.AgyStatusVerifyingAuth()
	}
	renderActions := func() {
		if authURL != "" {
			kit.NoticeActionButton(c, kit.NoticeActionButtonOpts{
				Palette:       p,
				CardBorder:    tones.CardBorder,
				Key:           "agy-wait-open-" + blkKey,
				Label:         tx.AgyBannerOpenLinkAction(),
				Variant:       kit.NoticeActionAccentSolid,
				DisableMotion: disableMotion,
				OnClick: func() {
					a.AgentOpenInternalURL(blkID, serverID, authURL)
				},
			})
			kit.NoticeActionButton(c, kit.NoticeActionButtonOpts{
				Palette:       p,
				CardBorder:    tones.CardBorder,
				Key:           "agy-wait-copy-" + blkKey,
				Label:         tx.AgyBannerCopyLinkAction(),
				Variant:       kit.NoticeActionNeutral,
				DisableMotion: disableMotion,
				OnClick: func() {
					services.WriteClipboard(authURL)
				},
			})
		}
		kit.NoticeActionButton(c, kit.NoticeActionButtonOpts{
			Palette:       p,
			CardBorder:    tones.CardBorder,
			Key:           "agy-wait-cancel-" + blkKey,
			Label:         tx.CodexBinCancelAction(),
			Variant:       kit.NoticeActionNeutral,
			DisableMotion: disableMotion,
			OnClick: func() {
				a.Host.RunAntigravityAuthRPCForServer(serverID, "provider.auth.cancel", map[string]any{"driver": agentproto.EngineAntigravity}, 10*time.Second)
			},
		})
	}
	card.Children(func() {
		ui.Row(c).FillWidth().Gap(7).AlignItems(ui.Center).MinWidth(0).Children(func() {
			kit.RenderPixelOrbitSpinner(c, 11, t.Dark, p, disableMotion)
			ui.Text(c, msg).FontSize(12).FontWeight(500).TextColor(style.Text).Grow(1).MinWidth(0)
			if !stacked {
				renderActions()
			}
			kit.NoticeCloseButton(c, p, tx.AgentDismissNotice(), tones.Secondary, dismiss)
		})
		if stacked {
			ui.Row(c).FillWidth().MinWidth(0).Gap(6).AlignItems(ui.Center).Justify(ui.End).Wrap().Children(renderActions)
		}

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
