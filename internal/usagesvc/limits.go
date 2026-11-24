package usagesvc

import (
	"fmt"
	"math"
	"net/netip"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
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
}

// LimitPool groups deduplicated accounts, windows, and external usage links for one provider.
type LimitPool struct {
	Driver              ProviderKind
	Accounts            []HostLimitAccount
	Windows             []PoolWindow
	HasChatGPTSharing   bool
	HasCredits          bool
	CreditsUnlimited    bool
	TotalCreditsBalance string
	Errors              []string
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

func isGenericFallbackAccountKey(key string) bool {
	switch strings.ToLower(strings.TrimSpace(key)) {
	case "", "codex-default", "claude-default", "claude:default", "default":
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

// newAccountKeyResolver builds a T3 Code-aligned two-pass identity resolver across all raw reports
// (including unreadable logins) so single-workspace accounts merge cleanly while multi-workspace
// accounts under the same email stay distinct.
func newAccountKeyResolver(raw []HostLimitAccount) func(HostLimitAccount) string {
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
	return func(item HostLimitAccount) string {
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
}

func planCapacityWeight(driver ProviderKind, planType string, kind LimitWindowKind) (float64, bool) {
	p := strings.ToLower(strings.TrimSpace(planType))
	switch driver {
	case ProviderCodex:
		if kind != LimitWindowSession && kind != LimitWindowWeekly {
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

func parseTimeMs(iso string) int64 {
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

	resolveKey := newAccountKeyResolver(raw)

	type mergedLimitEntry struct {
		dedupKey       string
		primary        HostLimitAccount
		primaryTS      int64
		serverLabels   []string
		serverIDSeen   map[string]bool
		planType       string
		planTS         int64
		hasPlan        bool
		resetCredits   *ResetCredits
		resetCreditsTS int64
		resetServerID  string
		resetAcctKey   string
		hubRedeem      *HostLimitAccount
		hubRedeemTS    int64
		credits        *AccountCredits
		creditsTS      int64
		email          string
		workspaceID    string
		workspaceName  string
		authMode       string
		sourceLabel    string
		redeemable     bool
		subSharing     bool
	}

	dedupedMap := make(map[string]*mergedLimitEntry)
	dedupOrder := make([]string, 0, len(raw))
	errorsByDriver := make(map[ProviderKind][]string)
	var failedItems []HostLimitAccount

	for _, item := range raw {
		if item.Account.UnavailableReason != "" && len(item.Account.Windows) == 0 && !item.Account.ZeroSpendCap && !HasDisplayableCredits(item.Account.Credits) {
			if item.Account.Message != "" {
				failedItems = append(failedItems, item)
			}
			continue
		}
		k := resolveKey(item)
		ts := parseTimeMs(item.Account.CheckedAt)
		entry, exists := dedupedMap[k]
		if !exists {
			entry = &mergedLimitEntry{
				dedupKey:     k,
				primary:      item,
				primaryTS:    ts,
				serverIDSeen: make(map[string]bool),
			}
			dedupedMap[k] = entry
			dedupOrder = append(dedupOrder, k)
		} else if ts > entry.primaryTS {
			entry.primary = item
			entry.primaryTS = ts
		}

		// Track all native hosts where this account is signed in (matching T3 Code environments[]).
		if item.Account.SourceID == "" {
			if !entry.serverIDSeen[item.ServerID] {
				entry.serverIDSeen[item.ServerID] = true
				if lbl := strings.TrimSpace(item.ServerLabel); lbl != "" {
					entry.serverLabels = append(entry.serverLabels, lbl)
				}
			}
		} else if entry.sourceLabel == "" && strings.TrimSpace(item.Account.SourceLabel) != "" {
			entry.sourceLabel = strings.TrimSpace(item.Account.SourceLabel)
		}

		// Prefer hub redemption to clear routing cooldown too; displayed balance still follows freshest read.
		if item.Account.SourceID != "" && item.Account.Redeemable {
			if entry.hubRedeem == nil || ts > entry.hubRedeemTS {
				cp := item
				entry.hubRedeem = &cp
				entry.hubRedeemTS = ts
			}
		}
		if item.Account.ResetCredits != nil {
			if entry.resetCredits == nil || ts > entry.resetCreditsTS {
				entry.resetCredits = item.Account.ResetCredits
				entry.resetCreditsTS = ts
				entry.resetServerID = item.ServerID
				entry.resetAcctKey = item.Account.AccountKey
			}
		}
		if item.Account.Credits != nil {
			if entry.credits == nil || ts > entry.creditsTS {
				entry.credits = item.Account.Credits
				entry.creditsTS = ts
			}
		}
		if pt := strings.TrimSpace(item.Account.PlanType); pt != "" {
			if !entry.hasPlan || ts > entry.planTS {
				entry.planType = pt
				entry.planTS = ts
				entry.hasPlan = true
			}
		}
		if entry.email == "" && strings.TrimSpace(item.Account.Email) != "" {
			entry.email = strings.TrimSpace(item.Account.Email)
		}
		if entry.workspaceID == "" && strings.TrimSpace(item.Account.WorkspaceID) != "" {
			entry.workspaceID = strings.TrimSpace(item.Account.WorkspaceID)
		}
		if entry.workspaceName == "" && strings.TrimSpace(item.Account.WorkspaceName) != "" {
			entry.workspaceName = strings.TrimSpace(item.Account.WorkspaceName)
		}
		if entry.authMode == "" && strings.TrimSpace(item.Account.AuthMode) != "" {
			entry.authMode = strings.TrimSpace(item.Account.AuthMode)
		}
		entry.redeemable = entry.redeemable || item.Account.Redeemable
		entry.subSharing = entry.subSharing || item.Account.SubscriptionSharing
	}

	for _, item := range failedItems {
		k := resolveKey(item)
		if _, satisfied := dedupedMap[k]; satisfied {
			continue
		}
		errorsByDriver[item.Account.Driver] = append(errorsByDriver[item.Account.Driver], item.ServerLabel+": "+item.Account.Message)
	}

	byDriver := make(map[ProviderKind][]HostLimitAccount)
	dedupKeyByHost := make(map[string]string, len(dedupedMap))
	for _, k := range dedupOrder {
		e := dedupedMap[k]
		merged := e.primary
		merged.ServerLabels = append([]string(nil), e.serverLabels...)
		merged.Account.Email = e.email
		merged.Account.WorkspaceID = e.workspaceID
		merged.Account.WorkspaceName = e.workspaceName
		if merged.Account.AuthMode == "" {
			merged.Account.AuthMode = e.authMode
		}
		if e.hasPlan {
			merged.Account.PlanType = e.planType
		}
		merged.Account.ResetCredits = e.resetCredits
		merged.Account.Credits = e.credits
		merged.Account.SubscriptionSharing = e.subSharing
		merged.Account.Redeemable = e.redeemable

		// Native host label takes precedence over hub-only "Via" label when signed in natively.
		if len(e.serverLabels) > 0 {
			merged.Account.SourceLabel = ""
		} else {
			merged.Account.SourceLabel = e.sourceLabel
		}

		// Route reset-credit redemption to hub when available, else to the host that supplied ResetCredits.
		if e.hubRedeem != nil {
			merged.RedeemServerID = e.hubRedeem.ServerID
			merged.Account.SourceID = e.hubRedeem.Account.SourceID
			merged.Account.SourceEndpoint = e.hubRedeem.Account.SourceEndpoint
			merged.Account.HubAccountID = e.hubRedeem.Account.HubAccountID
			merged.Account.Redeemable = true
		} else if e.resetServerID != "" {
			merged.RedeemServerID = e.resetServerID
			if merged.Account.SourceID == "" && e.resetAcctKey != "" && merged.Account.AccountKey == "" {
				merged.Account.AccountKey = e.resetAcctKey
			}
		} else {
			merged.RedeemServerID = merged.ServerID
		}

		dedupKeyByHost[merged.ServerID+"|"+merged.Account.AccountKey+"|"+string(merged.Account.Driver)] = e.dedupKey
		byDriver[merged.Account.Driver] = append(byDriver[merged.Account.Driver], merged)
	}

	var pools []LimitPool
	for _, driver := range AllProviders {
		accs := byDriver[driver]
		errs := errorsByDriver[driver]
		if len(accs) == 0 && len(errs) == 0 {
			continue
		}

		// Compute post-suppression effective primary reset timestamp for ordering accounts.
		nowMs := now.UnixMilli()
		effectivePrimaryResetMs := func(acc ProviderAccountLimits) int64 {
			if len(acc.Windows) == 0 {
				return 0
			}
			var weekly *LimitWindow
			for i := range acc.Windows {
				if (driver == ProviderClaude && acc.Windows[i].ID == "seven_day") ||
					(driver == ProviderCodex && acc.Windows[i].Kind == LimitWindowWeekly) {
					w := acc.Windows[i]
					weekly = &w
					break
				}
			}
			w := acc.Windows[0]
			cutoff := max(nowMs, parseTimeMs(acc.CheckedAt))
			if (driver == ProviderCodex || driver == ProviderClaude) && w.Kind == LimitWindowSession && weekly != nil && weekly.UsedPercent >= 100 {
				wMs := parseTimeMs(weekly.ResetsAt)
				if wMs > cutoff {
					return wMs
				}
			}
			return parseTimeMs(w.ResetsAt)
		}

		// Sort accounts by earliest post-suppression primary window reset time, then resolved dedup key.
		sort.SliceStable(accs, func(i, j int) bool {
			ri := effectivePrimaryResetMs(accs[i].Account)
			rj := effectivePrimaryResetMs(accs[j].Account)
			if ri != rj {
				if ri == 0 {
					return false
				}
				if rj == 0 {
					return true
				}
				return ri < rj
			}
			ki := dedupKeyByHost[accs[i].ServerID+"|"+accs[i].Account.AccountKey+"|"+string(accs[i].Account.Driver)]
			kj := dedupKeyByHost[accs[j].ServerID+"|"+accs[j].Account.AccountKey+"|"+string(accs[j].Account.Driver)]
			return ki < kj
		})

		pool := LimitPool{
			Driver:   driver,
			Accounts: accs,
			Errors:   errs,
		}
		var totalCredits float64
		var hasNumericCredits bool
		for _, a := range accs {
			if a.Account.SubscriptionSharing {
				pool.HasChatGPTSharing = true
			}
			if HasDisplayableCredits(a.Account.Credits) {
				pool.HasCredits = true
				if a.Account.Credits.Unlimited {
					pool.CreditsUnlimited = true
				} else if val, ok := parseCreditsAmount(a.Account.Credits.Balance); ok {
					totalCredits += max(0, val)
					hasNumericCredits = true
				}
			}
		}
		if pool.HasCredits && !pool.CreditsUnlimited {
			if hasNumericCredits {
				pool.TotalCreditsBalance = FormatCreditsBalance(strconv.FormatFloat(totalCredits, 'f', 2, 64))
			} else {
				pool.TotalCreditsBalance = "0"
			}
		}

		// Group windows by poolKey: for Codex, group by kind ("session" / "weekly" / "monthly");
		// for other providers group by kind:id.
		type winKeyEntry struct {
			key   string
			id    string
			kind  LimitWindowKind
			label string
		}
		var winOrder []winKeyEntry
		winSeen := make(map[string]bool)
		segByWin := make(map[string][]PoolSegment)

		for _, item := range accs {
			acc := item.Account
			cutoffMs := max(nowMs, parseTimeMs(acc.CheckedAt))
			var weekly *LimitWindow
			for i := range acc.Windows {
				// For Claude, only overall `seven_day` suppresses the 5h session window (never model-scoped `seven_day_opus`).
				if (driver == ProviderClaude && acc.Windows[i].ID == "seven_day") ||
					(driver == ProviderCodex && acc.Windows[i].Kind == LimitWindowWeekly) {
					w := acc.Windows[i]
					weekly = &w
					break
				}
			}

			for _, w := range acc.Windows {
				pk := string(w.Kind)
				if driver != ProviderCodex {
					pk = string(w.Kind) + ":" + w.ID
				}
				if !winSeen[pk] {
					winSeen[pk] = true
					winOrder = append(winOrder, winKeyEntry{key: pk, id: w.ID, kind: w.Kind, label: w.Label})
				}

				rawUsed := ClampPercent(w.UsedPercent)
				effUsed := rawUsed
				effDur := w.WindowDurationMins
				effReset := w.ResetsAt
				refillPct := int(math.Round(effUsed))

				// Weekly exhaustion suppression: when overall weekly is 100% used and still in the future
				// relative to max(now, checkedAt), session quota is unavailable until weekly resets.
				if (driver == ProviderCodex || driver == ProviderClaude) && w.Kind == LimitWindowSession && weekly != nil && weekly.UsedPercent >= 100 {
					sMs := parseTimeMs(w.ResetsAt)
					wMs := parseTimeMs(weekly.ResetsAt)
					if wMs == 0 || wMs > cutoffMs {
						effUsed = 100
						effDur = 0
						if wMs > 0 {
							effReset = weekly.ResetsAt
							if sMs > wMs && rawUsed < 100 {
								refillPct = max(0, min(100, int(math.Round(100.0-rawUsed))))
							} else if sMs == 0 || sMs <= wMs {
								refillPct = 100
							} else {
								refillPct = 0
							}
						} else {
							refillPct = 0
						}
					}
				}

				remPct := max(0, min(100, int(math.Round(100.0-effUsed))))
				pace := ComputePace(effUsed, effDur, effReset, now)
				weight, hasWeight := planCapacityWeight(driver, acc.PlanType, w.Kind)
				if !hasWeight {
					weight = 0
				}

				segByWin[pk] = append(segByWin[pk], PoolSegment{
					AccountKey:          acc.AccountKey,
					ServerID:            item.ServerID,
					ServerLabel:         item.ServerLabel,
					ServerLabels:        append([]string(nil), item.ServerLabels...),
					RedeemServerID:      item.RedeemServerID,
					Email:               acc.Email,
					WorkspaceID:         acc.WorkspaceID,
					WorkspaceName:       acc.WorkspaceName,
					AuthMode:            acc.AuthMode,
					PlanType:            acc.PlanType,
					SubscriptionSharing: acc.SubscriptionSharing,
					RemainingPercent:    remPct,
					UsedPercent:         effUsed,
					WindowDurationMins:  effDur,
					ResetsAt:            effReset,
					ResetsAtMs:          parseTimeMs(effReset),
					RefillPercent:       refillPct,
					ZeroSpendCap:        acc.ZeroSpendCap && w.Kind == LimitWindowMonthly,
					ResetCredits:        acc.ResetCredits,
					Credits:             acc.Credits,
					Pace:                pace,
					CapacityWeight:      weight,
					SourceID:            acc.SourceID,
					SourceLabel:         acc.SourceLabel,
					SourceEndpoint:      acc.SourceEndpoint,
					HubAccountID:        acc.HubAccountID,
					Redeemable:          acc.Redeemable,
				})
			}
		}

		for _, wo := range winOrder {
			segs := segByWin[wo.key]
			allWeighted := len(segs) > 0
			for _, s := range segs {
				if s.CapacityWeight <= 0 {
					allWeighted = false
					break
				}
			}
			var totalWeight, weightedUsed, timedWeight, weightedPaceUsed, timedWeightedUsed float64
			var earliestResetMs int64
			var earliestResetAt string

			for i := range segs {
				w := 1.0
				if allWeighted {
					w = segs[i].CapacityWeight
				}
				segs[i].CapacityWeight = w
				totalWeight += w
				weightedUsed += segs[i].UsedPercent * w
				if segs[i].Pace.Valid {
					timedWeight += w
					weightedPaceUsed += segs[i].Pace.ElapsedShare * 100.0 * w
					timedWeightedUsed += segs[i].UsedPercent * w
				}
				if segs[i].ResetsAtMs > 0 && segs[i].RefillPercent > 0 {
					if earliestResetMs == 0 || segs[i].ResetsAtMs < earliestResetMs {
						earliestResetMs = segs[i].ResetsAtMs
						earliestResetAt = segs[i].ResetsAt
					}
				}
			}

			poolUsed := 0.0
			if totalWeight > 0 {
				poolUsed = weightedUsed / totalWeight
			}
			poolRem := max(0, min(100, int(math.Round(100.0-poolUsed))))

			var nextRefillPct int
			if earliestResetMs > 0 && totalWeight > 0 {
				var restoredWeight float64
				for _, s := range segs {
					if s.ResetsAtMs > 0 && math.Abs(float64(s.ResetsAtMs-earliestResetMs)) <= 60_000 {
						restoredWeight += (float64(s.RefillPercent) / 100.0) * s.CapacityWeight
					}
				}
				nextRefillPct = max(0, min(100, int(math.Round((restoredWeight/totalWeight)*100.0))))
			}

			// Compute poolPace over timed segments only so one weekly-suppressed account does not erase pool pace.
			var poolPace PaceInfo
			if timedWeight > 0 {
				avgElapsed := (weightedPaceUsed / timedWeight) / 100.0
				timedUsed := timedWeightedUsed / timedWeight
				gap := timedUsed - avgElapsed*100.0
				dir := PaceOn
				if gap > 5 {
					dir = PaceAhead
				} else if gap < -5 {
					dir = PaceUnder
				}
				poolPace = PaceInfo{
					Valid:                true,
					ElapsedShare:         avgElapsed,
					PaceRemainingPercent: max(0, min(100, int(math.Round((1.0-avgElapsed)*100.0)))),
					Gap:                  gap,
					Direction:            dir,
				}
			}

			pool.Windows = append(pool.Windows, PoolWindow{
				PoolKey:          wo.key,
				ID:               wo.id,
				Kind:             wo.kind,
				Label:            wo.label,
				RemainingPercent: poolRem,
				NextRefillAt:     earliestResetAt,
				NextRefillPct:    nextRefillPct,
				Pace:             poolPace,
				Segments:         segs,
			})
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
		case LimitWindowWeekly:
			return 1
		case LimitWindowMonthly:
			return 2
		default:
			return 3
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
	local := trimmed[:at]
	domain := trimmed[at:]
	if len([]rune(local)) <= 2 {
		return local[:1] + "***" + domain
	}
	runes := []rune(local)
	return string(runes[:2]) + "***" + domain
}
