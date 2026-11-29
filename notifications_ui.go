package main

import (
	"context"
	"fmt"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"kong/locales"
	"os"
	"runtime"
	"strings"
	"time"

	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
)

func (a *app) notificationOverlay(c *ui.Context, p kit.Palette) {
	tx := a.tx(c)
	a.subsystems.notices.mu.Lock()
	var ev ActivityEvent
	hasToast := a.subsystems.notices.toast != nil
	if hasToast {
		ev = *a.subsystems.notices.toast
		if a.subsystems.notices.toast.Progress != nil {
			pv := *a.subsystems.notices.toast.Progress
			ev.Progress = &pv
		}
	}
	previewPos := a.subsystems.notices.previewPos
	until := a.subsystems.notices.until
	seq := a.subsystems.notices.instanceSeq
	expanded := a.subsystems.notices.expanded
	var shownAt time.Time
	expired := !hasToast || (!ev.Persist && time.Now().After(until))
	if !expired && previewPos < 0 {
		status, _ := a.prefs.Notifications.ActivityPolicy(ev.Status, ev.Progress != nil)
		expired = !a.prefs.Notifications.Tabs || status == nil || !status.Enabled || !status.Tabs
	}
	if !expired {
		if a.subsystems.notices.pendingReveal || a.subsystems.notices.shownAt.IsZero() {
			a.subsystems.notices.shownAt = c.Now()
			a.subsystems.notices.pendingReveal = false
		}
		shownAt = a.subsystems.notices.shownAt
	}
	a.subsystems.notices.mu.Unlock()
	if expired {
		return
	}
	title, body := ev.Title, ev.Body
	if previewPos >= 0 {
		title = tx.NotifPreviewTitle()
		body = notificationPositionLabel(tx, previewPos)
	}
	pos := a.prefs.Notifications.Position
	disableMotion := a.pillMotionDisabled(c)
	vp := a.viewport
	if vp.WindowW == 0 {
		vp = a.updateViewportProfile(c)
	}
	topPad := max(float32(16), vp.SafeTop+8)
	rightPad := max(float32(16), vp.SafeRight+8)
	bottomPad := max(float32(16), vp.SafeBottom+8)
	leftPad := max(float32(16), vp.SafeLeft+8)
	availW := max(float32(180), vp.WindowW-leftPad-rightPad)
	overlay := ui.Column(c.Key("activity-notification")).Absolute().Left(0).Right(0).Top(0).Bottom(0).
		Padding(topPad, rightPad, bottomPad, leftPad).PassThrough()
	if pos < 3 {
		overlay.Justify(ui.Start)
	} else {
		overlay.Justify(ui.End)
	}
	switch pos % 3 {
	case 0:
		overlay.AlignItems(ui.Start)
	case 1:
		overlay.AlignItems(ui.Center)
	case 2:
		overlay.AlignItems(ui.End)
	}
	overlay.Children(func() {
		var needHoldTimer bool
		a.renderPillToastCard(c, pillToastCardArgs{
			p:           p,
			cardKey:     "activity-notification-card",
			instanceSeq: seq,
			m: pillToastModel{
				ID:               ev.ID,
				Title:            title,
				Body:             body,
				Status:           ev.Status,
				Progress:         ev.Progress,
				ActionLabel:      ev.ActionLabel,
				OnAction:         ev.OnAction,
				KeepOpenOnAction: ev.KeepOpenOnAction,
				HideClose:        ev.HideClose,
				OnClose: func() {
					a.subsystems.notices.mu.Lock()
					a.subsystems.notices.toast = nil
					a.subsystems.notices.previewPos = -1
					a.subsystems.notices.expanded = false
					a.subsystems.notices.pendingReveal = false
					a.subsystems.notices.shownAt = time.Time{}
					a.subsystems.notices.mu.Unlock()
					a.ClearActivity(ev.ID)
				},
			},
			expanded: expanded,
			onToggleExpand: func() {
				a.subsystems.notices.mu.Lock()
				if a.subsystems.notices.toast != nil && a.subsystems.notices.instanceSeq == seq {
					a.subsystems.notices.expanded = !a.subsystems.notices.expanded
				}
				a.subsystems.notices.mu.Unlock()
			},
			closeLabel:    tx.NotifDismiss(),
			expandHint:    tx.PillExpandDetails(),
			collapseHint:  tx.PillCollapseDetails(),
			pos:           pos,
			shownAt:       shownAt,
			disableMotion: disableMotion,
			availW:        availW,
			onHoverOrFocus: func(held bool) {
				if !held || ev.Persist || previewPos >= 0 {
					return
				}
				minUntil := time.Now().Add(1500 * time.Millisecond)
				a.subsystems.notices.mu.Lock()
				if a.subsystems.notices.toast != nil && a.subsystems.notices.instanceSeq == seq {
					if a.subsystems.notices.until.Before(minUntil) {
						a.subsystems.notices.until = minUntil
					}
					if a.subsystems.notices.holdRefreshAt.Before(minUntil) {
						a.subsystems.notices.holdRefreshAt = minUntil.Add(120 * time.Millisecond)
						needHoldTimer = true
					}
				}
				a.subsystems.notices.mu.Unlock()
			},
		})
		if needHoldTimer {
			time.AfterFunc(1700*time.Millisecond, func() { mygo.RunOnMain(a.refreshMain) })
		}
	})
}

