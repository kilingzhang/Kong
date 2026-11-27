package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/audio"
	_ "github.com/egoist/mygo/audio/aac"
	_ "github.com/egoist/mygo/audio/flac"
	_ "github.com/egoist/mygo/audio/mp3"
	_ "github.com/egoist/mygo/audio/mp4"
	_ "github.com/egoist/mygo/audio/vorbis"
	"kong/internal/agentsvc"
	"kong/internal/kongd"
	"kong/internal/mobilevoice"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	agentAudioMetaCacheLimit = 256
	agentVoiceWaveBars       = 64
	agentVoiceSampleInterval = 50 * time.Millisecond
	agentVoiceMaxDurationSec = 5 * 60
)

type agentVoicePhase string

const (
	voicePhaseIdle         agentVoicePhase = "idle"
	voicePhasePreparing    agentVoicePhase = "preparing"
	voicePhaseRecording    agentVoicePhase = "recording"
	voicePhaseTranscribing agentVoicePhase = "transcribing"
	voicePhaseError        agentVoicePhase = "error"
)

type agentVoiceErrorCode string

const (
	voiceErrNone                agentVoiceErrorCode = ""
	voiceErrMicDenied           agentVoiceErrorCode = "microphone-blocked"
	voiceErrSpeechDenied        agentVoiceErrorCode = "speech-blocked"
	voiceErrUnavailable         agentVoiceErrorCode = "unavailable"
	voiceErrUnsupportedLocale   agentVoiceErrorCode = "language-unsupported"
	voiceErrStartFailed         agentVoiceErrorCode = "start-failed"
	voiceErrInterrupted         agentVoiceErrorCode = "interrupted"
	voiceErrBackground          agentVoiceErrorCode = "background"
	voiceErrTranscriptionFailed agentVoiceErrorCode = "transcription-failed"
	voiceErrNoSpeech            agentVoiceErrorCode = "no-speech"
	voiceErrDraftChanged        agentVoiceErrorCode = "draft-changed"
)

type agentVoiceErrorAction string

const (
	voiceErrActionNone     agentVoiceErrorAction = ""
	voiceErrActionRetry    agentVoiceErrorAction = "retry"
	voiceErrActionSettings agentVoiceErrorAction = "settings"
)

type voiceDraftSnapshot struct {
	blockID  string
	ownerKey string
	text     string
	selStart int
	selEnd   int
}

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
	blockID                 string
	outPath                 string
	recorder                agentVoiceRecorder
	levels                  [agentVoiceWaveBars]float32
	lastSample              time.Time
	reqGeneration           uint64
	guideCancel             context.CancelFunc
	phase                   agentVoicePhase
	errorCode               agentVoiceErrorCode
	errorAction             agentVoiceErrorAction
	errorDetail             string
	dictationSvc            mobilevoice.Service
	dictationCancel         context.CancelFunc
	dictationWAVPath        string
	dictationLocale         string
	dictationPrepDone       chan struct{}
	dictationPrepLocale     string
	dictationPrepErr        error
	dictationSnapshot       voiceDraftSnapshot
	dictationStartedAt      time.Time
	dictationElapsed        time.Duration
	retryWAVPath            string
	retryLocale             string
	retryOwnerKey           string
	retryBlockID            string
	floatingExpanded        bool
	dictationServiceFactory func() (mobilevoice.Service, error)
	dictationAsync          bool
}

func (v *agentVoiceState) resetPreservingPrefs(nextGen uint64) agentVoiceState {
	return agentVoiceState{
		reqGeneration:           nextGen,
		phase:                   voicePhaseIdle,
		dictationServiceFactory: v.dictationServiceFactory,
		dictationAsync:          v.dictationAsync,
	}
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
	a.agent.statCaches.audioMetaMu.Lock()
	defer a.agent.statCaches.audioMetaMu.Unlock()
	if a.agent.statCaches.audioMetaCache == nil {
		return agentAudioMeta{}, false
	}
	m, ok := a.agent.statCaches.audioMetaCache[key]
	return m, ok
}

func (a *app) agentPutCachedAudioMeta(key string, meta agentAudioMeta) {
	if a == nil || key == "" {
		return
	}
	a.agent.statCaches.audioMetaMu.Lock()
	defer a.agent.statCaches.audioMetaMu.Unlock()
	if a.agent.statCaches.audioMetaCache == nil {
		a.agent.statCaches.audioMetaCache = make(map[string]agentAudioMeta)
	}
	if len(a.agent.statCaches.audioMetaCache) >= agentAudioMetaCacheLimit {
		for k := range a.agent.statCaches.audioMetaCache {
			if k != key {
				delete(a.agent.statCaches.audioMetaCache, k)
				break
			}
		}
	}
	a.agent.statCaches.audioMetaCache[key] = meta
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
	if a != nil && a.winLifecycle.runtimeReady {
		mygo.RunOnMain(fn)
		return
	}
	fn()
}

