package settings

import (
	"fmt"
	"runtime"
	"strings"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/client/prefs"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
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

func (s *Controller) languageDescription(tx locales.Messages) string {
	if s.host.Prefs().Interface.Language != "" {
		return tx.LanguageSelectedDesc()
	}
	if strings.HasPrefix(s.host.EffectiveLocale(), "zh") {
		return tx.LanguageFollowSystemDesc(tx.LanguageAutonymZhHans())
	}
	return tx.LanguageFollowSystemDesc(tx.LanguageAutonymEn())
}

// onMac reports whether this is Kong on a Mac, which has a Dock and a menu bar.
func (s *Controller) onMac() bool { return s.host.PlatformDesktop() && runtime.GOOS == "darwin" }

func (s *page) generalSettings(p kit.Palette, card style.Color) {
	switch s.at.subpage {
	case "updates":
		s.host.RenderUpdatesSubpage(p, card)
	case "shortcuts":
		s.host.RenderShortcutSettings(p, card)
	case "notifications":
		s.generalNotificationsSubpage(p, card)
	case "permissions":
		s.generalPermissionsSubpage(p, card)
	case "default_opener":
		s.generalDefaultOpenerSubpage(p, card)
	case "working", "blocked", "error", "done":
		s.notificationStatusSubpage(p, card, s.at.subpage)
	case "general_advanced":
		s.generalAdvancedSubpage(p, card)
	default:
		s.generalMainPage(p, card)
	}
}

func (s *page) generalMainPage(p kit.Palette, card style.Color) {
	tx := s.host.Tx()
	f := &s.host.Prefs().Interface
	kit.SettingsCard(card, func() {
		kit.SettingsRow(p, tx.LanguageLabel(), func() string { return s.languageDescription(tx) }, func() {
			kit.SettingsSelect(live.Field(func() *string { return &f.Language }), func() []kit.SelectOption { return LanguageSelectOptions(tx) }).Key("interface-language").
				Style(style.MinWidth(180)).Label(tx.LanguageLabel()).OnChange(func() { s.host.SetLanguage(f.Language) })
		})
		if s.onMac() {
			kit.SettingsRule(p)
			kit.SettingsRow(p, tx.InterfaceShowAppIcon(), "", func() {
				kit.SettingsSelect(live.Field(func() *string { return &f.IconLocation }), func() []kit.SelectOption {
					return []kit.SelectOption{
						{Value: "Dock and menu bar", Label: tx.IconLocDockAndMenu()},
						{Value: "Dock only", Label: tx.IconLocDockOnly()},
						{Value: "Menu bar only", Label: tx.IconLocMenuOnly()},
					}
				}).Key("interface-icon-location").Style(style.MinWidth(180)).Label(tx.InterfaceShowAppIcon()).OnChange(func() {
					s.host.PreferencesChanged()
					s.host.UpdateAppIcon()
				})
			})
		}
	})
	if s.onMac() {
		kit.SettingsFootnote(p, func() string {
			if f.IconLocation == "Menu bar only" {
				return tx.InterfaceMenuBarOnlyNote()
			}
			return ""
		})
	}

	s.generalNotificationsMainSection(p, card)
	s.generalPermissionsSummaryCard(p, card)
	s.defaultOpenerSummaryCard(p, card)
	s.keptFilesSection(p, card)

	if s.host.PlatformDesktop() {
		s.updatesSection(p, card)
	} else {
		// iPhone and iPad update through TestFlight or the App Store; the
		// in-app updater exists only for the Mac bundle, so its check button
		// could only fail here.
		kit.SettingsHeading(p, tx.SettingsAboutHeading())
		kit.SettingsCard(card, func() {
			kit.SettingsRow(p, tx.UpdatesCurrentVersion(s.host.AppVersion()), tx.UpdatesMobileStoreDetail(), nil)
			kit.SettingsRule(p)
			s.shortcutsRow(p, "")
		})
	}
	s.RenderAdvancedSubpageRow(p, card, "general", "general_advanced", tx.GeneralAdvancedHint())
}

func (s *page) shortcutsRow(p kit.Palette, detail string) {
	kit.SettingsDrillRow("general-shortcuts-row", p, s.host.Tx().GeneralShortcutsRowTitle(), detail, "", func() {
		s.NavigateSubpage("shortcuts")
		s.host.ShortcutSettingsDidNavigate()
	})
}

// updatesSection says which version runs, and shows an update while there is one.
func (s *page) updatesSection(p kit.Palette, card style.Color) {
	tx := s.host.Tx()
	kit.SettingsHeading(p, tx.UpdatesHeading())
	live.Show(func() bool { active, _ := s.host.UpdatePhase(); return active }, func() {
		s.host.RenderUpdatesSettingsCard(p, card, false)
		kit.SettingsCardGap()
		kit.SettingsCard(card, func() { s.shortcutsRow(p, tx.GeneralShortcutsRowDesc()) })
	}, func() {
		kit.SettingsCard(card, func() {
			kit.SettingsDisclosureCustomRow("general-updates-row", p, tx.UpdatesHeading(), func() { s.NavigateSubpage("updates") }, func() {
				detail := live.Of(func() string { return s.host.UpdateStatusDetail(tx) })
				ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(2)).Children(func() {
					ui.Text(tx.UpdatesCurrentVersion(s.host.AppVersion())).Style(style.FontSize(kit.FontBody), style.TextColor(p.Text), style.SingleLine(true))
					ui.Show(func() bool { return detail() != "" }, func() {
						ui.Text(detail).Style(style.FontSize(kit.FontLabel), style.TextColor(p.Muted), style.MaxLines(3), style.Ellipsis("…"))
					})
				})
				kit.SettingsButton("updates-quick-check", p, tx.UpdatesActionCheck()).
					Disabled(live.Of(func() bool { _, checking := s.host.UpdatePhase(); return checking })).
					OnClick(s.host.CheckForUpdatesInteractive)
			})
			kit.SettingsRule(p)
			s.shortcutsRow(p, "")
		})
	})
}

