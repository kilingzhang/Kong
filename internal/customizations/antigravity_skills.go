package customizations

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"
)

const agyAgentPluginsSchemaPrefix = "https://agent-plugins.org/schemas/"

var agyPluginManifestRelPaths = [][]string{
	{".antigravity-plugin", "plugin.json"},
	{".gemini-plugin", "plugin.json"},
	{"plugin.json"},
}

type agyPluginManifestDoc struct {
	Schema any             `json:"$schema"`
	Skills json.RawMessage `json:"skills"`
}

func canonicalDirKey(dir string) (string, bool) {
	cleaned := filepath.Clean(strings.TrimSpace(dir))
	if cleaned == "" || cleaned == "." {
		return "", false
	}
	info, err := os.Stat(cleaned)
	if err != nil || !info.IsDir() {
		return "", false
	}
	if resolved, rErr := filepath.EvalSymlinks(cleaned); rErr == nil && resolved != "" {
		return filepath.Clean(resolved), true
	}
	return cleaned, true
}

func readSingleSkillEntry(skillDir, scope string) (SkillEntry, bool) {
	info, err := os.Stat(skillDir)
	if err != nil || !info.IsDir() {
		return SkillEntry{}, false
	}
	skillPath := filepath.Join(skillDir, "SKILL.md")
	fInfo, err := os.Stat(skillPath)
	if err != nil || fInfo.IsDir() {
		return SkillEntry{}, false
	}
	raw, err := os.ReadFile(skillPath)
	if err != nil {
		return SkillEntry{}, false
	}
	name, desc := ParseSkillFrontmatter(string(raw), filepath.Base(skillDir))
	if name == "" {
		return SkillEntry{}, false
	}
	shortDesc := desc
	if utf8.RuneCountInString(shortDesc) > 100 {
		runes := []rune(shortDesc)
		shortDesc = strings.TrimSpace(string(runes[:99])) + "…"
	}
	return SkillEntry{
		Name:             name,
		Description:      desc,
		ShortDescription: shortDesc,
		Path:             skillPath,
		Scope:            scope,
		Enabled:          true,
	}, true
}

// scanSkillTargetSafe scans either a direct skill directory (containing SKILL.md) or a parent
// directory of skill subdirectories, skipping symlink loops and dangling links per entry (#46375).
func scanSkillTargetSafe(targetDir, scope string, includeOnly []string, visitedDirs map[string]bool) []SkillEntry {
	canon, ok := canonicalDirKey(targetDir)
	if !ok {
		return nil
	}
	if visitedDirs != nil {
		if visitedDirs[canon] {
			return nil
		}
		visitedDirs[canon] = true
	}
	matchesFilter := func(sk SkillEntry, folder string) bool {
		if len(includeOnly) == 0 || slices.Contains(includeOnly, "*") {
			return true
		}
		return slices.Contains(includeOnly, sk.Name) || slices.Contains(includeOnly, folder)
	}
	if direct, ok := readSingleSkillEntry(targetDir, scope); ok {
		if matchesFilter(direct, filepath.Base(targetDir)) {
			return []SkillEntry{direct}
		}
		return nil
	}
	entries, err := os.ReadDir(targetDir)
	if err != nil {
		return nil
	}
	var out []SkillEntry
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		subDir := filepath.Join(targetDir, entry.Name())
		// os.Stat safely returns ELOOP / ENOENT for symlink loops or dangling links without failing the folder.
		subCanon, subOK := canonicalDirKey(subDir)
		if !subOK {
			continue
		}
		if visitedDirs != nil && visitedDirs[subCanon] {
			continue
		}
		sk, ok := readSingleSkillEntry(subDir, scope)
		if !ok {
			continue
		}
		if !matchesFilter(sk, entry.Name()) {
			continue
		}
		out = append(out, sk)
	}
	return out
}

func resolveRelativeSkillPath(baseDir, rawPath string) string {
	p := strings.TrimSpace(rawPath)
	if p == "" {
		return ""
	}
	if filepath.IsAbs(p) {
		return filepath.Clean(p)
	}
	return filepath.Clean(filepath.Join(baseDir, p))
}

// readAntigravitySkillsJSON loads skills from an Antigravity `config/skills.json` file,
// following `entries` and `inherits` with cycle protection (#46439).
func readAntigravitySkillsJSON(skillsJSONPath, scope string, visitedFiles map[string]bool) []SkillEntry {
	clean := filepath.Clean(strings.TrimSpace(skillsJSONPath))
	if clean == "" || clean == "." {
		return nil
	}
	fileKey := clean
	if resolved, err := filepath.EvalSymlinks(clean); err == nil && resolved != "" {
		fileKey = filepath.Clean(resolved)
	}
	if visitedFiles[fileKey] {
		return nil
	}
	info, err := os.Stat(clean)
	if err != nil || info.IsDir() {
		return nil
	}
	visitedFiles[fileKey] = true

	raw, err := os.ReadFile(clean)
	if err != nil {
		return nil
	}
	raw = bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF})
	var doc AntigravitySkillsManifest
	if json.Unmarshal(raw, &doc) != nil {
		return nil
	}
	baseDir := filepath.Dir(clean)
	var out []SkillEntry
	for _, ent := range doc.Entries {
		target := resolveRelativeSkillPath(baseDir, ent.Path)
		if target == "" {
			continue
		}
		out = append(out, scanSkillTargetSafe(target, scope, ent.IncludeOnly, make(map[string]bool))...)
	}
	for _, inh := range doc.Inherits {
		nextPath := resolveRelativeSkillPath(baseDir, inh.Path)
		if nextPath == "" {
			continue
		}
		out = append(out, readAntigravitySkillsJSON(nextPath, scope, visitedFiles)...)
	}
	return out
}

