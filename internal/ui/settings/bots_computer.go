package settings

import (
	"fmt"
	"slices"

	"github.com/egoist/mygo/style"

	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// botsComputerPage is what a computer keeps for bots and lets them do, a page
// under Bots.
const botsComputerPage = "bots_computer"

// botComputerState is the computer the page shows.
type botComputerState struct {
	botRead
	info agentproto.BotComputer
}

func (s *Controller) openBotComputer() {
	s.Bots.Computer, s.Bots.Keys = botComputerState{}, botKeysState{}
	s.goTo(pageRef{index: s.Nav.Selected, subpage: botsComputerPage, target: s.botComputerTarget()})
}

// BotComputerChanged reads a computer again when a page shows it.
func (s *Controller) BotComputerChanged(serverID string) {
	b := &s.Bots
	s.readAgain(&b.Inbox.botRead, botsInboxPage, serverID, s.readBotInbox)
	s.readAgain(&b.Screen.botRead, botsScreenPage, serverID, s.readBotScreen)
	s.readAgain(&b.Attention.botRead, botsAttentionPage, serverID, s.readBotAttention)
	s.readAgain(&b.Computer.botRead, botsComputerPage, serverID, s.readBotComputer)
}

func (s *Controller) loadBotComputer(target string) {
	st := &s.Bots.Computer
	if st.target != target {
		*st, s.Bots.Keys = botComputerState{botRead: botRead{target: target}}, botKeysState{}
	}
	if !st.loaded && !st.loading {
		s.readBotComputer(target)
	}
}

func (s *Controller) readBotComputer(target string) {
	st := &s.Bots.Computer
	readBots(s, &st.botRead, target, s.host.Bots().ComputerAsync, func(info agentproto.BotComputer) { st.info = info }, s.readBotComputer)
}

func (s *page) botComputerSettings(p kit.Palette, card style.Color) {
	tx, st := s.host.Tx(), &s.Bots.Computer
	live.Sync(func() { s.loadBotComputer(s.target) })
	kit.SettingsHeading(p, tx.BotsComputer(), true)
	s.onceRead(p, card, &st.botRead, s.readBotComputer, func() {
		kit.SettingsCard(card, func() { s.botAccessRow(p) })
		kit.SettingsHeading(p, tx.BotsComputerKeeps(), false)
		kit.SettingsCard(card, func() {
			s.botBrowserRow(p)
			live.Show(func() bool { return st.info.Folder != "" }, func() {
				kit.SettingsRule(p)
				s.botFolderRow(p)
			})
		})
		kit.SettingsFootnote(p, tx.BotsComputerKeepsNote())
		s.renderBotKeys(p, card)
	})
}

// botComputerTarget is the primary bot's computer, unless bots live on the
// one Settings already shows.
func (s *Controller) botComputerTarget() string {
	b := s.host.Bots()
	here := s.EffectiveSettingsTarget()
	if slices.ContainsFunc(b.All(), func(e agentchat.BotEntry) bool { return e.ServerID == here }) {
		return s.Scope.TargetServerID
	}
	if e, ok := b.Primary(); ok {
		return e.ServerID
	}
	return s.Scope.TargetServerID
}

// botAccessRow is how bots may use this computer.
func (s *page) botAccessRow(p kit.Palette) {
	tx, st := s.host.Tx(), &s.Bots.Computer
	kit.SettingsRow(p, tx.BotsAccess(), func() string { return botAccessNote(tx, st.info.BotComputerAccess) }, func() {
		pick("bots-access", tx.BotsAccess(), func() string { return st.info.Access }, func() []kit.SelectOption {
			return []kit.SelectOption{
				{Value: agentproto.BotsFree, Label: tx.BotsAccessFree()},
				{Value: agentproto.BotsAsk, Label: tx.BotsAccessAsk()},
				{Value: agentproto.BotsNever, Label: tx.BotsAccessNever()},
			}
		}, func(access string) {
			before := st.info.BotComputerAccess
			st.info.Access = access
			take := func(now agentproto.BotComputerAccess) { st.info.BotComputerAccess = now }
			s.host.Bots().SetBotsAccessAsync(s.target, access, botChange(s.Controller, &st.botRead, s.target, tx.BotsAccess(), func() { take(before) }, take))
		}).Disabled(live.Of(st.isBusy))
	})
}

// botAccessNote says what the setting means. Bots that live on the computer
// keep their own folder, browser, and apps whatever it says.
func botAccessNote(tx locales.Messages, a agentproto.BotComputerAccess) string {
	switch {
	case a.Access == agentproto.BotsFree:
		return tx.BotsAccessFreeNote()
	case a.Access == agentproto.BotsAsk && a.Home:
		return tx.BotsAccessAskHomeNote()
	case a.Access == agentproto.BotsAsk:
		return tx.BotsAccessAskNote()
	case a.Home:
		return tx.BotsAccessNeverHomeNote()
	}
	return tx.BotsAccessNeverNote()
}

// botBrowserNote says what stands on the computer for bots to browse with.
func botBrowserNote(tx locales.Messages, info agentproto.BotComputer) string {
	switch {
	case info.InstallTotal > 0:
		return tx.BotsBrowserInstalling(botsSize(info.InstallDone), botsSize(info.InstallTotal))
	case info.InstallProblem != "" && info.Browser == "":
		return tx.BotsBrowserProblem(info.InstallProblem)
	case info.BrowserShared:
		return tx.BotsBrowserShared(info.Browser)
	case info.Browser != "" && info.BrowserBytes == 0:
		return tx.BotsBrowserReady(info.Browser)
	case info.Browser != "":
		return tx.BotsBrowserInfo(info.Browser, botsSize(info.BrowserBytes))
	}
	return tx.BotsBrowserNone()
}

func (s *page) botBrowserRow(p kit.Palette) {
	tx, st := s.host.Tx(), &s.Bots.Computer
	kit.SettingsRow(p, tx.BotsBrowser(), func() string { return botBrowserNote(tx, st.info) }, func() {
		live.Show(func() bool { return st.info.BrowserBytes != 0 }, func() {
			kit.SettingsButton("bots-browser-reset", p, tx.BotsBrowserReset()).Disabled(live.Of(st.isBusy)).OnClick(func() {
				s.host.OpenDeviceConfirmModal(tx.BotsBrowserResetTitle(), tx.BotsBrowserResetNote(), tx.BotsBrowserResetYes(), func() {
					s.resetBotComputer(tx.BotsBrowser(), agentproto.BotComputerResetInput{Browser: true})
				})
			})
		})
	})
}

func (s *page) botFolderRow(p kit.Palette) {
	tx, st := s.host.Tx(), &s.Bots.Computer
	kit.SettingsRow(p, tx.BotsFolder(), func() string { return st.info.Folder + " · " + botsSize(st.info.FolderBytes) }, func() {
		live.Show(func() bool { return st.info.FolderBytes != 0 }, func() {
			kit.SettingsButton("bots-folder-clear", p, tx.BotsFolderClear()).Disabled(live.Of(st.isBusy)).OnClick(func() {
				s.host.OpenDeviceConfirmModal(tx.BotsFolderClearTitle(), tx.BotsFolderClearNote(), tx.BotsFolderClearYes(), func() {
					s.resetBotComputer(tx.BotsFolder(), agentproto.BotComputerResetInput{Folder: true})
				})
			})
		})
	})
}

func (s *page) resetBotComputer(what string, in agentproto.BotComputerResetInput) {
	st := &s.Bots.Computer
	s.host.Bots().ResetComputerAsync(s.target, in, botChange(s.Controller, &st.botRead, s.target, what, func() {}, func(info agentproto.BotComputer) { st.info = info }))
}

// botsSize is a rough size, such as "84 MB": the tenths of a megabyte say
// nothing to the user here.
func botsSize(n int64) string {
	const mb = 1 << 20
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GB", float64(n)/(1<<30))
	case n >= mb:
		return fmt.Sprintf("%.0f MB", float64(n)/mb)
	}
	return kit.FormatByteSize(n)
}
