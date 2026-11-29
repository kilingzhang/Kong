package main

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/agentsvc"
	"kong/locales"
	"strings"
	"time"

	"kong/internal/pathfmt"
)

func (a *app) favoriteComposerModelRows(
	tx locales.Messages, serverID string, canSwitch bool, activeEngine string,
) []composerModelRowItem {
	sid := normalizeServerID(serverID)
	agents := a.availableComposerAgents(tx, sid)
	knownAgent := make(map[string]composerAgentSpec, len(agents))
	for _, ag := range agents {
		knownAgent[ag.ID] = ag
	}

	var selectable []composerModelRowItem
	var locked []composerModelRowItem
	seen := make(map[string]bool)

	for _, raw := range a.favoriteModelsForServer(sid) {
		eng, slug, ok := parseFavoriteModelEntry(raw)
		if !ok {
			continue
		}
		ag, supported := knownAgent[eng]
		if !supported {
			if sid != localServerID && isSecondaryOptionalCLIDriver(eng) {
				_, _ = a.externalCLIBinaryStateForServer(sid, eng)
			}
			continue
		}
		if inst, known := a.engineInstalledStatusForServer(sid, eng); known && !inst {
			continue
		}
		dedupKey := eng + ":" + strings.ToLower(slug)
		if seen[dedupKey] {
			continue
		}
		seen[dedupKey] = true

		catalogLoaded := a.modelCatalogLoadedForEngine(sid, eng)
		catalogLoading := a.modelCatalogLoadingForEngine(sid, eng)
		if sid != localServerID && !catalogLoaded {
			continue
		}
		opts := a.modelSelectOptionsForEngine(tx, sid, eng)
		// opts always contains the leading "" (Default Model) option; real models start at len > 1.
		hasRealModels := len(opts) > 1
		if catalogLoaded && !hasRealModels {
			keepPending := false
			switch eng {
			case agentsvc.EngineAntigravity:
				if st, ok := a.antigravityStatusForServer(sid); ok && st.Installed && st.Account.SignedIn && sid == localServerID && catalogLoading {
					keepPending = true
				}
			case agentsvc.EngineClaude:
				if clSt, ok := a.claudeStatusForServer(sid); ok && clSt.Installed && clSt.AuthStatus != agentsvc.ClaudeAuthStatusUnauthenticated && (catalogLoading || !clSt.Probed) {
					keepPending = true
				}
			case agentsvc.EngineCodex:
				keepPending = sid == localServerID && catalogLoading
			}
			if !keepPending {
				continue
			}
		}

		label := slug
		matched := slug == ""
		if slug == "" {
			label = tx.AgentModelDefault()
		}
		for _, opt := range opts {
			if strings.EqualFold(opt.Value, slug) {
				slug = opt.Value
				label = opt.Label
				matched = true
				break
			}
		}
		allowGhostFilter := catalogLoaded && hasRealModels
		if allowGhostFilter && eng == agentsvc.EngineClaude {
			// Before claude.refresh finishes probing, claudeModelsForServer falls back to
			// built-in Anthropic slugs only; do not hide custom-provider Claude favorites.
			if clSt, ok := a.claudeStatusForServer(sid); ok && clSt.Installed && !clSt.Probed {
				allowGhostFilter = false
			}
		}
		if slug != "" && allowGhostFilter && !matched {
			// Skip ghost favorites from another machine that do not exist in this server's model catalog.
			continue
		}
		isLocked := !canSwitch && eng != activeEngine
		row := composerModelRowItem{
			Engine:      eng,
			AgentLabel:  ag.Label,
			AgentIcon:   ag.Icon,
			Value:       slug,
			Label:       label,
			Modalities:  a.modelModalitiesForEngine(sid, eng, slug),
			ShowAgent:   true,
			LockedOther: isLocked,
		}
		if isLocked {
			locked = append(locked, row)
		} else {
			selectable = append(selectable, row)
		}
	}
	return append(selectable, locked...)
}

func (a *app) agentComposerModelRows(tx locales.Messages, serverID, engine string) []composerModelRowItem {
	normEngine := agentsvc.NormalizeEngine(engine)
	if normEngine != agentsvc.EngineCodex {
		if len(a.modelsForEngine(serverID, normEngine)) == 0 {
			return nil
		}
	} else {
		if inst, known := a.engineInstalledStatusForServer(serverID, agentsvc.EngineCodex); known && !inst {
			return nil
		}
		if len(a.modelsForEngine(serverID, normEngine)) == 0 && a.modelCatalogLoadingForEngine(serverID, agentsvc.EngineCodex) {
			return nil
		}
	}
	agLabel := a.engineDisplayLabel(tx, normEngine)
	agIcon := engineBrandIcon(normEngine)
	opts := a.modelSelectOptionsForEngine(tx, serverID, normEngine)
	rows := make([]composerModelRowItem, 0, len(opts))
	for _, opt := range opts {
		rows = append(rows, composerModelRowItem{
			Engine:     normEngine,
			AgentLabel: agLabel,
			AgentIcon:  agIcon,
			Value:      opt.Value,
			Label:      opt.Label,
			Modalities: a.modelModalitiesForEngine(serverID, normEngine, opt.Value),
		})
	}
	return rows
}

