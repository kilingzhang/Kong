package main

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/prefs"
	"kong/internal/ui/kit"
	"kong/locales"
)

type translationSideOrbArgs struct {
	t            *ui.Theme
	p            kit.Palette
	tones        agentTones
	tx           locales.Messages
	blk          *UIBlock
	pv           *agentPaneView
	effEngine    string
	bottomOffset float32
}

type hoverTranslateBtnArgs struct {
	tones         agentTones
	p             kit.Palette
	tx            locales.Messages
	sessID        string
	engine        string
	sv            *agentSessionView
	item          *agentRenderItem
	disableMotion bool
}

type assistantTranslationOverlayArgs struct {
	t       *ui.Theme
	p       kit.Palette
	tones   agentTones
	tx      locales.Messages
	pv      *agentPaneView
	blockID string
	sv      *agentSessionView
	item    *agentRenderItem
}

type translationExpressionsCardArgs struct {
	t       *ui.Theme
	p       kit.Palette
	tones   agentTones
	tx      locales.Messages
	pv      *agentPaneView
	itemKey string
	phrases []agentproto.TranslationPhrase
}

type selectionTranslationPopupArgs struct {
	t     *ui.Theme
	p     kit.Palette
	tones agentTones
	tx    locales.Messages
	blk   *UIBlock
	pv    *agentPaneView
}

type selectionTranslationPopupWithArgs struct {
	t       *ui.Theme
	p       kit.Palette
	tones   agentTones
	tx      locales.Messages
	keyID   string
	pop     *agentTranslationSelectionPopup
	dismiss func()
	retry   func()
}

func (a *app) translationSideOrbVisible(blk *UIBlock, pv *agentPaneView) bool {
	if a == nil || blk == nil || pv == nil || !a.prefs.Translation.Enabled {
		return false
	}
	if blk.SessionID != "" {
		if sess, ok := a.agentFindSession(blk.SessionID); ok && (sess.IsProviderNativeSubagent() || sess.IsSwarmChild()) {
			return false
		}
	}
	return true
}

func translationSideOrbSize(c *ui.Context) float32 {
	if kit.UsesTouchControls(c) {
		return 42
	}
	return 36
}

// renderTranslationSideOrb renders the floating circular translation orb docked along
// the right edge of the chat pane, expanding a compact popover panel on click so no
// permanent toolbar clutter sits above the composer.
func (a *app) renderTranslationSideOrb(c *ui.Context, args translationSideOrbArgs) {
	t, p, tones, tx, blk, pv, effEngine, bottomOffset :=
		args.t, args.p, args.tones, args.tx, args.blk, args.pv, args.effEngine, args.bottomOffset
	if !a.translationSideOrbVisible(blk, pv) {
		return
	}
	sessID := blk.SessionID
	active := a.translationEnabledFor(sessID, effEngine)
	scopeSrc := a.translationScopeSource(sessID, effEngine)
	agentLabel := translationEngineDisplayLabel(effEngine)
	modeLbl := translationReadingModeLabel(tx, a.prefs.Translation.ReadingMode)
	disableMotion := a.agentMotionDisabled(c)

	orbSize := translationSideOrbSize(c)
	if bottomOffset < 6 {
		bottomOffset = 6
	}
	rightInset := float32(18)
	if a.viewport.DockedComposer && a.viewport.IsCompact() {
		rightInset = 12
	}

	stateWord := tx.ChatTransOff()
	if active {
		stateWord = tx.ChatTransOn()
	}
	scopeTag := agentLabel
	if scopeSrc == "session" {
		scopeTag = tx.ChatTransScopeSession()
	}
	orbTip := tx.ChatTransLabel() + ": " + stateWord + " · " + scopeTag + " · " + modeLbl

	orb := ui.ButtonBase(c.Key("trans-orb-"+blk.ID)).
		Absolute().Right(rightInset).Bottom(bottomOffset).ZIndex(27).
		Size(orbSize, orbSize).Radius(orbSize / 2).Center().
		Label(orbTip).Tooltip(orbTip)
	orb.KeepFocus()
	usedGlass := kit.ApplyMobileFloatingPillGlass(c, orb, kit.MobileFloatingPillOpts{Palette: p, Radius: orbSize / 2, Interactive: true, Hovered: orb.Hovered(), Pressed: orb.Pressed(), Desktop: a.isDesktopPlatform(), GlassMaterial: a.material == 0})
	if pv.transUI.transErr != "" {
		orb.Border(1, p.Danger.Alpha(0.65))
	} else if active {
		orb.Border(0.75, p.Accent.Alpha(kit.MapBoolFloat(t.Dark, 0.50, 0.42)))
	}
	if !usedGlass {
		orb.Shadow(0, 4, 14, 0, ui.RGBA(0, 0, 0, kit.MapBoolFloat(t.Dark, 0.34, 0.12)))
	}
	if orb.Pressed() && !disableMotion {
		orb.Scale(0.93, 0.93)
	}
	orb.Children(func() {
		if pv.transUI.transBusy {
			kit.RenderPixelOrbitSpinner(c, 15, t.Dark, p, disableMotion)
		} else {
			fg := tones.Secondary
			if active {
				fg = p.Accent
			}
			kit.GlobeIcon.StandardView(c, fg)
		}
		if pv.transUI.transErr != "" || active {
			dotCol := p.Accent
			if pv.transUI.transErr != "" {
				dotCol = p.Danger
			}
			ui.Box(c).Absolute().Top(3).Right(3).Size(7, 7).Radius(3.5).
				Background(dotCol).Border(1, p.SurfaceRaised).IgnoreInput(true)
		}
	})
	orb.OnClick(func() {
		a.touchHapticLight(c)
		pv.transUI.transScopeMenuOpen = !pv.transUI.transScopeMenuOpen
		a.invalidateAllWindows()
	})

	if pv.transUI.transScopeMenuOpen {
		a.renderTranslationSideOrbPopover(c, orb, args, active, agentLabel, modeLbl)
	}
}

