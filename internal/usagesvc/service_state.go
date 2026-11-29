package usagesvc

import (
	"kong/internal/kongproto"
	"sync"
	"time"
)

type transcriptCacheState struct {
	fileCache           map[string]*cachedTranscriptFile
	antigravityCache    map[string]*cachedAntigravityDB
	openCodeCache       map[string]*cachedOpenCodeDB
	openCodeRowCache    map[string]*openCodeTableRowCache
	cacheLoaded         bool
	cacheDirty          bool
	cacheSaving         bool
	cacheFlushDone      chan struct{}
	asyncCacheThreshold int
	coveredSinceMs      *int64
}

type providerQuotaCache struct {
	cursorCache             map[string]*cursorAccountCacheEntry
	cursorLastFail          map[string]time.Time
	cursorCacheLoaded       bool
	cursorSessions          map[string]*cursorSession
	cursorLastLimits        []kongproto.ProviderAccountLimits
	cursorLimitsAt          time.Time
	claudeLastLimits        []kongproto.ProviderAccountLimits
	claudeLimitsAt          time.Time
	claudeProbedCLIVer      string
	claudePendingRedeemReqs map[string]string // creditID -> idempotent request_id across unsettled failures
	redeemMu                sync.Mutex
	grokRefreshMu           sync.Mutex
	grokLastLimits          []kongproto.ProviderAccountLimits
	grokLimitsAt            time.Time
	grokMemToken            *grokCachedToken
	grokFailedRefreshFP     string
	openCodeLastLimits      []kongproto.ProviderAccountLimits
	openCodeLimitsAt        time.Time
	hubLastLimits           []kongproto.ProviderAccountLimits
	hubLastErrors           []string
	hubLimitsAt             time.Time
}
