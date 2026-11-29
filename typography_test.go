package main

import (
	chat "kong/internal/ui/chat"
	"image/png"
	"kong/internal/agentproto"
	"kong/internal/client/prefs"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/testpreview"
	"kong/internal/ui/kit"
	shellui "kong/internal/ui/shell"
)

func saveTypographyRenderArtifact(t *testing.T, tt *testpreview.Tester, name string) {
	t.Helper()
	dir := os.Getenv("KONG_RENDER_DIR")
	if dir == "" {
		return
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	f, err := os.Create(filepath.Join(dir, name+".png"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, tt.Image()); err != nil {
		t.Fatal(err)
	}
}

func TestTypographyDefaultsNormalizationAndPersistence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "Kong", "preferences.json")
	t.Setenv("KONG_PREFERENCES_PATH", path)

	gw := newFakeGateway("host:typo-roundtrip")
	a := newApp()
	if err := a.loadPreferences(); err != nil {
		t.Fatal(err)
	}
	a.setTestGateway(gw)
	f := a.prefs.Interface
	if f.FontFamily != "" || f.MonoFontFamily != "" || f.FontSize != 14 || f.LineHeight != kit.DefaultProseLineHeight || f.UIScale != 100 || f.ContentMaxWidth != 840 {
		t.Fatalf("unexpected default typography prefs: %+v", f)
	}
	if a.hasCustomTypography() {
		t.Fatal("fresh app should not report custom typography")
	}

	// Normalization clamps out-of-range inputs, rounds step values, and migrates legacy contentWidth.
	f.FontFamily = "  PingFang SC  "
	f.MonoFontFamily = "  JetBrains Mono  "
	f.FontSize = 6
	f.LineHeight = 0.5
	f.UIScale = 50
	f.ContentMaxWidth = 500
	f.Normalize()
	if f.FontFamily != "PingFang SC" || f.MonoFontFamily != "JetBrains Mono" {
		t.Fatalf("font families not trimmed: %+v", f)
	}
	if f.FontSize != 12 || f.LineHeight != 1.2 || f.UIScale != 80 || f.ContentMaxWidth != 640 {
		t.Fatalf("lower-bound normalization failed: %+v", f)
	}

	f.FontSize = 40
	f.LineHeight = 3.5
	f.UIScale = 112
	f.ContentMaxWidth = 833
	f.Normalize()
	if f.FontSize != 20 || f.LineHeight != 2.0 || f.UIScale != 110 || f.ContentMaxWidth != 840 {
		t.Fatalf("step normalization failed: %+v", f)
	}

	f.ContentMaxWidth = 1600
	f.Normalize()
	if f.ContentMaxWidth != 1400 {
		t.Fatalf("upper-bound ContentMaxWidth normalization failed: %+v", f)
	}

	legacy := prefs.InterfacePreferences{ContentWidth: "Wide"}
	legacy.Normalize()
	if legacy.ContentMaxWidth != 1040 || legacy.ContentWidth != "" {
		t.Fatalf("legacy ContentWidth migration failed: %+v", legacy)
	}

	// Persist custom settings via server MeshProfile and reload in a fresh stateless instance.
	a.prefs.Interface.FontFamily = "Hiragino Sans GB"
	a.prefs.Interface.MonoFontFamily = "Menlo"
	a.prefs.Interface.FontSize = 17
	a.prefs.Interface.LineHeight = 1.75
	a.prefs.Interface.UIScale = 125
	a.prefs.Interface.ContentMaxWidth = 1040
	a.preferencesChanged()
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("stateless client must not write preferences.json: err=%v", err)
	}

	b := newApp()
	if err := b.loadPreferences(); err != nil {
		t.Fatal(err)
	}
	b.setTestGateway(gw)
	got := b.prefs.Interface
	if got.FontFamily != "Hiragino Sans GB" || got.MonoFontFamily != "Menlo" ||
		got.FontSize != 17 || got.LineHeight != 1.75 || got.UIScale != 125 || got.ContentMaxWidth != 1040 {
		t.Fatalf("persisted typography prefs not restored: %+v", got)
	}
	if !b.hasCustomTypography() {
		t.Fatal("restored app should report custom typography")
	}

	b.resetTypography()
	if b.hasCustomTypography() || b.prefs.Interface.FontSize != 14 || b.prefs.Interface.UIScale != 100 || b.prefs.Interface.FontFamily != "" || b.prefs.Interface.ContentMaxWidth != 840 {
		t.Fatalf("resetTypography did not restore defaults: %+v", b.prefs.Interface)
	}
}

