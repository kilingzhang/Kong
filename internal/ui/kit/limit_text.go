package kit

import (
	"cmp"
	"strings"

	"kong/internal/kongproto"
	"kong/locales"
)

// ProviderDisplayName is the product name of an agent provider.
func ProviderDisplayName(p kongproto.ProviderKind) string {
	switch p {
	case kongproto.ProviderCodex:
		return "Codex"
	case kongproto.ProviderClaude:
		return "Claude Code"
	case kongproto.ProviderGrok:
		return "Grok Build"
	case kongproto.ProviderCursor:
		return "Cursor"
	case kongproto.ProviderOpenCode:
		return "OpenCode"
	case kongproto.ProviderAntigravity:
		return "Antigravity"
	case kongproto.ProviderPi:
		return "Pi"
	case kongproto.ProviderMuse:
		return "Muse Code"
	default:
		return string(p)
	}
}

// LimitWindowName names a usage window by how long it lasts, such as "5h" or
// "Weekly · Fable", so the windows of one account can be told apart.
func LimitWindowName(tx locales.Messages, w kongproto.LimitWindow) string {
	switch w.ID {
	case "autoPercentUsed":
		return tx.UsageLimitsCursorModels()
	case "apiPercentUsed":
		return tx.UsageLimitsCursorOtherModels()
	}
	session := tx.UsageLimitsWindowSession()
	if mins := w.WindowDurationMins; mins > 0 && mins < 24*60 && mins%60 == 0 {
		session = tx.TdLimitHours(int(mins / 60))
	}
	label := strings.TrimSpace(w.Label)
	if label == "" {
		switch w.Kind {
		case kongproto.LimitWindowSession:
			return session
		case kongproto.LimitWindowDaily:
			label = "Daily"
		case kongproto.LimitWindowWeekly:
			label = "Weekly"
		case kongproto.LimitWindowMonthly:
			label = "Monthly"
		default:
			label = string(w.Kind)
		}
	}
	parts := strings.Split(label, " · ")
	for i, part := range parts {
		switch part {
		case "Session":
			parts[i] = session
		case "5-hour":
			parts[i] = tx.TdLimitHours(5)
		case "Daily":
			parts[i] = tx.TdLimitDaily()
		case "Weekly":
			parts[i] = tx.TdLimitWeekly()
		case "Monthly":
			parts[i] = tx.TdLimitMonthly()
		case "Monthly spend limit":
			parts[i] = tx.UsageLimitsWindowSpend()
		case "Monthly credit limit":
			parts[i] = tx.UsageLimitsWindowCredit()
		case "Credits":
			parts[i] = tx.UsageLimitsCreditsLabel()
		}
	}
	return strings.Join(parts, " · ")
}

// LimitAccountNames gives each account its provider's name. Accounts that share
// a provider also get their masked email or account name, and their workspace or
// plan when that is still the same.
func LimitAccountNames(accounts []kongproto.ProviderAccountLimits) []string {
	names := make([]string, len(accounts))
	for i, a := range accounts {
		names[i] = cmp.Or(a.DriverName, ProviderDisplayName(a.Driver))
	}
	addToRepeated := func(detail func(kongproto.ProviderAccountLimits) string) {
		count := map[string]int{}
		for _, name := range names {
			count[name]++
		}
		for i, name := range names {
			if extra := detail(accounts[i]); count[name] > 1 && extra != "" {
				names[i] = name + " · " + extra
			}
		}
	}
	addToRepeated(func(a kongproto.ProviderAccountLimits) string {
		name := cmp.Or(a.Email, a.AccountName)
		if kongproto.ValidEmailAddress(name) != "" {
			return kongproto.MaskEmail(name)
		}
		return name
	})
	addToRepeated(func(a kongproto.ProviderAccountLimits) string { return cmp.Or(a.WorkspaceName, a.PlanType) })
	return names
}
