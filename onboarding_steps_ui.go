package main

import (
	"github.com/egoist/mygo/ui"
	"kong/locales"
	"path/filepath"
	"strconv"
	"strings"

	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
	settingsui "kong/internal/ui/settings"
)

func (a *app) renderOnboardingWelcomeStep(c *ui.Context, t *ui.Theme, p kit.Palette, tones agentTones, tx locales.Messages, disableMotion, compact bool) {
	badgeSize := float32(55)
	titleSize := float32(44)
	subSize := float32(15)
	gap := float32(13)
	if compact {
		badgeSize = 42
		titleSize = 34
		subSize = 13.5
		gap = 8
	}

	ui.Column(c.Key("onboard-welcome-body")).FillWidth().MaxWidth(610).AlignItems(ui.Center).Gap(gap).Children(func() {
		// Kong icon badge with HD-2D optical pixel halo and orbital pixel motes.
		heroBadge := ui.Box(c.Key("onboard-hero-badge")).Size(badgeSize+4, badgeSize+4).Radius(13).Center().
			Shadow(0, 10, 28, 0, ui.RGBA(0, 0, 0, 0.28))
		heroBadge.Draw(func(pt *ui.Painter, r ui.Rect) {
			primary, _, tertiary := kit.PixelAccents(t.Dark, p)
			kit.DrawHD2DGlow(pt, r.X+r.W*0.44, r.Y+r.H*0.46, r.W*0.95, primary, mapBoolFloat(t.Dark, 0.30, 0.16))
			kit.DrawHD2DGlow(pt, r.X+r.W*0.64, r.Y+r.H*0.38, r.W*0.72, tertiary, mapBoolFloat(t.Dark, 0.24, 0.12))
			motes := [4]struct {
				dx, dy float32
				col    ui.Color
			}{
				{-6, 6, primary.Alpha(0.85)},
				{r.W + 3, 4, tertiary.Alpha(0.92)},
				{r.W + 4, r.H - 9, primary.Alpha(0.75)},
				{-5, r.H - 6, tertiary.Alpha(0.72)},
			}
			for _, m := range motes {
				pt.Fill(ui.Rect{X: r.X + m.dx, Y: r.Y + m.dy, W: 3, H: 3}, m.col, 0)
			}
		})
		heroBadge.Children(func() {
			ui.Image(c, a.currentAppIconBadge()).Size(badgeSize, badgeSize)
		})

		// Two-tone Hero Headline matching poster.png composition
		wordGap := float32(10)
		if strings.HasPrefix(a.effectiveLocale(c), "zh") {
			wordGap = 2
		}
		heroLabel := tx.OnboardingHeroPrefix() + " " + tx.OnboardingHeroBrand()
		ui.Row(c.Key("onboard-hero-title")).Wrap().Justify(ui.Center).AlignItems(ui.Center).Gap(wordGap).
			Role(ui.RoleHeading).Level(1).Label(heroLabel).Children(func() {
			ui.Text(c, tx.OnboardingHeroPrefix()).FontSize(titleSize).FontWeight(700).TextColor(p.Text).SingleLine()
			ui.Text(c, tx.OnboardingHeroBrand()).FontSize(titleSize).FontWeight(700).TextColor(p.Accent).SingleLine()
		})

		ui.Text(c, tx.OnboardingHeroSubtitle()).FontSize(subSize).TextColor(tones.Secondary).TextAlign(ui.Center)

		// Feature capability pills
		ui.Row(c.Key("onboard-hero-pills")).Wrap().Justify(ui.Center).AlignItems(ui.Center).Gap(8).Padding(2, 0).Children(func() {
			a.renderOnboardingPill(c, t, p, tones, agentSparkIcon, tx.OnboardingPillParallel())
			if a.isDesktopPlatform() {
				a.renderOnboardingPill(c, t, p, tones, kit.LayerTiled, tx.OnboardingPillSplits())
			}
			a.renderOnboardingPill(c, t, p, tones, kit.TailnetIcon, tx.OnboardingPillRemote())
		})

		// Primary CTA button
		ui.Box(c).Padding(4, 0, 0, 0).Children(func() {
			a.renderOnboardingPrimaryCTA(c, p, "onboard-cta-start", tx.OnboardingGetStarted(), disableMotion, func() {
				a.setOnboardingStep(onboardStepAppearance, c.Now())
			})
		})
	})
}

