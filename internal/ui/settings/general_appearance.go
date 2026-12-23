package settings

import (
	"fmt"
	"runtime"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/client/prefs"
	"kong/internal/ui/kit"
	"kong/locales"
)

// LanguageSelectOptions returns selectable UI languages starting with follow-system.
func LanguageSelectOptions(tx locales.Messages) []kit.SelectOption {
	options := make([]kit.SelectOption, len(prefs.SupportedLanguages))
	for i, opt := range prefs.SupportedLanguages {
		label := opt.Autonym
		if opt.Tag == "" {
			label = tx.LanguageFollowSystem()
		}
		options[i] = kit.SelectOption{Value: opt.Tag, Label: label}
	}
	return options
}

func (s *Controller) languageDescription(c *ui.Context, tx locales.Messages) string {
	if s.host.Prefs().Interface.Language != "" {
		return tx.LanguageSelectedDesc()
	}
	sys := s.host.EffectiveLocale(c)
	if strings.HasPrefix(sys, "zh") {
		return tx.LanguageFollowSystemDesc(tx.LanguageAutonymZhHans())
	}
	return tx.LanguageFollowSystemDesc(tx.LanguageAutonymEn())
}

func (s *Controller) generalSettings(c *ui.Context, p kit.Palette, card ui.Color) {
	tx := s.host.Tx(c)
	f := &s.host.Prefs().Interface
	switch s.Nav.Subpage {
	case "updates":
		s.host.RenderUpdatesSubpage(c, p, card)
		return
	case "shortcuts":
		s.host.RenderShortcutSettings(c, p, card)
		return
	case "notifications":
		s.generalNotificationsSubpage(c, p, card)
		return
	case "permissions":
		s.generalPermissionsSubpage(c, p, card)
		return
	case "default_opener":
		s.generalDefaultOpenerSubpage(c, p, card)
		return
	case "working", "blocked", "error", "done":
		s.notificationStatusSubpage(c, p, card, s.Nav.Subpage)
		return
	case "general_advanced":
		s.generalAdvancedSubpage(c, p, card)
		return
	}

	kit.SettingsCard(c, card, func() {
		kit.SettingsRow(c, p, tx.LanguageLabel(), s.languageDescription(c, tx), func() {
			kit.SettingsSelect(c.Key("interface-language"), &f.Language, LanguageSelectOptions(tx)).
				MinWidth(180).Label(tx.LanguageLabel()).OnChange(func() {
				s.host.SetLanguage(f.Language)
			})
		})
		if s.host.PlatformDesktop() && runtime.GOOS == "darwin" {
			kit.SettingsRule(c, p)
			kit.SettingsRow(c, p, tx.InterfaceShowAppIcon(), "", func() {
				kit.SettingsSelect(c.Key("interface-icon-location"), &f.IconLocation, []kit.SelectOption{
					{Value: "Dock and menu bar", Label: tx.IconLocDockAndMenu()},
					{Value: "Dock only", Label: tx.IconLocDockOnly()},
					{Value: "Menu bar only", Label: tx.IconLocMenuOnly()},
				}).MinWidth(180).Label(tx.InterfaceShowAppIcon()).OnChange(func() {
					s.host.PreferencesChanged()
					s.host.UpdateAppIcon()
				})
			})
		}
	})
	if s.host.PlatformDesktop() && runtime.GOOS == "darwin" && f.IconLocation == "Menu bar only" {
		kit.SettingsFootnote(c, p, tx.InterfaceMenuBarOnlyNote())
	}

	s.generalNotificationsMainSection(c, p, card)
	s.generalPermissionsSummaryCard(c, p, card)
	s.defaultOpenerSummaryCard(c, p, card)

	if !s.host.PlatformDesktop() {
		// iPhone and iPad update through TestFlight or the App Store; the
		// in-app updater exists only for the Mac bundle, so its check button
		// could only fail here.
		kit.SettingsHeading(c, p, tx.SettingsAboutHeading())
		kit.SettingsCard(c, card, func() {
			kit.SettingsRow(c, p, tx.UpdatesCurrentVersion(s.host.AppVersion()), tx.UpdatesMobileStoreDetail(), nil)
			kit.SettingsRule(c, p)
			kit.SettingsDrillRow(c, "general-shortcuts-row", p, tx.GeneralShortcutsRowTitle(), "", "", func() {
				s.NavigateSubpage("shortcuts")
				s.host.ShortcutSettingsDidNavigate()
			})
		})
		s.RenderAdvancedSubpageRow(c, p, card, "general", "general_advanced", tx.GeneralAdvancedHint())
		return
	}
	activeUpdate, checkingUpdate := s.host.UpdatePhase()
	kit.SettingsHeading(c, p, tx.UpdatesHeading())
	if activeUpdate {
		s.host.RenderUpdatesSettingsCard(c, p, card, false)
		kit.SettingsCardGap(c)
		kit.SettingsCard(c, card, func() {
			kit.SettingsDrillRow(c, "general-shortcuts-row", p, tx.GeneralShortcutsRowTitle(), tx.GeneralShortcutsRowDesc(), "", func() {
				s.NavigateSubpage("shortcuts")
				s.host.ShortcutSettingsDidNavigate()
			})
		})
	} else {
		kit.SettingsCard(c, card, func() {
			verTitle := tx.UpdatesCurrentVersion(s.host.AppVersion())
			verDetail := s.host.UpdateStatusDetail(tx)
			kit.SettingsDisclosureCustomRow(c, "general-updates-row", p, tx.UpdatesHeading(), func() {
				s.NavigateSubpage("updates")
			}, func() {
				ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
					ui.Text(c, verTitle).FontSize(kit.FontBody).TextColor(p.Text).SingleLine().Ellipsis("…")
					if verDetail != "" {
						ui.Text(c, verDetail).FontSize(kit.FontLabel).TextColor(p.Muted).MaxLines(3).Ellipsis("…")
					}
				})
				kit.SettingsButton(c, "updates-quick-check", p, tx.UpdatesActionCheck()).
					Disabled(checkingUpdate).
					OnClick(s.host.CheckForUpdatesInteractive)
			})
			kit.SettingsRule(c, p)
			kit.SettingsDrillRow(c, "general-shortcuts-row", p, tx.GeneralShortcutsRowTitle(), "", "", func() {
				s.NavigateSubpage("shortcuts")
				s.host.ShortcutSettingsDidNavigate()
			})
		})
	}

	s.RenderAdvancedSubpageRow(c, p, card, "general", "general_advanced", tx.GeneralAdvancedHint())
}

