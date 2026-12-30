package kongproto

import (
	"maps"
	"slices"
)

const (
	// ContractVersion tracks the usage summary schema version aligned with T3 Code.
	ContractVersion = 6
	// MergeCompatibleSince is the minimum contract version accepted during multi-host merge.
	MergeCompatibleSince = 4
	// DefaultRetentionDays retains deleted transcript scan records for 92 days.
	DefaultRetentionDays = 92
)

// ProviderKind identifies a supported AI coding tool or transcript provider.
type ProviderKind string

const (
	ProviderCodex       ProviderKind = "codex"
	ProviderClaude      ProviderKind = "claude"
	ProviderGrok        ProviderKind = "grok"
	ProviderCursor      ProviderKind = "cursor"
	ProviderOpenCode    ProviderKind = "opencode"
	ProviderAntigravity ProviderKind = "antigravity"
	ProviderPi          ProviderKind = "pi"
	ProviderMuse        ProviderKind = "muse"
)

// AllProviders lists providers in T3 Code's presentation priority order.
var AllProviders = []ProviderKind{
	ProviderCodex,
	ProviderClaude,
	ProviderGrok,
	ProviderCursor,
	ProviderOpenCode,
	ProviderAntigravity,
	ProviderPi,
	ProviderMuse,
}

// Resolution selects daily or hourly bucketing.
type Resolution string

const (
	ResolutionDay  Resolution = "day"
	ResolutionHour Resolution = "hour"
)

// Speed selects model inference speed tier.
type Speed string

const (
	SpeedStandard  Speed = "standard"
	SpeedFast      Speed = "fast"
	SpeedUltrafast Speed = "ultrafast"
)

// CostSource identifies how a bucket or model's USD cost was determined.
type CostSource string

const (
	CostSourceProviderReported CostSource = "providerReported"
	CostSourceModelPriced      CostSource = "modelPriced"
	CostSourceUnpriced         CostSource = "unpriced"
)

// SourceStatus reports the scan status of one provider directory.
type SourceStatus string

const (
	SourceStatusOK      SourceStatus = "ok"
	SourceStatusMissing SourceStatus = "missing"
	SourceStatusPartial SourceStatus = "partial"
	SourceStatusFailed  SourceStatus = "failed"
)

// TokenTotals stores disjoint input/cache channels plus output tokens (inclusive of reasoning).
type TokenTotals struct {
	UncachedInputTokens int64 `json:"uncachedInputTokens"`
	CachedInputTokens   int64 `json:"cachedInputTokens"`
	CacheCreationTokens int64 `json:"cacheCreationTokens"`
	OutputTokens        int64 `json:"outputTokens"`
	ReasoningTokens     int64 `json:"reasoningTokens"`
}

// Total returns total processed tokens. ReasoningTokens is already inside OutputTokens.
func (t TokenTotals) Total() int64 {
	return max(0, t.UncachedInputTokens) +
		max(0, t.CachedInputTokens) +
		max(0, t.CacheCreationTokens) +
		max(0, t.OutputTokens)
}

// Add accumulates another TokenTotals into t.
func (t *TokenTotals) Add(other TokenTotals) {
	t.UncachedInputTokens += other.UncachedInputTokens
	t.CachedInputTokens += other.CachedInputTokens
	t.CacheCreationTokens += other.CacheCreationTokens
	t.OutputTokens += other.OutputTokens
	t.ReasoningTokens += other.ReasoningTokens
}

// CategoryCost splits USD cost across billing token channels.
type CategoryCost struct {
	Input      float64 `json:"input"`
	CacheRead  float64 `json:"cacheRead"`
	CacheWrite float64 `json:"cacheWrite"`
	Output     float64 `json:"output"`
}

// Add accumulates another CategoryCost into c.
func (c *CategoryCost) Add(other CategoryCost) {
	c.Input += other.Input
	c.CacheRead += other.CacheRead
	c.CacheWrite += other.CacheWrite
	c.Output += other.Output
}

// Sum returns total split USD cost.
func (c CategoryCost) Sum() float64 {
	return c.Input + c.CacheRead + c.CacheWrite + c.Output
}

