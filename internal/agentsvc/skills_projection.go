//go:build !ios && !android

package agentsvc

import (
	"context"
	"kong/internal/agentproto"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"kong/internal/customizations"
)

func osUserHomeDir() string {
	h, _ := os.UserHomeDir()
	return h
}

func listSkillDirectory(dir, scope string) []agentproto.SkillMeta {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []agentproto.SkillMeta
	for _, entry := range entries {
		skillPath := filepath.Join(dir, entry.Name(), "SKILL.md")
		raw, rErr := os.ReadFile(skillPath)
		if rErr != nil {
			continue
		}
		name, desc := parseSkillFrontmatter(string(raw), entry.Name())
		if name == "" {
			continue
		}
		shortDesc := desc
		if utf8.RuneCountInString(shortDesc) > 100 {
			runes := []rune(shortDesc)
			shortDesc = strings.TrimSpace(string(runes[:99])) + "…"
		}
		out = append(out, agentproto.SkillMeta{
			Name:             name,
			Description:      desc,
			ShortDescription: shortDesc,
			Path:             skillPath,
			Scope:            scope,
			Enabled:          true,
		})
	}
	return out
}

func parseSkillFrontmatter(content, fallbackName string) (name, description string) {
	name = fallbackName
	trimmed := strings.TrimLeft(content, "\ufeff \t\r\n")
	if !strings.HasPrefix(trimmed, "---") {
		return name, ""
	}
	rest := trimmed[3:]
	endIdx := strings.Index(rest, "\n---")
	if endIdx < 0 {
		return name, ""
	}
	block := rest[:endIdx]
	for _, line := range strings.Split(block, "\n") {
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(k))
		val := strings.Trim(strings.TrimSpace(v), `"'`)
		switch key {
		case "name":
			if val != "" {
				name = val
			}
		case "description":
			if val != "" {
				description = val
			}
		}
	}
	return name, description
}

func toSkillMetas(entries []customizations.SkillEntry) []agentproto.SkillMeta {
	if len(entries) == 0 {
		return nil
	}
	out := make([]agentproto.SkillMeta, len(entries))
	for i, e := range entries {
		out[i] = agentproto.SkillMeta{
			Name:             e.Name,
			Description:      e.Description,
			ShortDescription: e.ShortDescription,
			Path:             e.Path,
			Scope:            e.Scope,
			Enabled:          e.Enabled,
			BrandColor:       e.BrandColor,
		}
	}
	return out
}

// userHomeDir resolves the effective user home directory, honoring KongCLIHomeDir
// for isolated tests and falling back to os.UserHomeDir() in live runtime mode.
func (s *Service) userHomeDir() string {
	if s != nil && strings.TrimSpace(s.kongCLI.homeDir) != "" {
		return filepath.Clean(strings.TrimSpace(s.kongCLI.homeDir))
	}
	if s != nil && (s.envProbes.purePATHOnly || s.codex.transportFactory != nil || s.hasCustomAntigravityConnFactory()) {
		return ""
	}
	return strings.TrimSpace(osUserHomeDir())
}

// ListUniversalAgentsSkills discovers skills from universal `.agents/skills` directories:
// repo `<cwd>/.agents/skills` (and `<cwd>/.agent/skills`) plus global `~/.agents/skills`.
func (s *Service) ListUniversalAgentsSkills(cwd string) []agentproto.SkillMeta {
	return toSkillMetas(customizations.ScanUniversalAgentsSkills(cwd, s.userHomeDir(), s.envProbes.purePATHOnly))
}

func (s *Service) listLocalAndAntigravitySkills(projectRoot string) []agentproto.SkillMeta {
	return toSkillMetas(customizations.ScanAntigravitySkillsWithProfile(
		s.AntigravityProfileRootDir(),
		projectRoot,
		s.userHomeDir(),
		s.envProbes.purePATHOnly,
	))
}

