package settings

import (
	"slices"
	"strconv"
	"strings"

	"github.com/egoist/mygo/style"

	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// botsScreenPage is what a Mac remembers of its screen for the user's bot. A
// page under Bots.
const botsScreenPage = "bots_screen"

// botScreenState is the computer the page shows.
type botScreenState struct {
	botRead
	info  agentproto.BotActivity
	words string // the words to hide as typed
	typed bool
	all   bool
}

func (s *Controller) openBotScreen() {
	s.Bots.Screen = botScreenState{}
	s.goTo(pageRef{index: s.Nav.Selected, subpage: botsScreenPage, target: s.botComputerTarget()})
}

func (s *Controller) readBotScreen(target string) {
	readBots(s, &s.Bots.Screen.botRead, target, s.host.Bots().ActivityAsync, s.takeBotScreen, s.readBotScreen)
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
func (s *page) setBotScreen(show func(*agentproto.ActivitySettings), in agentproto.ActivitySetInput) {
	st := &s.Bots.Screen
	before := st.info
	show(&st.info.ActivitySettings)
	s.host.Bots().SetActivityAsync(s.target, in, s.botScreenDone(func() { st.info = before }))
}

// botScreenDone takes the computer's answer to a change.
func (s *page) botScreenDone(undo func()) func(agentproto.BotActivity, error) {
	return botChange(s.Controller, &s.Bots.Screen.botRead, s.target, s.host.Tx().BotsWatch(), undo, s.takeBotScreen)
}

func (s *page) botScreenSettings(p kit.Palette, card style.Color) {
	tx, st := s.host.Tx(), &s.Bots.Screen
	live.Sync(func() {
		if st.target != s.target {
			*st = botScreenState{botRead: botRead{target: s.target}}
		}
		if !st.loaded && !st.loading {
			s.readBotScreen(s.target)
		}
	})
	kit.SettingsHeading(p, tx.BotsWatch(), true)
	s.onceRead(p, card, &st.botRead, s.readBotScreen, func() {
		live.Show(func() bool { return st.info.Status == agentproto.ActivityUnsupported }, func() {
			kit.SettingsCard(card, func() { emptyNote(p, tx.BotsWatchMacOnly()) })
		}, func() { s.botScreenCards(p, card) })
	})
}

func (s *page) botScreenCards(p kit.Palette, card style.Color) {
	tx, st := s.host.Tx(), &s.Bots.Screen
	on := func() bool { return st.info.On }
	kit.SettingsCard(card, func() {
		toggleRow(p, "bots-screen-on", tx.BotsWatchSwitch(), tx.BotsWatchSwitchNote(), on, func(on bool) {
			s.setBotScreen(func(x *agentproto.ActivitySettings) { x.On = on }, agentproto.ActivitySetInput{On: &on})
		})
		live.Show(func() bool { return on() && st.info.Status == agentproto.ActivityNeedsAccess }, func() {
			kit.SettingsRule(p)
			s.botAccessButtons(p, "bots-screen", tx.BotsWatchAccess(), tx.BotsWatchAccessNote(), st.isBusy, func(open bool) {
				s.host.Bots().CheckActivityAsync(s.target, open, s.botScreenDone(func() {}))
			})
		})
		live.Show(on, func() {
			kit.SettingsRule(p)
			s.renderBotNames(p, botNamesField{
				key: "bots-screen-words", label: tx.BotsWatchHide(), note: tx.BotsWatchHideNote(), hint: tx.BotsWatchHideHint(),
				text: &st.words, typed: &st.typed,
				save: func(list []string) {
					s.setBotScreen(func(x *agentproto.ActivitySettings) { x.HideWords = list }, agentproto.ActivitySetInput{HideWords: &list})
				},
			})
		})
		live.Show(func() bool { return on() || st.info.Pictures > 0 }, func() {
			kit.SettingsRule(p)
			s.renderBotScreenRoom(p)
		})
		kit.SettingsRule(p)
		kit.SettingsRow(p, tx.BotsWatchForget(), tx.BotsWatchForgetNote(), func() {
			kit.SettingsButton("bots-screen-forget", p, tx.BotsWatchForgetYes()).Disabled(live.Of(st.isBusy)).OnClick(func() {
				s.host.OpenDeviceConfirmModal(tx.BotsWatchForgetTitle(), tx.BotsWatchForgetAsk(), tx.BotsWatchForgetYes(), func() {
					s.host.Bots().ForgetActivityAsync(s.target, s.botScreenDone(func() {}))
				})
			})
		})
	})
	kit.SettingsFootnote(p, tx.BotsWatchNote())
	live.Show(on, func() { s.renderBotScreenApps(p, card) })
}

// renderBotScreenRoom is how much of the disk the pictures may take.
func (s *page) renderBotScreenRoom(p kit.Palette) {
	tx, st := s.host.Tx(), &s.Bots.Screen
	kit.SettingsRow(p, tx.BotsWatchRoom(), func() string {
		if st.info.Pictures > 0 {
			return tx.BotsWatchRoomNote(st.info.Pictures, botsSize(st.info.PictureBytes))
		}
		return tx.BotsWatchRoomEmpty()
	}, func() {
		pick("bots-screen-room", tx.BotsWatchRoom(), func() string { return strconv.Itoa(st.info.MaxGB) }, func() []kit.SelectOption {
			sizes := []int{2, 5, 10, 20, 50}
			if !slices.Contains(sizes, st.info.MaxGB) {
				sizes = append(sizes, st.info.MaxGB)
				slices.Sort(sizes)
			}
			options := make([]kit.SelectOption, len(sizes))
			for i, gb := range sizes {
				options[i] = kit.SelectOption{Value: strconv.Itoa(gb), Label: strconv.Itoa(gb) + " GB"}
			}
			return options
		}, func(size string) {
			if gb, err := strconv.Atoi(size); err == nil {
				s.setBotScreen(func(x *agentproto.ActivitySettings) { x.MaxGB = gb }, agentproto.ActivitySetInput{MaxGB: &gb})
			}
		})
	})
}

func (s *page) renderBotScreenApps(p kit.Palette, card style.Color) {
	tx, st := s.host.Tx(), &s.Bots.Screen
	kit.SettingsHeading(p, tx.BotsInboxApps(), false)
	kit.SettingsCard(card, func() {
		live.Show(func() bool { return len(st.info.Apps) == 0 }, func() { emptyNote(p, tx.BotsWatchAppsNone()) })
		ruled(p, func() []agentproto.ActivityApp { return firstApps(st.info.Apps, st.all) }, func(app agentproto.ActivityApp) string { return app.ID }, func(id string, app func() agentproto.ActivityApp) {
			toggleRow(p, "bots-screen-app-"+id, live.Read(app).Name, "", func() bool { return !slices.Contains(st.info.HiddenApps, id) }, func(on bool) {
				list := toggled(st.info.HiddenApps, id, !on)
				s.setBotScreen(func(x *agentproto.ActivitySettings) { x.HiddenApps = list }, agentproto.ActivitySetInput{HiddenApps: &list})
			})
		})
		s.allApps(p, "bots-screen-all", func() int { return len(st.info.Apps) }, &st.all)
	})
	kit.SettingsFootnote(p, tx.BotsWatchAppsNote())
}
