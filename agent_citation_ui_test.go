package main

import (
	chat "kong/internal/ui/chat"
	"kong/internal/ui/workspace"
	"kong/internal/citation"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
)

func TestAssistantCitationStandalone(t *testing.T) {
	marker := citation.Serialize(assistantCitationTestValue())
	standalone := "Before\n" + marker + "\nAfter"
	matches := citation.Collect(standalone)
	if len(matches) != 1 || !chat.AssistantCitationStandalone(standalone, matches[0]) {
		t.Fatalf("standalone citation not recognized: %#v", matches)
	}
	inline := "Before " + marker + " after"
	matches = citation.Collect(inline)
	if len(matches) != 1 || chat.AssistantCitationStandalone(inline, matches[0]) {
		t.Fatalf("inline citation recognized as standalone: %#v", matches)
	}
}

func TestAssistantCitationByteRangeToRune(t *testing.T) {
	text := "日本語" + citation.Serialize(assistantCitationTestValue())
	start := len("日本語")
	end := len(text)
	runeStart, runeEnd := chat.AssistantCitationByteRangeToRune(text, start, end)
	if runeStart != 3 || runeEnd != citation.RuneLen(text) {
		t.Fatalf("rune range: %d..%d", runeStart, runeEnd)
	}
}

func TestAssistantCitationCardSpans(t *testing.T) {
	p := kit.Colors(false)
	tones := agentTones{Secondary: p.Muted}
	whole := chat.AssistantCitationCardSpans(citation.Citation{Text: "全体\nの回答"}, p, tones)
	if len(whole) != 1 || whole[0].Text != "全体 の回答" || whole[0].Background != (ui.Color{}) {
		t.Fatalf("whole response preview: %#v", whole)
	}
	partial := chat.AssistantCitationCardSpans(citation.Citation{Prefix: "前文", Text: "引用", Suffix: "，后文"}, p, tones)
	if len(partial) != 3 || partial[0].Text != "…前文" || partial[1].Text != "引用" || partial[2].Text != "，后文…" {
		t.Fatalf("excerpt and context spans: %#v", partial)
	}
	if partial[0].Background != (ui.Color{}) || partial[1].Background != p.Accent.Alpha(0.13) || partial[2].Background != (ui.Color{}) {
		t.Fatalf("only the excerpt should use the theme accent: %#v", partial)
	}
}

func TestFormatPanelSelectionCitation(t *testing.T) {
	got := chat.FormatPanelSelectionCitation(chat.ChatSelectionContext{
		Text: "return nil",
		Source: kit.TextSelectionSource{
			Kind:      "file",
			FilePath:  "/repo/internal/foo.go",
			StartLine: 12,
			EndLine:   14,
		},
	}, "/repo")
	want := "internal/foo.go:12-14\n```go\nreturn nil\n```\n"
	if got != want {
		t.Fatalf("formatPanelSelectionCitation(file) = %q, want %q", got, want)
	}

	prGot := chat.FormatPanelSelectionCitation(chat.ChatSelectionContext{
		Text:   "Fix race condition\nin cache loader",
		Source: kit.TextSelectionSource{Kind: "pr"},
	}, "/repo")
	wantPR := "> Fix race condition\n> in cache loader\n"
	if prGot != wantPR {
		t.Fatalf("formatPanelSelectionCitation(pr) = %q, want %q", prGot, wantPR)
	}
}

