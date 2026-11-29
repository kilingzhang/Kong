//go:build !ios && !android

package main

import (
	"context"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/mobilevoice"
	"kong/internal/ui/kit"
)

type fakeMobileVoiceService struct {
	mu                   sync.Mutex
	available            bool
	engine               string
	preferredLocale      string
	speechAuth           bool
	reqGrant             bool
	prepLocale           string
	prepErr              error
	startErr             error
	recording            bool
	outPath              string
	meteringStatus       mobilevoice.Status
	transcript           string
	transcribeErr        error
	transcribeCh         chan struct{} // optional gate to observe transcribing phase
	transcribeCalls      int
	stopCalls            int
	cancelCalls          int
	closeCalls           int
	openSettingsCalls    int
	lastLocale           string
	lastPreferBuiltInMic bool
	lastContextualTerms  []string
}

func newReadyFakeMobileVoiceService(transcript string) *fakeMobileVoiceService {
	return &fakeMobileVoiceService{
		available:       true,
		engine:          "apple-speech-analyzer",
		preferredLocale: "zh-Hans-CN",
		speechAuth:      true,
		reqGrant:        true,
		prepLocale:      "zh-Hans-CN",
		meteringStatus:  mobilevoice.Status{Recording: true, Level: 0.62, Decibels: -18},
		transcript:      transcript,
	}
}

func (f *fakeMobileVoiceService) SpeechAvailable() (mobilevoice.SpeechCapability, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return mobilevoice.SpeechCapability{
		Available:       f.available,
		Engine:          f.engine,
		PreferredLocale: f.preferredLocale,
	}, nil
}

func (f *fakeMobileVoiceService) SpeechAuthorized() (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.speechAuth, nil
}

func (f *fakeMobileVoiceService) RequestSpeechPermission(context.Context) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.reqGrant {
		f.speechAuth = true
	}
	return f.reqGrant, nil
}

func (f *fakeMobileVoiceService) PrepareTranscription(_ context.Context, locale string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.prepErr != nil {
		return "", f.prepErr
	}
	if f.prepLocale != "" {
		return f.prepLocale, nil
	}
	if locale != "" {
		return locale, nil
	}
	return f.preferredLocale, nil
}

func (f *fakeMobileVoiceService) StartRecording(outPath string, _ int, preferBuiltInMic bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.startErr != nil {
		return f.startErr
	}
	f.recording = true
	f.outPath = outPath
	f.lastPreferBuiltInMic = preferBuiltInMic
	// Write a >44 byte placeholder WAV file so route-loss preservation & retry checks mirror real iOS behavior.
	_ = os.WriteFile(outPath, make([]byte, 128), 0o600)
	return nil
}

func (f *fakeMobileVoiceService) StopRecording() (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.recording = false
	f.stopCalls++
	return 1450, nil
}

func (f *fakeMobileVoiceService) CancelRecording() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.recording = false
	f.cancelCalls++
	if f.outPath != "" {
		_ = os.Remove(f.outPath)
	}
	return nil
}

func (f *fakeMobileVoiceService) Metering() (mobilevoice.Status, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	st := f.meteringStatus
	st.Recording = f.recording
	return st, nil
}

func (f *fakeMobileVoiceService) TranscribeFile(ctx context.Context, _ string, locale string, contextualTerms []string) (string, error) {
	f.mu.Lock()
	f.transcribeCalls++
	f.lastLocale = locale
	f.lastContextualTerms = append([]string(nil), contextualTerms...)
	ch := f.transcribeCh
	f.mu.Unlock()

	if ch != nil {
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-ch:
		}
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	if f.transcribeErr != nil {
		return "", f.transcribeErr
	}
	return f.transcript, nil
}

func (f *fakeMobileVoiceService) OpenAppSettings() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.openSettingsCalls++
	return nil
}

func (f *fakeMobileVoiceService) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closeCalls++
	return nil
}

