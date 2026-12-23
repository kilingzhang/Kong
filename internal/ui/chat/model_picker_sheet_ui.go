package chat

import (
	"fmt"
	"hash/fnv"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
)

type modelPickerMemoKey struct{ keyID string }

const (
	modelMemoBitValid uint8 = 1 << iota
	modelMemoBitCanSwitch
	modelMemoBitExpanded
	modelMemoBitListOpen
	modelMemoBitSheet
	modelMemoBitHasOrch
	modelMemoBitCanCollapse
)

type modelPickerMemoCache struct {
	flags          uint8
	popSID         string
	scope          string
	query          string
	effEngine      string
	effModel       string
	activeOrchID   string
	orchCount      int
	locale         string
	favSig         uint64
	catalogSig     uint64
	shownModelName string
	usableFavCount int
	agents         []ComposerAgentSpec
	extraByID      map[string]ComposerAgentSpec
	favRows        []composerModelRowItem
	candidateRows  []composerModelRowItem
	visibleRows    []composerModelRowItem
}

type modelPickerRowMetrics struct {
	rowH          float32
	starSize      float32
	rowPadEnd     float32
	itemRadius    float32
	itemPadX      float32
	itemGap       float32
	labelFontSize float32
	subFontSize   float32
}

func computeModelPickerSignatures(a *Controller, popSID string, agents []ComposerAgentSpec, extraModelsFn func(string) []composerModelRowItem, extraAgents []ComposerAgentSpec) (favSig, catalogSig uint64) {
	fh := fnv.New64a()
	for _, item := range a.gwMgr.FavoriteModelsForServer(popSID) {
		_, _ = fh.Write([]byte(item))
		_, _ = fh.Write([]byte{0})
	}
	ch := fnv.New64a()
	for _, ag := range agents {
		_, _ = ch.Write([]byte(ag.ID))
		_, _ = ch.Write([]byte{':'})
		opts := a.Host.ModelsForEngine(popSID, ag.ID)
		inst, known := a.Host.EngineInstalledStatusForServer(popSID, ag.ID)
		loading := a.Host.ModelCatalogLoadingForEngine(popSID, ag.ID)
		_, _ = fmt.Fprintf(ch, "%d,%v,%v,%v;", len(opts), inst, known, loading)
	}
	if extraModelsFn != nil {
		for _, ex := range extraAgents {
			_, _ = fmt.Fprintf(ch, "ex:%s=%d;", ex.ID, len(extraModelsFn(ex.ID)))
		}
	}
	return fh.Sum64(), ch.Sum64()
}

