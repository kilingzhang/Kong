package shell

import (
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"kong/internal/pathfmt"
	"kong/internal/pixelart"
	"kong/internal/ui/kit"
	"kong/internal/workbench"
	"kong/locales"
)

func (ctl *Controller) ShowUpdateStatus() {
	ctl.OpenUpdateSettings()
	ctl.postUpdatePillForPhase()
}

func (ctl *Controller) UpdatePreferencesChanged() {
	ctl.host.Prefs().Updates.Normalize()
	ctl.host.PreferencesChanged()
	ctl.rescheduleAutoUpdateTimer()
	ctl.MaybeApplyUpdateWhenIdle()
	ctl.refreshUpdaterChrome()
}

func (ctl *Controller) updateChannelChanged() {
	u := &ctl.host.Prefs().Updates
	u.Normalize()
	u.SkippedVersion = ""
	ctl.updateBackend().SetPrereleases(u.Channel == "beta")
	if ctl.Updater.Phase == UpdatePhaseAvailable || ctl.Updater.Phase == UpdatePhaseUpToDate || ctl.Updater.Phase == UpdatePhaseError {
		ctl.Updater.Phase = UpdatePhaseIdle
		ctl.Updater.ErrKind = UpdateErrNone
		ctl.Updater.ErrDetail = ""
	}
	ctl.host.PreferencesChanged()
	ctl.rescheduleAutoUpdateTimer()
	ctl.refreshUpdaterChrome()
	if ctl.host.RuntimeReady() {
		ctl.CheckForUpdatesInteractive(ctl.host.SettingsWindow())
	}
}

func (ctl *Controller) refreshUpdaterChrome() {
	ctl.syncUpdateMenuItemLabel()
	ctl.SyncTrayMenu()
	ctl.host.InvalidateAllWindows()
}

func (ctl *Controller) syncUpdateMenuItemLabel() {
	item := ctl.Updater.MenuItem
	if item == nil {
		return
	}
	m := ctl.host.Messages(nil)
	if ctl.Updater.Phase == UpdatePhaseReady {
		item.SetLabel(m.MenuRestartToUpdate())
	} else {
		item.SetLabel(m.MenuCheckUpdates())
	}
}

func (ctl *Controller) CheckUpdatesMenuItem() *mygo.MenuItem {
	m := ctl.host.Messages(nil)
	label := m.MenuCheckUpdates()
	if ctl.Updater.Phase == UpdatePhaseReady {
		label = m.MenuRestartToUpdate()
	}
	item := &mygo.MenuItem{
		ID:          "check-updates",
		Label:       label,
		Accelerator: ctl.host.ShortcutMenuAccelerator("client.update.check"),
		Click: func(_ *mygo.MenuItem, w *mygo.Window) {
			if ctl.Updater.Phase == UpdatePhaseReady {
				ctl.relaunchForUpdate()
				return
			}
			ctl.CheckForUpdatesInteractive(w)
		},
	}
	ctl.Updater.MenuItem = item
	return item
}

func (ctl *Controller) hasActiveUpdateToast() bool {
	ctl.Notices.Mu.Lock()
	defer ctl.Notices.Mu.Unlock()
	if ctl.Notices.Toast == nil || ctl.Notices.Toast.ID != UpdatePillID {
		return false
	}
	return ctl.Notices.Toast.Persist || !time.Now().After(ctl.Notices.Until)
}

func (ctl *Controller) SyncUpdateActivityPill() {
	if !ctl.hasActiveUpdateToast() {
		return
	}
	ctl.postUpdatePillForPhase()
}

