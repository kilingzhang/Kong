package chat

import (
	"strconv"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

// renderRoomWakeNotification draws a turn a room woke as one row per wake:
// who woke the member and what they said, or for Kong why
// (docs/specs/hive.md 7.4). It reports false for any other notification.
func (a *Controller) renderRoomWakeNotification(c *ui.Context, t *ui.Theme, p kit.Palette, tones kit.AgentTones, tx locales.Messages, sessionID string, it *AgentRenderItem) bool {
	type wake struct {
		detail string
		atMs   int64
	}
	var wakes []wake
	if len(it.SystemEvents) > 1 {
		for _, ev := range it.SystemEvents {
			if ev.Kind != agentproto.TurnItemSourceRoomWake {
				return false
			}
			wakes = append(wakes, wake{ev.Detail, ev.CreatedAtMs})
		}
	} else if it.Source == agentproto.TurnItemSourceRoomWake {
		wakes = append(wakes, wake{detail: it.Cwd})
	} else {
		return false
	}
	ms := it.CompletedAtMs
	if ms <= 0 {
		ms = it.StartedAtMs
	}
	if ms <= 0 {
		ms = it.SentAtMs
	}
	timeLabel := a.Host.Companion().SentTimeLabel(ms, c.Now())
	key := "room-wake-" + kit.FirstNonEmptyString(it.ID, it.TurnID)
	ui.Column(c.Key(key)).FillWidth().MinWidth(0).Gap(4).Children(func() {
		for i, w := range wakes {
			row := ""
			if i == 0 {
				row = timeLabel
			}
			at := w.atMs
			if at <= 0 {
				at = ms
			}
			a.Host.RenderRoomWakeRow(c, RoomWakeRowOpts{
				Palette: p, Tones: tones, Tx: tx, Dark: t.Dark, SessionID: sessionID,
				Key: key + "-" + strconv.Itoa(i), Detail: w.detail, Time: row, AtMs: at,
			})
		}
	})
	return true
}