func (s *Controller) generalAdvancedSubpage(c *ui.Context, p kit.Palette, card ui.Color) {
	tx := s.host.Tx(c)
	prefDoc := s.host.Prefs()
	f := &prefDoc.Interface
	u := &prefDoc.Updates
	kit.SettingsCard(c, card, func() {
		hasRows := false
		if s.host.PlatformDesktop() {
			s.SwitchSetting(c, p, "interface-show-on-launch", tx.InterfaceShowOnLaunch(), "", &f.ShowOnLaunch)
			hasRows = true
		}
		if hasRows {
			kit.SettingsRule(c, p)
		}
		s.SelectSetting(c, p, "interface-screensaver-idle", tx.ScreensaverIdleLabel(), &f.ScreensaverIdle, []kit.SelectOption{
			{Value: "Off", Label: tx.MotionOff()},
			{Value: "5m", Label: tx.ScreensaverIdle5m()},
			{Value: "10m", Label: tx.ScreensaverIdle10m()},
			{Value: "15m", Label: tx.ScreensaverIdle15m()},
			{Value: "30m", Label: tx.ScreensaverIdle30m()},
		})
		kit.SettingsRule(c, p)
		kit.SettingsRow(c, p, tx.UpdatesAutoLabel(), tx.UpdatesAutoDesc(), func() {
			kit.SettingsSelect(c.Key("updates-automation"), &u.Automation, s.host.UpdateAutomationOptions(tx)).
				MinWidth(190).Label(tx.UpdatesAutoLabel()).OnChange(s.host.UpdatePreferencesChanged)
		})
	})
}

