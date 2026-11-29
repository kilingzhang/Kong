package main

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/locales"
	"strconv"
	"strings"
	"time"

	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
)

func (a *app) renderClaudeComposerBanner(
	c *ui.Context, p kit.Palette, tones agentTones, tx locales.Messages,
	blk *UIBlock, serverID string,
) {
	sid := normalizeServerID(serverID)
	st, loaded := a.claudeStatusForServer(sid)
	binSt := a.gwMgr().CurrentExternalCLIBinaryState(agentproto.EngineClaude)
	installed := st.Installed
	if !loaded && sid == localServerID {
		installed = binSt.Installed
		if !a.agent.binExtB.ExtBinaryLoaded[agentproto.EngineClaude] {
			return
		}
	}

	blkKey := "draft"
	if blk != nil && blk.ID != "" {
		blkKey = blk.ID
	}

	if !installed && sid == localServerID {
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
		kit.ApplyPillSurface(banner, c, p, 18, false, a.material == 0)
		banner.Children(func() {
			kit.RenderPillStatusGlyph(c, "claude-signin-glyph-"+blkKey, tone.GlyphKind, tone.IndicatorColor, c.Theme().Dark, p, a.agentMotionDisabled(c))
			ui.Text(c, tx.ClaudeStatusAuthRequired()).FontSize(12.5).FontWeight(500).TextColor(tone.TitleColor).Grow(1).MinWidth(0)
			signBtn := ui.ButtonBase(c.Key("claude-banner-signin-"+blkKey)).Height(24).Padding(0, 10).Radius(12).Center().Shrink(0).
				Background(p.Accent).Label(tx.ClaudeBannerSignInAction())
			signBtn.Children(func() {
				ui.Text(c, tx.ClaudeBannerSignInAction()).FontSize(11.5).FontWeight(500).TextColor(p.AccentOnSolid).SingleLine()
			})
			signBtn.OnClick(func() {
				a.runClaudeRPCForServer(sid, "provider.auth.login", map[string]any{"driver": agentproto.EngineClaude}, 20*time.Second)
			})
			refBtn := ui.ButtonBase(c.Key("claude-banner-refresh-"+blkKey)).Height(24).Padding(0, 10).Radius(12).Center().Shrink(0).
				Background(p.Hover).Border(0.5, p.Border).Label(tx.ClaudeBannerRefreshAction())
			refBtn.Children(func() {
				ui.Text(c, tx.ClaudeBannerRefreshAction()).FontSize(11.5).FontWeight(500).TextColor(p.Text).SingleLine()
			})
			refBtn.OnClick(func() {
				a.refreshClaudeStatusForServerAsync(sid, true)
			})
		})
		return
	}

	if blk != nil {
		pv := a.agent.ensurePaneView(blk.ID)
		effModel, _, _, _ := a.agentResolvePaneTurnOptions(blk, pv)
		if reason := a.agentClaudeSendBlockReason(tx, sid, agentproto.EngineClaude, effModel); reason != "" {
			a.renderAgentNoticeBanner(c, p, "warning", reason)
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

func (a *app) renderClaudeMissingBinaryBanner(c *ui.Context, p kit.Palette, tx locales.Messages, blkKey string, binSt agentproto.ProviderBinaryState) {
	tone := kit.ResolvePillTone("warning", p)
	active := kit.BinaryPhaseActive(binSt.Phase)
	msg := tx.ClaudeStatusMissingBinary()
	if active && strings.TrimSpace(binSt.ProgressLine) != "" {
		msg = msg + " · " + strings.TrimSpace(binSt.ProgressLine)
	}
	banner := ui.Row(c.Key("claude-missing-bin-banner-"+blkKey)).FillWidth().MinHeight(36).Padding(6, 10, 6, 12).Gap(10).AlignItems(ui.Center).MinWidth(0)
	kit.ApplyPillSurface(banner, c, p, 18, false, a.material == 0)
	banner.Children(func() {
		kit.RenderPillStatusGlyph(c, "claude-missing-bin-glyph-"+blkKey, tone.GlyphKind, tone.IndicatorColor, c.Theme().Dark, p, a.agentMotionDisabled(c))
		ui.Text(c, pathfmt.ShortenHomeInText(msg)).FontSize(12.5).FontWeight(500).TextColor(tone.TitleColor).Grow(1).MinWidth(0)
		if !active {
			instBtn := ui.ButtonBase(c.Key("claude-banner-install-"+blkKey)).Height(24).Padding(0, 10).Radius(12).Center().Shrink(0).
				Background(p.Accent).Label(tx.ClaudeBannerInstallAction())
			instBtn.Children(func() {
				ui.Text(c, tx.ClaudeBannerInstallAction()).FontSize(11.5).FontWeight(500).TextColor(p.AccentOnSolid).SingleLine()
			})
			instBtn.OnClick(func() {
				a.gwMgr().InstallExternalCLIBinaryAsync(agentproto.EngineClaude)
			})
		}
	})
}

func (a *app) renderClaudeWaitingAuthBanner(c *ui.Context, p kit.Palette, tx locales.Messages, sid, blkKey string, st agentproto.ClaudeStatus) {
	tone := kit.ResolvePillTone("info", p)
	services := c.Services()
	msg := tx.ClaudeStatusStartingAuth()
	if st.AuthState.Phase == agentproto.ClaudeAuthPhaseWaiting {
		msg = tx.ClaudeStatusWaitingAuth()
	}
	banner := ui.Row(c.Key("claude-wait-auth-banner-"+blkKey)).FillWidth().MinHeight(36).Padding(6, 10, 6, 12).Gap(8).AlignItems(ui.Center).MinWidth(0)
	kit.ApplyPillSurface(banner, c, p, 18, false, a.material == 0)
	banner.Children(func() {
		kit.RenderPillStatusGlyph(c, "claude-wait-auth-glyph-"+blkKey, tone.GlyphKind, tone.IndicatorColor, c.Theme().Dark, p, a.agentMotionDisabled(c))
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
			a.runClaudeRPCForServer(sid, "provider.auth.cancel", map[string]any{"driver": agentproto.EngineClaude}, 10*time.Second)
		})
	})
}

func (a *app) renderClaudeMCPAuthBanners(c *ui.Context, p kit.Palette, tx locales.Messages, sid, blkKey, sessionID string) bool {
	prompts := a.claudeMCPAuthPromptsForSession(sessionID)
	if len(prompts) == 0 {
		return false
	}
	if sv := a.agent.sessions[sessionID]; sv != nil && len(sv.PendingRequests) > 0 {
		if resolveAgentPendingRequestItemFallback(sv, sv.PendingRequests[0]).Kind == agentproto.PendingRequestMcpElicitation {
			return false
		}
	}
	t := c.Theme()
	surf := a.agentSurfaces(t, p)
	tones := a.agentChatTones(t, p)
	services := c.Services()
	for _, mcpPrompt := range prompts {
		prompt := mcpPrompt
		pKey := blkKey + "-" + prompt.serverName
		banner := ui.Row(c.Key("claude-mcp-auth-banner-"+pKey)).FillWidth().MinHeight(38).
			Padding(6, 10, 6, 12).Gap(8).Radius(12).
			Background(surf.PopoverBg).Border(0.75, tones.CardBorder).
			Shadow(0, 2, 10, 0, ui.RGBA(0, 0, 0, .04)).
			AlignItems(ui.Center).MinWidth(0)
		banner.Children(func() {
			kit.AgentMcpIcon.StandardView(c, p.Accent).Shrink(0)
			msg := tx.ClaudeBannerMCPAuthFmt(prompt.serverName)
			if prompt.errMsg != "" {
				msg = msg + " · " + prompt.errMsg
			}
			ui.Text(c, msg).FontSize(12.5).FontWeight(500).TextColor(p.Text).Grow(1).MinWidth(0)
			if prompt.authURL == "" {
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
					a.startClaudeMCPAuthForServer(sid, sessionID, prompt.serverName, services)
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
					a.reconnectClaudeMCPServerForServer(sid, sessionID, prompt.serverName)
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
				openBtn.OnClick(func() { services.OpenURL(prompt.authURL) })

				cbIn := ui.TextInputBase(c.Key("claude-mcp-cb-"+pKey), &prompt.callbackURL).
					Width(190).Height(24).Padding(0, 8).Radius(7).
					FontSize(11.5).TextColor(p.Text).PlaceholderColor(p.Muted).
					Background(p.SurfaceSubtle).Border(0.5, tones.CardBorder).
					Placeholder(tx.ClaudeBannerMCPAuthCallbackPlaceholder()).
					Label(tx.ClaudeBannerMCPAuthFinish())
				submitCB := func() {
					a.submitClaudeMCPOAuthCallbackForServer(sid, sessionID, prompt.serverName, prompt.callbackURL)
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
				delete(a.agent.providerStat.claudeSettings.mcpAuthPrompts, claudeMCPAuthPromptKey(sessionID, prompt.serverName))
				a.invalidateAllWindows()
			})
		})
	}
	return true
}

func (a *app) renderClaudeStaleCompactionBanner(c *ui.Context, p kit.Palette, tx locales.Messages, blkKey, sessionID string, st agentproto.ClaudeStatus) {
	sess, ok := a.agentFindSession(sessionID)
	if !ok || sess.EffectiveEngine() != agentproto.EngineClaude || sess.HasActiveWork() {
		return
	}
	sv := a.agent.sessions[sessionID]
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
	dismissedAt := a.agent.providerStat.claudeSettings.dismissedCompact[sessionID]
	if dismissedAt == sess.UpdatedAt || time.Since(time.UnixMilli(sess.UpdatedAt)) < claudePromptCacheTTL(st) {
		return
	}
	tone := kit.ResolvePillTone("info", p)
	msg := tx.ClaudeBannerStaleCompactFmt(formatClaudeCompactTokenCount(ctxTok))
	banner := ui.Row(c.Key("claude-stale-compact-banner-"+blkKey)).FillWidth().MinHeight(36).Padding(6, 10, 6, 12).Gap(8).AlignItems(ui.Center).MinWidth(0)
	kit.ApplyPillSurface(banner, c, p, 18, false, a.material == 0)
	banner.Children(func() {
		kit.RenderPillStatusGlyph(c, "claude-stale-compact-glyph-"+blkKey, tone.GlyphKind, tone.IndicatorColor, c.Theme().Dark, p, a.agentMotionDisabled(c))
		ui.Text(c, msg).FontSize(12.5).FontWeight(500).TextColor(tone.TitleColor).Grow(1).MinWidth(0)
		cmpBtn := ui.ButtonBase(c.Key("claude-banner-compact-"+blkKey)).Height(24).Padding(0, 10).Radius(12).Center().Shrink(0).
			Background(p.Accent).Label(tx.ClaudeBannerCompactAction())
		cmpBtn.Children(func() {
			ui.Text(c, tx.ClaudeBannerCompactAction()).FontSize(11.5).FontWeight(500).TextColor(p.AccentOnSolid).SingleLine()
		})
		cmpBtn.OnClick(func() {
			if a.agent.providerStat.claudeSettings.dismissedCompact == nil {
				a.agent.providerStat.claudeSettings.dismissedCompact = make(map[string]int64)
			}
			a.agent.providerStat.claudeSettings.dismissedCompact[sessionID] = sess.UpdatedAt
			a.agentCompactSession(sessionID)
		})
		keepBtn := ui.ButtonBase(c.Key("claude-banner-keep-"+blkKey)).Height(24).Padding(0, 10).Radius(12).Center().Shrink(0).
			Background(p.Hover).Border(0.5, p.Border).Label(tx.ClaudeBannerKeepAction())
		keepBtn.Children(func() {
			ui.Text(c, tx.ClaudeBannerKeepAction()).FontSize(11.5).FontWeight(500).TextColor(p.Text).SingleLine()
		})
		keepBtn.OnClick(func() {
			if a.agent.providerStat.claudeSettings.dismissedCompact == nil {
				a.agent.providerStat.claudeSettings.dismissedCompact = make(map[string]int64)
			}
			a.agent.providerStat.claudeSettings.dismissedCompact[sessionID] = sess.UpdatedAt
			a.invalidateAllWindows()
		})
	})
}

func (a *app) syncClaudeSettingsForm(previewSID string) (agentproto.ClaudeStatus, bool, *claudeSettingsFormState, bool, bool, *claudeStatusQuery) {
	st, loaded := a.claudeStatusForServer(previewSID)
	form := a.claudeFormForServer(previewSID)

	if !form.inited || !claudeConfigEqual(form.lastSynced, st.Config) {
		form.inited = true
		form.lastSynced = st.Config
		form.activeInstanceID = strings.TrimSpace(st.Config.ActiveInstanceID)
		if form.activeInstanceID == "" {
			form.activeInstanceID = agentproto.DefaultClaudeInstanceID
		}
		form.configDir = st.Config.ConfigDir
		if st.Config.AutoCompactWindow > 0 {
			form.autoCompactStr = strconv.FormatInt(st.Config.AutoCompactWindow, 10)
		} else {
			form.autoCompactStr = ""
		}
		form.defaultEffort = strings.TrimSpace(st.Config.DefaultEffort)
		form.idleCompactMode = st.Config.IdleCompactionMode
		if form.idleCompactMode == "" {
			form.idleCompactMode = agentproto.ClaudeIdleCompactionReturn
		}
		form.launchArgs = st.Config.LaunchArgs
		form.customModels = strings.Join(st.Config.CustomModels, ", ")
		form.envText = formatClaudeEnvText(st.Config.Env)
	}

	hasControlBackend := a.gwMgr().HasControlBackendFor(previewSID)
	query := form.statusQuery
	if !query.matches(a.gwMgr().ServerGenFor(previewSID), false) {
		query = nil
	}
	if hasControlBackend && !loaded && query == nil {
		a.refreshClaudeStatusForServerAsync(previewSID, false)
		query = form.statusQuery
	}
	busy := form.busy || (query != nil && query.err == nil)
	return st, loaded, form, hasControlBackend, busy, query
}

type claudeAccountSectionProps struct {
	p                 kit.Palette
	tx                locales.Messages
	previewSID        string
	form              *claudeSettingsFormState
	busy              bool
	hasControlBackend bool
}

func claudeInstanceSelectOptions(tx locales.Messages, st agentproto.ClaudeStatus) []kit.SelectOption {
	opts := make([]kit.SelectOption, 0, max(1, len(st.Config.Instances)))
	if len(st.Config.Instances) == 0 {
		return append(opts, kit.SelectOption{
			Value: agentproto.DefaultClaudeInstanceID,
			Label: tx.ClaudeAccountProfileDefaultName(),
		})
	}
	for _, inst := range st.Config.Instances {
		label := strings.TrimSpace(inst.Name)
		if label == "" || (inst.ID == agentproto.DefaultClaudeInstanceID && strings.EqualFold(label, "Default")) {
			label = tx.ClaudeAccountProfileDefaultName()
		}
		opts = append(opts, kit.SelectOption{Value: inst.ID, Label: label})
	}
	return opts
}

func claudeAccountStatusSummary(tx locales.Messages, st agentproto.ClaudeStatus, loaded bool) string {
	if !st.Installed {
		if loaded {
			return tx.ClaudeStatusMissingBinary()
		}
		return tx.ClaudeAccountStatusUnknown()
	}
	switch st.AuthStatus {
	case agentproto.ClaudeAuthStatusAuthenticated:
		parts := []string{tx.ClaudeAccountStatusSignedIn()}
		if st.Account.AccountLabel != "" {
			parts = append(parts, st.Account.AccountLabel)
		}
		if st.PlanLabel != "" {
			parts = append(parts, st.PlanLabel)
		}
		if st.APIProvider != "" && st.APIProvider != "firstParty" {
			parts = append(parts, tx.ClaudeAccountProviderMetaFmt(st.APIProvider))
		}
		if st.CustomEndpoint != "" {
			parts = append(parts, tx.ClaudeAccountEndpointMetaFmt(st.CustomEndpoint))
		}
		if st.TokenSource != "" && st.TokenSource != "none" {
			parts = append(parts, tx.ClaudeAccountTokenSourceMetaFmt(st.TokenSource))
		}
		if len(st.Models) > 0 {
			parts = append(parts, tx.ClaudeAccountModelsFmt(strconv.Itoa(len(st.Models))))
		}
		return strings.Join(parts, " · ")
	case agentproto.ClaudeAuthStatusUnauthenticated:
		return tx.ClaudeAccountStatusSignedOut()
	default:
		return tx.ClaudeAccountStatusUnknown()
	}
}

func (a *app) renderClaudeAddInstanceRow(c *ui.Context, props claudeAccountSectionProps) {
	p, tx, form := props.p, props.tx, props.form
	t := c.Theme()
	kit.SettingsRule(c, p)
	createInstance := func() {
		name := strings.TrimSpace(form.newInstanceName)
		dir := strings.TrimSpace(form.newInstanceDir)
		if name == "" && dir == "" {
			return
		}
		form.addingInstance = false
		form.newInstanceName = ""
		form.newInstanceDir = ""
		a.runClaudeRPCForServer(props.previewSID, "provider.instances.upsert", map[string]any{
			"driver":   agentproto.EngineClaude,
			"instance": agentproto.ClaudeAccountInstance{Name: name, ConfigDir: dir},
		}, 25*time.Second)
	}
	ui.Row(c).Padding(8, 0).Gap(6).AlignItems(ui.Center).Children(func() {
		nameIn := ui.TextInputBase(c.Key("claude-settings-instance-new-name"), &form.newInstanceName).
			Width(180).Height(28).Padding(0, 8).Radius(7).
			FontSize(12).TextColor(p.Text).PlaceholderColor(p.Muted).
			Background(p.SurfaceSubtle).Border(0.5, p.Border).
			Placeholder(tx.ClaudeAccountProfileNamePlaceholder()).
			Label(tx.ClaudeAccountProfileNamePlaceholder())
		nameIn.OnSubmit(createInstance)

		dirIn := ui.TextInputBase(c.Key("claude-settings-instance-new-dir"), &form.newInstanceDir).
			Grow(1).MinWidth(160).Height(28).Padding(0, 8).Radius(7).
			FontSize(12).TextColor(p.Text).PlaceholderColor(p.Muted).
			Background(p.SurfaceSubtle).Border(0.5, p.Border).
			Placeholder(tx.ClaudeAccountProfileDirPlaceholder()).
			Label(tx.ClaudeAccountProfileDirPlaceholder())
		dirIn.OnSubmit(createInstance)

		createBtn := ui.ButtonBase(c.Key("claude-settings-instance-create")).
			Height(28).Padding(0, 10).Radius(7).Center().
			Background(p.Accent).
			Disabled(props.busy || !props.hasControlBackend || (strings.TrimSpace(form.newInstanceName) == "" && strings.TrimSpace(form.newInstanceDir) == "")).
			Label(tx.ClaudeAccountProfileCreateAction())
		createBtn.Children(func() {
			ui.Text(c, tx.ClaudeAccountProfileCreateAction()).FontSize(12).FontWeight(500).TextColor(p.AccentOnSolid).SingleLine()
		})
		createBtn.OnClick(createInstance)

		cancelBtn := ui.ButtonBase(c.Key("claude-settings-instance-cancel")).
			Height(28).Padding(0, 10).Radius(7).Center().
			Background(t.Text.Alpha(0.06)).Border(0.5, p.Border).
			Label(tx.ClaudeAccountProfileCancelAction())
		cancelBtn.Children(func() {
			ui.Text(c, tx.ClaudeAccountProfileCancelAction()).FontSize(12).FontWeight(500).TextColor(p.Text).SingleLine()
		})
		cancelBtn.OnClick(func() {
			form.addingInstance = false
			a.invalidateAllWindows()
		})
	})
}

func (a *app) renderClaudeAccountStatusRow(c *ui.Context, props claudeAccountSectionProps, st agentproto.ClaudeStatus, loaded bool, query *claudeStatusQuery) {
	p, tx := props.p, props.tx
	t := c.Theme()
	statusSummary := claudeAccountStatusSummary(tx, st, loaded)
	kit.SettingsRow(c, p, tx.ClaudeAccountStatusTitle(), statusSummary, func() {
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			if st.Installed && st.AuthStatus != agentproto.ClaudeAuthStatusAuthenticated {
				signBtn := ui.ButtonBase(c.Key("claude-settings-signin")).
					Height(28).Padding(0, 10).Radius(7).Center().
					Background(p.Accent).Disabled(props.busy || !props.hasControlBackend).
					Label(tx.ClaudeBannerSignInAction())
				signBtn.Children(func() {
					ui.Text(c, tx.ClaudeBannerSignInAction()).FontSize(12).FontWeight(500).TextColor(p.AccentOnSolid).SingleLine()
				})
				signBtn.OnClick(func() {
					a.runClaudeRPCForServer(props.previewSID, "provider.auth.login", map[string]any{"driver": agentproto.EngineClaude}, 20*time.Second)
				})
			}
			retryInitial := !loaded && query != nil && query.err != nil
			if st.Installed || retryInitial {
				refBtn := ui.ButtonBase(c.Key("claude-settings-refresh")).
					Height(28).Padding(0, 10).Radius(7).Center().
					Background(t.Text.Alpha(0.06)).Border(0.5, p.Border).
					Disabled(props.busy || !props.hasControlBackend).
					Label(tx.ClaudeAccountRefreshAction())
				refBtn.Children(func() {
					ui.Text(c, tx.ClaudeAccountRefreshAction()).FontSize(12).FontWeight(500).TextColor(p.Text).SingleLine()
				})
				refBtn.OnClick(func() {
					if retryInitial {
						a.refreshClaudeStatusForServerAsync(props.previewSID, true)
						return
					}
					a.runClaudeRPCForServer(props.previewSID, "provider.refresh", map[string]any{"driver": agentproto.EngineClaude, "refresh_models": true}, 25*time.Second)
				})
			}
			if st.Installed && st.AuthStatus == agentproto.ClaudeAuthStatusAuthenticated && st.CustomEndpoint == "" && (st.APIProvider == "" || st.APIProvider == "firstParty") {
				outBtn := ui.ButtonBase(c.Key("claude-settings-signout")).
					Height(28).Padding(0, 10).Radius(7).Center().
					Background(t.Text.Alpha(0.06)).Border(0.5, p.Border).
					Disabled(props.busy || !props.hasControlBackend).
					Label(tx.ClaudeAccountSignOutAction())
				outBtn.Children(func() {
					ui.Text(c, tx.ClaudeAccountSignOutAction()).FontSize(12).FontWeight(500).TextColor(p.Danger).SingleLine()
				})
				outBtn.OnClick(func() {
					a.runClaudeRPCForServer(props.previewSID, "provider.auth.logout", map[string]any{"driver": agentproto.EngineClaude}, 20*time.Second)
				})
			}
		})
	})
}

