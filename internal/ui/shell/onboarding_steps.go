package shell

import (
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// onboardingStepTime is how long a step takes to come in.
const onboardingStepTime = 220 * time.Millisecond

func (g *guide) welcomeStep(compact bool) {
	badge, sub, gap := float32(55), float32(kit.FontHeading), float32(13)
	if compact {
		badge, sub, gap = 42, kit.FontReading, 8
	}
	ui.Column().Key("onboard-welcome-body").Style(s.Width(s.Fill), s.MaxWidth(610), s.Align(s.Center), s.Gap(gap)).Children(func() {
		g.badge(badge)

		wordGap := float32(10)
		if strings.HasPrefix(g.host.EffectiveLocale(), "zh") {
			wordGap = 2
		}
		ui.Row().Key("onboard-hero-title").Style(s.Wrap(true), s.Justify(s.Center), s.Gap(wordGap)).Role(ui.RoleHeading).Level(1).
			Label(g.tx.OnboardingHeroPrefix() + " " + g.tx.OnboardingHeroBrand()).Children(func() {
			title := s.Of(s.FontSize(kit.FontFigure), s.FontWeight(kit.WeightStrong), s.SingleLine(true))
			ui.Text(g.tx.OnboardingHeroPrefix()).Style(title, s.TextColor(g.p.Text))
			ui.Text(g.tx.OnboardingHeroBrand()).Style(title, s.TextColor(g.p.Accent))
		})
		ui.Text(g.tx.OnboardingHeroSubtitle()).Style(s.FontSize(sub), s.TextColor(g.tones.Secondary), s.TextAlign(s.Center))

		ui.Row().Key("onboard-hero-pills").Style(s.Wrap(true), s.Justify(s.Center), s.Gap(8), s.Padding(2, 0)).Children(func() {
			g.pill(g.host.SparkIcon(), g.tx.OnboardingPillParallel())
			if g.desktop {
				g.pill(kit.LayerTiled, g.tx.OnboardingPillSplits())
			}
			g.pill(kit.TailnetIcon, g.tx.OnboardingPillRemote())
		})
		ui.Box().Style(s.PaddingTop(4)).Children(func() {
			g.mainButton("onboard-cta-start", g.tx.OnboardingGetStarted(), func() { g.goTo(OnboardStepAppearance) })
		})
	})
}

// badge is the app's icon with a glow and motes of pixels around it.
func (g *guide) badge(size float32) {
	dark := g.frame.Theme.Dark
	ui.Box().Key("onboard-hero-badge").Style(s.Width(size+4), s.Height(size+4), s.Radius(13), s.Align(s.Center), s.Justify(s.Center),
		s.Shadow(s.BoxShadow{Y: 10, Blur: 28, Color: s.RGBA(0, 0, 0, 0.28)})).Draw(func(pt *ui.Painter, r ui.Rect) {
		primary, _, tertiary := kit.PixelAccents(dark, g.p)
		kit.DrawHD2DGlow(pt, r.X+r.W*0.44, r.Y+r.H*0.46, r.W*0.95, primary, kit.MapBoolFloat(dark, 0.30, 0.16))
		kit.DrawHD2DGlow(pt, r.X+r.W*0.64, r.Y+r.H*0.38, r.W*0.72, tertiary, kit.MapBoolFloat(dark, 0.24, 0.12))
		for _, m := range []struct {
			dx, dy float32
			col    s.Color
		}{
			{-6, 6, primary.Alpha(0.85)},
			{r.W + 3, 4, tertiary.Alpha(0.92)},
			{r.W + 4, r.H - 9, primary.Alpha(0.75)},
			{-5, r.H - 6, tertiary.Alpha(0.72)},
		} {
			pt.Fill(ui.Rect{X: r.X + m.dx, Y: r.Y + m.dy, W: 3, H: 3}, m.col, 0)
		}
	}).Children(func() {
		ui.Image(live.Of(g.CurrentAppIconBadge)).Style(s.Width(size), s.Height(size))
	})
}

func (g *guide) pill(icon kit.IconRef, label string) {
	pill := ui.Row().Style(s.Height(28), s.Padding(0, 12), s.Gap(6))
	kit.ApplyPillSurface(pill, g.p, 14, nil)
	pill.Children(func() {
		icon.StandardView(g.p.Accent).Style(s.NoShrink(true))
		ui.Text(label).Style(s.FontSize(kit.FontLabel), s.TextColor(g.tones.Secondary), s.SingleLine(true))
	})
}

func (g *guide) card(key string, compact bool, body func()) {
	glass := *g.host.MaterialPtr() == 0
	bg, border := g.p.SurfaceRaised.Alpha(kit.MapBoolFloat(glass, 0.88, 0.95)), g.p.Border
	if g.frame.Theme.Dark {
		bg, border = g.p.SurfaceRaised.Alpha(kit.MapBoolFloat(glass, 0.76, 0.84)), g.p.BorderStrong
	}
	padY, padX, gap := float32(21), float32(21), float32(13)
	if compact {
		padY, padX, gap = 14, 15, 10
	}
	ui.Column().Key(key).Style(s.Width(s.Fill), s.MaxWidth(560), s.Padding(padY, padX), s.Radius(13), s.Gap(gap),
		s.Background(bg), s.BorderWidth(0.75), s.BorderColor(border),
		s.Shadow(s.BoxShadow{Y: 16, Blur: 40, Color: s.RGBA(0, 0, 0, 0.22)})).Children(body)
}

// title heads a card. sub may be empty.
func (g *guide) title(title, sub string) {
	ui.Column().Style(s.Gap(4)).Children(func() {
		ui.Text(title).Role(ui.RoleHeading).Level(1).Style(s.FontSize(kit.FontDisplay), s.FontWeight(kit.WeightStrong), s.TextColor(g.p.Text))
		if sub != "" {
			ui.Text(sub).Style(s.FontSize(kit.FontBody), s.TextColor(g.tones.Secondary))
		}
	})
}

func (g *guide) rule() { ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(g.p.Border)) }

