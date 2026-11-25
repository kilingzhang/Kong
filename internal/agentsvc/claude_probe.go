//go:build !ios && !android

package agentsvc

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"math"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"kong/internal/usagesvc"
)

const (
	claudeProbeTimeout = 25 * time.Second
	claudeProbeTTL     = 5 * time.Minute
)

var claudeEffortRank = map[string]int{
	"low":    1,
	"medium": 2,
	"high":   3,
	"xhigh":  4,
	"max":    5,
}

func claudeEffortDisplayLabel(lvl string) string {
	switch strings.ToLower(strings.TrimSpace(lvl)) {
	case "low":
		return "Low"
	case "medium":
		return "Medium"
	case "high":
		return "High"
	case "xhigh":
		return "Extra High"
	case "max":
		return "Max"
	case "ultrathink":
		return "Ultrathink"
	case "ultracode":
		return "Ultracode"
	default:
		if lvl == "" {
			return ""
		}
		return strings.ToUpper(lvl[:1]) + lvl[1:]
	}
}

// stripJSONC strips UTF-8 BOM, // comments, /* */ comments, and trailing commas before } or ].
func stripJSONC(raw []byte) []byte {
	raw = bytes.TrimPrefix(raw, []byte{0xef, 0xbb, 0xbf})
	noComments := make([]byte, 0, len(raw))
	inString := false
	escaped := false
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if inString {
			noComments = append(noComments, c)
			if escaped {
				escaped = false
			} else if c == '\\' {
				escaped = true
			} else if c == '"' {
				inString = false
			}
			continue
		}
		if c == '"' {
			inString = true
			noComments = append(noComments, c)
			continue
		}
		if c == '/' && i+1 < len(raw) {
			if raw[i+1] == '/' {
				i += 2
				for i < len(raw) && raw[i] != '\n' {
					i++
				}
				if i < len(raw) {
					noComments = append(noComments, '\n')
				}
				continue
			}
			if raw[i+1] == '*' {
				i += 2
				for i+1 < len(raw) && !(raw[i] == '*' && raw[i+1] == '/') {
					i++
				}
				i++
				continue
			}
		}
		noComments = append(noComments, c)
	}
	out := make([]byte, 0, len(noComments))
	inString = false
	escaped = false
	for i := 0; i < len(noComments); i++ {
		c := noComments[i]
		if inString {
			out = append(out, c)
			if escaped {
				escaped = false
			} else if c == '\\' {
				escaped = true
			} else if c == '"' {
				inString = false
			}
			continue
		}
		if c == '"' {
			inString = true
			out = append(out, c)
			continue
		}
		if c == ',' {
			j := i + 1
			for j < len(noComments) && (noComments[j] == ' ' || noComments[j] == '\t' || noComments[j] == '\r' || noComments[j] == '\n') {
				j++
			}
			if j < len(noComments) && (noComments[j] == '}' || noComments[j] == ']') {
				continue
			}
		}
		out = append(out, c)
	}
	return out
}

func unmarshalLenientJSON(raw []byte, v any) error {
	if err := json.Unmarshal(raw, v); err == nil {
		return nil
	}
	return json.Unmarshal(stripJSONC(raw), v)
}

func claudeManagedSettingsDir() string {
	switch runtime.GOOS {
	case "darwin":
		return "/Library/Application Support/ClaudeCode"
	case "windows":
		pf := os.Getenv("PROGRAMFILES")
		if pf == "" {
			pf = `C:\Program Files`
		}
		return filepath.Join(pf, "ClaudeCode")
	default:
		return "/etc/claude-code"
	}
}

func claudeHasManagedMCPConfig() bool {
	p := filepath.Join(claudeManagedSettingsDir(), "managed-mcp.json")
	info, err := os.Stat(p)
	return err == nil && !info.IsDir()
}

var claudeProbeStripVars = map[string]bool{
	"CLAUDECODE":                      true,
	"CLAUDE_CODE_SESSION_ID":          true,
	"CLAUDE_CODE_HOST_SESSION_ID":     true,
	"CLAUDE_CODE_CHILD_SESSION":       true,
	"CLAUDE_CODE_SESSION_ATTENDED":    true,
	"CLAUDE_CODE_MESSAGING_SOCKET":    true,
	"CLAUDE_CODE_MESSAGING_TOKEN":     true,
	"CLAUDE_CODE_EXECPATH":            true,
	"CLAUDE_CODE_DESKTOP_APP_VERSION": true,
	"CLAUDE_EFFORT":                   true,
	"CLAUDE_PID":                      true,
	"CLAUDE_AGENT_SDK_VERSION":        true,
	"CLAUDE_CODE_MODEL_CATALOG":       true,
	"ELECTRON_RUN_AS_NODE":            true,
	"FORCE_CODE_TERMINAL":             true,
}

func isDefaultClaudeConfigDir(dir, home string) bool {
	trimmed := strings.TrimSpace(dir)
	if trimmed == "" {
		return true
	}
	if strings.TrimSpace(home) == "" {
		home, _ = os.UserHomeDir()
	}
	if strings.TrimSpace(home) == "" {
		return false
	}
	return filepath.Clean(trimmed) == filepath.Clean(filepath.Join(home, ".claude"))
}

// buildClaudeProbeEnv constructs a sanitized probe env from baseEnv without custom overrides.
func buildClaudeProbeEnv(baseEnv []string, configDir string) []string {
	return buildClaudeProbeEnvWithConfigured(baseEnv, nil, configDir, "")
}

