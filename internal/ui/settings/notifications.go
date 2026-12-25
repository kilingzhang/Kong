package settings

import (
	"fmt"
	"runtime"
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/client/prefs"
	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
	"kong/locales"
)

// NotificationPositionLabel formats the display label for the 6-position notification grid index.
func NotificationPositionLabel(tx locales.Messages, index int) string {
	switch max(0, min(5, index)) {
	case 0:
		return tx.NotifPosTopLeft()
	case 1:
		return tx.NotifPosTopCenter()
	case 2:
		return tx.NotifPosTopRight()
	case 3:
		return tx.NotifPosBottomLeft()
	case 4:
		return tx.NotifPosBottomCenter()
	default:
		return tx.NotifPosBottomRight()
	}
}

func notifStatusTitle(tx locales.Messages, name string) string {
	switch name {
	case "working":
		return tx.NotifStatusWorking()
	case "blocked":
		return tx.NotifStatusBlocked()
	case "error":
		return tx.NotifStatusError()
	case "done":
		return tx.NotifStatusDone()
	default:
		return name
	}
}

func notifStatusDesc(tx locales.Messages, name string) string {
	switch name {
	case "working":
		return tx.NotifStatusWorkingDesc()
	case "blocked":
		return tx.NotifStatusBlockedDesc()
	case "error":
		return tx.NotifStatusErrorDesc()
	case "done":
		return tx.NotifStatusDoneDesc()
	default:
		return ""
	}
}

func notifPermissionText(tx locales.Messages, state string, err error) string {
	if err != nil {
		return tx.NotifPermCheckError(err.Error())
	}
	switch state {
	case "authorized":
		return tx.NotifPermAuthorized()
	case "denied":
		return tx.NotifPermDenied()
	case "not-determined":
		return tx.NotifPermNotDetermined()
	case "unknown":
		return tx.NotifPermUnknown()
	case "":
		return tx.NotifPermUnchecked()
	default:
		return state
	}
}

func notificationPermissionMissing(state string) bool {
	return state == "denied" || state == "not-determined"
}

func notificationSoundOptions(tx locales.Messages) []kit.SelectOption {
	return []kit.SelectOption{
		{Value: "Attention", Label: tx.NotifSoundAttention()},
		{Value: "Warning", Label: tx.NotifSoundWarning()},
		{Value: "Error", Label: tx.NotifSoundError()},
		{Value: "Success", Label: tx.NotifSoundSuccess()},
		{Value: "Ready", Label: tx.NotifSoundReady()},
		{Value: "Loading", Label: tx.NotifSoundLoading()},
		{Value: "Tap", Label: tx.NotifSoundTap()},
	}
}

func notificationSoundLabel(tx locales.Messages, name string) string {
	for _, option := range notificationSoundOptions(tx) {
		if option.Value == name {
			return option.Label
		}
	}
	if name == "" {
		return tx.NotifSoundAttention()
	}
	return name
}

func notificationStatusSummary(tx locales.Messages, n prefs.NotificationPreferences, s *prefs.StatusNotificationPreferences) []string {
	if s == nil || !s.Enabled {
		return nil
	}
	var summary []string
	if n.Tabs && s.Tabs {
		summary = append(summary, tx.NotifSummaryTabs())
	}
	if n.System && s.System {
		summary = append(summary, tx.NotifSummaryNotifications())
	}
	if runtime.GOOS == "darwin" && n.Dock && s.Dock {
		summary = append(summary, tx.NotifSummaryDockBadge())
	}
	if prefs.NotificationSoundsSupported() && n.SoundEnabled(s) {
		summary = append(summary, tx.NotifSummarySound(notificationSoundLabel(tx, s.SoundName)))
	}
	return summary
}