// UsageBucket summarizes usage for one (day, hourStart?, provider, model) cell.
type UsageBucket struct {
	Day              string        `json:"day"`
	HourStart        string        `json:"hourStart,omitempty"`
	Provider         ProviderKind  `json:"provider"`
	Model            string        `json:"model"`
	Totals           TokenTotals   `json:"totals"`
	CostUSD          float64       `json:"costUsd"`
	CacheSavingsUSD  float64       `json:"cacheSavingsUsd"`
	CategoryCostUSD  *CategoryCost `json:"categoryCostUsd,omitempty"`
	FastCostUSD      float64       `json:"fastCostUsd,omitempty"`
	UltrafastCostUSD float64       `json:"ultrafastCostUsd,omitempty"`
	SpeedPremiumUSD  float64       `json:"speedPremiumUsd,omitempty"`
	CostSource       CostSource    `json:"costSource"`
	Records          int           `json:"records"`
	UnpricedRecords  int           `json:"unpricedRecords"`
	UnpricedTokens   int64         `json:"unpricedTokens,omitempty"`
	Sessions         int           `json:"sessions"`
}

// SourceFingerprint uniquely identifies one physical transcript store to deduplicate shared disks.
type SourceFingerprint struct {
	HostID           string       `json:"hostId"`
	Provider         ProviderKind `json:"provider"`
	ResolvedHomePath string       `json:"resolvedHomePath"`
	VolumeID         string       `json:"volumeId"`
}

// UsageSource reports scan diagnostics and distinct session counts for one provider directory.
type UsageSource struct {
	Fingerprint      SourceFingerprint `json:"fingerprint"`
	Status           SourceStatus      `json:"status"`
	ScannedFiles     int               `json:"scannedFiles"`
	SkippedFiles     int               `json:"skippedFiles"`
	MalformedRecords int               `json:"malformedRecords"`
	DistinctSessions int               `json:"distinctSessions"`
	Message          string            `json:"message,omitempty"`
}

// UsagePricing describes the active model pricing table state.
type UsagePricing struct {
	Status      string `json:"status"` // "fresh", "cached", "bundled", "unavailable"
	Source      string `json:"source"`
	FetchedAt   string `json:"fetchedAt,omitempty"`
	KnownModels int    `json:"knownModels"`
}

// ModelPriceOverride stores custom per-million-token pricing for one model ID.
type ModelPriceOverride struct {
	InputCostPerMillionTokens      float64  `json:"inputCostPerMillionTokens"`
	OutputCostPerMillionTokens     float64  `json:"outputCostPerMillionTokens"`
	CacheReadCostPerMillionTokens  *float64 `json:"cacheReadCostPerMillionTokens,omitempty"`
	CacheWriteCostPerMillionTokens *float64 `json:"cacheWriteCostPerMillionTokens,omitempty"`
}

// Clone returns a deep copy of ModelPriceOverride.
func (m ModelPriceOverride) Clone() ModelPriceOverride {
	cp := m
	if m.CacheReadCostPerMillionTokens != nil {
		v := *m.CacheReadCostPerMillionTokens
		cp.CacheReadCostPerMillionTokens = &v
	}
	if m.CacheWriteCostPerMillionTokens != nil {
		v := *m.CacheWriteCostPerMillionTokens
		cp.CacheWriteCostPerMillionTokens = &v
	}
	return cp
}

// UsageModelSelector targets a single model (optionally scoped to one provider).
type UsageModelSelector struct {
	Provider string `json:"provider,omitempty"`
	Model    string `json:"model"`
}

// UsageModelFilter includes or excludes raw model IDs before aliasing.
type UsageModelFilter struct {
	Include []UsageModelSelector `json:"include,omitempty"`
	Exclude []UsageModelSelector `json:"exclude,omitempty"`
}

// Clone returns a deep copy of UsageModelFilter.
func (f *UsageModelFilter) Clone() *UsageModelFilter {
	if f == nil {
		return nil
	}
	cp := &UsageModelFilter{}
	if len(f.Include) > 0 {
		cp.Include = slices.Clone(f.Include)
	}
	if len(f.Exclude) > 0 {
		cp.Exclude = slices.Clone(f.Exclude)
	}
	return cp
}

// UsageSettings holds server-side usage retention, custom prices, model aliases, and filters.
// MagpieEndpoint is where this computer's Magpie is; empty lets Kong find it.
type UsageSettings struct {
	RetentionDays  int                           `json:"retentionDays"` // <=0 means unlimited
	PriceOverrides map[string]ModelPriceOverride `json:"priceOverrides,omitempty"`
	ModelAliases   map[string]string             `json:"modelAliases,omitempty"`
	ModelFilter    *UsageModelFilter             `json:"modelFilter,omitempty"`
	MagpieEndpoint string                        `json:"magpieEndpoint,omitempty"`
}

