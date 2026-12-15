package settings

import (
	"slices"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/locales"
)

// botsComputerPage is what a computer keeps for bots and lets them do, a page
// under Bots.
const botsComputerPage = "bots_computer"

// botComputerState is the computer the page shows.
type botComputerState struct {
	target  string
	loaded  bool
	loading bool
	stale   bool // it changed while it was being read
	busy    bool
	err     string
	info    agentproto.BotComputer
}

func (s *Controller) openBotComputer() {
	s.Bots.Computer, s.Bots.Keys = botComputerState{}, botKeysState{}
	s.targetBotComputer()
	s.NavigateSubpage(botsComputerPage)
}

// BotComputerChanged reads a computer again when the page shows it.
func (s *Controller) BotComputerChanged(serverID string) {
	st := &s.Bots.Computer
	if st.target != serverID || s.Nav.Subpage != botsComputerPage {
		return
	}
	if st.stale = st.loading; !st.loading {
		s.readBotComputer(serverID)
	}
}

func (s *Controller) loadBotComputer(target string) {
	st := &s.Bots.Computer
	if st.target != target {
		*st, s.Bots.Keys = botComputerState{target: target}, botKeysState{}
	}
	if !st.loaded && !st.loading {
		s.readBotComputer(target)
	}
}

func (s *Controller) readBotComputer(target string) {
	st := &s.Bots.Computer
	st.loading = true
	s.host.Bots().ComputerAsync(target, func(info agentproto.BotComputer, err error) {
		if st.target != target {
			return
		}
		st.loading, st.loaded, st.err = false, true, ""
		if err != nil {
			st.err = err.Error()
		} else if !st.busy {
			st.info = info
		}
		if st.stale {
			st.stale = false
			s.readBotComputer(target)
		}
	})
}

func (s *Controller) botComputerSettings(c *ui.Context, p kit.Palette, card ui.Color) {
	tx := s.host.Tx(c)
	target := s.EffectiveSettingsTarget()
	s.loadBotComputer(target)
	st := &s.Bots.Computer
	kit.SettingsHeading(c, p, tx.BotsComputer(), true)
	if !st.loaded || st.err != "" {
		text, tone := tx.ExplorerLoading(), p.Muted
		if st.err != "" {
			text, tone = st.err, p.Danger
		}
		kit.SettingsCard(c, card, func() {
			ui.Text(c, text).FontSize(12.5).LineHeight(1.45).TextColor(tone).Padding(12, 0)
		})
		return
	}
	kit.SettingsCard(c, card, func() { s.botAccessRow(c, p, tx, target) })
	kit.SettingsHeading(c, p, tx.BotsComputerKeeps(), false)
	kit.SettingsCard(c, card, func() {
		s.botBrowserRow(c, p, tx, target)
		if st.info.Folder != "" {
			kit.SettingsRule(c, p)
			s.botFolderRow(c, p, tx, target)
		}
	})
	kit.SettingsFootnote(c, p, tx.BotsComputerKeepsNote())
	s.renderBotKeys(c, p, card, tx, target)
}

// targetBotComputer turns to the primary bot's computer, unless bots live on
// the one Settings already shows.
func (s *Controller) targetBotComputer() {
	b := s.host.Bots()
	here := s.EffectiveSettingsTarget()
	if slices.ContainsFunc(b.All(), func(e agentchat.BotEntry) bool { return e.ServerID == here }) {
		return
	}
	if e, ok := b.Primary(); ok {
		s.setSettingsTarget(e.ServerID)
	}
}

