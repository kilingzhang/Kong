package kongproto

import (
	"math"
	"sort"
	"strconv"
	"strings"
	"time"
)

type limitWinKeyEntry struct {
	key   string
	id    string
	kind  LimitWindowKind
	label string
}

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

func (e *mergedLimitEntry) absorb(item HostLimitAccount, ts int64) {
	if ts > e.primaryTS {
		e.primary = item
		e.primaryTS = ts
	}

	// Track all native hosts where this account is signed in (matching T3 Code environments[]).
	if item.Account.SourceID == "" {
		if !e.serverIDSeen[item.ServerID] {
			e.serverIDSeen[item.ServerID] = true
			if lbl := strings.TrimSpace(item.ServerLabel); lbl != "" {
				e.serverLabels = append(e.serverLabels, lbl)
			}
		}
	} else if e.sourceLabel == "" && strings.TrimSpace(item.Account.SourceLabel) != "" {
		e.sourceLabel = strings.TrimSpace(item.Account.SourceLabel)
	}

	// Prefer hub redemption to clear routing cooldown too; displayed balance still follows freshest read.
	if item.Account.SourceID != "" && item.Account.Redeemable {
		if e.hubRedeem == nil || ts > e.hubRedeemTS {
			cp := item
			e.hubRedeem = &cp
			e.hubRedeemTS = ts
		}
	}
	if item.Account.ResetCredits != nil {
		if e.resetCredits == nil || ts > e.resetCreditsTS {
			e.resetCredits = item.Account.ResetCredits
			e.resetCreditsTS = ts
			e.resetServerID = item.ServerID
			e.resetAcctKey = item.Account.AccountKey
		}
	}
	if item.Account.Credits != nil {
		if e.credits == nil || ts > e.creditsTS {
			e.credits = item.Account.Credits
			e.creditsTS = ts
		}
	}
	if pt := strings.TrimSpace(item.Account.PlanType); pt != "" {
		if !e.hasPlan || ts > e.planTS {
			e.planType = pt
			e.planTS = ts
			e.hasPlan = true
		}
	}
	if e.email == "" && strings.TrimSpace(item.Account.Email) != "" {
		e.email = strings.TrimSpace(item.Account.Email)
	}
	if e.workspaceID == "" && strings.TrimSpace(item.Account.WorkspaceID) != "" {
		e.workspaceID = strings.TrimSpace(item.Account.WorkspaceID)
	}
	if e.workspaceName == "" && strings.TrimSpace(item.Account.WorkspaceName) != "" {
		e.workspaceName = strings.TrimSpace(item.Account.WorkspaceName)
	}
	if e.authMode == "" && strings.TrimSpace(item.Account.AuthMode) != "" {
		e.authMode = strings.TrimSpace(item.Account.AuthMode)
	}
	e.redeemable = e.redeemable || item.Account.Redeemable
	e.subSharing = e.subSharing || item.Account.SubscriptionSharing
}

func (e *mergedLimitEntry) buildAccount() HostLimitAccount {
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
	return merged
}

