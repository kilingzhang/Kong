package main

import (
	"embed"
	"fmt"
	"math"
	"runtime"
	"strings"
	"sync"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"kong/locales"
)

//go:embed resources/ui/ui/InterfaceTrafficLights-light@2x.png resources/ui/ui/InterfaceTrafficLights-dark@2x.png
var uiImages embed.FS
var uiImageCache sync.Map

func uiImage(name string, dark bool) *ui.Bitmap {
	appearance := "light"
	if dark {
		appearance = "dark"
	}
	path := "resources/ui/ui/" + name + "-" + appearance + "@2x.png"
	if img, ok := uiImageCache.Load(path); ok {
		return img.(*ui.Bitmap)
	}
	data, err := uiImages.ReadFile(path)
	if err != nil {
		return nil
	}
	img, err := ui.DecodeBitmap(data)
	if err != nil {
		return nil
	}
	uiImageCache.Store(path, img)
	return img
}

func (a *app) languageDescription(c *ui.Context, tx locales.Messages) string {
	if a.prefs.Interface.Language != "" {
		return tx.LanguageSelectedDesc()
	}
	if a.settings.editingRemotePrefsID != "" {
		return tx.LanguageFollowSystem()
	}
	sys := a.effectiveLocale(c)
	if strings.HasPrefix(sys, "zh") {
		return tx.LanguageFollowSystemDesc(tx.LanguageAutonymZhHans())
	}
	return tx.LanguageFollowSystemDesc(tx.LanguageAutonymEn())
}

func (a *app) generalSettings(c *ui.Context, p uiPalette, card ui.Color) {
	tx := a.tx(c)
	target, prefs := a.targetSettingsPrefs()
	f := &prefs.Interface
	onChange := a.settingsPrefsOnChange()
	if a.settings.subpage == "updates" {
		a.updatesSubpageSettings(c, p, card)
		return
	}
	settingsHeading(c, p, tx.LanguageHeading(), true)
	settingsCard(c, card, func() {
		settingsRow(c, p, tx.LanguageLabel(), a.languageDescription(c, tx), func() {
			settingsSelect(c.Key("interface-language"), &f.Language, languageSelectOptions(tx)).
				MinWidth(180).Label(tx.LanguageLabel()).OnChange(func() {
				lang := f.Language
				a.withTargetSettingsAction(target, func() {
					a.setLanguage(lang)
				})
			})
		})
	})
	if a.isDesktopPlatform() || target == localServerID {
		settingsHeading(c, p, tx.InterfaceStartupHeading())
		settingsCard(c, card, func() {
			if a.isDesktopPlatform() {
				a.switchSetting(c, p, "interface-show-on-launch", tx.InterfaceShowOnLaunch(), "", &f.ShowOnLaunch)
			}
			if target == localServerID {
				if a.isDesktopPlatform() {
					settingsRule(c, p)
				}
				settingsRow(c, p, tx.OnboardingSettingsTitle(), tx.OnboardingSettingsDesc(), func() {
					settingsButton(c, "interface-open-onboarding", p, tx.OnboardingSettingsOpen()).OnClick(func() {
						a.reopenOnboarding()
					})
				})
			}
		})
	}
	if a.isDesktopPlatform() && runtime.GOOS == "darwin" {
		settingsHeading(c, p, tx.InterfaceAppIconHeading())
		settingsCard(c, card, func() {
			settingsRow(c, p, tx.IconDynamic(), tx.IconDynamicDesc(), func() {
				ui.Image(c, a.currentAppIconBadge()).Size(44, 44).Shrink(0)
			})
			settingsRule(c, p)
			settingsRow(c, p, tx.InterfaceShowAppIcon(), "", func() {
				settingsSelect(c.Key("interface-icon-location"), &f.IconLocation, []selectOption{
					{Value: "Dock and menu bar", Label: tx.IconLocDockAndMenu()},
					{Value: "Dock only", Label: tx.IconLocDockOnly()},
					{Value: "Menu bar only", Label: tx.IconLocMenuOnly()},
				}).MinWidth(180).Label(tx.InterfaceShowAppIcon()).OnChange(func() {
					onChange()
					if target == localServerID {
						a.updateAppIcon()
					}
				})
			})
		})
		note := tx.InterfaceMenuBarIconNote()
		if f.IconLocation == "Menu bar only" {
			note = tx.InterfaceMenuBarOnlyNote()
		}
		settingsFootnote(c, p, note)
	}
	settingsHeading(c, p, tx.UpdatesHeading())
	a.renderUpdatesSettingsCard(c, p, card)
	settingsHeading(c, p, tx.ScreensaverHeading())
	settingsCard(c, card, func() {
		if target == localServerID {
			settingsRow(c, p, tx.ScreensaverSettingsTitle(), tx.ScreensaverSettingsDesc(), func() {
				settingsButton(c, "interface-open-screensaver", p, tx.ScreensaverSettingsStart()).OnClick(a.startScreensaver)
			})
			settingsRule(c, p)
		}
		a.selectSetting(c, p, "interface-screensaver-idle", tx.ScreensaverIdleLabel(), &f.ScreensaverIdle, []selectOption{
			{Value: "Off", Label: tx.MotionOff()},
			{Value: "5m", Label: tx.ScreensaverIdle5m()},
			{Value: "10m", Label: tx.ScreensaverIdle10m()},
			{Value: "15m", Label: tx.ScreensaverIdle15m()},
			{Value: "30m", Label: tx.ScreensaverIdle30m()},
		})
		settingsRule(c, p)
		a.switchSetting(c, p, "interface-screensaver-hud", tx.ScreensaverShowHUD(), tx.ScreensaverShowHUDDesc(), &f.ScreensaverShowHUD)
	})
}