// label names what is below it.
func (g *guide) label(text string, tone s.Color) {
	ui.Text(text).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightStrong), s.TextColor(tone))
}

// buttons is the last row of a card, with the way back at its start.
func (g *guide) buttons(key string, back int, next func()) {
	ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(8), s.Justify(s.SpaceBetween)).Children(func() {
		g.button(key, g.tx.OnboardingBack(), func() { g.goTo(back) })
		next()
	})
}

func (g *guide) appearanceStep(compact bool) {
	f := &g.host.Prefs().Interface
	narrow := func() bool { return g.vp().UsableW < 560 }
	g.card("onboard-card-appearance", compact, func() {
		g.title(g.tx.OnboardingAppearanceTitle(), g.tx.OnboardingAppearanceSubtitle())
		g.rule()

		ui.Column().Style(s.Width(s.Fill), s.Gap(7)).Children(func() {
			g.label(g.tx.InterfaceColorScheme(), g.tones.Secondary)
			ui.Row().Style(s.Gap(10), s.Width(s.Fill)).Children(func() {
				for scheme, opt := range []struct{ key, label string }{
					{"onboard-scheme-0", g.tx.SchemeAuto()},
					{"onboard-scheme-1", g.tx.SchemeLight()},
					{"onboard-scheme-2", g.tx.SchemeDark()},
				} {
					g.host.RenderAppearanceChoice(AppearanceChoiceSpec{
						Palette: g.p, Key: opt.key, Label: opt.label, SchemeIdx: scheme,
						Selected: func() bool { return f.Scheme == scheme },
						// Flatten the previews only when the card is short of room; a
						// compact but roomy window (800×600) keeps readable ones.
						PreviewHeight: func() float32 {
							if compact && (narrow() || g.vp().UsableH < 560) {
								return 34
							}
							return 55
						},
						OnSelect: func() {
							f.Scheme = scheme
							g.host.PreferencesChanged()
						},
					})
				}
			})
		})
		if g.desktop {
			g.materialPicker()
		}
		live.Show(narrow, g.motionButtons, func() {
			g.choice(g.tx.InterfaceAnimationStyle(), live.Just(false), func() {
				kit.MotionSegmented(g.tx, kit.MotionSegmentedOpts{
					Key: "onboard-motion", Label: g.tx.InterfaceAnimationStyle(), MinWidth: live.Just[float32](336),
					Mode: g.host.MotionPtr, OnChange: g.host.PreferencesChanged,
				})
			})
		})
		g.rule()
		g.buttons("onboard-back-1", OnboardStepWelcome, func() {
			g.mainButton("onboard-next-1", g.tx.OnboardingContinue(), func() { g.goTo(OnboardStepReady) })
		})
	})
}