func (a *Controller) renderModelPickerRowItem(c *ui.Context, fc *modelEffortFrameCtx, row composerModelRowItem, rm modelPickerRowMetrics, showShortcut string) {
	p, tones, surf, tx, props, st := fc.P, fc.Tones, fc.Surf, fc.Tx, fc.props, fc.st
	keyID := fc.KeyID
	isActive := false
	if row.IsOrchestration {
		isActive = row.Value == props.activeOrchestrationID
	} else {
		isActive = props.activeOrchestrationID == "" && row.Engine == fc.effEngine && row.Value == fc.EffModel
	}
	isFav := a.gwMgr.IsFavoriteEngineModelForServer(fc.popSID, row.Engine, row.Value)
	slugSuffix := row.Value
	if slugSuffix == "" {
		slugSuffix = "default"
	}
	keySuffix := row.Engine + "-" + slugSuffix
	rEng, rVal, lockedRow := row.Engine, row.Value, row.LockedOther
	curRowH := rm.rowH
	if row.Subtitle != "" {
		curRowH = 44
		if fc.sheet {
			curRowH = 56
		}
	}
	ui.Row(c.Key("model-row-" + keyID + "-" + keySuffix)).FillWidth().MinHeight(curRowH).PaddingEnd(rm.rowPadEnd).Gap(2).AlignItems(ui.Center).Children(func() {
		item := ui.ButtonBase(c.Key("model-opt-"+keyID+"-"+keySuffix)).
			MinHeight(curRowH).Grow(1).MinWidth(0).Radius(rm.itemRadius).Padding(0, rm.itemPadX).Gap(rm.itemGap).
			AlignItems(ui.Center).Justify(ui.Start).
			Role(ui.RoleOption).Label(row.Label).AccessSelected(isActive).Disabled(lockedRow)
		if lockedRow {
			item.Opacity(0.42).Tooltip(tx.ComposerPickerAgentLockedFmt(fc.activeAgentLabel))
		} else if item.Pressed() {
			item.Background(p.Pressed)
			if !fc.DisableMotion && !kit.UsesTouchControls(c) {
				item.Scale(0.99, 0.99)
			}
		} else if isActive {
			item.Background(surf.RowSelected)
			if fc.sheet {
				item.Border(0.5, p.Accent.Alpha(0.28))
			}
		} else if kit.TouchHover(c, item) {
			item.Background(surf.RowSelected)
		}
		item.Children(func() {
			iconCol := tones.Secondary
			if isActive {
				iconCol = p.Accent
			}
			renderModelPickerIconSlot(c, func() {
				if row.IsOrchestration {
					row.AgentIcon.StandardView(c, iconCol)
				} else if row.ShowAgent {
					row.AgentIcon.DrawView(c, 13, iconCol, 0, false)
				} else if row.Value == "" {
					kit.AgentSparkIcon.StandardView(c, p.Accent)
				} else {
					row.AgentIcon.DrawView(c, 12.5, iconCol, 0, false)
				}
			})
			if row.Subtitle != "" {
				ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
					ui.Row(c).Gap(5).AlignItems(ui.Center).MinWidth(0).Children(func() {
						lbl := ui.Text(c, row.Label).FontSize(rm.labelFontSize).Shrink(1).MinWidth(0).SingleLine().Ellipsis("…").TextColor(p.Text)
						if isActive {
							lbl.FontWeight(kit.WeightStrong)
							kit.AgentCheckIcon.StandardView(c, p.Accent).Shrink(0)
						}
					})
					ui.Text(c, row.Subtitle).FontSize(rm.subFontSize).TextColor(tones.Tertiary).SingleLine().Ellipsis("…").MinWidth(0)
				})
			} else {
				lbl := ui.Text(c, row.Label).FontSize(rm.labelFontSize).Shrink(1).MinWidth(0).SingleLine().Ellipsis("…").TextColor(p.Text)
				if isActive {
					lbl.FontWeight(kit.WeightStrong)
					kit.AgentCheckIcon.StandardView(c, p.Accent).Shrink(0)
				}
				ui.Box(c).Grow(1).MinWidth(4)
			}
			if row.ShowAgent {
				ui.Text(c, row.AgentLabel).FontSize(kit.FontCaption).TextColor(tones.Tertiary).SingleLine().Shrink(0)
			}
			if agentSliceHasModality(row.Modalities, "image") {
				ui.Box(c.Key("model-mod-vis-" + keyID + "-" + keySuffix)).Shrink(0).
					Label(tx.AgentModalityVision()).Tooltip(tx.AgentModalityVision()).Children(func() { kit.AgentVisionIcon.StandardView(c, tones.Tertiary) })
			}
			if agentSliceHasModality(row.Modalities, "audio") {
				ui.Box(c.Key("model-mod-aud-" + keyID + "-" + keySuffix)).Shrink(0).
					Label(tx.AgentModalityAudio()).Tooltip(tx.AgentModalityAudio()).Children(func() { kit.AudioWaveIcon.StandardView(c, tones.Tertiary) })
			}
			if showShortcut != "" {
				ui.Text(c, showShortcut).FontSize(kit.FontCaption).FontFeatures("tnum").TextColor(tones.Tertiary).SingleLine().Shrink(0)
			}
		})
		item.OnClick(func() {
			a.Host.TouchHapticSelection(c)
			*fc.searchFocused = false
			if props.OnSelectModel != nil {
				props.OnSelectModel(rEng, rVal, fc.sheet)
			}
		})
		if row.IsOrchestration && props.onConfigureOrchestration != nil {
			cfgBtn := ui.ButtonBase(c.Key("model-orch-cfg-"+keyID+"-"+keySuffix)).
				Size(rm.starSize, rm.starSize).Radius(8).Center().Shrink(0).
				Label(tx.SchedOrcConfigureRolesAction()).Tooltip(tx.SchedOrcConfigureRolesAction())
			if cfgBtn.Pressed() {
				cfgBtn.Background(p.Pressed)
			} else if kit.TouchHover(c, cfgBtn) {
				cfgBtn.Background(surf.RowHover)
			}
			kit.ApplyTouchPressScale(c, cfgBtn, 0.90, fc.DisableMotion)
			cfgBtn.Children(func() { kit.SettingsIcon.StandardView(c, tones.Tertiary) }).OnClick(func() {
				a.Host.TouchHapticSelection(c)
				*st.Open = false
				*st.ListOpen = false
				*st.Query = ""
				props.onConfigureOrchestration()
			})
		}
		starLbl, starIcon, starCol := tx.AgentModelFavoriteAdd(), kit.AgentStarOutlineIcon, tones.Tertiary
		if isFav {
			starLbl, starIcon, starCol = tx.AgentModelFavoriteRemove(), kit.AgentStarFilledIcon, p.Accent
		}
		starBtn := ui.ButtonBase(c.Key("model-star-"+keyID+"-"+keySuffix)).
			Size(rm.starSize, rm.starSize).Radius(8).Center().Shrink(0).
			Label(starLbl).Tooltip(starLbl).AccessSelected(isFav)
		if starBtn.Pressed() {
			starBtn.Background(p.Pressed)
		} else if kit.TouchHover(c, starBtn) {
			starBtn.Background(surf.RowHover)
		}
		kit.ApplyTouchPressScale(c, starBtn, 0.88, fc.DisableMotion)
		starBtn.Children(func() { starIcon.StandardView(c, starCol) })
		starBtn.OnClick(func() {
			a.Host.TouchHapticLight(c)
			a.gwMgr.ToggleFavoriteEngineModelForServer(fc.popSID, rEng, rVal)
		})
	})
}