func (ctl *Controller) postUpdatePillForPhase() {
	tx := ctl.host.Messages(nil)
	switch ctl.Updater.Phase {
	case UpdatePhaseChecking:
		ctl.HandleActivity(ActivityEvent{
			ID:      UpdatePillID,
			Title:   tx.UpdatesPillChecking(),
			Status:  "loading",
			Persist: true,
		})
	case UpdatePhaseUpToDate:
		body := tx.UpdatesPillUpToDateBody(ctl.AppVersion())
		var action func()
		var actionLabel string
		if ctl.prereleaseOnStableChannel() {
			body = tx.UpdatesPillUpToDateStableBody(ctl.AppVersion())
			actionLabel = tx.UpdatesSwitchToBeta()
			action = ctl.switchToUpdateChannelBeta
		}
		ctl.HandleActivity(ActivityEvent{
			ID:          UpdatePillID,
			Title:       tx.UpdatesPillUpToDate(),
			Body:        body,
			Status:      "success",
			ActionLabel: actionLabel,
			OnAction:    action,
		})
	case UpdatePhaseAvailable:
		ctl.HandleActivity(ActivityEvent{
			ID:               UpdatePillID,
			Title:            tx.UpdatesPillAvailable(ctl.Updater.AvailableVersion),
			Body:             plainUpdateNotesSummary(ctl.Updater.ReleaseNotes),
			Status:           "available",
			ActionLabel:      tx.UpdatesActionDownload(),
			KeepOpenOnAction: true,
			OnAction:         ctl.downloadAndStageUpdate,
			Persist:          true,
		})
	case UpdatePhaseDownloading:
		pct := float64(ctl.Updater.ProgressPct)
		ctl.HandleActivity(ActivityEvent{
			ID:       UpdatePillID,
			Title:    tx.UpdatesPillDownloading(ctl.Updater.AvailableVersion),
			Status:   "progress",
			Progress: &pct,
			Persist:  true,
		})
	case UpdatePhaseReady:
		ver := ctl.Updater.StagedVersion
		if ver == "" {
			ver = ctl.Updater.AvailableVersion
		}
		body := tx.UpdatesPillReadyBody()
		switch {
		case ctl.Updater.ApplyWhenIdle:
			body = tx.UpdatesPillIdleArmed()
		case ctl.installsWhileAway():
			body = tx.UpdatesPillAway()
		}
		ctl.HandleActivity(ActivityEvent{
			ID:          UpdatePillID,
			Title:       tx.UpdatesPillReady(ver),
			Body:        body,
			Status:      "success",
			ActionLabel: tx.UpdatesActionRelaunch(),
			OnAction:    ctl.relaunchForUpdate,
			Persist:     !ctl.Updater.ApplyWhenIdle && !ctl.installsWhileAway(),
		})
	case UpdatePhaseError:
		switch ctl.Updater.ErrKind {
		case UpdateErrDisabled:
			ctl.HandleActivity(ActivityEvent{
				ID:      UpdatePillID,
				Title:   tx.UpdatesPillDevTitle(),
				Body:    tx.UpdatesStatusDevDisabled(),
				Status:  "danger",
				Persist: false,
			})
		case UpdateErrCheck:
			ctl.HandleActivity(ActivityEvent{
				ID:               UpdatePillID,
				Title:            tx.UpdatesPillErrorTitle(),
				Body:             ctl.updateErrorDetail(tx),
				Status:           "danger",
				ActionLabel:      tx.UpdatesActionRetry(),
				KeepOpenOnAction: true,
				OnAction:         func() { ctl.CheckForUpdatesInteractive(ctl.focusedOrMainWindow()) },
				Persist:          true,
			})
		case UpdateErrInstall:
			ctl.HandleActivity(ActivityEvent{
				ID:               UpdatePillID,
				Title:            tx.UpdatesPillErrorTitle(),
				Body:             ctl.updateErrorDetail(tx),
				Status:           "danger",
				ActionLabel:      tx.UpdatesActionRetry(),
				KeepOpenOnAction: true,
				OnAction:         ctl.downloadAndStageUpdate,
				Persist:          true,
			})
		}
	}
}

func (ctl *Controller) updateErrorDetail(tx locales.Messages) string {
	switch ctl.Updater.ErrKind {
	case UpdateErrDisabled:
		return tx.UpdatesStatusDevDisabled()
	case UpdateErrCheck:
		return pathfmt.ShortenHomeInText(tx.UpdatesStatusErrorCheck(ctl.Updater.ErrDetail))
	case UpdateErrInstall:
		return pathfmt.ShortenHomeInText(tx.UpdatesStatusErrorInstall(ctl.Updater.ErrDetail))
	default:
		return pathfmt.ShortenHomeInText(ctl.Updater.ErrDetail)
	}
}