// startPillDemoWorkflow drives the Lenso-style multi-stage interactive update pill
// sequence when KONG_DEMO_PILL_WORKFLOW=1 is set for remote GUI acceptance checks.
func (a *app) startPillDemoWorkflow() {
	if a == nil {
		return
	}
	tx := a.msg()
	const demoID = "kong-pill-demo"
	stage := strings.TrimSpace(os.Getenv("KONG_DEMO_PILL_STAGE"))
	autoAdvance := os.Getenv("KONG_DEMO_PILL_AUTO") == "1"
	var startDownload func()
	startDownload = func() {
		go func() {
			for pct := 0; pct <= 100; pct += 16 {
				if pct > 100 {
					pct = 100
				}
				val := float64(pct)
				mygo.RunOnMain(func() {
					a.HandleActivity(ActivityEvent{
						ID:       demoID,
						Title:    tx.PillDemoDownloading(),
						Status:   "progress",
						Progress: &val,
						Persist:  true,
					})
				})
				time.Sleep(110 * time.Millisecond)
			}
			val := 100.0
			mygo.RunOnMain(func() {
				a.HandleActivity(ActivityEvent{
					ID:       demoID,
					Title:    tx.PillDemoDownloading(),
					Status:   "progress",
					Progress: &val,
					Persist:  true,
				})
			})
			time.Sleep(240 * time.Millisecond)
			mygo.RunOnMain(func() {
				a.HandleActivity(ActivityEvent{
					ID:          demoID,
					Title:       tx.PillDemoInstalled(),
					Body:        tx.PillDemoInstalledBody(),
					Status:      "done",
					ActionLabel: tx.PillDemoRelaunch(),
					Persist:     true,
				})
			})
		}()
	}
	switch stage {
	case "available":
		a.HandleActivity(ActivityEvent{
			ID:               demoID,
			Title:            tx.PillDemoAvailable(),
			Status:           "available",
			ActionLabel:      tx.PillDemoDownload(),
			KeepOpenOnAction: true,
			OnAction:         startDownload,
			Persist:          true,
		})
		return
	case "progress":
		pct := 48.0
		a.HandleActivity(ActivityEvent{
			ID:       demoID,
			Title:    tx.PillDemoDownloading(),
			Status:   "progress",
			Progress: &pct,
			Persist:  true,
		})
		return
	case "done":
		a.HandleActivity(ActivityEvent{
			ID:          demoID,
			Title:       tx.PillDemoInstalled(),
			Body:        tx.PillDemoInstalledBody(),
			Status:      "done",
			ActionLabel: tx.PillDemoRelaunch(),
			Persist:     true,
		})
		return
	}
	a.HandleActivity(ActivityEvent{
		ID:      demoID,
		Title:   tx.PillDemoChecking(),
		Status:  "working",
		Persist: true,
	})
	if stage == "checking" {
		return
	}
	time.AfterFunc(950*time.Millisecond, func() {
		mygo.RunOnMain(func() {
			a.HandleActivity(ActivityEvent{
				ID:               demoID,
				Title:            tx.PillDemoAvailable(),
				Status:           "available",
				ActionLabel:      tx.PillDemoDownload(),
				KeepOpenOnAction: true,
				OnAction:         startDownload,
				Persist:          true,
			})
			if autoAdvance {
				time.AfterFunc(950*time.Millisecond, startDownload)
			}
		})
	})
}

