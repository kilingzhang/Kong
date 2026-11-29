package main

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/png"
	"kong/internal/agentproto"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/kongproto"
	"kong/locales"
)

func TestAgentAttachmentFileFiltersIncludeVideos(t *testing.T) {
	tx := locales.In("en")
	filters := agentAttachmentOpenFilters(tx, true)
	if len(filters) < 5 {
		t.Fatalf("expected at least 5 desktop attachment filters, got %d", len(filters))
	}
	if mobileFilters := agentAttachmentOpenFilters(tx, false); mobileFilters != nil {
		t.Fatalf("expected nil attachment filters on mobile so iOS/Android document pickers allow any file, got %+v", mobileFilters)
	}

	all := filters[0]
	for _, ext := range []string{"mp4", "mov", "m4v", "webm", "mkv", "avi"} {
		if !slices.Contains(all.Extensions, ext) {
			t.Fatalf("all-supported filter missing video extension %q: %v", ext, all.Extensions)
		}
	}
	if !slices.Contains(all.MIMETypes, "video/*") {
		t.Fatalf("all-supported filter missing video/* MIME type: %v", all.MIMETypes)
	}
	seen := make(map[string]struct{}, len(all.Extensions))
	for _, ext := range all.Extensions {
		if _, dup := seen[ext]; dup {
			t.Fatalf("all-supported filter contains duplicate extension %q", ext)
		}
		seen[ext] = struct{}{}
	}

	foundVideoFilter := false
	for _, f := range filters[1:] {
		if slices.Contains(f.MIMETypes, "video/*") {
			foundVideoFilter = true
			for _, ext := range []string{"mp4", "mov", "m4v"} {
				if !slices.Contains(f.Extensions, ext) {
					t.Fatalf("video filter missing %q: %v", ext, f.Extensions)
				}
			}
		}
	}
	if !foundVideoFilter {
		t.Fatalf("expected dedicated video/* attachment filter in %+v", filters)
	}
}

func TestAgentAttachVideoFilesFromPhotoLibrary(t *testing.T) {
	a := &app{}
	a.agent.panes = make(map[string]*agentPaneView)
	dir := t.TempDir()
	movPath := filepath.Join(dir, "0-IMG_1234.MOV")
	mp4Path := filepath.Join(dir, "1-screen-recording.mp4")

	a.agentAttachFiles("blk-1", movPath, mp4Path)
	pv := a.agent.panes["blk-1"]
	if pv == nil {
		t.Fatal("expected pane view to be created")
	}
	if len(pv.media) != 2 {
		t.Fatalf("expected 2 attached video media items, got %d: %+v", len(pv.media), pv.media)
	}
	if pv.media[0].Kind != agentproto.MediaKindFile || pv.media[0].Path != movPath {
		t.Fatalf("media[0] = %+v, want MediaKindFile path %q", pv.media[0], movPath)
	}
	if pv.media[1].Kind != agentproto.MediaKindFile || pv.media[1].Path != mp4Path {
		t.Fatalf("media[1] = %+v, want MediaKindFile path %q", pv.media[1], mp4Path)
	}
	if !slices.Equal(pv.attachments, []string{movPath, mp4Path}) {
		t.Fatalf("attachments = %v, want [%q %q]", pv.attachments, movPath, mp4Path)
	}
}

func TestRemoteFilePreviewFallsBackToLocalUnsentAttachment(t *testing.T) {
	a := &app{}
	dir := t.TempDir()
	localVideo := filepath.Join(dir, "0-clip.mp4")
	if err := os.WriteFile(localVideo, []byte("fake-mp4-payload"), 0o644); err != nil {
		t.Fatal(err)
	}

	fp := newFilePreviewPane()
	fp.serverID = "remote-mac"
	fp.path = localVideo
	fp.reloadDiskData(a)

	if fp.kind != fileKindVideo {
		t.Fatalf("expected local unsent video fallback to fileKindVideo when remote host unavailable, got kind=%v err=%q", fp.kind, fp.errText)
	}
	if fp.fileSize != int64(len("fake-mp4-payload")) {
		t.Fatalf("fileSize = %d, want %d", fp.fileSize, len("fake-mp4-payload"))
	}
}