func TestResolveVoiceTranscriptCommitCursorAndSpacing(t *testing.T) {
	// 1. Inserts at exact mid-draft cursor position (not blindly at end) with clean English spacing.
	res := resolveVoiceTranscriptCommit(
		voiceDraftSnapshot{blockID: "b1", ownerKey: "b1:s1", text: "Fix bug now", selStart: 4, selEnd: 4},
		"b1:s1",
		"Fix bug now",
		"the audio",
		"en-US",
	)
	if res.kind != voiceCommitOK || res.text != "Fix the audio bug now" {
		t.Fatalf("unexpected English cursor commit: %+v", res)
	}

	// 2. Replaces selected range cleanly.
	res = resolveVoiceTranscriptCommit(
		voiceDraftSnapshot{blockID: "b1", ownerKey: "b1:s1", text: "Replace old word", selStart: 8, selEnd: 11},
		"b1:s1",
		"Replace old word",
		"new",
		"en-US",
	)
	if res.kind != voiceCommitOK || res.text != "Replace new word" {
		t.Fatalf("unexpected selection replace commit: %+v", res)
	}

	// 3. Chinese text inserts cleanly WITHOUT injecting stray ASCII spaces.
	res = resolveVoiceTranscriptCommit(
		voiceDraftSnapshot{blockID: "b1", ownerKey: "b1:s1", text: "请帮我检查", selStart: 5, selEnd: 5},
		"b1:s1",
		"请帮我检查",
		"语音输入模块",
		"zh-Hans-CN",
	)
	if res.kind != voiceCommitOK || res.text != "请帮我检查语音输入模块" {
		t.Fatalf("expected no stray space in Chinese dictation commit, got %+v", res)
	}

	// 4. External edit while recording is preserved via prefix/suffix mapping (never overwritten).
	res = resolveVoiceTranscriptCommit(
		voiceDraftSnapshot{blockID: "b1", ownerKey: "b1:s1", text: "Hello world", selStart: 5, selEnd: 5},
		"b1:s1",
		"Hello [cite] world",
		"again",
		"en-US",
	)
	if res.kind != voiceCommitOK || !strings.Contains(res.text, "[cite]") || !strings.Contains(res.text, "again") {
		t.Fatalf("expected concurrent external edit preserved, got %+v", res)
	}

	// 5. Switched draft owner is rejected as stale.
	res = resolveVoiceTranscriptCommit(
		voiceDraftSnapshot{blockID: "b1", ownerKey: "b1:s1", text: "Hello", selStart: 5, selEnd: 5},
		"b1:s2",
		"Different thread",
		"transcript",
		"en-US",
	)
	if res.kind != voiceCommitStale {
		t.Fatalf("expected stale commit on switched session, got %+v", res)
	}

	// 6. Empty/whitespace transcript returns voiceCommitEmpty.
	res = resolveVoiceTranscriptCommit(
		voiceDraftSnapshot{blockID: "b1", ownerKey: "b1:s1", text: "Hello", selStart: 5, selEnd: 5},
		"b1:s1",
		"Hello",
		"   \n ",
		"en-US",
	)
	if res.kind != voiceCommitEmpty {
		t.Fatalf("expected empty commit on whitespace transcript, got %+v", res)
	}
}

