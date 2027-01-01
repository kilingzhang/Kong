package explorer

import (
	"strconv"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

const (
	diffRowBarWidth = 2.5
	diffRowInnerW   = 8 + 14 // left and right of what a row holds
	diffCodeGap     = 8
	diffNumberGap   = 4
	// diffMoved stands for the line above the first that says where the file
	// went.
	diffMoved = -1
)

// diffRows is what the lines of a diff are drawn with.
type diffRows struct {
	*preview
	v       *fpDiffViewState
	tones   kit.PreviewTones
	card    kit.PreviewCardColors
	moved   string
	wrap    bool
	numberW float32
}

// diff shows what changed in the file.
func (d *preview) diff() {
	fp, v := d.fp, &d.fp.diffView
	type shown struct {
		revision uint64
		moved    string
		wrap     bool
	}
	live.From(func() shown { return shown{v.revision, v.diffMovePath, fp.softWrap} }, func(now shown) {
		if now.moved != "" {
			now.moved = "→ " + kit.FirstNonEmptyString(kit.RelPath(fp.projectRoot, now.moved), now.moved)
		}
		if len(v.diffRows) == 0 {
			kit.RenderFilePreviewEmptyCard(d.p, kit.DiffIcon, kit.RemotePathBase(fp.displayPath(d.tx)),
				kit.FirstNonEmptyString(now.moved, d.tx.FilePreviewEmptyDiffBody()), nil)
			return
		}
		v.highlights.prepare(fp.path, v.diffRows, d.t, d.p, d.tones)
		r := &diffRows{
			preview: d, v: v, tones: d.tones, card: d.ex.host.CardColors(d.t, d.p, d.tones), moved: now.moved, wrap: now.wrap,
			numberW: float32(max(2, len(strconv.Itoa(v.diffMaxLine))))*7.4 + 6,
		}
		r.render()
	})
}

func (r *diffRows) render() {
	rows := make([]int, 0, len(r.v.diffRows)+1)
	if r.moved != "" {
		rows = append(rows, diffMoved)
	}
	for i := range r.v.diffRows {
		rows = append(rows, i)
	}
	box := ui.Box().Key("fp-diff-wrap-"+r.id).Style(s.Grow(1), s.MinHeight(0), s.MinWidth(0))
	if !r.touch {
		box.ContextMenu(r.menuOfDiff)
	}
	box.Children(func() {
		size := r.ex.host.ScaledCardMonoFont(kit.FontLabel)
		list := ui.List(rows, func(i int) int { return i }, func(i int, _ ui.ListRow) { r.row(i) }).EstimatedRowHeight(size*1.45+3).RowText(r.texts).
			Style(s.Grow(1), s.MinHeight(0), s.MinWidth(0), s.Padding(6, 0))
		if !r.wrap {
			w := kit.WidestDiffRow(r.v.diffRows, r.code(kit.FontLabel)) + diffRowBarWidth + diffRowInnerW
			if r.v.diffHasHunks {
				w += 2*r.numberW + diffNumberGap + diffCodeGap
			}
			list.RowWidth(w)
		}
		r.reads(list.Key("fp-diff-scroll-"+r.id).TrackScroll(r.v.diffScroll).ScrollbarAxes(!r.wrap, true).KeepScrollbars(true), "diff")
		kit.BackSwipeSideways(r.v.diffScroll)
	})
}

// texts is what row i says, for a selection that goes beyond the rows on screen.
func (r *diffRows) texts(i int) []string {
	if i == diffMoved {
		return []string{r.tx.AgentToolDiffMoved(), r.moved}
	}
	return []string{r.text(i)}
}

func (r *diffRows) text(i int) string { return kit.FirstNonEmptyString(r.v.diffRows[i].Raw, " ") }

func (r *diffRows) row(i int) {
	p := r.p
	if i == diffMoved {
		ui.Row().Key("fp-diff-move-"+r.id).Style(s.Width(s.Fill), s.MinWidth(0), s.Padding(4, 12), s.Gap(6), s.Background(r.card.HunkBg)).Children(func() {
			kit.AgentReqPillBadge(p.InfoContainer, s.Color{}, p.InfoOnContainer, r.tx.AgentToolDiffMoved(), false)
			line(r.moved, 0, r.code(kit.FontCaption), s.TextColor(r.tones.Secondary), s.MinWidth(0))
		})
		return
	}
	row := r.v.diffRows[i]
	bg, bar, fg := s.Transparent, s.Transparent, r.tones.Secondary
	switch row.Kind {
	case "hunk":
		ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Padding(4, 12), s.Background(r.card.HunkBg)).Children(func() {
			line(row.Raw, 0, r.code(kit.FontCaption), s.TextColor(r.tones.Tertiary), s.MinWidth(0))
		})
		return
	case "add":
		bg, bar, fg = r.card.AddBg, r.card.AddBar, p.Text
	case "del":
		bg, bar, fg = r.card.DelBg, r.card.DelBar, p.Text.Mix(p.Danger, 0.2)
	}
	ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Align(s.Start), s.Padding(1.5, 14, 1.5, 8), s.Gap(diffCodeGap), s.Background(bg),
		s.BorderWidth(0, 0, 0, diffRowBarWidth), s.BorderColor(bar)).Children(func() {
		if r.v.diffHasHunks {
			ui.Row().Style(s.Gap(diffNumberGap), s.NoShrink(true)).Children(func() {
				for _, n := range []int{row.OldLine, row.NewLine} {
					line(pick(n > 0, strconv.Itoa(n), ""), 0, r.code(kit.FontCaption), s.Width(r.numberW), s.TextAlign(s.End),
						s.FontFeatures("tnum"), s.TextColor(r.tones.Tertiary)).Unselectable()
				}
			})
		}
		var text ui.Element
		if spans := r.v.highlights.spans(r.v.diffRows, i); len(spans) > 0 {
			text = ui.Spans(spans)
		} else {
			text = ui.Text(r.text(i))
		}
		text.Style(r.code(kit.FontLabel), s.TextColor(fg))
		if r.wrap {
			text.Style(s.Grow(1), s.MinWidth(0))
		} else {
			text.Style(s.SingleLine(true), s.NoShrink(true))
		}
	})
}