func (s *page) generalAdvancedSubpage(p kit.Palette, card style.Color) {
	tx := s.host.Tx()
	prefDoc := s.host.Prefs()
	f := &prefDoc.Interface
	kit.SettingsCard(card, func() {
		if s.host.PlatformDesktop() {
			s.SwitchSetting(p, "interface-show-on-launch", tx.InterfaceShowOnLaunch(), "", &f.ShowOnLaunch)
			kit.SettingsRule(p)
		}
		s.SelectSetting(p, "interface-screensaver-idle", tx.ScreensaverIdleLabel(), &f.ScreensaverIdle, []kit.SelectOption{
			{Value: "Off", Label: tx.MotionOff()},
			{Value: "5m", Label: tx.ScreensaverIdle5m()},
			{Value: "10m", Label: tx.ScreensaverIdle10m()},
			{Value: "15m", Label: tx.ScreensaverIdle15m()},
			{Value: "30m", Label: tx.ScreensaverIdle30m()},
		})
		kit.SettingsRule(p)
		kit.SettingsRow(p, tx.UpdatesAutoLabel(), tx.UpdatesAutoDesc(), func() {
			kit.SettingsSelect(live.Field(func() *string { return &prefDoc.Updates.Automation }), func() []kit.SelectOption { return s.host.UpdateAutomationOptions(tx) }).
				Key("updates-automation").Style(style.MinWidth(190)).Label(tx.UpdatesAutoLabel()).OnChange(s.host.UpdatePreferencesChanged)
		})
	})
}

func (s *page) appearanceSettings(p kit.Palette, card style.Color) {
	if s.at.subpage == "appearance_advanced" {
		s.appearanceAdvancedSubpage(p, card)
		return
	}
	tx := s.host.Tx()
	f := &s.host.Prefs().Interface
	live.From(s.narrow, func(narrow bool) {
		s.schemeChoices(p, card, narrow)
		sliderW := float32(160)
		if narrow {
			sliderW = 136
			s.presetThemes(p, card)
			s.moreThemes(p, card)
		} else {
			s.themeStrip(p, card)
		}
		kit.SettingsCardGap()
		kit.SettingsCard(card, func() {
			s.sliderSetting(p, sliderSetting{
				key: "interface-font-size", title: tx.InterfaceTextSize(), width: sliderW, value: live.Field(func() *float64 { return &f.FontSize }), lo: 12, hi: 20, step: 1,
				said: func() string { return fmt.Sprintf("%.0f", s.host.ContentFontSizeFloat()) },
			})
		})
	})
	s.RenderAdvancedSubpageRow(p, card, "appearance", "appearance_advanced", tx.AppearanceAdvancedHint())
}

