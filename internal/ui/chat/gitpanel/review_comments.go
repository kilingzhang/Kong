package gitpanel

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"kong/locales"
)

// ReviewComment stores one inline diff annotation destined for the chat composer.
type ReviewComment struct {
	ID        string
	ScopeKey  string
	FilePath  string
	StartLine int
	EndLine   int
	Side      string // "new", "old", "context"
	Snippet   string
	Body      string
	CreatedAt time.Time
}

// ReviewCommentState holds pending inline diff review annotations and editor modal state.
type ReviewCommentState struct {
	seq           uint64
	Comments      []ReviewComment
	EditorOpen    bool
	editorID      string
	editorBlockID string
	editorScope   string
	editorFile    string
	editorStart   int
	editorEnd     int
	editorMaxLine int
	editorSide    string
	editorSnippet string
	EditorDraft   string
}

// ReviewCommentEditorArgs opens or edits an inline diff review comment.
type ReviewCommentEditorArgs struct {
	BlockID  string
	ScopeKey string
	FilePath string
	Line     int
	MaxLine  int
	Side     string
	Snippet  string
	Existing *ReviewComment
}

// DiffRowCommentsArgs configures rendering inline review cards below a diff row.
type DiffRowCommentsArgs struct {
	Palette       kit.Palette
	Tones         kit.AgentTones
	Tx            locales.Messages
	BlockID       string
	ScopeKey      string
	FilePath      string
	MaxLine       int
	Row           kit.DiffRow
	Rendered      map[string]bool
	DisableMotion bool
	ViewportW     float32
	ScrollX       float32
	SoftWrap      bool
}

// ReviewBottomBarArgs configures rendering the pending review action bar.
type ReviewBottomBarArgs struct {
	Palette       kit.Palette
	Tones         kit.AgentTones
	Tx            locales.Messages
	BlockID       string
	ScopeKey      string
	DisableMotion bool
}

// ReviewEditorModalArgs configures rendering the review comment editor modal.
type ReviewEditorModalArgs struct {
	Palette kit.Palette
	Tones   kit.AgentTones
	Tx      locales.Messages
	BlockID string
}

// ReviewScopeKey normalizes the scope key identifying a repository diff target.
func ReviewScopeKey(serverID, rootPath string) string {
	return kit.NormalizeServerID(serverID) + "::" + strings.TrimSpace(rootPath)
}

// ReviewCommentsForScope returns all pending review comments matching scopeKey.
func (c *Controller) ReviewCommentsForScope(scopeKey string) []ReviewComment {
	if c == nil || scopeKey == "" || len(c.Review.Comments) == 0 {
		return nil
	}
	var out []ReviewComment
	for _, cm := range c.Review.Comments {
		if cm.ScopeKey == scopeKey {
			out = append(out, cm)
		}
	}
	return out
}

// HasFileReviewComments reports whether filePath has any pending annotations under scopeKey.
func (c *Controller) HasFileReviewComments(scopeKey, filePath string) bool {
	if c == nil {
		return false
	}
	for i := range c.Review.Comments {
		cm := &c.Review.Comments[i]
		if cm.ScopeKey == scopeKey && cm.FilePath == filePath {
			return true
		}
	}
	return false
}

// IsDiffRowInReviewRange reports whether row lies within any pending comment span.
func (c *Controller) IsDiffRowInReviewRange(scopeKey, filePath string, row kit.DiffRow) bool {
	if c == nil || len(c.Review.Comments) == 0 {
		return false
	}
	line, side := kit.DiffRowLineAndSide(row)
	if line <= 0 {
		return false
	}
	for i := range c.Review.Comments {
		cm := &c.Review.Comments[i]
		if cm.ScopeKey != scopeKey || cm.FilePath != filePath {
			continue
		}
		if cm.EndLine <= cm.StartLine {
			if line == cm.StartLine && cm.Side == side {
				return true
			}
			continue
		}
		if (row.NewLine >= cm.StartLine && row.NewLine <= cm.EndLine) ||
			(row.OldLine >= cm.StartLine && row.OldLine <= cm.EndLine) {
			return true
		}
	}
	return false
}

