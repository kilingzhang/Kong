package kongproto

import (
	"fmt"
	"math"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// HostLimitAccount binds a ProviderAccountLimits snapshot to the Kong host(s) that reported it.
type HostLimitAccount struct {
	ServerID       string
	ServerLabel    string
	ServerLabels   []string
	RedeemServerID string
	Account        ProviderAccountLimits
}

// PaceDirection indicates spending pace relative to elapsed window time.
type PaceDirection string

const (
	PaceAhead PaceDirection = "ahead"
	PaceOn    PaceDirection = "on"
	PaceUnder PaceDirection = "under"
)

// PaceInfo summarizes window pace vs elapsed wall-clock time.
type PaceInfo struct {
	Valid                bool
	ElapsedShare         float64
	PaceRemainingPercent int
	Gap                  float64
	Direction            PaceDirection
}

// PoolSegment represents one account's quota slice within a pooled window bar.
type PoolSegment struct {
	AccountKey          string
	ServerID            string
	ServerLabel         string
	ServerLabels        []string
	RedeemServerID      string
	Email               string
	WorkspaceID         string
	WorkspaceName       string
	AuthMode            string
	PlanType            string
	SubscriptionSharing bool
	RemainingPercent    int
	UsedPercent         float64
	WindowDurationMins  int64
	ResetsAt            string
	ResetsAtMs          int64
	RefillPercent       int
	ZeroSpendCap        bool
	ResetCredits        *ResetCredits
	Credits             *AccountCredits
	Pace                PaceInfo
	CapacityWeight      float64
	SourceID            string
	SourceLabel         string
	SourceEndpoint      string
	HubAccountID        string
	Redeemable          bool
	Spend               *SpendCap
}

// PoolWindow pools matching quota windows across all deduplicated accounts for a provider.
type PoolWindow struct {
	PoolKey          string
	ID               string
	Kind             LimitWindowKind
	Label            string
	RemainingPercent int
	NextRefillAt     string
	NextRefillPct    int
	Pace             PaceInfo
	Segments         []PoolSegment
	Spend            *SpendCap
}

// LimitPool groups deduplicated accounts, windows, and external usage links for one provider.
type LimitPool struct {
	Driver              ProviderKind
	Accounts            []HostLimitAccount
	Windows             []PoolWindow
	AuthRequired        []string
	HasChatGPTSharing   bool
	HasCredits          bool
	CreditsUnlimited    bool
	TotalCreditsBalance string
	Errors              []string
}

// IsProviderAuthError reports whether a quota probe failed because the provider
// sign-in was revoked or expired, rather than because of a transient upstream issue.
func IsProviderAuthError(errText string) bool {
	lower := strings.ToLower(strings.TrimSpace(errText))
	if lower == "" {
		return false
	}
	for _, marker := range []string{
		"token_revoked",
		"invalid_token",
		"invalidated oauth token",
		"invalid oauth token",
		"authentication required",
		"not logged in",
		"login required",
		"token has expired",
		"token expired",
		"refresh token expired",
		"invalid refresh token",
		"unauthorized",
		"401 unauthorized",
		"status 401",
	} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

func parseCreditsAmount(raw string) (float64, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return 0, false
	}
	val, err := strconv.ParseFloat(trimmed, 64)
	if err != nil || math.IsNaN(val) || math.IsInf(val, 0) {
		return 0, false
	}
	return val, true
}

func parsePositiveCredits(raw string) bool {
	val, ok := parseCreditsAmount(raw)
	if !ok {
		return false
	}
	return math.Round(max(0, val)*100)/100 > 0
}

// NormalizeCreditsBalance rounds valid numeric credit balances to 2 decimal places so
// sub-cent fluctuations do not cause spurious snapshot diffs.
func NormalizeCreditsBalance(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	val, ok := parseCreditsAmount(trimmed)
	if !ok {
		return trimmed
	}
	if val < 0 {
		val = 0
	}
	rounded := math.Round(val*100) / 100
	if rounded < 0.005 {
		return "0"
	}
	return strconv.FormatFloat(rounded, 'f', -1, 64)
}

func addThousandsCommas(intPart string) string {
	n := len(intPart)
	if n <= 3 {
		return intPart
	}
	var b strings.Builder
	b.Grow(n + (n-1)/3)
	rem := n % 3
	if rem == 0 {
		rem = 3
	}
	b.WriteString(intPart[:rem])
	for i := rem; i < n; i += 3 {
		b.WriteByte(',')
		b.WriteString(intPart[i : i+3])
	}
	return b.String()
}

// FormatCreditsBalance formats a credit balance with comma thousands separators and constant
// 2-decimal precision for non-integer values so live tnum displays do not jitter in width.
func FormatCreditsBalance(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "0"
	}
	val, ok := parseCreditsAmount(trimmed)
	if !ok {
		return trimmed
	}
	rounded := math.Round(max(0, val)*100) / 100
	if math.Abs(rounded-math.Round(rounded)) < 0.005 {
		return addThousandsCommas(strconv.FormatInt(int64(math.Round(rounded)), 10))
	}
	s := fmt.Sprintf("%.2f", rounded)
	dot := strings.IndexByte(s, '.')
	if dot < 0 {
		return addThousandsCommas(s)
	}
	return addThousandsCommas(s[:dot]) + s[dot:]
}

