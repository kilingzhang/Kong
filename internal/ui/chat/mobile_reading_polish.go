package chat

import (
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

const mobileStreamHapticInterval = 320 * time.Millisecond

// mobileStreamHapticsState tracks per-session streaming character progression
// so mobile devices emit subtle, throttled selection haptics as new tokens
// stream in without buzzing on initial thread open or when backgrounded.
type mobileStreamHapticsState struct {
	LastSessionID string
	seeded        bool
	lastTextLen   int
	lastTickAt    time.Time
	TestHook      func()
}

func (a *Controller) observeMobileStreamHaptics(c *ui.Context, sessID string, sv *SessionView, isFocused bool) {
	if a == nil || c == nil || sv == nil || sessID == "" {
		return
	}
	st := &a.State.MediaModals.StreamHaptics
	if !a.Host.UseTouchUI(c) || !isFocused || c.WindowHidden() || !a.prefs.Interface.StreamHaptics {
		st.seeded = false
		st.lastTextLen = 0
		return
	}
	streaming := sv.Status == "running"
	if !streaming {
		if sess, ok := a.AgentFindSession(sessID); ok && sess.Status == "running" {
			streaming = true
		}
	}
	if !streaming {
		st.seeded = false
		st.lastTextLen = 0
		return
	}

	now := c.Now()
	if st.seeded && st.LastSessionID == sessID && !st.lastTickAt.IsZero() && now.Sub(st.lastTickAt) < mobileStreamHapticInterval {
		return
	}
	curLen := mobileStreamingVisibleTextLen(sv)
	if st.LastSessionID != sessID || !st.seeded {
		// Seed silently when opening an already-streaming thread so switching
		// into an active session never triggers an unprompted haptic buzz.
		st.LastSessionID = sessID
		st.seeded = true
		st.lastTextLen = curLen
		return
	}
	if curLen <= st.lastTextLen {
		st.lastTextLen = curLen
		return
	}
	st.lastTextLen = curLen
	st.lastTickAt = now
	if st.TestHook != nil {
		st.TestHook()
		return
	}
	if a.Host.RuntimeReady() && !a.Host.IsDesktopPlatform() {
		mygo.Haptics.Selection()
	}
}

func mobileStreamingVisibleTextLen(sv *SessionView) int {
	if sv == nil {
		return 0
	}
	total := 0
	for _, it := range sv.Items {
		if it == nil {
			continue
		}
		if it.Completed && it.Status != "running" {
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

const (
	disclosureAnchorFixed uint8 = iota
	disclosureAnchorLift
)

func clearAgentDisclosureAnchor(pv *PaneView) {
	if pv == nil {
		return
	}
	pv.ScrollAnchor.disclosureAnchorKey = ""
	pv.ScrollAnchor.disclosureAnchorTargetY = 0
	pv.ScrollAnchor.disclosureAnchorCurrentY = 0
	pv.ScrollAnchor.disclosureAnchorObserved = false
	pv.ScrollAnchor.disclosureAnchorFrames = 0
	pv.ScrollAnchor.disclosureAnchorMode = disclosureAnchorFixed
}

func TrackAgentDisclosureAnchor(pv *PaneView, key string, el ui.Element) {
	if pv == nil || key == "" || pv.ScrollAnchor.disclosureAnchorKey != key {
		return
	}
	el.Draw(func(_ *ui.Painter, r ui.Rect) {
		if pv.ScrollAnchor.disclosureAnchorKey == key {
			pv.ScrollAnchor.disclosureAnchorCurrentY = r.Y
			pv.ScrollAnchor.disclosureAnchorObserved = true
		}
	})
}

func ArmAgentDisclosureAnchor(pv *PaneView, key string, el ui.Element, disableMotion bool) {
	if pv == nil || key == "" || pv.Scroll.MaxY <= 2 || pv.Scroll.Active() || pv.Scroll.Scrolling() {
		return
	}
	b := el.Bounds()
	if b.H <= 0 {
		b = el.LayoutBounds()
	}
	if b.H <= 0 {
		return
	}
	armAgentDisclosureAnchorAtY(pv, key, b.Y, disableMotion)
}

// armAgentDisclosureAnchorAtY keeps the tracked row at an explicit viewport Y
// while a disclosure animates. The scroll only moves as far as the laid-out
// content allows, so a row that opens downward travels up as its new content
// appears instead of staying pinned at the pane bottom. It does not require
// existing scroll headroom because the opening disclosure creates it.
func armAgentDisclosureAnchorAtY(pv *PaneView, key string, targetY float32, disableMotion bool) {
	armAgentDisclosureAnchorAtYMode(pv, key, targetY, disableMotion, disclosureAnchorFixed)
}

// armAgentDisclosureLiftAtY arms an anchor that lifts a row toward a reveal
// inset while its history opens below. It stays armed through the whole
// disclosure animation because the row can only rise as the drawer creates
// scroll headroom.
func armAgentDisclosureLiftAtY(pv *PaneView, key string, targetY float32, disableMotion bool) {
	armAgentDisclosureAnchorAtYMode(pv, key, targetY, disableMotion, disclosureAnchorLift)
}

func armAgentDisclosureAnchorAtYMode(pv *PaneView, key string, targetY float32, disableMotion bool, mode uint8) {
	if pv == nil || key == "" || pv.Scroll.Active() || pv.Scroll.Scrolling() {
		return
	}
	pv.ScrollAnchor.disclosureAnchorKey = key
	pv.ScrollAnchor.disclosureAnchorTargetY = targetY
	pv.ScrollAnchor.disclosureAnchorCurrentY = targetY
	pv.ScrollAnchor.disclosureAnchorObserved = false
	pv.ScrollAnchor.disclosureAnchorMode = mode
	if disableMotion {
		pv.ScrollAnchor.disclosureAnchorFrames = 3
	} else {
		pv.ScrollAnchor.disclosureAnchorFrames = 36
	}
}

func applyAgentDisclosureScrollAnchor(c *ui.Context, pv *PaneView) {
	if pv == nil || pv.ScrollAnchor.disclosureAnchorKey == "" || pv.ScrollAnchor.disclosureAnchorFrames <= 0 && !(pv.ScrollAnchor.disclosureAnchorMode == disclosureAnchorLift && pv.ScrollAnchor.DisclosureAnimating) {
		return
	}
	// Never fight active user scrolling (wheel, trackpad, touch pan, scrollbar drag)
	// or live bottom auto-follow.
	if pv.Scroll.Active() || pv.Scroll.Scrolling() || pv.Creating.PinnedBottom {
		clearAgentDisclosureAnchor(pv)
		return
	}
	atTarget := false
	if pv.ScrollAnchor.disclosureAnchorObserved {
		delta := pv.ScrollAnchor.disclosureAnchorCurrentY - pv.ScrollAnchor.disclosureAnchorTargetY
		pv.ScrollAnchor.disclosureAnchorObserved = false
		if delta > 0.5 || delta < -0.5 {
			nextY := max(float32(0), min(pv.Scroll.MaxY, pv.Scroll.Y+delta))
			if nextY != pv.Scroll.Y {
				pv.Scroll.Y = nextY
				if c != nil {
					c.Invalidate()
				}
			}
		} else {
			atTarget = true
		}
	}
	pv.ScrollAnchor.disclosureAnchorFrames--
	// A lifted row may still be waiting for the disclosure below it to create
	// scroll headroom. Keep tracking while the drawer animates even after the
	// frame budget runs out, then stop once it settles or the row arrives.
	framesExpired := pv.ScrollAnchor.disclosureAnchorFrames <= 0 &&
		!(pv.ScrollAnchor.disclosureAnchorMode == disclosureAnchorLift && pv.ScrollAnchor.DisclosureAnimating)
	if framesExpired || (atTarget && !pv.ScrollAnchor.DisclosureAnimating && pv.ScrollAnchor.HoldScrollFrames <= 0) {
		clearAgentDisclosureAnchor(pv)
	}
}
