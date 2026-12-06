//go:build !ios && !android

package agentsvc

import (
	"context"
	"os"
	"path/filepath"

	"kong/internal/agentproto"
	"kong/internal/pathfmt"
)

// ReadMemoryCitationSources resolves citations in order under the Codex memories directory,
// falling back to isolated Fake Agent demo assets in s.StateDir()/fake-demo-assets when needed.
func (s *Service) ReadMemoryCitationSources(ctx context.Context, entries []agentproto.MemoryCitationEntryMeta) []agentproto.MemoryCitationSource {
	sources := pathfmt.ReadMemoryCitationSources(ctx, entries)
	if s == nil || len(entries) == 0 || s.StateDir() == "" {
		return sources
	}
	demoDir := filepath.Join(s.StateDir(), "fake-demo-assets")
	demoRoot, err := os.OpenRoot(demoDir)
	if err != nil {
		return sources
	}
	defer demoRoot.Close()
	if abs, aErr := filepath.Abs(demoDir); aErr == nil {
		demoDir = abs
	}
	for i, entry := range entries {
		if ctx.Err() != nil {
			break
		}
		if sources[i].Path != "" {
			continue
		}
		sources[i] = pathfmt.ReadMemoryCitationSourceFromRoot(demoRoot, demoDir, entry)
	}
	return sources
}
