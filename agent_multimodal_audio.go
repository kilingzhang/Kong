package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/audio"
	_ "github.com/egoist/mygo/audio/aac"
	_ "github.com/egoist/mygo/audio/flac"
	_ "github.com/egoist/mygo/audio/mp3"
	_ "github.com/egoist/mygo/audio/mp4"
	_ "github.com/egoist/mygo/audio/vorbis"
	"github.com/egoist/mygo/plugins/permissionflow"

	"kong/internal/agentsvc"
)

const (
	agentAudioMetaCacheLimit = 256
	agentVoiceWaveBars       = 18
	agentVoiceSampleInterval = 70 * time.Millisecond
)

var agentTempFileSeq atomic.Uint64

// codexVoiceRecorder captures microphone audio into a WAV file.
type agentVoiceRecorder interface {
	Start(outWAVPath string) error
	Stop() (durationMs int64, err error)
	Cancel() error
	Level() float32 // normalized smoothed RMS [0..1]
	Elapsed() time.Duration
	Recording() bool
}

// codexAudioMeta holds cached metadata probed for a local audio file or data URI.
type agentAudioMeta struct {
	Duration   time.Duration
	SampleRate int
	Channels   int
	Format     string
	SizeBytes  int64
	ModTime    int64
	Err        string
}

type agentAudioPlaybackState struct {
	mu      sync.Mutex
	source  string
	player  *audio.Player
	offEnd  func()
	playing bool
	ended   bool
	pos     time.Duration
	dur     time.Duration
	errMsg  string
}

type agentVoiceState struct {
	blockID       string
	outPath       string
	recorder      agentVoiceRecorder
	levels        [agentVoiceWaveBars]float32
	lastSample    time.Time
	reqGeneration uint64
	guideCancel   context.CancelFunc
}

func (v *agentVoiceState) cancelGuide() {
	if v != nil && v.guideCancel != nil {
		v.guideCancel()
		v.guideCancel = nil
	}
}

func agentIsImagePath(p string) bool {
	return agentsvc.IsImageAttachmentExt(p) || strings.EqualFold(filepath.Ext(strings.TrimSpace(p)), ".svg")
}

func agentIsRasterImagePath(p string) bool {
	return agentsvc.IsImageAttachmentExt(p)
}

func agentIsAudioPath(p string) bool {
	return agentsvc.IsAudioAttachmentExt(p)
}

func agentClampUnitFloat32(v float32) float32 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func decodeAgentDataURI(raw string) (mimeType string, ext string, isImage bool, isAudio bool, data []byte, ok bool) {
	trimmed := strings.TrimSpace(raw)
	if len(trimmed) < 5 || !strings.EqualFold(trimmed[:5], "data:") {
		return "", "", false, false, nil, false
	}
	header, payload, found := strings.Cut(trimmed[5:], ",")
	if !found {
		return "", "", false, false, nil, false
	}
	parts := strings.Split(header, ";")
	mimeType = strings.ToLower(strings.TrimSpace(parts[0]))
	hasBase64 := false
	for _, p := range parts[1:] {
		if strings.EqualFold(strings.TrimSpace(p), "base64") {
			hasBase64 = true
			break
		}
	}
	if !hasBase64 || mimeType == "" || strings.TrimSpace(payload) == "" {
		return "", "", false, false, nil, false
	}
	switch mimeType {
	case "image/png":
		ext, isImage = ".png", true
	case "image/jpeg", "image/jpg":
		ext, isImage = ".jpg", true
	case "image/webp":
		ext, isImage = ".webp", true
	case "image/gif":
		ext, isImage = ".gif", true
	case "image/bmp", "image/x-bmp":
		ext, isImage = ".bmp", true
	case "image/tiff":
		ext, isImage = ".tif", true
	case "audio/wav", "audio/x-wav", "audio/wave", "audio/vnd.wave":
		ext, isAudio = ".wav", true
	case "audio/mpeg", "audio/mp3":
		ext, isAudio = ".mp3", true
	case "audio/mp4", "audio/m4a", "audio/x-m4a":
		ext, isAudio = ".m4a", true
	case "audio/aac", "audio/x-aac":
		ext, isAudio = ".aac", true
	case "audio/ogg", "audio/vorbis":
		ext, isAudio = ".ogg", true
	case "audio/flac", "audio/x-flac":
		ext, isAudio = ".flac", true
	default:
		return mimeType, "", false, false, nil, false
	}

	cleaned := strings.Map(func(r rune) rune {
		if r == '\r' || r == '\n' || r == ' ' || r == '\t' {
			return -1
		}
		return r
	}, payload)
	decoded, err := base64.StdEncoding.DecodeString(cleaned)
	if err != nil {
		decoded, err = base64.RawStdEncoding.DecodeString(cleaned)
		if err != nil {
			return "", "", false, false, nil, false
		}
	}
	if len(decoded) == 0 {
		return "", "", false, false, nil, false
	}
	return mimeType, ext, isImage, isAudio, decoded, true
}

