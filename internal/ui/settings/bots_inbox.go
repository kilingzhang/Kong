package settings

import (
	"slices"
	"strconv"
	"strings"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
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
	botRead
	info   agentproto.BotInbox
	names  [2]string // the two lists of names as typed
	typed  [2]bool
	open   string // the app whose chats show
	all    bool
	form   *botMailForm
	saving bool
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
	s.goTo(pageRef{index: s.Nav.Selected, subpage: botsInboxPage, target: s.botComputerTarget()})
}

func (s *Controller) readBotInbox(target string) {
	readBots(s, &s.Bots.Inbox.botRead, target, s.host.Bots().InboxAsync, s.takeBotInbox, s.readBotInbox)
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
func (s *page) setBotInbox(show func(*agentproto.InboxSettings), in agentproto.InboxSetInput) {
	st := &s.Bots.Inbox
	before := st.info
	show(&st.info.InboxSettings)
	s.host.Bots().SetInboxAsync(s.target, in, s.botInboxDone(func() { st.info = before }))
}

// botInboxDone takes the computer's answer to a change.
func (s *page) botInboxDone(undo func()) func(agentproto.BotInbox, error) {
	return botChange(s.Controller, &s.Bots.Inbox.botRead, s.target, s.host.Tx().BotsInbox(), undo, s.takeBotInbox)
}

func (s *page) botInboxSettings(p kit.Palette, card style.Color) {
	tx, st := s.host.Tx(), &s.Bots.Inbox
	live.Sync(func() {
		if st.target != s.target {
			*st = botInboxState{botRead: botRead{target: s.target}}
		}
		if !st.loaded && !st.loading {
			s.readBotInbox(s.target)
		}
	})
	live.Show(func() bool { return !st.loaded || st.err != "" }, func() { kit.SettingsHeading(p, tx.BotsInbox(), true) })
	s.onceRead(p, card, &st.botRead, s.readBotInbox, func() {
		live.From(func() bool { return st.info.Status != agentproto.NoticesUnsupported }, func(notices bool) {
			if notices {
				s.renderBotNotices(p, card)
			}
			s.renderBotMail(p, card, !notices)
		})
		kit.SettingsHeading(p, tx.BotsInboxDoes(), false)
		kit.SettingsCard(card, func() {
			toggleRow(p, "bots-inbox-work", tx.BotsInboxWork(), tx.BotsInboxWorkNote(), func() bool { return !st.info.JustTell }, func(on bool) {
				off := !on
				s.setBotInbox(func(x *agentproto.InboxSettings) { x.JustTell = off }, agentproto.InboxSetInput{JustTell: &off})
			})
		})
		kit.SettingsFootnote(p, tx.BotsInboxNote())
	})
}

func (s *page) renderBotNotices(p kit.Palette, card style.Color) {
	tx, st := s.host.Tx(), &s.Bots.Inbox
	kit.SettingsHeading(p, tx.BotsInboxNotices(), true)
	kit.SettingsCard(card, func() {
		toggleRow(p, "bots-inbox-notices", tx.BotsInboxNoticesSwitch(), tx.BotsInboxNoticesNote(), func() bool { return st.info.Notices }, func(on bool) {
			s.setBotInbox(func(x *agentproto.InboxSettings) { x.Notices = on }, agentproto.InboxSetInput{Notices: &on})
		})
		type state struct {
			on     bool
			status string
		}
		live.From(func() state { return state{st.info.Notices, st.info.Status} }, func(now state) {
			if !now.on {
				return
			}
			switch now.status {
			case agentproto.NoticesNeedAccess:
				kit.SettingsRule(p)
				s.botAccessButtons(p, "bots-inbox", tx.BotsInboxAccess(), tx.BotsInboxAccessNote(), st.isBusy, func(open bool) {
					s.host.Bots().CheckInboxAsync(s.target, open, s.botInboxDone(func() {}))
				})
				return
			case agentproto.NoticesFailed:
				kit.SettingsRule(p)
				kit.SettingsRow(p, tx.BotsInboxNoticesFailed(), tx.BotsInboxNoticesFailedNote(), nil)
			}
			for i, f := range []struct {
				label, note string
				save        func(list []string)
			}{
				{tx.BotsInboxIgnore(), tx.BotsInboxIgnoreNote(), func(list []string) {
					s.setBotInbox(func(x *agentproto.InboxSettings) { x.IgnoreFrom = list }, agentproto.InboxSetInput{IgnoreFrom: &list})
				}},
				{tx.BotsInboxOnly(), tx.BotsInboxOnlyNote(), func(list []string) {
					s.setBotInbox(func(x *agentproto.InboxSettings) { x.OnlyFrom = list }, agentproto.InboxSetInput{OnlyFrom: &list})
				}},
			} {
				kit.SettingsRule(p)
				s.renderBotNames(p, botNamesField{
					key: "bots-inbox-names-" + strconv.Itoa(i), label: f.label, note: f.note, hint: tx.BotsInboxNamesHint(),
					text: &st.names[i], typed: &st.typed[i], save: f.save,
				})
			}
		})
	})
	live.Show(func() bool { return st.info.Notices && st.info.Status == agentproto.NoticesOK }, func() { s.renderBotNoticeApps(p, card) })
}

// botAccessButtons says that macOS keeps something from Kong: one button looks
// whether it still does, the other brings the user to the switch.
func (s *page) botAccessButtons(p kit.Palette, key, title, note string, busy func() bool, check func(open bool)) {
	tx := s.host.Tx()
	kit.SettingsRow(p, title, note, func() {
		ui.Row().Style(style.Gap(8), style.NoShrink(true)).Children(func() {
			kit.SettingsButton(key+"-check", p, tx.BotsInboxCheck()).Disabled(live.Of(busy)).OnClick(func() { check(false) })
			kit.SettingsButton(key+"-access", p, tx.BotsNotificationsOpenSettings()).Disabled(live.Of(busy)).OnClick(func() { check(true) })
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

func (s *page) renderBotNames(p kit.Palette, f botNamesField) {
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
	ui.Column().Style(style.Width(style.Fill), style.MinWidth(0), style.Padding(10, 0), style.Gap(6)).Children(func() {
		ui.Text(f.label).Style(style.FontSize(kit.FontBody), style.TextColor(p.Text))
		ui.Text(f.note).Style(style.FontSize(kit.FontLabel), style.TextColor(p.Muted))
		ui.Row().Style(style.Width(style.Fill), style.MinWidth(0), style.Gap(8)).Children(func() {
			ui.Box().Style(style.Grow(1), style.MinWidth(0)).Children(func() {
				kit.SettingsTextField(f.key+"-field", live.Field(func() *string { return f.text }), f.label, f.hint, 0).
					OnChange(func() { *f.typed = true }).OnSubmit(save).Style(style.Width(style.Fill))
			})
			live.Show(func() bool { return *f.typed }, func() {
				kit.SettingsButton(f.key+"-save", p, s.host.Tx().BotsKeySave()).OnClick(save)
			})
		})
	})
}

// firstApps are the apps a list shows: a few of them until the user asks for
// all.
func firstApps[T any](apps []T, all bool) []T {
	if all || len(apps) <= shownNoticeApps {
		return apps
	}
	return apps[:shownNoticeApps]
}

// allApps is the line below a list of apps that brings the rest of them.
func (s *page) allApps(p kit.Palette, key string, count func() int, all *bool) {
	live.Show(func() bool { return !*all && count() > shownNoticeApps }, func() {
		kit.SettingsRule(p)
		ui.Row().Style(style.Width(style.Fill), style.Padding(9, 0)).Children(func() {
			kit.SettingsButton(key, p, func() string { return s.host.Tx().BotsInboxAppsAll(count()) }).OnClick(func() { *all = true })
		})
	})
}

func (s *page) renderBotNoticeApps(p kit.Palette, card style.Color) {
	tx, st := s.host.Tx(), &s.Bots.Inbox
	kit.SettingsHeading(p, tx.BotsInboxApps(), false)
	kit.SettingsCard(card, func() {
		live.Show(func() bool { return len(st.info.Apps) == 0 }, func() { emptyNote(p, tx.BotsInboxAppsNone()) })
		ruled(p, func() []agentproto.NoticeApp { return firstApps(st.info.Apps, st.all) }, func(app agentproto.NoticeApp) string { return app.ID }, func(_ string, app func() agentproto.NoticeApp) {
			s.renderBotNoticeApp(p, app)
		})
		s.allApps(p, "bots-inbox-all", func() int { return len(st.info.Apps) }, &st.all)
	})
	kit.SettingsFootnote(p, tx.BotsInboxAppsNote())
}

// renderBotNoticeApp is an app with a switch, and below it its chats, each with
// its own.
func (s *page) renderBotNoticeApp(p kit.Palette, app func() agentproto.NoticeApp) {
	tx, st := s.host.Tx(), &s.Bots.Inbox
	type facts struct{ id, name string }
	live.From(func() facts { a := app(); return facts{a.ID, a.Name} }, func(a facts) {
		on := func() bool { return !slices.Contains(st.info.MutedApps, a.id) }
		kit.SettingsRow(p, a.name, func() string { return tx.BotsInboxCount(app().Count) }, func() {
			ui.Row().Style(style.Gap(10), style.NoShrink(true)).Children(func() {
				live.Show(func() bool { return on() && len(app().Chats) > 0 }, func() {
					kit.SettingsButton("bots-inbox-chats-"+a.id, p, func() string { return tx.BotsInboxChats(len(app().Chats)) }).OnClick(func() {
						if st.open == a.id {
							st.open = ""
						} else {
							st.open = a.id
						}
					})
				})
				toggle("bots-inbox-app-on-"+a.id, a.name, on, func(on bool) {
					list := toggled(st.info.MutedApps, a.id, !on)
					s.setBotInbox(func(x *agentproto.InboxSettings) { x.MutedApps = list }, agentproto.InboxSetInput{MutedApps: &list})
				})
			})
		})
		live.Show(func() bool { return on() && st.open == a.id }, func() {
			ui.Column().Style(style.Width(style.Fill), style.MinWidth(0), style.Padding(0, 0, 8, 14)).Children(func() {
				live.Each(func() []agentproto.NoticeChat { return app().Chats }, func(chat agentproto.NoticeChat) string { return chat.Name }, func(name string, _ func() agentproto.NoticeChat) {
					key := a.id + ":" + strings.ToLower(name)
					toggleRow(p, "bots-inbox-chat-"+key, name, "", func() bool { return !slices.Contains(st.info.MutedChats, key) }, func(on bool) {
						list := toggled(st.info.MutedChats, key, !on)
						s.setBotInbox(func(x *agentproto.InboxSettings) { x.MutedChats = list }, agentproto.InboxSetInput{MutedChats: &list})
					})
				})
			})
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
