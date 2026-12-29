package chat

import (
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/pixelart"
	worktreeui "kong/internal/ui/chat/worktree"
	"kong/internal/ui/kit"
	"kong/locales"
)

type composerModelEffortControlArgs struct {
	T             *ui.Theme
	P             kit.Palette
	Tones         kit.AgentTones
	Surf          kit.AgentSurfaceSpec
	Tx            locales.Messages
	Blk           *kit.UIBlock
	Pv            *PaneView
	Sv            *SessionView
	metaSID       string
	effEngine     string
	EffModel      string
	ShownEffort   string
	metaCtrlH     float32
	isFast        bool
	compactDocked bool
	compactSide   bool
	DisableMotion bool
}

func (a *Controller) agentComposerModelDisplayLabel(tx locales.Messages, serverID, engine, effModel string) string {
	modelLabel := tx.AgentModelDefault()
	if effModel != "" {
		modelLabel = effModel
		if a != nil && a.Host != nil {
			for _, opt := range a.Host.ModelSelectOptionsForEngine(tx, serverID, engine) {
				if opt.Value == effModel {
					modelLabel = opt.Label
					break
				}
			}
		}
	} else if a != nil && a.Host != nil && !a.Host.ProviderCapabilitiesForServer(serverID, engine).SupportsDeveloperInstructions {
		if defMod, ok := a.Host.ModelOptionForEngine(serverID, engine, ""); ok && strings.TrimSpace(defMod.DisplayName) != "" {
			modelLabel = strings.TrimSpace(defMod.DisplayName)
		}
	}
	return modelLabel
}

