package voice

import (
	"context"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
	"kong/locales"
)

const (
	// WaveBars is the fixed sample capacity rendered by the voice waveform.
	WaveBars = 64
	// SampleInterval throttles live audio metering updates while recording.
	SampleInterval = 50 * time.Millisecond
	// MaxDurationSec caps mobile dictation and audio-note capture at 5 minutes.
	MaxDurationSec = 5 * 60
	// ToolbarFlipDuration is the animated reveal duration for the inline dictation bar.
	ToolbarFlipDuration = 220 * time.Millisecond
	// PillMorphDuration is the morph duration for the global floating voice pill.
	PillMorphDuration = 220 * time.Millisecond
	// WatchdogInterval polls mobile dictation interruption status in the background.
	WatchdogInterval = 120 * time.Millisecond

	audioMetaCacheLimit = 256
)

// Phase represents the mobile voice dictation lifecycle state.
type Phase string

const (
	PhaseIdle         Phase = ""
	PhasePreparing    Phase = "preparing"
	PhaseRecording    Phase = "recording"
	PhaseTranscribing Phase = "transcribing"
	PhaseError        Phase = "error"
)

// ErrorCode identifies structured recoverable/non-recoverable voice errors.
type ErrorCode string

const (
	ErrNone                ErrorCode = ""
	ErrMicDenied           ErrorCode = "mic-denied"
	ErrSpeechDenied        ErrorCode = "speech-denied"
	ErrUnavailable         ErrorCode = "unavailable"
	ErrUnsupportedLocale   ErrorCode = "unsupported-locale"
	ErrStartFailed         ErrorCode = "start-failed"
	ErrInterrupted         ErrorCode = "interrupted"
	ErrBackground          ErrorCode = "background"
	ErrTranscriptionFailed ErrorCode = "transcription-failed"
	ErrNoSpeech            ErrorCode = "no-speech"
	ErrDraftChanged        ErrorCode = "draft-changed"
)

// ErrorAction describes the recovery CTA surfaced alongside a voice ErrorCode.
type ErrorAction string

const (
	ErrActionNone     ErrorAction = ""
	ErrActionRetry    ErrorAction = "retry"
	ErrActionSettings ErrorAction = "settings"
)

// CommitKind classifies the outcome of merging a transcript into a draft.
type CommitKind int

const (
	CommitOK CommitKind = iota
	CommitEmpty
	CommitStale
)

// DraftSnapshot captures the composer target and selection when dictation begins.
type DraftSnapshot struct {
	BlockID  string
	OwnerKey string
	Text     string
	SelStart int
	SelEnd   int
}

// CommitResult carries the updated draft text and rune range after transcript insertion.
type CommitResult struct {
	Kind       CommitKind
	Text       string
	StartRune  int
	EndRune    int
	Insertion  string
	CursorRune int
}

// DraftCommit pairs a CommitResult with the target block and prior draft text.
type DraftCommit struct {
	BlockID string
	PreText string
	Result  CommitResult
}

// AudioMeta stores decoded header metadata for a local or data-URI audio source.
type AudioMeta struct {
	Duration   time.Duration
	SampleRate int
	Channels   int
	Format     string
	SizeBytes  int64
	ModTime    int64
	Err        string
}

// ToolbarArgs bundles inputs for rendering the inline composer dictation bar.
type ToolbarArgs struct {
	Theme         *ui.Theme
	Palette       kit.Palette
	Surf          kit.AgentSurfaceSpec
	Tones         kit.AgentTones
	Tx            locales.Messages
	BlockID       string
	BarHeight     float32
	DisableMotion bool
}

// DictationErrorArgs bundles inputs for rendering the inline dictation error banner.
type DictationErrorArgs struct {
	Palette kit.Palette
	Surf    kit.AgentSurfaceSpec
	Tx      locales.Messages
	BlockID string
}

// Host isolates platform, composer, explorer, and workspace operations required
// by the voice/audio/TTS controller.
type Host interface {
	RuntimeReady() bool
	RunOnMain(fn func())
	InvalidateAllWindows()
	StateDir() string
	Window() *mygo.Window

	IsDesktopPlatform() bool
	GlassMaterial() bool
	BottomInset() float32
	PreferBuiltInMic() bool
	UseTouchUI(c *ui.Context) bool
	MotionDisabled(c *ui.Context) bool
	Tx(c *ui.Context) locales.Messages
	Msg() locales.Messages
	AgentTones(t *ui.Theme, p kit.Palette) kit.AgentTones

	TouchHapticSelection(c *ui.Context)
	TouchHapticLight(c *ui.Context)
	TouchHapticMedium(c *ui.Context)

	PauseAllVideoPreviews()
	UsesGatewayFS(serverID string) bool
	CanOpenInLocalHostShell(serverID string) bool
	HasControlBackendFor(serverID string) bool
	CallServerNode(ctx context.Context, serverID, method string, in, out any) error
	FetchNodeMediaToCache(ctx context.Context, file pathfmt.MediaFile) (string, error)

	VoiceOwnerKey(blockID string) string
	VoiceDraftOwnerKey(blockID string) string
	VoiceDraftSnapshot(blockID string) DraftSnapshot
	CollectContextualTerms(blockID string) []string
	ApplyTranscribedDraft(commit DraftCommit)
	AttachRecordedAudio(blockID, path string, durMs int64)
	// WritesDownNotes reports whether an audio note of this chat is also written
	// into the draft, and the locale to listen for ("" is the system's).
	WritesDownNotes(blockID string) (locale string, ok bool)
	ClearMicDenied(blockID string)
	SetMicDenied(blockID string, denied bool, errMsg string)
	VoiceThreadTitle(tx locales.Messages, blockID string) string
	IsComposerBlockVisibleOnScreen(blockID string) bool
	NavigateToVoiceBlock(blockID string)
}
