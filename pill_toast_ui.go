package main

import (
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"strings"
	"time"
)

func (a *app) pillMotionDisabled(c *ui.Context) bool {
	return a.agentMotionDisabled(c)
}

// queueToast posts a toast from a callback that has no ui.Context, such as an
// RPC completion or a tray action. The next frame of whichever window renders
// the toast viewport hands it to that window, so the result appears where the
// user is looking instead of in a hidden or occluded window.
func (a *app) queueToast(kind, title, body string) {
	if strings.TrimSpace(title) == "" && strings.TrimSpace(body) == "" {
		return
	}
	a.pendingToasts = append(a.pendingToasts, ui.Toast{Type: kind, Title: title, Description: body})
	a.invalidateAllWindows()
}

func (a *app) queueErrorToast(err error) {
	if err == nil {
		return
	}
	if msg := a.formatAppError(err); msg != "" {
		if a.diag.enabled.Load() {
			a.recordDiag("ui", "error_toast", diagnosticErrorFields(err))
		}
		a.queueToast("error", a.msg().NotifStatusError(), msg)
	}
}

// queueToastID posts a toast that a later toast with the same ID replaces, as
// for work that reports its progress and then its result.
func (a *app) queueToastID(id, kind, title, body string, timeout time.Duration) {
	if strings.TrimSpace(title) == "" && strings.TrimSpace(body) == "" {
		return
	}
	a.dropPendingToast(id)
	a.pendingToasts = append(a.pendingToasts, ui.Toast{ID: id, Type: kind, Title: title, Description: body, Timeout: timeout})
	a.invalidateAllWindows()
}

// closeToastID closes a toast posted with queueToastID, including one queued
// but not yet handed to a window.
func (a *app) closeToastID(id string) {
	if strings.TrimSpace(id) == "" {
		return
	}
	a.dropPendingToast(id)
	a.pendingToastCloses = append(a.pendingToastCloses, id)
	a.invalidateAllWindows()
}

func (a *app) dropPendingToast(id string) {
	if len(a.pendingToasts) == 0 {
		return
	}
	kept := a.pendingToasts[:0]
	for _, t := range a.pendingToasts {
		if t.ID != id {
			kept = append(kept, t)
		}
	}
	a.pendingToasts = kept
}

func (a *app) flushQueuedToasts(c *ui.Context) {
	if len(a.pendingToasts) == 0 && len(a.pendingToastCloses) == 0 {
		return
	}
	// A background window must not consume a toast the focused window should
	// show, or the result lands behind the window the user is looking at.
	if w := mygo.FocusedWindow(); w != nil && !w.IsDestroyed() && !c.WindowActive() {
		return
	}
	closes := a.pendingToastCloses
	a.pendingToastCloses = nil
	for _, id := range closes {
		c.CloseToast(id)
	}
	pending := a.pendingToasts
	a.pendingToasts = nil
	for _, t := range pending {
		c.AddToast(t)
	}
}

// renderWindowPillToasts replaces MyGo's default rectangular window toast viewport
// with the Lenso Pill Toast component for all c.Toast / c.ToastAction calls.
func (a *app) renderWindowPillToasts(c *ui.Context, p kit.Palette) {
	a.flushQueuedToasts(c)
	tx := a.tx(c)
	pos := a.prefs.Notifications.Position
	disableMotion := a.pillMotionDisabled(c)
	ui.ToastViewportBase(c, func(viewport ui.Element, toasts []ui.Toast) {
		vp := a.viewport
		if vp.WindowW == 0 {
			vp = a.updateViewportProfile(c)
		}
		if vp.IsCompact() {
			// Compact phones dock the composer and Home Indicator along the bottom edge,
			// so anchor pill toasts cleanly below the top Dynamic Island safe area.
			pos = 1
		}
		topPad := max(float32(16), vp.SafeTop+8)
		rightPad := max(float32(16), vp.SafeRight+8)
		bottomPad := max(float32(16), vp.SafeBottom+8)
		leftPad := max(float32(16), vp.SafeLeft+8)
		viewport.Padding(topPad, rightPad, bottomPad, leftPad).Gap(8)
		if pos < 3 {
			viewport.Justify(ui.Start)
		} else {
			viewport.Justify(ui.End)
		}
		switch pos % 3 {
		case 0:
			viewport.AlignItems(ui.Start)
		case 1:
			viewport.AlignItems(ui.Center)
		default:
			viewport.AlignItems(ui.End)
		}
		if len(toasts) == 0 {
			return
		}
		availW := max(float32(180), vp.WindowW-leftPad-rightPad)
		if availW <= 0 {
			availW = 420
		}
		exitY := float32(10)
		if pos < 3 {
			exitY = -10
		}
		for _, ts := range toasts {
			parts := ui.ToastBase(c, ts)
			if !disableMotion {
				parts.Root.Transition(ui.ElementTransition{
					Position:     true,
					Duration:     180 * time.Millisecond,
					ExitDuration: 135 * time.Millisecond,
					Ease:         kit.MotionEaseOut,
					Exit:         &ui.Motion{Y: exitY, Scale: 0.95, Opacity: 0},
				})
			}
			seq := ui.Local(parts.Root, "win-toast-seq", func() uint64 { return uint64(c.Now().UnixNano()) | 1 })
			shown := ui.Local(parts.Root, "win-toast-at", func() time.Time { return c.Now() })
			exp := ui.Local(parts.Root, "win-toast-exp", func() bool { return false })
			parts.Root.Children(func() {
				kit.RenderPillToastCard(c, kit.PillToastCardArgs{
					Palette:     p,
					CardKey:     "win-toast-" + ts.ID,
					InstanceSeq: *seq,
					Model: kit.PillToastModel{
						ID:          ts.ID,
						Title:       ts.Title,
						Body:        ts.Description,
						Status:      ts.Type,
						ActionLabel: ts.Action,
						OnAction:    ts.OnAction,
						OnClose:     func() { c.CloseToast(ts.ID) },
					},
					Expanded:       *exp,
					OnToggleExpand: func() { *exp = !*exp },
					CloseLabel:     tx.NotifDismiss(),
					ExpandHint:     tx.PillExpandDetails(),
					CollapseHint:   tx.PillCollapseDetails(),
					Pos:            pos,
					ShownAt:        *shown,
					DisableMotion:  disableMotion,
					GlassMaterial:  a.material == 0,
					SheetAnim:      a.gestureSheetAnim(c),
					AvailW:         availW,
				})
			})
		}
	})
}