func (a *Controller) renderComposerModelEffortControl(c *ui.Context, args composerModelEffortControlArgs) {
	t, p, tones, surf, tx := args.T, args.P, args.Tones, args.Surf, args.Tx
	blk, pv, sv, metaSID := args.Blk, args.Pv, args.Sv, args.metaSID
	effEngine, effModel, shownEffort := args.effEngine, args.EffModel, args.ShownEffort
	compactDocked, compactSideChat := args.compactDocked, args.compactSide
	desktopRow := !a.Host.Viewport().DockedComposer
	disableMotion := args.DisableMotion

	modelLabel := a.agentComposerModelDisplayLabel(tx, metaSID, effEngine, effModel)
	effortLabel := kit.AgentEffortLabel(tx, shownEffort)
	combinedLabel := modelLabel
	if effortLabel != "" {
		combinedLabel = modelLabel + " · " + effortLabel
	}
	curSess := ""
	if blk != nil {
		curSess = blk.SessionID
	}
	curLoc := a.Host.EffectiveLocale(c)
	shown := &pv.effortShown
	if shown.label == "" || shown.sess != curSess || shown.locale != curLoc {
		*shown = paneEffortShown{label: effortLabel, sess: curSess, locale: curLoc}
	} else if shown.label != effortLabel {
		before, at := shown.label, c.Now()
		if disableMotion {
			before, at = "", time.Time{}
		}
		shown.label, shown.before, shown.at = effortLabel, before, at
	}

	mePadX := float32(7)
	meGap := float32(4)
	meMaxW := float32(260)
	if compactSideChat {
		mePadX = 4
		meGap = 3
	} else if compactDocked {
		mePadX = 8
		meGap = 4
		meMaxW = 220
		if a.Host.Viewport().KeyboardOpen {
			meMaxW = 180
		}
	}
	activeOrchID, _ := a.ActivePaneOrchestration(blk, pv, sv)
	orchActive := activeOrchID != ""
	ultraActive := a.Host.ProviderCapabilitiesForServer(metaSID, effEngine).SupportsPromptUltrathink && (strings.EqualFold(strings.TrimSpace(shownEffort), "ultrathink") || pv.cachedPromptUltrathink() != "none")
	meBtn := ui.ButtonBase(c.Key("composer-model-effort-"+blk.ID)).
		Height(args.metaCtrlH).Padding(0, mePadX).Radius(8).Gap(meGap).
		MinWidth(kit.WorkspaceControlSize(c, 0)).Shrink(1).AlignItems(ui.Center).KeepFocus()
	if orchActive {
		combinedLabel = tx.SchedOrcCapsuleLabel()
	}
	meBtn.Label(combinedLabel).AccessSelected(pv.PickerUI.ModelPickerOpen || orchActive)
	if desktopRow {
		meBtn.Tooltip(combinedLabel)
	}
	if meBtn.Pressed() {
		meBtn.Background(p.Pressed)
	} else if pv.PickerUI.ModelPickerOpen {
		meBtn.Background(surf.RowSelected)
	} else if meBtn.Hovered() {
		meBtn.Background(surf.RowHover)
	} else if orchActive {
		meBtn.Background(p.Accent.Alpha(0.10)).Border(1, p.Accent.Alpha(0.30))
	} else if ultraActive {
		meBtn.Background(p.AccentContainer.Alpha(0.75)).Border(0.75, p.Accent.Alpha(0.38))
	} else if compactDocked {
		meBtn.Background(p.SurfaceSubtle)
	}
	kit.ApplySmoothWidthTransition(c, meBtn)
	kit.ApplyTouchPressScale(c, meBtn, 0.97, disableMotion)
	meBtn.Children(func() {
		if orchActive {
			kit.AgentPlanRunIcon.StandardView(c, p.Accent).Shrink(0)
			ui.Text(c, tx.SchedOrcCapsuleLabel()).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine().Ellipsis("…").MaxWidth(meMaxW).Shrink(1).MinWidth(0)
			return
		}
		iconCol := tones.Secondary
		if ultraActive {
			iconCol = p.Accent
		}
		if args.isFast && a.Host.ModelSupportsFastForEngine(metaSID, effEngine, effModel) {
			kit.AgentBoltIcon.StandardView(c, p.Accent).Shrink(0)
		} else {
			kit.EngineBrandIcon(effEngine).DrawView(c, 13, iconCol, 0, false).Shrink(0)
		}
		ui.Text(c, modelLabel).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine().Ellipsis("…").MaxWidth(meMaxW).Shrink(1).MinWidth(0)
		if effortLabel != "" && !compactSideChat {
			effCol := tones.Secondary
			if ultraActive {
				effCol = p.Accent
			}
			renderEffort := func() {
				ui.Text(c, "·").FontSize(kit.FontLabel).TextColor(tones.Tertiary).SingleLine().Shrink(0)
				kit.RenderHD2DStaggeredText(c, pixelart.StaggeredTextSpec{Key: "composer-effort-lbl-" + blk.ID, PrevText: shown.before, Text: effortLabel, ChangedAt: shown.at, FontSize: kit.FontLabel, Weight: kit.WeightRegular, Color: effCol, DisableMotion: disableMotion})
			}
			if desktopRow {
				ui.Row(c.Key("composer-effort-group-" + blk.ID)).Gap(meGap).AlignItems(ui.Center).Shrink(0).Children(renderEffort)
			} else {
				renderEffort()
			}
		}
	})
	meBtn.OnClick(func() {
		a.Host.TouchHapticSelection(c)
		pv.PickerUI.ModelPickerOpen = !pv.PickerUI.ModelPickerOpen
		pv.PickerUI.ModelListOpen = orchActive && pv.PickerUI.ModelPickerOpen
		pv.PickerUI.ModelPickerQuery = ""
		if pv.PickerUI.ModelPickerOpen {
			if kit.IsPhoneWorkspace(c) {
				a.Host.BlurFocusedInputs(c)
			}
			if orchActive {
				pv.PickerUI.ModelPickerScope = ComposerScopeOrchestration
				pv.PickerUI.modelPickerFavOnly = false
			}
			pv.PickerUI.ModelPickerOpenedAt = c.Now()
			a.EnsureModelCatalogsForServerAsync(metaSID)
		} else {
			pv.PickerUI.ModelPickerOpenedAt = time.Time{}
		}
	})
	if !pv.PickerUI.ModelPickerOpen {
		pv.PickerUI.ModelPickerOpenedAt = time.Time{}
		if pv.PickerUI.ModelListOpen {
			pv.PickerUI.ModelListOpen = false
		}
		if pv.PickerUI.ModelPickerQuery != "" {
			pv.PickerUI.ModelPickerQuery = ""
		}
	}
	a.renderAgentModelEffortPopover(c, meBtn, AgentComposerDeckArgs{T: t, P: p, Tones: tones, Tx: tx, Blk: blk, Pv: pv, EffModel: effModel, ShownEffort: shownEffort})
}

