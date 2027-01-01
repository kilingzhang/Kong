// Package botownwork is how a Bot carries on work of its own: what it is asked
// when it looks for something to take further, what a step of the work begins
// with, and the rules by which the work goes on, rests, and ends, whatever a
// model answers (docs/specs/bot-initiative.md, section 4). This package only
// decides; internal/agentsvc keeps, starts, and asks.
package botownwork

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/botmemory"
)

const (
	// MaxOpen is how many pieces of work a Bot has that are not over. What is
	// begun is finished before more is begun.
	MaxOpen = 3
	// Kept is how long work that is over stays known.
	Kept = 90 * 24 * time.Hour

	// dryToEnd is how many steps in a row may bring nothing new, and maxSteps
	// how many there are before the work has to come to its end.
	dryToEnd = 2
	maxSteps = 20
	// keptSteps is how many steps a piece of work remembers.
	keptSteps = 10

	maxNotes    = 6000 // runes
	maxLine     = 400
	maxNext     = 1200
	maxTitle    = 60
	maxGoal     = 400
	maxHeard    = 6
	maxSubjects = 60

	// longestRest is how far off a next step may be, and sessionRest how long
	// one waits for a session that never ends.
	longestRest = 30 * 24 * time.Hour
	sessionRest = 3 * 24 * time.Hour
)

// retries is how long the work waits after steps that broke off: an agent that
// is down for a moment, one that is out of its limit until the evening, and
// one that is out of it until tomorrow. After the last the work is given up.
var retries = []time.Duration{30 * time.Minute, 3 * time.Hour, 12 * time.Hour, 24 * time.Hour}

// What a step hears when it wants to go on and may not.
var (
	errNothingNew = errors.New("two steps in a row brought nothing new, so the work ends here. Keep end finished when they have something worth having in hand from the steps before, and tell them with say; keep end given_up otherwise")
	errTooLong    = fmt.Errorf("this was step %d. Bring the work to its end with what there is: end finished when they have something worth having in hand, given_up otherwise", maxSteps)
)

// line puts a text on one line.
func line(text string, limit int) string {
	return agentproto.TruncateRunes(strings.Join(strings.Fields(text), " "), limit)
}

// Keep is what a step says with keep about how the work goes on. A field that
// is nil was not given.
type Keep struct {
	Notes, Brought, Next, End, Reason *string
	Until                             time.Time
	Session                           string
	// Open are the files of the work's copy that are changed and not committed.
	Open []string
}

func given(s *string) string {
	if s == nil {
		return ""
	}
	return strings.TrimSpace(*s)
}

// Say takes what the step under way says. The last word counts.
func Say(w *agentproto.OwnWork, in Keep, now time.Time) error {
	if w.StepMs == 0 || !w.GoesOn() {
		return errors.New("this work is over, or another step has it now")
	}
	kept := agentproto.OwnWorkKept{}
	if w.Kept != nil {
		kept = *w.Kept
	}
	if in.Brought != nil {
		kept.Brought = line(*in.Brought, maxLine)
	}
	next, end := given(in.Next), given(in.End)
	switch {
	case next != "" && end != "":
		return errors.New("give next_step or end, not both")
	case end != "":
		kept.Next, kept.UntilMs, kept.Session = "", 0, ""
		kept.End, kept.Reason = end, line(given(in.Reason), maxLine)
		switch end {
		case agentproto.OwnWorkFinished:
			if len(in.Open) > 0 {
				return fmt.Errorf("your copy of the project has changes that are not committed: %s. Give commit with this when they belong to the result and their checks pass, or undo them", listed(in.Open))
			}
		case agentproto.OwnWorkGivenUp:
			if kept.Reason == "" {
				return errors.New("say in reason why it is not worth more")
			}
		default:
			return errors.New("end is finished or given_up")
		}
	case next != "":
		if w.Count >= maxSteps {
			return errTooLong
		}
		if kept.Brought == "" && w.Dry+1 >= dryToEnd {
			return errNothingNew
		}
		kept.End, kept.Reason = "", ""
		kept.Next = agentproto.TruncateRunes(next, maxNext)
	}
	if kept.End == agentproto.OwnWorkFinished && kept.Brought == "" {
		return errors.New("say in brought what they have in hand now")
	}
	if !in.Until.IsZero() || in.Session != "" {
		if kept.Next == "" {
			return errors.New("next_look and wait_for say when next_step begins, so give that too")
		}
		until := in.Until
		if until.IsZero() {
			until = now.Add(sessionRest)
		}
		if until.Sub(now) > longestRest {
			return errors.New("next_look is at most 30 days from now")
		}
		kept.UntilMs, kept.Session = until.UnixMilli(), in.Session
	}
	if in.Notes != nil {
		w.Notes = agentproto.TruncateRunes(strings.TrimSpace(*in.Notes), maxNotes)
	}
	w.Kept = &kept
	return nil
}

// listed names a few files.
func listed(files []string) string {
	const shown = 8
	if len(files) <= shown {
		return strings.Join(files, ", ")
	}
	return strings.Join(files[:shown], ", ") + fmt.Sprintf(", and %d more", len(files)-shown)
}

