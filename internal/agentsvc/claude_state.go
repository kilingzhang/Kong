//go:build !ios && !android

package agentsvc

import (
	"kong/internal/agentproto"
	"sync"
	"time"
)

// claudeRuntimeState groups all Claude Code runtime, auth, probe, and idle-compaction
// state previously flattened directly onto Service.
type claudeRuntimeState struct {
	mu                sync.Mutex
	cfg               agentproto.ClaudeConfig
	authState         agentproto.ClaudeAuthState
	loginFlow         *activeClaudeLoginFlow
	cachedProbe       *agentproto.ClaudeStatus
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
	onStatusChanged   func(agentproto.ClaudeStatus)
	probeFunc         agentproto.ClaudeProbeFunc
	idleCompactTimers map[string]*time.Timer
}

func newClaudeRuntimeState(opts Options) claudeRuntimeState {
	return claudeRuntimeState{
		onStatusChanged: opts.OnClaudeStatusChanged,
		probeFunc:       opts.ClaudeProbeFunc,
	}
}