func (a *Controller) renderAgentBottomContextStrip(c *ui.Context, args agentBottomContextStripArgs) {
	t, p, tones, tx := args.T, args.P, args.Tones, args.Tx
	blk, pv, sv, proj, hasProj := args.Blk, args.Pv, args.Sv, args.Proj, args.HasProj
	effModel, shownEffort, effSandbox := args.EffModel, args.ShownEffort, args.effSandbox
	columnWidth, sideChatRow := args.columnWidth, args.sideChatRow
	disableMotion := a.Host.AgentMotionDisabled(c)
	surf := a.Host.AgentSurfaces(t, p)
	isFast := a.AgentPaneFastMode(pv)
	branch, isRepo := a.AgentGitBranchForProject(proj)
	isSideChat := false
	if blk != nil && blk.SessionID != "" {
		if sess, ok := a.AgentFindSession(blk.SessionID); ok {
			isSideChat = sess.IsHiddenChild()
		}
	}
	vp := a.Host.Viewport()
	compactDocked := vp.DockedComposer && vp.IsCompact()
	boundPhoneSession := compactDocked && blk != nil && blk.SessionID != "" && !isSideChat
	// Phone thread navigation header already renders host + branch + engine for
	// bound sessions and opens Thread Details on tap, leaving the bottom bar uncluttered.
	showFolderSelect := !isSideChat && !boundPhoneSession && (hasProj || len(a.AgentUserProjects()) > 0 || a.gwMgr.HasRemoteHosts())
	newHive := args.hive && blk != nil && blk.SessionID == ""
	talk, _ := a.TalkOf(blk) // a chat about a Workflow changes no files
	showBranch := !boundPhoneSession && !newHive && talk.About == "" && ((isRepo && branch != "") || len(proj.TrackedRepos) >= 2)
	// Reserve room for the model name before showing secondary labels in the side pane.
	compactSideChat := sideChatRow && columnWidth < 390
	iconOnlyBranch := sideChatRow && columnWidth < 280

	const minSingleRowWidth = 420
	const minGroupWidth = 320
	stackGroups := !vp.DockedComposer && !sideChatRow && (showFolderSelect || showBranch) &&
		columnWidth > 0 && columnWidth < minSingleRowWidth
	// The side chat footer already compacts and ellipsizes its model label.
	// Reserve scrollbar chrome only for full-width panes; the 8px track would
	// otherwise make the side composer taller and push it out of alignment.
	desktopOverflow := !vp.DockedComposer && !sideChatRow && columnWidth > 0 && columnWidth < minGroupWidth
	metaChildren := func() {
		metaCtrlH := a.composerMetaControlHeight(c)
		if showFolderSelect || showBranch {
			leftGap := float32(0)
			if compactDocked {
				leftGap = 4
			}
			leftMeta := ui.Row(c.Key("composer-meta-left-" + blk.ID)).Gap(leftGap).
				AlignItems(ui.Center).MinWidth(0).Shrink(1)
			if sideChatRow {
				leftMeta.Shrink(0)
			} else if !vp.DockedComposer && !stackGroups {
				leftMeta.Shrink(1.5)
			}
			leftMeta.Children(func() {
				if showFolderSelect {
					a.renderWhereChip(c.Key("composer-folder-"+blk.ID), whereChipArgs{T: t, P: p, Tones: tones, Tx: tx, Blk: blk, Pv: pv, Proj: proj})
				}
				if showBranch {
					if showFolderSelect && !compactDocked {
						ui.Text(c, "·").FontSize(kit.FontLabel).TextColor(tones.Tertiary).SingleLine().Shrink(0)
					}
					canSwitchBranch := !isSideChat && !proj.IsCreation()
					if canSwitchBranch {
						availW := a.Host.TDChatPaneWidth(blk.ID)
						if sideChatRow {
							availW = columnWidth
						}
						a.Host.WorktreeUI().RenderComposerControls(c, worktreeui.ControlsArgs{
							Theme: t, Palette: p, Tones: kit.AgentTones(tones), Surface: surf, Tx: tx,
							BlockID: blk.ID, SessionID: blk.SessionID, Picker: &pv.WtPicker,
							Project: proj, CurrentBranch: branch, MetaCtrlH: metaCtrlH,
							AvailableWidth: availW, CompactDocked: compactDocked,
							SideChatRow: sideChatRow, IconOnlyBranch: iconOnlyBranch,
						})
					} else {
						branchMaxW := float32(150)
						branchPadX := float32(4)
						branchGap := float32(3)
						branchEl := ui.Row(c.Key("composer-branch-" + blk.ID)).Height(metaCtrlH).AlignItems(ui.Center).MinWidth(0).
							Label(branch).Tooltip(tx.AgentGitBranchTooltip(branch))
						if compactDocked || sideChatRow {
							branchMaxW = 62
							branchPadX = 3
							branchGap = 2
							branchEl.Shrink(0)
						} else {
							branchEl.Shrink(1)
						}
						branchEl.Padding(0, branchPadX).Radius(6).Gap(branchGap).Children(func() {
							kit.AgentBranchIcon.StandardView(c, tones.Secondary).Shrink(0)
							if !iconOnlyBranch {
								ui.Text(c, branch).FontSize(kit.FontLabel).TextColor(tones.Secondary).SingleLine().Ellipsis("…").MaxWidth(branchMaxW).MinWidth(0)
							}
						})
					}
				}
				if pv.Issue != nil && blk.SessionID == "" {
					a.Host.RenderDraftTask(c, t, p, blk, metaCtrlH)
				}
			})
		}

		rightGap := float32(4)
		if compactDocked {
			rightGap = 6
		}
		rightMeta := ui.Row(c.Key("composer-meta-right-" + blk.ID)).Gap(rightGap).
			AlignItems(ui.Center).Justify(ui.End).MinWidth(0)
		if compactDocked && !showFolderSelect && !showBranch {
			rightMeta.Grow(1).Shrink(1).Justify(ui.SpaceBetween)
		} else if vp.DockedComposer {
			rightMeta.Shrink(0)
		} else if sideChatRow {
			rightMeta.Grow(1).Shrink(1)
		}
		rightMeta.Children(func() {
			effEngine := a.effectivePaneEngine(blk, pv)
			metaSID := a.paneExecutionServerID(blk, pv)
			projRoot := proj.RootPath
			if a.agentAwayServerID(blk, pv) != "" {
				// The path means nothing on the computer that runs the agent.
				projRoot = ""
			}
			a.renderComposerMetaRightCluster(c, composerMetaRightArgs{
				T: t, P: p, Tones: tones, Surf: surf, Tx: tx,
				Blk: blk, Pv: pv, Sv: sv, ProjRoot: projRoot,
				MetaSID: metaSID, EffEngine: effEngine, EffModel: effModel,
				ShownEffort: shownEffort, EffSandbox: effSandbox,
				MetaCtrlH: metaCtrlH, IsFast: isFast,
				CompactDocked: compactDocked, CompactSideChat: compactSideChat,
				WrapActionsRow: compactDocked && !showFolderSelect && !showBranch,
				DisableMotion:  disableMotion, NewHive: newHive,
			})
		})
	}
	renderMeta := func(row ui.Element) {
		row.Padding(0, 2)
		if stackGroups {
			row.Column().Gap(2).AlignItems(ui.Stretch)
		} else {
			row.Gap(6).Justify(ui.SpaceBetween).AlignItems(ui.Center)
		}
		row.Children(metaChildren)
	}
	if compactDocked && a.composerShowsHideKeyboard(pv) {
		// The strip scrolls sideways when its labels are long. The button that
		// puts the keyboard away stays in sight at the edge.
		ui.Row(c.Key("composer-meta-kb-row-" + blk.ID)).FillWidth().MinWidth(0).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Box(c.Key("composer-meta-kb-strip-" + blk.ID)).Grow(1).Shrink(1).MinWidth(0).Children(func() {
				renderComposerMetaScroll(c, blk.ID, tones, compactDocked, renderMeta)
			})
			a.renderComposerHideKeyboard(c, composerHideKeyboardArgs{P: p, Tones: tones, Surf: surf, Tx: tx, Blk: blk, Height: a.composerMetaControlHeight(c), CompactDocked: compactDocked})
		})
		return
	}
	if compactDocked || desktopOverflow {
		renderComposerMetaScroll(c, blk.ID, tones, compactDocked, renderMeta)
		return
	}
	renderMeta(ui.Row(c.Key("composer-meta-" + blk.ID)).FillWidth().MinWidth(0))
}