func TestTypographySettingsUIAndSubpageFlow(t *testing.T) {
	path := filepath.Join(t.TempDir(), "Kong", "preferences.json")
	t.Setenv("KONG_PREFERENCES_PATH", path)

	a := newApp()
	if err := a.loadPreferences(); err != nil {
		t.Fatal(err)
	}
	a.prefs.Interface.Language = "en"
	tt := testpreview.NewTester(t, a.settingsView, 900, 1400)

	// Bilingual search checks before navigating.
	click(t, tt, "Search Settings")
	tt.Type("字体")
	tt.Frame()
	if _, ok := tt.AccessByRole(ui.RoleTab, "Appearance"); !ok {
		t.Fatal("Chinese search keyword '字体' did not match Appearance in English UI")
	}
	if _, ok := tt.AccessByRole(ui.RoleTab, "General"); ok {
		t.Fatal("Chinese search keyword '字体' unexpectedly matched General")
	}
	tt.Key(ui.Super, ui.KeyA)
	tt.Type("排版")
	tt.Frame()
	if _, ok := tt.AccessByRole(ui.RoleTab, "Appearance"); !ok {
		t.Fatal("Chinese search keyword '排版' did not match Appearance")
	}
	if _, ok := tt.AccessByRole(ui.RoleTab, "Plugins & Tools"); ok {
		t.Fatal("Chinese search keyword '排版' unexpectedly matched Plugins & Tools")
	}
	tt.Key(ui.Super, ui.KeyA)
	tt.Type("typography")
	tt.Frame()
	if _, ok := tt.AccessByRole(ui.RoleTab, "Appearance"); !ok {
		t.Fatal("English search keyword 'typography' did not match Appearance")
	}
	if _, ok := tt.AccessByRole(ui.RoleTab, "Plugins & Tools"); ok {
		t.Fatal("English search keyword 'typography' unexpectedly matched Plugins & Tools")
	}
	tt.Key(ui.Super, ui.KeyA)
	tt.Key(0, ui.KeyBackspace)
	tt.Frame()

	click(t, tt, "Appearance")
	tt.Frame()
	if !tt.HasText("Text size") {
		t.Fatalf("expected Text size on Appearance main page, texts=%v", tt.Texts())
	}
	saveTypographyRenderArtifact(t, tt, "typography-interface-en")

	// Expand Appearance -> Advanced to access Interface scale, fonts, line height, and reset.
	a.settings.NavigateSubpage("appearance_advanced")
	tt.Frame()
	tt.Scroll(560, 400, 0, 800)
	tt.Frame()
	if !tt.HasText("Interface scale") || !tt.HasText("Interface font") || !tt.HasText("Monospace font") {
		t.Fatalf("Appearance -> Advanced missing typography controls: texts=%v", tt.Texts())
	}
	saveTypographyRenderArtifact(t, tt, "typography-subpage-en")

	// Switch UI font to PingFang SC, then Custom…
	selectLanguageOption(t, tt, "Interface font", "PingFang SC")
	if a.prefs.Interface.FontFamily != "PingFang SC" {
		t.Fatalf("expected PingFang SC, got %q", a.prefs.Interface.FontFamily)
	}
	selectLanguageOption(t, tt, "Interface font", "Custom…")
	if a.prefs.Interface.FontFamily == "" || !tt.HasText("Custom interface font") {
		t.Fatalf("selecting Custom interface font did not show custom field: font=%q", a.prefs.Interface.FontFamily)
	}
	tt.Scroll(560, 400, 0, 400)
	tt.Frame()
	fieldInfo, ok := tt.AccessByRole(ui.RoleTextField, "Custom interface font")
	if !ok {
		t.Fatal("missing Custom interface font text field")
	}
	tt.ClickAt(fieldInfo.Bounds.X+fieldInfo.Bounds.W/2, fieldInfo.Bounds.Y+fieldInfo.Bounds.H/2)
	tt.Key(ui.Super, ui.KeyA)
	tt.Type("Hiragino Sans GB")
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if a.prefs.Interface.FontFamily != "Hiragino Sans GB" {
		t.Fatalf("custom interface font input did not commit: got %q (bounds=%+v)", a.prefs.Interface.FontFamily, fieldInfo.Bounds)
	}

	// Switch Monospace font to JetBrains Mono, then Custom…
	selectLanguageOption(t, tt, "Monospace font", "JetBrains Mono")
	if a.prefs.Interface.MonoFontFamily != "JetBrains Mono" {
		t.Fatalf("expected JetBrains Mono, got %q", a.prefs.Interface.MonoFontFamily)
	}
	selectLanguageOption(t, tt, "Monospace font", "Custom…")
	if a.prefs.Interface.MonoFontFamily == "" || !tt.HasText("Custom monospace font") {
		t.Fatalf("selecting Custom monospace font did not show custom field: font=%q", a.prefs.Interface.MonoFontFamily)
	}

	// Live switch to zh-Hans + Dark mode and verify localized strings + reset button.
	a.setLanguage("zh-Hans")
	a.prefs.Interface.Scheme = 2
	tt.SetDark(true)
	tt.Frame()
	if !tt.HasText("界面字体") || !tt.HasText("代码与等宽字体") || !tt.HasText("恢复默认") {
		t.Fatalf("live Chinese translation missing on Appearance -> Advanced typography: texts=%v", tt.Texts())
	}
	saveTypographyRenderArtifact(t, tt, "typography-subpage-zh-dark")

	click(t, tt, "恢复默认")
	tt.Frame()
	if a.hasCustomTypography() || a.prefs.Interface.FontFamily != "" || a.prefs.Interface.MonoFontFamily != "" {
		t.Fatalf("恢复默认 did not reset typography: %+v", a.prefs.Interface)
	}
}