// HasDisplayableCredits reports whether account credits should be shown in Limits UI.
func HasDisplayableCredits(c *AccountCredits) bool {
	return c != nil && (c.Unlimited || c.HasCredits || parsePositiveCredits(c.Balance))
}

// IsDepletedCredits reports whether an account with credits has zero spendable balance left.
func IsDepletedCredits(c *AccountCredits) bool {
	return c != nil && !c.Unlimited && c.HasCredits && !parsePositiveCredits(c.Balance)
}

func ClampPercent(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return max(0, min(100, v))
}

// ComputePace calculates T3 Code's even-pace marker and directional pace status.
func ComputePace(usedPercent float64, windowDurationMins int64, resetsAt string, now time.Time) PaceInfo {
	if windowDurationMins <= 0 || strings.TrimSpace(resetsAt) == "" {
		return PaceInfo{}
	}
	resetT, err := time.Parse(time.RFC3339, resetsAt)
	if err != nil {
		if t2, err2 := time.Parse(time.RFC3339Nano, resetsAt); err2 == nil {
			resetT = t2
		} else {
			return PaceInfo{}
		}
	}
	length := time.Duration(windowDurationMins) * time.Minute
	if length <= 0 {
		return PaceInfo{}
	}
	remaining := resetT.Sub(now)
	elapsedShare := 1.0 - float64(remaining)/float64(length)
	elapsedShare = max(0, min(1, elapsedShare))
	paceRemaining := int(math.Round((1.0 - elapsedShare) * 100.0))
	gap := ClampPercent(usedPercent) - elapsedShare*100.0
	dir := PaceOn
	if gap > 5 {
		dir = PaceAhead
	} else if gap < -5 {
		dir = PaceUnder
	}
	return PaceInfo{
		Valid:                true,
		ElapsedShare:         elapsedShare,
		PaceRemainingPercent: max(0, min(100, paceRemaining)),
		Gap:                  gap,
		Direction:            dir,
	}
}

// ValidEmailAddress returns raw trimmed if it looks like an email address, or "".
func ValidEmailAddress(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" || strings.ContainsAny(s, " \t\r\n") {
		return ""
	}
	at := strings.IndexByte(s, '@')
	if at <= 0 || at == len(s)-1 {
		return ""
	}
	if strings.IndexByte(s[at+1:], '@') >= 0 {
		return ""
	}
	return s
}

// AntigravityPlanLabel returns raw trimmed if it represents a subscription tier/plan label
// rather than an email address or generic account placeholder.
func AntigravityPlanLabel(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || ValidEmailAddress(trimmed) != "" {
		return ""
	}
	switch strings.ToLower(trimmed) {
	case "google account", "gemini enterprise", "gemini api key", "google cloud api key":
		return ""
	default:
		return trimmed
	}
}

