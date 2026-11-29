// Active spec: docs/specs/extensions.md

// Package speech provides on-device text-to-speech synthesis via AVSpeechSynthesizer.
package speech

// Service reads text aloud using native system voices on macOS and iOS.
//
//mygo:native
type Service interface {
	// Speak reads text aloud using a voice matching langHint (or automatic script
	// and language detection when langHint is empty), calling onFinish when playback
	// finishes or is canceled.
	//mygo:mainthread
	Speak(text string, langHint string, onFinish func()) error

	// Stop halts any active utterance immediately.
	//mygo:mainthread
	Stop() error

	Close() error
}