func TestRightPanelSelectionToolbarCiteAndTranslate(t *testing.T) {
	a := newApp()
	a.prefs.Translation.Enabled = true
	a.prefs.Translation.TargetLang = "zh-Hans"

	wl := a.wsCtrl().EnsureLayout()
	chatBlk := wl.CreateBlock(blockKindAgentChat)
	chatBlk.SessionID = "sess-rp-sel"
	rpBlk := wl.CreateBlock(blockKindRightPanel)
	rpBlk.OwnerChatBlockID = chatBlk.ID
	rpBlk.OwnerSessionID = chatBlk.SessionID
	subBlk := a.wsCtrl().RegisterRightPanelSubBlock(rpBlk.ID, blockKindFilePreview, chatBlk)

	tmpDir := t.TempDir()
	codePath := filepath.Join(tmpDir, "demo.go")
	codeText := "package demo\n\nfunc hello() string {\n\treturn \"world\"\n}\n"
	if err := os.WriteFile(codePath, []byte(codeText), 0o644); err != nil {
		t.Fatal(err)
	}
	a.explorer().OpenPreviewTarget(subBlk.ID, kit.FilePreviewTarget{Path: codePath}, tmpDir)

	rp := a.wsCtrl().EnsureRightPanelPane(rpBlk.ID)
	rp.Surfaces = []*rightPanelSurface{{
		ID:         "surf-code",
		Kind:       workspace.RPKindFile,
		Title:      "demo.go",
		SubBlockID: subBlk.ID,
		FilePath:   codePath,
	}}
	rp.ActiveSurfaceID = "surf-code"

	tt := ui.NewTester(func(c *ui.Context) {
		tTheme := c.Theme()
		p := kit.Colors(tTheme.Dark)
		a.wsCtrl().RenderRightPanelBlock(c, rpBlk, workspace.RightPanelBlockOpts{Theme: tTheme, Pal: p, Met: kit.Metrics(false), ContentPaneW: 900})
	}, 900, 560)

	tt.Frame()
	tt.Frame()

	// Select line 3 ("func hello() string {") inside the read-only code editor via keyboard navigation.
	selectLine3 := func() {
		tt.ClickAt(450, 180)
		tt.Key(ui.Super, ui.KeyUp)
		tt.Key(0, ui.KeyDown)
		tt.Key(0, ui.KeyDown)
		tt.Key(0, ui.KeyHome)
		tt.Key(ui.Shift, ui.KeyEnd)
		tt.Frame()
		tt.Frame()
	}
	selectLine3()

	tx := a.msg()
	citeBtn, ok := tt.AccessByRole(ui.RoleButton, tx.AgentCiteSelection())
	if !ok {
		t.Fatalf("expected Cite button %q in right-panel code editor selection toolbar", tx.AgentCiteSelection())
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, tx.ChatTransActionTranslate()); !ok {
		t.Fatalf("expected Translate button %q in right-panel code editor selection toolbar", tx.ChatTransActionTranslate())
	}

	// Click Cite and verify formatted file+line citation lands in owner chat draft and clears selection.
	_ = citeBtn
	tt.Click(tx.AgentCiteSelection())
	tt.Frame()

	pv := a.chatCtrl().State.EnsurePaneView(chatBlk.ID)
	if !strings.Contains(pv.Draft, "demo.go:3") || !strings.Contains(pv.Draft, "func hello() string") {
		t.Fatalf("expected cited code with file:line in owner chat draft, got %q", pv.Draft)
	}
	if st := a.chatCtrl().PanelSelections[rpBlk.ID]; st != nil && st.Text != "" {
		t.Fatalf("expected editor selection cleared after citing, got %+v", st)
	}

	// Re-select and switch active surface key; selection state should clear cleanly.
	selectLine3()
	if st := a.chatCtrl().PanelSelections[rpBlk.ID]; st == nil || !strings.Contains(st.Text, "func hello() string") {
		t.Fatalf("expected active panel selection after re-select, got %+v", st)
	}
	rp.Surfaces = append(rp.Surfaces, &rightPanelSurface{
		ID:    "surf-pr",
		Kind:  rpKindPR,
		Title: "PR #1",
	})
	rp.ActiveSurfaceID = "surf-pr"
	tt.Frame()
	if st := a.chatCtrl().PanelSelections[rpBlk.ID]; st != nil && st.Text != "" {
		t.Fatalf("expected panel selection cleared after switching right-panel tab, got %q", st.Text)
	}
}

func TestAgentRelPathShortensHomePathsOutsideProject(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		t.Skip("home directory unavailable")
	}
	projectRoot := filepath.Join(home, "Kong")
	outside := filepath.Join(home, "Library", "Application Support", "Kong", "server.sock")

	got := kit.RelPath(projectRoot, outside)
	if got != "~/Library/Application Support/Kong/server.sock" {
		t.Fatalf("agentRelPath outside project = %q, want home-abbreviated path", got)
	}
	if strings.Contains(got, home) {
		t.Fatalf("agentRelPath leaked the full home path: %q", got)
	}
	if inside := kit.RelPath(projectRoot, filepath.Join(projectRoot, "main.go")); inside != "main.go" {
		t.Fatalf("agentRelPath inside project = %q, want %q", inside, "main.go")
	}
}
