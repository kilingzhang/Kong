package usagesvc

import (
	"kong/internal/kongproto"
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
	cursorCache       map[string]*cursorAccountCacheEntry
	cursorLastFail    map[string]time.Time
	cursorCacheLoaded bool
	cursorSessions    map[string]*cursorSession
	cursorLastLimits  []kongproto.ProviderAccountLimits
	cursorLimitsAt    time.Time
}
