// Package botrt holds the logic of a Bot's runtime that needs no service: where
// the user is and what they are on, what a conversation begins with and how
// much of it, and what is new in a source since a reader last looked
// (docs/specs/bot-runtime.md).
package botrt

import (
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"kong/internal/agentproto"
)

const (
	// HereFor is how long after the last input somebody counts as being at a
	// computer.
	HereFor = 5 * time.Minute
	// PauseAfter is how long input must rest before it counts as a pause.
	PauseAfter = time.Minute
	// LongStretch is how long the user must have been on one thing for the
	// change to something else to count as a break.
	LongStretch = 20 * time.Minute
	// BreakWindow is how long a break lasts after it began.
	BreakWindow = 2 * time.Minute
	// reportKept is how long a report of an app counts.
	reportKept = time.Duration(agentproto.BotPresenceKeepSeconds) * time.Second

	maxSituationRunes = 1600 // 400 tokens
)

// Report is what an open Kong app last said about its device.
type Report struct {
	ClientID  string
	Device    string
	Phone     bool
	Focused   bool // Kong is in front
	Here      bool // somebody is at the device
	LastInput time.Time
	Pace      int
	Front     agentproto.UserFront
	Outside   agentproto.UserOutside
	Seen      time.Time
}

// client is what the tracker keeps of one app between its reports.
type client struct {
	Report
	on        string    // what the user is on there: a subject, or the app outside
	onTitle   string    //
	onSince   time.Time // since when
	changedAt time.Time // when they last changed to something else
	stretch   time.Duration
	busySince time.Time // since when they have typed steadily, zero when they do not
	slowedAt  time.Time // when steady typing last stopped
	busyFor   time.Duration
}

// Tracker follows where the user is from the reports of their apps. It is not
// safe for use from several goroutines.
type Tracker struct {
	clients map[string]*client
}

// Note takes a report of an app.
func (t *Tracker) Note(r Report) {
	if t.clients == nil {
		t.clients = map[string]*client{}
	}
	c := t.clients[r.ClientID]
	if c == nil {
		c = &client{}
		t.clients[r.ClientID] = c
	}
	on, title, since := r.Front.Subject, r.Front.Title, r.Front.SinceMs
	if !r.Focused || on == "" {
		on, title, since = "", "", 0
		if r.Outside.App != "" {
			on, title, since = "app:"+r.Outside.App, strings.TrimSpace(r.Outside.App+" "+r.Outside.Title), r.Outside.SinceMs
		}
	}
	if on != c.on {
		if c.on != "" && !c.onSince.IsZero() {
			c.changedAt, c.stretch = r.Seen, r.Seen.Sub(c.onSince)
		}
		c.on, c.onSince = on, r.Seen
		if since > 0 {
			c.onSince = time.UnixMilli(since)
		}
	}
	c.onTitle = title
	busy := r.Pace >= agentproto.UserPaceSteady
	switch {
	case busy && c.busySince.IsZero():
		c.busySince = r.Seen
	case !busy && !c.busySince.IsZero():
		c.slowedAt, c.busyFor, c.busySince = r.Seen, r.Seen.Sub(c.busySince), time.Time{}
	}
	c.Report = r
}

// Forget drops an app that closed.
func (t *Tracker) Forget(clientID string) { delete(t.clients, clientID) }

// Situation is where the user is and whether they can be spoken to.
type Situation struct {
	// Away: nobody is at a computer, and Kong is not in front on a phone.
	Away bool
	// Break: they are at a computer and pause: input rests, or they just left
	// something they had been on for long.
	Break bool
	// Device is where they are, empty when away.
	Device string
	Phone  bool // they are on the phone
	// On is what they are on there, and Since since when.
	On      string
	OnTitle string
	Since   time.Time
	Pace    int
	// Known is false when no app has reported: Kong then knows nothing, which
	// is not the same as away.
	Known bool
}

// Situation says where the user is now.
func (t *Tracker) Situation(now time.Time) Situation {
	var here []*client
	known := false
	for id, c := range t.clients {
		if now.Sub(c.Seen) > reportKept {
			delete(t.clients, id)
			continue
		}
		known = true
		switch {
		case c.Phone && c.Focused:
			here = append(here, c)
		case !c.Phone && c.Here && now.Sub(c.LastInput) < HereFor:
			here = append(here, c)
		}
	}
	if len(here) == 0 {
		return Situation{Away: known, Known: known}
	}
	// Where the last input was is where they are; a computer wins over a phone
	// that only shows Kong.
	c := slices.MaxFunc(here, func(a, b *client) int {
		if a.Phone != b.Phone {
			if a.Phone {
				return -1
			}
			return 1
		}
		if d := a.LastInput.Compare(b.LastInput); d != 0 {
			return d
		}
		return strings.Compare(a.ClientID, b.ClientID)
	})
	sit := Situation{Known: true, Device: c.Device, Phone: c.Phone, On: c.on, OnTitle: c.onTitle, Since: c.onSince, Pace: c.Pace}
	if !c.Phone {
		idle := now.Sub(c.LastInput)
		leftLongOne := !c.changedAt.IsZero() && now.Sub(c.changedAt) < BreakWindow && c.stretch >= LongStretch
		slowed := !c.slowedAt.IsZero() && now.Sub(c.slowedAt) < BreakWindow && c.busyFor >= LongStretch/2 && c.Pace < agentproto.UserPaceSteady
		sit.Break = idle >= PauseAfter || leftLongOne || slowed
	}
	return sit
}

