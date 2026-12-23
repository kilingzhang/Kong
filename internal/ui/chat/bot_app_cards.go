package chat

import (
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/locales"
)

// Cards in a bot's chat about the user's apps: Connect for an app that needs
// the user, and the draft of mail or a message.

const (
	botConnectSource = "bot_connect_card"
	botDraftSource   = "bot_draft_card"
)

// botCardEvents are the events whose cards stay where the bot asked.
var botCardEvents = []string{
	agentproto.BotEventConnect, agentproto.BotEventDraft, agentproto.BotEventSecret, agentproto.BotEventDevice,
	agentproto.BotEventHandover,
}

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

// botCardOf names the card an event changes and what draws it, "" for any other event.
func botCardOf(it *AgentRenderItem) (id, source string) {
	kind := botEvent(it)
	if kind == "" || it.SchedulerEvent.Bot == nil {
		return "", ""
	}
	switch d := it.SchedulerEvent.Bot; {
	case kind == agentproto.BotEventDraft && d.Draft != nil:
		return "bot-draft-" + d.Draft.ID, botDraftSource
	case kind == agentproto.BotEventSecret && d.Secret != nil:
		return "bot-secret-" + d.Secret.ID, botSecretSource
	case kind == agentproto.BotEventDevice && d.Device != nil:
		return "bot-device-" + d.Device.ID, botDeviceSource
	case kind == agentproto.BotEventHandover && d.Handover != nil:
		return "bot-handover-" + d.Handover.ID, botHandoverSource
	}
	return "", ""
}

// newestBotCards returns each card as its last event has it. A card stays
// where the bot made it, so later events only change it.
func newestBotCards(items []*AgentRenderItem) map[string]*AgentRenderItem {
	var out map[string]*AgentRenderItem
	for _, it := range items {
		if id, _ := botCardOf(it); id != "" {
			if out == nil {
				out = map[string]*AgentRenderItem{}
			}
			out[id] = it
		}
	}
	return out
}

// botAppCard makes the row of a card. It is nil for an event that only
// changes a card shown before.
func botAppCard(it *AgentRenderItem, newest map[string]*AgentRenderItem) *AgentRenderItem {
	d := it.SchedulerEvent.Bot
	row := &AgentRenderItem{TurnID: it.TurnID, Kind: agentproto.TurnItemKindNotification, Status: "completed", Completed: true, SchedulerEvent: it.SchedulerEvent}
	id, source := botCardOf(it)
	switch {
	case d != nil && d.Connect != nil:
		row.ID, row.Source = "bot-connect-"+agentchat.ItemKey(it), botConnectSource
	case newest[id] != nil:
		row.ID, row.Source = id, source
		row.SchedulerEvent = newest[id].SchedulerEvent
		delete(newest, row.ID)
	default:
		return nil
	}
	return row
}