func (a *app) appearanceSettings(c *ui.Context, p uiPalette, card ui.Color) {
	tx := a.tx(c)
	target, prefs := a.targetSettingsPrefs()
	f := &prefs.Interface
	mMat, _, _, mMotion, mMotionSeg := a.targetSettingsMirrors(target)
	onChange := a.settingsPrefsOnChange()
	t := c.Theme()
	settingsHeading(c, p, tx.InterfaceAppearanceHeading(), true)
	settingsCard(c, card, func() {
		renderSchemes := func() {
			ui.Text(c, tx.InterfaceColorScheme()).FontSize(12).FontWeight(500).TextColor(p.Muted)
			ui.Row(c).Gap(12).FillWidth().Children(func() {
				schemes := []struct{ key, label string }{
					{"scheme-auto", tx.SchemeAuto()},
					{"scheme-light", tx.SchemeLight()},
					{"scheme-dark", tx.SchemeDark()},
				}
				for i, opt := range schemes {
					schemeIdx := i
					a.appearanceChoice(c, p, opt.key, opt.label, f.Scheme == schemeIdx, func() { f.Scheme = schemeIdx; onChange() }, func() { a.appearancePreview(c, schemeIdx, false) })
				}
			})
		}
		renderStyles := func() {
			ui.Text(c, tx.InterfaceStyle()).FontSize(12).FontWeight(500).TextColor(p.Muted)
			ui.Row(c).Gap(12).FillWidth().Children(func() {
				styles := []struct{ key, label string }{
					{"style-classic", tx.MaterialClassic()},
					{"style-glass", tx.MaterialGlass()},
				}
				for i, opt := range styles {
					value := 1 - i
					a.appearanceChoice(c, p, opt.key, opt.label, *mMat == value, func() { *mMat = value; onChange() }, func() { a.interfaceStylePreview(c, i == 1) })
				}
			})
		}
		if !a.isDesktopPlatform() || isPhoneWorkspace(c) {
			ui.Column(c).Padding(14, 0, 10, 0).Gap(12).FillWidth().Children(func() {
				ui.Column(c).FillWidth().Gap(10).Children(renderSchemes)
				settingsRule(c, p)
				ui.Column(c).FillWidth().Gap(10).Children(renderStyles)
			})
		} else {
			ui.Row(c).Padding(14, 0, 10, 0).Gap(16).Children(func() {
				ui.Column(c).Grow(3).Basis(24).MinWidth(0).Gap(10).Children(renderSchemes)
				ui.Box(c).Width(1).Shrink(0).FillHeight().Background(t.Text.Alpha(.08))
				ui.Column(c).Grow(2).Basis(12).MinWidth(0).Gap(10).Children(renderStyles)
			})
		}
		settingsRule(c, p)
		a.switchSetting(c, p, "interface-tint", tx.InterfaceTint(), "", &f.Tint)
		if a.isDesktopPlatform() && *mMat == 0 {
			settingsRule(c, p)
			a.switchSetting(c, p, "interface-glass-panes", tx.InterfaceGlassPanes(), "", &f.GlassPanes)
		}
	})
	if a.isDesktopPlatform() {
		settingsFootnote(c, p, tx.InterfaceGlassNote())
	}
	a.themesSections(c, p, card, false)
	settingsHeading(c, p, tx.InterfaceAnimationHeading())
	settingsCard(c, card, func() {
		if isPhoneWorkspace(c) {
			ui.Column(c).FillWidth().Padding(12, 0).Gap(8).Children(func() {
				ui.Text(c, tx.InterfaceAnimationStyle()).FontSize(13).TextColor(p.Text)
				ui.Row(c).FillWidth().Wrap().Gap(8).Children(func() {
					opts := []struct {
						seg   int
						label string
					}{
						{0, tx.MotionSnappy()},
						{1, tx.MotionNatural()},
						{2, tx.MotionOverdrive()},
						{3, tx.MotionOff()},
					}
					*mMotionSeg = motionToSegmentIndex(motionMode(*mMotion))
					for _, opt := range opts {
						seg := opt.seg
						active := *mMotionSeg == seg
						btn := ui.ButtonBase(c.Key(fmt.Sprintf("interface-motion-choice-%d", seg))).
							MinWidth(130).MinHeight(a.touchControlSize(c, 36)).Grow(1).Padding(0, 12).
							Radius(8).Center().Label(opt.label).AccessSelected(active)
						if active {
							btn.Background(p.AccentContainer).Border(1, p.Accent.Alpha(0.5))
						} else if btn.Pressed() {
							btn.Background(p.Pressed).Border(1, p.Border)
						} else {
							btn.Background(p.SurfaceSubtle).Border(1, p.Border)
						}
						txtCol := p.Text
						weight := 500
						if active {
							txtCol = p.AccentOnContainer
							weight = 600
						}
						btn.Children(func() {
							ui.Text(c, opt.label).FontSize(12.5).FontWeight(weight).TextColor(txtCol).SingleLine()
						})
						btn.OnClick(func() {
							*mMotionSeg = seg
							*mMotion = int(segmentIndexToMotion(seg))
							onChange()
						})
					}
				})
			})
		} else {
			settingsRow(c, p, tx.InterfaceAnimationStyle(), "", func() {
				a.motionSegmented(c, "interface-motion", tx.InterfaceAnimationStyle(), min(340, max(200, a.viewport.UsableW-80)))
			})
		}
		if !a.isDesktopPlatform() || a.useTouchUI(c) {
			settingsRule(c, p)
			a.switchSetting(c, p, "interface-stream-haptics", tx.InterfaceStreamHaptics(), tx.InterfaceStreamHapticsDesc(), &f.StreamHaptics)
		}
	})
}

