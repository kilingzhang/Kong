package shell

import (
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
	"kong/locales"
)

func (ctrl *Controller) renderOnboardingWelcomeStep(c *ui.Context, frame OverlayFrame, tones kit.AgentTones, tx locales.Messages, disableMotion, compact bool) {
	t, p := frame.Theme, frame.Palette
	badgeSize, titleSize, subSize, gap := float32(55), float32(44), float32(15), float32(13)
	if compact {
		badgeSize, titleSize, subSize, gap = 42, 34, 13.5, 8
	}

	ui.Column(c.Key("onboard-welcome-body")).FillWidth().MaxWidth(610).AlignItems(ui.Center).Gap(gap).Children(func() {
		heroBadge := ui.Box(c.Key("onboard-hero-badge")).Size(badgeSize+4, badgeSize+4).Radius(13).Center().
			Shadow(0, 10, 28, 0, ui.RGBA(0, 0, 0, 0.28))
		heroBadge.Draw(func(pt *ui.Painter, r ui.Rect) {
			primary, _, tertiary := kit.PixelAccents(t.Dark, p)
			kit.DrawHD2DGlow(pt, r.X+r.W*0.44, r.Y+r.H*0.46, r.W*0.95, primary, kit.MapBoolFloat(t.Dark, 0.30, 0.16))
			kit.DrawHD2DGlow(pt, r.X+r.W*0.64, r.Y+r.H*0.38, r.W*0.72, tertiary, kit.MapBoolFloat(t.Dark, 0.24, 0.12))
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
			ui.Image(c, ctrl.CurrentAppIconBadge()).Size(badgeSize, badgeSize)
		})

		wordGap := float32(10)
		if strings.HasPrefix(ctrl.host.EffectiveLocale(c), "zh") {
			wordGap = 2
		}
		heroLabel := tx.OnboardingHeroPrefix() + " " + tx.OnboardingHeroBrand()
		ui.Row(c.Key("onboard-hero-title")).Wrap().Justify(ui.Center).AlignItems(ui.Center).Gap(wordGap).
			Role(ui.RoleHeading).Level(1).Label(heroLabel).Children(func() {
			ui.Text(c, tx.OnboardingHeroPrefix()).FontSize(titleSize).FontWeight(700).TextColor(p.Text).SingleLine()
			ui.Text(c, tx.OnboardingHeroBrand()).FontSize(titleSize).FontWeight(700).TextColor(p.Accent).SingleLine()
		})

		ui.Text(c, tx.OnboardingHeroSubtitle()).FontSize(subSize).TextColor(tones.Secondary).TextAlign(ui.Center)

		ui.Row(c.Key("onboard-hero-pills")).Wrap().Justify(ui.Center).AlignItems(ui.Center).Gap(8).Padding(2, 0).Children(func() {
			ctrl.renderOnboardingPill(c, p, tones, ctrl.host.SparkIcon(), tx.OnboardingPillParallel())
			if ctrl.host.IsDesktopPlatform() {
				ctrl.renderOnboardingPill(c, p, tones, kit.LayerTiled, tx.OnboardingPillSplits())
			}
			ctrl.renderOnboardingPill(c, p, tones, kit.TailnetIcon, tx.OnboardingPillRemote())
		})

		ui.Box(c).Padding(4, 0, 0, 0).Children(func() {
			ctrl.renderOnboardingPrimaryCTA(c, p, "onboard-cta-start", tx.OnboardingGetStarted(), disableMotion, func() {
				ctrl.SetOnboardingStep(OnboardStepAppearance, c.Now())
			})
		})
	})
}

func (ctrl *Controller) renderOnboardingPill(c *ui.Context, p kit.Palette, tones kit.AgentTones, icon kit.IconRef, label string) {
	pill := ui.Row(c).Height(28).Padding(0, 12).Gap(6).AlignItems(ui.Center)
	kit.ApplyPillSurface(pill, c, p, 14, false, *ctrl.host.MaterialPtr() == 0)
	pill.Children(func() {
		icon.StandardView(c, p.Accent).Shrink(0)
		ui.Text(c, label).FontSize(12).TextColor(tones.Secondary).SingleLine()
	})
}