type composerMetaRightArgs struct {
	T               *ui.Theme
	P               kit.Palette
	Tones           kit.AgentTones
	Surf            kit.AgentSurfaceSpec
	Tx              locales.Messages
	Blk             *kit.UIBlock
	Pv              *PaneView
	Sv              *SessionView
	ProjRoot        string
	MetaSID         string
	EffEngine       string
	EffModel        string
	ShownEffort     string
	EffSandbox      string
	MetaCtrlH       float32
	IsFast          bool
	CompactDocked   bool
	CompactSideChat bool
	WrapActionsRow  bool
	DisableMotion   bool
	NewHive         bool
}

func (a *Controller) renderComposerMetaRightCluster(c *ui.Context, args composerMetaRightArgs) {
	t, p, tones, surf, tx := args.T, args.P, args.Tones, args.Surf, args.Tx
	blk, pv, sv := args.Blk, args.Pv, args.Sv
	if !args.NewHive {
		a.renderComposerModelEffortControl(c, composerModelEffortControlArgs{
			T: t, P: p, Tones: tones, Surf: surf, Tx: tx,
			Blk: blk, Pv: pv, Sv: sv, metaSID: args.MetaSID,
			effEngine: args.EffEngine, EffModel: args.EffModel, ShownEffort: args.ShownEffort,
			metaCtrlH: args.MetaCtrlH, isFast: args.IsFast,
			compactDocked: args.CompactDocked, compactSide: args.CompactSideChat,
			DisableMotion: args.DisableMotion,
		})
	}

	rightCluster := func() {
		sandbox := a.AgentSandboxSelect(c.Key("composer-sandbox-"+blk.ID), t, p, tones, tx, AgentSandboxSelectProps{
			ServerID:  args.MetaSID,
			Engine:    args.EffEngine,
			Cwd:       args.ProjRoot,
			Selected:  &pv.PickerUI.SandboxOverride,
			Effective: args.EffSandbox,
			IconOnly:  args.CompactSideChat,
			OnSelect: func(string) {
				a.AgentRememberComposerSelection(blk, pv)
				a.agentSyncSessionSelectionIfEligible(blk, pv)
			},
		})
		sandbox.KeepFocus()
		if a.Host.Viewport().DockedComposer {
			sandbox.Shrink(1)
		}
		a.renderAgentContextRingControl(c, agentContextRingArgs{T: t, P: p, Tones: tones, Tx: tx, Blk: blk, Pv: pv, Sv: sv, DisableMotion: args.DisableMotion})
		if !args.CompactDocked && a.composerShowsHideKeyboard(pv) {
			a.renderComposerHideKeyboard(c, composerHideKeyboardArgs{P: p, Tones: tones, Surf: surf, Tx: tx, Blk: blk, Height: args.MetaCtrlH})
		}
	}
	if args.WrapActionsRow {
		ui.Row(c.Key("composer-meta-actions-" + blk.ID)).Gap(6).AlignItems(ui.Center).Shrink(0).Children(rightCluster)
	} else {
		rightCluster()
	}
}