// normalizeProviderAccountLimitForPool strips non-email display labels (such as Antigravity
// tier names like "Google AI Ultra") from Email and promotes tier names to PlanType when unset.
func normalizeProviderAccountLimitForPool(acct ProviderAccountLimits) ProviderAccountLimits {
	if acct.Driver != ProviderAntigravity {
		return acct
	}
	email := strings.TrimSpace(acct.Email)
	if email != "" && ValidEmailAddress(email) == "" {
		if strings.TrimSpace(acct.PlanType) == "" {
			if plan := AntigravityPlanLabel(email); plan != "" {
				acct.PlanType = plan
			}
		}
		acct.Email = ""
	} else {
		acct.Email = email
	}
	return acct
}

func isGenericFallbackAccountKey(key string) bool {
	switch strings.ToLower(strings.TrimSpace(key)) {
	case "", "codex-default", "claude-default", "claude:default", "default",
		"antigravity-oauth-personal", "antigravity-oauth-business",
		"antigravity-gemini-api-key", "antigravity-agent-platform", "antigravity-default":
		return true
	default:
		return false
	}
}

func baseAccountKey(acct ProviderAccountLimits) string {
	if email := strings.ToLower(strings.TrimSpace(acct.Email)); email != "" {
		return string(acct.Driver) + ":" + email
	}
	key := strings.TrimSpace(acct.AccountKey)
	if !isGenericFallbackAccountKey(key) && !strings.HasPrefix(key, "hub:") {
		return string(acct.Driver) + ":key:" + key
	}
	return ""
}

func isLocalHubHost(host string) bool {
	h := strings.ToLower(strings.TrimSpace(strings.TrimSuffix(host, ".")))
	if h == "" || h == "localhost" || strings.HasSuffix(h, ".localhost") {
		return true
	}
	addr, err := netip.ParseAddr(h)
	if err != nil {
		return false
	}
	addr = addr.Unmap()
	return addr.IsLoopback() || addr.IsUnspecified()
}

// hubIdentity matches T3 Code's hubIdentity: source IDs are host-local, so only a non-local
// remote endpoint identifies the same hub across multiple hosts.
func hubIdentity(serverID, sourceID, endpoint string) string {
	ep := strings.TrimSpace(endpoint)
	if ep != "" {
		if u, err := url.Parse(ep); err == nil && (u.Scheme == "http" || u.Scheme == "https") {
			if host := u.Hostname(); host != "" && !isLocalHubHost(host) {
				return ep
			}
		}
	}
	return serverID + ":" + sourceID
}

func antigravityWindowsMatchAccount(a, b ProviderAccountLimits) bool {
	if a.Driver != ProviderAntigravity || b.Driver != ProviderAntigravity {
		return false
	}
	if amA, amB := strings.TrimSpace(a.AuthMode), strings.TrimSpace(b.AuthMode); amA != "" && amB != "" && !strings.EqualFold(amA, amB) {
		return false
	}
	if ptA, ptB := strings.TrimSpace(a.PlanType), strings.TrimSpace(b.PlanType); ptA != "" && ptB != "" && !strings.EqualFold(ptA, ptB) {
		return false
	}
	if len(a.Windows) == 0 || len(b.Windows) == 0 {
		return false
	}
	bByID := make(map[string]LimitWindow, len(b.Windows))
	for _, w := range b.Windows {
		if w.ID != "" {
			bByID[w.ID] = w
		}
	}
	activeResetMatches := 0
	for _, wa := range a.Windows {
		wb, ok := bByID[wa.ID]
		if !ok {
			continue
		}
		if wa.Kind != wb.Kind {
			return false
		}
		raMs := ParseTimeMs(wa.ResetsAt)
		rbMs := ParseTimeMs(wb.ResetsAt)
		if raMs > 0 && rbMs > 0 {
			diff := raMs - rbMs
			if diff < 0 {
				diff = -diff
			}
			if diff > 60_000 {
				return false
			}
			if wa.UsedPercent > 0 && wb.UsedPercent > 0 && diff <= 5_000 {
				activeResetMatches++
			}
		}
	}
	return activeResetMatches > 0
}

