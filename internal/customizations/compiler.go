package customizations

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"
)

// SkillEntry describes a discovered skill across universal `.agents/`, vendor directories, or extensions.
type SkillEntry struct {
	Name             string
	Description      string
	ShortDescription string
	Path             string
	Scope            string
	Enabled          bool
	BrandColor       string
}

// ExtensionSkillSource describes an active extension's skill root and optional profile filter.
type ExtensionSkillSource struct {
	PluginID     string
	Dir          string
	Scope        string
	IncludeNames []string // empty or ["*"] includes every skill in Dir
	ViewDir      string   // optional pre-materialized pure-skill directory
}

// AntigravitySkillsRef represents one entry in Antigravity's `config/skills.json`.
type AntigravitySkillsRef struct {
	Path        string   `json:"path"`
	IncludeOnly []string `json:"include_only,omitempty"`
}

// AntigravitySkillsManifest represents Antigravity's `config/skills.json` schema.
type AntigravitySkillsManifest struct {
	Inherits []AntigravitySkillsRef `json:"inherits,omitempty"`
	Entries  []AntigravitySkillsRef `json:"entries,omitempty"`
}

// ParseSkillFrontmatter extracts `name` and `description` from YAML frontmatter,
// falling back to fallbackName when `name` is omitted.
func ParseSkillFrontmatter(content, fallbackName string) (name, description string) {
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
		if val == "" || val == ">" || val == "|-" || val == ">-" || val == "|" {
			continue
		}
		switch key {
		case "name":
			name = val
		case "description":
			description = val
		}
	}
	return strings.TrimSpace(name), strings.TrimSpace(description)
}