func (s *Controller) appearanceSettings(c *ui.Context, p kit.Palette, card ui.Color) {
	tx := s.host.Tx(c)
	prefDoc := s.host.Prefs()
	f := &prefDoc.Interface
	onChange := s.host.PreferencesChanged
	if s.Nav.Subpage == "appearance_advanced" {
		s.appearanceAdvancedSubpage(c, p, card)
		return
	}

	mobileGrid := s.usesMobileAppearanceGrid(c)
	schemeGap := float32(12)
	schemePreviewH := float32(0)
	if mobileGrid {
		schemeGap = 8
		schemePreviewH = 56
	}

	kit.SettingsCard(c, card, func() {
		ui.Column(c).Padding(12, 0, 12, 0).Gap(10).FillWidth().Children(func() {
			ui.Row(c).Gap(schemeGap).FillWidth().Children(func() {
				schemes := []struct{ key, label string }{
					{"scheme-auto", tx.SchemeAuto()},
					{"scheme-light", tx.SchemeLight()},
					{"scheme-dark", tx.SchemeDark()},
				}
				for i, opt := range schemes {
					schemeIdx := i
					s.AppearanceChoice(c, p, AppearanceChoiceOpts{
						Key: opt.key, Label: opt.label, Selected: f.Scheme == schemeIdx,
						PreviewHeight: schemePreviewH,
						Action: func() {
							f.Scheme = schemeIdx
							switch schemeIdx {
							case 1:
								s.Window.ThemeStripMode = "light"
							case 2:
								s.Window.ThemeStripMode = "dark"
							default:
								s.Window.ThemeStripMode = ""
							}
							onChange()
						},
						Body: func() { s.AppearancePreview(c, schemeIdx, false) },
					})
				}
			})
		})
	})

	if mobileGrid {
		s.renderMobilePresetThemeGrid(c, p, card)
		s.renderMobileMoreThemesSection(c, p, card)
	} else {
		s.themesSingleStripSection(c, p, card)
	}

	sliderW := float32(160)
	if mobileGrid {
		sliderW = 136
	}
	kit.SettingsCardGap(c)
	kit.SettingsCard(c, card, func() {
		kit.SettingsRow(c, p, tx.InterfaceTextSize(), "", func() {
			ui.StepSlider(c.Key("interface-font-size"), &f.FontSize, 12, 20, 1).Width(sliderW).Label(tx.InterfaceTextSize()).OnChange(onChange)
			ui.Text(c, fmt.Sprintf("%.0f", s.host.ContentFontSizeFloat())).Width(48).TextAlign(ui.End).FontSize(kit.FontBody).FontFeatures("tnum").TextColor(p.Muted)
		})
	})

	s.RenderAdvancedSubpageRow(c, p, card, "appearance", "appearance_advanced", tx.AppearanceAdvancedHint())
}