// schemeChoices are light, dark, and what the system says.
func (s *page) schemeChoices(p kit.Palette, card style.Color, narrow bool) {
	tx := s.host.Tx()
	f := &s.host.Prefs().Interface
	gap := float32(12)
	var high func() float32
	if narrow {
		gap, high = 8, live.Just[float32](56)
	}
	kit.SettingsCard(card, func() {
		ui.Row().Style(style.Padding(12, 0), style.Gap(gap), style.Width(style.Fill)).Children(func() {
			for scheme, opt := range []struct{ key, label, strip string }{
				{"scheme-auto", tx.SchemeAuto(), ""},
				{"scheme-light", tx.SchemeLight(), "light"},
				{"scheme-dark", tx.SchemeDark(), "dark"},
			} {
				AppearanceChoice(p, AppearanceChoiceOpts{
					Key: opt.key, Label: opt.label, PreviewHeight: high,
					Selected: func() bool { return f.Scheme == scheme },
					Action: func() {
						f.Scheme = scheme
						s.Window.ThemeStripMode = opt.strip
						s.host.PreferencesChanged()
					},
					Body: func() { s.AppearancePreview(scheme) },
				})
			}
		})
	})
}

// sliderSetting is a number set along a line from lo to hi. said is what it comes
// to, at the end of the line.
type sliderSetting struct {
	key, title   string
	width        float32
	value        *ui.Signal[float64]
	lo, hi, step float64
	said         func() string
}

func (s *Controller) sliderSetting(p kit.Palette, of sliderSetting) {
	kit.SettingsRow(p, of.title, "", func() {
		ui.StepSlider(of.value, of.lo, of.hi, of.step).Key(of.key).Style(style.Width(of.width)).Label(of.title).OnChange(s.host.PreferencesChanged)
		ui.Text(live.Of(of.said)).Style(style.Width(48), style.TextAlign(style.End), style.FontSize(kit.FontBody), style.FontFeatures("tnum"), style.TextColor(p.Muted))
	})
}