func (ctl *Controller) UpdateStatusDetail(tx locales.Messages) string {
	switch ctl.Updater.Phase {
	case UpdatePhaseChecking:
		return tx.UpdatesStatusChecking()
	case UpdatePhaseAvailable:
		return tx.UpdatesStatusAvailable(ctl.Updater.AvailableVersion)
	case UpdatePhaseDownloading:
		return tx.UpdatesStatusDownloading(ctl.Updater.AvailableVersion, ctl.Updater.ProgressPct)
	case UpdatePhaseReady:
		ver := ctl.Updater.StagedVersion
		if ver == "" {
			ver = ctl.Updater.AvailableVersion
		}
		switch {
		case ctl.Updater.ApplyWhenIdle:
			return tx.UpdatesStatusReadyIdle(ver)
		case ctl.installsWhileAway():
			return tx.UpdatesStatusReadyAway(ver)
		}
		return tx.UpdatesStatusReady(ver)
	case UpdatePhaseError:
		return ctl.updateErrorDetail(tx)
	case UpdatePhaseUpToDate:
		if ctl.prereleaseOnStableChannel() {
			return tx.UpdatesStatusUpToDateStable()
		}
		if ts := ctl.formattedLastChecked(); ts != "" {
			return tx.UpdatesStatusLastChecked(ts)
		}
		return tx.UpdatesStatusUpToDate()
	default:
		if !ctl.updateBackend().Enabled() {
			return tx.UpdatesStatusDevDisabled()
		}
		if ts := ctl.formattedLastChecked(); ts != "" {
			return tx.UpdatesStatusLastChecked(ts)
		}
		if ctl.host.Prefs().Updates.Automation == "manual" {
			return tx.UpdatesStatusManualIdle()
		}
		return tx.UpdatesStatusNeverChecked()
	}
}

func (ctl *Controller) formattedLastChecked() string {
	t := ctl.Updater.LastCheck
	if t.IsZero() && ctl.host.Prefs().Updates.LastCheckedAt != "" {
		if parsed, err := time.Parse(time.RFC3339, ctl.host.Prefs().Updates.LastCheckedAt); err == nil {
			t = parsed
		}
	}
	if t.IsZero() {
		return ""
	}
	return t.Local().Format("2006-01-02 15:04")
}

func UpdateAutomationOptions(tx locales.Messages) []kit.SelectOption {
	return []kit.SelectOption{
		{Value: "auto", Label: tx.UpdatesAutoDownload()},
		{Value: "check", Label: tx.UpdatesAutoNotify()},
		{Value: "manual", Label: tx.UpdatesAutoManual()},
	}
}

func updateChannelOptions(tx locales.Messages) []kit.SelectOption {
	return []kit.SelectOption{
		{Value: "stable", Label: tx.UpdatesChannelStable()},
		{Value: "beta", Label: tx.UpdatesChannelBeta()},
	}
}

// isPrereleaseVersion reports whether a version carries a pre-release suffix,
// such as "0.2.52-beta.1". A stable release has none.
func isPrereleaseVersion(version string) bool {
	core, suffix, found := strings.Cut(strings.TrimSpace(version), "-")
	return found && core != "" && suffix != ""
}

// prereleaseOnStableChannel reports whether this pre-release build follows the
// stable feed. That feed only serves stable releases, so it answers "up to
// date" while newer pre-release builds exist.
func (ctl *Controller) prereleaseOnStableChannel() bool {
	return isPrereleaseVersion(ctl.AppVersion()) && strings.TrimSpace(ctl.host.Prefs().Updates.Channel) != "beta"
}

// switchToUpdateChannelBeta moves a pre-release build onto the Beta feed and
// checks again, so a device that was told it is up to date finds the newer
// pre-release it was built from.
func (ctl *Controller) switchToUpdateChannelBeta() {
	u := &ctl.host.Prefs().Updates
	if strings.TrimSpace(u.Channel) == "beta" {
		return
	}
	u.Channel = "beta"
	ctl.updateChannelChanged()
}

