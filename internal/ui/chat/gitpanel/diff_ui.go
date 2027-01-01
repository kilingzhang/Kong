package gitpanel

import (
	"fmt"
	"strconv"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/kongrpc"
	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// renderDiff draws the diff of the selected file under a bar with its name, which
// folds the files over it away.
func (v *view) renderDiff(underFiles bool) {
	p, tx, gp, blockID := v.p, v.tx, v.gp, v.blockID
	file := live.Memo(func() kongrpc.FSGitFileChange { f, _ := gp.selected(); return f })
	diff := live.Of(func() *FileDiffCache { return gp.FileDiffs[file().Path].shown() })
	state := func() string {
		d := diff()
		switch {
		case file().Path == "":
			return ""
		case file().Binary || d != nil && d.Binary:
			return "binary"
		case d == nil:
			return "loading"
		case d.err != "":
			return "failed"
		case d.Data == nil || len(d.Data.Files) == 0 || len(d.Data.Files[0].Rows) == 0:
			return "empty"
		}
		return "rows"
	}
	ui.Column().Key("changes-diff-pane-"+blockID).Style(s.Grow(1), s.MinWidth(0), s.MinHeight(0), s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
		live.Show(func() bool { return file().Path != "" }, func() {
			v.renderDiffBar(underFiles, file, diff)
			v.renderHairline(v.card.Sep)
		})
		live.From(state, func(state string) {
			switch state {
			case "binary":
				kit.RenderFilePreviewEmptyCard(p, kit.DiffIcon, tx.GitChangesBinaryFile(), "", nil)
			case "loading":
				v.renderLoading("changes-diff-loading-", 15, tx.GitChangesLoadingDiff(), kit.FontLabel)
			case "failed":
				kit.RenderFilePreviewEmptyCard(p, kit.StatusErrorIcon, live.Read(func() string { return pathfmt.ShortenHomeInText(diff().err) }), "", func() {
					kit.SettingsPrimaryButton("changes-diff-retry-"+blockID, p, tx.RemoteRetry()).OnClick(func() {
						delete(gp.FileDiffs, file().Path)
						v.ensureFileDiff(blockID, gp, file())
					})
				})
			case "empty":
				kit.RenderFilePreviewEmptyCard(p, kit.DiffIcon, tx.FilePreviewPatchEmpty(), "", nil)
			case "rows":
				live.View(func() {
					d := live.Read(diff)
					v.renderRows(live.Read(func() string { return file().Path }), d.Data.Files[0], live.Read(func() bool { return gp.SoftWrap }))
				})
				v.renderReviewBar()
			}
		})
	})
}

func (v *view) renderDiffBar(underFiles bool, file func() kongrpc.FSGitFileChange, diff func() *FileDiffCache) {
	p, tx, gp, blockID := v.p, v.tx, v.gp, v.blockID
	name := func() {
		ui.Text(func() string { return file().Path }).Style(s.Font(v.mono), s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightMedium), s.TextColor(p.Text), s.SingleLine(true), s.Ellipsis("…"), s.Grow(1), s.MinWidth(0))
	}
	ui.Row().Key("changes-diff-hdr-"+blockID).Style(s.Width(s.Fill), s.MinHeight(kit.WorkspaceControlSize(32)), s.Padding(4, 10), s.Gap(6), s.Align(s.Center), s.Background(v.card.HeaderBg)).Children(func() {
		live.Show(func() bool { return underFiles && len(gp.Summary.Files) > 1 }, func() {
			toggle := ui.ButtonBase().Key("changes-files-toggle-"+blockID).Label(func() string { return file().Path }).
				Style(s.Grow(1), s.MinWidth(0), s.MinHeight(kit.WorkspaceControlSize(24)), s.Padding(0, 6), s.Radius(7), s.Gap(6), s.Align(s.Center), s.Justify(s.Start),
					kit.Hovered(s.Background(p.Hover)), s.Pressed(s.Background(p.Pressed)))
			kit.ApplyTouchPressScale(toggle, 0.98, v.still)
			toggle.Children(func() {
				kit.RenderFoldChevron(12, 0.72, func() bool { return !gp.SplitDrag.FilesCollapsed }, v.tones.Secondary)
				name()
			})
			toggle.OnClick(func() {
				kit.PlayTouchHapticSelection()
				gp.SplitDrag.FilesCollapsed = !gp.SplitDrag.FilesCollapsed
			})
		}, name)
		live.From(func() int { return len(v.ReviewCommentsForScope(v.reviewScope())) }, func(n int) {
			if n > 0 {
				kit.AgentReqPillBadge(p.AccentContainer, s.Color{}, p.AccentOnContainer, tx.GitReviewCommentCount(n), false)
			}
		})
		live.Show(func() bool { d := diff(); return d != nil && d.truncated }, func() {
			kit.AgentReqPillBadge(p.WarningContainer, s.Color{}, p.WarningOnContainer, tx.GitChangesTruncatedBadge(), false)
		})
		v.iconButton("changes-open-file-", tx.GitChangesOpenFileTooltip(), kit.WorkspaceControlSize(22), func() {
			kit.PlayTouchHapticSelection()
			v.host.OpenFilePreview(blockID, gp.ServerID, gp.RootPath, file().Path)
		}).Children(func() { kit.ExternalOpenIcon.ActionView(v.tones.Secondary) })
	})
}

