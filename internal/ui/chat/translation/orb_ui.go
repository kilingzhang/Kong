package translation

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/client/prefs"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
)

// SideOrbVisible reports whether the floating chat translation orb should show for sessionID.
func (ctrl *Controller) SideOrbVisible(sessionID string, hasPane, hasMessages bool) bool {
	if ctrl == nil || ctrl.host == nil || !hasPane || !hasMessages {
		return false
	}
	tp := ctrl.PrefsForSession(sessionID)
	if !tp.Enabled {
		return false
	}
	if sessionID != "" && ctrl.host.IsSubagentSession(sessionID) {
		return false
	}
	return true
}

// SideOrbSize returns the floating orb diameter in points for pointer vs touch input.
func SideOrbSize(c *ui.Context) float32 {
	if kit.UsesTouchControls(c) {
		return 42
	}
	return 36
}

// RenderSideOrb renders the floating circular translation orb and its quick popover.
func (ctrl *Controller) RenderSideOrb(c *ui.Context, opts SideOrbOpts) {
	if !ctrl.SideOrbVisible(opts.SessionID, opts.Pane != nil, opts.HasMessages) {
		return
	}
	tp := ctrl.PrefsForSession(opts.SessionID)
	active := ctrl.EnabledFor(opts.SessionID, opts.EffEngine)
	scopeSrc := ctrl.ScopeSource(opts.SessionID, opts.EffEngine)
	agentLabel := EngineDisplayLabel(opts.EffEngine)
	modeLbl := ReadingModeLabel(opts.Tx, tp.ReadingMode)
	disableMotion := ctrl.host.MotionDisabled(c)

	orbSize := SideOrbSize(c)
	bottomOffset := max(float32(6), opts.BottomOffset)
	rightInset := float32(18)
	if ctrl.host.CompactDockedComposer() {
		rightInset = 12
	}

	stateWord := opts.Tx.ChatTransOff()
	if active {
		stateWord = opts.Tx.ChatTransOn()
	}
	scopeTag := agentLabel
	if scopeSrc == "session" {
		scopeTag = opts.Tx.ChatTransScopeSession()
	}
	orbTip := opts.Tx.ChatTransLabel() + ": " + stateWord + " · " + scopeTag + " · " + modeLbl

	orb := ui.ButtonBase(c.Key("trans-orb-"+opts.BlockID)).
		Absolute().Right(rightInset).Bottom(bottomOffset).ZIndex(27).
		Size(orbSize, orbSize).Radius(orbSize / 2).Center().
		Label(orbTip).Tooltip(orbTip)
	orb.KeepFocus()
	usedGlass := kit.ApplyMobileFloatingPillGlass(c, orb, kit.MobileFloatingPillOpts{
		Palette:       opts.P,
		Radius:        orbSize / 2,
		Interactive:   true,
		Hovered:       orb.Hovered(),
		Pressed:       orb.Pressed(),
		Desktop:       ctrl.host.IsDesktopPlatform(),
		GlassMaterial: ctrl.host.UseGlassMaterial(),
	})
	if opts.Pane.Err != "" {
		orb.Border(1, opts.P.Danger.Alpha(0.65))
	} else if active {
		orb.Border(0.75, opts.P.Accent.Alpha(kit.MapBoolFloat(opts.T.Dark, 0.50, 0.42)))
	}
	if !usedGlass {
		orb.Shadow(0, 4, 14, 0, ui.RGBA(0, 0, 0, kit.MapBoolFloat(opts.T.Dark, 0.34, 0.12)))
	}
	if orb.Pressed() && !disableMotion && !kit.UsesTouchControls(c) {
		orb.Scale(0.93, 0.93)
	}
	orb.Children(func() {
		if opts.Pane.Busy {
			kit.RenderPixelOrbitSpinner(c, 15, opts.T.Dark, opts.P, disableMotion)
		} else {
			fg := opts.Secondary
			if active {
				fg = opts.P.Accent
			}
			kit.GlobeIcon.StandardView(c, fg)
		}
		if opts.Pane.Err != "" || active {
			dotCol := opts.P.Accent
			if opts.Pane.Err != "" {
				dotCol = opts.P.Danger
			}
			ui.Box(c).Absolute().Top(3).Right(3).Size(7, 7).Radius(3.5).
				Background(dotCol).Border(1, opts.P.SurfaceRaised).IgnoreInput(true)
		}
	})
	kit.BindTouchClick(c, orb, func() {
		ctrl.host.TouchHapticLight(c)
		opts.Pane.ScopeMenuOpen = !opts.Pane.ScopeMenuOpen
		ctrl.host.InvalidateAllWindows()
	})

	if opts.Pane.ScopeMenuOpen {
		ctrl.renderSideOrbPopover(c, orb, opts, active, agentLabel, modeLbl)
	}
}

