package main

import (
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"kong/internal/pixelart"
	"kong/internal/workbench"
	"kong/locales"
	"strconv"
	"strings"
	"time"

	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
)

func (a *app) showUpdateStatus() {
	a.openUpdateSettings()
	a.postUpdatePillForPhase()
}

func (a *app) hasActiveAgentTurn() bool {
	if a.localServerActiveTurns() > 0 {
		return true
	}
	for id, sv := range a.agent.sessions {
		if sid, _ := splitServerEntityID(id); sid != localServerID {
			continue
		}
		if sv != nil && (sv.status == "running" || sv.activeTurnID != "" || sv.isCompacting()) {
			return true
		}
	}
	return false
}

// maybeApplyUpdateWhenIdle relaunches an armed update once every coding
// session leaves the running/compacting state.
func (a *app) maybeApplyUpdateWhenIdle() {
	if !a.subsystems.updater.applyWhenIdle || a.subsystems.updater.phase != updatePhaseReady {
		return
	}
	if a.hasActiveAgentTurn() {
		return
	}
	a.relaunchForUpdate()
}

func (a *app) updatePreferencesChanged() {
	a.prefs.Updates.Normalize()
	a.preferencesChanged()
	a.rescheduleAutoUpdateTimer()
	a.refreshUpdaterChrome()
}

func (a *app) updateChannelChanged() {
	a.prefs.Updates.Normalize()
	a.prefs.Updates.SkippedVersion = ""
	a.updateBackend().SetPrereleases(a.prefs.Updates.Channel == "beta")
	if a.subsystems.updater.phase == updatePhaseAvailable || a.subsystems.updater.phase == updatePhaseUpToDate || a.subsystems.updater.phase == updatePhaseError {
		a.subsystems.updater.phase = updatePhaseIdle
		a.subsystems.updater.errKind = updateErrNone
		a.subsystems.updater.errDetail = ""
	}
	a.preferencesChanged()
	a.rescheduleAutoUpdateTimer()
	a.refreshUpdaterChrome()
	if a.winLifecycle.runtimeReady {
		a.checkForUpdatesInteractive(a.winLifecycle.settingsWin)
	}
}

func (a *app) refreshUpdaterChrome() {
	a.syncUpdateMenuItemLabel()
	a.syncTrayMenu()
	a.invalidateAllWindows()
}

func (a *app) syncUpdateMenuItemLabel() {
	item := a.subsystems.updater.menuItem
	if item == nil {
		return
	}
	m := a.msg()
	if a.subsystems.updater.phase == updatePhaseReady {
		item.SetLabel(m.MenuRestartToUpdate())
	} else {
		item.SetLabel(m.MenuCheckUpdates())
	}
}

func (a *app) checkUpdatesMenuItem() *mygo.MenuItem {
	m := a.msg()
	label := m.MenuCheckUpdates()
	if a.subsystems.updater.phase == updatePhaseReady {
		label = m.MenuRestartToUpdate()
	}
	item := &mygo.MenuItem{
		ID:          "check-updates",
		Label:       label,
		Accelerator: a.shortcutMenuAccelerator("client.update.check"),
		Click: func(_ *mygo.MenuItem, w *mygo.Window) {
			if a.subsystems.updater.phase == updatePhaseReady {
				a.relaunchForUpdate()
				return
			}
			a.checkForUpdatesInteractive(w)
		},
	}
	a.subsystems.updater.menuItem = item
	return item
}

func (a *app) hasActiveUpdateToast() bool {
	a.subsystems.notices.mu.Lock()
	defer a.subsystems.notices.mu.Unlock()
	if a.subsystems.notices.toast == nil || a.subsystems.notices.toast.ID != updatePillID {
		return false
	}
	return a.subsystems.notices.toast.Persist || !time.Now().After(a.subsystems.notices.until)
}

func (a *app) syncUpdateActivityPill() {
	if !a.hasActiveUpdateToast() {
		return
	}
	a.postUpdatePillForPhase()
}