// Begin starts the next step.
func Begin(w *agentproto.OwnWork, now time.Time) {
	w.State, w.StepMs, w.Kept = agentproto.OwnWorkOpen, now.UnixMilli(), nil
	w.UntilMs, w.Session = 0, ""
	w.Count++
}

// Ended is how a step ended.
type Ended struct {
	Well      bool
	Stopped   bool   // somebody stopped it
	Why       string // what went wrong
	Last      string // its last message
	SessionID string
	Subjects  []string // what it read about
}

// End takes the work on after a step: to its next step, to rest, or to its
// end. A step that broke off after it had said how the work goes on did what it
// was for.
func End(w *agentproto.OwnWork, e Ended, now time.Time) {
	if w.StepMs == 0 || !w.GoesOn() {
		return
	}
	kept := w.Kept
	w.StepMs, w.Kept = 0, nil
	w.Subjects = addSubjects(w.Subjects, e.Subjects)
	over := func(state, result string) {
		w.State, w.Result, w.EndMs, w.UntilMs, w.Session = state, result, now.UnixMilli(), 0, ""
	}
	if e.Stopped && (kept == nil || kept.End == "") {
		over(agentproto.OwnWorkGivenUp, "It was stopped.")
		return
	}
	if !kept.Decided() {
		if !e.Well {
			if w.Failed++; w.Failed > len(retries) {
				over(agentproto.OwnWorkGivenUp, line("It broke off again and again: "+e.Why, maxLine))
				return
			}
			w.Count-- // it is the same step once more
			w.State, w.UntilMs = agentproto.OwnWorkResting, now.Add(retries[w.Failed-1]).UnixMilli()
			return
		}
		// It ended without a word on how the work goes on, although Kong asked.
		// The step after it goes on from what it wrote.
		if kept == nil {
			kept = &agentproto.OwnWorkKept{}
		}
		kept.Next = w.Next
		if last := strings.TrimSpace(e.Last); last != "" {
			w.Notes = agentproto.TruncateRunes(strings.TrimSpace("The step before ended with this, and kept nothing for you:\n"+agentproto.TruncateRunes(last, maxNotes/2)+"\n\n"+w.Notes), maxNotes)
		}
	}
	w.Failed, w.Heard = 0, nil
	w.Steps = append(w.Steps, agentproto.OwnWorkStep{AtMs: now.UnixMilli(), Brought: kept.Brought, SessionID: e.SessionID})
	w.Steps = slices.Clone(w.Steps[max(0, len(w.Steps)-keptSteps):])
	if w.Dry++; kept.Brought != "" {
		w.Dry = 0
	}
	switch {
	case kept.End == agentproto.OwnWorkFinished:
		over(kept.End, kept.Brought)
	case kept.End != "":
		over(kept.End, kept.Reason)
	case w.Dry >= dryToEnd:
		over(agentproto.OwnWorkGivenUp, "Two steps in a row brought nothing new.")
	default:
		w.Next, w.UntilMs, w.Session, w.State = kept.Next, kept.UntilMs, kept.Session, agentproto.OwnWorkOpen
		if w.UntilMs > now.UnixMilli() {
			w.State = agentproto.OwnWorkResting
		}
	}
}

func addSubjects(have, more []string) []string {
	have = slices.Clone(have)
	for _, s := range more {
		if !slices.Contains(have, s) {
			have = append(have, s)
		}
	}
	return have[max(0, len(have)-maxSubjects):]
}

// Due reports whether the next step begins now.
func Due(w agentproto.OwnWork, now time.Time) bool {
	return w.GoesOn() && w.StepMs == 0 && w.UntilMs <= now.UnixMilli()
}

// Hear takes a word of the user about the work: it goes on now, also when it
// was over. Between steps the next one begins with it.
func Hear(w *agentproto.OwnWork, text string) {
	text = agentproto.TruncateRunes(strings.TrimSpace(text), maxNext)
	if text == "" {
		return
	}
	w.Heard = append(w.Heard, text)
	w.Heard = slices.Clone(w.Heard[max(0, len(w.Heard)-maxHeard):])
	if !w.GoesOn() {
		w.Next = "Go on from what they said about it."
		w.Count, w.EndMs, w.Saying, w.How = 0, 0, "", ""
	}
	w.State, w.UntilMs, w.Session, w.Dry, w.Failed = agentproto.OwnWorkOpen, 0, "", 0, 0
}

// GiveUp ends the work before its time.
func GiveUp(w *agentproto.OwnWork, reason string, now time.Time) {
	w.State, w.Result, w.EndMs = agentproto.OwnWorkGivenUp, line(reason, maxLine), now.UnixMilli()
	w.StepMs, w.Kept, w.UntilMs, w.Session = 0, nil, 0, ""
}

// OnList is what the list of interests says about the work. The list goes to
// every computer of the user, so nothing on it looks like a password or a key.
func OnList(w agentproto.OwnWork, now time.Time) agentproto.InterestWork {
	safe := func(text string) string {
		if botmemory.IsSecret(text) {
			return ""
		}
		return text
	}
	return agentproto.InterestWork{
		ID: w.ID, BotID: w.BotID, Title: safe(w.Title), State: w.State, UntilMs: w.UntilMs, Result: safe(w.Result), How: w.How,
		MadeMs: w.MadeMs, EndMs: w.EndMs, ChangedMs: now.UnixMilli(),
	}
}
