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

// connect lets the user sign in to an app the bot needs. The card shows where
// the app stands now, not where it stood when the bot asked.
func (r botRow) connect() {
	bots, card := r.Host.Bots(), *r.about().Connect
	now := live.Memo(func() botConnect { return r.connecting(card) })
	r.botCard(botCard{
		key: "bot-connect-" + r.Item.ID, fresh: r.fresh(),
		lead: func() {
			tile := ui.ButtonBase().Style(s.Width(36), s.Height(36), s.Radius(9), s.NoShrink(true), s.Disabled(s.Opacity(1))).
				Label(card.Name).Tooltip(card.Name).Disabled(live.Of(func() bool { return !now().have }))
			tile.Children(func() { kit.RenderAppTile(card.CatalogID, card.Name, 36) })
			tile.OnClick(func() { r.Host.OpenBotApp(now().bot.ServerID, card.AppID) })
		},
		says: func() botCardSays { return now().says },
		buttons: func() []cardButton {
			at := now()
			if at.action == "" {
				return nil
			}
			return []cardButton{{"bot-connect-go-" + r.Item.ID, at.action, at.primary, func() bool { return now().bot.Offline }, func() {
				if at := now(); at.reopens {
					bots.ReopenAppSignIn(at.bot.ServerID, card.AppID, at.account)
				} else {
					r.Host.ConnectBotApp(at.bot.ServerID, card.AppID, at.account)
				}
			}}}
		},
	})
}

// botConnect is how far a sign-in to an app is.
type botConnect struct {
	bot     agentchat.BotEntry
	have    bool // the bot's computer still has the app
	account string
	says    botCardSays
	// action is the button, if any. It reopens the page the user signs in on, or
	// else begins anew.
	action           string
	primary, reopens bool
}

func (r botRow) connecting(card agentproto.BotConnectCard) botConnect {
	tx, bots := r.Tx, r.Host.Bots()
	e, ok := bots.FindByChat(r.sid())
	app, have := bots.App(e.ServerID, card.AppID)
	acc, _ := app.Account(card.AccountID)
	signIn, busy := bots.AppSignIn(e.ServerID, card.AppID, acc.ID)
	at := botConnect{bot: e, have: have, account: acc.ID, says: botCardSays{title: card.Name}}
	switch {
	case !ok || !have:
		at.says.ended = tx.BotsAppsRemoved()
	case busy && signIn.URL != "" && !signIn.Finishing:
		at.says.text, at.action, at.reopens = tx.BotsAppsInBrowser(), tx.BotsAppsReopen(), true
	case busy, acc.State == agentproto.BotAppConnecting:
		at.says.text = tx.BotsAppsConnecting()
	case acc.State == agentproto.BotAppReady:
		at.says.ended, at.says.good = tx.BotsAppsReady(), true
	case acc.State == agentproto.BotAppFailed:
		at.says.text, at.action = tx.BotsAppsFailed(), tx.BotsAppsTryAgain()
	default:
		at.says.text, at.action, at.primary = tx.BotsAppsConnectWhy(e.Name), tx.BotsAppsConnect(), true
	}
	return at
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
