//go:build !ios && !android

package codex

import (
	"fmt"
	"kong/internal/agentproto"
	"sort"
	"strings"
)

// turnDiffState accumulates the applied file changes of one turn. Blocks are
// keyed by source path so a repeated edit of the same file replaces its block
// instead of duplicating it, matching the one-block-per-path layout that
// turn/diff/updated produces.
type turnDiffState struct {
	turnID string
	blocks map[string]string
}

func (st *turnDiffState) record(changes []agentproto.FileChangeMeta) bool {
	changed := false
	for _, ch := range changes {
		if strings.TrimSpace(ch.Path) == "" {
			continue
		}
		block := renderTurnDiffBlock(ch)
		if st.blocks[ch.Path] == block {
			continue
		}
		st.blocks[ch.Path] = block
		changed = true
	}
	return changed
}

func (st *turnDiffState) render() string {
	paths := make([]string, 0, len(st.blocks))
	for path := range st.blocks {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	var b strings.Builder
	for _, path := range paths {
		b.WriteString(st.blocks[path])
	}
	return b.String()
}

// quotedPatchPath formats a git patch header path with C-style quoting whenever
// it contains spaces, quotes, backslashes, or control characters (#45994).
func quotedPatchPath(prefix, path string) string {
	needsQuote := false
	for i := 0; i < len(path); i++ {
		b := path[i]
		if b <= 0x20 || b == 0x7f || b == '"' || b == '\\' {
			needsQuote = true
			break
		}
	}
	raw := prefix + path
	if !needsQuote {
		return raw
	}
	var b strings.Builder
	b.Grow(len(raw) + 8)
	b.WriteByte('"')
	for i := 0; i < len(raw); i++ {
		ch := raw[i]
		switch ch {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		case '\b':
			b.WriteString(`\b`)
		case '\f':
			b.WriteString(`\f`)
		default:
			if ch < 0x20 || ch == 0x7f {
				fmt.Fprintf(&b, `\%03o`, ch)
			} else {
				b.WriteByte(ch)
			}
		}
	}
	b.WriteByte('"')
	return b.String()
}

// renderTurnDiffBlock renders one applied file change as a git-style unified
// diff block in the same layout as a turn/diff/updated payload.
func renderTurnDiffBlock(ch agentproto.FileChangeMeta) string {
	oldPath := ch.Path
	newPath := ch.Path
	left := quotedPatchPath("a/", oldPath)
	right := quotedPatchPath("b/", newPath)
	switch ch.Kind {
	case "add":
		left = "/dev/null"
	case "delete":
		right = "/dev/null"
	default:
		if ch.MovePath != "" {
			newPath = ch.MovePath
			right = quotedPatchPath("b/", newPath)
		}
	}

	var b strings.Builder
	fmt.Fprintf(&b, "diff --git %s %s\n", quotedPatchPath("a/", oldPath), quotedPatchPath("b/", newPath))
	switch ch.Kind {
	case "add":
		b.WriteString("new file mode 100644\n")
	case "delete":
		b.WriteString("deleted file mode 100644\n")
	}
	fmt.Fprintf(&b, "--- %s\n+++ %s\n", left, right)
	for _, line := range turnDiffHunkLines(ch.Diff) {
		b.WriteString(line)
		b.WriteByte('\n')
	}
	return b.String()
}

// turnDiffHunkLines keeps only the hunk lines of a per-file diff. File headers
// and streaming markers are dropped so the caller can emit its own header.
func turnDiffHunkLines(diff string) []string {
	lines := strings.Split(strings.ReplaceAll(strings.ReplaceAll(diff, "\r\n", "\n"), "\r", "\n"), "\n")
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	out := make([]string, 0, len(lines))
	inHunk := false
	for _, line := range lines {
		switch {
		case strings.HasPrefix(line, "@@"):
			inHunk = true
			out = append(out, line)
		case !inHunk:
		case strings.TrimSpace(line) == "*** End of File":
		case strings.HasPrefix(line, "diff --git "):
			inHunk = false
		default:
			out = append(out, line)
		}
	}
	return out
}

// recordTurnDiffChanges folds applied file changes into the thread's current
// turn diff and publishes turn_diff_updated when the rendered diff changed.
func (d *Driver) recordTurnDiffChanges(threadID, turnID string, changes []agentproto.FileChangeMeta) {
	if len(changes) == 0 || strings.TrimSpace(threadID) == "" {
		return
	}
	diff, changed := d.turnDiffs.update(threadID, turnID, changes)
	if !changed {
		return
	}
	d.publishTurnDiff(threadID, turnID, diff)
}

// update folds changes into the thread's current turn and returns the rendered
// diff when it changed. A new turn ID starts from an empty diff.
func (t *turnDiffTracker) update(threadID, turnID string, changes []agentproto.FileChangeMeta) (string, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.byThread == nil {
		t.byThread = make(map[string]*turnDiffState)
	}
	st := t.byThread[threadID]
	if st == nil || (turnID != "" && st.turnID != turnID) {
		st = &turnDiffState{turnID: turnID, blocks: make(map[string]string)}
		t.byThread[threadID] = st
	}
	if !st.record(changes) {
		return "", false
	}
	return st.render(), true
}

func (d *Driver) clearTurnDiff(threadID string) {
	d.turnDiffs.clear(threadID)
}

func (t *turnDiffTracker) clear(threadID string) {
	t.mu.Lock()
	delete(t.byThread, threadID)
	t.mu.Unlock()
}

func (t *turnDiffTracker) clearAll() {
	t.mu.Lock()
	t.byThread = nil
	t.mu.Unlock()
}

func (d *Driver) publishTurnDiff(threadID, turnID, diff string) {
	if d.svc == nil {
		if openSess, isSub := d.resolveSessionByThreadID(threadID); openSess != nil && !isSub {
			openSess.setTurnRuntimeMeta(nil, diff)
			openSess.emitSessionEvent(agentproto.SessionEvent{
				Type: "turn_diff_updated", ThreadID: threadID, TurnID: turnID, Text: diff,
			})
		}
		return
	}
	sess, _, ok := d.svc.FindSessionByThreadID(threadID)
	if !ok {
		return
	}
	capped, changed := d.svc.SetSessionTurnDiff(sess.ID, diff)
	if !changed {
		return
	}
	d.svc.EmitSessionEvent(agentproto.SessionEvent{
		Type:      "turn_diff_updated",
		SessionID: sess.ID,
		ThreadID:  threadID,
		TurnID:    turnID,
		Text:      capped,
	})
}