func TestMobileVoiceDictationStateMachineRetryCancelAndInPlaceUI(t *testing.T) {
	a, _, _, _, blk, _ := newMobileAdaptiveTestApp(t, false)
	a.prefs.Interface.Language = "en"
	pv := a.agent.ensurePaneView(blk.ID)
	tx := a.msg()

	// 1. Speech permission denied surfaces structured error with Open Settings action and leaves draft intact.
	pv.draft = "Keep this"
	deniedSvc := newReadyFakeMobileVoiceService("")
	deniedSvc.speechAuth = false
	deniedSvc.reqGrant = false
	a.agent.mediaModals.voice.dictationServiceFactory = func() (mobilevoice.Service, error) {
		return deniedSvc, nil
	}
	a.agentStartVoiceDictation(blk.ID)
	if a.agentVoiceDictationPhase(blk.ID) != voicePhaseError || a.agent.mediaModals.voice.errorCode != voiceErrSpeechDenied || a.agent.mediaModals.voice.errorAction != voiceErrActionSettings {
		t.Fatalf("expected structured speech-denied error, got phase=%q code=%q action=%q", a.agent.mediaModals.voice.phase, a.agent.mediaModals.voice.errorCode, a.agent.mediaModals.voice.errorAction)
	}
	if pv.draft != "Keep this" {
		t.Fatalf("expected draft untouched on permission denial, got %q", pv.draft)
	}
	a.agentDismissVoiceError(blk.ID)
	if a.agentVoiceDictationPhase(blk.ID) != voicePhaseIdle {
		t.Fatalf("expected idle after dismissing error, got %q", a.agent.mediaModals.voice.phase)
	}

	// 2. Full record -> finalize -> transcribe flow inserts at exact cursor position & updates live metering!
	pv.draft = "Check  please"
	pv.triggerUI.composerSelStart = 6
	pv.triggerUI.composerSelEnd = 6
	pv.triggerUI.composerSelTracked = true
	okSvc := newReadyFakeMobileVoiceService("mobile voice")
	okSvc.prepLocale = "en-US"
	a.agent.mediaModals.voice.dictationServiceFactory = func() (mobilevoice.Service, error) {
		return okSvc, nil
	}
	a.agentStartVoiceDictation(blk.ID)
	if a.agentVoiceDictationPhase(blk.ID) != voicePhaseRecording {
		t.Fatalf("expected recording phase, got %q", a.agent.mediaModals.voice.phase)
	}
	// Polling levels actually reads live Metering() from native service (regression check for frozen waveform bug).
	lv := a.agentVoiceLevels(blk.ID)
	if lv[len(lv)-1] < 0.5 {
		t.Fatalf("expected live metering level > 0.5 in waveform buffer, got %v", lv[len(lv)-1])
	}
	a.agentFinishVoiceDictation(blk.ID)
	if a.agentVoiceDictationPhase(blk.ID) != voicePhaseIdle {
		t.Fatalf("expected idle after completed transcription, got %q (err=%q)", a.agent.mediaModals.voice.phase, a.agent.mediaModals.voice.errorCode)
	}
	if pv.draft != "Check mobile voice please" {
		t.Fatalf("expected cursor-inserted transcript, got %q", pv.draft)
	}
	if okSvc.stopCalls != 1 || okSvc.transcribeCalls != 1 || okSvc.closeCalls != 1 {
		t.Fatalf("expected stop=1 transcribe=1 close=1, got stop=%d transcribe=%d close=%d", okSvc.stopCalls, okSvc.transcribeCalls, okSvc.closeCalls)
	}

	// 3. Failed transcription retains WAV file and Retry re-transcribes WITHOUT re-recording!
	pv.draft = "Prefix:"
	pv.triggerUI.composerSelTracked = false
	failThenOkSvc := newReadyFakeMobileVoiceService("recovered words")
	failThenOkSvc.prepLocale = "en-US"
	failThenOkSvc.transcribeErr = errors.New("temporary speech error")
	a.agent.mediaModals.voice.dictationServiceFactory = func() (mobilevoice.Service, error) {
		return failThenOkSvc, nil
	}
	a.agentStartVoiceDictation(blk.ID)
	a.agentFinishVoiceDictation(blk.ID)
	if a.agentVoiceDictationPhase(blk.ID) != voicePhaseError || a.agent.mediaModals.voice.errorCode != voiceErrTranscriptionFailed || a.agent.mediaModals.voice.errorAction != voiceErrActionRetry {
		t.Fatalf("expected retryable transcription error, got phase=%q code=%q action=%q", a.agent.mediaModals.voice.phase, a.agent.mediaModals.voice.errorCode, a.agent.mediaModals.voice.errorAction)
	}
	retainedPath := a.agent.mediaModals.voice.retryWAVPath
	if retainedPath == "" {
		t.Fatal("expected failed transcription to retain WAV file for one-tap retry")
	}
	if _, err := os.Stat(retainedPath); err != nil {
		t.Fatalf("expected retained retry WAV file to exist: %v", err)
	}

	// Now succeed on Retry without starting a new recording!
	failThenOkSvc.transcribeErr = nil
	a.agentStartVoiceDictation(blk.ID)
	if a.agentVoiceDictationPhase(blk.ID) != voicePhaseIdle {
		t.Fatalf("expected idle after successful retry transcription, got %q", a.agent.mediaModals.voice.phase)
	}
	if pv.draft != "Prefix: recovered words" {
		t.Fatalf("expected retried transcript appended cleanly, got %q", pv.draft)
	}
	if failThenOkSvc.stopCalls != 1 {
		t.Fatalf("expected retry to reuse retained WAV without re-recording (stopCalls=1), got %d", failThenOkSvc.stopCalls)
	}
	if _, err := os.Stat(retainedPath); !os.IsNotExist(err) {
		t.Fatal("expected retained WAV file cleaned up after successful retry")
	}

	// 4. Compact resting capsule flips IN-PLACE (zero composer height jump, no cramped
	// 2-segment toggle, no Send button), and navigating to Session List docks the
	// expandable right-edge floating voice pill above the footer bar!
	pv.draft = ""
	pv.triggerUI.pendingTextReplace = nil
	pv.compFocus.composerFocused = false
	a.compactNavA.phoneOnSessionList = false
	liveSvc := newReadyFakeMobileVoiceService("done")
	a.agent.mediaModals.voice.dictationServiceFactory = func() (mobilevoice.Service, error) {
		return liveSvc, nil
	}
	prefs := ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: true}
	tt := ui.NewTesterWith(a.view, 393, 852, ui.TesterOptions{Preferences: prefs, Dark: true})
	tt.SetInsets(59, 0, 34, 0)
	tt.Frame()
	tt.Frame()

	// Capture compact resting composer height BEFORE tapping mic so we can verify zero height jump!
	micBefore, ok := tt.AccessByRole(ui.RoleButton, tx.AgentVoiceDictate())
	if !ok {
		t.Fatalf("expected compact capsule mic button %q before dictation, texts=%v", tx.AgentVoiceDictate(), tt.Texts())
	}
	restingTopY := micBefore.Bounds.Y

	// Compact resting capsule stays compact during dictation (in-place toolbar flip).
	a.agentToggleMobileVoice(blk.ID)
	tt.Frame()
	tt.Frame()

	cancelBtn, ok := tt.AccessByRole(ui.RoleButton, tx.AgentVoiceCancelDictation())
	if !ok {
		t.Fatalf("expected circular cancel button %q in in-place dictation toolbar, texts=%v", tx.AgentVoiceCancelDictation(), tt.Texts())
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, tx.AgentVoiceConfirmDictation()); !ok {
		t.Fatalf("expected circular confirm button %q in in-place dictation toolbar, texts=%v", tx.AgentVoiceConfirmDictation(), tt.Texts())
	}
	// Verify zero jarring height jump between resting capsule and active dictation capsule.
	if diffY := cancelBtn.Bounds.Y - restingTopY; diffY < -8 || diffY > 8 {
		t.Fatalf("expected in-place compact capsule dictation with zero height jump (restingY=%.1f, dictationY=%.1f)", restingTopY, cancelBtn.Bounds.Y)
	}
	if _, hasOldSeg := tt.AccessByRole(ui.RoleButton, tx.AgentVoiceAudioNote()); hasOldSeg {
		t.Fatal("active dictation toolbar must NOT render the cramped Voice note segment toggle")
	}
	if _, hasSend := tt.AccessByRole(ui.RoleButton, tx.AgentSend()); hasSend {
		t.Fatal("Send button must stay hidden while voice dictation is active")
	}

	// Seed rich waveform samples so visual snapshot verifies rounded-capsule waveform rendering.
	for i := range a.agent.mediaModals.voice.levels {
		a.agent.mediaModals.voice.levels[i] = float32(0.15 + 0.75*float64((i*7)%11)/10.0)
	}
	a.agent.mediaModals.voice.dictationStartedAt = time.Now().Add(-14 * time.Second)
	tt.Frame()
	if dir := strings.TrimSpace(os.Getenv("KONG_RENDER_DIR")); dir != "" {
		savePhoneSnapshotPNG(t, dir, "phone-voice-dictation-capsule-dark", tt)
	}

	// Navigating to Session List shows the collapsed right-edge docked pill flush to x=393;
	// tapping expands it to show Cancel, Return-to-thread, waveform, and Confirm!
	a.compactNavA.phoneOnSessionList = true
	tt.Frame()
	tt.Frame()
	expandBtn, ok := tt.AccessByRole(ui.RoleButton, tx.MobileVoiceExpandPill())
	if !ok {
		t.Fatalf("expected collapsed right-edge voice pill %q on Session List, texts=%v", tx.MobileVoiceExpandPill(), tt.Texts())
	}
	if expandBtn.Bounds.X+expandBtn.Bounds.W < 375 {
		t.Fatalf("expected collapsed voice pill docked flush to right screen edge (393pt), got %+v", expandBtn.Bounds)
	}
	if dir := strings.TrimSpace(os.Getenv("KONG_RENDER_DIR")); dir != "" {
		savePhoneSnapshotPNG(t, dir, "phone-voice-floating-pill-collapsed-dark", tt)
	}
	tt.ClickAt(expandBtn.Bounds.X+expandBtn.Bounds.W/2, expandBtn.Bounds.Y+expandBtn.Bounds.H/2)
	tt.Frame()
	tt.Frame()
	if dir := strings.TrimSpace(os.Getenv("KONG_RENDER_DIR")); dir != "" {
		savePhoneSnapshotPNG(t, dir, "phone-voice-floating-pill-expanded-dark", tt)
	}

	if _, ok := tt.AccessByRole(ui.RoleButton, tx.AgentVoiceCancelDictation()); !ok {
		t.Fatalf("expected Cancel button inside expanded right-edge voice pill, texts=%v", tt.Texts())
	}
	returnBtn, ok := tt.AccessByRole(ui.RoleButton, tx.MobileVoiceReturnToThread())
	if !ok {
		t.Fatalf("expected Return-to-thread target inside expanded right-edge voice pill, texts=%v", tt.Texts())
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, tx.AgentVoiceConfirmDictation()); !ok {
		t.Fatalf("expected Confirm button inside expanded right-edge voice pill, texts=%v", tt.Texts())
	}

	// Tapping target thread returns straight back to the active thread and collapses the pill.
	tt.ClickAt(returnBtn.Bounds.X+returnBtn.Bounds.W/2, returnBtn.Bounds.Y+returnBtn.Bounds.H/2)
	tt.Frame()
	if a.compactNavA.phoneOnSessionList {
		t.Fatal("expected tapping destination thread in expanded voice pill to navigate back to thread")
	}

	// 5. Canceling active dictation leaves draft clean and removes temp WAV.
	wavPath := a.agent.mediaModals.voice.dictationWAVPath
	a.agentCancelVoiceDictation(blk.ID)
	if a.agentVoiceIsDictating(blk.ID) {
		t.Fatal("expected dictation inactive after cancel")
	}
	if wavPath != "" {
		if _, err := os.Stat(wavPath); !os.IsNotExist(err) {
			t.Fatal("expected temp WAV removed on cancel")
		}
	}

	// 6. Background interruption transitions cleanly to retryable error state.
	bgSvc := newReadyFakeMobileVoiceService("ignored")
	a.agent.mediaModals.voice.dictationServiceFactory = func() (mobilevoice.Service, error) {
		return bgSvc, nil
	}
	a.agentStartVoiceDictation(blk.ID)
	gen := a.agent.mediaModals.voice.reqGeneration
	a.handleVoiceRecordingInterruption(blk.ID, gen, "background")
	if a.agentVoiceDictationPhase(blk.ID) != voicePhaseError || a.agent.mediaModals.voice.errorCode != voiceErrBackground {
		t.Fatalf("expected background interruption error, got phase=%q code=%q", a.agent.mediaModals.voice.phase, a.agent.mediaModals.voice.errorCode)
	}
	a.agentDismissVoiceError(blk.ID)

	// 7. Regression check: agentVoiceIsRecording("") must return true when audio-note recording is active.
	fakeRec := &fakeTestAudioRecorder{recording: true}
	a.agent.mediaModals.voice.blockID = blk.ID
	a.agent.mediaModals.voice.recorder = fakeRec
	if !a.agentVoiceIsRecording("") || !a.agentVoiceIsActive("") {
		t.Fatal("expected agentVoiceIsRecording(\"\") and agentVoiceIsActive(\"\") to return true when recording")
	}
	a.agent.mediaModals.voice.recorder = nil
	a.agent.mediaModals.voice.blockID = ""

	// 8. Verify polish improvements:
	//    (a) PreferBuiltInMic preference forwarding + contextual coding vocabulary extraction
	//    (b) Route-lost headphone unplug preserves recorded WAV & auto-transcribes instead of dropping
	//    (c) Speech permission denied routes "Open Settings" to native OpenAppSettings()
	//    (d) Final-30s recording cap warning countdown formatting
	a.prefs.Interface.VoicePreferBuiltInMic = true
	pv.draft = "Check AVAudioSession in Mobilevoice.swift"
	pv.triggerUI.composerSelStart = 5
	pv.triggerUI.composerSelEnd = 5
	pv.triggerUI.composerSelTracked = true
	routeSvc := newReadyFakeMobileVoiceService("quickly")
	routeSvc.prepLocale = "en-US"
	a.agent.mediaModals.voice.dictationServiceFactory = func() (mobilevoice.Service, error) {
		return routeSvc, nil
	}
	a.agentStartVoiceDictation(blk.ID)
	if !routeSvc.lastPreferBuiltInMic {
		t.Fatal("expected VoicePreferBuiltInMic=true forwarded to StartRecording")
	}
	// Simulate route-lost with finalized WAV on disk -> auto-transcribes & inserts incrementally!
	a.handleVoiceRecordingInterruption(blk.ID, a.agent.mediaModals.voice.reqGeneration, "route-lost")
	if a.agentVoiceDictationPhase(blk.ID) != voicePhaseIdle {
		t.Fatalf("expected route-lost with captured audio to auto-transcribe to idle, got %q", a.agent.mediaModals.voice.phase)
	}
	if pv.draft != "Check quickly AVAudioSession in Mobilevoice.swift" {
		t.Fatalf("expected incremental mid-draft commit on route-lost preservation, got %q", pv.draft)
	}
	if pv.triggerUI.pendingTextReplace == nil || !pv.triggerUI.pendingTextReplace.HasPre || pv.triggerUI.pendingTextReplace.Start != 5 || pv.triggerUI.pendingTextReplace.End != 5 {
		t.Fatalf("expected incremental pendingTextReplace preserving undo/caret, got %+v", pv.triggerUI.pendingTextReplace)
	}
	hasSwiftTerm, hasAVTerm := false, false
	for _, term := range routeSvc.lastContextualTerms {
		if term == "Mobilevoice.swift" {
			hasSwiftTerm = true
		}
		if term == "AVAudioSession" {
			hasAVTerm = true
		}
	}
	if !hasSwiftTerm || !hasAVTerm {
		t.Fatalf("expected coding vocabulary contextual terms (Mobilevoice.swift, AVAudioSession), got %v", routeSvc.lastContextualTerms)
	}

	// Speech denied routes OpenAppSettings directly to native service.
	a.agentOpenVoiceSettings(voiceErrSpeechDenied)
	if routeSvc.openSettingsCalls != 1 {
		t.Fatalf("expected voiceErrSpeechDenied to invoke native OpenAppSettings(), got %d calls", routeSvc.openSettingsCalls)
	}

	// Final-30s and final-10s countdown formatting & urgency levels.
	if txt, urg := formatVoiceRecordingClock(2*time.Minute + 15*time.Second); txt != "02:15" || urg != 0 {
		t.Fatalf("unexpected normal clock: %q urg=%d", txt, urg)
	}
	if txt, urg := formatVoiceRecordingClock(4*time.Minute + 40*time.Second); txt != "-0:20" || urg != 1 {
		t.Fatalf("unexpected warning clock: %q urg=%d", txt, urg)
	}
	if txt, urg := formatVoiceRecordingClock(4*time.Minute + 53*time.Second); txt != "-0:07" || urg != 2 {
		t.Fatalf("unexpected critical clock: %q urg=%d", txt, urg)
	}
}

