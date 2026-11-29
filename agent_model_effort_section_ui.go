package main

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
	"slices"
	"strconv"
	"strings"
)

type modelEffortFrameCtx struct {
	t                 *ui.Theme
	p                 kit.Palette
	tones             agentTones
	surf              kit.AgentSurfaceSpec
	tx                locales.Messages
	props             modelEffortPickerProps
	st                modelEffortPickerState
	attachFrom        ui.Anchor
	attachTo          ui.Anchor
	keyID             string
	popSID            string
	effEngine         string
	effModel          string
	shownEffort       string
	activeAgentLabel  string
	shownModelName    string
	scope             string
	q                 string
	sheet             bool
	sheetSearchActive bool
	canSwitchEngine   bool
	hasOrchestrations bool
	canCollapse       bool
	disableMotion     bool
	usableFavCount    int
	agents            []composerAgentSpec
	extraByID         map[string]composerAgentSpec
	favRows           []composerModelRowItem
	candidateRows     []composerModelRowItem
	visibleRows       []composerModelRowItem
	searchFocused     *bool
	setScope          func(string, bool)
}

func (a *app) resolveModelEffortCandidates(c *ui.Context, fc *modelEffortFrameCtx) {
	tx, props, st := fc.tx, fc.props, fc.st
	popSID, effEngine, effModel, canSwitchEngine := fc.popSID, fc.effEngine, fc.effModel, fc.canSwitchEngine

	scope := strings.TrimSpace(*st.scope)
	if scope == "" {
		switch {
		case props.activeOrchestrationID != "" && fc.hasOrchestrations:
			scope = composerScopeOrchestration
		case *st.favOnly:
			scope = composerScopeFavorites
		default:
			scope = effEngine
		}
	}
	if scope != composerScopeFavorites && !(scope == composerScopeOrchestration && fc.hasOrchestrations) {
		validAgent := false
		for _, ag := range fc.agents {
			if ag.ID == scope && (canSwitchEngine || ag.ID == effEngine) {
				validAgent = true
				break
			}
		}
		if !validAgent {
			if props.activeOrchestrationID != "" && fc.hasOrchestrations {
				scope = composerScopeOrchestration
			} else {
				scope = effEngine
			}
		}
	}
	*st.scope = scope
	*st.favOnly = scope == composerScopeFavorites
	fc.scope = scope

	fc.q = strings.ToLower(strings.TrimSpace(*st.query))
	fc.sheetSearchActive = fc.sheet && (ui.FocusedValue(c, fc.searchFocused) || *fc.searchFocused || fc.q != "")
	if props.modelDisplayFn != nil {
		fc.shownModelName = props.modelDisplayFn(effEngine, effModel)
	}
	if fc.shownModelName == "" {
		activeEngineModels := a.settingsCtrl().ModelSelectOptionsForEngine(tx, popSID, effEngine)
		hasEmptyOpt := false
		for _, opt := range activeEngineModels {
			if opt.Value == "" {
				hasEmptyOpt = true
				break
			}
		}
		fc.shownModelName = tx.AgentModelDefault()
		if effModel == "" && !hasEmptyOpt {
			if defMod, ok := a.settingsCtrl().ModelOptionForEngine(popSID, effEngine, ""); ok && strings.TrimSpace(defMod.DisplayName) != "" {
				fc.shownModelName = strings.TrimSpace(defMod.DisplayName)
			}
		}
		for _, opt := range activeEngineModels {
			if opt.Value == effModel && (effModel != "" || hasEmptyOpt) {
				fc.shownModelName = opt.Label
				break
			}
		}
	}

	var candidateRows []composerModelRowItem
	switch {
	case fc.q != "":
		q := fc.q
		candidateRows = a.searchComposerModelRows(tx, popSID, q, scope, effEngine, canSwitchEngine)
		if props.agentModelsFn != nil && len(props.extraAgents) > 0 {
			for _, ex := range props.extraAgents {
				for _, row := range props.agentModelsFn(ex.ID) {
					if strings.Contains(strings.ToLower(row.Label), q) ||
						strings.Contains(strings.ToLower(row.Value), q) ||
						strings.Contains(strings.ToLower(row.AgentLabel), q) {
						row.ShowAgent = true
						row.LockedOther = !canSwitchEngine && row.Engine != effEngine
						candidateRows = append(candidateRows, row)
					}
				}
			}
		}
		if fc.hasOrchestrations {
			orchMatchAll := strings.Contains("orchestration", q) || strings.Contains("编排", q)
			for _, orow := range props.orchestrations {
				if orchMatchAll ||
					strings.Contains(strings.ToLower(orow.Label), q) ||
					strings.Contains(strings.ToLower(orow.Value), q) ||
					strings.Contains(strings.ToLower(orow.Subtitle), q) ||
					strings.Contains(strings.ToLower(orow.AgentLabel), q) {
					orow.ShowAgent = true
					orow.LockedOther = false
					candidateRows = append(candidateRows, orow)
				}
			}
		}
	case scope == composerScopeFavorites:
		candidateRows = fc.favRows
	case scope == composerScopeOrchestration && fc.hasOrchestrations:
		candidateRows = props.orchestrations
	default:
		if props.agentModelsFn != nil {
			if _, isExtra := fc.extraByID[scope]; isExtra {
				candidateRows = props.agentModelsFn(scope)
			}
		}
		if candidateRows == nil {
			candidateRows = a.agentComposerModelRows(tx, popSID, scope)
		}
	}
	fc.candidateRows = candidateRows
	fc.canCollapse = !fc.sheet && *st.listOpen && fc.q == "" && scope != composerScopeFavorites && scope != composerScopeOrchestration && len(candidateRows) > 4
	fc.visibleRows = candidateRows
	if fc.canCollapse && !*st.expanded {
		fc.visibleRows = candidateRows[:4]
	}
}