func (a *app) generalNotificationsMainSection(c *ui.Context, p kit.Palette, card ui.Color) {
	tx := a.tx(c)
	n := &a.prefs.Notifications
	commitNotif := a.notificationPreferencesChanged
	kit.SettingsHeading(c, p, tx.CatNotifications())
	kit.SettingsCard(c, card, func() {
		systemDetail := ""
		if runtime.GOOS == "darwin" {
			if notificationPermissionMissing(a.subsystems.notices.permission) {
				systemDetail = tx.NotifSystemNeedsPermission()
			} else if a.subsystems.notices.permission != "" || a.subsystems.notices.permissionErr != nil {
				systemDetail = notifPermissionText(tx, a.subsystems.notices.permission, a.subsystems.notices.permissionErr)
			}
		}
		kit.SettingsRow(c, p, tx.NotifShowSystem(), systemDetail, func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Shrink(0).Children(func() {
				if runtime.GOOS == "darwin" && notificationPermissionMissing(a.subsystems.notices.permission) {
					kit.SettingsButton(c, "notif-permission", p, notificationPermissionActionLabel(tx, a.subsystems.notices.permission)).
						OnClick(func() { a.runNotificationPermissionAction(c) })
				}
				kit.SettingsSwitch(c.Key("notif-system"), &n.System).Label(tx.NotifShowSystem()).OnChange(commitNotif)
			})
		})
		if runtime.GOOS == "darwin" {
			kit.SettingsRule(c, p)
			kit.SettingsRow(c, p, tx.NotifPlaySounds(), "", func() {
				kit.SettingsSwitch(c.Key("notif-sounds"), &n.Sounds).Label(tx.NotifPlaySounds()).OnChange(commitNotif)
			})
		}
		kit.SettingsRule(c, p)
		posSummary := notificationPositionLabel(tx, n.Position)
		if !n.Tabs {
			posSummary = tx.MotionOff()
		}
		kit.SettingsDrillRow(c, "general-notif-triggers-row", p, tx.GeneralNotifTriggersTitle(), tx.GeneralNotifTriggersHint(), posSummary, func() {
			a.settings.navigateSubpage("notifications")
		})
	})
	if a.subsystems.notices.problem != "" {
		ui.Text(c, pathfmt.ShortenHomeInText(a.subsystems.notices.problem)).FontSize(11.5).TextColor(p.Danger).Padding(6, 2, 0, 2).Selectable()
	}
}