// renderPrereleaseChannelNotice explains why a pre-release build sees no
// updates on the stable feed and offers the switch to Beta in one step.
func (ctl *Controller) renderPrereleaseChannelNotice(c *ui.Context, p kit.Palette, tx locales.Messages) {
	stacked := kit.NoticeCompactStack(c, 0)
	var banner ui.Element
	if stacked {
		banner = ui.Column(c.Key("updates-prerelease-channel-notice")).FillWidth().Padding(8, 12).Margin(4, 0, 10, 0).Gap(8)
	} else {
		banner = ui.Row(c.Key("updates-prerelease-channel-notice")).FillWidth().MinHeight(kit.NoticeRowHeight(c)).Padding(6, 10, 6, 12).Margin(4, 0, 10, 0).Gap(10).AlignItems(ui.Center)
	}
	style := kit.ApplyNoticeSurface(banner, c, kit.NoticeSurfaceOpts{
		Palette: p, BaseBg: p.SurfaceRaised, Tone: kit.NoticeToneWarning, Radius: 11, Flat: true,
	})
	switchBeta := func() {
		kit.NoticeActionButton(c, kit.NoticeActionButtonOpts{
			Palette: p, Key: "updates-switch-to-beta", Label: tx.UpdatesSwitchToBeta(),
			Variant: kit.NoticeActionWarningTint, DisableMotion: ctl.host.MotionDisabled(c),
			OnClick: ctl.switchToUpdateChannelBeta,
		})
	}
	banner.Children(func() {
		if !stacked {
			ui.Text(c, tx.UpdatesPrereleaseOnStable()).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(style.Text).Grow(1).MinWidth(0)
			switchBeta()
			return
		}
		ui.Text(c, tx.UpdatesPrereleaseOnStable()).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(style.Text).FillWidth().MinWidth(0)
		ui.Row(c).FillWidth().MinWidth(0).Justify(ui.End).Children(switchBeta)
	})
}

func (ctl *Controller) UpdatesSubpageSettings(c *ui.Context, p kit.Palette, card ui.Color) {
	tx := ctl.host.Messages(c)
	kit.SettingsHeading(c, p, tx.UpdatesHeading(), true)
	ctl.RenderUpdatesSettingsCard(c, p, card, true)
}

var instantMarkdownReveal = &markdown.Reveal{
	Unit: markdown.AtOnce,
	Fade: -1,
}

func (ctl *Controller) updaterMarkdownOptions(c *ui.Context, p kit.Palette) *markdown.Options {
	dark := c.Theme().Dark
	slot := &ctl.Updater.MdOptsLight
	if dark {
		slot = &ctl.Updater.MdOptsDark
	}
	if *slot == nil {
		*slot = &markdown.Options{
			Reveal:         instantMarkdownReveal,
			ShareSelection: false,
		}
	}
	opts := *slot
	updServices := c.Services()
	updTx := ctl.host.Messages(c)
	ctl.host.ConfigureMarkdownRichTokens(MarkdownRichTokensRequest{
		Opts:        opts,
		GetServices: func() ui.Services { return updServices },
		GetTx:       func() locales.Messages { return updTx },
		Dark:        dark,
		Palette:     p,
	})
	opts.Reveal = instantMarkdownReveal
	tones := ctl.host.UpdaterMarkdownTones(c.Theme(), p)
	opts.Theme = &markdown.Theme{
		Font:                ctl.host.UIFontFamily(),
		CodeFont:            ctl.host.MonoFontFamily(),
		FontSize:            kit.FontLabel,
		LineHeight:          1.45,
		CodeLineHeight:      1.4,
		CodeSize:            0.9,
		Text:                tones.Secondary,
		Strong:              p.Text,
		Muted:               p.Muted,
		Link:                p.Accent,
		Code:                p.Text,
		CodeBackground:      tones.CardBg,
		CodeBlockBackground: tones.CardBg,
		CodeBlockBorder:     tones.CardBorder,
		CodeBlockRadius:     8,
		CodeBlockPadding:    0.7,
		BlockSpacing:        0.45,
		ItemSpacing:         0.2,
		ListIndent:          1.25,
		QuoteBar:            p.Accent.Alpha(0.55),
		QuoteText:           p.Muted,
	}
	return opts
}