func (s *page) appearanceAdvancedSubpage(p kit.Palette, card style.Color) {
	tx := s.host.Tx()
	f := &s.host.Prefs().Interface
	material, density, pane, motion, _ := s.host.AppearanceMirrors()
	changed := s.host.PreferencesChanged

	kit.SettingsCard(card, func() {
		ui.Column().Style(style.Padding(12, 0, 10, 0), style.Gap(10), style.Width(style.Fill)).Children(func() {
			ui.Text(tx.InterfaceStyle()).Style(style.FontSize(kit.FontLabel), style.FontWeight(kit.WeightMedium), style.TextColor(p.Muted))
			ui.Row().Style(style.Gap(12), style.Width(style.Fill)).Children(func() {
				for i, opt := range []struct{ key, label string }{{"style-classic", tx.MaterialClassic()}, {"style-glass", tx.MaterialGlass()}} {
					AppearanceChoice(p, AppearanceChoiceOpts{
						Key: opt.key, Label: opt.label,
						Selected: func() bool { return *material == 1-i },
						Action:   func() { *material = 1 - i; changed() },
						Body:     func() { s.interfaceStylePreview(i == 1) },
					})
				}
			})
		})
		kit.SettingsRule(p)
		kit.SettingsRow(p, tx.AppearanceDensityLabel(), "", func() {
			segments("interface-pane-style", tx.AppearanceDensityLabel(), func() int { return *pane }, func(i int) {
				*pane, *density = i, 1-i
				changed()
			}, tx.DensityComfortable(), tx.DensityCompact()).Style(s.segmentsWidth(160, 222, 96))
		})
		kit.SettingsRule(p)
		if kit.IsPhoneWorkspace() {
			s.motionChoices(p, motion)
		} else {
			kit.SettingsRow(p, tx.InterfaceAnimationStyle(), "", func() {
				kit.MotionSegmented(tx, kit.MotionSegmentedOpts{
					Key: "interface-motion", Label: tx.InterfaceAnimationStyle(), MinWidth: s.roomFor(200, 340, 80),
					Mode: func() *int { return motion }, OnChange: changed,
				})
			})
		}
		s.renderStreamRevealSettings(p)
	})
	if s.host.PlatformDesktop() {
		kit.SettingsFootnote(p, tx.InterfaceGlassNote())
	}

	minW, maxW, stepW := s.host.ContentMaxWidthBounds()
	contentWidth := live.Via(func() float64 {
		if f.ContentMaxWidth <= 0 {
			return s.host.ContentMaxWidthSetting()
		}
		return f.ContentMaxWidth
	}, func(w float64) { f.ContentMaxWidth = w })
	kit.SettingsHeading(p, tx.TypographyFontsHeading())
	kit.SettingsCard(card, func() {
		s.sliderSetting(p, sliderSetting{
			key: "interface-ui-scale", title: tx.InterfaceScale(), width: 160, value: live.Field(func() *float64 { return &f.UIScale }), lo: 80, hi: 150, step: 5,
			said: func() string { return fmt.Sprintf("%.0f%%", s.host.ResolvedUIZoom()*100) },
		})
		kit.SettingsRule(p)
		s.sliderSetting(p, sliderSetting{
			key: "interface-content-width", title: tx.InterfaceContentWidth(), width: 160, value: contentWidth, lo: minW, hi: maxW, step: stepW,
			said: func() string { return s.host.ContentWidthDisplay(tx) },
		})
		kit.SettingsRule(p)
		s.renderTypographyAdvancedRows(p)
	})

	kit.SettingsCardGap()
	s.renderCustomThemesAdvancedCard(p, card)
}

// roomFor is how wide a control may be beside its title: what the page leaves
// when beside is taken off, from least to most.
func (s *Controller) roomFor(least, most, beside float32) func() float32 {
	return live.Of(func() float32 { return min(most, max(least, s.host.Viewport().UsableW-beside)) })
}

// segmentsWidth fills the line on a phone, where a control stands below its
// title, and is as wide as there is room elsewhere.
func (s *Controller) segmentsWidth(least, most, beside float32) style.Attr {
	if kit.IsPhoneWorkspace() {
		return style.Width(style.Fill)
	}
	return style.MinWidth(s.roomFor(least, most, beside))
}

// motionChoices are the animation styles as large buttons, two in a line.
func (s *page) motionChoices(p kit.Palette, motion *int) {
	tx := s.host.Tx()
	ui.Column().Style(style.Width(style.Fill), style.Padding(10, 0), style.Gap(8)).Children(func() {
		ui.Text(tx.InterfaceAnimationStyle()).Style(style.FontSize(kit.FontBody), style.TextColor(p.Text))
		ui.Row().Style(style.Width(style.Fill), style.Wrap(true), style.Gap(8)).Children(func() {
			for i, label := range []string{tx.MotionSnappy(), tx.MotionNatural(), tx.MotionOverdrive(), tx.MotionOff()} {
				mode := kit.SegmentIndexToMotion(i)
				chosen := live.Of(func() bool { return kit.MotionMode(*motion) == mode })
				btn := ui.ButtonBase().Key(fmt.Sprintf("interface-motion-choice-%d", i)).Label(label).AccessSelected(chosen).
					Style(style.MinWidth(130), style.MinHeight(kit.WorkspaceControlSize(36)), style.Grow(1), style.Padding(0, 12), style.Radius(9),
						style.Background(p.Text.Alpha(.06)), style.TextColor(p.Text), style.Pressed(style.Background(p.Pressed)),
						kit.Holds(chosen, style.Background(p.AccentContainer), style.TextColor(p.AccentOnContainer)))
				kit.ApplyTouchPressScale(btn, .96, kit.MotionContextDisabled())
				btn.Children(func() {
					ui.Text(label).Style(style.FontSize(kit.FontBody), style.FontWeight(kit.WeightMedium), style.SingleLine(true), kit.Holds(chosen, style.FontWeight(kit.WeightStrong)))
				})
				btn.OnClick(func() {
					*motion = int(mode)
					s.host.PreferencesChanged()
				})
			}
		})
	})
}

