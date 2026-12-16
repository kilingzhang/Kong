package chat

import (
	"slices"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/pixelart"
	"kong/internal/ui/kit"
	"kong/locales"
)

// The end of a bot's chat: what it wants from the user, the bot itself while it
// is busy or waits for them, and a few things to say in a chat that has just begun.

// botWordStays is how long a word about what the bot does stays at least, so
// quick steps do not make it flicker.
const botWordStays = 900 * time.Millisecond

// chatColumnMaxWidth is the width a chat reads in. A bot's chat is narrow, as
// its bubbles are.
func (a *Controller) chatColumnMaxWidth(sess agentproto.Session, paneW float32) float32 {
	w := a.Host.AgentChatColumnMaxWidth(paneW)
	if sess.IsBotChat() {
		w = min(w, kit.BotChatColumn)
	}
	return w
}

// renderBotChatEdges lets what is said fade out under the header and above the
// input.
func (a *Controller) renderBotChatEdges(c *ui.Context, rc *chatPaneRenderCtx) {
	if a.botChatGlass(c) {
		return // there is no one color to fade into
	}
	bg := rc.P.Canvas
	edge := func(key string, h, angle float32) ui.Element {
		return ui.Box(c.Key(key)).Absolute().Left(0).Right(0).Height(h).ZIndex(6).PassThrough().AccessHidden(true).
			Gradient(bg, bg.Alpha(0), angle)
	}
	edge("bot-chat-top-"+rc.Blk.ID, 20, 180).Top(0)
	edge("bot-chat-bottom-"+rc.Blk.ID, 12, 0).Bottom(0)
}

func (a *Controller) renderBotChatEnd(c *ui.Context, rc *chatPaneRenderCtx) {
	if rc.Sv.Hydration.Hydrating && !rc.Sv.Hydration.Hydrated && len(rc.Sv.Items) == 0 {
		return
	}
	a.renderBotAsks(c, rc)
	a.renderBotPresence(c, rc)
	a.renderBotSuggestions(c, rc)
}

// botWord is the word next to the bot, and what it acts out. It is empty while
// the bot rests or its answer is already growing.
func botWord(tx locales.Messages, doing BotPresence, busy, waits bool) (string, pixelart.BotMood) {
	switch {
	case waits && !busy && doing == BotIdle:
		return tx.BotsPresenceWaiting(), pixelart.BotNeedsYou
	case doing == BotWrites:
		return "", pixelart.BotAtRest
	case doing == BotLooks:
		return tx.BotsPresenceLooking(), pixelart.BotWorking
	case doing == BotWorks:
		return tx.BotsPresenceWorking(), pixelart.BotWorking
	case doing == BotThinks, busy:
		return tx.BotsPresenceThinking(), pixelart.BotThinking
	}
	return "", pixelart.BotAtRest
}

// renderBotPresence shows the bot at the end of the chat, acting out what it
// does, with one word. A pointer over it reads the current step, and a click
// opens its profile with its screen.
func (a *Controller) renderBotPresence(c *ui.Context, rc *chatPaneRenderCtx) {
	e, ok := a.Host.Bots().FindByChat(rc.Sess.ID)
	if !ok || e.Offline {
		return
	}
	doing, step := botPresence(rc.Tx, rc.Proj.RootPath, rc.Sv)
	waits := e.NeedsUser() || len(rc.Sv.PendingRequests) > 0
	word, mood := botWord(rc.Tx, doing, rc.Sess.HasActiveWork(), waits)
	if word == "" {
		return
	}
	gap := float32(11)
	if mood == pixelart.BotNeedsYou {
		gap = 15 // the mark stands beside the face
	}
	row := ui.ButtonBase(c.Key("bot-presence-"+rc.Blk.ID)).Margin(kit.BotTurnGap, 0, 0, 0).Padding(2, 10, 2, 0).Radius(12).Gap(gap).
		AlignItems(ui.Center).AlignSelf(ui.Start).MinWidth(0).MaxWidthPercent(100).Shrink(0).Label(word).Tooltip(rc.Tx.BotsProfileOpen(e.Name))
	type shown struct {
		word  string
		mood  pixelart.BotMood
		since time.Time
	}
	st := ui.Local(row, "word", func() shown { return shown{word: word, mood: mood, since: c.Now()} })
	if st.word != word {
		if left := botWordStays - c.Now().Sub(st.since); left > 0 && !waits && st.mood != pixelart.BotNeedsYou && !c.Instant() {
			c.After(left)
		} else {
			*st = shown{word: word, mood: mood, since: c.Now()}
		}
	}
	kit.FadeIn(c, row, a.Host.AgentMotionDisabled(c))
	face := a.Host.BotFace(c, e)
	face.Mood, face.Since = st.mood, time.Time{}
	hovered := kit.TouchHover(c, row)
	row.Children(func() {
		kit.RenderBotFace(c, face, kit.SpeakerSide)
		text := st.word
		if hovered && step != "" && st.mood != pixelart.BotNeedsYou {
			text = step
		}
		font := float32(13)
		if kit.IsPhoneWorkspace(c) {
			font = 14
		}
		ui.Text(c, text).FontSize(font).TextColor(rc.Tones.Secondary).SingleLine().Ellipsis("…").MinWidth(0)
	})
	kit.BindTouchClick(c, row, func() {
		a.Host.TouchHapticSelection(c)
		a.Host.ShowBotProfile()
	})
}