// diffRows is what the rows of a diff are drawn with.
type diffRows struct {
	*view
	file      string
	diff      kit.PatchFilePreview
	wrap      bool // long lines go on below, and do not scroll sideways
	size      float32
	maxLine   int
	numberW   float32
	commented func() bool // there are comments on the file
	comments  func() map[int][]ReviewComment
	// viewW is how wide the diff's place is, and x how far it is scrolled sideways.
	viewW, x func() float32
}

func (v *view) renderRows(file string, diff kit.PatchFilePreview, wrap bool) {
	scroll := &v.gp.SplitDrag.DiffScroll
	r := &diffRows{view: v, file: file, diff: diff, wrap: wrap, size: v.host.ScaledCardMonoFont(kit.FontLabel), maxLine: kit.PatchMaxLine(diff), x: scroll.X}
	r.numberW = r.lineNumberW()
	r.commented = live.Of(func() bool { return v.HasFileReviewComments(v.reviewScope(), file) })
	r.comments = live.Memo(func() map[int][]ReviewComment { return v.commentsByRow(v.reviewScope(), file, diff.Rows) })
	rows := make([]int, len(diff.Rows))
	for i := range rows {
		rows[i] = i
	}
	ui.Box().Key("changes-diff-wrap-"+v.blockID).Style(s.Grow(1), s.MinHeight(0), s.MinWidth(0), s.Width(s.Fill)).Children(func() {
		list := ui.List(rows, func(i int) int { return i }, func(i int, _ ui.ListRow) { r.render(i) }).EstimatedRowHeight(r.size*1.45+4).RowText(kit.DiffRowText(diff.Rows)).
			Style(s.Width(s.Fill), s.Height(s.Fill), live.Style(func() s.Attr { return s.Padding(0, 0, 12+v.host.DockedComposerBottomInset(), 0) }))
		if !wrap {
			list.RowWidth(r.widest())
		}
		r.viewW = func() float32 { return list.Size().Get().Width }
		list.Key("changes-diff-scroll-"+v.blockID+"-"+file).TrackScroll(scroll).ScrollbarAxes(!wrap, true).Selectable()
		v.host.AttachSelectable(v.blockID, kit.TextSelectionSource{Kind: "diff", FilePath: file}, list.Element)
		if v.touch {
			kit.RenderMobileTopScrollEdge(v.p.Canvas, 14)
		}
		kit.BackSwipeSideways(scroll)
	})
}