// botAccessRow is how bots may use this computer.
func (s *Controller) botAccessRow(c *ui.Context, p kit.Palette, tx locales.Messages, target string) {
	st := &s.Bots.Computer
	kit.SettingsRow(c, p, tx.BotsAccess(), botAccessNote(tx, st.info.BotComputerAccess), func() {
		picked := st.info.Access
		kit.SettingsSelect(c.Key("bots-access"), &picked, []kit.SelectOption{
			{Value: agentproto.BotsFree, Label: tx.BotsAccessFree()},
			{Value: agentproto.BotsAsk, Label: tx.BotsAccessAsk()},
			{Value: agentproto.BotsNever, Label: tx.BotsAccessNever()},
		}).Label(tx.BotsAccess()).Disabled(st.busy)
		if picked != st.info.Access {
			s.setBotAccess(tx, target, picked)
		}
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

func (s *Controller) setBotAccess(tx locales.Messages, target, access string) {
	st := &s.Bots.Computer
	before := st.info.BotComputerAccess
	st.info.Access, st.busy = access, true
	s.host.Bots().SetBotsAccessAsync(target, access, func(now agentproto.BotComputerAccess, err error) {
		if st.target == target {
			st.busy = false
			if st.info.BotComputerAccess = now; err != nil {
				st.info.BotComputerAccess = before
			}
		}
		if err != nil {
			s.host.QueueToast("error", tx.BotsAccess(), err.Error())
		}
	})
}

func (s *Controller) botBrowserRow(c *ui.Context, p kit.Palette, tx locales.Messages, target string) {
	st := &s.Bots.Computer
	info := st.info
	desc := tx.BotsBrowserNone()
	switch {
	case info.InstallTotal > 0:
		desc = tx.BotsBrowserInstalling(kit.FormatBytesIEC(uint64(info.InstallDone)), kit.FormatBytesIEC(uint64(info.InstallTotal)))
	case info.InstallProblem != "" && info.Browser == "":
		desc = tx.BotsBrowserProblem(info.InstallProblem)
	case info.BrowserShared:
		desc = tx.BotsBrowserShared(info.Browser)
	case info.Browser != "" && info.BrowserBytes == 0:
		desc = tx.BotsBrowserReady(info.Browser)
	case info.Browser != "":
		desc = tx.BotsBrowserInfo(info.Browser, kit.FormatBytesIEC(uint64(info.BrowserBytes)))
	}
	kit.SettingsRow(c, p, tx.BotsBrowser(), desc, func() {
		if info.BrowserBytes == 0 {
			return
		}
		kit.SettingsButton(c, "bots-browser-reset", p, tx.BotsBrowserReset()).Disabled(st.busy).OnClick(func() {
			s.host.OpenDeviceConfirmModal(tx.BotsBrowserResetTitle(), tx.BotsBrowserResetNote(), tx.BotsBrowserResetYes(), func() {
				s.resetBotComputer(tx.BotsBrowser(), target, agentproto.BotComputerResetInput{Browser: true})
			})
		})
	})
}

func (s *Controller) botFolderRow(c *ui.Context, p kit.Palette, tx locales.Messages, target string) {
	st := &s.Bots.Computer
	desc := st.info.Folder + " · " + kit.FormatBytesIEC(uint64(st.info.FolderBytes))
	kit.SettingsRow(c, p, tx.BotsFolder(), desc, func() {
		if st.info.FolderBytes == 0 {
			return
		}
		kit.SettingsButton(c, "bots-folder-clear", p, tx.BotsFolderClear()).Disabled(st.busy).OnClick(func() {
			s.host.OpenDeviceConfirmModal(tx.BotsFolderClearTitle(), tx.BotsFolderClearNote(), tx.BotsFolderClearYes(), func() {
				s.resetBotComputer(tx.BotsFolder(), target, agentproto.BotComputerResetInput{Folder: true})
			})
		})
	})
}

func (s *Controller) resetBotComputer(what, target string, in agentproto.BotComputerResetInput) {
	st := &s.Bots.Computer
	if st.target == target {
		st.busy = true
	}
	s.host.Bots().ResetComputerAsync(target, in, func(info agentproto.BotComputer, err error) {
		if st.target == target {
			if st.busy = false; err == nil {
				st.info = info
			}
		}
		if err != nil {
			s.host.QueueToast("error", what, err.Error())
		}
	})
}