func (s *Controller) renderTypographyAdvancedRows(p kit.Palette) {
	tx := s.host.Tx()
	f := &s.host.Prefs().Interface
	changed := s.host.PreferencesChanged

	s.fontRowSetting(p, fontPicker{
		key: "typo-ui-font", title: tx.TypographyUIFont(), detail: tx.TypographyUIFontDesc(), choice: &f.FontFamily, onChange: changed,
		lead: []kit.SelectOption{{Value: "", Label: tx.FontSystem()}},
	})
	kit.SettingsRule(p)
	s.fontRowSetting(p, fontPicker{
		key: "typo-mono-font", title: tx.TypographyMonoFont(), detail: tx.TypographyMonoFontDesc(), choice: &f.MonoFontFamily, onChange: changed, code: true,
		lead: []kit.SelectOption{{Value: "", Label: tx.FontSystem()}},
	})
	kit.SettingsRule(p)
	kit.SettingsRow(p, tx.TypographyLineHeight(), tx.TypographyLineHeightDesc(), func() {
		ui.NumberInput(live.Field(func() *float64 { return &f.LineHeight }), 1.2, 2.0, 0.05).Key("typo-line-height").
			Style(style.Width(numberFieldWidth)).Label(tx.TypographyLineHeight()).OnChange(changed)
	})
	live.Show(s.host.HasCustomTypography, func() {
		kit.SettingsRule(p)
		ui.Row().Style(style.Width(style.Fill), style.Padding(8, 0), style.Justify(style.End)).Children(func() {
			kit.SettingsButton("typography-reset", p, tx.TypographyRestoreDefault()).OnClick(s.host.ResetTypography)
		})
	})
}

func (s *page) followUpBehaviorCard(p kit.Palette, card style.Color) {
	tx := s.host.Tx()
	f := &s.host.Prefs().Interface
	hint := tx.AgentFollowUpDesktopFootnote()
	if kit.UsesTouchControls() || !s.host.PlatformDesktop() {
		hint = tx.AgentFollowUpTouchFootnote()
	} else if runtime.GOOS != "darwin" {
		hint = tx.AgentFollowUpDesktopFootnoteCtrl()
	}
	width := style.MinWidth(170)
	if kit.IsPhoneWorkspace() {
		width = style.Width(style.Fill)
	}
	kit.SettingsHeading(p, tx.SessionsConversationHeading(), true)
	kit.SettingsCard(card, func() {
		kit.SettingsRow(p, tx.AgentFollowUpHeading(), hint, func() {
			behaviors := []string{prefs.FollowUpBehaviorQueue, prefs.FollowUpBehaviorSteer}
			segments("interface-followup-seg", tx.AgentFollowUpHeading(), func() int {
				return int(kit.BoolToFloat(s.host.FollowUpBehavior() == prefs.FollowUpBehaviorSteer))
			}, func(i int) {
				if f.FollowUpBehavior != behaviors[i] {
					f.FollowUpBehavior = behaviors[i]
					s.host.PreferencesChanged()
				}
			}, tx.AgentQueueButton(), tx.AgentSteerButton()).Style(width)
		})
		kit.SettingsRule(p)
		s.SwitchSetting(p, "interface-voice-builtin-mic", tx.InterfaceVoicePreferBuiltInMic(), tx.InterfaceVoicePreferBuiltInMicDesc(), &f.VoicePreferBuiltInMic)
	})
}

// AppearanceChoiceOpts is one look to choose, shown as a small picture.
type AppearanceChoiceOpts struct {
	Key, Label string
	Selected   func() bool
	Action     func()
	Body       func()
	// PreviewHeight is how high the picture is, when that does not go with its
	// width.
	PreviewHeight func() float32
}