func (ctl *Controller) RenderUpdatesSettingsCard(c *ui.Context, p kit.Palette, card ui.Color, includeAutomation bool) {
	tx := ctl.host.Messages(c)
	u := &ctl.host.Prefs().Updates
	commitUpdates := ctl.UpdatePreferencesChanged
	kit.SettingsCard(c, card, func() {
		kit.SettingsRow(c, p, tx.UpdatesCurrentVersion(ctl.AppVersion()), ctl.UpdateStatusDetail(tx), func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Shrink(0).Children(func() {
				switch ctl.Updater.Phase {
				case UpdatePhaseChecking:
					kit.RenderPixelOrbitSpinner(c, 13, c.Theme().Dark, p, ctl.host.MotionDisabled(c))
					kit.SettingsButton(c, "updates-primary-action", p, tx.UpdatesActionChecking()).Disabled(true)
				case UpdatePhaseDownloading:
					kit.SettingsButton(c, "updates-primary-action", p, tx.UpdatesActionDownloading()).Disabled(true)
				case UpdatePhaseAvailable:
					if u.SkippedVersion != ctl.Updater.AvailableVersion && ctl.Updater.AvailableVersion != "" {
						kit.SettingsButton(c, "updates-skip-version", p, tx.UpdatesActionSkip()).OnClick(ctl.skipAvailableUpdate)
					}
					kit.SettingsPrimaryButton(c, "updates-primary-action", p, tx.UpdatesActionDownload()).OnClick(ctl.downloadAndStageUpdate)
				case UpdatePhaseReady:
					if ctl.host.HasActiveLocalAgentTurn() && !ctl.Updater.ApplyWhenIdle {
						kit.SettingsButton(c, "updates-relaunch-now", p, tx.UpdatesActionRelaunch()).OnClick(ctl.relaunchForUpdate)
						kit.SettingsPrimaryButton(c, "updates-primary-action", p, tx.UpdatesActionWhenIdle()).OnClick(func() {
							ctl.AcceptUpdateWhenIdle(ctl.host.SettingsWindow())
						})
					} else {
						kit.SettingsPrimaryButton(c, "updates-primary-action", p, tx.UpdatesActionRelaunch()).OnClick(ctl.relaunchForUpdate)
					}
				case UpdatePhaseError:
					switch ctl.Updater.ErrKind {
					case UpdateErrInstall:
						kit.SettingsButton(c, "updates-primary-action", p, tx.UpdatesActionRetry()).OnClick(ctl.downloadAndStageUpdate)
					case UpdateErrCheck:
						kit.SettingsButton(c, "updates-primary-action", p, tx.UpdatesActionRetry()).OnClick(func() { ctl.CheckForUpdatesInteractive(ctl.host.SettingsWindow()) })
					default:
						kit.SettingsButton(c, "updates-primary-action", p, tx.UpdatesActionCheck()).OnClick(func() { ctl.CheckForUpdatesInteractive(ctl.host.SettingsWindow()) })
					}
				default:
					kit.SettingsButton(c, "updates-primary-action", p, tx.UpdatesActionCheck()).OnClick(func() { ctl.CheckForUpdatesInteractive(ctl.host.SettingsWindow()) })
				}
			})
		})
		if ctl.Updater.Phase == UpdatePhaseDownloading {
			kit.ApplyCollapseTransition(c, ui.Box(c.Key("updates-download-bar-wrap")).FillWidth().Padding(0, 0, 10, 0)).Children(func() {
				pct := float32(max(2, min(100, ctl.Updater.ProgressPct))) / 100.0
				kit.RenderHD2DDitherProgressBar(c, "updates-download-bar", p, pixelart.DitherProgressBarSpec{Height: 7, Frac: pct, Dark: c.Theme().Dark, DisableMotion: ctl.host.MotionDisabled(c)})
			})
		}
		if (ctl.Updater.Phase == UpdatePhaseAvailable || ctl.Updater.Phase == UpdatePhaseReady) && strings.TrimSpace(ctl.Updater.ReleaseNotes) != "" {
			notesVer := ctl.Updater.AvailableVersion
			if notesVer == "" {
				notesVer = ctl.Updater.StagedVersion
			}
			_, _, _, _, _, trackColor, _, _ := kit.SettingsSurfacesFor(c.Theme())
			kit.SettingsRule(c, p)
			kit.ApplyCollapseTransition(c, ui.Column(c.Key("updates-release-notes")).Padding(10, 0).Gap(6)).Children(func() {
				ui.Text(c, tx.UpdatesReleaseNotesHeading(notesVer)).FontSize(kit.FontLabel).FontWeight(kit.WeightStrong).TextColor(p.Text)
				ui.Box(c).FillWidth().MaxHeight(160).Radius(8).Padding(8, 10).Background(trackColor).Border(1, c.Theme().Text.Alpha(.08)).Children(func() {
					ui.Scroll(c.Key("updates-release-notes-scroll")).FillWidth().MaxHeight(144).Children(func() {
						workbench.RenderMarkdown(c, strings.TrimSpace(ctl.Updater.ReleaseNotes), ctl.updaterMarkdownOptions(c, p), false)
					})
				})
			})
		}
		if includeAutomation {
			kit.SettingsRule(c, p)
			kit.SettingsRow(c, p, tx.UpdatesAutoLabel(), tx.UpdatesAutoDesc(), func() {
				kit.SettingsSelect(c.Key("updates-automation"), &u.Automation, UpdateAutomationOptions(tx)).
					MinWidth(190).Label(tx.UpdatesAutoLabel()).OnChange(commitUpdates)
			})
		}
		kit.SettingsRule(c, p)
		kit.SettingsRow(c, p, tx.UpdatesChannelLabel(), tx.UpdatesChannelDesc(), func() {
			kit.SettingsSelect(c.Key("updates-channel"), &u.Channel, updateChannelOptions(tx)).
				MinWidth(160).Label(tx.UpdatesChannelLabel()).OnChange(ctl.updateChannelChanged)
		})
		// Development builds cannot update on any channel, so the feed
		// mismatch only matters where the updater is live.
		if ctl.updateBackend().Enabled() && ctl.prereleaseOnStableChannel() {
			ctl.renderPrereleaseChannelNotice(c, p, tx)
		}
	})
}