// ScanSkillDirectory scans `<dir>/<entry>/SKILL.md` one level deep.
func ScanSkillDirectory(dir, scope string) []SkillEntry {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []SkillEntry
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		skillPath := filepath.Join(dir, entry.Name(), "SKILL.md")
		raw, rErr := os.ReadFile(skillPath)
		if rErr != nil {
			continue
		}
		name, desc := ParseSkillFrontmatter(string(raw), entry.Name())
		if name == "" {
			continue
		}
		shortDesc := desc
		if utf8.RuneCountInString(shortDesc) > 100 {
			runes := []rune(shortDesc)
			shortDesc = strings.TrimSpace(string(runes[:99])) + "…"
		}
		out = append(out, SkillEntry{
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

// ScanUniversalAgentsSkills scans repo `<cwd>/.agents/skills`, `<cwd>/.agent/skills`,
// and global `<homeDir>/.agents/skills` (repo overrides user on name collisions).
func ScanUniversalAgentsSkills(cwd, homeDir string, purePATHOnly bool) []SkillEntry {
	type dirSpec struct {
		dir   string
		scope string
	}
	var dirs []dirSpec
	cleanCwd := strings.TrimSpace(cwd)
	if cleanCwd != "" {
		dirs = append(dirs,
			dirSpec{dir: filepath.Join(cleanCwd, ".agents", "skills"), scope: "repo"},
			dirSpec{dir: filepath.Join(cleanCwd, ".agent", "skills"), scope: "repo"},
		)
	}
	if !purePATHOnly && strings.TrimSpace(homeDir) != "" {
		dirs = append(dirs, dirSpec{dir: filepath.Join(homeDir, ".agents", "skills"), scope: "user"})
	}
	seen := make(map[string]bool)
	var out []SkillEntry
	for _, spec := range dirs {
		for _, sk := range ScanSkillDirectory(spec.dir, spec.scope) {
			key := strings.ToLower(sk.Name)
			if seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, sk)
		}
	}
	return out
}

// FilterExtensionSkills enumerates skills exposed by active extension sources after applying IncludeNames.
func FilterExtensionSkills(sources []ExtensionSkillSource) []SkillEntry {
	if len(sources) == 0 {
		return nil
	}
	var out []SkillEntry
	seen := make(map[string]bool)
	for _, sp := range sources {
		includeAll := len(sp.IncludeNames) == 0 || slices.Contains(sp.IncludeNames, "*")
		for _, sk := range ScanSkillDirectory(sp.Dir, sp.Scope) {
			folderName := filepath.Base(filepath.Dir(sk.Path))
			if !includeAll && !slices.Contains(sp.IncludeNames, sk.Name) && !slices.Contains(sp.IncludeNames, folderName) {
				continue
			}
			key := strings.ToLower(sk.Name)
			if seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, sk)
		}
	}
	return out
}

// ScanAntigravitySkills resolves skills visible to an Antigravity session in projectRoot
// following Antigravity's customization precedence plus `~/.agents/skills` and active extensions.
func ScanAntigravitySkills(projectRoot, homeDir string, purePATHOnly bool, extSources []ExtensionSkillSource) []SkillEntry {
	type dirSpec struct {
		dir   string
		scope string
	}
	var dirs []dirSpec
	cleanHome := strings.TrimSpace(homeDir)
	cleanProj := strings.TrimSpace(projectRoot)
	if cleanHome != "" && !purePATHOnly {
		dirs = append(dirs, dirSpec{dir: filepath.Join(cleanHome, ".gemini", "config", "skills"), scope: "user"})
	}
	if cleanProj != "" {
		dirs = append(dirs, dirSpec{dir: filepath.Join(cleanProj, ".gemini", "skills"), scope: "repo"})
	}
	if cleanHome != "" && !purePATHOnly {
		dirs = append(dirs, dirSpec{dir: filepath.Join(cleanHome, ".gemini", "antigravity-cli", "skills"), scope: "user"})
	}
	if cleanProj != "" {
		dirs = append(dirs,
			dirSpec{dir: filepath.Join(cleanProj, ".agents", "skills"), scope: "repo"},
			dirSpec{dir: filepath.Join(cleanProj, ".agent", "skills"), scope: "repo"},
		)
	}
	if cleanHome != "" && !purePATHOnly {
		dirs = append(dirs, dirSpec{dir: filepath.Join(cleanHome, ".agents", "skills"), scope: "user"})
	}

	seen := make(map[string]bool)
	var out []SkillEntry
	for _, spec := range dirs {
		for _, sk := range ScanSkillDirectory(spec.dir, spec.scope) {
			key := strings.ToLower(sk.Name)
			if seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, sk)
		}
	}
	for _, esk := range FilterExtensionSkills(extSources) {
		key := strings.ToLower(esk.Name)
		if !seen[key] {
			seen[key] = true
			out = append(out, esk)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// DiscoverUniversalRules returns ordered `.agents` rule files (`AGENTS.md` and `.agents/rules/*.md`)
// across global `<homeDir>/.agents/` and `<cwd>/.agents/`.
func DiscoverUniversalRules(cwd, homeDir string, purePATHOnly bool) []string {
	var out []string
	seen := make(map[string]bool)
	addFile := func(p string) {
		st, err := os.Stat(p)
		if err != nil || st.IsDir() {
			return
		}
		clean := filepath.Clean(p)
		if resolved, rErr := filepath.EvalSymlinks(clean); rErr == nil && resolved != "" {
			clean = filepath.Clean(resolved)
		}
		if !seen[clean] {
			seen[clean] = true
			out = append(out, p)
		}
	}
	addRuleDir := func(dir string) {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return
		}
		for _, ent := range entries {
			if ent.IsDir() || !strings.HasSuffix(strings.ToLower(ent.Name()), ".md") {
				continue
			}
			addFile(filepath.Join(dir, ent.Name()))
		}
	}
	if !purePATHOnly && strings.TrimSpace(homeDir) != "" {
		addFile(filepath.Join(homeDir, ".agents", "AGENTS.md"))
		addRuleDir(filepath.Join(homeDir, ".agents", "rules"))
	}
	if strings.TrimSpace(cwd) != "" {
		addFile(filepath.Join(cwd, "AGENTS.md"))
		addFile(filepath.Join(cwd, ".agents", "AGENTS.md"))
		addRuleDir(filepath.Join(cwd, ".agents", "rules"))
	}
	return out
}

// BuildAntigravitySkillsManifest compiles Antigravity's `config/skills.json` document.
func BuildAntigravitySkillsManifest(homeDir string, purePATHOnly bool, extSources []ExtensionSkillSource) AntigravitySkillsManifest {
	var doc AntigravitySkillsManifest
	cleanHome := strings.TrimSpace(homeDir)
	if cleanHome != "" && !purePATHOnly {
		userSkillsJSON := filepath.Join(cleanHome, ".gemini", "config", "skills.json")
		if st, err := os.Stat(userSkillsJSON); err == nil && !st.IsDir() {
			doc.Inherits = append(doc.Inherits, AntigravitySkillsRef{Path: userSkillsJSON})
		}
		userAgentsSkills := filepath.Join(cleanHome, ".agents", "skills")
		if st, err := os.Stat(userAgentsSkills); err == nil && st.IsDir() {
			doc.Entries = append(doc.Entries, AntigravitySkillsRef{Path: userAgentsSkills})
		}
	}
	sorted := slices.Clone(extSources)
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].PluginID != sorted[j].PluginID {
			return sorted[i].PluginID < sorted[j].PluginID
		}
		return sorted[i].Dir < sorted[j].Dir
	})
	for _, sp := range sorted {
		dir := strings.TrimSpace(sp.Dir)
		if dir == "" {
			continue
		}
		if st, err := os.Stat(dir); err != nil || !st.IsDir() {
			continue
		}
		ref := AntigravitySkillsRef{Path: dir}
		if len(sp.IncludeNames) > 0 && !slices.Contains(sp.IncludeNames, "*") {
			inc := slices.Clone(sp.IncludeNames)
			sort.Strings(inc)
			ref.IncludeOnly = inc
		}
		doc.Entries = append(doc.Entries, ref)
	}
	return doc
}