func (a *app) claudeAccountMainSection(c *ui.Context, p kit.Palette, card ui.Color) {
	tx := a.tx(c)
	t := c.Theme()
	previewSID := a.settingsPreviewServerID()
	st, loaded, form, hasControlBackend, busy, query := a.syncClaudeSettingsForm(previewSID)
	props := claudeAccountSectionProps{
		p: p, tx: tx, previewSID: previewSID, form: form,
		busy: busy, hasControlBackend: hasControlBackend,
	}
	instanceOpts := claudeInstanceSelectOptions(tx, st)
	activeInstID := strings.TrimSpace(form.activeInstanceID)
	if activeInstID == "" {
		activeInstID = agentproto.DefaultClaudeInstanceID
	}

	kit.SettingsHeading(c, p, tx.ClaudeAccountHeading())
	kit.SettingsCard(c, card, func() {
		kit.SettingsRow(c, p, tx.ClaudeAccountProfileTitle(), tx.ClaudeAccountProfileDesc(), func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				kit.SettingsSelect(c.Key("claude-settings-instance"), &form.activeInstanceID, instanceOpts).
					MinWidth(160).Label(tx.ClaudeAccountProfileTitle()).
					Disabled(busy || !hasControlBackend).
					OnChange(func() {
						a.runClaudeRPCForServer(previewSID, "provider.instances.select", map[string]any{
							"driver": agentproto.EngineClaude,
							"id":     form.activeInstanceID,
						}, 25*time.Second)
					})
				addBtn := ui.ButtonBase(c.Key("claude-settings-instance-add")).
					Height(28).Padding(0, 10).Radius(7).Center().
					Background(t.Text.Alpha(0.06)).Border(0.5, p.Border).
					Disabled(busy || !hasControlBackend).
					Label(tx.ClaudeAccountProfileAddAction())
				addBtn.Children(func() {
					ui.Text(c, tx.ClaudeAccountProfileAddAction()).FontSize(12).FontWeight(500).TextColor(p.Text).SingleLine()
				})
				addBtn.OnClick(func() {
					form.addingInstance = !form.addingInstance
					a.invalidateAllWindows()
				})
				if activeInstID != agentproto.DefaultClaudeInstanceID {
					remBtn := ui.ButtonBase(c.Key("claude-settings-instance-remove")).
						Height(28).Padding(0, 10).Radius(7).Center().
						Background(t.Text.Alpha(0.06)).Border(0.5, p.Border).
						Disabled(busy || !hasControlBackend).
						Label(tx.ClaudeAccountProfileRemoveAction())
					remBtn.Children(func() {
						ui.Text(c, tx.ClaudeAccountProfileRemoveAction()).FontSize(12).FontWeight(500).TextColor(p.Danger).SingleLine()
					})
					remBtn.OnClick(func() {
						a.runClaudeRPCForServer(previewSID, "provider.instances.remove", map[string]any{
							"driver": agentproto.EngineClaude,
							"id":     activeInstID,
						}, 25*time.Second)
					})
				}
			})
		})

		if form.addingInstance {
			a.renderClaudeAddInstanceRow(c, props)
		}

		kit.SettingsRule(c, p)
		a.renderClaudeAccountStatusRow(c, props, st, loaded, query)

		if msg := strings.TrimSpace(st.VersionUpgradeMessage); msg != "" {
			kit.SettingsRule(c, p)
			ui.Row(c.Key("claude-settings-upgrade-advisory")).FillWidth().Padding(8, 10).Margin(8, 0, 8, 0).Radius(8).
				Background(p.WarningContainer).Border(0.5, p.Warning.Alpha(0.35)).Children(func() {
				ui.Text(c, msg).FontSize(12).TextColor(p.WarningOnContainer).Grow(1).MinWidth(0).Selectable()
			})
		} else if len(st.UpdateRequiredModels) > 0 {
			names := make([]string, 0, len(st.UpdateRequiredModels))
			for _, um := range st.UpdateRequiredModels {
				if lbl := strings.TrimSpace(um.Name); lbl != "" {
					names = append(names, lbl)
				} else if um.Slug != "" {
					names = append(names, um.Slug)
				}
			}
			if len(names) > 0 {
				kit.SettingsRule(c, p)
				ui.Row(c.Key("claude-settings-update-models-advisory")).FillWidth().Padding(8, 10).Margin(8, 0, 8, 0).Radius(8).
					Background(p.WarningContainer).Border(0.5, p.Warning.Alpha(0.35)).Children(func() {
					ui.Text(c, tx.ClaudeAccountUpdateRequiredFmt(strings.Join(names, ", "))).FontSize(12).TextColor(p.WarningOnContainer).Grow(1).MinWidth(0).Selectable()
				})
			}
		}

		feedback := form.feedbackErr
		if feedback == "" && query != nil && query.err != nil && !loaded {
			feedback = query.err.Error()
		}
		if feedback != "" {
			kit.SettingsRule(c, p)
			ui.Row(c).Padding(8, 0).Children(func() {
				ui.Text(c, pathfmt.ShortenHomeInText(feedback)).FontSize(12).TextColor(p.Danger).Selectable()
			})
		}
	})
}

