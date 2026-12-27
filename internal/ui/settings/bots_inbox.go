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

// botsInboxPage is what of a computer goes to the user's bot by itself: the
// notifications of a Mac, and mail. A page under Bots.
const botsInboxPage = "bots_inbox"

// oneComputersPage reports a page under Bots that shows one computer, which
// its title names.
func oneComputersPage(subpage string) bool {
	return subpage == botsComputerPage || subpage == botsInboxPage || subpage == botsScreenPage ||
		subpage == botsAttentionPage
}

// shownNoticeApps is how many apps the list shows before "Show all".
const shownNoticeApps = 8

// botInboxState is the computer the page shows.
type botInboxState struct {
	target  string
	loaded  bool
	loading bool
	stale   bool // it changed while it was being read
	busy    int  // changes under way, which a read must not undo
	err     string
	info    agentproto.BotInbox
	names   [2]string // the two lists of names as typed
	typed   [2]bool
	open    string // the app whose chats show
	all     bool
	form    *botMailForm
	saving  bool
}

// botMailForm is a mailbox being added, or changed when it has an ID.
type botMailForm struct {
	agentproto.MailAccountInput
	imapPort, smtpPort string
	servers            bool
	// provider is the service the user picked: its ID, mailOther for any
	// other, or empty while they pick.
	provider string
	err      string
}

func (s *Controller) openBotInbox() {
	s.Bots.Inbox = botInboxState{}
	s.navigateTo(s.Nav.Selected, botsInboxPage, s.botComputerTarget())
}

func (s *Controller) botInboxChanged(serverID string) {
	st := &s.Bots.Inbox
	if st.target != serverID || s.Nav.Subpage != botsInboxPage {
		return
	}
	if st.stale = st.loading; !st.loading {
		s.readBotInbox(serverID)
	}
}

func (s *Controller) readBotInbox(target string) {
	st := &s.Bots.Inbox
	st.loading = true
	s.host.Bots().InboxAsync(target, func(info agentproto.BotInbox, err error) {
		if st.target != target {
			return
		}
		st.loading, st.loaded, st.err = false, true, ""
		if err != nil {
			st.err = s.host.FormatBotError(err)
		} else if st.busy == 0 {
			s.takeBotInbox(info)
		}
		if st.stale {
			st.stale = false
			s.readBotInbox(target)
		}
	})
}

func (s *Controller) takeBotInbox(info agentproto.BotInbox) {
	st := &s.Bots.Inbox
	st.info = info
	for i, list := range [][]string{info.IgnoreFrom, info.OnlyFrom} {
		if !st.typed[i] {
			st.names[i] = strings.Join(list, ", ")
		}
	}
}

// setBotInbox shows a change at once and takes it back when the computer
// refuses.
func (s *Controller) setBotInbox(tx locales.Messages, target string, show func(*agentproto.InboxSettings), in agentproto.InboxSetInput) {
	st := &s.Bots.Inbox
	before := st.info
	show(&st.info.InboxSettings)
	st.busy++
	s.host.Bots().SetInboxAsync(target, in, s.botInboxDone(tx, target, func() { st.info = before }))
}

// botInboxDone takes the computer's answer to a change.
func (s *Controller) botInboxDone(tx locales.Messages, target string, undo func()) func(agentproto.BotInbox, error) {
	return func(info agentproto.BotInbox, err error) {
		st := &s.Bots.Inbox
		if st.target == target {
			st.busy--
			if err != nil {
				undo()
			} else if st.busy == 0 {
				s.takeBotInbox(info)
			}
		}
		if err != nil {
			s.host.QueueToast("error", tx.BotsInbox(), s.host.FormatBotError(err))
		}
	}
}

func (s *Controller) botInboxSettings(c *ui.Context, p kit.Palette, card ui.Color) {
	tx := s.host.Tx(c)
	target := s.EffectiveSettingsTarget()
	st := &s.Bots.Inbox
	if st.target != target {
		*st = botInboxState{target: target}
	}
	if !st.loaded && !st.loading {
		s.readBotInbox(target)
	}
	if !st.loaded || st.err != "" {
		kit.SettingsHeading(c, p, tx.BotsInbox(), true)
		s.botPageWaits(c, p, card, st.err, st.loading, func() { s.readBotInbox(target) })
		return
	}
	first := true
	if st.info.Status != agentproto.NoticesUnsupported {
		s.renderBotNotices(c, p, card, tx, target)
		first = false
	}
	s.renderBotMail(c, p, card, tx, target, first)
	kit.SettingsHeading(c, p, tx.BotsInboxDoes(), false)
	kit.SettingsCard(c, card, func() {
		kit.SettingsRow(c, p, tx.BotsInboxWork(), tx.BotsInboxWorkNote(), func() {
			on := !st.info.JustTell
			kit.SettingsSwitchKeyed(c.Key("bots-inbox-work"), &on).Label(tx.BotsInboxWork()).OnChange(func() {
				off := !on
				s.setBotInbox(tx, target, func(x *agentproto.InboxSettings) { x.JustTell = off }, agentproto.InboxSetInput{JustTell: &off})
			})
		})
	})
	kit.SettingsFootnote(c, p, tx.BotsInboxNote())
}