func (a *app) postUpdatePillForPhase() {
	tx := a.msg()
	switch a.subsystems.updater.phase {
	case updatePhaseChecking:
		a.HandleActivity(ActivityEvent{
			ID:      updatePillID,
			Title:   tx.UpdatesPillChecking(),
			Status:  "loading",
			Persist: true,
		})
	case updatePhaseUpToDate:
		a.HandleActivity(ActivityEvent{
			ID:      updatePillID,
			Title:   tx.UpdatesPillUpToDate(),
			Body:    tx.UpdatesPillUpToDateBody(a.appVersion()),
			Status:  "success",
			Persist: false,
		})
	case updatePhaseAvailable:
		a.HandleActivity(ActivityEvent{
			ID:               updatePillID,
			Title:            tx.UpdatesPillAvailable(a.subsystems.updater.availableVersion),
			Body:             plainUpdateNotesSummary(a.subsystems.updater.releaseNotes),
			Status:           "available",
			ActionLabel:      tx.UpdatesActionDownload(),
			KeepOpenOnAction: true,
			OnAction:         a.downloadAndStageUpdate,
			Persist:          true,
		})
	case updatePhaseDownloading:
		pct := float64(a.subsystems.updater.progressPct)
		a.HandleActivity(ActivityEvent{
			ID:       updatePillID,
			Title:    tx.UpdatesPillDownloading(a.subsystems.updater.availableVersion),
			Status:   "progress",
			Progress: &pct,
			Persist:  true,
		})
	case updatePhaseReady:
		ver := a.subsystems.updater.stagedVersion
		if ver == "" {
			ver = a.subsystems.updater.availableVersion
		}
		body := tx.UpdatesPillReadyBody()
		if a.subsystems.updater.applyWhenIdle {
			body = tx.UpdatesPillIdleArmed()
		}
		a.HandleActivity(ActivityEvent{
			ID:          updatePillID,
			Title:       tx.UpdatesPillReady(ver),
			Body:        body,
			Status:      "success",
			ActionLabel: tx.UpdatesActionRelaunch(),
			OnAction:    a.relaunchForUpdate,
			Persist:     true,
		})
	case updatePhaseError:
		switch a.subsystems.updater.errKind {
		case updateErrDisabled:
			a.HandleActivity(ActivityEvent{
				ID:      updatePillID,
				Title:   tx.UpdatesPillDevTitle(),
				Body:    tx.UpdatesStatusDevDisabled(),
				Status:  "danger",
				Persist: false,
			})
		case updateErrCheck:
			a.HandleActivity(ActivityEvent{
				ID:               updatePillID,
				Title:            tx.UpdatesPillErrorTitle(),
				Body:             a.updateErrorDetail(tx),
				Status:           "danger",
				ActionLabel:      tx.UpdatesActionRetry(),
				KeepOpenOnAction: true,
				OnAction:         func() { a.checkForUpdatesInteractive(a.focusedOrMainWindow()) },
				Persist:          true,
			})
		case updateErrInstall:
			a.HandleActivity(ActivityEvent{
				ID:               updatePillID,
				Title:            tx.UpdatesPillErrorTitle(),
				Body:             a.updateErrorDetail(tx),
				Status:           "danger",
				ActionLabel:      tx.UpdatesActionRetry(),
				KeepOpenOnAction: true,
				OnAction:         a.downloadAndStageUpdate,
				Persist:          true,
			})
		}
	}
}

func (a *app) updateErrorDetail(tx locales.Messages) string {
	switch a.subsystems.updater.errKind {
	case updateErrDisabled:
		return tx.UpdatesStatusDevDisabled()
	case updateErrCheck:
		return pathfmt.ShortenHomeInText(tx.UpdatesStatusErrorCheck(a.subsystems.updater.errDetail))
	case updateErrInstall:
		return pathfmt.ShortenHomeInText(tx.UpdatesStatusErrorInstall(a.subsystems.updater.errDetail))
	default:
		return pathfmt.ShortenHomeInText(a.subsystems.updater.errDetail)
	}
}