type fakeTestAudioRecorder struct {
	recording bool
}

func (f *fakeTestAudioRecorder) Start(string) error     { f.recording = true; return nil }
func (f *fakeTestAudioRecorder) Stop() (int64, error)   { f.recording = false; return 1000, nil }
func (f *fakeTestAudioRecorder) Cancel() error          { f.recording = false; return nil }
func (f *fakeTestAudioRecorder) Level() float32         { return 0.3 }
func (f *fakeTestAudioRecorder) Elapsed() time.Duration { return 2 * time.Second }
func (f *fakeTestAudioRecorder) Recording() bool        { return f.recording }

// TestMobileVoiceAndFollowUpInteractiveVideo records a real 30fps Retina MP4
// walkthrough exercising every V1-V4 voice input interaction and Send button
// long-press Queue/Steer override via real touch events. Set KONG_VOICE_VIDEO_OUT
// to enable recording.
func TestMobileVoiceAndFollowUpInteractiveVideo(t *testing.T) {
	outPath := strings.TrimSpace(os.Getenv("KONG_VOICE_VIDEO_OUT"))
	if outPath == "" {
		t.Skip("set KONG_VOICE_VIDEO_OUT=/path/to/demo.mp4 to record interactive walkthrough video")
	}

	a, _, _, sess, blk, _ := newMobileAdaptiveTestApp(t, false)
	a.prefs.Interface.Language = "zh-Hans"
	a.motion = int(kit.MotionSnappy)
	a.compactNavA.phoneOnSessionList = false
	tx := a.msg()
	pv := a.agent.ensurePaneView(blk.ID)
	pv.draft = ""
	pv.triggerUI.pendingTextReplace = nil
	pv.compFocus.composerFocused = false

	// Dynamic speech-like metering service with controllable transcribing gate.
	var waveTick int
	svc := &dynamicVideoVoiceService{
		fakeMobileVoiceService: newReadyFakeMobileVoiceService("帮我把 Mobilevoice.swift 里的音频会话释放干净"),
		levelFn: func() float64 {
			waveTick++
			// Natural syllable cadence with pauses and speech bursts.
			cycle := waveTick % 26
			if cycle >= 21 {
				return 0.04
			}
			base := 0.22 + 0.52*float64((waveTick*5+3)%11)/10.0
			if cycle%4 == 0 {
				base = min(0.96, base+0.26)
			}
			return base
		},
	}
	a.agent.mediaModals.voice.dictationServiceFactory = func() (mobilevoice.Service, error) {
		return svc, nil
	}

	prefs := ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: false}
	tt := ui.NewTesterWith(a.view, 393, 852, ui.TesterOptions{Preferences: prefs, Dark: true})
	rec := startMobileVideo(t, tt, outPath, 393, 852, 2.0, true)
	rec.setInsets(59, 0, 34, 0)
	defer rec.close()

	// Helper: hold frames while keeping recording clock synced with simulated tester clock.
	holdSmooth := func(frames int) {
		for i := 0; i < frames; i++ {
			tt.Advance(33 * time.Millisecond)
			rec.captureFrame()
		}
	}

	// Scene 1: Compact resting capsule -> tap Mic -> in-place dictation bar (zero height jump) + live scrolling waveform.
	holdSmooth(24) // 0.8s resting capsule
	micBtn, ok := tt.AccessByRole(ui.RoleButton, tx.AgentVoiceDictate())
	if !ok {
		t.Fatalf("missing mic button %q", tx.AgentVoiceDictate())
	}
	restingTopY := micBtn.Bounds.Y
	rec.tapAt(micBtn.Bounds.X+micBtn.Bounds.W/2, micBtn.Bounds.Y+micBtn.Bounds.H/2, 2)
	// Sync dictation start time to Tester's simulated clock so timer ticks 00:00 -> 00:01 -> 00:02 cleanly!
	a.agent.mediaModals.voice.dictationStartedAt = tt.Now()
	holdSmooth(72) // ~2.4s live dancing waveform in compact capsule!

	cancelBtn, ok := tt.AccessByRole(ui.RoleButton, tx.AgentVoiceCancelDictation())
	if !ok {
		t.Fatalf("missing cancel button %q in dictation bar", tx.AgentVoiceCancelDictation())
	}
	if diffY := cancelBtn.Bounds.Y - restingTopY; diffY < -8 || diffY > 8 {
		t.Fatalf("compact capsule jumped vertically during dictation: restingY=%.1f dictationY=%.1f", restingTopY, cancelBtn.Bounds.Y)
	}

	// Scene 2: Tap Back -> Session List shows right-edge docked ear tab -> expand -> tap outside to collapse -> expand -> tap thread to return!
	backBtn, ok := tt.AccessByRole(ui.RoleButton, tx.NavBack())
	if !ok {
		t.Fatalf("missing back button %q", tx.NavBack())
	}
	rec.tapAt(backBtn.Bounds.X+backBtn.Bounds.W/2, backBtn.Bounds.Y+backBtn.Bounds.H/2, 26)
	holdSmooth(24) // Show collapsed right-edge ear tab above footer bar

	expandBtn, ok := tt.AccessByRole(ui.RoleButton, tx.MobileVoiceExpandPill())
	if !ok {
		t.Fatalf("missing collapsed right-edge voice pill %q on Session List", tx.MobileVoiceExpandPill())
	}
	rec.tapAt(expandBtn.Bounds.X+expandBtn.Bounds.W/2, expandBtn.Bounds.Y+expandBtn.Bounds.H/2, 34) // Watch expanded panel with 8-bar waveform!

	// Tap outside backdrop to collapse back cleanly.
	rec.tapAt(120, 380, 22)

	// Re-expand and tap target thread title to jump straight back into thread.
	expandBtn, ok = tt.AccessByRole(ui.RoleButton, tx.MobileVoiceExpandPill())
	if !ok {
		t.Fatalf("missing collapsed pill after outside tap")
	}
	rec.tapAt(expandBtn.Bounds.X+expandBtn.Bounds.W/2, expandBtn.Bounds.Y+expandBtn.Bounds.H/2, 20)
	returnBtn, ok := tt.AccessByRole(ui.RoleButton, tx.MobileVoiceReturnToThread())
	if !ok {
		t.Fatalf("missing return-to-thread button inside expanded pill")
	}
	rec.tapAt(returnBtn.Bounds.X+returnBtn.Bounds.W/2, returnBtn.Bounds.Y+returnBtn.Bounds.H/2, 22)

	// Scene 3: Tap Confirm (✓) -> visible "正在转写…" + spinner -> commit transcript & morph composer open!
	confirmBtn, ok := tt.AccessByRole(ui.RoleButton, tx.AgentVoiceConfirmDictation())
	if !ok {
		t.Fatalf("missing confirm button %q", tx.AgentVoiceConfirmDictation())
	}
	// Hold transcribing phase visibly for ~1.0s before committing.
	transGate := make(chan struct{})
	svc.transcribeCh = transGate
	a.agent.mediaModals.voice.dictationAsync = true
	rec.tapAt(confirmBtn.Bounds.X+confirmBtn.Bounds.W/2, confirmBtn.Bounds.Y+confirmBtn.Bounds.H/2, 2)
	holdSmooth(30) // 1.0s smooth "正在转写…" + orbit spinner!
	close(transGate)
	// Wait briefly for async commit goroutine to settle before rendering frames.
	for i := 0; i < 40 && a.agentVoiceDictationPhase(blk.ID) != voicePhaseIdle; i++ {
		time.Sleep(5 * time.Millisecond)
	}
	a.agent.mediaModals.voice.dictationAsync = false
	svc.transcribeCh = nil
	holdSmooth(36) // 1.2s watching capsule morph open with transcribed Chinese+English text!

	if !strings.Contains(pv.draft, "Mobilevoice.swift") {
		t.Fatalf("expected transcribed draft in composer, got %q", pv.draft)
	}

	// Scene 4: Second dictation -> simulate transcription failure -> inline error bar -> tap Retry (reuses WAV!) -> smart CJK append with zero stray space!
	svc.transcript = "，并补上回归测试"
	svc.transcribeErr = errors.New("temporary error")
	micBtn2, ok := tt.AccessByRole(ui.RoleButton, tx.AgentVoiceDictate())
	if !ok {
		t.Fatalf("missing mic button in expanded composer")
	}
	rec.tapAt(micBtn2.Bounds.X+micBtn2.Bounds.W/2, micBtn2.Bounds.Y+micBtn2.Bounds.H/2, 2)
	a.agent.mediaModals.voice.dictationStartedAt = tt.Now()
	holdSmooth(38) // ~1.2s recording with expanded read-only draft visible above!

	confirmBtn2, ok := tt.AccessByRole(ui.RoleButton, tx.AgentVoiceConfirmDictation())
	if !ok {
		t.Fatalf("missing confirm button in expanded composer")
	}
	rec.tapAt(confirmBtn2.Bounds.X+confirmBtn2.Bounds.W/2, confirmBtn2.Bounds.Y+confirmBtn2.Bounds.H/2, 26)
	holdSmooth(28) // Show inline error banner with Retry button

	// Clear mock error and tap Retry button — reuses retained WAV without re-recording!
	svc.transcribeErr = nil
	retryBtn, ok := tt.AccessByRole(ui.RoleButton, tx.AgentRetryAction())
	if !ok {
		t.Fatalf("missing Retry button in inline error banner, texts=%v", tt.Texts())
	}
	rec.tapAt(retryBtn.Bounds.X+retryBtn.Bounds.W/2, retryBtn.Bounds.Y+retryBtn.Bounds.H/2, 32)
	if !strings.HasSuffix(pv.draft, "释放干净，并补上回归测试") {
		t.Fatalf("expected clean CJK retry append with no stray space, got %q", pv.draft)
	}

	// Scene 5: Session running -> Long-press Queue Send button -> Bottom Action Sheet -> pick "立即引导" (Steer now)!
	sv := a.agent.ensureSessionView(sess.ID)
	sv.status = "running"
	for i := range a.agent.index.Sessions {
		if a.agent.index.Sessions[i].ID == sess.ID {
			a.agent.index.Sessions[i].Status = "running"
		}
	}
	holdSmooth(24) // Show running [■] [排队] button cluster

	queueBtn, ok := tt.AccessByRole(ui.RoleButton, tx.AgentQueueButton())
	if !ok {
		t.Fatalf("missing running Queue button %q", tx.AgentQueueButton())
	}
	qx := queueBtn.Bounds.X + queueBtn.Bounds.W/2
	qy := queueBtn.Bounds.Y + queueBtn.Bounds.H/2
	// Visible long-press hold (~650ms = 20 frames) opening the Queue/Steer bottom sheet.
	rec.touchOn = true
	rec.touchX, rec.touchY = qx, qy
	tt.FingerDown(qx, qy)
	holdSmooth(20)
	tt.FingerUp(qx, qy)
	rec.touchOn = false
	holdSmooth(32) // Watch spring bottom action sheet ("选择发送方式": 排队 ✓ / 立即引导)

	steerBtn, ok := tt.AccessByRole(ui.RoleButton, tx.AgentFollowUpSteerNowAction())
	if !ok {
		t.Fatalf("missing %q in follow-up bottom action sheet, texts=%v", tx.AgentFollowUpSteerNowAction(), tt.Texts())
	}
	rec.tapAt(steerBtn.Bounds.X+steerBtn.Bounds.W/2, steerBtn.Bounds.Y+steerBtn.Bounds.H/2, 28)
	holdSmooth(18)
}

type dynamicVideoVoiceService struct {
	*fakeMobileVoiceService
	levelFn func() float64
}

func (d *dynamicVideoVoiceService) Metering() (mobilevoice.Status, error) {
	st, err := d.fakeMobileVoiceService.Metering()
	if err == nil && d.levelFn != nil && st.Recording {
		st.Level = d.levelFn()
	}
	return st, err
}