func (s *Controller) appearanceAdvancedSubpage(c *ui.Context, p kit.Palette, card ui.Color) {
	tx := s.host.Tx(c)
	prefDoc := s.host.Prefs()
	f := &prefDoc.Interface
	mMat, mDensity, mPaneStyle, mMotion, mMotionSeg := s.host.AppearanceMirrors()
	onChange := s.host.PreferencesChanged
	usableW := s.host.Viewport().UsableW

	kit.SettingsCard(c, card, func() {
		ui.Column(c).Padding(12, 0, 10, 0).Gap(10).FillWidth().Children(func() {
			ui.Text(c, tx.InterfaceStyle()).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(p.Muted)
			ui.Row(c).Gap(12).FillWidth().Children(func() {
				styles := []struct{ key, label string }{
					{"style-classic", tx.MaterialClassic()},
					{"style-glass", tx.MaterialGlass()},
				}
				for i, opt := range styles {
					value := 1 - i
					s.AppearanceChoice(c, p, AppearanceChoiceOpts{
						Key: opt.key, Label: opt.label, Selected: *mMat == value,
						Action: func() { *mMat = value; onChange() },
						Body:   func() { s.interfaceStylePreview(c, i == 1) },
					})
				}
			})
		})
		kit.SettingsRule(c, p)
		kit.SettingsRow(c, p, tx.AppearanceDensityLabel(), "", func() {
			paneSeg := kit.SettingsSegmented(c, c.Key("interface-pane-style"), kit.MotionMode(*mMotion), mPaneStyle, tx.DensityComfortable(), tx.DensityCompact()).
				Label(tx.AppearanceDensityLabel()).
				OnChange(func() { *mDensity = 1 - *mPaneStyle; onChange() })
			if kit.IsPhoneWorkspace(c) {
				paneSeg.FillWidth()
			} else {
				paneSeg.MinWidth(min(222, max(160, usableW-96)))
			}
		})
		kit.SettingsRule(c, p)
		if kit.IsPhoneWorkspace(c) {
			ui.Column(c).FillWidth().Padding(10, 0).Gap(8).Children(func() {
				ui.Text(c, tx.InterfaceAnimationStyle()).FontSize(kit.FontBody).TextColor(p.Text)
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
					*mMotionSeg = kit.MotionToSegmentIndex(kit.MotionMode(*mMotion))
					for _, opt := range opts {
						seg := opt.seg
						active := *mMotionSeg == seg
						btn := ui.ButtonBase(c.Key(fmt.Sprintf("interface-motion-choice-%d", seg))).
							MinWidth(130).MinHeight(s.host.TouchControlSize(c, 36)).Grow(1).Padding(0, 12).
							Radius(9).Center().Label(opt.label).AccessSelected(active)
						if active {
							btn.Background(p.AccentContainer)
						} else if btn.Pressed() {
							btn.Background(p.Pressed)
						} else {
							btn.Background(p.Text.Alpha(0.06))
						}
						kit.ApplyTouchPressScale(c, btn, 0.96, s.host.MotionDisabled(c))
						txtCol := p.Text
						weight := kit.WeightMedium
						if active {
							txtCol = p.AccentOnContainer
							weight = kit.WeightStrong
						}
						btn.Children(func() {
							ui.Text(c, opt.label).FontSize(kit.FontBody).FontWeight(weight).TextColor(txtCol).SingleLine()
						})
						btn.OnClick(func() {
							*mMotionSeg = seg
							*mMotion = int(kit.SegmentIndexToMotion(seg))
							onChange()
						})
					}
				})
			})
		} else {
			kit.SettingsRow(c, p, tx.InterfaceAnimationStyle(), "", func() {
				kit.MotionSegmented(c, tx, kit.MotionSegmentedOpts{
					Key:          "interface-motion",
					Label:        tx.InterfaceAnimationStyle(),
					MinWidth:     min(340, max(200, usableW-80)),
					MotionPtr:    mMotion,
					MotionSegPtr: mMotionSeg,
					OnChange:     onChange,
				})
			})
		}
		s.renderStreamRevealSettings(c, p, tx, usableW, mMotion, onChange)
	})
	if s.host.PlatformDesktop() {
		kit.SettingsFootnote(c, p, tx.InterfaceGlassNote())
	}

	minW, maxW, stepW := s.host.ContentMaxWidthBounds()
	kit.SettingsHeading(c, p, tx.TypographyFontsHeading())
	kit.SettingsCard(c, card, func() {
		kit.SettingsRow(c, p, tx.InterfaceScale(), "", func() {
			ui.StepSlider(c.Key("interface-ui-scale"), &f.UIScale, 80, 150, 5).Width(160).Label(tx.InterfaceScale()).OnChange(onChange)
			ui.Text(c, fmt.Sprintf("%.0f%%", s.host.ResolvedUIZoom()*100)).Width(48).TextAlign(ui.End).FontSize(kit.FontBody).FontFeatures("tnum").TextColor(p.Muted)
		})
		kit.SettingsRule(c, p)
		if f.ContentMaxWidth <= 0 {
			f.ContentMaxWidth = s.host.ContentMaxWidthSetting()
		}
		kit.SettingsRow(c, p, tx.InterfaceContentWidth(), "", func() {
			ui.StepSlider(c.Key("interface-content-width"), &f.ContentMaxWidth, minW, maxW, stepW).
				Width(160).Label(tx.InterfaceContentWidth()).OnChange(onChange)
			ui.Text(c, s.host.ContentWidthDisplay(tx)).Width(48).TextAlign(ui.End).FontSize(kit.FontBody).FontFeatures("tnum").TextColor(p.Muted)
		})
		kit.SettingsRule(c, p)
		s.renderTypographyAdvancedRows(c, p)
	})

	kit.SettingsCardGap(c)
	s.renderCustomThemesAdvancedCard(c, p, card)
}