// botPageWaits is a computer's page before it is read, or when it could not be.
func (s *Controller) botPageWaits(c *ui.Context, p kit.Palette, card ui.Color, problem string, loading bool, again func()) {
	tx := s.host.Tx(c)
	kit.SettingsCard(c, card, func() {
		if problem == "" {
			ui.Text(c, tx.ExplorerLoading()).FontSize(kit.FontBody).LineHeight(1.45).TextColor(p.Muted).Padding(12, 0)
			return
		}
		ui.Row(c).FillWidth().MinWidth(0).Padding(9, 0).Gap(10).AlignItems(ui.Center).Children(func() {
			ui.Text(c, problem).FontSize(kit.FontBody).LineHeight(1.45).TextColor(p.Danger).Grow(1).MinWidth(0)
			kit.SettingsButton(c, "bots-page-again", p, tx.BotsAppsTryAgain()).Disabled(loading).OnClick(again)
		})
	})
}

func (s *Controller) renderBotNotices(c *ui.Context, p kit.Palette, card ui.Color, tx locales.Messages, target string) {
	st := &s.Bots.Inbox
	info := st.info
	kit.SettingsHeading(c, p, tx.BotsInboxNotices(), true)
	kit.SettingsCard(c, card, func() {
		kit.SettingsRow(c, p, tx.BotsInboxNoticesSwitch(), tx.BotsInboxNoticesNote(), func() {
			on := info.Notices
			kit.SettingsSwitchKeyed(c.Key("bots-inbox-notices"), &on).Label(tx.BotsInboxNoticesSwitch()).OnChange(func() {
				now := on
				s.setBotInbox(tx, target, func(x *agentproto.InboxSettings) { x.Notices = now }, agentproto.InboxSetInput{Notices: &now})
			})
		})
		if !info.Notices {
			return
		}
		switch info.Status {
		case agentproto.NoticesNeedAccess:
			kit.SettingsRule(c, p)
			s.renderBotNoticeAccess(c, p, tx, target)
			return
		case agentproto.NoticesFailed:
			kit.SettingsRule(c, p)
			kit.SettingsRow(c, p, tx.BotsInboxNoticesFailed(), tx.BotsInboxNoticesFailedNote(), nil)
		}
		field := func(i int, label, note string, save func([]string)) {
			kit.SettingsRule(c, p)
			s.renderBotNames(c, p, tx, botNamesField{
				key: "bots-inbox-names-" + strconv.Itoa(i), label: label, note: note, hint: tx.BotsInboxNamesHint(),
				text: &st.names[i], typed: &st.typed[i], save: save,
			})
		}
		field(0, tx.BotsInboxIgnore(), tx.BotsInboxIgnoreNote(), func(list []string) {
			s.setBotInbox(tx, target, func(x *agentproto.InboxSettings) { x.IgnoreFrom = list }, agentproto.InboxSetInput{IgnoreFrom: &list})
		})
		field(1, tx.BotsInboxOnly(), tx.BotsInboxOnlyNote(), func(list []string) {
			s.setBotInbox(tx, target, func(x *agentproto.InboxSettings) { x.OnlyFrom = list }, agentproto.InboxSetInput{OnlyFrom: &list})
		})
	})
	if info.Notices && info.Status == agentproto.NoticesOK {
		s.renderBotNoticeApps(c, p, card, tx, target)
	}
}

// renderBotNoticeAccess says that macOS keeps the notifications from Kong, and
// brings the user to the switch.
func (s *Controller) renderBotNoticeAccess(c *ui.Context, p kit.Palette, tx locales.Messages, target string) {
	st := &s.Bots.Inbox
	check := func(open bool) {
		st.busy++
		s.host.Bots().CheckInboxAsync(target, open, s.botInboxDone(tx, target, func() {}))
	}
	kit.SettingsRow(c, p, tx.BotsInboxAccess(), tx.BotsInboxAccessNote(), func() {
		ui.Row(c).Gap(8).Shrink(0).Children(func() {
			kit.SettingsButton(c, "bots-inbox-check", p, tx.BotsInboxCheck()).Disabled(st.busy > 0).OnClick(func() { check(false) })
			kit.SettingsButton(c, "bots-inbox-access", p, tx.BotsNotificationsOpenSettings()).Disabled(st.busy > 0).OnClick(func() { check(true) })
		})
	})
}

// botNamesField is a list of names, typed with commas.
type botNamesField struct {
	key, label, note, hint string
	text                   *string
	typed                  *bool
	save                   func([]string)
}

