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

// renderBotMail is the mailboxes a computer follows for the user's bot.
func (s *Controller) renderBotMail(c *ui.Context, p kit.Palette, card ui.Color, tx locales.Messages, target string, first bool) {
	st := &s.Bots.Inbox
	kit.SettingsHeadingRow(c, p, tx.BotsMail(), func() {
		ui.Box(c).Grow(1)
		kit.SettingsHeaderActionButton(c, "bots-mail-add", p, tx.BotsMailAdd()).OnClick(func() { st.form = &botMailForm{} })
	}, first)
	kit.SettingsCard(c, card, func() {
		if len(st.info.Mail) > 0 {
			kit.SettingsRow(c, p, tx.BotsMailSwitch(), tx.BotsMailSwitchNote(), func() {
				on := !st.info.MailOff
				kit.SettingsSwitchKeyed(c.Key("bots-mail-on"), &on).Label(tx.BotsMailSwitch()).OnChange(func() {
					off := !on
					s.setBotInbox(tx, target, func(x *agentproto.InboxSettings) { x.MailOff = off }, agentproto.InboxSetInput{MailOff: &off})
				})
			})
		}
		for _, a := range st.info.Mail {
			kit.SettingsRule(c, p)
			if st.form != nil && st.form.ID == a.ID {
				s.renderBotMailForm(c, p, tx, target)
				continue
			}
			s.renderBotMailbox(c, p, tx, target, a)
		}
		switch {
		case st.form != nil && st.form.ID == "":
			if len(st.info.Mail) > 0 {
				kit.SettingsRule(c, p)
			}
			s.renderBotMailForm(c, p, tx, target)
		case len(st.info.Mail) == 0:
			ui.Text(c, tx.BotsMailNone()).FontSize(kit.FontBody).LineHeight(1.45).TextColor(p.Muted).Padding(12, 0)
		}
	})
}

func (s *Controller) renderBotMailbox(c *ui.Context, p kit.Palette, tx locales.Messages, target string, a agentproto.MailAccount) {
	st := &s.Bots.Inbox
	state, color := tx.BotsMailConnecting(), p.Muted
	switch {
	case st.info.MailOff:
		state = tx.BotsMailPaused()
	case a.State == agentproto.MailConnected:
		state = tx.BotsMailConnected()
	case a.State == agentproto.MailFailed:
		state, color = tx.BotsMailFailed(a.Problem), p.Danger
	}
	ui.Row(c.Key("bots-mail-"+a.ID)).FillWidth().MinWidth(0).Padding(9, 0).Gap(10).AlignItems(ui.Center).Children(func() {
		ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Gap(2).Children(func() {
			ui.Text(c, a.Address).FontSize(kit.FontBody).TextColor(p.Text).SingleLine().Ellipsis("…")
			ui.Text(c, state).FontSize(kit.FontLabel).LineHeight(1.4).TextColor(color)
		})
		kit.SettingsButton(c, "bots-mail-edit-"+a.ID, p, tx.BotsMailEdit()).OnClick(func() {
			f := &botMailForm{MailAccountInput: agentproto.MailAccountInput{MailAccount: a}, imapPort: portText(a.IMAPPort), smtpPort: portText(a.SMTPPort), provider: mailOther}
			for _, o := range mailOffers() {
				if o.IMAP == a.IMAPHost {
					f.provider = o.ID
				}
			}
			f.servers = f.provider == mailOther
			st.form = f
		})
		kit.SettingsIconButton(c, "bots-mail-remove-"+a.ID, p, tx.BotsMailRemove()+" "+a.Address, kit.WSTrashIcon).Tooltip(tx.BotsMailRemove()).OnClick(func() {
			s.host.OpenDeviceConfirmModal(tx.BotsMailRemoveTitle(a.Address), tx.BotsMailRemoveNote(), tx.BotsMailRemove(), func() {
				st.busy++
				s.host.Bots().RemoveMailboxAsync(target, a.ID, s.botInboxDone(tx, target, func() {}))
			})
		})
	})
}