func (a *app) workspaceSettings(c *ui.Context, p uiPalette, card ui.Color) {
	tx := a.tx(c)
	target, prefs := a.targetSettingsPrefs()
	f := &prefs.Interface
	_, mDensity, mPaneStyle, _, _ := a.targetSettingsMirrors(target)
	onChange := a.settingsPrefsOnChange()
	if a.settings.subpage == "tabs" {
		a.tabsSettings(c, p, card)
		return
	}
	if a.settings.subpage == "panes" {
		a.panesSettings(c, p, card)
		return
	}
	if a.settings.subpage == "typography" {
		a.typographySettings(c, p, card)
		return
	}
	settingsHeading(c, p, tx.InterfaceTypographyHeading(), true)
	settingsCard(c, card, func() {
		settingsRow(c, p, tx.InterfaceScale(), "", func() {
			ui.StepSlider(c.Key("interface-ui-scale"), &f.UIScale, 80, 150, 5).Width(160).Label(tx.InterfaceScale()).OnChange(onChange)
			ui.Text(c, fmt.Sprintf("%.0f%%", a.resolvedUIZoom()*100)).Width(48).TextAlign(ui.End).FontSize(12.5).FontFeatures("tnum").TextColor(p.Muted)
		})
		settingsRule(c, p)
		settingsRow(c, p, tx.InterfaceTextSize(), "", func() {
			ui.StepSlider(c.Key("interface-font-size"), &f.FontSize, 12, 20, 1).Width(160).Label(tx.InterfaceTextSize()).OnChange(onChange)
			ui.Text(c, fmt.Sprintf("%.0f", a.contentFontSizeFloat())).Width(48).TextAlign(ui.End).FontSize(12.5).FontFeatures("tnum").TextColor(p.Muted)
		})
		if a.isDesktopPlatform() {
			settingsRule(c, p)
			if f.ContentMaxWidth <= 0 {
				f.ContentMaxWidth = a.contentMaxWidthSetting()
			}
			settingsRow(c, p, tx.InterfaceContentWidth(), "", func() {
				ui.StepSlider(c.Key("interface-content-width"), &f.ContentMaxWidth, minContentMaxWidth, maxContentMaxWidth, stepContentMaxWidth).
					Width(160).Label(tx.InterfaceContentWidth()).OnChange(onChange)
				ui.Text(c, a.contentWidthDisplay(tx)).Width(48).TextAlign(ui.End).FontSize(12.5).FontFeatures("tnum").TextColor(p.Muted)
			})
		} else {
			settingsRule(c, p)
			settingsRow(c, p, tx.InterfaceSidebarTextSize(), "", func() {
				ui.StepSlider(c.Key("interface-sidebar-text"), &f.SidebarText, 13, 20, 1).Width(160).Label(tx.InterfaceSidebarTextSize()).OnChange(onChange)
				label := tx.SidebarTextSystem()
				if f.SidebarText > 13 {
					label = fmt.Sprintf("%.0f", f.SidebarText)
				}
				ui.Text(c, label).Width(48).TextAlign(ui.End).FontSize(12.5).TextColor(p.Muted)
			})
		}
		settingsRule(c, p)
		a.disclosure(c, p, tx.InterfaceCustomizeTypography(), "typography")
	})
	settingsHeading(c, p, tx.AgentFollowUpHeading())
	settingsCard(c, card, func() {
		currentBehavior := a.followUpBehavior()
		options := []struct {
			value string
			label string
			desc  string
			icon  *iconRef
		}{
			{followUpBehaviorQueue, tx.AgentQueueButton(), tx.AgentFollowUpQueueDesc(), &agentQueueIcon},
			{followUpBehaviorSteer, tx.AgentSteerButton(), tx.AgentFollowUpSteerDesc(), &agentSteerIcon},
		}
		for i, opt := range options {
			if i > 0 {
				settingsRule(c, p)
			}
			choiceVal := opt.value
			selected := currentBehavior == choiceVal
			row := ui.ButtonBase(c.Key("interface-followup-"+choiceVal)).
				FillWidth().MinHeight(a.touchControlSize(c, 48)).Padding(10, 4).Radius(8).Gap(10).
				AlignItems(ui.Center).Justify(ui.Start).
				Label(opt.label).AccessSelected(selected)
			if row.Pressed() {
				row.Background(p.Pressed)
			} else if row.Hovered() {
				row.Background(p.Text.Alpha(0.04))
			}
			row.Children(func() {
				iconCol := p.Muted
				if selected {
					iconCol = p.Accent
				}
				ui.Box(c).Size(24, 24).Radius(6).Center().Shrink(0).
					Background(iconCol.Alpha(0.12)).Children(func() {
					opt.icon.standardView(c, iconCol)
				})
				ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
					titleW := 500
					if selected {
						titleW = 600
					}
					ui.Text(c, opt.label).FontSize(13.5).FontWeight(titleW).TextColor(p.Text).SingleLine()
					ui.Text(c, opt.desc).FontSize(12).TextColor(p.Muted)
				})
				if selected {
					checkIcon.standardView(c, p.Accent).Shrink(0)
				}
			})
			row.OnClick(func() {
				a.touchHapticSelection(c)
				if f.FollowUpBehavior != choiceVal {
					f.FollowUpBehavior = choiceVal
					onChange()
				}
			})
		}
	})
	if a.useTouchUI(c) || !a.isDesktopPlatform() {
		settingsFootnote(c, p, tx.AgentFollowUpTouchFootnote())
		settingsHeading(c, p, tx.InterfaceVoiceHeading())
		settingsCard(c, card, func() {
			a.switchSetting(c, p, "interface-voice-builtin-mic", tx.InterfaceVoicePreferBuiltInMic(), tx.InterfaceVoicePreferBuiltInMicDesc(), &f.VoicePreferBuiltInMic)
		})
	} else {
		foot := tx.AgentFollowUpDesktopFootnote()
		if runtime.GOOS != "darwin" {
			foot = tx.AgentFollowUpDesktopFootnoteCtrl()
		}
		settingsFootnote(c, p, foot)
	}
	if a.isDesktopPlatform() {
		settingsHeading(c, p, tx.InterfaceToolbarHeading())
		behaviorOptions := []selectOption{
			{Value: "Always show", Label: tx.BehaviorAlwaysShow()},
			{Value: "Show on hover", Label: tx.BehaviorShowOnHover()},
			{Value: "Hidden", Label: tx.BehaviorHidden()},
		}
		settingsCard(c, card, func() {
			settingsRow(c, p, tx.InterfaceToolbarLayout(), "", func() {
				layoutMinW := float32(290)
				if isPhoneWorkspace(c) {
					winW, _ := c.Size()
					_, right, _, left := c.SafeArea()
					layoutMinW = min(layoutMinW, max(200, winW-left-right-96))
				}
				a.segmented(c.Key("interface-layout"), &f.Layout, tx.LayoutAbove(), tx.LayoutLeft(), tx.LayoutRight()).Label(tx.InterfaceToolbarLayout()).MinWidth(layoutMinW).OnChange(onChange)
			})
			settingsRule(c, p)
			a.selectSetting(c, p, "interface-toolbar-behavior", tx.InterfaceToolbarBehavior(), &f.ToolbarBehavior, behaviorOptions)
			settingsRule(c, p)
			a.disclosure(c, p, tx.InterfaceCustomizeTabs(), "tabs")
		})
		settingsHeading(c, p, tx.InterfacePanesHeading())
		paneBehaviorOptions := []selectOption{
			{Value: "Always show", Label: tx.BehaviorAlwaysShow()},
			{Value: "Show on hover", Label: tx.BehaviorShowOnHover()},
			{Value: "Hidden", Label: tx.BehaviorHidden()},
		}
		settingsCard(c, card, func() {
			settingsRow(c, p, tx.InterfacePaneStyle(), "", func() {
				paneSeg := a.segmented(c.Key("interface-pane-style"), mPaneStyle, tx.DensityComfortable(), tx.DensityCompact()).Label(tx.InterfacePaneStyle()).OnChange(func() { *mDensity = 1 - *mPaneStyle; onChange() })
				if isPhoneWorkspace(c) {
					paneSeg.FillWidth()
				} else {
					paneSeg.MinWidth(min(222, max(160, a.viewport.UsableW-96)))
				}
			})
			settingsRule(c, p)
			a.selectSetting(c, p, "interface-header-behavior", tx.InterfacePaneHeaderBehavior(), &f.HeaderBehavior, paneBehaviorOptions)
			settingsRule(c, p)
			a.disclosure(c, p, tx.InterfaceCustomizePanes(), "panes")
		})
		settingsHeading(c, p, tx.InterfaceWindowHeading())
		settingsCard(c, card, func() {
			settingsRow(c, p, tx.InterfaceSidebarTextSize(), "", func() {
				ui.StepSlider(c.Key("interface-sidebar-text"), &f.SidebarText, 13, 20, 1).Width(160).Label(tx.InterfaceSidebarTextSize()).OnChange(onChange)
				label := tx.SidebarTextSystem()
				if f.SidebarText > 13 {
					label = fmt.Sprintf("%.0f", f.SidebarText)
				}
				ui.Text(c, label).Width(48).TextAlign(ui.End).FontSize(12.5).TextColor(p.Muted)
			})
			if f.Layout != 0 {
				settingsRule(c, p)
				a.switchSetting(c, p, "interface-preserve-width", tx.InterfacePreserveWidth(), "", &f.PreserveWidth)
			}
			settingsRule(c, p)
			a.selectSetting(c, p, "interface-sidebar-gesture", tx.InterfaceSidebarGesture(), &f.Gesture, []selectOption{
				{Value: "Swipe", Label: tx.GestureSwipe()},
				{Value: "Scroll", Label: tx.GestureScroll()},
				{Value: "Off", Label: tx.GestureOff()},
			})
			if f.Gesture != "Off" {
				settingsRule(c, p)
				a.switchSetting(c, p, "interface-trackpad", tx.InterfaceTrackpadGestures(), tx.InterfaceTrackpadGesturesDesc(), &f.Trackpad)
			}
		})
		settingsFootnote(c, p, platformCmdKeyText(tx.InterfaceGestureNote(), tx.InterfaceGestureNoteAlt()))
	}
}
func (a *app) appearanceChoice(c *ui.Context, p uiPalette, key, label string, selected bool, action func(), body func(), previewHeight ...float32) ui.Element {
	t := c.Theme()
	b := ui.ButtonBase(c.Key(key)).Grow(1).MinWidth(0).Column().Gap(6).Label(label).AccessSelected(selected).AlignItems(ui.Stretch)
	applyInteractivePressScale(c, b, 0.975, 0.95, a.agentMotionDisabled(c))
	borderColor := t.Text.Alpha(.12)
	if b.Hovered() && !selected {
		borderColor = t.Text.Alpha(.22)
	}
	var ringProg float32
	if a.agentMotionDisabled(c) {
		ringProg = b.Jump("sel-ring", boolToFloat(selected))
	} else {
		ringProg = b.AnimateTo("sel-ring", boolToFloat(selected), motionControlAnim(motionMode(a.motion)))
	}
	b.Children(func() {
		box := ui.Box(c).FillWidth().AspectRatio(goldenPhi).Radius(8).Border(1, borderColor).Center()
		if len(previewHeight) > 0 {
			box.AspectRatio(0).Height(previewHeight[0])
		}
		if ringProg > 0.01 {
			rp := max(float32(0), min(float32(1), ringProg))
			box.DrawOver(func(painter *ui.Painter, r ui.Rect) {
				pad := 2.5 + 1.5*(1-rp)
				r = ui.Rect{X: r.X - pad, Y: r.Y - pad, W: r.W + pad*2, H: r.H + pad*2}
				painter.Stroke(r, p.Accent.Alpha(rp), 10.5, 2)
			})
		}
		box.Children(body)
		lbl := ui.Text(c, label).FontSize(11.5).SingleLine().TextColor(p.Text).AlignSelf(ui.Center)
		if selected {
			lbl.FontWeight(600)
		}
	})
	b.OnClick(action)
	return b
}