// choice is a line that names a choice and holds its control, which goes below
// the name while stacked.
func (g *guide) choice(name string, stacked func() bool, control func()) {
	ui.Row().Style(s.Width(s.Fill), s.Gap(12), s.Justify(s.SpaceBetween),
		s.When(live.Of(stacked), s.Direction(s.Vertical), s.Gap(6), s.Align(s.Start), s.Justify(s.Start))).Children(func() {
		ui.Text(name).Style(s.FontSize(kit.FontBody), s.TextColor(g.p.Text))
		control()
	})
}

func (g *guide) materialPicker() {
	stacked := func() bool { return g.vp().UsableW < 460 }
	g.choice(g.tx.InterfaceStyle(), stacked, func() {
		at := live.Copy(func() int { return 1 - *g.host.MaterialPtr() })
		kit.SettingsSegmented("onboard-material", at, g.tx.MaterialClassic(), g.tx.MaterialGlass()).
			Label(g.tx.InterfaceStyle()).
			Style(live.Style(func() s.Attr {
				if stacked() {
					return s.Width(s.Fill)
				}
				return s.MinWidth(min(196, max(160, g.vp().UsableW-80)))
			})).
			OnChange(func() {
				*g.host.MaterialPtr() = 1 - at.Peek()
				g.host.PreferencesChanged()
			})
	})
}

// motionButtons choose the animation style in a card too narrow for one row.
func (g *guide) motionButtons() {
	ui.Column().Style(s.Width(s.Fill), s.Gap(7)).Children(func() {
		ui.Text(g.tx.InterfaceAnimationStyle()).Style(s.FontSize(kit.FontBody), s.TextColor(g.p.Text))
		ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(8)).Children(func() {
			for i, label := range []string{g.tx.MotionSnappy(), g.tx.MotionNatural(), g.tx.MotionOverdrive(), g.tx.MotionOff()} {
				chosen := live.Of(func() bool { return kit.MotionToSegmentIndex(kit.MotionMode(*g.host.MotionPtr())) == i })
				btn := ui.ButtonBase().Label(label).AccessSelected(chosen).Style(
					s.MinWidth(130), s.MinHeight(kit.WorkspaceControlSize(36)), s.Grow(1), s.Padding(0, 12), s.Radius(9),
					s.Background(g.p.SurfaceSubtle), s.BorderWidth(1), s.BorderColor(g.p.Border), s.Pressed(s.Background(g.p.Pressed)),
					kit.Holds(chosen, s.Background(g.p.AccentContainer), s.BorderColor(g.p.Accent.Alpha(0.5))))
				kit.ApplyTouchPressScale(btn, 0.96, g.still)
				btn.Children(func() {
					ui.Text(label).Style(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightMedium), s.TextColor(g.p.Text), s.SingleLine(true),
						s.When(chosen, s.FontWeight(kit.WeightStrong), s.TextColor(g.p.AccentOnContainer)))
				}).OnClick(func() {
					kit.PlayTouchHapticSelection()
					*g.host.MotionPtr() = int(kit.SegmentIndexToMotion(i))
					g.host.PreferencesChanged()
				})
			}
		})
	})
}

func (g *guide) readyStep(compact bool) {
	if !g.desktop {
		g.phoneReadyStep(compact)
		return
	}
	project := live.Memo(func() ReadyProjectSnapshot { return g.host.ReadyProject(g.tx) })
	g.card("onboard-card-ready", compact, func() {
		g.title(g.tx.OnboardingReadyTitle(), g.tx.OnboardingReadySubtitle())
		g.tray(ui.Column().Style(s.PaddingY(10), s.Gap(7)), g.agents)
		g.tray(ui.Row().Style(s.Wrap(true), s.PaddingY(10), s.Gap(10)), func() { g.project(project) })
		// Your devices: the Connect panel, or the devices this Mac already
		// reaches through its account.
		g.tray(ui.Column().Key("onboard-devices").Style(s.PaddingY(12), s.Gap(12)), func() {
			g.label(g.tx.DevicesConnectTitle(), g.tones.Tertiary)
			g.host.RenderDevicesConnect(g.p)
		})
		g.shortcuts()
		g.rule()
		g.buttons("onboard-back-2", OnboardStepAppearance, func() {
			ui.Row().Style(s.Gap(8), s.Wrap(true), s.Justify(s.End)).Children(func() {
				ui.Show(func() bool { return project().Count == 0 }, func() {
					g.button("onboard-open-project-enter", g.tx.OnboardingOpenProjectAndStart(), g.chooseProjectAndEnterWorkspace)
				})
				g.mainButton("onboard-enter-kong", g.tx.OnboardingEnterKong(), g.CompleteOnboarding)
			})
		})
	})
}