func (a *app) searchComposerModelRows(
	tx locales.Messages, serverID, query, preferredScope, activeEngine string, canSwitch bool,
) []composerModelRowItem {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return nil
	}
	agents := a.availableComposerAgents(tx, serverID)
	ordered := make([]composerAgentSpec, 0, len(agents))
	firstID := preferredScope
	if firstID == "" || firstID == composerScopeFavorites {
		firstID = activeEngine
	}
	for _, ag := range agents {
		if ag.ID == firstID && (canSwitch || ag.ID == activeEngine) {
			ordered = append(ordered, ag)
		}
	}
	for _, ag := range agents {
		if ag.ID != firstID && (canSwitch || ag.ID == activeEngine) {
			ordered = append(ordered, ag)
		}
	}

	var matches []composerModelRowItem
	for _, ag := range ordered {
		if ag.ID == agentsvc.EngineCodex {
			if inst, known := a.engineInstalledStatusForServer(serverID, agentsvc.EngineCodex); known && !inst {
				continue
			}
		} else if len(a.modelsForEngine(serverID, ag.ID)) == 0 {
			continue
		}
		agMatch := strings.Contains(strings.ToLower(ag.Label), q) || strings.Contains(strings.ToLower(ag.ID), q)
		for _, opt := range a.modelSelectOptionsForEngine(tx, serverID, ag.ID) {
			if !agMatch &&
				!strings.Contains(strings.ToLower(opt.Label), q) &&
				!strings.Contains(strings.ToLower(opt.Value), q) {
				continue
			}
			matches = append(matches, composerModelRowItem{
				Engine:     ag.ID,
				AgentLabel: ag.Label,
				AgentIcon:  ag.Icon,
				Value:      opt.Value,
				Label:      opt.Label,
				Modalities: a.modelModalitiesForEngine(serverID, ag.ID, opt.Value),
				ShowAgent:  len(ordered) > 1,
			})
		}
	}
	return matches
}

func (a *app) renderRuntimeSetupBanners(
	c *ui.Context, p uiPalette, tones agentTones, tx locales.Messages,
	blk *UIBlock, effEngine, serverID string,
) {
	sid := normalizeServerID(serverID)
	normEngine := agentsvc.NormalizeEngine(effEngine)
	if normEngine == agentsvc.EngineClaude {
		a.renderClaudeComposerBanner(c, p, tones, tx, blk, sid)
		return
	}
	if blk != nil && blk.SessionID != "" && a.providerCapabilitiesForServer(sid, normEngine).SupportsMCPOAuth {
		blkKey := "draft"
		if blk.ID != "" {
			blkKey = blk.ID
		}
		if a.renderClaudeMCPAuthBanners(c, p, tx, sid, blkKey, blk.SessionID) {
			return
		}
	}
	if normEngine == agentsvc.EngineFake {
		return
	}
	if isSecondaryOptionalCLIDriver(normEngine) {
		st, loaded := a.externalCLIBinaryStateForServer(sid, normEngine)
		if loaded && st.Installed && st.AuthStatus == agentsvc.ExternalCLIAuthUnauthenticated {
			a.renderSecondaryCLIAuthBanner(c, p, tx, sid, normEngine)
		}
		return
	}
	if normEngine != agentsvc.EngineAntigravity {
		if sid == localServerID {
			if a.agent.providerStat.daemonLoaded {
				if a.agent.providerStat.daemon.CodexPath == "" {
					a.renderCodexMissingBinaryBanner(c, p, tx)
				} else if a.agent.providerStat.daemon.Account.RequiresOpenaiAuth && !a.agent.providerStat.daemon.Account.SignedIn {
					a.renderAgentNoticeBanner(c, p, "warning", tx.CodexStatusAuthRequired())
				}
			}
			if a.agent.providerStat.daemonErr != "" {
				a.renderAgentDaemonErrBanner(c, p, tx)
			}
		}
		return
	}

	agySt, loaded := a.antigravityStatusForServer(sid)
	if !loaded {
		return
	}
	if !agySt.Installed {
		if sid == localServerID {
			a.renderAntigravityMissingBinaryBanner(c, p, tx)
		} else {
			a.renderAgentNoticeBanner(c, p, "warning", tx.AgyStatusMissingBinary())
		}
		return
	}
	phase := agySt.AuthState.Phase
	if phase == agentsvc.AntigravityAuthPhaseStarting || phase == agentsvc.AntigravityAuthPhaseWaiting || phase == agentsvc.AntigravityAuthPhaseVerifying {
		a.renderAntigravityWaitingAuthBanner(c, p, tones, tx, blk, sid, agySt)
		return
	}
	if !agySt.Account.SignedIn {
		a.renderAntigravitySignInBanner(c, p, tx, sid, agySt)
		return
	}
	if agySt.Error != "" {
		a.renderAgentNoticeBanner(c, p, "warning", pathfmt.ShortenHomeInText(agySt.Error))
		return
	}
	if blk != nil {
		pv := a.agent.ensurePaneView(blk.ID)
		effModel, _, _, _ := a.agentResolvePaneTurnOptions(blk, pv)
		if reason := a.agentAntigravitySendBlockReason(tx, sid, effEngine, effModel); reason != "" {
			a.renderAgentNoticeBanner(c, p, "warning", reason)
		}
	}
}

