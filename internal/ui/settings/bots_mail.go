package settings

import (
	"cmp"
	"slices"
	"strconv"
	"strings"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// renderBotMail is the mailboxes a computer follows for the user's bot.
func (s *page) renderBotMail(p kit.Palette, card style.Color, first bool) {
	tx, st := s.host.Tx(), &s.Bots.Inbox
	kit.SettingsHeadingRow(p, tx.BotsMail(), func() {
		ui.Box().Style(style.Grow(1))
		kit.SettingsHeaderActionButton("bots-mail-add", p, tx.BotsMailAdd()).OnClick(func() { st.form = &botMailForm{} })
	}, first)
	any := func() bool { return len(st.info.Mail) > 0 }
	adds := func() bool { return st.form != nil && st.form.ID == "" }
	kit.SettingsCard(card, func() {
		live.Show(any, func() {
			toggleRow(p, "bots-mail-on", tx.BotsMailSwitch(), tx.BotsMailSwitchNote(), func() bool { return !st.info.MailOff }, func(on bool) {
				off := !on
				s.setBotInbox(func(x *agentproto.InboxSettings) { x.MailOff = off }, agentproto.InboxSetInput{MailOff: &off})
			})
		})
		live.Each(func() []agentproto.MailAccount { return st.info.Mail }, func(a agentproto.MailAccount) string { return a.ID }, func(id string, a func() agentproto.MailAccount) {
			kit.SettingsRule(p)
			live.Show(func() bool { return st.form != nil && st.form.ID == id }, func() { s.renderBotMailForm(p) }, func() { s.renderBotMailbox(p, id, a) })
		})
		live.Show(adds, func() {
			live.Show(any, func() { kit.SettingsRule(p) })
			s.renderBotMailForm(p)
		})
		live.Show(func() bool { return !adds() && !any() }, func() { emptyNote(p, tx.BotsMailNone()) })
	})
}

func (s *page) renderBotMailbox(p kit.Palette, id string, a func() agentproto.MailAccount) {
	tx, st := s.host.Tx(), &s.Bots.Inbox
	state, color := live.Two(func() (string, style.Color) {
		a := a()
		switch {
		case st.info.MailOff:
			return tx.BotsMailPaused(), p.Muted
		case a.State == agentproto.MailConnected:
			return tx.BotsMailConnected(), p.Muted
		case a.State == agentproto.MailFailed:
			return tx.BotsMailFailed(a.Problem), p.Danger
		}
		return tx.BotsMailConnecting(), p.Muted
	})
	ui.Row().Style(style.Width(style.Fill), style.MinWidth(0), style.Padding(9, 0), style.Gap(10)).Children(func() {
		ui.Column().Style(style.Grow(1), style.Shrink(1), style.MinWidth(0), style.Gap(2)).Children(func() {
			ui.Text(live.Of(func() string { return a().Address })).Style(style.FontSize(kit.FontBody), style.TextColor(p.Text), style.SingleLine(true))
			ui.Text(state).Style(style.FontSize(kit.FontLabel), style.LineHeight(1.4), style.TextColor(color))
		})
		kit.SettingsButton("bots-mail-edit-"+id, p, tx.BotsMailEdit()).OnClick(func() { st.form = changeMailbox(a()) })
		kit.SettingsIconButton("bots-mail-remove-"+id, p, tx.BotsMailRemove()+" "+live.Read(func() string { return a().Address }), kit.WSTrashIcon).Tooltip(tx.BotsMailRemove()).OnClick(func() {
			s.host.OpenDeviceConfirmModal(tx.BotsMailRemoveTitle(a().Address), tx.BotsMailRemoveNote(), tx.BotsMailRemove(), func() {
				s.host.Bots().RemoveMailboxAsync(s.target, id, s.botInboxDone(func() {}))
			})
		})
	})
}

// changeMailbox is the form for a mailbox that is there.
func changeMailbox(a agentproto.MailAccount) *botMailForm {
	f := &botMailForm{MailAccountInput: agentproto.MailAccountInput{MailAccount: a}, imapPort: portText(a.IMAPPort), smtpPort: portText(a.SMTPPort), provider: mailOther}
	for _, o := range mailOffers() {
		if o.IMAP == a.IMAPHost {
			f.provider = o.ID
		}
	}
	f.servers = f.provider == mailOther
	return f
}

// saveBotMailForm signs in to the mailbox. What was typed stays when the server
// refuses it.
func (s *page) saveBotMailForm(f *botMailForm) {
	tx, st, target := s.host.Tx(), &s.Bots.Inbox, s.target
	if st.saving || !f.ready() {
		return
	}
	var ports [2]int
	for i, typed := range []string{f.imapPort, f.smtpPort} {
		typed = strings.TrimSpace(typed)
		n, err := strconv.Atoi(typed)
		if typed != "" && (err != nil || n < 1 || n > 65535) {
			f.err = tx.BotsMailPortBad()
			return
		}
		ports[i] = n
	}
	f.IMAPPort, f.SMTPPort = ports[0], ports[1]
	if o, ok := mailOffer(f.provider); ok && f.ID == "" {
		if !slices.Contains(o.Domains, f.domain()) && (o.ID == "gmail" || o.ID == "icloud") {
			f.IMAPHost, f.SMTPHost = o.IMAP, o.SMTP // an address of the user's own there
		}
	}
	st.saving, f.err = true, ""
	s.host.Bots().SaveMailboxAsync(target, f.MailAccountInput, func(info agentproto.BotInbox, err error) {
		if st.target != target {
			return
		}
		st.saving = false
		if err != nil {
			f.err = s.host.FormatBotError(err)
			return
		}
		if st.form == f {
			st.form = nil
		}
		s.takeBotInbox(info)
	})
}

// domain is what comes after the @ of the address as typed.
func (f *botMailForm) domain() string {
	_, domain, _ := strings.Cut(strings.ToLower(strings.TrimSpace(f.Address)), "@")
	return domain
}

func portText(n int) string {
	if n == 0 {
		return ""
	}
	return strconv.Itoa(n)
}

func (f *botMailForm) ready() bool {
	return strings.Contains(f.Address, "@") && (f.ID != "" || strings.TrimSpace(f.Password) != "")
}

// mailOther is the choice for a mail service the page does not name.
const mailOther = "other"

// mailOffers are the services the page offers by name.
func mailOffers() []agentproto.MailProvider {
	return slices.DeleteFunc(slices.Clone(agentproto.MailProviders), func(o agentproto.MailProvider) bool { return o.PasswordPage == "" })
}

func mailOffer(id string) (agentproto.MailProvider, bool) {
	list := mailOffers()
	if i := slices.IndexFunc(list, func(o agentproto.MailProvider) bool { return o.ID == id }); i >= 0 {
		return list[i], true
	}
	return agentproto.MailProvider{}, false
}

// mailSteps says what the password for Kong is called there, and how to make one.
func mailSteps(tx locales.Messages, id string) (password, how string) {
	switch id {
	case "gmail":
		return tx.BotsMailAppPassword(), tx.BotsMailHowGmail()
	case "icloud":
		return tx.BotsMailAppPassword(), tx.BotsMailHowIcloud()
	case "qq":
		return tx.BotsMailAuthCode(), tx.BotsMailHowQq()
	case "163":
		return tx.BotsMailAuthCode(), tx.BotsMailHow163()
	}
	return tx.BotsMailPassword(), ""
}

// renderBotMailPick asks which mail service the new mailbox is at.
func (s *page) renderBotMailPick(p kit.Palette, f *botMailForm) {
	tx, st := s.host.Tx(), &s.Bots.Inbox
	ui.Column().Style(style.Width(style.Fill), style.MinWidth(0), style.Padding(12, 0), style.Gap(12), style.Align(style.Start)).Children(func() {
		ui.Text(tx.BotsMailPick()).Style(style.FontSize(kit.FontBody), style.TextColor(p.Text))
		ui.Row().Style(style.Width(style.Fill), style.MinWidth(0), style.Gap(8), style.Wrap(true)).Children(func() {
			choice := func(id, name string) {
				b := ui.ButtonBase().Key("bots-mail-pick-"+id).Label(name).
					Style(style.MinHeight(44), style.Padding(6, 14, 6, 8), style.Gap(9), style.Radius(10), style.BorderWidth(1), style.BorderColor(p.Border),
						kit.Hovered(style.Background(p.Hover)), style.Pressed(style.Background(p.Pressed)))
				kit.ApplyHoverColorTransition(b)
				b.Children(func() {
					kit.RenderAppTile(id, name, 28)
					ui.Text(name).Style(style.FontSize(kit.FontBody), style.FontWeight(kit.WeightMedium), style.TextColor(p.Text), style.SingleLine(true))
				})
				b.OnClick(func() { f.provider = id })
			}
			for _, o := range mailOffers() {
				choice(o.ID, o.Name)
			}
			choice(mailOther, tx.BotsMailOther())
		})
		kit.SettingsButton("bots-mail-cancel", p, tx.BotsKeyCancel()).OnClick(func() { st.form = nil })
	})
}

// renderBotMailForm is the form that is open.
func (s *page) renderBotMailForm(p kit.Palette) {
	st := &s.Bots.Inbox
	f := live.Which(func() *botMailForm { return st.form })
	if f == nil {
		return
	}
	live.From(func() string { return f.provider }, func(provider string) {
		if provider == "" {
			s.renderBotMailPick(p, f)
			return
		}
		s.renderBotMailSignIn(p, f)
	})
}

func (s *page) renderBotMailSignIn(p kit.Palette, f *botMailForm) {
	c, tx, st := ui.Current(), s.host.Tx(), &s.Bots.Inbox
	offer, known := mailOffer(f.provider)
	password, how := mailSteps(tx, f.provider)
	example, note := "you@example.com", tx.BotsMailPasswordNote()
	if known {
		example, note = "you@"+offer.Domains[0], tx.BotsMailKept()
	}
	save := func() { s.saveBotMailForm(f) }
	typed := func() { f.err = "" }
	ui.Column().Style(style.Width(style.Fill), style.MinWidth(0), style.Padding(12, 0), style.Gap(12)).Children(func() {
		if f.ID == "" {
			labeled(p, tx.BotsMailAddress(), func() {
				kit.SettingsTextField("bots-mail-address", live.Field(func() *string { return &f.Address }), tx.BotsMailAddress(), example, 0).OnChange(typed).Style(style.Width(style.Fill)).AutoFocus()
			})
		} else {
			ui.Text(f.Address).Style(style.FontSize(kit.FontBody), style.TextColor(p.Text))
		}
		if known {
			ui.Column().Style(style.Width(style.Fill), style.MinWidth(0), style.Gap(8), style.Align(style.Start)).Children(func() {
				ui.Text(how).Style(style.FontSize(kit.FontBody), style.LineHeight(1.45), style.TextColor(p.Muted))
				kit.SettingsButton("bots-mail-page", p, tx.BotsMailOpenPage()).OnClick(func() { c.OpenURL(offer.PasswordPage) })
			})
		}
		labeled(p, password, func() {
			hint := ""
			if f.ID != "" {
				hint = tx.BotsMailPasswordKeep()
			}
			kit.SettingsTextField("bots-mail-password", live.Field(func() *string { return &f.Password }), password, hint, 0).Password(true).OnChange(typed).OnSubmit(save).Style(style.Width(style.Fill))
			ui.Text(note).Style(style.FontSize(kit.FontLabel), style.LineHeight(1.4), style.TextColor(p.Muted))
		})
		live.Show(func() bool { return f.servers }, func() { s.renderBotMailServers(p, f) })
		formProblem(p, func() string { return f.err })
		ui.Row().Style(style.Gap(8), style.Wrap(true)).Children(func() {
			kit.SettingsPrimaryButton("bots-mail-save", p, func() string {
				if st.saving {
					return tx.BotsMailSigningIn()
				}
				return tx.BotsMailSave()
			}).Disabled(live.Of(func() bool { return st.saving || !f.ready() })).OnClick(save)
			kit.SettingsButton("bots-mail-cancel", p, tx.BotsKeyCancel()).OnClick(func() { st.form = nil })
			live.Show(func() bool { return !known && !f.servers }, func() {
				kit.SettingsButton("bots-mail-servers", p, tx.BotsMailServers()).OnClick(func() { f.servers = true })
			})
		})
	})
}

// renderBotMailServers are the fields for a mail service the page does not know.
// They hint at what its address makes likely.
func (s *page) renderBotMailServers(p kit.Palette, f *botMailForm) {
	tx := s.host.Tx()
	field := func(key, name string, text *string, hint func() string) {
		kit.SettingsTextField(key, live.Field(func() *string { return text }), name, "", 0).Placeholder(live.Of(hint)).Style(style.Width(style.Fill))
	}
	server := func(key, name, at string, host, port *string, usual string) {
		ui.Row().Style(style.Width(style.Fill), style.MinWidth(0), style.Gap(8)).Children(func() {
			ui.Box().Style(style.Grow(1), style.Shrink(1), style.Basis(0), style.MinWidth(0)).Children(func() {
				labeled(p, name, func() {
					field(key, name, host, func() string { return at + "." + cmp.Or(f.domain(), "example.com") })
				})
			})
			ui.Box().Style(style.Width(76), style.NoShrink(true)).Children(func() {
				label := tx.BotsMailPort()
				labeled(p, label, func() { field(key+"-port", name+" "+label, port, func() string { return usual }) })
			})
		})
	}
	server("bots-mail-imap", tx.BotsMailIncoming(), "imap", &f.IMAPHost, &f.imapPort, "993")
	server("bots-mail-smtp", tx.BotsMailOutgoing(), "smtp", &f.SMTPHost, &f.smtpPort, "465")
	labeled(p, tx.BotsMailUser(), func() {
		field("bots-mail-user", tx.BotsMailUser(), &f.User, func() string { return tx.BotsMailUserHint() })
	})
}
