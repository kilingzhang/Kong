package shell

import (
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
)

type ToastQueue struct {
	Pending []ui.Toast
	Closes  []string
}

// QueueToast posts a toast from a callback that has no ui.Context, such as an
// RPC completion or a tray action. The next frame of whichever window renders
// the toast viewport hands it to that window, so the result appears where the
// user is looking instead of in a hidden or occluded window.
func (ctl *Controller) QueueToast(kind, title, body string) {
	if strings.TrimSpace(title) == "" && strings.TrimSpace(body) == "" {
		return
	}
	ctl.Toasts.Pending = append(ctl.Toasts.Pending, ui.Toast{Type: kind, Title: title, Description: body})
	ctl.host.InvalidateAllWindows()
}

// ActionBlockedToast explains why an action cannot run right now so controls stay clickable.
func (ctl *Controller) ActionBlockedToast(title, reason string) {
	if strings.TrimSpace(reason) == "" {
		return
	}
	if strings.TrimSpace(title) == "" {
		title = reason
		reason = ""
	}
	ctl.QueueToast("blocked", title, reason)
}

func (ctl *Controller) QueueErrorToast(err error) {
	if err == nil {
		return
	}
	if msg := ctl.host.FormatAppError(err); msg != "" {
		if ctl.DiagEnabled() {
			ctl.RecordDiag("ui", "error_toast", DiagnosticErrorFields(err))
		}
		ctl.QueueToast("error", ctl.host.Messages(nil).NotifStatusError(), msg)
	}
}

// QueueToastID posts a toast that a later toast with the same ID replaces, as
// for work that reports its progress and then its result.
func (ctl *Controller) QueueToastID(id, kind, title, body string, timeout time.Duration) {
	if strings.TrimSpace(title) == "" && strings.TrimSpace(body) == "" {
		return
	}
	ctl.dropPendingToast(id)
	ctl.Toasts.Pending = append(ctl.Toasts.Pending, ui.Toast{ID: id, Type: kind, Title: title, Description: body, Timeout: timeout})
	ctl.host.InvalidateAllWindows()
}

// QueueToastSpec posts a pre-configured toast (such as a toast with an action button),
// replacing any queued toast with the same non-empty ID.
func (ctl *Controller) QueueToastSpec(t ui.Toast) {
	if strings.TrimSpace(t.Title) == "" && strings.TrimSpace(t.Description) == "" {
		return
	}
	if t.ID != "" {
		ctl.dropPendingToast(t.ID)
	}
	ctl.Toasts.Pending = append(ctl.Toasts.Pending, t)
	ctl.host.InvalidateAllWindows()
}

// CloseToastID closes a toast posted with QueueToastID, including one queued
// but not yet handed to a window.
func (ctl *Controller) CloseToastID(id string) {
	if strings.TrimSpace(id) == "" {
		return
	}
	ctl.dropPendingToast(id)
	ctl.Toasts.Closes = append(ctl.Toasts.Closes, id)
	ctl.host.InvalidateAllWindows()
}

func (ctl *Controller) dropPendingToast(id string) {
	if len(ctl.Toasts.Pending) == 0 {
		return
	}
	kept := ctl.Toasts.Pending[:0]
	for _, t := range ctl.Toasts.Pending {
		if t.ID != id {
			kept = append(kept, t)
		}
	}
	ctl.Toasts.Pending = kept
}

func (ctl *Controller) flushQueuedToasts(c *ui.Context) {
	if len(ctl.Toasts.Pending) == 0 && len(ctl.Toasts.Closes) == 0 {
		return
	}
	// A background window must not consume a toast the focused window should
	// show, or the result lands behind the window the user is looking at.
	if w := mygo.FocusedWindow(); w != nil && !w.IsDestroyed() && !c.WindowActive() {
		return
	}
	closes := ctl.Toasts.Closes
	ctl.Toasts.Closes = nil
	for _, id := range closes {
		c.CloseToast(id)
	}
	pending := ctl.Toasts.Pending
	ctl.Toasts.Pending = nil
	for _, t := range pending {
		c.AddToast(t)
	}
}

// noticePlace is where messages of the app stand, and their room at the top.
// The user picks one of six places, from the top left to the bottom right. A
// phone has the dock, the composer, and the home indicator at the bottom, so
// there they stand below the top bar, and below the bar of a picture or a video
// that fills the screen.
func (ctl *Controller) noticePlace(vp kit.ViewportProfile) (pos int, topPad float32) {
	topPad = max(float32(16), vp.SafeTop+8)
	if vp.IsCompact() {
		below := kit.PhoneTopSafeInset(vp, ctl.host.IsDesktopPlatform()) + kit.PhoneTopBarRowHeight + 4
		if ctl.host.HasOpenMediaModal() {
			below += kit.PhoneTopBarRowHeight
		}
		return 1, max(topPad, below)
	}
	return ctl.host.Prefs().Notifications.Position, topPad
}

// RenderWindowPillToasts replaces MyGo's default rectangular window toast viewport
// with the Lenso Pill Toast component for all c.Toast / c.ToastAction calls.
func (ctl *Controller) RenderWindowPillToasts(c *ui.Context, p kit.Palette) {
	ctl.flushQueuedToasts(c)
	tx := ctl.host.Messages(c)
	disableMotion := ctl.host.MotionDisabled(c)
	ui.ToastViewportBase(c, func(viewport ui.Element, toasts []ui.Toast) {
		vp := ctl.host.Viewport()
		if vp.WindowW == 0 {
			vp = ctl.host.UpdateViewportProfile(c)
		}
		pos, topPad := ctl.noticePlace(vp)
		rightPad := max(float32(16), vp.SafeRight+8)
		bottomPad := max(float32(16), vp.SafeBottom+8)
		leftPad := max(float32(16), vp.SafeLeft+8)
		if vp.IsCompact() && slices.ContainsFunc(toasts, func(ts ui.Toast) bool { return ts.Action != "" }) {
			// A notice with a button stands above the bottom bar, in reach of the thumb.
			hwBottom, kbOpen := kit.PhoneBottomInsets(c, vp)
			pos, bottomPad = 4, kit.PhoneDockScrollPadBottom(vp, hwBottom, kbOpen)-4
		}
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
					GlassMaterial:  *ctl.host.MaterialPtr() == 0,
					SheetAnim:      ctl.host.GestureSheetAnim(c),
					AvailW:         availW,
				})
			})
		}
	})
}
