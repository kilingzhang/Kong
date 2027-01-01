package gitpanel

import (
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// reviewScope is the repository the comments of the pane are on.
func (v *view) reviewScope() string { return ReviewScopeKey(v.gp.ServerID, v.gp.RootPath) }

// buttonSize is how large a button of the comments is.
type buttonSize struct{ height, padX, radius, text float32 }

var (
	commentSize = buttonSize{22, 7, 6, kit.FontCaption}
	barSize     = buttonSize{28, 10, 8, kit.FontLabel}
	editorSize  = buttonSize{34, 12, 9, kit.FontBody}
)

// commentButton is a button of a comment, or of what is about comments.
func (v *view) commentButton(key, label string, size buttonSize, color s.Color, action func()) ui.Element {
	btn := ui.ButtonBase().Key(key).Style(s.MinHeight(kit.WorkspaceControlSize(size.height)), s.Padding(0, size.padX), s.Radius(size.radius), s.Align(s.Center), s.Justify(s.Center)).Label(label)
	kit.ApplyTouchPressScale(btn, 0.94, v.still)
	return btn.Children(func() {
		ui.Text(label).Style(s.FontSize(size.text), s.FontWeight(kit.WeightMedium), s.TextColor(color), s.SingleLine(true))
	}).OnClick(action)
}

// renderComment draws a comment under the row it ends at, in view also where the
// rows are scrolled sideways.
func (r *diffRows) renderComment(cm ReviewComment) {
	p := r.p
	row := ui.Row().Key("diff-rc-" + cm.ID)
	if r.wrap {
		row.Style(s.Width(s.Fill), s.Padding(4, 10, 4, 16))
	} else {
		row.Style(s.Padding(4, 10), s.Width(r.viewW), s.X(r.x))
	}
	row.Children(func() {
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Padding(8, 10), s.Radius(10), s.Gap(4), s.Background(p.AccentContainer.Alpha(0.32)), s.BorderWidth(0.75), s.BorderColor(p.Accent.Alpha(0.38))).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6)).Children(func() {
				kit.AgentReqPillBadge(p.AccentContainer, s.Color{}, p.AccentOnContainer, reviewLineRangeLabel(cm.StartLine, cm.EndLine), false)
				ui.Box().Style(s.Grow(1))
				r.commentButton("diff-rc-edit-"+cm.ID, r.tx.MobileOutboxEdit(), commentSize, p.Accent, func() {
					kit.PlayTouchHapticSelection()
					r.OpenReviewCommentEditor(ReviewCommentEditorArgs{
						BlockID: r.blockID, ScopeKey: cm.ScopeKey, FilePath: r.file, Line: cm.StartLine, MaxLine: r.maxLine, Side: cm.Side, Snippet: cm.Snippet, Existing: &cm,
					})
				})
				r.commentButton("diff-rc-del-"+cm.ID, r.tx.MobileOutboxCancel(), commentSize, p.Danger, func() {
					kit.PlayTouchHapticLight()
					r.deleteReviewComment(cm.ID)
				})
			})
			ui.Text(cm.Body).Style(s.FontSize(kit.FontBody), s.LineHeight(1.38), s.TextColor(p.Text), s.MinWidth(0))
		})
	})
}