func (c *Controller) reviewCommentsForRow(scopeKey, filePath string, row kit.DiffRow, rendered map[string]bool) []ReviewComment {
	if c == nil || len(c.Review.Comments) == 0 {
		return nil
	}
	line, side := kit.DiffRowLineAndSide(row)
	if line <= 0 {
		return nil
	}
	var out []ReviewComment
	for _, cm := range c.Review.Comments {
		if rendered[cm.ID] || cm.ScopeKey != scopeKey || cm.FilePath != filePath {
			continue
		}
		exactMatch := cm.EndLine == line && cm.Side == side
		crossSideRangeMatch := cm.EndLine > cm.StartLine && (row.NewLine == cm.EndLine || row.OldLine == cm.EndLine)
		if exactMatch || crossSideRangeMatch {
			rendered[cm.ID] = true
			out = append(out, cm)
		}
	}
	return out
}

// OpenReviewCommentEditor initializes and opens the comment sheet/modal.
func (c *Controller) OpenReviewCommentEditor(args ReviewCommentEditorArgs) {
	if c == nil {
		return
	}
	st := &c.Review
	st.EditorOpen = true
	st.editorBlockID = args.BlockID
	st.editorScope = args.ScopeKey
	st.editorFile = args.FilePath
	st.editorMaxLine = max(args.Line, args.MaxLine)
	if args.Existing != nil {
		st.editorID = args.Existing.ID
		st.editorStart = args.Existing.StartLine
		st.editorEnd = args.Existing.EndLine
		st.editorSide = args.Existing.Side
		st.editorSnippet = args.Existing.Snippet
		st.EditorDraft = args.Existing.Body
		return
	}
	st.editorID = ""
	st.editorStart = args.Line
	st.editorEnd = args.Line
	st.editorSide = args.Side
	st.editorSnippet = strings.TrimSpace(args.Snippet)
	st.EditorDraft = ""
}

func (c *Controller) saveReviewCommentEditor() bool {
	st := &c.Review
	body := strings.TrimSpace(st.EditorDraft)
	if body == "" {
		return false
	}
	endLine := max(st.editorStart, st.editorEnd)
	if st.editorID != "" {
		for i := range st.Comments {
			if st.Comments[i].ID == st.editorID {
				st.Comments[i].EndLine = endLine
				st.Comments[i].Body = body
				st.EditorOpen = false
				c.host.InvalidateAllWindows()
				return true
			}
		}
	}
	st.seq++
	st.Comments = append(st.Comments, ReviewComment{
		ID:        fmt.Sprintf("rc-%d", st.seq),
		ScopeKey:  st.editorScope,
		FilePath:  st.editorFile,
		StartLine: st.editorStart,
		EndLine:   endLine,
		Side:      st.editorSide,
		Snippet:   st.editorSnippet,
		Body:      body,
		CreatedAt: time.Now(),
	})
	st.EditorOpen = false
	c.host.InvalidateAllWindows()
	return true
}

func (c *Controller) deleteReviewComment(id string) {
	st := &c.Review
	for i := range st.Comments {
		if st.Comments[i].ID == id {
			st.Comments = append(st.Comments[:i], st.Comments[i+1:]...)
			break
		}
	}
	if st.editorID == id {
		st.EditorOpen = false
	}
	c.host.InvalidateAllWindows()
}

func (c *Controller) clearReviewComments(scopeKey string) {
	st := &c.Review
	kept := st.Comments[:0]
	for _, cm := range st.Comments {
		if cm.ScopeKey != scopeKey {
			kept = append(kept, cm)
		}
	}
	st.Comments = kept
	c.host.InvalidateAllWindows()
}

func formatReviewCommentsForAgent(tx locales.Messages, comments []ReviewComment) string {
	if len(comments) == 0 {
		return ""
	}
	ordered := append([]ReviewComment(nil), comments...)
	sort.SliceStable(ordered, func(i, j int) bool {
		if ordered[i].FilePath != ordered[j].FilePath {
			return ordered[i].FilePath < ordered[j].FilePath
		}
		return ordered[i].StartLine < ordered[j].StartLine
	})
	var b strings.Builder
	b.WriteString(tx.GitReviewPromptHeader())
	b.WriteString("\n\n")
	for _, cm := range ordered {
		loc := fmt.Sprintf("%s:%d", cm.FilePath, cm.StartLine)
		if cm.EndLine > cm.StartLine {
			loc = fmt.Sprintf("%s:%d-%d", cm.FilePath, cm.StartLine, cm.EndLine)
		}
		b.WriteString("- `")
		b.WriteString(loc)
		b.WriteString("`")
		if cm.Side == "old" {
			b.WriteString(" (removed)")
		}
		b.WriteString(":\n")
		if cm.Snippet != "" {
			snippet := cm.Snippet
			if len(snippet) > 120 {
				snippet = snippet[:120] + "…"
			}
			b.WriteString("  > ")
			b.WriteString(snippet)
			b.WriteString("\n")
		}
		for _, ln := range strings.Split(strings.TrimSpace(cm.Body), "\n") {
			b.WriteString("  ")
			b.WriteString(ln)
			b.WriteString("\n")
		}
	}
	return strings.TrimSpace(b.String())
}