func TestRemoteAttachmentStageTimeoutScalesWithFileSize(t *testing.T) {
	a := &app{}
	dir := t.TempDir()
	smallFile := filepath.Join(dir, "small.txt")
	if err := os.WriteFile(smallFile, []byte("hi"), 0o644); err != nil {
		t.Fatal(err)
	}
	largeFile := filepath.Join(dir, "video.mp4")
	f, err := os.Create(largeFile)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(40 << 20); err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	_ = f.Close()

	if got := a.remoteAttachmentStageTimeout(localServerID, []string{largeFile}, nil); got != 35*time.Second {
		t.Fatalf("local server timeout = %v, want 35s", got)
	}
	smallTimeout := a.remoteAttachmentStageTimeout("remote-mac", []string{smallFile}, nil)
	if smallTimeout < 60*time.Second {
		t.Fatalf("remote small attachment timeout = %v, want >= 60s", smallTimeout)
	}
	largeTimeout := a.remoteAttachmentStageTimeout("remote-mac", []string{largeFile}, nil)
	if largeTimeout <= smallTimeout {
		t.Fatalf("expected large 40 MiB video timeout (%v) > small timeout (%v)", largeTimeout, smallTimeout)
	}
	if largeTimeout > 5*time.Minute {
		t.Fatalf("remote attachment timeout = %v, want <= 5m cap", largeTimeout)
	}
}

func TestMobilePlusSheetShowsPhotosCameraAndFiles(t *testing.T) {
	a, _, _, _, blk, _ := newMobileAdaptiveTestApp(t, false)
	tx := a.msg()
	prefs := ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: true}
	tt := ui.NewTesterWith(a.view, 393, 852, ui.TesterOptions{Preferences: prefs, Dark: true})
	tt.SetScale(3)
	tt.SetInsets(59, 0, 34, 0)
	tt.Frame()
	tt.Frame()

	// 1. Paperclip button opens the Attachment sheet with photos, camera, files, and voice attachment (no quick-insert triggers).
	if err := tt.Click(tx.AgentAttachFiles()); err != nil {
		t.Fatalf("click composer attach button: %v", err)
	}
	tt.Frame()
	tt.Frame()

	for _, want := range []string{
		tx.AgentAttachPhotos(),
		tx.AgentAttachTakePhoto(),
		tx.AgentAttachChooseFiles(),
		tx.AgentVoiceAudioNote(),
	} {
		if _, ok := tt.AccessByRole(ui.RoleButton, want); !ok {
			t.Fatalf("missing mobile attachment sheet button %q, texts=%v", want, tt.Texts())
		}
	}
	for _, unexpected := range []string{
		tx.AgentComposerMentionFile(),
		tx.AgentComposerUseSkill(),
		tx.AgentComposerSlashCommand(),
	} {
		if _, ok := tt.AccessByRole(ui.RoleButton, unexpected); ok {
			t.Fatalf("unexpected quick-insert item %q inside attachment sheet", unexpected)
		}
	}

	// Dismiss attachment sheet by tapping backdrop above it.
	tt.FingerDown(196, 120)
	tt.Frame()
	tt.FingerUp(196, 120)
	tt.Frame()

	// 2. Focus composer to expose expanded toolbar -> Quick insert (/) button opens ONLY @ / $ / / (no attachment duplicates).
	pv := a.agent.ensurePaneView(blk.ID)
	pv.compFocus.composerFocused = true
	tt.Frame()
	tt.Frame()

	if err := tt.Click(tx.AgentComposerActionsLabel()); err != nil {
		t.Fatalf("click composer quick-insert button: %v", err)
	}
	tt.Frame()
	tt.Frame()

	for _, want := range []string{
		tx.AgentComposerMentionFile(),
		tx.AgentComposerUseSkill(),
		tx.AgentComposerSlashCommand(),
	} {
		if _, ok := tt.AccessByRole(ui.RoleButton, want); !ok {
			t.Fatalf("missing mobile quick-insert sheet button %q, texts=%v", want, tt.Texts())
		}
	}
	for _, unexpected := range []string{
		tx.AgentAttachPhotos(),
		tx.AgentAttachTakePhoto(),
		tx.AgentAttachChooseFiles(),
		tx.AgentVoiceAudioNote(),
	} {
		if _, ok := tt.AccessByRole(ui.RoleButton, unexpected); ok {
			t.Fatalf("unexpected duplicate attachment item %q inside quick-insert sheet", unexpected)
		}
	}
}

