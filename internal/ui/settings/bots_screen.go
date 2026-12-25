package settings

import (
	"slices"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

// botsScreenPage is what a Mac remembers of its screen for the user's bot. A
// page under Bots.
const botsScreenPage = "bots_screen"

// botScreenState is the computer the page shows.
type botScreenState struct {
	target  string
	loaded  bool
	loading bool
	stale   bool // it changed while it was being read
	busy    int  // changes under way, which a read must not undo
	err     string
	info    agentproto.BotActivity
	words   string // the words to hide as typed
	typed   bool
	all     bool
}

func (s *Controller) openBotScreen() {
	s.Bots.Screen = botScreenState{}
	s.navigateTo(s.Nav.Selected, botsScreenPage, s.botComputerTarget())
}

func (s *Controller) botScreenChanged(serverID string) {
	st := &s.Bots.Screen
	if st.target != serverID || s.Nav.Subpage != botsScreenPage {
		return
	}
	if st.stale = st.loading; !st.loading {
		s.readBotScreen(serverID)
	}
}

func (s *Controller) readBotScreen(target string) {
	st := &s.Bots.Screen
	st.loading = true
	s.host.Bots().ActivityAsync(target, func(info agentproto.BotActivity, err error) {
		if st.target != target {
			return
		}
		st.loading, st.loaded, st.err = false, true, ""
		if err != nil {
			st.err = s.host.FormatBotError(err)
		} else if st.busy == 0 {
			s.takeBotScreen(info)
		}
		if st.stale {
			st.stale = false
			s.readBotScreen(target)
		}
	})
}

func (s *Controller) takeBotScreen(info agentproto.BotActivity) {
	st := &s.Bots.Screen
	st.info = info
	if !st.typed {
		st.words = strings.Join(info.HideWords, ", ")
	}
}

// setBotScreen shows a change at once and takes it back when the computer
// refuses.
func (s *Controller) setBotScreen(tx locales.Messages, target string, show func(*agentproto.ActivitySettings), in agentproto.ActivitySetInput) {
	st := &s.Bots.Screen
	before := st.info
	show(&st.info.ActivitySettings)
	st.busy++
	s.host.Bots().SetActivityAsync(target, in, s.botScreenDone(tx, target, func() { st.info = before }))
}

// botScreenDone takes the computer's answer to a change.
func (s *Controller) botScreenDone(tx locales.Messages, target string, undo func()) func(agentproto.BotActivity, error) {
	return func(info agentproto.BotActivity, err error) {
		st := &s.Bots.Screen
		if st.target == target {
			st.busy--
			if err != nil {
				undo()
			} else if st.busy == 0 {
				s.takeBotScreen(info)
			}
		}
		if err != nil {
			s.host.QueueToast("error", tx.BotsWatch(), s.host.FormatBotError(err))
		}
	}
}

func (s *Controller) botScreenSettings(c *ui.Context, p kit.Palette, card ui.Color) {
	tx := s.host.Tx(c)
	target := s.EffectiveSettingsTarget()
	st := &s.Bots.Screen
	if st.target != target {
		*st = botScreenState{target: target}
	}
	if !st.loaded && !st.loading {
		s.readBotScreen(target)
	}
	kit.SettingsHeading(c, p, tx.BotsWatch(), true)
	if !st.loaded || st.err != "" {
		s.botPageWaits(c, p, card, st.err, st.loading, func() { s.readBotScreen(target) })
		return
	}
	info := st.info
	if info.Status == agentproto.ActivityUnsupported {
		kit.SettingsCard(c, card, func() {
			ui.Text(c, tx.BotsWatchMacOnly()).FontSize(kit.FontBody).LineHeight(1.45).TextColor(p.Muted).Padding(12, 0)
		})
		return
	}
	kit.SettingsCard(c, card, func() {
		kit.SettingsRow(c, p, tx.BotsWatchSwitch(), tx.BotsWatchSwitchNote(), func() {
			on := info.On
			kit.SettingsSwitchKeyed(c.Key("bots-screen-on"), &on).Label(tx.BotsWatchSwitch()).OnChange(func() {
				now := on
				s.setBotScreen(tx, target, func(x *agentproto.ActivitySettings) { x.On = now }, agentproto.ActivitySetInput{On: &now})
			})
		})
		if info.On && info.Status == agentproto.ActivityNeedsAccess {
			kit.SettingsRule(c, p)
			s.renderBotScreenAccess(c, p, tx, target)
		}
		if info.On {
			kit.SettingsRule(c, p)
			s.renderBotNames(c, p, tx, botNamesField{
				key: "bots-screen-words", label: tx.BotsWatchHide(), note: tx.BotsWatchHideNote(), hint: tx.BotsWatchHideHint(),
				text: &st.words, typed: &st.typed,
				save: func(list []string) {
					s.setBotScreen(tx, target, func(x *agentproto.ActivitySettings) { x.HideWords = list }, agentproto.ActivitySetInput{HideWords: &list})
				},
			})
		}
		if info.On || info.Pictures > 0 {
			kit.SettingsRule(c, p)
			s.renderBotScreenRoom(c, p, tx, target)
		}
		kit.SettingsRule(c, p)
		kit.SettingsRow(c, p, tx.BotsWatchForget(), tx.BotsWatchForgetNote(), func() {
			kit.SettingsButton(c, "bots-screen-forget", p, tx.BotsWatchForgetYes()).Disabled(st.busy > 0).OnClick(func() {
				s.host.OpenDeviceConfirmModal(tx.BotsWatchForgetTitle(), tx.BotsWatchForgetAsk(), tx.BotsWatchForgetYes(), func() {
					st.busy++
					s.host.Bots().ForgetActivityAsync(target, s.botScreenDone(tx, target, func() {}))
				})
			})
		})
	})
	kit.SettingsFootnote(c, p, tx.BotsWatchNote())
	if info.On {
		s.renderBotScreenApps(c, p, card, tx, target)
	}
}

// renderBotScreenAccess says that macOS keeps the screen from Kong, and brings
// the user to the switch.
func (s *Controller) renderBotScreenAccess(c *ui.Context, p kit.Palette, tx locales.Messages, target string) {
	st := &s.Bots.Screen
	check := func(open bool) {
		st.busy++
		s.host.Bots().CheckActivityAsync(target, open, s.botScreenDone(tx, target, func() {}))
	}
	kit.SettingsRow(c, p, tx.BotsWatchAccess(), tx.BotsWatchAccessNote(), func() {
		ui.Row(c).Gap(8).Shrink(0).Children(func() {
			kit.SettingsButton(c, "bots-screen-check", p, tx.BotsInboxCheck()).Disabled(st.busy > 0).OnClick(func() { check(false) })
			kit.SettingsButton(c, "bots-screen-access", p, tx.BotsNotificationsOpenSettings()).Disabled(st.busy > 0).OnClick(func() { check(true) })
		})
	})
}

func (s *Controller) renderBotScreenRoom(c *ui.Context, p kit.Palette, tx locales.Messages, target string) {
	info := s.Bots.Screen.info
	note := tx.BotsWatchRoomEmpty()
	if info.Pictures > 0 {
		note = tx.BotsWatchRoomNote(info.Pictures, botsSize(info.PictureBytes))
	}
	kit.SettingsRow(c, p, tx.BotsWatchRoom(), note, func() {
		sizes := []int{2, 5, 10, 20, 50}
		if !slices.Contains(sizes, info.MaxGB) {
			sizes = append(sizes, info.MaxGB)
			slices.Sort(sizes)
		}
		options := make([]kit.SelectOption, len(sizes))
		for i, gb := range sizes {
			options[i] = kit.SelectOption{Value: strconv.Itoa(gb), Label: strconv.Itoa(gb) + " GB"}
		}
		picked := strconv.Itoa(info.MaxGB)
		kit.SettingsSelect(c.Key("bots-screen-room"), &picked, options).Label(tx.BotsWatchRoom())
		if gb, err := strconv.Atoi(picked); err == nil && gb != info.MaxGB {
			s.setBotScreen(tx, target, func(x *agentproto.ActivitySettings) { x.MaxGB = gb }, agentproto.ActivitySetInput{MaxGB: &gb})
		}
	})
}

func (s *Controller) renderBotScreenApps(c *ui.Context, p kit.Palette, card ui.Color, tx locales.Messages, target string) {
	st := &s.Bots.Screen
	kit.SettingsHeading(c, p, tx.BotsInboxApps(), false)
	kit.SettingsCard(c, card, func() {
		apps := st.info.Apps
		if len(apps) == 0 {
			ui.Text(c, tx.BotsWatchAppsNone()).FontSize(kit.FontBody).LineHeight(1.45).TextColor(p.Muted).Padding(12, 0)
			return
		}
		more := len(apps) > shownNoticeApps && !st.all
		if more {
			apps = apps[:shownNoticeApps]
		}
		for i, app := range apps {
			if i > 0 {
				kit.SettingsRule(c, p)
			}
			kit.SettingsRow(c, p, app.Name, "", func() {
				on := !slices.Contains(st.info.HiddenApps, app.ID)
				kit.SettingsSwitchKeyed(c.Key("bots-screen-app-"+app.ID), &on).Label(app.Name).OnChange(func() {
					list := toggled(st.info.HiddenApps, app.ID, !on)
					s.setBotScreen(tx, target, func(x *agentproto.ActivitySettings) { x.HiddenApps = list }, agentproto.ActivitySetInput{HiddenApps: &list})
				})
			})
		}
		if more {
			kit.SettingsRule(c, p)
			ui.Row(c).FillWidth().Padding(9, 0).Children(func() {
				kit.SettingsButton(c, "bots-screen-all", p, tx.BotsInboxAppsAll(len(st.info.Apps))).OnClick(func() { st.all = true })
			})
		}
	})
	kit.SettingsFootnote(c, p, tx.BotsWatchAppsNote())
}