func (c *Controller) sendReviewCommentsToAgent(ctx *ui.Context, blockID, scopeKey string) bool {
	if c == nil || c.host == nil || blockID == "" {
		return false
	}
	comments := c.ReviewCommentsForScope(scopeKey)
	if len(comments) == 0 {
		return false
	}
	formatted := formatReviewCommentsForAgent(c.host.Msg(), comments)
	if !c.host.SendReviewCommentsToAgent(ctx, blockID, formatted) {
		return false
	}
	c.clearReviewComments(scopeKey)
	return true
}

func reviewLineRangeLabel(start, end int) string {
	if end > start {
		return fmt.Sprintf("L%d–%d", start, end)
	}
	return fmt.Sprintf("L%d", start)
}

func (c *Controller) renderDiffRowInlineComments(ctx *ui.Context, args DiffRowCommentsArgs) {
	p, tx, blockID, scopeKey, filePath, maxLine, row, rendered, disableMotion :=
		args.Palette, args.Tx, args.BlockID, args.ScopeKey, args.FilePath, args.MaxLine, args.Row, args.Rendered, args.DisableMotion
	comments := c.reviewCommentsForRow(scopeKey, filePath, row, rendered)
	if len(comments) == 0 {
		return
	}
	for _, cm := range comments {
		item := cm
		cardRow := ui.Row(ctx.Key("diff-rc-"+item.ID)).Padding(4, 10)
		if !args.SoftWrap && args.ViewportW > 80 {
			cardRow.Width(args.ViewportW)
			if args.ScrollX != 0 {
				cardRow.Translate(args.ScrollX, 0)
			}
		} else {
			cardRow.FillWidth().Padding(4, 10, 4, 16)
		}
		cardRow.Children(func() {
			ui.Column(ctx).Grow(1).MinWidth(0).Padding(8, 10).Radius(10).Gap(4).
				Background(p.AccentContainer.Alpha(0.32)).Border(0.75, p.Accent.Alpha(0.38)).Children(func() {
				ui.Row(ctx).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
					kit.AgentReqPillBadge(ctx, p.AccentContainer, ui.Color{}, p.AccentOnContainer, reviewLineRangeLabel(item.StartLine, item.EndLine), false)
					ui.Box(ctx).Grow(1)
					editBtn := ui.ButtonBase(ctx.Key("diff-rc-edit-"+item.ID)).MinHeight(c.host.TouchControlSize(ctx, 22)).
						Padding(0, 7).Radius(6).Center().Label(tx.MobileOutboxEdit())
					kit.ApplyTouchPressScale(ctx, editBtn, 0.94, disableMotion)
					editBtn.Children(func() {
						ui.Text(ctx, tx.MobileOutboxEdit()).FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).TextColor(p.Accent).SingleLine()
					})
					editBtn.OnClick(func() {
						c.host.TouchHapticSelection(ctx)
						copyItem := item
						c.OpenReviewCommentEditor(ReviewCommentEditorArgs{
							BlockID: blockID, ScopeKey: scopeKey, FilePath: filePath,
							Line: item.StartLine, MaxLine: maxLine, Side: item.Side,
							Snippet: item.Snippet, Existing: &copyItem,
						})
					})
					delBtn := ui.ButtonBase(ctx.Key("diff-rc-del-"+item.ID)).MinHeight(c.host.TouchControlSize(ctx, 22)).
						Padding(0, 7).Radius(6).Center().Label(tx.MobileOutboxCancel())
					kit.ApplyTouchPressScale(ctx, delBtn, 0.94, disableMotion)
					delBtn.Children(func() {
						ui.Text(ctx, tx.MobileOutboxCancel()).FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).TextColor(p.Danger).SingleLine()
					})
					delBtn.OnClick(func() {
						c.host.TouchHapticLight(ctx)
						c.deleteReviewComment(item.ID)
					})
				})
				ui.Text(ctx, item.Body).FontSize(kit.FontBody).LineHeight(1.38).TextColor(p.Text).MinWidth(0)
			})
		})
	}
}

