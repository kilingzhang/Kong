package chat

import (
	"slices"
	"strings"

	"kong/internal/agentproto"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
)

// ChatUsage returns the usage limits that count for one chat: those of the
// account its agent is signed in to, on the computer that runs the agent. Limits
// of other models are left out. It reads them again in the background when they
// are old.
func (a *Controller) ChatUsage(blk *kit.UIBlock) []kongproto.ProviderAccountLimits {
	if a == nil || blk == nil {
		return nil
	}
	pv := a.State.Panes[blk.ID]
	sid := a.paneExecutionServerID(blk, pv)
	a.Host.EnsureUsageLimitsForServer(sid)
	snap, ok := a.Host.UsageLimitSnapshot(sid)
	if !ok {
		return nil
	}
	engine := a.effectivePaneEngine(blk, pv)
	accounts := slices.DeleteFunc(snap.OwnAccounts(), func(acct kongproto.ProviderAccountLimits) bool {
		return string(acct.Driver) != engine
	})
	switch engine {
	case agentproto.EngineClaude:
		_, _, _, instance := a.agentResolvePaneClaudeExtras(blk, pv)
		st, _ := a.Host.ClaudeStatusForServer(sid)
		accounts = claudeLoginAccounts(accounts, instance, st)
		model, _, _, _ := a.AgentResolvePaneTurnOptions(blk, pv)
		for i := range accounts {
			accounts[i].Windows = slices.DeleteFunc(slices.Clone(accounts[i].Windows), func(w kongproto.LimitWindow) bool {
				return !kongproto.WindowLimitsModel(w.ID, model)
			})
		}
	case agentproto.EngineCodex:
		st, _ := a.CodexStatusForServer(sid)
		accounts = accountsOfEmail(accounts, st.Account.AccountLabel)
	case agentproto.EngineAntigravity:
		st, _ := a.AntigravityStatusForServer(sid)
		if mode := st.Account.AuthMode; mode != "" && len(accounts) > 1 {
			accounts = slices.DeleteFunc(accounts, func(acct kongproto.ProviderAccountLimits) bool {
				return acct.AuthMode != "" && !strings.EqualFold(acct.AuthMode, mode)
			})
		}
	}
	return accounts
}

// claudeLoginAccounts keeps the account of one Claude login. An empty instance
// is the login Claude uses by default. A computer with an older Kong does not
// say which login an account belongs to, so there the email decides.
func claudeLoginAccounts(accounts []kongproto.ProviderAccountLimits, instance string, st agentproto.ClaudeStatus) []kongproto.ProviderAccountLimits {
	id := func(raw string) string {
		if raw = strings.TrimPrefix(strings.ToLower(strings.TrimSpace(raw)), "claude:"); raw != "" {
			return raw
		}
		return agentproto.DefaultClaudeInstanceID
	}
	active := id(st.Config.ActiveInstanceID)
	want := active
	if strings.TrimSpace(instance) != "" {
		want = id(instance)
	}
	for _, acct := range accounts {
		if slices.Contains(acct.InstanceIDs, want) {
			return []kongproto.ProviderAccountLimits{acct}
		}
	}
	if want == active {
		return accountsOfEmail(accounts, st.Email)
	}
	return accounts
}

// accountsOfEmail keeps the accounts with an email. Without a known email, or
// with a single account, there is nothing to choose.
func accountsOfEmail(accounts []kongproto.ProviderAccountLimits, email string) []kongproto.ProviderAccountLimits {
	email = kongproto.ValidEmailAddress(email)
	if email == "" || len(accounts) < 2 {
		return accounts
	}
	return slices.DeleteFunc(accounts, func(acct kongproto.ProviderAccountLimits) bool { return !strings.EqualFold(acct.Email, email) })
}