// readAntigravityPluginManifestSkillPaths mirrors agy's plugin loader (#43588):
// reads only the first existing manifest in [.antigravity-plugin/plugin.json, .gemini-plugin/plugin.json, plugin.json].
// Returns (nil, false) when the plugin has no manifest or its first manifest fails to parse.
func readAntigravityPluginManifestSkillPaths(pluginDir string) ([]string, bool) {
	for _, rel := range agyPluginManifestRelPaths {
		manifestPath := filepath.Join(append([]string{pluginDir}, rel...)...)
		info, err := os.Stat(manifestPath)
		if err != nil || info.IsDir() {
			continue
		}
		raw, err := os.ReadFile(manifestPath)
		if err != nil {
			return nil, false
		}
		raw = bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF})
		var doc agyPluginManifestDoc
		if json.Unmarshal(raw, &doc) != nil {
			return nil, false
		}
		if schemaStr, ok := doc.Schema.(string); ok && strings.HasPrefix(schemaStr, agyAgentPluginsSchemaPrefix) {
			return nil, true
		}
		trimmedSkills := bytes.TrimSpace(doc.Skills)
		if len(trimmedSkills) == 0 || bytes.Equal(trimmedSkills, []byte("null")) {
			return nil, true
		}
		var single string
		if json.Unmarshal(trimmedSkills, &single) == nil {
			if p := resolveRelativeSkillPath(pluginDir, single); p != "" {
				return []string{p}, true
			}
			return nil, true
		}
		var list []string
		if json.Unmarshal(trimmedSkills, &list) == nil {
			out := make([]string, 0, len(list))
			for _, item := range list {
				if p := resolveRelativeSkillPath(pluginDir, item); p != "" {
					out = append(out, p)
				}
			}
			return out, true
		}
		return nil, false
	}
	return nil, false
}

func scanAntigravityPluginsDir(pluginsDir, scope string) []SkillEntry {
	if _, ok := canonicalDirKey(pluginsDir); !ok {
		return nil
	}
	entries, err := os.ReadDir(pluginsDir)
	if err != nil {
		return nil
	}
	var out []SkillEntry
	for _, ent := range entries {
		if strings.HasPrefix(ent.Name(), ".") {
			continue
		}
		pluginDir := filepath.Join(pluginsDir, ent.Name())
		if _, ok := canonicalDirKey(pluginDir); !ok {
			continue
		}
		extraPaths, valid := readAntigravityPluginManifestSkillPaths(pluginDir)
		if !valid {
			continue
		}
		visited := make(map[string]bool)
		out = append(out, scanSkillTargetSafe(filepath.Join(pluginDir, "skills"), scope, nil, visited)...)
		for _, p := range extraPaths {
			out = append(out, scanSkillTargetSafe(p, scope, nil, visited)...)
		}
	}
	return out
}

// ScanAntigravitySkillsWithProfile resolves skills visible to an Antigravity session, including
// instance-profile `$GEMINI_HOME/config/skills.json` (#46439), plugin manifest skill paths (#43588),
// symlink-loop protection (#46375), universal `.agents/skills`, and active Kong extensions.
func ScanAntigravitySkillsWithProfile(profileDir, projectRoot, homeDir string, purePATHOnly bool, extSources []ExtensionSkillSource) []SkillEntry {
	cleanProfile := strings.TrimSpace(profileDir)
	cleanHome := strings.TrimSpace(homeDir)
	cleanProj := strings.TrimSpace(projectRoot)

	seen := make(map[string]bool)
	var out []SkillEntry
	addSkills := func(entries []SkillEntry) {
		for _, sk := range entries {
			key := strings.ToLower(sk.Name)
			if seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, sk)
		}
	}

	visitedJSON := make(map[string]bool)
	if cleanProfile != "" {
		addSkills(scanSkillTargetSafe(filepath.Join(cleanProfile, "config", "skills"), "user", nil, make(map[string]bool)))
		addSkills(readAntigravitySkillsJSON(filepath.Join(cleanProfile, "config", "skills.json"), "user", visitedJSON))
	}
	if cleanHome != "" && !purePATHOnly {
		addSkills(scanSkillTargetSafe(filepath.Join(cleanHome, ".gemini", "config", "skills"), "user", nil, make(map[string]bool)))
		addSkills(readAntigravitySkillsJSON(filepath.Join(cleanHome, ".gemini", "config", "skills.json"), "user", visitedJSON))
	}
	if cleanProj != "" {
		addSkills(scanSkillTargetSafe(filepath.Join(cleanProj, ".gemini", "skills"), "repo", nil, make(map[string]bool)))
	}
	if cleanHome != "" && !purePATHOnly {
		addSkills(scanSkillTargetSafe(filepath.Join(cleanHome, ".gemini", "antigravity-cli", "skills"), "user", nil, make(map[string]bool)))
	}
	if cleanProj != "" {
		addSkills(scanSkillTargetSafe(filepath.Join(cleanProj, ".agents", "skills"), "repo", nil, make(map[string]bool)))
		addSkills(scanSkillTargetSafe(filepath.Join(cleanProj, ".agent", "skills"), "repo", nil, make(map[string]bool)))
	}
	if cleanHome != "" && !purePATHOnly {
		addSkills(scanSkillTargetSafe(filepath.Join(cleanHome, ".agents", "skills"), "user", nil, make(map[string]bool)))
	}
	if cleanProfile != "" {
		addSkills(scanAntigravityPluginsDir(filepath.Join(cleanProfile, "config", "plugins"), "user"))
	}
	if cleanHome != "" && !purePATHOnly {
		addSkills(scanAntigravityPluginsDir(filepath.Join(cleanHome, ".gemini", "config", "plugins"), "user"))
	}
	addSkills(FilterExtensionSkills(extSources))

	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}