func (a *app) previewPalette(dark bool) uiPalette {
	return a.themePalette(dark, uiColors(dark))
}

func (a *app) targetPreviewDark(c *ui.Context) bool {
	switch a.prefs.Interface.Scheme {
	case 1:
		return false
	case 2:
		return true
	default:
		return c.Theme().Dark
	}
}

func (a *app) appearancePreview(c *ui.Context, scheme int, glass bool) {
	lp := a.previewPalette(false)
	dp := a.previewPalette(true)
	ui.Box(c).Fill().Radius(8).Clip().Children(func() {
		if scheme == 0 && !glass {
			ui.Box(c).Absolute().Left(0).Top(0).Bottom(0).WidthPercent(50).Clip().Children(func() {
				renderPixelChoiceBackdrop(c, false, lp)
			})
			ui.Box(c).Absolute().Right(0).Top(0).Bottom(0).WidthPercent(50).Clip().Children(func() {
				renderPixelChoiceBackdrop(c, true, dp)
			})
		} else {
			dark := scheme == 2 || (glass && a.targetPreviewDark(c))
			p := lp
			if dark {
				p = dp
			}
			renderPixelChoiceBackdrop(c, dark, p)
		}
		if glass {
			dark := a.targetPreviewDark(c)
			p := lp
			if dark {
				p = dp
			}
			a.interfaceStylePreviewOrb(c, true, dark, p)
			return
		}
		bg := lp.Canvas
		sideCol := lp.SurfaceSubtle
		cardCol := lp.Text.Alpha(.08)
		borderCol := lp.BorderStrong
		dotCol := lp.Accent
		if scheme == 2 {
			bg = dp.Canvas
			sideCol = dp.SurfaceSubtle
			cardCol = dp.Text.Alpha(.10)
			borderCol = dp.BorderStrong
			dotCol = dp.PixelTertiary
		}
		// Keep the window illustration at fixed size as the card expands so traffic lights stay proportional.
		ui.Box(c).Absolute().Attach(ui.AnchorCenter, ui.AnchorCenter).Size(44, 40).Radius(5).Background(bg).Border(.75, borderCol).Clip().Children(func() {
			ui.Image(c, uiImage("InterfaceTrafficLights", scheme == 2)).Height(6).Width(18).Margin(3)
			ui.Row(c).Absolute().Left(3).Right(3).Top(12).Bottom(3).Gap(3).Children(func() {
				ui.Box(c).Width(10).FillHeight().Radius(2).Background(sideCol)
				ui.Box(c).Grow(1).FillHeight().Radius(2).Background(cardCol)
			})
			ui.Box(c).Absolute().Right(5).Bottom(5).Size(4, 4).Background(dotCol)
			if scheme == 0 {
				ui.Box(c).Absolute().Right(0).Top(0).Bottom(0).Width(22).Background(dp.Canvas).Children(func() {
					ui.Box(c).Absolute().Left(0).Top(0).Bottom(0).Width(0.5).Background(dp.PixelSecondary.Alpha(0.45))
					ui.Box(c).Absolute().Right(5).Bottom(5).Size(4, 4).Background(dp.PixelTertiary)
					ui.Box(c).Absolute().Left(3).Right(3).Top(12).Bottom(3).Radius(2).Background(dp.Text.Alpha(.12))
				})
			}
		})
	})
}