func (ctrl *Controller) renderSideOrbPopover(
	c *ui.Context, orb ui.Element, opts SideOrbOpts, active bool, agentLabel, modeLbl string,
) {
	tx, p := opts.Tx, opts.P
	tp := ctrl.PrefsForSession(opts.SessionID)
	kit.PhonePopoverOrSheet(c, orb, kit.PhonePopoverSheetOpts{
		Key:              "trans-orb-sheet-" + opts.BlockID,
		Open:             &opts.Pane.ScopeMenuOpen,
		Title:            tx.ExtTransName(),
		SheetBg:          p.SurfaceRaised,
		BorderCol:        opts.CardBorder,
		DragHeaderHeight: 56,
	}, func(panel ui.Element, sheet bool) {
		panel.Role(ui.RolePopup).Label(tx.ExtTransName()).Gap(10)
		if !sheet {
			panel.Width(276).MaxWidthPercent(92).Padding(12, 14).Radius(14).
				AttachTo(orb, ui.AnchorTopEnd, ui.AnchorBottomEnd).
				Margin(0, 0, 10, 0).AttachEdgeMargin(10)
			kit.ApplyPillSurfaceSolid(panel, c, p, 14, false, false, ctrl.host.UseGlassMaterial())
			panel.Shadow(0, 8, 24, 0, ui.RGBA(0, 0, 0, kit.MapBoolFloat(opts.T.Dark, 0.38, 0.14)))
		}
		ctrl.renderOrbPopoverHeader(c, opts, active, modeLbl)
		ui.Box(c).FillWidth().Height(0.5).Background(opts.CardBorder.Alpha(0.75))
		ctrl.renderOrbPopoverModeBar(c, opts, tp, active)
		ctrl.renderOrbPopoverSwitches(c, opts, tp, active, agentLabel)
		ui.Box(c).FillWidth().Height(0.5).Background(opts.CardBorder.Alpha(0.65))

		setH := float32(26)
		if sheet {
			setH = 38
		}
		setBtn := ui.ButtonBase(c.Key("trans-settings-"+opts.BlockID)).
			FillWidth().Height(setH).Padding(0, 4).Radius(7).
			Justify(ui.Start).AlignItems(ui.Center).Gap(6).Label(tx.ChatTransSettings())
		setFg := opts.Secondary
		if kit.TouchHover(c, setBtn) || setBtn.Pressed() {
			setBtn.Background(p.SurfaceSubtle)
			setFg = p.Text
		}
		setBtn.Children(func() {
			kit.SettingsIcon.StandardView(c, setFg)
			ui.Text(c, tx.ChatTransSettings()).FontSize(kit.MapBoolFloat(sheet, 13.5, 12)).TextColor(setFg).SingleLine()
		})
		setBtn.OnClick(func() {
			opts.Pane.ScopeMenuOpen = false
			ctrl.host.OpenDeviceSettingsSubpage(sessionServerID(opts.SessionID), "tools", "translation")
		})
	})
}

func (ctrl *Controller) renderOrbPopoverHeader(c *ui.Context, opts SideOrbOpts, active bool, modeLbl string) {
	ui.Column(c.Key("trans-pop-hdr-" + opts.BlockID)).FillWidth().Gap(3).Children(func() {
		ui.Text(c, opts.Tx.ExtTransName()).FontSize(kit.FontBody).FontWeight(kit.WeightStrong).TextColor(opts.P.Text).SingleLine().Ellipsis("…")
		statusDotCol := opts.Tertiary.Alpha(0.55)
		statusTextCol := opts.Tertiary
		statusText := opts.Tx.ChatTransStatusSessionOff()
		if active {
			statusDotCol = opts.P.Accent
			statusTextCol = opts.Secondary
			statusText = opts.Tx.ChatTransStatusSessionOnFmt(modeLbl)
		}
		ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
			ui.Box(c).Size(6, 6).Radius(3).Background(statusDotCol).Shrink(0)
			ui.Text(c, statusText).FontSize(kit.FontCaption).FontWeight(mapBoolInt(active, kit.WeightMedium, kit.WeightRegular)).TextColor(statusTextCol).SingleLine().Ellipsis("…")
		})
	})
}