func AppearanceChoice(p kit.Palette, o AppearanceChoiceOpts) ui.Element {
	chosen := live.Of(o.Selected)
	b := ui.ButtonBase().Key(o.Key).Group().Label(o.Label).AccessSelected(chosen).
		Style(style.Grow(1), style.MinWidth(0), style.Direction(style.Vertical), style.Gap(6), style.Align(style.Stretch))
	kit.ApplyInteractivePressScale(b, .975, .95, kit.MotionContextDisabled())
	b.Children(func() {
		box := ui.Box().Style(style.Width(style.Fill), style.Radius(8), style.BorderWidth(1), style.BorderColor(p.Text.Alpha(.12)), hoverEdge(chosen, p.Text.Alpha(.22)))
		if o.PreviewHeight != nil {
			box.Style(style.Height(live.Of(o.PreviewHeight)))
		} else {
			box.Style(style.AspectRatio(kit.GoldenPhi))
		}
		box.Children(func() {
			o.Body()
			chosenRing(p.Accent, chosen, 3.5, 10.5)
		})
		ui.Text(o.Label).Style(style.FontSize(kit.FontLabel), style.SingleLine(true), style.TextColor(p.Text), style.AlignSelf(style.Center), kit.Holds(chosen, style.FontWeight(kit.WeightStrong)))
	})
	b.OnClick(o.Action)
	return b
}

// hoverEdge is the edge of a picture to choose while the pointer is over it and
// it is not the choice.
func hoverEdge(chosen func() bool, edge style.Color) style.Attr {
	if kit.HasTouchPointer() {
		return style.Of()
	}
	return style.When(func() bool { return !chosen() }, style.GroupHover(style.BorderColor(edge)))
}

// chosenRing goes round the element it is made in while that is what is chosen,
// off its edge by gap.
func chosenRing(color style.Color, chosen func() bool, gap, radius float32) {
	ring := ui.Box().Style(style.Position(style.Absolute), style.Insets(-gap), style.Radius(radius), style.BorderWidth(2), style.BorderColor(color),
		live.Style(func() style.Attr {
			if chosen() {
				return style.Of(style.Opacity(1), style.Scale(1))
			}
			return style.Of(style.Opacity(0), style.Scale(1.025))
		})).IgnoreInput(true)
	if !kit.MotionContextDisabled() {
		ring.Style(ui.Animate(&ui.Transition{Opacity: true, Pose: true, Animation: kit.MotionControlAnim(kit.MotionContextMode())}))
	}
}

func (s *Controller) TargetPreviewDark() bool {
	switch s.host.Prefs().Interface.Scheme {
	case 1:
		return false
	case 2:
		return true
	default:
		return kit.IsDark()
	}
}

// looks are Kong's colors, light and dark.
type looks struct{ light, dark kit.Palette }

func (s *Controller) looks() looks {
	return looks{light: s.host.PaletteFor(false), dark: s.host.PaletteFor(true)}
}

// AppearancePreview is a small Kong as scheme shows it.
func (s *Controller) AppearancePreview(scheme int) {
	live.From(s.looks, func(l looks) { appearancePreview(l.light, l.dark, scheme) })
}

