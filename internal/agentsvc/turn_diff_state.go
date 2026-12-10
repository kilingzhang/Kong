//go:build !ios && !android

package agentsvc

import (
	"kong/internal/agentproto"
	"sort"
	"strings"
)

// TurnDiffAccumulator tracks one canonical unified diff block per changed path
// within a turn so repeated edits to the same file update in place.
type TurnDiffAccumulator struct {
	TurnID string
	blocks map[string]string
}

// Reset clears accumulated blocks for turnID.
func (a *TurnDiffAccumulator) Reset(turnID string) {
	if a == nil {
		return
	}
	a.TurnID = turnID
	a.blocks = nil
}

// Record folds applied file changes into the accumulator and reports whether any block changed.
func (a *TurnDiffAccumulator) Record(changes []agentproto.FileChangeMeta) bool {
	if a == nil || len(changes) == 0 {
		return false
	}
	if a.blocks == nil {
		a.blocks = make(map[string]string, len(changes))
	}
	changed := false
	for _, ch := range changes {
		if strings.TrimSpace(ch.Path) == "" {
			continue
		}
		block := agentproto.RenderUnifiedDiffBlock(ch)
		if a.blocks[ch.Path] == block {
			continue
		}
		a.blocks[ch.Path] = block
		changed = true
	}
	return changed
}

// Render returns the combined canonical unified diff ordered deterministically by path.
func (a *TurnDiffAccumulator) Render() string {
	if a == nil || len(a.blocks) == 0 {
		return ""
	}
	paths := make([]string, 0, len(a.blocks))
	for path := range a.blocks {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	var b strings.Builder
	for _, path := range paths {
		b.WriteString(a.blocks[path])
	}
	return b.String()
}
