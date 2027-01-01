package sidebar

import (
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// rowSpec is where a row stands.
type rowSpec struct {
	// prefix is that of the list, as a chat may have a row in two of them.
	prefix    string
	role      rowRole
	density   density
	inProject bool   // under the heading of its project
	folder    string // the folder it is in
	// place is where it stands in the recent chats, which it keeps while it is
	// open. It is nil for a list where nothing keeps its place.
	place func() int
	// found tells what a search says of a chat it found, and marked whether the
	// keys are on it. They are nil for other rows.
	found  func(*agentproto.Session) (owner, words string, semantic bool)
	marked func() bool
}

// rowSize is how large the parts of a row are.
type rowSize struct {
	high, radius         float32
	padV, padH, gap      float32
	titleSize, titleHigh float32
	metaSize, metaHigh   float32
	badge, badgeRadius   float32 // of the project
	mark                 float32 // of the pin and the fork
}

func (d *pen) rowSize(of density) rowSize {
	z := rowSize{
		high: d.rowHigh(of), radius: 9, padV: 4, padH: 8,
		titleSize: kit.FontBody, titleHigh: 18, metaSize: kit.FontCaption, metaHigh: 15,
		badge: 14, badgeRadius: 3.5, mark: min(kit.WorkspaceControlSize(16), 18),
	}
	if of == shortRow {
		z.padV = 3
		z.titleHigh = max(18, z.high-2*z.padV)
	}
	if d.phone {
		z.radius, z.badge, z.badgeRadius = kit.PhoneCardRadius, 16, 4.5
		if of == settledRow {
			z.radius = 10
		} else {
			z.padV, z.padH, z.gap = 9, 12, 3
			z.titleSize, z.titleHigh, z.metaSize, z.metaHigh = kit.FontHeading, 22, kit.FontBody, 18
		}
	}
	return z
}

// chatRow is the row of a chat as it is drawn.
type chatRow struct {
	*pen
	rowSpec
	rowSize
	id, title string
	now       func() *agentproto.Session
	facts     func() rowFacts
	// room is the hive that lives in the chat, which its row stands for. It is
	// nil for the row of a chat.
	room func() RoomRow
	// open says that the chat is the open one, over that the pointer is on the
	// row, and acts that the row offers what can be done with it.
	open, over, acts func() bool
	// endW is how wide the end of the row is that comes after its pin.
	endW ui.Signal[float32]
	// reopening says that the row of a settled chat offers to take it back.
	reopening ui.Signal[bool]
}

// row draws the row of a chat, which may be that of a hive that lives in it, or a
// field for a new title.
func (d *pen) row(id string, sp rowSpec, now func() *agentproto.Session) {
	ctl := d.ctl
	type kind struct{ hive, renamed bool }
	live.From(func() kind {
		_, hive := ctl.roomRow(id)
		return kind{hive: hive, renamed: !hive && ctl.search.RenamingSessionID == id && ctl.search.RenamingSessionSource == sp.prefix}
	}, func(is kind) {
		switch {
		case is.hive:
			d.hiveRow(id, sp, now)
		case is.renamed:
			d.renameRow(id, sp, now)
		default:
			live.From(func() string { return ctl.sessionTitle(d.tx, now()) }, func(title string) {
				r := d.newRow(id, title, sp, now)
				r.facts = live.Memo(func() rowFacts { return d.rowFacts(now(), sp) })
				if d.touch && !d.phone {
					r.swipes()
					return
				}
				r.draw(nil)
			})
		}
	})
}

func (d *pen) newRow(id, title string, sp rowSpec, now func() *agentproto.Session) *chatRow {
	return &chatRow{
		pen: d, rowSpec: sp, rowSize: d.rowSize(sp.density), id: id, title: title, now: now,
		open: live.Of(func() bool { return d.ctl.list.open == id }),
	}
}

// draw draws the row. sw has its place where a finger can pull it aside.
func (r *chatRow) draw(sw *swiped) (row, btn ui.Element) {
	ctl := r.ctl
	row = ui.Column().Style(s.MinHeight(r.high), s.Radius(r.radius), s.MinWidth(0), stays)
	over := kit.Over(row)
	r.over = live.Of(func() bool { return over() && !ctl.drag.on() })
	r.acts = live.Of(func() bool { return r.over() && !kit.IsPhoneWorkspace() && !r.facts().busy() })
	kit.HoldSelection(row, func() {
		r.openMark(r.open, r.radius, r.prefix)
		btn = ui.ButtonBase().Label(cleanAgentLabel(r.title)).AccessSelected(r.open).
			Description(live.Of(func() string { return r.facts().engineLabel })).
			Style(wide, stays, s.MinWidth(0), s.Height(r.high), s.Radius(r.radius)).
			OnClick(func() {
				if sw == nil || !sw.took() {
					r.press()
				}
			})
		btn.Children(r.says)
		if r.density != fullRow {
			btn.Tooltip(live.Of(r.tip))
		}
		switch {
		case r.density == settledRow:
			btn.Style(s.Padding(0, 8), s.Gap(6), s.Justify(s.Start))
			r.reopenButton(btn)
		case r.density == shortRow:
			btn.Style(s.Padding(r.padV, r.padH), s.PaddingRight(r.roomForActs), s.Gap(6), s.Justify(s.Start))
		case r.room == nil:
			btn.Style(s.Direction(s.Vertical), s.Align(s.Stretch), s.Justify(s.Center), s.Padding(r.padV, r.padH), s.Gap(r.gap))
		default:
			btn.Style(s.Padding(r.padV, r.padH), s.Justify(s.Start))
		}
		if r.room != nil {
			btn.Style(s.Gap(8))
		}
		if r.density != settledRow {
			r.pinButton()
			r.settleButton()
		}
		if r.role == rowAlone && r.room == nil {
			rim := float32(0)
			if r.glass {
				rim = kit.SelectionRimWidth(r.t.Dark)
			}
			r.dropMark(r.id, r.radius, rim, r.dropBadge)
		}
	})
	r.presses(btn)
	r.surface(row, kit.Down(btn), sw)
	if r.room != nil {
		ctl.h.AttachAdaptiveContextMenuLazy(r.p, row, "room-actions-"+r.prefix+r.id, r.title, r.hiveMenu)
		return row, btn
	}
	if !r.touch {
		btn.DragFrom(func() any {
			sess := r.now()
			proj, _ := ctl.h.FindProject(sess.ProjectID)
			return ctl.h.BuildSessionReference(*sess, proj.Name)
		}).OnDragging(func(on bool) { ctl.dragging(r.prefix+r.id, r.id, r.folder, on) })
		row.Style(kit.Holds(func() bool { return ctl.drag.row == r.prefix+r.id }, s.Opacity(.42)))
		if r.role == rowAlone {
			r.takesChats(row, r.id)
		}
		r.hoverCardOf(row)
	}
	ctl.h.AttachAdaptiveContextMenuLazy(r.p, row, "session-actions-"+r.prefix+r.id, cleanAgentLabel(r.title), func() []kit.ActionSheetItem {
		return ctl.chatMenu(r.tx, *r.now(), r.rowSpec, r.facts().busy())
	})
	return row, btn
}

// says writes on the row.
func (r *chatRow) says() {
	if r.room != nil {
		r.hiveSays()
		return
	}
	live.From(r.facts, func(f rowFacts) {
		switch r.density {
		case settledRow:
			r.settledLine(f)
		case shortRow:
			r.oneLine(f)
		default:
			r.twoLines(f)
		}
	})
}

// presses gives a button of the list its answer to a finger or the pointer.
func (r *chatRow) presses(btn ui.Element) {
	scale := float32(.985)
	if r.phone && r.density == fullRow {
		scale = .973
	}
	kit.ApplyTouchPressScale(btn, scale, r.still)
}

// press opens the chat, or the helper whose question its row shows.
func (r *chatRow) press() {
	ctl, sess := r.ctl, r.now()
	kit.PlayTouchHapticSelection()
	ctl.h.SetCompactSidebarOpen(false)
	if r.place != nil {
		if at := r.place(); at >= 0 {
			ctl.shelves.SidebarRecentSessionID = r.id
			ctl.shelves.SidebarRecentPosition = at
		}
	}
	ctl.h.EnterPhoneThreadView()
	asks := ctl.AsksInRow(*sess)
	switch {
	case r.room != nil:
		ctl.h.OpenRoom(r.room().Key)
	case asks != "" && asks != ctl.h.ActiveSidebarSessionID():
		ctl.h.BindActivePaneToSession(asks)
	case sess.ArchivedAt != nil || sess.Status == "archived":
		ctl.h.OpenSessionFromSearch(r.id)
	default:
		ctl.h.BindActivePaneToSession(r.id)
	}
}

type sidebarSelectionMatchKey struct{}

// openMark is the ground of the open chat, which glides from one row to the next.
func (d *pen) openMark(open func() bool, radius float32, prefix string) {
	if d.phone {
		return
	}
	live.Show(open, func() {
		mark := ui.Box().Style(fills, s.ZIndex(-1), s.Radius(radius)).IgnoreInput(true)
		kit.PaintSidebarSelection(d.t, d.p, d.glass, mark)
		// The row of a chat at work also shows above the folded drawer. The
		// ground does not fly between the two as the drawer folds.
		if prefix != workPrefix || ui.Untrack(live.Of(func() bool { return d.ctl.shelves.WorkingExpanded })) {
			kit.ApplySharedSelectionMatch(mark, sidebarSelectionMatchKey{})
		}
	})
}

// surface is the ground of a row that is not open.
func (r *chatRow) surface(row ui.Element, pressed func() bool, sw *swiped) {
	rest, edge := kit.PhoneCardSurface(r.t.Dark, r.p)
	down, lit := kit.PhoneCardPressedSurface(r.t.Dark, r.p), kit.SidebarRowHover(r.t, r.p, r.glass)
	if !r.phone {
		rest, down = s.Transparent, r.p.Pressed
	}
	marked := r.marked
	live.Else(&marked, false)
	opaque := kit.PhoneCardOpaqueSurface(r.t.Dark, r.p)
	row.Style(s.Background(func() s.Color {
		switch {
		case sw != nil && sw.aside():
			return opaque // it hides what is under it
		case !r.phone && r.open():
			return rest
		case pressed():
			return down
		case marked():
			return r.surf.RowSelected
		case r.over():
			return lit
		}
		return rest
	}))
	switch {
	case r.phone:
		row.Style(s.BorderWidth(.5), s.BorderColor(edge))
		kit.ApplyPhoneCardElevation(row, r.t.Dark)
	case r.glass:
		row.Style(s.BorderWidth(kit.SelectionRimWidth(r.t.Dark)), s.BorderColor(s.Transparent))
	}
	if r.marked != nil {
		row.Style(s.When(func() bool { return marked() && !r.open() }, s.BorderWidth(1), s.BorderColor(r.p.Accent.Alpha(.45))))
	}
	if !r.phone && sw == nil {
		kit.ApplyHoverColorTransition(row)
	}
}

// renameRow is a field for a new title in place of a row.
func (d *pen) renameRow(id string, sp rowSpec, now func() *agentproto.Session) {
	ctl, high := d.ctl, d.rowHigh(sp.density)
	done := func(keep bool) {
		if ctl.search.RenamingSessionID == id && ctl.search.RenamingSessionSource == sp.prefix {
			ctl.finishRename(id, now().Title, keep)
		}
	}
	ui.Row().Style(s.Height(high), stays, s.Padding(0, 4, 0, 8), middle, s.MinWidth(0)).Children(func() {
		in := ui.TextInput(live.Field(func() *string { return &ctl.search.RenameDraft })).Placeholder(d.tx.AgentRenamePlaceholder())
		in.OnTextKey(func(k ui.TextKey) bool {
			switch {
			case k.Key == ui.KeyEnter && k.Mods == 0:
				done(true)
			case k.Key == ui.KeyEscape:
				done(false)
			default:
				return false
			}
			return true
		})
		in.AutoFocus().Label(d.tx.AgentRenamePlaceholder()).OnFocusLeave(func() { done(true) }).
			Style(takes, s.Height(high), s.FontSize(kit.FontBody), s.FontWeight(kit.WeightMedium))
	})
	// As the row goes out of its list, the title is what was written so far. A
	// field made anew in the same place goes on with it.
	ctl.renameFields++
	ui.OnCleanup(func() {
		if ctl.renameFields--; ctl.renameFields == 0 {
			done(true)
		}
	})
}

// finishRename puts the field for a new title away, and keeps the title.
func (ctl *Controller) finishRename(id, was string, keep bool) {
	st := ctl.search
	st.RenamingSessionID, st.RenamingSessionSource = "", ""
	if title := strings.TrimSpace(st.RenameDraft); keep && title != "" && title != strings.TrimSpace(st.RenameOriginalTitle) && title != strings.TrimSpace(was) {
		ctl.h.RenameSession(id, title)
	}
}

// since tells how long something has been going on that began at start, anew just
// as what a row says of it changes: every second at first, then every minute.
func (d *pen) since(start func() int64) func() time.Duration {
	c := ui.Current()
	now, stop := ui.NewSignal(ui.Untrack(c.Now)), func() {}
	gone := func(at time.Time) time.Duration { return max(0, at.Sub(time.UnixMilli(start()))) }
	var tick func()
	tick = func() {
		live.Quiet()
		at := c.Now()
		now.Set(at)
		wait := time.Second
		if g := gone(at); g >= time.Minute {
			wait = max(wait, time.Minute-g%time.Minute)
		}
		stop = c.After(wait, tick)
	}
	type run struct {
		start  int64
		hidden bool
	}
	ui.Watch(func() run { return run{start(), c.WindowHidden().Get()} }, func(r, _ run) {
		if stop(); !r.hidden {
			tick()
		}
	})
	ui.OnCleanup(func() { stop() })
	return func() time.Duration { return gone(now.Get()) }
}
