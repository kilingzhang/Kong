package chat

import (
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	citpkg "kong/internal/citation"
	"kong/internal/client/gateway"
	markdownui "kong/internal/ui/chat/markdown"
	translationui "kong/internal/ui/chat/translation"
	voiceui "kong/internal/ui/chat/voice"
	"kong/internal/ui/kit"
	"kong/locales"
)

func TestAgentScanInlineMentionTokens(t *testing.T) {
	root := t.TempDir()
	docDir := filepath.Join(root, "docs", "specs")
	if err := os.MkdirAll(docDir, 0o755); err != nil {
		t.Fatal(err)
	}
	specPath := filepath.Join(docDir, "remote-attached-workspaces.md")
	if err := os.WriteFile(specPath, []byte("# Spec\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mainPath := filepath.Join(root, "main.go")
	if err := os.WriteFile(mainPath, []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	exists := func(p string) bool {
		_, err := os.Stat(p)
		return err == nil
	}

	toks := agentScanInlineMentionTokens(
		"/goal 彻底实现 @docs/specs/remote-attached-workspaces.md",
		root,
		nil,
		exists,
	)
	if len(toks) != 1 || toks[0].Mention.Path != filepath.Clean(specPath) {
		t.Fatalf("expected spec token, got %+v", toks)
	}
	runes := []rune("/goal 彻底实现 @docs/specs/remote-attached-workspaces.md")
	if got := string(runes[toks[0].Start:toks[0].End]); got != "@docs/specs/remote-attached-workspaces.md" {
		t.Fatalf("token slice = %q", got)
	}

	if emailToks := agentScanInlineMentionTokens("mail user@main.go today", root, nil, exists); len(emailToks) != 0 {
		t.Fatalf("expected email-like token to be ignored, got %+v", emailToks)
	}

	cjkToks := agentScanInlineMentionTokens("请看@main.go:1-1，以及@unknown.go", root, nil, exists)
	if len(cjkToks) != 1 {
		t.Fatalf("expected 1 line-suffixed file token, got %+v", cjkToks)
	}
	cjkRunes := []rune("请看@main.go:1-1，以及@unknown.go")
	if got := string(cjkRunes[cjkToks[0].Start:cjkToks[0].End]); got != "@main.go:1-1" {
		t.Fatalf("cjk token slice = %q", got)
	}
}

type userBubbleMDHost struct {
	markdownui.Host
}

func (h *userBubbleMDHost) NormalizeServerID(s string) string {
	if s == "" {
		return gateway.LocalServerID
	}
	return s
}
func (h *userBubbleMDHost) CanOpenInLocalHostShell(string) bool            { return false }
func (h *userBubbleMDHost) Messages(*ui.Context) locales.Messages          { return locales.In("zh-Hans") }
func (h *userBubbleMDHost) Msg() locales.Messages                          { return locales.In("zh-Hans") }
func (h *userBubbleMDHost) Language() string                               { return "zh-Hans" }
func (h *userBubbleMDHost) ThemePalette(_ bool, p kit.Palette) kit.Palette { return p }
func (h *userBubbleMDHost) ChatTones(t *ui.Theme, p kit.Palette) markdownui.Tones {
	at := kit.AgentChatTones(0, t, p)
	surf := kit.AgentSurfaces(0, t, p)
	return markdownui.Tones{
		Secondary: at.Secondary, Tertiary: at.Tertiary,
		CardBg: at.CardBg, CardBorder: at.CardBorder,
		PopoverBg: surf.PopoverBg, PopoverBorder: surf.PopoverBorder,
	}
}

type userBubbleTestHost struct {
	*backgroundRunningTestHost
	trans      *translationui.Controller
	md         *markdownui.Controller
	layout     *kit.WorkspaceLayout
	openedFile kit.FilePreviewTarget
	openedCnt  int
}

func (h *userBubbleTestHost) ContentFontSize() float32                 { return 14 }
func (h *userBubbleTestHost) ProseLineHeight() float32                 { return 1.62 }
func (h *userBubbleTestHost) MonoFontFamily() string                   { return "" }
func (h *userBubbleTestHost) UIFontFamily() string                     { return "" }
func (h *userBubbleTestHost) BlockWorkspaceServerIDByID(string) string { return gateway.LocalServerID }
func (h *userBubbleTestHost) Translation() *translationui.Controller   { return h.trans }
func (h *userBubbleTestHost) Markdown() *markdownui.Controller         { return h.md }
func (h *userBubbleTestHost) Voice() *voiceui.Controller               { return nil }
func (h *userBubbleTestHost) Material() int                            { return 0 }
func (h *userBubbleTestHost) AgentMotionDisabled(*ui.Context) bool     { return true }
func (h *userBubbleTestHost) ServerConnected() bool                    { return false }
func (h *userBubbleTestHost) NewMarkdownImageLoader([]string, string, bool, bool) func(string) (ui.ImageSource, error) {
	return nil
}
func (h *userBubbleTestHost) EngineInstalledStatusForServer(string, string) (bool, bool) {
	return true, true
}
func (h *userBubbleTestHost) ClaudeSlashCommandsForServer(string) []string      { return nil }
func (h *userBubbleTestHost) AntigravitySlashCommandsForServer(string) []string { return nil }
func (h *userBubbleTestHost) Tx(*ui.Context) locales.Messages                   { return locales.In("zh-Hans") }
func (h *userBubbleTestHost) EngineDisplayLabel(_ locales.Messages, engine string) string {
	if engine == "" {
		return "Codex"
	}
	return engine
}
func (h *userBubbleTestHost) EnsureLayout() *kit.WorkspaceLayout { return h.layout }
func (h *userBubbleTestHost) ThemePalette(_ bool, p kit.Palette) kit.Palette {
	return p
}
func (h *userBubbleTestHost) AgentChatTones(t *ui.Theme, p kit.Palette) kit.AgentTones {
	return kit.AgentChatTones(0, t, p)
}
func (h *userBubbleTestHost) AgentSurfaces(t *ui.Theme, p kit.Palette) kit.AgentSurfaceSpec {
	return kit.AgentSurfaces(0, t, p)
}
func (h *userBubbleTestHost) AgentUserBubbleMaxWidth(paneW float32) float32 {
	return kit.AgentUserBubbleMaxWidth(760, paneW)
}
func (h *userBubbleTestHost) OpenFilePreviewFromBlock(_ string, _ string, target kit.FilePreviewTarget) {
	h.openedFile = target
	h.openedCnt++
}

func TestAgentUserMessageBubbleInlineCommandAndMentionRender(t *testing.T) {
	root := t.TempDir()
	specDir := filepath.Join(root, "docs", "specs")
	if err := os.MkdirAll(specDir, 0o755); err != nil {
		t.Fatal(err)
	}
	specPath := filepath.Join(specDir, "remote-attached-workspaces.md")
	if err := os.WriteFile(specPath, []byte("# Remote Attached Workspaces\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	legacyPath := filepath.Join(root, "README.md")
	if err := os.WriteFile(legacyPath, []byte("# README\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	fake := newFakeChatHost()
	ctrl, _ := newTestChatController(fake)
	blk := &kit.UIBlock{ID: "blk-user-bubble", Kind: kit.BlockKindAgentChat, ProjectID: "proj-1", SessionID: "sess-1"}
	ctrl.State.Index.Projects = []agentproto.Project{{ID: "proj-1", Name: "Kong", RootPath: root}}
	ctrl.State.Index.Sessions = []agentproto.Session{{ID: "sess-1", ProjectID: "proj-1", Status: "idle"}}
	host := &userBubbleTestHost{
		backgroundRunningTestHost: &backgroundRunningTestHost{fakeChatHost: fake},
		trans:                     &translationui.Controller{},
		md:                        markdownui.New(&userBubbleMDHost{}),
		layout:                    &kit.WorkspaceLayout{Blocks: map[string]*kit.UIBlock{blk.ID: blk}},
	}
	ctrl.Host = host

	pv := ctrl.State.EnsurePaneView(blk.ID)
	sv := ctrl.State.EnsureSessionView(blk.SessionID)
	tx := locales.In("zh-Hans")

	inlineItem := &AgentRenderItem{
		ID:     "u-inline",
		TurnID: "t-1",
		Kind:   "user",
		Text:   "/goal 彻底实现 @docs/specs/remote-attached-workspaces.md",
		Mentions: []agentproto.MentionInput{
			{Name: "docs/specs/remote-attached-workspaces.md", Path: specPath},
			{Name: "README.md", Path: legacyPath},
		},
	}

	view := func(c *ui.Context) {
		tTheme := c.Theme()
		p := kit.Colors(tTheme.Dark)
		tones := kit.AgentChatTones(0, tTheme, p)
		ui.Column(c.Key("user-bubble-harness")).Fill().Padding(24).Gap(16).Background(p.Canvas).AlignItems(ui.End).Children(func() {
			ctrl.renderAgentUserBubbleBox(c, agentUserBubbleBoxArgs{
				Tones: tones, P: p, Tx: tx, Sv: sv, Pv: pv,
				BlockID: blk.ID, ProjectRoot: root, Item: inlineItem, PaneW: 720,
			})
		})
	}

	tt := ui.NewTesterWith(view, 760, 220, ui.TesterOptions{
		Preferences: ui.Preferences{ReduceMotion: true},
	})
	tt.SetScale(2)
	tt.Frame()

	// The inline mention must render once inside prose and unreferenced metadata mentions must not show above the text.
	mentionCount := 0
	for _, txt := range tt.Texts() {
		if txt == "@docs/specs/remote-attached-workspaces.md" {
			mentionCount++
		}
	}
	if mentionCount != 1 {
		t.Fatalf("expected inline mention chip once without duplicate top chip, got %d; texts=%v", mentionCount, tt.Texts())
	}
	if tt.HasText("@README.md") {
		t.Fatalf("unexpected legacy top mention chip @README.md; texts=%v", tt.Texts())
	}

	// Verify /goal renders with accent tint inside the inline chip, and @mention renders as a chip.
	if r, ok := tt.Find("/goal"); !ok || r.W <= 0 {
		t.Fatalf("missing /goal inline text; texts=%v", tt.Texts())
	}
	mentionRect, ok := tt.Find("@docs/specs/remote-attached-workspaces.md")
	if !ok || mentionRect.W <= 0 {
		t.Fatalf("missing inline mention rect; texts=%v", tt.Texts())
	}
	// Click the inline @mention chip and verify file preview opens.
	tt.ClickAt(mentionRect.X+mentionRect.W*0.5, mentionRect.Y+mentionRect.H*0.5)
	tt.Frame()
	if host.openedCnt != 1 || filepath.Clean(host.openedFile.Path) != filepath.Clean(specPath) {
		t.Fatalf("expected click on inline mention to open %q, got cnt=%d target=%+v", specPath, host.openedCnt, host.openedFile)
	}

	if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
		_ = os.MkdirAll(dir, 0o755)
		saveTestPNG := func(name string) {
			f, err := os.Create(filepath.Join(dir, name))
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			if err := png.Encode(f, tt.Image()); err != nil {
				t.Fatal(err)
			}
		}
		saveTestPNG("user-bubble-inline-chips-light.png")
		tt.SetDark(true)
		tt.Frame()
		saveTestPNG("user-bubble-inline-chips-dark.png")
	}
}

func TestAgentUserMessageAllChipStylesGallery(t *testing.T) {
	root := t.TempDir()
	specDir := filepath.Join(root, "docs", "specs")
	if err := os.MkdirAll(specDir, 0o755); err != nil {
		t.Fatal(err)
	}
	specPath := filepath.Join(specDir, "remote-attached-workspaces.md")
	if err := os.WriteFile(specPath, []byte("# Remote Attached Workspaces\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	readmePath := filepath.Join(root, "README.md")
	if err := os.WriteFile(readmePath, []byte("# README\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	logPath := filepath.Join(root, "trace.log")
	if err := os.WriteFile(logPath, []byte("ok\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	audioPath := filepath.Join(root, "voice-note.m4a")
	if err := os.WriteFile(audioPath, []byte("fake-m4a"), 0o644); err != nil {
		t.Fatal(err)
	}
	skillPath := filepath.Join(root, ".agents", "skills", "plain-language", "SKILL.md")

	fake := newFakeChatHost()
	ctrl, _ := newTestChatController(fake)
	blk := &kit.UIBlock{ID: "blk-gallery", Kind: kit.BlockKindAgentChat, ProjectID: "proj-1", SessionID: "sess-1"}
	ctrl.State.Index.Projects = []agentproto.Project{{ID: "proj-1", Name: "Kong", RootPath: root}}
	ctrl.State.Index.Sessions = []agentproto.Session{{
		ID: "sess-1", ProjectID: "proj-1", Status: "idle",
		UserSelection: agentproto.ExecutionProfile{Driver: agentproto.EngineCodex},
	}}
	skills := []agentproto.SkillMeta{
		{Name: "plain-language", Path: skillPath, Description: "Plain language hygiene", Enabled: true},
		{Name: "review", Path: filepath.Join(root, ".agents", "skills", "review", "SKILL.md"), Enabled: true},
	}
	ctrl.State.StatCaches.SkillsByProject["proj-1"] = skills
	ctrl.State.StatCaches.SkillsByProject["proj-1\x00"+agentproto.EngineCodex] = skills
	host := &userBubbleTestHost{
		backgroundRunningTestHost: &backgroundRunningTestHost{fakeChatHost: fake},
		trans:                     &translationui.Controller{},
		md:                        markdownui.New(&userBubbleMDHost{}),
		layout:                    &kit.WorkspaceLayout{Blocks: map[string]*kit.UIBlock{blk.ID: blk}},
	}
	ctrl.Host = host
	pv := ctrl.State.EnsurePaneView(blk.ID)
	sv := ctrl.State.EnsureSessionView(blk.SessionID)
	tx := locales.In("zh-Hans")

	fileCit := citpkg.Serialize(citpkg.Citation{
		Version:   citpkg.Version,
		Path:      specPath,
		StartLine: 10,
		EndLine:   24,
	})
	quoteCit := citpkg.Serialize(citpkg.Citation{
		Version:       citpkg.Version,
		EnvironmentID: gateway.LocalServerID,
		ThreadID:      "sess-1",
		MessageID:     "m-1",
		Text:          "Keep chips consistent across composer and user bubble",
		Start:         0,
		End:           52,
	})

	traceCit := citpkg.Serialize(citpkg.Citation{
		Version:   citpkg.Version,
		Path:      logPath,
		MediaKind: agentproto.MediaKindFile,
		Name:      "trace.log",
	})
	voiceCit := citpkg.Serialize(citpkg.Citation{
		Version:    citpkg.Version,
		Path:       audioPath,
		MediaKind:  agentproto.MediaKindLocalAudio,
		Name:       "voice-note.m4a",
		DurationMs: 12000,
	})

	items := []*AgentRenderItem{
		{
			ID:     "g-inline",
			TurnID: "t-1",
			Kind:   "user",
			Text:   "/goal 使用 $plain-language 彻底实现 @docs/specs/remote-attached-workspaces.md",
			Skills: []agentproto.SkillInput{{Name: "plain-language", Path: skillPath}},
			Mentions: []agentproto.MentionInput{
				{Name: "docs/specs/remote-attached-workspaces.md", Path: specPath},
			},
		},
		{
			ID:     "g-citation",
			TurnID: "t-2",
			Kind:   "user",
			Text:   "/hive 参考 " + fileCit + " 与\n" + quoteCit + "\n处理 @docs/specs/remote-attached-workspaces.md",
			Mentions: []agentproto.MentionInput{
				{Name: "docs/specs/remote-attached-workspaces.md", Path: specPath},
			},
		},
		{
			ID:     "g-steer-inline",
			TurnID: "t-3",
			Kind:   "user",
			Phase:  "steer",
			Text:   "补充排查 " + traceCit + " 与 " + voiceCit + " 里的 $review @README.md",
			Skills: []agentproto.SkillInput{{Name: "review", Path: filepath.Join(root, ".agents", "skills", "review", "SKILL.md")}},
			Mentions: []agentproto.MentionInput{
				{Name: "README.md", Path: readmePath},
			},
			Media: []agentproto.MediaInput{
				{Kind: agentproto.MediaKindFile, Name: "trace.log", Path: logPath},
				{Kind: agentproto.MediaKindLocalAudio, Name: "voice-note.m4a", Path: audioPath, DurationMs: 12000},
			},
		},
	}

	view := func(c *ui.Context) {
		tTheme := c.Theme()
		p := kit.Colors(tTheme.Dark)
		tones := kit.AgentChatTones(0, tTheme, p)
		ui.Column(c.Key("user-bubble-gallery")).Fill().Padding(24).Gap(14).Background(p.Canvas).AlignItems(ui.End).Children(func() {
			for _, it := range items {
				ctrl.renderAgentUserBubbleBox(c, agentUserBubbleBoxArgs{
					Tones: tones, P: p, Tx: tx, Sv: sv, Pv: pv,
					BlockID: blk.ID, ProjectRoot: root, Item: it, PaneW: 720,
				})
			}
		})
	}

	tt := ui.NewTesterWith(view, 760, 560, ui.TesterOptions{
		Preferences: ui.Preferences{ReduceMotion: true},
	})
	tt.SetScale(2)
	tt.Frame()

	for _, want := range []string{
		"/goal",
		"$plain-language",
		"@docs/specs/remote-attached-workspaces.md",
		"/hive",
		"remote-attached-workspaces.md:10-24",
		tx.AgentSteeredBadge(),
		"$review",
		"@README.md",
		"trace.log",
		tx.AgentVoiceNoteLabel(),
	} {
		if !tt.HasText(want) {
			t.Fatalf("missing expected chip text %q; texts=%v", want, tt.Texts())
		}
	}

	if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
		_ = os.MkdirAll(dir, 0o755)
		savePNG := func(name string) {
			f, err := os.Create(filepath.Join(dir, name))
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			if err := png.Encode(f, tt.Image()); err != nil {
				t.Fatal(err)
			}
		}
		savePNG("user-bubble-all-chips-light.png")
		tt.SetDark(true)
		tt.Frame()
		savePNG("user-bubble-all-chips-dark.png")
	}
}

func TestAgentAttachMediaInsertsInlineCitationsAndExtractsStructuredMedia(t *testing.T) {
	fake := newFakeChatHost()
	ctrl, _ := newTestChatController(fake)
	root := t.TempDir()
	imgPath := filepath.Join(root, "shot.png")
	vidPath := filepath.Join(root, "demo.mp4")
	audPath := filepath.Join(root, "voice.wav")
	logPath := filepath.Join(root, "trace.log")

	blk := &kit.UIBlock{ID: "blk-inline-media", Kind: kit.BlockKindAgentChat, ProjectID: "proj-1"}
	ctrl.Host = &userBubbleTestHost{
		backgroundRunningTestHost: &backgroundRunningTestHost{fakeChatHost: fake},
		layout:                    &kit.WorkspaceLayout{Blocks: map[string]*kit.UIBlock{blk.ID: blk}},
	}
	ctrl.State.Index.Projects = []agentproto.Project{{ID: "proj-1", Name: "Kong", RootPath: root}}
	pv := ctrl.State.EnsurePaneView(blk.ID)
	pv.Draft = "Look at  vs end"
	pv.TriggerUI.ComposerSelTracked = true
	pv.TriggerUI.ComposerSelStart = len([]rune("Look at "))
	pv.TriggerUI.ComposerSelEnd = len([]rune("Look at "))

	ctrl.AgentAttachFiles(blk.ID, imgPath, vidPath, audPath, logPath)
	// Duplicate image attach should be ignored because it is already inline.
	ctrl.AgentAttachFiles(blk.ID, imgPath)

	if len(pv.Media) != 0 || len(pv.Attachments) != 0 {
		t.Fatalf("expected inline attach to keep top pv.Media/Attachments empty, got media=%+v atts=%v", pv.Media, pv.Attachments)
	}
	if !strings.HasPrefix(pv.Draft, "Look at ") || !strings.HasSuffix(pv.Draft, "vs end") {
		t.Fatalf("expected insertion at caret preserving surrounding text, got %q", pv.Draft)
	}

	media, atts := AgentCombinePromptAndExplicitMedia(pv.Draft, pv.Media, pv.Attachments)
	wantKinds := []string{
		agentproto.MediaKindLocalImage,
		agentproto.MediaKindLocalVideo,
		agentproto.MediaKindLocalAudio,
		agentproto.MediaKindFile,
	}
	wantPaths := []string{imgPath, vidPath, audPath, logPath}
	if len(media) != len(wantKinds) || len(atts) != len(wantPaths) {
		t.Fatalf("unexpected extracted media/atts: media=%+v atts=%v", media, atts)
	}
	for i := range wantKinds {
		if media[i].Kind != wantKinds[i] || media[i].Path != wantPaths[i] {
			t.Fatalf("media[%d] = %+v, want kind=%q path=%q", i, media[i], wantKinds[i], wantPaths[i])
		}
		if atts[i] != wantPaths[i] {
			t.Fatalf("atts[%d] = %q, want %q", i, atts[i], wantPaths[i])
		}
	}

	// Restoring a failed turn that kept inline citations must not duplicate top tray chips.
	var restored PaneView
	RestoreAgentFailedDraft(&restored, pv.Draft, atts, media, nil, nil)
	if len(restored.Media) != 0 || len(restored.Attachments) != 0 {
		t.Fatalf("expected restored inline draft not to populate top chips, got media=%+v atts=%v", restored.Media, restored.Attachments)
	}
}

func TestAgentUserMessageInlineMediaCitationCardsGallery(t *testing.T) {
	root := t.TempDir()
	imgPath := filepath.Join(root, "shot.png")
	vidPath := filepath.Join(root, "demo.mp4")
	audPath := filepath.Join(root, "voice-note.m4a")
	logPath := filepath.Join(root, "trace.log")

	fake := newFakeChatHost()
	ctrl, _ := newTestChatController(fake)
	blk := &kit.UIBlock{ID: "blk-inline-gallery", Kind: kit.BlockKindAgentChat, ProjectID: "proj-1", SessionID: "sess-inline"}
	ctrl.State.Index.Projects = []agentproto.Project{{ID: "proj-1", Name: "Kong", RootPath: root}}
	host := &userBubbleTestHost{
		backgroundRunningTestHost: &backgroundRunningTestHost{fakeChatHost: fake},
		trans:                     &translationui.Controller{},
		md:                        markdownui.New(&userBubbleMDHost{}),
		layout:                    &kit.WorkspaceLayout{Blocks: map[string]*kit.UIBlock{blk.ID: blk}},
	}
	ctrl.Host = host
	sv := ctrl.State.EnsureSessionView(blk.SessionID)
	pv := ctrl.State.EnsurePaneView(blk.ID)
	tx := locales.In("en")

	ctrl.AgentAttachFiles(blk.ID, imgPath, vidPath, audPath, logPath)
	cits := citpkg.Collect(pv.Draft)
	if len(cits) != 4 {
		t.Fatalf("expected 4 attached inline citations, got %d", len(cits))
	}
	composedText := "Compare " + citpkg.Serialize(cits[0].Citation) + " and " + citpkg.Serialize(cits[1].Citation) +
		" beside " + citpkg.Serialize(cits[2].Citation) + " and " + citpkg.Serialize(cits[3].Citation)
	extractedMedia, extractedAtts := AgentCombinePromptAndExplicitMedia(composedText, nil, nil)

	item := &AgentRenderItem{
		ID:          "u-inline-media",
		TurnID:      "t-inline",
		Kind:        "user",
		Text:        composedText,
		Media:       extractedMedia,
		Attachments: extractedAtts,
	}

	// Verify inline media are excluded from top attachment trays.
	topMedia := ctrl.agentUserMediaWithoutMentionFiles(ctrl.AgentMessageLocation(blk.ID, root), item, extractedMedia)
	if len(topMedia) != 0 {
		t.Fatalf("expected zero top-tray media items when all are inline citations, got %+v", topMedia)
	}

	view := func(c *ui.Context) {
		tTheme := c.Theme()
		p := kit.Colors(tTheme.Dark)
		tones := kit.AgentChatTones(0, tTheme, p)
		ui.Column(c.Key("user-inline-media-gallery")).Fill().Padding(24).Gap(12).Background(p.Canvas).AlignItems(ui.End).Children(func() {
			ctrl.renderAgentUserBubbleBox(c, agentUserBubbleBoxArgs{
				Tones: tones, P: p, Tx: tx, Sv: sv, Pv: pv,
				BlockID: blk.ID, ProjectRoot: root, Item: item, PaneW: 720,
			})
		})
	}

	tt := ui.NewTesterWith(view, 760, 400, ui.TesterOptions{
		Preferences: ui.Preferences{ReduceMotion: true},
	})
	tt.SetScale(2)
	tt.Frame()

	for _, want := range []string{"Compare", "shot.png", "and", "demo.mp4", "beside", tx.AgentVoiceNoteLabel(), "trace.log"} {
		if !tt.HasText(want) {
			t.Fatalf("missing expected inline text/card %q; texts=%v", want, tt.Texts())
		}
	}
	// The picture stands above the words, which keep a mark for it. The mark and
	// demo.mp4 live on the same horizontal band as surrounding prose.
	compareRect, ok1 := tt.Find("Compare")
	var shotRect ui.Rect
	ok2, above := false, false
	for _, info := range tt.AccessAll() {
		if info.Name == "shot.png" && info.Role == ui.RoleLink {
			shotRect, ok2 = info.Bounds, true
		}
		if info.Name == "shot.png" && info.Role == ui.RoleButton && info.Bounds.Y+info.Bounds.H <= compareRect.Y {
			above = true
		}
	}
	if !above {
		t.Fatalf("shot.png does not stand above the words; access=%v", tt.AccessAll())
	}
	demoRect, ok3 := tt.Find("demo.mp4")
	if !ok1 || !ok2 || !ok3 {
		t.Fatalf("missing bounds compare=%v shot=%v demo=%v", ok1, ok2, ok3)
	}
	if shotRect.Y-compareRect.Y > 12 || demoRect.Y-shotRect.Y > 12 {
		t.Fatalf("expected inline flow on first line, got compare=%+v shot=%+v demo=%+v", compareRect, shotRect, demoRect)
	}

	if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
		_ = os.MkdirAll(dir, 0o755)
		savePNG := func(name string) {
			f, err := os.Create(filepath.Join(dir, name))
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			if err := png.Encode(f, tt.Image()); err != nil {
				t.Fatal(err)
			}
		}
		savePNG("user-bubble-inline-media-light.png")
		tt.SetDark(true)
		tt.Frame()
		savePNG("user-bubble-inline-media-dark.png")
	}
}

func TestAgentUserCitationCardsFitNarrowBubble(t *testing.T) {
	root := t.TempDir()
	const longName = "paste-179689961256458000.png"
	comment := "This rendered result must stay inside the bubble and must not reach the action buttons."
	fileCitation := citpkg.Citation{
		Version:   citpkg.Version,
		Path:      filepath.Join(root, longName),
		MediaKind: agentproto.MediaKindLocalImage,
		Name:      longName,
		Comment:   &comment,
	}
	quote := strings.Repeat("An earlier reply must wrap inside the narrow bubble. ", 4)
	quoteComment := "A quoted reply with a comment must not extend past the bubble."
	quoteCitation := citpkg.Citation{
		Version:       citpkg.Version,
		EnvironmentID: "local",
		ThreadID:      "thread-narrow",
		MessageID:     "message-narrow",
		Text:          quote,
		Comment:       &quoteComment,
		Start:         0,
		End:           citpkg.RuneLen(quote),
	}
	sessionRef := AgentSessionReference{
		Title:     "A very long referenced session title that should ellipsize inside the chip",
		SessionID: "sess-narrow-reference",
		AgentType: "codex",
		ServerID:  "local",
	}

	fake := newFakeChatHost()
	ctrl, _ := newTestChatController(fake)
	blk := &kit.UIBlock{ID: "blk-narrow-citation", Kind: kit.BlockKindAgentChat, ProjectID: "proj-1", SessionID: "sess-narrow"}
	ctrl.State.Index.Projects = []agentproto.Project{{ID: "proj-1", Name: "Kong", RootPath: root}}
	ctrl.Host = &userBubbleTestHost{
		backgroundRunningTestHost: &backgroundRunningTestHost{fakeChatHost: fake},
		trans:                     &translationui.Controller{},
		md:                        markdownui.New(&userBubbleMDHost{}),
		layout:                    &kit.WorkspaceLayout{Blocks: map[string]*kit.UIBlock{blk.ID: blk}},
	}
	sv := ctrl.State.EnsureSessionView(blk.SessionID)
	pv := ctrl.State.EnsurePaneView(blk.ID)
	tx := locales.In("zh-Hans")
	fileItem := &AgentRenderItem{
		ID:     "u-narrow-file-citation",
		TurnID: "t-narrow-file",
		Kind:   "user",
		Text:   citpkg.Serialize(fileCitation),
	}
	quoteItem := &AgentRenderItem{
		ID:     "u-narrow-quote-citation",
		TurnID: "t-narrow-quote",
		Kind:   "user",
		Text:   citpkg.Serialize(quoteCitation),
	}
	mixedItem := &AgentRenderItem{
		ID:     "u-narrow-mixed-citation",
		TurnID: "t-narrow-mixed",
		Kind:   "user",
		Text: "Compare this file " + citpkg.Serialize(fileCitation) + " with this quote " +
			citpkg.Serialize(quoteCitation) + " and this session " + sessionRef.PromptText() + " before continuing.",
	}

	const windowW float32 = 400
	const padding float32 = 16
	view := func(c *ui.Context) {
		tTheme := c.Theme()
		p := kit.Colors(tTheme.Dark)
		tones := kit.AgentChatTones(0, tTheme, p)
		ui.Column(c.Key("narrow-citation-gallery")).Fill().Padding(padding).Gap(12).
			Background(p.Canvas).AlignItems(ui.End).Children(func() {
			ctrl.renderAgentUserBubbleBox(c, agentUserBubbleBoxArgs{
				Tones: tones, P: p, Tx: tx, Sv: sv, Pv: pv,
				BlockID: blk.ID, ProjectRoot: root, Item: fileItem, PaneW: windowW,
			})
			ctrl.renderAgentUserBubbleBox(c, agentUserBubbleBoxArgs{
				Tones: tones, P: p, Tx: tx, Sv: sv, Pv: pv,
				BlockID: blk.ID, ProjectRoot: root, Item: quoteItem, PaneW: windowW,
			})
			ctrl.renderAgentUserBubbleBox(c, agentUserBubbleBoxArgs{
				Tones: tones, P: p, Tx: tx, Sv: sv, Pv: pv,
				BlockID: blk.ID, ProjectRoot: root, Item: mixedItem, PaneW: windowW,
			})
		})
	}

	tt := ui.NewTesterWith(view, 400, 960, ui.TesterOptions{
		Preferences: ui.Preferences{ReduceMotion: true},
	})
	tt.SetScale(2)
	tt.Frame()

	var links []ui.AccessInfo
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleLink && info.Bounds.W > 0 {
			links = append(links, info)
		}
	}
	if len(links) < 4 {
		t.Fatalf("expected file, quote, and session references to render, got %d links; access=%v", len(links), tt.AccessAll())
	}
	rightEdge := windowW - padding
	for _, link := range links {
		if got := link.Bounds.X + link.Bounds.W; got > rightEdge+0.5 {
			t.Fatalf("citation card %q ends at %.1f, past the %0.f-wide bubble edge %.1f: %+v",
				link.Name, got, windowW, rightEdge, link.Bounds)
		}
	}

	if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
		_ = os.MkdirAll(dir, 0o755)
		f, err := os.Create(filepath.Join(dir, "user-file-citation-narrow.png"))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, tt.Image()); err != nil {
			t.Fatal(err)
		}
	}
}

func TestAgentUserMessageInlineSkillFallbackWhenCatalogColdOrAgentsPrefixed(t *testing.T) {
	root := t.TempDir()
	skillPath := filepath.Join(root, ".agents", "skills", "lang-refactor", "SKILL.md")

	fake := newFakeChatHost()
	ctrl, _ := newTestChatController(fake)
	ctrl.gwMgr = nil
	blk := &kit.UIBlock{ID: "blk-cold-skill", Kind: kit.BlockKindAgentChat, ProjectID: "proj-cold", SessionID: "sess-cold"}
	ctrl.State.Index.Projects = []agentproto.Project{{ID: "proj-cold", Name: "Kong", RootPath: root}}
	ctrl.State.Index.Sessions = []agentproto.Session{{
		ID: "sess-cold", ProjectID: "proj-cold", Status: "idle",
		UserSelection: agentproto.ExecutionProfile{Driver: agentproto.EngineClaude},
	}}
	// Leave SkillsByProject empty to simulate cold mobile/remote state.
	host := &userBubbleTestHost{
		backgroundRunningTestHost: &backgroundRunningTestHost{fakeChatHost: fake},
		trans:                     &translationui.Controller{},
		md:                        markdownui.New(&userBubbleMDHost{}),
		layout:                    &kit.WorkspaceLayout{Blocks: map[string]*kit.UIBlock{blk.ID: blk}},
	}
	ctrl.Host = host
	pv := ctrl.State.EnsurePaneView(blk.ID)
	sv := ctrl.State.EnsureSessionView(blk.SessionID)
	tx := locales.In("zh-Hans")

	coldItem := &AgentRenderItem{
		ID:     "u-cold-skill",
		TurnID: "t-1",
		Kind:   "user",
		Text:   "$lang-refactor",
		Skills: []agentproto.SkillInput{{Name: "lang-refactor", Path: skillPath}},
	}
	prefixedItem := &AgentRenderItem{
		ID:     "u-prefixed-skill",
		TurnID: "t-2",
		Kind:   "user",
		Text:   "$lang-refactor check",
		Skills: []agentproto.SkillInput{{Name: "agents-skills:lang-refactor", Path: skillPath}},
	}

	view := func(c *ui.Context) {
		tTheme := c.Theme()
		p := kit.Colors(tTheme.Dark)
		tones := kit.AgentChatTones(0, tTheme, p)
		ui.Column(c.Key("cold-skill-gallery")).Fill().Padding(24).Gap(12).Background(p.Canvas).AlignItems(ui.End).Children(func() {
			ctrl.renderAgentUserBubbleBox(c, agentUserBubbleBoxArgs{
				Tones: tones, P: p, Tx: tx, Sv: sv, Pv: pv,
				BlockID: blk.ID, ProjectRoot: root, Item: coldItem, PaneW: 420,
			})
			ctrl.renderAgentUserBubbleBox(c, agentUserBubbleBoxArgs{
				Tones: tones, P: p, Tx: tx, Sv: sv, Pv: pv,
				BlockID: blk.ID, ProjectRoot: root, Item: prefixedItem, PaneW: 420,
			})
		})
	}

	tt := ui.NewTesterWith(view, 460, 220, ui.TesterOptions{
		Preferences: ui.Preferences{ReduceMotion: true},
	})
	tt.SetScale(2)
	tt.Frame()

	// Both bubbles expose $lang-refactor as inline chips (no top pill),
	// and clicking the inline chip in each bubble opens the skill file preview.
	var skillRects []ui.AccessInfo
	for _, info := range tt.AccessAll() {
		if info.Name == "$lang-refactor" && info.Bounds.W > 0 && info.Bounds.W < 105 {
			skillRects = append(skillRects, info)
		}
	}
	if len(skillRects) != 2 {
		t.Fatalf("expected 2 inline $lang-refactor chips, got %d; access=%v", len(skillRects), tt.AccessAll())
	}
	for i, rect := range skillRects {
		tt.ClickAt(rect.Bounds.X+rect.Bounds.W/2, rect.Bounds.Y+rect.Bounds.H/2)
		tt.Frame()
		if host.openedCnt != i+1 || filepath.Clean(host.openedFile.Path) != filepath.Clean(skillPath) {
			t.Fatalf("bubble %d: expected click on cold inline skill to open %q, got cnt=%d target=%+v", i, skillPath, host.openedCnt, host.openedFile)
		}
	}

	// Verify /agents-skills:lang-refactor leading command also resolves when catalog is cold.
	cmd := ctrl.agentUserMessageLeadingCommand(blk.ID, pv, "/agents-skills:lang-refactor check this", prefixedItem.Skills...)
	if cmd != "/agents-skills:lang-refactor" {
		t.Fatalf("leading command = %q, want /agents-skills:lang-refactor", cmd)
	}

	// Verify composer trigger detection stays suppressed when caret sits inside a citation payload containing @ or $.
	citWithAt := citpkg.Serialize(citpkg.Citation{
		Version:   citpkg.Version,
		Path:      filepath.Join(root, "@folder", "shot.png"),
		MediaKind: agentproto.MediaKindLocalImage,
		Name:      "shot.png",
	})
	draft := "Look " + citWithAt + " next"
	atOffset := strings.Index(draft, "@folder") + 4
	runeAt := len([]rune(draft[:atOffset]))
	if trig := detectAgentComposerTrigger(draft, runeAt, runeAt); trig.Kind != "" {
		t.Fatalf("expected trigger inside citation path suppressed, got %+v", trig)
	}
}

func TestAgentOpenMediaSourceUsesLocalServerForClientLocalFile(t *testing.T) {
	fake := newFakeChatHost()
	ctrl, _ := newTestChatController(fake)
	host := &userBubbleTestHost{
		backgroundRunningTestHost: &backgroundRunningTestHost{fakeChatHost: fake},
		trans:                     &translationui.Controller{},
		md:                        markdownui.New(&userBubbleMDHost{}),
	}
	ctrl.Host = host

	stateDir := t.TempDir()
	ctrl.State.StateDir = stateDir
	localVoice := filepath.Join(stateDir, "voice", "clip.wav")
	remoteFile := "/Users/dev/Kong/testdata/demo.mp4"

	ctrl.AgentOpenMediaSource(UserMessageLocation{BlockID: "blk-1", ServerID: "dev"}, agentproto.MediaInput{
		Kind: agentproto.MediaKindLocalAudio,
		Path: localVoice,
	})
	if host.openedCnt != 1 || host.openedFile.ServerID != gateway.LocalServerID || host.openedFile.Path != localVoice {
		t.Fatalf("client-local file opened on %q (%q), want %q", host.openedFile.ServerID, host.openedFile.Path, gateway.LocalServerID)
	}

	ctrl.AgentOpenMediaSource(UserMessageLocation{BlockID: "blk-1", ServerID: "dev"}, agentproto.MediaInput{
		Kind: agentproto.MediaKindLocalVideo,
		Path: remoteFile,
	})
	if host.openedCnt != 2 || host.openedFile.ServerID != "dev" || host.openedFile.Path != remoteFile {
		t.Fatalf("remote file opened on %q (%q), want dev", host.openedFile.ServerID, host.openedFile.Path)
	}
}