func TestRemoteVideoPreviewDownloadsAndCachesLocally(t *testing.T) {
	host := startPreviewTestHost(t)
	_, a, proj, s1, _, _, _, _, _ := setupFilePreviewAgentApp(t, "en")
	a.paneMaps.remoteMediaCacheDir = t.TempDir()
	tt := newTester(t, a)
	a.bindActivePaneToSession(s1.ID)
	tt.Frame()
	chatID := a.ensureLayout().activeWindow().FocusedBlockID

	a.server.connected = true
	a.server.status = kongproto.ServerStatus{Running: true, HostID: "mobile-client-host"}
	rec := kongproto.HostRecord{ID: "mac-host", Label: "Mac Host", Endpoints: []string{"unix://" + host.socket}}
	remoteStatus := host.status
	remoteStatus.HostID = "remote-mac-host"
	a.gw.mu.Lock()
	a.gw.hosts = []kongproto.HostRecord{rec}
	a.gw.nodes["mac-host"] = &meshNodeState{serverConnState: serverConnState{
		record:        rec,
		client:        host.client,
		connected:     true,
		transportKind: "p2p",
		status:        remoteStatus,
	}}
	a.gw.mu.Unlock()
	if !a.usesGatewayFS("mac-host") || a.canOpenInLocalHostShell("mac-host") {
		t.Fatal("mac-host should route through gateway filesystem")
	}

	payload := bytes.Repeat([]byte("0123456789abcdef"), 4096) // 64 KiB
	remoteVideo := filepath.Join(t.TempDir(), "mobile_voice_and_followup_demo.mp4")
	if err := os.WriteFile(remoteVideo, payload, 0o644); err != nil {
		t.Fatal(err)
	}

	a.openFilePreviewFromBlock(chatID, proj.RootPath, filePreviewTarget{
		ServerID: "mac-host",
		Path:     remoteVideo,
	})
	tt.Frame()

	blk := findTiledBlockByKind(a.ensureLayout(), a.ensureLayout().activeWindow(), blockKindFilePreview)
	if blk == nil {
		t.Fatal("missing preview block")
	}
	fp := a.paneMaps.filePreviews[blk.ID]
	if fp == nil {
		t.Fatal("missing file preview pane")
	}
	if fp.kind != fileKindVideo {
		t.Fatalf("remote video kind = %v, want fileKindVideo (err=%q)", fp.kind, fp.errText)
	}
	if fp.mediaView.localMediaPath == "" {
		t.Fatal("expected remote video to be cached locally")
	}
	if !strings.HasSuffix(fp.mediaView.localMediaPath, ".mp4") {
		t.Fatalf("cached video path %q must preserve .mp4 extension for AVPlayer", fp.mediaView.localMediaPath)
	}
	if fp.videoSourcePath() != fp.mediaView.localMediaPath {
		t.Fatalf("videoSourcePath() = %q, want %q", fp.videoSourcePath(), fp.mediaView.localMediaPath)
	}
	cachedBytes, err := os.ReadFile(fp.mediaView.localMediaPath)
	if err != nil {
		t.Fatalf("read cached video: %v", err)
	}
	if !bytes.Equal(cachedBytes, payload) {
		t.Fatalf("cached video bytes mismatch: got %d, want %d", len(cachedBytes), len(payload))
	}
	if tt.HasText(a.msg().FilePreviewBinaryTitle()) {
		t.Fatalf("remote video must not render binary fallback card: %v", tt.Texts())
	}
	if tt.HasText(a.msg().FilePreviewRevealInFinder()) {
		t.Fatalf("remote video preview must not render local Finder action: %v", tt.Texts())
	}

	// Reopening unchanged file reuses the same local cache path.
	firstCachePath := fp.mediaView.localMediaPath
	fp.reloadDiskData(a)
	if fp.kind != fileKindVideo || fp.mediaView.localMediaPath != firstCachePath {
		t.Fatalf("reopen cache miss: kind=%v path=%q want %q", fp.kind, fp.mediaView.localMediaPath, firstCachePath)
	}

	// Modifying the remote file invalidates the cache key and downloads fresh bytes.
	updatedPayload := append(bytes.Clone(payload), []byte("updated-frame")...)
	if err := os.WriteFile(remoteVideo, updatedPayload, 0o644); err != nil {
		t.Fatal(err)
	}
	fp.reloadDiskData(a)
	if fp.kind != fileKindVideo {
		t.Fatalf("updated remote video kind = %v, want fileKindVideo", fp.kind)
	}
	if fp.mediaView.localMediaPath == firstCachePath {
		t.Fatal("expected updated remote video to write a new cache entry")
	}
	gotUpdated, err := os.ReadFile(fp.mediaView.localMediaPath)
	if err != nil || !bytes.Equal(gotUpdated, updatedPayload) {
		t.Fatalf("updated cache mismatch: err=%v len=%d want %d", err, len(gotUpdated), len(updatedPayload))
	}

	// Verify cache pruning removes oldest entries while keeping the newest file.
	cacheDir := filepath.Dir(fp.mediaView.localMediaPath)
	oldTime := time.Now().Add(-time.Hour)
	_ = os.Chtimes(firstCachePath, oldTime, oldTime)
	pruneRemoteMediaCache(cacheDir, fp.mediaView.localMediaPath, int64(len(updatedPayload)), 1)
	if _, err := os.Stat(firstCachePath); !os.IsNotExist(err) {
		t.Fatalf("expected stale cache file %q to be pruned", firstCachePath)
	}
	if _, err := os.Stat(fp.mediaView.localMediaPath); err != nil {
		t.Fatalf("expected active cache file %q to remain: %v", fp.mediaView.localMediaPath, err)
	}
}

