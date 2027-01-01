package chat

import (
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	companionui "kong/internal/ui/chat/companion"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// stopTaskAsks is how long the button that stops a background task waits for
// the click that confirms it.
const stopTaskAsks = 4 * time.Second

// agentCanStopBackgroundTask reports whether the pane's session engine supports
// stopping an individual background task.
func (a *Controller) agentCanStopBackgroundTask(blockID string) bool {
	blk := a.Host.EnsureLayout().Blocks[blockID]
	if blk == nil || strings.TrimSpace(blk.SessionID) == "" {
		return false
	}
	sess, ok := a.AgentFindSession(blk.SessionID)
	if !ok {
		return false
	}
	return a.paneSupports(blk, nil, sess.EffectiveEngine(), a.supportsStopTask)
}

func (a *Controller) supportsStopTask(serverID, engine string) bool {
	return a.Host.ProviderCapabilitiesForServer(serverID, engine).SupportsStopTask
}

// IsStopTaskConfirming reports whether the button with confirmKey asks whether
// to stop its task.
func (a *Controller) IsStopTaskConfirming(confirmKey string) bool {
	return confirmKey != "" && a.State.MediaModals.stopTaskConfirmKey == confirmKey
}

// confirmStopTask has one button ask, or none.
func (a *Controller) confirmStopTask(confirmKey string) {
	st := &a.State.MediaModals
	if st.stopTaskConfirmOver != nil {
		st.stopTaskConfirmOver()
	}
	st.stopTaskConfirmKey, st.stopTaskConfirmOver = confirmKey, nil
	if confirmKey != "" {
		st.stopTaskConfirmOver = ui.Current().After(stopTaskAsks, func() { st.stopTaskConfirmKey, st.stopTaskConfirmOver = "", nil })
	}
}

// RenderStopTaskButton draws the button that stops a background task. It asks
// once more, in its place, before it does.
func (a *Controller) RenderStopTaskButton(o companionui.StopTaskButtonOpts) {
	p := o.Palette
	high, radius, size, padX := float32(20), float32(6), kit.FontCaption, o.PadX
	if kit.UsesTouchControls() {
		high, radius, size, padX = 32, 16, kit.FontLabel, max(padX, 10)
	}
	button := func(label string, weight s.Weight, tone s.Color, fill ...s.Attr) ui.Element {
		btn := ui.ButtonBase().Style(s.Height(high), s.Radius(radius), s.NoShrink(true)).Group().Label(label)
		btn.Children(func() {
			face := ui.Row().Style(s.Height(s.Fill), s.PaddingX(padX), s.Radius(radius), s.Justify(s.Center)).Style(fill...)
			kit.ApplyTouchPressScaleTarget(btn, face, 0.92, o.DisableMotion)
			face.Children(func() {
				ui.Text(label).Style(s.FontSize(size), s.FontWeight(weight), s.TextColor(tone), s.SingleLine(true))
			})
		})
		return btn
	}
	fills := func(rest, over, down s.Color) s.Attr {
		if kit.HasTouchPointer() {
			over = rest
		}
		return s.Of(s.Background(rest), s.GroupHover(s.Background(over)), s.GroupPressed(s.Background(down)))
	}
	live.Show(func() bool { return a.IsStopTaskConfirming(o.ConfirmKey) }, func() {
		ui.Row().Style(s.NoShrink(true), s.Gap(4)).Children(func() {
			button(o.Tx.AgentStopTaskConfirmAction(), kit.WeightStrong, p.DangerOnContainer,
				fills(p.Danger.Alpha(0.20), p.Danger.Alpha(0.28), p.Danger.Alpha(0.36)), s.BorderWidth(0.75), s.BorderColor(p.Danger.Alpha(0.55))).
				Tooltip(live.Of(o.Hint)).OnClick(func() {
				kit.PlayTouchHapticSelection()
				a.confirmStopTask("")
				if o.OnConfirm != nil {
					o.OnConfirm()
				}
			})
			button(o.Tx.ServerCancel(), kit.WeightMedium, o.Tones.Secondary, fills(p.Hover, p.Pressed, p.Selected)).OnClick(func() {
				kit.PlayTouchHapticSelection()
				a.confirmStopTask("")
			})
		})
	}, func() {
		button(o.Tx.AgentStopTaskAction(), kit.WeightMedium, p.DangerOnContainer, fills(p.DangerContainer, p.Danger.Alpha(0.20), p.Danger.Alpha(0.28))).
			Tooltip(live.Of(o.Hint)).OnClick(func() {
			kit.PlayTouchHapticSelection()
			a.confirmStopTask(o.ConfirmKey)
		})
	})
}