func (a *app) bindModelEffortShortcuts(c *ui.Context, fc *modelEffortFrameCtx) {
	props, st := fc.props, fc.st
	shortcutRows := fc.visibleRows
	maxHotkeys := 4
	if !*st.listOpen && !fc.sheet {
		if fc.usableFavCount > 0 {
			shortcutRows = fc.favRows
			maxHotkeys = 9
		} else if props.activeOrchestrationID != "" && fc.hasOrchestrations {
			shortcutRows = props.orchestrations
		} else {
			if props.agentModelsFn != nil {
				if _, isExtra := fc.extraByID[fc.effEngine]; isExtra {
					shortcutRows = props.agentModelsFn(fc.effEngine)
				} else {
					shortcutRows = a.agentComposerModelRows(fc.tx, fc.popSID, fc.effEngine)
				}
			} else {
				shortcutRows = a.agentComposerModelRows(fc.tx, fc.popSID, fc.effEngine)
			}
			if len(shortcutRows) > 4 {
				shortcutRows = shortcutRows[:4]
			}
		}
	} else if fc.scope == composerScopeFavorites || fc.q != "" {
		maxHotkeys = 9
	}
	hotkeyIdx := 0
	for _, row := range shortcutRows {
		if row.LockedOther {
			continue
		}
		if hotkeyIdx >= maxHotkeys {
			break
		}
		rEng, rVal := row.Engine, row.Value
		c.OnWindowShortcut(ui.Cmd, ui.Key1+ui.Key(hotkeyIdx), func() {
			if props.onSelectModel != nil {
				props.onSelectModel(rEng, rVal, true)
			}
		})
		hotkeyIdx++
	}

	if *st.listOpen || fc.sheet {
		scopeOrder := []string{composerScopeFavorites}
		if fc.hasOrchestrations {
			scopeOrder = append(scopeOrder, composerScopeOrchestration)
		}
		for _, ag := range fc.agents {
			if fc.canSwitchEngine || ag.ID == fc.effEngine {
				scopeOrder = append(scopeOrder, ag.ID)
			}
		}
		if len(scopeOrder) > 1 {
			cycleScope := func(delta int) {
				curIdx := 0
				for idx, sid := range scopeOrder {
					if sid == fc.scope {
						curIdx = idx
						break
					}
				}
				nextIdx := (curIdx + delta + len(scopeOrder)) % len(scopeOrder)
				fc.setScope(scopeOrder[nextIdx], false)
			}
			c.OnWindowShortcut(ui.Cmd, ui.KeyBracketLeft, func() { cycleScope(-1) })
			c.OnWindowShortcut(ui.Cmd, ui.KeyBracketRight, func() { cycleScope(1) })
		}
	}
}