func appearancePreview(lp, dp kit.Palette, scheme int) {
	middle := style.Of(style.Position(style.Absolute), style.Attach(style.AnchorCenter, style.AnchorCenter))
	ui.Box().Style(style.Width(style.Fill), style.Height(style.Fill), style.Radius(8), style.Overflow(style.Clip)).Children(func() {
		if scheme == 0 {
			half := style.Of(style.Position(style.Absolute), style.Top(0), style.Bottom(0), style.Width(style.Percent(50)), style.Overflow(style.Clip))
			ui.Box().Style(half, style.Left(0)).Children(func() { kit.RenderPixelChoiceBackdrop(false, lp) })
			ui.Box().Style(half, style.Right(0)).Children(func() { kit.RenderPixelChoiceBackdrop(true, dp) })
		}
		p, wordAlpha, dot := lp, float32(.08), lp.Accent
		if scheme == 2 {
			p, wordAlpha, dot = dp, .10, dp.PixelTertiary
		}
		if scheme != 0 {
			kit.RenderPixelChoiceBackdrop(scheme == 2, p)
		}
		corner := style.Of(style.Position(style.Absolute), style.Right(5), style.Bottom(5), style.Width(4), style.Height(4))
		ui.Box().Style(middle, style.Width(44), style.Height(40), style.Radius(5), style.Background(p.Canvas), style.BorderWidth(.75), style.BorderColor(p.BorderStrong), style.Overflow(style.Clip)).Children(func() {
			ui.Image(kit.UIImage("InterfaceTrafficLights", scheme == 2)).Style(style.Height(6), style.Width(18), style.Margin(3))
			ui.Row().Style(style.Position(style.Absolute), style.Left(3), style.Right(3), style.Top(12), style.Bottom(3), style.Gap(3)).Children(func() {
				ui.Box().Style(style.Width(10), style.Height(style.Fill), style.Radius(2), style.Background(p.SurfaceSubtle))
				ui.Box().Style(style.Grow(1), style.Height(style.Fill), style.Radius(2), style.Background(p.Text.Alpha(wordAlpha)))
			})
			ui.Box().Style(corner, style.Background(dot))
			if scheme == 0 {
				ui.Box().Style(style.Position(style.Absolute), style.Right(0), style.Top(0), style.Bottom(0), style.Width(22), style.Background(dp.Canvas)).Children(func() {
					ui.Box().Style(style.Position(style.Absolute), style.Left(0), style.Top(0), style.Bottom(0), style.Width(.5), style.Background(dp.PixelSecondary.Alpha(.45)))
					ui.Box().Style(corner, style.Background(dp.PixelTertiary))
					ui.Box().Style(style.Position(style.Absolute), style.Left(3), style.Right(3), style.Top(12), style.Bottom(3), style.Radius(2), style.Background(dp.Text.Alpha(.12)))
				})
			}
		})
	})
}

// interfaceStylePreview is a round button as the interface style draws it.
func (s *Controller) interfaceStylePreview(glass bool) {
	type shown struct {
		dark bool
		p    kit.Palette
	}
	live.From(func() shown {
		dark := s.TargetPreviewDark()
		return shown{dark, s.host.PaletteFor(dark)}
	}, func(v shown) {
		ui.Box().Style(style.Width(style.Fill), style.Height(style.Fill), style.Radius(8), style.Overflow(style.Clip)).Children(func() {
			kit.RenderPixelChoiceBackdrop(v.dark, v.p)
			interfaceStyleOrb(glass, v.dark, v.p)
		})
	})
}

func interfaceStyleOrb(glass, dark bool, p kit.Palette) {
	primary, secondary, tertiary := kit.PixelAccents(dark, p)
	white := style.Hex("#ffffff")
	color, border := p.Canvas, p.BorderStrong
	if dark {
		color = p.SurfaceSubtle
	}
	if glass && dark {
		color = p.SurfaceSubtle.Mix(tertiary, 0.24).Alpha(0.56)
		border = tertiary.Mix(white, 0.28).Alpha(0.84)
	} else if glass {
		color = p.SurfaceRaised.Mix(tertiary, 0.22).Alpha(0.54)
		border = tertiary.Mix(white, 0.55).Alpha(0.90)
	}
	centered := style.Of(style.Align(style.Center), style.Justify(style.Center))
	ui.Box().Style(style.Position(style.Absolute), style.Attach(style.AnchorCenter, style.AnchorCenter), centered,
		style.Width(44), style.Height(44), style.Radius(22), style.Background(color), style.BorderWidth(1), style.BorderColor(border)).Children(func() {
		if !glass {
			ui.Box().Style(style.Width(7), style.Height(7), style.Radius(1.5), style.Background(primary))
			return
		}
		ui.Box().Style(centered, style.Width(24), style.Height(24), style.Radius(12), style.Background(secondary.Alpha(0.16)), style.BorderWidth(.75), style.BorderColor(border.Alpha(0.55))).Children(func() {
			ui.Box().Style(style.Width(7), style.Height(7), style.Radius(2), style.Background(tertiary))
		})
	})
}