func (ctrl *Controller) renderOnboardingCard(c *ui.Context, key string, t *ui.Theme, p kit.Palette, compact bool, body func()) {
	bg := p.SurfaceRaised.Alpha(0.95)
	border := p.Border
	if t.Dark {
		bg = p.SurfaceRaised.Alpha(0.84)
		if *ctrl.host.MaterialPtr() == 0 {
			bg = p.SurfaceRaised.Alpha(0.76)
		}
		border = p.BorderStrong
	} else if *ctrl.host.MaterialPtr() == 0 {
		bg = p.SurfaceRaised.Alpha(0.88)
	}
	padY, padX, gap := float32(21), float32(21), float32(13)
	if compact {
		padY, padX, gap = 14, 15, 10
	}
	card := ui.Column(c.Key(key)).FillWidth().MaxWidth(560).Padding(padY, padX).Radius(13).
		Gap(gap).Background(bg).Border(0.75, border).
		Shadow(0, 16, 40, 0, ui.RGBA(0, 0, 0, 0.22))
	card.Children(body)
}

func (ctrl *Controller) renderOnboardingMotionPicker(c *ui.Context, p kit.Palette, tx locales.Messages, narrowCard, disableMotion bool) {
	motionPtr := ctrl.host.MotionPtr()
	motionSegPtr := ctrl.host.MotionSegPtr()
	if !narrowCard {
		ui.Row(c).FillWidth().Gap(12).AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
			ui.Text(c, tx.InterfaceAnimationStyle()).FontSize(13).TextColor(p.Text)
			kit.MotionSegmented(c, tx, kit.MotionSegmentedOpts{
				Key:          "onboard-motion",
				Label:        tx.InterfaceAnimationStyle(),
				MinWidth:     336,
				MotionPtr:    motionPtr,
				MotionSegPtr: motionSegPtr,
				OnChange:     ctrl.host.PreferencesChanged,
			})
		})
		return
	}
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
			*motionSegPtr = kit.MotionToSegmentIndex(kit.MotionMode(*motionPtr))
			for _, opt := range opts {
				seg := opt.seg
				active := *motionSegPtr == seg
				btn := ui.ButtonBase(c.Key("onboard-motion-choice-"+strconv.Itoa(seg))).
					MinWidth(130).MinHeight(ctrl.host.TouchControlSize(c, 36)).Grow(1).Padding(0, 12).
					Radius(9).Center().Label(opt.label).AccessSelected(active)
				if active {
					btn.Background(p.AccentContainer).Border(1, p.Accent.Alpha(0.5))
				} else if btn.Pressed() {
					btn.Background(p.Pressed).Border(1, p.Border)
				} else {
					btn.Background(p.SurfaceSubtle).Border(1, p.Border)
				}
				kit.ApplyTouchPressScale(c, btn, 0.96, disableMotion)
				txtCol, weight := p.Text, 500
				if active {
					txtCol, weight = p.AccentOnContainer, 600
				}
				btn.Children(func() {
					ui.Text(c, opt.label).FontSize(12.5).FontWeight(weight).TextColor(txtCol).SingleLine()
				})
				btn.OnClick(func() {
					ctrl.host.TouchHapticSelection(c)
					*motionSegPtr = seg
					*motionPtr = int(kit.SegmentIndexToMotion(seg))
					ctrl.host.PreferencesChanged()
				})
			}
		})
	})
}