func secondaryCLILoginCommand(engine string) string {
	switch agentsvc.NormalizeEngine(engine) {
	case agentsvc.EngineCursor:
		return "cursor-agent login"
	case agentsvc.EngineGrok:
		return "grok login"
	case agentsvc.EngineOpenCode:
		return "opencode auth login"
	case agentsvc.EnginePi:
		return "pi (/login)"
	case agentsvc.EngineKimi:
		return "kimi login"
	default:
		return ""
	}
}

func (a *app) renderSecondaryCLIAuthBanner(c *ui.Context, p uiPalette, tx locales.Messages, serverID, engine string) {
	tone := resolvePillTone("warning", p)
	label := a.engineDisplayLabel(tx, engine)
	cmd := secondaryCLILoginCommand(engine)
	msg := tx.ExtCliAuthRequiredBannerFmt(label, cmd)
	banner := ui.Row(c.Key("ext-cli-auth-banner-"+serverID+"-"+engine)).FillWidth().MinHeight(36).Padding(6, 10, 6, 12).Gap(8).AlignItems(ui.Center).MinWidth(0)
	a.applyPillSurface(banner, c, p, 18, false)
	banner.Children(func() {
		renderPillStatusGlyph(c, "ext-cli-auth-glyph-"+engine, tone.glyphKind, tone.indicatorColor, c.Theme().Dark, p, a.pillMotionDisabled(c))
		ui.Text(c, pathfmt.ShortenHomeInText(msg)).FontSize(12.5).FontWeight(500).TextColor(tone.titleColor).Grow(1).MinWidth(0)

		refreshBtn := ui.ButtonBase(c.Key("ext-cli-auth-refresh-"+serverID+"-"+engine)).Height(24).Padding(0, 10).Radius(12).Center().Shrink(0).
			Background(p.Hover).Border(0.5, p.Border).Label(tx.ClaudeBannerRefreshAction())
		refreshBtn.Children(func() {
			ui.Text(c, tx.ClaudeBannerRefreshAction()).FontSize(11.5).FontWeight(500).TextColor(p.Text).SingleLine()
		})
		refreshBtn.OnClick(func() {
			a.refreshExternalCLIBinariesForServerAsync(serverID)
			a.refreshExternalEngineModelsAsync(serverID, engine, true)
		})

		settingsBtn := ui.ButtonBase(c.Key("ext-cli-auth-settings-"+serverID+"-"+engine)).Height(24).Padding(0, 10).Radius(12).Center().Shrink(0).
			Background(p.Hover).Border(0.5, p.Border).Label(tx.AgyBannerSettingsAction())
		settingsBtn.Children(func() {
			ui.Text(c, tx.AgyBannerSettingsAction()).FontSize(11.5).FontWeight(500).TextColor(p.Text).SingleLine()
		})
		settingsBtn.OnClick(func() {
			a.openSettingsCategory("agents")
		})
	})
}