func renderComposerMetaScroll(c *ui.Context, blockID string, tones kit.AgentTones, compactDocked bool, renderMeta func(ui.Element)) {
	scroll := ui.ScrollHorizontal(c.Key("composer-meta-scroll-" + blockID)).FillWidth().MinWidth(0)
	if compactDocked {
		st := ui.Local(c.Root(), "composer-meta-scroll-st-"+blockID, func() ui.ScrollState { return ui.ScrollState{} })
		kit.ApplyHorizontalScrollFadeMask(scroll.TrackScroll(st).ScrollbarAxes(false, false), st)
	} else {
		style := kit.AgentReqScrollbarStyle(tones)
		scroll.ScrollbarStyle(style).KeepScrollbars(true).Padding(0, 0, style.TrackWidth)
	}
	scroll.Children(func() {
		renderMeta(kit.FillScrollViewWidth(ui.Row(c.Key("composer-meta-"+blockID)), scroll))
	})
}

type ModelEffortPickerState struct {
	Open           *bool
	ListOpen       *bool
	Query          *string
	Scope          *string
	FavOnly        *bool
	Expanded       *bool
	OpenedAt       *time.Time
	StageChangedAt *time.Time
	EffortSlider   *AgentEffortSliderState
}

type ModelEffortPickerProps struct {
	KeyID                    string
	AttachFrom               ui.Anchor
	AttachTo                 ui.Anchor
	ServerID                 string
	Engine                   string
	CanSwitchEngine          bool
	Model                    string
	ShownEffort              string
	promptUltrathink         string
	FastMode                 bool
	HasOverride              bool
	State                    ModelEffortPickerState
	extraAgents              []ComposerAgentSpec
	orchestrations           []composerModelRowItem
	activeOrchestrationID    string
	onConfigureOrchestration func()
	agentModelsFn            func(engine string) []composerModelRowItem
	EffortOptionsFn          func(engine, model string) []kit.SelectOption
	RecEffortFn              func(engine, model string) string
	SupportsFastFn           func(engine, model string) bool
	ModelDisplayFn           func(engine, model string) string
	OnSelectModel            func(engine, model string, closePopover bool)
	OnSelectEffort           func(effort string)
	OnToggleFast             func(nextFast bool)
	ContextWindow            string
	AlwaysThinking           *bool
	Ultracode                bool
	ProviderInstanceID       string
	OnToggleContextWindow    func(next string)
	OnToggleAlwaysThinking   func(next *bool)
	OnToggleUltracode        func(next bool)
	OnSelectProviderInstance func(instID string)
	OnReset                  func()
}

