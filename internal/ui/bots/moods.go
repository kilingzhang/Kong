package bots

import (
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/pixelart"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// The times are Alma's.
const (
	heardFor     = 2600 * time.Millisecond // what the user just said
	saidFor      = 3 * time.Second         // what the bot is saying
	endedFor     = 2400 * time.Millisecond // how its turn ended
	pattedFor    = 2200 * time.Millisecond
	saidLookGap  = time.Second // between two looks at a growing answer
	typingGap    = time.Second // between two times that typing keeps it moving
	settlesAfter = 75 * time.Second
	// movesFor is how long a figure at rest moves after something happened.
	// Then it draws nothing until the next time.
	movesFor = 15 * time.Second

	saidTail, endTail = 160, 240 // the runes of an answer that count
)

// moodState follows one bot, so its character can act out what happens.
type moodState struct {
	state     string
	does      kit.BotDoes
	heard     string // the last message of the user it has reacted to
	doneAt    time.Time
	flash     pixelart.BotMood // a feeling shown for a moment
	flashEnds time.Time
	linger    pixelart.BotMood // one it stays in until something happens
	lookedAt  time.Time        // at what it is saying
	changedAt time.Time        // when something last happened
	movedAt   time.Time        // when it last began to move
	face      pixelart.BotMood
	active    bool // the window
}

func (st *moodState) show(m pixelart.BotMood, now time.Time, d time.Duration) {
	st.flash, st.flashEnds, st.changedAt, st.doneAt = m, now.Add(d), now, time.Time{}
}

// lastRunes is the end of a text.
func lastRunes(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[len(r)-n:])
	}
	return s
}

func (ctl *Controller) moodOf(e agentchat.BotEntry) *moodState {
	if ctl.moods == nil {
		ctl.moods = map[string]*moodState{}
	}
	st := ctl.moods[pageKey(e)]
	if st == nil {
		st = &moodState{state: e.State, does: kit.BotIdle, heard: ctl.host.BotNow(e.ChatSessionID).Heard.ID}
		ctl.moods[pageKey(e)] = st
	}
	return st
}

// follow takes in what happened to a bot since the last look.
func (st *moodState) follow(e agentchat.BotEntry, n kit.BotNow, now time.Time) {
	if n.Heard.ID != st.heard {
		known := st.heard != ""
		st.heard, st.linger, st.changedAt = n.Heard.ID, pixelart.BotAtRest, now
		// Praise makes it shy, a snap cross. A chat that just loaded says
		// nothing new.
		if f, ok := feelingIn(n.Heard.Text); ok && known {
			if f == pixelart.BotHappy {
				f = pixelart.BotShy
			}
			st.show(f, now, heardFor)
		}
	}
	if n.Typing {
		st.linger, st.changedAt = pixelart.BotAtRest, now
	}
	if n.Does == kit.BotWrites && now.Sub(st.lookedAt) >= saidLookGap {
		st.lookedAt = now
		if f, ok := feelingIn(lastRunes(n.Said.Text, saidTail)); ok {
			st.show(f, now, saidFor)
		}
	}
	if st.does != n.Does {
		st.does, st.changedAt = n.Does, now
	}
	if st.state == e.State {
		return
	}
	was := st.state
	st.state, st.changedAt = e.State, now
	switch {
	case e.State == agentproto.BotStateWorking:
		st.linger = pixelart.BotAtRest
	case was == agentproto.BotStateWorking && e.State == agentproto.BotStateQuiet:
		// Only finished work is worth a jump, not an answered question.
		st.ended(e, n, now)
	}
}

// ended has it show how its turn went: how its answer ends, or a jump for a
// plain good one, unless it is tired or low.
func (st *moodState) ended(e agentchat.BotEntry, n kit.BotNow, now time.Time) {
	if n.Failed {
		st.show(pixelart.BotEmbarrassed, now, saidFor)
		return
	}
	f, felt := feelingIn(lastRunes(n.Said.Text, endTail))
	_, low := lifeFace(e.Mood, e.Awake)
	switch {
	case felt && lingers(f):
		st.linger = f
	case felt && f != pixelart.BotHappy:
		st.show(f, now, endedFor)
	case !low || felt:
		st.flashEnds, st.doneAt = time.Time{}, now
	}
}