// SyncAntigravitySkillsJSON writes or removes `<profileDir>/config/skills.json` atomically
// with byte-for-byte dirty checking.
func SyncAntigravitySkillsJSON(profileDir, homeDir string, purePATHOnly bool, extSources []ExtensionSkillSource, ensureDir bool) {
	cleanProfile := strings.TrimSpace(profileDir)
	if cleanProfile == "" {
		return
	}
	if !ensureDir {
		if st, err := os.Stat(cleanProfile); err != nil || !st.IsDir() {
			return
		}
	}
	cfgDir := filepath.Join(cleanProfile, "config")
	skillsJSONPath := filepath.Join(cfgDir, "skills.json")
	doc := BuildAntigravitySkillsManifest(homeDir, purePATHOnly, extSources)
	if len(doc.Inherits) == 0 && len(doc.Entries) == 0 {
		_ = os.Remove(skillsJSONPath)
		return
	}
	raw, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return
	}
	raw = append(raw, '\n')
	if existing, rErr := os.ReadFile(skillsJSONPath); rErr == nil && bytes.Equal(existing, raw) {
		return
	}
	if err := os.MkdirAll(cfgDir, 0o700); err != nil {
		return
	}
	_ = writeAtomicFile(skillsJSONPath, raw, 0o600)
}