func (a *Controller) renderModelPickerRows(c *ui.Context, fc *modelEffortFrameCtx, scrollY, viewH float32) {
	scope, q := fc.Scope, fc.q
	scopeLoading := q == "" && scope != ComposerScopeFavorites && scope != ComposerScopeOrchestration && a.Host.ModelCatalogLoadingForEngine(fc.popSID, scope)
	if len(fc.visibleRows) == 0 {
		a.renderModelPickerEmptyState(c, fc, scopeLoading, viewH)
		return
	}
	rm := modelPickerRowMetrics{
		rowH: 30, starSize: 26, rowPadEnd: 12, itemRadius: 6, itemPadX: 8, itemGap: 6, labelFontSize: kit.FontBody, subFontSize: kit.FontCaption,
	}
	if fc.sheet {
		rm = modelPickerRowMetrics{
			rowH: 46, starSize: 44, rowPadEnd: 8, itemRadius: 10, itemPadX: 10, itemGap: 8, labelFontSize: kit.FontReading, subFontSize: kit.FontLabel,
		}
	}
	maxHotkeys := 4
	if scope == ComposerScopeFavorites || q != "" {
		maxHotkeys = 9
	}
	shortcuts := make([]string, len(fc.visibleRows))
	if !fc.sheet {
		hotkeyIdx := 0
		for i, row := range fc.visibleRows {
			if !row.LockedOther && hotkeyIdx < maxHotkeys {
				shortcuts[i] = kit.PlatformCmdKeyText("⌘", "Ctrl+") + strconv.Itoa(hotkeyIdx+1)
				hotkeyIdx++
			}
		}
	}
	rowGap := float32(2)
	if fc.sheet {
		rowGap = 4
	}
	kit.RenderVirtualChunks(c, kit.VirtualChunkOpts{
		CacheKey:  "model-rows-" + fc.KeyID + "-" + scope,
		KeySig:    fc.KeyID + "|" + scope + "|" + q + "|" + strconv.Itoa(len(fc.visibleRows)),
		Total:     len(fc.visibleRows),
		ChunkSize: 8,
		ScrollY:   scrollY,
		SectionY:  0,
		ViewH:     viewH,
		Gap:       rowGap,
		Overscan:  max(float32(200), viewH*0.5),
		FillWidth: true,
		EstRowH: func(i int) float32 {
			if fc.visibleRows[i].Subtitle != "" {
				if fc.sheet {
					return 56
				}
				return 44
			}
			return rm.rowH
		},
		RenderRow: func(i int) {
			a.renderModelPickerRowItem(c, fc, fc.visibleRows[i], rm, shortcuts[i])
		},
	})
	a.renderModelPickerRowsFooter(c, fc, scopeLoading)
}

