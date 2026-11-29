package main

import (
	chat "kong/internal/ui/chat"
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/png"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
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
	filters := chat.AgentAttachmentOpenFilters(tx, true)
	if len(filters) < 5 {
		t.Fatalf("expected at least 5 desktop attachment filters, got %d", len(filters))
	}
	if mobileFilters := chat.AgentAttachmentOpenFilters(tx, false); mobileFilters != nil {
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
	a.chatCtrl().State.Panes = make(map[string]*chat.PaneView)
	dir := t.TempDir()
	movPath := filepath.Join(dir, "0-IMG_1234.MOV")
	mp4Path := filepath.Join(dir, "1-screen-recording.mp4")

	a.chatCtrl().AgentAttachFiles("blk-1", movPath, mp4Path)
	pv := a.chatCtrl().State.Panes["blk-1"]
	if pv == nil {
		t.Fatal("expected pane view to be created")
	}
	if len(pv.Media) != 2 {
		t.Fatalf("expected 2 attached video media items, got %d: %+v", len(pv.Media), pv.Media)
	}
	if pv.Media[0].Kind != agentproto.MediaKindFile || pv.Media[0].Path != movPath {
		t.Fatalf("media[0] = %+v, want MediaKindFile path %q", pv.Media[0], movPath)
	}
	if pv.Media[1].Kind != agentproto.MediaKindFile || pv.Media[1].Path != mp4Path {
		t.Fatalf("media[1] = %+v, want MediaKindFile path %q", pv.Media[1], mp4Path)
	}
	if !slices.Equal(pv.Attachments, []string{movPath, mp4Path}) {
		t.Fatalf("attachments = %v, want [%q %q]", pv.Attachments, movPath, mp4Path)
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

	if got := a.gwMgr().RemoteAttachmentStageTimeout(localServerID, []string{largeFile}, nil); got != 35*time.Second {
		t.Fatalf("local server timeout = %v, want 35s", got)
	}
	smallTimeout := a.gwMgr().RemoteAttachmentStageTimeout("remote-mac", []string{smallFile}, nil)
	if smallTimeout < 60*time.Second {
		t.Fatalf("remote small attachment timeout = %v, want >= 60s", smallTimeout)
	}
	largeTimeout := a.gwMgr().RemoteAttachmentStageTimeout("remote-mac", []string{largeFile}, nil)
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
	pv := a.chatCtrl().State.EnsurePaneView(blk.ID)
	pv.CompFocus.ComposerFocused = true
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
	a.chatCtrl().BindActivePaneToSession(s1.ID)
	tt.Frame()
	chatID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID

	a.server.Connected = true
	a.server.Status = kongproto.ServerStatus{Running: true, HostID: "mobile-client-host"}
	rec := kongproto.HostRecord{ID: "mac-host", Label: "Mac Host", Endpoints: []string{"unix://" + host.socket}}
	remoteStatus := host.status
	remoteStatus.HostID = "remote-mac-host"
	a.gw.Mu.Lock()
	a.gw.Hosts = []kongproto.HostRecord{rec}
	a.gw.Nodes["mac-host"] = &meshNodeState{ServerConnState: serverConnState{
		Record:        rec,
		Client:        host.client,
		Connected:     true,
		TransportKind: "p2p",
		Status:        remoteStatus,
	}}
	a.gw.Mu.Unlock()
	if !a.gwMgr().UsesGatewayFS("mac-host") || a.gwMgr().CanOpenInLocalHostShell("mac-host") {
		t.Fatal("mac-host should route through gateway filesystem")
	}

	payload := bytes.Repeat([]byte("0123456789abcdef"), 4096) // 64 KiB
	remoteVideo := filepath.Join(t.TempDir(), "mobile_voice_and_followup_demo.mp4")
	if err := os.WriteFile(remoteVideo, payload, 0o644); err != nil {
		t.Fatal(err)
	}

	a.explorer().OpenFilePreviewFromBlock(chatID, proj.RootPath, kit.FilePreviewTarget{
		ServerID: "mac-host",
		Path:     remoteVideo,
	})
	tt.Frame()

	blk := findTiledBlockByKind(a.wsCtrl().EnsureLayout(), a.wsCtrl().EnsureLayout().ActiveWindow(), blockKindFilePreview)
	if blk == nil {
		t.Fatal("missing preview block")
	}
	snap, ok := a.explorer().PreviewSnapshot(blk.ID)
	if !ok {
		t.Fatal("missing file preview pane")
	}
	if snap.KindName != "video" {
		t.Fatalf("remote video kind = %q, want video (err=%q)", snap.KindName, snap.ErrText)
	}
	if snap.LocalMediaPath == "" {
		t.Fatal("expected remote video to be cached locally")
	}
	if !strings.HasSuffix(snap.LocalMediaPath, ".mp4") {
		t.Fatalf("cached video path %q must preserve .mp4 extension for AVPlayer", snap.LocalMediaPath)
	}
	cachedBytes, err := os.ReadFile(snap.LocalMediaPath)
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
	firstCachePath := snap.LocalMediaPath
	a.explorer().OpenFilePreviewFromBlock(chatID, proj.RootPath, kit.FilePreviewTarget{
		ServerID: "mac-host",
		Path:     remoteVideo,
	})
	tt.Frame()
	snap, _ = a.explorer().PreviewSnapshot(blk.ID)
	if snap.KindName != "video" || snap.LocalMediaPath != firstCachePath {
		t.Fatalf("reopen cache miss: kind=%q path=%q want %q", snap.KindName, snap.LocalMediaPath, firstCachePath)
	}

	// Modifying the remote file invalidates the cache key and downloads fresh bytes.
	updatedPayload := append(bytes.Clone(payload), []byte("updated-frame")...)
	if err := os.WriteFile(remoteVideo, updatedPayload, 0o644); err != nil {
		t.Fatal(err)
	}
	a.explorer().OpenFilePreviewFromBlock(chatID, proj.RootPath, kit.FilePreviewTarget{
		ServerID: "mac-host",
		Path:     remoteVideo,
	})
	tt.Frame()
	snap, _ = a.explorer().PreviewSnapshot(blk.ID)
	if snap.KindName != "video" {
		t.Fatalf("updated remote video kind = %q, want video", snap.KindName)
	}
	if snap.LocalMediaPath == firstCachePath {
		t.Fatal("expected updated remote video to write a new cache entry")
	}
	gotUpdated, err := os.ReadFile(snap.LocalMediaPath)
	if err != nil || !bytes.Equal(gotUpdated, updatedPayload) {
		t.Fatalf("updated cache mismatch: err=%v len=%d want %d", err, len(gotUpdated), len(updatedPayload))
	}

	// Verify cache pruning removes oldest entries while keeping the newest file.
	cacheDir := filepath.Dir(snap.LocalMediaPath)
	oldTime := time.Now().Add(-time.Hour)
	_ = os.Chtimes(firstCachePath, oldTime, oldTime)
	kit.PruneRemoteMediaCache(cacheDir, snap.LocalMediaPath, int64(len(updatedPayload)), 1)
	if _, err := os.Stat(firstCachePath); !os.IsNotExist(err) {
		t.Fatalf("expected stale cache file %q to be pruned", firstCachePath)
	}
	if _, err := os.Stat(snap.LocalMediaPath); err != nil {
		t.Fatalf("expected active cache file %q to remain: %v", snap.LocalMediaPath, err)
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
	a.chatCtrl().BindActivePaneToSession(s1.ID)
	tt.Frame()
	chatID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID

	a.server.Connected = true
	a.server.Status = kongproto.ServerStatus{Running: true, HostID: "mobile-client-host"}
	rec := kongproto.HostRecord{ID: "mac-host", Label: "Mac Host", Endpoints: []string{"unix://" + host.socket}}
	remoteStatus := host.status
	remoteStatus.HostID = "remote-mac-host"
	a.gw.Mu.Lock()
	a.gw.Hosts = []kongproto.HostRecord{rec}
	a.gw.Nodes["mac-host"] = &meshNodeState{ServerConnState: serverConnState{
		Record:        rec,
		Client:        host.client,
		Connected:     true,
		TransportKind: "p2p",
		Status:        remoteStatus,
	}}
	a.gw.Mu.Unlock()

	remoteDir := t.TempDir()

	// 1. Remote Audio (.wav): cached locally, classified as fileKindAudio, metadata probed from cache.
	wavPath := filepath.Join(remoteDir, "voice_note.wav")
	wavBytes := makeMinimalPCM16WAV(16000, 16000) // 1s
	if err := os.WriteFile(wavPath, wavBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	a.explorer().OpenFilePreviewFromBlock(chatID, proj.RootPath, kit.FilePreviewTarget{ServerID: "mac-host", Path: wavPath})
	tt.Frame()
	blk := findTiledBlockByKind(a.wsCtrl().EnsureLayout(), a.wsCtrl().EnsureLayout().ActiveWindow(), blockKindFilePreview)
	snap, _ := a.explorer().PreviewSnapshot(blk.ID)
	if snap.KindName != "audio" {
		t.Fatalf("remote audio kind = %q, want audio (err=%q)", snap.KindName, snap.ErrText)
	}
	if !strings.HasSuffix(snap.LocalMediaPath, ".wav") {
		t.Fatalf("cached audio path = %q, want .wav suffix", snap.LocalMediaPath)
	}
	if meta := a.voice().ProbeAudioMeta(snap.LocalMediaPath); meta.Err != "" || meta.SampleRate != 16000 {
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
	if got := a.voice().ResolvedAudioSource("mac-host", wavPath2); got != wavPath2 {
		t.Fatalf("expected uncached remote audio to return raw path before fetch, got %q", got)
	}
	a.voice().ToggleAudioPlaybackForServer("mac-host", wavPath2)
	resolvedInline := a.voice().ResolvedAudioSource("mac-host", wavPath2)
	if resolvedInline == wavPath2 || !strings.HasSuffix(resolvedInline, ".wav") {
		t.Fatalf("expected remote inline audio to cache locally, got %q", resolvedInline)
	}
	a.voice().StopAudioPlayback()

	// 2. Remote PDF (.pdf): cached locally, classified as fileKindPDF, no Finder button.
	pdfPath := filepath.Join(remoteDir, "report.pdf")
	pdfBytes := []byte("%PDF-1.4\n1 0 obj\n<<>>\nendobj\ntrailer\n<<>>\n%%EOF\n")
	if err := os.WriteFile(pdfPath, pdfBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	a.explorer().OpenFilePreviewFromBlock(chatID, proj.RootPath, kit.FilePreviewTarget{ServerID: "mac-host", Path: pdfPath})
	tt.Frame()
	snap, _ = a.explorer().PreviewSnapshot(blk.ID)
	if snap.KindName != "pdf" {
		t.Fatalf("remote pdf kind = %q, want pdf (err=%q)", snap.KindName, snap.ErrText)
	}
	if !strings.HasSuffix(snap.LocalMediaPath, ".pdf") {
		t.Fatalf("cached pdf path = %q, want .pdf suffix", snap.LocalMediaPath)
	}
	if got, err := os.ReadFile(snap.LocalMediaPath); err != nil || !bytes.Equal(got, pdfBytes) {
		t.Fatalf("cached pdf mismatch: err=%v len=%d", err, len(got))
	}
	if tt.HasText(a.msg().FilePreviewRevealInFinder()) {
		t.Fatalf("remote pdf must not show Finder button: %v", tt.Texts())
	}

	// 3. Remote HTML (.html): classified as html with source content rendered in headless mode.
	htmlPath := filepath.Join(remoteDir, "preview.html")
	htmlBody := "<!doctype html><html><body><h1>Remote HTML</h1></body></html>"
	if err := os.WriteFile(htmlPath, []byte(htmlBody), 0o644); err != nil {
		t.Fatal(err)
	}
	a.explorer().OpenFilePreviewFromBlock(chatID, proj.RootPath, kit.FilePreviewTarget{ServerID: "mac-host", Path: htmlPath})
	tt.Frame()
	snap, _ = a.explorer().PreviewSnapshot(blk.ID)
	if snap.KindName != "html" || !tt.HasText("HTML") {
		t.Fatalf("remote html snap = %+v texts=%v", snap, tt.Texts())
	}

	// 4. Remote XML Plist (.plist): classified as config with parsed tree rendered.
	plistPath := filepath.Join(remoteDir, "Info.plist")
	plistBody := `<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0"><dict><key>CFBundleName</key><string>Kong</string></dict></plist>`
	if err := os.WriteFile(plistPath, []byte(plistBody), 0o644); err != nil {
		t.Fatal(err)
	}
	a.explorer().OpenFilePreviewFromBlock(chatID, proj.RootPath, kit.FilePreviewTarget{ServerID: "mac-host", Path: plistPath})
	tt.Frame()
	snap, _ = a.explorer().PreviewSnapshot(blk.ID)
	if snap.KindName != "config" || !tt.HasText("CFBundleName") || !tt.HasText("Kong") {
		t.Fatalf("remote plist snap = %+v texts=%v", snap, tt.Texts())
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
	a.explorer().OpenFilePreviewFromBlock(chatID, proj.RootPath, kit.FilePreviewTarget{ServerID: "mac-host", Path: imgPath})
	tt.Frame()
	snap, _ = a.explorer().PreviewSnapshot(blk.ID)
	if snap.KindName != "image" || !tt.HasText("8 × 6 px") {
		t.Fatalf("remote image = %+v texts=%v", snap, tt.Texts())
	}
}