func makeMinimalPCM16WAV(sampleRate, numSamples int) []byte {
	dataLen := numSamples * 2
	var buf bytes.Buffer
	buf.WriteString("RIFF")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(36+dataLen))
	buf.WriteString("WAVE")
	buf.WriteString("fmt ")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(16))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(1)) // PCM
	_ = binary.Write(&buf, binary.LittleEndian, uint16(1)) // mono
	_ = binary.Write(&buf, binary.LittleEndian, uint32(sampleRate))
	_ = binary.Write(&buf, binary.LittleEndian, uint32(sampleRate*2))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(2))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(16))
	buf.WriteString("data")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(dataLen))
	buf.Write(make([]byte, dataLen))
	return buf.Bytes()
}

func TestRemoteRichMediaPreviewsAudioPDFHTMLPlistImage(t *testing.T) {
	host := startPreviewTestHost(t)
	_, a, proj, s1, _, _, _, _, _ := setupFilePreviewAgentApp(t, "en")
	a.paneMaps.remoteMediaCacheDir = t.TempDir()
	tt := newTester(t, a)
	a.bindActivePaneToSession(s1.ID)
	tt.Frame()
	chatID := a.ensureLayout().activeWindow().FocusedBlockID

	a.server.connected = true
	a.server.status = kongproto.ServerStatus{Running: true, HostID: "mobile-client-host"}
	rec := kongproto.HostRecord{ID: "mac-host", Label: "Mac Host", Endpoints: []string{"unix://" + host.socket}}
	remoteStatus := host.status
	remoteStatus.HostID = "remote-mac-host"
	a.gw.mu.Lock()
	a.gw.hosts = []kongproto.HostRecord{rec}
	a.gw.nodes["mac-host"] = &meshNodeState{serverConnState: serverConnState{
		record:        rec,
		client:        host.client,
		connected:     true,
		transportKind: "p2p",
		status:        remoteStatus,
	}}
	a.gw.mu.Unlock()

	remoteDir := t.TempDir()

	// 1. Remote Audio (.wav): cached locally, classified as fileKindAudio, metadata probed from cache.
	wavPath := filepath.Join(remoteDir, "voice_note.wav")
	wavBytes := makeMinimalPCM16WAV(16000, 16000) // 1s
	if err := os.WriteFile(wavPath, wavBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	a.openFilePreviewFromBlock(chatID, proj.RootPath, filePreviewTarget{ServerID: "mac-host", Path: wavPath})
	tt.Frame()
	blk := findTiledBlockByKind(a.ensureLayout(), a.ensureLayout().activeWindow(), blockKindFilePreview)
	fp := a.paneMaps.filePreviews[blk.ID]
	if fp.kind != fileKindAudio {
		t.Fatalf("remote audio kind = %v, want fileKindAudio (err=%q)", fp.kind, fp.errText)
	}
	if !strings.HasSuffix(fp.mediaView.localMediaPath, ".wav") {
		t.Fatalf("cached audio path = %q, want .wav suffix", fp.mediaView.localMediaPath)
	}
	if meta := a.agentProbeAudioMeta(fp.mediaSourcePath()); meta.Err != "" || meta.SampleRate != 16000 {
		t.Fatalf("probed cached remote audio = %+v, want 16000 Hz with no error", meta)
	}
	if tt.HasText(a.msg().FilePreviewBinaryTitle()) {
		t.Fatalf("remote audio rendered binary fallback: %v", tt.Texts())
	}

	// Verify inline remote audio helper caches remote path on demand.
	wavPath2 := filepath.Join(remoteDir, "inline_voice.wav")
	if err := os.WriteFile(wavPath2, wavBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	if got := a.agentResolvedAudioSource("mac-host", wavPath2); got != wavPath2 {
		t.Fatalf("expected uncached remote audio to return raw path before fetch, got %q", got)
	}
	a.agentToggleAudioPlaybackForServer("mac-host", wavPath2)
	resolvedInline := a.agentResolvedAudioSource("mac-host", wavPath2)
	if resolvedInline == wavPath2 || !strings.HasSuffix(resolvedInline, ".wav") {
		t.Fatalf("expected remote inline audio to cache locally, got %q", resolvedInline)
	}
	a.agentStopAudioPlayback()

	// 2. Remote PDF (.pdf): cached locally, classified as fileKindPDF, no Finder button.
	pdfPath := filepath.Join(remoteDir, "report.pdf")
	pdfBytes := []byte("%PDF-1.4\n1 0 obj\n<<>>\nendobj\ntrailer\n<<>>\n%%EOF\n")
	if err := os.WriteFile(pdfPath, pdfBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	a.openFilePreviewFromBlock(chatID, proj.RootPath, filePreviewTarget{ServerID: "mac-host", Path: pdfPath})
	tt.Frame()
	if fp.kind != fileKindPDF {
		t.Fatalf("remote pdf kind = %v, want fileKindPDF (err=%q)", fp.kind, fp.errText)
	}
	if !strings.HasSuffix(fp.mediaView.localMediaPath, ".pdf") {
		t.Fatalf("cached pdf path = %q, want .pdf suffix", fp.mediaView.localMediaPath)
	}
	if got, err := os.ReadFile(fp.mediaView.localMediaPath); err != nil || !bytes.Equal(got, pdfBytes) {
		t.Fatalf("cached pdf mismatch: err=%v len=%d", err, len(got))
	}
	if tt.HasText(a.msg().FilePreviewRevealInFinder()) {
		t.Fatalf("remote pdf must not show Finder button: %v", tt.Texts())
	}

	// 3. Remote HTML (.html): classified as fileKindHTML with text ready for LoadHTML.
	htmlPath := filepath.Join(remoteDir, "preview.html")
	htmlBody := "<!doctype html><html><body><h1>Remote HTML</h1></body></html>"
	if err := os.WriteFile(htmlPath, []byte(htmlBody), 0o644); err != nil {
		t.Fatal(err)
	}
	a.openFilePreviewFromBlock(chatID, proj.RootPath, filePreviewTarget{ServerID: "mac-host", Path: htmlPath})
	tt.Frame()
	if fp.kind != fileKindHTML || !fp.richView.htmlPreviewMode {
		t.Fatalf("remote html = kind %v mode %v, want fileKindHTML+preview", fp.kind, fp.richView.htmlPreviewMode)
	}
	if fp.textContent != htmlBody {
		t.Fatalf("remote html textContent = %q, want %q", fp.textContent, htmlBody)
	}

	// 4. Remote XML Plist (.plist): classified as fileKindConfig with parsed tree.
	plistPath := filepath.Join(remoteDir, "Info.plist")
	plistBody := `<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0"><dict><key>CFBundleName</key><string>Kong</string></dict></plist>`
	if err := os.WriteFile(plistPath, []byte(plistBody), 0o644); err != nil {
		t.Fatal(err)
	}
	a.openFilePreviewFromBlock(chatID, proj.RootPath, filePreviewTarget{ServerID: "mac-host", Path: plistPath})
	tt.Frame()
	if fp.kind != fileKindConfig || fp.richView.configData == nil || fp.richView.configData.Err != "" {
		t.Fatalf("remote plist = kind %v config %+v", fp.kind, fp.richView.configData)
	}

	// 5. Remote Image (.png): loaded via fast binary stream.
	imgPath := filepath.Join(remoteDir, "shot.png")
	im := image.NewRGBA(image.Rect(0, 0, 8, 6))
	im.Set(0, 0, color.RGBA{R: 12, G: 120, B: 240, A: 255})
	var pngBuf bytes.Buffer
	if err := png.Encode(&pngBuf, im); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(imgPath, pngBuf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	a.openFilePreviewFromBlock(chatID, proj.RootPath, filePreviewTarget{ServerID: "mac-host", Path: imgPath})
	tt.Frame()
	if fp.kind != fileKindImage || fp.mediaView.imgW != 8 || fp.mediaView.imgH != 6 {
		t.Fatalf("remote image = kind %v %dx%d, want fileKindImage 8x6 (err=%q)", fp.kind, fp.mediaView.imgW, fp.mediaView.imgH, fp.errText)
	}
}