func deduplicateHostLimitAccounts(raw []HostLimitAccount) (map[ProviderKind][]HostLimitAccount, map[ProviderKind][]string, map[ProviderKind][]string, map[string]string) {
	normRaw := make([]HostLimitAccount, len(raw))
	for i, item := range raw {
		item.Account = normalizeProviderAccountLimitForPool(item.Account)
		normRaw[i] = item
	}
	resolvedKeys := resolveHostLimitAccountKeys(normRaw)

	dedupedMap := make(map[string]*mergedLimitEntry)
	dedupOrder := make([]string, 0, len(normRaw))
	errorsByDriver := make(map[ProviderKind][]string)
	authByDriver := make(map[ProviderKind][]string)
	type indexedFailedItem struct {
		idx  int
		item HostLimitAccount
	}
	var failedItems []indexedFailedItem

	for i, item := range normRaw {
		if item.Account.UnavailableReason != "" && len(item.Account.Windows) == 0 && !item.Account.ZeroSpendCap && !HasDisplayableCredits(item.Account.Credits) {
			if item.Account.Message != "" || item.Account.UnavailableReason == UnavailableReasonAuthRequired {
				failedItems = append(failedItems, indexedFailedItem{idx: i, item: item})
			}
			continue
		}
		k := resolvedKeys[i]
		ts := ParseTimeMs(item.Account.CheckedAt)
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
		}
		entry.absorb(item, ts)
	}

	for _, failed := range failedItems {
		item := failed.item
		k := resolvedKeys[failed.idx]
		if _, satisfied := dedupedMap[k]; satisfied {
			continue
		}
		if item.Account.UnavailableReason == UnavailableReasonAuthRequired {
			authByDriver[item.Account.Driver] = appendUniqueLabel(authByDriver[item.Account.Driver], item.ServerLabel)
			continue
		}
		errorsByDriver[item.Account.Driver] = append(errorsByDriver[item.Account.Driver], item.ServerLabel+": "+item.Account.Message)
	}

	byDriver := make(map[ProviderKind][]HostLimitAccount)
	dedupKeyByHost := make(map[string]string, len(dedupedMap))
	for _, k := range dedupOrder {
		e := dedupedMap[k]
		merged := e.buildAccount()
		dedupKeyByHost[merged.ServerID+"|"+merged.Account.AccountKey+"|"+string(merged.Account.Driver)] = e.dedupKey
		byDriver[merged.Account.Driver] = append(byDriver[merged.Account.Driver], merged)
	}

	return byDriver, errorsByDriver, authByDriver, dedupKeyByHost
}

func appendUniqueLabel(labels []string, label string) []string {
	label = strings.TrimSpace(label)
	if label == "" {
		return labels
	}
	for _, existing := range labels {
		if existing == label {
			return labels
		}
	}
	return append(labels, label)
}

func sortDriverLimitAccounts(driver ProviderKind, accs []HostLimitAccount, dedupKeyByHost map[string]string, nowMs int64) {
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
		cutoff := max(nowMs, ParseTimeMs(acc.CheckedAt))
		if (driver == ProviderCodex || driver == ProviderClaude) && w.Kind == LimitWindowSession && weekly != nil && weekly.UsedPercent >= 100 {
			wMs := ParseTimeMs(weekly.ResetsAt)
			if wMs > cutoff {
				return wMs
			}
		}
		return ParseTimeMs(w.ResetsAt)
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

}

func initDriverLimitPool(driver ProviderKind, accs []HostLimitAccount, errs []string) LimitPool {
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

	return pool
}

func collectProviderWindowSegments(driver ProviderKind, accs []HostLimitAccount, now time.Time) ([]limitWinKeyEntry, map[string][]PoolSegment) {
	nowMs := now.UnixMilli()
	var winOrder []limitWinKeyEntry
	winSeen := make(map[string]bool)
	segByWin := make(map[string][]PoolSegment)

	for _, item := range accs {
		acc := item.Account
		cutoffMs := max(nowMs, ParseTimeMs(acc.CheckedAt))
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
				winOrder = append(winOrder, limitWinKeyEntry{key: pk, id: w.ID, kind: w.Kind, label: w.Label})
			}

			rawUsed := ClampPercent(w.UsedPercent)
			effUsed := rawUsed
			effDur := w.WindowDurationMins
			effReset := w.ResetsAt
			refillPct := int(math.Round(effUsed))

			// Weekly exhaustion suppression: when overall weekly is 100% used and still in the future
			// relative to max(now, checkedAt), session quota is unavailable until weekly resets.
			if (driver == ProviderCodex || driver == ProviderClaude) && w.Kind == LimitWindowSession && weekly != nil && weekly.UsedPercent >= 100 {
				sMs := ParseTimeMs(w.ResetsAt)
				wMs := ParseTimeMs(weekly.ResetsAt)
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
				ResetsAtMs:          ParseTimeMs(effReset),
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
				Spend:               w.Spend,
			})
		}
	}

	return winOrder, segByWin
}

func aggregateLimitPoolWindow(wo limitWinKeyEntry, segs []PoolSegment) PoolWindow {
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

	return PoolWindow{
		PoolKey:          wo.key,
		ID:               wo.id,
		Kind:             wo.kind,
		Label:            wo.label,
		RemainingPercent: poolRem,
		NextRefillAt:     earliestResetAt,
		NextRefillPct:    nextRefillPct,
		Pace:             poolPace,
		Segments:         segs,
		Spend:            poolSpendCap(segs),
	}
}