func (a *app) renderAntigravityMissingBinaryBanner(c *ui.Context, p uiPalette, tx locales.Messages) {
	binSt := a.currentAntigravityBinaryState()
	active := codexBinaryPhaseActive(binSt.Phase)
	hasControlBackend := a.hasControlBackendFor(localServerID)

	tone := resolvePillTone("warning", p)
	msg := tx.AgyStatusMissingBinary()
	if active {
		msg = msg + " · " + agyBinStatusSummary(tx, binSt)
	} else if errMsg := agyBinErrorMessage(tx, binSt); errMsg != "" && binSt.Phase == agentsvc.BinaryPhaseFailed {
		msg = errMsg
	}

	banner := ui.Row(c.Key("agy-missing-bin-banner")).FillWidth().MinHeight(36).Padding(6, 10, 6, 12).Gap(10).AlignItems(ui.Center).MinWidth(0)
	a.applyPillSurface(banner, c, p, 18, false)
	banner.Children(func() {
		renderPillStatusGlyph(c, "agy-missing-bin-glyph", tone.glyphKind, tone.indicatorColor, c.Theme().Dark, p, a.pillMotionDisabled(c))
		ui.Text(c, pathfmt.ShortenHomeInText(msg)).FontSize(12.5).FontWeight(500).TextColor(tone.titleColor).Grow(1).MinWidth(0)

		if binSt.Phase == agentsvc.BinaryPhaseDownloading || binSt.Phase == agentsvc.BinaryPhaseUpdating {
			cancelBtn := ui.ButtonBase(c.Key("agy-banner-cancel-btn")).Height(24).Padding(0, 10).Radius(12).Center().Shrink(0).
				Background(p.Hover).Border(0.5, p.Border).Label(tx.CodexBinCancelAction()).
				Disabled(a.agent.binExtA.agyBinaryReqBusy)
			cancelBtn.Children(func() {
				ui.Text(c, tx.CodexBinCancelAction()).FontSize(11.5).FontWeight(500).TextColor(p.Text).SingleLine()
			})
			cancelBtn.OnClick(a.cancelAntigravityBinaryInstallAsync)
			return
		}

		if hasControlBackend && binSt.CanInstallManaged {
			lbl := tx.AgyBinInstallAction()
			if binSt.Phase == agentsvc.BinaryPhaseFailed || binSt.Phase == agentsvc.BinaryPhaseCancelled {
				lbl = tx.CodexBinRetryAction()
			}
			installBtn := ui.ButtonBase(c.Key("agy-banner-install-btn")).Height(24).Padding(0, 10).Radius(12).Center().Shrink(0).
				Background(p.Accent).Label(lbl).Disabled(a.agent.binExtA.agyBinaryReqBusy || active)
			installBtn.Children(func() {
				ui.Text(c, lbl).FontSize(11.5).FontWeight(500).TextColor(p.AccentOnSolid).SingleLine()
			})
			installBtn.OnClick(func() {
				a.installAntigravityBinaryAsync(false)
			})
		}

		settingsBtn := ui.ButtonBase(c.Key("agy-banner-settings-btn")).Height(24).Padding(0, 10).Radius(12).Center().Shrink(0).
			Background(p.Hover).Border(0.5, p.Border).Label(tx.AgyBannerSettingsAction())
		settingsBtn.Children(func() {
			ui.Text(c, tx.AgyBannerSettingsAction()).FontSize(11.5).FontWeight(500).TextColor(p.Text).SingleLine()
		})
		settingsBtn.OnClick(func() {
			a.openSettingsCategory("agents")
		})
	})
}

func (a *app) renderAntigravitySignInBanner(c *ui.Context, p uiPalette, tx locales.Messages, serverID string, st agentsvc.AntigravityStatus) {
	tone := resolvePillTone("warning", p)
	banner := ui.Row(c.Key("agy-auth-req-banner-"+serverID)).FillWidth().MinHeight(36).Padding(6, 10, 6, 12).Gap(8).AlignItems(ui.Center).MinWidth(0)
	a.applyPillSurface(banner, c, p, 18, false)
	banner.Children(func() {
		renderPillStatusGlyph(c, "agy-auth-req-glyph", tone.glyphKind, tone.indicatorColor, c.Theme().Dark, p, a.pillMotionDisabled(c))
		msg := tx.AgyStatusAuthRequired()
		if st.AuthState.Phase == agentsvc.AntigravityAuthPhaseFailed && strings.TrimSpace(st.AuthState.Message) != "" {
			msg = st.AuthState.Message
		}
		ui.Text(c, pathfmt.ShortenHomeInText(msg)).FontSize(12.5).FontWeight(500).TextColor(tone.titleColor).Grow(1).MinWidth(0)

		signInBtn := ui.ButtonBase(c.Key("agy-banner-signin-btn-"+serverID)).Height(24).Padding(0, 10).Radius(12).Center().Shrink(0).
			Background(p.Accent).Label(tx.AgyBannerSignInAction()).Disabled(a.agent.providerStat.agySettings.busy)
		signInBtn.Children(func() {
			ui.Text(c, tx.AgyBannerSignInAction()).FontSize(11.5).FontWeight(500).TextColor(p.AccentOnSolid).SingleLine()
		})
		signInBtn.OnClick(func() {
			a.runAntigravityAuthRPCForServer(serverID, "provider.auth.login", map[string]any{"driver": agentsvc.EngineAntigravity}, 20*time.Second)
		})

		settingsBtn := ui.ButtonBase(c.Key("agy-banner-auth-settings-"+serverID)).Height(24).Padding(0, 10).Radius(12).Center().Shrink(0).
			Background(p.Hover).Border(0.5, p.Border).Label(tx.AgyBannerSettingsAction())
		settingsBtn.Children(func() {
			ui.Text(c, tx.AgyBannerSettingsAction()).FontSize(11.5).FontWeight(500).TextColor(p.Text).SingleLine()
		})
		settingsBtn.OnClick(func() {
			a.openSettingsCategory("agents")
		})
	})
}