// EnsureClaudeAgentsPluginView synthesizes a read-only `--plugin-dir` directory exposing
// universal `.agents/skills` (repo + user) not shadowed by native `.claude/skills`.
func EnsureClaudeAgentsPluginView(stateDir, cwd, homeDir, claudeConfigDir string, purePATHOnly bool) string {
	cleanState := strings.TrimSpace(stateDir)
	if cleanState == "" {
		return ""
	}
	cleanCwd := strings.TrimSpace(cwd)
	if cleanCwd != "" {
		cleanCwd = filepath.Clean(cleanCwd)
	}
	cleanHome := strings.TrimSpace(homeDir)
	cleanClaudeCfg := strings.TrimSpace(claudeConfigDir)

	shadowed := make(map[string]bool)
	markShadowed := func(dir string) {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return
		}
		for _, ent := range entries {
			name := ent.Name()
			if strings.HasPrefix(name, ".") {
				continue
			}
			shadowed[strings.ToLower(name)] = true
			if raw, rErr := os.ReadFile(filepath.Join(dir, name, "SKILL.md")); rErr == nil {
				skName, _ := ParseSkillFrontmatter(string(raw), name)
				if skName != "" {
					shadowed[strings.ToLower(skName)] = true
				}
			}
		}
	}
	if cleanClaudeCfg != "" {
		markShadowed(filepath.Join(cleanClaudeCfg, "skills"))
	}
	if cleanCwd != "" {
		markShadowed(filepath.Join(cleanCwd, ".claude", "skills"))
	}

	wantSkills := make(map[string]string)
	addFromDir := func(dir string) {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return
		}
		for _, ent := range entries {
			name := ent.Name()
			if strings.HasPrefix(name, ".") {
				continue
			}
			target := filepath.Join(dir, name)
			raw, rErr := os.ReadFile(filepath.Join(target, "SKILL.md"))
			if rErr != nil {
				continue
			}
			skName, _ := ParseSkillFrontmatter(string(raw), name)
			if shadowed[strings.ToLower(name)] || (skName != "" && shadowed[strings.ToLower(skName)]) {
				continue
			}
			wantSkills[name] = target
		}
	}

	hasRepoAgents := false
	if !purePATHOnly && cleanHome != "" {
		addFromDir(filepath.Join(cleanHome, ".agents", "skills"))
	}
	if cleanCwd != "" {
		for _, sub := range []string{filepath.Join(cleanCwd, ".agent", "skills"), filepath.Join(cleanCwd, ".agents", "skills")} {
			if st, err := os.Stat(sub); err == nil && st.IsDir() {
				hasRepoAgents = true
				addFromDir(sub)
			}
		}
	}
	if len(wantSkills) == 0 {
		return ""
	}

	viewKey := "global"
	if hasRepoAgents && cleanCwd != "" {
		sum := sha256.Sum256([]byte(cleanCwd))
		viewKey = "proj-" + hex.EncodeToString(sum[:6])
	}
	viewDir := filepath.Join(filepath.Clean(cleanState), "extensions-runtime", "claude-agents-view", viewKey)
	skillsDir := filepath.Join(viewDir, "skills")
	manifestDir := filepath.Join(viewDir, ".claude-plugin")
	if err := os.MkdirAll(manifestDir, 0o755); err != nil {
		return ""
	}
	if err := os.MkdirAll(skillsDir, 0o755); err != nil {
		return ""
	}
	manifestBytes := []byte(`{"name":"agents","version":"1.0.0","description":"Universal .agents/skills projected by Kong"}` + "\n")
	manifestPath := filepath.Join(manifestDir, "plugin.json")
	if cur, err := os.ReadFile(manifestPath); err != nil || !bytes.Equal(cur, manifestBytes) {
		_ = writeAtomicFile(manifestPath, manifestBytes, 0o644)
	}

	if existing, err := os.ReadDir(skillsDir); err == nil {
		for _, ent := range existing {
			if _, keep := wantSkills[ent.Name()]; !keep {
				_ = os.RemoveAll(filepath.Join(skillsDir, ent.Name()))
			}
		}
	}
	for name, target := range wantSkills {
		linkPath := filepath.Join(skillsDir, name)
		if cur, err := os.Readlink(linkPath); err == nil && cur == target {
			continue
		}
		_ = os.RemoveAll(linkPath)
		_ = os.Symlink(target, linkPath)
	}
	return viewDir
}

func writeAtomicFile(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return nil
}