func (a *app) renderOnboardingPill(c *ui.Context, t *ui.Theme, p kit.Palette, tones agentTones, icon kit.IconRef, label string) {
	pill := ui.Row(c).Height(28).Padding(0, 12).Gap(6).AlignItems(ui.Center)
	a.applyPillSurface(pill, c, p, 14, false)
	pill.Children(func() {
		icon.StandardView(c, p.Accent).Shrink(0)
		ui.Text(c, label).FontSize(12).TextColor(tones.Secondary).SingleLine()
	})
}

func (a *app) renderOnboardingCard(c *ui.Context, key string, t *ui.Theme, p kit.Palette, compact bool, body func()) {
	bg := p.SurfaceRaised.Alpha(0.95)
	border := p.Border
	if t.Dark {
		bg = p.Pane.Alpha(0.92)
		border = p.BorderStrong.Alpha(0.78)
		if a.material == 0 {
			bg = ui.RGBA(26, 25, 24, 0.84)
		}
	} else if a.material == 0 {
		bg = ui.RGBA(252, 251, 248, 0.86)
	}
	padV := float32(21)
	gap := float32(13)
	if compact {
		padV = 13
		gap = 8
	}
	card := ui.Column(c.Key(key)).FillWidth().MaxWidth(520).Radius(13).
		Background(bg).Border(1, border).Padding(padV, 21).Gap(gap).
		Shadow(0, 14, 36, 0, ui.RGBA(0, 0, 0, 0.24))
	kit.ApplyHD2DCrystalRim(card, t.Dark, c.Preferences().HighContrast, p, 13, 0.18)
	card.Children(body)
}

func (a *app) renderOnboardingAppearanceStep(c *ui.Context, t *ui.Theme, p kit.Palette, tones agentTones, tx locales.Messages, disableMotion, compact bool) {
	f := &a.prefs.Interface
	vp := a.viewport
	if vp.WindowW == 0 {
		vp = a.updateViewportProfile(c)
	}
	narrowCard := vp.UsableW < 560
	previewH := float32(55)
	if compact {
		previewH = 34
	}
	a.renderOnboardingCard(c, "onboard-card-appearance", t, p, compact, func() {
		ui.Column(c).Gap(4).Children(func() {
			ui.Text(c, tx.OnboardingAppearanceTitle()).Role(ui.RoleHeading).Level(1).
				FontSize(22).FontWeight(600).TextColor(p.Text)
			ui.Text(c, tx.OnboardingAppearanceSubtitle()).FontSize(12.5).TextColor(tones.Secondary)
		})

		ui.Box(c).Height(1).FillWidth().Background(p.Border)

		// 1. Color Scheme live picker
		ui.Column(c).FillWidth().Gap(7).Children(func() {
			ui.Text(c, tx.InterfaceColorScheme()).FontSize(12).FontWeight(600).TextColor(tones.Secondary)
			ui.Row(c).Gap(10).FillWidth().Children(func() {
				schemes := []struct{ key, label string }{
					{"onboard-scheme-0", tx.SchemeAuto()},
					{"onboard-scheme-1", tx.SchemeLight()},
					{"onboard-scheme-2", tx.SchemeDark()},
				}
				for i, opt := range schemes {
					idx := i
					a.settings.AppearanceChoice(c, p, settingsui.AppearanceChoiceOpts{
						Key: opt.key, Label: opt.label, Selected: f.Scheme == idx,
						Action: func() {
							f.Scheme = idx
							a.preferencesChanged()
						},
						Body: func() {
							a.settings.AppearancePreview(c, idx, false)
						},
						PreviewHeight: previewH,
					})
				}
			})
		})

		// 2. Material Style (Classic vs Glass — macOS vibrancy only)
		if a.isDesktopPlatform() {
			matRow := ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Justify(ui.SpaceBetween)
			if vp.UsableW < 460 {
				matRow = ui.Column(c).FillWidth().Gap(6).AlignItems(ui.Start)
			}
			matRow.Children(func() {
				ui.Text(c, tx.InterfaceStyle()).FontSize(13).TextColor(p.Text)
				matSeg := kit.SettingsSegmented(c, c.Key("onboard-material"), kit.MotionMode(a.motion), &a.subsystems.onboarding.materialSeg, tx.MaterialClassic(), tx.MaterialGlass()).
					Label(tx.InterfaceStyle()).OnChange(func() {
					a.material = 1 - a.subsystems.onboarding.materialSeg
					a.preferencesChanged()
				})
				if vp.UsableW < 460 {
					matSeg.FillWidth()
				} else {
					matSeg.MinWidth(min(196, max(160, vp.UsableW-80)))
				}
			})
		}

		// 3. Animation Style (Snappy / Natural / Overdrive / Off)
		if narrowCard {
			ui.Column(c).FillWidth().Gap(7).Children(func() {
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
					a.metalPerf.motionSeg = kit.MotionToSegmentIndex(kit.MotionMode(a.motion))
					for _, opt := range opts {
						seg := opt.seg
						active := a.metalPerf.motionSeg == seg
						btn := ui.ButtonBase(c.Key("onboard-motion-choice-"+strconv.Itoa(seg))).
							MinWidth(130).MinHeight(a.touchControlSize(c, 36)).Grow(1).Padding(0, 12).
							Radius(9).Center().Label(opt.label).AccessSelected(active)
						if active {
							btn.Background(p.AccentContainer).Border(1, p.Accent.Alpha(0.5))
						} else if btn.Pressed() {
							btn.Background(p.Pressed).Border(1, p.Border)
						} else {
							btn.Background(p.SurfaceSubtle).Border(1, p.Border)
						}
						kit.ApplyTouchPressScale(c, btn, 0.96, disableMotion)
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
							a.touchHapticSelection(c)
							a.metalPerf.motionSeg = seg
							a.motion = int(kit.SegmentIndexToMotion(seg))
							a.preferencesChanged()
						})
					}
				})
			})
		} else {
			ui.Row(c).FillWidth().Gap(12).AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
				ui.Text(c, tx.InterfaceAnimationStyle()).FontSize(13).TextColor(p.Text)
				kit.MotionSegmented(c, tx, kit.MotionSegmentedOpts{
					Key:          "onboard-motion",
					Label:        tx.InterfaceAnimationStyle(),
					MinWidth:     336,
					MotionPtr:    &a.motion,
					MotionSegPtr: &a.metalPerf.motionSeg,
					OnChange:     a.preferencesChanged,
				})
			})
		}

		ui.Box(c).Height(1).FillWidth().Background(p.Border)

		ui.Row(c).FillWidth().Justify(ui.SpaceBetween).AlignItems(ui.Center).Children(func() {
			a.renderOnboardingSecondaryBtn(c, p, tones, "onboard-back-1", tx.OnboardingBack(), func() {
				a.setOnboardingStep(onboardStepWelcome, c.Now())
			})
			a.renderOnboardingPrimaryCTA(c, p, "onboard-next-1", tx.OnboardingContinue(), disableMotion, func() {
				a.setOnboardingStep(onboardStepReady, c.Now())
			})
		})
	})
}