func (a *app) agentStopAudioPlayback() {
	if a == nil {
		return
	}
	pb := &a.agent.mediaModals.audioPlayback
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

func (a *app) agentResolvedAudioSource(serverID, pathOrURI string) string {
	source := strings.TrimSpace(pathOrURI)
	if a == nil || source == "" {
		return source
	}
	if len(source) >= 11 && strings.EqualFold(source[:11], "data:audio/") {
		return source
	}
	sid := normalizeServerID(serverID)
	if !a.usesGatewayFS(sid) || a.canOpenInLocalHostShell(sid) {
		return source
	}
	key := qualifyServerEntityID(sid, source)
	a.agent.statCaches.remoteAudioMu.Lock()
	cached := a.agent.statCaches.remoteAudioCache[key]
	a.agent.statCaches.remoteAudioMu.Unlock()
	if cached != "" && fileExistsOnDisk(cached) {
		return cached
	}
	return source
}

func (a *app) agentRemoteAudioLoading(serverID, pathOrURI string) bool {
	source := strings.TrimSpace(pathOrURI)
	if a == nil || source == "" {
		return false
	}
	sid := normalizeServerID(serverID)
	if !a.usesGatewayFS(sid) || a.canOpenInLocalHostShell(sid) {
		return false
	}
	key := qualifyServerEntityID(sid, source)
	a.agent.statCaches.remoteAudioMu.Lock()
	loading := a.agent.statCaches.remoteAudioLoading[key]
	a.agent.statCaches.remoteAudioMu.Unlock()
	return loading
}

func (a *app) agentToggleAudioPlaybackForServer(serverID, pathOrURI string) {
	if a == nil {
		return
	}
	source := strings.TrimSpace(pathOrURI)
	if source == "" {
		return
	}
	if len(source) >= 11 && strings.EqualFold(source[:11], "data:audio/") {
		a.agentToggleAudioPlayback(source)
		return
	}
	sid := normalizeServerID(serverID)
	if !a.usesGatewayFS(sid) || a.canOpenInLocalHostShell(sid) {
		a.agentToggleAudioPlayback(source)
		return
	}
	key := qualifyServerEntityID(sid, source)
	a.agent.statCaches.remoteAudioMu.Lock()
	cached := a.agent.statCaches.remoteAudioCache[key]
	loading := a.agent.statCaches.remoteAudioLoading[key]
	a.agent.statCaches.remoteAudioMu.Unlock()
	if cached != "" && fileExistsOnDisk(cached) {
		a.agentToggleAudioPlayback(cached)
		return
	}
	if loading {
		return
	}
	if !a.hasControlBackendFor(sid) {
		if fileExistsOnDisk(source) {
			a.agentToggleAudioPlayback(source)
		}
		return
	}
	a.agent.statCaches.remoteAudioMu.Lock()
	if a.agent.statCaches.remoteAudioLoading == nil {
		a.agent.statCaches.remoteAudioLoading = make(map[string]bool)
	}
	a.agent.statCaches.remoteAudioLoading[key] = true
	a.agent.statCaches.remoteAudioMu.Unlock()
	a.agentInvalidateWindows()

	fetchAndPlay := func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		var st kongd.FSStatOutput
		_, err := a.callServerNode(ctx, sid, "fs.stat", kongd.FSStatInput{Path: source}, &st)
		var localPath string
		if err == nil {
			if !st.Exists || st.IsDir {
				if fileExistsOnDisk(source) {
					localPath = source
				} else {
					err = fmt.Errorf("audio file not found")
				}
			} else if st.Size > filePreviewMaxRemoteAudioSize {
				err = fmt.Errorf("audio exceeds %d MiB limit", filePreviewMaxRemoteAudioSize>>20)
			} else {
				var modTime time.Time
				if st.ModTime != "" {
					if parsed, pErr := time.Parse(time.RFC3339, st.ModTime); pErr == nil {
						modTime = parsed
					}
				}
				localPath, err = a.fetchNodeMediaToCache(ctx, sid, source, st.Size, modTime, filePreviewMaxRemoteAudioSize, ".wav")
			}
		} else if fileExistsOnDisk(source) {
			localPath = source
			err = nil
		}
		a.agentRunOnMain(func() {
			a.agent.statCaches.remoteAudioMu.Lock()
			delete(a.agent.statCaches.remoteAudioLoading, key)
			if err == nil && localPath != "" && localPath != source {
				if a.agent.statCaches.remoteAudioCache == nil {
					a.agent.statCaches.remoteAudioCache = make(map[string]string)
				}
				a.agent.statCaches.remoteAudioCache[key] = localPath
			}
			a.agent.statCaches.remoteAudioMu.Unlock()
			if err != nil {
				pb := &a.agent.mediaModals.audioPlayback
				pb.mu.Lock()
				pb.source = source
				pb.errMsg = err.Error()
				pb.mu.Unlock()
				a.agentInvalidateWindows()
				return
			}
			a.agentToggleAudioPlayback(localPath)
		})
	}
	if !a.winLifecycle.runtimeReady {
		fetchAndPlay()
		return
	}
	go fetchAndPlay()
}