// acts is what a bot's face shows now, and for how long that holds, 0 for
// until something happens.
func (st *moodState) acts(e agentchat.BotEntry, n kit.BotNow, now time.Time) (pixelart.BotMood, time.Duration) {
	state := kit.BotMoodOf(e.BotView, e.Offline)
	if state == pixelart.BotAsleep || state == pixelart.BotNeedsYou {
		return state, 0
	}
	if left := pixelart.BotDoneFor - now.Sub(st.doneAt); !st.doneAt.IsZero() && left > 0 && state != pixelart.BotWorking {
		return pixelart.BotDone, left
	}
	if left := st.flashEnds.Sub(now); left > 0 {
		return st.flash, left
	}
	if state == pixelart.BotWorking {
		switch n.Does {
		case kit.BotWrites:
			return pixelart.BotSpeaking, 0
		case kit.BotThinks:
			return pixelart.BotThinking, 0
		}
		return state, 0
	}
	if n.Typing {
		return pixelart.BotListening, 0
	}
	if f, ok := lifeFace(e.Mood, e.Awake); ok {
		return f, 0
	}
	if st.linger != pixelart.BotAtRest {
		return st.linger, 0
	}
	if left := settlesAfter - now.Sub(st.changedAt); left > 0 {
		return pixelart.BotAtRest, left
	}
	return pixelart.BotRelaxed, 0
}

// watch takes in what goes on with a bot, for Face to tell, as state changes
// and once what its face shows has had its time. It runs in a live.Sync of
// whatever shows that face.
func (ctl *Controller) watch(e agentchat.BotEntry) {
	c := ui.Current()
	now, n, st := c.Now(), ctl.host.BotNow(e.ChatSessionID), ctl.moodOf(e)
	if st.changedAt.IsZero() {
		st.changedAt = now
	}
	st.follow(e, n, now)
	mood, holds := st.acts(e, n, now)
	if holds > 0 {
		live.Again(holds)
	}
	settled := st.face == pixelart.BotAtRest && mood == pixelart.BotRelaxed
	active := c.WindowActive().Get()
	listens := n.Typing && now.Sub(st.movedAt) >= typingGap
	if mood != st.face && !settled || active && !st.active || listens || st.movedAt.IsZero() {
		st.movedAt = now
	}
	st.face, st.active = mood, active
}

// Face is a bot's character as every part of the app shows it, as far as watch
// has taken things in. What goes on comes first, then how tired it is, then its
// mood.
func (ctl *Controller) Face(e agentchat.BotEntry) kit.BotFace {
	f := kit.BotFace{BotAvatar: e.Avatar, Picture: ctl.host.Bots().Picture(e), ID: e.ID}
	st := ctl.moods[pageKey(e)]
	if st == nil {
		f.Mood = kit.BotMoodOf(e.BotView, e.Offline)
		return f
	}
	f.Mood, f.Since = st.face, st.doneAt
	switch f.Mood {
	case pixelart.BotThinking, pixelart.BotWorking, pixelart.BotSpeaking, pixelart.BotNeedsYou, pixelart.BotDone, pixelart.BotAsleep:
	default:
		f.RestAt = st.movedAt.Add(movesFor)
	}
	return f
}

// ShowFace has show make the character of the bot that now tells, and make it
// anew once it acts out something else.
func (ctl *Controller) ShowFace(now func() agentchat.BotEntry, show func(kit.BotFace)) {
	live.Sync(func() { ctl.watch(now()) })
	live.From(func() kit.BotFace { return ctl.Face(now()) }, show)
}

// Pat is a double tap on a bot's face: a line in the chat, a shy moment, and
// it looks after the user.
func (ctl *Controller) Pat(e agentchat.BotEntry) {
	now := ui.Current().Now()
	ctl.moodOf(e).linger = pixelart.BotAtRest
	ctl.moodOf(e).show(pixelart.BotShy, now, pattedFor)
	ctl.host.Bots().PatAsync(e.ServerID, e.ID, now, func(err error) { ctl.toastError(e.Name, err) })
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
		return kit.FirstNonEmptyString(ctl.host.BotNow(e.ChatSessionID).Step, tx.BotsStateWorking())
	}
	line := kit.FirstNonEmptyString(e.LatestText, e.Label)
	if line == "" && e.LatestAtMs == 0 && !e.Primary {
		return tx.BotsMeetDoneHello(e.Name)
	}
	return line
}