func agentDecoderDuration(dec audio.Decoder) time.Duration {
	if dec == nil {
		return 0
	}
	sr := dec.SampleRate()
	frames := dec.Len()
	if sr <= 0 || frames <= 0 {
		return 0
	}
	return time.Duration(float64(frames) * float64(time.Second) / float64(sr))
}

func (a *app) agentGetCachedAudioMeta(key string) (agentAudioMeta, bool) {
	if a == nil {
		return agentAudioMeta{}, false
	}
	a.agent.audioMetaMu.Lock()
	defer a.agent.audioMetaMu.Unlock()
	if a.agent.audioMetaCache == nil {
		return agentAudioMeta{}, false
	}
	m, ok := a.agent.audioMetaCache[key]
	return m, ok
}

func (a *app) agentPutCachedAudioMeta(key string, meta agentAudioMeta) {
	if a == nil || key == "" {
		return
	}
	a.agent.audioMetaMu.Lock()
	defer a.agent.audioMetaMu.Unlock()
	if a.agent.audioMetaCache == nil {
		a.agent.audioMetaCache = make(map[string]agentAudioMeta)
	}
	if len(a.agent.audioMetaCache) >= agentAudioMetaCacheLimit {
		for k := range a.agent.audioMetaCache {
			if k != key {
				delete(a.agent.audioMetaCache, k)
				break
			}
		}
	}
	a.agent.audioMetaCache[key] = meta
}

