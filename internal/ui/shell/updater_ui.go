package shell

import (
	"cmp"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"kong/internal/pathfmt"
	"kong/internal/pixelart"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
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
	m := ctl.host.Tx()
	if ctl.Updater.Phase == UpdatePhaseReady {
		item.SetLabel(m.MenuRestartToUpdate())
	} else {
		item.SetLabel(m.MenuCheckUpdates())
	}
}

func (ctl *Controller) CheckUpdatesMenuItem() *mygo.MenuItem {
	m := ctl.host.Tx()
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
	tx := ctl.host.Tx()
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

// prereleaseNotice explains why a pre-release build sees no updates on the stable
// feed and offers the switch to Beta in one step.
func (ctl *Controller) prereleaseNotice(p kit.Palette, tx locales.Messages) {
	stacked := kit.NoticeCompactStack(0)
	shape := s.Of(s.Direction(s.Horizontal), s.Align(s.Center), s.MinHeight(kit.NoticeRowHeight()), s.Padding(6, 10, 6, 12), s.Gap(10))
	if stacked {
		shape = s.Of(s.Padding(8, 12), s.Gap(8))
	}
	notice := ui.Box().Key("updates-prerelease-channel-notice").Style(shape, s.Width(s.Fill), s.Margin(4, 0, 10, 0))
	look := kit.ApplyNoticeSurface(notice, kit.NoticeSurfaceOpts{Palette: p, BaseBg: p.SurfaceRaised, Tone: kit.NoticeToneWarning, Radius: 11, Flat: true})
	switchBeta := func() {
		kit.NoticeActionButton(kit.NoticeActionButtonOpts{
			Palette: p, Key: "updates-switch-to-beta", Label: tx.UpdatesSwitchToBeta(),
			Variant: kit.NoticeActionWarningTint, OnClick: ctl.switchToUpdateChannelBeta,
		})
	}
	notice.Children(func() {
		words := ui.Text(tx.UpdatesPrereleaseOnStable()).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightMedium), s.TextColor(look.Text), s.MinWidth(0))
		if stacked {
			ui.Row().Style(s.Width(s.Fill), s.Justify(s.End)).Children(switchBeta)
			return
		}
		words.Style(s.Grow(1))
		switchBeta()
	})
}

func (ctl *Controller) UpdatesSubpageSettings(p kit.Palette, card s.Color) {
	kit.SettingsHeading(p, ctl.host.Tx().UpdatesHeading(), true)
	ctl.RenderUpdatesSettingsCard(p, card, true)
}

func (ctl *Controller) updaterMarkdownOptions(p kit.Palette) *markdown.Options {
	tones := ctl.host.UpdaterMarkdownTones(kit.Theme(), p)
	opts := &markdown.Options{Theme: &markdown.Theme{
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
	}}
	opts.Theme.Headings = markdown.DefaultTheme(kit.Theme()).Headings
	kit.HeadingLines(opts.Theme)
	ctl.host.ConfigureMarkdownRichTokens(opts)
	return opts
}

// RenderUpdatesSettingsCard shows the version that runs, how its update goes, and
// where updates come from; with automation also when they are looked for.
func (ctl *Controller) RenderUpdatesSettingsCard(p kit.Palette, card s.Color, automation bool) {
	tx, u := ctl.host.Tx(), &ctl.Updater
	kit.SettingsCard(card, func() {
		kit.SettingsRow(p, tx.UpdatesCurrentVersion(ctl.AppVersion()), live.Of(func() string { return ctl.UpdateStatusDetail(tx) }), func() {
			ui.Row().Style(s.Gap(8), s.NoShrink(true)).Children(func() { live.From(ctl.updateSteps, func(now updateSteps) { ctl.updateButtons(p, tx, now) }) })
		})
		live.Show(func() bool { return u.Phase == UpdatePhaseDownloading }, func() {
			kit.ApplyCollapseTransition(ui.Box().Style(s.Width(s.Fill), s.PaddingBottom(10))).Children(func() {
				kit.RenderHD2DDitherProgressBar("updates-download-bar", p, pixelart.DitherProgressBarSpec{
					Height: 7, Dark: kit.IsDark(), DisableMotion: kit.MotionContextDisabled(),
					Frac: live.Of(func() float32 { return float32(max(2, min(100, u.ProgressPct))) / 100 }),
				})
			})
		})
		notes := live.Of(func() string { return strings.TrimSpace(u.ReleaseNotes) })
		live.Show(func() bool { return (u.Phase == UpdatePhaseAvailable || u.Phase == UpdatePhaseReady) && notes() != "" }, func() {
			_, _, _, _, _, track, _, _ := kit.SettingsSurfacesFor(kit.Theme())
			kit.SettingsRule(p)
			kit.ApplyCollapseTransition(ui.Column().Style(s.Padding(10, 0), s.Gap(6))).Children(func() {
				ui.Text(live.Of(func() string { return tx.UpdatesReleaseNotesHeading(cmp.Or(u.AvailableVersion, u.StagedVersion)) })).
					Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightStrong), s.TextColor(p.Text))
				ui.Box().Style(s.Width(s.Fill), s.MaxHeight(160), s.Radius(8), s.Padding(8, 10), s.Background(track), s.BorderWidth(1), s.BorderColor(s.Palette.Text.Alpha(.08))).Children(func() {
					ui.ScrollView().Key("updates-release-notes-scroll").Style(s.Width(s.Fill), s.MaxHeight(144)).Children(func() {
						workbench.ShowMarkdown(notes, ctl.updaterMarkdownOptions(p))
					})
				})
			})
		})
		choice := func(title, detail string, width float32, of func() *string, options []kit.SelectOption, changed func()) {
			kit.SettingsRule(p)
			kit.SettingsRow(p, title, detail, func() {
				kit.SettingsSelect(live.Field(of), live.Just(options)).Style(s.MinWidth(width)).Label(title).OnChange(changed)
			})
		}
		if automation {
			choice(tx.UpdatesAutoLabel(), tx.UpdatesAutoDesc(), 190, func() *string { return &ctl.host.Prefs().Updates.Automation }, UpdateAutomationOptions(tx), ctl.UpdatePreferencesChanged)
		}
		choice(tx.UpdatesChannelLabel(), tx.UpdatesChannelDesc(), 160, func() *string { return &ctl.host.Prefs().Updates.Channel }, updateChannelOptions(tx), ctl.updateChannelChanged)
		// A development build updates on no channel, so there the wrong one does
		// not matter.
		live.Show(func() bool { return ctl.updateBackend().Enabled() && ctl.prereleaseOnStableChannel() }, func() { ctl.prereleaseNotice(p, tx) })
	})
}

