package workspace

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

const (
	splitGripSize = float32(8)
	// splitGripTouchSize widens only what takes the finger: the line stays one
	// point wide, but nobody could take hold of that on an iPad.
	splitGripTouchSize = float32(24)
	splitKeyStep       = float32(24)
)

// renderDivider draws the line between the two sides of a split, which the
// pointer and the arrow keys move. A double click gives the sides back the sizes
// they have at first.
func (l *tiles) renderDivider(now func() divider) {
	first := now()
	vertical, id := first.vertical, first.split.ID
	axis, way, cursor, back, forth := kit.ResizeAxisHorizontal, s.Horizontal, s.CursorResizeEW, ui.KeyLeft, ui.KeyRight
	if vertical {
		axis, way, cursor, back, forth = kit.ResizeAxisVertical, s.Vertical, s.CursorResizeNS, ui.KeyUp, ui.KeyDown
	}
	size := splitGripSize
	if l.touch {
		size = splitGripTouchSize
	}
	share := func(percent float32) { now().split.Percent = clampSplitPct(percent) }
	step := func(by float32) {
		d := now()
		percent := float32(4)
		if d.total > 1 {
			percent = splitKeyStep / (d.total - 1) * 100
		}
		share(d.split.Percent + by*percent)
	}
	held := live.Of(func() bool { return l.held.Get() == id })
	let := func() {
		if l.held.Peek() == id {
			l.held.Set("")
			kit.ClearWorkspaceResizePhase()
		}
	}
	ui.OnCleanup(let)
	var from, line float32
	along := func(p ui.Point) float32 {
		if vertical {
			return p.Y
		}
		return p.X
	}
	grip := ui.Box().Key("split-handle-"+id).Role(ui.RoleSplitter).Label(l.tx.WorkspacePaneResize()).Focusable().FocusRing(false).
		Style(s.Position(s.Absolute), s.ZIndex(1), s.Cursor(cursor), live.Style(func() s.Attr {
			at := now().at
			if vertical {
				return s.Of(s.Left(at.X), s.Top(at.Y-(size-1)/2), s.Width(at.W), s.Height(size))
			}
			return s.Of(s.Left(at.X-(size-1)/2), s.Top(at.Y), s.Width(size), s.Height(at.H))
		})).IgnoreInput(live.Of(func() bool { return now().still }))
	grip.DragAxis(way).OnPointer(func(ev ui.PointerEvent) {
		switch d := now(); {
		case ev.Kind == ui.PointerRelease || ev.Kind == ui.PointerCancel:
			let()
		case ev.Kind == ui.PointerPress && ev.Button == 0 && ev.Clicks == 2:
			share(l.firstShare(d.split))
		case ev.Kind == ui.PointerPress && ev.Button == 0:
			from, line = along(ev.Window), along(ui.Point{X: d.at.X, Y: d.at.Y})-d.from
			l.held.Set(id)
			kit.SetPointerDragShield(axis)
		case ev.Kind == ui.PointerMove && l.held.Peek() == id:
			share((line + along(ev.Window) - from) / max(1, d.total-1) * 100)
			kit.SetWorkspaceResizePhase(axis)
		}
	})
	grip.OnShortcut(0, back, func() { step(-1) }).OnShortcut(0, forth, func() { step(1) })
	over, color := kit.Over(grip), l.host.SplitDividerColor(l.t.Dark, l.p)
	grip.Children(func() {
		place := s.Of(s.Left((size-1)/2), s.Top(0), s.Bottom(0), s.Width(1))
		if vertical {
			place = s.Of(s.Top((size-1)/2), s.Left(0), s.Right(0), s.Height(1))
		}
		ui.Box().Style(s.Position(s.Absolute), place, s.Background(func() s.Color {
			if held() || over() || grip.FocusVisible() {
				return l.t.Accent
			}
			return color
		}))
	})
}

// firstShare is how much of a split its first side has at first.
func (v *canvas) firstShare(n *kit.SplitNode) float32 {
	if n.Direction == "horizontal" && n.Second != nil && n.Second.BlockID != "" && kit.IsWorkbenchDockedChatBlock(v.wl.Blocks[n.Second.BlockID]) {
		return kit.GoldenSplitPct
	}
	return 50
}