func (a *app) switchSetting(c *ui.Context, p uiPalette, key, title, detail string, value *bool) {
	onChange := a.settingsPrefsOnChange()
	settingsRow(c, p, title, detail, func() { settingsSwitch(c.Key(key), value).Label(title).OnChange(onChange) })
}
func (a *app) selectSetting(c *ui.Context, p uiPalette, key, title string, value *string, options []selectOption) {
	onChange := a.settingsPrefsOnChange()
	settingsRow(c, p, title, "", func() {
		settingsSelect(c.Key(key), value, options).Label(title).Width(180).MinHeight(workspaceControlSize(c, 28)).OnChange(onChange)
	})
}
func (a *app) disclosure(c *ui.Context, p uiPalette, title, page string) {
	t := c.Theme()
	b := ui.ButtonBase(c.Key(page)).Label(title).MinHeight(42).Padding(9, 8).Margin(0, -8).Radius(7).AlignItems(ui.Center).Justify(ui.Start)
	if b.Pressed() {
		b.Background(t.Text.Alpha(.08))
	} else if touchHover(c, b) {
		b.Background(t.Text.Alpha(.045))
	}
	applyInteractivePressScale(c, b, 0.99, 0.975, a.agentMotionDisabled(c))
	b.Children(func() {
		ui.Text(c, title).FontSize(13).TextColor(p.Text)
		ui.Box(c).Grow(1)
		forwardIcon.standardView(c, p.Muted)
	}).OnClick(func() { a.settings.navigateSubpage(page) })
}
func (a *app) tabsSettings(c *ui.Context, p uiPalette, card ui.Color) {
	t := c.Theme()
	_, _, _, _, _, trackColor, _, _ := settingsSurfacesFor(t)
	tx := a.tx(c)
	_, prefs := a.targetSettingsPrefs()
	f := &prefs.Interface
	onChange := a.settingsPrefsOnChange()
	settingsHeading(c, p, tx.TabsHeading(), true)
	settingsCard(c, card, func() {
		ui.Row(c).Margin(12, 0, 8, 0).Padding(12).Gap(10).Radius(8).Background(trackColor).Border(1, t.Text.Alpha(.08)).Children(func() {
			for i, title := range []string{tx.TabsPreviewWork(), tx.TabsPreviewReview()} {
				tabBg := t.Text.Alpha(.05)
				tabBorder := t.Text.Alpha(.07)
				if i == 0 {
					tabBg = card
					tabBorder = t.Text.Alpha(.14)
				}
				ui.Row(c).Grow(1).Height(32).Radius(16).Padding(0, 10).Gap(6).Background(tabBg).Border(1, tabBorder).Children(func() {
					for j := 0; j < int(f.TabIcons); j++ {
						tabBadge(c, c.Theme().Dark, terminalIcon, p.Text)
					}
					ui.Text(c, title).FontSize(13).TextColor(p.Text)
				})
			}
		})
		settingsRule(c, p)
		settingsRow(c, p, tx.TabsShowIcons(), tx.TabsShowIconsDesc(), func() {
			ui.StepSlider(c.Key("tabs-show-icons"), &f.TabIcons, 0, 3, 1).Width(160).Label(tx.TabsShowIcons()).OnChange(onChange)
		})
		if f.TabIcons > 0 {
			settingsRule(c, p)
			a.selectSetting(c, p, "tabs-color-icons", tx.TabsColorIcons(), &f.TabColor, []selectOption{
				{Value: "Always", Label: tx.OptAlways()},
				{Value: "When active", Label: tx.OptWhenActive()},
				{Value: "Never", Label: tx.OptNever()},
			})
			settingsRule(c, p)
			settingsRow(c, p, tx.TabsShellIconTheme(), tx.TabsShellIconThemeDesc(), func() {
				settingsSelect(c.Key("tabs-shell-theme"), &f.ShellTheme, []selectOption{
					{Value: "Use theme", Label: tx.OptUseTheme()},
					{Value: "Light", Label: tx.SchemeLight()},
					{Value: "Dark", Label: tx.SchemeDark()},
				}).Label(tx.TabsShellIconTheme()).Width(180).OnChange(onChange)
			})
		}
	})
}
func (a *app) panesSettings(c *ui.Context, p uiPalette, card ui.Color) {
	tx := a.tx(c)
	target, prefs := a.targetSettingsPrefs()
	f := &prefs.Interface
	onChange := a.settingsPrefsOnChange()
	settingsHeading(c, p, tx.PanesPaddingHeading(), true)
	settingsCard(c, card, func() {
		settingsRow(c, p, tx.PanesMinSize(), "", func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Shrink(0).Children(func() {
				ui.NumberInput(c.Key("panes-pad-x"), &f.PaddingX, 0, 80, 1).Width(98).Label(tx.PanesPadXLabel()).OnChange(onChange)
				ui.NumberInput(c.Key("panes-pad-y"), &f.PaddingY, 0, 80, 1).Width(98).Label(tx.PanesPadYLabel()).OnChange(onChange)
			})
		})
		settingsRule(c, p)
		settingsRow(c, p, tx.PanesFillProgram(), tx.PanesFillProgramDesc(), func() {
			settingsSelect(c.Key("panes-fill-program"), &f.FillProgram, []selectOption{
				{Value: "Automatic", Label: tx.OptAutomatic()},
				{Value: "Always", Label: tx.OptAlways()},
				{Value: "Never", Label: tx.OptNever()},
			}).Label(tx.PanesFillProgram()).Width(180).OnChange(onChange)
		})
	})
	settingsHeading(c, p, tx.PanesActiveHeading())
	settingsCard(c, card, func() {
		a.switchSetting(c, p, "panes-highlight-active", tx.PanesHighlightActive(), tx.PanesHighlightActiveDesc(), &f.HighlightActive)
		settingsRule(c, p)
		settingsRow(c, p, tx.PanesFadeInactive(), tx.PanesFadeInactiveDesc(), func() {
			settingsSelect(c.Key("panes-fade-inactive"), &f.FadeInactive, []selectOption{
				{Value: "Surface & Content", Label: tx.OptSurfaceAndContent()},
				{Value: "Surface", Label: tx.OptSurface()},
				{Value: "Content", Label: tx.OptContent()},
				{Value: "Never", Label: tx.OptNever()},
			}).Label(tx.PanesFadeInactive()).Width(180).OnChange(onChange)
		})
	})
	settingsHeading(c, p, tx.PanesSplitsHeading())
	settingsCard(c, card, func() {
		a.switchSetting(c, p, "panes-autobalance", tx.PanesAutobalance(), tx.PanesAutobalanceDesc(), &f.AutoBalance)
		settingsRule(c, p)
		a.switchSetting(c, p, "panes-golden-splits", tx.PanesGoldenSplits(), tx.PanesGoldenSplitsDesc(), &f.GoldenSplits)
		if target == localServerID {
			settingsRule(c, p)
			settingsRow(c, p, tx.PanesApplyGoldenTitle(), tx.PanesApplyGoldenDesc(), func() {
				settingsButton(c, "panes-apply-golden", p, tx.PanesApplyGoldenBtn()).OnClick(func() {
					if a.ensureLayout().applyGoldenRatioActive() {
						a.refreshMain()
					}
				})
			})
		}
		settingsRule(c, p)
		a.switchSetting(c, p, "panes-focus-mouse", tx.PanesFocusMouse(), tx.PanesFocusMouseDesc(), &f.FocusMouse)
	})
}
func (a *app) toggleSidebar() {
	if a.usesPhoneSessionRoot() {
		a.phoneOnSessionList = !a.phoneOnSessionList
		a.phoneRootPopOffset = ui.Point{}
		a.refreshMain()
		return
	}
	if a.compactWorkspace {
		a.compactSidebarOpen = !a.compactSidebarOpen
		a.refreshMain()
		return
	}
	if a.win != nil && !a.prefs.Interface.PreserveWidth && a.prefs.Interface.Layout != 0 && !a.win.IsFullScreen() {
		w, h := a.win.Size()
		next := a.sidebarWindowWidth(w)
		if next != w {
			a.win.SetSize(next, h)
		}
	} else {
		a.sidebarWindowResize = 0
	}
	a.collapsed = !a.collapsed
	a.refreshMain()
}

