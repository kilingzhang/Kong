package main

import (
	"image"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	chat "kong/internal/ui/chat"
	"kong/internal/ui/kit"
)

func TestAgentComposerTokenChipsRenderCommandsAndSkills(t *testing.T) {
	t.Setenv("KONG_STATE_DIR", t.TempDir())
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	root := t.TempDir()
	gitDir := filepath.Join(root, ".git")
	if err := os.Mkdir(gitDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(gitDir, "HEAD"), []byte("ref: refs/heads/main\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	a := newApp()
	a.prefs.Interface.Language = "zh-Hans"
	a.prefs.Interface.OnboardingCompleted = true
	a.motion = int(kit.MotionOff)
	sess := agentproto.Session{
		ID: "composer-chips", ProjectID: "workspace", Title: "chips", Status: "idle", MessageCount: 1,
		UserSelection: agentproto.ExecutionProfile{Driver: agentproto.EngineCodex, Model: "GPT-6.2 Astra"},
	}
	a.chatCtrl().ApplyAgentIndex(agentproto.IndexSnapshot{
		Revision: 1,
		Projects: []agentproto.Project{{ID: sess.ProjectID, Name: "Kong Workspace", RootPath: root}},
		Sessions: []agentproto.Session{sess},
	})
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	a.chatCtrl().State.EnsureSessionView(sess.ID).Hydration.Hydrated = true

	tt := newTester(t, a)
	layout := a.wsCtrl().EnsureLayout()
	blk := layout.Blocks[layout.ActiveWindow().FocusedBlockID]
	pv := a.chatCtrl().State.EnsurePaneView(blk.ID)

	field, ok := tt.AccessByRole(ui.RoleTextField, a.msg().AgentComposerPlaceholder())
	if !ok || field.Bounds.W < 100 {
		t.Fatalf("composer text field not found: %+v", field)
	}
	tt.ClickAt(field.Bounds.X+20, field.Bounds.Y+field.Bounds.H/2)
	tt.Type("/goal 2333")
	tt.Frame()

	if len(pv.ComposerChips.Rects) != 1 {
		t.Fatalf("expected one command chip, got %+v", pv.ComposerChips.Rects)
	}
	chip := pv.ComposerChips.Rects[0]
	if chip.W <= 0 || chip.H <= 0 {
		t.Fatalf("command chip has no box: %+v", chip)
	}
	if chip.X < field.Bounds.X-0.5 {
		t.Fatalf("command chip %+v bled left of input field %+v", chip, field.Bounds)
	}
	img := tt.Image()
	x, y := int(chip.X+2), int(chip.Y+chip.H/2)
	r, g, b, _ := img.At(x, y).RGBA()
	bgR, bgG, bgB, _ := img.At(x, int(chip.Y+chip.H+12)).RGBA()
	if r == bgR && g == bgG && b == bgB {
		t.Fatalf("command chip is not tinted (chip %d,%d,%d bg %d,%d,%d)", r, g, b, bgR, bgG, bgB)
	}
	if !(r > g && g >= b) {
		t.Fatalf("command chip does not use the accent tint: %d,%d,%d", r, g, b)
	}
	verifyChipInternalSymmetryAndExternalGap(t, img, chip)
	saveSnapshot(t, tt, "composer-token-chips-command")

	// Backspacing "2333" leaves "/goal " as a chip; one more backspace deletes
	// the trailing space and unfolds "/goal" back into plain editable text.
	for range 4 {
		tt.Key(0, ui.KeyBackspace)
	}
	tt.Frame()
	if pv.Draft != "/goal " || len(pv.ComposerChips.Rects) != 1 {
		t.Fatalf("expected '/goal ' with 1 chip, got draft=%q rects=%+v", pv.Draft, pv.ComposerChips.Rects)
	}
	tt.Key(0, ui.KeyBackspace)
	tt.Frame()
	if pv.Draft != "/goal" || len(pv.ComposerChips.Rects) != 0 {
		t.Fatalf("expected '/goal' unfolded with 0 chips, got draft=%q rects=%+v", pv.Draft, pv.ComposerChips.Rects)
	}

	// Re-type " 2333", step left across "2333" and space, jump left/right across
	// the chip atomically, then backspace the entire "/goal" token in one key.
	tt.Type(" 2333")
	tt.Frame()
	if pv.Draft != "/goal 2333" || len(pv.ComposerChips.Rects) != 1 {
		t.Fatalf("expected '/goal 2333' with 1 chip, got draft=%q rects=%+v", pv.Draft, pv.ComposerChips.Rects)
	}
	for range 5 {
		tt.Key(0, ui.KeyLeft)
	}
	tt.Key(0, ui.KeyLeft)
	tt.Frame()
	if pv.TriggerUI.ComposerSelStart != 0 || pv.TriggerUI.ComposerSelEnd != 0 {
		t.Fatalf("expected atomic Left jump to 0, got (%d,%d)", pv.TriggerUI.ComposerSelStart, pv.TriggerUI.ComposerSelEnd)
	}
	tt.Key(0, ui.KeyRight)
	tt.Frame()
	if n := len("/goal"); pv.TriggerUI.ComposerSelStart != n || pv.TriggerUI.ComposerSelEnd != n {
		t.Fatalf("expected atomic Right jump to %d, got (%d,%d)", n, pv.TriggerUI.ComposerSelStart, pv.TriggerUI.ComposerSelEnd)
	}
	tt.Key(0, ui.KeyBackspace)
	tt.Frame()
	if pv.Draft != " 2333" || len(pv.ComposerChips.Rects) != 0 {
		t.Fatalf("expected atomic backspace to remove '/goal', got draft=%q rects=%+v", pv.Draft, pv.ComposerChips.Rects)
	}

	pv.Draft = "plain message without a command"
	tt.Frame()
	tt.Frame()
	if len(pv.ComposerChips.Rects) != 0 {
		t.Fatalf("plain draft kept stale chips: %+v", pv.ComposerChips.Rects)
	}

	pv.Draft = "/notacommand hello"
	tt.Frame()
	tt.Frame()
	if len(pv.ComposerChips.Rects) != 0 {
		t.Fatalf("unknown command was rendered as a chip: %+v", pv.ComposerChips.Rects)
	}

	a.chatCtrl().State.StatCaches.SkillsByProject[sess.ProjectID] = []agentproto.SkillMeta{{
		Name: "slides", Path: filepath.Join(root, ".agents", "skills", "slides", "SKILL.md"),
		Description: "Build slide decks", Enabled: true,
	}}
	pv.Draft = ""
	pv.TriggerUI.PendingTextReplace = &agentchat.PendingReplace{Start: 0, End: math.MaxInt, Text: ""}
	tt.Frame()
	tt.ClickAt(field.Bounds.X+20, field.Bounds.Y+field.Bounds.H/2)
	tt.Type("$sli")
	tt.Frame()
	if pv.TriggerUI.ComposerTriggerKind != "$" {
		t.Fatalf("expected skill popup after typing $sli, got %q", pv.TriggerUI.ComposerTriggerKind)
	}
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	tt.Frame()
	if pv.Draft != "$slides " || len(pv.SelectedSkills) != 0 {
		t.Fatalf("expected popup selection to inline $slides, got draft=%q selected=%+v", pv.Draft, pv.SelectedSkills)
	}
	if len(pv.ComposerChips.Rects) != 1 {
		t.Fatalf("expected one inline skill chip after popup selection, got %+v", pv.ComposerChips.Rects)
	}
	saveSnapshot(t, tt, "composer-token-chips-selected-skill")

	pv.Draft = "$slides plan the deck"
	tt.Frame()
	tt.Frame()
	if len(pv.ComposerChips.Rects) != 1 {
		t.Fatalf("expected one skill chip, got %+v", pv.ComposerChips.Rects)
	}
	verifyChipInternalSymmetryAndExternalGap(t, tt.Image(), pv.ComposerChips.Rects[0])
	saveSnapshot(t, tt, "composer-token-chips-skill")

	pv.Draft = "/goal $slides fix it"
	tt.Frame()
	tt.Frame()
	if len(pv.ComposerChips.Rects) != 2 {
		t.Fatalf("expected two chips for command + skill, got %+v", pv.ComposerChips.Rects)
	}
	if pv.ComposerChips.Rects[1].X <= pv.ComposerChips.Rects[0].X+pv.ComposerChips.Rects[0].W+1 {
		t.Fatalf("expected external space between adjacent chips: %+v", pv.ComposerChips.Rects)
	}
	saveSnapshot(t, tt, "composer-token-chips-multi")

	tt.SetDark(true)
	tt.Frame()
	tt.Frame()
	if len(pv.ComposerChips.Rects) != 2 {
		t.Fatalf("expected two chips in dark mode, got %+v", pv.ComposerChips.Rects)
	}
	saveSnapshot(t, tt, "composer-token-chips-dark")

	tt.SetDark(false)
	tt.SetSize(390, 844)
	tt.Frame()
	tt.Frame()
	pv.Draft = "/btw xxxxxx"
	tt.Frame()
	tt.Frame()
	if len(pv.ComposerChips.Rects) != 1 {
		t.Fatalf("expected one phone command chip, got %+v", pv.ComposerChips.Rects)
	}
	saveSnapshot(t, tt, "composer-token-chips-phone")
}

func verifyChipInternalSymmetryAndExternalGap(t *testing.T, img *image.RGBA, chip ui.Rect) {
	t.Helper()
	left := int(math.Round(float64(chip.X)))
	right := int(math.Round(float64(chip.X + chip.W)))
	top := int(math.Round(float64(chip.Y)))
	bot := int(math.Round(float64(chip.Y + chip.H)))
	// Scan vertically across the glyph band inside the card to find glyph ink
	// (distinct from card fill) and following dark text after the card.
	firstGlyphX := -1
	lastGlyphX := -1
	for x := left + 2; x < right-2; x++ {
		for y := top + 3; y < bot-3; y++ {
			r, g, b, _ := img.At(x, y).RGBA()
			if r > b+0x2000 && g < 0xd000 {
				if firstGlyphX < 0 || x < firstGlyphX {
					firstGlyphX = x
				}
				if x > lastGlyphX {
					lastGlyphX = x
				}
			}
		}
	}
	if firstGlyphX < 0 || lastGlyphX < 0 {
		t.Fatalf("no chip glyph pixels found inside %+v", chip)
	}
	leftPad := firstGlyphX - left
	rightPad := (right - 1) - lastGlyphX
	if leftPad < 5 || rightPad < 5 || leftPad-rightPad > 2 || rightPad-leftPad > 2 {
		t.Fatalf("expected symmetric ~7pt horizontal card padding, got left=%dpx right=%dpx (chip=%+v)", leftPad, rightPad, chip)
	}

	firstTextX := -1
	for x := right + 1; x < right+36; x++ {
		for y := top + 3; y < bot-3; y++ {
			r, g, b, _ := img.At(x, y).RGBA()
			if r < 0x8000 && g < 0x8000 && b < 0x8000 {
				firstTextX = x
				break
			}
		}
		if firstTextX >= 0 {
			break
		}
	}
	if firstTextX < 0 {
		t.Fatalf("no following text pixels found outside right edge of %+v", chip)
	}
	if gap := firstTextX - right; gap < 2 {
		t.Fatalf("expected visible external space outside card (>=2px), got %dpx (chip=%+v firstTextX=%d)", gap, chip, firstTextX)
	}
}

func TestAgentComposerInlineImagePreviewAndDirectEdit(t *testing.T) {
	t.Setenv("KONG_STATE_DIR", t.TempDir())
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	root := t.TempDir()
	imgPath := filepath.Join(root, "shot.png")
	f, err := os.Create(imgPath)
	if err != nil {
		t.Fatal(err)
	}
	img := image.NewRGBA(image.Rect(0, 0, 48, 32))
	if err := png.Encode(f, img); err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	_ = f.Close()

	a := newApp()
	a.prefs.Interface.Language = "zh-Hans"
	a.prefs.Interface.OnboardingCompleted = true
	a.motion = int(kit.MotionOff)
	sess := agentproto.Session{
		ID: "composer-inline-img", ProjectID: "workspace", Title: "img", Status: "idle", MessageCount: 1,
		UserSelection: agentproto.ExecutionProfile{Driver: agentproto.EngineCodex, Model: "GPT-6.2 Astra"},
	}
	a.chatCtrl().ApplyAgentIndex(agentproto.IndexSnapshot{
		Revision: 1,
		Projects: []agentproto.Project{{ID: sess.ProjectID, Name: "Kong Workspace", RootPath: root}},
		Sessions: []agentproto.Session{sess},
	})
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	a.chatCtrl().State.EnsureSessionView(sess.ID).Hydration.Hydrated = true

	tt := newTester(t, a)
	layout := a.wsCtrl().EnsureLayout()
	blk := layout.Blocks[layout.ActiveWindow().FocusedBlockID]

	a.chatCtrl().AgentAttachFiles(blk.ID, imgPath)
	tt.Frame()
	tt.Frame()
	saveSnapshot(t, tt, "composer-inline-image-edit-btn")

	linkInfo, ok := tt.AccessByRole(ui.RoleLink, "shot.png")
	if !ok {
		t.Fatalf("expected composer inline image link shot.png, access=%v", tt.AccessAll())
	}
	editInfo, ok := tt.AccessByRole(ui.RoleButton, a.msg().AgentImageEdit())
	if !ok {
		t.Fatalf("expected inline image edit button %q beside shot.png, access=%v", a.msg().AgentImageEdit(), tt.AccessAll())
	}

	// 1. Clicking the filename opens the image lightbox even when thumbnail cache was cold, with EditTarget wired.
	tt.ClickAt(linkInfo.Bounds.X+linkInfo.Bounds.W/2, linkInfo.Bounds.Y+linkInfo.Bounds.H/2)
	tt.Frame()
	if !a.media().ImagePreview.Open || a.media().ImagePreview.EditTarget == nil {
		t.Fatalf("expected lightbox open with EditTarget, got open=%v editTarget=%+v", a.media().ImagePreview.Open, a.media().ImagePreview.EditTarget)
	}
	a.media().CloseImagePreview()
	tt.Frame()

	// 2. Clicking the trailing inline edit button opens the image editor directly.
	tt.ClickAt(editInfo.Bounds.X+editInfo.Bounds.W/2, editInfo.Bounds.Y+editInfo.Bounds.H/2)
	tt.Frame()
	if !a.media().Editor.Open {
		t.Fatalf("expected inline edit button to open image editor directly")
	}
}

func TestAgentComposerInlineVideoAndAudioCards(t *testing.T) {
	t.Setenv("KONG_STATE_DIR", t.TempDir())
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	root := t.TempDir()
	videoPath := filepath.Join(root, "demo.mp4")
	if err := os.WriteFile(videoPath, []byte("ftypisom"), 0o644); err != nil {
		t.Fatal(err)
	}
	audioPath := filepath.Join(root, "voice-note.wav")
	if err := os.WriteFile(audioPath, []byte("RIFF\x00\x00\x00\x00WAVE"), 0o644); err != nil {
		t.Fatal(err)
	}

	a := newApp()
	a.prefs.Interface.Language = "zh-Hans"
	a.prefs.Interface.OnboardingCompleted = true
	a.motion = int(kit.MotionOff)
	sess := agentproto.Session{
		ID: "composer-inline-av", ProjectID: "workspace", Title: "av", Status: "idle", MessageCount: 1,
		UserSelection: agentproto.ExecutionProfile{Driver: agentproto.EngineCodex, Model: "GPT-6.2 Astra"},
	}
	a.chatCtrl().ApplyAgentIndex(agentproto.IndexSnapshot{
		Revision: 1,
		Projects: []agentproto.Project{{ID: sess.ProjectID, Name: "Kong Workspace", RootPath: root}},
		Sessions: []agentproto.Session{sess},
	})
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	a.chatCtrl().State.EnsureSessionView(sess.ID).Hydration.Hydrated = true

	tt := newTester(t, a)
	layout := a.wsCtrl().EnsureLayout()
	blk := layout.Blocks[layout.ActiveWindow().FocusedBlockID]

	a.chatCtrl().AgentAttachFiles(blk.ID, videoPath, audioPath)
	tt.Frame()
	tt.Frame()
	saveSnapshot(t, tt, "composer-inline-video-audio")

	videoLink, ok := tt.AccessByRole(ui.RoleLink, "demo.mp4")
	if !ok {
		t.Fatalf("expected inline video link demo.mp4, access=%v", tt.AccessAll())
	}
	wantAudioLabel := chat.AgentMediaDisplayName(a.msg(), agentproto.MediaInput{
		Kind: agentproto.MediaKindLocalAudio,
		Path: audioPath,
	})
	audioLink, ok := tt.AccessByRole(ui.RoleLink, wantAudioLabel)
	if !ok {
		t.Fatalf("expected inline audio link %q, access=%v", wantAudioLabel, tt.AccessAll())
	}
	playBtn, ok := tt.AccessByRole(ui.RoleButton, a.msg().AgentAudioPlay())
	if !ok {
		t.Fatalf("expected inline audio play button %q beside %+v, access=%v", a.msg().AgentAudioPlay(), audioLink, tt.AccessAll())
	}
	if playBtn.Bounds.W <= 0 || playBtn.Bounds.H <= 0 {
		t.Fatalf("expected non-zero play button bounds, got %+v", playBtn.Bounds)
	}

	// Clicking the inline video link opens the video preview overlay directly.
	tt.ClickAt(videoLink.Bounds.X+videoLink.Bounds.W/2, videoLink.Bounds.Y+videoLink.Bounds.H/2)
	tt.Frame()
	if !a.media().VideoPreview.Open || a.media().VideoPreview.Path != videoPath {
		t.Fatalf("expected VideoPreview open for %q, got open=%v path=%q", videoPath, a.media().VideoPreview.Open, a.media().VideoPreview.Path)
	}
}