func notificationSoundPreviewButton(c *ui.Context, p kit.Palette, key, label, accessibility string, disabled bool) ui.Element {
	t := c.Theme()
	_, _, _, _, _, _, segmentColor, _ := kit.SettingsSurfacesFor(t)
	foreground := p.Text
	if disabled {
		foreground = p.Muted.Alpha(.45)
	}
	touch := kit.UsesTouchControls(c)
	h := kit.WorkspaceControlSize(c, 26)
	r := float32(7)
	if touch {
		h = 34
		r = 9
	}
	b := ui.ButtonBase(c.Key(key)).Label(accessibility).Height(h).Padding(0, 11).Radius(r).
		Gap(6).Center().Shrink(0).Disabled(disabled)
	if touch {
		bg := t.Text.Alpha(.06)
		if t.Dark {
			bg = t.Text.Alpha(.09)
		}
		if b.Pressed() {
			bg = p.Pressed
		} else if kit.TouchHover(c, b) {
			bg = p.Hover
		}
		b.Background(bg)
	} else {
		b.Background(kit.SettingsButtonFill(t, segmentColor, kit.TouchHover(c, b), b.Pressed())).Border(1, t.Text.Alpha(.12))
	}
	kit.ApplyTouchPressScale(c, b, 0.95, c.Preferences().ReduceMotion)
	if b.Clicked() {
		kit.PlayTouchHapticSelection(c)
	}
	b.Children(func() {
		kit.PlayIcon.StandardView(c, foreground)
		ui.Text(c, label).FontSize(kit.FontBody).SingleLine().TextColor(foreground)
	})
	return b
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

func (s *Controller) generalNotificationsMainSection(c *ui.Context, p kit.Palette, card ui.Color) {
	tx := s.host.Tx(c)
	n := &s.host.Prefs().Notifications
	commitNotif := s.host.NotificationPreferencesChanged
	perm, problem, permErr := s.host.NotificationPermission()

	kit.SettingsHeading(c, p, tx.CatNotifications())
	kit.SettingsCard(c, card, func() {
		systemDetail := ""
		if runtime.GOOS == "darwin" {
			if notificationPermissionMissing(perm) {
				systemDetail = tx.NotifSystemNeedsPermission()
			} else if perm != "" || permErr != nil {
				systemDetail = notifPermissionText(tx, perm, permErr)
			}
		}
		kit.SettingsRow(c, p, tx.NotifShowSystem(), systemDetail, func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Shrink(0).Children(func() {
				if runtime.GOOS == "darwin" && notificationPermissionMissing(perm) {
					kit.SettingsButton(c, "notif-permission", p, notificationPermissionActionLabel(tx, perm)).
						OnClick(func() { s.host.RunNotificationPermissionAction(c) })
				}
				kit.SettingsSwitch(c.Key("notif-system"), &n.System).Label(tx.NotifShowSystem()).OnChange(commitNotif)
			})
		})
		if prefs.NotificationSoundsSupported() {
			kit.SettingsRule(c, p)
			kit.SettingsRow(c, p, tx.NotifPlaySounds(), "", func() {
				kit.SettingsSwitch(c.Key("notif-sounds"), &n.Sounds).Label(tx.NotifPlaySounds()).OnChange(commitNotif)
			})
		}
		kit.SettingsRule(c, p)
		posSummary := NotificationPositionLabel(tx, n.Position)
		switch {
		case !n.Tabs:
			posSummary = tx.MotionOff()
		case kit.IsPhoneWorkspace(c):
			posSummary = ""
		}
		kit.SettingsDrillRow(c, "general-notif-triggers-row", p, tx.GeneralNotifTriggersTitle(), tx.GeneralNotifTriggersHint(), posSummary, func() {
			s.NavigateSubpage("notifications")
		})
	})
	if problem != "" {
		ui.Text(c, pathfmt.ShortenHomeInText(problem)).FontSize(kit.FontLabel).TextColor(p.Danger).Padding(6, 2, 0, 2).Selectable()
	}
}

func (s *Controller) notificationStatusSubpage(c *ui.Context, p kit.Palette, card ui.Color, statusName string) {
	tx := s.host.Tx(c)
	n := &s.host.Prefs().Notifications
	status := n.Status(statusName)
	if status == nil {
		return
	}
	perm, _, _ := s.host.NotificationPermission()
	commitNotif := s.host.NotificationPreferencesChanged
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
		case notificationPermissionMissing(perm):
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
	if prefs.NotificationSoundsSupported() {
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
							s.host.PreviewNotificationSound(c, n, status.SoundName)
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
							s.host.PreviewNotificationSound(c, n, status.SoundName)
						})
					kit.SettingsIconButton(c, "preview-sound", p, tx.NotifSoundPlay(), kit.PlayIcon).
						Tooltip(tx.NotifSoundPlay()).
						Disabled(!soundControlsEnabled).
						OnClick(func() { s.host.PreviewNotificationSound(c, n, status.SoundName) })
				})
			})
		})
	}
}