func (ctrl *Controller) renderOnboardingAppearanceStep(c *ui.Context, frame OverlayFrame, tones kit.AgentTones, tx locales.Messages, disableMotion, compact bool) {
	t, p := frame.Theme, frame.Palette
	f := &ctrl.host.Prefs().Interface
	vp := ctrl.host.Viewport()
	if vp.WindowW == 0 {
		vp = ctrl.host.UpdateViewportProfile(c)
	}
	narrowCard := vp.UsableW < 560
	// Flatten the scheme previews only when the card is actually short of
	// room; a compact-but-roomy window (800×600) keeps readable previews.
	previewH := float32(55)
	if compact && (narrowCard || vp.UsableH < 560) {
		previewH = 34
	}
	ctrl.renderOnboardingCard(c, "onboard-card-appearance", t, p, compact, func() {
		ui.Column(c).Gap(4).Children(func() {
			ui.Text(c, tx.OnboardingAppearanceTitle()).Role(ui.RoleHeading).Level(1).
				FontSize(22).FontWeight(600).TextColor(p.Text)
			ui.Text(c, tx.OnboardingAppearanceSubtitle()).FontSize(12.5).TextColor(tones.Secondary)
		})

		ui.Box(c).Height(1).FillWidth().Background(p.Border)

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
					ctrl.host.RenderAppearanceChoice(c, AppearanceChoiceSpec{
						Palette:       p,
						Key:           opt.key,
						Label:         opt.label,
						SchemeIdx:     idx,
						Selected:      f.Scheme == idx,
						PreviewHeight: previewH,
						OnSelect: func() {
							f.Scheme = idx
							ctrl.host.PreferencesChanged()
						},
					})
				}
			})
		})

		if ctrl.host.IsDesktopPlatform() {
			matRow := ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Justify(ui.SpaceBetween)
			if vp.UsableW < 460 {
				matRow = ui.Column(c).FillWidth().Gap(6).AlignItems(ui.Start)
			}
			matPtr := ctrl.host.MaterialPtr()
			matRow.Children(func() {
				ui.Text(c, tx.InterfaceStyle()).FontSize(13).TextColor(p.Text)
				matSeg := kit.SettingsSegmented(c, c.Key("onboard-material"), kit.MotionMode(*ctrl.host.MotionPtr()), &ctrl.Onboarding.materialSeg, tx.MaterialClassic(), tx.MaterialGlass()).
					Label(tx.InterfaceStyle()).OnChange(func() {
					*matPtr = 1 - ctrl.Onboarding.materialSeg
					ctrl.host.PreferencesChanged()
				})
				if vp.UsableW < 460 {
					matSeg.FillWidth()
				} else {
					matSeg.MinWidth(min(196, max(160, vp.UsableW-80)))
				}
			})
		}

		ctrl.renderOnboardingMotionPicker(c, p, tx, narrowCard, disableMotion)

		ui.Box(c).Height(1).FillWidth().Background(p.Border)

		ui.Row(c).FillWidth().Justify(ui.SpaceBetween).AlignItems(ui.Center).Children(func() {
			ctrl.renderOnboardingSecondaryBtn(c, p, "onboard-back-1", tx.OnboardingBack(), func() {
				ctrl.SetOnboardingStep(OnboardStepWelcome, c.Now())
			})
			ctrl.renderOnboardingPrimaryCTA(c, p, "onboard-next-1", tx.OnboardingContinue(), disableMotion, func() {
				ctrl.SetOnboardingStep(OnboardStepReady, c.Now())
			})
		})
	})
}

