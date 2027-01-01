package chat

import (
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/internal/workbench"
)

// runningActions are the buttons beside the message box while the agent works:
// Stop, and with something written, one that queues it or steers the turn.
type runningActions struct {
	look
	Blk  *kit.UIBlock
	Pv   *PaneView
	Size func() float32
	// Written reports that there is something to send.
	Written func() bool
	// Wordless has the buttons show their icon only, where a row is full.
	Wordless func() bool
	Fire     func(text string, steer bool)
}

func (r runningActions) send(steer bool) {
	if !r.Pv.TransUI.Busy {
		r.Fire(r.Pv.Draft, steer)
	}
}

func (r runningActions) steers() bool {
	_, _, steer := r.agentFollowUp(r.Blk)
	return steer
}

func (r runningActions) word() string {
	word, _, _ := r.agentFollowUp(r.Blk)
	return word
}

func (r runningActions) tip() string {
	_, tip, _ := r.agentFollowUp(r.Blk)
	return tip
}

func (r runningActions) sendIcon(col s.Color) {
	live.Show(r.steers, func() { kit.AgentSteerIcon.StandardView(col) }, func() { kit.AgentQueueIcon.StandardView(col) })
}

func (r runningActions) sends() bool { return r.Written() && !r.Pv.Creating.CreatingSession }

func (r runningActions) render() {
	p := r.P
	if kit.UsesTouchControls() {
		r.touch()
		return
	}
	size := r.Size()
	(&workbench.ComposerActions{
		ShowSend: r.sends,
		OnSend:   func() { r.send(r.steers()) },
		OnStop:   func() { r.AgentRequestStopTurn(r.Blk.SessionID) },
		Style: workbench.ComposerActionStyle{
			Size:   size,
			Radius: size / 2,

			SendBackground: p.Accent,
			SendPressed:    p.Accent.Alpha(0.85),
			SendHover:      p.Accent.Alpha(0.92),
			SendForeground: p.AccentOnSolid,
			SendInset:      true,
			SendLabel:      r.word,
			SendTooltip:    func() string { return r.tip() + agentComposerSubmitHint() },
			SendIcon:       r.sendIcon,

			StopBackground: p.DangerContainer,
			StopBorder:     p.Danger,
			StopPressed:    p.Danger.Alpha(0.25),
			StopHover:      p.Danger.Alpha(0.18),
			StopForeground: p.DangerOnContainer,
			StopLabel:      r.Tx.AgentStop(),
			StopTooltip:    r.Tx.AgentStop(),
			StopIcon:       func(col s.Color) { kit.AgentStopIcon.StandardView(col) },
		},
	}).Render()
}

func (r runningActions) touch() {
	size := live.Of(r.Size)
	room := func() touchFollowUpLook { return r.touchFollowUp(r.Size(), r.Wordless()) }
	round := func() float32 { return size() / 2 }
	ui.Row().Style(s.Gap(live.Of(func() float32 { return room().gap })), s.NoShrink(true)).Children(func() {
		r.stop(size)
		live.Show(r.sends, func() {
			still := kit.MotionContextDisabled()
			btn := ui.ButtonBase().Style(s.Height(size), s.MinWidth(size), s.Radius(round), s.NoShrink(true)).Group().
				Label(live.Of(r.word)).Tooltip(live.Of(r.tip))
			btn.Children(func() {
				pill := ui.Row().Style(
					s.Height(size), s.Width(live.Of(func() float32 { return room().width(r.word()) })), s.Radius(round),
					s.Gap(touchFollowUpWordGap), s.Justify(s.Center),
					s.Background(r.P.Accent), s.Shadow(s.BoxShadow{Y: 1, Color: s.RGBA(255, 255, 255, 0.28), Inset: true}),
				)
				if !kit.HasTouchPointer() {
					pill.Style(s.GroupHover(s.Background(r.P.Accent.Alpha(0.92))))
				}
				pill.Style(s.GroupPressed(s.Background(r.P.Accent.Alpha(0.85))))
				if !still {
					pill.Style(s.Enter(s.Opacity(0.72), s.Scale(0.94)), ui.Animate(&ui.Transition{Animation: ui.Animation{Duration: 140 * time.Millisecond, Ease: kit.PixelEaseOut}, Opacity: true, Pose: true}))
				}
				kit.ApplyTouchPressScaleTarget(btn, pill, 0.94, still)
				pill.Children(func() {
					ui.Row().Style(s.Width(kit.UIIconSize), s.Height(kit.UIIconSize), s.Justify(s.Center), s.NoShrink(true)).Children(func() { r.sendIcon(r.P.AccentOnSolid) })
					live.Show(func() bool { return !r.Wordless() }, func() {
						ui.Text(live.Of(r.word)).Style(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightStrong), s.TextColor(r.P.AccentOnSolid), s.SingleLine(true))
					})
				})
			})
			kit.BindTouchClick(btn, func() {
				kit.PlayTouchHapticMedium()
				r.send(r.steers())
			})
			r.Host.AttachAdaptiveContextMenuLazy(r.P, btn, "composer-followup-mode-"+r.Blk.ID, r.Tx.AgentFollowUpMenuTitle(), r.choices)
		})
	})
}

// choices are both things a message to a working agent can do, what it does by
// itself first.
func (r runningActions) choices() []kit.ActionSheetItem {
	steers := r.steers()
	queue := kit.ActionSheetItem{
		Label: r.Tx.AgentQueueButton(), Subtitle: r.Tx.AgentFollowUpQueueShortDesc(), Icon: &kit.AgentQueueIcon,
		Checked: !steers, Run: func() { r.send(false) },
	}
	steer := kit.ActionSheetItem{
		Label: r.Tx.AgentFollowUpSteerNowAction(), Subtitle: r.Tx.AgentFollowUpSteerShortDesc(), Icon: &kit.AgentSteerIcon,
		Checked: steers, Run: func() { r.send(true) },
	}
	if steers {
		return []kit.ActionSheetItem{steer, queue}
	}
	return []kit.ActionSheetItem{queue, steer}
}

// stop is a button as large as a finger wants it, with a smaller circle.
func (r runningActions) stop(size func() float32) {
	p := r.P
	shown := live.Of(func() float32 { return min(r.Size(), 36) })
	btn := ui.ButtonBase().Style(s.Width(size), s.Height(size), s.Radius(live.Of(func() float32 { return r.Size() / 2 })), s.NoShrink(true)).Group().
		Label(r.Tx.AgentStop()).Tooltip(r.Tx.AgentStop())
	btn.Children(func() {
		circle := ui.Row().Style(s.Width(shown), s.Height(shown), s.Radius(live.Of(func() float32 { return min(r.Size(), 36) / 2 })), s.Justify(s.Center),
			s.Background(p.DangerContainer), s.BorderWidth(0.75), s.BorderColor(p.Danger.Alpha(0.32)),
			s.GroupHover(s.Background(p.Danger.Alpha(0.18))), s.GroupPressed(s.Background(p.Danger.Alpha(0.24))))
		kit.ApplyTouchPressScaleTarget(btn, circle, 0.96, kit.MotionContextDisabled())
		circle.Children(func() { kit.AgentStopIcon.StandardView(p.DangerOnContainer) })
	})
	kit.BindTouchClick(btn, func() {
		kit.PlayTouchHapticWarning()
		r.AgentRequestStopTurn(r.Blk.SessionID)
	})
}
