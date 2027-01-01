package shell

import (
	"strings"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

type ToastQueue struct {
	Pending []ui.Toast
	Closes  []string
}

// QueueToast posts a toast from outside a window, such as an RPC completion or a
// tray action. The window that the user looks at takes it, so that the result
// does not appear in a hidden or occluded one.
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
		ctl.QueueToast("error", ctl.host.Tx().NotifStatusError(), msg)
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

// takeToasts hands the toasts that wait to the window it is called in. A window
// in the background leaves them to the one that the user looks at.
func (ctl *Controller) takeToasts(c *ui.Context) {
	if len(ctl.Toasts.Pending) == 0 && len(ctl.Toasts.Closes) == 0 {
		return
	}
	if w := mygo.FocusedWindow(); w != nil && !w.IsDestroyed() && !c.WindowActive().Peek() {
		return
	}
	closes, pending := ctl.Toasts.Closes, ctl.Toasts.Pending
	ctl.Toasts = ToastQueue{}
	for _, id := range closes {
		c.CloseToast(id)
	}
	for _, t := range pending {
		c.AddToast(t)
	}
}

// noticeRoom is where the messages of the app stand, and their room to the edges
// of the window: 0 to 2 are at its top, from left to right, and 3 to 5 at its
// bottom.
type noticeRoom struct {
	pos                      int
	top, right, bottom, left float32
}

func (r noticeRoom) atTop() bool { return r.pos < 3 }

// noticeRoom is where the user has messages stand. A phone has the dock, the
// composer, and the home indicator at the bottom, so there they stand below the
// top bar, and below the bar of a picture or a video that fills the screen.
func (ctl *Controller) noticeRoom() noticeRoom {
	vp := ctl.host.Viewport()
	r := noticeRoom{
		pos: ctl.host.Prefs().Notifications.Position,
		top: max(16, vp.SafeTop+8), right: max(16, vp.SafeRight+8), bottom: max(16, vp.SafeBottom+8), left: max(16, vp.SafeLeft+8),
	}
	if vp.IsCompact() {
		below := kit.PhoneTopSafeInset(vp, ctl.host.IsDesktopPlatform()) + kit.PhoneTopBarRowHeight + 4
		if ctl.host.HasOpenMediaModal() {
			below += kit.PhoneTopBarRowHeight
		}
		r.pos, r.top = 1, max(r.top, below)
	}
	return r
}

// width is the room that a message has in a window as wide as this one.
func (ctl *Controller) noticeWidth(r noticeRoom) float32 {
	return max(180, ctl.host.Viewport().WindowW-r.left-r.right)
}

// place has the messages in el, which fills the window, stand where room says,
// and the pointer reach what is beside them.
func (r noticeRoom) place() s.Attr {
	down, across := s.Start, s.Start
	if !r.atTop() {
		down = s.End
	}
	switch r.pos % 3 {
	case 1:
		across = s.Center
	case 2:
		across = s.End
	}
	return s.Of(s.Padding(r.top, r.right, r.bottom, r.left), s.Justify(down), s.Align(across))
}

// RenderToasts shows the toasts of the window, those that the engine keeps
// (Context.Toast) and those that wait for a window, as pills.
func (ctl *Controller) RenderToasts(p kit.Palette) {
	c, tx := ui.Current(), ctl.host.Tx()
	live.Sync(func() { ctl.takeToasts(c) })
	ui.Watch(c.WindowActive().Get, func(active, _ bool) {
		if active {
			ctl.takeToasts(c)
		}
	})

	acting := ui.NewSignal(0) // how many of them have a button
	room := live.Of(func() noticeRoom {
		r := ctl.noticeRoom()
		if vp := ctl.host.Viewport(); vp.IsCompact() && acting.Get() > 0 {
			// A notice with a button stands above the bottom bar, in reach of the thumb.
			home, keyboard := kit.PhoneBottomInsets(vp)
			r.pos, r.bottom = 4, kit.PhoneDockScrollPadBottom(vp, home, keyboard)-4
		}
		return r
	})
	ui.ToastViewportBase(func(all ui.Element) {
		all.PassThrough(true).Style(s.Position(s.Absolute), s.Insets(0), s.Gap(8), live.Style(func() s.Attr { return room().place() }))
	}, func(t ui.ToastParts) {
		acts := false
		count := func(on bool) {
			if on == acts {
				return
			}
			acts = on
			acting.Update(func(n int) int {
				if on {
					return n + 1
				}
				return n - 1
			})
		}
		ui.Watch(func() bool { return t.Now().Action != "" }, func(on, _ bool) { count(on) })
		ui.OnCleanup(func() { count(false) })

		open := ui.NewSignal(false)
		kit.PillNoticeMotion(t.Root, ui.Untrack(func() bool { return room().atTop() })).Children(func() {
			kit.RenderPillToastCard(kit.PillToastCardArgs{
				Palette: p, CloseLabel: tx.NotifDismiss(), ExpandHint: tx.PillExpandDetails(), CollapseHint: tx.PillCollapseDetails(),
				Model: func() kit.PillToastModel {
					now := t.Now()
					return kit.PillToastModel{
						ID: now.ID, Title: now.Title, Body: now.Description, Status: now.Type,
						ActionLabel: now.Action, OnAction: now.OnAction, OnClose: t.Dismiss,
					}
				},
				AvailW:   func() float32 { return ctl.noticeWidth(room()) },
				Expanded: open.Get, OnToggleExpand: func() { open.Set(!open.Peek()) },
			})
		})
	})
}