// resolveHostLimitAccountKeys builds a T3 Code-aligned multi-pass identity resolver across all
// normalized raw reports (including unreadable logins) so single-workspace accounts merge cleanly,
// multi-workspace accounts under the same email stay distinct, and email-less Antigravity reports
// merge when their active quota reset windows unambiguously identify the same account.
func resolveHostLimitAccountKeys(raw []HostLimitAccount) []string {
	workspacesByBase := make(map[string]map[string]struct{})
	for _, item := range raw {
		base := baseAccountKey(item.Account)
		ws := strings.ToLower(strings.TrimSpace(item.Account.WorkspaceID))
		if base != "" && ws != "" {
			if workspacesByBase[base] == nil {
				workspacesByBase[base] = make(map[string]struct{})
			}
			workspacesByBase[base][ws] = struct{}{}
		}
	}
	directKey := func(item HostLimitAccount) string {
		if base := baseAccountKey(item.Account); base != "" {
			ws := strings.ToLower(strings.TrimSpace(item.Account.WorkspaceID))
			if ws != "" {
				return base + ":" + ws
			}
			known := workspacesByBase[base]
			if len(known) == 0 {
				return base
			}
			if len(known) == 1 {
				for only := range known {
					return base + ":" + only
				}
			}
		}
		if item.Account.SourceID != "" {
			hub := hubIdentity(item.ServerID, item.Account.SourceID, item.Account.SourceEndpoint)
			id := strings.TrimSpace(item.Account.HubAccountID)
			if id == "" {
				id = strings.TrimSpace(item.Account.AccountKey)
			}
			ws := strings.ToLower(strings.TrimSpace(item.Account.WorkspaceID))
			if ws != "" {
				return string(item.Account.Driver) + ":hub:" + hub + ":" + id + ":" + ws
			}
			return string(item.Account.Driver) + ":hub:" + hub + ":" + id
		}
		key := strings.TrimSpace(item.Account.AccountKey)
		if key == "" {
			key = "default"
		}
		return string(item.Account.Driver) + ":host:" + item.ServerID + ":" + key
	}

	keys := make([]string, len(raw))
	var identifiedAgy []int
	var anonAgy []int
	for i, item := range raw {
		keys[i] = directKey(item)
		if item.Account.Driver != ProviderAntigravity || item.Account.SourceID != "" || len(item.Account.Windows) == 0 {
			continue
		}
		if baseAccountKey(item.Account) != "" {
			identifiedAgy = append(identifiedAgy, i)
		} else if isGenericFallbackAccountKey(item.Account.AccountKey) {
			anonAgy = append(anonAgy, i)
		}
	}

	if len(anonAgy) == 0 {
		return keys
	}

	var unmatchedAnon []int
	for _, i := range anonAgy {
		matchedKeys := make(map[string]struct{})
		for _, j := range identifiedAgy {
			if antigravityWindowsMatchAccount(raw[i].Account, raw[j].Account) {
				matchedKeys[keys[j]] = struct{}{}
			}
		}
		if len(matchedKeys) == 1 {
			for only := range matchedKeys {
				keys[i] = only
			}
			continue
		}
		if len(matchedKeys) == 0 {
			unmatchedAnon = append(unmatchedAnon, i)
		}
	}

	if len(unmatchedAnon) > 1 {
		sort.SliceStable(unmatchedAnon, func(a, b int) bool {
			return keys[unmatchedAnon[a]] < keys[unmatchedAnon[b]]
		})
		type anonCluster struct {
			key     string
			members []int
		}
		var clusters []anonCluster
		for _, idx := range unmatchedAnon {
			matchClusterIdx := -1
			ambiguous := false
			for ci := range clusters {
				allMatch := true
				for _, mIdx := range clusters[ci].members {
					if !antigravityWindowsMatchAccount(raw[idx].Account, raw[mIdx].Account) {
						allMatch = false
						break
					}
				}
				if allMatch {
					if matchClusterIdx >= 0 {
						ambiguous = true
						break
					}
					matchClusterIdx = ci
				}
			}
			if ambiguous || matchClusterIdx < 0 {
				clusters = append(clusters, anonCluster{key: keys[idx], members: []int{idx}})
				continue
			}
			clusters[matchClusterIdx].members = append(clusters[matchClusterIdx].members, idx)
			keys[idx] = clusters[matchClusterIdx].key
		}
	}

	return keys
}

