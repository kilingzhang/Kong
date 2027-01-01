package gitpanel

import (
	"path"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// renderSideBySide draws the files to the left of the diff.
func (v *view) renderSideBySide() {
	ui.Row().Key("changes-split-"+v.blockID).Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
		ui.Box().Key("changes-file-pane-"+v.blockID).Style(s.Width(250), s.Height(s.Fill), s.NoShrink(true)).Children(func() { v.renderFiles(false) })
		if line := v.surf.HeaderHairline; line.A > 0 {
			ui.Box().Style(s.Width(0.5), s.Height(s.Fill), s.NoShrink(true), s.Background(line))
		}
		v.renderDiff(false)
	})
}

// split is how the files above the diff share its room.
type split struct {
	least, most float32 // how high they may be
	files       float32 // how high they are while they show
	resizable   bool
}

func (v *view) split(stackH float32) split {
	if stackH <= 0 { // not laid out yet
		if h := v.host.BlockLastHeight(v.blockID); h > 0 {
			stackH = max(0, h-64)
		} else {
			stackH = max(0, ui.Current().Size().Get().Height-120)
		}
	}
	least, most := fileListBounds(stackH, v.touch)
	natural := fileListNaturalH(len(v.gp.Summary.Files), v.touch)
	at := split{least: least, most: min(most, max(least, natural))}
	at.files = min(most, max(least, v.desiredFileListH(v.blockID, v.gp)), natural)
	at.resizable = !v.gp.SplitDrag.FilesCollapsed && at.most > least+1
	return at
}

// renderStacked draws the files above the diff, with a divider to drag between.
func (v *view) renderStacked() {
	drag, line := &v.gp.SplitDrag, v.surf.HeaderHairline
	stack := ui.Column().Key("changes-stack-"+v.blockID).Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill))
	at := live.Memo(func() split { return v.split(stack.Size().Get().Height) })
	// A finger needs more of a gap to take hold of.
	gap := func() float32 {
		switch {
		case v.touch && at().resizable:
			return 14
		case line.A > 0:
			return 0.5
		}
		return 0
	}
	open := kit.Progress(func() bool { return !drag.FilesCollapsed })
	stack.Children(func() {
		live.Show(func() bool { return at().resizable }, func() { v.renderDivider(at, func() float32 { return at().files + gap()/2 }) })
		ui.Box().Key("changes-file-pane-"+v.blockID).Style(s.Width(s.Fill), s.Overflow(s.ClipY), s.NoShrink(true),
			live.Style(func() s.Attr { return s.Of(s.Height(at().files*open.Get()), s.Opacity(open.Get())) })).Children(func() {
			live.Show(func() bool { return !drag.FilesCollapsed || open.Get() > 0.01 }, func() { v.renderFiles(true) })
		})
		ui.Box().Key("changes-file-sep-"+v.blockID).Style(s.Width(s.Fill), s.Height(live.Of(gap)), s.NoShrink(true)).Children(func() {
			if line.A > 0 {
				ui.Box().Style(s.Position(s.Absolute), s.Left(0), s.Right(0), s.Bottom(0), s.Height(0.5), s.Background(line))
			}
		})
		v.renderDiff(true)
	})
}

// renderDivider draws what is dragged to share the room out differently, with its
// middle at y. A double click brings back how it is at first, and the arrow keys
// move it too.
func (v *view) renderDivider(at func() split, y func() float32) {
	p := v.p
	height := float32(9)
	if v.touch {
		height = 24
	}
	to := func(h float32) { v.setFileListH(v.blockID, v.gp, min(at().most, max(at().least, h))) }
	held := ui.NewSignal(false)
	let := func() {
		if held.Peek() {
			held.Set(false)
			kit.ClearWorkspaceResizePhase()
		}
	}
	ui.OnCleanup(let)
	var from, start float32
	grip := ui.Box().Key("changes-file-resizer-"+v.blockID).Role(ui.RoleSplitter).Label(v.tx.GitChangesResizeFileList()).Focusable().
		Style(s.Position(s.Absolute), s.Left(0), s.Right(0), s.Height(height), s.ZIndex(6), s.Cursor(s.CursorResizeNS), s.Align(s.Center), s.Justify(s.Center),
			s.Top(live.Of(func() float32 { return max(0, y()-height/2) })))
	grip.DragAxis(s.Vertical).OnPointer(func(ev ui.PointerEvent) {
		switch {
		case ev.Kind == ui.PointerRelease || ev.Kind == ui.PointerCancel:
			let()
		case ev.Kind == ui.PointerPress && ev.Button == 0 && ev.Clicks == 2:
			to(defaultFileListH)
		case ev.Kind == ui.PointerPress && ev.Button == 0:
			held.Set(true)
			from, start = at().files, ev.Window.Y
			kit.SetPointerDragShield(kit.ResizeAxisVertical)
		case ev.Kind == ui.PointerMove && held.Peek():
			to(from + ev.Window.Y - start)
			kit.SetWorkspaceResizePhase(kit.ResizeAxisVertical)
		}
	})
	grip.OnShortcut(0, ui.KeyUp, func() { to(at().files - 20) }).OnShortcut(0, ui.KeyDown, func() { to(at().files + 20) })
	active, over := func() bool { return held.Get() || grip.FocusVisible() }, kit.Over(grip)
	grip.Children(func() {
		if v.touch {
			ui.Box().Style(s.Width(36), s.Height(3.5), s.Radius(1.75), s.Background(func() s.Color {
				if active() {
					return p.Accent
				}
				return v.tones.Tertiary.Alpha(0.35)
			}))
			return
		}
		ui.Box().Style(s.Width(s.Fill), s.Height(2), s.Background(func() s.Color {
			switch {
			case active():
				return p.Accent
			case over():
				return p.Accent.Alpha(0.75)
			}
			return s.Transparent
		}))
	})
}

