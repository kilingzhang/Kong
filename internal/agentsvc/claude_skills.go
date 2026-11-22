//go:build !ios && !android

package agentsvc

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// DiscoverClaudeSkills scans Claude Code's user and project skill directories
// (`<configDir>/skills`, `<cwd>/.claude/skills`, `<configDir>/commands`, `<cwd>/.claude/commands`)
// and parses YAML frontmatter (matching T3 Code ClaudeSkills.ts).
func DiscoverClaudeSkills(configDir, cwd string) []SkillMeta {
	type rootSpec struct {
		dir   string
		scope string
		isCmd bool
	}
	var roots []rootSpec
	if c := strings.TrimSpace(cwd); c != "" {
		roots = append(roots,
			rootSpec{dir: filepath.Join(c, ".claude", "skills"), scope: "project"},
			rootSpec{dir: filepath.Join(c, ".claude", "commands"), scope: "project", isCmd: true},
		)
	}
	if cfg := strings.TrimSpace(configDir); cfg != "" {
		roots = append(roots,
			rootSpec{dir: filepath.Join(cfg, "skills"), scope: "user"},
			rootSpec{dir: filepath.Join(cfg, "commands"), scope: "user", isCmd: true},
		)
	}

	seen := make(map[string]bool)
	var out []SkillMeta

	addSkill := func(filePath, defaultName, scope string) {
		raw, err := os.ReadFile(filePath)
		if err != nil {
			return
		}
		fm := parseSimpleSkillFrontmatter(string(raw))
		if fm.userInvocableFalse {
			return
		}
		name := strings.TrimSpace(fm.name)
		if name == "" {
			name = strings.TrimSpace(defaultName)
		}
		if name == "" {
			return
		}
		key := strings.ToLower(name)
		if seen[key] {
			return
		}
		seen[key] = true
		desc := strings.TrimSpace(fm.description)
		shortDesc := desc
		if len(shortDesc) > 120 {
			shortDesc = strings.TrimSpace(shortDesc[:117]) + "..."
		}
		out = append(out, SkillMeta{
			Name:             name,
			Description:      desc,
			ShortDescription: shortDesc,
			Path:             filePath,
			Scope:            scope,
			Enabled:          true,
		})
	}

	for _, r := range roots {
		entries, err := os.ReadDir(r.dir)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			entryName := entry.Name()
			if strings.HasPrefix(entryName, ".") {
				continue
			}
			full := filepath.Join(r.dir, entryName)
			if entry.IsDir() {
				skillFile := filepath.Join(full, "SKILL.md")
				if info, stErr := os.Stat(skillFile); stErr == nil && !info.IsDir() {
					addSkill(skillFile, entryName, r.scope)
				}
				continue
			}
			if strings.HasSuffix(strings.ToLower(entryName), ".md") {
				base := strings.TrimSuffix(entryName, filepath.Ext(entryName))
				addSkill(full, base, r.scope)
			}
		}
	}

	sort.Slice(out, func(i, j int) bool {
		if out[i].Scope != out[j].Scope {
			return out[i].Scope == "project"
		}
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	return out
}

type claudeFrontmatter struct {
	name               string
	description        string
	userInvocableFalse bool
	userInvocationOnly bool
}

func parseSimpleSkillFrontmatter(content string) claudeFrontmatter {
	trimmed := strings.TrimPrefix(content, "\ufeff")
	if !strings.HasPrefix(trimmed, "---\n") && !strings.HasPrefix(trimmed, "---\r\n") {
		return claudeFrontmatter{}
	}
	rest := trimmed[4:]
	if strings.HasPrefix(trimmed, "---\r\n") {
		rest = trimmed[5:]
	}
	endIdx := strings.Index(rest, "\n---")
	if endIdx < 0 {
		return claudeFrontmatter{}
	}
	block := rest[:endIdx]
	var fm claudeFrontmatter
	for _, rawLine := range strings.Split(block, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(k))
		val := strings.Trim(strings.TrimSpace(v), `"'`)
		switch key {
		case "name":
			fm.name = val
		case "description":
			fm.description = val
		case "user-invocable":
			if parseClaudeYAMLBool(val) == -1 {
				fm.userInvocableFalse = true
			}
		case "disable-model-invocation":
			if parseClaudeYAMLBool(val) == 1 {
				fm.userInvocationOnly = true
			}
		}
	}
	return fm
}

// parseClaudeYAMLBool returns 1 for YAML 1.1 true, -1 for false, 0 for unknown.
func parseClaudeYAMLBool(v string) int {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "true", "yes", "on", "y", "1":
		return 1
	case "false", "no", "off", "n", "0":
		return -1
	default:
		return 0
	}
}
