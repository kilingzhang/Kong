package settings

import (
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
)

// copiedNoticeFor is how long the Copy button says Copied.
const copiedNoticeFor = 2 * time.Second

// BotsSettingsState is the Bots page: the usage it shows, the custom rules
// being written, and the Import memory dialog.
type BotsSettingsState struct {
	ImportOpen   bool
	ImportAnswer string
	CopiedAt     time.Time
	Usage        botsUsageState
	Review       botReviewState
	Computer     botComputerState
	Keys         botKeysState
}

// botsSettings is the Bots page: the time zone routines run in, Auto-review
// with its custom rules, what each computer keeps for bots, what
// the bots used, and Import memory.
func (s *Controller) botsSettings(c *ui.Context, p kit.Palette, card ui.Color) {
	switch s.Nav.Subpage {
	case botsComputerPage:
		s.botComputerSettings(c, p, card)
		return
	}
	tx := s.host.Tx(c)
	st := &s.Bots
	st.Keys = botKeysState{} // what was typed on the Computer page does not stay
	b := s.host.Bots()
	setting, zone := b.TimeZone()
	kit.SettingsHeading(c, p, tx.BotsSettingsHeading(), true)
	kit.SettingsCard(c, card, func() {
		s.botAlertsRow(c, p)
		kit.SettingsRow(c, p, tx.BotsTimeZone(), tx.BotsTimeZoneDesc(), func() {
			picked := setting
			kit.SettingsSelect(c.Key("bots-time-zone"), &picked, botTimeZoneOptions(tx, setting, zone, c.Now())).
				Label(tx.BotsTimeZone()).Disabled(!b.AnyLoaded())
			if picked != setting {
				b.SetTimeZoneAsync(picked, func(err error) {
					if err != nil {
						s.host.QueueToast("error", tx.BotsTimeZone(), err.Error())
					}
				})
			}
		})
		kit.SettingsRule(c, p)
		s.botReviewRow(c, p, tx)
		kit.SettingsRule(c, p)
		kit.SettingsDrillRow(c, "bots-open-computer", p, tx.BotsComputer(), tx.BotsComputerDesc(), "", s.openBotComputer)
	})
	s.renderBotReviewRules(c, p, card, tx)
	s.renderBotsUsage(c, p, card, tx)

	primary, hasPrimary := b.Primary()
	kit.SettingsHeading(c, p, tx.BotsSettingsImportHeading(), false)
	kit.SettingsCard(c, card, func() {
		desc := tx.BotsImportMemoryDesc()
		if !hasPrimary {
			desc = tx.BotsImportMemoryNeedsAssistant()
		}
		kit.SettingsRow(c, p, tx.BotsImportMemoryTitle(), desc, func() {
			if !hasPrimary {
				kit.SettingsButton(c, "bots-import-memory-setup", p, tx.BotsImportMemorySetUp()).OnClick(func() {
					s.leaveSettings()
					s.host.MeetBot()
				})
				return
			}
			kit.SettingsButton(c, "bots-import-memory-start", p, tx.BotsImportMemoryStart()).Disabled(primary.Offline).OnClick(func() {
				st.ImportAnswer = ""
				st.CopiedAt = time.Time{}
				st.ImportOpen = true
			})
		})
	})
}

// botAlertsRow is whether bots may alert this phone at all. Each bot has its
// own switch on its page.
func (s *Controller) botAlertsRow(c *ui.Context, p kit.Palette) {
	tx := s.host.Tx(c)
	shown, refused := s.host.BotAlerts()
	if !shown {
		return
	}
	prefs := &s.host.Prefs().Notifications
	if refused && !prefs.BotAlertsOff {
		kit.SettingsRow(c, p, tx.BotsNotificationsOff(), tx.BotsNotificationsOffNote(), func() {
			kit.SettingsButton(c, "bots-alerts-settings", p, tx.BotsNotificationsOpenSettings()).OnClick(s.host.OpenBotAlertSettings)
		})
		kit.SettingsRule(c, p)
		return
	}
	kit.SettingsRow(c, p, tx.BotsNotifications(), tx.BotsNotificationsAllNote(), func() {
		on := !prefs.BotAlertsOff
		kit.SettingsSwitchKeyed(c.Key("bots-alerts"), &on).Label(tx.BotsNotifications()).OnChange(func() { s.host.SetBotAlertsOff(!on) })
	})
	kit.SettingsRule(c, p)
}

// leaveSettings closes Settings, in its window or over the workspace, and
// shows the main window.
func (s *Controller) leaveSettings() {
	s.Window.InWindowOpen = false
	s.host.CloseSettingsWindow()
	s.host.ShowMainWindow()
	s.host.InvalidateAllWindows()
}