func (a *app) renderAntigravityWaitingAuthBanner(
	c *ui.Context, p uiPalette, tones agentTones, tx locales.Messages,
	blk *UIBlock, serverID string, st agentsvc.AntigravityStatus,
) {
	services := c.Services()
	authURL := strings.TrimSpace(st.AuthState.AuthorizationURL)
	if authURL != "" && a.winLifecycle.runtimeReady && a.agent.providerStat.antigravityAutoOpened != authURL {
		a.agent.providerStat.antigravityAutoOpened = authURL
		services.OpenURL(authURL)
	}

	blkKey := "draft"
	if blk != nil && blk.ID != "" {
		blkKey = blk.ID
	}

	card := ui.Column(c.Key("agy-waiting-auth-card-"+blkKey)).FillWidth().Padding(8, 12).Gap(8).MinWidth(0)
	a.applyPillSurface(card, c, p, 14, false)
	card.Children(func() {
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).MinWidth(0).Children(func() {
			renderPixelOrbitSpinner(c, 11, c.Theme().Dark, p, a.agentMotionDisabled(c))
			msg := tx.AgyStatusWaitingAuth()
			switch st.AuthState.Phase {
			case agentsvc.AntigravityAuthPhaseStarting:
				msg = tx.AgyStatusStartingAuth()
			case agentsvc.AntigravityAuthPhaseVerifying:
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
				a.runAntigravityAuthRPCForServer(serverID, "provider.auth.cancel", map[string]any{"driver": agentsvc.EngineAntigravity}, 10*time.Second)
			})
		})

		if st.AuthState.Phase == agentsvc.AntigravityAuthPhaseWaiting {
			ui.Row(c.Key("agy-wait-cb-row-" + blkKey)).FillWidth().Gap(6).AlignItems(ui.Center).MinWidth(0).Children(func() {
				in := ui.TextInputBase(c.Key("agy-wait-cb-in-"+blkKey), &a.agent.providerStat.antigravityCallbackIn).
					Grow(1).MinWidth(0).Height(26).Padding(0, 8).Radius(7).
					FontSize(12).TextColor(p.Text).PlaceholderColor(tones.Tertiary).
					Background(p.SurfaceSubtle).Border(0.5, p.Border).
					Placeholder(tx.AgyBannerCallbackPlaceholder()).Label(tx.AgyBannerCallbackPlaceholder())
				submitCallback := func() {
					cb := strings.TrimSpace(a.agent.providerStat.antigravityCallbackIn)
					if cb == "" {
						return
					}
					a.runAntigravityAuthRPCForServer(serverID, "provider.auth.callback", map[string]any{"driver": agentsvc.EngineAntigravity, "callback_url": cb}, 15*time.Second)
				}
				in.OnSubmit(submitCallback)

				subBtn := ui.ButtonBase(c.Key("agy-wait-cb-submit-"+blkKey)).Height(26).Padding(0, 10).Radius(7).Center().Shrink(0).
					Background(p.Accent).Label(tx.AgyBannerSubmitCallbackAction()).
					Disabled(strings.TrimSpace(a.agent.providerStat.antigravityCallbackIn) == "" || a.agent.providerStat.agySettings.busy)
				subBtn.Children(func() {
					ui.Text(c, tx.AgyBannerSubmitCallbackAction()).FontSize(11.5).FontWeight(500).TextColor(p.AccentOnSolid).SingleLine()
				})
				subBtn.OnClick(submitCallback)
			})
		}
		if a.agent.providerStat.agySettings.feedbackErr != "" {
			ui.Text(c, pathfmt.ShortenHomeInText(a.agent.providerStat.agySettings.feedbackErr)).FontSize(11.5).TextColor(p.Danger).Selectable()
		}
	})
}

type antigravityAuthFieldsProps struct {
	st                agentsvc.AntigravityStatus
	form              *antigravitySettingsFormState
	needsKey          bool
	needsGCP          bool
	needsLoc          bool
	busy              bool
	hasControlBackend bool
	runTargetAgy      func(string, any, time.Duration, bool)
}

