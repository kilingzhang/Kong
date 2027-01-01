package chat

import (
	"slices"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/client/agentchat"
	"kong/internal/pixelart"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// The end of a bot's chat: what it wants from the user, the bot itself while it
// is busy or has something for them, and a few things to say in a chat that has just begun.

// botWordStays is how long a word about what the bot does stays at least, so
// quick steps do not make it flicker.
const botWordStays = 900 * time.Millisecond

// chatColumnMaxWidth is the width a chat reads in. A bot's chat is narrow, as
// its bubbles are.
func (a *Controller) chatColumnMaxWidth(bot bool, paneW float32) float32 {
	w := a.Host.AgentChatColumnMaxWidth(paneW)
	if bot {
		w = min(w, kit.BotChatColumn)
	}
	return w
}

// botChatEdges let what is said fade out into back, under the header and above
// the input.
func (cp chatPane) botChatEdges(back s.Color) {
	if cp.botChatGlass() {
		return // there is no one color to fade into
	}
	edge := func(high, angle float32, at s.Attr) {
		ui.Box().Style(s.Position(s.Absolute), s.Left(0), s.Right(0), s.Height(high), s.ZIndex(6), at,
			ui.GradientFill(ui.LinearGradient{From: back, To: back.Alpha(0), Angle: angle})).IgnoreInput(true).AccessHidden(true)
	}
	edge(20, 180, s.Top(0))
	edge(12, 0, s.Bottom(0))
}

// botEnd is what stands under the last thing said.
func (cp chatPane) botEnd() {
	live.Show(func() bool { return !cp.Sv.Hydration.Hydrating || cp.Sv.Hydration.Hydrated || len(cp.Sv.Items) > 0 }, func() {
		cp.botAsks()
		cp.botPresence()
		cp.botSuggestions()
	})
}

// botWord is the word next to the bot, and what it acts out. It is empty while
// the bot rests.
func botWord(tx locales.Messages, doing kit.BotDoes, busy, waits bool) (string, pixelart.BotMood) {
	switch {
	case waits && !busy && doing == kit.BotIdle:
		return tx.BotsPresenceNoRush(), pixelart.BotNeedsYou
	case doing == kit.BotWrites:
		return tx.BotsPresenceTyping(), pixelart.BotSpeaking
	case doing == kit.BotLooks:
		return tx.BotsPresenceLooking(), pixelart.BotWorking
	case doing == kit.BotWorks:
		return tx.BotsPresenceWorking(), pixelart.BotWorking
	case doing == kit.BotThinks, busy:
		return tx.BotsPresenceThinking(), pixelart.BotThinking
	}
	return "", pixelart.BotAtRest
}

// botAtWork is what the bot does now and the word for it, which is empty while
// it rests.
type botAtWork struct {
	bot  agentchat.BotEntry
	word string
	mood pixelart.BotMood
	step string
}

// waits says that the bot has something for the user.
func (w botAtWork) waits() bool { return w.mood == pixelart.BotNeedsYou }

func (cp chatPane) botAtWork() botAtWork {
	e, ok := cp.Host.Bots().FindByChat(cp.sid())
	if !ok || e.Offline {
		return botAtWork{}
	}
	doing, step := botPresence(cp.Tx, cp.Root, cp.Sv)
	word, mood := botWord(cp.Tx, doing, cp.Sess().HasActiveWork(), e.NeedsUser() || len(cp.Sv.PendingRequests) > 0)
	return botAtWork{bot: e, word: word, mood: mood, step: step}
}

// followBot notes when the bot is at work, for what comes from that.
func (cp chatPane) followBot() {
	live.Sync(func() {
		at := cp.botAtWork()
		if at.word != "" && !at.waits() {
			cp.Pv.botBusy = true
		} else if cp.Pv.botBusy {
			cp.Pv.botBusy, cp.Pv.botBusyAt = false, ui.Current().Now()
		}
	})
}

// botPresence shows the bot at the end of the chat, acting out what it does,
// with one word, and soon with what it mutters over its work. A pointer over it
// reads the current step, and a click opens its profile with its screen.
func (cp chatPane) botPresence() {
	now := live.Memo(cp.botAtWork)
	live.Show(func() bool { return now().word != "" }, func() { cp.botAtEnd(now) })
}

func (cp chatPane) botAtEnd(now func() botAtWork) {
	still := kit.MotionContextDisabled()
	var shown botAtWork
	var since time.Time
	mutter, mutters := "", newMurmurs(ui.Untrack(ui.Current().Now))
	live.Sync(func() {
		at, next := ui.Current().Now(), now()
		if next.word != "" && next.word != shown.word {
			left := botWordStays - at.Sub(since)
			if shown.word == "" || left <= 0 || next.waits() || shown.waits() {
				shown, since = next, at
			} else {
				live.Again(left)
			}
		}
		// Without motion the word stays.
		mutter = ""
		if !still && (shown.mood == pixelart.BotThinking || shown.mood == pixelart.BotWorking) {
			line, wait := mutters.at(cp.Tx, at)
			mutter = line
			live.Again(wait)
		}
	})
	gap := live.Of(func() float32 {
		if now().waits() {
			return 15 // the mark stands beside the face
		}
		return 11
	})
	row := ui.ButtonBase().Style(s.Padding(7, 10, 2, 0), s.Radius(12), s.Gap(gap), s.AlignSelf(s.Start), s.MinWidth(0), s.MaxWidth(s.Percent(100)), s.NoShrink(true)).
		Label(live.Of(func() string { return now().word })).
		Tooltip(live.Of(func() string { return cp.Tx.BotsProfileOpen(now().bot.Name) }))
	kit.FadeIn(row, still)
	over := kit.Over(row)
	row.Children(func() {
		cp.Host.ShowBotFace(func() agentchat.BotEntry { return now().bot }, func(face kit.BotFace) {
			if !feelsNow(face.Mood) {
				face.Mood, face.Since = live.Read(func() pixelart.BotMood { return shown.mood }), time.Time{}
			}
			kit.RenderBotFace(face, kit.SpeakerSide)
		})
		font := kit.FontBody
		if kit.IsPhoneWorkspace() {
			font = kit.FontReading
		}
		live.From(func() string {
			if step := now().step; over() && step != "" && !shown.waits() {
				return step
			}
			return kit.FirstNonEmptyString(mutter, shown.word)
		}, func(text string) {
			kit.FadeIn(ui.Text(text).Style(s.FontSize(font), s.TextColor(cp.Tones.Secondary), s.SingleLine(true), s.MinWidth(0)), still)
		})
	})
	kit.BindTouchClick(row, func() {
		kit.PlayTouchHapticSelection()
		cp.Host.ShowBotProfile()
	})
}

// feelsNow reports a feeling that shows over what a bot does.
func feelsNow(m pixelart.BotMood) bool {
	switch m {
	case pixelart.BotAtRest, pixelart.BotListening, pixelart.BotSpeaking, pixelart.BotSleeping:
		return false
	}
	return m.IsFeeling()
}

// botFirstWords begins the chat of a bot that does not say hello itself: it asks
// for its job. Only the main bot starts with a message of its own.
func (cp chatPane) botFirstWords() {
	live.From(func() string {
		e, ok := cp.Host.Bots().FindByChat(cp.sid())
		if !ok || e.Primary || !cp.Sv.Hydration.Hydrated {
			return ""
		}
		if i := slices.IndexFunc(cp.Sv.Items, func(it *AgentRenderItem) bool { return it != nil }); i >= 0 && cp.Sv.Items[i].Kind != "user" {
			return ""
		}
		return e.Name
	}, func(name string) {
		if name == "" {
			return
		}
		hello := &AgentRenderItem{ID: "bot-first-words-" + cp.sid(), Kind: "assistant", Text: cp.Tx.BotsMeetDoneHello(name), Status: "completed", Completed: true}
		cp.botSpeaker(false, live.Just(true), func() { cp.botSays(hello, live.Just(botLine{})) })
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

// botSuggestions offers things to say under the main bot's hello until the user
// first writes. They wait while it works, as a click would steer it.
func (cp chatPane) botSuggestions() {
	live.Show(func() bool {
		e, ok := cp.Host.Bots().FindByChat(cp.sid())
		return ok && e.Primary && len(cp.Sv.PendingRequests) == 0 && cp.Sv.ActiveTurnID == "" && !cp.Sess().HasActiveWork() &&
			len(cp.Host.Outbox().EntriesForSession(cp.sid())) == 0 && !botChatPastFirstRun(cp.Sv) && sideChatComposerEmpty(cp.Pv)
	}, func() {
		row := ui.Row().Style(s.Wrap(true), s.Gap(7), s.Justify(s.Center), s.PaddingTop(4))
		kit.FadeIn(row, kit.MotionContextDisabled())
		row.Children(func() {
			for i, text := range botChatSuggestions(cp.Tx) {
				kit.ChatPill(i, text).OnClick(func() {
					kit.PlayTouchHapticSelection()
					cp.AgentSubmitOrSteer(cp.Blk.ID, text)
				})
			}
		})
	})
}
