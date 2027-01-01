package chat

import (
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

const mobileStreamHapticInterval = 320 * time.Millisecond

// mobileStreamHapticsState is how far an answer was written when a phone last
// told of it with a light tap. It does not tap as a chat is opened, or behind
// another app.
type mobileStreamHapticsState struct {
	LastSessionID string
	seeded        bool
	lastTextLen   int
	lastTickAt    time.Time
	TestHook      func()
}

// tapsAsItWrites has a phone tap lightly as the words of an answer come in, in
// the pane that the user is in.
func (cp chatPane) tapsAsItWrites() {
	if !kit.UsesTouchControls() {
		return
	}
	c, sid := ui.Current(), cp.sid()
	taps := live.Of(func() bool {
		win := cp.Host.EnsureLayout().ActiveWindow()
		return sid != "" && win != nil && win.FocusedBlockID == cp.Blk.ID && !c.WindowHidden().Get() && cp.prefs.Interface.StreamHaptics &&
			(cp.Sv.Status == "running" || cp.Sess().Status == "running")
	})
	later := func() {} // calls off a tap that waits its turn
	ui.Watch(live.Of(func() int {
		if !taps() {
			return -1
		}
		return mobileStreamingVisibleTextLen(cp.Sv)
	}), func(length, _ int) {
		later()
		if wait := cp.streamTap(sid, length, c.Now()); wait > 0 {
			later = c.After(wait, func() { live.Quiet(); cp.streamTap(sid, length, c.Now()) })
		}
	})
}

// streamTap taps if the words now are more than the last time. length is how
// long they are, negative while it is not to tap. Right after another tap it
// tells how long to wait instead.
func (a *Controller) streamTap(sid string, length int, now time.Time) time.Duration {
	st := &a.State.MediaModals.StreamHaptics
	if length < 0 {
		st.seeded, st.lastTextLen = false, 0
		return 0
	}
	if since := now.Sub(st.lastTickAt); st.seeded && st.LastSessionID == sid && since < mobileStreamHapticInterval {
		return mobileStreamHapticInterval - since
	}
	more := st.seeded && st.LastSessionID == sid && length > st.lastTextLen
	st.LastSessionID, st.seeded, st.lastTextLen = sid, true, length
	if !more {
		return 0
	}
	st.lastTickAt = now
	if st.TestHook != nil {
		st.TestHook()
	} else if a.Host.RuntimeReady() && !a.Host.IsDesktopPlatform() {
		mygo.Haptics.Selection()
	}
	return 0
}

func mobileStreamingVisibleTextLen(sv *SessionView) int {
	if sv == nil {
		return 0
	}
	total := 0
	for _, it := range sv.Items {
		if it == nil || it.Completed && it.Status != "running" {
			continue
		}
		switch it.Kind {
		case "assistant", "commentary", "plan":
			total += len(it.Text)
		case "thought":
			total += len(it.ThoughtSummary) + len(it.ThoughtText)
		}
	}
	return total
}