// sidebarWindowWidth preserves the actual size change across a collapse/expand
// pair, keeping automatic resizing in the docked layout.
func (a *app) sidebarWindowWidth(width int) int {
	if a.collapsed {
		width += a.sidebarWindowResize
		a.sidebarWindowResize = 0
		return width
	}
	zoom := a.resolvedUIZoom()
	scaledSidebar := int(math.Round(float64(a.effectiveSidebarWidth(float32(width)) * zoom)))
	dockedFloor := max(mainWindowAutoResizeFloor, int(math.Ceil(float64(compactWorkspaceWidth*zoom))))
	a.sidebarWindowResize = min(scaledSidebar, max(0, width-dockedFloor))
	return width - a.sidebarWindowResize
}

// refreshSystemAppearance separates the host appearance from the in-app
// Light/Dark override used for native materials and controls.
func (a *app) refreshSystemAppearance() bool {
	dark := systemAppearanceIsDark()
	changed := a.systemDark != dark
	a.systemDark = dark
	return changed
}

var (
	nativeRuntimeReady = func() bool { return mygo.App.IsReady() }
	setDockIconFn      = func(icon []byte) error { return mygo.App.Dock.SetIcon(icon) }
	createTrayFn       func(a *app, icon *appIconArtwork) (*mygo.Tray, error)
	setTrayIconFn      = func(tray *mygo.Tray, icon []byte) error { return tray.SetIcon(icon, false) }
	destroyTrayFn      func(a *app)
)