func (s *Controller) generalNotificationsSubpage(c *ui.Context, p kit.Palette, card ui.Color) {
	tx := s.host.Tx(c)
	t := c.Theme()
	_, _, _, _, _, trackColor, segmentColor, _ := kit.SettingsSurfacesFor(t)
	n := &s.host.Prefs().Notifications
	commitNotif := s.host.NotificationPreferencesChanged
	perm, problem, permErr := s.host.NotificationPermission()

	kit.SettingsHeading(c, p, tx.NotifInAppHeading(), true)
	kit.SettingsCard(c, card, func() {
		// On a phone they always stand below the top bar.
		if !kit.IsPhoneWorkspace(c) {
			posLabel := NotificationPositionLabel(tx, n.Position)
			positionDetail := tx.NotifDisplayedAt(posLabel)
			if !n.Tabs {
				positionDetail = tx.NotifChannelNeedsInApp()
			}
			kit.SettingsRow(c, p, tx.NotifPosition(), positionDetail, func() {
				touch := kit.UsesTouchControls(c)
				gridW, gridH, cellW, cellH, cellR := float32(118), float32(74), float32(31), float32(18), float32(4)
				if touch {
					gridW, gridH, cellW, cellH, cellR = 160, 88, 44, 32, 7
				}
				gridBox := ui.Column(c).Width(gridW).Height(gridH).Padding(6).Radius(10).Background(trackColor).Justify(ui.SpaceBetween)
				if !touch {
					gridBox.Border(1, t.Text.Alpha(.14))
				}
				gridBox.Children(func() {
					for row := 0; row < 2; row++ {
						ui.Row(c).Gap(6).Children(func() {
							for col := 0; col < 3; col++ {
								i := row*3 + col
								label := NotificationPositionLabel(tx, i)
								b := ui.ButtonBase(c.Key("notif-pos-" + string(rune('0'+i)))).Label(label).Width(cellW).Height(cellH).Radius(cellR).Center().Disabled(!n.Tabs)
								if i == n.Position {
									b.Background(p.Accent)
									b.Children(func() { kit.CheckIcon.StandardView(c, p.AccentOnSolid) })
								} else {
									cellBg := segmentColor
									if b.Pressed() {
										cellBg = cellBg.Mix(t.Text, .14)
									} else if kit.TouchHover(c, b) {
										cellBg = cellBg.Mix(t.Text, .08)
									}
									b.Background(cellBg)
									if !touch {
										b.Border(1, t.Text.Alpha(.12))
									}
								}
								kit.ApplyTouchPressScale(c, b, 0.92, s.host.MotionDisabled(c))
								b.OnClick(func() {
									s.host.TouchHapticSelection(c)
									n.Position = i
									commitNotif()
									s.host.SetNotificationPositionPreview(i, tx.NotifPreviewTitle(), label)
								})
							}
						})
					}
				})
			})
			kit.SettingsRule(c, p)
		}
		kit.SettingsRow(c, p, tx.NotifShowInTabs(), "", func() {
			kit.SettingsSwitch(c.Key("notif-tabs"), &n.Tabs).Label(tx.NotifShowInTabs()).OnChange(commitNotif)
		})
		if runtime.GOOS == "darwin" {
			kit.SettingsRule(c, p)
			kit.SettingsRow(c, p, tx.NotifBadgeDock(), "", func() {
				kit.SettingsSwitch(c.Key("notif-dock"), &n.Dock).Label(tx.NotifBadgeDock()).OnChange(commitNotif)
			})
			kit.SettingsRule(c, p)
			kit.SettingsRow(c, p, tx.NotifSystemPermission(), notifPermissionText(tx, perm, permErr), func() {
				kit.SettingsButton(c, "notif-permission-sub", p, notificationPermissionActionLabel(tx, perm)).
					OnClick(func() { s.host.RunNotificationPermissionAction(c) })
			})
		}
	})

	if prefs.NotificationSoundsSupported() {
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
					kit.KeepSidewaysDrag(ui.Slider(c.Key("notif-volume"), &n.Volume, 0, 1)).
						Width(160).
						Label(tx.NotifSoundVolume()).
						Disabled(!n.Sounds).
						OnChange(commitNotif)
					kit.SpeakerLoudIcon.StandardView(c, speakerColor)
					kit.SettingsIconButton(c, "preview-volume-sound", p, tx.NotifSoundVolumePlay(), kit.PlayIcon).
						Tooltip(tx.NotifSoundVolumePlay()).
						Disabled(!n.Sounds).
						OnClick(func() { s.host.PreviewNotificationSound(c, n, "Attention") })
				})
			})
			kit.SettingsRule(c, p)
			libraryDetail := tx.NotifSoundLibraryDesc()
			if !n.Sounds {
				libraryDetail = tx.NotifSoundLibraryNeedsMaster()
			}
			ui.Column(c).Padding(9, 0).Gap(8).Children(func() {
				ui.Column(c).Gap(2).Children(func() {
					ui.Text(c, tx.NotifSoundLibrary()).FontSize(kit.FontBody).TextColor(p.Text)
					ui.Text(c, libraryDetail).FontSize(kit.FontLabel).TextColor(p.Muted)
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
							preview.OnClick(func() { s.host.PreviewNotificationSound(c, n, option.Value) })
						}
					})
				}
			})
		})
	}

	s.generalNotificationsAdvancedSectionWithFirst(c, p, card, false)
	if problem != "" {
		ui.Text(c, pathfmt.ShortenHomeInText(problem)).FontSize(kit.FontLabel).TextColor(p.Danger).Padding(6, 2, 0, 2).Selectable()
	}
}

func (s *Controller) generalNotificationsAdvancedSectionWithFirst(c *ui.Context, p kit.Palette, card ui.Color, first bool) {
	tx := s.host.Tx(c)
	n := &s.host.Prefs().Notifications
	commitNotif := s.host.NotificationPreferencesChanged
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
				s.NavigateSubpage(statusName)
			}, func() {
				s.host.RenderNotificationStatusGlyph(c, p, statusName)
				ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
					ui.Text(c, title).FontSize(kit.FontBody).TextColor(p.Text)
					if len(summary) > 0 {
						ui.Text(c, strings.Join(summary, ", ")).FontSize(kit.FontLabel).TextColor(p.Muted)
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
