//go:build !ios && !android

package agentsvc

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
)

// ClaudeSkillDiscoveryOptions configures full T3-Code-aligned Claude skill discovery across
// managed, user, project, --add-dir, --plugin-dir, CLAUDE_CODE_PLUGIN_DIRS, installed_plugins.json,
// synced plugins, and settings.json skillOverrides/enabledPlugins.
type ClaudeSkillDiscoveryOptions struct {
	ConfigDir  string
	Cwd        string
	LaunchArgs string
	Env        map[string]string
}

var (
	claudeSkillMentionNameRE = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9:_-]*$`)
	claudeSkillSanitizeRE    = regexp.MustCompile(`[^a-zA-Z0-9:_-]+`)
	claudeSyncedGenRE        = regexp.MustCompile(`^(.+)~g(\d+)$`)
)

// DiscoverClaudeSkills scans Claude Code's skill & command directories for configDir and cwd.
func DiscoverClaudeSkills(configDir, cwd string) []SkillMeta {
	return DiscoverClaudeSkillsWithOptions(ClaudeSkillDiscoveryOptions{
		ConfigDir: configDir,
		Cwd:       cwd,
	})
}

// DiscoverClaudeSkillsWithOptions performs full T3-Code-aligned skill discovery with precedence:
// Managed -> User -> Project -> --add-dir -> Inline plugins (--plugin-dir / CLAUDE_CODE_PLUGIN_DIRS) ->
// Installed plugins (installed_plugins.json) -> Synced plugins (plugins/synced),
// applying settings.json `skillOverrides`, `enabledPlugins`, and `syncClaudeAiPlugins`.
func DiscoverClaudeSkillsWithOptions(opts ClaudeSkillDiscoveryOptions) []SkillMeta {
	configDir := strings.TrimSpace(opts.ConfigDir)
	cwd := strings.TrimSpace(opts.Cwd)
	settings := readClaudeSkillSettings(configDir, cwd)

	type rootSpec struct {
		dir       string
		scope     string
		namespace string
		isPlugin  bool
	}
	var roots []rootSpec
	claimedPluginNS := make(map[string]bool)

	// 1. Enterprise managed skills (highest precedence, matching T3 Code ClaudeSkills.ts).
	for _, mDir := range claudeManagedSkillsDirs() {
		roots = append(roots, rootSpec{dir: filepath.Join(mDir, ".claude", "skills"), scope: "managed"})
	}
	// 2. User skills & commands (<configDir>/skills, <configDir>/commands).
	if configDir != "" {
		roots = append(roots,
			rootSpec{dir: filepath.Join(configDir, "skills"), scope: "user"},
			rootSpec{dir: filepath.Join(configDir, "commands"), scope: "user"},
		)
	}
	// 3. Project skills & commands (<cwd>/.claude/skills, <cwd>/.claude/commands).
	if cwd != "" {
		roots = append(roots,
			rootSpec{dir: filepath.Join(cwd, ".claude", "skills"), scope: "project"},
			rootSpec{dir: filepath.Join(cwd, ".claude", "commands"), scope: "project"},
		)
	}
	// 4. --add-dir directories from launch args (variadic).
	addDirs, pluginDirs := parseClaudeSkillLaunchDirs(opts.LaunchArgs, cwd)
	for _, ad := range addDirs {
		roots = append(roots, rootSpec{dir: filepath.Join(ad, ".claude", "skills"), scope: "project"})
	}
	// 5. Inline plugins from --plugin-dir and CLAUDE_CODE_PLUGIN_DIRS (matching #39896).
	inlineDirs := append([]string(nil), pluginDirs...)
	inlineDirs = append(inlineDirs, parseClaudeEnvPluginDirs(settings.env, opts.Env)...)
	for _, rawDir := range inlineDirs {
		for _, pDir := range expandInlinePluginDirectory(rawDir) {
			ns, skillRoots, defEnabled := readPluginManifestSkillRoots(pDir)
			if ns == "" || len(skillRoots) == 0 {
				continue
			}
			if !isClaudePluginEnabled(ns+"@inline", ns, defEnabled, settings.enabledPlugins) {
				continue
			}
			claimedPluginNS[strings.ToLower(ns)] = true
			for _, sr := range skillRoots {
				roots = append(roots, rootSpec{dir: sr, scope: "plugin", namespace: ns, isPlugin: true})
			}
		}
	}
	// 6. Installed plugins (`installed_plugins.json`, requiring explicit enabledPlugins opt-in).
	for _, pr := range discoverInstalledPluginSkillRoots(configDir, cwd, settings, opts.Env) {
		claimedPluginNS[strings.ToLower(pr.namespace)] = true
		roots = append(roots, rootSpec{dir: pr.dir, scope: "plugin", namespace: pr.namespace, isPlugin: true})
	}
	// 7. Synced claude.ai plugins (`plugins/synced/`, honoring account bucket, ~gN generation, and claimed namespaces).
	if !settings.syncClaudeAiPluginsDisabled {
		for _, pr := range discoverSyncedPluginSkillRoots(configDir, settings, claimedPluginNS) {
			roots = append(roots, rootSpec{dir: pr.dir, scope: "plugin", namespace: pr.namespace, isPlugin: true})
		}
	}

	seen := make(map[string]bool)
	var out []SkillMeta

	addSkill := func(filePath, defaultName string, r rootSpec, singleSkill bool) {
		raw, err := os.ReadFile(filePath)
		if err != nil {
			return
		}
		fm := parseClaudeSkillFrontmatter(string(raw))
		if fm.malformed {
			return
		}
		// Match T3 Code ClaudeSkills.ts naming precedence:
		// - singleSkill root (`<plugin>/SKILL.md`): frontmatter.name takes precedence over folder basename.
		// - non-plugin skills & folder plugin skills (`skills/<folder>/SKILL.md`): folder/file name takes precedence over frontmatter.name.
		var baseName string
		if singleSkill {
			baseName = firstNonEmptyString(strings.TrimSpace(fm.name), strings.TrimSpace(defaultName))
		} else {
			baseName = firstNonEmptyString(strings.TrimSpace(defaultName), strings.TrimSpace(fm.name))
		}
		if baseName == "" {
			return
		}
		name := baseName
		if r.namespace != "" {
			// Strip duplicate `${ns}:` prefix if already present in baseName.
			if strings.HasPrefix(strings.ToLower(baseName), strings.ToLower(r.namespace)+":") {
				baseName = baseName[len(r.namespace)+1:]
			}
			name = r.namespace + ":" + baseName
		}
		name = sanitizeClaudeSkillMentionName(name)
		if name == "" || !claudeSkillMentionNameRE.MatchString(name) {
			return
		}

		key := strings.ToLower(name)
		if seen[key] {
			return
		}
		// Mark seen BEFORE checking `user-invocable: false` or `skillOverrides == "off"` so higher-precedence
		// definitions always shadow lower-precedence ones (matching T3 Code ClaudeSkills.ts).
		seen[key] = true

		if fm.userInvocableFalse {
			return
		}

		// Apply settings.json skillOverrides ONLY to non-plugin skills (`off` | `user-invocable-only` | `on` | `name-only`).
		userInvOnly := fm.userInvocationOnly
		if !r.isPlugin {
			if ov, ok := settings.skillOverrides[name]; ok {
				switch strings.ToLower(strings.TrimSpace(ov)) {
				case "off":
					return
				case "user-invocable-only":
					userInvOnly = true
				}
			} else if ov, ok := settings.skillOverrides[key]; ok {
				switch strings.ToLower(strings.TrimSpace(ov)) {
				case "off":
					return
				case "user-invocable-only":
					userInvOnly = true
				}
			}
		}

		desc := strings.TrimSpace(fm.description)
		shortDesc := truncateUTF8Runes(desc, 120)
		userInv := true
		out = append(out, SkillMeta{
			Name:               name,
			Description:        desc,
			ShortDescription:   shortDesc,
			Path:               filePath,
			Scope:              r.scope,
			Enabled:            true,
			UserInvocationOnly: userInvOnly,
			UserInvocable:      &userInv,
		})
	}

	for _, r := range roots {
		// Plugin skill root can itself contain a single SKILL.md.
		if r.isPlugin {
			rootSkill := filepath.Join(r.dir, "SKILL.md")
			if info, stErr := os.Stat(rootSkill); stErr == nil && !info.IsDir() {
				addSkill(rootSkill, filepath.Base(r.dir), r, true)
			}
		}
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
					addSkill(skillFile, entryName, r, false)
				}
				continue
			}
			if !r.isPlugin && strings.HasSuffix(strings.ToLower(entryName), ".md") {
				base := strings.TrimSuffix(entryName, filepath.Ext(entryName))
				addSkill(full, base, r, false)
			}
		}
	}

	sort.Slice(out, func(i, j int) bool {
		if out[i].Scope != out[j].Scope {
			return skillScopeOrder(out[i].Scope) < skillScopeOrder(out[j].Scope)
		}
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	return out
}

func sanitizeClaudeSkillMentionName(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if claudeSkillMentionNameRE.MatchString(s) {
		return s
	}
	s = claudeSkillSanitizeRE.ReplaceAllString(s, "-")
	s = strings.Trim(s, "-_:")
	return s
}

func skillScopeOrder(scope string) int {
	switch scope {
	case "project":
		return 0
	case "user":
		return 1
	case "managed":
		return 2
	case "plugin":
		return 3
	default:
		return 4
	}
}

func claudeManagedSkillsDirs() []string {
	switch runtime.GOOS {
	case "darwin":
		return []string{"/Library/Application Support/ClaudeCode"}
	case "windows":
		var dirs []string
		pd := os.Getenv("PROGRAMDATA")
		if pd == "" {
			pd = `C:\ProgramData`
		}
		dirs = append(dirs, filepath.Join(pd, "ClaudeCode"))
		pf := os.Getenv("PROGRAMFILES")
		if pf == "" {
			pf = `C:\Program Files`
		}
		pfDir := filepath.Join(pf, "ClaudeCode")
		if !strings.EqualFold(pfDir, dirs[0]) {
			dirs = append(dirs, pfDir)
		}
		return dirs
	default:
		return []string{"/etc/claude-code"}
	}
}

func claudeManagedSkillsDir() string {
	dirs := claudeManagedSkillsDirs()
	if len(dirs) > 0 {
		return dirs[0]
	}
	return ""
}

type claudeSkillSettings struct {
	skillOverrides              map[string]string
	enabledPlugins              map[string]bool
	env                         map[string]string
	syncClaudeAiPluginsDisabled bool
}

func isValidClaudeSkillOverride(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "on", "name-only", "user-invocable-only", "off":
		return true
	default:
		return false
	}
}

func readClaudeSkillSettings(configDir, cwd string) claudeSkillSettings {
	res := claudeSkillSettings{
		skillOverrides: make(map[string]string),
		enabledPlugins: make(map[string]bool),
		env:            make(map[string]string),
	}
	type settingFile struct {
		path      string
		trustEnv  bool // only user + managed settings may supply `env` (never untrusted project `.claude/settings.json`)
	}
	var files []settingFile
	seen := make(map[string]bool)
	add := func(p string, trustEnv bool) {
		c := filepath.Clean(p)
		if c == "" || seen[c] {
			return
		}
		seen[c] = true
		files = append(files, settingFile{path: c, trustEnv: trustEnv})
	}
	if configDir != "" {
		add(filepath.Join(configDir, "settings.json"), true)
	}
	if cwd != "" {
		add(filepath.Join(cwd, ".claude", "settings.json"), false)
		add(filepath.Join(cwd, ".claude", "settings.local.json"), false)
		if mainRoot := claudeMainCheckoutRoot(cwd); mainRoot != "" && filepath.Clean(mainRoot) != filepath.Clean(cwd) {
			add(filepath.Join(mainRoot, ".claude", "settings.local.json"), false)
		}
	}
	for _, mDir := range claudeManagedSkillsDirs() {
		add(filepath.Join(mDir, "managed-settings.json"), true)
		if dropIns, err := os.ReadDir(filepath.Join(mDir, "managed-settings.d")); err == nil {
			var names []string
			for _, e := range dropIns {
				n := e.Name()
				if !e.IsDir() && strings.HasSuffix(n, ".json") && !strings.HasPrefix(n, ".") {
					names = append(names, n)
				}
			}
			sort.Strings(names)
			for _, n := range names {
				add(filepath.Join(mDir, "managed-settings.d", n), true)
			}
		}
	}

	for _, sf := range files {
		raw, err := os.ReadFile(sf.path)
		if err != nil {
			continue
		}
		var doc struct {
			SkillOverrides      map[string]any `json:"skillOverrides"`
			EnabledPlugins      map[string]any `json:"enabledPlugins"`
			SyncClaudeAiPlugins *bool          `json:"syncClaudeAiPlugins"`
			Env                 map[string]any `json:"env"`
		}
		if unmarshalLenientJSON(raw, &doc) != nil {
			continue
		}
		// Validate all values in this file's skillOverrides before applying any.
		if len(doc.SkillOverrides) > 0 {
			valid := true
			parsed := make(map[string]string, len(doc.SkillOverrides))
			for k, rv := range doc.SkillOverrides {
				sv, ok := rv.(string)
				if !ok || !isValidClaudeSkillOverride(sv) {
					valid = false
					break
				}
				parsed[k] = sv
			}
			if valid {
				for k, v := range parsed {
					res.skillOverrides[k] = v
				}
			}
		}
		// EnabledPlugins may contain non-boolean extended config objects; honor booleans only.
		for k, rv := range doc.EnabledPlugins {
			if b, ok := rv.(bool); ok {
				res.enabledPlugins[k] = b
			}
		}
		if doc.SyncClaudeAiPlugins != nil {
			res.syncClaudeAiPluginsDisabled = !*doc.SyncClaudeAiPlugins
		}
		if sf.trustEnv {
			for k, rv := range doc.Env {
				if s, ok := rv.(string); ok {
					res.env[k] = s
				}
			}
		}
	}
	return res
}

func parseClaudeSkillLaunchDirs(launchArgs, cwd string) (addDirs []string, pluginDirs []string) {
	tokens := splitSimpleShellArgs(strings.TrimSpace(launchArgs))
	home, _ := os.UserHomeDir()
	resolveAddDir := func(v string) {
		p := strings.TrimSpace(v)
		if p == "" {
			return
		}
		if (strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`)) && home != "" {
			p = filepath.Join(home, p[2:])
		}
		if !filepath.IsAbs(p) && cwd != "" {
			p = filepath.Join(cwd, p)
		}
		addDirs = append(addDirs, filepath.Clean(p))
	}
	for i := 0; i < len(tokens); i++ {
		tok := tokens[i]
		if tok == "--" {
			break
		}
		flagName := tok
		inlineVal := ""
		hasInline := false
		if strings.HasPrefix(tok, "--") {
			if k, v, ok := strings.Cut(tok, "="); ok {
				flagName = k
				inlineVal = v
				hasInline = true
			}
		}
		nextVal := func() (string, bool) {
			if hasInline {
				return inlineVal, true
			}
			if i+1 < len(tokens) {
				i++
				return tokens[i], true
			}
			return "", false
		}
		switch flagName {
		case "--append-system-prompt", "--append-system-prompt-file", "--settings", "--thinking-display",
			"--model", "--fallback-model", "--effort", "--permission-mode", "--mcp-config",
			"--system-prompt", "--system-prompt-file", "--setting-sources", "--allowedTools", "--allowed-tools",
			"--disallowedTools", "--disallowed-tools", "--tools", "--agent", "--agents", "--betas",
			"--max-turns", "--max-budget-usd", "--session-id", "--resume", "--input-format", "--output-format":
			_, _ = nextVal()
		case "--add-dir":
			if hasInline {
				resolveAddDir(inlineVal)
			} else {
				// Variadic: consume all subsequent non-flag tokens until next flag or `--`.
				for i+1 < len(tokens) && tokens[i+1] != "--" && !strings.HasPrefix(tokens[i+1], "-") {
					i++
					resolveAddDir(tokens[i])
				}
			}
		case "--plugin-dir":
			// Match Claude CLI & T3 Code #39896: do NOT expand ~ in --plugin-dir; resolve relative against cwd.
			if v, ok := nextVal(); ok && strings.TrimSpace(v) != "" {
				p := strings.TrimSpace(v)
				if !filepath.IsAbs(p) && cwd != "" {
					p = filepath.Join(cwd, p)
				}
				pluginDirs = append(pluginDirs, filepath.Clean(p))
			}
		default:
			// Unknown --flag followed by a non-flag argument: do not treat value as a flag, just advance normally.
		}
	}
	return addDirs, pluginDirs
}