// Trace is one act of the user, for the lines of a situation.
type Trace = agentproto.UserTrace

// Text is the situation as a bot reads it: where the user is, what they are
// on and since when, whether this is a moment to speak, and what they did
// lately. recent is newest last. At most 400 tokens.
func (s Situation) Text(now time.Time, recent []Trace) string {
	var lines []string
	switch {
	case !s.Known:
		lines = append(lines, "Where the user is: not known. No Kong app of theirs is open.")
	case s.Away:
		lines = append(lines, "Where the user is: away. Nobody is at a computer, and Kong is not in front on their phone. A message reaches the phone.")
	case s.Phone:
		lines = append(lines, "Where the user is: on their phone ("+s.Device+"), with Kong in front.")
	default:
		line := "Where the user is: at " + firstOf(s.Device, "their computer")
		if s.OnTitle != "" || s.On != "" {
			line += ", on " + firstOf(s.OnTitle, s.On)
			if s.On != "" && s.OnTitle != "" && !strings.HasPrefix(s.On, "app:") {
				line += " (" + s.On + ")"
			}
			if !s.Since.IsZero() && now.Sub(s.Since) >= time.Minute {
				line += " for " + Ago(now.Sub(s.Since))
			}
		}
		switch {
		case s.Break:
			line += ". They pause right now."
		case s.Pace >= agentproto.UserPaceSteady:
			line += ". They type steadily: they are in the middle of something."
		default:
			line += "."
		}
		lines = append(lines, line)
	}
	if len(recent) > 0 {
		lines = append(lines, "What they did lately, newest last:")
		lines = append(lines, TraceLines(now, recent)...)
	}
	return cutLines(lines, maxSituationRunes)
}

// TraceLines writes acts of the user one a line.
func TraceLines(now time.Time, traces []Trace) []string {
	out := make([]string, 0, len(traces))
	for _, tr := range traces {
		line := "- " + Ago(now.Sub(time.UnixMilli(tr.AtMs))) + " ago"
		if tr.Device != "" {
			line += " on " + tr.Device
		}
		line += ": " + traceVerb(tr.Kind) + " " + firstOf(tr.Detail, tr.Subject)
		if tr.Detail != "" && tr.Subject != "" {
			line += " (" + tr.Subject + ")"
		}
		out = append(out, line)
	}
	return out
}

func traceVerb(kind string) string {
	switch kind {
	case agentproto.UserTraceOpened:
		return "looked at"
	case agentproto.UserTraceRead:
		return "read to its end"
	case agentproto.UserTraceWrote:
		return "wrote in"
	case agentproto.UserTraceAnswered:
		return "answered what was asked in"
	case agentproto.UserTraceStopped:
		return "stopped"
	case agentproto.UserTraceMarked:
		return "marked as read"
	case agentproto.UserTracePutAway:
		return "put away the notice about"
	case agentproto.UserTraceUseful:
		return "called useful:"
	case agentproto.UserTraceUnneeded:
		return "called not needed:"
	}
	return kind
}

// Ago writes a length of time in a few characters.
func Ago(d time.Duration) string {
	switch {
	case d < time.Minute:
		return "moments"
	case d < time.Hour:
		return fmt.Sprintf("%d min", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%d h %d min", int(d.Hours()), int(d.Minutes())%60)
	}
	return fmt.Sprintf("%d days", int(d.Hours()/24))
}

func firstOf(list ...string) string {
	for _, s := range list {
		if strings.TrimSpace(s) != "" {
			return s
		}
	}
	return ""
}

// cutLines joins lines and keeps at most limit characters, dropping whole
// lines from the middle: the first says where the user is, the last are the
// newest.
func cutLines(lines []string, limit int) string {
	total := func() int {
		n := 0
		for _, l := range lines {
			n += utf8.RuneCountInString(l) + 1
		}
		return n
	}
	for total() > limit && len(lines) > 3 {
		lines = slices.Delete(lines, 2, 3)
	}
	text := strings.Join(lines, "\n")
	if r := []rune(text); len(r) > limit {
		text = string(r[:limit])
	}
	return text
}