func (a *Controller) renderModelEffortMobileSheet(c *ui.Context, fc *modelEffortFrameCtx, anchor, panel ui.Element) {
	p, tones, surf, tx, props, st := fc.P, fc.Tones, fc.Surf, fc.Tx, fc.props, fc.st
	keyID := fc.KeyID
	sheetFadeCol := surf.PopoverBg
	sheetFadeCol.A = 255
	renderSheetScopePills := func() {
		scopeScrollSt := ui.Local(c.Root(), "model-sheet-scope-st-"+keyID, func() ui.ScrollState { return ui.ScrollState{} })
		scopeWrap := ui.Box(c.Key("model-sheet-scope-wrap-"+keyID)).FillWidth().Margin(0, -14)
		scopeWrap.Children(func() {
			sc := ui.ScrollHorizontal(c.Key("model-sheet-scope-scroll-"+keyID)).FillWidth().
				TrackScroll(scopeScrollSt).ScrollbarAxes(false, false)
			sc.Children(func() {
				ui.Row(c).Gap(6).Padding(2, 16).AlignItems(ui.Center).Children(func() {
					renderSheetPill := func(pillKey, scopeID, label string, icon kit.IconRef, isStar bool, badge int, locked bool) {
						active := fc.Scope == scopeID && fc.q == ""
						pill := ui.ButtonBase(c.Key(pillKey)).Height(34).Padding(0, 12).Radius(17).Gap(5).
							Shrink(0).AlignItems(ui.Center).Justify(ui.Center).
							Label(label).AccessSelected(active).Disabled(locked)
						iconCol, txtCol := tones.Tertiary, tones.Secondary
						if locked {
							pill.Opacity(0.42)
						} else if pill.Pressed() {
							pill.Background(p.Pressed)
							txtCol = p.Text
						} else if active {
							pill.Background(surf.SegmentActiveBg).Border(1, p.Accent.Alpha(0.35))
							iconCol, txtCol = p.Accent, p.Text
						} else {
							pill.Background(surf.SegmentTrackBg)
						}
						if !locked {
							kit.ApplyTouchPressScale(c, pill, 0.95, fc.DisableMotion)
						}
						pill.Children(func() {
							if isStar {
								icon.StandardView(c, iconCol).Shrink(0)
							} else {
								icon.DrawView(c, 13, iconCol, 0, false).Shrink(0)
							}
							lbl := ui.Text(c, label).FontSize(kit.FontBody).SingleLine().TextColor(txtCol)
							if active {
								lbl.FontWeight(kit.WeightStrong)
							}
							if badge > 0 {
								ui.Text(c, strconv.Itoa(badge)).FontSize(kit.FontCaption).FontFeatures("tnum").TextColor(tones.Tertiary).SingleLine()
							}
						})
						pill.OnClick(func() {
							a.Host.TouchHapticSelection(c)
							*st.Query = ""
							*fc.searchFocused = false
							fc.setScope(scopeID, true)
						})
					}
					favStar := kit.AgentStarOutlineIcon
					if fc.usableFavCount > 0 || fc.Scope == ComposerScopeFavorites {
						favStar = kit.AgentStarFilledIcon
					}
					renderSheetPill("model-sheet-fav-"+keyID, ComposerScopeFavorites, tx.AgentModelFavorites(), favStar, true, len(fc.favRows), false)
					if fc.hasOrchestrations {
						renderSheetPill("model-sheet-orch-"+keyID, ComposerScopeOrchestration, tx.ComposerPickerOrchestration(), kit.AgentPlanRunIcon, true, len(props.orchestrations), false)
					}
					orderedAgents := make([]ComposerAgentSpec, 0, len(fc.agents))
					for _, ag := range fc.agents {
						if ag.ID == fc.effEngine {
							orderedAgents = append(orderedAgents, ag)
						}
					}
					for _, ag := range fc.agents {
						if ag.ID != fc.effEngine {
							orderedAgents = append(orderedAgents, ag)
						}
					}
					for _, ag := range orderedAgents {
						locked := !fc.CanSwitchEngine && ag.ID != fc.effEngine
						renderSheetPill("model-sheet-ag-"+keyID+"-"+ag.ID, ag.ID, ag.Label, ag.Icon, false, 0, locked)
					}
				})
			})
			if scopeScrollSt.X > 2 {
				ui.Box(c).Absolute().Left(0).Top(0).Bottom(0).Width(14).IgnoreInput(true).
					LinearGradient(ui.LinearGradient{Angle: 90, Stops: []ui.GradientStop{
						{Color: sheetFadeCol, At: 0},
						{Color: sheetFadeCol.Alpha(0), At: 1},
					}})
			}
			ui.Box(c).Absolute().Right(0).Top(0).Bottom(0).Width(14).IgnoreInput(true).
				LinearGradient(ui.LinearGradient{Angle: 90, Stops: []ui.GradientStop{
					{Color: sheetFadeCol.Alpha(0), At: 0},
					{Color: sheetFadeCol, At: 1},
				}})
		})
	}

	sheetScrollSt := ui.Local(c.Root(), "model-sheet-rows-scroll-st-"+keyID, func() ui.ScrollState { return ui.ScrollState{} })
	if a.Host.Viewport().IsShort() && a.Host.Viewport().UsableW >= 540 {
		ui.Row(c.Key("model-effort-sheet-landscape-" + keyID)).FillWidth().Grow(1).MinHeight(0).Gap(14).Children(func() {
			ui.Scroll(c.Key("model-effort-land-left-" + keyID)).WidthPercent(44).FillHeight().MinHeight(0).Children(func() {
				ui.Column(c).FillWidth().Gap(8).Padding(0, 0, 8, 0).Children(func() { a.renderModelEffortSection(c, fc, anchor, panel, false) })
			})
			ui.Box(c).Width(0.5).FillHeight().Shrink(0).Background(surf.PopoverBorder)
			ui.Column(c.Key("model-effort-land-right-" + keyID)).Grow(1).MinWidth(0).FillHeight().MinHeight(0).Gap(8).Children(func() {
				renderSheetScopePills()
				a.renderModelPickerSearchBar(c, fc)
				rowsScroll := ui.Scroll(c.Key("model-effort-land-rows-" + keyID)).FillWidth().Grow(1).MinHeight(0).TrackScroll(sheetScrollSt).Clip()
				viewH := rowsScroll.LayoutBounds().H
				if viewH <= 0 {
					viewH = 280
				}
				rowsScroll.Children(func() {
					ui.Column(c).FillWidth().Gap(3).Padding(6, 0, 8, 0).Children(func() { a.renderModelPickerRows(c, fc, sheetScrollSt.Y, viewH) })
				})
				a.renderModelPickerRefreshFooter(c, fc, "landscape")
			})
		})
		return
	}

	ui.Column(c.Key("model-effort-sheet-top-" + keyID)).FillWidth().Shrink(0).Gap(8).Children(func() {
		if !fc.sheetSearchActive {
			a.renderModelEffortSection(c, fc, anchor, panel, false)
			ui.Box(c).Height(0.5).FillWidth().Background(surf.PopoverBorder)
			renderSheetScopePills()
		}
		a.renderModelPickerSearchBar(c, fc)
	})
	rowsScroll := ui.Scroll(c.Key("model-effort-sheet-scroll-"+keyID)).FillWidth().Grow(1).MinHeight(0).TrackScroll(sheetScrollSt).ScrollbarAxes(false, true).Clip()
	viewH := rowsScroll.LayoutBounds().H
	if viewH <= 0 {
		viewH = 380
	}
	rowsScroll.Children(func() {
		ui.Column(c).FillWidth().Gap(4).Padding(6, 0, 14, 0).Children(func() { a.renderModelPickerRows(c, fc, sheetScrollSt.Y, viewH) })
	})
	a.renderModelPickerRefreshFooter(c, fc, "sheet")
}

