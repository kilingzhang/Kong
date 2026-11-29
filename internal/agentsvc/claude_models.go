package agentsvc

import (
	"strings"

	"kong/internal/agentproto"
	"kong/internal/kongdb"
)

// LoadClaudeModelManifestFromDisk loads the optional `claude_model_manifest` overlay from `<stateDir>/kong.db`
// if newer than the bundled baseline (matching T3 Code's updatedAt monotonicity guard).
func LoadClaudeModelManifestFromDisk(stateDir string) {
	if strings.TrimSpace(stateDir) == "" {
		return
	}
	db, exists, err := kongdb.OpenExistingStateDir(stateDir)
	if err != nil || !exists {
		return
	}
	defer func() { _ = db.Close() }()
	var overlay agentproto.ClaudeModelManifestOverlay
	if _, ok, err := db.GetConfigJSON("claude_model_manifest", &overlay); err != nil || !ok || len(overlay.Models) == 0 {
		return
	}
	if !agentproto.IsManifestNewer(overlay.UpdatedAt, agentproto.BundledClaudeModelManifestUpdatedAt) {
		return
	}
	agentproto.SetClaudeModelManifestOverlay(&overlay)
}