func (a *Controller) renderAgentModelEffortPopover(c *ui.Context, anchor ui.Element, args AgentComposerDeckArgs) {
	t, p, tones, tx, blk, pv, effModel, shownEffort :=
		args.T, args.P, args.Tones, args.Tx, args.Blk, args.Pv, args.EffModel, args.ShownEffort
	effEngine := a.effectivePaneEngine(blk, pv)
	canSwitchEngine := a.CanSwitchPaneEngine(blk)
	popSID := a.paneExecutionServerID(blk, pv)
	var sv *SessionView
	if blk != nil && blk.SessionID != "" {
		sv = a.State.Sessions[blk.SessionID]
	}
	activeOrchID, _ := a.ActivePaneOrchestration(blk, pv, sv)
	ctxWin, alwaysThink, ultra, provInstID := a.agentResolvePaneClaudeExtras(blk, pv)
	promptUltrathink := ""
	if a.Host.ProviderCapabilitiesForServer(popSID, effEngine).SupportsPromptUltrathink {
		promptUltrathink = pv.cachedPromptUltrathink()
	}

	a.RenderModelEffortPopoverCore(c, t, p, tones, tx, anchor, ModelEffortPickerProps{
		KeyID:                 blk.ID,
		AttachFrom:            ui.AnchorTopEnd,
		AttachTo:              ui.AnchorBottomEnd,
		ServerID:              popSID,
		Engine:                effEngine,
		CanSwitchEngine:       canSwitchEngine,
		Model:                 effModel,
		ShownEffort:           shownEffort,
		promptUltrathink:      promptUltrathink,
		FastMode:              a.AgentPaneFastMode(pv),
		ContextWindow:         ctxWin,
		AlwaysThinking:        alwaysThink,
		Ultracode:             ultra,
		ProviderInstanceID:    provInstID,
		HasOverride:           pv.PickerUI.EngineOverride != "" || pv.PickerUI.ModelOverride != "" || pv.PickerUI.EffortOverride != "" || pv.PickerUI.ContextWindowOverride != "" || pv.AlwaysThinkingOverride != nil || pv.UltracodeOverride != nil || pv.ProviderInstanceOverride != "",
		orchestrations:        a.availableComposerOrchestrations(blk, tx),
		activeOrchestrationID: activeOrchID,
		onConfigureOrchestration: func() {
			a.Host.OpenDeviceSettingsForHost(popSID, "agents")
		},
		State: ModelEffortPickerState{
			Open:           &pv.PickerUI.ModelPickerOpen,
			ListOpen:       &pv.PickerUI.ModelListOpen,
			Query:          &pv.PickerUI.ModelPickerQuery,
			Scope:          &pv.PickerUI.ModelPickerScope,
			FavOnly:        &pv.PickerUI.modelPickerFavOnly,
			Expanded:       &pv.PickerUI.modelPickerExpanded,
			OpenedAt:       &pv.PickerUI.ModelPickerOpenedAt,
			StageChangedAt: &pv.PickerUI.modelPickerStageChangedAt,
			EffortSlider:   &pv.EffortSlider,
		},
		OnSelectModel: func(engine, model string, closePopover bool) {
			a.SelectComposerEngineAndModel(tx, blk, pv, popSID, engine, model, closePopover)
		},
		OnSelectEffort: func(val string) {
			pv.PickerUI.EffortOverride = val
			a.AgentRememberComposerSelection(blk, pv)
			a.agentSyncSessionSelectionIfEligible(blk, pv)
		},
		OnToggleFast: func(nextFast bool) {
			a.AgentSetPaneFastMode(pv, nextFast)
			a.agentSyncSessionSelectionIfEligible(blk, pv)
		},
		OnToggleContextWindow: func(next string) {
			pv.PickerUI.ContextWindowOverride = next
			a.AgentRememberComposerSelection(blk, pv)
			a.agentSyncSessionSelectionIfEligible(blk, pv)
		},
		OnToggleAlwaysThinking: func(next *bool) {
			pv.AlwaysThinkingOverride = next
			a.AgentRememberComposerSelection(blk, pv)
			a.agentSyncSessionSelectionIfEligible(blk, pv)
		},
		OnToggleUltracode: func(next bool) {
			v := next
			pv.UltracodeOverride = &v
			a.AgentRememberComposerSelection(blk, pv)
			a.agentSyncSessionSelectionIfEligible(blk, pv)
		},
		OnSelectProviderInstance: func(instID string) {
			pv.ProviderInstanceOverride = instID
			a.AgentRememberComposerSelection(blk, pv)
			a.agentSyncSessionSelectionIfEligible(blk, pv)
		},
		OnReset: func() {
			if a.requestAgentResetConfirm(blk, pv) {
				return
			}
			a.applyComposerSelectionReset(blk, pv)
		},
	})
}

