// Package mobilevoice writes down recorded voice files on iOS and macOS, and
// provides iOS native 16kHz mono PCM16 WAV voice capture
// with perceptual dBFS metering, clean AVAudioSession & keep-awake lifecycle,
// interruption reporting, built-in microphone preference, and file-based
// on-device speech transcription with domain vocabulary biasing
// (iOS 26 SpeechAnalyzer primary, SFSpeechURLRecognitionRequest fallback).
package mobilevoice

import "context"

// Status reports live microphone capture telemetry and OS interruption state.
type Status struct {
	Recording       bool
	Level           float64 // Normalized [0..1] perceptually mapped from dBFS (-60..0 dB)
	Decibels        float64 // Raw dBFS [-160..0]
	ElapsedMs       int64
	Interrupted     bool
	InterruptReason string // "background", "interrupted", "route-lost", "media-reset", "duration-limit", ""
	Error           string
}

// SpeechCapability describes the active on-device speech transcription engine.
type SpeechCapability struct {
	Available       bool
	Engine          string // "apple-speech-analyzer", "sf-speech-recognizer", or ""
	PreferredLocale string // Resolved BCP-47 locale identifier
}

// Heard is what a Listen call has understood so far.
type Heard struct {
	Words string
	Level float64 // how loud it is now, [0..1]
	// Done is set once: Words is complete and nothing follows.
	Done bool
	// Error is why listening ended without its words. Nothing follows it.
	Error string
}

// Service manages iOS microphone recording, keep-awake, AVAudioSession lifecycle,
// and finalized-file on-device speech transcription.
//
//mygo:native
type Service interface {
	// SpeechAvailable reports whether on-device speech transcription is available
	// on this device and resolves the preferred locale from AppleLanguages.
	SpeechAvailable() (SpeechCapability, error)

	// SpeechAuthorized reports whether speech recognition authorization is granted.
	// On iOS 26 SpeechAnalyzer (which requires no legacy SFSpeechRecognizer prompt),
	// returns true.
	SpeechAuthorized() (bool, error)

	// RequestSpeechPermission prompts for iOS Speech Recognition authorization when
	// needed (legacy SFSpeechRecognizer fallback; returns true immediately on iOS 26).
	RequestSpeechPermission(ctx context.Context) (bool, error)

	// PrepareTranscription ensures the on-device speech model asset is installed for
	// locale (BCP-47, or empty to follow iOS AppleLanguages priority order) and returns
	// the resolved BCP-47 locale identifier.
	PrepareTranscription(ctx context.Context, locale string) (string, error)

	// StartRecording configures AVAudioSession, enables screen keep-awake, and starts
	// capturing 16kHz mono 16-bit PCM WAV audio to outPath with real-time dBFS metering.
	// maxDurationSec caps recording length (defaults to 300s when <= 0).
	// When preferBuiltInMic is true, Bluetooth HFP input routing is omitted so AirPods
	// remain in stereo playback with zero Bluetooth switching delay.
	StartRecording(outPath string, maxDurationSec int, preferBuiltInMic bool) error

	// StopRecording stops audio capture, finalizes the WAV header, disables keep-awake,
	// deactivates AVAudioSession cleanly so Bluetooth/music resume, and returns duration in ms.
	StopRecording() (int64, error)

	// CancelRecording aborts capture, releases keep-awake and AVAudioSession, and removes
	// the partial recording file.
	CancelRecording() error

	// Metering returns live recording state, perceptually normalized level [0..1],
	// raw dBFS, elapsed duration, and any OS interruption flag.
	Metering() (Status, error)

	// TranscribeFile transcribes a finalized audio file at filePath using iOS 26
	// SpeechAnalyzer/SpeechTranscriber (or SFSpeechURLRecognitionRequest on iOS 17.5-25)
	// with full finalization, zero trailing-word cutoff, and optional contextualTerms
	// (filenames, branches, symbols) to boost coding terminology accuracy.
	TranscribeFile(ctx context.Context, filePath string, locale string, contextualTerms []string) (string, error)

	// Listen writes speech down while it is said, on this device. heard gets the
	// words so far with every change, and how loud it is about ten times a
	// second. Sound heard before the speech model is ready is written down later.
	// It ends with FinishListening, CancelListening, or when the system takes the
	// microphone away.
	Listen(locale string, contextualTerms []string, preferBuiltInMic bool, heard func(Heard)) error

	// FinishListening ends listening. The complete words follow in a last call.
	FinishListening() error

	// CancelListening ends listening without another word.
	CancelListening() error

	// OpenAppSettings opens Kong's page in the iOS Settings app (used when Speech
	// Recognition permission is denied on iOS 17.5-25).
	OpenAppSettings() error

	Close() error
}