func renderAntigravityAuthCredentialFields(
	c *ui.Context, p uiPalette, tx locales.Messages, props antigravityAuthFieldsProps,
) {
	st, form := props.st, props.form
	needsKey, needsGCP, needsLoc := props.needsKey, props.needsGCP, props.needsLoc
	busy, hasControlBackend, runTargetAgy := props.busy, props.hasControlBackend, props.runTargetAgy
	showKey := needsKey || st.AuthConfig.HasAPIKey || strings.TrimSpace(form.apiKeyDraft) != ""
	showGCP := needsGCP || strings.TrimSpace(st.AuthConfig.GCPProject) != "" || strings.TrimSpace(form.gcpProject) != ""
	showLoc := needsLoc || strings.TrimSpace(st.AuthConfig.GCPLocation) != "" || strings.TrimSpace(form.gcpLocation) != ""

	if showKey {
		settingsRule(c, p)
		placeholder := tx.AgyAccountApiKeyPlaceholder()
		if st.AuthConfig.HasAPIKey {
			placeholder = tx.AgyAccountApiKeySavedPlaceholder()
		}
		settingsRow(c, p, tx.AgyAccountApiKeyTitle(), tx.AgyAccountApiKeyDesc(), func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				settingsTextField(c, "agy-account-api-key", &form.apiKeyDraft, tx.AgyAccountApiKeyTitle(), placeholder, 200).Password()
				saveKeyBtn := settingsPrimaryButton(c, "agy-account-save-key", p, tx.AgyAccountSaveAction()).
					Disabled(busy || !hasControlBackend || strings.TrimSpace(form.apiKeyDraft) == "")
				saveKeyBtn.OnClick(func() {
					key := strings.TrimSpace(form.apiKeyDraft)
					form.apiKeyDraft = ""
					runTargetAgy("provider.auth.configure", map[string]any{
						"driver": agentsvc.EngineAntigravity,
						"config": agentsvc.AntigravityAuthConfig{
							Method:      form.authMethod,
							APIKey:      key,
							GCPProject:  form.gcpProject,
							GCPLocation: form.gcpLocation,
						},
					}, 10*time.Second, true)
				})
				if st.AuthConfig.HasAPIKey {
					clearBtn := settingsButton(c, "agy-account-clear-key", p, tx.AgyAccountClearKeyAction()).
						Disabled(busy || !hasControlBackend)
					clearBtn.OnClick(func() {
						form.apiKeyDraft = ""
						runTargetAgy("provider.auth.configure", map[string]any{
							"driver": agentsvc.EngineAntigravity,
							"config": agentsvc.AntigravityAuthConfig{
								Method:      form.authMethod,
								ClearAPIKey: true,
								GCPProject:  form.gcpProject,
								GCPLocation: form.gcpLocation,
							},
						}, 10*time.Second, true)
					})
				}
			})
		})
	}

	if showGCP {
		settingsRule(c, p)
		settingsRow(c, p, tx.AgyAccountGcpProjectTitle(), tx.AgyAccountGcpProjectDesc(), func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				settingsTextField(c, "agy-account-gcp-proj", &form.gcpProject, tx.AgyAccountGcpProjectTitle(), tx.AgyAccountGcpProjectPlaceholder(), 180)
				if !showLoc {
					saveGCP := settingsButton(c, "agy-account-save-gcp", p, tx.AgyAccountSaveAction()).
						Disabled(busy || !hasControlBackend)
					saveGCP.OnClick(func() {
						runTargetAgy("provider.auth.configure", map[string]any{
							"driver": agentsvc.EngineAntigravity,
							"config": agentsvc.AntigravityAuthConfig{
								Method:      form.authMethod,
								GCPProject:  strings.TrimSpace(form.gcpProject),
								GCPLocation: strings.TrimSpace(form.gcpLocation),
							},
						}, 10*time.Second, true)
					})
				}
			})
		})
	}

	if showLoc {
		settingsRule(c, p)
		settingsRow(c, p, tx.AgyAccountGcpLocationTitle(), tx.AgyAccountGcpLocationDesc(), func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				settingsTextField(c, "agy-account-gcp-loc", &form.gcpLocation, tx.AgyAccountGcpLocationTitle(), tx.AgyAccountGcpLocationPlaceholder(), 150)
				saveLoc := settingsButton(c, "agy-account-save-loc", p, tx.AgyAccountSaveAction()).
					Disabled(busy || !hasControlBackend)
				saveLoc.OnClick(func() {
					runTargetAgy("provider.auth.configure", map[string]any{
						"driver": agentsvc.EngineAntigravity,
						"config": agentsvc.AntigravityAuthConfig{
							Method:      form.authMethod,
							GCPProject:  strings.TrimSpace(form.gcpProject),
							GCPLocation: strings.TrimSpace(form.gcpLocation),
						},
					}, 10*time.Second, true)
				})
			})
		})
	}
}

type antigravityAccountActionProps struct {
	st                agentsvc.AntigravityStatus
	authURL           string
	waiting           bool
	needsKey          bool
	busy              bool
	hasControlBackend bool
	runTargetAgy      func(method string, payload any, timeout time.Duration, invalidate bool)
}