// renderReviewBar draws the bar under the diff that sends the comments to the
// agent, while there are any.
func (v *view) renderReviewBar() {
	p, tx := v.p, v.tx
	live.From(func() int { return len(v.ReviewCommentsForScope(v.reviewScope())) }, func(n int) {
		if n == 0 {
			return
		}
		below := func() float32 {
			if vp := v.host.Viewport(); !v.phone && vp.DockedComposer && !vp.KeyboardOpen && vp.HWBottom > 0 {
				return 10 + vp.HWBottom
			}
			return 10
		}
		ui.Row().Key("diff-review-bar-"+v.blockID).Style(s.Width(s.Fill), live.Style(func() s.Attr { return s.Padding(8, 12, below(), 12) }), s.Gap(8), s.Align(s.Center), s.NoShrink(true),
			s.Background(p.SurfaceRaised), s.BorderWidth(0.5, 0, 0, 0), s.BorderColor(p.Border)).Children(func() {
			kit.AgentReqPillBadge(p.AccentContainer, s.Color{}, p.AccentOnContainer, tx.GitReviewCommentCount(n), false)
			ui.Box().Style(s.Grow(1))
			v.commentButton("diff-review-clear-"+v.blockID, tx.GitReviewClearComments(), barSize, v.tones.Secondary, func() {
				kit.PlayTouchHapticLight()
				v.clearReviewComments(v.reviewScope())
			}).Style(s.Pressed(s.Background(p.Pressed)))

			send := ui.ButtonBase().Key("diff-review-send-"+v.blockID).Style(s.MinHeight(kit.WorkspaceControlSize(30)), s.Padding(0, 14), s.Radius(9), s.Align(s.Center), s.Justify(s.Center), s.Background(p.Accent)).Label(tx.GitReviewSendToAgent())
			kit.ApplyTouchPressScale(send, 0.95, v.still)
			send.Children(func() {
				ui.Text(tx.GitReviewSendToAgent()).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightStrong), s.TextColor(s.RGB(255, 255, 255)), s.SingleLine(true))
			}).OnClick(func() { v.sendReviewCommentsToAgent(v.blockID, v.reviewScope()) })
		})
	})
}

// renderReviewEditor draws the dialog a comment is written in.
func (c *Controller) renderReviewEditor(v *view) {
	st := &c.Review
	open := live.Copy(func() bool { return st.EditorOpen && st.editorBlockID == v.blockID })
	kit.Dialog(open, kit.DialogOpts{
		Key: "diff-review-" + v.blockID, Title: v.tx.GitReviewAddCommentTitle(), Width: 420, Radius: 14, Top: 16, Side: 16, Bottom: 16, Gap: 10,
		Ground: v.p.SurfaceRaised, Edge: v.p.Border, Shade: 0.36, Shadow: s.BoxShadow{Y: 12, Blur: 32, Color: s.RGBA(0, 0, 0, 0.28)},
		Shut: func() { st.EditorOpen = false },
	}, func(ui.Element, kit.DialogRoom) { v.renderReviewEditorBody(st) })
}

func (v *view) renderReviewEditorBody(st *ReviewCommentState) {
	p, tones, tx := v.p, v.tones, v.tx
	ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
		ui.Text(tx.GitReviewAddCommentTitle()).Style(s.FontSize(kit.FontHeading), s.FontWeight(kit.WeightStrong), s.TextColor(p.Text), s.Grow(1), s.MinWidth(0))
		live.From(func() string { return reviewLineRangeLabel(st.editorStart, st.editorEnd) }, func(lines string) {
			kit.AgentReqPillBadge(p.AccentContainer, s.Color{}, p.AccentOnContainer, lines, false)
		})
	})
	ui.Text(live.Of(func() string { return st.editorFile })).Style(s.Font(v.mono), s.FontSize(kit.FontLabel), s.TextColor(tones.Secondary), s.SingleLine(true), s.Ellipsis("…"))
	live.Show(func() bool { return st.editorSnippet != "" }, func() {
		ui.Box().Style(s.Width(s.Fill), s.Padding(6, 8), s.Radius(7), s.Background(p.SurfaceSubtle), s.BorderWidth(0.5), s.BorderColor(p.Border)).Children(func() {
			ui.Text(live.Of(func() string { return st.editorSnippet })).Style(s.Font(v.mono), s.FontSize(kit.FontLabel), s.TextColor(p.Text), s.SingleLine(true), s.Ellipsis("…"))
		})
	})
	live.Show(func() bool { return st.editorMaxLine > st.editorStart }, func() { v.renderReviewRange(st) })
	ui.TextAreaBase(live.Field(func() *string { return &st.EditorDraft })).Lines(3, 6).Placeholder(tx.GitReviewCommentPlaceholder()).
		Style(s.Width(s.Fill), s.Padding(10, 12), s.Radius(10), s.Background(p.SurfaceSubtle), s.BorderWidth(0.75), s.BorderColor(p.Border), s.FontSize(kit.FontReading), s.LineHeight(1.4), s.TextColor(p.Text)).
		Key("diff-rc-draft-input").Label(tx.GitReviewCommentPlaceholder()).AutoFocus()
	v.renderReviewEditorActions(st)
}