// saveBotMailForm signs in to the mailbox. What was typed stays when the server
// refuses it.
func (s *Controller) saveBotMailForm(tx locales.Messages, target string) {
	st := &s.Bots.Inbox
	f := st.form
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
		_, domain, _ := strings.Cut(strings.ToLower(strings.TrimSpace(f.Address)), "@")
		if !slices.Contains(o.Domains, domain) && (o.ID == "gmail" || o.ID == "icloud") {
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
func (s *Controller) renderBotMailPick(c *ui.Context, p kit.Palette, tx locales.Messages) {
	st := &s.Bots.Inbox
	ui.Column(c.Key("bots-mail-pick")).FillWidth().MinWidth(0).Padding(12, 0).Gap(12).AlignItems(ui.Start).Children(func() {
		ui.Text(c, tx.BotsMailPick()).FontSize(kit.FontBody).TextColor(p.Text)
		ui.Row(c).FillWidth().MinWidth(0).Gap(8).Wrap().Children(func() {
			choice := func(id, name string) {
				b := ui.ButtonBase(c.Key("bots-mail-pick-"+id)).Row().MinHeight(44).Padding(6, 14, 6, 8).Gap(9).Radius(10).AlignItems(ui.Center).Border(1, p.Border).Label(name)
				if b.Pressed() {
					b.Background(p.Pressed)
				} else if kit.TouchHover(c, b) {
					b.Background(p.Hover)
				}
				kit.ApplyHoverColorTransition(c, b)
				b.Children(func() {
					kit.RenderAppTile(c, id, name, 28)
					ui.Text(c, name).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine()
				})
				b.OnClick(func() { st.form.provider = id })
			}
			for _, o := range mailOffers() {
				choice(o.ID, o.Name)
			}
			choice(mailOther, tx.BotsMailOther())
		})
		kit.SettingsButton(c, "bots-mail-cancel", p, tx.BotsKeyCancel()).OnClick(func() { st.form = nil })
	})
}

func (s *Controller) renderBotMailForm(c *ui.Context, p kit.Palette, tx locales.Messages, target string) {
	st := &s.Bots.Inbox
	f := st.form
	if f.provider == "" {
		s.renderBotMailPick(c, p, tx)
		return
	}
	offer, known := mailOffer(f.provider)
	password, how := mailSteps(tx, f.provider)
	example := "you@example.com"
	if known {
		example = "you@" + offer.Domains[0]
	}
	save := func() { s.saveBotMailForm(tx, target) }
	field := func(label string, grow float32, content func()) {
		ui.Column(c).FillWidth().Grow(grow).MinWidth(0).Gap(6).Children(func() {
			ui.Text(c, label).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(p.Text)
			content()
		})
	}
	server := func(key, name string, host, port *string, hint, portHint string) {
		ui.Row(c).FillWidth().MinWidth(0).Gap(8).Children(func() {
			ui.Box(c).Grow(1).Shrink(1).Basis(0).MinWidth(0).Children(func() {
				field(name, 1, func() { kit.SettingsTextField(c, key, host, name, hint, 0).FillWidth() })
			})
			ui.Box(c).Width(76).Shrink(0).Children(func() {
				label := tx.BotsMailPort()
				field(label, 0, func() { kit.SettingsTextField(c, key+"-port", port, name+" "+label, portHint, 0).FillWidth() })
			})
		})
	}
	ui.Column(c.Key("bots-mail-form")).FillWidth().MinWidth(0).Padding(12, 0).Gap(12).Children(func() {
		if f.ID == "" {
			field(tx.BotsMailAddress(), 0, func() {
				kit.SettingsTextField(c, "bots-mail-address", &f.Address, tx.BotsMailAddress(), example, 0).FillWidth().AutoFocus().OnChange(func() { f.err = "" })
			})
		} else {
			ui.Text(c, f.Address).FontSize(kit.FontBody).TextColor(p.Text)
		}
		if known {
			ui.Column(c.Key("bots-mail-how")).FillWidth().MinWidth(0).Gap(8).AlignItems(ui.Start).Children(func() {
				ui.Text(c, how).FontSize(kit.FontBody).LineHeight(1.45).TextColor(p.Muted)
				kit.SettingsButton(c, "bots-mail-page", p, tx.BotsMailOpenPage()).OnClick(func() { c.Services().OpenURL(offer.PasswordPage) })
			})
		}
		field(password, 0, func() {
			hint := ""
			if f.ID != "" {
				hint = tx.BotsMailPasswordKeep()
			}
			kit.SettingsTextField(c, "bots-mail-password", &f.Password, password, hint, 0).FillWidth().Password().OnChange(func() { f.err = "" }).OnSubmit(save)
			note := tx.BotsMailPasswordNote()
			if known {
				note = tx.BotsMailKept()
			}
			ui.Text(c, note).FontSize(kit.FontLabel).LineHeight(1.4).TextColor(p.Muted)
		})
		if f.servers {
			_, domain, _ := strings.Cut(strings.ToLower(strings.TrimSpace(f.Address)), "@")
			if domain == "" {
				domain = "example.com"
			}
			server("bots-mail-imap", tx.BotsMailIncoming(), &f.IMAPHost, &f.imapPort, "imap."+domain, "993")
			server("bots-mail-smtp", tx.BotsMailOutgoing(), &f.SMTPHost, &f.smtpPort, "smtp."+domain, "465")
			field(tx.BotsMailUser(), 0, func() {
				kit.SettingsTextField(c, "bots-mail-user", &f.User, tx.BotsMailUser(), tx.BotsMailUserHint(), 0).FillWidth()
			})
		}
		if f.err != "" {
			ui.Text(c, f.err).FontSize(kit.FontLabel).LineHeight(1.4).TextColor(p.Danger)
		}
		label := tx.BotsMailSave()
		if st.saving {
			label = tx.BotsMailSigningIn()
		}
		ui.Row(c).Gap(8).Wrap().AlignItems(ui.Center).Children(func() {
			kit.SettingsPrimaryButton(c, "bots-mail-save", p, label).Disabled(st.saving || !f.ready()).OnClick(save)
			kit.SettingsButton(c, "bots-mail-cancel", p, tx.BotsKeyCancel()).OnClick(func() { st.form = nil })
			if !known && !f.servers {
				kit.SettingsButton(c, "bots-mail-servers", p, tx.BotsMailServers()).OnClick(func() { f.servers = true })
			}
		})
	})
}