func antigravityAccountStatusDisplay(tx locales.Messages, p uiPalette, st agentsvc.AntigravityStatus) (string, ui.Color, bool) {
	phase := st.AuthState.Phase
	waiting := phase == agentsvc.AntigravityAuthPhaseStarting || phase == agentsvc.AntigravityAuthPhaseWaiting || phase == agentsvc.AntigravityAuthPhaseVerifying
	switch {
	case waiting:
		statusText := tx.AgyStatusWaitingAuth()
		switch phase {
		case agentsvc.AntigravityAuthPhaseStarting:
			statusText = tx.AgyStatusStartingAuth()
		case agentsvc.AntigravityAuthPhaseVerifying:
			statusText = tx.AgyStatusVerifyingAuth()
		}
		return statusText, p.Info, true
	case st.Account.SignedIn:
		lbl := strings.TrimSpace(st.Account.AccountLabel)
		if lbl == "" {
			lbl = "Antigravity"
		}
		return tx.AgyAccountSignedInFmt(lbl), p.Success, false
	default:
		return tx.AgyAccountSignedOut(), p.Muted.Alpha(0.55), false
	}
}

func renderAntigravityAccountStatusActions(c *ui.Context, p uiPalette, tx locales.Messages, props antigravityAccountActionProps) {
	services := c.Services()
	ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
		if props.waiting {
			if props.authURL != "" {
				settingsPrimaryButton(c, "agy-acct-open-url", p, tx.AgyBannerOpenLinkAction()).
					OnClick(func() { services.OpenURL(props.authURL) })
				settingsButton(c, "agy-acct-copy-url", p, tx.AgyBannerCopyLinkAction()).
					OnClick(func() { services.WriteClipboard(props.authURL) })
			}
			settingsButton(c, "agy-acct-cancel-login", p, tx.CodexBinCancelAction()).
				OnClick(func() {
					props.runTargetAgy("provider.auth.cancel", map[string]any{"driver": agentsvc.EngineAntigravity}, 10*time.Second, false)
				})
			return
		}

		if props.st.Account.SignedIn {
			settingsButton(c, "agy-acct-refresh-models", p, tx.AgyAccountRefreshModelsAction()).
				Disabled(props.busy || !props.hasControlBackend || !props.st.Installed).
				OnClick(func() {
					props.runTargetAgy("provider.refresh", map[string]any{"driver": agentsvc.EngineAntigravity, "refresh_models": true}, 30*time.Second, true)
				})
			settingsButton(c, "agy-acct-signout", p, tx.AgyAccountSignOutAction()).
				Disabled(props.busy || !props.hasControlBackend).
				OnClick(func() {
					props.runTargetAgy("provider.auth.logout", map[string]any{"driver": agentsvc.EngineAntigravity}, 10*time.Second, false)
				})
			return
		}

		signInLbl := tx.AgyAccountSignInAction()
		if props.needsKey {
			signInLbl = tx.AgyAccountVerifyAction()
		}
		settingsPrimaryButton(c, "agy-acct-signin", p, signInLbl).
			Disabled(props.busy || !props.hasControlBackend || !props.st.Installed).
			OnClick(func() {
				props.runTargetAgy("provider.auth.login", map[string]any{"driver": agentsvc.EngineAntigravity}, 20*time.Second, false)
			})
	})
}

