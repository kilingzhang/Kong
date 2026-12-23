package chat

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
	T                 *ui.Theme
	P                 kit.Palette
	Tones             kit.AgentTones
	Surf              kit.AgentSurfaceSpec
	Tx                locales.Messages
	props             ModelEffortPickerProps
	st                ModelEffortPickerState
	AttachFrom        ui.Anchor
	AttachTo          ui.Anchor
	KeyID             string
	popSID            string
	effEngine         string
	EffModel          string
	ShownEffort       string
	activeAgentLabel  string
	shownModelName    string
	Scope             string
	q                 string
	sheet             bool
	sheetSearchActive bool
	CanSwitchEngine   bool
	hasOrchestrations bool
	canCollapse       bool
	DisableMotion     bool
	usableFavCount    int
	agents            []ComposerAgentSpec
	extraByID         map[string]ComposerAgentSpec
	favRows           []composerModelRowItem
	candidateRows     []composerModelRowItem
	visibleRows       []composerModelRowItem
	searchFocused     *bool
	setScope          func(string, bool)
}

func (a *Controller) resolveModelEffortCandidates(c *ui.Context, fc *modelEffortFrameCtx) {
	tx, props, st := fc.Tx, fc.props, fc.st
	popSID, effEngine, effModel, canSwitchEngine := fc.popSID, fc.effEngine, fc.EffModel, fc.CanSwitchEngine

	scope := strings.TrimSpace(*st.Scope)
	if scope == "" {
		switch {
		case props.activeOrchestrationID != "" && fc.hasOrchestrations:
			scope = ComposerScopeOrchestration
		case *st.FavOnly:
			scope = ComposerScopeFavorites
		default:
			scope = effEngine
		}
	}
	if scope != ComposerScopeFavorites && !(scope == ComposerScopeOrchestration && fc.hasOrchestrations) {
		validAgent := false
		for _, ag := range fc.agents {
			if ag.ID == scope && (canSwitchEngine || ag.ID == effEngine) {
				validAgent = true
				break
			}
		}
		if !validAgent {
			if props.activeOrchestrationID != "" && fc.hasOrchestrations {
				scope = ComposerScopeOrchestration
			} else {
				scope = effEngine
			}
		}
	}
	*st.Scope = scope
	*st.FavOnly = scope == ComposerScopeFavorites
	fc.Scope = scope

	fc.q = strings.ToLower(strings.TrimSpace(*st.Query))
	fc.sheetSearchActive = fc.sheet && (ui.FocusedValue(c, fc.searchFocused) || *fc.searchFocused || fc.q != "")
	if props.ModelDisplayFn != nil {
		fc.shownModelName = props.ModelDisplayFn(effEngine, effModel)
	}
	if fc.shownModelName == "" {
		activeEngineModels := a.Host.ModelSelectOptionsForEngine(tx, popSID, effEngine)
		hasEmptyOpt := false
		for _, opt := range activeEngineModels {
			if opt.Value == "" {
				hasEmptyOpt = true
				break
			}
		}
		fc.shownModelName = tx.AgentModelDefault()
		if effModel == "" && !hasEmptyOpt {
			if defMod, ok := a.Host.ModelOptionForEngine(popSID, effEngine, ""); ok && strings.TrimSpace(defMod.DisplayName) != "" {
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
	case scope == ComposerScopeFavorites:
		candidateRows = fc.favRows
	case scope == ComposerScopeOrchestration && fc.hasOrchestrations:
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
	fc.canCollapse = !fc.sheet && *st.ListOpen && fc.q == "" && scope != ComposerScopeFavorites && scope != ComposerScopeOrchestration && len(candidateRows) > 4
	fc.visibleRows = candidateRows
	if fc.canCollapse && !*st.Expanded {
		fc.visibleRows = candidateRows[:4]
	}
}

func (a *Controller) bindModelEffortShortcuts(c *ui.Context, fc *modelEffortFrameCtx) {
	props, st := fc.props, fc.st
	shortcutRows := fc.visibleRows
	maxHotkeys := 4
	if !*st.ListOpen && !fc.sheet {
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
					shortcutRows = a.agentComposerModelRows(fc.Tx, fc.popSID, fc.effEngine)
				}
			} else {
				shortcutRows = a.agentComposerModelRows(fc.Tx, fc.popSID, fc.effEngine)
			}
			if len(shortcutRows) > 4 {
				shortcutRows = shortcutRows[:4]
			}
		}
	} else if fc.Scope == ComposerScopeFavorites || fc.q != "" {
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
			if props.OnSelectModel != nil {
				props.OnSelectModel(rEng, rVal, true)
			}
		})
		hotkeyIdx++
	}

	if *st.ListOpen || fc.sheet {
		scopeOrder := []string{ComposerScopeFavorites}
		if fc.hasOrchestrations {
			scopeOrder = append(scopeOrder, ComposerScopeOrchestration)
		}
		for _, ag := range fc.agents {
			if fc.CanSwitchEngine || ag.ID == fc.effEngine {
				scopeOrder = append(scopeOrder, ag.ID)
			}
		}
		if len(scopeOrder) > 1 {
			cycleScope := func(delta int) {
				curIdx := 0
				for idx, sid := range scopeOrder {
					if sid == fc.Scope {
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

func (a *Controller) renderModelEffortFastControl(c *ui.Context, fc *modelEffortFrameCtx, btnSize float32, canFast, fastCooldown, isFast bool) {
	p, tones, surf, tx := fc.P, fc.Tones, fc.Surf, fc.Tx
	caps := a.Host.ProviderCapabilitiesForServer(fc.popSID, fc.effEngine)
	if !caps.SupportsFastMode || kit.IsSecondaryOptionalCLIDriver(fc.effEngine) {
		if !fc.sheet {
			ui.Box(c).Size(btnSize, btnSize).Shrink(0)
		}
	} else if !canFast || fastCooldown {
		tip := tx.AgentFastModeUnsupported()
		if fastCooldown {
			tip = tx.AgentFastModeCooldown()
		}
		ui.ButtonBase(c.Key("fast-mode-btn-"+fc.KeyID)).
			Size(btnSize, btnSize).Radius(7).Center().Shrink(0).Opacity(0.38).Disabled(true).
			Label(tx.AgentFastMode()).Tooltip(tip).AccessSelected(false).
			Children(func() { kit.AgentBoltOutlineIcon.StandardView(c, tones.Tertiary) })
	} else {
		fastBtn := ui.ButtonBase(c.Key("fast-mode-btn-"+fc.KeyID)).
			Size(btnSize, btnSize).Radius(7).Center().Shrink(0).
			Label(tx.AgentFastMode()).Tooltip(tx.AgentFastMode()).AccessSelected(isFast)
		fastCol := tones.Tertiary
		boltIcon := kit.AgentBoltOutlineIcon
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
			a.Host.TouchHapticSelection(c)
			if fc.props.OnToggleFast != nil {
				fc.props.OnToggleFast(!isFast)
			}
		})
	}
}

func (a *Controller) renderModelEffortResetControl(c *ui.Context, fc *modelEffortFrameCtx, btnSize float32) {
	p, tones, surf, tx := fc.P, fc.Tones, fc.Surf, fc.Tx
	hasOverride := fc.props.HasOverride
	resetBtn := ui.ButtonBase(c.Key("model-reset-btn-"+fc.KeyID)).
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
		a.Host.TouchHapticSelection(c)
		if fc.props.OnReset != nil {
			fc.props.OnReset()
		}
	})
}

func (a *Controller) renderModelEffortClaudeToggles(c *ui.Context, fc *modelEffortFrameCtx) {
	p, tones, surf, tx, props, keyID := fc.P, fc.Tones, fc.Surf, fc.Tx, fc.props, fc.KeyID
	modOpt, hasMod := a.Host.ModelOptionForEngine(fc.popSID, fc.effEngine, fc.EffModel)
	supports1M := hasMod && slices.Contains(modOpt.ContextWindows, "1m")
	supportsThinkToggle := hasMod && modOpt.SupportsThinkingToggle
	supportsUltra := hasMod && modOpt.SupportsUltracodeMode()
	var clSt agentproto.ClaudeStatus
	hasMultiInst := false
	if fc.effEngine == agentproto.EngineClaude && props.OnSelectProviderInstance != nil {
		clSt, _ = a.Host.ClaudeStatusForServer(fc.popSID)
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
		btn.Children(func() {
			ui.Text(c, label).FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).TextColor(fg).SingleLine()
		})
		btn.OnClick(onClick)
	}
	ui.Row(c.Key("claude-extra-toggles-"+keyID)).FillWidth().Wrap().Gap(5).Justify(ui.Center).Padding(2, 0, 0, 0).Children(func() {
		if supports1M && props.OnToggleContextWindow != nil {
			is1M := strings.EqualFold(strings.TrimSpace(props.ContextWindow), "1m")
			renderClaudePill("claude-1m-"+keyID, tx.ClaudeOption1MContext(), is1M, func() {
				if is1M {
					props.OnToggleContextWindow("200k")
				} else {
					props.OnToggleContextWindow("1m")
				}
			})
		}
		if supportsThinkToggle && props.OnToggleAlwaysThinking != nil {
			thinkOn := props.AlwaysThinking == nil || *props.AlwaysThinking
			renderClaudePill("claude-think-"+keyID, tx.ClaudeOptionThinking(), thinkOn, func() {
				next := !thinkOn
				props.OnToggleAlwaysThinking(&next)
			})
		}
		if supportsUltra && props.OnToggleUltracode != nil {
			renderClaudePill("claude-ultra-"+keyID, tx.ClaudeOptionUltracode(), props.Ultracode, func() {
				props.OnToggleUltracode(!props.Ultracode)
			})
		}
		if hasMultiInst {
			curInst := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(props.ProviderInstanceID)), "claude:")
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
					props.OnSelectProviderInstance("claude:" + item.ID)
				})
			}
		}
	})
}

