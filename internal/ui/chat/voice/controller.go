package voice

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo/audio"
	clientvoice "kong/internal/client/voice"
	"kong/internal/mobilevoice"
	"kong/internal/speech"
)

// SpeechState tracks active system text-to-speech playback and service lifetime.
type SpeechState struct {
	mu         sync.Mutex
	svc        speech.Service
	Factory    func() (speech.Service, error)
	active     bool
	activeText string
	seq        uint64
}

// PlaybackState tracks single-stream inline audio playback state.
type PlaybackState struct {
	mu      sync.Mutex
	source  string
	player  *audio.Player
	offEnd  func()
	playing bool
	ended   bool
	pos     time.Duration
	dur     time.Duration
	errMsg  string
	// errs records failures per source so a failed fetch for one clip does not
	// take over the state of the clip that is currently playing.
	errs map[string]string
}

// AudioMetaCache memoizes decoded audio metadata keyed by file path or data URI.
type AudioMetaCache struct {
	mu      sync.Mutex
	entries map[string]AudioMeta
	// checkedAt is when the file behind an entry was last looked at.
	checkedAt map[string]time.Time
}

// RemoteAudioCache tracks cached remote audio downloads and in-flight fetches.
type RemoteAudioCache struct {
	mu      sync.Mutex
	paths   map[string]string
	loading map[string]bool
}

// DictationState holds active audio recording, mobile dictation, and floating pill state.
type DictationState struct {
	BlockID             string
	outPath             string
	Recorder            clientvoice.Recorder
	Levels              [WaveBars]float32
	lastSample          time.Time
	guideCancel         context.CancelFunc
	ReqGeneration       uint64
	Phase               Phase
	ErrorCode           ErrorCode
	ErrorAction         ErrorAction
	ErrorDetail         string
	DictationStartedAt  time.Time
	DictationElapsed    time.Duration
	dictationLocale     string
	dictationSvc        mobilevoice.Service
	dictationCancel     context.CancelFunc
	dictationPrepDone   <-chan struct{}
	dictationPrepLocale string
	dictationPrepErr    error
	DictationWAVPath    string
	dictationSnapshot   DraftSnapshot
	RetryWAVPath        string
	retryLocale         string
	retryOwnerKey       string
	retryBlockID        string
	FloatingExpanded    bool
}

func (v DictationState) resetPreservingPrefs(nextGen uint64) DictationState {
	return DictationState{
		ReqGeneration: nextGen,
	}
}

func (v *DictationState) cancelGuide() {
	if v != nil && v.guideCancel != nil {
		v.guideCancel()
		v.guideCancel = nil
	}
}

// Controller owns TTS, audio playback, audio metadata caching, audio-note recording,
// mobile voice dictation, and the floating voice pill UI.
type Controller struct {
	host        Host
	Speech      SpeechState
	Playback    PlaybackState
	AudioCache  AudioMetaCache
	RemoteCache RemoteAudioCache
	Dictation   DictationState

	RecorderFactory         func() clientvoice.Recorder
	DictationServiceFactory func() (mobilevoice.Service, error)
	DictationAsync          bool
	tempFileSeq             atomic.Int64
}

// New constructs a voice controller bound to host.
func New(host Host) *Controller {
	return &Controller{
		host: host,
		AudioCache: AudioMetaCache{
			entries: make(map[string]AudioMeta),
		},
	}
}

func (c *Controller) invalidateWindows() {
	if c != nil && c.host != nil {
		c.host.InvalidateAllWindows()
	}
}

func (c *Controller) runOnMain(fn func()) {
	if fn == nil {
		return
	}
	if c != nil && c.host != nil {
		c.host.RunOnMain(fn)
		return
	}
	fn()
}

func (c *Controller) runtimeReady() bool {
	return c != nil && c.host != nil && c.host.RuntimeReady()
}
