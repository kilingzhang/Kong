package main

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
	lastSessionID string
	seeded        bool
	lastTextLen   int
	lastTickAt    time.Time
	testHook      func()
}

func (a *app) observeMobileStreamHaptics(c *ui.Context, sessID string, sv *agentSessionView, isFocused bool) {
	if a == nil || c == nil || sv == nil || sessID == "" {
		return
	}
	st := &a.agent.streamHaptics
	if !a.useTouchUI(c) || !isFocused || c.WindowHidden() || !a.prefs.Interface.StreamHaptics {
		st.seeded = false
		st.lastTextLen = 0
		return
	}
	streaming := sv.status == "running"
	if !streaming {
		if sess, ok := a.agentFindSession(sessID); ok && sess.Status == "running" {
			streaming = true
		}
	}
	if !streaming {
		st.seeded = false
		st.lastTextLen = 0
		return
	}

	curLen := mobileStreamingVisibleTextLen(sv)
	if st.lastSessionID != sessID || !st.seeded {
		// Seed silently when opening an already-streaming thread so switching
		// into an active session never triggers an unprompted haptic buzz.
		st.lastSessionID = sessID
		st.seeded = true
		st.lastTextLen = curLen
		return
	}
	if curLen <= st.lastTextLen {
		st.lastTextLen = curLen
		return
	}
	now := c.Now()
	if !st.lastTickAt.IsZero() && now.Sub(st.lastTickAt) < mobileStreamHapticInterval {
		return
	}
	st.lastTextLen = curLen
	st.lastTickAt = now
	if st.testHook != nil {
		st.testHook()
		return
	}
	if a.runtimeReady && !a.isDesktopPlatform() {
		mygo.Haptics.Selection()
	}
}

func mobileStreamingVisibleTextLen(sv *agentSessionView) int {
	if sv == nil {
		return 0
	}
	total := 0
	for _, it := range sv.items {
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

func clearAgentDisclosureAnchor(pv *agentPaneView) {
	if pv == nil {
		return
	}
	pv.disclosureAnchorKey = ""
	pv.disclosureAnchorTargetY = 0
	pv.disclosureAnchorCurrentY = 0
	pv.disclosureAnchorObserved = false
	pv.disclosureAnchorFrames = 0
}

func trackAgentDisclosureAnchor(pv *agentPaneView, key string, el ui.Element) {
	if pv == nil || key == "" || pv.disclosureAnchorKey != key {
		return
	}
	el.Draw(func(_ *ui.Painter, r ui.Rect) {
		if pv.disclosureAnchorKey == key {
			pv.disclosureAnchorCurrentY = r.Y
			pv.disclosureAnchorObserved = true
		}
	})
}

func armAgentDisclosureAnchor(pv *agentPaneView, key string, el ui.Element, disableMotion bool) {
	if pv == nil || key == "" || pv.scroll.MaxY <= 2 || pv.scroll.Active() || pv.scroll.Scrolling() {
		return
	}
	b := el.Bounds()
	if b.H <= 0 {
		b = el.LayoutBounds()
	}
	if b.H <= 0 {
		return
	}
	pv.disclosureAnchorKey = key
	pv.disclosureAnchorTargetY = b.Y
	pv.disclosureAnchorCurrentY = b.Y
	pv.disclosureAnchorObserved = false
	if disableMotion {
		pv.disclosureAnchorFrames = 3
	} else {
		pv.disclosureAnchorFrames = 36
	}
}

func applyAgentDisclosureScrollAnchor(c *ui.Context, pv *agentPaneView) {
	if pv == nil || pv.disclosureAnchorKey == "" || pv.disclosureAnchorFrames <= 0 {
		return
	}
	// Never fight active user scrolling (wheel, trackpad, touch pan, scrollbar drag)
	// or live bottom auto-follow.
	if pv.scroll.Active() || pv.scroll.Scrolling() || pv.pinnedBottom {
		clearAgentDisclosureAnchor(pv)
		return
	}
	if pv.disclosureAnchorObserved {
		delta := pv.disclosureAnchorCurrentY - pv.disclosureAnchorTargetY
		pv.disclosureAnchorObserved = false
		if delta > 0.5 || delta < -0.5 {
			nextY := max(float32(0), min(pv.scroll.MaxY, pv.scroll.Y+delta))
			if nextY != pv.scroll.Y {
				pv.scroll.Y = nextY
				if c != nil {
					c.Invalidate()
				}
			}
		}
	}
	pv.disclosureAnchorFrames--
	if pv.disclosureAnchorFrames <= 0 || (!pv.disclosureAnimating && pv.holdScrollFrames <= 0) {
		clearAgentDisclosureAnchor(pv)
	}
}
