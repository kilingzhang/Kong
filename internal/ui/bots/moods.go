package bots

import (
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/pixelart"
	"kong/internal/ui/kit"
	"kong/locales"
)

// moodState follows one bot, so its character can act out a change.
type moodState struct {
	state  string
	doneAt time.Time
}

// Face is a bot's character as every part of the app shows it: at rest,
// thinking, working, waiting for the user, done, or asleep.
func (ctl *Controller) Face(c *ui.Context, e agentchat.BotEntry) kit.BotFace {
	f := kit.BotFace{
		BotAvatar: e.Avatar, Picture: ctl.host.Bots().Picture(e), ID: e.ID,
		Mood: kit.BotMoodOf(e.BotView, e.Offline), Still: kit.MotionDisabled(ctl.host.Motion(), c),
	}
	if ctl.moods == nil {
		ctl.moods = map[string]*moodState{}
	}
	st := ctl.moods[pageKey(e)]
	if st == nil {
		st = &moodState{state: e.State}
		ctl.moods[pageKey(e)] = st
	}
	if st.state != e.State {
		// Only finished work is worth a jump, not an answered question.
		if st.state == agentproto.BotStateWorking && e.State == agentproto.BotStateQuiet {
			st.doneAt = c.Now()
		}
		st.state = e.State
	}
	switch {
	case f.Mood == pixelart.BotAtRest && !st.doneAt.IsZero():
		if c.Now().Sub(st.doneAt) < pixelart.BotDoneFor {
			f.Mood, f.Since = pixelart.BotDone, st.doneAt
		} else {
			st.doneAt = time.Time{}
		}
	case f.Mood == pixelart.BotWorking:
		if _, thinking := ctl.host.Doing(e.ChatSessionID); thinking {
			f.Mood = pixelart.BotThinking
		}
	}
	return f
}

// statusLine is the line under a Bot's name in the list: what it does, or the
// last thing it said.
func (ctl *Controller) statusLine(tx locales.Messages, e agentchat.BotEntry) string {
	switch {
	case e.Offline:
		return tx.BotsHostAsleep(ctl.host.ServerLabel(e.ServerID))
	case e.NeedsUser():
		return kit.FirstNonEmptyString(e.LatestText, tx.BotsStateNeedsYou())
	case e.State == agentproto.BotStateWorking:
		step, _ := ctl.host.Doing(e.ChatSessionID)
		return kit.FirstNonEmptyString(step, tx.BotsStateWorking())
	}
	line := kit.FirstNonEmptyString(e.LatestText, e.Label)
	if line == "" && e.LatestAtMs == 0 && !e.Primary {
		return tx.BotsMeetDoneHello(e.Name)
	}
	return line
}