func (ctrl *Controller) renderOnboardingMobileReadyStep(c *ui.Context, frame OverlayFrame, tones kit.AgentTones, tx locales.Messages, usableW float32, disableMotion, compact bool) {
	t, p := frame.Theme, frame.Palette
	status := ctrl.host.MobileReadyStatus()
	connectedCount := status.ConnectedCount
	services := c.Services()
	ctrl.renderOnboardingCard(c, "onboard-card-ready", t, p, compact, func() {
		ui.Column(c).Gap(4).Children(func() {
			ui.Text(c, tx.OnboardingMobileReadyTitle()).Role(ui.RoleHeading).Level(1).
				FontSize(22).FontWeight(600).TextColor(p.Text)
			ui.Text(c, tx.OnboardingMobileReadySubtitle()).FontSize(12.5).TextColor(tones.Secondary)
		})

		ui.Column(c).FillWidth().Radius(10).Background(p.SurfaceSubtle).Border(0.5, p.Border).
			Padding(12).Gap(8).Children(func() {
			statusLabel, statusCol := tx.OnboardingMobileStatusNone(), p.Info
			if connectedCount > 0 {
				statusLabel = tx.OnboardingMobileStatusSaved(connectedCount)
				statusCol = p.Success
			}
			renderOnboardingStatusRow(c, p, statusCol, statusLabel, false, disableMotion)
			ui.Text(c, tx.OnboardingMobilePairHowTo()).FontSize(12).TextColor(tones.Secondary)
		})

		actionH := ctrl.host.TouchControlSize(c, 40)
		narrowBtn := usableW < 520
		ui.Row(c).FillWidth().Wrap().Gap(8).Children(func() {
			scanBtn := kit.SettingsButton(c, "onboard-scan-qr", p, tx.RemoteScanQR()).MinHeight(actionH)
			if connectedCount == 0 {
				scanBtn = kit.SettingsPrimaryButton(c, "onboard-scan-qr", p, tx.RemoteScanQR()).MinHeight(actionH)
			}
			pasteBtn := kit.SettingsButton(c, "onboard-paste-pair", p, tx.RemotePastePairing()).MinHeight(actionH)
			addBtn := kit.SettingsButton(c, "onboard-add-host", p, tx.RemoteAddHost()).MinHeight(actionH)
			if narrowBtn {
				scanBtn.FillWidth()
				pasteBtn.FillWidth()
				addBtn.FillWidth()
			}
			scanBtn.OnClick(ctrl.host.OpenMobileQRScanner)
			pasteBtn.OnClick(func() { ctrl.host.PairRemoteHostFromClipboard(services.ReadClipboard()) })
			addBtn.OnClick(ctrl.host.OpenAddRemoteHostModal)
		})

		ui.Box(c).Height(1).FillWidth().Background(p.Border)

		ui.Row(c).FillWidth().Wrap().Gap(8).Justify(ui.SpaceBetween).AlignItems(ui.Center).Children(func() {
			ctrl.renderOnboardingSecondaryBtn(c, p, "onboard-back-2", tx.OnboardingBack(), func() {
				ctrl.SetOnboardingStep(OnboardStepAppearance, c.Now())
			})
			if connectedCount == 0 {
				ctrl.renderOnboardingSecondaryBtn(c, p, "onboard-enter-kong", tx.OnboardingEnterKong(), ctrl.CompleteOnboarding)
			} else {
				ctrl.renderOnboardingPrimaryCTA(c, p, "onboard-enter-kong", tx.OnboardingEnterKong(), disableMotion, ctrl.CompleteOnboarding)
			}
		})
	})
}

func (ctrl *Controller) renderOnboardingDesktopEnvCard(c *ui.Context, p kit.Palette, tones kit.AgentTones, tx locales.Messages, disableMotion bool) {
	env := ctrl.host.ReadyEnvStatus()
	ui.Column(c).FillWidth().Radius(10).Background(p.SurfaceSubtle).Border(0.5, p.Border).
		Padding(10, 12).Gap(7).Children(func() {
		ui.Text(c, tx.OnboardingEnvHeading()).FontSize(11.5).FontWeight(600).TextColor(tones.Tertiary)

		agentLabel, agentColor := tx.OnboardingCodexChecking(), tones.Tertiary
		if env.DaemonLoaded {
			switch env.CodexState {
			case "missing":
				agentLabel, agentColor = tx.OnboardingCodexMissing(), p.Warning
			case "auth_needed":
				agentLabel, agentColor = tx.OnboardingCodexAuthNeeded(), p.Warning
			default:
				agentLabel, agentColor = tx.OnboardingCodexReady(), p.Success
			}
		}
		renderOnboardingStatusRow(c, p, agentColor, agentLabel, !env.DaemonLoaded, disableMotion)

		agyLabel, agyColor := tx.OnboardingAgyOptional(), tones.Tertiary
		if env.AgyLoaded {
			switch env.AgyState {
			case "auth_needed":
				agyLabel, agyColor = tx.OnboardingAgyAuthNeeded(), p.Info
			case "ready":
				agyLabel, agyColor = tx.OnboardingAgyReady(), p.Success
			}
		}
		renderOnboardingStatusRow(c, p, agyColor, agyLabel, false, disableMotion)

		srvLabel, srvColor := tx.OnboardingServerLocal(), p.Info
		if env.ServerConnected {
			srvLabel, srvColor = tx.OnboardingServerConnected(), p.Success
		}
		renderOnboardingStatusRow(c, p, srvColor, srvLabel, false, disableMotion)
	})
}