type onboardingReadyRenderOpts struct {
	t             *ui.Theme
	p             kit.Palette
	tones         agentTones
	tx            locales.Messages
	usableW       float32
	disableMotion bool
	compact       bool
}

func (a *app) renderOnboardingMobileReadyStep(c *ui.Context, opts onboardingReadyRenderOpts) {
	t, p, tones, tx, disableMotion, compact :=
		opts.t, opts.p, opts.tones, opts.tx, opts.disableMotion, opts.compact
	hosts := a.remoteHostsSnapshot()
	connectedCount := len(hosts)
	if a.server.connected && connectedCount == 0 {
		connectedCount = 1
	}
	a.gw.mu.RLock()
	gwStore := a.gw.bootstrapStore
	a.gw.mu.RUnlock()
	if gwStore != nil {
		if n := len(gwStore.List()); n > connectedCount {
			connectedCount = n
		}
	}
	services := c.Services()
	a.renderOnboardingCard(c, "onboard-card-ready", t, p, compact, func() {
		ui.Column(c).Gap(4).Children(func() {
			ui.Text(c, tx.OnboardingMobileReadyTitle()).Role(ui.RoleHeading).Level(1).
				FontSize(22).FontWeight(600).TextColor(p.Text)
			ui.Text(c, tx.OnboardingMobileReadySubtitle()).FontSize(12.5).TextColor(tones.Secondary)
		})

		ui.Column(c).FillWidth().Radius(10).Background(p.SurfaceSubtle).Border(0.5, p.Border).
			Padding(12).Gap(8).Children(func() {
			statusLabel := tx.OnboardingMobileStatusNone()
			statusCol := p.Info
			if connectedCount > 0 {
				statusLabel = tx.OnboardingMobileStatusSaved(connectedCount)
				statusCol = p.Success
			}
			a.renderOnboardingStatusRow(c, p, statusCol, statusLabel, false, disableMotion)
			ui.Text(c, tx.OnboardingMobilePairHowTo()).FontSize(12).TextColor(tones.Secondary)
		})

		actionH := a.touchControlSize(c, 40)
		narrowBtn := opts.usableW < 520
		ui.Row(c).FillWidth().Wrap().Gap(8).Children(func() {
			var scanBtn ui.Element
			if connectedCount == 0 {
				scanBtn = kit.SettingsPrimaryButton(c, "onboard-scan-qr", p, tx.RemoteScanQR()).MinHeight(actionH)
			} else {
				scanBtn = kit.SettingsButton(c, "onboard-scan-qr", p, tx.RemoteScanQR()).MinHeight(actionH)
			}
			pasteBtn := kit.SettingsButton(c, "onboard-paste-pair", p, tx.RemotePastePairing()).MinHeight(actionH)
			addBtn := kit.SettingsButton(c, "onboard-add-host", p, tx.RemoteAddHost()).MinHeight(actionH)
			if narrowBtn {
				scanBtn.FillWidth()
				pasteBtn.FillWidth()
				addBtn.FillWidth()
			}
			scanBtn.OnClick(a.openMobileQRScanner)
			pasteBtn.OnClick(func() { a.subsystems.devices.PairRemoteHostFromInput(services.ReadClipboard()) })
			addBtn.OnClick(a.subsystems.devices.OpenAddRemoteHostModal)
		})

		ui.Box(c).Height(1).FillWidth().Background(p.Border)

		ui.Row(c).FillWidth().Wrap().Gap(8).Justify(ui.SpaceBetween).AlignItems(ui.Center).Children(func() {
			a.renderOnboardingSecondaryBtn(c, p, tones, "onboard-back-2", tx.OnboardingBack(), func() {
				a.setOnboardingStep(onboardStepAppearance, c.Now())
			})
			if connectedCount == 0 {
				a.renderOnboardingSecondaryBtn(c, p, tones, "onboard-enter-kong", tx.OnboardingEnterKong(), a.completeOnboarding)
			} else {
				a.renderOnboardingPrimaryCTA(c, p, "onboard-enter-kong", tx.OnboardingEnterKong(), disableMotion, a.completeOnboarding)
			}
		})
	})
}