func planCapacityWeight(driver ProviderKind, planType string, kind LimitWindowKind) (float64, bool) {
	p := strings.ToLower(strings.TrimSpace(planType))
	switch driver {
	case ProviderCodex:
		if kind != LimitWindowSession && kind != LimitWindowDaily && kind != LimitWindowWeekly {
			return 0, false
		}
		switch {
		case p == "plus" || p == "edu_plus" || p == "sci_plus" || strings.Contains(p, "plus"):
			return 1, true
		case p == "prolite" || strings.Contains(p, "pro 100") || strings.Contains(p, "pro_100"):
			return 5, true
		case p == "promax" || p == "pro" || p == "edu_pro" || strings.Contains(p, "pro 200") || strings.Contains(p, "pro_200"):
			return 20, true
		}
	case ProviderClaude:
		if kind != LimitWindowSession {
			return 0, false
		}
		switch p {
		case "pro":
			return 1, true
		case "max":
			return 5, true
		case "ultra":
			return 20, true
		}
	}
	return 0, false
}

func ParseTimeMs(iso string) int64 {
	if strings.TrimSpace(iso) == "" {
		return 0
	}
	if t, err := time.Parse(time.RFC3339Nano, iso); err == nil {
		return t.UnixMilli()
	}
	if t, err := time.Parse(time.RFC3339, iso); err == nil {
		return t.UnixMilli()
	}
	return 0
}

// CollectLimitPools deduplicates multi-host provider accounts and builds pooled quota windows.
func CollectLimitPools(raw []HostLimitAccount, now time.Time) []LimitPool {
	if now.IsZero() {
		now = time.Now()
	}
	byDriver, errorsByDriver, authByDriver, dedupKeyByHost := deduplicateHostLimitAccounts(raw)

	var pools []LimitPool
	for _, driver := range AllProviders {
		accs := byDriver[driver]
		errs := errorsByDriver[driver]
		auths := authByDriver[driver]
		if len(accs) == 0 && len(errs) == 0 && len(auths) == 0 {
			continue
		}
		sortDriverLimitAccounts(driver, accs, dedupKeyByHost, now.UnixMilli())
		pool := initDriverLimitPool(driver, accs, errs)
		pool.AuthRequired = auths
		winOrder, segByWin := collectProviderWindowSegments(driver, accs, now)
		for _, wo := range winOrder {
			pool.Windows = append(pool.Windows, aggregateLimitPoolWindow(wo, segByWin[wo.key]))
		}
		pool.Windows = displayPoolWindows(driver, accs, pool.Windows)
		pools = append(pools, pool)
	}
	return pools
}

