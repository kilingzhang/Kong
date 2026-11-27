package main

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/agentsvc"
	"kong/locales"
	"strconv"
	"strings"
	"time"
)

func (a *app) renderClaudeComposerBanner(
	c *ui.Context, p uiPalette, tones agentTones, tx locales.Messages,
	blk *UIBlock, serverID string,
) {
	sid := normalizeServerID(serverID)
	st, loaded := a.claudeStatusForServer(sid)
	binSt := a.currentExternalCLIBinaryState(agentsvc.EngineClaude)
	installed := st.Installed
	if !loaded && sid == localServerID {
		installed = binSt.Installed
		if !a.agent.binExtB.extBinaryLoaded[agentsvc.EngineClaude] {
			return
		}
	}

	blkKey := "draft"
	if blk != nil && blk.ID != "" {
		blkKey = blk.ID
	}

	if !installed && sid == localServerID {
		tone := resolvePillTone("warning", p)
		active := codexBinaryPhaseActive(binSt.Phase)
		msg := tx.ClaudeStatusMissingBinary()
		if active && strings.TrimSpace(binSt.ProgressLine) != "" {
			msg = msg + " · " + strings.TrimSpace(binSt.ProgressLine)
		}
		banner := ui.Row(c.Key("claude-missing-bin-banner-"+blkKey)).FillWidth().MinHeight(36).Padding(6, 10, 6, 12).Gap(10).AlignItems(ui.Center).MinWidth(0)
		a.applyPillSurface(banner, c, p, 18, false)
		banner.Children(func() {
			renderPillStatusGlyph(c, "claude-missing-bin-glyph-"+blkKey, tone.glyphKind, tone.indicatorColor, c.Theme().Dark, p, a.pillMotionDisabled(c))
			ui.Text(c, displayHomeText(msg)).FontSize(12.5).FontWeight(500).TextColor(tone.titleColor).Grow(1).MinWidth(0)
			if !active {
				instBtn := ui.ButtonBase(c.Key("claude-banner-install-"+blkKey)).Height(24).Padding(0, 10).Radius(12).Center().Shrink(0).
					Background(p.Accent).Label(tx.ClaudeBannerInstallAction())
				instBtn.Children(func() {
					ui.Text(c, tx.ClaudeBannerInstallAction()).FontSize(11.5).FontWeight(500).TextColor(p.AccentOnSolid).SingleLine()
				})
				instBtn.OnClick(func() {
					a.installExternalCLIBinaryAsync(agentsvc.EngineClaude)
				})
			}
		})
		return
	}

	if !loaded {
		return
	}

	phase := st.AuthState.Phase
	if phase == agentsvc.ClaudeAuthPhaseStarting || phase == agentsvc.ClaudeAuthPhaseWaiting {
		tone := resolvePillTone("info", p)
		services := c.Services()
		msg := tx.ClaudeStatusStartingAuth()
		if phase == agentsvc.ClaudeAuthPhaseWaiting {
			msg = tx.ClaudeStatusWaitingAuth()
		}
		banner := ui.Row(c.Key("claude-wait-auth-banner-"+blkKey)).FillWidth().MinHeight(36).Padding(6, 10, 6, 12).Gap(8).AlignItems(ui.Center).MinWidth(0)
		a.applyPillSurface(banner, c, p, 18, false)
		banner.Children(func() {
			renderPillStatusGlyph(c, "claude-wait-auth-glyph-"+blkKey, tone.glyphKind, tone.indicatorColor, c.Theme().Dark, p, a.pillMotionDisabled(c))
			ui.Text(c, msg).FontSize(12.5).FontWeight(500).TextColor(tone.titleColor).Grow(1).MinWidth(0)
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
				a.runClaudeRPCForServer(sid, "provider.auth.cancel", map[string]any{"driver": agentsvc.EngineClaude}, 10*time.Second)
			})
		})
		return
	}

	if st.AuthStatus == agentsvc.ClaudeAuthStatusUnauthenticated {
		tone := resolvePillTone("warning", p)
		banner := ui.Row(c.Key("claude-signin-banner-"+blkKey)).FillWidth().MinHeight(36).Padding(6, 10, 6, 12).Gap(8).AlignItems(ui.Center).MinWidth(0)
		a.applyPillSurface(banner, c, p, 18, false)
		banner.Children(func() {
			renderPillStatusGlyph(c, "claude-signin-glyph-"+blkKey, tone.glyphKind, tone.indicatorColor, c.Theme().Dark, p, a.pillMotionDisabled(c))
			ui.Text(c, tx.ClaudeStatusAuthRequired()).FontSize(12.5).FontWeight(500).TextColor(tone.titleColor).Grow(1).MinWidth(0)
			signBtn := ui.ButtonBase(c.Key("claude-banner-signin-"+blkKey)).Height(24).Padding(0, 10).Radius(12).Center().Shrink(0).
				Background(p.Accent).Label(tx.ClaudeBannerSignInAction())
			signBtn.Children(func() {
				ui.Text(c, tx.ClaudeBannerSignInAction()).FontSize(11.5).FontWeight(500).TextColor(p.AccentOnSolid).SingleLine()
			})
			signBtn.OnClick(func() {
				a.runClaudeRPCForServer(sid, "provider.auth.login", map[string]any{"driver": agentsvc.EngineClaude}, 20*time.Second)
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
		if reason := a.agentClaudeSendBlockReason(tx, sid, agentsvc.EngineClaude, effModel); reason != "" {
			a.renderAgentNoticeBanner(c, p, "warning", reason)
			return
		}
		// External MCP server OAuth banners (keyed per session+server so concurrent servers never collide).
		if blk.SessionID != "" {
			prompts := a.claudeMCPAuthPromptsForSession(blk.SessionID)
			if len(prompts) > 0 {
				for _, mcpPrompt := range prompts {
					prompt := mcpPrompt
					pKey := blkKey + "-" + prompt.serverName
					tone := resolvePillTone("info", p)
					services := c.Services()
					banner := ui.Row(c.Key("claude-mcp-auth-banner-"+pKey)).FillWidth().MinHeight(36).Padding(6, 10, 6, 12).Gap(8).AlignItems(ui.Center).MinWidth(0)
					a.applyPillSurface(banner, c, p, 18, false)
					banner.Children(func() {
						renderPillStatusGlyph(c, "claude-mcp-auth-glyph-"+pKey, tone.glyphKind, tone.indicatorColor, c.Theme().Dark, p, a.pillMotionDisabled(c))
						msg := tx.ClaudeBannerMCPAuthFmt(prompt.serverName)
						if prompt.errMsg != "" {
							msg = msg + " · " + prompt.errMsg
						}
						ui.Text(c, msg).FontSize(12.5).FontWeight(500).TextColor(tone.titleColor).Grow(1).MinWidth(0)
						if prompt.authURL == "" {
							signBtn := ui.ButtonBase(c.Key("claude-mcp-signin-"+pKey)).Height(24).Padding(0, 10).Radius(12).Center().Shrink(0).
								Background(p.Accent).Disabled(prompt.busy).Label(tx.ClaudeBannerMCPAuthSignIn())
							signBtn.Children(func() {
								ui.Text(c, tx.ClaudeBannerMCPAuthSignIn()).FontSize(11.5).FontWeight(500).TextColor(p.AccentOnSolid).SingleLine()
							})
							signBtn.OnClick(func() {
								a.startClaudeMCPAuthForServer(sid, blk.SessionID, prompt.serverName, services)
							})

							recBtn := ui.ButtonBase(c.Key("claude-mcp-reconnect-"+pKey)).Height(24).Padding(0, 10).Radius(12).Center().Shrink(0).
								Background(p.Hover).Border(0.5, p.Border).Disabled(prompt.busy).Label(tx.ClaudeBannerMCPReconnectAction())
							recBtn.Children(func() {
								ui.Text(c, tx.ClaudeBannerMCPReconnectAction()).FontSize(11.5).FontWeight(500).TextColor(p.Text).SingleLine()
							})
							recBtn.OnClick(func() {
								a.reconnectClaudeMCPServerForServer(sid, blk.SessionID, prompt.serverName)
							})
						} else {
							openBtn := ui.ButtonBase(c.Key("claude-mcp-open-"+pKey)).Height(24).Padding(0, 10).Radius(12).Center().Shrink(0).
								Background(p.Hover).Border(0.5, p.Border).Label(tx.AgyBannerOpenLinkAction())
							openBtn.Children(func() {
								ui.Text(c, tx.AgyBannerOpenLinkAction()).FontSize(11.5).FontWeight(500).TextColor(p.Text).SingleLine()
							})
							openBtn.OnClick(func() { services.OpenURL(prompt.authURL) })

							cbIn := ui.TextInputBase(c.Key("claude-mcp-cb-"+pKey), &prompt.callbackURL).
								Width(180).Height(24).Padding(0, 8).Radius(12).
								FontSize(11.5).TextColor(p.Text).PlaceholderColor(p.Muted).
								Background(p.SurfaceSubtle).Border(0.5, p.Border).
								Placeholder(tx.ClaudeBannerMCPAuthCallbackPlaceholder()).
								Label(tx.ClaudeBannerMCPAuthFinish())
							submitCB := func() {
								a.submitClaudeMCPOAuthCallbackForServer(sid, blk.SessionID, prompt.serverName, prompt.callbackURL)
							}
							cbIn.OnSubmit(submitCB)

							finBtn := ui.ButtonBase(c.Key("claude-mcp-finish-"+pKey)).Height(24).Padding(0, 10).Radius(12).Center().Shrink(0).
								Background(p.Accent).Disabled(prompt.busy || strings.TrimSpace(prompt.callbackURL) == "").Label(tx.ClaudeBannerMCPAuthFinish())
							finBtn.Children(func() {
								ui.Text(c, tx.ClaudeBannerMCPAuthFinish()).FontSize(11.5).FontWeight(500).TextColor(p.AccentOnSolid).SingleLine()
							})
							finBtn.OnClick(submitCB)
						}
						disBtn := ui.ButtonBase(c.Key("claude-mcp-dismiss-"+pKey)).Height(24).Padding(0, 10).Radius(12).Center().Shrink(0).
							Background(p.Hover).Border(0.5, p.Border).Label(tx.ClaudeBannerDismissAction())
						disBtn.Children(func() {
							ui.Text(c, tx.ClaudeBannerDismissAction()).FontSize(11.5).FontWeight(500).TextColor(p.Text).SingleLine()
						})
						disBtn.OnClick(func() {
							delete(a.agent.providerStat.claudeSettings.mcpAuthPrompts, claudeMCPAuthPromptKey(blk.SessionID, prompt.serverName))
							a.invalidateAllWindows()
						})
					})
				}
				return
			}
		}
		// Stale >200K prompt-cache compaction banner (aligns with T3 Code claudeCompaction.ts).
		if blk.SessionID != "" && st.Config.IdleCompactionMode != agentsvc.ClaudeIdleCompactionNever {
			if sess, ok := a.agentFindSession(blk.SessionID); ok && sess.EffectiveEngine() == agentsvc.EngineClaude && !sess.HasActiveWork() {
				sv := a.agent.sessions[blk.SessionID]
				var ctxTok int64
				if sv != nil && sv.tokenUsage != nil {
					ctxTok = sv.tokenUsage.LastInputTokens
					if ctxTok <= 0 {
						ctxTok = sv.tokenUsage.InputTokens
					}
				}
				if ctxTok >= agentsvc.ClaudeCompactionSuggestionMinTokens && sess.UpdatedAt > 0 {
					dismissedAt := a.agent.providerStat.claudeSettings.dismissedCompact[blk.SessionID]
					age := time.Since(time.UnixMilli(sess.UpdatedAt))
					if dismissedAt != sess.UpdatedAt && age >= claudePromptCacheTTL(st) {
						tone := resolvePillTone("info", p)
						msg := tx.ClaudeBannerStaleCompactFmt(formatClaudeCompactTokenCount(ctxTok))
						banner := ui.Row(c.Key("claude-stale-compact-banner-"+blkKey)).FillWidth().MinHeight(36).Padding(6, 10, 6, 12).Gap(8).AlignItems(ui.Center).MinWidth(0)
						a.applyPillSurface(banner, c, p, 18, false)
						banner.Children(func() {
							renderPillStatusGlyph(c, "claude-stale-compact-glyph-"+blkKey, tone.glyphKind, tone.indicatorColor, c.Theme().Dark, p, a.pillMotionDisabled(c))
							ui.Text(c, msg).FontSize(12.5).FontWeight(500).TextColor(tone.titleColor).Grow(1).MinWidth(0)
							cmpBtn := ui.ButtonBase(c.Key("claude-banner-compact-"+blkKey)).Height(24).Padding(0, 10).Radius(12).Center().Shrink(0).
								Background(p.Accent).Label(tx.ClaudeBannerCompactAction())
							cmpBtn.Children(func() {
								ui.Text(c, tx.ClaudeBannerCompactAction()).FontSize(11.5).FontWeight(500).TextColor(p.AccentOnSolid).SingleLine()
							})
							cmpBtn.OnClick(func() {
								if a.agent.providerStat.claudeSettings.dismissedCompact == nil {
									a.agent.providerStat.claudeSettings.dismissedCompact = make(map[string]int64)
								}
								a.agent.providerStat.claudeSettings.dismissedCompact[blk.SessionID] = sess.UpdatedAt
								a.agentCompactSession(blk.SessionID)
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
								a.agent.providerStat.claudeSettings.dismissedCompact[blk.SessionID] = sess.UpdatedAt
								a.invalidateAllWindows()
							})
						})
					}
				}
			}
		}
	}
	_ = tones
}

func (a *app) syncClaudeSettingsForm(previewSID string) (agentsvc.ClaudeStatus, bool, *claudeSettingsFormState, bool, bool, *claudeStatusQuery) {
	st, loaded := a.claudeStatusForServer(previewSID)
	form := a.claudeFormForServer(previewSID)

	if !form.inited || !claudeConfigEqual(form.lastSynced, st.Config) {
		form.inited = true
		form.lastSynced = st.Config
		form.activeInstanceID = strings.TrimSpace(st.Config.ActiveInstanceID)
		if form.activeInstanceID == "" {
			form.activeInstanceID = agentsvc.DefaultClaudeInstanceID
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
			form.idleCompactMode = agentsvc.ClaudeIdleCompactionReturn
		}
		form.launchArgs = st.Config.LaunchArgs
		form.customModels = strings.Join(st.Config.CustomModels, ", ")
		form.envText = formatClaudeEnvText(st.Config.Env)
	}

	hasControlBackend := a.hasControlBackendFor(previewSID)
	query := form.statusQuery
	if !query.matches(a.serverGenFor(previewSID), false) {
		query = nil
	}
	if hasControlBackend && !loaded && query == nil {
		a.refreshClaudeStatusForServerAsync(previewSID, false)
		query = form.statusQuery
	}
	busy := form.busy || (query != nil && query.err == nil)
	return st, loaded, form, hasControlBackend, busy, query
}

func (a *app) claudeAccountMainSection(c *ui.Context, p uiPalette, card ui.Color) {
	tx := a.tx(c)
	t := c.Theme()
	previewSID := a.settingsPreviewServerID()
	st, loaded, form, hasControlBackend, busy, query := a.syncClaudeSettingsForm(previewSID)
	runTargetClaude := func(method string, payload any, timeout time.Duration, _ bool) {
		a.runClaudeRPCForServer(previewSID, method, payload, timeout)
	}

	instanceOpts := make([]selectOption, 0, max(1, len(st.Config.Instances)))
	if len(st.Config.Instances) == 0 {
		instanceOpts = append(instanceOpts, selectOption{
			Value: agentsvc.DefaultClaudeInstanceID,
			Label: tx.ClaudeAccountProfileDefaultName(),
		})
	} else {
		for _, inst := range st.Config.Instances {
			label := strings.TrimSpace(inst.Name)
			if label == "" || (inst.ID == agentsvc.DefaultClaudeInstanceID && strings.EqualFold(label, "Default")) {
				label = tx.ClaudeAccountProfileDefaultName()
			}
			instanceOpts = append(instanceOpts, selectOption{
				Value: inst.ID,
				Label: label,
			})
		}
	}
	activeInstID := strings.TrimSpace(form.activeInstanceID)
	if activeInstID == "" {
		activeInstID = agentsvc.DefaultClaudeInstanceID
	}

	statusSummary := tx.ClaudeAccountStatusUnknown()
	if st.Installed {
		switch st.AuthStatus {
		case agentsvc.ClaudeAuthStatusAuthenticated:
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
			statusSummary = strings.Join(parts, " · ")
		case agentsvc.ClaudeAuthStatusUnauthenticated:
			statusSummary = tx.ClaudeAccountStatusSignedOut()
		}
	} else if loaded {
		statusSummary = tx.ClaudeStatusMissingBinary()
	}

	settingsHeading(c, p, tx.ClaudeAccountHeading())
	settingsCard(c, card, func() {
		settingsRow(c, p, tx.ClaudeAccountProfileTitle(), tx.ClaudeAccountProfileDesc(), func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				settingsSelect(c.Key("claude-settings-instance"), &form.activeInstanceID, instanceOpts).
					MinWidth(160).Label(tx.ClaudeAccountProfileTitle()).
					Disabled(busy || !hasControlBackend).
					OnChange(func() {
						runTargetClaude("provider.instances.select", map[string]any{
							"driver": agentsvc.EngineClaude,
							"id":     form.activeInstanceID,
						}, 25*time.Second, true)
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
				if activeInstID != agentsvc.DefaultClaudeInstanceID {
					remBtn := ui.ButtonBase(c.Key("claude-settings-instance-remove")).
						Height(28).Padding(0, 10).Radius(7).Center().
						Background(t.Text.Alpha(0.06)).Border(0.5, p.Border).
						Disabled(busy || !hasControlBackend).
						Label(tx.ClaudeAccountProfileRemoveAction())
					remBtn.Children(func() {
						ui.Text(c, tx.ClaudeAccountProfileRemoveAction()).FontSize(12).FontWeight(500).TextColor(p.Danger).SingleLine()
					})
					remBtn.OnClick(func() {
						runTargetClaude("provider.instances.remove", map[string]any{
							"driver": agentsvc.EngineClaude,
							"id":     activeInstID,
						}, 25*time.Second, false)
					})
				}
			})
		})

		if form.addingInstance {
			settingsRule(c, p)
			createInstance := func() {
				name := strings.TrimSpace(form.newInstanceName)
				dir := strings.TrimSpace(form.newInstanceDir)
				if name == "" && dir == "" {
					return
				}
				form.addingInstance = false
				form.newInstanceName = ""
				form.newInstanceDir = ""
				runTargetClaude("provider.instances.upsert", map[string]any{
					"driver": agentsvc.EngineClaude,
					"instance": agentsvc.ClaudeAccountInstance{
						Name:      name,
						ConfigDir: dir,
					},
				}, 25*time.Second, true)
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
					Disabled(busy || !hasControlBackend || (strings.TrimSpace(form.newInstanceName) == "" && strings.TrimSpace(form.newInstanceDir) == "")).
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

		settingsRule(c, p)
		settingsRow(c, p, tx.ClaudeAccountStatusTitle(), statusSummary, func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				if st.Installed && st.AuthStatus != agentsvc.ClaudeAuthStatusAuthenticated {
					signBtn := ui.ButtonBase(c.Key("claude-settings-signin")).
						Height(28).Padding(0, 10).Radius(7).Center().
						Background(p.Accent).Disabled(busy || !hasControlBackend).
						Label(tx.ClaudeBannerSignInAction())
					signBtn.Children(func() {
						ui.Text(c, tx.ClaudeBannerSignInAction()).FontSize(12).FontWeight(500).TextColor(p.AccentOnSolid).SingleLine()
					})
					signBtn.OnClick(func() {
						runTargetClaude("provider.auth.login", map[string]any{"driver": agentsvc.EngineClaude}, 20*time.Second, false)
					})
				}
				retryInitial := !loaded && query != nil && query.err != nil
				if st.Installed || retryInitial {
					refBtn := ui.ButtonBase(c.Key("claude-settings-refresh")).
						Height(28).Padding(0, 10).Radius(7).Center().
						Background(t.Text.Alpha(0.06)).Border(0.5, p.Border).
						Disabled(busy || !hasControlBackend).
						Label(tx.ClaudeAccountRefreshAction())
					refBtn.Children(func() {
						ui.Text(c, tx.ClaudeAccountRefreshAction()).FontSize(12).FontWeight(500).TextColor(p.Text).SingleLine()
					})
					refBtn.OnClick(func() {
						if retryInitial {
							a.refreshClaudeStatusForServerAsync(previewSID, true)
							return
						}
						runTargetClaude("provider.refresh", map[string]any{"driver": agentsvc.EngineClaude, "refresh_models": true}, 25*time.Second, true)
					})
				}
				if st.Installed && st.AuthStatus == agentsvc.ClaudeAuthStatusAuthenticated && st.CustomEndpoint == "" && (st.APIProvider == "" || st.APIProvider == "firstParty") {
					outBtn := ui.ButtonBase(c.Key("claude-settings-signout")).
						Height(28).Padding(0, 10).Radius(7).Center().
						Background(t.Text.Alpha(0.06)).Border(0.5, p.Border).
						Disabled(busy || !hasControlBackend).
						Label(tx.ClaudeAccountSignOutAction())
					outBtn.Children(func() {
						ui.Text(c, tx.ClaudeAccountSignOutAction()).FontSize(12).FontWeight(500).TextColor(p.Danger).SingleLine()
					})
					outBtn.OnClick(func() {
						runTargetClaude("provider.auth.logout", map[string]any{"driver": agentsvc.EngineClaude}, 20*time.Second, false)
					})
				}
			})
		})

		if msg := strings.TrimSpace(st.VersionUpgradeMessage); msg != "" {
			settingsRule(c, p)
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
				settingsRule(c, p)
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
			settingsRule(c, p)
			ui.Row(c).Padding(8, 0).Children(func() {
				ui.Text(c, displayHomeText(feedback)).FontSize(12).TextColor(p.Danger).Selectable()
			})
		}
	})
}

func (a *app) claudeAccountAdvancedSection(c *ui.Context, p uiPalette, card ui.Color) {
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
			"driver": agentsvc.EngineClaude,
			"config": next,
		}, 25*time.Second, true)
	}

	settingsHeading(c, p, tx.SettingsAdvancedOptions())
	settingsCard(c, card, func() {
		settingsRow(c, p, tx.ClaudeAccountConfigDirTitle(), tx.ClaudeAccountConfigDirDesc(), func() {
			settingsTextField(c, "claude-settings-config-dir", &form.configDir,
				tx.ClaudeAccountConfigDirTitle(), tx.ClaudeAccountConfigDirPlaceholder(), 220).
				OnSubmit(saveCfg)
		})

		settingsRule(c, p)
		idleOpts := []selectOption{
			{Value: agentsvc.ClaudeIdleCompactionReturn, Label: tx.ClaudeAccountIdleCompactReturn()},
			{Value: agentsvc.ClaudeIdleCompactionBeforeExpiry, Label: tx.ClaudeAccountIdleCompactBeforeExpiry()},
			{Value: agentsvc.ClaudeIdleCompactionAfterIdle, Label: tx.ClaudeAccountIdleCompactAfterIdle()},
			{Value: agentsvc.ClaudeIdleCompactionNever, Label: tx.ClaudeAccountIdleCompactNever()},
		}
		settingsRow(c, p, tx.ClaudeAccountIdleCompactTitle(), tx.ClaudeAccountIdleCompactDesc(), func() {
			settingsSelect(c.Key("claude-settings-idle-compact"), &form.idleCompactMode, idleOpts).
				Width(220).Label(tx.ClaudeAccountIdleCompactTitle()).
				Disabled(busy || !hasControlBackend).
				OnChange(saveCfg)
		})

		settingsRule(c, p)
		settingsRow(c, p, tx.ClaudeAccountAutoCompactTitle(), tx.ClaudeAccountAutoCompactDesc(), func() {
			settingsTextField(c, "claude-settings-auto-compact", &form.autoCompactStr,
				tx.ClaudeAccountAutoCompactTitle(), tx.ClaudeAccountAutoCompactPlaceholder(), 220).
				OnSubmit(saveCfg)
		})

		settingsRule(c, p)
		settingsRow(c, p, tx.ClaudeAccountLaunchArgsTitle(), tx.ClaudeAccountLaunchArgsDesc(), func() {
			settingsTextField(c, "claude-settings-launch-args", &form.launchArgs,
				tx.ClaudeAccountLaunchArgsTitle(), tx.ClaudeAccountLaunchArgsPlaceholder(), 220).
				OnSubmit(saveCfg)
		})

		settingsRule(c, p)
		settingsRow(c, p, tx.ClaudeAccountCustomModelsTitle(), tx.ClaudeAccountCustomModelsDesc(), func() {
			settingsTextField(c, "claude-settings-custom-models", &form.customModels,
				tx.ClaudeAccountCustomModelsTitle(), tx.ClaudeAccountCustomModelsPlaceholder(), 220).
				OnSubmit(saveCfg)
		})

		settingsRule(c, p)
		settingsRow(c, p, tx.ClaudeAccountEnvTitle(), tx.ClaudeAccountEnvDesc(), func() {
			settingsTextField(c, "claude-settings-env", &form.envText,
				tx.ClaudeAccountEnvTitle(), tx.ClaudeAccountEnvPlaceholder(), 220).
				OnSubmit(saveCfg)
		})

		settingsRule(c, p)
		ui.Row(c).FillWidth().Padding(9, 0).Justify(ui.End).Children(func() {
			settingsPrimaryButton(c, "claude-settings-advanced-save", p, tx.ClaudeAccountSaveAction()).
				Disabled(busy || !hasControlBackend).
				OnClick(saveCfg)
		})
	})
}