func (ctrl *Controller) renderOnboardingReadyStep(c *ui.Context, frame OverlayFrame, tones kit.AgentTones, tx locales.Messages, disableMotion, compact bool) {
	t, p := frame.Theme, frame.Palette
	vp := ctrl.host.Viewport()
	if vp.WindowW == 0 {
		vp = ctrl.host.UpdateViewportProfile(c)
	}
	if !ctrl.host.IsDesktopPlatform() {
		ctrl.renderOnboardingMobileReadyStep(c, frame, tones, tx, vp.UsableW, disableMotion, compact)
		return
	}
	proj := ctrl.host.ReadyProject(tx)
	ctrl.renderOnboardingCard(c, "onboard-card-ready", t, p, compact, func() {
		ui.Column(c).Gap(4).Children(func() {
			ui.Text(c, tx.OnboardingReadyTitle()).Role(ui.RoleHeading).Level(1).
				FontSize(22).FontWeight(600).TextColor(p.Text)
			ui.Text(c, tx.OnboardingReadySubtitle()).FontSize(12.5).TextColor(tones.Secondary)
		})

		ctrl.renderOnboardingDesktopEnvCard(c, p, tones, tx, disableMotion)

		ui.Row(c).FillWidth().Wrap().Radius(10).Background(p.SurfaceSubtle).Border(0.5, p.Border).
			Padding(10, 12).Gap(10).AlignItems(ui.Center).Children(func() {
			ctrl.host.FolderIcon().StandardView(c, p.Accent).Shrink(0)
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Text(c, tx.OnboardingProjectHeading()).FontSize(11.5).FontWeight(600).TextColor(tones.Tertiary)
				if proj.Count > 0 {
					ui.Text(c, proj.Name).FontSize(13).FontWeight(600).TextColor(p.Text).SingleLine().Ellipsis("…")
					if proj.RootPath != "" {
						ui.Text(c, pathfmt.ShortenHome(proj.RootPath)).FontSize(11).TextColor(tones.Secondary).SingleLine().Ellipsis("…")
					}
				} else {
					ui.Text(c, tx.OnboardingProjectEmpty()).FontSize(12.5).TextColor(tones.Secondary).SingleLine()
				}
			})
			btnLabel := tx.OnboardingProjectChoose()
			if proj.Count > 0 {
				btnLabel = tx.OnboardingProjectAddAnother()
			}
			ctrl.renderOnboardingSecondaryBtn(c, p, "onboard-choose-project", btnLabel, func() {
				ctrl.host.OpenProjectPicker("")
			})
		})

		ui.Column(c).FillWidth().Gap(6).Children(func() {
			ui.Text(c, tx.OnboardingShortcutsHeading()).FontSize(11.5).FontWeight(600).TextColor(tones.Tertiary)
			newChatKey := kit.FirstNonEmptyString(ctrl.host.ShortcutDisplayFor("session.new"), kit.PlatformCmdKeyText("⇧⌘N", "Ctrl+Shift+N"))
			paletteKey := kit.FirstNonEmptyString(ctrl.host.ShortcutDisplayFor("session.switch"), kit.PlatformCmdKeyText("⌘K", "Ctrl+K"))
			sidebarKey := kit.FirstNonEmptyString(ctrl.host.ShortcutDisplayFor("client.sidebar.toggle"), kit.PlatformCmdKeyText("⌘/", "Ctrl+/"))
			ui.Row(c).FillWidth().Gap(8).Wrap().Children(func() {
				renderOnboardingShortcutChip(c, p, tones, tx.OnboardingShortcutNewChat(), newChatKey)
				renderOnboardingShortcutChip(c, p, tones, tx.OnboardingShortcutPalette(), paletteKey)
				renderOnboardingShortcutChip(c, p, tones, tx.OnboardingShortcutSidebar(), sidebarKey)
			})
		})

		ui.Box(c).Height(1).FillWidth().Background(p.Border)

		ui.Row(c).FillWidth().Wrap().Gap(8).Justify(ui.SpaceBetween).AlignItems(ui.Center).Children(func() {
			ctrl.renderOnboardingSecondaryBtn(c, p, "onboard-back-2", tx.OnboardingBack(), func() {
				ctrl.SetOnboardingStep(OnboardStepAppearance, c.Now())
			})
			ui.Row(c).Gap(8).Wrap().Justify(ui.End).AlignItems(ui.Center).Children(func() {
				if proj.Count == 0 {
					ctrl.renderOnboardingSecondaryBtn(c, p, "onboard-open-project-enter", tx.OnboardingOpenProjectAndStart(), ctrl.chooseProjectAndEnterWorkspace)
				}
				ctrl.renderOnboardingPrimaryCTA(c, p, "onboard-enter-kong", tx.OnboardingEnterKong(), disableMotion, ctrl.CompleteOnboarding)
			})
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

func renderOnboardingStatusRow(c *ui.Context, p kit.Palette, dotColor ui.Color, label string, busy, disableMotion bool) {
	ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
		kit.RenderPixelStateDot(c, 8, dotColor, dotColor.Mix(ui.Hex("#ffffff"), 0.28), busy, disableMotion)
		ui.Text(c, label).FontSize(12.5).TextColor(p.Text).SingleLine().Ellipsis("…")
	})
}

func renderOnboardingShortcutChip(c *ui.Context, p kit.Palette, tones kit.AgentTones, label, keys string) {
	ui.Row(c).Grow(1).MinWidth(120).Radius(8).Background(p.SurfaceSubtle).Border(0.5, p.Border).
		Padding(6, 9).Gap(6).AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
		ui.Text(c, label).FontSize(11.5).TextColor(tones.Secondary).SingleLine()
		ui.Box(c).Padding(2, 6).Radius(5).Background(p.Hover).Border(0.5, p.BorderStrong).Children(func() {
			ui.Text(c, keys).FontSize(11).FontWeight(600).TextColor(p.Text).SingleLine()
		})
	})
}

