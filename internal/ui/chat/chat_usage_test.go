package chat

import (
	"testing"

	"kong/internal/agentproto"
	"kong/internal/kongproto"
)

func TestClaudeLoginAccountsKeepsTheLoginOfTheChat(t *testing.T) {
	tagged := []kongproto.ProviderAccountLimits{{Driver: kongproto.ProviderClaude, AccountKey: "a", Email: "a@example.com", InstanceIDs: []string{"default"}}, {Driver: kongproto.ProviderClaude, AccountKey: "b", Email: "b@example.com", InstanceIDs: []string{"work"}}}
	older := []kongproto.ProviderAccountLimits{{Driver: kongproto.ProviderClaude, AccountKey: "a", Email: "a@example.com"}, {Driver: kongproto.ProviderClaude, AccountKey: "b", Email: "b@example.com"}}
	st := agentproto.ClaudeStatus{Email: "b@example.com", Config: agentproto.ClaudeConfig{ActiveInstanceID: "work"}}
	for _, tc := range []struct {
		name, instance, want string
		accounts             []kongproto.ProviderAccountLimits
	}{
		{"picked login", "claude:default", "a", tagged},
		{"login used by default", "", "b", tagged},
		{"older computer, login used by default", "", "b", older},
		{"older computer, another login", "claude:default", "ab", older},
	} {
		got := ""
		for _, acct := range claudeLoginAccounts(append([]kongproto.ProviderAccountLimits(nil), tc.accounts...), tc.instance, st) {
			got += acct.AccountKey
		}
		if got != tc.want {
			t.Errorf("%s: accounts = %q, want %q", tc.name, got, tc.want)
		}
	}
}