func (r *diffRows) menuOfDiff(menu *ui.Menu) {
	tx, fp, copy := r.tx, r.fp, ui.Current().WriteClipboard
	if fp.onDisk() {
		r.addToChatItems(menu)
	}
	if text := r.v.diffCopyText; text != "" {
		menu.Item(tx.AgentCopyDiff()).OnClick(func() { copy(text) })
	}
	menu.Item(tx.FilePreviewToggleWrap()).OnClick(r.toggleWrap)
	r.copyItems(menu)
	if fp.onDisk() {
		r.outsideItems(menu)
	}
}

// copyItems offer the path, and the file as an agent takes it in.
func (d *preview) copyItems(menu *ui.Menu) {
	menu.Item(d.tx.AgentCopyPath()).OnClick(func() { d.copied(d.fp.path, d.tx.FilePreviewCopiedPath()) })
	if filePreviewCanCopyContext(d.fp) {
		menu.Item(d.tx.FilePreviewCopyAsContext()).OnClick(func() { d.copied(d.ex.filePreviewContextText(d.fp), d.tx.FilePreviewCopiedPath()) })
	}
}

// outsideItems hand the file to the apps of the computer it is on.
func (d *preview) outsideItems(menu *ui.Menu) {
	if d.ex.host.CanOpenInLocalHostShell(d.fp.serverID) {
		menu.Item(d.tx.FilePreviewRevealInFinder()).OnClick(d.reveal)
		menu.Item(d.tx.FilePreviewOpenExternal()).OnClick(d.openOutside)
	}
}