func (a *app) renderOnboardingDesktopEnvCard(c *ui.Context, p kit.Palette, tones agentTones, tx locales.Messages, disableMotion bool) {
	ui.Column(c).FillWidth().Radius(10).Background(p.SurfaceSubtle).Border(0.5, p.Border).
		Padding(10, 12).Gap(7).Children(func() {
		ui.Text(c, tx.OnboardingEnvHeading()).FontSize(11.5).FontWeight(600).TextColor(tones.Tertiary)

		agentLabel, agentColor := tx.OnboardingCodexChecking(), tones.Tertiary
		if a.agent.providerStat.daemonLoaded {
			switch {
			case a.agent.providerStat.daemon.CodexPath == "":
				agentLabel, agentColor = tx.OnboardingCodexMissing(), p.Warning
			case a.agent.providerStat.daemon.Account.RequiresOpenaiAuth && !a.agent.providerStat.daemon.Account.SignedIn:
				agentLabel, agentColor = tx.OnboardingCodexAuthNeeded(), p.Warning
			default:
				agentLabel, agentColor = tx.OnboardingCodexReady(), p.Success
			}
		}
		a.renderOnboardingStatusRow(c, p, agentColor, agentLabel, !a.agent.providerStat.daemonLoaded, disableMotion)

		agyLabel, agyColor := tx.OnboardingAgyOptional(), tones.Tertiary
		if a.agent.providerStat.antigravityLoaded {
			switch {
			case !a.agent.providerStat.antigravity.Installed:
				agyLabel, agyColor = tx.OnboardingAgyOptional(), tones.Tertiary
			case !a.agent.providerStat.antigravity.Account.SignedIn:
				agyLabel, agyColor = tx.OnboardingAgyAuthNeeded(), p.Info
			default:
				agyLabel, agyColor = tx.OnboardingAgyReady(), p.Success
			}
		}
		a.renderOnboardingStatusRow(c, p, agyColor, agyLabel, false, disableMotion)

		srvLabel, srvColor := tx.OnboardingServerLocal(), p.Info
		if a.server.connected {
			srvLabel, srvColor = tx.OnboardingServerConnected(), p.Success
		}
		a.renderOnboardingStatusRow(c, p, srvColor, srvLabel, false, disableMotion)
	})
}

