//go:build !ios && !android

package agentsvc

import (
	"sync"
	"time"
)

// claudeRuntimeState groups all Claude Code runtime, auth, probe, and idle-compaction
// state previously flattened directly onto Service.
type claudeRuntimeState struct {
	mu                sync.Mutex
	cfg               ClaudeConfig
	authState         ClaudeAuthState
	loginFlow         *activeClaudeLoginFlow
	cachedProbe       *ClaudeStatus
	probedAt          time.Time
	probedKey         string
	probesByInstance  map[string]*claudeInstanceProbeEntry
	statusRefreshes   map[string]*claudeStatusRefresh
	runtimeClosed     bool
	firstProbeDone    chan struct{}
	firstProbeClosed  bool
	textOnlyModels    map[string]bool
	lastErr           string
	lastBroadcast     string
	onStatusChanged   func(ClaudeStatus)
	probeFunc         ClaudeProbeFunc
	idleCompactTimers map[string]*time.Timer
}

func newClaudeRuntimeState(opts Options) claudeRuntimeState {
	return claudeRuntimeState{
		onStatusChanged: opts.OnClaudeStatusChanged,
		probeFunc:       opts.ClaudeProbeFunc,
	}
}
