//go:build !ios && !android

package agentsvc

import (
	"strings"

	"kong/internal/agentproto"
)

// schedulerEventSlackMs is how far an event may sit outside its turn's time
// and still belong to it.
const schedulerEventSlackMs = 2000

// SchedulerEventPage says which persisted scheduler events a page of turns
// shows when the session's history arrives a page at a time.
type SchedulerEventPage struct {
	// Complete is set when the page reaches the start of the history. An event
	// older than all of it then belongs to a turn that is gone, such as one
	// from before a bot chat's New chat, and shows on its own at its time.
	Complete bool
	// BeforeMs is when the next newer page starts, for a page of older turns.
	// Events from then on stay with the newer pages. Zero for the newest page.
	BeforeMs int64
}

// overlaySchedulerEventsOnPage overlays the events that belong to a page of
// turns. An event of a turn on another page stays out: the client gets it
// with that page or holds it already, and a turn made for it here would carry
// that turn's ID, which the client takes as the point to replace its history
// from.
func overlaySchedulerEventsOnPage(records []persistedSchedulerEvent, turns []agentproto.HydrateTurn, page SchedulerEventPage) []agentproto.HydrateTurn {
	return overlaySchedulerEventRecords(schedulerEventsOnPage(records, turns, page), turns)
}

func schedulerEventsOnPage(records []persistedSchedulerEvent, turns []agentproto.HydrateTurn, page SchedulerEventPage) []persistedSchedulerEvent {
	loaded := make(map[string]bool, len(turns))
	firstStart := int64(0)
	for _, t := range turns {
		loaded[t.TurnID] = true
		if firstStart == 0 && t.StartedAtMs > 0 {
			firstStart = t.StartedAtMs
		}
	}
	var out []persistedSchedulerEvent
	for _, rec := range records {
		if want := strings.TrimSpace(firstNonEmptyString(rec.TurnID, rec.Meta.TargetTurnID)); want != "" && loaded[want] {
			out = append(out, rec)
			continue
		}
		ts := rec.Meta.CreatedAtMs
		if page.BeforeMs > 0 && ts >= page.BeforeMs-schedulerEventSlackMs {
			continue
		}
		if firstStart > 0 && ts >= firstStart-schedulerEventSlackMs {
			out = append(out, rec)
			continue
		}
		if page.Complete {
			out = append(out, rec)
		}
	}
	return out
}

// insertStandaloneSchedulerEvent puts an event that joins no loaded turn in a
// turn of its own, ordered by time, or in the standalone turn it shares a
// turn ID with.
func insertStandaloneSchedulerEvent(turns []agentproto.HydrateTurn, turnID string, ti agentproto.TurnItem) []agentproto.HydrateTurn {
	for i := range turns {
		if turns[i].TurnID == turnID {
			turns[i].Items = insertSchedulerEventItemChronological(turns[i], ti)
			return turns
		}
	}
	at := len(turns)
	for i := range turns {
		if turns[i].StartedAtMs > 0 && ti.StartedAtMs > 0 && turns[i].StartedAtMs > ti.StartedAtMs {
			at = i
			break
		}
	}
	return append(turns[:at], append([]agentproto.HydrateTurn{{
		TurnID:        turnID,
		Status:        "completed",
		StartedAtMs:   ti.StartedAtMs,
		CompletedAtMs: ti.CompletedAtMs,
		Items:         []agentproto.TurnItem{ti},
	}}, turns[at:]...)...)
}