func (a *app) notificationStatusSubpage(c *ui.Context, p kit.Palette, card ui.Color, statusName string) {
	tx := a.tx(c)
	n := &a.prefs.Notifications
	status := n.Status(statusName)
	if status == nil {
		return
	}
	commitNotif := a.notificationPreferencesChanged
	toggle := func(key, title, detail string, value *bool, disabled bool) {
		kit.SettingsRow(c, p, title, detail, func() {
			kit.SettingsSwitch(c.Key(key), value).Label(title).Disabled(disabled).OnChange(commitNotif)
		})
	}
	detail := notifStatusDesc(tx, statusName)
	kit.SettingsCard(c, card, func() {
		toggle("status-enable", tx.NotifEnableStatus(), detail, &status.Enabled, false)
		kit.SettingsRule(c, p)
		tabsDetail := ""
		if !n.Tabs {
			tabsDetail = tx.NotifChannelNeedsInApp()
		}
		toggle("status-tabs", tx.NotifShowInTabs(), tabsDetail, &status.Tabs, !status.Enabled || !n.Tabs)
		kit.SettingsRule(c, p)
		systemDetail := ""
		switch {
		case !n.System:
			systemDetail = tx.NotifChannelNeedsSystem()
		case notificationPermissionMissing(a.subsystems.notices.permission):
			systemDetail = tx.NotifSystemNeedsPermission()
		}
		toggle("status-system", tx.NotifShowSystem(), systemDetail, &status.System, !status.Enabled || !n.System)
		if runtime.GOOS == "darwin" {
			kit.SettingsRule(c, p)
			dockDetail := ""
			if !n.Dock {
				dockDetail = tx.NotifChannelNeedsDock()
			}
			toggle("status-dock", tx.NotifBadgeDock(), dockDetail, &status.Dock, !status.Enabled || !n.Dock)
		}
	})
	if runtime.GOOS == "darwin" {
		kit.SettingsCardGap(c)
		kit.SettingsCard(c, card, func() {
			soundDetail := ""
			switch {
			case !status.Enabled:
				soundDetail = tx.NotifSoundNeedsStatus()
			case !n.Sounds:
				soundDetail = tx.NotifSoundNeedsMaster()
			}
			kit.SettingsRow(c, p, tx.NotifPlaySound(), soundDetail, func() {
				kit.SettingsSwitch(c.Key("status-sound"), &status.Sound).
					Label(tx.NotifPlaySound()).
					Disabled(!status.Enabled || !n.Sounds).
					OnChange(func() {
						commitNotif()
						if status.Enabled && n.Sounds && status.Sound {
							a.previewNotificationSoundWith(c, n, status.SoundName)
						}
					})
			})
			kit.SettingsRule(c, p)
			soundControlsEnabled := n.SoundEnabled(status)
			kit.SettingsRow(c, p, tx.NotifSound(), tx.NotifSoundDesc(), func() {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
					kit.SettingsSelect(c.Key("notif-sound-select"), &status.SoundName, notificationSoundOptions(tx)).
						Label(tx.NotifSound()).
						MinWidth(130).
						Disabled(!soundControlsEnabled).
						OnChange(func() {
							commitNotif()
							a.previewNotificationSoundWith(c, n, status.SoundName)
						})
					kit.SettingsIconButton(c, "preview-sound", p, tx.NotifSoundPlay(), kit.PlayIcon).
						Tooltip(tx.NotifSoundPlay()).
						Disabled(!soundControlsEnabled).
						OnClick(func() { a.previewNotificationSoundWith(c, n, status.SoundName) })
				})
			})
		})
	}
}