func (a *app) agentProbeAudioMeta(path string) agentAudioMeta {
	key := strings.TrimSpace(path)
	if key == "" {
		return agentAudioMeta{Err: "empty audio path"}
	}

	if len(key) >= 11 && strings.EqualFold(key[:11], "data:audio/") {
		if cached, ok := a.agentGetCachedAudioMeta(key); ok {
			return cached
		}
		_, _, _, isAudio, raw, ok := decodeAgentDataURI(key)
		if !ok || !isAudio {
			meta := agentAudioMeta{SizeBytes: -1, Err: "invalid audio data URI"}
			a.agentPutCachedAudioMeta(key, meta)
			return meta
		}
		dec, format, err := audio.NewDecoder(bytes.NewReader(raw))
		if err != nil {
			meta := agentAudioMeta{SizeBytes: int64(len(raw)), Err: err.Error()}
			a.agentPutCachedAudioMeta(key, meta)
			return meta
		}
		meta := agentAudioMeta{
			Duration:   agentDecoderDuration(dec),
			SampleRate: dec.SampleRate(),
			Channels:   dec.Channels(),
			Format:     format,
			SizeBytes:  int64(len(raw)),
		}
		a.agentPutCachedAudioMeta(key, meta)
		return meta
	}

	st, err := os.Stat(key)
	if err != nil {
		if cached, ok := a.agentGetCachedAudioMeta(key); ok && cached.SizeBytes == -1 && cached.Err == err.Error() {
			return cached
		}
		meta := agentAudioMeta{SizeBytes: -1, Err: err.Error()}
		a.agentPutCachedAudioMeta(key, meta)
		return meta
	}

	size := st.Size()
	modTime := st.ModTime().UnixNano()
	if cached, ok := a.agentGetCachedAudioMeta(key); ok && cached.SizeBytes == size && cached.ModTime == modTime {
		return cached
	}

	f, err := os.Open(key)
	if err != nil {
		meta := agentAudioMeta{SizeBytes: size, ModTime: modTime, Err: err.Error()}
		a.agentPutCachedAudioMeta(key, meta)
		return meta
	}
	defer f.Close()

	dec, format, err := audio.NewDecoder(f)
	if err != nil {
		meta := agentAudioMeta{SizeBytes: size, ModTime: modTime, Err: err.Error()}
		a.agentPutCachedAudioMeta(key, meta)
		return meta
	}

	meta := agentAudioMeta{
		Duration:   agentDecoderDuration(dec),
		SampleRate: dec.SampleRate(),
		Channels:   dec.Channels(),
		Format:     format,
		SizeBytes:  size,
		ModTime:    modTime,
	}
	a.agentPutCachedAudioMeta(key, meta)
	return meta
}

func (a *app) agentInvalidateWindows() {
	if a != nil {
		a.invalidateAllWindows()
	}
}

func (a *app) agentRunOnMain(fn func()) {
	if fn == nil {
		return
	}
	if a != nil && a.runtimeReady {
		mygo.RunOnMain(fn)
		return
	}
	fn()
}

func (a *app) agentStopAudioPlayback() {
	if a == nil {
		return
	}
	pb := &a.agent.audioPlayback
	pb.mu.Lock()
	oldPlayer := pb.player
	oldOff := pb.offEnd
	hadState := oldPlayer != nil || pb.source != "" || pb.playing || pb.errMsg != ""
	pb.player = nil
	pb.offEnd = nil
	pb.source = ""
	pb.playing = false
	pb.ended = false
	pb.pos = 0
	pb.dur = 0
	pb.errMsg = ""
	pb.mu.Unlock()

	if oldOff != nil {
		oldOff()
	}
	if oldPlayer != nil {
		oldPlayer.Stop()
		oldPlayer.Close()
	}
	if hadState {
		a.agentInvalidateWindows()
	}
}