func (a *app) renderOnboardingReadyStep(c *ui.Context, t *ui.Theme, p kit.Palette, tones agentTones, tx locales.Messages, disableMotion, compact bool) {
	vp := a.viewport
	if vp.WindowW == 0 {
		vp = a.updateViewportProfile(c)
	}
	if !a.isDesktopPlatform() {
		a.renderOnboardingMobileReadyStep(c, onboardingReadyRenderOpts{
			t: t, p: p, tones: tones, tx: tx,
			usableW: vp.UsableW, disableMotion: disableMotion, compact: compact,
		})
		return
	}
	a.renderOnboardingCard(c, "onboard-card-ready", t, p, compact, func() {
		ui.Column(c).Gap(4).Children(func() {
			ui.Text(c, tx.OnboardingReadyTitle()).Role(ui.RoleHeading).Level(1).
				FontSize(22).FontWeight(600).TextColor(p.Text)
			ui.Text(c, tx.OnboardingReadySubtitle()).FontSize(12.5).TextColor(tones.Secondary)
		})

		a.renderOnboardingDesktopEnvCard(c, p, tones, tx, disableMotion)

		ui.Row(c).FillWidth().Wrap().Radius(10).Background(p.SurfaceSubtle).Border(0.5, p.Border).
			Padding(10, 12).Gap(10).AlignItems(ui.Center).Children(func() {
			agentFolderIcon.StandardView(c, p.Accent).Shrink(0)
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Text(c, tx.OnboardingProjectHeading()).FontSize(11.5).FontWeight(600).TextColor(tones.Tertiary)
				if len(a.agent.index.Projects) > 0 {
					proj, ok := a.agentFindProject(a.agent.sidebarSearch.selectedProjectID)
					if !ok {
						proj = a.agent.index.Projects[0]
					}
					ui.Text(c, a.projectDisplayName(tx, proj)).FontSize(13).FontWeight(600).TextColor(p.Text).SingleLine().Ellipsis("…")
					if proj.RootPath != "" {
						ui.Text(c, pathfmt.ShortenHome(proj.RootPath)).FontSize(11).TextColor(tones.Secondary).SingleLine().Ellipsis("…")
					}
				} else {
					ui.Text(c, tx.OnboardingProjectEmpty()).FontSize(12.5).TextColor(tones.Secondary).SingleLine()
				}
			})
			btnLabel := tx.OnboardingProjectChoose()
			if len(a.agent.index.Projects) > 0 {
				btnLabel = tx.OnboardingProjectAddAnother()
			}
			a.renderOnboardingSecondaryBtn(c, p, tones, "onboard-choose-project", btnLabel, func() {
				a.agentOpenProjectPicker("")
			})
		})

		ui.Column(c).FillWidth().Gap(6).Children(func() {
			ui.Text(c, tx.OnboardingShortcutsHeading()).FontSize(11.5).FontWeight(600).TextColor(tones.Tertiary)
			newChatKey := firstNonEmptyString(a.shortcutDisplayFor("session.new"), kit.PlatformCmdKeyText("⇧⌘N", "Ctrl+Shift+N"))
			paletteKey := firstNonEmptyString(a.shortcutDisplayFor("session.switch"), kit.PlatformCmdKeyText("⌘K", "Ctrl+K"))
			sidebarKey := firstNonEmptyString(a.shortcutDisplayFor("client.sidebar.toggle"), kit.PlatformCmdKeyText("⌘/", "Ctrl+/"))
			ui.Row(c).FillWidth().Gap(8).Wrap().Children(func() {
				a.renderOnboardingShortcutChip(c, p, tones, tx.OnboardingShortcutNewChat(), newChatKey)
				a.renderOnboardingShortcutChip(c, p, tones, tx.OnboardingShortcutPalette(), paletteKey)
				a.renderOnboardingShortcutChip(c, p, tones, tx.OnboardingShortcutSidebar(), sidebarKey)
			})
		})

		ui.Box(c).Height(1).FillWidth().Background(p.Border)

		ui.Row(c).FillWidth().Wrap().Gap(8).Justify(ui.SpaceBetween).AlignItems(ui.Center).Children(func() {
			a.renderOnboardingSecondaryBtn(c, p, tones, "onboard-back-2", tx.OnboardingBack(), func() {
				a.setOnboardingStep(onboardStepAppearance, c.Now())
			})
			ui.Row(c).Gap(8).Wrap().Justify(ui.End).AlignItems(ui.Center).Children(func() {
				if len(a.agent.index.Projects) == 0 {
					a.renderOnboardingSecondaryBtn(c, p, tones, "onboard-open-project-enter", tx.OnboardingOpenProjectAndStart(), a.chooseProjectAndEnterWorkspace)
				}
				a.renderOnboardingPrimaryCTA(c, p, "onboard-enter-kong", tx.OnboardingEnterKong(), disableMotion, a.completeOnboarding)
			})
		})
	})
}