// renderBotFirstWords begins the chat of a bot that does not say hello itself:
// it asks for its job. Only the main bot starts with a message of its own.
func (a *Controller) renderBotFirstWords(c *ui.Context, rc *chatPaneRenderCtx) {
	e, ok := a.Host.Bots().FindByChat(rc.Sess.ID)
	if !ok || e.Primary || !rc.Sv.Hydration.Hydrated {
		return
	}
	if i := slices.IndexFunc(rc.Sv.Items, func(it *AgentRenderItem) bool { return it != nil }); i >= 0 && rc.Sv.Items[i].Kind != "user" {
		return
	}
	a.renderBotSpeaker(c, rc, false, true, func() {
		a.renderBotBubble(c, rc, &AgentRenderItem{
			ID: "bot-first-words-" + rc.Sess.ID, Kind: "assistant", Text: rc.Tx.BotsMeetDoneHello(e.Name), Status: "completed", Completed: true,
		}, false, false)
	})
}

func botChatSuggestions(tx locales.Messages) []string {
	return []string{tx.BotsSuggestNeedsMe(), tx.BotsSuggestBrief(), tx.BotsSuggestFailures()}
}

// botChatPastFirstRun reports whether the first suggestions are done with: the
// user has written in the chat, or it has more history than is loaded, so it
// is no longer new.
func botChatPastFirstRun(sv *SessionView) bool {
	if sv.Truncated {
		return true
	}
	for _, it := range sv.Items {
		if it != nil && it.Kind == "user" {
			return true
		}
	}
	return false
}

// renderBotSuggestions offers things to say under the main bot's hello until
// the user first writes, on their side, as they are theirs to say. They wait
// while it works, as a click would steer it.
func (a *Controller) renderBotSuggestions(c *ui.Context, rc *chatPaneRenderCtx) {
	if e, ok := a.Host.Bots().FindByChat(rc.Sess.ID); !ok || !e.Primary {
		return
	}
	if len(rc.Sv.PendingRequests) > 0 || rc.Sv.ActiveTurnID != "" || rc.Sess.HasActiveWork() || rc.flags.hasMobileOutbox || botChatPastFirstRun(rc.Sv) || !sideChatComposerEmpty(rc.Pv) {
		return
	}
	row := ui.Row(c.Key("bot-chat-suggestions-"+rc.Sess.ID)).FillWidth().Wrap().Gap(7).Justify(ui.End).Padding(kit.BotTurnGap, kit.SpeakerSide+kit.SpeakerGap, 0, 0)
	kit.FadeIn(c, row, a.Host.AgentMotionDisabled(c))
	row.Children(func() {
		for i, text := range botChatSuggestions(rc.Tx) {
			kit.ChatPill(c, i, text).OnClick(func() {
				a.Host.TouchHapticSelection(c)
				a.AgentSubmitOrSteer(rc.Blk.ID, text)
				c.Services().Invalidate()
			})
		}
	})
}