// buildClaudeProbeEnvWithConfigured strips leaked host ANTHROPIC_* and Claude session vars,
// injects probe-isolation vars (including MISE_OFFLINE=1), honors settings.json CLAUDE_CODE_ENTRYPOINT,
// preserves HOME and default ~/.claude Keychain behavior, and overlays explicit configuredEnv
// (so user-configured ANTHROPIC_BASE_URL / ANTHROPIC_AUTH_TOKEN / ANTHROPIC_API_KEY / Vertex / Bedrock
// variables are never stripped!).
func buildClaudeProbeEnvWithConfigured(baseEnv []string, configuredEnv map[string]string, configDir, cwd string) []string {
	if baseEnv == nil {
		baseEnv = os.Environ()
	}
	isWin := runtime.GOOS == "windows"
	normKey := func(k string) string {
		if isWin {
			return strings.ToUpper(k)
		}
		return k
	}
	type kvEntry struct {
		key string
		val string
	}
	envMap := make(map[string]kvEntry, len(baseEnv)+len(configuredEnv)+8)
	setEnv := func(k, v string) {
		envMap[normKey(k)] = kvEntry{key: k, val: v}
	}
	delEnv := func(k string) {
		delete(envMap, normKey(k))
	}

	home := ""
	for _, kv := range baseEnv {
		k, v, ok := strings.Cut(kv, "=")
		if !ok || k == "" {
			continue
		}
		if claudeProbeStripVars[k] {
			continue
		}
		if strings.EqualFold(k, "HOME") {
			home = strings.TrimSpace(v)
		}
		if strings.HasPrefix(strings.ToUpper(k), "ANTHROPIC_") {
			continue
		}
		if strings.EqualFold(k, "CLAUDE_CONFIG_DIR") {
			continue
		}
		setEnv(k, v)
	}
	if home == "" {
		home, _ = os.UserHomeDir()
	}

	effCfgDir := strings.TrimSpace(configDir)
	if effCfgDir == "" && home != "" {
		effCfgDir = filepath.Join(home, ".claude")
	}
	entrypoint := "kong"
	if sEnv := readClaudeSettingsEnvMap(effCfgDir, cwd); len(sEnv) > 0 {
		if ep := strings.TrimSpace(sEnv["CLAUDE_CODE_ENTRYPOINT"]); ep != "" {
			entrypoint = ep
		}
	}
	setEnv("CLAUDE_CODE_ENTRYPOINT", entrypoint)
	setEnv("ENABLE_CLAUDEAI_MCP_SERVERS", "false")
	setEnv("CLAUDE_CODE_AUTO_CONNECT_IDE", "0")
	setEnv("CLAUDE_CODE_IDE_SKIP_AUTO_INSTALL", "1")
	setEnv("MISE_OFFLINE", "1")

	// Only export CLAUDE_CONFIG_DIR when targeting a non-default custom directory;
	// setting CLAUDE_CONFIG_DIR=~/.claude on macOS forces Claude Code to look up a
	// hash-suffixed Keychain service ("Claude Code-credentials-<sha256[:8]>") and miss
	// the default "Claude Code-credentials" login.
	if dir := strings.TrimSpace(configDir); dir != "" && !isDefaultClaudeConfigDir(dir, home) {
		setEnv("CLAUDE_CONFIG_DIR", dir)
	} else {
		delEnv("CLAUDE_CONFIG_DIR")
	}

	for k, v := range configuredEnv {
		ck := strings.TrimSpace(k)
		if ck == "" || strings.EqualFold(ck, "HOME") {
			continue
		}
		if (strings.HasPrefix(v, "~/") || strings.HasPrefix(v, `~\`)) && home != "" {
			v = filepath.Join(home, v[2:])
		} else if v == "~" && home != "" {
			v = home
		}
		setEnv(ck, v)
	}

	keys := make([]string, 0, len(envMap))
	for nk := range envMap {
		keys = append(keys, nk)
	}
	sort.Strings(keys)
	out := make([]string, 0, len(keys))
	for _, nk := range keys {
		e := envMap[nk]
		out = append(out, e.key+"="+e.val)
	}
	return out
}

func claudeSettingsPathsForProbe(configDir, cwd string) []string {
	var paths []string
	seen := make(map[string]bool)
	add := func(p string) {
		c := filepath.Clean(p)
		if c == "" || seen[c] {
			return
		}
		seen[c] = true
		paths = append(paths, c)
	}
	if dir := strings.TrimSpace(configDir); dir != "" {
		add(filepath.Join(dir, "settings.json"))
		add(filepath.Join(dir, "remote-settings.json"))
	}
	if c := strings.TrimSpace(cwd); c != "" {
		add(filepath.Join(c, ".claude", "settings.json"))
		add(filepath.Join(c, ".claude", "settings.local.json"))
		if mainRoot := claudeMainCheckoutRoot(c); mainRoot != "" && filepath.Clean(mainRoot) != filepath.Clean(c) {
			add(filepath.Join(mainRoot, ".claude", "settings.local.json"))
		}
	}
	mDir := claudeManagedSettingsDir()
	add(filepath.Join(mDir, "managed-settings.json"))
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
			add(filepath.Join(mDir, "managed-settings.d", n))
		}
	}
	return paths
}

func stringifyProbeScalar(v any) (string, bool) {
	switch tv := v.(type) {
	case string:
		return tv, true
	case bool:
		return strconv.FormatBool(tv), true
	case float64:
		return strconv.FormatFloat(tv, 'f', -1, 64), true
	case int:
		return strconv.Itoa(tv), true
	case int64:
		return strconv.FormatInt(tv, 10), true
	default:
		return "", false
	}
}

func readClaudeSettingsEnvMap(configDir, cwd string) map[string]string {
	out := make(map[string]string)
	for _, p := range claudeSettingsPathsForProbe(configDir, cwd) {
		raw, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		var doc struct {
			Env map[string]any `json:"env"`
		}
		if unmarshalLenientJSON(raw, &doc) != nil {
			continue
		}
		for k, rv := range doc.Env {
			ck := strings.TrimSpace(k)
			if ck == "" {
				continue
			}
			if s, ok := stringifyProbeScalar(rv); ok {
				out[ck] = s
			}
		}
	}
	return out
}

func readClaudeSettingsBaseURL(configDir, cwd string) string {
	env := readClaudeSettingsEnvMap(configDir, cwd)
	return strings.TrimSpace(env["ANTHROPIC_BASE_URL"])
}

func claudeModelSettingsFingerprint(configDir, cwd string) string {
	type snap struct {
		AvailableModels any               `json:"availableModels,omitempty"`
		ModelOverrides  any               `json:"modelOverrides,omitempty"`
		Env             map[string]string `json:"env,omitempty"`
	}
	s := snap{Env: make(map[string]string)}
	for _, p := range claudeSettingsPathsForProbe(configDir, cwd) {
		raw, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		var doc map[string]any
		if unmarshalLenientJSON(raw, &doc) != nil {
			continue
		}
		if v, ok := doc["availableModels"]; ok {
			s.AvailableModels = v
		}
		if v, ok := doc["modelOverrides"]; ok {
			s.ModelOverrides = v
		}
		if envObj, ok := doc["env"].(map[string]any); ok {
			for k, rv := range envObj {
				ku := strings.ToUpper(strings.TrimSpace(k))
				if strings.HasPrefix(ku, "ANTHROPIC_") ||
					strings.HasPrefix(ku, "CLAUDE_CODE_USE_") ||
					strings.HasPrefix(ku, "AWS_") ||
					strings.HasPrefix(ku, "CLOUD_ML_") ||
					strings.HasPrefix(ku, "VERTEX_") {
					if str, okS := stringifyProbeScalar(rv); okS {
						s.Env[ku] = str
					}
				}
			}
		}
	}
	raw, err := json.Marshal(s)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func customClaudeEndpointOrigin(rawURL string) string {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return ""
	}
	u, err := url.Parse(trimmed)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return ""
	}
	host := strings.ToLower(u.Hostname())
	if host == "api.anthropic.com" {
		return ""
	}
	return u.Scheme + "://" + u.Host
}

func readClaudeOrgIDFromConfig(configDir string) string {
	home, _ := os.UserHomeDir()
	cleanCfg := strings.TrimSpace(configDir)
	defaultDir := ""
	if home != "" {
		defaultDir = filepath.Clean(filepath.Join(home, ".claude"))
	}
	// Match T3 Code claudeResetCredits.ts:243-250: NEVER fall back to ~/.claude.json when a
	// custom CLAUDE_CONFIG_DIR is configured (prevents cross-account workspaceId leakage).
	var targetPath string
	if cleanCfg != "" && (defaultDir == "" || filepath.Clean(cleanCfg) != defaultDir) {
		targetPath = filepath.Join(cleanCfg, ".claude.json")
	} else if home != "" {
		targetPath = filepath.Join(home, ".claude.json")
	}
	if targetPath == "" {
		return ""
	}
	raw, err := os.ReadFile(targetPath)
	if err != nil {
		return ""
	}
	var doc struct {
		OAuthAccount *struct {
			OrganizationUUID string `json:"organizationUuid"`
		} `json:"oauthAccount"`
	}
	if json.Unmarshal(raw, &doc) == nil && doc.OAuthAccount != nil {
		return strings.TrimSpace(doc.OAuthAccount.OrganizationUUID)
	}
	return ""
}

func envLookup(env []string, key string) string {
	for i := len(env) - 1; i >= 0; i-- {
		if k, v, ok := strings.Cut(env[i], "="); ok && strings.EqualFold(k, key) {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func isTruthyEnvVal(v string) bool {
	s := strings.ToLower(strings.TrimSpace(v))
	return s != "" && s != "0" && s != "false"
}

func resolveClaudeProbeCwd(preferred string) string {
	if p := strings.TrimSpace(preferred); p != "" {
		if info, err := os.Stat(p); err == nil && info.IsDir() {
			return p
		}
	}
	tmp := os.TempDir()
	if info, err := os.Stat(tmp); err == nil && info.IsDir() {
		return tmp
	}
	return ""
}

// ProbeClaudeWorkspaceSnapshot runs a zero-token capability probe anchored at a specific project cwd
// to capture project-level `.claude/settings.json` model routes, effort caps, and settings fingerprint.
func ProbeClaudeWorkspaceSnapshot(
	ctx context.Context,
	binaryPath, configDir, cwd string,
	baseEnv []string,
	configuredEnv map[string]string,
) (ClaudeCapabilitiesProbe, error) {
	return probeClaudeCapabilitiesWithOptions(ctx, binaryPath, configDir, cwd, baseEnv, configuredEnv, nil)
}

// defaultProbeClaudeCapabilities performs a zero-token local Claude Code CLI initialization handshake
// (matching T3 Code ClaudeProvider.probeClaudeCapabilities): never sends a user prompt, disables hooks
// and MCP servers, and collects account info, dynamic models, slash commands, and effort caps.
func defaultProbeClaudeCapabilities(ctx context.Context, binaryPath, configDir string, baseEnv []string) (ClaudeCapabilitiesProbe, error) {
	return probeClaudeCapabilitiesWithOptions(ctx, binaryPath, configDir, "", baseEnv, nil, nil)
}

func probeClaudeCapabilitiesWithOptions(
	ctx context.Context,
	binaryPath, configDir, probeCwd string,
	baseEnv []string,
	configuredEnv map[string]string,
	pluginDirs []string,
) (ClaudeCapabilitiesProbe, error) {
	bin := strings.TrimSpace(binaryPath)
	if bin == "" {
		return ClaudeCapabilitiesProbe{}, errors.New("claude binary path is empty")
	}
	probeCtx, cancel := context.WithTimeout(ctx, claudeProbeTimeout)
	defer cancel()

	effCwd := resolveClaudeProbeCwd(probeCwd)
	args := []string{
		"--input-format", "stream-json",
		"--output-format", "stream-json",
		"--verbose",
		"--no-session-persistence",
		"--allowedTools", "",
		"--setting-sources", "user,project,local",
		"--settings", `{"disableAllHooks":true}`,
		"--mcp-config", `{"mcpServers":{}}`,
	}
	if !claudeHasManagedMCPConfig() {
		args = append(args, "--strict-mcp-config")
	}
	for _, pdir := range pluginDirs {
		if d := strings.TrimSpace(pdir); d != "" {
			args = append(args, "--plugin-dir", d)
		}
	}

	// Read user + managed settings env ONLY (never untrusted project `.claude/settings.json`).
	probeEnv := buildClaudeProbeEnvWithConfigured(baseEnv, configuredEnv, configDir, "")
	spawnCmd, spawnArgs, usedTrampoline := buildEnvChdirTrampoline(bin, args, effCwd)
	cmd := exec.CommandContext(probeCtx, spawnCmd, spawnArgs...)
	hideCmdWindow(cmd)
	if !usedTrampoline && effCwd != "" {
		cmd.Dir = effCwd
	}
	cmd.Env = probeEnv
	cmd.Stderr = io.Discard

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return ClaudeCapabilitiesProbe{}, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return ClaudeCapabilitiesProbe{}, err
	}
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		return ClaudeCapabilitiesProbe{}, err
	}

	settingsEnv := readClaudeSettingsEnvMap(configDir, "")
	effectiveBaseURL := strings.TrimSpace(configuredEnv["ANTHROPIC_BASE_URL"])
	if effectiveBaseURL == "" {
		effectiveBaseURL = strings.TrimSpace(settingsEnv["ANTHROPIC_BASE_URL"])
	}
	gatewayDiscEnabled := isTruthyEnvVal(firstNonEmptyString(
		configuredEnv["CLAUDE_CODE_ENABLE_GATEWAY_MODEL_DISCOVERY"],
		settingsEnv["CLAUDE_CODE_ENABLE_GATEWAY_MODEL_DISCOVERY"],
		envLookup(probeEnv, "CLAUDE_CODE_ENABLE_GATEWAY_MODEL_DISCOVERY"),
	))
	gatewayGrace := 3 * time.Second
	if rawMs := firstNonEmptyString(
		configuredEnv["CLAUDE_CODE_GATEWAY_MODEL_DISCOVERY_TIMEOUT_MS"],
		settingsEnv["CLAUDE_CODE_GATEWAY_MODEL_DISCOVERY_TIMEOUT_MS"],
		envLookup(probeEnv, "CLAUDE_CODE_GATEWAY_MODEL_DISCOVERY_TIMEOUT_MS"),
	); rawMs != "" {
		if ms, pErr := strconv.Atoi(rawMs); pErr == nil && ms > 0 {
			gatewayGrace = time.Duration(ms) * time.Millisecond
		}
	}

	cleanupProc := func(grace time.Duration) {
		if grace > 0 {
			go func() {
				time.Sleep(grace)
				_ = stdin.Close()
				if cmd.Process != nil {
					_ = cmd.Process.Kill()
				}
				_ = cmd.Wait()
			}()
			return
		}
		_ = stdin.Close()
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		_ = cmd.Wait()
	}

	initReq := `{"type":"control_request","request_id":"kong-probe-init","request":{"subtype":"initialize"}}` + "\n"
	if _, err := io.WriteString(stdin, initReq); err != nil {
		cleanupProc(0)
		return ClaudeCapabilitiesProbe{}, err
	}

	type ctlResp struct {
		Type     string `json:"type"`
		Response struct {
			Subtype   string          `json:"subtype"`
			RequestID string          `json:"request_id"`
			Response  json.RawMessage `json:"response"`
			Error     string          `json:"error"`
		} `json:"response"`
	}

	// Read stdout on a goroutine so a 4s sub-request deadline for get_settings/get_usage can stop
	// waiting WITHOUT killing the CLI process before gatewayGrace runs (matching T3 Code ClaudeProvider:553-612).
	respCh := make(chan ctlResp, 16)
	readDone := make(chan struct{})
	go func() {
		defer close(readDone)
		sc := bufio.NewScanner(stdout)
		sc.Buffer(make([]byte, 0, 64*1024), 8*1024*1024)
		for sc.Scan() {
			line := sc.Bytes()
			if len(line) == 0 || line[0] != '{' {
				continue
			}
			var msg ctlResp
			if json.Unmarshal(line, &msg) == nil && msg.Type == "control_response" {
				select {
				case respCh <- msg:
				case <-probeCtx.Done():
					return
				}
			}
		}
	}()

	var (
		out         ClaudeCapabilitiesProbe
		gotInit     bool
		gotSettings bool
		gotUsage    bool
		subTimer    *time.Timer
		subTimerCh  <-chan time.Time
	)
	defer func() {
		if subTimer != nil {
			subTimer.Stop()
		}
	}()

	for !(gotInit && gotSettings && gotUsage) {
		select {
		case msg := <-respCh:
			switch msg.Response.RequestID {
			case "kong-probe-init":
				if msg.Response.Subtype != "success" {
					errMsg := strings.TrimSpace(msg.Response.Error)
					if errMsg == "" {
						errMsg = "claude initialize probe failed"
					}
					cleanupProc(0)
					return ClaudeCapabilitiesProbe{}, errors.New(errMsg)
				}
				gotInit = true
				parseClaudeInitProbeResponse(msg.Response.Response, &out)
				settingsReq := `{"type":"control_request","request_id":"kong-probe-settings","request":{"subtype":"get_settings"}}` + "\n"
				if _, wErr := io.WriteString(stdin, settingsReq); wErr != nil {
					gotSettings = true
				}
				usageReq := `{"type":"control_request","request_id":"kong-probe-usage","request":{"subtype":"get_usage","skipBehaviors":true,"skip_behaviors":true}}` + "\n"
				if _, wErr := io.WriteString(stdin, usageReq); wErr != nil {
					gotUsage = true
				}
				subTimer = time.NewTimer(4 * time.Second)
				subTimerCh = subTimer.C

			case "kong-probe-settings":
				gotSettings = true
				if msg.Response.Subtype == "success" {
					parseClaudeSettingsProbeResponse(msg.Response.Response, &out)
				}

			case "kong-probe-usage":
				gotUsage = true
				if msg.Response.Subtype == "success" {
					parseClaudeUsageProbeResponse(msg.Response.Response, &out)
				} else {
					out.UnavailableReason = "probeFailed"
				}
			}
		case <-subTimerCh:
			if !gotUsage && out.UnavailableReason == "" {
				out.UnavailableReason = "probeFailed"
			}
			gotSettings = true
			gotUsage = true
		case <-readDone:
			goto doneLoop
		case <-probeCtx.Done():
			goto doneLoop
		}
	}
doneLoop:
	if !gotInit {
		cleanupProc(0)
		if probeCtx.Err() != nil {
			return ClaudeCapabilitiesProbe{}, probeCtx.Err()
		}
		return ClaudeCapabilitiesProbe{}, errors.New("claude capability probe ended before initialize completed")
	}

	// Match T3 Code ClaudeProvider: when gateway model discovery is enabled with a custom endpoint,
	// give the probe process a brief detached grace period so Claude Code finishes refreshing its gateway cache.
	if gatewayDiscEnabled && effectiveBaseURL != "" {
		cleanupProc(gatewayGrace)
	} else {
		cleanupProc(0)
	}

	out.WorkspaceID = readClaudeOrgIDFromConfig(configDir)
	out.ProbeCwd = effCwd
	out.SettingsFingerprint = claudeModelSettingsFingerprint(configDir, effCwd)
	if effectiveBaseURL != "" {
		out.CustomEndpoint = customClaudeEndpointOrigin(effectiveBaseURL)
	}
	if out.UsageLimits != nil {
		if out.Email != "" && out.UsageLimits.Email == "" {
			out.UsageLimits.Email = out.Email
		}
		if out.WorkspaceID != "" && out.UsageLimits.WorkspaceID == "" {
			out.UsageLimits.WorkspaceID = out.WorkspaceID
		}
		if out.UsageLimits.PlanType == "" && out.SubscriptionType != "" {
			out.UsageLimits.PlanType = classifyClaudeSubscriptionLabel(out.SubscriptionType)
		}
		if out.UsageLimits.AccountKey == "" {
			if out.Email != "" {
				out.UsageLimits.AccountKey = "claude:" + strings.ToLower(out.Email)
			} else {
				out.UsageLimits.AccountKey = "claude:default"
			}
		}
	}

	return out, nil
}

var claudeDatedIDSuffixRE = regexp.MustCompile(`-\d{8}$`)

func normalizeClaudeReportedSlug(slug string) string {
	clean := stripClaudeContextWindowSuffix(strings.TrimSpace(slug))
	return claudeDatedIDSuffixRE.ReplaceAllString(clean, "")
}

func parseClaudeInitProbeResponse(raw json.RawMessage, out *ClaudeCapabilitiesProbe) {
	var init struct {
		Version       string `json:"claude_code_version"`
		FastModeState string `json:"fast_mode_state"`
		Account       *struct {
			Email            string `json:"email"`
			SubscriptionType string `json:"subscriptionType"`
			TokenSource      string `json:"tokenSource"`
			APIKeySource     string `json:"apiKeySource"`
			APIProvider      string `json:"apiProvider"`
		} `json:"account"`
		Models []struct {
			Value                 string   `json:"value"`
			ResolvedModel         string   `json:"resolvedModel"`
			DisplayName           string   `json:"displayName"`
			Description           string   `json:"description"`
			SupportsEffort        bool     `json:"supportsEffort"`
			SupportedEffortLevels []string `json:"supportedEffortLevels"`
			SupportsFastMode      *bool    `json:"supportsFastMode"`
		} `json:"models"`
		Commands []struct {
			Name         string `json:"name"`
			Description  string `json:"description"`
			ArgumentHint string `json:"argumentHint"`
		} `json:"commands"`
	}
	if json.Unmarshal(raw, &init) != nil {
		return
	}
	out.Version = strings.TrimSpace(init.Version)
	out.FastModeState = strings.TrimSpace(init.FastModeState)
	if init.Account != nil {
		out.Email = strings.TrimSpace(init.Account.Email)
		out.SubscriptionType = strings.TrimSpace(init.Account.SubscriptionType)
		out.TokenSource = strings.TrimSpace(init.Account.TokenSource)
		out.APIKeySource = strings.TrimSpace(init.Account.APIKeySource)
		out.APIProvider = strings.TrimSpace(init.Account.APIProvider)
	}

	defaultResolved := ""
	for _, m := range init.Models {
		if strings.TrimSpace(m.Value) == "default" {
			defaultResolved = strings.TrimSpace(m.ResolvedModel)
			break
		}
	}

	builtInBySlug := make(map[string]ModelOption)
	for _, bm := range BuiltInClaudeModels() {
		builtInBySlug[strings.ToLower(bm.Model)] = bm
	}

	seenModels := make(map[string]bool)
	for _, m := range init.Models {
		slug := strings.TrimSpace(m.Value)
		if slug == "" || slug == "default" {
			continue
		}
		// Record Bedrock/Vertex backend routes (matching T3 Code withClaudeCodeModelRoutes).
		wireModel := stripClaudeContextWindowSuffix(firstNonEmptyString(strings.TrimSpace(m.ResolvedModel), slug))
		if firstParty := stripClaudeBackendDecoration(wireModel); firstParty != "" && firstParty != wireModel {
			if out.ModelRoutes == nil {
				out.ModelRoutes = make(map[string]string)
			}
			normFP := normalizeClaudeReportedSlug(firstParty)
			for _, k := range []string{firstParty, normFP} {
				if k != "" {
					if _, exists := out.ModelRoutes[k]; !exists {
						out.ModelRoutes[k] = stripClaudeContextWindowSuffix(slug)
					}
				}
			}
		}
		key := strings.ToLower(slug)
		if seenModels[key] {
			continue
		}
		seenModels[key] = true
		display := strings.TrimSpace(m.DisplayName)
		if display == "" {
			display = slug
		}
		var efforts []string
		hasUltracode := false
		if m.SupportsEffort && len(m.SupportedEffortLevels) > 0 {
			seenEff := make(map[string]bool)
			for _, lvl := range m.SupportedEffortLevels {
				clean := strings.ToLower(strings.TrimSpace(lvl))
				if clean == "" {
					continue
				}
				if clean == "ultracode" {
					hasUltracode = true
					clean = "xhigh"
				}
				if seenEff[clean] {
					continue
				}
				seenEff[clean] = true
				efforts = append(efforts, clean)
			}
		}
		tiers := []string{"standard"}
		lowSlug := strings.ToLower(slug)
		bm, hasBuiltIn := ResolveClaudeCatalogModel(BuiltInClaudeModels(), slug)
		if !hasBuiltIn && strings.TrimSpace(m.ResolvedModel) != "" {
			bm, hasBuiltIn = ResolveClaudeCatalogModel(BuiltInClaudeModels(), m.ResolvedModel)
		}
		supportsFast := false
		if m.SupportsFastMode != nil {
			supportsFast = *m.SupportsFastMode
		} else if hasBuiltIn {
			supportsFast = bm.SupportsFast()
		} else {
			supportsFast = strings.Contains(lowSlug, "opus-") || strings.Contains(lowSlug, "fable-5-2")
		}
		if supportsFast {
			tiers = append(tiers, "fast")
		}
		isDef := defaultResolved != "" && (strings.EqualFold(slug, defaultResolved) || strings.EqualFold(strings.TrimSpace(m.ResolvedModel), defaultResolved))
		defEff := ""
		if hasBuiltIn && bm.DefaultReasoningEffort != "" {
			defEff = bm.DefaultReasoningEffort
		} else if len(efforts) > 0 {
			for _, pref := range []string{"high", "medium", "low"} {
				for _, e := range efforts {
					if e == pref {
						defEff = e
						break
					}
				}
				if defEff != "" {
					break
				}
			}
			if defEff == "" {
				defEff = efforts[0]
			}
		}

		opt := ModelOption{
			ID:                     slug,
			Model:                  slug,
			DisplayName:            display,
			IsDefault:              isDef,
			DefaultReasoningEffort: defEff,
			SupportedEfforts:       efforts,
			InputModalities:        []string{"text", "image"},
			ServiceTiers:           tiers,
			SupportsUltracode:      hasUltracode,
		}
		// Inherit full catalog capabilities from built-in manifest profile when known (never mis-guessing
		// Haiku 5.5 as 200k or Opus 5.5 as selectable 200k/1m!).
		if hasBuiltIn {
			opt.Status = bm.Status
			opt.Badge = bm.Badge
			opt.ReleasedAt = bm.ReleasedAt
			opt.ContextWindows = append([]string(nil), bm.ContextWindows...)
			opt.DefaultContextWindow = bm.DefaultContextWindow
			opt.ModelSuffixes = maps.Clone(bm.ModelSuffixes)
			opt.FixedContextTokens = bm.FixedContextTokens
			opt.SupportsThinkingToggle = bm.SupportsThinkingToggle
			opt.SupportsUltracode = opt.SupportsUltracode || bm.SupportsUltracode
			opt.EffortMap = maps.Clone(bm.EffortMap)
			opt.MinCLIVersion = bm.MinCLIVersion
			opt.MaxCLIVersionExclusive = bm.MaxCLIVersionExclusive
			opt.Aliases = append([]string(nil), bm.Aliases...)
			if len(opt.SupportedEfforts) == 0 && len(bm.SupportedEfforts) > 0 {
				opt.SupportedEfforts = append([]string(nil), bm.SupportedEfforts...)
			}
		} else if strings.Contains(lowSlug, "opus") || strings.Contains(lowSlug, "sonnet") {
			opt.ContextWindows = []string{"200k", "1m"}
		} else if strings.Contains(lowSlug, "haiku") {
			opt.FixedContextTokens = 200_000
			opt.SupportsThinkingToggle = true
		}
		out.Models = append(out.Models, opt)
	}
	if len(out.Models) > 0 {
		hasDefault := false
		for _, m := range out.Models {
			if m.IsDefault {
				hasDefault = true
				break
			}
		}
		if !hasDefault {
			out.Models[0].IsDefault = true
		}
	}

	// Merge slash commands preserving richer CLI descriptions/hints (including for `compact`) and inject `/usage-limits`.
	cmdIndex := map[string]int{"compact": 0}
	out.SlashCommands = []string{"compact"}
	out.SlashCommandDetails = []ClaudeSlashCommand{{Name: "compact", Description: "Summarize conversation history to free context"}}
	for _, cmd := range init.Commands {
		name := strings.TrimLeft(strings.TrimSpace(cmd.Name), "/")
		if name == "" {
			continue
		}
		low := strings.ToLower(name)
		desc := strings.TrimSpace(cmd.Description)
		hint := strings.TrimSpace(cmd.ArgumentHint)
		if idx, exists := cmdIndex[low]; exists {
			if desc != "" {
				out.SlashCommandDetails[idx].Description = desc
			}
			if hint != "" && out.SlashCommandDetails[idx].ArgumentHint == "" {
				out.SlashCommandDetails[idx].ArgumentHint = hint
			}
			continue
		}
		cmdIndex[low] = len(out.SlashCommandDetails)
		out.SlashCommands = append(out.SlashCommands, name)
		out.SlashCommandDetails = append(out.SlashCommandDetails, ClaudeSlashCommand{
			Name:         name,
			Description:  desc,
			ArgumentHint: hint,
		})
	}
	if _, exists := cmdIndex["usage-limits"]; !exists {
		out.SlashCommands = append(out.SlashCommands, "usage-limits")
		out.SlashCommandDetails = append(out.SlashCommandDetails, ClaudeSlashCommand{
			Name:        "usage-limits",
			Description: "Inspect Claude usage quota and reset times",
		})
	}
	sort.Strings(out.SlashCommands[1:])
	sort.Slice(out.SlashCommandDetails[1:], func(i, j int) bool {
		return out.SlashCommandDetails[i+1].Name < out.SlashCommandDetails[j+1].Name
	})
}

func parseClaudeSettingsProbeResponse(raw json.RawMessage, out *ClaudeCapabilitiesProbe) {
	var parsed struct {
		Effective map[string]any `json:"effective"`
		Sources   []struct {
			Settings map[string]any `json:"settings"`
		} `json:"sources"`
	}
	if json.Unmarshal(raw, &parsed) != nil {
		return
	}
	extractSource := func(settings map[string]any) *ClaudeSettingsEffortSource {
		if settings == nil {
			return nil
		}
		var src ClaudeSettingsEffortSource
		if rawMax, ok := settings["maxEffortLevel"].(string); ok {
			lvl := strings.ToLower(strings.TrimSpace(rawMax))
			if claudeEffortRank[lvl] > 0 {
				src.TopLevelMax = lvl
				if out.GlobalMaxEffort == "" || claudeEffortRank[lvl] < claudeEffortRank[out.GlobalMaxEffort] {
					out.GlobalMaxEffort = lvl
				}
			}
		}
		if ms, ok := settings["modelSettings"].(map[string]any); ok {
			for modelKey, rawVal := range ms {
				mObj, okM := rawVal.(map[string]any)
				if !okM {
					continue
				}
				rawMax, _ := mObj["maxEffortLevel"].(string)
				lvl := strings.ToLower(strings.TrimSpace(rawMax))
				if claudeEffortRank[lvl] <= 0 {
					continue
				}
				if src.PerModelMax == nil {
					src.PerModelMax = make(map[string]string)
				}
				src.PerModelMax[modelKey] = lvl
				if out.EffortCaps == nil {
					out.EffortCaps = make(map[string]string)
				}
				if prev := out.EffortCaps[modelKey]; prev == "" || claudeEffortRank[lvl] < claudeEffortRank[prev] {
					out.EffortCaps[modelKey] = lvl
				}
			}
		}
		if src.TopLevelMax == "" && len(src.PerModelMax) == 0 {
			return nil
		}
		return &src
	}
	if len(parsed.Sources) > 0 {
		for _, src := range parsed.Sources {
			if extracted := extractSource(src.Settings); extracted != nil {
				out.EffortCapSources = append(out.EffortCapSources, *extracted)
			}
		}
	} else if extracted := extractSource(parsed.Effective); extracted != nil {
		out.EffortCapSources = append(out.EffortCapSources, *extracted)
	}
}

func claudeModelFamilyAlias(slug string) string {
	low := strings.ToLower(stripClaudeContextWindowSuffix(slug))
	for _, fam := range []string{"opus", "sonnet", "haiku", "fable"} {
		if low == fam || strings.Contains(low, "-"+fam+"-") || strings.HasPrefix(low, fam+"-") || strings.HasSuffix(low, "-"+fam) || strings.Contains(low, "claude-"+fam) {
			return fam
		}
	}
	return ""
}

// matchClaudeEffortCapForModel resolves per-model cap keys in `modelSettings` matching T3 Code
// capClaudeCatalogEffort: exact match -> stripped/canonical match -> family alias (opus/sonnet/haiku/fable)
// -> longest substring match (catching dated & Bedrock/Vertex model IDs).
func matchClaudeEffortCapForModel(modelSlug string, perModel map[string]string) string {
	if len(perModel) == 0 {
		return ""
	}
	cleanSlug := strings.ToLower(stripClaudeContextWindowSuffix(modelSlug))
	normSlug := strings.ToLower(normalizeClaudeReportedSlug(cleanSlug))
	family := claudeModelFamilyAlias(cleanSlug)

	if v := perModel[modelSlug]; v != "" {
		return v
	}
	bestCap := ""
	bestScore := 0
	for rawKey, capVal := range perModel {
		kClean := strings.ToLower(stripClaudeContextWindowSuffix(rawKey))
		kStripped := strings.ToLower(stripClaudeBackendDecoration(kClean))
		kNorm := strings.ToLower(normalizeClaudeReportedSlug(kStripped))
		score := 0
		switch {
		case kClean == cleanSlug || kStripped == cleanSlug:
			score = 1000
		case kNorm == normSlug && normSlug != "":
			score = 900
		case family != "" && (kClean == family || kStripped == family):
			score = 500
		case kNorm != "" && strings.Contains(cleanSlug, kNorm):
			score = 100 + len(kNorm)
		case normSlug != "" && strings.Contains(kStripped, normSlug):
			score = 100 + len(normSlug)
		}
		if score > bestScore {
			bestScore = score
			bestCap = capVal
		}
	}
	return bestCap
}

// resolveEffectiveClaudeEffortCap computes the lowest effort cap across settings sources,
// where a per-model cap within one source replaces that source's top-level cap (max = uncapped).
func resolveEffectiveClaudeEffortCap(modelSlug string, globalCap string, perModel map[string]string, sources []ClaudeSettingsEffortSource) string {
	if len(sources) > 0 {
		best := ""
		bestRank := 0
		for _, src := range sources {
			srcCap := src.TopLevelMax
			if pm := matchClaudeEffortCapForModel(modelSlug, src.PerModelMax); pm != "" {
				// Per-model cap replaces this source's top-level cap (`max` = uncapped).
				srcCap = pm
			}
			r := claudeEffortRank[strings.ToLower(srcCap)]
			if r > 0 && r < claudeEffortRank["max"] {
				if bestRank == 0 || r < bestRank {
					bestRank = r
					best = strings.ToLower(srcCap)
				}
			}
		}
		return best
	}
	best := ""
	bestRank := 0
	if r := claudeEffortRank[strings.ToLower(globalCap)]; r > 0 && r < claudeEffortRank["max"] {
		best = strings.ToLower(globalCap)
		bestRank = r
	}
	if pm := matchClaudeEffortCapForModel(modelSlug, perModel); pm != "" {
		if r := claudeEffortRank[strings.ToLower(pm)]; r > 0 && (bestRank == 0 || r < bestRank) {
			best = strings.ToLower(pm)
		}
	}
	if best == "max" {
		return ""
	}
	return best
}

// applyClaudeEffortCaps matches T3 Code capClaudeCatalogEffort: keeps stored effort options valid
// by relabeling capped options in EffortLabels ("Max (capped to High)") rather than deleting them,
// skips custom models, uses the highest supported effort <= capRank, honors normalized sent effort
// (e.g. sonnet-4-6 max->high), and lowers DefaultReasoningEffort when it exceeds the cap.
func applyClaudeEffortCaps(models []ModelOption, globalCap string, perModel map[string]string, sources ...ClaudeSettingsEffortSource) []ModelOption {
	if globalCap == "" && len(perModel) == 0 && len(sources) == 0 {
		return models
	}
	out := make([]ModelOption, len(models))
	for i, m := range models {
		cp := m
		if m.IsCustom {
			out[i] = cp
			continue
		}
		effCap := resolveEffectiveClaudeEffortCap(m.Model, globalCap, perModel, sources)
		maxRank := claudeEffortRank[effCap]
		if maxRank > 0 && len(m.SupportedEfforts) > 0 {
			// Find the model's highest *supported* effort <= capRank (matching T3 Code ClaudeModelCatalog:503-511).
			highestAllowed := ""
			highestAllowedRank := 0
			for _, e := range m.SupportedEfforts {
				r := claudeEffortRank[strings.ToLower(e)]
				if r > 0 && r <= maxRank && r > highestAllowedRank {
					highestAllowedRank = r
					highestAllowed = e
				}
			}
			capDisplay := claudeEffortDisplayLabel(effCap)
			if highestAllowed != "" {
				capDisplay = claudeEffortDisplayLabel(highestAllowed)
			}
			labels := make(map[string]string)
			for k, v := range m.EffortLabels {
				labels[k] = v
			}
			for _, e := range m.SupportedEfforts {
				dispRank := claudeEffortRank[strings.ToLower(e)]
				sentEff, _ := NormalizeClaudeEffortForModel(m.Model, e)
				sentRank := claudeEffortRank[strings.ToLower(sentEff)]
				if sentRank == 0 {
					sentRank = dispRank
				}
				// Only relabel when BOTH displayed rank and normalized sent rank exceed the cap!
				if dispRank > maxRank && sentRank > maxRank {
					labels[e] = claudeEffortDisplayLabel(e) + " (capped to " + capDisplay + ")"
				}
			}
			if len(labels) > 0 {
				cp.EffortLabels = labels
			}
			if highestAllowed != "" && claudeEffortRank[strings.ToLower(cp.DefaultReasoningEffort)] > maxRank {
				cp.DefaultReasoningEffort = highestAllowed
			}
		}
		out[i] = cp
	}
	return out
}

func mergeClaudeModels(probed []ModelOption, customModels []string, globalCap string, perModel map[string]string, sources ...ClaudeSettingsEffortSource) []ModelOption {
	return mergeClaudeModelsForVersion(probed, customModels, "", globalCap, perModel, sources...)
}

func mergeClaudeModelsForVersion(probed []ModelOption, customModels []string, cliVersion, globalCap string, perModel map[string]string, sources ...ClaudeSettingsEffortSource) []ModelOption {
	// Keep version-supported built-in catalog AND augment with probed models (updating probed
	// capabilities when matched, and appending unknown gateway/reported models).
	var base []ModelOption
	if len(probed) > 0 {
		base = append(base, probed...)
		seenProbed := make(map[string]bool, len(probed)*2)
		for _, pm := range probed {
			seenProbed[strings.ToLower(pm.Model)] = true
			if norm := strings.ToLower(ResolveClaudeReportedModelSlug(pm.Model)); norm != "" {
				seenProbed[norm] = true
			}
			for _, al := range pm.Aliases {
				seenProbed[strings.ToLower(al)] = true
			}
		}
		for _, bm := range ResolveClaudeModelsForVersion(cliVersion) {
			if seenProbed[strings.ToLower(bm.Model)] {
				continue
			}
			// Only backfill built-in models that aren't already represented by probed models.
			if bm.Status == "current" {
				cp := bm
				cp.IsDefault = false
				base = append(base, cp)
				seenProbed[strings.ToLower(bm.Model)] = true
			}
		}
	} else {
		base = ResolveClaudeModelsForVersion(cliVersion)
	}

	// Build lowercase custom model set and strip colliding aliases from built-in models (T3 Code scopeClaudeModelCatalog).
	customSet := make(map[string]bool, len(customModels))
	for _, rawCustom := range customModels {
		if slug := strings.TrimSpace(rawCustom); slug != "" {
			customSet[strings.ToLower(slug)] = true
		}
	}
	if len(customSet) > 0 {
		for i := range base {
			if len(base[i].Aliases) == 0 {
				continue
			}
			kept := base[i].Aliases[:0]
			for _, al := range base[i].Aliases {
				if !customSet[strings.ToLower(al)] {
					kept = append(kept, al)
				}
			}
			base[i].Aliases = kept
		}
	}

	seen := make(map[string]bool, len(base))
	for _, m := range base {
		seen[strings.ToLower(m.Model)] = true
	}
	for _, rawCustom := range customModels {
		slug := strings.TrimSpace(rawCustom)
		if slug == "" || seen[strings.ToLower(slug)] {
			continue
		}
		seen[strings.ToLower(slug)] = true
		base = append(base, ModelOption{
			ID:                     slug,
			Model:                  slug,
			DisplayName:            slug,
			IsCustom:               true,
			DefaultReasoningEffort: "high",
			SupportedEfforts:       []string{"low", "medium", "high", "max"},
			InputModalities:        []string{"text", "image"},
			ServiceTiers:           []string{"standard"},
			SupportsThinkingToggle: true,
			SupportsUltracode:      true,
		})
	}
	return applyClaudeEffortCaps(base, globalCap, perModel, sources...)
}

func classifyClaudeSubscriptionLabel(subType string) string {
	norm := strings.NewReplacer(" ", "", "_", "", "-", "").Replace(strings.ToLower(strings.TrimSpace(subType)))
	switch norm {
	case "claudemaxsubscription", "claudemax5xsubscription", "max", "maxplan", "max5":
		return "Max"
	case "claudemax20xsubscription", "max20", "ultra":
		return "Ultra"
	case "claudeenterprisesubscription", "enterprise":
		return "Enterprise"
	case "claudeteamsubscription", "team":
		return "Team"
	case "claudeprosubscription", "pro":
		return "Pro"
	case "claudefreesubscription", "free":
		return "Free"
	case "":
		return ""
	default:
		trimmed := strings.TrimSpace(subType)
		if len(trimmed) == 1 {
			return strings.ToUpper(trimmed)
		}
		return strings.ToUpper(trimmed[:1]) + trimmed[1:]
	}
}

func classifyClaudeAuth(probe ClaudeCapabilitiesProbe) (authStatus string, acct AccountStatus, planLabel string) {
	planLabel = classifyClaudeSubscriptionLabel(probe.SubscriptionType)
	if probe.APIProvider != "" && probe.APIProvider != "firstParty" {
		label := probe.APIProvider
		if strings.EqualFold(probe.APIProvider, "bedrock") {
			label = "Amazon Bedrock"
		} else if strings.EqualFold(probe.APIProvider, "vertex") {
			label = "Google Vertex AI"
		}
		return ClaudeAuthStatusAuthenticated, AccountStatus{
			SignedIn:     true,
			AuthMode:     probe.APIProvider,
			AccountLabel: label,
		}, planLabel
	}
	if probe.CustomEndpoint != "" {
		return ClaudeAuthStatusAuthenticated, AccountStatus{
			SignedIn:     true,
			AuthMode:     "customEndpoint",
			AccountLabel: probe.CustomEndpoint,
		}, planLabel
	}
	hasAPIKey := probe.APIKeySource != "" && probe.APIKeySource != "none"
	normTok := strings.NewReplacer(" ", "", "_", "", "-", "").Replace(strings.ToLower(probe.TokenSource))
	isAPIKeyTok := normTok == "apikey" || normTok == "anthropicapikey" || normTok == "anthropicauthtoken"

	if probe.TokenSource == "none" && !hasAPIKey && probe.Email == "" && probe.SubscriptionType == "" {
		return ClaudeAuthStatusUnauthenticated, AccountStatus{SignedIn: false}, ""
	}
	if isAPIKeyTok || hasAPIKey {
		label := "Claude API Key"
		if probe.Email != "" {
			label = probe.Email
		}
		return ClaudeAuthStatusAuthenticated, AccountStatus{
			SignedIn:     true,
			AuthMode:     "apiKey",
			AccountLabel: label,
		}, planLabel
	}
	label := probe.Email
	if label == "" && planLabel != "" {
		label = "Claude " + planLabel
	}
	if label == "" {
		label = "Claude"
	}
	return ClaudeAuthStatusAuthenticated, AccountStatus{
		SignedIn:     true,
		AuthMode:     firstNonEmptyString(probe.SubscriptionType, "oauth"),
		AccountLabel: label,
	}, planLabel
}

var (
	claudeCtxSuffixRE   = regexp.MustCompile(`\[[^\]]*\]$`)
	claudeBedrockPrefRE = regexp.MustCompile(`^(?:[a-z-]+\.)?anthropic\.`)
	claudeBedrockVerRE  = regexp.MustCompile(`-v\d+(?::\d+)?$`)
	claudeVertexDateRE  = regexp.MustCompile(`@[^@]*$`)
	claudeScopeTokenRE  = regexp.MustCompile(`[^a-z0-9]+`)
)

func stripClaudeContextWindowSuffix(value string) string {
	return strings.TrimSpace(claudeCtxSuffixRE.ReplaceAllString(strings.TrimSpace(value), ""))
}

// stripClaudeBackendDecoration strips Bedrock region/version prefixes and Vertex @date suffixes
// so canonical first-party slugs can map to backend-routed wire IDs.
func stripClaudeBackendDecoration(wireModel string) string {
	s := strings.TrimSpace(wireModel)
	if s == "" {
		return ""
	}
	s = claudeBedrockPrefRE.ReplaceAllString(s, "")
	s = claudeBedrockVerRE.ReplaceAllString(s, "")
	s = claudeVertexDateRE.ReplaceAllString(s, "")
	return strings.TrimSpace(s)
}

func claudeClampPercent(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
		return 0
	}
	if v > 100 {
		return 100
	}
	return v
}

func claudeScopedWindow(displayName string, usedPercent float64, resetsAt string) usagesvc.LimitWindow {
	tok := strings.Trim(claudeScopeTokenRE.ReplaceAllString(strings.ToLower(displayName), "_"), "_")
	return usagesvc.LimitWindow{
		ID:                 "seven_day_" + tok,
		Kind:               usagesvc.LimitWindowWeekly,
		Label:              "Weekly · " + displayName,
		WindowDurationMins: 7 * 24 * 60,
		UsedPercent:        claudeClampPercent(usedPercent),
		ResetsAt:           resetsAt,
	}
}

// parseClaudeUsageProbeResponse decodes `get_usage` (`skip_behaviors: true`) matching T3 Code claudeUsageLimits.ts.
func parseClaudeUsageProbeResponse(raw json.RawMessage, out *ClaudeCapabilitiesProbe) {
	var resp struct {
		RateLimitsAvailable bool `json:"rate_limits_available"`
		RateLimits          *struct {
			FiveHour *struct {
				Utilization *float64 `json:"utilization"`
				ResetsAt    string   `json:"resets_at"`
			} `json:"five_hour"`
			SevenDay *struct {
				Utilization *float64 `json:"utilization"`
				ResetsAt    string   `json:"resets_at"`
			} `json:"seven_day"`
			ModelScoped []struct {
				DisplayName string   `json:"display_name"`
				Utilization *float64 `json:"utilization"`
				ResetsAt    string   `json:"resets_at"`
			} `json:"model_scoped"`
			Spend *struct {
				Enabled bool `json:"enabled"`
				Used    struct {
					AmountMinor float64 `json:"amount_minor"`
					Currency    string  `json:"currency"`
					Exponent    int     `json:"exponent"`
				} `json:"used"`
				Limit struct {
					AmountMinor float64 `json:"amount_minor"`
					Currency    string  `json:"currency"`
					Exponent    int     `json:"exponent"`
				} `json:"limit"`
			} `json:"spend"`
			ExtraUsage *struct {
				IsEnabled    bool     `json:"is_enabled"`
				UsedCredits  *float64 `json:"used_credits"`
				MonthlyLimit *float64 `json:"monthly_limit"`
				Utilization  *float64 `json:"utilization"`
			} `json:"extra_usage"`
		} `json:"rate_limits"`
	}
	if json.Unmarshal(raw, &resp) != nil {
		out.UnavailableReason = "probeFailed"
		return
	}
	if !resp.RateLimitsAvailable || resp.RateLimits == nil {
		out.UnavailableReason = "unsupported"
		return
	}
	rl := resp.RateLimits
	var windows []usagesvc.LimitWindow
	if rl.FiveHour != nil && rl.FiveHour.Utilization != nil {
		windows = append(windows, usagesvc.LimitWindow{
			ID:                 "five_hour",
			Kind:               usagesvc.LimitWindowSession,
			Label:              "Session",
			WindowDurationMins: 5 * 60,
			UsedPercent:        claudeClampPercent(*rl.FiveHour.Utilization),
			ResetsAt:           strings.TrimSpace(rl.FiveHour.ResetsAt),
		})
	}
	if rl.SevenDay != nil && rl.SevenDay.Utilization != nil {
		windows = append(windows, usagesvc.LimitWindow{
			ID:                 "seven_day",
			Kind:               usagesvc.LimitWindowWeekly,
			Label:              "Weekly",
			WindowDurationMins: 7 * 24 * 60,
			UsedPercent:        claudeClampPercent(*rl.SevenDay.Utilization),
			ResetsAt:           strings.TrimSpace(rl.SevenDay.ResetsAt),
		})
	}
	for _, ms := range rl.ModelScoped {
		if strings.TrimSpace(ms.DisplayName) == "" || ms.Utilization == nil {
			continue
		}
		windows = append(windows, claudeScopedWindow(strings.TrimSpace(ms.DisplayName), *ms.Utilization, strings.TrimSpace(ms.ResetsAt)))
		if out.ScopedLimitName == "" {
			out.ScopedLimitName = strings.TrimSpace(ms.DisplayName)
		}
	}

	var spendPct *float64
	if rl.Spend != nil && rl.Spend.Enabled && strings.TrimSpace(rl.Spend.Used.Currency) != "" &&
		strings.TrimSpace(rl.Spend.Used.Currency) == strings.TrimSpace(rl.Spend.Limit.Currency) &&
		rl.Spend.Used.Exponent == rl.Spend.Limit.Exponent && rl.Spend.Limit.AmountMinor > 0 && rl.Spend.Used.AmountMinor >= 0 {
		pct := claudeClampPercent((rl.Spend.Used.AmountMinor / rl.Spend.Limit.AmountMinor) * 100)
		spendPct = &pct
	} else if rl.ExtraUsage != nil && rl.ExtraUsage.IsEnabled {
		if rl.ExtraUsage.UsedCredits != nil && rl.ExtraUsage.MonthlyLimit != nil && *rl.ExtraUsage.MonthlyLimit > 0 && *rl.ExtraUsage.UsedCredits >= 0 {
			pct := claudeClampPercent((*rl.ExtraUsage.UsedCredits / *rl.ExtraUsage.MonthlyLimit) * 100)
			spendPct = &pct
		} else if rl.ExtraUsage.Utilization != nil && *rl.ExtraUsage.Utilization >= 0 {
			pct := claudeClampPercent(*rl.ExtraUsage.Utilization)
			spendPct = &pct
		}
	}
	if spendPct != nil {
		windows = append(windows, usagesvc.LimitWindow{
			ID:          "monthly_spend",
			Kind:        usagesvc.LimitWindowKind("monthly"),
			Label:       "Monthly spend",
			UsedPercent: *spendPct,
		})
	}

	zeroCap := rl.ExtraUsage != nil && rl.ExtraUsage.IsEnabled && rl.ExtraUsage.MonthlyLimit != nil && *rl.ExtraUsage.MonthlyLimit == 0
	out.UsageLimits = &usagesvc.ProviderAccountLimits{
		Driver:       usagesvc.ProviderClaude,
		CheckedAt:    time.Now().UTC().Format(time.RFC3339),
		Windows:      windows,
		ZeroSpendCap: zeroCap,
	}
}

// ParseClaudeRateLimitEventWindow converts a streamed `rate_limit_event` payload (`utilization` in 0..1)
// into a LimitWindow update matching T3 Code's claudeRateLimitEventToUpdate.
func ParseClaudeRateLimitEventWindow(raw json.RawMessage, scopedLimitName string) (usagesvc.LimitWindow, bool) {
	var ev struct {
		RateLimitInfo *struct {
			RateLimitType string   `json:"rateLimitType"`
			Utilization   *float64 `json:"utilization"`
			ResetsAt      *float64 `json:"resetsAt"`
		} `json:"rate_limit_info"`
	}
	if json.Unmarshal(raw, &ev) != nil || ev.RateLimitInfo == nil || ev.RateLimitInfo.Utilization == nil {
		return usagesvc.LimitWindow{}, false
	}
	info := ev.RateLimitInfo
	pct := claudeClampPercent(*info.Utilization * 100)
	resetsAt := ""
	if info.ResetsAt != nil && *info.ResetsAt > 0 && !math.IsNaN(*info.ResetsAt) && !math.IsInf(*info.ResetsAt, 0) {
		resetsAt = time.Unix(int64(*info.ResetsAt), 0).UTC().Format(time.RFC3339)
	}
	switch strings.TrimSpace(info.RateLimitType) {
	case "five_hour":
		return usagesvc.LimitWindow{
			ID:                 "five_hour",
			Kind:               usagesvc.LimitWindowSession,
			Label:              "Session",
			WindowDurationMins: 5 * 60,
			UsedPercent:        pct,
			ResetsAt:           resetsAt,
		}, true
	case "seven_day":
		return usagesvc.LimitWindow{
			ID:                 "seven_day",
			Kind:               usagesvc.LimitWindowWeekly,
			Label:              "Weekly",
			WindowDurationMins: 7 * 24 * 60,
			UsedPercent:        pct,
			ResetsAt:           resetsAt,
		}, true
	case "seven_day_overage_included":
		if strings.TrimSpace(scopedLimitName) != "" {
			return claudeScopedWindow(strings.TrimSpace(scopedLimitName), pct, resetsAt), true
		}
	}
	return usagesvc.LimitWindow{}, false
}

var (
	envChdirOnce      sync.Once
	envChdirSupported bool
	envChdirBin       string
)

// buildEnvChdirTrampoline wraps a child launch in `/usr/bin/env -C <cwd> -- <cmd> <args...>`
// on Unix when `env -C` is supported (matching T3 Code envTrampoline), keeping stale NFS/FUSE
// mount `chdir`/`stat` calls off kongd's main goroutine.
func buildEnvChdirTrampoline(command string, args []string, cwd string) (string, []string, bool) {
	if runtime.GOOS == "windows" || strings.TrimSpace(cwd) == "" {
		return command, args, false
	}
	envChdirOnce.Do(func() {
		bin, err := exec.LookPath("env")
		if err != nil {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if exec.CommandContext(ctx, bin, "-C", ".", "--", "true").Run() == nil {
			envChdirBin = bin
			envChdirSupported = true
		}
	})
	if !envChdirSupported || envChdirBin == "" {
		return command, args, false
	}
	outArgs := make([]string, 0, len(args)+4)
	outArgs = append(outArgs, "-C", cwd, "--", command)
	outArgs = append(outArgs, args...)
	return envChdirBin, outArgs, true
}

func compareSimpleSemver(a, b string) int {
	if cmp, ok := CompareClaudeSemver(a, b); ok {
		return cmp
	}
	return 0
}

// ResolveClaudeUpdateRequiredModels returns non-legacy built-in models from the manifest whose
// `MinCLIVersion` exceeds the installed Claude CLI version (matching T3 Code ClaudeModelCatalog:326-345).
func ResolveClaudeUpdateRequiredModels(version string) []ClaudeUpdateRequiredModel {
	v := strings.TrimSpace(version)
	if v == "" {
		return nil
	}
	var out []ClaudeUpdateRequiredModel
	for _, m := range BuiltInClaudeModels() {
		if m.MinCLIVersion == "" || strings.EqualFold(m.Status, "legacy") {
			continue
		}
		if compareSemverStrings(v, m.MinCLIVersion) < 0 {
			out = append(out, ClaudeUpdateRequiredModel{
				Slug:       m.Model,
				Name:       m.DisplayName,
				MinVersion: m.MinCLIVersion,
				Badge:      m.Badge,
			})
		}
	}
	return out
}

// FormatClaudeVersionUpgradeMessage builds a concise upgrade advisory when the local CLI is older
// than the minimum version required by newer Claude models (matching T3 Code ClaudeModelCatalog.ts).
func FormatClaudeVersionUpgradeMessage(version string) string {
	return FormatClaudeVersionUpgradeMessageForChannel(version, "", "")
}

// FormatClaudeVersionUpgradeMessageForChannel scopes upgrade guidance to the user's install channel
// (matching T3 Code ClaudeModelCatalog:352-378): picks the lowest unavailable minVersion, instructs
// `brew uninstall --cask claude-code && brew install --cask claude-code@latest` when Homebrew stable
// lags behind, and surfaces lagging non-Homebrew channel info when applicable.
func FormatClaudeVersionUpgradeMessageForChannel(version, installSource, channelLatest string) string {
	reqs := ResolveClaudeUpdateRequiredModels(version)
	if len(reqs) == 0 {
		return ""
	}
	lowest := reqs[0].MinVersion
	names := make([]string, 0, len(reqs))
	for _, r := range reqs {
		names = append(names, r.Name)
		if compareSemverStrings(r.MinVersion, lowest) < 0 {
			lowest = r.MinVersion
		}
	}
	if channelLatest != "" && compareSemverStrings(channelLatest, lowest) < 0 {
		if strings.EqualFold(installSource, BinarySourceHomebrew) {
			return "Switch to `brew uninstall --cask claude-code && brew install --cask claude-code@latest` (v" + lowest + "+) to unlock " + strings.Join(names, ", ") + "."
		}
		return "Claude Code v" + lowest + "+ is required for " + strings.Join(names, ", ") + " (your current channel's latest is v" + channelLatest + ")."
	}
	return "Update Claude Code CLI to v" + lowest + "+ to unlock " + strings.Join(names, ", ") + "."
}