func (a *app) renderModelEffortFastControl(c *ui.Context, fc *modelEffortFrameCtx, btnSize float32, canFast, fastCooldown, isFast bool) {
	p, tones, surf, tx := fc.p, fc.tones, fc.surf, fc.tx
	caps := a.settingsCtrl().ProviderCapabilitiesForServer(fc.popSID, fc.effEngine)
	if !caps.SupportsFastMode || kit.IsSecondaryOptionalCLIDriver(fc.effEngine) {
		if !fc.sheet {
			ui.Box(c).Size(btnSize, btnSize).Shrink(0)
		}
	} else if !canFast || fastCooldown {
		tip := tx.AgentFastModeUnsupported()
		if fastCooldown {
			tip = tx.AgentFastModeCooldown()
		}
		ui.ButtonBase(c.Key("fast-mode-btn-"+fc.keyID)).
			Size(btnSize, btnSize).Radius(7).Center().Shrink(0).Opacity(0.38).Disabled(true).
			Label(tx.AgentFastMode()).Tooltip(tip).AccessSelected(false).
			Children(func() { agentBoltOutlineIcon.StandardView(c, tones.Tertiary) })
	} else {
		fastBtn := ui.ButtonBase(c.Key("fast-mode-btn-"+fc.keyID)).
			Size(btnSize, btnSize).Radius(7).Center().Shrink(0).
			Label(tx.AgentFastMode()).Tooltip(tx.AgentFastMode()).AccessSelected(isFast)
		fastCol := tones.Tertiary
		boltIcon := agentBoltOutlineIcon
		if fastBtn.Pressed() {
			fastBtn.Background(p.Pressed)
		} else if isFast {
			fastBtn.Background(p.AccentContainer)
			fastCol = p.Accent
			boltIcon = kit.AgentBoltIcon
		} else if kit.TouchHover(c, fastBtn) {
			fastBtn.Background(surf.RowHover)
			fastCol = tones.Secondary
		}
		fastBtn.Children(func() { boltIcon.StandardView(c, fastCol) })
		fastBtn.OnClick(func() {
			a.wsCtrl().TouchHapticSelection(c)
			if fc.props.onToggleFast != nil {
				fc.props.onToggleFast(!isFast)
			}
		})
	}
}

func (a *app) renderModelEffortResetControl(c *ui.Context, fc *modelEffortFrameCtx, btnSize float32) {
	p, tones, surf, tx := fc.p, fc.tones, fc.surf, fc.tx
	hasOverride := fc.props.hasOverride
	resetBtn := ui.ButtonBase(c.Key("model-reset-btn-"+fc.keyID)).
		Size(btnSize, btnSize).Radius(7).Center().Shrink(0).
		Label(tx.AgentResetModelEffort()).Tooltip(tx.AgentResetModelEffort()).
		Disabled(!hasOverride)
	resetCol := tones.Tertiary
	if !hasOverride {
		resetBtn.Opacity(0.32)
	} else if resetBtn.Pressed() {
		resetBtn.Background(p.Pressed)
		resetCol = p.Text
	} else if kit.TouchHover(c, resetBtn) {
		resetBtn.Background(surf.RowHover)
		resetCol = tones.Secondary
	}
	resetBtn.Children(func() { kit.AgentResetIcon.StandardView(c, resetCol) })
	resetBtn.OnClick(func() {
		a.wsCtrl().TouchHapticSelection(c)
		if fc.props.onReset != nil {
			fc.props.onReset()
		}
	})
}

