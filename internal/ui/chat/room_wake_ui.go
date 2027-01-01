package chat

import (
	"strconv"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// roomWake is why a hive woke a member: what was said to it, or Kong's reason.
type roomWake struct {
	detail string
	atMs   int64
}

// wakesOf are the wakes in a notification, none if it is another one.
func wakesOf(item *AgentRenderItem) []roomWake {
	if len(item.SystemEvents) <= 1 {
		if item.Source != agentproto.TurnItemSourceRoomWake {
			return nil
		}
		return []roomWake{{detail: item.Cwd}}
	}
	var wakes []roomWake
	for _, ev := range item.SystemEvents {
		if ev.Kind != agentproto.TurnItemSourceRoomWake {
			return nil
		}
		wakes = append(wakes, roomWake{ev.Detail, ev.CreatedAtMs})
	}
	return wakes
}

// roomWakes draws a turn that a hive woke as one row per wake (docs/specs/hive.md
// 7.4). It reports false for any other notification.
func (cp chatPane) roomWakes(item *AgentRenderItem) bool {
	if len(ui.Untrack(func() []roomWake { return wakesOf(item) })) == 0 {
		return false
	}
	came := func() int64 {
		for _, ms := range []int64{item.CompletedAtMs, item.StartedAtMs, item.SentAtMs} {
			if ms > 0 {
				return ms
			}
		}
		return 0
	}
	c, key := ui.Current(), "room-wake-"+kit.FirstNonEmptyString(item.ID, item.TurnID)
	ui.Column().Style(s.MinWidth(0), s.Gap(4)).Children(func() {
		live.From(func() []roomWake { return wakesOf(item) }, func(wakes []roomWake) {
			for i, wake := range wakes {
				cp.Host.RenderRoomWakeRow(RoomWakeRowOpts{
					Palette: cp.P, Tones: cp.Tones, Tx: cp.Tx, SessionID: cp.sid(), Key: key + "-" + strconv.Itoa(i), Detail: wake.detail,
					Time: func() string {
						if i > 0 {
							return ""
						}
						return cp.Host.Companion().SentTimeLabel(came(), c.Now())
					},
					AtMs: func() int64 {
						if wake.atMs > 0 {
							return wake.atMs
						}
						return came()
					},
				})
			}
		})
	})
	return true
}
