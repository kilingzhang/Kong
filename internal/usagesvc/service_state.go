package usagesvc

import (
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
	cursorLastLimits        []ProviderAccountLimits
	cursorLimitsAt          time.Time
	claudeLastLimits        []ProviderAccountLimits
	claudeLimitsAt          time.Time
	claudeProbedCLIVer      string
	claudePendingRedeemReqs map[string]string // creditID -> idempotent request_id across unsettled failures
	redeemMu                sync.Mutex
	grokRefreshMu           sync.Mutex
	grokLastLimits          []ProviderAccountLimits
	grokLimitsAt            time.Time
	grokMemToken            *grokCachedToken
	grokFailedRefreshFP     string
	openCodeLastLimits      []ProviderAccountLimits
	openCodeLimitsAt        time.Time
	hubLastLimits           []ProviderAccountLimits
	hubLastErrors           []string
	hubLimitsAt             time.Time
}