func (ctrl *Controller) renderOnboardingSecondaryBtn(c *ui.Context, p kit.Palette, key, label string, onClick func()) {
	btn := ui.ButtonBase(c.Key(key)).Height(ctrl.host.TouchControlSize(c, 32)).Padding(0, 14).Radius(9).Center().Label(label).
		Border(0.5, p.BorderStrong)
	if btn.Pressed() {
		btn.Background(p.Pressed)
	} else if kit.TouchHover(c, btn) {
		btn.Background(p.Hover)
	} else {
		btn.Background(p.SurfaceSubtle)
	}
	kit.ApplyTouchPressScale(c, btn, 0.96, ctrl.host.MotionDisabled(c))
	btn.Children(func() {
		ui.Text(c, label).FontSize(13).TextColor(p.Text).SingleLine()
	})
	btn.OnClick(func() {
		ctrl.host.TouchHapticSelection(c)
		if onClick != nil {
			onClick()
		}
	})
}

func (ctrl *Controller) renderOnboardingPrimaryCTA(c *ui.Context, p kit.Palette, key, label string, disableMotion bool, onClick func()) {
	btn := ui.ButtonBase(c.Key(key)).Height(ctrl.host.TouchControlSize(c, 36)).Padding(0, 20).Radius(10).Center().Gap(7).Label(label)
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
		ctrl.host.ForwardIcon().StandardView(c, p.AccentOnSolid).Shrink(0)
	})
	btn.OnClick(func() {
		ctrl.host.TouchHapticMedium(c)
		if onClick != nil {
			onClick()
		}
	})
}