func (ctrl *Controller) renderOrbPopoverModeBar(c *ui.Context, opts SideOrbOpts, tp prefs.TranslationPluginPreferences, active bool) {
	modeBar := ui.Row(c.Key("trans-pop-modes-"+opts.BlockID)).FillWidth().Padding(2).Radius(8).
		Background(opts.P.SurfaceSubtle).Border(0.5, opts.CardBorder.Alpha(0.6)).Gap(2)
	if !active {
		modeBar.Opacity(0.45)
	}
	modeBar.Children(func() {
		modes := []struct {
			val   string
			label string
		}{
			{prefs.TranslationModeBilingual, opts.Tx.ExtTransModeBilingual()},
			{prefs.TranslationModeChinese, opts.Tx.ExtTransModeChinese()},
			{prefs.TranslationModeEnglish, opts.Tx.ExtTransModeEnglish()},
		}
		segH := float32(24)
		if kit.UsesTouchControls(c) {
			segH = 34
		}
		for _, m := range modes {
			modeVal := m.val
			selected := tp.ReadingMode == modeVal
			seg := ui.ButtonBase(c.Key("trans-mode-" + modeVal + "-" + opts.BlockID)).
				Grow(1).Height(segH).Radius(7).Center().Label(m.label)
			fg := opts.Secondary
			if selected {
				seg.Background(opts.P.SurfaceRaised).Border(0.5, opts.CardBorder)
				fg = opts.P.Text
			}
			seg.Children(func() {
				ui.Text(c, m.label).FontSize(kit.FontCaption).FontWeight(mapBoolInt(selected, kit.WeightStrong, kit.WeightRegular)).TextColor(fg).SingleLine()
			})
			seg.OnClick(func() {
				ctrl.CommitPluginConfig(sessionServerID(opts.SessionID), func(tr *kongproto.NodeTranslationServiceConfig) {
					tr.Plugin.ReadingMode = modeVal
				})
				ctrl.host.InvalidateAllWindows()
			})
		}
	})
}

func (ctrl *Controller) renderOrbPopoverSwitches(
	c *ui.Context, opts SideOrbOpts, tp prefs.TranslationPluginPreferences, active bool, agentLabel string,
) {
	swMinH := float32(24)
	if kit.UsesTouchControls(c) {
		swMinH = 34
	}
	ui.Column(c.Key("trans-pop-switches-" + opts.BlockID)).FillWidth().Gap(9).Children(func() {
		serverID := sessionServerID(opts.SessionID)
		agentOnVal := ctrl.AgentEnabled(serverID, opts.EffEngine)
		if opts.SessionID != "" {
			activeVal := active
			sessLbl := opts.Tx.ChatTransSessionToggleLabel()
			ui.Row(c.Key("trans-session-row-" + opts.BlockID)).FillWidth().MinHeight(swMinH).Gap(10).
				AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
				ui.Text(c, sessLbl).FontSize(kit.FontLabel).TextColor(opts.P.Text).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
				toggleSw := kit.SettingsSwitchKeyed(c.Key("trans-toggle-"+opts.BlockID), &activeVal).
					Label(sessLbl).Shrink(0)
				toggleSw.OnChange(func() {
					if activeVal == ctrl.AgentEnabled(serverID, opts.EffEngine) {
						ctrl.ClearSessionOverride(opts.SessionID)
					} else {
						ctrl.SetSessionOverride(opts.SessionID, activeVal)
					}
				})
			})
		}

		agLbl := opts.Tx.ChatTransScopeAgentDefaultFmt(agentLabel)
		ui.Row(c.Key("trans-scope-agent-row-" + opts.BlockID)).FillWidth().MinHeight(swMinH).Gap(10).
			AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
			ui.Text(c, agLbl).FontSize(kit.FontLabel).TextColor(opts.P.Text).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
			agSw := kit.SettingsSwitchKeyed(c.Key("trans-scope-agent-"+opts.BlockID), &agentOnVal).
				Label(agLbl).Shrink(0)
			agSw.OnChange(func() {
				ctrl.SetAgentOverride(serverID, opts.EffEngine, agentOnVal)
				if opts.SessionID != "" && ctrl.ScopeSource(opts.SessionID, opts.EffEngine) == "session" && ctrl.EnabledFor(opts.SessionID, opts.EffEngine) == agentOnVal {
					ctrl.ClearSessionOverride(opts.SessionID)
				}
			})
		})

		learnVal := tp.LearningEnabled
		ui.Row(c.Key("trans-learn-row-" + opts.BlockID)).FillWidth().MinHeight(swMinH).Gap(10).
			AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
			ui.Text(ctxOr(c), opts.Tx.ExtTransLearningLabel()).FontSize(kit.FontLabel).TextColor(opts.P.Text).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
			learnSw := kit.SettingsSwitchKeyed(c.Key("trans-learn-"+opts.BlockID), &learnVal).
				Label(opts.Tx.ExtTransLearningLabel()).Shrink(0)
			learnSw.OnChange(func() {
				ctrl.CommitPluginConfig(sessionServerID(opts.SessionID), func(tr *kongproto.NodeTranslationServiceConfig) {
					tr.Plugin.LearningEnabled = learnVal
				})
				ctrl.host.InvalidateAllWindows()
			})
		})
	})
}

func ctxOr(c *ui.Context) *ui.Context { return c }