func (g *guide) phoneReadyStep(compact bool) {
	g.card("onboard-card-ready", compact, func() {
		g.title(g.tx.DevicesConnectTitle(), "")
		// The Connect panel: nearby computers, Scan QR Code, Paste a Link.
		ui.Column().Key("onboard-connect").Style(s.Width(s.Fill), s.Gap(14)).Children(func() { g.host.RenderDevicesConnect(g.p) })
		g.rule()
		g.buttons("onboard-back-2", OnboardStepAppearance, func() {
			live.Show(func() bool { return g.host.MobileReadyStatus().ConnectedCount == 0 }, func() {
				g.button("onboard-enter-kong", g.tx.DevicesConnectSkip(), g.CompleteOnboarding)
			}, func() {
				g.mainButton("onboard-enter-kong", g.tx.OnboardingEnterKong(), g.CompleteOnboarding)
			})
		})
	})
}

// tray gives box, a part of a card, its quiet ground.
func (g *guide) tray(box ui.Element, body func()) {
	box.Style(s.Width(s.Fill), s.Radius(10), s.Background(g.p.SurfaceSubtle), s.BorderWidth(0.5), s.BorderColor(g.p.Border), s.PaddingX(12)).
		Children(body)
}

// agents says which agents are ready, and whether Kong's server runs.
func (g *guide) agents() {
	g.label(g.tx.OnboardingEnvHeading(), g.tones.Tertiary)
	type line struct {
		says string
		tone s.Color
		busy bool
	}
	show := func(of func(env ReadyEnvSnapshot) line) {
		live.From(func() line { return of(g.host.ReadyEnvStatus()) }, func(l line) {
			ui.Row().Style(s.Gap(8)).Children(func() {
				kit.RenderPixelStateDot(8, l.tone, l.tone.Mix(s.Hex("#ffffff"), 0.28), l.busy, g.still)
				ui.Text(l.says).Style(s.FontSize(kit.FontBody), s.TextColor(g.p.Text), s.SingleLine(true), s.Ellipsis("…"))
			})
		})
	}
	show(func(env ReadyEnvSnapshot) line {
		switch {
		case !env.DaemonLoaded:
			return line{g.tx.OnboardingCodexChecking(), g.tones.Tertiary, true}
		case env.CodexState == "missing":
			return line{says: g.tx.OnboardingCodexMissing(), tone: g.p.Warning}
		case env.CodexState == "auth_needed":
			return line{says: g.tx.OnboardingCodexAuthNeeded(), tone: g.p.Warning}
		}
		return line{says: g.tx.OnboardingCodexReady(), tone: g.p.Success}
	})
	show(func(env ReadyEnvSnapshot) line {
		switch {
		case env.AgyLoaded && env.AgyState == "auth_needed":
			return line{says: g.tx.OnboardingAgyAuthNeeded(), tone: g.p.Info}
		case env.AgyLoaded && env.AgyState == "ready":
			return line{says: g.tx.OnboardingAgyReady(), tone: g.p.Success}
		}
		return line{says: g.tx.OnboardingAgyOptional(), tone: g.tones.Tertiary}
	})
	show(func(env ReadyEnvSnapshot) line {
		if env.ServerConnected {
			return line{says: g.tx.OnboardingServerConnected(), tone: g.p.Success}
		}
		return line{says: g.tx.OnboardingServerLocal(), tone: g.p.Info}
	})
}

// project names the project the user has, and lets them choose one.
func (g *guide) project(project func() ReadyProjectSnapshot) {
	has := func() bool { return project().Count > 0 }
	g.host.FolderIcon().StandardView(g.p.Accent).Style(s.NoShrink(true))
	ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
		g.label(g.tx.OnboardingProjectHeading(), g.tones.Tertiary)
		ui.Show(has, func() {
			ui.Text(func() string { return project().Name }).
				Style(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightStrong), s.TextColor(g.p.Text), s.SingleLine(true), s.Ellipsis("…"))
			ui.Show(func() bool { return project().RootPath != "" }, func() {
				ui.Text(func() string { return pathfmt.ShortenHome(project().RootPath) }).
					Style(s.FontSize(kit.FontCaption), s.TextColor(g.tones.Secondary), s.SingleLine(true), s.Ellipsis("…"))
			})
		}, func() {
			ui.Text(g.tx.OnboardingProjectEmpty()).Style(s.FontSize(kit.FontBody), s.TextColor(g.tones.Secondary), s.SingleLine(true))
		})
	})
	g.button("onboard-choose-project", func() string {
		if has() {
			return g.tx.OnboardingProjectAddAnother()
		}
		return g.tx.OnboardingProjectChoose()
	}, func() { g.host.OpenProjectPicker("") })
}