// renderBotConnect lets the user sign in to an app the bot needs. The card
// shows where the app stands now, not where it stood when the bot asked.
func (a *Controller) renderBotConnect(c *ui.Context, args botTimelineRowArgs) {
	tx := args.Tx
	card := *args.Item.SchedulerEvent.Bot.Connect
	bots := a.Host.Bots()
	e, ok := bots.FindByChat(args.Session.ID)
	app, have := bots.App(e.ServerID, card.AppID)
	acc, _ := app.Account(card.AccountID)
	signIn, busy := bots.AppSignIn(e.ServerID, card.AppID, acc.ID)
	out := botCard{key: "bot-connect-" + args.Item.ID, title: card.Name, lead: func() {
		tile := ui.ButtonBase(c.Key("bot-connect-open")).Size(36, 36).Radius(9).Shrink(0).Label(card.Name).Tooltip(card.Name).Disabled(!have).DimDisabled(false)
		tile.Children(func() { kit.RenderAppTile(c, card.CatalogID, card.Name, 36) })
		tile.OnClick(func() { a.Host.OpenBotApp(e.ServerID, card.AppID) })
	}}
	action, primary := "", false
	run := func() { a.Host.ConnectBotApp(e.ServerID, card.AppID, acc.ID) }
	switch {
	case !ok || !have:
		out.ended = tx.BotsAppsRemoved()
	case busy && signIn.URL != "" && !signIn.Finishing:
		out.text, action = tx.BotsAppsInBrowser(), tx.BotsAppsReopen()
		run = func() { bots.ReopenAppSignIn(e.ServerID, card.AppID, acc.ID) }
	case busy, acc.State == agentproto.BotAppConnecting:
		out.text = tx.BotsAppsConnecting()
	case acc.State == agentproto.BotAppReady:
		out.ended, out.good = tx.BotsAppsReady(), true
	case acc.State == agentproto.BotAppFailed:
		out.text, action = tx.BotsAppsFailed(), tx.BotsAppsTryAgain()
	default:
		out.text, action, primary = tx.BotsAppsConnectWhy(e.Name), tx.BotsAppsConnect(), true
	}
	if action != "" {
		out.buttons = func() {
			kit.ChatButton(c, "bot-connect-go-"+args.Item.ID, action, primary).Disabled(e.Offline).OnClick(func() {
				a.Host.TouchHapticSelection(c)
				run()
			})
		}
	}
	a.renderBotCard(c, args, out)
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

// renderBotDraft shows mail or a message that waits for the user, to change
// and send, or to discard.
func (a *Controller) renderBotDraft(c *ui.Context, args botTimelineRowArgs) {
	p, tones, tx := args.P, args.Tones, args.Tx
	d := *args.Item.SchedulerEvent.Bot.Draft
	bots := a.Host.Bots()
	e, ok := bots.FindByChat(args.Session.ID)
	size := a.cardText(c)
	email := d.Kind == agentproto.BotDraftEmail
	if d.State != agentproto.BotDraftOpen {
		delete(a.botDrafts, d.ID)
		a.renderBotDraftDone(c, args, d)
		return
	}
	ed := a.draftEdit(d)
	card := botCard{key: "bot-draft-" + d.ID, title: d.App, problem: ed.problem, lead: func() { kit.RenderAppTile(c, d.CatalogID, d.App, 36) }}
	if d.Account != "" {
		card.text = d.Account
	}
	if ed.menuProblem {
		card.problem = tx.BotsDraftChoiceFailed()
	}
	card.beside = func() { a.renderDraftChoice(c, args, e, ed) }
	card.body = func() {
		field := func(key, label string, value *string) {
			ui.Row(c).FillWidth().MinWidth(0).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, label).FontSize(size).TextColor(tones.Tertiary).Width(56).SingleLine().Shrink(0)
				kit.SettingsTextField(c, "bot-draft-"+key+"-"+d.ID, value, label, "", 0).Grow(1).MinWidth(0).FontSize(size).Disabled(ed.busy)
			})
		}
		switch {
		case email && d.Reply && len(d.To)+len(d.Cc)+len(d.Bcc) == 0:
			ui.Text(c, tx.BotsDraftReplies()).FontSize(size).TextColor(tones.Secondary)
		case email:
			field("to", tx.BotsDraftTo(), &ed.to)
			if len(d.Cc) > 0 {
				field("cc", tx.BotsDraftCc(), &ed.cc)
			}
			if len(d.Bcc) > 0 {
				field("bcc", tx.BotsDraftBcc(), &ed.bcc)
			}
		default:
			ui.Text(c, tx.BotsDraftToName(kit.FirstNonEmptyString(d.ToName, strings.Join(d.To, ", ")))).FontSize(size).TextColor(tones.Secondary).SingleLine().Ellipsis("…")
		}
		if email && !d.Reply {
			field("subject", tx.BotsDraftSubject(), &ed.subject)
		}
		kit.SettingsTextArea(c, "bot-draft-body-"+d.ID, &ed.body, tx.BotsDraftText(), 84, 320).FontSize(size + .5).TextColor(p.Text).
			MaxLength(agentproto.MaxBotDraftBodyRunes).Disabled(ed.busy)
		a.renderDraftFiles(c, args, d)
	}
	card.buttons = func() { a.renderDraftButtons(c, args, e, ed, !ok || e.Offline) }
	a.renderBotCard(c, args, card)
}

func (a *Controller) renderDraftFiles(c *ui.Context, args botTimelineRowArgs, d agentproto.BotDraft) {
	if len(d.Files) == 0 {
		return
	}
	ui.Row(c).FillWidth().MinWidth(0).Gap(6).Wrap().Children(func() {
		for i, name := range d.Files {
			ui.Row(c.Key(i)).MinWidth(0).MaxWidth(240).Height(24).Padding(0, 8).Gap(5).Radius(6).AlignItems(ui.Center).Background(args.T.Text.Alpha(.05)).Children(func() {
				kit.AgentPaperclipIcon.DrawView(c, 11, args.Tones.Secondary, 0, true).Shrink(0)
				ui.Text(c, name).FontSize(a.Host.ScaledDocFont(kit.FontLabel)).TextColor(args.Tones.Secondary).SingleLine().Ellipsis("…").MinWidth(0)
			})
		}
	})
}

func (a *Controller) renderDraftButtons(c *ui.Context, args botTimelineRowArgs, e agentchat.BotEntry, ed *botDraftEdit, away bool) {
	tx := args.Tx
	d := ed.base
	answer := func(send bool) func() {
		return func() {
			a.Host.TouchHapticSelection(c)
			ed.busy, ed.problem = true, ""
			a.Host.Bots().AnswerDraftAsync(e, ed.answer(send), func(err error) {
				ed.busy = false
				if err != nil {
					ed.problem = err.Error()
				}
			})
		}
	}
	send := tx.BotsDraftSend()
	if d.Kind == agentproto.BotDraftMessage {
		send = tx.BotsDraftSendMessage()
	}
	empty := strings.TrimSpace(ed.body) == "" && len(d.Files) == 0 && !d.Reply ||
		d.Kind == agentproto.BotDraftEmail && !d.Reply && strings.TrimSpace(ed.to+ed.cc+ed.bcc) == ""
	if ed.problem != "" {
		send = tx.BotsDraftRetry()
	}
	if ed.busy {
		send = tx.BotsDraftSending()
	}
	kit.ChatButton(c, "bot-draft-send-"+d.ID, send, true).Disabled(away || ed.busy || empty).OnClick(answer(true))
	kit.ChatButton(c, "bot-draft-discard-"+d.ID, tx.BotsDraftDiscard(), false).Disabled(away || ed.busy).OnClick(answer(false))
}

