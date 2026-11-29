//go:build !ios && !android

package agentsvc

import (
	"context"
	"kong/internal/agentproto"
	"os"
	"path/filepath"
	"slices"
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

// ListSkillDirectory discovers skills under dir and tags them with scope.
func ListSkillDirectory(dir, scope string) []agentproto.SkillMeta {
	return listSkillDirectory(dir, scope)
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

type extensionSkillViewProvider interface {
	SkillViewDirs(projectID, projectRoot string) []string
}

//archlint:keep platform-specific helper invoked by package tests
type antigravitySkillsJSONDoc = customizations.AntigravitySkillsManifest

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

func toCustomizationExtSources(specs []ExtensionSkillDirSpec) []customizations.ExtensionSkillSource {
	if len(specs) == 0 {
		return nil
	}
	out := make([]customizations.ExtensionSkillSource, len(specs))
	for i, sp := range specs {
		out[i] = customizations.ExtensionSkillSource{
			PluginID:     sp.PluginID,
			Dir:          sp.Dir,
			Scope:        sp.Scope,
			IncludeNames: slices.Clone(sp.IncludeNames),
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
	var sources []ExtensionSkillDirSpec
	if b := s.ExtensionBridge(); b != nil && b.HasActiveExtensions() {
		projID, projRoot := s.matchProjectForCwd(projectRoot)
		sources = b.EnabledSkillDirs(projID, projRoot)
	}
	return toSkillMetas(customizations.ScanAntigravitySkills(
		projectRoot,
		s.userHomeDir(),
		s.envProbes.purePATHOnly,
		toCustomizationExtSources(sources),
	))
}

// ListUniversalSkills combines universal `.agents/skills` and active extension skills for cwd.
// Used as SkillCatalogProvider for engines without a dedicated native catalog (Pi, generic ACP).
func (s *Service) ListUniversalSkills(_ context.Context, cwd string) ([]agentproto.SkillMeta, error) {
	out := s.ListUniversalAgentsSkills(cwd)
	seen := make(map[string]bool, len(out))
	for _, sk := range out {
		seen[strings.ToLower(sk.Name)] = true
	}
	for _, esk := range s.ExtensionSkillsForCwd(cwd) {
		key := strings.ToLower(esk.Name)
		if !seen[key] {
			seen[key] = true
			out = append(out, esk)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// syncAntigravitySkillConfig delegates Antigravity `config/skills.json` compilation & dirty-checked
// persistence to `internal/customizations`.
func (s *Service) syncAntigravitySkillConfig(ensureDir bool) {
	if s == nil {
		return
	}
	var sources []customizations.ExtensionSkillSource
	if b := s.ExtensionBridge(); b != nil && b.HasActiveExtensions() {
		sources = toCustomizationExtSources(b.EnabledSkillDirs("", ""))
	}
	customizations.SyncAntigravitySkillsJSON(
		s.AntigravityProfileRootDir(),
		s.userHomeDir(),
		s.envProbes.purePATHOnly,
		sources,
		ensureDir,
	)
}

// CodexExtensionSkillRoots returns absolute skill-only directories from active Kong extensions
// suitable for Codex `skills/extraRoots/set` and `perCwdExtraUserRoots` for cwd.
func (s *Service) CodexExtensionSkillRoots(cwd string) []string {
	b := s.ExtensionBridge()
	if b == nil || !b.HasActiveExtensions() {
		return nil
	}
	projID, projRoot := s.matchProjectForCwd(cwd)
	var roots []string
	if vp, ok := b.(extensionSkillViewProvider); ok {
		roots = vp.SkillViewDirs(projID, projRoot)
	} else {
		for _, sp := range b.EnabledSkillDirs(projID, projRoot) {
			if len(sp.IncludeNames) == 0 || slices.Contains(sp.IncludeNames, "*") {
				if d := strings.TrimSpace(sp.Dir); d != "" {
					roots = append(roots, d)
				}
			}
		}
	}
	if len(roots) == 0 {
		return nil
	}
	clean := make([]string, 0, len(roots))
	seen := make(map[string]bool, len(roots))
	for _, r := range roots {
		r = strings.TrimSpace(r)
		if r == "" {
			continue
		}
		abs, err := filepath.Abs(r)
		if err != nil {
			continue
		}
		abs = filepath.Clean(abs)
		if !seen[abs] {
			seen[abs] = true
			clean = append(clean, abs)
		}
	}
	sort.Strings(clean)
	return clean
}

// CodexPerCwdExtraRoots constructs `SkillsListExtraRootsForCwd` entries for `skills/list`
// so per-project `skills_profile` overrides stay strictly isolated per cwd.
// SyncCodexExtensionSkillRoots pushes active extension skill roots to the live Codex app-server
// via SkillRootsSyncDriver, dirty-checked in the driver so unchanged or empty-initial roots send 0 RPCs.
func (s *Service) SyncCodexExtensionSkillRoots(ctx context.Context, cwd string) {
	if s == nil {
		return
	}
	drv, ok := s.DriverForEngine(agentproto.EngineCodex)
	if !ok || drv == nil {
		return
	}
	syncer, ok := drv.(SkillRootsSyncDriver)
	if !ok || syncer == nil {
		return
	}
	if s.extInbox != nil {
		s.extInbox.skillRootsSync.mu.Lock()
		defer s.extInbox.skillRootsSync.mu.Unlock()
	}
	syncer.SyncExtensionSkillRoots(ctx, s.CodexExtensionSkillRoots(cwd))
}

// MergeUnionSkillsWithUniversal combines Codex-returned skills with workspace .gemini/skills, universal .agents/skills, and extensions.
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
	for _, esk := range s.ExtensionSkillsForProject(proj.ID, proj.RootPath) {
		if !seenNames[esk.Name] {
			seenNames[esk.Name] = true
			out = append(out, esk)
			continue
		}
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(esk.Scope)), "extension:") {
			for i := range out {
				if strings.EqualFold(out[i].Name, esk.Name) && !strings.HasPrefix(strings.ToLower(out[i].Scope), "extension:") {
					out[i].Scope = esk.Scope
				}
			}
		}
	}
	return out
}

// ClaudeRuntimePluginDirs returns all synthesized `--plugin-dir` paths for Claude CLI sessions
// and capability probes: active extension skill views plus universal `.agents/skills` (excluding
// skills already shadowed by native `.claude/skills`).
func (s *Service) ClaudeRuntimePluginDirs(cwd string) []string {
	dirs := slices.Clone(s.ClaudeExtensionPluginDirs(cwd))
	if s != nil && strings.TrimSpace(s.stateDir) != "" {
		claudeCfgDir := s.ConfigDirForDriverInstance(agentproto.DriverClaude, "")
		agentsView := customizations.EnsureClaudeAgentsPluginView(
			s.stateDir,
			cwd,
			s.userHomeDir(),
			claudeCfgDir,
			s.envProbes.purePATHOnly,
		)
		if agentsView != "" {
			dirs = append(dirs, agentsView)
		}
	}
	return dirs
}

func isInlineSkillTokenRune(r rune) bool {
	return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == ':'
}

// ResolveInlinePromptSkills resolves inline `$skill`, `$plugin:skill`, and `$plugin`
// tokens (such as `$artideck` or `$artideck:artifacts`) in prompt against active extension
// and universal `.agents/skills`, merging any hits into skills without duplicates.
func (s *Service) ResolveInlinePromptSkills(projectID, cwd, prompt string, skills []agentproto.SkillInput) []agentproto.SkillInput {
	out := append([]agentproto.SkillInput(nil), skills...)
	if s == nil || !strings.ContainsRune(prompt, '$') {
		return out
	}
	var extSkills []agentproto.SkillMeta
	if strings.TrimSpace(projectID) != "" {
		extSkills = s.ExtensionSkillsForProject(projectID, cwd)
	} else {
		extSkills = s.ExtensionSkillsForCwd(cwd)
	}
	univSkills := s.ListUniversalAgentsSkills(cwd)
	if len(extSkills) == 0 && len(univSkills) == 0 {
		return out
	}

	lookup := make(map[string]agentproto.SkillMeta, (len(extSkills)+len(univSkills))*2)
	byExt := make(map[string][]agentproto.SkillMeta)
	var extOrder []string
	for _, sk := range extSkills {
		if !sk.Enabled || strings.TrimSpace(sk.Name) == "" {
			continue
		}
		lowerName := strings.ToLower(strings.TrimSpace(sk.Name))
		lookup[lowerName] = sk
		scope := strings.TrimSpace(sk.Scope)
		if strings.HasPrefix(strings.ToLower(scope), "extension:") {
			extID := strings.ToLower(strings.TrimSpace(scope[len("extension:"):]))
			if extID != "" {
				base := lowerName
				if strings.HasPrefix(base, extID+":") {
					base = strings.TrimSpace(base[len(extID)+1:])
				}
				if base != "" {
					lookup[extID+":"+base] = sk
					if _, exists := lookup[base]; !exists {
						lookup[base] = sk
					}
				}
				if _, seen := byExt[extID]; !seen {
					extOrder = append(extOrder, extID)
				}
				byExt[extID] = append(byExt[extID], sk)
			}
		}
	}
	for _, extID := range extOrder {
		if _, exists := lookup[extID]; exists {
			continue
		}
		list := byExt[extID]
		chosen := list[0]
		for _, sk := range list {
			if strings.EqualFold(sk.Name, "using-"+extID) || strings.EqualFold(sk.Name, extID) {
				chosen = sk
				break
			}
		}
		if !strings.EqualFold(chosen.Name, "using-"+extID) && !strings.EqualFold(chosen.Name, extID) {
			for _, sk := range list {
				if strings.EqualFold(sk.Name, "artifacts") {
					chosen = sk
					break
				}
			}
		}
		lookup[extID] = chosen
	}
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

	runes := []rune(prompt)
	for i := 0; i < len(runes); i++ {
		if runes[i] != '$' {
			continue
		}
		if i > 0 && !unicode.IsSpace(runes[i-1]) {
			continue
		}
		j := i + 1
		for j < len(runes) && isInlineSkillTokenRune(runes[j]) {
			j++
		}
		if j == i+1 {
			continue
		}
		tok := strings.ToLower(string(runes[i+1 : j]))
		if hit, ok := lookup[tok]; ok {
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
		i = j - 1
	}
	return out
}
