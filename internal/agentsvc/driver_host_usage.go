//go:build !ios && !android

package agentsvc

import "kong/internal/usagesvc"

// LoadAntigravityConversationUsage bridges L2 antigravity usage resume to L1 internal/usagesvc.
func LoadAntigravityConversationUsage(dbPath string) ([]usagesvc.AntigravityStepUsage, error) {
	return usagesvc.LoadAntigravityConversationUsage(dbPath)
}
