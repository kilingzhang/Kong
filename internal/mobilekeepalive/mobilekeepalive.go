// Package mobilekeepalive manages OS-level mobile background execution
// assertions and silent audio keep-alive sessions so Kong's remote control
// connections stay alive when the app moves to the background or the screen locks.
// Active spec: docs/specs/mobile-experience.md
package mobilekeepalive

import (
	"context"
	"iter"
)

// Config controls mobile background execution and keep-alive behavior.
type Config struct {
	// Enabled arms OS background execution assertions when the app leaves the foreground.
	Enabled bool
	// SilentAudio keeps the iOS process awake past the ~30s UIBackgroundTask window
	// using a silent mix-with-others AVAudioSession playback loop while at least
	// one remote host connection is active.
	SilentAudio bool
	// ActiveConnections is the number of active or connecting remote host
	// connections that require background continuity. When 0, background audio
	// keep-alive is not started so idle battery overhead stays zero.
	ActiveConnections int
}

// Status reports the current OS background keep-alive state.
type Status struct {
	Supported               bool
	InBackground            bool
	BackgroundTaskActive    bool
	AudioKeepAliveActive    bool
	BackgroundRemainingSecs float64
	LastEvent               string
	LastError               string
}

// Service manages iOS background keep-alive assertions and lifecycle events.
//
//mygo:native
type Service interface {
	Configure(cfg Config) (Status, error)
	Status() (Status, error)
	WatchEvents(ctx context.Context) iter.Seq2[Status, error]
	// ExportRecentCapture exports the most recent screenshot ("screenshot") or
	// screen recording ("screen_recording") to a temporary local file and returns
	// its absolute path (or empty string if unavailable).
	ExportRecentCapture(ctx context.Context, kind string) (string, error)
	Close() error
}