// Clone returns a deep copy of UsageSettings.
func (s UsageSettings) Clone() UsageSettings {
	cp := UsageSettings{
		RetentionDays:  s.RetentionDays,
		ModelFilter:    s.ModelFilter.Clone(),
		MagpieEndpoint: s.MagpieEndpoint,
	}
	if len(s.PriceOverrides) > 0 {
		cp.PriceOverrides = make(map[string]ModelPriceOverride, len(s.PriceOverrides))
		for k, v := range s.PriceOverrides {
			cp.PriceOverrides[k] = v.Clone()
		}
	}
	if len(s.ModelAliases) > 0 {
		cp.ModelAliases = maps.Clone(s.ModelAliases)
	}
	return cp
}

// UsageSettingsPatch updates price overrides, model aliases, filters, retention, or where the Magpie is on a server.
// Setting a map value to nil removes that key when patching. An empty MagpieEndpoint lets Kong find the Magpie by
// itself. MagpieKey is the gateway key a Magpie asks for: it is kept on the server and never sent back, an empty one
// removes it, and another MagpieEndpoint forgets it.
type UsageSettingsPatch struct {
	RetentionDays    *int                           `json:"retentionDays,omitempty"`
	PriceOverrides   map[string]*ModelPriceOverride `json:"priceOverrides,omitempty"`
	ModelAliases     map[string]*string             `json:"modelAliases,omitempty"`
	ModelFilter      *UsageModelFilter              `json:"modelFilter,omitempty"`
	ClearModelFilter bool                           `json:"clearModelFilter,omitempty"`
	MagpieEndpoint   *string                        `json:"magpieEndpoint,omitempty"`
	MagpieKey        *string                        `json:"magpieKey,omitempty"`
}

// SummaryInput selects a window and timezone for usage.summary.
type SummaryInput struct {
	SinceDay     string            `json:"sinceDay"`
	UntilDay     string            `json:"untilDay"`
	TimeZone     string            `json:"timeZone"`
	Resolution   Resolution        `json:"resolution,omitempty"`
	SinceTime    string            `json:"sinceTime,omitempty"`
	UntilTime    string            `json:"untilTime,omitempty"`
	ForceRefresh bool              `json:"forceRefresh,omitempty"`
	ModelFilter  *UsageModelFilter `json:"modelFilter,omitempty"`
}

// Summary is the host-level response from usage.summary.
type Summary struct {
	ContractVersion int           `json:"contractVersion"`
	ReadAt          string        `json:"readAt"`
	TimeZone        string        `json:"timeZone"`
	SinceDay        string        `json:"sinceDay"`
	UntilDay        string        `json:"untilDay"`
	Resolution      Resolution    `json:"resolution,omitempty"`
	SinceTime       string        `json:"sinceTime,omitempty"`
	UntilTime       string        `json:"untilTime,omitempty"`
	Buckets         []UsageBucket `json:"buckets"`
	Sources         []UsageSource `json:"sources"`
	Pricing         UsagePricing  `json:"pricing"`
	ScanDurationMs  int64         `json:"scanDurationMs"`
	Settings        UsageSettings `json:"settings"`
}

// LimitWindowKind identifies a quota window interval class.
type LimitWindowKind string

const (
	LimitWindowSession LimitWindowKind = "session"
	LimitWindowDaily   LimitWindowKind = "daily"
	LimitWindowWeekly  LimitWindowKind = "weekly"
	LimitWindowMonthly LimitWindowKind = "monthly"
	LimitWindowOther   LimitWindowKind = "other"
)

// LimitWindow represents one rate-limit quota window (session, weekly, monthly).
type LimitWindow struct {
	ID                 string          `json:"id"`
	Kind               LimitWindowKind `json:"kind"`
	Label              string          `json:"label"`
	UsedPercent        float64         `json:"usedPercent"`
	WindowDurationMins int64           `json:"windowDurationMins,omitempty"`
	ResetsAt           string          `json:"resetsAt,omitempty"`
	Spend              *SpendCap       `json:"spend,omitempty"`
	// CheckedAt is set when this window was read on its own, later than the
	// rest of its account.
	CheckedAt string `json:"checkedAt,omitempty"`
}

