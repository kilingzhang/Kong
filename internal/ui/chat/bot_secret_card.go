package chat

import (
	"net/url"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

const botSecretSource = "bot_secret_card"

// botSecretEdit is a secret the user is entering.
type botSecretEdit struct {
	value  string
	busy   bool
	failed bool
}

// secretEdit is what the user entered so far for the secret asked for with id.
func (a *Controller) secretEdit(id string) *botSecretEdit {
	if a.botSecrets == nil {
		a.botSecrets = map[string]*botSecretEdit{}
	}
	ed := a.botSecrets[id]
	if ed == nil {
		ed = &botSecretEdit{}
		a.botSecrets[id] = ed
	}
	return ed
}

// secret asks for an API key or another secret. What the user enters goes to the
// bot's computer and never into the chat.
func (r botRow) secret() {
	tx, bots, about := r.Tx, r.Host.Bots(), live.Of(r.about)
	ask := *about().Secret
	live.Sync(func() {
		if about().Secret.Saved {
			delete(r.botSecrets, ask.ID)
		}
	})
	r.botCard(botCard{
		key: r.Item.ID, fresh: r.fresh(),
		says: func() botCardSays {
			now := botCardSays{title: ask.Name, text: ask.Description, note: tx.BotsSecretFooter()}
			if about().Secret.Saved {
				now.ended, now.good, now.note = tx.BotsSecretSaved(), true, ""
				return now
			}
			if e, ok := bots.FindByChat(r.sid()); ok {
				now.over = tx.BotsSecretAsk(e.Name)
			}
			if r.secretEdit(ask.ID).failed {
				now.problem = tx.BotsSecretFailed()
			}
			return now
		},
		body:     func() { r.secretFields(ask) },
		noteIcon: kit.RDLockIcon,
	})
}

func (r botRow) secretFields(ask agentproto.BotSecretAsk) {
	tx, bots := r.Tx, r.Host.Bots()
	edit := func() *botSecretEdit { return r.secretEdit(ask.ID) }
	off := func() bool {
		e, ok := bots.FindByChat(r.sid())
		return !ok || e.Offline || edit().busy || strings.TrimSpace(edit().value) == ""
	}
	save := func() {
		if off() {
			return
		}
		kit.PlayTouchHapticSelection()
		ed := edit()
		ed.busy, ed.failed = true, false
		e, _ := bots.FindByChat(r.sid())
		bots.SaveSecretAsync(e.ServerID, agentproto.BotSecretSaveInput{Name: ask.Name, Value: &ed.value, Description: &ask.Description}, func(err error) {
			ed.busy, ed.failed = false, err != nil
			if err == nil {
				ed.value = ""
			}
		})
	}
	if u, err := url.Parse(ask.URL); err == nil && u.Scheme == "https" && u.Hostname() != "" {
		// The address shows, so the user sees where the link goes.
		label := tx.BotsSecretWhere() + " · " + u.Hostname()
		link := ui.ButtonBase().Style(s.AlignSelf(s.Start), s.MinWidth(0)).Label(label).OnClick(func() { ui.Current().OpenURL(ask.URL) })
		over := kit.Over(link)
		link.Children(func() {
			ui.Text(label).Style(s.FontSize(r.cardText()), s.TextColor(r.P.Accent), s.SingleLine(true), s.Underline(over))
		})
	}
	ui.Row().Style(s.MinWidth(0), s.Gap(8)).Children(func() {
		busy := live.Of(func() bool { return edit().busy })
		kit.SettingsTextField("bot-secret-value-"+ask.ID, live.Field(func() *string { return &edit().value }), ask.Name, "", 0).Password(true).OnSubmit(save).
			Style(s.Height(kit.WorkspaceControlSize(32)), s.Grow(1), s.Basis(0), s.MinWidth(0)).Disabled(busy)
		kit.ChatButton("bot-secret-save-"+ask.ID, tx.BotsSecretSave(), true).Disabled(live.Of(off)).OnClick(save)
	})
}