func (a *app) generalNotificationsSubpage(c *ui.Context, p kit.Palette, card ui.Color) {
	tx := a.tx(c)
	t := c.Theme()
	_, _, _, _, _, trackColor, segmentColor, _ := kit.SettingsSurfacesFor(t)
	n := &a.prefs.Notifications
	commitNotif := a.notificationPreferencesChanged

	// Card 1: In-app notification area (6-position screen grid), channels & system permission.
	kit.SettingsHeading(c, p, tx.NotifInAppHeading(), true)
	kit.SettingsCard(c, card, func() {
		posLabel := notificationPositionLabel(tx, n.Position)
		positionDetail := tx.NotifDisplayedAt(posLabel)
		if !n.Tabs {
			positionDetail = tx.NotifChannelNeedsInApp()
		}
		kit.SettingsRow(c, p, tx.NotifPosition(), positionDetail, func() {
			gridW, gridH, cellW, cellH, cellR := float32(118), float32(74), float32(31), float32(18), float32(4)
			if kit.UsesTouchControls(c) {
				gridW, gridH, cellW, cellH, cellR = 160, 88, 44, 32, 6
			}
			ui.Column(c).Width(gridW).Height(gridH).Padding(6).Radius(10).Background(trackColor).Border(1, t.Text.Alpha(.14)).Justify(ui.SpaceBetween).Children(func() {
				for row := 0; row < 2; row++ {
					ui.Row(c).Gap(6).Children(func() {
						for col := 0; col < 3; col++ {
							i := row*3 + col
							label := notificationPositionLabel(tx, i)
							b := ui.ButtonBase(c.Key("notif-pos-" + string(rune('0'+i)))).Label(label).Width(cellW).Height(cellH).Radius(cellR).Center().Disabled(!n.Tabs)
							if i == n.Position {
								b.Background(p.Accent).Border(1, p.Accent)
								b.Children(func() { kit.CheckIcon.StandardView(c, p.AccentOnSolid) })
							} else {
								cellBg := segmentColor
								if b.Pressed() {
									cellBg = cellBg.Mix(t.Text, .14)
								} else if kit.TouchHover(c, b) {
									cellBg = cellBg.Mix(t.Text, .08)
								}
								b.Background(cellBg).Border(1, t.Text.Alpha(.12))
							}
							kit.ApplyTouchPressScale(c, b, 0.92, a.agentMotionDisabled(c))
							b.OnClick(func() {
								a.touchHapticSelection(c)
								n.Position = i
								commitNotif()
								a.subsystems.notices.mu.Lock()
								a.subsystems.notices.previewPos = i
								a.subsystems.notices.instanceSeq++
								a.subsystems.notices.expanded = false
								a.subsystems.notices.toast = &ActivityEvent{ID: "notif-pos-preview", Title: tx.NotifPreviewTitle(), Body: label, Status: "info"}
								a.subsystems.notices.shownAt = time.Time{}
								a.subsystems.notices.pendingReveal = true
								a.subsystems.notices.until = time.Now().Add(4 * time.Second)
								a.subsystems.notices.mu.Unlock()
								a.refreshMain()
							})
						}
					})
				}
			})
		})
		kit.SettingsRule(c, p)
		kit.SettingsRow(c, p, tx.NotifShowInTabs(), "", func() {
			kit.SettingsSwitch(c.Key("notif-tabs"), &n.Tabs).Label(tx.NotifShowInTabs()).OnChange(commitNotif)
		})
		if runtime.GOOS == "darwin" {
			kit.SettingsRule(c, p)
			kit.SettingsRow(c, p, tx.NotifBadgeDock(), "", func() {
				kit.SettingsSwitch(c.Key("notif-dock"), &n.Dock).Label(tx.NotifBadgeDock()).OnChange(commitNotif)
			})
			kit.SettingsRule(c, p)
			kit.SettingsRow(c, p, tx.NotifSystemPermission(), notifPermissionText(tx, a.subsystems.notices.permission, a.subsystems.notices.permissionErr), func() {
				kit.SettingsButton(c, "notif-permission-sub", p, notificationPermissionActionLabel(tx, a.subsystems.notices.permission)).
					OnClick(func() { a.runNotificationPermissionAction(c) })
			})
		}
	})

	// Card 2: Sound master toggle, volume & cue audition library (macOS).
	if runtime.GOOS == "darwin" {
		kit.SettingsHeading(c, p, tx.NotifSound())
		kit.SettingsCard(c, card, func() {
			kit.SettingsRow(c, p, tx.NotifPlaySounds(), "", func() {
				kit.SettingsSwitch(c.Key("notif-sounds-sub"), &n.Sounds).Label(tx.NotifPlaySounds()).OnChange(commitNotif)
			})
			kit.SettingsRule(c, p)
			volume := max(0.0, min(1.0, n.Volume))
			volumeDetail := fmt.Sprintf("%d%%", int(volume*100+0.5))
			speakerColor := p.Text
			if !n.Sounds {
				speakerColor = p.Muted.Alpha(.45)
			}
			kit.SettingsRow(c, p, tx.NotifSoundVolume(), volumeDetail, func() {
				ui.Row(c).Gap(8).AlignItems(ui.Center).Shrink(0).Children(func() {
					kit.SpeakerQuietIcon.StandardView(c, speakerColor)
					ui.Slider(c.Key("notif-volume"), &n.Volume, 0, 1).
						Width(160).
						Label(tx.NotifSoundVolume()).
						Disabled(!n.Sounds).
						OnChange(commitNotif)
					kit.SpeakerLoudIcon.StandardView(c, speakerColor)
					kit.SettingsIconButton(c, "preview-volume-sound", p, tx.NotifSoundVolumePlay(), kit.PlayIcon).
						Tooltip(tx.NotifSoundVolumePlay()).
						Disabled(!n.Sounds).
						OnClick(func() { a.previewNotificationSoundWith(c, n, "Attention") })
				})
			})
			kit.SettingsRule(c, p)
			libraryDetail := tx.NotifSoundLibraryDesc()
			if !n.Sounds {
				libraryDetail = tx.NotifSoundLibraryNeedsMaster()
			}
			ui.Column(c).Padding(9, 0).Gap(8).Children(func() {
				ui.Column(c).Gap(2).Children(func() {
					ui.Text(c, tx.NotifSoundLibrary()).FontSize(13).TextColor(p.Text)
					ui.Text(c, libraryDetail).FontSize(11.5).TextColor(p.Muted)
				})
				options := notificationSoundOptions(tx)
				for start := 0; start < len(options); start += 4 {
					end := min(start+4, len(options))
					ui.Row(c.Key(fmt.Sprintf("notif-sound-library-row-%d", start))).FillWidth().Wrap().Gap(6).Children(func() {
						for _, option := range options[start:end] {
							preview := notificationSoundPreviewButton(c, p,
								"notif-sound-library-"+option.Value,
								option.Label,
								tx.NotifSoundPreviewName(option.Label),
								!n.Sounds,
							)
							preview.OnClick(func() { a.previewNotificationSoundWith(c, n, option.Value) })
						}
					})
				}
			})
		})
	}

	// Card 3: Statuses (drill down into per-status channel & sound config), Terminal & Tailscale triggers.
	a.generalNotificationsAdvancedSectionWithFirst(c, p, card, false)
	if a.subsystems.notices.problem != "" {
		ui.Text(c, pathfmt.ShortenHomeInText(a.subsystems.notices.problem)).FontSize(11.5).TextColor(p.Danger).Padding(6, 2, 0, 2).Selectable()
	}
}

