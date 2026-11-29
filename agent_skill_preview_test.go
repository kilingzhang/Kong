package main

import (
	chat "kong/internal/ui/chat"
	"image/png"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/testpreview"
	"kong/internal/ui/kit"
)

// newSkillPreviewHarness prepares a draft composer whose project exposes one
// "review" skill backed by a real SKILL.md, the shape the $ trigger lists.
func newSkillPreviewHarness(t *testing.T) (*app, *testpreview.Tester, string) {
	t.Helper()
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	a.setTestAgentService(h.svc)
	a.chatCtrl().State.ProviderStat.DaemonLoaded = true
	a.chatCtrl().State.ProviderStat.Daemon = agentproto.DaemonStatus{
		Running:   true,
		CodexPath: "/usr/local/bin/codex",
		Models: []agentproto.ModelOption{
			{Model: "gpt-5.4", DisplayName: "GPT-5.4", IsDefault: true, DefaultReasoningEffort: "medium", SupportedEfforts: []string{"low", "medium", "high"}},
		},
	}
	proj, snap, err := h.svc.AddProject("Skills", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	skillDir := filepath.Join(h.repoDir, "skills", "review")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatal(err)
	}
	skillPath := filepath.Join(skillDir, "SKILL.md")
	if err := os.WriteFile(skillPath, []byte("# Review\n\nReview the current changes and report correctness issues.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().State.StatCaches.SkillsByProject[proj.ID] = []agentproto.SkillMeta{{
		Name:        "review",
		Description: "Review the current changes and report correctness issues before they ship.",
		Path:        skillPath,
		Enabled:     true,
	}}
	a.chatCtrl().ApplyAgentIndex(snap)
	tt := newTester(t, a)
	tt.Frame()
	return a, tt, skillPath
}

