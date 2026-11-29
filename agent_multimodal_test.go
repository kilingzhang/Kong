package main

import (
	chat "kong/internal/ui/chat"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"kong/internal/agentproto"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
	"golang.org/x/image/bmp"
	"golang.org/x/image/tiff"

	"kong/internal/agentsvc"
	"kong/internal/client/voice"
	"kong/internal/testpreview"
	"kong/internal/ui/explorer"
	"kong/internal/ui/kit"
)

func makeM2TestBMP(w, h int, c color.RGBA) []byte {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, c)
		}
	}
	var buf bytes.Buffer
	_ = bmp.Encode(&buf, img)
	return buf.Bytes()
}

func makeM2TestTIFF(w, h int, c color.RGBA) []byte {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, c)
		}
	}
	var buf bytes.Buffer
	_ = tiff.Encode(&buf, img, nil)
	return buf.Bytes()
}

// makeM2TestWAV creates a valid 16kHz PCM16 mono RIFF/WAVE payload with a non-zero 440Hz sine wave.
func makeM2TestWAV(durationMs int) []byte {
	if durationMs <= 0 {
		durationMs = 100
	}
	const (
		sampleRate    = 16000
		channels      = 1
		bitsPerSample = 16
	)
	numSamples := (sampleRate * durationMs) / 1000
	if numSamples < 1 {
		numSamples = 1
	}
	dataSize := numSamples * channels * (bitsPerSample / 8)
	buf := make([]byte, 44+dataSize)

	copy(buf[0:4], "RIFF")
	binary.LittleEndian.PutUint32(buf[4:8], uint32(36+dataSize))
	copy(buf[8:12], "WAVE")
	copy(buf[12:16], "fmt ")
	binary.LittleEndian.PutUint32(buf[16:20], 16)
	binary.LittleEndian.PutUint16(buf[20:22], 1) // PCM
	binary.LittleEndian.PutUint16(buf[22:24], channels)
	binary.LittleEndian.PutUint32(buf[24:28], sampleRate)
	binary.LittleEndian.PutUint32(buf[28:32], sampleRate*channels*(bitsPerSample/8))
	binary.LittleEndian.PutUint16(buf[32:34], channels*(bitsPerSample/8))
	binary.LittleEndian.PutUint16(buf[34:36], bitsPerSample)
	copy(buf[36:40], "data")
	binary.LittleEndian.PutUint32(buf[40:44], uint32(dataSize))

	for i := 0; i < numSamples; i++ {
		t := float64(i) / float64(sampleRate)
		sample := int16(12000 * math.Sin(2*math.Pi*440*t))
		if sample == 0 {
			sample = 1200
		}
		binary.LittleEndian.PutUint16(buf[44+i*2:44+i*2+2], uint16(sample))
	}
	return buf
}

type mockVoiceRecorder struct {
	mu         sync.Mutex
	outPath    string
	recording  bool
	elapsed    time.Duration
	level      float32
	durationMs int64
	wavBytes   []byte
	canceled   bool
	stopCalls  int
}

func newMockVoiceRecorder(durationMs int) *mockVoiceRecorder {
	if durationMs <= 0 {
		durationMs = 1500
	}
	return &mockVoiceRecorder{
		durationMs: int64(durationMs),
		wavBytes:   makeM2TestWAV(durationMs),
		level:      0.55,
	}
}

func (r *mockVoiceRecorder) Start(outWAVPath string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := os.MkdirAll(filepath.Dir(outWAVPath), 0o755); err != nil {
		return err
	}
	if len(r.wavBytes) == 0 {
		dur := int(r.durationMs)
		if dur <= 0 {
			dur = 1500
		}
		r.wavBytes = makeM2TestWAV(dur)
	}
	if err := os.WriteFile(outWAVPath, r.wavBytes, 0o644); err != nil {
		return err
	}
	r.outPath = outWAVPath
	r.recording = true
	r.canceled = false
	return nil
}

func (r *mockVoiceRecorder) Stop() (int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.recording = false
	r.stopCalls++
	dur := r.durationMs
	if ms := r.elapsed.Milliseconds(); ms > dur {
		dur = ms
	}
	if dur <= 0 {
		dur = 1200
	}
	return dur, nil
}

func (r *mockVoiceRecorder) Cancel() error {
	r.mu.Lock()
	p := r.outPath
	r.recording = false
	r.canceled = true
	r.mu.Unlock()
	if p != "" {
		if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}

func (r *mockVoiceRecorder) Level() float32 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.level
}

func (r *mockVoiceRecorder) Elapsed() time.Duration {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.elapsed
}

func (r *mockVoiceRecorder) Recording() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.recording
}

func (r *mockVoiceRecorder) SetProgress(elapsed time.Duration, level float32) {
	r.mu.Lock()
	r.elapsed = elapsed
	r.level = level
	r.mu.Unlock()
}

func waitForFilePreviewPath(t *testing.T, a *app, tt *testpreview.Tester, wantPath string) explorer.PreviewSnapshot {
	t.Helper()
	cleanWant := filepath.Clean(wantPath)
	for i := 0; i < 60; i++ {
		tt.Frame()
		for _, blk := range a.wsCtrl().EnsureLayout().Blocks {
			if blk == nil || blk.Kind != blockKindFilePreview {
				continue
			}
			snap, ok := a.explorer().PreviewSnapshot(blk.ID)
			if !ok || snap.Loading {
				continue
			}
			if filepath.Clean(snap.Path) == cleanWant {
				return snap
			}
		}
		tt.Advance(25 * time.Millisecond)
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for FilePreview %q to finish loading", wantPath)
	return explorer.PreviewSnapshot{}
}

func saveMMRenderSnapshot(t *testing.T, tt *testpreview.Tester, filename string) {
	t.Helper()
	dir := strings.TrimSpace(os.Getenv("KONG_RENDER_DIR"))
	if dir == "" {
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	outPath := filepath.Join(dir, filename)
	f, err := os.Create(outPath)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, tt.Image()); err != nil {
		t.Fatal(err)
	}
}

func accessButtonsByName(tt *testpreview.Tester, name string) []ui.AccessInfo {
	var out []ui.AccessInfo
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleButton && info.Name == name && info.Bounds.W > 0 && info.Bounds.H > 0 {
			out = append(out, info)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if math.Abs(float64(out[i].Bounds.Y-out[j].Bounds.Y)) > 4 {
			return out[i].Bounds.Y < out[j].Bounds.Y
		}
		return out[i].Bounds.X < out[j].Bounds.X
	})
	return out
}

