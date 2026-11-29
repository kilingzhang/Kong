package main

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/prefs"
	"kong/locales"
	"strings"
	"time"

	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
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

	for _, raw := range a.gwMgr().FavoriteModelsForServer(sid) {
		eng, slug, ok := prefs.ParseFavoriteModelEntry(raw)
		if !ok {
			continue
		}
		ag, supported := knownAgent[eng]
		if !supported {
			if sid != localServerID && kit.IsSecondaryOptionalCLIDriver(eng) {
				_, _ = a.gwMgr().ExternalCLIBinaryStateForServer(sid, eng)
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
			case agentproto.EngineAntigravity:
				if st, ok := a.antigravityStatusForServer(sid); ok && st.Installed && st.Account.SignedIn && sid == localServerID && catalogLoading {
					keepPending = true
				}
			case agentproto.EngineClaude:
				if clSt, ok := a.claudeStatusForServer(sid); ok && clSt.Installed && clSt.AuthStatus != agentproto.ClaudeAuthStatusUnauthenticated && (catalogLoading || !clSt.Probed) {
					keepPending = true
				}
			case agentproto.EngineCodex:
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
		if allowGhostFilter && eng == agentproto.EngineClaude {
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
	normEngine := agentproto.NormalizeEngine(engine)
	if normEngine != agentproto.EngineCodex {
		if len(a.modelsForEngine(serverID, normEngine)) == 0 {
			return nil
		}
	} else {
		if inst, known := a.engineInstalledStatusForServer(serverID, agentproto.EngineCodex); known && !inst {
			return nil
		}
		if len(a.modelsForEngine(serverID, normEngine)) == 0 && a.modelCatalogLoadingForEngine(serverID, agentproto.EngineCodex) {
			return nil
		}
	}
	agLabel := a.engineDisplayLabel(tx, normEngine)
	agIcon := kit.EngineBrandIcon(normEngine)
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
		if ag.ID == agentproto.EngineCodex {
			if inst, known := a.engineInstalledStatusForServer(serverID, agentproto.EngineCodex); known && !inst {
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
	c *ui.Context, p kit.Palette, tones agentTones, tx locales.Messages,
	blk *UIBlock, effEngine, serverID string,
) {
	sid := normalizeServerID(serverID)
	normEngine := agentproto.NormalizeEngine(effEngine)
	if normEngine == agentproto.EngineClaude {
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
	if normEngine == agentproto.EngineFake {
		return
	}
	if kit.IsSecondaryOptionalCLIDriver(normEngine) {
		st, loaded := a.gwMgr().ExternalCLIBinaryStateForServer(sid, normEngine)
		if loaded && st.Installed && st.AuthStatus == agentproto.ExternalCLIAuthUnauthenticated {
			a.renderSecondaryCLIAuthBanner(c, p, tx, sid, normEngine)
		}
		return
	}
	if normEngine != agentproto.EngineAntigravity {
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
	if phase == agentproto.AntigravityAuthPhaseStarting || phase == agentproto.AntigravityAuthPhaseWaiting || phase == agentproto.AntigravityAuthPhaseVerifying {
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

func (a *app) renderSecondaryCLIAuthBanner(c *ui.Context, p kit.Palette, tx locales.Messages, serverID, engine string) {
	tone := kit.ResolvePillTone("warning", p)
	label := a.engineDisplayLabel(tx, engine)
	cmd := secondaryCLILoginCommand(engine)
	msg := tx.ExtCliAuthRequiredBannerFmt(label, cmd)
	banner := ui.Row(c.Key("ext-cli-auth-banner-"+serverID+"-"+engine)).FillWidth().MinHeight(36).Padding(6, 10, 6, 12).Gap(8).AlignItems(ui.Center).MinWidth(0)
	kit.ApplyPillSurface(banner, c, p, 18, false, a.material == 0)
	banner.Children(func() {
		kit.RenderPillStatusGlyph(c, "ext-cli-auth-glyph-"+engine, tone.GlyphKind, tone.IndicatorColor, c.Theme().Dark, p, a.agentMotionDisabled(c))
		ui.Text(c, pathfmt.ShortenHomeInText(msg)).FontSize(12.5).FontWeight(500).TextColor(tone.TitleColor).Grow(1).MinWidth(0)

		refreshBtn := ui.ButtonBase(c.Key("ext-cli-auth-refresh-"+serverID+"-"+engine)).Height(24).Padding(0, 10).Radius(12).Center().Shrink(0).
			Background(p.Hover).Border(0.5, p.Border).Label(tx.ClaudeBannerRefreshAction())
		refreshBtn.Children(func() {
			ui.Text(c, tx.ClaudeBannerRefreshAction()).FontSize(11.5).FontWeight(500).TextColor(p.Text).SingleLine()
		})
		refreshBtn.OnClick(func() {
			a.gwMgr().RefreshExternalCLIBinariesForServerAsync(serverID)
			a.gwMgr().RefreshExternalEngineModelsAsync(serverID, engine, true)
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

func (a *app) renderAntigravityMissingBinaryBanner(c *ui.Context, p kit.Palette, tx locales.Messages) {
	binSt := a.currentAntigravityBinaryState()
	active := kit.BinaryPhaseActive(binSt.Phase)
	hasControlBackend := a.gwMgr().HasControlBackendFor(localServerID)

	tone := kit.ResolvePillTone("warning", p)
	msg := tx.AgyStatusMissingBinary()
	if active {
		msg = msg + " · " + kit.AgyBinStatusSummary(tx, binSt)
	} else if errMsg := kit.AgyBinErrorMessage(tx, binSt); errMsg != "" && binSt.Phase == agentproto.BinaryPhaseFailed {
		msg = errMsg
	}

	banner := ui.Row(c.Key("agy-missing-bin-banner")).FillWidth().MinHeight(36).Padding(6, 10, 6, 12).Gap(10).AlignItems(ui.Center).MinWidth(0)
	kit.ApplyPillSurface(banner, c, p, 18, false, a.material == 0)
	banner.Children(func() {
		kit.RenderPillStatusGlyph(c, "agy-missing-bin-glyph", tone.GlyphKind, tone.IndicatorColor, c.Theme().Dark, p, a.agentMotionDisabled(c))
		ui.Text(c, pathfmt.ShortenHomeInText(msg)).FontSize(12.5).FontWeight(500).TextColor(tone.TitleColor).Grow(1).MinWidth(0)

		if binSt.Phase == agentproto.BinaryPhaseDownloading || binSt.Phase == agentproto.BinaryPhaseUpdating {
			cancelBtn := ui.ButtonBase(c.Key("agy-banner-cancel-btn")).Height(24).Padding(0, 10).Radius(12).Center().Shrink(0).
				Background(p.Hover).Border(0.5, p.Border).Label(tx.CodexBinCancelAction()).
				Disabled(a.agent.binExtA.agyBinaryReqBusy)
			cancelBtn.Children(func() {
				ui.Text(c, tx.CodexBinCancelAction()).FontSize(11.5).FontWeight(500).TextColor(p.Text).SingleLine()
			})
			cancelBtn.OnClick(a.gwMgr().CancelAntigravityBinaryInstallAsync)
			return
		}

		if hasControlBackend && binSt.CanInstallManaged {
			lbl := tx.AgyBinInstallAction()
			if binSt.Phase == agentproto.BinaryPhaseFailed || binSt.Phase == agentproto.BinaryPhaseCancelled {
				lbl = tx.CodexBinRetryAction()
			}
			installBtn := ui.ButtonBase(c.Key("agy-banner-install-btn")).Height(24).Padding(0, 10).Radius(12).Center().Shrink(0).
				Background(p.Accent).Label(lbl).Disabled(a.agent.binExtA.agyBinaryReqBusy || active)
			installBtn.Children(func() {
				ui.Text(c, lbl).FontSize(11.5).FontWeight(500).TextColor(p.AccentOnSolid).SingleLine()
			})
			installBtn.OnClick(func() {
				a.gwMgr().InstallAntigravityBinaryAsync(false)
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

func (a *app) renderAntigravitySignInBanner(c *ui.Context, p kit.Palette, tx locales.Messages, serverID string, st agentproto.AntigravityStatus) {
	tone := kit.ResolvePillTone("warning", p)
	banner := ui.Row(c.Key("agy-auth-req-banner-"+serverID)).FillWidth().MinHeight(36).Padding(6, 10, 6, 12).Gap(8).AlignItems(ui.Center).MinWidth(0)
	kit.ApplyPillSurface(banner, c, p, 18, false, a.material == 0)
	banner.Children(func() {
		kit.RenderPillStatusGlyph(c, "agy-auth-req-glyph", tone.GlyphKind, tone.IndicatorColor, c.Theme().Dark, p, a.agentMotionDisabled(c))
		msg := tx.AgyStatusAuthRequired()
		if st.AuthState.Phase == agentproto.AntigravityAuthPhaseFailed && strings.TrimSpace(st.AuthState.Message) != "" {
			msg = st.AuthState.Message
		}
		ui.Text(c, pathfmt.ShortenHomeInText(msg)).FontSize(12.5).FontWeight(500).TextColor(tone.TitleColor).Grow(1).MinWidth(0)

		signInBtn := ui.ButtonBase(c.Key("agy-banner-signin-btn-"+serverID)).Height(24).Padding(0, 10).Radius(12).Center().Shrink(0).
			Background(p.Accent).Label(tx.AgyBannerSignInAction()).Disabled(a.agent.providerStat.agySettings.busy)
		signInBtn.Children(func() {
			ui.Text(c, tx.AgyBannerSignInAction()).FontSize(11.5).FontWeight(500).TextColor(p.AccentOnSolid).SingleLine()
		})
		signInBtn.OnClick(func() {
			a.runAntigravityAuthRPCForServer(serverID, "provider.auth.login", map[string]any{"driver": agentproto.EngineAntigravity}, 20*time.Second)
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
	c *ui.Context, p kit.Palette, tones agentTones, tx locales.Messages,
	blk *UIBlock, serverID string, st agentproto.AntigravityStatus,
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
	kit.ApplyPillSurface(card, c, p, 14, false, a.material == 0)
	card.Children(func() {
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).MinWidth(0).Children(func() {
			kit.RenderPixelOrbitSpinner(c, 11, c.Theme().Dark, p, a.agentMotionDisabled(c))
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
				a.runAntigravityAuthRPCForServer(serverID, "provider.auth.cancel", map[string]any{"driver": agentproto.EngineAntigravity}, 10*time.Second)
			})
		})

		if st.AuthState.Phase == agentproto.AntigravityAuthPhaseWaiting {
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
					a.runAntigravityAuthRPCForServer(serverID, "provider.auth.callback", map[string]any{"driver": agentproto.EngineAntigravity, "callback_url": cb}, 15*time.Second)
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
	st                agentproto.AntigravityStatus
	form              *antigravitySettingsFormState
	needsKey          bool
	needsGCP          bool
	needsLoc          bool
	busy              bool
	hasControlBackend bool
	runTargetAgy      func(string, any, time.Duration, bool)
}

func renderAntigravityAuthCredentialFields(
	c *ui.Context, p kit.Palette, tx locales.Messages, props antigravityAuthFieldsProps,
) {
	st, form := props.st, props.form
	needsKey, needsGCP, needsLoc := props.needsKey, props.needsGCP, props.needsLoc
	busy, hasControlBackend, runTargetAgy := props.busy, props.hasControlBackend, props.runTargetAgy
	showKey := needsKey || st.AuthConfig.HasAPIKey || strings.TrimSpace(form.apiKeyDraft) != ""
	showGCP := needsGCP || strings.TrimSpace(st.AuthConfig.GCPProject) != "" || strings.TrimSpace(form.gcpProject) != ""
	showLoc := needsLoc || strings.TrimSpace(st.AuthConfig.GCPLocation) != "" || strings.TrimSpace(form.gcpLocation) != ""

	if showKey {
		kit.SettingsRule(c, p)
		placeholder := tx.AgyAccountApiKeyPlaceholder()
		if st.AuthConfig.HasAPIKey {
			placeholder = tx.AgyAccountApiKeySavedPlaceholder()
		}
		kit.SettingsRow(c, p, tx.AgyAccountApiKeyTitle(), tx.AgyAccountApiKeyDesc(), func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				kit.SettingsTextField(c, "agy-account-api-key", &form.apiKeyDraft, tx.AgyAccountApiKeyTitle(), placeholder, 200).Password()
				saveKeyBtn := kit.SettingsPrimaryButton(c, "agy-account-save-key", p, tx.AgyAccountSaveAction()).
					Disabled(busy || !hasControlBackend || strings.TrimSpace(form.apiKeyDraft) == "")
				saveKeyBtn.OnClick(func() {
					key := strings.TrimSpace(form.apiKeyDraft)
					form.apiKeyDraft = ""
					runTargetAgy("provider.auth.configure", map[string]any{
						"driver": agentproto.EngineAntigravity,
						"config": agentproto.AntigravityAuthConfig{
							Method:      form.authMethod,
							APIKey:      key,
							GCPProject:  form.gcpProject,
							GCPLocation: form.gcpLocation,
						},
					}, 10*time.Second, true)
				})
				if st.AuthConfig.HasAPIKey {
					clearBtn := kit.SettingsButton(c, "agy-account-clear-key", p, tx.AgyAccountClearKeyAction()).
						Disabled(busy || !hasControlBackend)
					clearBtn.OnClick(func() {
						form.apiKeyDraft = ""
						runTargetAgy("provider.auth.configure", map[string]any{
							"driver": agentproto.EngineAntigravity,
							"config": agentproto.AntigravityAuthConfig{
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
		kit.SettingsRule(c, p)
		kit.SettingsRow(c, p, tx.AgyAccountGcpProjectTitle(), tx.AgyAccountGcpProjectDesc(), func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				kit.SettingsTextField(c, "agy-account-gcp-proj", &form.gcpProject, tx.AgyAccountGcpProjectTitle(), tx.AgyAccountGcpProjectPlaceholder(), 180)
				if !showLoc {
					saveGCP := kit.SettingsButton(c, "agy-account-save-gcp", p, tx.AgyAccountSaveAction()).
						Disabled(busy || !hasControlBackend)
					saveGCP.OnClick(func() {
						runTargetAgy("provider.auth.configure", map[string]any{
							"driver": agentproto.EngineAntigravity,
							"config": agentproto.AntigravityAuthConfig{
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
		kit.SettingsRule(c, p)
		kit.SettingsRow(c, p, tx.AgyAccountGcpLocationTitle(), tx.AgyAccountGcpLocationDesc(), func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				kit.SettingsTextField(c, "agy-account-gcp-loc", &form.gcpLocation, tx.AgyAccountGcpLocationTitle(), tx.AgyAccountGcpLocationPlaceholder(), 150)
				saveLoc := kit.SettingsButton(c, "agy-account-save-loc", p, tx.AgyAccountSaveAction()).
					Disabled(busy || !hasControlBackend)
				saveLoc.OnClick(func() {
					runTargetAgy("provider.auth.configure", map[string]any{
						"driver": agentproto.EngineAntigravity,
						"config": agentproto.AntigravityAuthConfig{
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
	st                agentproto.AntigravityStatus
	authURL           string
	waiting           bool
	needsKey          bool
	busy              bool
	hasControlBackend bool
	runTargetAgy      func(method string, payload any, timeout time.Duration, invalidate bool)
}

func antigravityAccountStatusDisplay(tx locales.Messages, p kit.Palette, st agentproto.AntigravityStatus) (string, ui.Color, bool) {
	phase := st.AuthState.Phase
	waiting := phase == agentproto.AntigravityAuthPhaseStarting || phase == agentproto.AntigravityAuthPhaseWaiting || phase == agentproto.AntigravityAuthPhaseVerifying
	switch {
	case waiting:
		statusText := tx.AgyStatusWaitingAuth()
		switch phase {
		case agentproto.AntigravityAuthPhaseStarting:
			statusText = tx.AgyStatusStartingAuth()
		case agentproto.AntigravityAuthPhaseVerifying:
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

func renderAntigravityAccountStatusActions(c *ui.Context, p kit.Palette, tx locales.Messages, props antigravityAccountActionProps) {
	services := c.Services()
	ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
		if props.waiting {
			if props.authURL != "" {
				kit.SettingsPrimaryButton(c, "agy-acct-open-url", p, tx.AgyBannerOpenLinkAction()).
					OnClick(func() { services.OpenURL(props.authURL) })
				kit.SettingsButton(c, "agy-acct-copy-url", p, tx.AgyBannerCopyLinkAction()).
					OnClick(func() { services.WriteClipboard(props.authURL) })
			}
			kit.SettingsButton(c, "agy-acct-cancel-login", p, tx.CodexBinCancelAction()).
				OnClick(func() {
					props.runTargetAgy("provider.auth.cancel", map[string]any{"driver": agentproto.EngineAntigravity}, 10*time.Second, false)
				})
			return
		}

		if props.st.Account.SignedIn {
			kit.SettingsButton(c, "agy-acct-refresh-models", p, tx.AgyAccountRefreshModelsAction()).
				Disabled(props.busy || !props.hasControlBackend || !props.st.Installed).
				OnClick(func() {
					props.runTargetAgy("provider.refresh", map[string]any{"driver": agentproto.EngineAntigravity, "refresh_models": true}, 30*time.Second, true)
				})
			kit.SettingsButton(c, "agy-acct-signout", p, tx.AgyAccountSignOutAction()).
				Disabled(props.busy || !props.hasControlBackend).
				OnClick(func() {
					props.runTargetAgy("provider.auth.logout", map[string]any{"driver": agentproto.EngineAntigravity}, 10*time.Second, false)
				})
			return
		}

		signInLbl := tx.AgyAccountSignInAction()
		if props.needsKey {
			signInLbl = tx.AgyAccountVerifyAction()
		}
		kit.SettingsPrimaryButton(c, "agy-acct-signin", p, signInLbl).
			Disabled(props.busy || !props.hasControlBackend || !props.st.Installed).
			OnClick(func() {
				props.runTargetAgy("provider.auth.login", map[string]any{"driver": agentproto.EngineAntigravity}, 20*time.Second, false)
			})
	})
}

func (a *app) antigravityAccountSettingsSection(c *ui.Context, p kit.Palette, card ui.Color) {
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
		form.authMethod = agentproto.NormalizeAntigravityAuthMethod(st.AuthConfig.Method)
		form.gcpProject = st.AuthConfig.GCPProject
		form.gcpLocation = st.AuthConfig.GCPLocation
	}
	if form.authMethod == "" {
		form.authMethod = agentproto.AntigravityAuthOAuthPersonal
	}

	methodOpts := []kit.SelectOption{
		{Value: agentproto.AntigravityAuthOAuthPersonal, Label: tx.AgyAccountMethodPersonal()},
		{Value: agentproto.AntigravityAuthOAuthBusiness, Label: tx.AgyAccountMethodBusiness()},
		{Value: agentproto.AntigravityAuthGeminiAPIKey, Label: tx.AgyAccountMethodApiKey()},
		{Value: agentproto.AntigravityAuthAgentPlatform, Label: tx.AgyAccountMethodVertex()},
	}

	hasControlBackend := a.gwMgr().HasControlBackendFor(previewSID)
	agyLoading := a.antigravityLoadingForServer(previewSID)
	if hasControlBackend && !loaded && !agyLoading {
		a.refreshAntigravityStatusForServerAsync(previewSID)
	}
	busy := form.busy || agyLoading

	kit.SettingsHeading(c, p, tx.AgyAccountHeading())
	kit.SettingsCard(c, card, func() {
		kit.SettingsRow(c, p, tx.AgyAccountMethodTitle(), tx.AgyAccountMethodDesc(), func() {
			sel := kit.SettingsSelect(c.Key("agy-account-method"), &form.authMethod, methodOpts).
				MinWidth(210).Label(tx.AgyAccountMethodTitle()).Disabled(busy || !hasControlBackend)
			sel.OnChange(func() {
				runTargetAgy("provider.auth.configure", map[string]any{
					"driver": agentproto.EngineAntigravity,
					"config": agentproto.AntigravityAuthConfig{
						Method:      form.authMethod,
						GCPProject:  form.gcpProject,
						GCPLocation: form.gcpLocation,
					},
				}, 10*time.Second, true)
			})
		})

		needsKey := form.authMethod == agentproto.AntigravityAuthGeminiAPIKey || form.authMethod == agentproto.AntigravityAuthAgentPlatform
		needsGCP := form.authMethod == agentproto.AntigravityAuthOAuthBusiness || form.authMethod == agentproto.AntigravityAuthAgentPlatform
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

		kit.SettingsRule(c, p)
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
						kit.RenderPixelOrbitSpinner(c, 11, c.Theme().Dark, p, disableMotion)
					} else {
						kit.RenderPixelStateDot(c, 8, dotColor, dotColor.Mix(ui.Hex("#ffffff"), 0.28), false, disableMotion)
					}
					ui.Text(c, statusText).FontSize(11.5).TextColor(p.Muted).SingleLine().Shrink(1)
				})
			})
			renderAntigravityAccountStatusActions(c, p, tx, antigravityAccountActionProps{
				st: st, authURL: authURL, waiting: waiting, needsKey: needsKey,
				busy: busy, hasControlBackend: hasControlBackend, runTargetAgy: runTargetAgy,
			})
		})

		if phase == agentproto.AntigravityAuthPhaseWaiting {
			kit.SettingsRule(c, p)
			kit.SettingsRow(c, p, tx.AgyAccountCallbackTitle(), tx.AgyAccountCallbackDesc(), func() {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					in := kit.SettingsTextField(c, "agy-acct-callback-url", &form.callbackURL, tx.AgyAccountCallbackTitle(), tx.AgyBannerCallbackPlaceholder(), 220)
					submitCB := func() {
						cb := strings.TrimSpace(form.callbackURL)
						if cb == "" {
							return
						}
						runTargetAgy("provider.auth.callback", map[string]any{"driver": agentproto.EngineAntigravity, "callback_url": cb}, 15*time.Second, false)
					}
					in.OnSubmit(submitCB)
					kit.SettingsPrimaryButton(c, "agy-acct-submit-cb", p, tx.AgyBannerSubmitCallbackAction()).
						Disabled(busy || strings.TrimSpace(form.callbackURL) == "").
						OnClick(submitCB)
				})
			})
		}

		errText := firstNonEmptyUIString(form.feedbackErr, st.AuthState.Message, st.Error)
		if errText != "" && (form.feedbackErr != "" || st.AuthState.Phase == agentproto.AntigravityAuthPhaseFailed || st.Error != "") {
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