func (c *Controller) renderReviewBottomBar(ctx *ui.Context, args ReviewBottomBarArgs) {
	p, tones, tx, blockID, scopeKey, disableMotion := args.Palette, args.Tones, args.Tx, args.BlockID, args.ScopeKey, args.DisableMotion
	comments := c.ReviewCommentsForScope(scopeKey)
	if len(comments) == 0 {
		return
	}
	vp := c.host.Viewport()
	padBot := float32(10)
	if !kit.IsPhoneWorkspace(ctx) && vp.DockedComposer && !vp.KeyboardOpen && vp.HWBottom > 0 {
		padBot += vp.HWBottom
	}
	ui.Row(ctx.Key("diff-review-bar-"+blockID)).FillWidth().Padding(8, 12, padBot, 12).Gap(8).
		AlignItems(ui.Center).Background(p.SurfaceRaised).BorderWidth(0.5, 0, 0, 0).BorderColor(p.Border).Shrink(0).Children(func() {
		kit.AgentReqPillBadge(ctx, p.AccentContainer, ui.Color{}, p.AccentOnContainer, tx.GitReviewCommentCount(len(comments)), false)
		ui.Box(ctx).Grow(1)
		clearBtn := ui.ButtonBase(ctx.Key("diff-review-clear-"+blockID)).MinHeight(c.host.TouchControlSize(ctx, 28)).
			Padding(0, 10).Radius(8).Center().Label(tx.GitReviewClearComments())
		if clearBtn.Pressed() {
			clearBtn.Background(p.Pressed)
		}
		kit.ApplyTouchPressScale(ctx, clearBtn, 0.94, disableMotion)
		clearBtn.Children(func() {
			ui.Text(ctx, tx.GitReviewClearComments()).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(tones.Secondary).SingleLine()
		})
		clearBtn.OnClick(func() {
			c.host.TouchHapticLight(ctx)
			c.clearReviewComments(scopeKey)
		})

		sendBtn := ui.ButtonBase(ctx.Key("diff-review-send-"+blockID)).MinHeight(c.host.TouchControlSize(ctx, 30)).
			Padding(0, 14).Radius(9).Center().Background(p.Accent).Label(tx.GitReviewSendToAgent())
		kit.ApplyTouchPressScale(ctx, sendBtn, 0.95, disableMotion)
		sendBtn.Children(func() {
			ui.Text(ctx, tx.GitReviewSendToAgent()).FontSize(kit.FontLabel).FontWeight(kit.WeightStrong).TextColor(ui.RGB(255, 255, 255)).SingleLine()
		})
		sendBtn.OnClick(func() {
			c.sendReviewCommentsToAgent(ctx, blockID, scopeKey)
		})
	})
}