func (a *app) renderModelEffortClaudeToggles(c *ui.Context, fc *modelEffortFrameCtx) {
	p, tones, surf, tx, props, keyID := fc.p, fc.tones, fc.surf, fc.tx, fc.props, fc.keyID
	modOpt, hasMod := a.settingsCtrl().ModelOptionForEngine(fc.popSID, fc.effEngine, fc.effModel)
	supports1M := hasMod && slices.Contains(modOpt.ContextWindows, "1m")
	supportsThinkToggle := hasMod && modOpt.SupportsThinkingToggle
	supportsUltra := hasMod && modOpt.SupportsUltracodeMode()
	var clSt agentproto.ClaudeStatus
	hasMultiInst := false
	if fc.effEngine == agentproto.EngineClaude && props.onSelectProviderInstance != nil {
		clSt, _ = a.settingsCtrl().ClaudeStatusForServer(fc.popSID)
		hasMultiInst = len(clSt.Config.Instances) > 1
	}
	if !supports1M && !supportsThinkToggle && !supportsUltra && !hasMultiInst {
		return
	}
	renderClaudePill := func(pillKey, label string, active bool, onClick func()) {
		btn := ui.ButtonBase(c.Key(pillKey)).Height(22).Padding(0, 8).Radius(6).Center().
			Label(label).AccessSelected(active)
		fg := tones.Secondary
		if active {
			btn.Background(p.AccentContainer).Border(0.5, p.Accent.Alpha(0.35))
			fg = p.AccentOnContainer
		} else if btn.Pressed() {
			btn.Background(p.Pressed)
		} else if btn.Hovered() {
			btn.Background(surf.RowHover)
		} else {
			btn.Background(surf.SegmentTrackBg).Border(0.5, surf.PopoverBorder)
		}
		btn.Children(func() { ui.Text(c, label).FontSize(11).FontWeight(500).TextColor(fg).SingleLine() })
		btn.OnClick(onClick)
	}
	ui.Row(c.Key("claude-extra-toggles-"+keyID)).FillWidth().Wrap().Gap(5).Justify(ui.Center).Padding(2, 0, 0, 0).Children(func() {
		if supports1M && props.onToggleContextWindow != nil {
			is1M := strings.EqualFold(strings.TrimSpace(props.contextWindow), "1m")
			renderClaudePill("claude-1m-"+keyID, tx.ClaudeOption1MContext(), is1M, func() {
				if is1M {
					props.onToggleContextWindow("200k")
				} else {
					props.onToggleContextWindow("1m")
				}
			})
		}
		if supportsThinkToggle && props.onToggleAlwaysThinking != nil {
			thinkOn := props.alwaysThinking == nil || *props.alwaysThinking
			renderClaudePill("claude-think-"+keyID, tx.ClaudeOptionThinking(), thinkOn, func() {
				next := !thinkOn
				props.onToggleAlwaysThinking(&next)
			})
		}
		if supportsUltra && props.onToggleUltracode != nil {
			renderClaudePill("claude-ultra-"+keyID, tx.ClaudeOptionUltracode(), props.ultracode, func() {
				props.onToggleUltracode(!props.ultracode)
			})
		}
		if hasMultiInst {
			curInst := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(props.providerInstanceID)), "claude:")
			if curInst == "" {
				curInst = strings.ToLower(strings.TrimSpace(clSt.Config.ActiveInstanceID))
			}
			for _, inst := range clSt.Config.Instances {
				item := inst
				lbl := strings.TrimSpace(item.Name)
				if lbl == "" {
					lbl = item.ID
				}
				isCur := strings.EqualFold(curInst, item.ID)
				renderClaudePill("claude-inst-"+keyID+"-"+item.ID, lbl, isCur, func() {
					props.onSelectProviderInstance("claude:" + item.ID)
				})
			}
		}
	})
}

func (a *app) renderModelEffortDrillControl(c *ui.Context, fc *modelEffortFrameCtx, allowDrill bool) {
	p, tones, surf, st := fc.p, fc.tones, fc.surf, fc.st
	keyID, popSID, effEngine := fc.keyID, fc.popSID, fc.effEngine
	if !allowDrill {
		ui.Row(c).Gap(4).AlignItems(ui.Center).MaxWidthPercent(100).Children(func() {
			kit.EngineBrandIcon(effEngine).DrawView(c, 11.5, tones.Secondary, 0, false).Shrink(0)
			ui.Text(c, fc.shownModelName).FontSize(12).TextColor(tones.Secondary).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
		})
		return
	}
	drillH, drillPadX, drillRadius := float32(22), float32(7), float32(6)
	if fc.sheet || kit.UsesTouchControls(c) {
		drillH, drillPadX, drillRadius = 32, 10, 8
	}
	modelDrillBtn := ui.ButtonBase(c.Key("model-drill-"+keyID)).
		Height(drillH).Padding(0, drillPadX).Radius(drillRadius).Gap(4).
		AlignItems(ui.Center).Justify(ui.Center).MinWidth(0).MaxWidthPercent(100).
		Label(fc.shownModelName)
	if modelDrillBtn.Pressed() {
		modelDrillBtn.Background(p.Pressed)
		if !fc.disableMotion {
			modelDrillBtn.Scale(0.98, 0.98)
		}
	} else if modelDrillBtn.Hovered() {
		modelDrillBtn.Background(surf.RowHover)
	}
	modelDrillBtn.Children(func() {
		kit.EngineBrandIcon(effEngine).DrawView(c, 11.5, tones.Secondary, 0, false).Shrink(0)
		ui.Text(c, fc.shownModelName).FontSize(12).TextColor(tones.Secondary).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
		agentChevronRight.StandardView(c, tones.Tertiary).Shrink(0)
	})
	modelDrillBtn.OnClick(func() {
		*st.listOpen = true
		*st.query = ""
		if fc.usableFavCount > 0 {
			*st.scope = composerScopeFavorites
			*st.favOnly = true
		} else {
			*st.scope = effEngine
			*st.favOnly = false
		}
		a.ensureModelCatalogForScopeAsync(popSID, *st.scope)
		if !fc.disableMotion {
			*st.stageChangedAt = c.Now()
		}
	})
}