func displayPoolWindows(driver ProviderKind, accs []HostLimitAccount, windows []PoolWindow) []PoolWindow {
	kindRank := func(k LimitWindowKind) int {
		switch k {
		case LimitWindowSession:
			return 0
		case LimitWindowDaily:
			return 1
		case LimitWindowWeekly:
			return 2
		case LimitWindowMonthly:
			return 3
		default:
			return 4
		}
	}
	switch driver {
	case ProviderAntigravity:
		out := append([]PoolWindow(nil), windows...)
		sort.SliceStable(out, func(i, j int) bool {
			li, rj := out[i], out[j]
			lg := strings.HasPrefix(li.ID, "gemini-")
			rg := strings.HasPrefix(rj.ID, "gemini-")
			if lg != rg {
				return lg
			}
			strip := func(id string) string {
				for _, s := range []string{"-5h", "-weekly", "-quota"} {
					if strings.HasSuffix(id, s) {
						return strings.TrimSuffix(id, s)
					}
				}
				return id
			}
			bi, bj := strip(li.ID), strip(rj.ID)
			if bi != bj {
				return bi < bj
			}
			return kindRank(li.Kind) < kindRank(rj.Kind)
		})
		return out

	case ProviderCursor:
		hasAuto, hasApi := false, false
		var totalWin, autoWin *PoolWindow
		for i := range windows {
			switch windows[i].ID {
			case "totalPercentUsed":
				totalWin = &windows[i]
			case "autoPercentUsed":
				hasAuto = true
				autoWin = &windows[i]
			case "apiPercentUsed":
				hasApi = true
			}
		}
		hasDupTotal := false
		if len(windows) == 2 && totalWin != nil && autoWin != nil && len(totalWin.Segments) == len(autoWin.Segments) {
			hasDupTotal = true
			for _, seg := range totalWin.Segments {
				matched := false
				for _, h := range accs {
					if h.Account.AccountKey != seg.AccountKey {
						continue
					}
					for _, cw := range h.Account.Windows {
						if cw.ID == autoWin.ID && cw.Kind == autoWin.Kind &&
							math.Abs(ClampPercent(cw.UsedPercent)-seg.UsedPercent) < 0.01 &&
							cw.ResetsAt == seg.ResetsAt {
							matched = true
							break
						}
					}
				}
				if !matched {
					hasDupTotal = false
					break
				}
			}
		}
		hideTotal := (hasAuto && hasApi) || hasDupTotal
		rank := func(id string) int {
			switch id {
			case "totalPercentUsed":
				return 0
			case "autoPercentUsed":
				return 1
			case "apiPercentUsed":
				return 2
			default:
				return 3
			}
		}
		out := make([]PoolWindow, 0, len(windows))
		for _, w := range windows {
			if hideTotal && w.ID == "totalPercentUsed" {
				continue
			}
			out = append(out, w)
		}
		sort.SliceStable(out, func(i, j int) bool {
			return rank(out[i].ID) < rank(out[j].ID)
		})
		return out

	default:
		out := append([]PoolWindow(nil), windows...)
		sort.SliceStable(out, func(i, j int) bool {
			return kindRank(out[i].Kind) < kindRank(out[j].Kind)
		})
		return out
	}
}

// MaskEmail obscures the local part of an email address for privacy until revealed.
func MaskEmail(email string) string {
	trimmed := strings.TrimSpace(email)
	at := strings.IndexByte(trimmed, '@')
	if at <= 0 {
		return trimmed
	}
	domain := trimmed[at:]
	// Cut on characters, never bytes: a short non-ASCII local part must not be
	// split in the middle of a character.
	runes := []rune(trimmed[:at])
	keep := 2
	if len(runes) <= 2 {
		keep = 1
	}
	return string(runes[:keep]) + "***" + domain
}

var agyVerificationURLRe = regexp.MustCompile(`^https://accounts\.google\.com/(?:v3/)?signin/continue\?[^\s\\#]+$`)

// ValidateAntigravityVerificationURL returns raw if it is a trusted Google account verification URL.
func ValidateAntigravityVerificationURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || len(trimmed) > 4096 {
		return ""
	}
	for _, r := range trimmed {
		if r < 0x20 || r == 0x7f || unicode.IsControl(r) || unicode.IsSpace(r) {
			return ""
		}
	}
	if !agyVerificationURLRe.MatchString(trimmed) {
		return ""
	}
	return trimmed
}