func (a *app) updateStatusDetail(tx locales.Messages) string {
	switch a.subsystems.updater.phase {
	case updatePhaseChecking:
		return tx.UpdatesStatusChecking()
	case updatePhaseAvailable:
		return tx.UpdatesStatusAvailable(a.subsystems.updater.availableVersion)
	case updatePhaseDownloading:
		return tx.UpdatesStatusDownloading(a.subsystems.updater.availableVersion, a.subsystems.updater.progressPct)
	case updatePhaseReady:
		ver := a.subsystems.updater.stagedVersion
		if ver == "" {
			ver = a.subsystems.updater.availableVersion
		}
		if a.subsystems.updater.applyWhenIdle {
			return tx.UpdatesStatusReadyIdle(ver)
		}
		return tx.UpdatesStatusReady(ver)
	case updatePhaseError:
		return a.updateErrorDetail(tx)
	case updatePhaseUpToDate:
		if ts := a.formattedLastChecked(); ts != "" {
			return tx.UpdatesStatusLastChecked(ts)
		}
		return tx.UpdatesStatusUpToDate()
	default:
		if !a.updateBackend().Enabled() {
			return tx.UpdatesStatusDevDisabled()
		}
		if ts := a.formattedLastChecked(); ts != "" {
			return tx.UpdatesStatusLastChecked(ts)
		}
		if a.prefs.Updates.Automation == "manual" {
			return tx.UpdatesStatusManualIdle()
		}
		return tx.UpdatesStatusNeverChecked()
	}
}

func (a *app) formattedLastChecked() string {
	t := a.subsystems.updater.lastCheck
	if t.IsZero() && a.prefs.Updates.LastCheckedAt != "" {
		if parsed, err := time.Parse(time.RFC3339, a.prefs.Updates.LastCheckedAt); err == nil {
			t = parsed
		}
	}
	if t.IsZero() {
		return ""
	}
	return t.Local().Format("2006-01-02 15:04")
}