// ListUniversalSkills returns the universal `.agents/skills` for cwd.
// Used as SkillCatalogProvider for engines without a dedicated native catalog (Pi, generic ACP).
func (s *Service) ListUniversalSkills(_ context.Context, cwd string) ([]agentproto.SkillMeta, error) {
	out := s.ListUniversalAgentsSkills(cwd)
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// syncAntigravitySkillConfig delegates Antigravity `config/skills.json` compilation & dirty-checked
// persistence to `internal/customizations`.
func (s *Service) syncAntigravitySkillConfig(ensureDir bool) {
	if s == nil {
		return
	}
	customizations.SyncAntigravitySkillsJSON(
		s.AntigravityProfileRootDir(),
		s.userHomeDir(),
		s.envProbes.purePATHOnly,
		ensureDir,
	)
}

// MergeUnionSkillsWithUniversal combines Codex-returned skills with workspace .gemini/skills and universal .agents/skills.
func (s *Service) MergeUnionSkillsWithUniversal(proj agentproto.Project, initial []agentproto.SkillMeta, includeRepoGemini bool) []agentproto.SkillMeta {
	var repoGeminiSkills []agentproto.SkillMeta
	if includeRepoGemini {
		repoGeminiSkills = listSkillDirectory(filepath.Join(proj.RootPath, ".gemini", "skills"), "repo")
	}
	out := make([]agentproto.SkillMeta, 0, len(initial)+len(repoGeminiSkills)+8)
	seenNames := make(map[string]bool, len(initial))
	for _, sk := range initial {
		seenNames[sk.Name] = true
		out = append(out, sk)
	}
	for _, lsk := range repoGeminiSkills {
		if !seenNames[lsk.Name] {
			seenNames[lsk.Name] = true
			out = append(out, lsk)
		}
	}
	for _, usk := range s.ListUniversalAgentsSkills(proj.RootPath) {
		if !seenNames[usk.Name] {
			seenNames[usk.Name] = true
			out = append(out, usk)
		}
	}
	return out
}

// ClaudeRuntimePluginDirs returns the synthesized `--plugin-dir` paths for Claude CLI sessions
// and capability probes: universal `.agents/skills`, excluding skills already shadowed by native
// `.claude/skills`. An error tells that not everything could be read.
func (s *Service) ClaudeRuntimePluginDirs(cwd string) ([]string, error) {
	if s == nil || strings.TrimSpace(s.stateDir) == "" {
		return nil, nil
	}
	agentsView, err := customizations.EnsureClaudeAgentsPluginView(
		s.stateDir,
		cwd,
		s.userHomeDir(),
		s.ConfigDirForDriverInstance(agentproto.DriverClaude, ""),
		s.envProbes.purePATHOnly,
	)
	if agentsView == "" {
		return nil, err
	}
	return []string{agentsView}, err
}

func isInlineSkillTokenRune(r rune) bool {
	return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == ':'
}

// inlineSkillNames lists what prompt writes as `$name`, in lower case. An
// amount such as `$20` is no name.
func inlineSkillNames(prompt string) []string {
	var names []string
	runes := []rune(prompt)
	for i := 0; i < len(runes); i++ {
		if runes[i] != '$' || i > 0 && !unicode.IsSpace(runes[i-1]) {
			continue
		}
		end := i + 1
		for end < len(runes) && isInlineSkillTokenRune(runes[end]) {
			end++
		}
		if name := string(runes[i+1 : end]); strings.ContainsFunc(name, unicode.IsLetter) {
			names = append(names, strings.ToLower(name))
		}
		i = end - 1
	}
	return names
}

// ResolveInlinePromptSkills resolves inline `$skill` tokens in prompt against universal
// `.agents/skills`, merging any hits into skills without duplicates. The project
// can be on another computer, so it is looked through only for a prompt with such a token.
func (s *Service) ResolveInlinePromptSkills(cwd, prompt string, skills []agentproto.SkillInput) []agentproto.SkillInput {
	out := append([]agentproto.SkillInput(nil), skills...)
	named := inlineSkillNames(prompt)
	if s == nil || len(named) == 0 {
		return out
	}
	univSkills := s.ListUniversalAgentsSkills(cwd)
	if len(univSkills) == 0 {
		return out
	}

	lookup := make(map[string]agentproto.SkillMeta, len(univSkills))
	for _, usk := range univSkills {
		if !usk.Enabled || strings.TrimSpace(usk.Name) == "" {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(usk.Name))
		if _, exists := lookup[key]; !exists {
			lookup[key] = usk
		}
	}

	seen := make(map[string]bool, len(out))
	for _, sk := range out {
		cleanP := ""
		if strings.TrimSpace(sk.Path) != "" {
			cleanP = filepath.Clean(strings.TrimSpace(sk.Path))
		}
		seen[strings.ToLower(strings.TrimSpace(sk.Name))+"\x00"+cleanP] = true
	}

	for _, name := range named {
		if hit, ok := lookup[name]; ok {
			cleanP := ""
			if strings.TrimSpace(hit.Path) != "" {
				cleanP = filepath.Clean(strings.TrimSpace(hit.Path))
			}
			key := strings.ToLower(strings.TrimSpace(hit.Name)) + "\x00" + cleanP
			if !seen[key] {
				seen[key] = true
				out = append(out, agentproto.SkillInput{
					Name: strings.TrimSpace(hit.Name),
					Path: cleanP,
				})
			}
		}
	}
	return out
}