// focusDraftWithSkill types "$review" into the draft composer, then dismisses
// the skill popup so the token stays as plain text, as a user editing a draft
// would see it. The returned caret sits right after the token.
func focusDraftWithSkill(t *testing.T, a *app, tt *testpreview.Tester) (ui.Rect, bool) {
	t.Helper()
	tx := a.msg()
	click(t, tt, tx.AgentComposerPlaceholder())
	tt.Type("$review")
	tt.Frame()
	if !tt.HasText(tx.AgentSkillHeader()) {
		t.Fatalf("expected $ popup listing the skill, texts=%v", tt.Texts())
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	return tt.TextCaret()
}

func TestComposerSkillTokenScan(t *testing.T) {
	skills := []agentproto.SkillMeta{
		{Name: "review", Description: "Review changes", Path: "/tmp/review/SKILL.md", Enabled: true},
		{Name: "off", Description: "Disabled", Path: "/tmp/off/SKILL.md", Enabled: false},
	}
	draft := "Run $review, check foo$review and $off and $missing. Then $Review."
	tokens := agentchat.ScanSkillTokens(draft, skills)
	if len(tokens) != 2 {
		t.Fatalf("expected only the enabled skill's word-start tokens, got %+v", tokens)
	}
	runes := []rune(draft)
	for _, tok := range tokens {
		if got := string(runes[tok.Start:tok.End]); got != "$review" && got != "$Review" {
			t.Fatalf("unexpected token text %q", got)
		}
		if tok.Name != "review" {
			t.Fatalf("expected the canonical skill name, got %q", tok.Name)
		}
	}
	if got := agentchat.ScanSkillTokens("$review.", skills); len(got) != 1 || got[0].End != 7 {
		t.Fatalf("expected the sentence period to end the token, got %+v", got)
	}
}

func TestArtideckExtensionSkillPopupAndInlineTokenRecognition(t *testing.T) {
	// 1. In artifacts_only mode, only artifacts + interface-craft exist (no literal "artideck" skill).
	artifactsOnlySkills := []agentproto.SkillMeta{
		{
			Name:             "artifacts",
			Description:      "Use when seeing decides faster than reading — or when they paste an Artideck Cloud link.",
			ShortDescription: "Use when seeing decides faster than reading — UI directions or mockups to choose between...",
			Path:             "/tmp/extensions/artideck/current/skills/artifacts/SKILL.md",
			Scope:            "extension:artideck",
			Enabled:          true,
		},
		{
			Name:             "interface-craft",
			Description:      "Use when a visible product interface needs design judgment.",
			ShortDescription: "Use when a visible product interface needs design judgment.",
			Path:             "/tmp/extensions/artideck/current/skills/interface-craft/SKILL.md",
			Scope:            "extension:artideck",
			Enabled:          true,
		},
	}

	// "$artideck", "$artideck:interface-craft", and "$artideck帮我画图" (adjacent CJK without space) must all resolve!
	tokens := agentchat.ScanSkillTokens("请用 $artideck 和 $artideck:interface-craft 以及 $artideck帮我画图", artifactsOnlySkills)
	if len(tokens) != 3 {
		t.Fatalf("expected 3 recognized Artideck tokens, got %+v", tokens)
	}
	if tokens[0].Name != "artifacts" || tokens[1].Name != "interface-craft" || tokens[2].Name != "artifacts" {
		t.Fatalf("unexpected resolved token names: %+v", tokens)
	}
	merged := chat.AgentMergeTypedSkills("$artideck 帮我做个架构图", artifactsOnlySkills, nil)
	if len(merged) != 1 || merged[0].Name != "artifacts" || merged[0].Path != "/tmp/extensions/artideck/current/skills/artifacts/SKILL.md" {
		t.Fatalf("expected agentMergeTypedSkills to attach artifacts skill for $artideck, got %+v", merged)
	}

	// 2. Verify composer $artideck popup lists both Artideck skills with "artideck" badge and selects primary skill on Enter.
	a, tt, _ := newSkillPreviewHarness(t)
	blkID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID
	blk := a.wsCtrl().EnsureLayout().Blocks[blkID]
	proj, _ := a.chatCtrl().AgentPaneProject(blk)
	a.chatCtrl().State.StatCaches.SkillsByProject[proj.ID] = artifactsOnlySkills
	pv := a.chatCtrl().State.EnsurePaneView(blkID)

	click(t, tt, a.msg().AgentComposerPlaceholder())
	tt.Type("$artideck")
	tt.Frame()
	if !tt.HasText("artifacts") || !tt.HasText("interface-craft") || !tt.HasText("artideck") {
		t.Fatalf("expected $artideck popup to list artifacts & interface-craft with artideck badge, texts=%v", tt.Texts())
	}
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if len(pv.SelectedSkills) != 1 || pv.SelectedSkills[0].Name != "artifacts" {
		t.Fatalf("expected Enter on $artideck to select primary Artideck skill 'artifacts', got %+v", pv.SelectedSkills)
	}
}

func TestComposerSkillTokenHoverCardAndInstructions(t *testing.T) {
	a, tt, skillPath := newSkillPreviewHarness(t)
	blkID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID
	pv := a.chatCtrl().State.EnsurePaneView(blkID)

	caret, ok := focusDraftWithSkill(t, a, tt)
	if !ok {
		t.Fatal("expected the caret after the $review token")
	}
	if pv.Draft != "$review" {
		t.Fatalf("expected the token to stay in the draft, got %q", pv.Draft)
	}
	if pv.SkillCard.Open {
		t.Fatal("expected no skill card before the pointer rests on the token")
	}

	// Rest the pointer on the token; the card opens after the hover delay.
	tt.Move(10, 10)
	tt.Frame()
	tt.Move(caret.X-4, caret.Y+caret.H/2)
	tt.Frame()
	tt.Advance(chat.AgentSkillCardDelay + 60*time.Millisecond)
	tt.Frame()
	if !pv.SkillCard.Open {
		t.Fatalf("expected hovering $review to open its card, hover=%q", pv.SkillCard.HoverKey)
	}
	if !tt.HasText("Review the current changes and report correctness issues before they ship.") {
		t.Fatalf("expected the skill description in the card, texts=%v", tt.Texts())
	}
	if !tt.HasText(a.msg().AgentSkillPreviewViewInstructions()) {
		t.Fatalf("expected the %q action, texts=%v", a.msg().AgentSkillPreviewViewInstructions(), tt.Texts())
	}
	saveSkillCardSnapshot(t, tt, "codex_skill_card_hover_light")

	// Moving away closes the card, as a hover card does.
	tt.Move(10, 10)
	tt.Frame()
	tt.Advance(chat.AgentSkillCardCloseDelay + 60*time.Millisecond)
	tt.Frame()
	if pv.SkillCard.Open {
		t.Fatal("expected the card to close after the pointer leaves the token")
	}

	// Hover again and open the skill's instructions from the card action.
	tt.Move(caret.X-4, caret.Y+caret.H/2)
	tt.Frame()
	tt.Advance(chat.AgentSkillCardDelay + 60*time.Millisecond)
	tt.Frame()
	if !pv.SkillCard.Open {
		t.Fatal("expected the card to reopen on hover")
	}
	viewLabel := a.msg().AgentSkillPreviewViewInstructions()
	viewRect, ok := tt.Find(viewLabel)
	if !ok {
		t.Fatalf("expected %q in the card, texts=%v", viewLabel, tt.Texts())
	}
	tt.ClickAt(viewRect.X+viewRect.W/2, viewRect.Y+viewRect.H/2)
	tt.Frame()
	if pv.SkillCard.Open {
		t.Fatal("expected the card to close after View instructions")
	}
	previewBlk := findTiledBlockByKind(a.wsCtrl().EnsureLayout(), a.wsCtrl().EnsureLayout().ActiveWindow(), blockKindFilePreview)
	if previewBlk == nil || previewBlk.FilePath != skillPath {
		t.Fatalf("expected the skill's SKILL.md in the file preview, blk=%+v", previewBlk)
	}
	if snap, ok := a.explorer().PreviewSnapshot(previewBlk.ID); !ok || snap.Path != skillPath {
		t.Fatalf("expected the preview pane loaded %q, got %+v (ok=%v)", skillPath, snap, ok)
	}
}

func TestComposerSkillTokenHoverOnLaterLine(t *testing.T) {
	a, tt, _ := newSkillPreviewHarness(t)
	blkID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID
	pv := a.chatCtrl().State.EnsurePaneView(blkID)

	click(t, tt, a.msg().AgentComposerPlaceholder())
	pv.Draft = "First line\nUse $review"
	tt.Frame()
	tt.Key(0, ui.KeyEnd)
	tt.Key(0, ui.KeyDown)
	tt.Key(0, ui.KeyEnd)
	tt.Frame()
	// The caret after the token opens the $ popup; dismiss it to hover the
	// token as existing text.
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	caret, ok := tt.TextCaret()
	if !ok {
		t.Fatal("expected a caret on the second line")
	}
	tt.Move(caret.X-4, caret.Y+caret.H/2)
	tt.Frame()
	tt.Advance(chat.AgentSkillCardDelay + 60*time.Millisecond)
	tt.Frame()
	if !pv.SkillCard.Open || pv.SkillCard.Start != len([]rune("First line\nUse ")) {
		t.Fatalf("expected the card on the second-line token, card=%+v", pv.SkillCard)
	}
	saveSkillCardSnapshot(t, tt, "codex_skill_card_hover_second_line")
}

func TestComposerSkillTokenClickPinsCard(t *testing.T) {
	a, tt, _ := newSkillPreviewHarness(t)
	blkID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID
	pv := a.chatCtrl().State.EnsurePaneView(blkID)

	caret, ok := focusDraftWithSkill(t, a, tt)
	if !ok {
		t.Fatal("expected the caret after the $review token")
	}
	tt.ClickAt(caret.X-30, caret.Y+caret.H/2)
	tt.Frame()
	if !pv.SkillCard.Open || !pv.SkillCard.Pinned {
		t.Fatalf("expected clicking $review to pin its card, open=%v pinned=%v", pv.SkillCard.Open, pv.SkillCard.Pinned)
	}
	if !tt.HasText(a.msg().AgentSkillPreviewViewInstructions()) {
		t.Fatalf("expected the card action after clicking the token, texts=%v", tt.Texts())
	}
	if pv.TriggerUI.ComposerTriggerKind != "" {
		t.Fatalf("expected no $ trigger from the click that pins the card, kind=%q", pv.TriggerUI.ComposerTriggerKind)
	}

	// A pinned card survives the pointer leaving it.
	tt.Move(10, 10)
	tt.Frame()
	tt.Advance(chat.AgentSkillCardCloseDelay + 60*time.Millisecond)
	tt.Frame()
	if !pv.SkillCard.Open || !pv.SkillCard.Pinned {
		t.Fatal("expected the pinned card to stay open after the pointer leaves")
	}

	// A second click on the token closes it again.
	tt.Advance(800 * time.Millisecond)
	tt.ClickAt(caret.X-4, caret.Y+caret.H/2)
	tt.Frame()
	if pv.SkillCard.Open {
		t.Fatal("expected a second click on the token to close the pinned card")
	}

	// Escape closes it without touching the draft.
	tt.Advance(800 * time.Millisecond)
	tt.ClickAt(caret.X-4, caret.Y+caret.H/2)
	tt.Frame()
	if !pv.SkillCard.Open || !pv.SkillCard.Pinned {
		t.Fatal("expected clicking the token to pin the card again")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if pv.SkillCard.Open {
		t.Fatal("expected Escape to close the pinned card")
	}
	if pv.Draft != "$review" {
		t.Fatalf("expected Escape to leave the draft alone, got %q", pv.Draft)
	}
}

func TestComposerSkillTokenCardLocalized(t *testing.T) {
	a, tt, _ := newSkillPreviewHarness(t)
	blkID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID
	pv := a.chatCtrl().State.EnsurePaneView(blkID)

	caret, ok := focusDraftWithSkill(t, a, tt)
	if !ok {
		t.Fatal("expected the caret after the $review token")
	}
	a.prefs.Interface.Language = "zh-Hans"
	tt.Move(caret.X-4, caret.Y+caret.H/2)
	tt.Frame()
	tt.Advance(chat.AgentSkillCardDelay + 60*time.Millisecond)
	tt.Frame()
	if !pv.SkillCard.Open {
		t.Fatal("expected the card to open in Chinese")
	}
	if !tt.HasText("查看说明") {
		t.Fatalf("expected the localized action, texts=%v", tt.Texts())
	}
	saveSkillCardSnapshot(t, tt, "codex_skill_card_hover_zh")

	a.prefs.Interface.Language = "en"
	tt.SetDark(true)
	tt.Move(10, 10)
	tt.Frame()
	tt.Move(caret.X-4, caret.Y+caret.H/2)
	tt.Frame()
	tt.Advance(chat.AgentSkillCardDelay + 60*time.Millisecond)
	tt.Frame()
	saveSkillCardSnapshot(t, tt, "codex_skill_card_hover_dark")
}

func saveSkillCardSnapshot(t *testing.T, tt *testpreview.Tester, name string) {
	t.Helper()
	dir := os.Getenv("KONG_RENDER_DIR")
	if dir == "" {
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(filepath.Join(dir, name+".png"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	tt.Frame()
	if err := png.Encode(f, tt.Image()); err != nil {
		t.Fatal(err)
	}
}
