//go:build !ios && !android

package claude

import (
	"kong/internal/agentproto"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/kilingzhang/claude-sdk-go/settings"
	"kong/internal/agentsvc"
)

// SkillDiscoveryOptions configures full T3-Code-aligned Claude skill discovery across
// managed, user, project, --add-dir, --plugin-dir, CLAUDE_CODE_PLUGIN_DIRS, installed_plugins.json,
// synced plugins, and settings.json skillOverrides/enabledPlugins.
type SkillDiscoveryOptions struct {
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

type claudeSkillRootSpec struct {
	dir       string
	scope     string
	namespace string
	isPlugin  bool
}

// DiscoverSkills scans Claude Code's skill & command directories for configDir and cwd.
func DiscoverSkills(configDir, cwd string) []agentproto.SkillMeta {
	return DiscoverSkillsWithOptions(SkillDiscoveryOptions{
		ConfigDir: configDir,
		Cwd:       cwd,
	})
}

// DiscoverSkillsWithOptions performs full T3-Code-aligned skill discovery with precedence:
// Managed -> User -> Project -> --add-dir -> Inline plugins (--plugin-dir / CLAUDE_CODE_PLUGIN_DIRS) ->
// Installed plugins (installed_plugins.json) -> Synced plugins (plugins/synced).
func DiscoverSkillsWithOptions(opts SkillDiscoveryOptions) []agentproto.SkillMeta {
	configDir := strings.TrimSpace(opts.ConfigDir)
	cwd := strings.TrimSpace(opts.Cwd)
	skillCfg := readClaudeSkillSettings(configDir, cwd)

	var roots []claudeSkillRootSpec
	claimedPluginNS := make(map[string]bool)

	// 1. Enterprise managed skills (highest precedence, matching T3 Code ClaudeSkills.ts).
	for _, mDir := range settings.ManagedDirectories() {
		roots = append(roots, claudeSkillRootSpec{dir: filepath.Join(mDir, ".claude", "skills"), scope: "managed"})
	}
	// 2. User skills & commands (<configDir>/skills, <configDir>/commands).
	if configDir != "" {
		roots = append(roots,
			claudeSkillRootSpec{dir: filepath.Join(configDir, "skills"), scope: "user"},
			claudeSkillRootSpec{dir: filepath.Join(configDir, "commands"), scope: "user"},
		)
	}
	// 3. Project skills & commands (<cwd>/.claude/skills, <cwd>/.claude/commands).
	if cwd != "" {
		roots = append(roots,
			claudeSkillRootSpec{dir: filepath.Join(cwd, ".claude", "skills"), scope: "project"},
			claudeSkillRootSpec{dir: filepath.Join(cwd, ".claude", "commands"), scope: "project"},
		)
	}
	// 4. --add-dir directories from launch args (variadic).
	addDirs, pluginDirs := parseClaudeSkillLaunchDirs(opts.LaunchArgs, cwd)
	for _, ad := range addDirs {
		roots = append(roots, claudeSkillRootSpec{dir: filepath.Join(ad, ".claude", "skills"), scope: "project"})
	}
	// 5. Inline plugins from --plugin-dir and CLAUDE_CODE_PLUGIN_DIRS (matching #39896).
	inlineDirs := append([]string(nil), pluginDirs...)
	inlineDirs = append(inlineDirs, parseClaudeEnvPluginDirs(skillCfg.env, opts.Env)...)
	for _, rawDir := range inlineDirs {
		for _, pDir := range expandInlinePluginDirectory(rawDir) {
			ns, skillRoots, defEnabled := readPluginManifestSkillRoots(pDir)
			if ns == "" || len(skillRoots) == 0 {
				continue
			}
			if !isClaudePluginEnabled(ns+"@inline", ns, defEnabled, skillCfg.enabledPlugins) {
				continue
			}
			claimedPluginNS[strings.ToLower(ns)] = true
			for _, sr := range skillRoots {
				roots = append(roots, claudeSkillRootSpec{dir: sr, scope: "plugin", namespace: ns, isPlugin: true})
			}
		}
	}
	// 6. Installed plugins (`installed_plugins.json`, requiring explicit enabledPlugins opt-in).
	for _, pr := range discoverInstalledPluginSkillRoots(configDir, cwd, skillCfg, opts.Env) {
		claimedPluginNS[strings.ToLower(pr.namespace)] = true
		roots = append(roots, claudeSkillRootSpec{dir: pr.dir, scope: "plugin", namespace: pr.namespace, isPlugin: true})
	}
	// 7. Synced claude.ai plugins (`plugins/synced/`, honoring account bucket, ~gN generation, and claimed namespaces).
	if !skillCfg.syncClaudeAiPluginsDisabled {
		for _, pr := range discoverSyncedPluginSkillRoots(configDir, skillCfg, claimedPluginNS) {
			roots = append(roots, claudeSkillRootSpec{dir: pr.dir, scope: "plugin", namespace: pr.namespace, isPlugin: true})
		}
	}

	seen := make(map[string]bool)
	var out []agentproto.SkillMeta
	for _, r := range roots {
		scanClaudeSkillRoot(r, func(filePath, defaultName string, r claudeSkillRootSpec, singleSkill bool) {
			if meta, ok := parseClaudeSkillEntry(filePath, defaultName, r, singleSkill, seen, skillCfg.skillOverrides); ok {
				out = append(out, meta)
			}
		})
	}

	sort.Slice(out, func(i, j int) bool {
		if out[i].Scope != out[j].Scope {
			return skillScopeOrder(out[i].Scope) < skillScopeOrder(out[j].Scope)
		}
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	return out
}

func listDriverSkillsForInstance(d *Driver, providerInstanceID, cwd string) []agentproto.SkillMeta {
	cfg := d.ClaudeConfigForInstance(providerInstanceID)
	cfgDir := d.ResolveClaudeConfigDirForInstance(providerInstanceID)
	base := DiscoverSkillsWithOptions(SkillDiscoveryOptions{
		ConfigDir:  cfgDir,
		Cwd:        cwd,
		LaunchArgs: cfg.LaunchArgs,
		Env:        cfg.Env,
	})
	var universalSkills, extSkills []agentproto.SkillMeta
	if d != nil && d.svc != nil {
		universalSkills = d.svc.ListUniversalAgentsSkills(cwd)
		extSkills = d.svc.ExtensionSkillsForCwd(cwd)
	}
	if len(universalSkills) == 0 && len(extSkills) == 0 {
		return base
	}
	seen := make(map[string]bool, len(base))
	for _, sk := range base {
		seen[strings.ToLower(sk.Name)] = true
	}
	for _, usk := range universalSkills {
		if !seen[strings.ToLower(usk.Name)] {
			seen[strings.ToLower(usk.Name)] = true
			base = append(base, usk)
		}
	}
	for _, esk := range extSkills {
		if !seen[strings.ToLower(esk.Name)] {
			seen[strings.ToLower(esk.Name)] = true
			base = append(base, esk)
		}
	}
	return base
}

func scanClaudeSkillRoot(r claudeSkillRootSpec, addSkill func(filePath, defaultName string, r claudeSkillRootSpec, singleSkill bool)) {
	// Plugin skill root can itself contain a single SKILL.md.
	if r.isPlugin {
		rootSkill := filepath.Join(r.dir, "SKILL.md")
		if info, stErr := os.Stat(rootSkill); stErr == nil && !info.IsDir() {
			addSkill(rootSkill, filepath.Base(r.dir), r, true)
		}
	}
	entries, err := os.ReadDir(r.dir)
	if err != nil {
		return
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

func parseClaudeSkillEntry(filePath, defaultName string, r claudeSkillRootSpec, singleSkill bool, seen map[string]bool, skillOverrides map[string]string) (agentproto.SkillMeta, bool) {
	raw, err := os.ReadFile(filePath)
	if err != nil {
		return agentproto.SkillMeta{}, false
	}
	fm := parseClaudeSkillFrontmatter(string(raw))
	if fm.malformed {
		return agentproto.SkillMeta{}, false
	}
	// Match T3 Code ClaudeSkills.ts naming precedence:
	// - singleSkill root (`<plugin>/SKILL.md`): frontmatter.name takes precedence over folder basename.
	// - non-plugin skills & folder plugin skills (`skills/<folder>/SKILL.md`): folder/file name takes precedence over frontmatter.name.
	var baseName string
	if singleSkill {
		baseName = agentsvc.FirstNonEmptyString(strings.TrimSpace(fm.name), strings.TrimSpace(defaultName))
	} else {
		baseName = agentsvc.FirstNonEmptyString(strings.TrimSpace(defaultName), strings.TrimSpace(fm.name))
	}
	if baseName == "" {
		return agentproto.SkillMeta{}, false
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
		return agentproto.SkillMeta{}, false
	}

	key := strings.ToLower(name)
	if seen[key] {
		return agentproto.SkillMeta{}, false
	}
	// Mark seen BEFORE checking `user-invocable: false` or `skillOverrides == "off"` so higher-precedence
	// definitions always shadow lower-precedence ones (matching T3 Code ClaudeSkills.ts).
	seen[key] = true

	if fm.userInvocableFalse {
		return agentproto.SkillMeta{}, false
	}

	// Apply settings.json skillOverrides ONLY to non-plugin skills (`off` | `user-invocable-only` | `on` | `name-only`).
	userInvOnly := fm.userInvocationOnly
	if !r.isPlugin {
		if ov, ok := skillOverrides[name]; ok {
			switch strings.ToLower(strings.TrimSpace(ov)) {
			case "off":
				return agentproto.SkillMeta{}, false
			case "user-invocable-only":
				userInvOnly = true
			}
		} else if ov, ok := skillOverrides[key]; ok {
			switch strings.ToLower(strings.TrimSpace(ov)) {
			case "off":
				return agentproto.SkillMeta{}, false
			case "user-invocable-only":
				userInvOnly = true
			}
		}
	}

	desc := strings.TrimSpace(fm.description)
	shortDesc := agentsvc.TruncateUTF8Runes(desc, 120)
	userInv := true
	return agentproto.SkillMeta{
		Name:               name,
		Description:        desc,
		ShortDescription:   shortDesc,
		Path:               filePath,
		Scope:              r.scope,
		Enabled:            true,
		UserInvocationOnly: userInvOnly,
		UserInvocable:      &userInv,
	}, true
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
		path     string
		trustEnv bool // only user + managed settings may supply `env` (never untrusted project `.claude/settings.json`)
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
		if mainRoot := settings.MainCheckoutRoot(cwd); mainRoot != "" && filepath.Clean(mainRoot) != filepath.Clean(cwd) {
			add(filepath.Join(mainRoot, ".claude", "settings.local.json"), false)
		}
	}
	for _, mDir := range settings.ManagedDirectories() {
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
		if settings.UnmarshalLenientJSON(raw, &doc) != nil {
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
