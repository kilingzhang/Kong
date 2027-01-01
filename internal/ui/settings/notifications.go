package settings

import (
	"fmt"
	"runtime"
	"slices"
	"strings"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/client/prefs"
	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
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

// notificationSwitch is one of the preferences for notices, which off holds
// back while something else must be on first.
func (s *page) notificationSwitch(key, title string, value *bool, off func() bool) ui.Element {
	return kit.SettingsSwitch(live.Field(func() *bool { return value })).Key(key).Label(title).
		Disabled(live.Of(off)).OnChange(s.host.NotificationPreferencesChanged)
}

func never() bool { return false }

// notificationPermissionState is what the system allows Kong.
func (s *page) notificationPermissionState() string {
	state, _, _ := s.host.NotificationPermission()
	return state
}

func (s *page) notificationPermissionButton(p kit.Palette, key string) {
	tx := s.host.Tx()
	kit.SettingsButton(key, p, func() string { return notificationPermissionActionLabel(tx, s.notificationPermissionState()) }).
		OnClick(s.host.RunNotificationPermissionAction)
}

func (s *page) notificationProblem(p kit.Palette) {
	problem := live.Of(func() string { _, problem, _ := s.host.NotificationPermission(); return problem })
	ui.Show(func() bool { return problem() != "" }, func() {
		ui.Text(func() string { return pathfmt.ShortenHomeInText(problem()) }).
			Style(style.FontSize(kit.FontLabel), style.TextColor(p.Danger), style.Padding(6, 2, 0, 2)).Selectable()
	})
}

func (s *page) generalNotificationsMainSection(p kit.Palette, card style.Color) {
	tx := s.host.Tx()
	n := &s.host.Prefs().Notifications
	onMac := runtime.GOOS == "darwin"

	kit.SettingsHeading(p, tx.CatNotifications())
	kit.SettingsCard(card, func() {
		kit.SettingsRow(p, tx.NotifShowSystem(), func() string {
			state, _, err := s.host.NotificationPermission()
			switch {
			case !onMac || state == "" && err == nil:
				return ""
			case notificationPermissionMissing(state):
				return tx.NotifSystemNeedsPermission()
			default:
				return notifPermissionText(tx, state, err)
			}
		}, func() {
			ui.Row().Style(style.Gap(8), style.NoShrink(true)).Children(func() {
				live.Show(func() bool { return onMac && notificationPermissionMissing(s.notificationPermissionState()) }, func() {
					s.notificationPermissionButton(p, "notif-permission")
				})
				s.notificationSwitch("notif-system", tx.NotifShowSystem(), &n.System, never)
			})
		})
		if prefs.NotificationSoundsSupported() {
			kit.SettingsRule(p)
			kit.SettingsRow(p, tx.NotifPlaySounds(), "", func() { s.notificationSwitch("notif-sounds", tx.NotifPlaySounds(), &n.Sounds, never) })
		}
		kit.SettingsRule(p)
		phone := kit.IsPhoneWorkspace()
		kit.SettingsDrillRow("general-notif-triggers-row", p, tx.GeneralNotifTriggersTitle(), tx.GeneralNotifTriggersHint(), func() string {
			switch {
			case !n.Tabs:
				return tx.MotionOff()
			case phone:
				return ""
			}
			return NotificationPositionLabel(tx, n.Position)
		}, func() { s.NavigateSubpage("notifications") })
	})
	s.notificationProblem(p)
}

// notificationStatusSubpage is where one state of a chat may tell the user.
func (s *page) notificationStatusSubpage(p kit.Palette, card style.Color, name string) {
	tx := s.host.Tx()
	n := &s.host.Prefs().Notifications
	status := n.Status(name)
	if status == nil {
		return
	}
	// channel is one way of telling, which all has to be on for as well.
	channel := func(key, title string, value, all *bool, needs func() string) {
		kit.SettingsRule(p)
		kit.SettingsRow(p, title, needs, func() {
			s.notificationSwitch(key, title, value, func() bool { return !status.Enabled || !*all })
		})
	}
	unless := func(on *bool, words string) func() string {
		return func() string {
			if *on {
				return ""
			}
			return words
		}
	}
	kit.SettingsCard(card, func() {
		kit.SettingsRow(p, tx.NotifEnableStatus(), notifStatusDesc(tx, name), func() {
			s.notificationSwitch("status-enable", tx.NotifEnableStatus(), &status.Enabled, never)
		})
		channel("status-tabs", tx.NotifShowInTabs(), &status.Tabs, &n.Tabs, unless(&n.Tabs, tx.NotifChannelNeedsInApp()))
		channel("status-system", tx.NotifShowSystem(), &status.System, &n.System, func() string {
			switch {
			case !n.System:
				return tx.NotifChannelNeedsSystem()
			case notificationPermissionMissing(s.notificationPermissionState()):
				return tx.NotifSystemNeedsPermission()
			}
			return ""
		})
		if runtime.GOOS == "darwin" {
			channel("status-dock", tx.NotifBadgeDock(), &status.Dock, &n.Dock, unless(&n.Dock, tx.NotifChannelNeedsDock()))
		}
	})
	if !prefs.NotificationSoundsSupported() {
		return
	}
	silent := live.Of(func() bool { return !n.SoundEnabled(status) })
	preview := func() { s.host.PreviewNotificationSound(n, status.SoundName) }
	kit.SettingsCardGap()
	kit.SettingsCard(card, func() {
		kit.SettingsRow(p, tx.NotifPlaySound(), func() string {
			switch {
			case !status.Enabled:
				return tx.NotifSoundNeedsStatus()
			case !n.Sounds:
				return tx.NotifSoundNeedsMaster()
			}
			return ""
		}, func() {
			s.notificationSwitch("status-sound", tx.NotifPlaySound(), &status.Sound, func() bool { return !status.Enabled || !n.Sounds }).OnChange(func() {
				if status.Enabled && n.Sounds && status.Sound {
					preview()
				}
			})
		})
		kit.SettingsRule(p)
		kit.SettingsRow(p, tx.NotifSound(), tx.NotifSoundDesc(), func() {
			ui.Row().Style(style.Gap(6), style.NoShrink(true)).Children(func() {
				kit.SettingsSelect(live.Field(func() *string { return &status.SoundName }), func() []kit.SelectOption { return notificationSoundOptions(tx) }).
					Key("notif-sound-select").Label(tx.NotifSound()).Style(style.MinWidth(130)).Disabled(silent).OnChange(func() {
					s.host.NotificationPreferencesChanged()
					preview()
				})
				kit.SettingsIconButton("preview-sound", p, tx.NotifSoundPlay(), kit.PlayIcon).Tooltip(tx.NotifSoundPlay()).Disabled(silent).OnClick(preview)
			})
		})
	})
}

func (s *page) generalNotificationsSubpage(p kit.Palette, card style.Color) {
	tx := s.host.Tx()
	n := &s.host.Prefs().Notifications

	kit.SettingsHeading(p, tx.NotifInAppHeading(), true)
	kit.SettingsCard(card, func() {
		// On a phone they always stand below the top bar.
		if !kit.IsPhoneWorkspace() {
			kit.SettingsRow(p, tx.NotifPosition(), func() string {
				if !n.Tabs {
					return tx.NotifChannelNeedsInApp()
				}
				return tx.NotifDisplayedAt(NotificationPositionLabel(tx, n.Position))
			}, func() { s.notificationPlaces(p) })
			kit.SettingsRule(p)
		}
		kit.SettingsRow(p, tx.NotifShowInTabs(), "", func() { s.notificationSwitch("notif-tabs", tx.NotifShowInTabs(), &n.Tabs, never) })
		if runtime.GOOS == "darwin" {
			kit.SettingsRule(p)
			kit.SettingsRow(p, tx.NotifBadgeDock(), "", func() { s.notificationSwitch("notif-dock", tx.NotifBadgeDock(), &n.Dock, never) })
			kit.SettingsRule(p)
			kit.SettingsRow(p, tx.NotifSystemPermission(), func() string {
				state, _, err := s.host.NotificationPermission()
				return notifPermissionText(tx, state, err)
			}, func() { s.notificationPermissionButton(p, "notif-permission-sub") })
		}
	})
	if prefs.NotificationSoundsSupported() {
		s.notificationSounds(p, card)
	}
	s.notificationStates(p, card)
	s.notificationProblem(p)
}

// notificationPlaces are the six places of the window where a notice may show.
func (s *page) notificationPlaces(p kit.Palette) {
	tx := s.host.Tx()
	n := &s.host.Prefs().Notifications
	_, _, _, _, _, ground, cell, _ := kit.SettingsSurfacesFor(kit.Theme())
	text := style.Palette.Text
	size := style.Of(style.Width(118), style.Height(74))
	cellSize := style.Of(style.Width(31), style.Height(18), style.Radius(4))
	ring := style.Of(style.BorderWidth(1), style.BorderColor(text.Alpha(.14)))
	cellRing := style.Of(style.BorderWidth(1), style.BorderColor(text.Alpha(.12)))
	if kit.UsesTouchControls() {
		size = style.Of(style.Width(160), style.Height(88))
		cellSize = style.Of(style.Width(44), style.Height(32), style.Radius(7))
		ring, cellRing = style.Of(), style.Of()
	}
	ui.Column().Style(size, ring, style.Padding(6), style.Radius(10), style.Background(ground), style.Justify(style.SpaceBetween)).Children(func() {
		for row := range 2 {
			ui.Row().Style(style.Gap(6)).Children(func() {
				for col := range 3 {
					i := row*3 + col
					label := NotificationPositionLabel(tx, i)
					chosen := live.Of(func() bool { return i == n.Position })
					b := ui.ButtonBase().Key(fmt.Sprintf("notif-pos-%d", i)).Label(label).Disabled(live.Of(func() bool { return !n.Tabs })).
						Style(cellSize, cellRing, style.Background(cell),
							kit.Hovered(style.Background(cell.Mix(text, .08))), style.Pressed(style.Background(cell.Mix(text, .14))),
							kit.Holds(chosen, style.Background(p.Accent), style.BorderWidth(0)))
					kit.ApplyTouchPressScale(b, .92, kit.MotionContextDisabled())
					b.Children(func() {
						ui.Show(chosen, func() { kit.CheckIcon.StandardView(p.AccentOnSolid) })
					})
					b.OnClick(func() {
						kit.PlayTouchHapticSelection()
						n.Position = i
						s.host.NotificationPreferencesChanged()
						s.host.SetNotificationPositionPreview(i, tx.NotifPreviewTitle(), label)
					})
				}
			})
		}
	})
}

// notificationSounds is how loud notices are, and what each of them sounds like.
func (s *page) notificationSounds(p kit.Palette, card style.Color) {
	tx := s.host.Tx()
	n := &s.host.Prefs().Notifications
	silent := live.Of(func() bool { return !n.Sounds })

	kit.SettingsHeading(p, tx.NotifSound())
	kit.SettingsCard(card, func() {
		kit.SettingsRow(p, tx.NotifPlaySounds(), "", func() { s.notificationSwitch("notif-sounds-sub", tx.NotifPlaySounds(), &n.Sounds, never) })
		kit.SettingsRule(p)
		kit.SettingsRow(p, tx.NotifSoundVolume(), func() string { return fmt.Sprintf("%.0f%%", max(0, min(1, n.Volume))*100) }, func() {
			ui.Row().Style(style.Gap(8), style.NoShrink(true), style.TextColor(p.Text), style.When(silent, style.TextColor(p.Muted.Alpha(.45)))).Children(func() {
				kit.SpeakerQuietIcon.StandardView(style.Color{})
				ui.Slider(live.Field(func() *float64 { return &n.Volume }), 0, 1).Key("notif-volume").
					Style(style.Width(160)).Label(tx.NotifSoundVolume()).Disabled(silent).OnChange(s.host.NotificationPreferencesChanged)
				kit.SpeakerLoudIcon.StandardView(style.Color{})
				kit.SettingsIconButton("preview-volume-sound", p, tx.NotifSoundVolumePlay(), kit.PlayIcon).Tooltip(tx.NotifSoundVolumePlay()).
					Disabled(silent).OnClick(func() { s.host.PreviewNotificationSound(n, "Attention") })
			})
		})
		kit.SettingsRule(p)
		ui.Column().Style(style.Padding(9, 0), style.Gap(8)).Children(func() {
			ui.Column().Style(style.Gap(2)).Children(func() {
				ui.Text(tx.NotifSoundLibrary()).Style(style.FontSize(kit.FontBody), style.TextColor(p.Text))
				ui.Text(live.Of(func() string {
					if n.Sounds {
						return tx.NotifSoundLibraryDesc()
					}
					return tx.NotifSoundLibraryNeedsMaster()
				})).Style(style.FontSize(kit.FontLabel), style.TextColor(p.Muted))
			})
			for four := range slices.Chunk(notificationSoundOptions(tx), 4) {
				ui.Row().Style(style.Width(style.Fill), style.Wrap(true), style.Gap(6)).Children(func() {
					for _, sound := range four {
						kit.SettingsSymbolButton("notif-sound-library-"+sound.Value, p, kit.PlayIcon, sound.Label, tx.NotifSoundPreviewName(sound.Label)).
							Style(style.When(silent, style.TextColor(p.Muted.Alpha(.45)))).Disabled(silent).
							OnClick(func() { s.host.PreviewNotificationSound(n, sound.Value) })
					}
				})
			}
		})
	})
}

// notificationStates are the states of a chat, each with where it tells.
func (s *page) notificationStates(p kit.Palette, card style.Color) {
	tx := s.host.Tx()
	n := &s.host.Prefs().Notifications
	kit.SettingsHeading(p, tx.NotifStatusSectionTitle())
	kit.SettingsCard(card, func() {
		for _, name := range []string{"working", "blocked", "error", "done"} {
			title := notifStatusTitle(tx, name)
			kit.SettingsDisclosureCustomRow("notification-status-"+name, p, title, func() { s.NavigateSubpage(name) }, func() {
				s.host.RenderNotificationStatusGlyph(p, name)
				ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(2)).Children(func() {
					ui.Text(title).Style(style.FontSize(kit.FontBody), style.TextColor(p.Text))
					kit.SomeText(func() string { return strings.Join(notificationStatusSummary(tx, *n, n.Status(name)), ", ") },
						style.FontSize(kit.FontLabel), style.TextColor(p.Muted))
				})
			})
			kit.SettingsRule(p)
		}
		kit.SettingsRow(p, tx.NotifTerminal(), func() string {
			if n.Done.Enabled {
				return tx.NotifTerminalDesc()
			}
			return tx.NotifTerminalNeedsDone()
		}, func() {
			s.notificationSwitch("notif-terminal", tx.NotifTerminal(), &n.Terminal, func() bool { return !n.Done.Enabled })
		})
		kit.SettingsRule(p)
		off := func() bool { return !n.Blocked.Enabled && !n.Error.Enabled }
		kit.SettingsRow(p, tx.NotifTailscaleAlerts(), func() string {
			if off() {
				return tx.NotifTailscaleUsesStatuses()
			}
			return tx.NotifTailscaleAlertsDesc()
		}, func() {
			toggle("notif-ts-alerts", tx.NotifTailscaleAlerts(), func() bool {
				return n.TailscaleSignIn || n.TailscaleApproval || n.TailscaleFailures
			}, func(on bool) {
				n.TailscaleSignIn, n.TailscaleApproval, n.TailscaleFailures = on, on, on
				s.host.NotificationPreferencesChanged()
			}).Disabled(live.Of(off))
		})
	})
}
