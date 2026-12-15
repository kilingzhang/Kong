package chat

import (
	"net/url"
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
)

const botSecretSource = "bot_secret_card"

// botSecretEdit is a secret the user is entering.
type botSecretEdit struct {
	value  string
	busy   bool
	failed bool
}

// renderBotSecret asks for an API key or another secret. What the user enters
// goes to the bot's computer and never into the chat.
func (a *Controller) renderBotSecret(c *ui.Context, args botTimelineRowArgs) {
	p, tx := args.P, args.Tx
	ask := *args.Item.SchedulerEvent.Bot.Secret
	bots := a.Host.Bots()
	e, ok := bots.FindByChat(args.Session.ID)
	card := botCard{key: args.Item.ID, title: ask.Name, text: ask.Description}
	if ask.Saved {
		delete(a.botSecrets, ask.ID)
		card.ended, card.good = tx.BotsSecretSaved(), true
		a.renderBotCard(c, args, card)
		return
	}
	if a.botSecrets == nil {
		a.botSecrets = map[string]*botSecretEdit{}
	}
	ed := a.botSecrets[ask.ID]
	if ed == nil {
		ed = &botSecretEdit{}
		a.botSecrets[ask.ID] = ed
	}
	off := !ok || e.Offline || ed.busy || strings.TrimSpace(ed.value) == ""
	save := func() {
		if off {
			return
		}
		a.Host.TouchHapticSelection(c)
		ed.busy, ed.failed = true, false
		bots.SaveSecretAsync(e.ServerID, agentproto.BotSecretSaveInput{Name: ask.Name, Value: &ed.value, Description: &ask.Description}, func(err error) {
			ed.busy, ed.failed = false, err != nil
			if err == nil {
				ed.value = ""
			}
		})
	}
	if ok {
		card.over = tx.BotsSecretAsk(e.Name)
	}
	if ed.failed {
		card.problem = tx.BotsSecretFailed()
	}
	card.body = func() {
		if u, err := url.Parse(ask.URL); err == nil && u.Scheme == "https" && u.Hostname() != "" {
			// The address shows, so the user sees where the link goes.
			label := tx.BotsSecretWhere() + " · " + u.Hostname()
			link := ui.ButtonBase(c.Key("bot-secret-where-" + ask.ID)).AlignSelf(ui.Start).MinWidth(0).Label(label).OnClick(func() { c.Services().OpenURL(ask.URL) })
			link.Children(func() {
				txt := ui.Text(c, label).FontSize(a.cardText(c)).TextColor(p.Accent).SingleLine().Ellipsis("…")
				if kit.TouchHover(c, link) {
					txt.Underline()
				}
			})
		}
		ui.Row(c).FillWidth().MinWidth(0).Gap(8).AlignItems(ui.Center).Children(func() {
			kit.SettingsTextField(c, "bot-secret-value-"+ask.ID, &ed.value, ask.Name, "", 0).Height(a.Host.TouchControlSize(c, 32)).Grow(1).MinWidth(0).Password().Disabled(ed.busy).OnSubmit(save)
			kit.ChatButton(c, "bot-secret-save-"+ask.ID, tx.BotsSecretSave(), true).Disabled(off).OnClick(save)
		})
	}
	card.note, card.noteIcon = tx.BotsSecretFooter(), kit.RDLockIcon
	a.renderBotCard(c, args, card)
}