func (a *app) generalNotificationsAdvancedSectionWithFirst(c *ui.Context, p kit.Palette, card ui.Color, first bool) {
	tx := a.tx(c)
	prefs := &a.prefs
	n := &prefs.Notifications
	commitNotif := func() {
		a.notificationPreferencesChanged()
	}
	kit.SettingsHeading(c, p, tx.NotifStatusSectionTitle(), first)
	kit.SettingsCard(c, card, func() {
		for i, name := range []string{"working", "blocked", "error", "done"} {
			if i > 0 {
				kit.SettingsRule(c, p)
			}
			q := n.Status(name)
			summary := notificationStatusSummary(tx, *n, q)
			title := notifStatusTitle(tx, name)
			statusName := name
			kit.SettingsDisclosureCustomRow(c, "notification-status-"+statusName, p, title, func() {
				a.settings.navigateSubpage(statusName)
			}, func() {
				notificationStatusGlyph(c, p, statusName)
				ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
					ui.Text(c, title).FontSize(13).TextColor(p.Text)
					if len(summary) > 0 {
						ui.Text(c, strings.Join(summary, ", ")).FontSize(11.5).TextColor(p.Muted)
					}
				})
			})
		}
		kit.SettingsRule(c, p)
		terminalDetail := tx.NotifTerminalDesc()
		if !n.Done.Enabled {
			terminalDetail = tx.NotifTerminalNeedsDone()
		}
		kit.SettingsRow(c, p, tx.NotifTerminal(), terminalDetail, func() {
			kit.SettingsSwitch(c.Key("notif-terminal"), &n.Terminal).Label(tx.NotifTerminal()).Disabled(!n.Done.Enabled).OnChange(commitNotif)
		})
		kit.SettingsRule(c, p)
		tsEnabled := n.TailscaleSignIn || n.TailscaleApproval || n.TailscaleFailures
		tsDisabled := !n.Blocked.Enabled && !n.Error.Enabled
		tsDetail := tx.NotifTailscaleAlertsDesc()
		if tsDisabled {
			tsDetail = tx.NotifTailscaleUsesStatuses()
		}
		kit.SettingsRow(c, p, tx.NotifTailscaleAlerts(), tsDetail, func() {
			kit.SettingsSwitchKeyed(c.Key("notif-ts-alerts"), &tsEnabled).
				Label(tx.NotifTailscaleAlerts()).
				Disabled(tsDisabled).
				OnChange(func() {
					n.TailscaleSignIn = tsEnabled
					n.TailscaleApproval = tsEnabled
					n.TailscaleFailures = tsEnabled
					commitNotif()
				})
		})
	})
}