func (a *app) antigravityAccountSettingsSection(c *ui.Context, p uiPalette, card ui.Color) {
	tx := a.tx(c)
	services := c.Services()
	disableMotion := a.agentMotionDisabled(c)
	previewSID := a.settingsPreviewServerID()
	st, loaded := a.antigravityStatusForServer(previewSID)
	form := &a.agent.providerStat.agySettings
	if previewSID != localServerID {
		if r := a.remoteDeviceSettings(previewSID); r != nil {
			form = &r.agyForm
		}
	}
	runTargetAgy := func(method string, payload any, timeout time.Duration, _ bool) {
		a.runAntigravityAuthRPCForServer(previewSID, method, payload, timeout)
	}

	if !form.inited || form.lastSynced != st.AuthConfig {
		form.inited = true
		form.lastSynced = st.AuthConfig
		form.authMethod = agentsvc.NormalizeAntigravityAuthMethod(st.AuthConfig.Method)
		form.gcpProject = st.AuthConfig.GCPProject
		form.gcpLocation = st.AuthConfig.GCPLocation
	}
	if form.authMethod == "" {
		form.authMethod = agentsvc.AntigravityAuthOAuthPersonal
	}

	methodOpts := []selectOption{
		{Value: agentsvc.AntigravityAuthOAuthPersonal, Label: tx.AgyAccountMethodPersonal()},
		{Value: agentsvc.AntigravityAuthOAuthBusiness, Label: tx.AgyAccountMethodBusiness()},
		{Value: agentsvc.AntigravityAuthGeminiAPIKey, Label: tx.AgyAccountMethodApiKey()},
		{Value: agentsvc.AntigravityAuthAgentPlatform, Label: tx.AgyAccountMethodVertex()},
	}

	hasControlBackend := a.hasControlBackendFor(previewSID)
	agyLoading := a.antigravityLoadingForServer(previewSID)
	if hasControlBackend && !loaded && !agyLoading {
		a.refreshAntigravityStatusForServerAsync(previewSID)
	}
	busy := form.busy || agyLoading

	settingsHeading(c, p, tx.AgyAccountHeading())
	settingsCard(c, card, func() {
		settingsRow(c, p, tx.AgyAccountMethodTitle(), tx.AgyAccountMethodDesc(), func() {
			sel := settingsSelect(c.Key("agy-account-method"), &form.authMethod, methodOpts).
				MinWidth(210).Label(tx.AgyAccountMethodTitle()).Disabled(busy || !hasControlBackend)
			sel.OnChange(func() {
				runTargetAgy("provider.auth.configure", map[string]any{
					"driver": agentsvc.EngineAntigravity,
					"config": agentsvc.AntigravityAuthConfig{
						Method:      form.authMethod,
						GCPProject:  form.gcpProject,
						GCPLocation: form.gcpLocation,
					},
				}, 10*time.Second, true)
			})
		})

		needsKey := form.authMethod == agentsvc.AntigravityAuthGeminiAPIKey || form.authMethod == agentsvc.AntigravityAuthAgentPlatform
		needsGCP := form.authMethod == agentsvc.AntigravityAuthOAuthBusiness || form.authMethod == agentsvc.AntigravityAuthAgentPlatform
		renderAntigravityAuthCredentialFields(c, p, tx, antigravityAuthFieldsProps{
			st:                st,
			form:              form,
			needsKey:          needsKey,
			needsGCP:          needsGCP,
			needsLoc:          needsGCP,
			busy:              busy,
			hasControlBackend: hasControlBackend,
			runTargetAgy:      runTargetAgy,
		})

		settingsRule(c, p)
		phase := st.AuthState.Phase
		statusText, dotColor, waiting := antigravityAccountStatusDisplay(tx, p, st)
		authURL := strings.TrimSpace(st.AuthState.AuthorizationURL)
		if waiting && authURL != "" && a.winLifecycle.runtimeReady && a.agent.providerStat.antigravityAutoOpened != authURL {
			a.agent.providerStat.antigravityAutoOpened = authURL
			services.OpenURL(authURL)
		}

		ui.Row(c.Key("agy-account-status-row")).Padding(10, 0).Gap(10).AlignItems(ui.Center).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
				ui.Text(c, tx.AgyAccountStatusTitle()).FontSize(13.5).FontWeight(500).TextColor(p.Text).SingleLine()
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					if waiting {
						renderPixelOrbitSpinner(c, 11, c.Theme().Dark, p, disableMotion)
					} else {
						renderPixelStateDot(c, 8, dotColor, dotColor.Mix(ui.Hex("#ffffff"), 0.28), false, disableMotion)
					}
					ui.Text(c, statusText).FontSize(11.5).TextColor(p.Muted).SingleLine().Shrink(1)
				})
			})
			renderAntigravityAccountStatusActions(c, p, tx, antigravityAccountActionProps{
				st: st, authURL: authURL, waiting: waiting, needsKey: needsKey,
				busy: busy, hasControlBackend: hasControlBackend, runTargetAgy: runTargetAgy,
			})
		})

		if phase == agentsvc.AntigravityAuthPhaseWaiting {
			settingsRule(c, p)
			settingsRow(c, p, tx.AgyAccountCallbackTitle(), tx.AgyAccountCallbackDesc(), func() {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					in := settingsTextField(c, "agy-acct-callback-url", &form.callbackURL, tx.AgyAccountCallbackTitle(), tx.AgyBannerCallbackPlaceholder(), 220)
					submitCB := func() {
						cb := strings.TrimSpace(form.callbackURL)
						if cb == "" {
							return
						}
						runTargetAgy("provider.auth.callback", map[string]any{"driver": agentsvc.EngineAntigravity, "callback_url": cb}, 15*time.Second, false)
					}
					in.OnSubmit(submitCB)
					settingsPrimaryButton(c, "agy-acct-submit-cb", p, tx.AgyBannerSubmitCallbackAction()).
						Disabled(busy || strings.TrimSpace(form.callbackURL) == "").
						OnClick(submitCB)
				})
			})
		}

		errText := firstNonEmptyUIString(form.feedbackErr, st.AuthState.Message, st.Error)
		if errText != "" && (form.feedbackErr != "" || st.AuthState.Phase == agentsvc.AntigravityAuthPhaseFailed || st.Error != "") {
			ui.Column(c.Key("agy-account-err")).FillWidth().Padding(0, 0, 8, 0).Children(func() {
				ui.Text(c, pathfmt.ShortenHomeInText(errText)).FontSize(11.5).TextColor(p.Danger).Selectable()
			})
		}
	})
}

func firstNonEmptyUIString(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}