// renderFiles lists the files that changed. A finger that picks one folds the list
// away where it is over the diff.
func (v *view) renderFiles(overDiff bool) {
	gp, blockID := v.gp, v.blockID
	rowH := float32(28)
	if v.touch {
		rowH = 44
	}
	files := live.List(func() []kongrpc.FSGitFileChange { return gp.Summary.Files }, func(f kongrpc.FSGitFileChange) string { return f.Path }, func(f kongrpc.FSGitFileChange, _ ui.ListRow) {
		v.renderFile(f, rowH, func() {
			kit.PlayTouchHapticSelection()
			gp.selectFile(f.Path)
			if overDiff && v.touch && len(gp.Summary.Files) > 1 {
				gp.SplitDrag.FilesCollapsed = true
			}
			v.ensureFileDiff(blockID, gp, f)
		})
	}).RowHeight(rowH).Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(6), s.Gap(2)).
		Key("changes-files-" + blockID).TrackScroll(&gp.SplitDrag.fileListScroll)
	if v.touch {
		files.PullToRefresh(&gp.refreshing, func() { v.RefreshPane(blockID, true) })
	}
}

func (v *view) renderFile(f kongrpc.FSGitFileChange, height float32, pick func()) {
	p, gp := v.p, v.gp
	nameSize := kit.FontLabel
	if v.touch {
		nameSize = kit.FontReading
	}
	selected := live.Of(func() bool { return gp.SelectedPath == f.Path })
	row := ui.ButtonBase().Key("changes-file-"+v.blockID+"-"+f.Path).Label(f.Path).AccessSelected(selected).
		Style(s.Width(s.Fill), s.Height(height), s.Padding(0, 10), s.Radius(8), s.Gap(7), s.Align(s.Center), s.Justify(s.Start),
			kit.Hovered(s.Background(v.surf.RowHover)), s.Pressed(s.Background(p.Pressed)),
			s.When(selected, s.Background(v.surf.RowSelected), s.Hover(s.Background(v.surf.RowSelected)), s.Pressed(s.Background(v.surf.RowSelected))))
	kit.ApplyTouchPressScale(row, 0.98, v.still)
	small := func(text string, color s.Color) {
		ui.Text(text).Style(s.FontSize(kit.FontCaption), s.TextColor(color), s.FontFeatures("tnum"), s.SingleLine(true), s.NoShrink(true))
	}
	row.Children(func() {
		bg, fg := statusColors(p, f.Status)
		ui.Box().Style(s.Width(17), s.Height(17), s.Radius(4), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true), s.Background(bg)).Children(func() {
			ui.Text(f.Status).Style(s.FontSize(kit.FontMicro), s.FontWeight(kit.WeightStrong), s.TextColor(fg), s.SingleLine(true))
		})
		ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Gap(4), s.Align(s.Center)).Children(func() {
			ui.Text(path.Base(f.Path)).Style(s.FontSize(nameSize), s.FontWeight(kit.WeightMedium), s.TextColor(p.Text), s.SingleLine(true), s.Ellipsis("…"), s.Shrink(1), s.MinWidth(0))
			if dir := path.Dir(f.Path); dir != "." {
				ui.Text(dir).Style(s.FontSize(kit.FontCaption), s.TextColor(v.tones.Tertiary), s.SingleLine(true), s.Ellipsis("…"), s.Shrink(2), s.MinWidth(0))
			}
		})
		if f.Binary {
			small(v.tx.GitChangesBinaryBadge(), v.tones.Tertiary)
			return
		}
		if f.Additions > 0 {
			small("+"+kit.FormatGitStatCount(f.Additions), p.Success)
		}
		if f.Deletions > 0 {
			small("-"+kit.FormatGitStatCount(f.Deletions), p.Danger)
		}
	})
	if f.Status != "D" {
		v.host.AttachFileMenu(p, row, "changes-file-menu-"+v.blockID+"-"+f.Path, gp.ServerID, gp.RootPath, f.Path)
	}
	row.OnClick(pick)
}
