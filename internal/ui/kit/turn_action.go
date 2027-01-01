package kit

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/live"
)

// TurnActionSize is the size of the small actions under an answer.
func TurnActionSize() (w, h float32) {
	if UsesTouchControls() {
		return 36, 30
	}
	return 22, 22
}

// StyleTurnAction gives btn the look of an action under an answer: bare until a
// mouse is over it, and tinted while active, when given, holds.
func StyleTurnAction(btn ui.Element, p Palette, active func() bool) ui.Element {
	btn.Style(Hovered(s.Background(p.Hover)), s.Pressed(s.Background(p.Pressed)))
	if active != nil {
		btn.Style(s.When(live.Of(active), s.Background(p.Accent.Alpha(0.12)),
			Hovered(s.Background(p.Accent.Alpha(0.16))), s.Pressed(s.Background(p.Accent.Alpha(0.20)))))
	}
	ApplyHoverColorTransition(btn)
	return PillPress(btn, 0.94)
}