// patchUIState is which file of a patch shows, and how.
type patchUIState struct {
	Selected int
	Scroll   *ui.ScrollState
	SoftWrap bool
}

// patch shows a file that holds changes to others.
func (d *preview) patch() {
	p, tx, rv := d.p, d.tx, &d.fp.richView
	live.View(func() {
		data, state := live.Which(func() *kit.PatchPreviewData { return rv.patchData }), &rv.patchUI
		if data == nil || len(data.Files) == 0 {
			kit.RenderFilePreviewEmptyCard(p, kit.DiffIcon, tx.FilePreviewPatchEmpty(), "", nil)
			return
		}
		ui.Column().Key("patch-view-"+d.id).Style(s.Grow(1), s.MinWidth(0), s.MinHeight(0)).Children(func() {
			ui.Row().Style(s.Padding(8, 12), s.Gap(8), s.NoShrink(true)).Children(func() {
				count := func(text string, size float32, tone s.Color) {
					ui.Text(text).Style(s.TextColor(tone), s.FontSize(size))
				}
				count(tx.FilePreviewPatchLabel(), kit.FontLabel, p.Text)
				count(tx.FilePreviewPatchFiles(len(data.Files)), kit.FontCaption, p.Muted)
				count("+"+strconv.Itoa(data.Additions), kit.FontCaption, p.Success)
				count("-"+strconv.Itoa(data.Deletions), kit.FontCaption, p.Danger)
				ui.Box().Style(s.Grow(1))
				on := live.Of(func() bool { return state.SoftWrap })
				ui.ButtonBase().Key("patch-wrap-"+d.id).Label(tx.FilePreviewToggleWrap()).AccessSelected(on).
					Style(s.Width(24), s.Height(24), s.Radius(6), s.TextColor(p.Muted), kit.Holds(on, s.Background(p.AccentContainer), s.TextColor(p.AccentOnContainer))).
					OnClick(func() { state.SoftWrap = !state.SoftWrap }).Children(func() { kit.WrapLinesIcon.ActionView(s.Color{}) })
			})
			d.patchFiles(data, state, func() bool { return state.SoftWrap })
		})
	})
}

// patchFiles shows a patch one file at a time: which files it touches, and the
// changes of the one picked.
func (d *preview) patchFiles(data *kit.PatchPreviewData, state *patchUIState, wrap func() bool) {
	p, tx := d.p, d.tx
	selected := func() int { return pick(state.Selected >= 0 && state.Selected < len(data.Files), state.Selected, 0) }
	ui.Column().Key("patch-"+d.id).Style(s.Grow(1), s.MinWidth(0), s.MinHeight(0)).Children(func() {
		if len(data.Files) > 1 {
			ui.Row().Style(s.Wrap(true), s.Gap(4), s.Padding(4, 12), s.NoShrink(true)).Children(func() {
				for i, f := range data.Files {
					name := pathfmt.ShortenHome(f.DisplayPath)
					d.pickChip("patch-file-"+strconv.Itoa(i)+"-", name, func() bool { return selected() == i }, func() {
						state.Selected, state.Scroll = i, new(ui.ScrollState)
					}).Children(func() {
						line(name, kit.FontCaption, s.TextColor(p.Text), s.MinWidth(0))
						ui.Row().Style(s.Gap(2), s.NoShrink(true)).Children(func() {
							if f.Additions > 0 {
								line("+"+strconv.Itoa(f.Additions), kit.FontMicro, s.TextColor(p.Success))
							}
							if f.Deletions > 0 {
								line("-"+strconv.Itoa(f.Deletions), kit.FontMicro, s.TextColor(p.Danger))
							}
						})
					})
				}
			})
		}
		type shown struct {
			file   int
			scroll *ui.ScrollState
			wrap   bool
		}
		live.From(func() shown { return shown{selected(), state.Scroll, wrap()} }, func(now shown) {
			f := data.Files[now.file]
			ui.Row().Style(s.Padding(6, 12), s.Gap(8), s.NoShrink(true)).Children(func() {
				line(pathfmt.ShortenHome(f.DisplayPath), kit.FontLabel, d.monoFont(), s.TextColor(p.Text), s.MinWidth(0), s.Grow(1))
				switch f.Status {
				case "add":
					kit.AgentReqPillBadge(p.SuccessContainer, s.Color{}, p.SuccessOnContainer, tx.AgentToolDiffAdded(), false)
				case "delete":
					kit.AgentReqPillBadge(p.DangerContainer, s.Color{}, p.DangerOnContainer, tx.AgentToolDiffDeleted(), false)
				case "rename":
					kit.AgentReqPillBadge(p.InfoContainer, s.Color{}, p.InfoOnContainer, tx.AgentToolDiffMoved(), false)
				}
			})
			d.patchRows(f, now.scroll, now.wrap)
		})
	})
}