func plainUpdateNotesSummary(notes string) string {
	notes = strings.TrimSpace(notes)
	if notes == "" {
		return ""
	}
	repl := strings.NewReplacer("**", "", "__", "", "`", "")
	var parts []string
	for _, line := range strings.Split(notes, "\n") {
		line = strings.TrimSpace(line)
		line = strings.TrimLeft(line, "#*-• ")
		line = strings.TrimSpace(repl.Replace(line))
		if line != "" {
			parts = append(parts, line)
		}
	}
	return strings.Join(parts, " · ")
}

func (ctl *Controller) RenderSidebarUpdateButton(c *ui.Context, t *ui.Theme, p kit.Palette, tx locales.Messages) {
	phase := ctl.Updater.Phase
	var label string
	var onClick func()
	switch phase {
	case UpdatePhaseAvailable:
		ver := strings.TrimSpace(ctl.Updater.AvailableVersion)
		if ver == "" {
			return
		}
		label = tx.SidebarUpdateAvailable(ver)
		onClick = ctl.downloadAndStageUpdate
	case UpdatePhaseDownloading:
		ver := strings.TrimSpace(ctl.Updater.AvailableVersion)
		pct := max(0, min(100, ctl.Updater.ProgressPct))
		label = tx.SidebarUpdateDownloading(ver, strconv.Itoa(pct))
		onClick = ctl.ShowUpdateStatus
	case UpdatePhaseReady:
		ver := strings.TrimSpace(ctl.Updater.StagedVersion)
		if ver == "" {
			ver = strings.TrimSpace(ctl.Updater.AvailableVersion)
		}
		label = tx.SidebarUpdateReady(ver)
		onClick = ctl.relaunchForUpdate
		switch {
		case ctl.Updater.ApplyWhenIdle:
			label = tx.SidebarUpdateReadyIdle(ver)
		case ctl.host.HasActiveLocalAgentTurn():
			onClick = func() { ctl.AcceptUpdateWhenIdle(ctl.focusedOrMainWindow()) }
		case ctl.installsWhileAway():
			label = tx.SidebarUpdateReadyAway(ver)
		}
	case UpdatePhaseError:
		if ctl.Updater.ErrKind != UpdateErrInstall || ctl.Updater.Candidate == nil {
			return
		}
		ver := strings.TrimSpace(ctl.Updater.AvailableVersion)
		if ver == "" {
			ver = strings.TrimSpace(ctl.Updater.Candidate.Version)
		}
		label = tx.SidebarUpdateRetry(ver)
		onClick = ctl.downloadAndStageUpdate
	default:
		return
	}

	disableMotion := ctl.host.MotionDisabled(c)
	size := kit.SideColumnTile(c, ctl.host.Viewport())
	btn := ui.ButtonBase(c.Key("sidebar-update-btn")).Size(size, size).MinWidth(0).Shrink(1).Radius(8).Center().
		Label(label)
	kit.TooltipBeside(c, btn, label)
	if !disableMotion {
		btn.Transition(ui.ElementTransition{
			Colors:       true,
			Duration:     160 * time.Millisecond,
			ExitDuration: 120 * time.Millisecond,
			Ease:         kit.MotionEaseOut,
			Enter:        &ui.Motion{Scale: 0.86, Opacity: 0},
			Exit:         &ui.Motion{Scale: 0.86, Opacity: 0},
		})
	}

	switch phase {
	case UpdatePhaseReady:
		if btn.Pressed() {
			btn.Background(p.Success.Alpha(0.26))
		} else if btn.Hovered() {
			btn.Background(p.Success.Alpha(0.20))
		} else {
			btn.Background(p.Success.Alpha(0.12))
		}
	case UpdatePhaseAvailable:
		if btn.Pressed() {
			btn.Background(p.Pressed)
		} else if btn.Hovered() {
			btn.Background(p.Hover)
		} else {
			btn.Background(p.Accent.Alpha(0.08))
		}
	case UpdatePhaseError:
		if btn.Pressed() {
			btn.Background(p.Pressed)
		} else if btn.Hovered() {
			btn.Background(p.Hover)
		} else {
			btn.Background(p.Warning.Alpha(0.10))
		}
	case UpdatePhaseDownloading:
		if btn.Pressed() {
			btn.Background(p.Pressed)
		} else if btn.Hovered() {
			btn.Background(p.Hover)
		}
	}

	kit.ApplyInteractivePressScale(c, btn, 0.95, 0.92, disableMotion)
	btn.OnClick(onClick)

	btn.Children(func() {
		glyphBox := ui.Box(c.Key("sidebar-update-glyph")).Size(20, 20).Center().Shrink(0)
		if phase == UpdatePhaseReady {
			glyphBox.Draw(func(pt *ui.Painter, r ui.Rect) {
				kit.DrawHD2DGlow(pt, r.X+r.W*0.5, r.Y+r.H*0.5, r.W*0.72, p.Success, kit.MapBoolFloat(t.Dark, 0.30, 0.20))
			})
		}
		glyphBox.Children(func() {
			switch phase {
			case UpdatePhaseAvailable:
				availCol := p.Accent.Alpha(0.88)
				if btn.Hovered() || btn.Pressed() {
					availCol = p.Accent
				}
				kit.RenderPixelStatusGlyph(c, "available", 14, availCol, t.Dark, p, true)
			case UpdatePhaseDownloading:
				targetPct := float32(max(4, min(100, ctl.Updater.ProgressPct)))
				kit.RenderPixelProgressRing(c, "sidebar-update-pct", 15, targetPct, p.Accent, disableMotion)
			case UpdatePhaseReady:
				kit.RenderPixelStatusGlyph(c, "ready", 14, p.Success, t.Dark, p, true)
			case UpdatePhaseError:
				kit.RenderPixelStatusGlyph(c, "blocked", 14, p.Warning, t.Dark, p, true)
			}
		})
	})
}
