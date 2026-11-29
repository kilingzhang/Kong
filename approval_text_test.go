package main

import (
	"image/png"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestApprovalTextUndrawnRunesAndEmojiPreservation(t *testing.T) {
	// Control characters and invisible/BiDi code points become named tokens while \n and \t remain literal.
	raw := "echo \x1b[31mhi\r\n\b\t\u202E" + "abc\u200Bdef"
	res := approvalTextParts(raw, defaultApprovalTextLimits())
	if !res.HasUndrawn {
		t.Fatal("expected HasUndrawn=true for control/BiDi text")
	}
	if res.OmittedRunes != 0 {
		t.Fatalf("unexpected OmittedRunes=%d for short string", res.OmittedRunes)
	}
	var namedTokens []string
	var plainJoined strings.Builder
	for _, seg := range res.Head {
		if seg.Named {
			namedTokens = append(namedTokens, seg.Text)
		} else {
			plainJoined.WriteString(seg.Text)
		}
	}
	wantTokens := []string{`\e`, `\r`, `\b`, "U+202E", "U+200B"}
	if strings.Join(namedTokens, "|") != strings.Join(wantTokens, "|") {
		t.Fatalf("named tokens = %v, want %v", namedTokens, wantTokens)
	}
	if !strings.Contains(plainJoined.String(), "\n") || !strings.Contains(plainJoined.String(), "\t") {
		t.Fatalf("expected literal newline and tab preserved in %q", plainJoined.String())
	}

	// Emoji ZWJ, variation selector, and keycap sequences must stay intact without spurious U+200D / U+FE0F tokens.
	emojiCmd := "echo 👨‍👩‍👧‍👦 ❤️ 1️⃣"
	emojiRes := approvalTextParts(emojiCmd, defaultApprovalTextLimits())
	if emojiRes.HasUndrawn {
		t.Fatalf("expected emoji sequence %q not to flag undrawn runes, segs=%+v", emojiCmd, emojiRes.Head)
	}

	// Standalone U+200D or U+FE0F outside an emoji/keycap sequence must be named.
	stray := "ls a\u200Db c\uFE0Fd"
	strayRes := approvalTextParts(stray, defaultApprovalTextLimits())
	if !strayRes.HasUndrawn || len(strayRes.Head) < 3 {
		t.Fatalf("expected stray U+200D / U+FE0F to be flagged, got %+v", strayRes.Head)
	}
}

func TestApprovalTextMiddleCutRuneBoundaries(t *testing.T) {
	// Include multi-byte UTF-8 runes and named tokens across cut boundaries.
	prefix := strings.Repeat("界", 30)
	middle := strings.Repeat("a", 80) + "\u202E" + strings.Repeat("b", 80)
	suffix := "tail-\x1b-end"
	lim := approvalTextLimits{
		MaxLength:     80,
		MaxNamedRuns:  10,
		TailLength:    20,
		TailNamedRuns: 3,
	}
	res := approvalTextParts(prefix+middle+suffix, lim)
	if res.OmittedRunes <= 0 {
		t.Fatalf("expected middle omission for oversized text, got %+v", res)
	}
	var headText, tailText strings.Builder
	for _, seg := range res.Head {
		headText.WriteString(seg.Text)
	}
	var tailHasEsc bool
	for _, seg := range res.Tail {
		tailText.WriteString(seg.Text)
		if seg.Named && seg.Text == `\e` {
			tailHasEsc = true
		}
	}
	if !strings.HasPrefix(headText.String(), "界界界") {
		t.Fatalf("expected multi-byte head preserved cleanly, got %q", headText.String())
	}
	if !tailHasEsc || !strings.HasSuffix(tailText.String(), "-end") {
		t.Fatalf("expected tail named token and suffix preserved, got %q", tailText.String())
	}
}

func TestApprovalTextRenderCommandAndMiddleOmissionUI(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	a.setTestAgentService(h.svc)
	proj, _, err := h.svc.AddProject("Approval-Proj", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Approval Card", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.applyAgentIndex(snap)
	tt := newTester(t, a)
	tt.SetSize(1100, 760)
	tt.SetDark(true)
	a.bindActivePaneToSession(sess.ID)

	sv := a.agent.ensureSessionView(sess.ID)
	sv.hydration.hydrated = true
	sv.items = []*agentRenderItem{{ID: "u1", TurnID: "t1", Kind: "user", Completed: true, Status: "completed", Text: "Run build"}}
	sv.pendingRequests = []agentproto.PendingRequest{{
		ID:        "req-cmd-hidden",
		SessionID: sess.ID,
		TurnID:    "t1",
		Kind:      agentproto.PendingRequestCommandExecution,
		Command:   "printf 'ok\r\u202E' && echo 👨‍👩‍👧‍👦",
		Cwd:       h.repoDir,
	}}
	sv.contentSeq++
	tt.Frame()
	tt.Advance(240 * time.Millisecond)
	tt.Frame()

	texts := strings.Join(tt.Texts(), "\n")
	if !strings.Contains(texts, `\r`) || !strings.Contains(texts, "U+202E") {
		t.Fatalf("expected named undrawn tokens in rendered command box, texts=%q", texts)
	}

	if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
		_ = os.MkdirAll(dir, 0o755)
		if f, err := os.Create(filepath.Join(dir, "approval-text-dark.png")); err == nil {
			_ = png.Encode(f, tt.Image())
			_ = f.Close()
		}
		tt.SetDark(false)
		tt.Frame()
		if f, err := os.Create(filepath.Join(dir, "approval-text-light.png")); err == nil {
			_ = png.Encode(f, tt.Image())
			_ = f.Close()
		}
	}
}