func (d *preview) patchRows(f kit.PatchFilePreview, scroll *ui.ScrollState, wrap bool) {
	card := d.ex.host.CardColors(d.t, d.p, d.tones)
	numberW := max(35, kit.DiffLineNumberWidth(d.ex.host.MonoFontFamily(), kit.PatchMaxLine(f)))
	rows := make([]int, len(f.Rows))
	for i := range rows {
		rows[i] = i
	}
	ui.Box().Style(s.Grow(1), s.MinHeight(0), s.MinWidth(0)).Children(func() {
		list := ui.List(rows, func(i int) int { return i }, func(i int, _ ui.ListRow) { d.patchRow(f, f.Rows[i], card, numberW, wrap) }).
			EstimatedRowHeight(d.ex.host.ScaledCardMonoFont(kit.FontLabel)*1.45+4).RowText(kit.DiffRowText(f.Rows)).Style(s.Grow(1), s.MinHeight(0), s.MinWidth(0))
		if !wrap {
			w := 16 + kit.WidestDiffRow(f.Rows, d.code(kit.FontLabel))
			if f.HasHunks {
				w += 2 * (numberW + 8)
			}
			list.RowWidth(w)
		}
		d.reads(list.Key("patch-scroll-"+d.id).TrackScroll(scroll).ScrollbarAxes(!wrap, true), "diff")
		kit.BackSwipeSideways(scroll)
	})
}

func (d *preview) patchRow(f kit.PatchFilePreview, row kit.DiffRow, card kit.PreviewCardColors, numberW float32, wrap bool) {
	bg, fg := s.Transparent, d.tones.Secondary
	switch row.Kind {
	case "hunk":
		ui.Row().Style(s.Width(s.Fill), s.Background(card.HunkBg), s.Padding(2, 8)).Children(func() {
			line(kit.PatchHunkLabel(row.Raw), 0, d.code(kit.FontLabel), s.TextColor(d.tones.Tertiary), s.MinWidth(0)).Tooltip(row.Raw)
		})
		return
	case "add":
		bg, fg = card.AddBg, d.p.Text
	case "del":
		bg, fg = card.DelBg, d.p.Text.Mix(d.p.Danger, 0.2)
	}
	ui.Row().Style(s.Width(s.Fill), s.Align(s.Stretch), s.Background(bg), s.Padding(2, 8), s.Gap(8)).Children(func() {
		if f.HasHunks {
			for _, n := range []int{row.OldLine, row.NewLine} {
				ui.Text(pick(n > 0, strconv.Itoa(n), "")).Style(s.Width(numberW), s.NoShrink(true), d.monoFont(), s.FontSize(kit.FontCaption),
					s.TextColor(d.tones.Tertiary), s.TextAlign(s.End), s.NoWrap(true)).Unselectable()
			}
		}
		text := ui.Text(row.Raw).Style(d.code(kit.FontLabel), s.TextColor(fg))
		if wrap {
			text.Style(s.Grow(1), s.MinWidth(0))
		} else {
			text.Style(s.SingleLine(true), s.NoShrink(true))
		}
	})
}