// HubPoolResetAt computes the earliest recovery timestamp across a pool of routed accounts
// when all accounts matching `modelID` are currently rate-limited (matching T3 Code `hubPoolResetAt`).
func HubPoolResetAt(accounts []ProviderAccountLimits, modelID string, now time.Time) string {
	var earliest time.Time
	for _, acct := range accounts {
		var acctReset time.Time
		acctLimited := false
		for _, w := range acct.Windows {
			if w.UsedPercent < 100 || !WindowLimitsModel(w.ID, modelID) {
				continue
			}
			acctLimited = true
			if ts, err := time.Parse(time.RFC3339, strings.TrimSpace(w.ResetsAt)); err == nil && ts.After(now) {
				if acctReset.IsZero() || ts.After(acctReset) {
					acctReset = ts
				}
			}
		}
		if !acctLimited {
			// At least one account in the pool is not limited.
			return ""
		}
		if !acctReset.IsZero() && (earliest.IsZero() || acctReset.Before(earliest)) {
			earliest = acctReset
		}
	}
	if earliest.IsZero() {
		return ""
	}
	return earliest.UTC().Format(time.RFC3339)
}

// WindowLimitsModel reports whether a Claude rate-limit window restricts `modelID`
// (matching T3 Code claudeUsageLimits.ts `windowLimitsModel`): generic windows (`five_hour`,
// `seven_day`, `monthly_spend`) apply to every model, whereas model-scoped weekly buckets
// (`seven_day_opus`, `seven_day_sonnet`, `seven_day_fable`, etc.) only block matching models.
func WindowLimitsModel(windowID, modelID string) bool {
	wid := strings.ToLower(strings.TrimSpace(windowID))
	if wid == "" || wid == "five_hour" || wid == "seven_day" || wid == "monthly_spend" {
		return true
	}
	if !strings.HasPrefix(wid, "seven_day_") {
		return true
	}
	scope := strings.TrimPrefix(wid, "seven_day_")
	if scope == "" || scope == "all" || scope == "overall" {
		return true
	}
	m := strings.ToLower(strings.TrimSpace(modelID))
	if m == "" {
		return false
	}
	// Normalize punctuation so "claude-opus-4-6" matches "opus" or "opus_4_6".
	normModel := strings.NewReplacer("-", "_", ".", "_", "/", "_").Replace(m)
	return strings.Contains(normModel, scope)
}

// CloneProviderAccountLimit returns a deep copy of a ProviderAccountLimits entry.
func CloneProviderAccountLimit(a ProviderAccountLimits) ProviderAccountLimits {
	out := a
	if len(a.Windows) > 0 {
		out.Windows = slices.Clone(a.Windows)
	}
	if len(a.Models) > 0 {
		out.Models = slices.Clone(a.Models)
	}
	if a.Credits != nil {
		cp := *a.Credits
		out.Credits = &cp
	}
	if a.ResetCredits != nil {
		cp := *a.ResetCredits
		if len(a.ResetCredits.Options) > 0 {
			cp.Options = slices.Clone(a.ResetCredits.Options)
		}
		out.ResetCredits = &cp
	}
	return out
}

// CloneProviderAccountLimits returns deep copies of a slice of ProviderAccountLimits.
func CloneProviderAccountLimits(list []ProviderAccountLimits) []ProviderAccountLimits {
	if len(list) == 0 {
		return nil
	}
	out := make([]ProviderAccountLimits, len(list))
	for i, item := range list {
		out[i] = CloneProviderAccountLimit(item)
	}
	return out
}

func parseLimitCheckedAt(raw string) (time.Time, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return time.Time{}, false
	}
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t, true
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t, true
	}
	return time.Time{}, false
}

func isStaleProviderAccountLimit(cur, next ProviderAccountLimits) bool {
	if len(cur.Windows) == 0 && !HasDisplayableCredits(cur.Credits) {
		return false
	}
	prevAt, okPrev := parseLimitCheckedAt(cur.CheckedAt)
	nextAt, okNext := parseLimitCheckedAt(next.CheckedAt)
	return okPrev && okNext && nextAt.Before(prevAt)
}

