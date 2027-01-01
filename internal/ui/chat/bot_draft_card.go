package chat

import (
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// botDraftEdit is a draft as the user is changing it.
type botDraftEdit struct {
	to, cc, bcc, subject, body string
	// base is the draft the fields were filled from.
	base    agentproto.BotDraft
	busy    bool
	problem string
	// menuProblem is set when the choice about drafts could not be saved.
	menuProblem bool
}

func (a *Controller) draftEdit(d agentproto.BotDraft) *botDraftEdit {
	if a.botDrafts == nil {
		a.botDrafts = map[string]*botDraftEdit{}
	}
	ed := a.botDrafts[d.ID]
	if ed == nil {
		ed = &botDraftEdit{base: d, to: strings.Join(d.To, ", "), cc: strings.Join(d.Cc, ", "), bcc: strings.Join(d.Bcc, ", "), subject: d.Subject, body: d.Body}
		a.botDrafts[d.ID] = ed
	}
	return ed
}

// answer is what the user changed, for the computer that keeps the draft.
func (ed *botDraftEdit) answer(send bool) agentproto.BotDraftAnswerInput {
	in := agentproto.BotDraftAnswerInput{DraftID: ed.base.ID, Send: send}
	if !send {
		return in
	}
	people := func(text string, before []string) *[]string {
		if text == strings.Join(before, ", ") {
			return nil
		}
		list := splitRecipients(text)
		return &list
	}
	in.To, in.Cc, in.Bcc = people(ed.to, ed.base.To), people(ed.cc, ed.base.Cc), people(ed.bcc, ed.base.Bcc)
	if ed.subject != ed.base.Subject {
		in.Subject = &ed.subject
	}
	if ed.body != ed.base.Body {
		in.Body = &ed.body
	}
	return in
}

// splitRecipients reads addresses set apart by commas, semicolons, or lines.
// A comma inside quotes belongs to the name.
func splitRecipients(text string) []string {
	quoted := false
	parts := strings.FieldsFunc(text, func(r rune) bool {
		if r == '"' {
			quoted = !quoted
		}
		return !quoted && (r == ',' || r == ';' || r == '\n')
	})
	for i := range parts {
		parts[i] = strings.TrimSpace(parts[i])
	}
	return slices.DeleteFunc(parts, func(s string) bool { return s == "" })
}

// draft shows mail or a message that waits for the user, to change and send, or
// to discard, and then what became of it in a few lines.
func (r botRow) draft() {
	about := live.Of(func() agentproto.BotDraft { return *r.about().Draft })
	id := about().ID
	live.Sync(func() {
		if about().State != agentproto.BotDraftOpen {
			delete(r.botDrafts, id)
		}
	})
	card := draftCard{r, id, about, func() *botDraftEdit { return r.draftEdit(about()) }}
	d := about()
	r.botCard(botCard{
		key: "bot-draft-" + id, fresh: r.fresh(),
		lead: func() { kit.RenderAppTile(d.CatalogID, d.App, 36) },
		says: card.says,
		beside: func() {
			live.Show(card.open, card.choice)
		},
		body:    card.fields,
		buttons: card.buttons,
	})
}

// draftCard is the card of a draft.
type draftCard struct {
	botRow
	ID   string
	now  func() agentproto.BotDraft
	edit func() *botDraftEdit
}

func (d draftCard) open() bool { return d.now().State == agentproto.BotDraftOpen }

func (d draftCard) bot() (agentchat.BotEntry, bool) { return d.Host.Bots().FindByChat(d.sid()) }

func (d draftCard) says() botCardSays {
	tx, is := d.Tx, d.now()
	switch is.State {
	case agentproto.BotDraftOpen:
		says := botCardSays{title: is.App, text: is.Account, problem: d.edit().problem}
		if d.edit().menuProblem {
			says.problem = tx.BotsDraftChoiceFailed()
		}
		return says
	case agentproto.BotDraftDiscarded:
		return botCardSays{title: kit.FirstNonEmptyString(is.Subject, is.App), text: strings.TrimSpace(is.Body), ended: tx.BotsDraftDiscarded()}
	}
	return botCardSays{title: kit.FirstNonEmptyString(is.Subject, is.App), text: strings.TrimSpace(is.Body), ended: draftSentLabel(tx, is), good: true}
}

func (d draftCard) fields() {
	tx, size, is := d.Tx, d.cardText(), d.now()
	busy := live.Of(func() bool { return d.edit().busy })
	field := func(key, label string, value func(*botDraftEdit) *string) {
		ui.Row().Style(s.MinWidth(0), s.Gap(8)).Children(func() {
			ui.Text(label).Style(s.FontSize(size), s.TextColor(d.Tones.Tertiary), s.Width(56), s.SingleLine(true), s.NoShrink(true))
			kit.Sentences(kit.SettingsTextField("bot-draft-"+key+"-"+d.ID, live.Field(func() *string { return value(d.edit()) }), label, "", 0)).
				Style(s.Grow(1), s.Basis(0), s.MinWidth(0), s.FontSize(size)).Disabled(busy)
		})
	}
	quiet := func(text string) ui.Element {
		return ui.Text(text).Style(s.FontSize(size), s.TextColor(d.Tones.Secondary))
	}
	email := is.Kind == agentproto.BotDraftEmail
	switch {
	case email && is.Reply && len(is.To)+len(is.Cc)+len(is.Bcc) == 0:
		quiet(tx.BotsDraftReplies())
	case email:
		field("to", tx.BotsDraftTo(), func(ed *botDraftEdit) *string { return &ed.to })
		if len(is.Cc) > 0 {
			field("cc", tx.BotsDraftCc(), func(ed *botDraftEdit) *string { return &ed.cc })
		}
		if len(is.Bcc) > 0 {
			field("bcc", tx.BotsDraftBcc(), func(ed *botDraftEdit) *string { return &ed.bcc })
		}
	default:
		quiet(tx.BotsDraftToName(kit.FirstNonEmptyString(is.ToName, strings.Join(is.To, ", ")))).Style(s.SingleLine(true))
	}
	if email && !is.Reply {
		field("subject", tx.BotsDraftSubject(), func(ed *botDraftEdit) *string { return &ed.subject })
	}
	kit.SettingsTextArea("bot-draft-body-"+d.ID, live.Field(func() *string { return &d.edit().body }), tx.BotsDraftText(), 84, 320).
		MaxLength(agentproto.MaxBotDraftBodyRunes).Style(s.FontSize(size), s.TextColor(d.P.Text)).Disabled(busy)
	d.files(is.Files)
}

func (d draftCard) files(names []string) {
	if len(names) == 0 {
		return
	}
	ui.Row().Style(s.MinWidth(0), s.Gap(6), s.Wrap(true)).Children(func() {
		for _, name := range names {
			ui.Row().Style(s.MinWidth(0), s.MaxWidth(240), s.Height(24), s.Padding(0, 8), s.Gap(5), s.Radius(6), s.Background(d.T.Text.Alpha(.05))).Children(func() {
				kit.AgentPaperclipIcon.DrawView(11, d.Tones.Secondary, 0, true).Style(s.NoShrink(true))
				ui.Text(name).Style(s.FontSize(d.Host.ScaledDocFont(kit.FontLabel)), s.TextColor(d.Tones.Secondary), s.SingleLine(true), s.MinWidth(0))
			})
		}
	})
}

func (d draftCard) buttons() []cardButton {
	tx, is, ed := d.Tx, d.now(), d.edit()
	away := func() bool {
		e, ok := d.bot()
		return !ok || e.Offline || d.edit().busy
	}
	empty := func() bool {
		ed := d.edit()
		return strings.TrimSpace(ed.body) == "" && len(ed.base.Files) == 0 && !ed.base.Reply ||
			ed.base.Kind == agentproto.BotDraftEmail && !ed.base.Reply && strings.TrimSpace(ed.to+ed.cc+ed.bcc) == ""
	}
	answer := func(send bool) func() {
		return func() {
			ed := d.edit()
			ed.busy, ed.problem = true, ""
			e, _ := d.bot()
			d.Host.Bots().AnswerDraftAsync(e, ed.answer(send), func(err error) {
				ed.busy = false
				if err != nil {
					ed.problem = err.Error()
				}
			})
		}
	}
	send := tx.BotsDraftSend()
	switch {
	case ed.busy:
		send = tx.BotsDraftSending()
	case ed.problem != "":
		send = tx.BotsDraftRetry()
	case is.Kind == agentproto.BotDraftMessage:
		send = tx.BotsDraftSendMessage()
	}
	return []cardButton{
		{"bot-draft-send-" + d.ID, send, true, func() bool { return away() || empty() }, answer(true)},
		{"bot-draft-discard-" + d.ID, tx.BotsDraftDiscard(), false, away, answer(false)},
	}
}

// choice says that the draft needs the user's approval. Its menu turns drafts
// off for this bot, and back on.
func (d draftCard) choice() {
	tones, label := d.Tones, d.Tx.BotsDraftNeedsApproval()
	btn := ui.ButtonBase().Style(s.Height(kit.WorkspaceControlSize(24)), s.Padding(0, 8), s.Gap(4), s.Radius(6), s.NoShrink(true),
		kit.Hovered(s.Background(d.P.Hover)), s.Pressed(s.Background(d.P.Hover))).Label(label).
		Disabled(live.Of(func() bool { e, _ := d.bot(); return e.ID == "" || e.Offline }))
	btn.Children(func() {
		ui.Text(label).Style(s.FontSize(d.Host.ScaledDocFont(kit.FontLabel)), s.TextColor(tones.Secondary), s.SingleLine(true))
		kit.WSChevronDownIcon.DrawView(9, tones.Tertiary, 0, true)
	})
	choose := func(off bool) func() {
		return func() {
			e, _ := d.bot()
			ed := d.edit()
			ed.menuProblem = false
			d.Host.Bots().UpsertAsync(e.ServerID, agentproto.BotUpsertInput{ID: e.ID, DraftsOff: &off}, func(_ agentproto.BotView, err error) { ed.menuProblem = err != nil })
		}
	}
	d.Host.AttachAdaptiveMenuButtonLazy(d.P, btn, "bot-draft-choice-menu-"+d.ID, label, func() []kit.ActionSheetItem {
		e, _ := d.bot()
		return []kit.ActionSheetItem{
			{Label: label, Checked: !e.DraftsOff, Run: choose(false)},
			{Label: d.Tx.BotsDraftDisable(e.Name), Checked: e.DraftsOff, Run: choose(true)},
		}
	})
}

func draftSentLabel(tx locales.Messages, d agentproto.BotDraft) string {
	to := kit.FirstNonEmptyString(d.ToName, strings.Join(d.To, ", "))
	if to == "" {
		return tx.BotsDraftSent()
	}
	return tx.BotsDraftSentTo(to)
}