// uiFontPresets lists the named interface fonts offered in the picker. The
// first five ship with macOS; the rest need to be installed first and fall back
// to the system font when missing.
func uiFontPresets() []string {
	return []string{
		"PingFang SC", "Hiragino Sans GB", "Helvetica Neue", "Avenir Next", "Songti SC",
		"Inter", "Source Han Sans SC", "Noto Sans SC", "LXGW WenKai",
	}
}

// monoFontPresets lists the named monospace fonts offered in the picker. Only
// SF Mono, Menlo, and Monaco are guaranteed to be present on macOS.
func monoFontPresets() []string {
	return []string{
		"SF Mono", "Menlo", "Monaco", "JetBrains Mono",
		"Sarasa Mono SC", "Maple Mono", "IBM Plex Mono", "Fira Code", "Cascadia Code",
	}
}

func fontChoiceValue(family string, presets []string) string {
	family = strings.TrimSpace(family)
	if family == "" {
		return ""
	}
	if slices.Contains(presets, family) {
		return family
	}
	return "__custom__"
}

func fontPresetOptions(first kit.SelectOption, presets []string, custom kit.SelectOption) []kit.SelectOption {
	opts := make([]kit.SelectOption, 0, len(presets)+2)
	opts = append(opts, first)
	for _, name := range presets {
		opts = append(opts, kit.SelectOption{Value: name, Label: name})
	}
	return append(opts, custom)
}

func uiFontChoiceValue(fontFamily string) string {
	return fontChoiceValue(fontFamily, uiFontPresets())
}

func monoFontChoiceValue(monoFontFamily string) string {
	return fontChoiceValue(monoFontFamily, monoFontPresets())
}

func (s *Controller) renderTypographyAdvancedRows(c *ui.Context, p kit.Palette) {
	tx := s.host.Tx(c)
	f := &s.host.Prefs().Interface
	onChange := s.host.PreferencesChanged

	uiChoice := uiFontChoiceValue(f.FontFamily)
	uiOpts := fontPresetOptions(
		kit.SelectOption{Value: "", Label: tx.TypographyUIFontSystem()},
		uiFontPresets(),
		kit.SelectOption{Value: "__custom__", Label: tx.TerminalFontCustom()},
	)
	kit.SettingsRow(c, p, tx.TypographyUIFont(), tx.TypographyUIFontDesc(), func() {
		kit.SettingsSelect(c.Key("typo-ui-font"), &uiChoice, uiOpts).
			Label(tx.TypographyUIFont()).Width(180).OnChange(func() {
			if uiChoice == "__custom__" {
				if uiFontChoiceValue(f.FontFamily) != "__custom__" {
					f.FontFamily = "PingFang SC, sans-serif"
				}
			} else {
				f.FontFamily = uiChoice
			}
			onChange()
		})
	})
	if uiChoice == "__custom__" {
		kit.SettingsRule(c, p)
		kit.SettingsRow(c, p, tx.TypographyCustomUIFont(), tx.TerminalCustomFontFamilyDesc(), func() {
			kit.SettingsTextField(c, "typo-custom-ui-font", &f.FontFamily, tx.TypographyCustomUIFont(), "PingFang SC, Helvetica Neue", 200).
				OnChange(onChange)
		})
	}

	kit.SettingsRule(c, p)

	monoChoice := monoFontChoiceValue(f.MonoFontFamily)
	monoOpts := fontPresetOptions(
		kit.SelectOption{Value: "", Label: tx.TerminalFontMonospace()},
		monoFontPresets(),
		kit.SelectOption{Value: "__custom__", Label: tx.TerminalFontCustom()},
	)
	kit.SettingsRow(c, p, tx.TypographyMonoFont(), tx.TypographyMonoFontDesc(), func() {
		kit.SettingsSelect(c.Key("typo-mono-font"), &monoChoice, monoOpts).
			Label(tx.TypographyMonoFont()).Width(180).OnChange(func() {
			if monoChoice == "__custom__" {
				if monoFontChoiceValue(f.MonoFontFamily) != "__custom__" {
					f.MonoFontFamily = "Fira Code, monospace"
				}
			} else {
				f.MonoFontFamily = monoChoice
			}
			onChange()
		})
	})
	if monoChoice == "__custom__" {
		kit.SettingsRule(c, p)
		kit.SettingsRow(c, p, tx.TypographyCustomMonoFont(), tx.TerminalCustomFontFamilyDesc(), func() {
			kit.SettingsTextField(c, "typo-custom-mono-font", &f.MonoFontFamily, tx.TypographyCustomMonoFont(), "Fira Code, monospace", 200).
				OnChange(onChange)
		})
	}
	kit.SettingsRule(c, p)
	kit.SettingsRow(c, p, tx.TypographyLineHeight(), tx.TypographyLineHeightDesc(), func() {
		ui.NumberInput(c.Key("typo-line-height"), &f.LineHeight, 1.2, 2.0, 0.05).
			Width(104).Label(tx.TypographyLineHeight()).OnChange(onChange)
	})
	if s.host.HasCustomTypography() {
		kit.SettingsRule(c, p)
		ui.Row(c).FillWidth().Padding(8, 0).Justify(ui.End).Children(func() {
			kit.SettingsButton(c, "typography-reset", p, tx.TypographyRestoreDefault()).OnClick(s.host.ResetTypography)
		})
	}
}