// renderReviewRange has the comment go on for more lines.
func (v *view) renderReviewRange(st *ReviewCommentState) {
	p := v.p
	w, h := float32(34), float32(30)
	if v.touch {
		w, h = 38, 34
	}
	step := func(key, label, sign string, by int) {
		ui.ButtonBase().Key(key).Style(s.Width(w), s.Height(h), s.Radius(8), s.Align(s.Center), s.Justify(s.Center), s.Background(p.SurfaceSubtle), s.BorderWidth(0.5), s.BorderColor(p.Border)).Label(label).Children(func() {
			ui.Text(sign).Style(s.FontSize(kit.FontHeading), s.FontWeight(kit.WeightStrong), s.TextColor(p.Text))
		}).OnClick(func() {
			if to := st.editorEnd + by; to >= st.editorStart && to <= st.editorMaxLine {
				st.editorEnd = to
				kit.PlayTouchHapticSelection()
			}
		})
	}
	ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
		ui.Text(v.tx.GitReviewRangeEndLabel()).Style(s.FontSize(kit.FontLabel), s.TextColor(v.tones.Secondary), s.Grow(1))
		step("diff-rc-end-minus", "-", "−", -1)
		ui.Text(live.Of(func() string { return strconv.Itoa(st.editorEnd) })).Style(s.Font(v.mono), s.FontSize(kit.FontBody), s.FontWeight(kit.WeightStrong), s.TextColor(p.Text), s.FontFeatures("tnum"), s.MinWidth(32), s.TextAlign(s.Center))
		step("diff-rc-end-plus", "+", "+", 1)
	})
}

func (v *view) renderReviewEditorActions(st *ReviewCommentState) {
	p, tones, tx := v.p, v.tones, v.tx
	ui.Row().Style(s.Width(s.Fill), s.Justify(s.End), s.Align(s.Center), s.Gap(8)).Children(func() {
		live.Show(func() bool { return st.editorID != "" }, func() {
			v.commentButton("diff-rc-modal-del", tx.MobileOutboxCancel(), editorSize, p.Danger, func() {
				kit.PlayTouchHapticLight()
				v.deleteReviewComment(st.editorID)
			})
			ui.Box().Style(s.Grow(1))
		})
		v.commentButton("diff-rc-modal-cancel", tx.AgentReqCancel(), editorSize, tones.Secondary, func() { st.EditorOpen = false }).Style(s.Background(p.SurfaceSubtle))

		empty := live.Of(func() bool { return strings.TrimSpace(st.EditorDraft) == "" })
		fg := p.AccentOnSolid
		if fg.A == 0 {
			fg = s.RGB(255, 255, 255)
		}
		save := ui.ButtonBase().Key("diff-rc-modal-save").Label(tx.GitReviewSaveComment()).Disabled(empty).
			Style(s.MinHeight(kit.WorkspaceControlSize(34)), s.Padding(0, 16), s.Radius(9), s.Align(s.Center), s.Justify(s.Center), s.Background(p.Accent), s.TextColor(fg),
				s.Disabled(s.Background(p.SurfaceSubtle), s.BorderWidth(0.5), s.BorderColor(p.Border), s.TextColor(tones.Tertiary)))
		kit.ApplyTouchPressScale(save, 0.94, v.still)
		save.Children(func() {
			ui.Text(tx.GitReviewSaveComment()).Style(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightStrong))
		})
		save.OnClick(func() {
			if v.saveReviewCommentEditor() {
				kit.PlayTouchHapticSuccess()
			}
		})
	})
}