func (a *app) updateAppIcon() {
	if !platformDesktop || !a.runtimeReady {
		return
	}
	appearanceChanged := a.refreshSystemAppearance()
	iconChanged := a.refreshThemedAppIcon()
	icon := a.currentAppIcon()
	if appearanceChanged || iconChanged {
		a.invalidateAllWindows()
	}
	a.clearSettingsError(errCreateTrayIcon, errSetTrayIcon, errSetDockIcon)
	// Headless tests simulate runtimeReady without starting mygo.App.Run, where
	// Dock and tray calls would block forever waiting on the main loop. Real app
	// launches run setupTray before openMainWindow (and keep running when the
	// main window closes), so gate on mygo.App.IsReady rather than a.win != nil.
	if !nativeRuntimeReady() {
		return
	}
	if runtime.GOOS == "darwin" && a.appliedDockIcon != icon {
		if err := setDockIconFn(icon.dock); err != nil {
			a.setSettingsError(errSetDockIcon, err)
		} else {
			a.appliedDockIcon = icon
		}
	}
	location := a.prefs.Interface.IconLocation
	if location != "Dock only" {
		if a.tray == nil {
			var (
				tray *mygo.Tray
				err  error
			)
			if createTrayFn != nil {
				tray, err = createTrayFn(a, icon)
			} else {
				tray, err = mygo.NewTray(mygo.TrayOptions{ID: "kong", Icon: icon.tray, ToolTip: a.msg().AppName(), Menu: a.trayMenu()})
				if err == nil {
					a.tray = tray
					a.installTrayPanel()
				}
			}
			if err != nil {
				a.setSettingsError(errCreateTrayIcon, err)
				a.updateDockVisibility()
				return
			}
			a.tray = tray
			a.appliedTrayIcon = icon
		} else if a.appliedTrayIcon != icon {
			if err := setTrayIconFn(a.tray, icon.tray); err != nil {
				a.setSettingsError(errSetTrayIcon, err)
			} else {
				a.appliedTrayIcon = icon
			}
			a.syncTrayMenu()
		}
	} else if a.tray != nil {
		if destroyTrayFn != nil {
			destroyTrayFn(a)
		} else {
			a.closeTrayPanel()
			a.tray.Destroy()
			a.tray = nil
			a.appliedTrayIcon = nil
		}
	}
	a.updateDockVisibility()
}