func (s *Controller) followUpBehaviorCard(c *ui.Context, p kit.Palette, card ui.Color) {
	tx := s.host.Tx(c)
	f := &s.host.Prefs().Interface
	_, _, _, mMotion, _ := s.host.AppearanceMirrors()
	onChange := s.host.PreferencesChanged
	followSeg := 0
	if s.host.FollowUpBehavior() == prefs.FollowUpBehaviorSteer {
		followSeg = 1
	}
	hint := tx.AgentFollowUpDesktopFootnote()
	if s.host.UsesTouchUI(c) || !s.host.PlatformDesktop() {
		hint = tx.AgentFollowUpTouchFootnote()
	} else if runtime.GOOS != "darwin" {
		hint = tx.AgentFollowUpDesktopFootnoteCtrl()
	}
	kit.SettingsHeading(c, p, tx.SessionsConversationHeading(), true)
	kit.SettingsCard(c, card, func() {
		kit.SettingsRow(c, p, tx.AgentFollowUpHeading(), hint, func() {
			seg := kit.SettingsSegmented(c, "interface-followup-seg", kit.MotionMode(*mMotion), &followSeg, tx.AgentQueueButton(), tx.AgentSteerButton()).
				Label(tx.AgentFollowUpHeading()).
				OnChange(func() {
					next := prefs.FollowUpBehaviorQueue
					if followSeg == 1 {
						next = prefs.FollowUpBehaviorSteer
					}
					if f.FollowUpBehavior != next {
						f.FollowUpBehavior = next
						onChange()
					}
				})
			if kit.IsPhoneWorkspace(c) {
				seg.FillWidth()
			} else {
				seg.MinWidth(170)
			}
		})
		kit.SettingsRule(c, p)
		s.SwitchSetting(c, p, "interface-voice-builtin-mic", tx.InterfaceVoicePreferBuiltInMic(), tx.InterfaceVoicePreferBuiltInMicDesc(), &f.VoicePreferBuiltInMic)
	})
}

type AppearanceChoiceOpts struct {
	Key           string
	Label         string
	Selected      bool
	Action        func()
	Body          func()
	PreviewHeight float32
}