func (a *Controller) renderModelEffortDrillControl(c *ui.Context, fc *modelEffortFrameCtx, allowDrill bool) {
	p, tones, surf, st := fc.P, fc.Tones, fc.Surf, fc.st
	keyID, popSID, effEngine := fc.KeyID, fc.popSID, fc.effEngine
	if !allowDrill {
		ui.Row(c).Gap(4).AlignItems(ui.Center).MaxWidthPercent(100).Children(func() {
			kit.EngineBrandIcon(effEngine).DrawView(c, 11.5, tones.Secondary, 0, false).Shrink(0)
			ui.Text(c, fc.shownModelName).FontSize(kit.FontLabel).TextColor(tones.Secondary).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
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
		if !fc.DisableMotion && !kit.UsesTouchControls(c) {
			modelDrillBtn.Scale(0.98, 0.98)
		}
	} else if modelDrillBtn.Hovered() {
		modelDrillBtn.Background(surf.RowHover)
	}
	modelDrillBtn.Children(func() {
		kit.EngineBrandIcon(effEngine).DrawView(c, 11.5, tones.Secondary, 0, false).Shrink(0)
		ui.Text(c, fc.shownModelName).FontSize(kit.FontLabel).TextColor(tones.Secondary).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
		kit.AgentChevronRight.StandardView(c, tones.Tertiary).Shrink(0)
	})
	modelDrillBtn.OnClick(func() {
		*st.ListOpen = true
		*st.Query = ""
		if fc.usableFavCount > 0 {
			*st.Scope = ComposerScopeFavorites
			*st.FavOnly = true
		} else {
			*st.Scope = effEngine
			*st.FavOnly = false
		}
		a.EnsureModelCatalogForScopeAsync(popSID, *st.Scope)
		if !fc.DisableMotion {
			*st.StageChangedAt = c.Now()
		}
	})
}

func (a *Controller) renderModelEffortSection(c *ui.Context, fc *modelEffortFrameCtx, anchor, panel ui.Element, allowDrill bool) {
	t, p, tones, surf, tx, props, st := fc.T, fc.P, fc.Tones, fc.Surf, fc.Tx, fc.props, fc.st
	keyID, popSID, effEngine, effModel := fc.KeyID, fc.popSID, fc.effEngine, fc.EffModel
	blkShim := &kit.UIBlock{ID: keyID}

	var effortOpts []kit.SelectOption
	if props.EffortOptionsFn != nil {
		effortOpts = props.EffortOptionsFn(effEngine, effModel)
	} else {
		effortOpts = a.Host.EffortSelectOptionsForEngine(tx, popSID, effEngine, effModel)
	}
	maxIdx := max(0, len(effortOpts)-1)
	activeIdx := 0
	for i, opt := range effortOpts {
		if opt.Value == fc.ShownEffort {
			activeIdx = i
			break
		}
	}
	recEffort := ""
	if props.RecEffortFn != nil {
		recEffort = props.RecEffortFn(effEngine, effModel)
	} else {
		recEffort = a.Host.DefaultEffortForEngineModel(popSID, effEngine, effModel)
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
	caps := a.Host.ProviderCapabilitiesForServer(popSID, effEngine)
	lockedByUltrathink := caps.SupportsPromptUltrathink && props.promptUltrathink == "body"
	st.EffortSlider.locked = lockedByUltrathink
	if len(effortOpts) > 0 {
		st.EffortSlider.sync(modelKey, activeIdx, maxIdx, effortOpts, now, fc.DisableMotion)
	}
	dx, dy := st.EffortSlider.shakeAt(now, fc.DisableMotion)
	if dx != 0 || dy != 0 {
		c.AnimationFrame()
	}
	if !fc.sheet && allowDrill {
		panel.Column().Width(effortCardWidth).MaxWidthPercent(94).
			Margin(4, 0, 4, 0).Padding(12, effortCardPadX, 14, effortCardPadX).Gap(10).Radius(16).
			Background(surf.PopoverBg).Border(1, surf.PopoverBorder).
			Shadow(0, 8, 26, 0, ui.RGBA(0, 0, 0, 0.24)).AttachEdgeMargin(10).
			AttachTo(anchor, fc.AttachFrom, fc.AttachTo).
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
	if props.SupportsFastFn != nil {
		canFast = props.SupportsFastFn(effEngine, effModel)
	} else {
		canFast = a.Host.ModelSupportsFastForEngine(popSID, effEngine, effModel)
	}
	fastCooldown := false
	if effEngine == agentproto.EngineClaude {
		if clSt, ok := a.Host.ClaudeStatusForServer(popSID); ok && strings.EqualFold(strings.TrimSpace(clSt.FastModeState), "cooldown") {
			fastCooldown = true
		}
	}
	isFast := canFast && !fastCooldown && props.FastMode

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
				activeLabel := kit.AgentEffortLabel(tx, fc.ShownEffort)
				if activeIdx >= 0 && activeIdx < len(effortOpts) {
					activeLabel = effortOpts[activeIdx].Label
				}
				if activeLabel == "" {
					activeLabel = fc.shownModelName
				}
				a.renderEffortAnimatedTitle(c, t, p, st.EffortSlider, activeLabel, now, fc.DisableMotion)
				a.renderModelEffortDrillControl(c, fc, allowDrill)
			})

			if fc.sheet {
				doneBtn := ui.ButtonBase(c.Key("model-sheet-done-"+keyID)).
					Height(38).Padding(0, 14).Radius(19).Center().Shrink(0).
					Background(p.AccentContainer).Label(tx.AgentImageEditorDone())
				if doneBtn.Pressed() {
					doneBtn.Background(p.Pressed)
				}
				kit.ApplyTouchPressScale(c, doneBtn, 0.95, fc.DisableMotion)
				doneBtn.Children(func() {
					ui.Text(c, tx.AgentImageEditorDone()).FontSize(kit.FontBody).FontWeight(kit.WeightStrong).TextColor(p.AccentOnContainer).SingleLine()
				})
				doneBtn.OnClick(func() {
					a.Host.TouchHapticLight(c)
					*fc.searchFocused = false
					*st.Open = false
					*st.ListOpen = false
					*st.Query = ""
				})
			} else {
				a.renderModelEffortResetControl(c, fc, btnSize)
			}
		})

		if len(effortOpts) > 1 {
			renderSlider := func() {
				a.renderAgentPixelEffortSlider(c, agentEffortSliderArgs{
					T: t, P: p, Tones: tones, Surf: surf, Tx: tx,
					Blk: blkShim, s: st.EffortSlider, opts: effortOpts,
					recIdx: recIdx, maxIdx: maxIdx, DisableMotion: fc.DisableMotion,
					onSelect: func(val string) {
						if lockedByUltrathink {
							return
						}
						if props.OnSelectEffort != nil {
							props.OnSelectEffort(val)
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
					ui.Text(c, tx.ClaudeEffortLockedByUltrathink()).FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).
						TextColor(p.AccentOnContainer).TextAlign(ui.Center).FillWidth().MinWidth(0)
				})
			}
		} else {
			ui.Row(c).FillWidth().Justify(ui.Center).Padding(2, 4, 0, 4).Children(func() {
				ui.Text(c, tx.ComposerPickerEffortAuto()).FontSize(kit.FontCaption).TextColor(tones.Tertiary).SingleLine().Ellipsis("…")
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

func (a *Controller) renderModelPickerSearchBar(c *ui.Context, fc *modelEffortFrameCtx) {
	p, tones, surf, tx, st, keyID := fc.P, fc.Tones, fc.Surf, fc.Tx, fc.st, fc.KeyID
	// Placeholders from the most to the least specific; the input shows the
	// first that fits its width, since a placeholder cannot ellipsize.
	placeholders := []string{tx.ComposerPickerSearchAllPlaceholder(), tx.AgentModelSearchPlaceholder()}
	if !fc.CanSwitchEngine {
		placeholders = placeholders[1:]
	} else if fc.hasOrchestrations {
		placeholders = append([]string{tx.ComposerPickerSearchWithOrchPlaceholder()}, placeholders...)
	}
	fitPlaceholder := func(inputW, size float32) string {
		if inputW <= 0 {
			return placeholders[0]
		}
		for _, ph := range placeholders {
			if w, _ := c.MeasureText(0, ui.Span{Text: ph, Size: size}); w <= inputW-4 {
				return ph
			}
		}
		return placeholders[len(placeholders)-1]
	}
	if fc.sheet {
		ui.Row(c.Key("model-picker-search-wrap-" + keyID)).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			searchRow := ui.Row(c.Key("model-picker-search-box-"+keyID)).Grow(1).MinWidth(0).Height(38).
				Padding(0, 10).Radius(10).Gap(6).AlignItems(ui.Center).
				Background(surf.SegmentTrackBg).Border(1, surf.PopoverBorder.Alpha(0.65))
			searchRow.Children(func() {
				kit.AgentSearchIcon.StandardView(c, tones.Tertiary).Shrink(0)
				in := ui.TextInputBase(c.Key("model-picker-search-"+keyID), st.Query).
					FocusBind(fc.searchFocused, true).
					Grow(1).MinWidth(0).Height(34).
					FontSize(kit.FontReading).TextColor(p.Text).PlaceholderColor(tones.Tertiary).
					Label(tx.AgentModelSearchPlaceholder())
				in.Placeholder(fitPlaceholder(in.LayoutBounds().W, 14))
				if in.Focused() {
					searchRow.Border(1, p.Accent.Alpha(0.75))
				}
				in.OnTextKey(func(k ui.TextKey) bool {
					if k.Key == ui.KeyEscape {
						*fc.searchFocused = false
						if *st.Query != "" {
							*st.Query = ""
							return true
						}
						*st.Open = false
						*st.ListOpen = false
						return true
					}
					return false
				})
				if *st.Query != "" {
					clr := ui.ButtonBase(c.Key("model-picker-search-clear-"+keyID)).
						Size(28, 28).Radius(14).Center().Shrink(0).
						Label(tx.SidebarSearchClear())
					if clr.Pressed() {
						clr.Background(p.Pressed)
					}
					clr.Children(func() { kit.CloseIcon.DrawView(c, 12, tones.Tertiary, 0, false) })
					clr.OnClick(func() {
						a.Host.TouchHapticLight(c)
						*st.Query = ""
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
				kit.ApplyTouchPressScale(c, cancelBtn, 0.96, fc.DisableMotion)
				cancelBtn.Children(func() {
					ui.Text(c, tx.AgentRenameCancel()).FontSize(kit.FontReading).FontWeight(kit.WeightMedium).TextColor(p.Accent).SingleLine()
				})
				cancelBtn.OnClick(func() {
					a.Host.TouchHapticLight(c)
					*st.Query = ""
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
		kit.AgentSearchIcon.StandardView(c, tones.Tertiary).Shrink(0)
		in := ui.TextInputBase(c.Key("model-picker-search-"+keyID), st.Query).
			Grow(1).MinWidth(0).Height(searchH - 4).
			FontSize(kit.FontBody).TextColor(p.Text).PlaceholderColor(tones.Tertiary).
			Label(tx.AgentModelSearchPlaceholder())
		in.Placeholder(fitPlaceholder(in.LayoutBounds().W, 12.5))
		if autoFocus := ui.Local(in, "model-search-autofocus", func() bool { return false }); !*autoFocus {
			*autoFocus = true
			in.Focus()
		}
		if in.Focused() {
			searchRow.BorderColor(p.Accent)
		}
		in.OnTextKey(func(k ui.TextKey) bool {
			if k.Key == ui.KeyEscape {
				*st.Open = false
				*st.ListOpen = false
				*st.Query = ""
				return true
			}
			return false
		})
	})
}
