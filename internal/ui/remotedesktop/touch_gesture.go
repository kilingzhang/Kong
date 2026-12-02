package remotedesktop

import (
	"kong/internal/kongproto"
	"math"
	"time"
)

const (
	rdTouchHoldThreshold = 450 * time.Millisecond
	rdTouchDragThreshold = float32(12)
	rdTouchDragAntiDrag  = "anti_drag"
	rdTouchDragClassic   = "classic_drag"
)

type rdTouchGesturePhase int

const (
	rdTouchPhaseIdle rdTouchGesturePhase = iota
	rdTouchPhasePending
	rdTouchPhaseScroll
	rdTouchPhaseDrag
)

type rdTouchPointArgs struct {
	x         float32
	y         float32
	nx        float64
	ny        float64
	displayID uint32
	clicks    int
	mods      []string
	now       time.Time
}

// rdTouchGestureState tracks mobile direct-touch anti-drag gestures:
//   - Early slide (>= 12pt before 450ms) emits precise scroll events (touchSlideScroll).
//   - Stationary hold >= 450ms followed by drag (>= 12pt) enters left-drag selection.
//   - Short tap lifts as left click; stationary hold >= 450ms lifts as right click.
//   - Classic mode enters left-drag selection immediately on >= 12pt movement.
type rdTouchGestureState struct {
	dragMode string
	phase    rdTouchGesturePhase
	startX   float32
	startY   float32
	lastX    float32
	lastY    float32
	startNX  float64
	startNY  float64
	startAt  time.Time
	clicks   int
	mods     []string
}

func (s *rdTouchGestureState) isClassicDrag() bool {
	return s != nil && s.dragMode == rdTouchDragClassic
}

func (s *rdTouchGestureState) toggleMode() string {
	if s.isClassicDrag() {
		s.dragMode = rdTouchDragAntiDrag
	} else {
		s.dragMode = rdTouchDragClassic
	}
	return s.dragMode
}

func (s *rdTouchGestureState) reset() {
	if s == nil {
		return
	}
	s.phase = rdTouchPhaseIdle
	s.startX, s.startY = 0, 0
	s.lastX, s.lastY = 0, 0
	s.startNX, s.startNY = 0, 0
	s.startAt = time.Time{}
	s.clicks = 0
	s.mods = nil
}

func (s *rdTouchGestureState) begin(a rdTouchPointArgs) {
	if s == nil {
		return
	}
	s.phase = rdTouchPhasePending
	s.startX, s.startY = a.x, a.y
	s.lastX, s.lastY = a.x, a.y
	s.startNX, s.startNY = a.nx, a.ny
	s.startAt = a.now
	s.clicks = max(1, a.clicks)
	s.mods = append([]string(nil), a.mods...)
}