// updateSteps is what decides which buttons an update has.
type updateSteps struct {
	phase UpdatePhase
	err   UpdateErrKind
	// skip says that this version can be skipped, and waits that work is going on
	// for which the restart can wait.
	skip, waits bool
}

func (ctl *Controller) updateSteps() updateSteps {
	u := &ctl.Updater
	return updateSteps{
		phase: u.Phase, err: u.ErrKind,
		skip:  u.AvailableVersion != "" && ctl.host.Prefs().Updates.SkippedVersion != u.AvailableVersion,
		waits: !u.ApplyWhenIdle && ctl.host.HasActiveLocalAgentTurn(),
	}
}

func (ctl *Controller) updateButtons(p kit.Palette, tx locales.Messages, now updateSteps) {
	const main = "updates-primary-action"
	check := func() { ctl.CheckForUpdatesInteractive(ctl.host.SettingsWindow()) }
	switch {
	case now.phase == UpdatePhaseChecking:
		kit.RenderPixelOrbitSpinner(13, kit.IsDark(), p, kit.MotionContextDisabled())
		kit.SettingsButton(main, p, tx.UpdatesActionChecking()).Disabled(true)
	case now.phase == UpdatePhaseDownloading:
		kit.SettingsButton(main, p, tx.UpdatesActionDownloading()).Disabled(true)
	case now.phase == UpdatePhaseAvailable:
		if now.skip {
			kit.SettingsButton("updates-skip-version", p, tx.UpdatesActionSkip()).OnClick(ctl.skipAvailableUpdate)
		}
		kit.SettingsPrimaryButton(main, p, tx.UpdatesActionDownload()).OnClick(ctl.downloadAndStageUpdate)
	case now.phase == UpdatePhaseReady && now.waits:
		kit.SettingsButton("updates-relaunch-now", p, tx.UpdatesActionRelaunch()).OnClick(ctl.relaunchForUpdate)
		kit.SettingsPrimaryButton(main, p, tx.UpdatesActionWhenIdle()).OnClick(func() { ctl.AcceptUpdateWhenIdle(ctl.host.SettingsWindow()) })
	case now.phase == UpdatePhaseReady:
		kit.SettingsPrimaryButton(main, p, tx.UpdatesActionRelaunch()).OnClick(ctl.relaunchForUpdate)
	case now.phase == UpdatePhaseError && now.err == UpdateErrInstall:
		kit.SettingsButton(main, p, tx.UpdatesActionRetry()).OnClick(ctl.downloadAndStageUpdate)
	case now.phase == UpdatePhaseError && now.err == UpdateErrCheck:
		kit.SettingsButton(main, p, tx.UpdatesActionRetry()).OnClick(check)
	default:
		kit.SettingsButton(main, p, tx.UpdatesActionCheck()).OnClick(check)
	}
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

// updateBadge is what the sidebar's button says about an update, and what a press
// does: nothing to say when label is empty.
func (ctl *Controller) updateBadge(tx locales.Messages) (label string, press func()) {
	u := &ctl.Updater
	version := strings.TrimSpace(u.AvailableVersion)
	switch u.Phase {
	case UpdatePhaseAvailable:
		if version != "" {
			return tx.SidebarUpdateAvailable(version), ctl.downloadAndStageUpdate
		}
	case UpdatePhaseDownloading:
		return tx.SidebarUpdateDownloading(version, strconv.Itoa(max(0, min(100, u.ProgressPct)))), ctl.ShowUpdateStatus
	case UpdatePhaseReady:
		staged := cmp.Or(strings.TrimSpace(u.StagedVersion), version)
		switch {
		case u.ApplyWhenIdle:
			return tx.SidebarUpdateReadyIdle(staged), ctl.relaunchForUpdate
		case ctl.host.HasActiveLocalAgentTurn():
			return tx.SidebarUpdateReady(staged), func() { ctl.AcceptUpdateWhenIdle(ctl.focusedOrMainWindow()) }
		case ctl.installsWhileAway():
			return tx.SidebarUpdateReadyAway(staged), ctl.relaunchForUpdate
		}
		return tx.SidebarUpdateReady(staged), ctl.relaunchForUpdate
	case UpdatePhaseError:
		if u.ErrKind == UpdateErrInstall && u.Candidate != nil {
			return tx.SidebarUpdateRetry(cmp.Or(version, strings.TrimSpace(u.Candidate.Version))), ctl.downloadAndStageUpdate
		}
	}
	return "", nil
}

// RenderSidebarUpdateButton is a button that shows while there is an update, and
// how it goes.
func (ctl *Controller) RenderSidebarUpdateButton(p kit.Palette) {
	tx, still, dark := ctl.host.Tx(), kit.MotionContextDisabled(), kit.IsDark()
	label := live.Of(func() string {
		label, _ := ctl.updateBadge(tx)
		return label
	})
	phase := live.Of(func() UpdatePhase { return ctl.Updater.Phase })
	ui.Show(func() bool { return label() != "" }, func() {
		size := live.Of(func() float32 { return kit.SideColumnTile(ctl.host.Viewport()) })
		btn := ui.ButtonBase().Key("sidebar-update-btn").Label(label).
			Style(s.Width(size), s.Height(size), s.MinWidth(0), s.Shrink(1), s.Radius(8)).
			OnClick(func() {
				if _, press := ctl.updateBadge(tx); press != nil {
					press()
				}
			})
		kit.TooltipBeside(btn, label)
		over, down := kit.Over(btn), kit.Down(btn)
		btn.Style(s.Background(func() s.Color {
			rest, hover, pressed := s.Transparent, p.Hover, p.Pressed
			switch phase() {
			case UpdatePhaseReady:
				rest, hover, pressed = p.Success.Alpha(0.12), p.Success.Alpha(0.20), p.Success.Alpha(0.26)
			case UpdatePhaseAvailable:
				rest = p.Accent.Alpha(0.08)
			case UpdatePhaseError:
				rest = p.Warning.Alpha(0.10)
			}
			switch {
			case down():
				return pressed
			case over():
				return hover
			}
			return rest
		}))
		if !still {
			away := s.Of(s.Scale(0.86), s.Opacity(0))
			btn.Style(s.Enter(away), s.Exit(away), ui.Animate(&ui.Transition{
				Colors: true, Pose: true, Opacity: true, ExitDuration: 120 * time.Millisecond,
				Animation: ui.Animation{Duration: 160 * time.Millisecond, Ease: kit.MotionEaseOut},
			}))
		}
		kit.ApplyInteractivePressScale(btn, 0.95, 0.92, still)
		btn.Children(func() {
			ui.DynamicOn(phase, func(phase UpdatePhase) {
				glyph := ui.Box().Style(s.Width(20), s.Height(20), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true))
				if phase == UpdatePhaseReady {
					glyph.Draw(func(pt *ui.Painter, r ui.Rect) {
						kit.DrawHD2DGlow(pt, r.X+r.W*0.5, r.Y+r.H*0.5, r.W*0.72, p.Success, kit.MapBoolFloat(dark, 0.30, 0.20))
					})
				}
				glyph.Children(func() {
					switch phase {
					case UpdatePhaseAvailable:
						kit.RenderPixelStatusGlyph("available", 14, p.Accent.Alpha(0.88), dark, p, true)
					case UpdatePhaseDownloading:
						kit.RenderPixelProgressRing("sidebar-update-pct", 15, live.Of(func() float32 { return float32(max(4, min(100, ctl.Updater.ProgressPct))) }), p.Accent, still)
					case UpdatePhaseReady:
						kit.RenderPixelStatusGlyph("ready", 14, p.Success, dark, p, true)
					case UpdatePhaseError:
						kit.RenderPixelStatusGlyph("blocked", 14, p.Warning, dark, p, true)
					}
				})
			})
		})
	})
}