func notificationPermissionActionLabel(tx locales.Messages, state string) string {
	switch state {
	case "not-determined":
		return tx.NotifAllow()
	case "denied":
		return tx.NotifOpenSettings()
	default:
		return tx.NotifCheck()
	}
}

// runNotificationPermissionAction prompts only after the user asks for it.
// Querying the current state stays passive.
func (a *app) runNotificationPermissionAction(c *ui.Context) {
	svc, err := a.notificationService()
	if err != nil {
		c.Toast(err.Error())
		return
	}
	tx := a.tx(c)
	testTitle := tx.NotifTestTitle()
	testBody := tx.NotifTestBody()
	state := a.subsystems.notices.permission
	go func() {
		next := state
		var err error
		var notifyErr error
		switch state {
		case "not-determined":
			next, err = svc.RequestAuthorization(context.Background())
		case "denied":
			err = svc.OpenSettings(context.Background())
		default:
			next, err = svc.Authorization(context.Background())
			if err == nil && next == "authorized" {
				notifyErr = a.sendSystemNotification(mygo.NotificationOptions{
					Title:  testTitle,
					Body:   testBody,
					Silent: true,
				})
			}
		}
		a.runNoticesOnMain(func() {
			if err != nil {
				a.subsystems.notices.permission = ""
				a.subsystems.notices.permissionErr = err
				a.subsystems.notices.problem = ""
			} else {
				if next != "" {
					a.subsystems.notices.permission = next
				}
				a.subsystems.notices.permissionErr = nil
				if notifyErr != nil {
					if notificationPermissionDenied(notifyErr) {
						a.subsystems.notices.permission = "denied"
						a.subsystems.notices.problem = ""
					} else {
						a.subsystems.notices.problem = notifyErr.Error()
					}
				} else {
					a.subsystems.notices.problem = ""
				}
			}
			if a.winLifecycle.settingsWin != nil {
				a.winLifecycle.settingsWin.Invalidate()
			}
		})
	}()
}

// refreshNotificationPermission reads system authorization once when settings opens.
func (a *app) refreshNotificationPermission() {
	if runtime.GOOS != "darwin" {
		return
	}
	svc, err := a.notificationService()
	if err != nil {
		a.subsystems.notices.permission = ""
		a.subsystems.notices.permissionErr = err
		return
	}
	go func() {
		state, err := svc.Authorization(context.Background())
		mygo.RunOnMain(func() {
			if err != nil {
				a.subsystems.notices.permission = ""
				a.subsystems.notices.permissionErr = err
			} else {
				a.subsystems.notices.permission = state
				a.subsystems.notices.permissionErr = nil
			}
			if a.winLifecycle.settingsWin != nil {
				a.winLifecycle.settingsWin.Invalidate()
			}
		})
	}()
}

func (a *app) notificationPreferencesChanged() {
	a.preferencesChanged()
	p := a.prefs.Notifications
	a.subsystems.notices.mu.Lock()
	for id, e := range a.subsystems.notices.events {
		s, _ := p.ActivityPolicy(e.Status, e.Progress != nil)
		if s == nil || !s.Enabled {
			delete(a.subsystems.notices.events, id)
			delete(a.subsystems.notices.eventUntil, id)
		}
	}
	if a.subsystems.notices.toast != nil {
		s, _ := p.ActivityPolicy(a.subsystems.notices.toast.Status, a.subsystems.notices.toast.Progress != nil)
		if s == nil || !s.Enabled || !p.Tabs || !s.Tabs {
			a.subsystems.notices.toast = nil
			a.subsystems.notices.previewPos = -1
			a.subsystems.notices.expanded = false
			a.subsystems.notices.pendingReveal = false
			a.subsystems.notices.shownAt = time.Time{}
		}
	}
	count := a.notificationDockCountLocked()
	a.subsystems.notices.mu.Unlock()
	if a.win == nil {
		return
	}
	mygo.App.SetBadgeCount(count)
	a.refreshMain()
}