func (s *rdTouchGestureState) move(a rdTouchPointArgs) []kongproto.RemoteHostInputEvent {
	if s == nil || s.phase == rdTouchPhaseIdle {
		return nil
	}
	stepDX := float64(a.x - s.lastX)
	stepDY := float64(a.y - s.lastY)
	s.lastX, s.lastY = a.x, a.y

	switch s.phase {
	case rdTouchPhasePending:
		dist := float32(math.Hypot(float64(a.x-s.startX), float64(a.y-s.startY)))
		if dist < rdTouchDragThreshold {
			return nil
		}
		var elapsed time.Duration
		if !a.now.IsZero() && !s.startAt.IsZero() {
			elapsed = a.now.Sub(s.startAt)
		}
		if !s.isClassicDrag() && elapsed < rdTouchHoldThreshold {
			s.phase = rdTouchPhaseScroll
			return []kongproto.RemoteHostInputEvent{
				{
					Kind: "scroll", DisplayID: a.displayID, X: s.startNX, Y: s.startNY,
					DeltaX: 0, DeltaY: 0, Precise: true, ScrollPhase: "began", Modifiers: a.mods,
				},
				{
					Kind: "scroll", DisplayID: a.displayID, X: s.startNX, Y: s.startNY,
					DeltaX: stepDX, DeltaY: stepDY, Precise: true, ScrollPhase: "changed", Modifiers: a.mods,
				},
			}
		}
		s.phase = rdTouchPhaseDrag
		return []kongproto.RemoteHostInputEvent{
			{
				Kind: "mouse_down", DisplayID: a.displayID, X: s.startNX, Y: s.startNY,
				Button: "left", Clicks: 1, Modifiers: a.mods,
			},
			{
				Kind: "mouse_move", DisplayID: a.displayID, X: a.nx, Y: a.ny,
				Modifiers: a.mods,
			},
		}
	case rdTouchPhaseScroll:
		if stepDX == 0 && stepDY == 0 {
			return nil
		}
		return []kongproto.RemoteHostInputEvent{{
			Kind: "scroll", DisplayID: a.displayID, X: s.startNX, Y: s.startNY,
			DeltaX: stepDX, DeltaY: stepDY, Precise: true, ScrollPhase: "changed", Modifiers: a.mods,
		}}
	case rdTouchPhaseDrag:
		return []kongproto.RemoteHostInputEvent{{
			Kind: "mouse_move", DisplayID: a.displayID, X: a.nx, Y: a.ny,
			Modifiers: a.mods,
		}}
	}
	return nil
}

func (s *rdTouchGestureState) end(a rdTouchPointArgs) []kongproto.RemoteHostInputEvent {
	if s == nil {
		return nil
	}
	prev := s.phase
	startNX, startNY := s.startNX, s.startNY
	startAt, clicks := s.startAt, max(1, s.clicks)
	s.reset()

	switch prev {
	case rdTouchPhaseScroll:
		return []kongproto.RemoteHostInputEvent{{
			Kind: "scroll", DisplayID: a.displayID, X: startNX, Y: startNY,
			DeltaX: 0, DeltaY: 0, Precise: true, ScrollPhase: "ended", Modifiers: a.mods,
		}}
	case rdTouchPhaseDrag:
		return []kongproto.RemoteHostInputEvent{{
			Kind: "mouse_up", DisplayID: a.displayID, X: a.nx, Y: a.ny,
			Button: "left", Clicks: 1, Modifiers: a.mods,
		}}
	case rdTouchPhasePending:
		btn := "left"
		if !a.now.IsZero() && !startAt.IsZero() && a.now.Sub(startAt) >= rdTouchHoldThreshold {
			btn = "right"
			clicks = 1
		}
		return []kongproto.RemoteHostInputEvent{
			{Kind: "mouse_down", DisplayID: a.displayID, X: startNX, Y: startNY, Button: btn, Clicks: clicks, Modifiers: a.mods},
			{Kind: "mouse_up", DisplayID: a.displayID, X: startNX, Y: startNY, Button: btn, Clicks: clicks, Modifiers: a.mods},
		}
	}
	return nil
}

func (s *rdTouchGestureState) cancel(a rdTouchPointArgs) []kongproto.RemoteHostInputEvent {
	if s == nil {
		return nil
	}
	prev := s.phase
	startNX, startNY := s.startNX, s.startNY
	mods := s.mods
	if len(a.mods) > 0 {
		mods = a.mods
	}
	s.reset()

	switch prev {
	case rdTouchPhaseScroll:
		return []kongproto.RemoteHostInputEvent{{
			Kind: "scroll", DisplayID: a.displayID, X: startNX, Y: startNY,
			DeltaX: 0, DeltaY: 0, Precise: true, ScrollPhase: "cancelled", Modifiers: mods,
		}}
	case rdTouchPhaseDrag:
		return []kongproto.RemoteHostInputEvent{{
			Kind: "mouse_up", DisplayID: a.displayID, X: a.nx, Y: a.ny,
			Button: "left", Clicks: 1, Modifiers: mods,
		}}
	}
	return nil
}
