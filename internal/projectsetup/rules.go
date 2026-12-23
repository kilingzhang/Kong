package projectsetup

import (
	"fmt"
	"path/filepath"
	"strings"

	"kong/internal/agentproto"
)

// maxRules is the most text that is taken from the folders above the project.
const maxRules = 64 << 10

// Rules is the text of the instruction files between the root of the repository
// and the project's folder. An agent on this computer loads them by itself. On
// another computer it only has the project's folder, and finds the files in it
// but not those above it.
func (p Project) Rules(engine string) string {
	folders := p.fromRepository()
	var out strings.Builder
	for _, folder := range folders[:len(folders)-1] {
		if samePath(folder, p.Home) {
			continue
		}
		for _, choice := range instructionFiles(engine) {
			for _, name := range choice {
				content := strings.TrimSpace(string(readFile(filepath.Join(folder, filepath.FromSlash(name)))))
				if content == "" {
					continue
				}
				if out.Len()+len(content) > maxRules {
					return out.String()
				}
				fmt.Fprintf(&out, "Contents of %s:\n\n%s\n\n", filepath.Join(folder, filepath.FromSlash(name)), content)
				break
			}
		}
	}
	return strings.TrimSpace(out.String())
}

// instructionFiles are the names an agent looks for in each folder. It loads
// the first file it finds of each choice.
func instructionFiles(engine string) [][]string {
	switch engine {
	case agentproto.EngineClaude:
		return [][]string{{"CLAUDE.md"}, {".claude/CLAUDE.md"}, {"CLAUDE.local.md"}}
	case agentproto.EngineCodex:
		return [][]string{{"AGENTS.override.md", "AGENTS.md"}}
	}
	return [][]string{{"AGENTS.md", "CLAUDE.md"}}
}