func (s *Controller) AppearanceChoice(c *ui.Context, p kit.Palette, o AppearanceChoiceOpts) ui.Element {
	key, label, selected, action, body, previewHeight :=
		o.Key, o.Label, o.Selected, o.Action, o.Body, o.PreviewHeight
	t := c.Theme()
	_, _, _, mMotion, _ := s.host.AppearanceMirrors()
	b := ui.ButtonBase(c.Key(key)).Grow(1).MinWidth(0).Column().Gap(6).Label(label).AccessSelected(selected).AlignItems(ui.Stretch)
	kit.ApplyInteractivePressScale(c, b, 0.975, 0.95, s.host.MotionDisabled(c))
	borderColor := t.Text.Alpha(.12)
	if b.Hovered() && !selected {
		borderColor = t.Text.Alpha(.22)
	}
	var ringProg float32
	if s.host.MotionDisabled(c) {
		ringProg = b.Jump("sel-ring", kit.BoolToFloat(selected))
	} else {
		ringProg = b.AnimateTo("sel-ring", kit.BoolToFloat(selected), kit.MotionControlAnim(kit.MotionMode(*mMotion)))
	}
	b.Children(func() {
		box := ui.Box(c).FillWidth().AspectRatio(kit.GoldenPhi).Radius(8).Border(1, borderColor).Center()
		if previewHeight > 0 {
			box.AspectRatio(0).Height(previewHeight)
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
		lbl := ui.Text(c, label).FontSize(kit.FontLabel).SingleLine().TextColor(p.Text).AlignSelf(ui.Center)
		if selected {
			lbl.FontWeight(kit.WeightStrong)
		}
	})
	b.OnClick(action)
	return b
}

func (s *Controller) TargetPreviewDark(c *ui.Context) bool {
	switch s.host.Prefs().Interface.Scheme {
	case 1:
		return false
	case 2:
		return true
	default:
		return c.Theme().Dark
	}
}

func (s *Controller) AppearancePreview(c *ui.Context, scheme int, glass bool) {
	lp := s.host.PaletteFor(false)
	dp := s.host.PaletteFor(true)
	ui.Box(c).Fill().Radius(8).Clip().Children(func() {
		if scheme == 0 && !glass {
			ui.Box(c).Absolute().Left(0).Top(0).Bottom(0).WidthPercent(50).Clip().Children(func() {
				kit.RenderPixelChoiceBackdrop(c, false, lp)
			})
			ui.Box(c).Absolute().Right(0).Top(0).Bottom(0).WidthPercent(50).Clip().Children(func() {
				kit.RenderPixelChoiceBackdrop(c, true, dp)
			})
		} else {
			dark := scheme == 2 || (glass && s.TargetPreviewDark(c))
			p := lp
			if dark {
				p = dp
			}
			kit.RenderPixelChoiceBackdrop(c, dark, p)
		}
		if glass {
			dark := s.TargetPreviewDark(c)
			p := lp
			if dark {
				p = dp
			}
			s.interfaceStylePreviewOrb(c, true, dark, p)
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
		ui.Box(c).Absolute().Attach(ui.AnchorCenter, ui.AnchorCenter).Size(44, 40).Radius(5).Background(bg).Border(.75, borderCol).Clip().Children(func() {
			ui.Image(c, kit.UIImage("InterfaceTrafficLights", scheme == 2)).Height(6).Width(18).Margin(3)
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

func (s *Controller) SwitchSetting(c *ui.Context, p kit.Palette, key, title, detail string, value *bool) {
	onChange := s.host.PreferencesChanged
	kit.SettingsRow(c, p, title, detail, func() { kit.SettingsSwitch(c.Key(key), value).Label(title).OnChange(onChange) })
}

func (s *Controller) SelectSetting(c *ui.Context, p kit.Palette, key, title string, value *string, options []kit.SelectOption) {
	onChange := s.host.PreferencesChanged
	kit.SettingsRow(c, p, title, "", func() {
		kit.SettingsSelect(c.Key(key), value, options).Label(title).Width(180).MinHeight(kit.WorkspaceControlSize(c, 28)).OnChange(onChange)
	})
}

func (s *Controller) interfaceStylePreviewOrb(c *ui.Context, glass, dark bool, p kit.Palette) {
	primary, secondary, tertiary := kit.PixelAccents(dark, p)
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

func (s *Controller) interfaceStylePreview(c *ui.Context, glass bool) {
	ui.Box(c).Fill().Radius(8).Clip().Children(func() {
		dark := s.TargetPreviewDark(c)
		p := s.host.PaletteFor(dark)
		kit.RenderPixelChoiceBackdrop(c, dark, p)
		s.interfaceStylePreviewOrb(c, glass, dark, p)
	})
}