// importMemoryDialog shows the prompt to copy into another assistant and
// takes its answer. Add to memory sends the answer to the primary bot as the
// user's own message and opens that chat.
func (s *Controller) importMemoryDialog(c *ui.Context, p kit.Palette) {
	st := &s.Bots
	if !st.ImportOpen {
		return
	}
	tx := s.host.Tx(c)
	t := c.Theme()
	_, _, _, _, _, _, _, popupColor := kit.SettingsSurfacesFor(t)
	primary, hasPrimary := s.host.Bots().Primary()
	cancel := func() {
		st.ImportOpen = false
	}
	answer := strings.TrimSpace(st.ImportAnswer)
	add := func() {
		if answer == "" || !hasPrimary {
			return
		}
		if !s.host.SendToPrimaryBot(tx.BotsImportMemoryMessage(answer)) {
			return
		}
		st.ImportOpen = false
		st.ImportAnswer = ""
		s.leaveSettings()
	}
	ui.DialogBase(c.Key("bots-import-memory"), &st.ImportOpen, func(backdrop, panel ui.Element) {
		scrimAlpha := kit.AdaptiveDialogScrimAlpha(t.Dark)
		shadowAlpha, borderAlpha := float32(.24), float32(.12)
		if t.Dark {
			shadowAlpha, borderAlpha = .52, .16
		}
		backdrop.Background(ui.Hex("#000000").Alpha(scrimAlpha))
		sheet, _ := s.host.ConfigureAdaptiveDialog(c, backdrop, panel, 520)
		panel.Background(popupColor).Shadow(0, 18, 48, 0, ui.Hex("#000000").Alpha(shadowAlpha)).Gap(14).Clip()
		s.host.StyleAdaptiveDialogPanel(c, panel, AdaptiveDialogPanelOpts{Sheet: sheet, BorderColor: t.Text.Alpha(borderAlpha), DesktopRadius: 10, TopPad: 18, HorizPad: 18, BottomPad: 18})
		if s.host.BindAdaptiveSheetGesture(c, backdrop, panel, AdaptiveSheetGestureOpts{Key: "bots-import-memory", Sheet: sheet, Open: &st.ImportOpen, OnDismiss: cancel, BaseAlpha: scrimAlpha, BorderColor: t.Text.Alpha(borderAlpha)}) {
			return
		}
		btnH := s.host.TouchControlSize(c, 30)
		areaBg, areaBorder := botsTextAreaColors(t)
		panel.Children(func() {
			c.OnShortcut(0, ui.KeyEscape, cancel)
			ui.Text(c, tx.BotsImportMemoryTitle()).FontSize(14).FontWeight(600).TextColor(p.Text)
			ui.Column(c).FillWidth().Gap(8).Children(func() {
				ui.Text(c, tx.BotsImportMemoryStepCopy()).FontSize(12.5).TextColor(p.Text)
				ui.Column(c.Key("bots-import-memory-prompt")).FillWidth().Gap(8).Padding(10, 12).Radius(8).
					Background(areaBg).Border(1, areaBorder).Children(func() {
					ui.Text(c, tx.BotsImportMemoryPrompt()).FontSize(12).LineHeight(1.45).TextColor(p.Text).Selectable()
					ui.Row(c).FillWidth().Children(func() {
						ui.Box(c).Grow(1)
						label := tx.BotsImportMemoryCopy()
						if since := time.Since(st.CopiedAt); !st.CopiedAt.IsZero() && since < copiedNoticeFor {
							label = tx.BotsImportMemoryCopied()
							c.After(copiedNoticeFor - since)
						}
						kit.SettingsButton(c, "bots-import-memory-copy", p, label).OnClick(func() {
							c.Services().WriteClipboard(tx.BotsImportMemoryPrompt())
							st.CopiedAt = time.Now()
						})
					})
				})
			})
			ui.Column(c).FillWidth().Gap(8).Children(func() {
				ui.Text(c, tx.BotsImportMemoryStepPaste()).FontSize(12.5).TextColor(p.Text)
				botsTextArea(c, p, "bots-import-memory-answer", &st.ImportAnswer, tx.BotsImportMemoryStepPaste(), tx.BotsImportMemoryPlaceholder()).
					MinHeight(120).MaxHeight(220)
				if hasPrimary {
					ui.Text(c, tx.BotsImportMemoryFootnote(primary.Name)).FontSize(11.5).TextColor(p.Muted)
				}
			})
			ui.Row(c).Gap(8).FillWidth().Children(func() {
				kit.SettingsButton(c, "bots-import-memory-cancel", p, tx.BotsImportMemoryCancel()).Grow(1).MinHeight(btnH).OnClick(cancel)
				kit.SettingsPrimaryButton(c, "bots-import-memory-add", p, tx.BotsImportMemoryAdd()).Grow(1).MinHeight(btnH).
					Disabled(answer == "" || !hasPrimary).OnClick(add)
			})
		})
	})
}

func botsTextAreaColors(t *ui.Theme) (fill, border ui.Color) {
	_, _, cardColor, searchBg, _, _, _, _ := kit.SettingsSurfacesFor(t)
	if t.Dark {
		return searchBg, t.Text.Alpha(.18)
	}
	return cardColor.Mix(t.Text, .028), t.Text.Alpha(.20)
}

// botsTextArea is a text field of several lines on the Bots page.
func botsTextArea(c *ui.Context, p kit.Palette, key string, value *string, label, placeholder string) ui.Element {
	t := c.Theme()
	fill, border := botsTextAreaColors(t)
	ta := ui.TextAreaBase(c.Key(key), value).Label(label).Placeholder(placeholder).
		FillWidth().Padding(8, 10).Radius(8).FontSize(12.5).TextColor(p.Text).Background(fill).Border(1, border)
	if ta.Focused() {
		ta.Border(1.25, t.Accent.Alpha(.65))
	}
	return ta
}