func (a *app) unavailableSwitch(c *ui.Context, p uiPalette, key, title, detail string, value *bool) {
	settingsRow(c, p, title, detail, func() { settingsSwitch(c.Key(key), value).Label(title).Disabled(true) })
}
func (a *app) interfaceStylePreviewOrb(c *ui.Context, glass, dark bool, p uiPalette) {
	primary, secondary, tertiary := pixelAccents(dark, p)
	color := p.Canvas
	border := p.BorderStrong
	centerCol := primary
	if dark {
		color = p.SurfaceSubtle
	}
	if glass {
		if dark {
			color = p.SurfaceSubtle.Mix(tertiary, 0.24).Alpha(0.56)
			border = tertiary.Mix(ui.Hex("#ffffff"), 0.28).Alpha(0.84)
		} else {
			color = p.SurfaceRaised.Mix(tertiary, 0.22).Alpha(0.54)
			border = tertiary.Mix(ui.Hex("#ffffff"), 0.55).Alpha(0.90)
		}
		centerCol = tertiary
	}
	ui.Box(c).Absolute().Attach(ui.AnchorCenter, ui.AnchorCenter).Size(44, 44).Radius(22).Background(color).Border(1, border).Center().Children(func() {
		if glass {
			ui.Box(c).Size(24, 24).Radius(12).Background(secondary.Alpha(0.16)).Border(.75, border.Alpha(0.55)).Center().Children(func() {
				ui.Box(c).Size(7, 7).Radius(2).Background(centerCol)
			})
			return
		}
		ui.Box(c).Size(7, 7).Radius(1.5).Background(centerCol)
	})
}

func (a *app) interfaceStylePreview(c *ui.Context, glass bool) {
	ui.Box(c).Fill().Radius(8).Clip().Children(func() {
		dark := a.targetPreviewDark(c)
		p := a.previewPalette(dark)
		renderPixelChoiceBackdrop(c, dark, p)
		a.interfaceStylePreviewOrb(c, glass, dark, p)
	})
}