func (s *Controller) renderBotNames(c *ui.Context, p kit.Palette, tx locales.Messages, f botNamesField) {
	save := func() {
		if !*f.typed {
			return
		}
		list := []string{}
		for name := range strings.FieldsFuncSeq(*f.text, func(r rune) bool { return strings.ContainsRune(",，、;；\n", r) }) {
			if name = strings.TrimSpace(name); name != "" {
				list = append(list, name)
			}
		}
		*f.typed = false
		f.save(list)
	}
	ui.Column(c.Key(f.key)).FillWidth().MinWidth(0).Padding(10, 0).Gap(6).Children(func() {
		ui.Text(c, f.label).FontSize(kit.FontBody).TextColor(p.Text)
		ui.Text(c, f.note).FontSize(kit.FontLabel).TextColor(p.Muted)
		ui.Row(c).FillWidth().MinWidth(0).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Box(c).Grow(1).MinWidth(0).Children(func() {
				kit.SettingsTextField(c, f.key+"-field", f.text, f.label, f.hint, 0).FillWidth().
					OnChange(func() { *f.typed = true }).OnSubmit(save)
			})
			if *f.typed {
				kit.SettingsButton(c, f.key+"-save", p, tx.BotsKeySave()).OnClick(save)
			}
		})
	})
}

func (s *Controller) renderBotNoticeApps(c *ui.Context, p kit.Palette, card ui.Color, tx locales.Messages, target string) {
	st := &s.Bots.Inbox
	kit.SettingsHeading(c, p, tx.BotsInboxApps(), false)
	kit.SettingsCard(c, card, func() {
		apps := st.info.Apps
		if len(apps) == 0 {
			ui.Text(c, tx.BotsInboxAppsNone()).FontSize(kit.FontBody).LineHeight(1.45).TextColor(p.Muted).Padding(12, 0)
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
			s.renderBotNoticeApp(c, p, tx, target, app)
		}
		if more {
			kit.SettingsRule(c, p)
			ui.Row(c).FillWidth().Padding(9, 0).Children(func() {
				kit.SettingsButton(c, "bots-inbox-all", p, tx.BotsInboxAppsAll(len(st.info.Apps))).OnClick(func() { st.all = true })
			})
		}
	})
	kit.SettingsFootnote(c, p, tx.BotsInboxAppsNote())
}

// renderBotNoticeApp is an app with a switch, and below it its chats, each with
// its own.
func (s *Controller) renderBotNoticeApp(c *ui.Context, p kit.Palette, tx locales.Messages, target string, app agentproto.NoticeApp) {
	st := &s.Bots.Inbox
	off := slices.Contains(st.info.MutedApps, app.ID)
	detail := tx.BotsInboxCount(app.Count)
	ui.Column(c.Key("bots-inbox-app-" + app.ID)).FillWidth().MinWidth(0).Children(func() {
		kit.SettingsRow(c, p, app.Name, detail, func() {
			ui.Row(c).Gap(10).Shrink(0).AlignItems(ui.Center).Children(func() {
				if len(app.Chats) > 0 && !off {
					label := tx.BotsInboxChats(len(app.Chats))
					kit.SettingsButton(c, "bots-inbox-chats-"+app.ID, p, label).OnClick(func() {
						if st.open == app.ID {
							st.open = ""
						} else {
							st.open = app.ID
						}
					})
				}
				on := !off
				kit.SettingsSwitchKeyed(c.Key("bots-inbox-app-on-"+app.ID), &on).Label(app.Name).OnChange(func() {
					list := toggled(st.info.MutedApps, app.ID, !on)
					s.setBotInbox(tx, target, func(x *agentproto.InboxSettings) { x.MutedApps = list }, agentproto.InboxSetInput{MutedApps: &list})
				})
			})
		})
		if st.open != app.ID || off {
			return
		}
		ui.Column(c).FillWidth().MinWidth(0).Padding(0, 0, 8, 14).Children(func() {
			for _, chat := range app.Chats {
				key := app.ID + ":" + strings.ToLower(chat.Name)
				kit.SettingsRow(c, p, chat.Name, "", func() {
					on := !slices.Contains(st.info.MutedChats, key)
					kit.SettingsSwitchKeyed(c.Key("bots-inbox-chat-"+key), &on).Label(chat.Name).OnChange(func() {
						list := toggled(st.info.MutedChats, key, !on)
						s.setBotInbox(tx, target, func(x *agentproto.InboxSettings) { x.MutedChats = list }, agentproto.InboxSetInput{MutedChats: &list})
					})
				})
			}
		})
	})
}

// toggled is the list with or without a name.
func toggled(list []string, name string, in bool) []string {
	out := []string{}
	for _, x := range list {
		if x != name {
			out = append(out, x)
		}
	}
	if in {
		out = append(out, name)
	}
	return out
}