func (a *app) agentToggleAudioPlayback(pathOrURI string) {
	if a == nil {
		return
	}
	source := strings.TrimSpace(pathOrURI)
	if source == "" {
		return
	}

	pb := &a.agent.audioPlayback
	pb.mu.Lock()
	if pb.source == source && pb.player != nil {
		pl := pb.player
		playing := pb.playing
		ended := pb.ended
		dur := pb.dur
		pb.mu.Unlock()

		if playing {
			pl.Pause()
			pos := pl.Position()
			pb.mu.Lock()
			if pb.player == pl {
				pb.playing = false
				pb.pos = pos
			}
			pb.mu.Unlock()
			a.agentInvalidateWindows()
			return
		}
		if !ended {
			pos := pl.Position()
			if dur <= 0 {
				dur = pl.Duration()
			}
			if dur <= 0 || pos < dur {
				a.pauseAllVideoPreviews()
				pl.Play()
				pb.mu.Lock()
				if pb.player == pl {
					pb.playing = true
					if dur > 0 {
						pb.dur = dur
					}
				}
				pb.mu.Unlock()
				a.agentInvalidateWindows()
				return
			}
		}
		// Restarting after end: fall through to Stop+Close old player cleanly before opening a new one.
	} else {
		pb.mu.Unlock()
	}

	a.agentStopAudioPlayback()
	a.pauseAllVideoPreviews()

	var pl *audio.Player
	if len(source) >= 11 && strings.EqualFold(source[:11], "data:audio/") {
		_, _, _, isAudio, raw, ok := decodeAgentDataURI(source)
		if !ok || !isAudio {
			pb.mu.Lock()
			pb.source = source
			pb.errMsg = "invalid audio data URI"
			pb.mu.Unlock()
			a.agentInvalidateWindows()
			return
		}
		opened, err := audio.OpenStream(bytes.NewReader(raw))
		if err != nil {
			pb.mu.Lock()
			pb.source = source
			pb.errMsg = err.Error()
			pb.mu.Unlock()
			a.agentInvalidateWindows()
			return
		}
		pl = opened
	} else {
		f, err := os.Open(source)
		if err != nil {
			pb.mu.Lock()
			pb.source = source
			pb.errMsg = err.Error()
			pb.mu.Unlock()
			a.agentInvalidateWindows()
			return
		}
		opened, err := audio.OpenStream(f)
		if err != nil {
			_ = f.Close()
			pb.mu.Lock()
			pb.source = source
			pb.errMsg = err.Error()
			pb.mu.Unlock()
			a.agentInvalidateWindows()
			return
		}
		pl = opened
	}

	dur := pl.Duration()
	if dur <= 0 {
		if meta := a.agentProbeAudioMeta(source); meta.Duration > 0 {
			dur = meta.Duration
		}
	}

	offEnd := pl.OnEnd(func() {
		a.agentRunOnMain(func() {
			pb.mu.Lock()
			if pb.player == pl {
				pb.playing = false
				pb.ended = true
				pb.pos = pb.dur
			}
			pb.mu.Unlock()
			a.agentInvalidateWindows()
		})
	})

	pb.mu.Lock()
	pb.source = source
	pb.player = pl
	pb.offEnd = offEnd
	pb.playing = true
	pb.ended = false
	pb.pos = 0
	pb.dur = dur
	pb.errMsg = ""
	pb.mu.Unlock()

	pl.Play()
	a.agentInvalidateWindows()
}

func (a *app) agentSeekAudioPlayback(frac float64) {
	if a == nil {
		return
	}
	if frac < 0 {
		frac = 0
	} else if frac > 1 {
		frac = 1
	}

	pb := &a.agent.audioPlayback
	pb.mu.Lock()
	pl := pb.player
	dur := pb.dur
	if pl != nil && dur <= 0 {
		dur = pl.Duration()
		pb.dur = dur
	}
	if pl == nil || dur <= 0 {
		pb.mu.Unlock()
		return
	}
	target := time.Duration(float64(dur) * frac)
	pb.pos = target
	if target < dur {
		pb.ended = false
	}
	pb.mu.Unlock()

	pl.Seek(target)
	a.agentInvalidateWindows()
}

func (a *app) agentAudioPlaybackState(pathOrURI string) (active bool, playing bool, pos time.Duration, dur time.Duration, errMsg string) {
	if a == nil {
		return false, false, 0, 0, ""
	}
	source := strings.TrimSpace(pathOrURI)
	if source == "" {
		return false, false, 0, 0, ""
	}

	pb := &a.agent.audioPlayback
	pb.mu.Lock()
	if pb.source != source {
		pb.mu.Unlock()
		return false, false, 0, 0, ""
	}
	pl := pb.player
	playing = pb.playing
	ended := pb.ended
	pos = pb.pos
	dur = pb.dur
	errMsg = pb.errMsg
	pb.mu.Unlock()

	if pl != nil {
		if d := pl.Duration(); d > 0 {
			dur = d
		}
		if ended {
			pos = dur
			playing = false
		} else {
			p := pl.Position()
			if dur > 0 && p > dur {
				p = dur
			}
			pos = p
		}
	}
	return true, playing, pos, dur, errMsg
}

