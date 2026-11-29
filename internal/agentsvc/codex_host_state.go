//go:build !ios && !android

// Active spec: docs/specs/scheduling-and-sessions.md
package agentsvc

import (
	"context"
	"kong/internal/agentproto"
	"sync"
	"time"
)

// ChatGPTAuthTokensRefreshParams carries vendor-free ChatGPT OAuth refresh parameters.
type ChatGPTAuthTokensRefreshParams struct {
	Reason            string
	PreviousAccountID string
}

// ChatGPTAuthTokensRefreshResult carries refreshed ChatGPT OAuth tokens back to a driver.
type ChatGPTAuthTokensRefreshResult struct {
	AccessToken      string
	ChatGPTAccountID string
	ChatGPTPlanType  *string
}

// AuthTokensRefreshHandler supplies fresh ChatGPT OAuth tokens when requested by a driver.
type AuthTokensRefreshHandler func(ctx context.Context, params ChatGPTAuthTokensRefreshParams) (ChatGPTAuthTokensRefreshResult, error)

// AttestationHandler supplies a client attestation token when requested by a driver.
type AttestationHandler func(ctx context.Context) (string, error)

// DynamicToolHandler handles a server->client dynamic tool call request programmatically.
type DynamicToolHandler func(ctx context.Context, sessionID, callID, tool string, arguments any) (text string, success bool, err error)

// codexHostState holds host-side persisted configuration, cached model/account metadata,
// rate-limit cache, binary lifecycle state, and mock transport injection for tests.
// Live app-server process, listener, and thread ownership live in internal/agentsvc/codex.
type codexHostState struct {
	bin                     codexBinaryState
	catalog                 codexCatalogState
	limits                  codexRateLimitsState
	mcp                     codexMCPState
	configuredServerVersion string
	transportFactory        CodexMockTransportFactory
}

type codexMCPState struct {
	mu              sync.Mutex
	sharedBySession map[sharedMCPThreadKey]sharedMCPAttachment
	tokenBySession  map[string]sharedMCPToken
}

func newCodexHostState(opts Options, configuredVer string) codexHostState {
	return codexHostState{
		bin: codexBinaryState{
			releaseFeedURL: opts.ReleaseFeedURL,
			onStateChanged: opts.OnBinaryStateChanged,
			probeCache:     make(map[string]cachedBinaryProbe),
		},
		catalog: codexCatalogState{
			onStatusChange: opts.OnCodexStatusChanged,
		},
		mcp: codexMCPState{
			sharedBySession: make(map[sharedMCPThreadKey]sharedMCPAttachment),
			tokenBySession:  make(map[string]sharedMCPToken),
		},
		configuredServerVersion: configuredVer,
		transportFactory:        opts.CodexTransportFactory,
	}
}

type codexBinaryState struct {
	releaseFeedURL string
	onStateChanged func(agentproto.ProviderBinaryState)
	mu             sync.Mutex
	cfg            agentproto.ProviderBinaryConfig
	cachedLatest   string
	cachedAsset    *agentproto.ProviderReleaseAsset
	lastCheckedAt  int64
	phase          string
	operationID    string
	targetVersion  string
	downloaded     int64
	totalBytes     int64
	progressLine   string
	errorKind      string
	errorDetail    string
	lastBroadcast  string
	opCancel       context.CancelFunc
	autoTimer      *time.Timer
	probeMu        sync.Mutex
	probeCache     map[string]cachedBinaryProbe
}

type codexRateLimitsState struct {
	mu     sync.Mutex
	probed bool
	data   CodexRateLimitsData
}

func (s *Service) clearAllSharedMCPAttachments() {
	if s == nil {
		return
	}
	s.codex.mcp.mu.Lock()
	s.codex.mcp.sharedBySession = make(map[sharedMCPThreadKey]sharedMCPAttachment)
	s.codex.mcp.tokenBySession = make(map[string]sharedMCPToken)
	s.codex.mcp.mu.Unlock()
}