func (a *app) claudeAccountAdvancedSection(c *ui.Context, p kit.Palette, card ui.Color) {
	tx := a.tx(c)
	previewSID := a.settingsPreviewServerID()
	st, _, form, hasControlBackend, busy, _ := a.syncClaudeSettingsForm(previewSID)
	runTargetClaude := func(method string, payload any, timeout time.Duration, _ bool) {
		a.runClaudeRPCForServer(previewSID, method, payload, timeout)
	}
	saveCfg := func() {
		next := st.Config
		next.ConfigDir = strings.TrimSpace(form.configDir)
		next.IdleCompactionMode = strings.TrimSpace(form.idleCompactMode)
		next.LaunchArgs = strings.TrimSpace(form.launchArgs)
		next.CustomModels = parseClaudeCustomModelsText(form.customModels)
		next.Env = parseClaudeEnvText(form.envText)
		if rawWin := strings.TrimSpace(form.autoCompactStr); rawWin != "" {
			if n, err := strconv.ParseInt(rawWin, 10, 64); err == nil && n > 0 {
				next.AutoCompactWindow = n
			}
		} else {
			next.AutoCompactWindow = 0
		}
		runTargetClaude("provider.configure", map[string]any{
			"driver": agentproto.EngineClaude,
			"config": next,
		}, 25*time.Second, true)
	}

	kit.SettingsHeading(c, p, tx.SettingsAdvancedOptions())
	kit.SettingsCard(c, card, func() {
		kit.SettingsRow(c, p, tx.ClaudeAccountConfigDirTitle(), tx.ClaudeAccountConfigDirDesc(), func() {
			kit.SettingsTextField(c, "claude-settings-config-dir", &form.configDir,
				tx.ClaudeAccountConfigDirTitle(), tx.ClaudeAccountConfigDirPlaceholder(), 220).
				OnSubmit(saveCfg)
		})

		kit.SettingsRule(c, p)
		idleOpts := []kit.SelectOption{
			{Value: agentproto.ClaudeIdleCompactionReturn, Label: tx.ClaudeAccountIdleCompactReturn()},
			{Value: agentproto.ClaudeIdleCompactionBeforeExpiry, Label: tx.ClaudeAccountIdleCompactBeforeExpiry()},
			{Value: agentproto.ClaudeIdleCompactionAfterIdle, Label: tx.ClaudeAccountIdleCompactAfterIdle()},
			{Value: agentproto.ClaudeIdleCompactionNever, Label: tx.ClaudeAccountIdleCompactNever()},
		}
		kit.SettingsRow(c, p, tx.ClaudeAccountIdleCompactTitle(), tx.ClaudeAccountIdleCompactDesc(), func() {
			kit.SettingsSelect(c.Key("claude-settings-idle-compact"), &form.idleCompactMode, idleOpts).
				Width(220).Label(tx.ClaudeAccountIdleCompactTitle()).
				Disabled(busy || !hasControlBackend).
				OnChange(saveCfg)
		})

		kit.SettingsRule(c, p)
		kit.SettingsRow(c, p, tx.ClaudeAccountAutoCompactTitle(), tx.ClaudeAccountAutoCompactDesc(), func() {
			kit.SettingsTextField(c, "claude-settings-auto-compact", &form.autoCompactStr,
				tx.ClaudeAccountAutoCompactTitle(), tx.ClaudeAccountAutoCompactPlaceholder(), 220).
				OnSubmit(saveCfg)
		})

		kit.SettingsRule(c, p)
		kit.SettingsRow(c, p, tx.ClaudeAccountLaunchArgsTitle(), tx.ClaudeAccountLaunchArgsDesc(), func() {
			kit.SettingsTextField(c, "claude-settings-launch-args", &form.launchArgs,
				tx.ClaudeAccountLaunchArgsTitle(), tx.ClaudeAccountLaunchArgsPlaceholder(), 220).
				OnSubmit(saveCfg)
		})

		kit.SettingsRule(c, p)
		kit.SettingsRow(c, p, tx.ClaudeAccountCustomModelsTitle(), tx.ClaudeAccountCustomModelsDesc(), func() {
			kit.SettingsTextField(c, "claude-settings-custom-models", &form.customModels,
				tx.ClaudeAccountCustomModelsTitle(), tx.ClaudeAccountCustomModelsPlaceholder(), 220).
				OnSubmit(saveCfg)
		})

		kit.SettingsRule(c, p)
		kit.SettingsRow(c, p, tx.ClaudeAccountEnvTitle(), tx.ClaudeAccountEnvDesc(), func() {
			kit.SettingsTextField(c, "claude-settings-env", &form.envText,
				tx.ClaudeAccountEnvTitle(), tx.ClaudeAccountEnvPlaceholder(), 220).
				OnSubmit(saveCfg)
		})

		kit.SettingsRule(c, p)
		ui.Row(c).FillWidth().Padding(9, 0).Justify(ui.End).Children(func() {
			kit.SettingsPrimaryButton(c, "claude-settings-advanced-save", p, tx.ClaudeAccountSaveAction()).
				Disabled(busy || !hasControlBackend).
				OnClick(saveCfg)
		})
	})
}