func (a *app) renderModelEffortSection(c *ui.Context, fc *modelEffortFrameCtx, anchor, panel ui.Element, allowDrill bool) {
	t, p, tones, surf, tx, props, st := fc.t, fc.p, fc.tones, fc.surf, fc.tx, fc.props, fc.st
	keyID, popSID, effEngine, effModel := fc.keyID, fc.popSID, fc.effEngine, fc.effModel
	blkShim := &UIBlock{ID: keyID}

	var effortOpts []kit.SelectOption
	if props.effortOptionsFn != nil {
		effortOpts = props.effortOptionsFn(effEngine, effModel)
	} else {
		effortOpts = a.settingsCtrl().EffortSelectOptionsForEngine(tx, popSID, effEngine, effModel)
	}
	maxIdx := max(0, len(effortOpts)-1)
	activeIdx := 0
	for i, opt := range effortOpts {
		if opt.Value == fc.shownEffort {
			activeIdx = i
			break
		}
	}
	recEffort := ""
	if props.recEffortFn != nil {
		recEffort = props.recEffortFn(effEngine, effModel)
	} else {
		recEffort = a.settingsCtrl().DefaultEffortForEngineModel(popSID, effEngine, effModel)
	}
	recIdx := 0
	for i, opt := range effortOpts {
		if opt.Value == recEffort {
			recIdx = i
			break
		}
	}
	modelKey := effEngine + "|" + effModel + "|" + strconv.Itoa(len(effortOpts))
	now := c.Now()
	caps := a.settingsCtrl().ProviderCapabilitiesForServer(popSID, effEngine)
	lockedByUltrathink := caps.SupportsPromptUltrathink && props.promptUltrathink == "body"
	st.effortSlider.locked = lockedByUltrathink
	if len(effortOpts) > 0 {
		st.effortSlider.sync(modelKey, activeIdx, maxIdx, effortOpts, now, fc.disableMotion)
	}
	dx, dy := st.effortSlider.shakeAt(now, fc.disableMotion)
	if dx != 0 || dy != 0 {
		c.AnimationFrame()
	}
	if !fc.sheet && allowDrill {
		panel.Column().Width(effortCardWidth).MaxWidthPercent(94).
			Margin(4, 0, 4, 0).Padding(12, effortCardPadX, 14, effortCardPadX).Gap(10).Radius(16).
			Background(surf.PopoverBg).Border(1, surf.PopoverBorder).
			Shadow(0, 8, 26, 0, ui.RGBA(0, 0, 0, 0.24)).AttachEdgeMargin(10).
			AttachTo(anchor, fc.attachFrom, fc.attachTo).
			Label(tx.AgentModelPickerLabel())
		if dx != 0 || dy != 0 {
			panel.Translate(dx, dy)
		}
	}
	btnSize := float32(26)
	if fc.sheet {
		btnSize = 40
	}
	canFast := false
	if props.supportsFastFn != nil {
		canFast = props.supportsFastFn(effEngine, effModel)
	} else {
		canFast = a.settingsCtrl().ModelSupportsFastForEngine(popSID, effEngine, effModel)
	}
	fastCooldown := false
	if effEngine == agentproto.EngineClaude {
		if clSt, ok := a.settingsCtrl().ClaudeStatusForServer(popSID); ok && strings.EqualFold(strings.TrimSpace(clSt.FastModeState), "cooldown") {
			fastCooldown = true
		}
	}
	isFast := canFast && !fastCooldown && props.fastMode

	renderEffortBody := func() {
		ui.Row(c.Key("effort-header-" + keyID)).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
			if fc.sheet {
				ui.Row(c.Key("effort-header-left-" + keyID)).MinWidth(56).Gap(2).AlignItems(ui.Center).Justify(ui.Start).Shrink(0).Children(func() {
					a.renderModelEffortFastControl(c, fc, btnSize, canFast, fastCooldown, isFast)
					a.renderModelEffortResetControl(c, fc, btnSize)
				})
			} else {
				a.renderModelEffortFastControl(c, fc, btnSize, canFast, fastCooldown, isFast)
			}

			ui.Column(c.Key("effort-title-col-" + keyID)).Grow(1).MinWidth(0).
				AlignItems(ui.Center).Gap(2).Children(func() {
				activeLabel := kit.AgentEffortLabel(tx, fc.shownEffort)
				if activeIdx >= 0 && activeIdx < len(effortOpts) {
					activeLabel = effortOpts[activeIdx].Label
				}
				if activeLabel == "" {
					activeLabel = fc.shownModelName
				}
				a.renderEffortAnimatedTitle(c, t, p, st.effortSlider, activeLabel, now, fc.disableMotion)
				a.renderModelEffortDrillControl(c, fc, allowDrill)
			})

			if fc.sheet {
				doneBtn := ui.ButtonBase(c.Key("model-sheet-done-"+keyID)).
					Height(38).Padding(0, 14).Radius(19).Center().Shrink(0).
					Background(p.AccentContainer).Label(tx.AgentImageEditorDone())
				if doneBtn.Pressed() {
					doneBtn.Background(p.Pressed)
				}
				kit.ApplyTouchPressScale(c, doneBtn, 0.95, fc.disableMotion)
				doneBtn.Children(func() {
					ui.Text(c, tx.AgentImageEditorDone()).FontSize(13).FontWeight(600).TextColor(p.AccentOnContainer).SingleLine()
				})
				doneBtn.OnClick(func() {
					a.wsCtrl().TouchHapticLight(c)
					*fc.searchFocused = false
					*st.open = false
					*st.listOpen = false
					*st.query = ""
				})
			} else {
				a.renderModelEffortResetControl(c, fc, btnSize)
			}
		})

		if len(effortOpts) > 1 {
			renderSlider := func() {
				a.renderAgentPixelEffortSlider(c, agentEffortSliderArgs{
					t: t, p: p, tones: tones, surf: surf, tx: tx,
					blk: blkShim, s: st.effortSlider, opts: effortOpts,
					recIdx: recIdx, maxIdx: maxIdx, disableMotion: fc.disableMotion,
					onSelect: func(val string) {
						if lockedByUltrathink {
							return
						}
						if props.onSelectEffort != nil {
							props.onSelectEffort(val)
						}
					},
				})
			}
			sliderWrap := ui.Column(c.Key("effort-slider-wrap-" + keyID)).FillWidth().Gap(4)
			if lockedByUltrathink {
				sliderWrap.Opacity(0.55)
			}
			sliderWrap.Children(renderSlider)
			if lockedByUltrathink {
				ui.Row(c.Key("effort-ultra-lock-"+keyID)).FillWidth().Padding(4, 8).Radius(6).
					Background(p.AccentContainer).Border(0.5, p.Accent.Alpha(0.28)).
					Justify(ui.Center).AlignItems(ui.Center).Children(func() {
					ui.Text(c, tx.ClaudeEffortLockedByUltrathink()).FontSize(10.5).FontWeight(500).
						TextColor(p.AccentOnContainer).TextAlign(ui.Center).FillWidth().MinWidth(0)
				})
			}
		} else {
			ui.Row(c).FillWidth().Justify(ui.Center).Padding(2, 4, 0, 4).Children(func() {
				ui.Text(c, tx.ComposerPickerEffortAuto()).FontSize(11).TextColor(tones.Tertiary).SingleLine().Ellipsis("…")
			})
		}
	}
	if fc.sheet {
		ui.Column(c.Key("effort-sheet-section-" + keyID)).FillWidth().Gap(4).Children(renderEffortBody)
	} else {
		renderEffortBody()
	}
	a.renderModelEffortClaudeToggles(c, fc)
}