// renderDraftChoice says that the draft needs the user's approval. Its menu
// turns drafts off for this bot, and back on.
func (a *Controller) renderDraftChoice(c *ui.Context, args botTimelineRowArgs, e agentchat.BotEntry, ed *botDraftEdit) {
	tones, tx := args.Tones, args.Tx
	label := tx.BotsDraftNeedsApproval()
	btn := ui.ButtonBase(c.Key("bot-draft-choice-"+ed.base.ID)).Row().Height(a.Host.TouchControlSize(c, 24)).Padding(0, 8).Gap(4).Radius(6).AlignItems(ui.Center).Shrink(0).
		Label(label).Disabled(e.ID == "" || e.Offline)
	if kit.TouchHover(c, btn) || btn.Pressed() {
		btn.Background(args.P.Hover)
	}
	btn.Children(func() {
		ui.Text(c, label).FontSize(a.Host.ScaledDocFont(kit.FontLabel)).TextColor(tones.Secondary).SingleLine()
		kit.WSChevronDownIcon.DrawView(c, 9, tones.Tertiary, 0, true)
	})
	choose := func(off bool) func() {
		return func() {
			ed.menuProblem = false
			a.Host.Bots().UpsertAsync(e.ServerID, agentproto.BotUpsertInput{ID: e.ID, DraftsOff: &off}, func(_ agentproto.BotView, err error) { ed.menuProblem = err != nil })
		}
	}
	a.Host.AttachAdaptiveMenuButton(c, args.P, btn, "bot-draft-choice-menu-"+ed.base.ID, label, []kit.ActionSheetItem{
		{Label: label, Checked: !e.DraftsOff, Run: choose(false)},
		{Label: tx.BotsDraftDisable(e.Name), Checked: e.DraftsOff, Run: choose(true)},
	})
}

// renderBotDraftDone shows what became of a draft in a few lines.
func (a *Controller) renderBotDraftDone(c *ui.Context, args botTimelineRowArgs, d agentproto.BotDraft) {
	card := botCard{
		key: "bot-draft-" + d.ID, title: kit.FirstNonEmptyString(d.Subject, d.App), text: strings.TrimSpace(d.Body),
		lead: func() { kit.RenderAppTile(c, d.CatalogID, d.App, 36) }, ended: draftSentLabel(args.Tx, d), good: true,
	}
	if d.State == agentproto.BotDraftDiscarded {
		card.ended, card.good = args.Tx.BotsDraftDiscarded(), false
	}
	a.renderBotCard(c, args, card)
}

func draftSentLabel(tx locales.Messages, d agentproto.BotDraft) string {
	to := kit.FirstNonEmptyString(d.ToName, strings.Join(d.To, ", "))
	if to == "" {
		return tx.BotsDraftSent()
	}
	return tx.BotsDraftSentTo(to)
}

// botChatApps lists the apps of the bot whose chat a pane shows.
func (a *Controller) botChatApps(blk *kit.UIBlock) []agentproto.BotApp {
	if !a.isBotChatBlock(blk) {
		return nil
	}
	e, ok := a.Host.Bots().FindByChat(blk.SessionID)
	if !ok || e.Offline {
		return nil
	}
	return a.Host.Bots().Apps(e.ServerID)
}

// botAppItems offers the bot's apps after an @.
func (a *Controller) botAppItems(args AgentComposerTriggerArgs, q string) []AgentComposerPopupItem {
	var items []AgentComposerPopupItem
	for _, app := range a.botChatApps(args.Blk) {
		if !strings.Contains(strings.ToLower(app.Name+" "+app.CatalogID), q) {
			continue
		}
		sub := args.Tx.AppAbout(app.CatalogID, app.Description)
		if app.State() == agentproto.BotAppNeedsAuth {
			sub = args.Tx.BotsAppsNeedsAuth()
		}
		items = append(items, AgentComposerPopupItem{Key: "app-" + app.ID, Kind: "@", Title: app.Name, subtitle: sub, app: app})
	}
	return items
}

// withBotApps adds the bot's apps to the names an @ in the draft can stand for.
func (a *Controller) withBotApps(blk *kit.UIBlock, mentions []agentproto.MentionInput) []agentproto.MentionInput {
	apps := a.botChatApps(blk)
	if len(apps) == 0 {
		return mentions
	}
	mentions = slices.Clone(mentions)
	for _, app := range apps {
		mentions = append(mentions, agentproto.MentionInput{Name: app.Name})
	}
	return mentions
}