func m2MultimodalSeedModels(a *app) {
	a.chatCtrl().State.ProviderStat.Daemon.Models = []agentproto.ModelOption{
		{
			ID:                     "text-only",
			Model:                  "text-only",
			DisplayName:            "Text Only",
			DefaultReasoningEffort: "medium",
			SupportedEfforts:       []string{"medium"},
			InputModalities:        []string{"text"},
		},
		{
			ID:                     "vision-only",
			Model:                  "vision-only",
			DisplayName:            "Vision Only",
			DefaultReasoningEffort: "medium",
			SupportedEfforts:       []string{"medium"},
			InputModalities:        []string{"text", "image"},
		},
		{
			ID:                     "omni-pro",
			Model:                  "omni-pro",
			DisplayName:            "Omni Pro",
			IsDefault:              true,
			DefaultReasoningEffort: "medium",
			SupportedEfforts:       []string{"low", "medium", "high"},
			InputModalities:        []string{"text", "image", "audio"},
		},
	}
}

// ============================================================================
// 1. Attach Detail Cycle & Split FilePreview (PNG, BMP, TIFF, WAV, MD)
// ============================================================================

func TestAgentM2MultimodalAttachDetailAndPreview(t *testing.T) {
	_, a, tt, _, _, blkID := newM2AppHarness(t, nil)
	defer a.voice().StopAllAudioAndRecording()
	a.motion = int(kit.MotionOff)
	tx := a.msg()

	tmpDir := t.TempDir()
	pngPath := filepath.Join(tmpDir, "sample.png")
	bmpPath := filepath.Join(tmpDir, "bitmap.bmp")
	tiffPath := filepath.Join(tmpDir, "raster.tiff")
	wavPath := filepath.Join(tmpDir, "clip.wav")
	mdPath := filepath.Join(tmpDir, "notes.md")

	if err := os.WriteFile(pngPath, makeM2TestPNG(16, 12, color.RGBA{R: 48, G: 130, B: 230, A: 255}), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bmpPath, makeM2TestBMP(4, 4, color.RGBA{R: 220, G: 84, B: 60, A: 255}), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tiffPath, makeM2TestTIFF(4, 4, color.RGBA{R: 60, G: 190, B: 120, A: 255}), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(wavPath, makeM2TestWAV(2400), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(mdPath, []byte("# Multimodal Notes\n\nmarkdown attachment body.\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	a.chatCtrl().AgentAttachFiles(blkID, pngPath, bmpPath, wavPath, mdPath)
	tt.Frame()

	pv := a.chatCtrl().State.EnsurePaneView(blkID)
	if len(pv.Media) != 4 {
		t.Fatalf("expected 4 media items, got %d: %+v", len(pv.Media), pv.Media)
	}
	for _, wantName := range []string{"sample.png", "bitmap.bmp", "clip.wav", "notes.md"} {
		if !tt.HasText(wantName) {
			t.Fatalf("expected chip %q rendered in composer, texts=%v", wantName, tt.Texts())
		}
	}

	if pv.Media[0].Detail != agentproto.ImageDetailAuto {
		t.Fatalf("expected initial image detail auto, got %q", pv.Media[0].Detail)
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, tx.AgentImageEdit()+" sample.png"); !ok {
		t.Fatalf("expected edit button %q on attached PNG chip", tx.AgentImageEdit()+" sample.png")
	}

	// Open .png chip -> the image shows over the chat, decoded, not in the split pane.
	click(t, tt, "sample.png")
	tt.Frame()
	if !a.media().ImagePreview.Open || a.media().ImagePreview.Width <= 0 || a.media().ImagePreview.Height <= 0 {
		t.Fatalf("expected PNG image preview decoded, got open=%v w=%d h=%d", a.media().ImagePreview.Open, a.media().ImagePreview.Width, a.media().ImagePreview.Height)
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()

	// Open .bmp chip -> the BMP decodes into the same preview, 4x4.
	click(t, tt, "bitmap.bmp")
	tt.Frame()
	if !a.media().ImagePreview.Open || a.media().ImagePreview.Width != 4 || a.media().ImagePreview.Height != 4 {
		t.Fatalf("expected BMP 4x4 image preview, got open=%v w=%d h=%d", a.media().ImagePreview.Open, a.media().ImagePreview.Width, a.media().ImagePreview.Height)
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()

	// Verify TIFF fixture decodes as image preview cleanly too.
	a.explorer().OpenFilePreviewFromBlock(blkID, tmpDir, kit.FilePreviewTarget{Path: tiffPath})
	fpTIFF := waitForFilePreviewPath(t, a, tt, tiffPath)
	if fpTIFF.KindName != "image" || fpTIFF.ErrText != "" {
		t.Fatalf("expected TIFF FilePreview image decoded cleanly, got kind=%q err=%q", fpTIFF.KindName, fpTIFF.ErrText)
	}

	// Open .wav chip -> split FilePreview opens audio card with fp-audio-play-* & fp-audio-scrub-*.
	click(t, tt, "clip.wav")
	fpWAV := waitForFilePreviewPath(t, a, tt, wavPath)
	if fpWAV.KindName != "audio" {
		t.Fatalf("expected WAV FilePreview audio, got %q (err=%q)", fpWAV.KindName, fpWAV.ErrText)
	}
	if !tt.HasText("clip.wav") || !tt.HasText("0:02") {
		t.Fatalf("expected fp-audio-card filename & duration 0:02, texts=%v", tt.Texts())
	}
	playBtnRect := requireButtonByAccessOrText(t, tt, tx.AgentAudioPlay())
	scrubRect := requireButtonByAccessOrText(t, tt, tx.AgentAudioPreviewSubtitle())
	if scrubRect.W < 100 || scrubRect.H < 16 {
		t.Fatalf("expected rendered fp-audio-scrub bar, got %+v", scrubRect)
	}

	// Verify audio waveform/scrub bar painted inside fp-audio-card cleanly.
	snapImg := tt.Image()
	basePx := snapImg.RGBAAt(int(scrubRect.X+1), int(scrubRect.Y+1))
	waveDiffs := 0
	for x := int(scrubRect.X + 4); x < int(scrubRect.X+scrubRect.W-4); x += 2 {
		for y := int(scrubRect.Y + 4); y < int(scrubRect.Y+scrubRect.H-4); y += 2 {
			if snapImg.RGBAAt(x, y) != basePx {
				waveDiffs++
			}
		}
	}
	if waveDiffs == 0 {
		t.Fatalf("expected non-uniform rendered waveform bars in fp-audio-scrub %+v", scrubRect)
	}

	// Toggle play & click scrub cleanly.
	tt.ClickAt(playBtnRect.X+playBtnRect.W/2, playBtnRect.Y+playBtnRect.H/2)
	tt.Frame()
	active, playing, _, dur, playErr := a.voice().AudioPlaybackState(wavPath)
	if playErr == "" {
		if !active || !playing || dur <= 0 || !a.voice().HasActiveAudioPlayback() {
			t.Fatalf("expected active audio playback after play click: active=%v playing=%v dur=%v", active, playing, dur)
		}
		requireButtonByAccessOrText(t, tt, tx.AgentAudioStop())
	}

	// Scrub to 75% position.
	tt.ClickAt(scrubRect.X+scrubRect.W*0.75, scrubRect.Y+scrubRect.H/2)
	tt.Frame()
	if playErr == "" {
		_, _, posAfterScrub, _, _ := a.voice().AudioPlaybackState(wavPath)
		if posAfterScrub <= 0 {
			t.Fatalf("expected positive seek position after scrubbing at 75%%, got %v", posAfterScrub)
		}
		click(t, tt, tx.AgentAudioStop())
		tt.Frame()
		if a.voice().HasActiveAudioPlayback() {
			t.Fatal("expected playback stopped after toggling fp-audio-play stop button")
		}
	}
}

// ============================================================================
// 2. Voice Recording (ΔH = 0, Cancel via Esc / Button, Finish, Audio Playback, Mic Denied)
// ============================================================================

func TestAgentM2MultimodalVoiceRecordingAndAudioPlayback(t *testing.T) {
	_, a, tt, _, sess, blkID := newM2AppHarness(t, nil)
	defer a.voice().StopAllAudioAndRecording()
	a.motion = int(kit.MotionOff)
	tx := a.msg()

	var (
		mu        sync.Mutex
		recorders []*mockVoiceRecorder
	)
	a.voice().RecorderFactory = func() voice.Recorder {
		rec := newMockVoiceRecorder(1600)
		mu.Lock()
		recorders = append(recorders, rec)
		mu.Unlock()
		return rec
	}

	// Baseline composer geometry (composer-bar height = 30px).
	inBefore, ok := tt.Find(tx.AgentComposerPlaceholder())
	if !ok {
		t.Fatalf("missing composer input %q", tx.AgentComposerPlaceholder())
	}
	attachBefore := requireButtonByAccessOrText(t, tt, tx.AgentAttachFiles())
	if attachBefore.H != 28 {
		t.Fatalf("expected 28px toolbar button inside 30px composer-bar, got %+v", attachBefore)
	}

	// Start recording via voice-btn-*.
	click(t, tt, tx.AgentVoiceRecord())
	tt.Frame()
	if !a.voice().VoiceIsRecording(blkID) {
		t.Fatal("expected a.codexVoiceIsRecording(blkID) == true after clicking voice-btn")
	}

	mu.Lock()
	rec1 := recorders[len(recorders)-1]
	mu.Unlock()
	rec1.SetProgress(1200*time.Millisecond, 0.72)
	tt.Advance(80 * time.Millisecond)
	tt.Frame()

	// Verify ΔH == 0 (30px bar height invariant), dot + clock + 18-bar wave + cancel + done visible.
	inDuring, ok := tt.Find(tx.AgentComposerPlaceholder())
	if !ok {
		t.Fatalf("missing composer input during recording")
	}
	if math.Abs(float64(inDuring.Y-inBefore.Y)) > 0.5 || math.Abs(float64(inDuring.H-inBefore.H)) > 0.5 {
		t.Fatalf("expected ΔH == 0 on composer-bar during voice recording: inBefore=%+v inDuring=%+v", inBefore, inDuring)
	}

	waveInfo, hasWave := tt.Access(tx.AgentVoiceRecording())
	if !hasWave || waveInfo.Bounds.W <= 24 || waveInfo.Bounds.H <= 0 || waveInfo.Bounds.H > 30 {
		t.Fatalf("expected visible voice-wave-* inside 30px bar, got ok=%v bounds=%+v", hasWave, waveInfo.Bounds)
	}
	cancelRect := requireButtonByAccessOrText(t, tt, tx.AgentVoiceCancel())
	doneRect := requireButtonByAccessOrText(t, tt, tx.AgentVoiceDone())
	if cancelRect.H > 30 || doneRect.H > 30 {
		t.Fatalf("expected voice controls <= 30px bar height: cancel=%+v done=%+v", cancelRect, doneRect)
	}
	barMidBaseline := attachBefore.Y + attachBefore.H/2
	if math.Abs(float64((doneRect.Y+doneRect.H/2)-barMidBaseline)) > 0.5 || math.Abs(float64((waveInfo.Bounds.Y+waveInfo.Bounds.H/2)-barMidBaseline)) > 0.5 {
		t.Fatalf("expected voice recording controls vertically aligned with 30px baseline bar: baselineMid=%.1f done=%+v wave=%+v", barMidBaseline, doneRect, waveInfo.Bounds)
	}

	// Verify voice-dot-* renders directly to the left of the timer clock inside the composer bar.
	clockRect, hasClock := tt.Find("00:01")
	if !hasClock || clockRect.W <= 0 {
		t.Fatalf("expected formatted recording clock 00:01, texts=%v", tt.Texts())
	}
	imgRec := tt.Image()
	bgSample := imgRec.RGBAAt(int(inDuring.X+2), int(inDuring.Y+2))
	dotPxCount := 0
	for x := int(clockRect.X) - 18; x < int(clockRect.X)-2; x++ {
		for y := int(clockRect.Y); y < int(clockRect.Y+clockRect.H); y++ {
			px := imgRec.RGBAAt(x, y)
			if px != bgSample && px.R > px.G+40 && px.R > px.B+40 {
				dotPxCount++
			}
		}
	}
	if dotPxCount == 0 {
		t.Fatalf("expected visible red voice-dot-* left of clock %+v", clockRect)
	}

	rec1Path := rec1.outPath
	if _, err := os.Stat(rec1Path); err != nil {
		t.Fatalf("expected active temp WAV file at %q: %v", rec1Path, err)
	}

	// Focus composer-in-* and cancel via ui.KeyEscape -> temp WAV removed, 0 chips added.
	tt.ClickAt(inDuring.X+24, inDuring.Y+12)
	tt.Frame()
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.voice().VoiceIsRecording(blkID) {
		t.Fatal("expected recording stopped after Escape in composer-in")
	}
	if _, err := os.Stat(rec1Path); !os.IsNotExist(err) {
		t.Fatalf("expected cancelled temp WAV removed from disk (%q), err=%v", rec1Path, err)
	}
	pv := a.chatCtrl().State.EnsurePaneView(blkID)
	if len(pv.Media) != 0 {
		t.Fatalf("expected 0 media chips after cancelled voice recording, got %+v", pv.Media)
	}

	// Also verify voice-cancel-* button works.
	click(t, tt, tx.AgentVoiceRecord())
	tt.Frame()
	mu.Lock()
	recCancelBtn := recorders[len(recorders)-1]
	mu.Unlock()
	cancelBtnPath := recCancelBtn.outPath
	click(t, tt, tx.AgentVoiceCancel())
	tt.Frame()
	if a.voice().VoiceIsRecording(blkID) {
		t.Fatal("expected recording stopped after clicking voice-cancel")
	}
	if _, err := os.Stat(cancelBtnPath); !os.IsNotExist(err) {
		t.Fatalf("expected temp WAV removed after voice-cancel button, err=%v", err)
	}

	// Record again and finish via voice-done-* -> MediaKindLocalAudio chip added with DurationMs > 0.
	click(t, tt, tx.AgentVoiceRecord())
	tt.Frame()
	mu.Lock()
	rec2 := recorders[len(recorders)-1]
	mu.Unlock()
	rec2.SetProgress(1600*time.Millisecond, 0.64)
	tt.Advance(40 * time.Millisecond)
	tt.Frame()
	click(t, tt, tx.AgentVoiceDone())
	tt.Frame()

	if a.voice().VoiceIsRecording(blkID) {
		t.Fatal("expected recording finished after clicking voice-done")
	}
	if len(pv.Media) != 1 || pv.Media[0].Kind != agentproto.MediaKindLocalAudio || pv.Media[0].DurationMs <= 0 {
		t.Fatalf("expected 1 MediaKindLocalAudio chip with DurationMs > 0, got %+v", pv.Media)
	}
	if !tt.HasText(tx.AgentVoiceNoteLabel()) {
		t.Fatalf("expected Voice note chip label rendered, texts=%v", tt.Texts())
	}

	// Toggle chip-play-* on voice note chip (Play -> Stop).
	audioPath := pv.Media[0].Path
	click(t, tt, tx.AgentAudioPlay())
	tt.Frame()
	active, playing, _, _, playErr := a.voice().AudioPlaybackState(audioPath)
	if !active {
		t.Fatalf("expected active voice chip playback state after clicking play (err=%q)", playErr)
	}
	if playErr == "" {
		if !playing || !a.voice().HasActiveAudioPlayback() {
			t.Fatalf("expected playing=true on voice chip playback: active=%v playing=%v", active, playing)
		}
		requireButtonByAccessOrText(t, tt, tx.AgentAudioStop())
		click(t, tt, tx.AgentAudioStop())
		tt.Frame()
		if a.voice().HasActiveAudioPlayback() {
			t.Fatal("expected chip-play stop to pause/stop active voice chip playback")
		}
		requireButtonByAccessOrText(t, tt, tx.AgentAudioPlay())
	} else {
		t.Logf("chip-play audio device unavailable in headless env: %s", playErr)
	}

	// Removing chip cleanly removes it from pv.media.
	rmLabel := tx.AgentRemoveAttachment() + " " + tx.AgentVoiceNoteLabel()
	click(t, tt, rmLabel)
	tt.Frame()
	if len(pv.Media) != 0 {
		t.Fatalf("expected voice chip removed after clicking %q, got %+v", rmLabel, pv.Media)
	}

	// Re-attach/record a voice note and start playback, then verify codexArchiveSession stops audio cleanly.
	click(t, tt, tx.AgentVoiceRecord())
	tt.Frame()
	mu.Lock()
	rec3 := recorders[len(recorders)-1]
	mu.Unlock()
	rec3.SetProgress(2000*time.Millisecond, 0.5)
	click(t, tt, tx.AgentVoiceDone())
	tt.Frame()
	click(t, tt, tx.AgentAudioPlay())
	tt.Frame()

	a.chatCtrl().AgentArchiveSession(sess.ID)
	tt.Frame()
	if a.voice().HasActiveAudioPlayback() || a.voice().VoiceIsRecording(blkID) {
		t.Fatal("expected archive/session cleanup to stop audio playback & recording")
	}

	// Also verify codexStopAllAudioAndRecording cancels active recording cleanly (simulating window OnClosed).
	click(t, tt, tx.AgentVoiceRecord())
	tt.Frame()
	mu.Lock()
	rec4 := recorders[len(recorders)-1]
	mu.Unlock()
	if !a.voice().VoiceIsRecording(blkID) {
		t.Fatal("expected recording active before codexStopAllAudioAndRecording")
	}
	rec4Path := rec4.outPath
	a.voice().StopAllAudioAndRecording()
	tt.Frame()
	if a.voice().VoiceIsRecording(blkID) {
		t.Fatal("expected codexStopAllAudioAndRecording to stop active recording")
	}
	if _, err := os.Stat(rec4Path); !os.IsNotExist(err) {
		t.Fatalf("expected active temp WAV cleaned up on window close stop, err=%v", err)
	}

	// Test pv.micDenied = true renders voice-denied-*, voice-open-settings-*, and dismiss button hides cleanly.
	pv.TriggerUI.MicDenied = true
	pv.TriggerUI.MicDeniedMsg = ""
	tt.Frame()
	if !tt.HasText(tx.AgentVoiceMicDenied()) {
		t.Fatalf("expected mic denied notice %q, texts=%v", tx.AgentVoiceMicDenied(), tt.Texts())
	}
	requireButtonByAccessOrText(t, tt, tx.AgentVoiceOpenSettings())
	dismissRect := requireButtonByAccessOrText(t, tt, tx.AgentRemoveChip())
	tt.ClickAt(dismissRect.X+dismissRect.W/2, dismissRect.Y+dismissRect.H/2)
	tt.Frame()
	if pv.TriggerUI.MicDenied || tt.HasText(tx.AgentVoiceMicDenied()) {
		t.Fatal("expected mic denied banner hidden after clicking dismiss")
	}
}

func settleBootstrapTurnIdle(t *testing.T, h *agentTestHarness, a *app, tt *testpreview.Tester, sessID string) {
	t.Helper()
	h.tr.emitNotify(context.Background(), "turn/completed", map[string]any{
		"threadId": "thr-m2",
		"turn":     map[string]any{"id": "turn-m2-1", "status": "completed", "items": []any{}},
	})
	waitForEventMatching(t, h, a, tt, func(ev agentproto.SessionEvent) bool {
		return ev.SessionID == sessID && (ev.Type == "session_idle" || ev.Type == "turn_completed")
	})
	tt.Frame()
}

// ============================================================================
// 3. Paste / Drop, Media-Only Turn Send & Mid-Turn Steer
// ============================================================================

func TestAgentM2MultimodalPasteDropMediaOnlySendAndSteer(t *testing.T) {
	var (
		mu         sync.Mutex
		turnStarts []json.RawMessage
		turnSteers []json.RawMessage
		turnSeq    int
	)
	h, a, tt, _, sess, blkID := newM2AppHarness(t, func(h *agentTestHarness, tr *testMockTransport, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, bool, error) {
		switch req.Method {
		case "turn/start":
			if strings.Contains(string(req.Params), "bootstrap turn") {
				return agentsvc.MockJSONRPCResponse{}, false, nil
			}
			var p struct {
				ThreadID string          `json:"threadId"`
				Input    json.RawMessage `json:"input"`
			}
			_ = json.Unmarshal(req.Params, &p)
			mu.Lock()
			turnSeq++
			turnID := fmt.Sprintf("turn-mm-%d", turnSeq)
			turnStarts = append(turnStarts, append([]byte(nil), req.Params...))
			mu.Unlock()

			b, _ := json.Marshal(map[string]any{
				"turn": map[string]any{
					"id":     turnID,
					"status": "inProgress",
					"items":  []any{},
				},
			})
			go func(tid, thr string) {
				time.Sleep(5 * time.Millisecond)
				tr.emitNotify(context.Background(), "turn/started", map[string]any{
					"threadId": thr,
					"turn":     map[string]any{"id": tid, "status": "inProgress", "items": []any{}},
				})
			}(turnID, p.ThreadID)
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, true, nil

		case "turn/steer":
			var p struct {
				ExpectedTurnID string `json:"expectedTurnId"`
			}
			_ = json.Unmarshal(req.Params, &p)
			mu.Lock()
			turnSteers = append(turnSteers, append([]byte(nil), req.Params...))
			mu.Unlock()
			b, _ := json.Marshal(map[string]any{"turnId": p.ExpectedTurnID})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, true, nil
		}
		return agentsvc.MockJSONRPCResponse{}, false, nil
	})
	defer a.voice().StopAllAudioAndRecording()
	a.motion = int(kit.MotionOff)
	settleBootstrapTurnIdle(t, h, a, tt, sess.ID)
	tx := a.msg()
	m2MultimodalSeedModels(a)

	tmpDir := t.TempDir()
	pngBytes := makeM2TestPNG(16, 12, color.RGBA{R: 35, G: 165, B: 225, A: 255})
	wavBytes := makeM2TestWAV(1500)
	localDropDoc := filepath.Join(tmpDir, "dropped-doc.md")
	localDropImg := filepath.Join(tmpDir, "dropped-shot.png")
	steerWAV := filepath.Join(tmpDir, "steer-voice.wav")
	if err := os.WriteFile(localDropDoc, []byte("# Dropped file\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(localDropImg, pngBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(steerWAV, makeM2TestWAV(1300), 0o644); err != nil {
		t.Fatal(err)
	}

	inRect, ok := tt.Find(tx.AgentComposerPlaceholder())
	if !ok {
		t.Fatalf("missing composer input")
	}
	tt.ClickAt(inRect.X+24, inRect.Y+12)
	tt.Frame()

	// 1) Paste transfer.PNG.
	tt.SetClipboardData(transfer.New(transfer.NewItem(transfer.Bytes(transfer.PNG, pngBytes))))
	tt.Command("paste")
	tt.Frame()
	pv := a.chatCtrl().State.EnsurePaneView(blkID)
	if len(pv.Media) != 1 || pv.Media[0].Kind != agentproto.MediaKindLocalImage {
		t.Fatalf("expected 1 localImage after transfer.PNG paste, got %+v", pv.Media)
	}

	// 2) Paste data:image/png;base64,...
	dataImgURI := "data:image/png;base64," + base64.StdEncoding.EncodeToString(pngBytes)
	tt.SetClipboardData(transfer.TextData(dataImgURI))
	tt.Command("paste")
	tt.Frame()
	if len(pv.Media) != 2 || pv.Media[1].Kind != agentproto.MediaKindLocalImage {
		t.Fatalf("expected 2nd localImage after data:image/png paste, got %+v", pv.Media)
	}

	// 3) Paste data:audio/wav;base64,...
	dataWavURI := "data:audio/wav;base64," + base64.StdEncoding.EncodeToString(wavBytes)
	tt.SetClipboardData(transfer.TextData(dataWavURI))
	tt.Command("paste")
	tt.Frame()
	if len(pv.Media) != 3 || pv.Media[2].Kind != agentproto.MediaKindLocalAudio {
		t.Fatalf("expected localAudio after data:audio/wav paste, got %+v", pv.Media)
	}

	// 4) Drop local file via OS DropFiles + combined URIList (URL + local File) drop payload.
	if !tt.DropFiles(inRect.X+12, inRect.Y+12, localDropDoc) {
		t.Fatal("expected DropFiles onto composer card to succeed")
	}
	tt.Frame()
	if len(pv.Media) != 4 || pv.Media[3].Kind != agentproto.MediaKindFile {
		t.Fatalf("expected file item after DropFiles, got %+v", pv.Media)
	}

	urlData, err := transfer.URLData("https://example.com/chart.png")
	if err != nil {
		t.Fatal(err)
	}
	fileData, err := transfer.FileData(localDropImg)
	if err != nil {
		t.Fatal(err)
	}
	combinedDrop := transfer.New(append(urlData.Items(), fileData.Items()...)...)
	attached, _, _ := a.chatCtrl().AgentAttachTransferData(blkID, combinedDrop)
	tt.Frame()
	if !attached || len(pv.Media) != 6 {
		t.Fatalf("expected URL image + local file attached via URIList transfer data (attached=%v), got len=%d: %+v", attached, len(pv.Media), pv.Media)
	}
	if pv.Media[4].Kind != agentproto.MediaKindLocalImage || filepath.Clean(pv.Media[4].Path) != filepath.Clean(localDropImg) {
		t.Fatalf("expected local dropped image at index 4, got %+v", pv.Media[4])
	}
	if pv.Media[5].Kind != agentproto.MediaKindImage || pv.Media[5].URL != "https://example.com/chart.png" {
		t.Fatalf("expected remote image URL at index 5, got %+v", pv.Media[5])
	}

	// Prepare exact media-only send set: [localImage(detail:"high"), localAudio, image(URL)] with empty text.
	pastedAudioPath := pv.Media[2].Path
	pv.Media = []agentproto.MediaInput{
		{
			Kind:   agentproto.MediaKindLocalImage,
			Path:   localDropImg,
			Name:   filepath.Base(localDropImg),
			Detail: agentproto.ImageDetailHigh,
		},
		{
			Kind:       agentproto.MediaKindLocalAudio,
			Path:       pastedAudioPath,
			Name:       "pasted-voice.wav",
			DurationMs: pv.Media[2].DurationMs,
		},
		{
			Kind: agentproto.MediaKindImage,
			URL:  "https://example.com/chart.png",
			Name: "chart.png",
		},
	}
	pv.Attachments = nil
	pv.Draft = ""
	tt.Frame()

	wantOptLabel := chat.AgentOptimisticMediaLabel("", pv.Media, nil)
	if wantOptLabel == "" {
		t.Fatal("expected non-empty optimistic media summary helper for regression check")
	}

	// Send with empty text!
	click(t, tt, tx.AgentSend())
	waitForEventMatching(t, h, a, tt, func(ev agentproto.SessionEvent) bool {
		return ev.SessionID == sess.ID && ev.Type == "turn_started"
	})
	tt.Frame()

	mu.Lock()
	if len(turnStarts) != 1 {
		mu.Unlock()
		t.Fatalf("expected 1 turn/start RPC, got %d", len(turnStarts))
	}
	startRaw := turnStarts[0]
	mu.Unlock()

	var parsedStart struct {
		Input []map[string]any `json:"input"`
	}
	if err := json.Unmarshal(startRaw, &parsedStart); err != nil {
		t.Fatalf("unmarshal captured turn/start: %v", err)
	}
	if len(parsedStart.Input) != 3 {
		t.Fatalf("expected 3 wire inputs (localImage, localAudio, image) and NO text input, got %d: %s", len(parsedStart.Input), string(startRaw))
	}
	var gotLocalImg, gotLocalAud, gotRemoteImg, gotText bool
	for _, in := range parsedStart.Input {
		typ, _ := in["type"].(string)
		switch typ {
		case "text":
			gotText = true
		case "localImage":
			gotLocalImg = true
			if in["detail"] != "high" {
				t.Fatalf("expected localImage detail=\"high\", got %+v", in)
			}
			if pStr, _ := in["path"].(string); filepath.Clean(pStr) != filepath.Clean(localDropImg) {
				t.Fatalf("expected localImage path %q, got %q", localDropImg, pStr)
			}
		case "localAudio":
			gotLocalAud = true
			if pStr, _ := in["path"].(string); filepath.Clean(pStr) != filepath.Clean(pastedAudioPath) {
				t.Fatalf("expected localAudio path %q, got %q", pastedAudioPath, pStr)
			}
		case "image":
			gotRemoteImg = true
			if uStr, _ := in["url"].(string); uStr != "https://example.com/chart.png" {
				t.Fatalf("expected remote image url %q, got %q", "https://example.com/chart.png", uStr)
			}
		}
	}
	if gotText || !gotLocalImg || !gotLocalAud || !gotRemoteImg {
		t.Fatalf("unexpected turn/start wire inputs (text=%v localImg=%v localAud=%v remoteImg=%v): %s", gotText, gotLocalImg, gotLocalAud, gotRemoteImg, string(startRaw))
	}

	// Rendered user timeline bubble must show user-att-img-* & user-audio-pill-*/user-audio-play-* without redundant optimistic plain text.
	if tt.HasText(wantOptLabel) {
		t.Fatalf("user bubble should hide redundant optimistic media label %q when media cards render, texts=%v", wantOptLabel, tt.Texts())
	}
	if !tt.HasText(tx.AgentImageDetailHigh()) {
		t.Fatalf("expected High detail badge on rendered user-att-img-*, texts=%v", tt.Texts())
	}
	requireButtonByAccessOrText(t, tt, filepath.Base(localDropImg))
	requireButtonByAccessOrText(t, tt, "chart.png")
	requireButtonByAccessOrText(t, tt, tx.AgentAudioPlay())
	requireButtonByAccessOrText(t, tt, tx.AgentPastedAudioLabel())

	// During active turn, attach audio without text -> click Queue -> click Steer in queue deck -> assert turn/steer carries localAudio cleanly.
	a.chatCtrl().AgentAttachFiles(blkID, steerWAV)
	tt.Frame()
	if len(pv.Media) != 1 || pv.Media[0].Kind != agentproto.MediaKindLocalAudio {
		t.Fatalf("expected steer audio attached, got %+v", pv.Media)
	}
	click(t, tt, tx.AgentQueueButton())
	pumpWithAdvance(h, a, tt, 100*time.Millisecond)
	click(t, tt, tx.AgentSteerButton())
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		pumpWithAdvance(h, a, tt, 10*time.Millisecond)
		mu.Lock()
		nSteer := len(turnSteers)
		mu.Unlock()
		if nSteer > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	mu.Lock()
	if len(turnSteers) != 1 {
		mu.Unlock()
		t.Fatalf("expected 1 turn/steer RPC, got %d", len(turnSteers))
	}
	steerRaw := turnSteers[0]
	mu.Unlock()

	var parsedSteer struct {
		Input []map[string]any `json:"input"`
	}
	if err := json.Unmarshal(steerRaw, &parsedSteer); err != nil {
		t.Fatalf("unmarshal captured turn/steer: %v", err)
	}
	if len(parsedSteer.Input) != 1 || parsedSteer.Input[0]["type"] != "localAudio" {
		t.Fatalf("expected media-only turn/steer with 1 localAudio input, got %s", string(steerRaw))
	}
	if pStr, _ := parsedSteer.Input[0]["path"].(string); filepath.Clean(pStr) != filepath.Clean(steerWAV) {
		t.Fatalf("expected steer localAudio path %q, got %q", steerWAV, pStr)
	}
}

// ============================================================================
// 4. Modality Mismatch Warning, Switch Model & Picker Badges
// ============================================================================

func TestAgentM2MultimodalModalityMismatchAndPickerBadges(t *testing.T) {
	_, a, tt, _, sess, blkID := newM2AppHarness(t, nil)
	defer a.voice().StopAllAudioAndRecording()
	a.motion = int(kit.MotionOff)
	tx := a.msg()
	m2MultimodalSeedModels(a)

	tmpDir := t.TempDir()
	pngPath := filepath.Join(tmpDir, "pic.png")
	wavPath := filepath.Join(tmpDir, "voice.wav")
	if err := os.WriteFile(pngPath, makeM2TestPNG(8, 8, color.RGBA{R: 255, G: 120, B: 60, A: 255}), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(wavPath, makeM2TestWAV(1000), 0o644); err != nil {
		t.Fatal(err)
	}

	pv := a.chatCtrl().State.EnsurePaneView(blkID)
	a.agentApplyModelOverride(tx, pv, "text-only")
	tt.Frame()

	// Attach PNG -> image modality mismatch + switch button appear.
	a.chatCtrl().AgentAttachFiles(blkID, pngPath)
	tt.Frame()
	wantImgWarn := tx.AgentModalityMismatch("Text Only", tx.AgentModalityImageWord())
	if !tt.HasText(wantImgWarn) {
		t.Fatalf("expected image modality mismatch warning %q, texts=%v", wantImgWarn, tt.Texts())
	}
	requireButtonByAccessOrText(t, tt, tx.AgentModalitySwitchModel())

	// Attach WAV -> audio mismatch takes precedence.
	a.chatCtrl().AgentAttachFiles(blkID, wavPath)
	tt.Frame()
	wantAudWarn := tx.AgentModalityMismatch("Text Only", tx.AgentModalityAudioWord())
	if !tt.HasText(wantAudWarn) {
		t.Fatalf("expected audio modality mismatch warning %q, texts=%v", wantAudWarn, tt.Texts())
	}

	// Click modality-switch-* -> selects omni-pro & clears mismatch warning.
	click(t, tt, tx.AgentModalitySwitchModel())
	tt.Frame()
	effModel := pv.PickerUI.ModelOverride
	if effModel == "" {
		if curSess, ok := a.chatCtrl().AgentFindSession(sess.ID); ok {
			effModel = curSess.UserSelection.Model
		}
	}
	if effModel != "omni-pro" {
		t.Fatalf("expected selected model updated to omni-pro, got pv=%q eff=%q", pv.PickerUI.ModelOverride, effModel)
	}
	if tt.HasText(wantAudWarn) || tt.HasText(wantImgWarn) || tt.HasText(tx.AgentModalitySwitchModel()) {
		t.Fatalf("expected modality-warn-* cleared after switching to omni-pro, texts=%v", tt.Texts())
	}

	// Open model/effort popover -> drill into model list.
	triggerLabel := "Omni Pro · " + tx.AgentEffortMedium()
	click(t, tt, triggerLabel)
	tt.Frame()
	drillBtn, ok := tt.AccessByRole(ui.RoleButton, "Omni Pro")
	if !ok {
		t.Fatalf("expected model-drill button for Omni Pro, access=%+v", tt.AccessAll())
	}
	tt.ClickAt(drillBtn.Bounds.X+drillBtn.Bounds.W/2, drillBtn.Bounds.Y+drillBtn.Bounds.H/2)
	tt.Frame()

	findOptionRow := func(label string) ui.Rect {
		for _, info := range tt.AccessAll() {
			if info.Role == ui.RoleOption && info.Name == label && info.Bounds.W > 0 {
				return info.Bounds
			}
		}
		t.Fatalf("missing model option row %q", label)
		return ui.Rect{}
	}
	rowTextOnly := findOptionRow("Text Only")
	rowVisionOnly := findOptionRow("Vision Only")
	rowOmniPro := findOptionRow("Omni Pro")

	var visBadges, audBadges []ui.Rect
	for _, info := range tt.AccessAll() {
		if info.Bounds.W <= 0 || info.Bounds.H <= 0 {
			continue
		}
		switch info.Name {
		case tx.AgentModalityVision():
			visBadges = append(visBadges, info.Bounds)
		case tx.AgentModalityAudio():
			audBadges = append(audBadges, info.Bounds)
		}
	}
	countInRow := func(row ui.Rect, boxes []ui.Rect) int {
		n := 0
		for _, b := range boxes {
			cy := b.Y + b.H/2
			if cy >= row.Y-2 && cy <= row.Y+row.H+2 {
				n++
			}
		}
		return n
	}
	if n := countInRow(rowTextOnly, visBadges) + countInRow(rowTextOnly, audBadges); n != 0 {
		t.Fatalf("expected 0 modality badges on Text Only row, got %d", n)
	}
	if countInRow(rowVisionOnly, visBadges) != 1 || countInRow(rowVisionOnly, audBadges) != 0 {
		t.Fatalf("expected only Vision badge on Vision Only row (vis=%v aud=%v row=%+v)", visBadges, audBadges, rowVisionOnly)
	}
	if countInRow(rowOmniPro, visBadges) != 1 || countInRow(rowOmniPro, audBadges) != 1 {
		t.Fatalf("expected Vision+Audio badges on Omni Pro row (vis=%v aud=%v row=%+v)", visBadges, audBadges, rowOmniPro)
	}

	// Verify model modality badges never overlap ⌘1..⌘4 shortcuts on any row.
	var hints []ui.Rect
	for i := 1; i <= 4; i++ {
		hr, ok := tt.Find(fmt.Sprintf("⌘%d", i))
		if !ok || hr.W <= 0 {
			t.Fatalf("expected shortcut hint ⌘%d in model picker, texts=%v", i, tt.Texts())
		}
		hints = append(hints, hr)
	}
	for _, b := range append(append([]ui.Rect(nil), visBadges...), audBadges...) {
		for idx, hr := range hints {
			if rectsOverlap(b, hr) {
				t.Fatalf("modality badge %+v overlaps shortcut hint ⌘%d %+v", b, idx+1, hr)
			}
		}
	}
}

// ============================================================================
// 5. Render Matrix (4 Snapshots), Live Locale Switch, Narrow Layout & MotionOff Idle
// ============================================================================

func TestAgentM2MultimodalRenderMatrixAndMotionOff(t *testing.T) {
	// Scenario A: Glass Dark — image + audio + file chips + modality warning + idle MotionOff zero frame loop.
	{
		h, a, tt, _, sess, blkID := newM2AppHarness(t, nil)
		defer a.voice().StopAllAudioAndRecording()
		a.material = 0
		a.prefs.Interface.Material = 0
		a.prefs.Interface.Scheme = 2
		tt.SetDark(true)
		a.motion = int(kit.MotionOff)
		tt.SetPreferences(ui.Preferences{ReduceMotion: false})
		settleBootstrapTurnIdle(t, h, a, tt, sess.ID)
		m2MultimodalSeedModels(a)

		tmpDir := t.TempDir()
		pngPath := filepath.Join(tmpDir, "preview.png")
		wavPath := filepath.Join(tmpDir, "memo.wav")
		mdPath := filepath.Join(tmpDir, "spec.md")
		if err := os.WriteFile(pngPath, makeM2TestPNG(20, 14, color.RGBA{R: 72, G: 132, B: 238, A: 255}), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(wavPath, makeM2TestWAV(1800), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(mdPath, []byte("# Design Spec\n"), 0o644); err != nil {
			t.Fatal(err)
		}

		pv := a.chatCtrl().State.EnsurePaneView(blkID)
		a.agentApplyModelOverride(a.msg(), pv, "text-only")
		a.chatCtrl().AgentAttachFiles(blkID, pngPath, wavPath, mdPath)
		pv.Media[0].Detail = agentproto.ImageDetailHigh
		tt.Frame()
		tt.Advance(200 * time.Millisecond)
		tt.Frame()

		// Steady-state MotionOff invariant: 0 pending frames and 0 pixel drift when idle.
		if tt.FramePending() {
			t.Fatal("expected zero steady-state frame invalidations under Animation Style: Off when idle")
		}
		idleImg := cloneTestRGBA(tt.Image())
		tt.Advance(450 * time.Millisecond)
		tt.Frame()
		if tt.FramePending() {
			t.Fatal("expected zero frame invalidations after 450ms idle under Animation Style: Off")
		}
		if diff := imageDiffCount(idleImg, tt.Image()); diff != 0 {
			t.Fatalf("expected 0 changed pixels across idle Animation Style: Off, got %d", diff)
		}

		saveMMRenderSnapshot(t, tt, "codex_mm_composer_chips_glass_dark.png")

		// Live en <-> zh-Hans switch updates chip tooltips/badges & modality switch labels immediately.
		a.setLanguage("zh-Hans")
		tt.Frame()
		txZh := a.msg()
		if !tt.HasText(txZh.AgentModalitySwitchModel()) {
			t.Fatalf("expected zh-Hans switch button %q after live switch, texts=%v", txZh.AgentModalitySwitchModel(), tt.Texts())
		}
		if _, hasPlayZh := tt.AccessByRole(ui.RoleButton, txZh.AgentAudioPlay()); !hasPlayZh {
			t.Fatalf("expected zh-Hans chip play label %q immediately after live switch", txZh.AgentAudioPlay())
		}

		a.setLanguage("en")
		tt.Frame()
		txEn := a.msg()
		if !tt.HasText(txEn.AgentModalitySwitchModel()) {
			t.Fatalf("expected en switch button after live switch back, texts=%v", tt.Texts())
		}
	}

	// Scenario B: Glass Light — ΔH = 0 live recording strip + 18-bar wave.
	{
		_, a, tt, _, _, blkID := newM2AppHarness(t, nil)
		defer a.voice().StopAllAudioAndRecording()
		a.material = 0
		a.prefs.Interface.Material = 0
		a.prefs.Interface.Scheme = 1
		tt.SetDark(false)
		a.motion = int(kit.MotionOff)
		rec := newMockVoiceRecorder(2500)
		a.voice().RecorderFactory = func() voice.Recorder { return rec }

		click(t, tt, a.msg().AgentVoiceRecord())
		tt.Frame()
		rec.SetProgress(2300*time.Millisecond, 0.72)
		tt.Advance(250 * time.Millisecond)
		tt.Frame()
		if !a.voice().VoiceIsRecording(blkID) {
			t.Fatal("expected active voice recording for glass light snapshot")
		}
		saveMMRenderSnapshot(t, tt, "codex_mm_voice_recording_glass_light.png")
	}

	// Scenario C: Classic Dark — timeline user bubble gallery + audio pill + FilePreview audio player side by side + en<->zh-Hans audio player check.
	{
		_, a, tt, _, sess, blkID := newM2AppHarness(t, nil)
		defer a.voice().StopAllAudioAndRecording()
		a.material = 1
		a.prefs.Interface.Material = 1
		a.prefs.Interface.Scheme = 2
		tt.SetDark(true)
		a.motion = int(kit.MotionOff)
		tt.SetSize(1280, 760)

		tmpDir := t.TempDir()
		imgPath := filepath.Join(tmpDir, "diagram.png")
		wavPath := filepath.Join(tmpDir, "briefing.wav")
		if err := os.WriteFile(imgPath, makeM2TestPNG(32, 24, color.RGBA{R: 88, G: 196, B: 142, A: 255}), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(wavPath, makeM2TestWAV(3200), 0o644); err != nil {
			t.Fatal(err)
		}

		sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
		sv.Items = append(sv.Items, &chat.AgentRenderItem{
			ID:     "u-mm-render-1",
			TurnID: "turn-mm-render-1",
			Kind:   "user",
			Media: []agentproto.MediaInput{
				{Kind: agentproto.MediaKindLocalImage, Path: imgPath, Name: "diagram.png", Detail: agentproto.ImageDetailHigh},
				{Kind: agentproto.MediaKindLocalAudio, Path: wavPath, Name: "briefing.wav", DurationMs: 3200},
			},
			Status:    "completed",
			Completed: true,
		})
		a.explorer().OpenFilePreviewFromBlock(blkID, tmpDir, kit.FilePreviewTarget{Path: wavPath})
		fp := waitForFilePreviewPath(t, a, tt, wavPath)
		if fp.KindName != "audio" {
			t.Fatalf("expected FilePreview audio open, got %q", fp.KindName)
		}
		tt.Frame()
		saveMMRenderSnapshot(t, tt, "codex_mm_timeline_and_audio_preview_classic_dark.png")

		// Verify live zh-Hans switch updates FilePreview audio subtitle & play labels.
		a.setLanguage("zh-Hans")
		tt.Frame()
		txZh := a.msg()
		if !tt.HasText(txZh.AgentAudioPreviewSubtitle()) {
			t.Fatalf("expected zh-Hans FilePreview audio subtitle %q, texts=%v", txZh.AgentAudioPreviewSubtitle(), tt.Texts())
		}
		a.setLanguage("en")
		tt.Frame()
	}

	// Scenario D: Classic Light Narrow 720x480 + zh-Hans + Animation Style: Off / ReduceMotion + zero overlap/clipping.
	{
		h, a, tt, _, sess, blkID := newM2AppHarness(t, nil)
		defer a.voice().StopAllAudioAndRecording()
		a.material = 1
		a.prefs.Interface.Material = 1
		a.prefs.Interface.Scheme = 1
		tt.SetDark(false)
		tt.SetSize(720, 480)
		a.motion = int(kit.MotionOff)
		tt.SetPreferences(ui.Preferences{ReduceMotion: true})
		settleBootstrapTurnIdle(t, h, a, tt, sess.ID)
		a.setLanguage("zh-Hans")
		m2MultimodalSeedModels(a)

		tmpDir := t.TempDir()
		pngPath := filepath.Join(tmpDir, "narrow-shot.png")
		wavPath := filepath.Join(tmpDir, "narrow-voice.wav")
		if err := os.WriteFile(pngPath, makeM2TestPNG(16, 12, color.RGBA{R: 230, G: 140, B: 50, A: 255}), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(wavPath, makeM2TestWAV(1400), 0o644); err != nil {
			t.Fatal(err)
		}

		pv := a.chatCtrl().State.EnsurePaneView(blkID)
		a.agentApplyModelOverride(a.msg(), pv, "text-only")
		a.chatCtrl().AgentAttachFiles(blkID, pngPath, wavPath)
		pv.Media[0].Detail = agentproto.ImageDetailOriginal
		tt.Frame()

		winRect := ui.Rect{X: 0, Y: 0, W: 720, H: 480}
		txZh := a.msg()
		if !tt.HasText(txZh.AgentModalitySwitchModel()) {
			t.Fatalf("expected narrow zh-Hans switch label rendered, texts=%v", tt.Texts())
		}

		var composerControls []ui.AccessInfo
		for _, info := range tt.AccessAll() {
			if info.Role == ui.RoleButton && info.Bounds.W > 0 && info.Bounds.H > 0 {
				if !rectContains(winRect, info.Bounds, 1.5) {
					t.Fatalf("button %q overflows 720x480 narrow window: %+v", info.Name, info.Bounds)
				}
				if info.Bounds.Y >= 260 {
					composerControls = append(composerControls, info)
				}
			}
		}
		for i := 0; i < len(composerControls); i++ {
			for j := i + 1; j < len(composerControls); j++ {
				if rectsOverlap(composerControls[i].Bounds, composerControls[j].Bounds) {
					t.Fatalf("narrow zh-Hans buttons overlap: %q (%+v) vs %q (%+v)",
						composerControls[i].Name, composerControls[i].Bounds,
						composerControls[j].Name, composerControls[j].Bounds)
				}
			}
		}

		if tt.FramePending() {
			t.Fatal("expected 0 pending frames under narrow zh-Hans MotionOff + ReduceMotion")
		}
		saveMMRenderSnapshot(t, tt, "codex_mm_narrow_zh_hans_motion_off.png")
	}
}
