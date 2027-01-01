package sidebar

import (
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// drag is a chat that the pointer drags out of its row, onto another chat or
// into a folder, or out of its folder.
type drag struct {
	// row is the row it is dragged out of (its list and id), id the chat, and
	// folder the folder it is in.
	row, id, folder string
	// over is what would take it: a chat, a folder, or dropOut.
	over string
	// stay stops the wait for a folder to open under it.
	stay func()
}

// dropOut takes a chat out of its folder.
const dropOut = "out"

// springOpens is how long a chat is held over a folder until it opens.
const springOpens = 450 * time.Millisecond

func (g *drag) on() bool { return g.id != "" }

func (g *drag) wait(stop func()) {
	if g.stay != nil {
		g.stay()
	}
	g.stay = stop
}

// dragging notes that a row is dragged, or not any more.
func (ctl *Controller) dragging(row, id, folder string, on bool) {
	ctl.drag.wait(nil)
	ctl.drag = drag{}
	if on {
		ctl.drag = drag{row: row, id: id, folder: folder}
		ctl.hover.close()
	}
}

// takesChats has el take the chats dropped on it into the folder of the chat id,
// which stands there or is made so.
func (d *pen) takesChats(el ui.Element, id string) {
	ctl, c := d.ctl, ui.Current()
	takes := func(ref SessionDragRef) (string, bool) {
		chat := ctl.resolveDragRefSessionID(ref)
		return chat, ctl.canDropSessionIntoFamily(chat, id)
	}
	el.OnDragOver(func(ref SessionDragRef, on bool) {
		ctl.drag.wait(nil)
		ctl.drag.over = ""
		if _, ok := takes(ref); on && ok {
			ctl.drag.over = id
			ctl.drag.wait(c.After(springOpens, func() {
				if ctl.drag.over == id {
					ctl.ensureFamilyExpanded(id)
				}
			}))
		}
	})
	el.OnDrop(func(ref SessionDragRef, _ ui.Point) {
		if chat, ok := takes(ref); ok {
			kit.PlayTouchHapticSelection()
			ctl.ensureFamilyExpanded(id)
			ctl.h.SetSidebarSessionGroup(chat, id)
		}
	})
}

// letsChatsOut has the list take a chat that is dropped beside the others out of
// its folder.
func (d *pen) letsChatsOut(list ui.Element) {
	ctl := d.ctl
	grouped := func(ref SessionDragRef) (string, bool) {
		chat := ctl.resolveDragRefSessionID(ref)
		_, ok := ctl.isGroupedChildSession(chat)
		return chat, ok
	}
	list.OnDragOver(func(ref SessionDragRef, on bool) {
		ctl.drag.over = ""
		if _, ok := grouped(ref); on && ok {
			ctl.drag.over = dropOut
		}
	})
	list.OnDrop(func(ref SessionDragRef, _ ui.Point) {
		if chat, ok := grouped(ref); ok {
			kit.PlayTouchHapticSelection()
			ctl.h.SetSidebarSessionGroup(chat, "")
		}
	})
}

// dropMark frames what takes the chat over it, over its own border of rim, with
// more in the frame.
func (d *pen) dropMark(id string, radius, rim float32, more func()) {
	live.Show(func() bool { return d.ctl.drag.over == id }, func() {
		ui.Box().IgnoreInput(true).Style(fills, s.Insets(-rim), s.ZIndex(2), s.Radius(radius), s.Background(d.p.Accent.Alpha(.08)), s.BorderWidth(1.5), s.BorderColor(d.p.Accent.Alpha(.80))).Children(func() {
			if more != nil {
				more()
			}
		})
	})
}

// dropBadge says that a row makes a folder with the chat over it.
func (r *chatRow) dropBadge() {
	high := min(20, max(18, r.high-6))
	ground := r.surf.PopoverBg.Mix(r.p.Accent, .14)
	ground.A = 250
	ui.Row().Style(
		s.Position(s.Absolute), s.Right(4.5), s.Top((r.high-high)/2-1.5), s.Height(high), s.Padding(0, 6), s.Radius(6), s.Gap(4), middle,
		s.Background(ground), s.BorderWidth(.75), s.BorderColor(r.p.Accent.Alpha(.55)),
	).Children(func() {
		ui.Box().Style(s.Width(12), s.Height(12), centre, s.Scale(.75), stays).Children(func() { kit.AgentFolderIcon.StandardView(r.p.Accent) })
		r.line(r.tx.SidebarFamilyDropGroupBadge(), kit.FontCaption, kit.WeightMedium, r.p.Accent).Style(stays)
	})
}

// wayOut is where a chat in a folder is let go to take it out, over the end of the
// list.
func (d *pen) wayOut() {
	ctl := d.ctl
	live.Show(func() bool { return ctl.drag.folder != "" }, func() {
		live.From(func() bool { return ctl.drag.over == dropOut }, func(over bool) {
			ground, edge, width := d.surf.PopoverBg, d.surf.PopoverBorder, float32(.75)
			ground.A = 248
			tone, label := d.tones.Section, d.tx.SidebarFamilyDragOutHint()
			if over {
				ground, edge, width = ground.Mix(d.p.Accent, .14), d.p.Accent.Alpha(.85), 1.5
				ground.A = 252
				tone, label = d.p.Accent, d.tx.SidebarFamilyReleaseToRemove()
			}
			ui.Row().Style(
				s.Position(s.Absolute), s.Left(6), s.Right(6), s.Bottom(6), s.Height(34), s.Radius(10), s.Padding(0, 10), s.Gap(6), centre, s.ZIndex(3),
				s.Background(ground), s.BorderWidth(width), s.BorderColor(edge), s.Shadow(s.BoxShadow{Y: 4, Blur: 14, Color: s.RGBA(0, 0, 0, .18)}),
			).Children(func() {
				kit.AgentFolderRemoveIcon.StandardView(tone).Style(stays)
				d.line(label, kit.FontLabel, kit.WeightMedium, tone)
			})
		})
	})
}