// render draws row i: its line numbers, its text and the comments under it.
func (r *diffRows) render(i int) {
	p, row := r.p, r.diff.Rows[i]
	bg, fg := s.Color{}, r.tones.Secondary
	switch row.Kind {
	case "hunk":
		ui.Row().Style(s.Width(s.Fill), s.Background(r.card.HunkBg), s.Padding(2, 8)).Children(func() {
			ui.Text(kit.PatchHunkLabel(row.Raw)).Style(s.Font(r.mono), s.FontSize(r.size), s.TextColor(r.tones.Tertiary), s.SingleLine(true), s.Ellipsis("…"), s.MinWidth(0)).Tooltip(row.Raw)
		})
		return
	case "add":
		bg, fg = r.card.AddBg, p.Text
	case "del":
		bg, fg = r.card.DelBg, p.Text.Mix(p.Danger, 0.2)
	}
	marked := bg.Mix(p.AccentContainer, 0.35)
	if bg.A == 0 {
		marked = p.AccentContainer.Alpha(0.24)
	}
	inReview := live.Of(func() bool { return r.commented() && r.IsDiffRowInReviewRange(r.reviewScope(), r.file, row) })
	line := ui.Row().Style(s.Width(s.Fill), s.Background(bg), s.Padding(2, 8), s.Gap(r.gap()), s.Align(s.Center),
		s.When(inReview, s.Background(marked), s.BorderWidth(0, 0, 0, 2.5), s.BorderColor(p.Accent)))
	if r.touch {
		line.Style(s.MinHeight(28))
	}
	line.Children(func() {
		if r.diff.HasHunks {
			r.renderGutter(i, row, inReview)
		}
		text := ui.Text(row.Raw).Style(s.Font(r.mono), s.FontSize(r.size), s.TextColor(fg))
		if r.wrap {
			text.Style(s.Grow(1), s.MinWidth(0))
		} else {
			text.Style(s.SingleLine(true), s.NoShrink(true))
		}
	})
	live.Each(func() []ReviewComment { return r.comments()[i] }, func(cm ReviewComment) string { return cm.ID }, func(_ string, cm func() ReviewComment) { r.renderComment(live.Read(cm)) })
}

func (r *diffRows) gap() float32 {
	if r.touch {
		return 6
	}
	return 8
}

func (r *diffRows) lineNumberW() float32 {
	least := float32(32)
	if r.touch {
		switch {
		case r.maxLine >= 10000:
			least = 34
		case r.maxLine >= 100:
			least = 28
		default:
			least = 22
		}
	}
	return max(least, kit.DiffLineNumberWidth(r.mono, r.maxLine))
}

// widest is how wide the rows are where none of them wraps.
func (r *diffRows) widest() float32 {
	w := 16 + kit.WidestDiffRow(r.diff.Rows, s.Of(s.Font(r.mono), s.FontSize(r.size)))
	if r.diff.HasHunks {
		w += r.gap() + 2*r.numberW + 8
		if r.touch {
			w += 11.5 + 3
		}
	}
	return w + 2.5
}

// renderGutter draws the line numbers of a row, a button to comment on it.
func (r *diffRows) renderGutter(i int, row kit.DiffRow, inReview func() bool) {
	numbers := func(width float32) {
		for _, n := range []int{row.OldLine, row.NewLine} {
			number := ""
			if n > 0 {
				number = strconv.Itoa(n)
			}
			ui.Text(number).Style(s.Width(width), s.Font(r.mono), s.FontSize(kit.FontCaption), s.TextColor(r.tones.Tertiary), s.TextAlign(s.End), s.NoWrap(true)).Unselectable()
		}
	}
	line, side := kit.DiffRowLineAndSide(row)
	if line <= 0 {
		numbers(max(35, r.numberW))
		return
	}
	height, padX, gap := float32(20), float32(2), float32(4)
	if r.touch {
		height, padX, gap = 28, 3, 3
	}
	ui.ButtonBase().Key(fmt.Sprintf("changes-gutter-%s-%d", r.blockID, i)).Label(r.tx.GitReviewAnnotateLine(strconv.Itoa(line))).
		Style(s.MinHeight(height), s.Padding(0, padX), s.Radius(5), s.Gap(gap), s.Align(s.Center), s.NoShrink(true), kit.Hovered(s.Background(r.p.Hover)), s.Pressed(s.Background(r.p.Pressed))).Children(func() {
		if r.touch {
			kit.MobileAnnotateLineIcon.View(11.5, func() s.Color {
				if inReview() {
					return r.p.Accent
				}
				return r.tones.Tertiary.Alpha(0.58)
			})
		}
		numbers(r.numberW)
	}).OnClick(func() {
		kit.PlayTouchHapticSelection()
		r.OpenReviewCommentEditor(ReviewCommentEditorArgs{
			BlockID: r.blockID, ScopeKey: r.reviewScope(), FilePath: r.file, Line: line, MaxLine: r.maxLine, Side: side, Snippet: row.Raw,
		})
	})
}
