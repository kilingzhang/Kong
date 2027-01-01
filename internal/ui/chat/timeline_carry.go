package chat

import (
	"math"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
)

// What is said in a chat comes up from below, out of the message box, and what
// stood there before moves up to make room for it: the timeline is carried to
// its new place, as the feed of a hive glides to its end.

const (
	// carryLasts is how long after a new message the timeline is carried. Later
	// changes, such as the server's copy of the message taking the place of
	// this one, keep the message where it is.
	carryLasts = 600 * time.Millisecond
	// carryPace is the time in which the way left shrinks to about a third,
	// and carryLeast what the timeline goes in a second at the very least, so
	// that it arrives and does not creep.
	carryPace  = 65 * time.Millisecond
	carryLeast = 120
)

// timelineCarry is a timeline on its way to a new message.
type timelineCarry struct {
	on          bool
	since, last time.Time // of the first and the latest frame on the way
}

// carryToNewest has the timeline go to the newest message in steps the eye can
// follow, if it shows the chat already. A chat just opened starts there.
func (pv *PaneView) carryToNewest(sessionID string) {
	if sessionID == "" || pv.ScrollAnchor.LastSessionID != sessionID {
		pv.Scroll.Y = math.MaxFloat32
		return
	}
	pv.ScrollAnchor.carry = timelineCarry{on: true}
}

// carryWhatABotSays carries the chat of a Bot, a messenger with the newest at
// the bottom, to each thing that comes in while it is read.
func (pv *PaneView) carryWhatABotSays(sess agentproto.Session, sv *SessionView, opened bool) {
	if !sess.IsBotChat() || len(sv.Items) == 0 {
		pv.ScrollAnchor.botNewest = ""
		return
	}
	newest := sv.Status
	if last := sv.Items[len(sv.Items)-1]; last != nil {
		newest += " " + agentchat.ItemKey(last)
	}
	was := pv.ScrollAnchor.botNewest
	pv.ScrollAnchor.botNewest = newest
	if !opened && was != "" && was != newest && pv.Creating.PinnedBottom {
		pv.carryToNewest(sess.ID)
	}
}

// stillCarried reports whether the timeline is on its way to a new message.
func (pv *PaneView) stillCarried(c *ui.Context) bool {
	k := &pv.ScrollAnchor.carry
	if k.on && !k.since.IsZero() && c.Now().Sub(k.since) > carryLasts {
		*k = timelineCarry{}
	}
	return k.on
}

// carried returns where the timeline stands in this frame on its way to target,
// and target itself when nothing carries it.
func (pv *PaneView) carried(c *ui.Context, target, viewH float32, still bool) float32 {
	k := &pv.ScrollAnchor.carry
	if !k.on {
		return target
	}
	now := c.Now()
	if k.since.IsZero() {
		k.since, k.last = now, now
	}
	if still {
		*k = timelineCarry{}
		return target
	}
	// Of a long way only the last window is shown.
	from := max(target-viewH, min(pv.Scroll.Y, target+viewH))
	since := now.Sub(k.last)
	k.last = now
	way := float64(target - from)
	left := math.Abs(way)*math.Exp(-float64(since)/float64(carryPace)) - carryLeast*since.Seconds()
	if left < 0.5 {
		return target
	}
	c.After(time.Millisecond) // the next frame goes on from here
	return target - float32(math.Copysign(left, way))
}