func (g *guide) shortcuts() {
	ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
		g.label(g.tx.OnboardingShortcutsHeading(), g.tones.Tertiary)
		ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Wrap(true)).Children(func() {
			for _, chip := range []struct{ label, id, usual string }{
				{g.tx.OnboardingShortcutNewChat(), "session.new", kit.PlatformCmdKeyText("⇧⌘N", "Ctrl+Shift+N")},
				{g.tx.OnboardingShortcutPalette(), "session.switch", kit.PlatformCmdKeyText("⌘K", "Ctrl+K")},
				{g.tx.OnboardingShortcutSidebar(), "client.sidebar.toggle", kit.PlatformCmdKeyText("⌘/", "Ctrl+/")},
			} {
				ui.Row().Style(s.Grow(1), s.MinWidth(120), s.Radius(8), s.Background(g.p.SurfaceSubtle), s.BorderWidth(0.5), s.BorderColor(g.p.Border),
					s.Padding(6, 9), s.Gap(6), s.Justify(s.SpaceBetween)).Children(func() {
					ui.Text(chip.label).Style(s.FontSize(kit.FontLabel), s.TextColor(g.tones.Secondary), s.SingleLine(true))
					ui.Box().Style(s.Padding(2, 6), s.Radius(5), s.Background(g.p.Hover), s.BorderWidth(0.5), s.BorderColor(g.p.BorderStrong)).Children(func() {
						ui.Text(live.Of(func() string { return kit.FirstNonEmptyString(g.host.ShortcutDisplayFor(chip.id), chip.usual) })).
							Style(s.FontSize(kit.FontCaption), s.FontWeight(kit.WeightStrong), s.TextColor(g.p.Text), s.SingleLine(true))
					})
				})
			}
		})
	})
}

func (ctrl *Controller) chooseProjectAndEnterWorkspace() {
	if ctrl.Onboarding.PickDirOverride != nil {
		chosen, ok := ctrl.Onboarding.PickDirOverride()
		chosen = strings.TrimSpace(chosen)
		if !ok || chosen == "" {
			return
		}
		ctrl.host.AddProjectFromDir(chosen)
		ctrl.CompleteOnboarding()
		return
	}
	ctrl.host.OpenProjectPickerWithDone(ctrl.CompleteOnboarding)
}

// button is a quiet button of a card.
func (g *guide) button[V ui.StringValue](key string, label V, do func()) {
	btn := ui.ButtonBase().Key(key).Label(label).Style(s.Height(kit.WorkspaceControlSize(32)), s.Padding(0, 14), s.Radius(9),
		s.BorderWidth(0.5), s.BorderColor(g.p.BorderStrong), s.Background(g.p.SurfaceSubtle),
		kit.Hovered(s.Background(g.p.Hover)), s.Pressed(s.Background(g.p.Pressed)))
	kit.ApplyTouchPressScale(btn, 0.96, g.still)
	btn.Children(func() {
		ui.Text(label).Style(s.FontSize(kit.FontBody), s.TextColor(g.p.Text), s.SingleLine(true))
	}).OnClick(func() {
		kit.PlayTouchHapticSelection()
		do()
	})
}

// mainButton is the button that goes on.
func (g *guide) mainButton(key, label string, do func()) {
	btn := ui.ButtonBase().Key(key).Label(label).Style(s.Height(kit.WorkspaceControlSize(36)), s.Padding(0, 20), s.Radius(10), s.Gap(7),
		s.Background(g.p.Accent), kit.Hovered(s.Background(g.p.Accent.Mix(s.Hex("#ffffff"), 0.08))), s.Pressed(s.Background(g.p.Accent.Alpha(0.84))))
	kit.ApplyTouchPressScale(btn, 0.96, g.still)
	btn.Children(func() {
		ui.Text(label).Style(s.FontSize(kit.FontReading), s.FontWeight(kit.WeightStrong), s.TextColor(g.p.AccentOnSolid), s.SingleLine(true))
		g.host.ForwardIcon().StandardView(g.p.AccentOnSolid).Style(s.NoShrink(true))
	}).OnClick(func() {
		kit.PlayTouchHapticMedium()
		do()
	})
}