func (a *app) renderTranslationSideOrbPopover(
	c *ui.Context, orb ui.Element, args translationSideOrbArgs,
	active bool, agentLabel, modeLbl string,
) {
	t, p, tones, tx, blk, pv, effEngine := args.t, args.p, args.tones, args.tx, args.blk, args.pv, args.effEngine
	sessID := blk.SessionID
	ui.Overlay(c, func() {
		pop := ui.Column(c.Key("trans-orb-popover-"+blk.ID)).
			Role(ui.RolePopup).Label(tx.ExtTransName()).
			Width(276).MaxWidthPercent(92).Padding(12, 14).Radius(14).Gap(10).
			AttachTo(orb, ui.AnchorTopEnd, ui.AnchorBottomEnd).
			Margin(0, 0, 10, 0).AttachEdgeMargin(10)
		kit.ApplyPillSurfaceSolid(pop, c, p, 14, false, false, a.material == 0)
		pop.Shadow(0, 8, 24, 0, ui.RGBA(0, 0, 0, kit.MapBoolFloat(t.Dark, 0.38, 0.14)))
		pop.Children(func() {
			ui.Column(c.Key("trans-pop-hdr-" + blk.ID)).FillWidth().Gap(3).Children(func() {
				ui.Text(c, tx.ExtTransName()).FontSize(12.5).FontWeight(600).TextColor(p.Text).SingleLine().Ellipsis("…")
				statusDotCol := tones.Tertiary.Alpha(0.55)
				statusTextCol := tones.Tertiary
				statusText := tx.ChatTransStatusSessionOff()
				if active {
					statusDotCol = p.Accent
					statusTextCol = tones.Secondary
					statusText = tx.ChatTransStatusSessionOnFmt(modeLbl)
				}
				ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
					ui.Box(c).Size(6, 6).Radius(3).Background(statusDotCol).Shrink(0)
					ui.Text(c, statusText).FontSize(11).FontWeight(mapBoolInt(active, 500, 400)).TextColor(statusTextCol).SingleLine().Ellipsis("…")
				})
			})

			ui.Box(c).FillWidth().Height(0.5).Background(tones.CardBorder.Alpha(0.75))

			modeBar := ui.Row(c.Key("trans-pop-modes-"+blk.ID)).FillWidth().Padding(2).Radius(8).
				Background(p.SurfaceSubtle).Border(0.5, tones.CardBorder.Alpha(0.6)).Gap(2)
			if !active {
				modeBar.Opacity(0.45)
			}
			modeBar.Children(func() {
				modes := []struct {
					val   string
					label string
				}{
					{prefs.TranslationModeBilingual, tx.ExtTransModeBilingual()},
					{prefs.TranslationModeChinese, tx.ExtTransModeChinese()},
					{prefs.TranslationModeEnglish, tx.ExtTransModeEnglish()},
				}
				for _, m := range modes {
					modeVal := m.val
					selected := a.prefs.Translation.ReadingMode == modeVal
					seg := ui.ButtonBase(c.Key("trans-mode-" + modeVal + "-" + blk.ID)).
						Grow(1).Height(24).Radius(6).Center().Label(m.label)
					fg := tones.Secondary
					if selected {
						seg.Background(p.SurfaceRaised).Border(0.5, tones.CardBorder)
						fg = p.Text
					}
					seg.Children(func() {
						ui.Text(c, m.label).FontSize(11).FontWeight(mapBoolInt(selected, 600, 400)).TextColor(fg).SingleLine()
					})
					seg.OnClick(func() {
						a.prefs.Translation.ReadingMode = modeVal
						a.prefs.Translation.Normalize()
						a.preferencesChanged()
						a.invalidateAllWindows()
					})
				}
			})

			ui.Column(c.Key("trans-pop-switches-" + blk.ID)).FillWidth().Gap(9).Children(func() {
				agentOnVal := a.translationAgentEnabled(effEngine)
				if sessID != "" {
					activeVal := active
					sessLbl := tx.ChatTransSessionToggleLabel()
					ui.Row(c.Key("trans-session-row-" + blk.ID)).FillWidth().MinHeight(24).Gap(10).
						AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
						ui.Text(c, sessLbl).FontSize(12).TextColor(p.Text).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
						toggleSw := kit.SettingsSwitchKeyed(c.Key("trans-toggle-"+blk.ID), &activeVal).
							Label(sessLbl).Shrink(0)
						toggleSw.OnChange(func() {
							if activeVal == a.translationAgentEnabled(effEngine) {
								a.clearTranslationSessionOverride(sessID)
							} else {
								a.setTranslationSessionOverride(sessID, activeVal)
							}
						})
					})
				}

				agLbl := tx.ChatTransScopeAgentDefaultFmt(agentLabel)
				ui.Row(c.Key("trans-scope-agent-row-" + blk.ID)).FillWidth().MinHeight(24).Gap(10).
					AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
					ui.Text(c, agLbl).FontSize(12).TextColor(p.Text).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
					agSw := kit.SettingsSwitchKeyed(c.Key("trans-scope-agent-"+blk.ID), &agentOnVal).
						Label(agLbl).Shrink(0)
					agSw.OnChange(func() {
						a.setTranslationAgentOverride(effEngine, agentOnVal)
						if sessID != "" && a.translationScopeSource(sessID, effEngine) == "session" && a.translationEnabledFor(sessID, effEngine) == agentOnVal {
							a.clearTranslationSessionOverride(sessID)
						}
					})
				})

				learnVal := a.prefs.Translation.LearningEnabled
				ui.Row(c.Key("trans-learn-row-" + blk.ID)).FillWidth().MinHeight(24).Gap(10).
					AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
					ui.Text(c, tx.ExtTransLearningLabel()).FontSize(12).TextColor(p.Text).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
					learnSw := kit.SettingsSwitchKeyed(c.Key("trans-learn-"+blk.ID), &learnVal).
						Label(tx.ExtTransLearningLabel()).Shrink(0)
					learnSw.OnChange(func() {
						a.prefs.Translation.LearningEnabled = learnVal
						a.preferencesChanged()
						a.invalidateAllWindows()
					})
				})
			})

			ui.Box(c).FillWidth().Height(0.5).Background(tones.CardBorder.Alpha(0.65))

			setBtn := ui.ButtonBase(c.Key("trans-settings-"+blk.ID)).
				FillWidth().Height(26).Padding(0, 4).Radius(7).
				Justify(ui.Start).AlignItems(ui.Center).Gap(6).Label(tx.ChatTransSettings())
			setFg := tones.Secondary
			if kit.TouchHover(c, setBtn) || setBtn.Pressed() {
				setBtn.Background(p.SurfaceSubtle)
				setFg = p.Text
			}
			setBtn.Children(func() {
				kit.SettingsIcon.StandardView(c, setFg)
				ui.Text(c, tx.ChatTransSettings()).FontSize(12).TextColor(setFg).SingleLine()
			})
			setBtn.OnClick(func() {
				pv.transUI.transScopeMenuOpen = false
				a.openSettingsCategory("tools")
			})
		})
		if pop.OverlayShortcut(0, ui.KeyEscape) || (pop.PressedOutside() && !orb.Hovered() && !orb.Pressed()) {
			pv.transUI.transScopeMenuOpen = false
			a.invalidateAllWindows()
		}
	})
}