func mergeProviderAccountLimitMeta(prev, next ProviderAccountLimits) ProviderAccountLimits {
	prev = normalizeProviderAccountLimitForPool(prev)
	out := normalizeProviderAccountLimitForPool(CloneProviderAccountLimit(next))
	if out.ResetCredits == nil && prev.ResetCredits != nil {
		cp := *prev.ResetCredits
		if len(prev.ResetCredits.Options) > 0 {
			cp.Options = slices.Clone(prev.ResetCredits.Options)
		}
		out.ResetCredits = &cp
	}
	if out.Credits == nil && prev.Credits != nil {
		cp := *prev.Credits
		out.Credits = &cp
	}
	if out.Email == "" && prev.Email != "" {
		out.Email = prev.Email
	}
	if out.WorkspaceID == "" && prev.WorkspaceID != "" {
		out.WorkspaceID = prev.WorkspaceID
	}
	if out.WorkspaceName == "" && prev.WorkspaceName != "" {
		out.WorkspaceName = prev.WorkspaceName
	}
	if out.PlanType == "" && prev.PlanType != "" {
		out.PlanType = prev.PlanType
	}
	if out.AccountKey == "" || (out.AccountKey == "codex-default" && prev.AccountKey != "") {
		out.AccountKey = prev.AccountKey
	}
	if out.SourceID == "" && prev.SourceID != "" {
		out.SourceID = prev.SourceID
	}
	if out.SourceLabel == "" && prev.SourceLabel != "" {
		out.SourceLabel = prev.SourceLabel
	}
	if out.SourceEndpoint == "" && prev.SourceEndpoint != "" {
		out.SourceEndpoint = prev.SourceEndpoint
	}
	if out.HubAccountID == "" && prev.HubAccountID != "" {
		out.HubAccountID = prev.HubAccountID
	}
	if len(out.Models) == 0 && len(prev.Models) > 0 {
		out.Models = slices.Clone(prev.Models)
	}
	out.Redeemable = out.Redeemable || prev.Redeemable
	out.SubscriptionSharing = out.SubscriptionSharing || prev.SubscriptionSharing
	return out
}

// UpsertProviderAccountLimit merges acct into accounts, preserving existing account metadata
// and ignoring older snapshots when a newer live reading with windows/credits is already present.
func UpsertProviderAccountLimit(accounts []ProviderAccountLimits, acct ProviderAccountLimits) ([]ProviderAccountLimits, bool) {
	if acct.Driver == "" {
		return accounts, false
	}
	acct = normalizeProviderAccountLimitForPool(acct)
	wsCompatible := func(aWS, bWS string) bool {
		aWS = strings.TrimSpace(aWS)
		bWS = strings.TrimSpace(bWS)
		return aWS == "" || bWS == "" || strings.EqualFold(aWS, bWS)
	}
	sameSource := func(cur, next ProviderAccountLimits) bool {
		return strings.TrimSpace(cur.SourceID) == strings.TrimSpace(next.SourceID) &&
			strings.TrimSpace(cur.HubAccountID) == strings.TrimSpace(next.HubAccountID)
	}
	for i := range accounts {
		cur := normalizeProviderAccountLimitForPool(accounts[i])
		if cur.Driver != acct.Driver || !wsCompatible(cur.WorkspaceID, acct.WorkspaceID) || !sameSource(cur, acct) {
			continue
		}
		if cur.AccountKey == acct.AccountKey || (acct.Email != "" && strings.EqualFold(cur.Email, acct.Email)) {
			if isStaleProviderAccountLimit(cur, acct) {
				return accounts, false
			}
			out := slices.Clone(accounts)
			out[i] = mergeProviderAccountLimitMeta(cur, acct)
			return out, true
		}
	}
	if acct.Driver == ProviderCodex && acct.Email == "" && acct.AccountKey == "codex-default" {
		agentIdx := -1
		codexCount := 0
		for i := range accounts {
			if accounts[i].Driver == ProviderCodex {
				agentIdx = i
				codexCount++
			}
		}
		if codexCount == 1 {
			cur := accounts[agentIdx]
			if isStaleProviderAccountLimit(cur, acct) {
				return accounts, false
			}
			out := slices.Clone(accounts)
			out[agentIdx] = mergeProviderAccountLimitMeta(cur, acct)
			return out, true
		}
		if codexCount == 0 && acct.WorkspaceID == "" {
			return accounts, false
		}
	}
	out := append(slices.Clone(accounts), CloneProviderAccountLimit(acct))
	return out, true
}