func updateAutomationOptions(tx locales.Messages) []kit.SelectOption {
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

func (a *app) updatesSubpageSettings(c *ui.Context, p kit.Palette, card ui.Color) {
	tx := a.tx(c)
	kit.SettingsHeading(c, p, tx.UpdatesHeading(), true)
	a.renderUpdatesSettingsCard(c, p, card, true)
}

func (a *app) updaterMarkdownOptions(c *ui.Context, p kit.Palette) *markdown.Options {
	dark := c.Theme().Dark
	slot := &a.subsystems.updater.mdOptsLight
	if dark {
		slot = &a.subsystems.updater.mdOptsDark
	}
	if *slot == nil {
		*slot = &markdown.Options{
			Reveal:         agentInstantReveal,
			ShareSelection: false,
		}
	}
	opts := *slot
	updServices := c.Services()
	updTx := a.tx(c)
	a.configureMarkdownRichTokens(opts, func() ui.Services { return updServices }, func() locales.Messages { return updTx }, dark, p)
	opts.Reveal = agentInstantReveal
	tones := a.agentChatTones(c.Theme(), p)
	opts.Theme = &markdown.Theme{
		Font:                a.uiFontFamily(),
		CodeFont:            a.monoFontFamily(),
		FontSize:            12,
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

func (a *app) renderUpdatesSettingsCard(c *ui.Context, p kit.Palette, card ui.Color, includeAutomation bool) {
	tx := a.tx(c)
	u := &a.prefs.Updates
	commitUpdates := a.updatePreferencesChanged
	kit.SettingsCard(c, card, func() {
		kit.SettingsRow(c, p, tx.UpdatesCurrentVersion(a.appVersion()), a.updateStatusDetail(tx), func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Shrink(0).Children(func() {
				switch a.subsystems.updater.phase {
				case updatePhaseChecking:
					kit.RenderPixelOrbitSpinner(c, 13, c.Theme().Dark, p, a.agentMotionDisabled(c))
					kit.SettingsButton(c, "updates-primary-action", p, tx.UpdatesActionChecking()).Disabled(true)
				case updatePhaseDownloading:
					kit.SettingsButton(c, "updates-primary-action", p, tx.UpdatesActionDownloading()).Disabled(true)
				case updatePhaseAvailable:
					if a.prefs.Updates.SkippedVersion != a.subsystems.updater.availableVersion && a.subsystems.updater.availableVersion != "" {
						kit.SettingsButton(c, "updates-skip-version", p, tx.UpdatesActionSkip()).OnClick(a.skipAvailableUpdate)
					}
					kit.SettingsPrimaryButton(c, "updates-primary-action", p, tx.UpdatesActionDownload()).OnClick(a.downloadAndStageUpdate)
				case updatePhaseReady:
					if a.hasActiveAgentTurn() && !a.subsystems.updater.applyWhenIdle {
						kit.SettingsButton(c, "updates-relaunch-now", p, tx.UpdatesActionRelaunch()).OnClick(a.relaunchForUpdate)
						kit.SettingsPrimaryButton(c, "updates-primary-action", p, tx.UpdatesActionWhenIdle()).OnClick(func() {
							a.acceptUpdateWhenIdle(a.winLifecycle.settingsWin)
						})
					} else {
						kit.SettingsPrimaryButton(c, "updates-primary-action", p, tx.UpdatesActionRelaunch()).OnClick(a.relaunchForUpdate)
					}
				case updatePhaseError:
					switch a.subsystems.updater.errKind {
					case updateErrInstall:
						kit.SettingsButton(c, "updates-primary-action", p, tx.UpdatesActionRetry()).OnClick(a.downloadAndStageUpdate)
					case updateErrCheck:
						kit.SettingsButton(c, "updates-primary-action", p, tx.UpdatesActionRetry()).OnClick(func() { a.checkForUpdatesInteractive(a.winLifecycle.settingsWin) })
					default:
						kit.SettingsButton(c, "updates-primary-action", p, tx.UpdatesActionCheck()).OnClick(func() { a.checkForUpdatesInteractive(a.winLifecycle.settingsWin) })
					}
				default:
					kit.SettingsButton(c, "updates-primary-action", p, tx.UpdatesActionCheck()).OnClick(func() { a.checkForUpdatesInteractive(a.winLifecycle.settingsWin) })
				}
			})
		})
		if a.subsystems.updater.phase == updatePhaseDownloading {
			kit.ApplyCollapseTransition(c, ui.Box(c.Key("updates-download-bar-wrap")).FillWidth().Padding(0, 0, 10, 0)).Children(func() {
				pct := float32(max(2, min(100, a.subsystems.updater.progressPct))) / 100.0
				kit.RenderHD2DDitherProgressBar(c, "updates-download-bar", p, pixelart.DitherProgressBarSpec{Height: 7, Frac: pct, Dark: c.Theme().Dark, DisableMotion: a.agentMotionDisabled(c)})
			})
		}
		if (a.subsystems.updater.phase == updatePhaseAvailable || a.subsystems.updater.phase == updatePhaseReady) && strings.TrimSpace(a.subsystems.updater.releaseNotes) != "" {
			notesVer := a.subsystems.updater.availableVersion
			if notesVer == "" {
				notesVer = a.subsystems.updater.stagedVersion
			}
			_, _, _, _, _, trackColor, _, _ := kit.SettingsSurfacesFor(c.Theme())
			kit.SettingsRule(c, p)
			kit.ApplyCollapseTransition(c, ui.Column(c.Key("updates-release-notes")).Padding(10, 0).Gap(6)).Children(func() {
				ui.Text(c, tx.UpdatesReleaseNotesHeading(notesVer)).FontSize(12).FontWeight(600).TextColor(p.Text)
				ui.Box(c).FillWidth().MaxHeight(160).Radius(8).Padding(8, 10).Background(trackColor).Border(1, c.Theme().Text.Alpha(.08)).Children(func() {
					ui.Scroll(c.Key("updates-release-notes-scroll")).FillWidth().MaxHeight(144).Children(func() {
						workbench.RenderMarkdown(c, strings.TrimSpace(a.subsystems.updater.releaseNotes), a.updaterMarkdownOptions(c, p), false)
					})
				})
			})
		}
		if includeAutomation {
			kit.SettingsRule(c, p)
			kit.SettingsRow(c, p, tx.UpdatesAutoLabel(), tx.UpdatesAutoDesc(), func() {
				kit.SettingsSelect(c.Key("updates-automation"), &u.Automation, updateAutomationOptions(tx)).
					MinWidth(190).Label(tx.UpdatesAutoLabel()).OnChange(commitUpdates)
			})
		}
		kit.SettingsRule(c, p)
		kit.SettingsRow(c, p, tx.UpdatesChannelLabel(), tx.UpdatesChannelDesc(), func() {
			kit.SettingsSelect(c.Key("updates-channel"), &u.Channel, updateChannelOptions(tx)).
				MinWidth(160).Label(tx.UpdatesChannelLabel()).OnChange(a.updateChannelChanged)
		})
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

func (a *app) renderSidebarUpdateButton(c *ui.Context, t *ui.Theme, p kit.Palette, tx locales.Messages) {
	phase := a.subsystems.updater.phase
	var label string
	var onClick func()
	switch phase {
	case updatePhaseAvailable:
		ver := strings.TrimSpace(a.subsystems.updater.availableVersion)
		if ver == "" {
			return
		}
		label = tx.SidebarUpdateAvailable(ver)
		onClick = a.downloadAndStageUpdate
	case updatePhaseDownloading:
		ver := strings.TrimSpace(a.subsystems.updater.availableVersion)
		pct := max(0, min(100, a.subsystems.updater.progressPct))
		label = tx.SidebarUpdateDownloading(ver, strconv.Itoa(pct))
		onClick = a.showUpdateStatus
	case updatePhaseReady:
		ver := strings.TrimSpace(a.subsystems.updater.stagedVersion)
		if ver == "" {
			ver = strings.TrimSpace(a.subsystems.updater.availableVersion)
		}
		if a.subsystems.updater.applyWhenIdle {
			label = tx.SidebarUpdateReadyIdle(ver)
			onClick = a.relaunchForUpdate
		} else if a.hasActiveAgentTurn() {
			label = tx.SidebarUpdateReady(ver)
			onClick = func() { a.acceptUpdateWhenIdle(a.focusedOrMainWindow()) }
		} else {
			label = tx.SidebarUpdateReady(ver)
			onClick = a.relaunchForUpdate
		}
	case updatePhaseError:
		if a.subsystems.updater.errKind != updateErrInstall || a.subsystems.updater.candidate == nil {
			return
		}
		ver := strings.TrimSpace(a.subsystems.updater.availableVersion)
		if ver == "" {
			ver = strings.TrimSpace(a.subsystems.updater.candidate.Version)
		}
		label = tx.SidebarUpdateRetry(ver)
		onClick = a.downloadAndStageUpdate
	default:
		return
	}

	disableMotion := a.agentMotionDisabled(c)
	btn := ui.ButtonBase(c.Key("sidebar-update-btn")).Size(32, 32).Radius(8).Center().
		Label(label).Tooltip(label)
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
	case updatePhaseReady:
		if btn.Pressed() {
			btn.Background(p.Success.Alpha(0.26))
		} else if btn.Hovered() {
			btn.Background(p.Success.Alpha(0.20))
		} else {
			btn.Background(p.Success.Alpha(0.12))
		}
	case updatePhaseAvailable:
		if btn.Pressed() {
			btn.Background(p.Pressed)
		} else if btn.Hovered() {
			btn.Background(p.Hover)
		} else {
			btn.Background(p.Accent.Alpha(0.08))
		}
	case updatePhaseError:
		if btn.Pressed() {
			btn.Background(p.Pressed)
		} else if btn.Hovered() {
			btn.Background(p.Hover)
		} else {
			btn.Background(p.Warning.Alpha(0.10))
		}
	case updatePhaseDownloading:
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
		if phase == updatePhaseReady {
			glyphBox.Draw(func(pt *ui.Painter, r ui.Rect) {
				kit.DrawHD2DGlow(pt, r.X+r.W*0.5, r.Y+r.H*0.5, r.W*0.72, p.Success, kit.MapBoolFloat(t.Dark, 0.30, 0.20))
			})
		}
		glyphBox.Children(func() {
			switch phase {
			case updatePhaseAvailable:
				availCol := p.Accent.Alpha(0.88)
				if btn.Hovered() || btn.Pressed() {
					availCol = p.Accent
				}
				kit.RenderPixelStatusGlyph(c, "available", 14, availCol, t.Dark, p, true)
			case updatePhaseDownloading:
				targetPct := float32(max(4, min(100, a.subsystems.updater.progressPct)))
				kit.RenderPixelProgressRing(c, "sidebar-update-pct", 15, targetPct, p.Accent, disableMotion)
			case updatePhaseReady:
				kit.RenderPixelStatusGlyph(c, "ready", 14, p.Success, t.Dark, p, true)
			case updatePhaseError:
				kit.RenderPixelStatusGlyph(c, "blocked", 14, p.Warning, t.Dark, p, true)
			}
		})
	})
}
