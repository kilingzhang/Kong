//go:build !ios && !android

package agentsvc

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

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
	return readPluginManifestSkillRootsWithEntry(pluginDir, "", nil)
}

func parseJSONStringOrSlice(raw json.RawMessage) []string {
	if len(raw) == 0 {
		return nil
	}
	var single string
	if json.Unmarshal(raw, &single) == nil {
		if t := strings.TrimSpace(single); t != "" {
			return []string{t}
		}
		return nil
	}
	var list []string
	if json.Unmarshal(raw, &list) == nil {
		out := make([]string, 0, len(list))
		for _, item := range list {
			if t := strings.TrimSpace(item); t != "" {
				out = append(out, t)
			}
		}
		return out
	}
	return nil
}

func containedPluginSkillDirectories(pluginDir string, relPaths []string) []string {
	seenRoots := make(map[string]bool)
	var skillRoots []string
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
	return skillRoots
}

func readPluginManifestSkillRootsWithEntry(pluginDir, fallbackNamespace string, entrySkills []string) (namespace string, skillRoots []string, defaultEnabled bool) {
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
		namespace = strings.TrimSpace(fallbackNamespace)
	}
	if namespace == "" {
		namespace = filepath.Base(pluginDir)
	}
	defaultDirectory := filepath.Join(pluginDir, "skills")
	// A root-sourced marketplace entry's skills list replaces the plugin's skills; `.`/`./` means skills/ (#42743).
	if len(entrySkills) > 0 {
		cleanInstall := filepath.Clean(pluginDir)
		entryDirs := containedPluginSkillDirectories(pluginDir, entrySkills)
		if len(entryDirs) > 0 {
			out := make([]string, 0, len(entryDirs))
			for _, d := range entryDirs {
				if filepath.Clean(d) == cleanInstall {
					out = append(out, defaultDirectory)
				} else {
					out = append(out, d)
				}
			}
			return namespace, out, defaultEnabled
		}
	}

	relPaths := parseJSONStringOrSlice(manifest.Skills)
	// Additive: always check default `skills/` directory in addition to explicit manifest.skills entries.
	relPaths = append(relPaths, "skills")
	skillRoots = containedPluginSkillDirectories(pluginDir, relPaths)
	// Fallback: plugin root itself contains a root SKILL.md.
	if len(skillRoots) == 0 {
		if info, err := os.Stat(filepath.Join(pluginDir, "SKILL.md")); err == nil && !info.IsDir() {
			skillRoots = append(skillRoots, filepath.Clean(pluginDir))
		}
	}
	return namespace, skillRoots, defaultEnabled
}

type claudeMarketplaceEntryMeta struct {
	Name   string          `json:"name"`
	Source json.RawMessage `json:"source"`
	Skills json.RawMessage `json:"skills"`
}

func isRootMarketplaceEntrySource(raw json.RawMessage) bool {
	if len(raw) == 0 {
		return false
	}
	var src string
	if json.Unmarshal(raw, &src) != nil {
		return false
	}
	for _, seg := range strings.FieldsFunc(src, func(r rune) bool { return r == '/' || r == '\\' }) {
		if seg != "." {
			return false
		}
	}
	return true
}

func readKnownMarketplaceEntriesMap(cacheDir string) map[string][]claudeMarketplaceEntryMeta {
	raw, err := os.ReadFile(filepath.Join(cacheDir, "known_marketplaces.json"))
	if err != nil {
		return nil
	}
	var known map[string]struct {
		InstallLocation string `json:"installLocation"`
	}
	if unmarshalLenientJSON(raw, &known) != nil || len(known) == 0 {
		return nil
	}
	out := make(map[string][]claudeMarketplaceEntryMeta, len(known))
	for mkt, info := range known {
		loc := strings.TrimSpace(info.InstallLocation)
		if loc == "" {
			continue
		}
		mRaw, mErr := os.ReadFile(filepath.Join(loc, ".claude-plugin", "marketplace.json"))
		if mErr != nil {
			continue
		}
		var doc struct {
			Plugins []claudeMarketplaceEntryMeta `json:"plugins"`
		}
		if unmarshalLenientJSON(mRaw, &doc) == nil {
			out[mkt] = doc.Plugins
		}
	}
	return out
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
	mktEntries := readKnownMarketplaceEntriesMap(cacheDir)
	keys := make([]string, 0, len(doc.Plugins))
	for k := range doc.Plugins {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var out []pluginSkillRoot
	for _, pluginKey := range keys {
		installs := doc.Plugins[pluginKey]
		sep := strings.LastIndex(pluginKey, "@")
		barePluginKey := pluginKey
		var entrySkills []string
		if sep > 0 {
			barePluginKey = pluginKey[:sep]
			mktName := pluginKey[sep+1:]
			for _, cand := range mktEntries[mktName] {
				if cand.Name == barePluginKey && isRootMarketplaceEntrySource(cand.Source) {
					entrySkills = parseJSONStringOrSlice(cand.Skills)
					break
				}
			}
		}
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
			ns, roots, _ := readPluginManifestSkillRootsWithEntry(installPath, barePluginKey, entrySkills)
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
	return ClaudeMainCheckoutRoot(cwd)
}