func (a *app) chooseProjectAndEnterWorkspace() {
	targetBlockID := ""
	if wl := a.ensureLayout(); wl != nil {
		if win := wl.activeWindow(); win != nil {
			if blk := a.primaryChatBlockInWindow(win); blk != nil {
				targetBlockID = blk.ID
			}
		}
	}
	if a.subsystems.onboarding.pickDirOverride != nil {
		chosen, ok := a.subsystems.onboarding.pickDirOverride()
		chosen = strings.TrimSpace(chosen)
		if !ok || chosen == "" {
			return
		}
		a.agentAddProject(filepath.Base(chosen), chosen, targetBlockID)
		a.completeOnboarding()
		return
	}
	a.agentOpenProjectPickerWithDone(targetBlockID, a.completeOnboarding)
}

func (a *app) renderOnboardingStatusRow(c *ui.Context, p kit.Palette, dotColor ui.Color, label string, busy, disableMotion bool) {
	ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
		kit.RenderPixelStateDot(c, 8, dotColor, dotColor.Mix(ui.Hex("#ffffff"), 0.28), busy, disableMotion)
		ui.Text(c, label).FontSize(12.5).TextColor(p.Text).SingleLine().Ellipsis("…")
	})
}

func (a *app) renderOnboardingShortcutChip(c *ui.Context, p kit.Palette, tones agentTones, label, keys string) {
	ui.Row(c).Grow(1).MinWidth(120).Radius(8).Background(p.SurfaceSubtle).Border(0.5, p.Border).
		Padding(6, 9).Gap(6).AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
		ui.Text(c, label).FontSize(11.5).TextColor(tones.Secondary).SingleLine()
		ui.Box(c).Padding(2, 6).Radius(5).Background(p.Hover).Border(0.5, p.BorderStrong).Children(func() {
			ui.Text(c, keys).FontSize(11).FontWeight(600).TextColor(p.Text).SingleLine()
		})
	})
}

func (a *app) renderOnboardingSecondaryBtn(c *ui.Context, p kit.Palette, tones agentTones, key, label string, onClick func()) {
	btn := ui.ButtonBase(c.Key(key)).Height(a.touchControlSize(c, 32)).Padding(0, 14).Radius(9).Center().Label(label).
		Border(0.5, p.BorderStrong)
	if btn.Pressed() {
		btn.Background(p.Pressed)
	} else if kit.TouchHover(c, btn) {
		btn.Background(p.Hover)
	} else {
		btn.Background(p.SurfaceSubtle)
	}
	kit.ApplyTouchPressScale(c, btn, 0.96, a.agentMotionDisabled(c))
	btn.Children(func() {
		ui.Text(c, label).FontSize(13).TextColor(p.Text).SingleLine()
	})
	btn.OnClick(func() {
		a.touchHapticSelection(c)
		if onClick != nil {
			onClick()
		}
	})
}

func (a *app) renderOnboardingPrimaryCTA(c *ui.Context, p kit.Palette, key, label string, disableMotion bool, onClick func()) {
	btn := ui.ButtonBase(c.Key(key)).Height(a.touchControlSize(c, 36)).Padding(0, 20).Radius(10).Center().Gap(7).Label(label)
	switch {
	case btn.Pressed():
		btn.Background(p.Accent.Alpha(0.84))
	case kit.TouchHover(c, btn):
		btn.Background(p.Accent.Mix(ui.Hex("#ffffff"), 0.08))
	default:
		btn.Background(p.Accent)
	}
	kit.ApplyTouchPressScale(c, btn, 0.96, disableMotion)
	btn.Children(func() {
		ui.Text(c, label).FontSize(13.5).FontWeight(600).TextColor(p.AccentOnSolid).SingleLine()
		navForwardIcon.StandardView(c, p.AccentOnSolid).Shrink(0)
	})
	btn.OnClick(func() {
		a.touchHapticMedium(c)
		if onClick != nil {
			onClick()
		}
	})
}