func (a *app) renderModelPickerSearchBar(c *ui.Context, fc *modelEffortFrameCtx) {
	p, tones, surf, tx, st, keyID := fc.p, fc.tones, fc.surf, fc.tx, fc.st, fc.keyID
	placeholder := tx.ComposerPickerSearchAllPlaceholder()
	if !fc.canSwitchEngine {
		placeholder = tx.AgentModelSearchPlaceholder()
	} else if fc.hasOrchestrations {
		placeholder = tx.ComposerPickerSearchWithOrchPlaceholder()
	}
	if fc.sheet {
		ui.Row(c.Key("model-picker-search-wrap-" + keyID)).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			searchRow := ui.Row(c.Key("model-picker-search-box-"+keyID)).Grow(1).MinWidth(0).Height(38).
				Padding(0, 10).Radius(10).Gap(6).AlignItems(ui.Center).
				Background(surf.SegmentTrackBg).Border(1, surf.PopoverBorder.Alpha(0.65))
			searchRow.Children(func() {
				agentSearchIcon.StandardView(c, tones.Tertiary).Shrink(0)
				in := ui.TextInputBase(c.Key("model-picker-search-"+keyID), st.query).
					FocusBind(fc.searchFocused, true).
					Grow(1).MinWidth(0).Height(34).
					FontSize(14).TextColor(p.Text).PlaceholderColor(tones.Tertiary).
					Placeholder(placeholder).Label(tx.AgentModelSearchPlaceholder())
				if in.Focused() {
					searchRow.Border(1, p.Accent.Alpha(0.75))
				}
				in.OnTextKey(func(k ui.TextKey) bool {
					if k.Key == ui.KeyEscape {
						*fc.searchFocused = false
						if *st.query != "" {
							*st.query = ""
							return true
						}
						*st.open = false
						*st.listOpen = false
						return true
					}
					return false
				})
				if *st.query != "" {
					clr := ui.ButtonBase(c.Key("model-picker-search-clear-"+keyID)).
						Size(28, 28).Radius(14).Center().Shrink(0).
						Label(tx.SidebarSearchClear())
					if clr.Pressed() {
						clr.Background(p.Pressed)
					}
					clr.Children(func() { kit.CloseIcon.DrawView(c, 12, tones.Tertiary, 0, false) })
					clr.OnClick(func() {
						a.wsCtrl().TouchHapticLight(c)
						*st.query = ""
					})
				}
			})
			if fc.sheetSearchActive {
				cancelBtn := ui.ButtonBase(c.Key("model-picker-search-cancel-"+keyID)).
					Height(38).Padding(0, 6).Radius(8).Center().Shrink(0).
					Label(tx.AgentRenameCancel())
				if cancelBtn.Pressed() {
					cancelBtn.Background(p.Pressed)
				}
				kit.ApplyTouchPressScale(c, cancelBtn, 0.96, fc.disableMotion)
				cancelBtn.Children(func() {
					ui.Text(c, tx.AgentRenameCancel()).FontSize(14).FontWeight(500).TextColor(p.Accent).SingleLine()
				})
				cancelBtn.OnClick(func() {
					a.wsCtrl().TouchHapticLight(c)
					*st.query = ""
					*fc.searchFocused = false
				})
			}
		})
		return
	}

	searchH := float32(28)
	searchRow := ui.Row(c.Key("model-picker-search-box-"+keyID)).FillWidth().Height(searchH).
		Padding(0, 6).Gap(6).AlignItems(ui.Center).
		BorderWidth(0, 0, 1, 0).BorderColor(surf.PopoverBorder)
	searchRow.Children(func() {
		agentSearchIcon.StandardView(c, tones.Tertiary).Shrink(0)
		in := ui.TextInputBase(c.Key("model-picker-search-"+keyID), st.query).
			Grow(1).MinWidth(0).Height(searchH - 4).
			FontSize(12.5).TextColor(p.Text).PlaceholderColor(tones.Tertiary).
			Placeholder(placeholder).Label(tx.AgentModelSearchPlaceholder())
		if autoFocus := ui.Local(in, "model-search-autofocus", func() bool { return false }); !*autoFocus {
			*autoFocus = true
			in.Focus()
		}
		if in.Focused() {
			searchRow.BorderColor(p.Accent)
		}
		in.OnTextKey(func(k ui.TextKey) bool {
			if k.Key == ui.KeyEscape {
				*st.open = false
				*st.listOpen = false
				*st.query = ""
				return true
			}
			return false
		})
	})
}
