package kongproto

import (
	"cmp"
	"slices"
	"strings"
	"time"
)

// CloneProviderAccountLimit returns a deep copy of a ProviderAccountLimits entry.
func CloneProviderAccountLimit(a ProviderAccountLimits) ProviderAccountLimits {
	out := a
	out.InstanceIDs = slices.Clone(a.InstanceIDs)
	if len(a.Windows) > 0 {
		out.Windows = slices.Clone(a.Windows)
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

// newestWindows returns the windows of acct, with those that other read at a
// later time. An agent names only some windows while it works, and the rest of
// its reading may be a day old.
func newestWindows(acct, other ProviderAccountLimits) []LimitWindow {
	out := acct.Windows
	if ParseTimeMs(acct.CheckedAt) == 0 {
		return out
	}
	for _, w := range other.Windows {
		at := ParseTimeMs(cmp.Or(w.CheckedAt, other.CheckedAt))
		i := slices.IndexFunc(out, func(cur LimitWindow) bool { return cur.ID == w.ID })
		switch {
		case i < 0 && at > ParseTimeMs(acct.CheckedAt):
			out = append(slices.Clone(out), w)
		case i >= 0 && at > ParseTimeMs(cmp.Or(out[i].CheckedAt, acct.CheckedAt)):
			out = slices.Clone(out)
			out[i] = w
		}
	}
	return out
}

func mergeProviderAccountLimitMeta(prev, next ProviderAccountLimits) ProviderAccountLimits {
	prev = normalizeProviderAccountLimitForPool(prev)
	out := normalizeProviderAccountLimitForPool(CloneProviderAccountLimit(next))
	out.Windows = newestWindows(out, prev)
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
	out.InstanceIDs = unionInstanceIDs(prev.InstanceIDs, next.InstanceIDs)
	out.Redeemable = out.Redeemable || prev.Redeemable
	out.SubscriptionSharing = out.SubscriptionSharing || prev.SubscriptionSharing
	return out
}

func unionInstanceIDs(a, b []string) []string {
	out := slices.Concat(a, b)
	slices.Sort(out)
	return slices.Compact(out)
}

// UpsertProviderAccountLimit merges acct into accounts, preserving existing account metadata
// and taking from an older snapshot only the windows it read later on their own.
// A login uses one account at a time, so the logins of acct leave the other accounts.
func UpsertProviderAccountLimit(accounts []ProviderAccountLimits, acct ProviderAccountLimits) ([]ProviderAccountLimits, bool) {
	out, updated := upsertProviderAccountLimit(accounts, acct)
	if len(acct.InstanceIDs) == 0 {
		return out, updated
	}
	mine := -1
	for i, cur := range out {
		if sameLimitAccount(cur, acct) {
			mine = i
			break
		}
	}
	if mine < 0 {
		return out, updated
	}
	out = slices.Clone(out)
	for i := range out {
		if out[i].Driver != acct.Driver || out[i].SourceID != acct.SourceID {
			continue
		}
		var ids []string
		if i == mine {
			ids = unionInstanceIDs(out[i].InstanceIDs, acct.InstanceIDs)
		} else {
			ids = slices.DeleteFunc(slices.Clone(out[i].InstanceIDs), func(id string) bool { return slices.Contains(acct.InstanceIDs, id) })
		}
		if !slices.Equal(ids, out[i].InstanceIDs) {
			out[i].InstanceIDs = ids
			updated = true
		}
	}
	return out, updated
}

// sameLimitAccount reports whether two readings are of one account.
func sameLimitAccount(cur, acct ProviderAccountLimits) bool {
	cur, acct = normalizeProviderAccountLimitForPool(cur), normalizeProviderAccountLimitForPool(acct)
	curWS, acctWS := strings.TrimSpace(cur.WorkspaceID), strings.TrimSpace(acct.WorkspaceID)
	if cur.Driver != acct.Driver || cur.SourceID != acct.SourceID || (curWS != "" && acctWS != "" && !strings.EqualFold(curWS, acctWS)) {
		return false
	}
	return cur.AccountKey == acct.AccountKey || (acct.Email != "" && strings.EqualFold(cur.Email, acct.Email))
}

// JoinAccountReadings keeps one entry for each account. Kong reads a login in
// two ways, through its agent and by itself, and not at the same time: the
// newest reading with numbers counts, and it names the logins of both. What a
// Magpie holds stays apart.
func JoinAccountReadings(list []ProviderAccountLimits) []ProviderAccountLimits {
	hasNumbers := func(a ProviderAccountLimits) bool {
		return len(a.Windows) > 0 || a.ZeroSpendCap || HasDisplayableCredits(a.Credits)
	}
	replaces := func(cur, acct ProviderAccountLimits) bool {
		if has := hasNumbers(acct); has != hasNumbers(cur) {
			return has
		}
		return ParseTimeMs(acct.CheckedAt) > ParseTimeMs(cur.CheckedAt)
	}
	out := make([]ProviderAccountLimits, 0, len(list))
	for _, acct := range list {
		i := -1
		if acct.SourceID == "" && (acct.Email != "" || acct.AccountKey != "") {
			i = slices.IndexFunc(out, func(cur ProviderAccountLimits) bool { return sameLimitAccount(cur, acct) })
		}
		switch {
		case i < 0:
			out = append(out, acct)
		case replaces(out[i], acct):
			out[i] = mergeProviderAccountLimitMeta(out[i], acct)
		default:
			out[i] = mergeProviderAccountLimitMeta(acct, out[i])
		}
	}
	return out
}

// AccountsOfLogin returns the accounts of accounts that one of the agent's
// logins uses, or nil when none of them names it. A reading that knows no email
// names the login in its key.
func AccountsOfLogin(accounts []ProviderAccountLimits, driver ProviderKind, login string) []ProviderAccountLimits {
	login = strings.TrimPrefix(strings.ToLower(strings.TrimSpace(login)), string(driver)+":")
	if login == "" {
		return nil
	}
	var out []ProviderAccountLimits
	for _, acct := range accounts {
		key := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(acct.AccountKey)), string(driver)+":")
		if acct.Driver == driver && (slices.Contains(acct.InstanceIDs, login) || key == login) {
			out = append(out, acct)
		}
	}
	return out
}

// AccountReading returns what list holds of the account of acct, or acct itself
// when the account is not in it.
func AccountReading(list []ProviderAccountLimits, acct ProviderAccountLimits) ProviderAccountLimits {
	for _, cur := range list {
		if sameLimitAccount(cur, acct) {
			return CloneProviderAccountLimit(cur)
		}
	}
	return acct
}

func upsertProviderAccountLimit(accounts []ProviderAccountLimits, acct ProviderAccountLimits) ([]ProviderAccountLimits, bool) {
	if acct.Driver == "" {
		return accounts, false
	}
	acct = normalizeProviderAccountLimitForPool(acct)
	for i := range accounts {
		cur := normalizeProviderAccountLimitForPool(accounts[i])
		if sameLimitAccount(cur, acct) {
			out := slices.Clone(accounts)
			if isStaleProviderAccountLimit(cur, acct) {
				windows := newestWindows(cur, acct)
				if slices.Equal(windows, cur.Windows) {
					return accounts, false
				}
				out[i].Windows = windows
				return out, true
			}
			out[i] = mergeProviderAccountLimitMeta(cur, acct)
			return out, true
		}
	}
	if acct.Driver == ProviderCodex && acct.Email == "" && acct.AccountKey == "codex-default" {
		agentIdx := -1
		codexCount := 0
		for i := range accounts {
			if accounts[i].Driver == ProviderCodex && accounts[i].SourceID == acct.SourceID {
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