func (c *Controller) renderReviewEditorModal(ctx *ui.Context, args ReviewEditorModalArgs) {
	p, tones, tx, blockID := args.Palette, args.Tones, args.Tx, args.BlockID
	st := &c.Review
	disableMotion := c.host.MotionDisabled(ctx)
	sheet := kit.IsPhoneWorkspace(ctx)
	if sheet {
		sheetKey := "diff-review-" + blockID
		openForBlock := st.EditorOpen && st.editorBlockID == blockID
		if !openForBlock && !kit.PhoneSheetShown(ctx, sheetKey) {
			return
		}
		kit.PhonePopoverOrSheet(ctx, ui.Element{}, kit.PhonePopoverSheetOpts{
			Key:       sheetKey,
			Open:      &openForBlock,
			Title:     tx.GitReviewAddCommentTitle(),
			SheetBg:   p.SurfaceRaised,
			BorderCol: p.Border,
		}, func(_ ui.Element, _ bool) {
			ui.Column(ctx).FillWidth().Padding(4, 2, 4, 2).Gap(10).Children(func() {
				c.renderReviewEditorBody(ctx, p, tones, tx, disableMotion)
			})
		})
		if st.editorBlockID == blockID && st.EditorOpen && !openForBlock {
			st.EditorOpen = false
		}
		return
	}
	if !st.EditorOpen || st.editorBlockID != blockID {
		return
	}
	ui.Overlay(ctx, func() {
		backdrop := ui.Box(ctx.Key("diff-review-backdrop-" + blockID)).Absolute().Fill().ZIndex(36)
		backdrop.Background(ui.RGBA(0, 0, 0, 0.36))
		backdrop.Children(func() {
			dismiss := ui.ButtonBase(ctx.Key("diff-review-dismiss-" + blockID)).Absolute().Fill().Label(tx.AgentReqCancel())
			dismiss.OnClick(func() { st.EditorOpen = false })
			panel := ui.Column(ctx.Key("diff-review-panel-"+blockID)).Absolute().TopPercent(50).LeftPercent(50).
				TranslatePercent(-50, -50).Width(420).MaxWidthPercent(92).Radius(14).
				Background(p.SurfaceRaised).Border(1, p.Border).Padding(16).Gap(10).
				Shadow(0, 12, 32, 0, ui.RGBA(0, 0, 0, 0.28))
			if c.host.BindAdaptiveSheetGesture(ctx, backdrop, panel, AdaptiveSheetGestureOpts{
				Key:         "diff-review-" + blockID,
				Sheet:       false,
				Open:        &st.EditorOpen,
				OnDismiss:   func() { st.EditorOpen = false },
				BaseAlpha:   0.36,
				BorderColor: p.Border,
			}) {
				return
			}
			panel.Children(func() {
				c.renderReviewEditorBody(ctx, p, tones, tx, disableMotion)
			})
		})
	})
}

func (c *Controller) renderReviewEditorBody(ctx *ui.Context, p kit.Palette, tones kit.AgentTones, tx locales.Messages, disableMotion bool) {
	st := &c.Review
	ui.Row(ctx).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
		ui.Text(ctx, tx.GitReviewAddCommentTitle()).FontSize(kit.FontHeading).FontWeight(kit.WeightStrong).TextColor(p.Text).Grow(1).MinWidth(0)
		kit.AgentReqPillBadge(ctx, p.AccentContainer, ui.Color{}, p.AccentOnContainer, reviewLineRangeLabel(st.editorStart, st.editorEnd), false)
	})
	monoFont := c.host.MonoFontFamily()
	ui.Text(ctx, st.editorFile).Font(monoFont).FontSize(kit.FontLabel).TextColor(tones.Secondary).SingleLine().Ellipsis("…")
	if st.editorSnippet != "" {
		ui.Box(ctx).FillWidth().Padding(6, 8).Radius(7).Background(p.SurfaceSubtle).Border(0.5, p.Border).Children(func() {
			ui.Text(ctx, st.editorSnippet).Font(monoFont).FontSize(kit.FontLabel).TextColor(p.Text).SingleLine().Ellipsis("…")
		})
	}
	if st.editorMaxLine > st.editorStart {
		c.renderReviewEditorRangeStepper(ctx, tones, tx, p, monoFont)
	}

	input := ui.TextAreaBase(ctx.Key("diff-rc-draft-input"), &st.EditorDraft).
		FillWidth().Lines(3, 6).Padding(10, 12).Radius(10).
		Background(p.SurfaceSubtle).Border(0.75, p.Border).
		FontSize(kit.FontReading).LineHeight(1.4).TextColor(p.Text).
		Placeholder(tx.GitReviewCommentPlaceholder()).Label(tx.GitReviewCommentPlaceholder()).
		AutoFocus()
	input.Changed()

	c.renderReviewEditorActions(ctx, p, tones, tx, disableMotion)
}