func (a *app) agentHasActiveAudioPlayback() bool {
	if a == nil {
		return false
	}
	pb := &a.agent.audioPlayback
	pb.mu.Lock()
	active := pb.player != nil && pb.playing
	pb.mu.Unlock()
	return active
}

func (a *app) agentVoiceIsRecording(blockID string) bool {
	if a == nil || a.agent.voice.recorder == nil || !a.agent.voice.recorder.Recording() {
		return false
	}
	if blockID == "" {
		return false
	}
	return a.agent.voice.blockID == blockID
}

func (a *app) agentVoiceElapsed(blockID string, now time.Time) time.Duration {
	if !a.agentVoiceIsRecording(blockID) {
		return 0
	}
	_ = now
	return a.agent.voice.recorder.Elapsed()
}

func (a *app) agentVoiceLevels(blockID string) [agentVoiceWaveBars]float32 {
	if !a.agentVoiceIsRecording(blockID) {
		return [agentVoiceWaveBars]float32{}
	}
	now := time.Now()
	if a.agent.voice.lastSample.IsZero() || now.Sub(a.agent.voice.lastSample) >= agentVoiceSampleInterval {
		copy(a.agent.voice.levels[:agentVoiceWaveBars-1], a.agent.voice.levels[1:])
		a.agent.voice.levels[agentVoiceWaveBars-1] = agentClampUnitFloat32(a.agent.voice.recorder.Level())
		a.agent.voice.lastSample = now
	}
	return a.agent.voice.levels
}

func (a *app) agentVoiceOwnerKey(blockID string) string {
	owner := blockID
	if a != nil {
		if blk := a.ensureLayout().Blocks[blockID]; blk != nil && blk.SessionID != "" {
			owner = blk.SessionID
		}
	}
	return sanitizeAgentPastedOwnerKey(owner)
}

func (a *app) agentVoiceOutputPath(blockID string) string {
	dir := filepath.Join(a.agentStateDir(), "pasted-images", a.agentVoiceOwnerKey(blockID))
	seq := agentTempFileSeq.Add(1)
	return filepath.Join(dir, fmt.Sprintf("voice-%d-%d.wav", time.Now().UnixNano(), seq))
}

func (a *app) agentToggleVoiceRecord(blockID string) {
	if a == nil || blockID == "" {
		return
	}
	if a.agentVoiceIsRecording(blockID) {
		a.agentFinishVoiceRecord(blockID)
		return
	}
	if a.agent.voice.recorder != nil {
		a.agentCancelVoiceRecord(a.agent.voice.blockID)
	}

	pv := a.agent.ensurePaneView(blockID)
	pv.micDenied = false
	pv.micDeniedMsg = ""

	a.agent.voice.reqGeneration++
	gen := a.agent.voice.reqGeneration

	if a.agent.voiceRecorderFactory != nil {
		a.agentStartVoiceRecordNow(blockID, a.agent.voiceRecorderFactory)
		return
	}

	st, err := permissionflow.Check(permissionflow.Microphone)
	if err != nil || st == permissionflow.Denied {
		pv.micDenied = true
		if err != nil {
			pv.micDeniedMsg = err.Error()
		}
		a.agentInvalidateWindows()
		return
	}
	if st == permissionflow.Granted {
		a.agentStartVoiceRecordNow(blockID, newPlatformVoiceRecorder)
		return
	}

	// NotDetermined / Unknown: prompt on a background goroutine because permissionflow.Request blocks.
	go func() {
		res, reqErr := permissionflow.Request(context.Background(), permissionflow.Microphone)
		a.agentRunOnMain(func() {
			if a.agent.voice.reqGeneration != gen {
				return
			}
			pane := a.agent.ensurePaneView(blockID)
			if reqErr == nil && res == permissionflow.Granted {
				a.agentStartVoiceRecordNow(blockID, newPlatformVoiceRecorder)
				return
			}
			pane.micDenied = true
			if reqErr != nil {
				pane.micDeniedMsg = reqErr.Error()
			}
			a.agentInvalidateWindows()
		})
	}()
}