func parseClaudeEnvPluginDirs(settingsEnv, instanceEnv map[string]string) []string {
	// Precedence: explicit instance Env > user/managed settings.json env > inherited process os.Getenv.
	raw := ""
	if v, ok := instanceEnv["CLAUDE_CODE_PLUGIN_DIRS"]; ok {
		raw = strings.TrimSpace(v)
	} else if v, ok := settingsEnv["CLAUDE_CODE_PLUGIN_DIRS"]; ok {
		raw = strings.TrimSpace(v)
	} else {
		raw = strings.TrimSpace(os.Getenv("CLAUDE_CODE_PLUGIN_DIRS"))
	}
	if raw == "" {
		return nil
	}
	home, _ := os.UserHomeDir()
	var out []string
	for _, part := range filepath.SplitList(raw) {
		p := strings.TrimSpace(part)
		if p == "" {
			continue
		}
		if (strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`)) && home != "" {
			p = filepath.Join(home, p[2:])
		} else if p == "~" && home != "" {
			p = home
		}
		if !filepath.IsAbs(p) {
			continue
		}
		out = append(out, filepath.Clean(p))
	}
	return out
}

func expandInlinePluginDirectory(rawDir string) []string {
	info, err := os.Stat(rawDir)
	if err != nil || !info.IsDir() {
		return nil
	}
	manifest := filepath.Join(rawDir, ".claude-plugin", "plugin.json")
	if mInfo, mErr := os.Stat(manifest); mErr == nil && !mInfo.IsDir() {
		return []string{rawDir}
	}
	// Parent directory containing plugin subdirectories with `.claude-plugin/plugin.json`.
	entries, err := os.ReadDir(rawDir)
	if err != nil {
		return nil
	}
	var dirs []string
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		sub := filepath.Join(rawDir, e.Name())
		if mInfo, mErr := os.Stat(filepath.Join(sub, ".claude-plugin", "plugin.json")); mErr == nil && !mInfo.IsDir() {
			dirs = append(dirs, sub)
		}
	}
	if len(dirs) == 0 {
		// Fall back to treating rawDir itself as a plugin dir if it has skills/ or root SKILL.md.
		if sInfo, sErr := os.Stat(filepath.Join(rawDir, "skills")); sErr == nil && sInfo.IsDir() {
			return []string{rawDir}
		}
		if rInfo, rErr := os.Stat(filepath.Join(rawDir, "SKILL.md")); rErr == nil && !rInfo.IsDir() {
			return []string{rawDir}
		}
	}
	sort.Strings(dirs)
	return dirs
}

func isClaudeSkillPathInsideDir(child, parent string) bool {
	realParent, err1 := filepath.EvalSymlinks(parent)
	if err1 != nil {
		realParent = filepath.Clean(parent)
	}
	realChild, err2 := filepath.EvalSymlinks(child)
	if err2 != nil {
		realChild = filepath.Clean(child)
	}
	rel, err := filepath.Rel(realParent, realChild)
	if err != nil {
		return false
	}
	return rel == "." || (!strings.HasPrefix(rel, ".."+string(filepath.Separator)) && rel != "..")
}

func readPluginManifestSkillRoots(pluginDir string) (namespace string, skillRoots []string, defaultEnabled bool) {
	defaultEnabled = true
	manifestPath := filepath.Join(pluginDir, ".claude-plugin", "plugin.json")
	var manifest struct {
		Name           string          `json:"name"`
		Skills         json.RawMessage `json:"skills"`
		DefaultEnabled *bool           `json:"defaultEnabled"`
	}
	if raw, err := os.ReadFile(manifestPath); err == nil {
		if unmarshalLenientJSON(raw, &manifest) == nil {
			if manifest.DefaultEnabled != nil {
				defaultEnabled = *manifest.DefaultEnabled
			}
		}
	}
	namespace = strings.TrimSpace(manifest.Name)
	if namespace == "" {
		namespace = filepath.Base(pluginDir)
	}
	var relPaths []string
	if len(manifest.Skills) > 0 {
		var single string
		if json.Unmarshal(manifest.Skills, &single) == nil && strings.TrimSpace(single) != "" {
			relPaths = append(relPaths, strings.TrimSpace(single))
		} else {
			var list []string
			if json.Unmarshal(manifest.Skills, &list) == nil {
				for _, item := range list {
					if t := strings.TrimSpace(item); t != "" {
						relPaths = append(relPaths, t)
					}
				}
			}
		}
	}
	// Additive: always check default `skills/` directory in addition to explicit manifest.skills entries.
	relPaths = append(relPaths, "skills")

	seenRoots := make(map[string]bool)
	for _, rp := range relPaths {
		cand := rp
		if !filepath.IsAbs(cand) {
			cand = filepath.Join(pluginDir, rp)
		}
		cand = filepath.Clean(cand)
		// Symlink-escape guard matching T3 Code ClaudeSkills.ts.
		if !isClaudeSkillPathInsideDir(cand, pluginDir) {
			continue
		}
		if seenRoots[cand] {
			continue
		}
		if info, err := os.Stat(cand); err == nil && info.IsDir() {
			seenRoots[cand] = true
			skillRoots = append(skillRoots, cand)
		}
	}
	// Fallback: plugin root itself contains a root SKILL.md.
	if len(skillRoots) == 0 {
		if info, err := os.Stat(filepath.Join(pluginDir, "SKILL.md")); err == nil && !info.IsDir() {
			skillRoots = append(skillRoots, filepath.Clean(pluginDir))
		}
	}
	return namespace, skillRoots, defaultEnabled
}

func isClaudePluginEnabled(qualifiedKey, bareName string, defaultEnabled bool, enabledMap map[string]bool) bool {
	if v, ok := enabledMap[qualifiedKey]; ok {
		return v
	}
	if v, ok := enabledMap[bareName]; ok {
		return v
	}
	return defaultEnabled
}

type pluginSkillRoot struct {
	dir       string
	namespace string
}

func discoverInstalledPluginSkillRoots(configDir, cwd string, settings claudeSkillSettings, instanceEnv map[string]string) []pluginSkillRoot {
	cacheDir := strings.TrimSpace(instanceEnv["CLAUDE_CODE_PLUGIN_CACHE_DIR"])
	if cacheDir == "" {
		cacheDir = strings.TrimSpace(settings.env["CLAUDE_CODE_PLUGIN_CACHE_DIR"])
	}
	if cacheDir == "" {
		cacheDir = strings.TrimSpace(os.Getenv("CLAUDE_CODE_PLUGIN_CACHE_DIR"))
	}
	if cacheDir == "" && configDir != "" {
		cacheDir = filepath.Join(configDir, "plugins")
	}
	if cacheDir == "" {
		return nil
	}
	raw, err := os.ReadFile(filepath.Join(cacheDir, "installed_plugins.json"))
	if err != nil {
		return nil
	}
	var doc struct {
		Plugins map[string][]struct {
			Scope       string `json:"scope"`
			InstallPath string `json:"installPath"`
			ProjectPath string `json:"projectPath"`
		} `json:"plugins"`
	}
	if unmarshalLenientJSON(raw, &doc) != nil || len(doc.Plugins) == 0 {
		return nil
	}

	cwdRoot := claudeMainCheckoutRoot(cwd)
	keys := make([]string, 0, len(doc.Plugins))
	for k := range doc.Plugins {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var out []pluginSkillRoot
	for _, pluginKey := range keys {
		installs := doc.Plugins[pluginKey]
		for _, inst := range installs {
			scope := strings.ToLower(strings.TrimSpace(inst.Scope))
			if scope == "project" || scope == "local" {
				if cwd == "" {
					continue
				}
				pp := filepath.Clean(strings.TrimSpace(inst.ProjectPath))
				if pp == "" {
					continue
				}
				ppRoot := claudeMainCheckoutRoot(pp)
				match := filepath.Clean(cwd) == pp || (cwdRoot != "" && ppRoot != "" && cwdRoot == ppRoot)
				if !match {
					continue
				}
			}
			installPath := strings.TrimSpace(inst.InstallPath)
			if installPath == "" {
				continue
			}
			ns, roots, _ := readPluginManifestSkillRoots(installPath)
			if ns == "" || len(roots) == 0 {
				continue
			}
			// Installed plugins require explicit `enabledPlugins[key] == true` opt-in (default false).
			if !isClaudePluginEnabled(pluginKey, ns, false, settings.enabledPlugins) {
				continue
			}
			for _, sr := range roots {
				out = append(out, pluginSkillRoot{dir: sr, namespace: ns})
			}
		}
	}
	return out
}

func readClaudeSyncedAccountHint(configDir string) (accountUUID, orgUUID string) {
	if configDir == "" {
		return "", ""
	}
	candidates := []string{filepath.Join(configDir, ".claude.json")}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		if filepath.Clean(configDir) == filepath.Clean(filepath.Join(home, ".claude")) {
			candidates = append(candidates, filepath.Join(home, ".claude.json"))
		}
	}
	for _, p := range candidates {
		raw, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		var doc struct {
			OAuthAccount *struct {
				AccountUUID      string `json:"accountUuid"`
				OrganizationUUID string `json:"organizationUuid"`
			} `json:"oauthAccount"`
		}
		if json.Unmarshal(raw, &doc) == nil && doc.OAuthAccount != nil {
			return strings.TrimSpace(doc.OAuthAccount.AccountUUID), strings.TrimSpace(doc.OAuthAccount.OrganizationUUID)
		}
	}
	return "", ""
}

func discoverSyncedPluginSkillRoots(configDir string, settings claudeSkillSettings, claimedNS map[string]bool) []pluginSkillRoot {
	if configDir == "" {
		return nil
	}
	syncedBase := filepath.Join(configDir, "plugins", "synced")
	entries, err := os.ReadDir(syncedBase)
	if err != nil {
		return nil
	}
	acctUUID, orgUUID := readClaudeSyncedAccountHint(configDir)

	// Group generation directories `<base>~g<N>` and keep only the highest generation per base bucket.
	type bucketCand struct {
		name string
		gen  int
	}
	bestByBase := make(map[string]bucketCand)
	var orderedBases []string
	for _, entry := range entries {
		if !entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		name := entry.Name()
		base := name
		gen := 0
		if m := claudeSyncedGenRE.FindStringSubmatch(name); len(m) == 3 {
			base = m[1]
			gen, _ = strconv.Atoi(m[2])
		}
		if prev, ok := bestByBase[base]; !ok {
			bestByBase[base] = bucketCand{name: name, gen: gen}
			orderedBases = append(orderedBases, base)
		} else if gen > prev.gen {
			bestByBase[base] = bucketCand{name: name, gen: gen}
		}
	}
	sort.Strings(orderedBases)

	// If an account/org hint is known and matches one or more buckets, restrict to matching buckets.
	hasAccountMatch := false
	if acctUUID != "" || orgUUID != "" {
		for _, base := range orderedBases {
			if (acctUUID != "" && strings.Contains(base, acctUUID)) || (orgUUID != "" && strings.Contains(base, orgUUID)) {
				hasAccountMatch = true
				break
			}
		}
	}

	var out []pluginSkillRoot
	for _, base := range orderedBases {
		if hasAccountMatch {
			if !((acctUUID != "" && strings.Contains(base, acctUUID)) || (orgUUID != "" && strings.Contains(base, orgUUID))) {
				continue
			}
		}
		bucketDir := filepath.Join(syncedBase, bestByBase[base].name)
		manifestRaw, mErr := os.ReadFile(filepath.Join(bucketDir, "manifest.json"))
		if mErr != nil {
			continue
		}
		var manifest struct {
			Plugins []struct {
				Name string `json:"name"`
				Path string `json:"path"`
				Dir  string `json:"dir"`
			} `json:"plugins"`
		}
		if unmarshalLenientJSON(manifestRaw, &manifest) != nil {
			continue
		}
		for _, p := range manifest.Plugins {
			rel := firstNonEmptyString(strings.TrimSpace(p.Path), strings.TrimSpace(p.Dir), strings.TrimSpace(p.Name))
			if rel == "" {
				continue
			}
			pDir := rel
			if !filepath.IsAbs(pDir) {
				pDir = filepath.Join(bucketDir, rel)
			}
			if !isClaudeSkillPathInsideDir(pDir, bucketDir) {
				continue
			}
			ns, roots, defEnabled := readPluginManifestSkillRoots(pDir)
			if ns == "" || len(roots) == 0 {
				continue
			}
			if claimedNS[strings.ToLower(ns)] {
				continue
			}
			if !isClaudePluginEnabled(ns+"@synced", ns, defEnabled, settings.enabledPlugins) {
				continue
			}
			claimedNS[strings.ToLower(ns)] = true
			for _, sr := range roots {
				out = append(out, pluginSkillRoot{dir: sr, namespace: ns})
			}
		}
	}
	return out
}

func splitSimpleShellArgs(raw string) []string {
	var out []string
	var cur strings.Builder
	inSingle, inDouble, escaped, hasTok := false, false, false, false
	for i := 0; i < len(raw); i++ {
		ch := raw[i]
		if escaped {
			cur.WriteByte(ch)
			escaped = false
			hasTok = true
			continue
		}
		if ch == '\\' && !inSingle {
			escaped = true
			hasTok = true
			continue
		}
		if ch == '\'' && !inDouble {
			inSingle = !inSingle
			hasTok = true
			continue
		}
		if ch == '"' && !inSingle {
			inDouble = !inDouble
			hasTok = true
			continue
		}
		if !inSingle && !inDouble && (ch == ' ' || ch == '\t' || ch == '\n' || ch == '\r') {
			if hasTok {
				out = append(out, cur.String())
				cur.Reset()
				hasTok = false
			}
			continue
		}
		cur.WriteByte(ch)
		hasTok = true
	}
	if hasTok {
		out = append(out, cur.String())
	}
	return out
}

type claudeFrontmatter struct {
	name               string
	description        string
	userInvocableFalse bool
	userInvocationOnly bool
	malformed          bool
}

// parseClaudeSkillFrontmatter parses YAML frontmatter supporting multiline block scalars (`|`, `>`),
// unquoted colons in values, inline `#` comments, quoted escape sequences, and YAML 1.1 booleans.
func parseClaudeSkillFrontmatter(content string) claudeFrontmatter {
	trimmed := strings.TrimPrefix(content, "\ufeff")
	var rest string
	switch {
	case strings.HasPrefix(trimmed, "---\n"):
		rest = trimmed[4:]
	case strings.HasPrefix(trimmed, "---\r\n"):
		rest = trimmed[5:]
	default:
		return claudeFrontmatter{}
	}
	lines := strings.Split(strings.ReplaceAll(rest, "\r\n", "\n"), "\n")
	endIdx := -1
	for i, l := range lines {
		if strings.TrimSpace(l) == "---" || strings.TrimSpace(l) == "..." {
			endIdx = i
			break
		}
	}
	if endIdx < 0 {
		return claudeFrontmatter{malformed: true}
	}
	blockLines := lines[:endIdx]
	var fm claudeFrontmatter
	for i := 0; i < len(blockLines); i++ {
		rawLine := blockLines[i]
		trimmedLine := strings.TrimSpace(rawLine)
		if trimmedLine == "" || strings.HasPrefix(trimmedLine, "#") {
			continue
		}
		// Skip indented continuation lines belonging to an unrecognized key.
		if rawLine[0] == ' ' || rawLine[0] == '\t' {
			continue
		}
		k, v, ok := strings.Cut(rawLine, ":")
		if !ok {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(k))
		val := strings.TrimSpace(v)
		// Support YAML multiline block scalars (`|`, `|-`, `>`, `>-`).
		if val == "|" || val == "|-" || val == "|+" || val == ">" || val == ">-" || val == ">+" {
			folded := strings.HasPrefix(val, ">")
			var parts []string
			for i+1 < len(blockLines) {
				next := blockLines[i+1]
				if len(next) > 0 && (next[0] == ' ' || next[0] == '\t') {
					parts = append(parts, strings.TrimSpace(next))
					i++
				} else if strings.TrimSpace(next) == "" {
					parts = append(parts, "")
					i++
				} else {
					break
				}
			}
			if folded {
				val = strings.TrimSpace(strings.Join(parts, " "))
			} else {
				val = strings.TrimSpace(strings.Join(parts, "\n"))
			}
		} else {
			val = unquoteYAMLVal(val)
		}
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

func unquoteYAMLVal(v string) string {
	s := strings.TrimSpace(v)
	if len(s) >= 2 && s[0] == '"' {
		// Find matching unescaped closing quote (ignore trailing inline comment after quote).
		var b strings.Builder
		for i := 1; i < len(s); i++ {
			if s[i] == '\\' && i+1 < len(s) {
				i++
				switch s[i] {
				case 'n':
					b.WriteByte('\n')
				case 'r':
					b.WriteByte('\r')
				case 't':
					b.WriteByte('\t')
				case '"':
					b.WriteByte('"')
				case '\\':
					b.WriteByte('\\')
				default:
					b.WriteByte('\\')
					b.WriteByte(s[i])
				}
				continue
			}
			if s[i] == '"' {
				return b.String()
			}
			b.WriteByte(s[i])
		}
		return b.String()
	}
	if len(s) >= 2 && s[0] == '\'' {
		var b strings.Builder
		for i := 1; i < len(s); i++ {
			if s[i] == '\'' {
				if i+1 < len(s) && s[i+1] == '\'' {
					b.WriteByte('\'')
					i++
					continue
				}
				return b.String()
			}
			b.WriteByte(s[i])
		}
		return b.String()
	}
	// Strip unquoted inline `#` comment (preceded by whitespace).
	for i := 1; i < len(s); i++ {
		if s[i] == '#' && (s[i-1] == ' ' || s[i-1] == '\t') {
			return strings.TrimSpace(s[:i])
		}
	}
	return s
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

func truncateUTF8Runes(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	if maxRunes <= 3 {
		return string(runes[:maxRunes])
	}
	return strings.TrimSpace(string(runes[:maxRunes-3])) + "..."
}

func claudeMainCheckoutRoot(cwd string) string {
	dir := strings.TrimSpace(cwd)
	if dir == "" {
		return ""
	}
	if abs, err := filepath.Abs(dir); err == nil {
		dir = abs
	}
	home, _ := os.UserHomeDir()
	homeClean := ""
	if home != "" {
		homeClean = filepath.Clean(home)
	}
	cur := filepath.Clean(dir)
	for {
		dotGit := filepath.Join(cur, ".git")
		info, err := os.Stat(dotGit)
		if err == nil {
			if info.IsDir() {
				if homeClean != "" && cur == homeClean {
					return ""
				}
				return cur
			}
			raw, rErr := os.ReadFile(dotGit)
			if rErr != nil {
				return ""
			}
			// Support multiline `.git` files by scanning lines for `gitdir:`.
			gitDir := ""
			for _, ln := range strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n") {
				trimmed := strings.TrimSpace(ln)
				const prefix = "gitdir:"
				if strings.HasPrefix(strings.ToLower(trimmed), prefix) {
					gitDir = strings.TrimSpace(trimmed[len(prefix):])
					break
				}
			}
			if gitDir == "" {
				return ""
			}
			if !filepath.IsAbs(gitDir) {
				gitDir = filepath.Clean(filepath.Join(cur, gitDir))
			}
			commonDir := gitDir
			if cdRaw, cErr := os.ReadFile(filepath.Join(gitDir, "commondir")); cErr == nil {
				cd := strings.TrimSpace(string(cdRaw))
				if cd != "" {
					if !filepath.IsAbs(cd) {
						commonDir = filepath.Clean(filepath.Join(gitDir, cd))
					} else {
						commonDir = filepath.Clean(cd)
					}
				}
			}
			if filepath.Base(commonDir) == ".git" {
				root := filepath.Dir(commonDir)
				if homeClean != "" && filepath.Clean(root) == homeClean {
					return ""
				}
				return root
			}
			return ""
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return ""
		}
		cur = parent
	}
}
