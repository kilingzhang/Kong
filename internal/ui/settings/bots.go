package settings

import (
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// copiedNoticeFor is how long the Copy button says Copied.
const copiedNoticeFor = 2 * time.Second

// BotsSettingsState is the Bots page: the usage it shows and the Import memory
// dialog.
type BotsSettingsState struct {
	ImportOpen   bool
	ImportAnswer string
	CopiedAt     time.Time
	Usage        botsUsageState
	Computer     botComputerState
	Keys         botKeysState
	Inbox        botInboxState
	Screen       botScreenState
	Attention    botAttentionState
}

// botsSettings is the Bots page: the time zone routines run in, what each
// computer keeps for bots, what the bots used, and Import memory.
func (s *page) botsSettings(p kit.Palette, card style.Color) {
	switch s.at.subpage {
	case botsComputerPage:
		s.botComputerSettings(p, card)
	case botsInboxPage:
		s.botInboxSettings(p, card)
	case botsScreenPage:
		s.botScreenSettings(p, card)
	case botsAttentionPage:
		s.botAttentionSettings(p, card)
	default:
		s.botsMainPage(p, card)
	}
}

func (s *page) botsMainPage(p kit.Palette, card style.Color) {
	tx, st, b := s.host.Tx(), &s.Bots, s.host.Bots()
	live.Sync(func() {
		if s.current() {
			st.Keys, st.Inbox.form = botKeysState{}, nil // what was typed on a computer's page does not stay
		}
	})
	kit.SettingsHeading(p, tx.BotsSettingsHeading(), true)
	kit.SettingsCard(card, func() {
		s.botAlertsRow(p)
		kit.SettingsRow(p, tx.BotsTimeZone(), tx.BotsTimeZoneDesc(), func() { s.botTimeZone().Disabled(live.Of(func() bool { return !b.AnyLoaded() })) })
		for _, to := range []struct {
			key, title, note string
			open             func()
		}{
			{"bots-open-computer", tx.BotsComputer(), tx.BotsComputerDesc(), s.openBotComputer},
			{"bots-open-inbox", tx.BotsInbox(), tx.BotsInboxDesc(), s.openBotInbox},
			{"bots-open-screen", tx.BotsWatch(), tx.BotsWatchDesc(), s.openBotScreen},
			{"bots-open-attention", tx.BotsKnow(), tx.BotsKnowDesc(), s.openBotAttention},
		} {
			kit.SettingsRule(p)
			kit.SettingsDrillRow(to.key, p, to.title, to.note, "", to.open)
		}
	})
	s.renderBotsUsage(p, card)

	hasPrimary := live.Of(func() bool { _, ok := b.Primary(); return ok })
	kit.SettingsHeading(p, tx.BotsSettingsImportHeading(), false)
	kit.SettingsCard(card, func() {
		kit.SettingsRow(p, tx.BotsImportMemoryTitle(), func() string {
			if hasPrimary() {
				return tx.BotsImportMemoryDesc()
			}
			return tx.BotsImportMemoryNeedsAssistant()
		}, func() {
			ui.Show(hasPrimary, func() {
				kit.SettingsButton("bots-import-memory-start", p, tx.BotsImportMemoryStart()).Disabled(live.Of(func() bool { e, _ := b.Primary(); return e.Offline })).OnClick(func() {
					st.ImportAnswer, st.CopiedAt, st.ImportOpen = "", time.Time{}, true
				})
			}, func() {
				kit.SettingsButton("bots-import-memory-setup", p, tx.BotsImportMemorySetUp()).OnClick(func() {
					s.leaveSettings()
					s.host.MeetBot()
				})
			})
		})
	})
}

// botTimeZone picks the zone the bots' routines run in.
func (s *page) botTimeZone() ui.Element {
	type zones struct{ setting, here string }
	c, tx, b := ui.Current(), s.host.Tx(), s.host.Bots()
	at := ui.NewMemo(live.Of(func() zones { setting, here := b.TimeZone(); return zones{setting, here} }))
	// The list reads every zone's file, so it is made only as these change.
	options := ui.NewMemoFunc(func() []kit.SelectOption {
		z := at.Get()
		return botTimeZoneOptions(tx, z.setting, z.here, c.Now())
	}, slices.Equal)
	return pick("bots-time-zone", tx.BotsTimeZone(), func() string { setting, _ := b.TimeZone(); return setting }, options.Get, func(zone string) {
		b.SetTimeZoneAsync(zone, func(err error) {
			if err != nil {
				s.host.QueueToast("error", tx.BotsTimeZone(), s.host.FormatBotError(err))
			}
		})
	})
}

// botAlertsRow is whether bots may alert this phone at all. Each bot has its
// own switch on its page.
func (s *page) botAlertsRow(p kit.Palette) {
	type alerts struct{ shown, refused bool }
	tx, prefs := s.host.Tx(), &s.host.Prefs().Notifications
	live.From(func() alerts {
		shown, refused := s.host.BotAlerts()
		return alerts{shown, refused && !prefs.BotAlertsOff}
	}, func(a alerts) {
		if !a.shown {
			return
		}
		if a.refused {
			kit.SettingsRow(p, tx.BotsNotificationsOff(), tx.BotsNotificationsOffNote(), func() {
				kit.SettingsButton("bots-alerts-settings", p, tx.BotsNotificationsOpenSettings()).OnClick(s.host.OpenBotAlertSettings)
			})
		} else {
			toggleRow(p, "bots-alerts", tx.BotsNotifications(), tx.BotsNotificationsAllNote(), func() bool { return !prefs.BotAlertsOff }, func(on bool) { s.host.SetBotAlertsOff(!on) })
		}
		kit.SettingsRule(p)
	})
}

// leaveSettings closes Settings, in its window or over the workspace, and
// shows the main window.
func (s *Controller) leaveSettings() {
	s.Window.InWindowOpen = false
	s.host.CloseSettingsWindow()
	s.host.ShowMainWindow()
}

// importMemoryDialog shows the prompt to copy into another assistant and
// takes its answer. Add to memory sends the answer to the primary bot as the
// user's own message and opens that chat.
func (s *Controller) importMemoryDialog(p kit.Palette) {
	c, tx, st := ui.Current(), s.host.Tx(), &s.Bots
	ready := func() bool {
		_, ok := s.host.Bots().Primary()
		return ok && strings.TrimSpace(st.ImportAnswer) != ""
	}
	kit.Dialog(live.Field(func() *bool { return &st.ImportOpen }), kit.DialogOpts{
		Key: "bots-import-memory", Title: tx.BotsImportMemoryTitle(), Width: 520, Radius: 10, Top: 18, Side: 18, Bottom: 18, Gap: 14,
	}, func(ui.Element, kit.DialogRoom) {
		step := func(what string, body func()) {
			ui.Column().Style(style.Width(style.Fill), style.Gap(8)).Children(func() {
				ui.Text(what).Style(style.FontSize(kit.FontBody), style.TextColor(p.Text))
				body()
			})
		}
		// copied is how long the button still says Copied.
		copied := func() time.Duration { return copiedNoticeFor - c.Now().Sub(st.CopiedAt) }
		live.Sync(func() {
			if left := copied(); left > 0 {
				live.Again(left)
			}
		})
		ui.Text(tx.BotsImportMemoryTitle()).Style(style.FontSize(kit.FontReading), style.FontWeight(kit.WeightStrong), style.TextColor(p.Text))
		step(tx.BotsImportMemoryStepCopy(), func() {
			fill, border, width := kit.SettingsFieldColors()
			ui.Column().Style(style.Width(style.Fill), style.Gap(8), style.Padding(10, 12), style.Radius(8), style.Background(fill), style.BorderWidth(width), style.BorderColor(border)).Children(func() {
				ui.Text(tx.BotsImportMemoryPrompt()).Style(style.FontSize(kit.FontLabel), style.LineHeight(1.45), style.TextColor(p.Text)).Selectable()
				ui.Row().Style(style.Width(style.Fill), style.Justify(style.End)).Children(func() {
					kit.SettingsButton("bots-import-memory-copy", p, func() string {
						if copied() > 0 {
							return tx.BotsImportMemoryCopied()
						}
						return tx.BotsImportMemoryCopy()
					}).OnClick(func() {
						c.WriteClipboard(tx.BotsImportMemoryPrompt())
						st.CopiedAt = c.Now()
					})
				})
			})
		})
		step(tx.BotsImportMemoryStepPaste(), func() {
			kit.SettingsTextArea("bots-import-memory-answer", live.Field(func() *string { return &st.ImportAnswer }), tx.BotsImportMemoryStepPaste(), 120, 220).
				Placeholder(tx.BotsImportMemoryPlaceholder())
			kit.SomeText(func() string {
				if e, ok := s.host.Bots().Primary(); ok {
					return tx.BotsImportMemoryFootnote(e.Name)
				}
				return ""
			}, style.FontSize(kit.FontLabel), style.TextColor(p.Muted))
		})
		size := style.Of(style.Grow(1), style.MinHeight(kit.WorkspaceControlSize(30)))
		ui.Row().Style(style.Gap(8), style.Width(style.Fill)).Children(func() {
			kit.SettingsButton("bots-import-memory-cancel", p, tx.BotsImportMemoryCancel()).Style(size).OnClick(func() { st.ImportOpen = false })
			kit.SettingsPrimaryButton("bots-import-memory-add", p, tx.BotsImportMemoryAdd()).Style(size).Disabled(live.Of(func() bool { return !ready() })).OnClick(func() {
				if ready() && s.host.SendToPrimaryBot(tx.BotsImportMemoryMessage(strings.TrimSpace(st.ImportAnswer))) {
					st.ImportOpen, st.ImportAnswer = false, ""
					s.leaveSettings()
				}
			})
		})
	})
}