// composerShowsHideKeyboard reports whether the composer offers a button that
// dismisses the on-screen keyboard.
func (a *Controller) composerShowsHideKeyboard(pv *PaneView) bool {
	return a.Host.Viewport().KeyboardOpen || (pv.CompFocus.ComposerFocused && (a.Host.UsesPhoneSessionRoot() || !a.Host.IsDesktopPlatform()))
}

type composerHideKeyboardArgs struct {
	P             kit.Palette
	Tones         kit.AgentTones
	Surf          kit.AgentSurfaceSpec
	Tx            locales.Messages
	Blk           *kit.UIBlock
	Height        float32
	CompactDocked bool
}

func (a *Controller) renderComposerHideKeyboard(c *ui.Context, args composerHideKeyboardArgs) {
	p, tx := args.P, args.Tx
	kbH := args.Height
	kbW := kbH
	if args.CompactDocked {
		kbW = max(float32(36), kbH)
	}
	hideKB := ui.ButtonBase(c.Key("composer-dismiss-kb-"+args.Blk.ID)).
		Size(kbW, kbH).Radius(8).Center().Shrink(0).KeepFocus().
		Label(tx.AgentHideKeyboard()).Tooltip(tx.AgentHideKeyboard())
	if hideKB.Pressed() {
		hideKB.Background(p.Pressed)
	} else if hideKB.Hovered() {
		hideKB.Background(args.Surf.RowHover)
	} else if args.CompactDocked {
		hideKB.Background(p.SurfaceSubtle)
	}
	hideKB.Children(func() {
		kit.RenderDisclosureChevron(c, 12, 1, 90, args.Tones.Secondary)
	})
	hideKB.OnClick(func() {
		a.Host.BlurFocusedInputs(c)
	})
}

// botChatPlaceholder invites a message to the bot by name. The chat title
// follows the bot's name.
func botChatPlaceholder(tx locales.Messages, sess agentproto.Session) string {
	name := strings.TrimSpace(sess.Title)
	if name == "" {
		name = tx.BotsAssistantName()
	}
	return tx.BotsMessagePlaceholder(name)
}

// isBotChatBlock reports whether blk shows a bot's permanent chat.
func (a *Controller) isBotChatBlock(blk *kit.UIBlock) bool {
	if blk == nil || blk.SessionID == "" {
		return false
	}
	sess, ok := a.AgentFindSession(blk.SessionID)
	return ok && sess.IsBotChat()
}
