package gitpanel

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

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

// commentsByRow places the comments on a file under the row each ends at.
func (c *Controller) commentsByRow(scopeKey, filePath string, rows []kit.DiffRow) map[int][]ReviewComment {
	var at map[int][]ReviewComment
	for _, cm := range c.Review.Comments {
		if cm.ScopeKey != scopeKey || cm.FilePath != filePath {
			continue
		}
		i := slices.IndexFunc(rows, func(row kit.DiffRow) bool {
			line, side := kit.DiffRowLineAndSide(row)
			return line > 0 && (cm.EndLine == line && cm.Side == side || cm.EndLine > cm.StartLine && (row.NewLine == cm.EndLine || row.OldLine == cm.EndLine))
		})
		if i < 0 {
			continue
		}
		if at == nil {
			at = map[int][]ReviewComment{}
		}
		at[i] = append(at[i], cm)
	}
	return at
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

func (c *Controller) sendReviewCommentsToAgent(blockID, scopeKey string) bool {
	if c == nil || c.host == nil || blockID == "" {
		return false
	}
	comments := c.ReviewCommentsForScope(scopeKey)
	if len(comments) == 0 {
		return false
	}
	formatted := formatReviewCommentsForAgent(c.host.Tx(), comments)
	if !c.host.SendReviewCommentsToAgent(blockID, formatted) {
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
