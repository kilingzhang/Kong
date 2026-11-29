package main

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
	"kong/locales"
)

type diffReviewComment struct {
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

type mobileReviewCommentState struct {
	seq           uint64
	comments      []diffReviewComment
	editorOpen    bool
	editorID      string
	editorBlockID string
	editorScope   string
	editorFile    string
	editorStart   int
	editorEnd     int
	editorMaxLine int
	editorSide    string
	editorSnippet string
	editorDraft   string
}

func gitReviewScopeKey(serverID, rootPath string) string {
	return normalizeServerID(serverID) + "::" + strings.TrimSpace(rootPath)
}

func diffRowLineAndSide(row kit.DiffRow) (line int, side string) {
	switch row.Kind {
	case "del":
		if row.OldLine > 0 {
			return row.OldLine, "old"
		}
	case "add":
		if row.NewLine > 0 {
			return row.NewLine, "new"
		}
	default:
		if row.NewLine > 0 {
			return row.NewLine, "context"
		}
		if row.OldLine > 0 {
			return row.OldLine, "old"
		}
	}
	if row.NewLine > 0 {
		return row.NewLine, "new"
	}
	return row.OldLine, "old"
}

func (a *app) reviewCommentsForScope(scopeKey string) []diffReviewComment {
	if a == nil || scopeKey == "" || len(a.agent.mediaModals.reviewComments.comments) == 0 {
		return nil
	}
	var out []diffReviewComment
	for _, cm := range a.agent.mediaModals.reviewComments.comments {
		if cm.ScopeKey == scopeKey {
			out = append(out, cm)
		}
	}
	return out
}

func (a *app) isDiffRowInReviewRange(scopeKey, filePath string, row kit.DiffRow) bool {
	if a == nil || len(a.agent.mediaModals.reviewComments.comments) == 0 {
		return false
	}
	line, side := diffRowLineAndSide(row)
	if line <= 0 {
		return false
	}
	for i := range a.agent.mediaModals.reviewComments.comments {
		cm := &a.agent.mediaModals.reviewComments.comments[i]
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

func (a *app) reviewCommentsForRow(scopeKey, filePath string, row kit.DiffRow, rendered map[string]bool) []diffReviewComment {
	if a == nil || len(a.agent.mediaModals.reviewComments.comments) == 0 {
		return nil
	}
	line, side := diffRowLineAndSide(row)
	if line <= 0 {
		return nil
	}
	var out []diffReviewComment
	for _, cm := range a.agent.mediaModals.reviewComments.comments {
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

type diffReviewCommentEditorArgs struct {
	blockID  string
	scopeKey string
	filePath string
	line     int
	maxLine  int
	side     string
	snippet  string
	existing *diffReviewComment
}

type diffRowCommentsArgs struct {
	p             kit.Palette
	tones         agentTones
	tx            locales.Messages
	blk           *UIBlock
	scopeKey      string
	filePath      string
	maxLine       int
	row           kit.DiffRow
	rendered      map[string]bool
	disableMotion bool
}

func (a *app) openDiffReviewCommentEditor(args diffReviewCommentEditorArgs) {
	blockID, scopeKey, filePath, line, maxLine, side, snippet, existing :=
		args.blockID, args.scopeKey, args.filePath, args.line, args.maxLine, args.side, args.snippet, args.existing
	st := &a.agent.mediaModals.reviewComments
	st.editorOpen = true
	st.editorBlockID = blockID
	st.editorScope = scopeKey
	st.editorFile = filePath
	st.editorMaxLine = max(line, maxLine)
	if existing != nil {
		st.editorID = existing.ID
		st.editorStart = existing.StartLine
		st.editorEnd = existing.EndLine
		st.editorSide = existing.Side
		st.editorSnippet = existing.Snippet
		st.editorDraft = existing.Body
		return
	}
	st.editorID = ""
	st.editorStart = line
	st.editorEnd = line
	st.editorSide = side
	st.editorSnippet = strings.TrimSpace(snippet)
	st.editorDraft = ""
}

func (a *app) saveDiffReviewCommentEditor() bool {
	st := &a.agent.mediaModals.reviewComments
	body := strings.TrimSpace(st.editorDraft)
	if body == "" {
		return false
	}
	endLine := max(st.editorStart, st.editorEnd)
	if st.editorID != "" {
		for i := range st.comments {
			if st.comments[i].ID == st.editorID {
				st.comments[i].EndLine = endLine
				st.comments[i].Body = body
				st.editorOpen = false
				a.invalidateAllWindows()
				return true
			}
		}
	}
	st.seq++
	st.comments = append(st.comments, diffReviewComment{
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
	st.editorOpen = false
	a.invalidateAllWindows()
	return true
}

func (a *app) deleteDiffReviewComment(id string) {
	st := &a.agent.mediaModals.reviewComments
	for i := range st.comments {
		if st.comments[i].ID == id {
			st.comments = append(st.comments[:i], st.comments[i+1:]...)
			break
		}
	}
	if st.editorID == id {
		st.editorOpen = false
	}
	a.invalidateAllWindows()
}

func (a *app) clearDiffReviewComments(scopeKey string) {
	st := &a.agent.mediaModals.reviewComments
	kept := st.comments[:0]
	for _, cm := range st.comments {
		if cm.ScopeKey != scopeKey {
			kept = append(kept, cm)
		}
	}
	st.comments = kept
	a.invalidateAllWindows()
}

func formatDiffReviewCommentsForAgent(tx locales.Messages, comments []diffReviewComment) string {
	if len(comments) == 0 {
		return ""
	}
	ordered := append([]diffReviewComment(nil), comments...)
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

func (a *app) sendDiffReviewCommentsToAgent(c *ui.Context, blk *UIBlock, scopeKey string) bool {
	if a == nil || blk == nil {
		return false
	}
	comments := a.reviewCommentsForScope(scopeKey)
	if len(comments) == 0 {
		return false
	}
	wl := a.ensureLayout()
	var targetChat *UIBlock
	if win := wl.windowContainingBlock(blk.ID); win != nil {
		targetChat = a.owningChatBlockInWindow(win, blk)
		if targetChat == nil {
			targetChat = a.primaryChatBlockInWindow(win)
		}
	}
	if targetChat == nil {
		for _, cand := range wl.Blocks {
			if cand != nil && cand.Kind == blockKindAgentChat {
				targetChat = cand
				break
			}
		}
	}
	if targetChat == nil {
		return false
	}
	formatted := formatDiffReviewCommentsForAgent(a.msg(), comments)
	pv := a.agent.ensurePaneView(targetChat.ID)
	if strings.TrimSpace(pv.draft) == "" {
		pv.draft = formatted
	} else {
		pv.draft = strings.TrimRight(pv.draft, "\n") + "\n\n" + formatted
	}
	pv.triggerUI.pendingTextReplace = &agentPendingReplace{Start: 0, End: math.MaxInt, Text: pv.draft}
	pv.compFocus.composerFocused = true
	pv.compFocus.composerFocusBind = true
	a.clearDiffReviewComments(scopeKey)
	if win := wl.windowContainingBlock(targetChat.ID); win != nil {
		win.FocusedBlockID = targetChat.ID
	}
	a.enterPhoneThreadView()
	a.touchHapticSuccess(c)
	a.invalidateAllWindows()
	return true
}

func diffReviewLineRangeLabel(start, end int) string {
	if end > start {
		return fmt.Sprintf("L%d–%d", start, end)
	}
	return fmt.Sprintf("L%d", start)
}

func (a *app) renderDiffRowInlineComments(c *ui.Context, args diffRowCommentsArgs) {
	p, tx, blk, scopeKey, filePath, maxLine, row, rendered, disableMotion :=
		args.p, args.tx, args.blk, args.scopeKey, args.filePath, args.maxLine, args.row, args.rendered, args.disableMotion
	comments := a.reviewCommentsForRow(scopeKey, filePath, row, rendered)
	if len(comments) == 0 {
		return
	}
	for _, cm := range comments {
		item := cm
		ui.Row(c.Key("diff-rc-"+item.ID)).FillWidth().Padding(4, 10, 4, 16).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Padding(8, 10).Radius(10).Gap(4).
				Background(p.AccentContainer.Alpha(0.32)).Border(0.75, p.Accent.Alpha(0.38)).Children(func() {
				ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
					kit.AgentReqPillBadge(c, p.AccentContainer, ui.Color{}, p.AccentOnContainer, diffReviewLineRangeLabel(item.StartLine, item.EndLine), false)
					ui.Box(c).Grow(1)
					editBtn := ui.ButtonBase(c.Key("diff-rc-edit-"+item.ID)).MinHeight(a.touchControlSize(c, 22)).
						Padding(0, 7).Radius(6).Center().Label(tx.MobileOutboxEdit())
					kit.ApplyTouchPressScale(c, editBtn, 0.94, disableMotion)
					editBtn.Children(func() {
						ui.Text(c, tx.MobileOutboxEdit()).FontSize(11).FontWeight(500).TextColor(p.Accent).SingleLine()
					})
					editBtn.OnClick(func() {
						a.touchHapticSelection(c)
						copyItem := item
						a.openDiffReviewCommentEditor(diffReviewCommentEditorArgs{
							blockID: blk.ID, scopeKey: scopeKey, filePath: filePath,
							line: item.StartLine, maxLine: maxLine, side: item.Side,
							snippet: item.Snippet, existing: &copyItem,
						})
					})
					delBtn := ui.ButtonBase(c.Key("diff-rc-del-"+item.ID)).MinHeight(a.touchControlSize(c, 22)).
						Padding(0, 7).Radius(6).Center().Label(tx.MobileOutboxCancel())
					kit.ApplyTouchPressScale(c, delBtn, 0.94, disableMotion)
					delBtn.Children(func() {
						ui.Text(c, tx.MobileOutboxCancel()).FontSize(11).FontWeight(500).TextColor(p.Danger).SingleLine()
					})
					delBtn.OnClick(func() {
						a.touchHapticLight(c)
						a.deleteDiffReviewComment(item.ID)
					})
				})
				ui.Text(c, item.Body).FontSize(12.5).LineHeight(1.38).TextColor(p.Text).MinWidth(0)
			})
		})
	}
}

func (a *app) renderDiffReviewBottomBar(
	c *ui.Context,
	p kit.Palette,
	tones agentTones,
	tx locales.Messages,
	blk *UIBlock,
	scopeKey string,
	disableMotion bool,
) {
	comments := a.reviewCommentsForScope(scopeKey)
	if len(comments) == 0 {
		return
	}
	padBot := float32(10)
	if a.viewport.DockedComposer && !a.viewport.KeyboardOpen && a.viewport.HWBottom > 0 {
		padBot += a.viewport.HWBottom
	}
	ui.Row(c.Key("diff-review-bar-"+blk.ID)).FillWidth().Padding(8, 12, padBot, 12).Gap(8).
		AlignItems(ui.Center).Background(p.SurfaceRaised).BorderWidth(0.5, 0, 0, 0).BorderColor(p.Border).Shrink(0).Children(func() {
		kit.AgentReqPillBadge(c, p.AccentContainer, ui.Color{}, p.AccentOnContainer, tx.GitReviewCommentCount(len(comments)), false)
		ui.Box(c).Grow(1)
		clearBtn := ui.ButtonBase(c.Key("diff-review-clear-"+blk.ID)).MinHeight(a.touchControlSize(c, 28)).
			Padding(0, 10).Radius(8).Center().Label(tx.GitReviewClearComments())
		if clearBtn.Pressed() {
			clearBtn.Background(p.Pressed)
		}
		kit.ApplyTouchPressScale(c, clearBtn, 0.94, disableMotion)
		clearBtn.Children(func() {
			ui.Text(c, tx.GitReviewClearComments()).FontSize(12).FontWeight(500).TextColor(tones.Secondary).SingleLine()
		})
		clearBtn.OnClick(func() {
			a.touchHapticLight(c)
			a.clearDiffReviewComments(scopeKey)
		})

		sendBtn := ui.ButtonBase(c.Key("diff-review-send-"+blk.ID)).MinHeight(a.touchControlSize(c, 30)).
			Padding(0, 14).Radius(9).Center().Background(p.Accent).Label(tx.GitReviewSendToAgent())
		kit.ApplyTouchPressScale(c, sendBtn, 0.95, disableMotion)
		sendBtn.Children(func() {
			ui.Text(c, tx.GitReviewSendToAgent()).FontSize(12).FontWeight(600).TextColor(ui.RGB(255, 255, 255)).SingleLine()
		})
		sendBtn.OnClick(func() {
			a.sendDiffReviewCommentsToAgent(c, blk, scopeKey)
		})
	})
}

func (a *app) renderDiffReviewEditorModal(c *ui.Context, p kit.Palette, tones agentTones, tx locales.Messages, blk *UIBlock) {
	st := &a.agent.mediaModals.reviewComments
	if !st.editorOpen || st.editorBlockID != blk.ID {
		return
	}
	disableMotion := a.agentMotionDisabled(c)
	sheet := kit.IsPhoneWorkspace(c)
	backdrop := ui.Box(c.Key("diff-review-backdrop-" + blk.ID)).Absolute().Fill().ZIndex(36)
	backdrop.Background(ui.RGBA(0, 0, 0, 0.36))
	backdrop.Children(func() {
		dismiss := ui.ButtonBase(c.Key("diff-review-dismiss-" + blk.ID)).Absolute().Fill().Label(tx.AgentReqCancel())
		dismiss.OnClick(func() { st.editorOpen = false })
		var panel ui.Element
		if sheet {
			panel = ui.Column(c.Key("diff-review-panel-"+blk.ID)).Absolute().Left(0).Right(0).Bottom(0).
				Radius(20, 20, 0, 0).BorderWidth(1, 0, 0, 0).BorderColor(p.Border).
				Padding(18, 16, max(float32(16), a.viewport.HWBottom+12), 16).Gap(10)
			kit.ApplyMobileSheetGlass(c, panel, p.SurfaceRaised)
		} else {
			panel = ui.Column(c.Key("diff-review-panel-"+blk.ID)).Absolute().TopPercent(50).LeftPercent(50).
				TranslatePercent(-50, -50).Width(420).MaxWidthPercent(92).Radius(14).
				Background(p.SurfaceRaised).Border(1, p.Border).Padding(16).Gap(10).
				Shadow(0, 12, 32, 0, ui.RGBA(0, 0, 0, 0.28))
		}
		if a.bindAdaptiveSheetGesture(c, backdrop, panel, adaptiveSheetGestureArgs{key: "diff-review-" + blk.ID, sheet: sheet, open: &st.editorOpen, onDismiss: func() {
			st.editorOpen = false
		}, baseAlpha: 0.36, borderColor: p.Border}) {
			return
		}
		panel.Children(func() {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
				ui.Text(c, tx.GitReviewAddCommentTitle()).FontSize(15).FontWeight(600).TextColor(p.Text).Grow(1).MinWidth(0)
				kit.AgentReqPillBadge(c, p.AccentContainer, ui.Color{}, p.AccentOnContainer, diffReviewLineRangeLabel(st.editorStart, st.editorEnd), false)
			})
			ui.Text(c, st.editorFile).Font(a.monoFontFamily()).FontSize(11.5).TextColor(tones.Secondary).SingleLine().Ellipsis("…")
			if st.editorSnippet != "" {
				ui.Box(c).FillWidth().Padding(6, 8).Radius(7).Background(p.SurfaceSubtle).Border(0.5, p.Border).Children(func() {
					ui.Text(c, st.editorSnippet).Font(a.monoFontFamily()).FontSize(11.5).TextColor(p.Text).SingleLine().Ellipsis("…")
				})
			}
			// Thumb-friendly line range stepper so mobile users can annotate a multi-line span cleanly.
			if st.editorMaxLine > st.editorStart {
				ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
					ui.Text(c, tx.GitReviewRangeEndLabel()).FontSize(12).TextColor(tones.Secondary).Grow(1)
					minusBtn := ui.ButtonBase(c.Key("diff-rc-end-minus")).Size(34, 30).Radius(8).Center().
						Background(p.SurfaceSubtle).Border(0.5, p.Border).Label("-")
					minusBtn.Children(func() { ui.Text(c, "−").FontSize(15).FontWeight(600).TextColor(p.Text) })
					minusBtn.OnClick(func() {
						if st.editorEnd > st.editorStart {
							st.editorEnd--
							a.touchHapticSelection(c)
						}
					})
					ui.Text(c, strconv.Itoa(st.editorEnd)).Font(a.monoFontFamily()).FontSize(12.5).FontWeight(600).
						TextColor(p.Text).FontFeatures("tnum").MinWidth(32).TextAlign(ui.Center)
					plusBtn := ui.ButtonBase(c.Key("diff-rc-end-plus")).Size(34, 30).Radius(8).Center().
						Background(p.SurfaceSubtle).Border(0.5, p.Border).Label("+")
					plusBtn.Children(func() { ui.Text(c, "+").FontSize(15).FontWeight(600).TextColor(p.Text) })
					plusBtn.OnClick(func() {
						if st.editorEnd < st.editorMaxLine {
							st.editorEnd++
							a.touchHapticSelection(c)
						}
					})
				})
			}

			input := ui.TextAreaBase(c.Key("diff-rc-draft-input"), &st.editorDraft).
				FillWidth().Lines(3, 6).Padding(10, 12).Radius(10).
				Background(p.SurfaceSubtle).Border(0.75, p.Border).
				FontSize(14).LineHeight(1.4).TextColor(p.Text).
				Placeholder(tx.GitReviewCommentPlaceholder()).Label(tx.GitReviewCommentPlaceholder()).
				AutoFocus()
			input.Changed()

			ui.Row(c).FillWidth().Justify(ui.End).AlignItems(ui.Center).Gap(8).Children(func() {
				if st.editorID != "" {
					delBtn := ui.ButtonBase(c.Key("diff-rc-modal-del")).MinHeight(a.touchControlSize(c, 34)).
						Padding(0, 12).Radius(9).Center().Label(tx.MobileOutboxCancel())
					kit.ApplyTouchPressScale(c, delBtn, 0.94, disableMotion)
					delBtn.Children(func() {
						ui.Text(c, tx.MobileOutboxCancel()).FontSize(13).FontWeight(500).TextColor(p.Danger)
					})
					delBtn.OnClick(func() {
						a.touchHapticLight(c)
						a.deleteDiffReviewComment(st.editorID)
					})
					ui.Box(c).Grow(1)
				}
				cancelBtn := ui.ButtonBase(c.Key("diff-rc-modal-cancel")).MinHeight(a.touchControlSize(c, 34)).
					Padding(0, 12).Radius(9).Center().Background(p.SurfaceSubtle).Label(tx.AgentReqCancel())
				kit.ApplyTouchPressScale(c, cancelBtn, 0.94, disableMotion)
				cancelBtn.Children(func() {
					ui.Text(c, tx.AgentReqCancel()).FontSize(13).FontWeight(500).TextColor(tones.Secondary)
				})
				cancelBtn.OnClick(func() {
					st.editorOpen = false
				})

				canSave := strings.TrimSpace(st.editorDraft) != ""
				saveBtn := ui.ButtonBase(c.Key("diff-rc-modal-save")).MinHeight(a.touchControlSize(c, 34)).
					Padding(0, 16).Radius(9).Center().Background(p.Accent).Disabled(!canSave).
					Label(tx.GitReviewSaveComment())
				if !canSave {
					saveBtn.Opacity(0.45)
				}
				kit.ApplyTouchPressScale(c, saveBtn, 0.94, disableMotion)
				saveBtn.Children(func() {
					ui.Text(c, tx.GitReviewSaveComment()).FontSize(13).FontWeight(600).TextColor(ui.RGB(255, 255, 255))
				})
				saveBtn.OnClick(func() {
					if a.saveDiffReviewCommentEditor() {
						a.touchHapticSuccess(c)
					}
				})
			})
		})
	})
}