func (a *app) agentStartVoiceRecordNow(blockID string, factory func() agentVoiceRecorder) {
	if a == nil || blockID == "" {
		return
	}
	a.agentStopAudioPlayback()

	outPath := a.agentVoiceOutputPath(blockID)
	if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
		pv := a.agent.ensurePaneView(blockID)
		pv.micDeniedMsg = err.Error()
		a.agentInvalidateWindows()
		return
	}

	if factory == nil {
		factory = newPlatformVoiceRecorder
	}
	rec := factory()
	if rec == nil {
		return
	}
	if err := rec.Start(outPath); err != nil {
		_ = rec.Cancel()
		_ = os.Remove(outPath)
		pv := a.agent.ensurePaneView(blockID)
		pv.micDeniedMsg = err.Error()
		a.agent.voice.cancelGuide()
		a.agent.voice = agentVoiceState{reqGeneration: a.agent.voice.reqGeneration}
		a.agentInvalidateWindows()
		return
	}

	a.agent.voice.cancelGuide()
	a.agent.voice = agentVoiceState{
		blockID:       blockID,
		outPath:       outPath,
		recorder:      rec,
		lastSample:    time.Now(),
		reqGeneration: a.agent.voice.reqGeneration,
	}
	a.agentInvalidateWindows()
}

func (a *app) agentFinishVoiceRecord(blockID string) {
	if a == nil || !a.agentVoiceIsRecording(blockID) {
		return
	}
	rec := a.agent.voice.recorder
	outPath := a.agent.voice.outPath
	a.agent.voice.cancelGuide()
	a.agent.voice = agentVoiceState{reqGeneration: a.agent.voice.reqGeneration + 1}

	durMs, err := rec.Stop()
	if err == nil && durMs > 0 {
		if st, statErr := os.Stat(outPath); statErr == nil && !st.IsDir() {
			a.agentAttachMedia(blockID, agentsvc.MediaInput{
				Kind:       agentsvc.MediaKindLocalAudio,
				Path:       outPath,
				Name:       filepath.Base(outPath),
				DurationMs: durMs,
				MimeType:   "audio/wav",
			})
			a.agentInvalidateWindows()
			return
		}
	}
	if outPath != "" {
		_ = os.Remove(outPath)
	}
	if err != nil {
		pv := a.agent.ensurePaneView(blockID)
		pv.micDeniedMsg = err.Error()
	}
	a.agentInvalidateWindows()
}

func (a *app) agentCancelVoiceRecord(blockID string) {
	if a == nil {
		return
	}
	if a.agent.voice.recorder == nil && a.agent.voice.outPath == "" {
		return
	}
	if blockID != "" && a.agent.voice.blockID != blockID {
		return
	}
	rec := a.agent.voice.recorder
	outPath := a.agent.voice.outPath
	a.agent.voice.cancelGuide()
	a.agent.voice = agentVoiceState{reqGeneration: a.agent.voice.reqGeneration + 1}

	if rec != nil {
		_ = rec.Cancel()
	}
	if outPath != "" {
		_ = os.Remove(outPath)
	}
	a.agentInvalidateWindows()
}

func (a *app) agentOpenMicSettings() {
	if a == nil {
		return
	}
	a.agent.voice.cancelGuide()
	a.agent.voice.reqGeneration++
	gen := a.agent.voice.reqGeneration
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	a.agent.voice.guideCancel = cancel

	go func() {
		defer cancel()
		st, err := permissionflow.Guide(ctx, permissionflow.Microphone, permissionflow.GuideOptions{})
		a.agentRunOnMain(func() {
			if a.agent.voice.reqGeneration == gen {
				a.agent.voice.guideCancel = nil
			}
			if err != nil || st != permissionflow.Granted {
				return
			}
			for _, pv := range a.agent.panes {
				if pv == nil {
					continue
				}
				pv.micDenied = false
				pv.micDeniedMsg = ""
			}
			a.agentInvalidateWindows()
		})
	}()
}