func (c *Controller) renderReviewEditorRangeStepper(ctx *ui.Context, tones kit.AgentTones, tx locales.Messages, p kit.Palette, monoFont string) {
	st := &c.Review
	stepW, stepH := float32(34), float32(30)
	if c.host.UseTouchUI(ctx) {
		stepW, stepH = 38, 34
	}
	ui.Row(ctx).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
		ui.Text(ctx, tx.GitReviewRangeEndLabel()).FontSize(kit.FontLabel).TextColor(tones.Secondary).Grow(1)
		minusBtn := ui.ButtonBase(ctx.Key("diff-rc-end-minus")).Size(stepW, stepH).Radius(8).Center().
			Background(p.SurfaceSubtle).Border(0.5, p.Border).Label("-")
		minusBtn.Children(func() { ui.Text(ctx, "−").FontSize(kit.FontHeading).FontWeight(kit.WeightStrong).TextColor(p.Text) })
		minusBtn.OnClick(func() {
			if st.editorEnd > st.editorStart {
				st.editorEnd--
				c.host.TouchHapticSelection(ctx)
			}
		})
		ui.Text(ctx, strconv.Itoa(st.editorEnd)).Font(monoFont).FontSize(kit.FontBody).FontWeight(kit.WeightStrong).
			TextColor(p.Text).FontFeatures("tnum").MinWidth(32).TextAlign(ui.Center)
		plusBtn := ui.ButtonBase(ctx.Key("diff-rc-end-plus")).Size(stepW, stepH).Radius(8).Center().
			Background(p.SurfaceSubtle).Border(0.5, p.Border).Label("+")
		plusBtn.Children(func() { ui.Text(ctx, "+").FontSize(kit.FontHeading).FontWeight(kit.WeightStrong).TextColor(p.Text) })
		plusBtn.OnClick(func() {
			if st.editorEnd < st.editorMaxLine {
				st.editorEnd++
				c.host.TouchHapticSelection(ctx)
			}
		})
	})
}

func (c *Controller) renderReviewEditorActions(ctx *ui.Context, p kit.Palette, tones kit.AgentTones, tx locales.Messages, disableMotion bool) {
	st := &c.Review
	ui.Row(ctx).FillWidth().Justify(ui.End).AlignItems(ui.Center).Gap(8).Children(func() {
		if st.editorID != "" {
			delBtn := ui.ButtonBase(ctx.Key("diff-rc-modal-del")).MinHeight(c.host.TouchControlSize(ctx, 34)).
				Padding(0, 12).Radius(9).Center().Label(tx.MobileOutboxCancel())
			kit.ApplyTouchPressScale(ctx, delBtn, 0.94, disableMotion)
			delBtn.Children(func() {
				ui.Text(ctx, tx.MobileOutboxCancel()).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(p.Danger)
			})
			delBtn.OnClick(func() {
				c.host.TouchHapticLight(ctx)
				c.deleteReviewComment(st.editorID)
			})
			ui.Box(ctx).Grow(1)
		}
		cancelBtn := ui.ButtonBase(ctx.Key("diff-rc-modal-cancel")).MinHeight(c.host.TouchControlSize(ctx, 34)).
			Padding(0, 12).Radius(9).Center().Background(p.SurfaceSubtle).Label(tx.AgentReqCancel())
		kit.ApplyTouchPressScale(ctx, cancelBtn, 0.94, disableMotion)
		cancelBtn.Children(func() {
			ui.Text(ctx, tx.AgentReqCancel()).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(tones.Secondary)
		})
		cancelBtn.OnClick(func() {
			st.EditorOpen = false
		})

		canSave := strings.TrimSpace(st.EditorDraft) != ""
		saveBtn := ui.ButtonBase(ctx.Key("diff-rc-modal-save")).MinHeight(c.host.TouchControlSize(ctx, 34)).
			Padding(0, 16).Radius(9).Center().Background(p.Accent).Disabled(!canSave).
			Label(tx.GitReviewSaveComment())
		saveFg := p.AccentOnSolid
		if saveFg.A == 0 {
			saveFg = ui.RGB(255, 255, 255)
		}
		if !canSave {
			saveBtn.Background(p.SurfaceSubtle).Border(0.5, p.Border)
			saveFg = tones.Tertiary
		}
		kit.ApplyTouchPressScale(ctx, saveBtn, 0.94, disableMotion)
		saveBtn.Children(func() {
			ui.Text(ctx, tx.GitReviewSaveComment()).FontSize(kit.FontBody).FontWeight(kit.WeightStrong).TextColor(saveFg)
		})
		saveBtn.OnClick(func() {
			if c.saveReviewCommentEditor() {
				c.host.TouchHapticSuccess(ctx)
			}
		})
	})
}