func (a *Controller) populateModelEffortPopoverCached(c *ui.Context, fc *modelEffortFrameCtx) {
	props, st, tx := fc.props, fc.st, fc.Tx
	popSID, effEngine, effModel, canSwitchEngine := fc.popSID, fc.effEngine, fc.EffModel, fc.CanSwitchEngine

	agents := a.AvailableComposerAgents(tx, popSID)
	favSig, catSig := computeModelPickerSignatures(a, popSID, agents, props.agentModelsFn, props.extraAgents)
	memo := ui.Local(c.Root(), modelPickerMemoKey{keyID: fc.KeyID}, func() modelPickerMemoCache { return modelPickerMemoCache{} })
	loc := a.Host.EffectiveLocale(c)

	var curFlags uint8 = modelMemoBitValid
	if canSwitchEngine {
		curFlags |= modelMemoBitCanSwitch
	}
	if *st.Expanded {
		curFlags |= modelMemoBitExpanded
	}
	if *st.ListOpen {
		curFlags |= modelMemoBitListOpen
	}
	if fc.sheet {
		curFlags |= modelMemoBitSheet
	}
	if len(props.orchestrations) > 0 {
		curFlags |= modelMemoBitHasOrch
	}

	rawScope := strings.TrimSpace(*st.Scope)
	rawQuery := strings.TrimSpace(*st.Query)
	const compareMask = modelMemoBitValid | modelMemoBitCanSwitch | modelMemoBitExpanded | modelMemoBitListOpen | modelMemoBitSheet | modelMemoBitHasOrch
	if (memo.flags&compareMask) == curFlags &&
		memo.popSID == popSID &&
		memo.scope == rawScope &&
		memo.query == rawQuery &&
		memo.effEngine == effEngine &&
		memo.effModel == effModel &&
		memo.activeOrchID == props.activeOrchestrationID &&
		memo.orchCount == len(props.orchestrations) &&
		memo.locale == loc &&
		memo.favSig == favSig &&
		memo.catalogSig == catSig {
		if rawScope != "" {
			*st.Scope = memo.scope
			*st.FavOnly = memo.scope == ComposerScopeFavorites
		}
		activeAgentLabel := a.Host.EngineDisplayLabel(tx, effEngine)
		if ex, ok := memo.extraByID[effEngine]; ok && ex.Label != "" {
			activeAgentLabel = ex.Label
		}
		fc.activeAgentLabel = activeAgentLabel
		fc.shownModelName = memo.shownModelName
		fc.Scope = memo.scope
		fc.q = strings.ToLower(rawQuery)
		fc.sheetSearchActive = fc.sheet && (ui.FocusedValue(c, fc.searchFocused) || *fc.searchFocused || fc.q != "")
		fc.hasOrchestrations = len(props.orchestrations) > 0
		fc.canCollapse = memo.flags&modelMemoBitCanCollapse != 0
		fc.usableFavCount = memo.usableFavCount
		fc.agents = memo.agents
		fc.extraByID = memo.extraByID
		fc.favRows = memo.favRows
		fc.candidateRows = memo.candidateRows
		fc.visibleRows = memo.visibleRows
		return
	}

	if effEngine != "" {
		hasEff := false
		for _, ag := range agents {
			if ag.ID == effEngine {
				hasEff = true
				break
			}
		}
		if !hasEff {
			allowUnlisted := !canSwitchEngine || strings.HasPrefix(props.KeyID, "profile-") || props.KeyID == "sched-task"
			if !allowUnlisted {
				inst, known := a.Host.EngineInstalledStatusForServer(popSID, effEngine)
				allowUnlisted = inst || (!known && !kit.IsSecondaryOptionalCLIDriver(effEngine))
			}
			if allowUnlisted {
				agents = append(agents, ComposerAgentSpec{
					ID: effEngine, Label: a.Host.EngineDisplayLabel(tx, effEngine),
					Icon: kit.EngineBrandIcon(effEngine), Installed: true,
				})
			}
		}
	}
	extraByID := make(map[string]ComposerAgentSpec, len(props.extraAgents))
	for _, ex := range props.extraAgents {
		dup := false
		for _, ag := range agents {
			if ag.ID == ex.ID {
				dup = true
				break
			}
		}
		if !dup {
			agents = append(agents, ex)
		}
		extraByID[ex.ID] = ex
	}
	activeAgentLabel := a.Host.EngineDisplayLabel(tx, effEngine)
	if ex, ok := extraByID[effEngine]; ok && ex.Label != "" {
		activeAgentLabel = ex.Label
	}
	hasOrchestrations := len(props.orchestrations) > 0
	favRows := a.FavoriteComposerModelRows(tx, popSID, canSwitchEngine, effEngine)
	if hasOrchestrations {
		for _, orow := range props.orchestrations {
			if a.gwMgr.IsFavoriteEngineModelForServer(popSID, ComposerScopeOrchestration, orow.Value) {
				orow.ShowAgent = true
				orow.LockedOther = false
				favRows = append(favRows, orow)
			}
		}
	}
	if props.agentModelsFn != nil && len(props.extraAgents) > 0 {
		for _, ex := range props.extraAgents {
			for _, row := range props.agentModelsFn(ex.ID) {
				if a.gwMgr.IsFavoriteEngineModelForServer(popSID, row.Engine, row.Value) {
					row.ShowAgent = true
					row.LockedOther = !canSwitchEngine && row.Engine != effEngine
					favRows = append(favRows, row)
				}
			}
		}
	}
	usableFavCount := 0
	for _, fr := range favRows {
		if !fr.LockedOther {
			usableFavCount++
		}
	}
	fc.activeAgentLabel = activeAgentLabel
	fc.hasOrchestrations = hasOrchestrations
	fc.usableFavCount = usableFavCount
	fc.agents = agents
	fc.extraByID = extraByID
	fc.favRows = favRows
	a.resolveModelEffortCandidates(c, fc)

	if fc.canCollapse {
		curFlags |= modelMemoBitCanCollapse
	}
	*memo = modelPickerMemoCache{
		flags:          curFlags,
		popSID:         popSID,
		scope:          fc.Scope,
		query:          rawQuery,
		effEngine:      effEngine,
		effModel:       effModel,
		activeOrchID:   props.activeOrchestrationID,
		orchCount:      len(props.orchestrations),
		locale:         loc,
		favSig:         favSig,
		catalogSig:     catSig,
		shownModelName: fc.shownModelName,
		usableFavCount: fc.usableFavCount,
		agents:         fc.agents,
		extraByID:      fc.extraByID,
		favRows:        fc.favRows,
		candidateRows:  fc.candidateRows,
		visibleRows:    fc.visibleRows,
	}
	_ = time.Second
}