func (a *app) agentStopAllAudioAndRecording() {
	a.agentStopAudioPlayback()
	a.agentCancelVoiceRecord("")
	a.agent.voice.cancelGuide()
}

func (a *app) agentModelModalities(modelID string) []string {
	m, ok := a.agentModelOption(strings.TrimSpace(modelID))
	if !ok || len(m.InputModalities) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(m.InputModalities))
	out := make([]string, 0, len(m.InputModalities))
	for _, raw := range m.InputModalities {
		mod := strings.ToLower(strings.TrimSpace(raw))
		if mod == "" || seen[mod] {
			continue
		}
		seen[mod] = true
		out = append(out, mod)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func agentSliceHasModality(modalities []string, target string) bool {
	target = strings.ToLower(strings.TrimSpace(target))
	if target == "" {
		return false
	}
	for _, raw := range modalities {
		if strings.EqualFold(strings.TrimSpace(raw), target) {
			return true
		}
	}
	return false
}

func (a *app) agentDraftUnsupportedModality(pv *agentPaneView, modelID string) string {
	return a.agentDraftUnsupportedModalityForEngine(localServerID, agentsvc.EngineCodex, pv, modelID)
}

func (a *app) agentDraftUnsupportedModalityForEngine(serverID, engine string, pv *agentPaneView, modelID string) string {
	if a == nil || pv == nil {
		return ""
	}
	modalities := a.modelModalitiesForEngine(serverID, engine, modelID)
	if len(modalities) == 0 {
		return ""
	}
	hasAudioMod := agentSliceHasModality(modalities, "audio")
	hasImageMod := agentSliceHasModality(modalities, "image")

	hasAudioDraft := false
	hasImageDraft := false
	for _, m := range pv.media {
		switch m.Kind {
		case agentsvc.MediaKindLocalAudio, agentsvc.MediaKindAudio:
			hasAudioDraft = true
		case agentsvc.MediaKindLocalImage, agentsvc.MediaKindImage:
			hasImageDraft = true
		}
	}
	for _, att := range pv.attachments {
		if agentIsAudioPath(att) {
			hasAudioDraft = true
		} else if agentIsRasterImagePath(att) {
			hasImageDraft = true
		}
	}

	if hasAudioDraft && !hasAudioMod {
		return "audio"
	}
	if hasImageDraft && !hasImageMod {
		return "image"
	}
	return ""
}

func (a *app) agentFindBestModelWithModality(currentModelID, modality string) (agentsvc.ModelOption, bool) {
	return a.agentFindBestModelWithModalityForEngine(localServerID, agentsvc.EngineCodex, currentModelID, modality)
}

func (a *app) agentFindBestModelWithModalityForEngine(serverID, engine, currentModelID, modality string) (agentsvc.ModelOption, bool) {
	_ = currentModelID
	if a == nil {
		return agentsvc.ModelOption{}, false
	}
	models := a.modelsForEngine(serverID, engine)
	if len(models) == 0 {
		return agentsvc.ModelOption{}, false
	}
	target := strings.ToLower(strings.TrimSpace(modality))
	if target == "" {
		return agentsvc.ModelOption{}, false
	}

	for _, m := range models {
		if m.IsDefault && agentSliceHasModality(m.InputModalities, target) {
			return m, true
		}
	}

	hasAnyExplicit := false
	for _, m := range models {
		if len(m.InputModalities) > 0 {
			hasAnyExplicit = true
			if agentSliceHasModality(m.InputModalities, target) {
				return m, true
			}
		}
	}

	if !hasAnyExplicit {
		for _, m := range models {
			if m.IsDefault {
				return m, true
			}
		}
		return models[0], true
	}
	return agentsvc.ModelOption{}, false
}