// ResetCreditOption describes one redeemable grant choice (e.g. Claude cedar_ember grants).
type ResetCreditOption struct {
	CreditID       string `json:"creditId"`
	Label          string `json:"label"`
	Description    string `json:"description,omitempty"`
	AvailableCount int    `json:"availableCount"`
	ExpiresAt      string `json:"expiresAt,omitempty"`
}

// ResetCredits tracks available banked rate-limit reset credits.
type ResetCredits struct {
	AvailableCount int                 `json:"availableCount"`
	NextExpiresAt  string              `json:"nextExpiresAt,omitempty"`
	NextCreditID   string              `json:"nextCreditId,omitempty"`
	Options        []ResetCreditOption `json:"options,omitempty"`
}

// AccountCredits tracks an account's spendable credit balance (e.g. Codex CreditsSnapshot).
// Unit is empty for credits.
type AccountCredits struct {
	HasCredits bool      `json:"hasCredits"`
	Unlimited  bool      `json:"unlimited"`
	Balance    string    `json:"balance,omitempty"`
	Unit       SpendUnit `json:"unit,omitempty"`
}

// Provider limit unavailability reasons reported by host probes.
const (
	UnavailableReasonProbeFailed  = "probeFailed"
	UnavailableReasonAuthRequired = "authRequired"
)

// SourceMagpie is the SourceID of an account that the Magpie of the computer
// holds, whether or not an agent is signed in to it there.
const SourceMagpie = "magpie"

// ProviderAccountLimits reports live rate-limit windows for one provider account on a host.
// DriverName names a provider that is not in AllProviders, and AccountName an
// account that has no email.
type ProviderAccountLimits struct {
	Driver      ProviderKind `json:"driver"`
	DriverName  string       `json:"driverName,omitempty"`
	AccountKey  string       `json:"accountKey"`
	AccountName string       `json:"accountName,omitempty"`
	// InstanceIDs are the agent's logins that use this account, such as "work".
	InstanceIDs         []string        `json:"instanceIds,omitempty"`
	Email               string          `json:"email,omitempty"`
	WorkspaceID         string          `json:"workspaceId,omitempty"`
	WorkspaceName       string          `json:"workspaceName,omitempty"`
	AuthMode            string          `json:"authMode,omitempty"`
	PlanType            string          `json:"planType,omitempty"`
	SubscriptionSharing bool            `json:"subscriptionSharing,omitempty"`
	CheckedAt           string          `json:"checkedAt"`
	Windows             []LimitWindow   `json:"windows,omitempty"`
	ResetCredits        *ResetCredits   `json:"resetCredits,omitempty"`
	Credits             *AccountCredits `json:"credits,omitempty"`
	ZeroSpendCap        bool            `json:"zeroSpendCap,omitempty"`
	UnavailableReason   string          `json:"unavailableReason,omitempty"`
	Message             string          `json:"message,omitempty"`
	SourceID            string          `json:"sourceId,omitempty"`
	SourceLabel         string          `json:"sourceLabel,omitempty"`
	Redeemable          bool            `json:"redeemable,omitempty"`
}

// LimitsSnapshot is returned by usage.limits.
type LimitsSnapshot struct {
	HostID       string                  `json:"hostId"`
	ReadAt       string                  `json:"readAt"`
	Accounts     []ProviderAccountLimits `json:"accounts"`
	SourceErrors []string                `json:"sourceErrors,omitempty"`
}

// OwnAccounts lists the accounts the computer's agents are signed in to, each
// once, without those that only its Magpie holds. A computer with an older Kong
// sends every reading of an account.
func (s LimitsSnapshot) OwnAccounts() []ProviderAccountLimits {
	return JoinAccountReadings(slices.DeleteFunc(slices.Clone(s.Accounts), func(a ProviderAccountLimits) bool { return a.SourceID != "" }))
}

// ConsumeResetCreditInput identifies a reset credit to redeem.
type ConsumeResetCreditInput struct {
	Driver     ProviderKind `json:"driver,omitempty"`
	AccountKey string       `json:"accountKey,omitempty"`
	CreditID   string       `json:"creditId,omitempty"`
	RequestID  string       `json:"requestId,omitempty"`
}

// ConsumeResetCreditResult reports the outcome of usage.limits.consumeResetCredit.
type ConsumeResetCreditResult struct {
	Outcome string `json:"outcome"` // "reset", "nothingToReset", "noCredit", "alreadyRedeemed"
	Warning string `json:"warning,omitempty"`
}
