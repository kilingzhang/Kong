// Package liveactivity manages iOS ActivityKit Live Activities so Kong displays
// real-time agent status on the Lock Screen and Dynamic Island, both locally
// while connected and remotely via kongd + Kong's stateless APNs Push Relay.
package liveactivity

import (
	"context"
	"iter"
)

// ActivityRow describes one prioritized agent session row displayed on the
// multi-agent Lock Screen banner (up to 5) and Expanded Dynamic Island (up to 3).
type ActivityRow struct {
	SessionID   string
	Title       string
	Project     string
	Phase       string // "waiting_for_approval", "waiting_for_input", "failed", "running"
	StatusLabel string
	DeepLink    string
}

// Snapshot describes the current prioritized agent status rendered on the iOS
// Lock Screen banner and Dynamic Island.
type Snapshot struct {
	ActiveCount    int
	AttentionCount int
	Phase          string // "waiting_for_approval", "waiting_for_input", "failed", "running", "completed", "idle"
	Headline       string
	Subtitle       string
	SessionID      string
	DeepLink       string // e.g. "kong://session/<id>"
	StartedAtUnix  int64
	UpdatedAtUnix  int64
	HeaderTitle    string
	AttentionLabel string
	CompactLabel   string
	StaleLabel     string
	DoneLabel      string
	Rows           []ActivityRow
}

// PushTokenEvent delivers ActivityKit APNs push-to-start ("start") and
// per-activity push-to-update ("update") token updates so kongd can update
// or start Live Activities via the stateless APNs Push Relay.
type PushTokenEvent struct {
	Kind        string // "start" or "update"
	ActivityID  string
	TokenHex    string
	Environment string // "production" or "sandbox"
	Active      bool
}

// Service manages the iOS ActivityKit Live Activity lifecycle.
//
//mygo:native
type Service interface {
	Supported() bool
	Update(snap Snapshot) error
	End() error
	WatchPushTokens(ctx context.Context) iter.Seq2[PushTokenEvent, error]
	Close() error
}