func TestTypographyPropagatesAcrossWindowsMarkdownComposerAndFilePreview(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)

	repoDir := t.TempDir()
	sampleFile := filepath.Join(repoDir, "sample.go")
	if err := os.WriteFile(sampleFile, []byte("package demo\n\nfunc hello() string {\n\treturn \"world\"\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	proj := agentproto.Project{ID: "proj-1", Name: "Kong", RootPath: repoDir}
	sess := agentproto.Session{ID: "sess-1", ProjectID: proj.ID, Title: "Typography Session", Status: "idle", CreatedAt: 1700000000, UpdatedAt: 1700000000}
	a.chatCtrl().ApplyAgentIndex(agentproto.IndexSnapshot{Projects: []agentproto.Project{proj}, Sessions: []agentproto.Session{sess}})

	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Items = []*chat.AgentRenderItem{
		{ID: "u1", TurnID: "t1", Kind: "user", Completed: true, Status: "completed", Text: "User prompt paragraph spanning multiple words for height and line spacing measurement."},
		{ID: "r1", TurnID: "t1", Kind: "thought", Completed: true, Status: "completed", DurationMs: 1200, ThoughtSummary: "Reviewing typography"},
		{ID: "cmd1", TurnID: "t1", Kind: "command", Completed: true, Status: "completed", DurationMs: 300, Command: "sed -n '1,4p' sample.go", Actions: []agentproto.CommandActionMeta{{Kind: "read", Path: sampleFile, Name: "sample.go"}}, Output: "1: package demo\n2: func hello() {}"},
		{ID: "a1", TurnID: "t1", Kind: "assistant", Phase: "final_answer", Completed: true, Status: "completed", DurationMs: 1500, Text: "Assistant response paragraph one.\n\nAssistant response paragraph two with `inlineCode` and a prose line long enough to wrap naturally in the pane.\n\n```go\nfunc scaled() {}\n```"},
	}
	sv.Disclosures.ExpandedThoughts["t1"] = true
	sv.Disclosures.ExpandedTools["cmd1"] = true
	sv.ContentSeq++

	var mainZoom float32
	var mainFont string
	tt := testpreview.NewTester(t, func(c *ui.Context) {
		a.view(c)
		mainZoom = c.Zoom()
		mainFont = c.Theme().Font
	}, 1100, 1100)
	tt.SetTitleBar(ui.TitleBar{Height: defaultTitleBarHeight, Left: 74, Bottom: 32})
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	tt.Frame()

	if mainZoom != 1.0 || mainFont != "" {
		t.Fatalf("unexpected default zoom/font: zoom=%v font=%q", mainZoom, mainFont)
	}

	userBase, ok := tt.Find("User prompt paragraph spanning multiple words for height and line spacing measurement.")
	if !ok {
		t.Fatal("missing user message text")
	}
	mdBase, ok := tt.Find("Assistant response paragraph one.")
	if !ok {
		t.Fatal("missing assistant markdown text")
	}
	mdPara2Base, ok := tt.Find("Assistant response paragraph two with inlineCode and a prose line long enough to wrap naturally in the pane.")
	if !ok {
		t.Fatal("missing second assistant paragraph")
	}
	traceInfo, ok := findAccessContaining(tt, "Read 1 file")
	if !ok {
		t.Fatal("missing trace header")
	}
	traceBase := traceInfo.Bounds

	// Open a File Preview split pane and verify preview loads cleanly.
	blkID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID
	a.explorer().OpenFilePreviewFromBlock(blkID, repoDir, kit.FilePreviewTarget{Path: sampleFile})
	tt.Frame()
	previewBlkID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID
	if snap, ok := a.explorer().PreviewSnapshot(previewBlkID); !ok || snap.Path != sampleFile {
		t.Fatalf("expected default FilePreview opened %q, got snap=%+v ok=%v", sampleFile, snap, ok)
	}
	a.wsCtrl().EnsureLayout().CloseBlock(previewBlkID)
	tt.Frame()

	// Verify UIScale 125% zoom and custom fonts/sizes in a normal 1100x760 window.
	tt.SetSize(1100, 760)
	a.prefs.Interface.FontFamily = "Hiragino Sans GB"
	a.prefs.Interface.MonoFontFamily = "Menlo"
	a.prefs.Interface.FontSize = 18
	a.prefs.Interface.LineHeight = 1.85
	a.prefs.Interface.UIScale = 100
	a.preferencesChanged()
	tt.SetSize(1100, 1100)
	tt.Frame()

	userLarge, ok := tt.Find("User prompt paragraph spanning multiple words for height and line spacing measurement.")
	if !ok {
		t.Fatal("missing scaled user message text")
	}
	mdLarge, ok := tt.Find("Assistant response paragraph one.")
	if !ok {
		t.Fatal("missing scaled assistant markdown text")
	}
	mdPara2Large, ok := tt.Find("Assistant response paragraph two with inlineCode and a prose line long enough to wrap naturally in the pane.")
	if !ok {
		t.Fatal("missing scaled second assistant paragraph")
	}
	traceInfoLarge, ok := findAccessContaining(tt, "Read 1 file")
	if !ok {
		t.Fatal("missing scaled trace header")
	}
	traceLarge := traceInfoLarge.Bounds

	if userLarge.H <= userBase.H {
		t.Fatalf("expected larger FontSize/LineHeight to grow user message height: base=%.1f large=%.1f", userBase.H, userLarge.H)
	}
	if mdLarge.H <= mdBase.H || mdPara2Large.H <= mdPara2Base.H {
		t.Fatalf("expected larger FontSize/LineHeight to grow assistant markdown height: p1 %.1f->%.1f p2 %.1f->%.1f", mdBase.H, mdLarge.H, mdPara2Base.H, mdPara2Large.H)
	}
	if traceLarge.H <= traceBase.H {
		t.Fatalf("expected larger scaledDocFont to grow trace header height: %.1f->%.1f", traceBase.H, traceLarge.H)
	}

	// Now apply UIScale=125 and verify c.Zoom() == 1.25 while trayPanelView remains 1.0.
	tt.SetSize(1100, 760)
	a.prefs.Interface.UIScale = 125
	a.preferencesChanged()
	tt.Frame()

	if math.Abs(float64(mainZoom-1.25)) > 0.001 {
		t.Fatalf("expected main window c.Zoom() == 1.25, got %v", mainZoom)
	}
	if mainFont != "Hiragino Sans GB" {
		t.Fatalf("expected Theme().Font == %q, got %q", "Hiragino Sans GB", mainFont)
	}

	// Verify Tray panel does not inherit main window zoom.
	var trayZoom float32
	trayTT := testpreview.NewTester(t, func(c *ui.Context) {
		a.shell().TrayPanelView(c)
		trayZoom = c.Zoom()
	}, 360, 460)
	trayTT.Frame()
	if trayZoom != 1.0 {
		t.Fatalf("trayPanelView must stay at Zoom == 1.0, got %v", trayZoom)
	}

	// Verify Markdown option builders pick up Font, CodeFont, FontSize, LineHeight.
	var checkedOpts bool
	checkTT := testpreview.NewTester(t, func(c *ui.Context) {
		tObj, pal, _ := a.applyTheme(c)
		tones := a.agentChatTones(tObj, pal)
		ct := a.agentCardColors(tObj, pal, tones)
		mdOpts := a.chatCtrl().AgentMarkdownOptions(c, tObj, nil, blkID, repoDir, a.tx(c), chat.AgentMarkdownChatStyle)
		traceOpts := a.chatCtrl().AgentTraceMarkdownOptions(c, chat.AgentMarkdownOptsArgs{T: tObj, P: pal, Tones: tones, BlockID: blkID, ProjectRoot: repoDir, Tx: a.tx(c)})
		cardOpts := a.chatCtrl().AgentCardMarkdownOptions(c, chat.AgentMarkdownOptsArgs{T: tObj, P: pal, Tones: tones, Ct: ct, BlockID: blkID, ProjectRoot: repoDir, Tx: a.tx(c)})
		a.shell().Updater.Phase = shellui.UpdatePhaseAvailable
		a.shell().Updater.ReleaseNotes = "Release notes"
		_, _, cardBg, _, _, _, _, _ := kit.SettingsSurfacesFor(tObj)
		a.shell().RenderUpdatesSettingsCard(c, pal, cardBg, false)
		upOpts := a.shell().Updater.MdOptsLight
		if tObj.Dark {
			upOpts = a.shell().Updater.MdOptsDark
		}
		for _, th := range []*struct {
			name string
			font string
			code string
			size float32
		}{
			{"chat", mdOpts.Theme.Font, mdOpts.Theme.CodeFont, mdOpts.Theme.FontSize},
			{"trace", traceOpts.Theme.Font, traceOpts.Theme.CodeFont, traceOpts.Theme.FontSize},
			{"card", cardOpts.Theme.Font, cardOpts.Theme.CodeFont, cardOpts.Theme.FontSize},
			{"updater", upOpts.Theme.Font, upOpts.Theme.CodeFont, upOpts.Theme.FontSize},
		} {
			if th.font != "Hiragino Sans GB" || !strings.HasPrefix(th.code, "Menlo, ") || th.size <= 11.5 {
				t.Fatalf("unexpected %s markdown theme: %+v", th.name, th)
			}
		}
		checkedOpts = true
	}, 400, 300)
	checkTT.Frame()
	if !checkedOpts {
		t.Fatal("markdown options check did not run")
	}

	// Re-open File Preview with custom typography active and render snapshot.
	a.explorer().OpenFilePreviewFromBlock(blkID, repoDir, kit.FilePreviewTarget{Path: sampleFile})
	tt.Frame()
	previewBlkID = a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID
	if snap, ok := a.explorer().PreviewSnapshot(previewBlkID); !ok || snap.Path != sampleFile {
		t.Fatalf("expected FilePreview open for %q, got snap=%+v ok=%v", sampleFile, snap, ok)
	}
	saveTypographyRenderArtifact(t, tt, "typography-main-scaled")

	// Verify Quick Palette lists typography commands and executes them.
	tt.Key(ui.Super, ui.KeyK)
	tt.Type("Font")
	tt.Frame()
	if !tt.HasText("Increase Font Size") || !tt.HasText("Decrease Font Size") || !tt.HasText("Reset Font Size & Scale") {
		t.Fatalf("Quick Palette missing font commands, texts=%v", tt.Texts())
	}
	click(t, tt, "Reset Font Size & Scale")
	tt.Frame()
	if a.prefs.Interface.FontSize != 14 || a.prefs.Interface.UIScale != 100 {
		t.Fatalf("Quick Palette reset did not reset FontSize/UIScale: %+v", a.prefs.Interface)
	}

	// Test UIScale 85% sets Zoom 0.85.
	a.prefs.Interface.UIScale = 85
	a.preferencesChanged()
	tt.Frame()
	if math.Abs(float64(mainZoom-0.85)) > 0.001 {
		t.Fatalf("expected UIScale=85 -> Zoom=0.85, got %v", mainZoom)
	}
}

func TestFontShortcutsContextAndScrollAutoFollowUnderScale(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	a := newApp()
	defer a.term.Shutdown()
	a.prefs.Interface.Language = "en"

	repoDir := t.TempDir()
	proj := agentproto.Project{ID: "proj-1", Name: "Kong", RootPath: repoDir}
	sess := agentproto.Session{ID: "sess-1", ProjectID: proj.ID, Title: "Scroll & Shortcuts", Status: "idle", CreatedAt: 1700000000, UpdatedAt: 1700000000}
	a.chatCtrl().ApplyAgentIndex(agentproto.IndexSnapshot{Projects: []agentproto.Project{proj}, Sessions: []agentproto.Session{sess}})

	var longBuf strings.Builder
	for i := 1; i <= 45; i++ {
		longBuf.WriteString("Line item checking auto-follow scroll physics under custom typography scaling.\n")
	}
	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Items = []*chat.AgentRenderItem{
		{ID: "u1", TurnID: "t1", Kind: "user", Completed: true, Status: "completed", Text: "Test scroll lock"},
		{ID: "r1", TurnID: "t1", Kind: "thought", Completed: true, Status: "completed", DurationMs: 1200, ThoughtSummary: "Inspecting scroll", ThoughtText: "Longer thought trace text line 1\n\nLonger thought trace text line 2\n\nLonger thought trace text line 3"},
		{ID: "a1", TurnID: "t1", Kind: "assistant", Phase: "final_answer", Completed: true, Status: "completed", DurationMs: 900, Text: longBuf.String()},
	}
	sv.ContentSeq++

	tt := newTester(t, a)
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	tt.Frame()

	// 1. Shortcuts adjust Interface.FontSize when Chat pane is active (including Cmd+= alias).
	tt.Key(ui.Super|ui.Shift, ui.KeyEqual)
	tt.Frame()
	if a.prefs.Interface.FontSize != 15 || a.prefs.Terminal.FontSize != 13 {
		t.Fatalf("expected chat font increase to 15 leaving terminal 13, got iface=%v term=%v", a.prefs.Interface.FontSize, a.prefs.Terminal.FontSize)
	}
	tt.Key(ui.Super, ui.KeyEqual)
	tt.Frame()
	if a.prefs.Interface.FontSize != 16 {
		t.Fatalf("expected Cmd+= alias to increase chat font to 16, got %v", a.prefs.Interface.FontSize)
	}
	tt.Key(ui.Super, ui.KeyMinus)
	tt.Frame()
	if a.prefs.Interface.FontSize != 15 {
		t.Fatalf("expected Cmd+- to decrease chat font to 15, got %v", a.prefs.Interface.FontSize)
	}
	a.prefs.Interface.UIScale = 120
	tt.Key(ui.Super, ui.Key0)
	tt.Frame()
	if a.prefs.Interface.FontSize != 14 || a.prefs.Interface.UIScale != 100 {
		t.Fatalf("expected Cmd+0 to reset FontSize=14 and UIScale=100, got font=%v scale=%v", a.prefs.Interface.FontSize, a.prefs.Interface.UIScale)
	}

	// 2. Animation Style: Off and Reduce Motion immediate trace expansion.
	a.prefs.Interface.FontSize = 18
	a.prefs.Interface.UIScale = 120
	a.motion = int(kit.MotionOff)
	a.preferencesChanged()
	tt.Frame()

	blkID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID
	pv := a.chatCtrl().State.EnsurePaneView(blkID)
	if !pv.Creating.PinnedBottom || pv.Scroll.MaxY <= 100 {
		t.Fatalf("expected overflowing scaled timeline pinned to bottom: pinned=%v maxY=%.1f", pv.Creating.PinnedBottom, pv.Scroll.MaxY)
	}

	// Test TrackScroll 3-input unpinning & re-pinning under Zoom=1.20 & FontSize=18.
	a.motion = int(kit.MotionSnappy)
	a.preferencesChanged()
	tt.Frame()

	// (a) Mouse wheel up unlocks pinnedBottom; wheel back down reaches bottom & re-pins.
	tt.Wheel(560, 260, 0, -140)
	for range 12 {
		tt.Advance(16 * time.Millisecond)
		tt.Frame()
	}
	if pv.Creating.PinnedBottom {
		t.Fatal("expected wheel up under zoom to unpin pinnedBottom")
	}
	for range 15 {
		tt.Wheel(560, 260, 0, 180)
		tt.Advance(16 * time.Millisecond)
		tt.Frame()
	}
	tt.Advance(500 * time.Millisecond)
	tt.Frame()
	if !pv.Creating.PinnedBottom || pv.Scroll.Scrolling() {
		t.Fatalf("expected wheel back to bottom under zoom to re-pin: pinned=%v dist=%.1f", pv.Creating.PinnedBottom, pv.Scroll.MaxY-pv.Scroll.Y)
	}

	// (b) Small-step trackpad swipe up unlocks; swipe down re-pins.
	for range 8 {
		tt.Scroll(560, 260, 0, -24)
		tt.Frame()
	}
	if pv.Creating.PinnedBottom {
		t.Fatal("expected trackpad scroll up under zoom to unpin pinnedBottom")
	}
	for range 16 {
		tt.Scroll(560, 260, 0, 30)
		tt.Frame()
	}
	if !pv.Creating.PinnedBottom {
		t.Fatalf("expected trackpad scroll back to bottom under zoom to re-pin: dist=%.1f", pv.Scroll.MaxY-pv.Scroll.Y)
	}

	// (c) Scrollbar thumb drag away from bottom and back to bottom.
	paneInfo, ok := tt.AccessByRole(ui.RoleRegion, a.msg().ContentPaneLabel())
	if !ok {
		// Fall back to looking up any matching accessible region if ContentPaneLabel differs.
		for _, info := range tt.AccessAll() {
			if info.Name == a.msg().ContentPaneLabel() {
				paneInfo = info
				ok = true
				break
			}
		}
	}
	if !ok {
		t.Fatalf("missing content pane bounds for scrollbar drag (label=%q)", a.msg().ContentPaneLabel())
	}
	barX := paneInfo.Bounds.X + paneInfo.Bounds.W - 4
	thumbStartY := paneInfo.Bounds.Y + paneInfo.Bounds.H - 180
	thumbUpY := paneInfo.Bounds.Y + 80
	tt.Move(barX, thumbStartY)
	tt.Frame()
	tt.Press(barX, thumbStartY)
	tt.Frame()
	tt.Move(barX, thumbUpY)
	tt.Frame()
	tt.Release(barX, thumbUpY)
	tt.Advance(100 * time.Millisecond)
	tt.Frame()
	if pv.Creating.PinnedBottom {
		t.Fatalf("expected scrollbar drag upward under zoom to unpin pinnedBottom (bounds=%+v y=%.1f maxY=%.1f)", paneInfo.Bounds, pv.Scroll.Y, pv.Scroll.MaxY)
	}
	tt.Move(barX, thumbUpY)
	tt.Frame()
	tt.Press(barX, thumbUpY)
	tt.Frame()
	tt.Move(barX, thumbStartY+60)
	tt.Frame()
	tt.Release(barX, thumbStartY+60)
	tt.Advance(100 * time.Millisecond)
	tt.Frame()
	if !pv.Creating.PinnedBottom {
		t.Fatalf("expected scrollbar drag back to bottom under zoom to re-pin: dist=%.1f", pv.Scroll.MaxY-pv.Scroll.Y)
	}

	// Verify Reduce Motion immediate trace toggle.
	tt.Scroll(560, 260, 0, -2400)
	tt.Frame()
	tt.SetPreferences(ui.Preferences{ReduceMotion: true})
	tt.Frame()
	click(t, tt, "Thought for 1s")
	if !tt.HasText("Longer thought trace text line 1") {
		t.Fatal("expected ReduceMotion trace expansion to show body immediately without waiting")
	}
	tt.SetPreferences(ui.Preferences{})

	// 3. When a Terminal pane is active, client.font.* targets Terminal.FontSize again.
	wl := a.wsCtrl().EnsureLayout()
	termBlkID := wl.SplitBlock(blkID, "horizontal", blockKindTerminal)
	wl.Blocks[termBlkID].TerminalCommand = []string{"/bin/sh", "-c", "sleep 2"}
	tt.Frame()
	if !a.executeShortcut("client.font.increase") || a.prefs.Terminal.FontSize != 14 || a.prefs.Interface.FontSize != 18 {
		t.Fatalf("expected terminal-focused font increase to affect Terminal only: term=%v iface=%v", a.prefs.Terminal.FontSize, a.prefs.Interface.FontSize)
	}
}

func TestAdaptiveContentWidthAcrossViewportsSplitsAndModes(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	a := newApp()
	a.prefs.Interface.Language = "zh-Hans"
	a.prefs.Interface.FontSize = 17
	a.prefs.Interface.ContentMaxWidth = 840
	a.motion = int(kit.MotionOff)

	repoDir := t.TempDir()
	sampleFile := filepath.Join(repoDir, "late-night.txt")
	if err := os.WriteFile(sampleFile, []byte("深夜改完最后一行代码，手还停在键盘上。\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	proj := agentproto.Project{ID: "proj-w", Name: "Kong", RootPath: repoDir}
	sess := agentproto.Session{ID: "sess-w", ProjectID: proj.ID, Title: "随便思考点啥", Status: "idle", CreatedAt: 1700000000, UpdatedAt: 1700000000}
	a.chatCtrl().ApplyAgentIndex(agentproto.IndexSnapshot{Projects: []agentproto.Project{proj}, Sessions: []agentproto.Session{sess}})

	const sampleLine = "程序已经跑通了，你却又点开一个文件。那里有个变量名不太顺眼，还有一段逻辑似乎能再短一点。"
	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	var scrollLines strings.Builder
	for range 36 {
		scrollLines.WriteString("长对话条目用于检查宽列布局下的滚动跟随。\n")
	}
	sv.Items = []*chat.AgentRenderItem{
		{ID: "uw0", TurnID: "tw0", Kind: "user", Completed: true, Status: "completed", Text: "写到文件里"},
		{ID: "cw1", TurnID: "tw0", Kind: "command", Completed: true, Status: "completed", DurationMs: 250, Command: "test ! -e late-night.txt", Actions: []agentproto.CommandActionMeta{{Kind: "read", Path: sampleFile, Name: "late-night.txt"}}, Output: "ok"},
		{ID: "uw1", TurnID: "tw1", Kind: "user", Completed: true, Status: "completed", Text: "检查长句换行与宽列显示"},
		{ID: "rw1", TurnID: "tw1", Kind: "thought", Completed: true, Status: "completed", DurationMs: 1100, ThoughtSummary: "检查文件", ThoughtText: "检查文件匹配内容"},
		{ID: "aw1", TurnID: "tw1", Kind: "assistant", Phase: "final_answer", Completed: true, Status: "completed", DurationMs: 1500, Text: scrollLines.String() + "\n" + sampleLine},
	}
	sv.Disclosures.ExpandedThoughts["tw0"] = true
	sv.Disclosures.ExpandedTools["cw1"] = true
	sv.ContentSeq++

	tt := testpreview.NewTester(t, a.view, 1600, 900)
	tt.SetTitleBar(ui.TitleBar{Height: defaultTitleBarHeight, Left: 74, Bottom: 32})
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	tt.Frame()
	tt.Frame()

	findComposerInput := func() ui.AccessInfo {
		t.Helper()
		info, ok := tt.AccessByRole(ui.RoleTextField, "尽管提问，支持 @ 文件、$ 技能、/ 命令")
		if !ok {
			t.Fatalf("missing composer input")
		}
		return info
	}

	// 1. Wide 1600x900 under default 840pt stays balanced (~812pt input width) while still fitting the long CJK line on one line at 17pt.
	defaultIn := findComposerInput()
	if defaultIn.Bounds.W < 795 || defaultIn.Bounds.W > 830 {
		t.Fatalf("expected balanced 840pt composer input width in [795, 830], got %.1f", defaultIn.Bounds.W)
	}
	proseRect, ok := tt.Find(sampleLine)
	if !ok {
		t.Fatalf("missing assistant sample prose line")
	}
	if proseRect.H >= 36 {
		t.Fatalf("expected long CJK line to stay single-line on 840pt layout at 17pt, got H=%.1f", proseRect.H)
	}
	if diff := math.Abs(float64((defaultIn.Bounds.X - 14) - proseRect.X)); diff > 2.5 {
		t.Fatalf("expected timeline left edge and composer card left edge aligned: proseX=%.1f cardX=%.1f", proseRect.X, defaultIn.Bounds.X-14)
	}
	saveTypographyRenderArtifact(t, tt, "width-default-840-1600-zh")

	// 2. Compare 700 < 840 < 1000 < 1040 < 1400 (Full) continuous width progression cleanly.
	a.prefs.Interface.ContentMaxWidth = 700
	a.preferencesChanged()
	tt.Frame()
	in700 := findComposerInput()

	a.prefs.Interface.ContentMaxWidth = 1000
	a.preferencesChanged()
	tt.Frame()
	in1000 := findComposerInput()
	saveTypographyRenderArtifact(t, tt, "width-custom-1000-1600-zh")

	a.prefs.Interface.ContentMaxWidth = 1040
	a.preferencesChanged()
	tt.Frame()
	in1040 := findComposerInput()

	a.prefs.Interface.ContentMaxWidth = 1400
	a.preferencesChanged()
	tt.Frame()
	inFull := findComposerInput()

	if !(in700.Bounds.W < defaultIn.Bounds.W && defaultIn.Bounds.W < in1000.Bounds.W && in1000.Bounds.W < in1040.Bounds.W && in1040.Bounds.W < inFull.Bounds.W) {
		t.Fatalf("expected 700 < 840 < 1000 < 1040 < 1400 width order, got 700=%.1f 840=%.1f 1000=%.1f 1040=%.1f full=%.1f",
			in700.Bounds.W, defaultIn.Bounds.W, in1000.Bounds.W, in1040.Bounds.W, inFull.Bounds.W)
	}

	// Quick Palette widen/narrow commands adjust ContentMaxWidth by ±40pt and update cleanly.
	a.prefs.Interface.ContentMaxWidth = 840
	a.preferencesChanged()
	tt.Frame()
	tt.Key(ui.Super, ui.KeyK)
	tt.Type("内容区")
	tt.Frame()
	if !tt.HasText("调宽内容区") || !tt.HasText("调窄内容区") {
		t.Fatalf("Quick Palette missing width commands, texts=%v", tt.Texts())
	}
	click(t, tt, "调宽内容区")
	tt.Frame()
	if a.prefs.Interface.ContentMaxWidth != 880 {
		t.Fatalf("expected widen command -> 880, got %.1f", a.prefs.Interface.ContentMaxWidth)
	}
	tt.Key(ui.Super, ui.KeyK)
	tt.Type("内容区")
	tt.Frame()
	click(t, tt, "调窄内容区")
	tt.Frame()
	if a.prefs.Interface.ContentMaxWidth != 840 {
		t.Fatalf("expected narrow command -> 840, got %.1f", a.prefs.Interface.ContentMaxWidth)
	}

	// 3. Split/compact panes stay cleanly bounded inside their own pane without clipping.
	tt.SetSize(780, 700)
	tt.Frame()
	tt.Frame()
	compactIn := findComposerInput()
	paneRight := float32(780)
	if compactIn.Bounds.X < 220 || compactIn.Bounds.X+compactIn.Bounds.W > paneRight-10 {
		t.Fatalf("compact composer out of bounds: %+v", compactIn.Bounds)
	}

	// 4. 3-input TrackScroll auto-follow & ReduceMotion under 1600x760 default 840pt layout.
	tt.SetSize(1600, 760)
	a.motion = int(kit.MotionSnappy)
	a.preferencesChanged()
	tt.Frame()

	blkID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID
	pv := a.chatCtrl().State.EnsurePaneView(blkID)
	if !pv.Creating.PinnedBottom || pv.Scroll.MaxY <= 60 {
		t.Fatalf("expected overflowing wide timeline pinned to bottom: pinned=%v maxY=%.1f", pv.Creating.PinnedBottom, pv.Scroll.MaxY)
	}
	midX := proseRect.X + 200
	tt.Wheel(midX, 300, 0, -140)
	for range 12 {
		tt.Advance(16 * time.Millisecond)
		tt.Frame()
	}
	if pv.Creating.PinnedBottom {
		t.Fatal("expected wheel up under wide Adaptive layout to unpin")
	}
	for range 15 {
		tt.Wheel(midX, 300, 0, 180)
		tt.Advance(16 * time.Millisecond)
		tt.Frame()
	}
	tt.Advance(500 * time.Millisecond)
	tt.Frame()
	if !pv.Creating.PinnedBottom {
		t.Fatalf("expected wheel back to bottom under wide Adaptive layout to re-pin: dist=%.1f", pv.Scroll.MaxY-pv.Scroll.Y)
	}
	for range 8 {
		tt.Scroll(midX, 300, 0, -24)
		tt.Frame()
	}
	if pv.Creating.PinnedBottom {
		t.Fatal("expected trackpad swipe up under wide Adaptive layout to unpin")
	}
	for range 16 {
		tt.Scroll(midX, 300, 0, 30)
		tt.Frame()
	}
	if !pv.Creating.PinnedBottom {
		t.Fatalf("expected trackpad swipe down under wide Adaptive layout to re-pin: dist=%.1f", pv.Scroll.MaxY-pv.Scroll.Y)
	}

	paneInfo, ok := tt.AccessByRole(ui.RoleRegion, a.msg().ContentPaneLabel())
	if !ok {
		for _, info := range tt.AccessAll() {
			if info.Name == a.msg().ContentPaneLabel() {
				paneInfo = info
				ok = true
				break
			}
		}
	}
	if !ok {
		t.Fatalf("missing content pane region (label=%q)", a.msg().ContentPaneLabel())
	}
	barX := paneInfo.Bounds.X + paneInfo.Bounds.W - 4
	thumbStartY := paneInfo.Bounds.Y + paneInfo.Bounds.H - 180
	thumbUpY := paneInfo.Bounds.Y + 80
	tt.Move(barX, thumbStartY)
	tt.Frame()
	tt.Press(barX, thumbStartY)
	tt.Frame()
	tt.Move(barX, thumbUpY)
	tt.Frame()
	tt.Release(barX, thumbUpY)
	tt.Advance(100 * time.Millisecond)
	tt.Frame()
	if pv.Creating.PinnedBottom {
		t.Fatalf("expected scrollbar drag up under wide Adaptive layout to unpin")
	}
	tt.Move(barX, thumbUpY)
	tt.Frame()
	tt.Press(barX, thumbUpY)
	tt.Frame()
	tt.Move(barX, thumbStartY+60)
	tt.Frame()
	tt.Release(barX, thumbStartY+60)
	tt.Advance(100 * time.Millisecond)
	tt.Frame()
	if !pv.Creating.PinnedBottom {
		t.Fatalf("expected scrollbar drag back to bottom under wide Adaptive layout to re-pin")
	}

	// Verify ReduceMotion immediate trace expansion without frame delay.
	tt.Scroll(midX, 300, 0, -2400)
	tt.Frame()
	tt.SetPreferences(ui.Preferences{ReduceMotion: true})
	tt.Frame()
	click(t, tt, "已思考 1s")
	if !tt.HasText("检查文件匹配内容") {
		t.Fatal("expected ReduceMotion trace expansion to show body immediately under wide Adaptive layout")
	}
	tt.SetPreferences(ui.Preferences{})
}

func TestChatReadingHierarchyFontFallbackAndHoverActions(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	a := newApp()
	a.prefs.Interface.Language = "zh-Hans"
	a.prefs.Interface.Material = 0
	a.material = 0
	a.prefs.Interface.Scheme = 1

	// 1. Latin single-family selection automatically cascades PingFang SC; CJK/default stays intact.
	fontCases := []struct {
		in, want string
	}{
		{"", ""},
		{"Avenir Next", "Avenir Next, PingFang SC"},
		{"Helvetica Neue", "Helvetica Neue, PingFang SC"},
		{"Cascadia Code", "Cascadia Code, PingFang SC"},
		{"PingFang SC", "PingFang SC"},
		{"Hiragino Sans GB", "Hiragino Sans GB"},
		{"Songti SC", "Songti SC"},
		{"Avenir Next, PingFang SC", "Avenir Next, PingFang SC"},
	}
	for _, tc := range fontCases {
		a.prefs.Interface.FontFamily = tc.in
		if got := a.uiFontFamily(); got != tc.want {
			t.Fatalf("uiFontFamily(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
	a.prefs.Interface.FontFamily = "Avenir Next"
	a.prefs.Interface.FontSize = 15
	a.prefs.Interface.ContentMaxWidth = 840

	proj := agentproto.Project{ID: "proj-read", Name: "Kong", RootPath: t.TempDir()}
	sess := agentproto.Session{ID: "sess-read", ProjectID: proj.ID, Title: "阅读排版验证", Status: "idle", CreatedAt: 1700000000, UpdatedAt: 1700000000}
	a.chatCtrl().ApplyAgentIndex(agentproto.IndexSnapshot{Projects: []agentproto.Project{proj}, Sessions: []agentproto.Session{sess}})

	sentAt := time.Date(2026, 11, 16, 14, 30, 0, 0, time.Local).UnixMilli()
	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Items = []*chat.AgentRenderItem{
		{ID: "u1", TurnID: "t1", Kind: "user", Completed: true, Status: "completed", SentAtMs: sentAt, Text: "随便思考点啥"},
		{ID: "r1", TurnID: "t1", Kind: "thought", Completed: true, Status: "completed", DurationMs: 1000, ThoughtSummary: "思考设计问题"},
		{ID: "a1", TurnID: "t1", Kind: "assistant", Phase: "final_answer", Completed: true, Status: "completed", DurationMs: 1200, Text: "第一轮结论：“好设计不仅提供选择，也要承担取舍责任。”"},
		{ID: "u2", TurnID: "t2", Kind: "user", Completed: true, Status: "completed", SentAtMs: sentAt + 60_000, Text: "去搜查下今日新闻"},
		{ID: "r2", TurnID: "t2", Kind: "thought", Completed: true, Status: "completed", DurationMs: 5000, ThoughtSummary: "整理今日要点"},
		{
			ID: "a2", TurnID: "t2", Kind: "assistant", Phase: "final_answer", Completed: true, Status: "completed", DurationMs: 2500,
			Text: "捞到了。今天重点关注以下几条：\n\n1. **会议筹备就绪**：多边会期稳定推进，配合 `git status` 检查进展。[官方报道](https://example.com/news1)\n2. **系统运行正常**：第二条多行说明文字用于验证有序列表项间距与中文行高是否舒展。",
		},
	}
	sv.ContentSeq++

	tt := testpreview.NewTester(t, a.view, 1280, 820)
	tt.SetTitleBar(ui.TitleBar{Height: defaultTitleBarHeight, Left: 74, Bottom: 32})
	tt.SetDark(false)
	tt.SetVibrancy(true)
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	tt.Frame()
	tt.Frame()

	// 2. Idle resting state must keep zero pending animation frames even with hidden history bars.
	if tt.FramePending() {
		t.Fatal("expected zero idle FramePending at rest with hover-hidden history turn bars")
	}

	// 3. Verify 3-level vertical rhythm: inter-turn gap >= 2.2x intra-turn gap, and trace eyebrow <= intra-turn gap.
	if _, ok := tt.Find("随便思考点啥"); !ok {
		t.Fatal("missing turn 1 user prompt")
	}
	t1TraceBox, ok := tt.Find("已思考 1s")
	if !ok {
		t.Fatal("missing turn 1 thought header")
	}
	a1Box, ok := tt.Find("第一轮结论：“好设计不仅提供选择，也要承担取舍责任。”")
	if !ok {
		t.Fatal("missing turn 1 assistant prose")
	}
	u2Box, ok := tt.Find("去搜查下今日新闻")
	if !ok {
		t.Fatal("missing turn 2 user prompt")
	}
	t2TraceBox, ok := tt.Find("已思考 5s")
	if !ok {
		t.Fatal("missing turn 2 thought header")
	}
	var u1MetaBtn ui.AccessInfo
	foundMeta := false
	for _, info := range tt.AccessAll() {
		if info.Role != ui.RoleButton || info.Name != a.msg().AgentCopyUserMessage() {
			continue
		}
		if !foundMeta || info.Bounds.Y < u1MetaBtn.Bounds.Y {
			u1MetaBtn = info
			foundMeta = true
		}
	}
	if !foundMeta {
		t.Fatalf("missing turn 1 user meta copy button, texts=%v", tt.Texts())
	}

	// The user meta line is part of the message block, so the intra-turn gap is
	// measured from its bottom edge instead of the bubble text bottom.
	intraTurnGap := t1TraceBox.Y - (u1MetaBtn.Bounds.Y + u1MetaBtn.Bounds.H)
	interTurnGap := u2Box.Y - (a1Box.Y + a1Box.H)
	eyebrowGap := a1Box.Y - (t1TraceBox.Y + t1TraceBox.H)
	if intraTurnGap <= 0 || interTurnGap < intraTurnGap*2.2 {
		t.Fatalf("expected interTurnGap >= 2.2 * intraTurnGap: intra=%.1f inter=%.1f eyebrow=%.1f", intraTurnGap, interTurnGap, eyebrowGap)
	}
	if eyebrowGap <= 0 || eyebrowGap > intraTurnGap+4 || eyebrowGap >= interTurnGap*0.6 {
		t.Fatalf("expected trace eyebrow gap compact relative to interTurnGap: eyebrow=%.1f intra=%.1f inter=%.1f", eyebrowGap, intraTurnGap, interTurnGap)
	}
	_ = t2TraceBox

	// 4. Resting historical turn hides its footer & user meta (transparent), while latest turn stays quietly visible,
	// and moving pointer onto turn 1 reveals its actions smoothly (and instantaneously under MotionOff/ReduceMotion).
	findByName := func(name string) []ui.AccessInfo {
		var out []ui.AccessInfo
		for _, info := range tt.AccessAll() {
			if info.Name == name {
				out = append(out, info)
			}
		}
		return out
	}
	copyBtns := findByName(a.msg().AgentCopyMessage())
	if len(copyBtns) != 2 {
		t.Fatalf("expected 2 assistant copy buttons in tree, got %d", len(copyBtns))
	}
	histCopyBtn := copyBtns[0]
	if copyBtns[1].Bounds.Y < histCopyBtn.Bounds.Y {
		histCopyBtn = copyBtns[1]
	}
	img := tt.Image()
	sampleMaxAlphaDiff := func(b ui.Rect) int {
		bg := img.RGBAAt(int(b.X), int(b.Y))
		maxDiff := 0
		abs := func(v int) int {
			if v < 0 {
				return -v
			}
			return v
		}
		for y := int(b.Y) + 3; y < int(b.Y+b.H)-3; y++ {
			for x := int(b.X) + 3; x < int(b.X+b.W)-3; x++ {
				px := img.RGBAAt(x, y)
				d := max(abs(int(px.R)-int(bg.R)), max(abs(int(px.G)-int(bg.G)), abs(int(px.B)-int(bg.B))))
				if d > maxDiff {
					maxDiff = d
				}
			}
		}
		return maxDiff
	}
	if diff := sampleMaxAlphaDiff(histCopyBtn.Bounds); diff > 2 {
		t.Fatalf("expected historical turn copy button invisible at rest (diff <= 2), got diff=%d", diff)
	}
	saveTypographyRenderArtifact(t, tt, "reading-hierarchy-rest-light-glass")

	// Hover turn 1 -> action buttons reveal smoothly and stay revealed with zero idle pending frames.
	tt.Move(a1Box.X+40, a1Box.Y+a1Box.H/2)
	tt.Advance(200 * time.Millisecond)
	tt.Frame()
	if tt.FramePending() {
		t.Fatal("expected zero FramePending after hover reveal settles")
	}
	img = tt.Image()
	if diff := sampleMaxAlphaDiff(histCopyBtn.Bounds); diff < 15 {
		t.Fatalf("expected historical turn copy button visible after hover (diff >= 15), got diff=%d", diff)
	}
	saveTypographyRenderArtifact(t, tt, "reading-hierarchy-hover-light-glass")

	// Move away and verify Animation Style: Off and ReduceMotion switch immediately in 1 frame.
	tt.Move(50, 50)
	tt.Advance(200 * time.Millisecond)
	tt.Frame()
	a.motion = int(kit.MotionOff)
	tt.Move(a1Box.X+40, a1Box.Y+a1Box.H/2)
	tt.Frame()
	if tt.FramePending() {
		t.Fatal("expected zero FramePending on hover with Animation Style: Off")
	}
	img = tt.Image()
	if diff := sampleMaxAlphaDiff(histCopyBtn.Bounds); diff < 15 {
		t.Fatalf("expected immediate hover reveal under Animation Style: Off, got diff=%d", diff)
	}

	tt.Move(50, 50)
	tt.Frame()
	a.motion = int(kit.MotionSnappy)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true})
	tt.Move(a1Box.X+40, a1Box.Y+a1Box.H/2)
	tt.Frame()
	if tt.FramePending() {
		t.Fatal("expected zero FramePending on hover with ReduceMotion")
	}
	img = tt.Image()
	if diff := sampleMaxAlphaDiff(histCopyBtn.Bounds); diff < 15 {
		t.Fatalf("expected immediate hover reveal under ReduceMotion, got diff=%d", diff)
	}
	tt.SetPreferences(ui.Preferences{})
	tt.Move(50, 50)
	tt.Advance(200 * time.Millisecond)
	tt.Frame()

	// 5. Direct click without prior hover still triggers historical turn actions (e.g. Copy).
	tt.ClickAt(histCopyBtn.Bounds.X+histCopyBtn.Bounds.W/2, histCopyBtn.Bounds.Y+histCopyBtn.Bounds.H/2)
	tt.Frame()
	if tt.Clipboard() != "第一轮结论：“好设计不仅提供选择，也要承担取舍责任。”" {
		t.Fatalf("expected direct click on resting historical copy button to copy text, got %q", tt.Clipboard())
	}

	// Capture Dark Classic artifact as well.
	a.prefs.Interface.Material = 1
	a.material = 1
	a.prefs.Interface.Scheme = 2
	tt.SetDark(true)
	tt.SetVibrancy(false)
	tt.Advance(200 * time.Millisecond)
	tt.Frame()
	saveTypographyRenderArtifact(t, tt, "reading-hierarchy-rest-dark-classic")
}
