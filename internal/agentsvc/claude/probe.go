//go:build !ios && !android

package claude

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/transport/netproxy"
	"maps"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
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

// BuildClaudeProbeEnvWithConfigured strips leaked host ANTHROPIC_* and Claude session vars,
// injects probe-isolation vars (including MISE_OFFLINE=1), honors settings.json CLAUDE_CODE_ENTRYPOINT,
// preserves HOME and default ~/.claude Keychain behavior, and overlays explicit configuredEnv
// (so user-configured ANTHROPIC_BASE_URL / ANTHROPIC_AUTH_TOKEN / ANTHROPIC_API_KEY / Vertex / Bedrock
// variables are never stripped!).
func BuildClaudeProbeEnvWithConfigured(baseEnv []string, configuredEnv map[string]string, configDir, cwd string) []string {
	if baseEnv == nil {
		baseEnv = netproxy.ApplySubprocessEnv(os.Environ())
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
	if sEnv := readClaudeSettingsEnvFiles(claudeSettingsFiles(effCfgDir, cwd)); len(sEnv) > 0 {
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

type claudeProbeProcHandle struct {
	cmd                *exec.Cmd
	stdin              io.WriteCloser
	stdout             io.ReadCloser
	effCwd             string
	effectiveBaseURL   string
	gatewayDiscEnabled bool
	gatewayGrace       time.Duration
}

func (h *claudeProbeProcHandle) cleanup(grace time.Duration) {
	if grace > 0 {
		go func() {
			time.Sleep(grace)
			_ = h.stdin.Close()
			if h.cmd.Process != nil {
				_ = h.cmd.Process.Kill()
			}
			_ = h.cmd.Wait()
		}()
		return
	}
	_ = h.stdin.Close()
	if h.cmd.Process != nil {
		_ = h.cmd.Process.Kill()
	}
	_ = h.cmd.Wait()
}

type claudeProbeControlResponse struct {
	Type     string `json:"type"`
	Response struct {
		Subtype   string          `json:"subtype"`
		RequestID string          `json:"request_id"`
		Response  json.RawMessage `json:"response"`
		Error     string          `json:"error"`
	} `json:"response"`
}

func probeClaudeCapabilitiesWithOptions(
	ctx context.Context,
	binaryPath, configDir, probeCwd string,
	baseEnv []string,
	configuredEnv map[string]string,
	pluginDirs []string,
) (agentproto.ClaudeCapabilitiesProbe, error) {
	bin := strings.TrimSpace(binaryPath)
	if bin == "" {
		return agentproto.ClaudeCapabilitiesProbe{}, errors.New("claude binary path is empty")
	}
	probeCtx, cancel := context.WithTimeout(ctx, claudeProbeTimeout)
	defer cancel()

	proc, err := startClaudeProbeProcess(probeCtx, bin, configDir, probeCwd, baseEnv, configuredEnv, pluginDirs)
	if err != nil {
		return agentproto.ClaudeCapabilitiesProbe{}, err
	}

	initReq := `{"type":"control_request","request_id":"kong-probe-init","request":{"subtype":"initialize"}}` + "\n"
	if _, err := io.WriteString(proc.stdin, initReq); err != nil {
		proc.cleanup(0)
		return agentproto.ClaudeCapabilitiesProbe{}, err
	}

	out, gotInit, err := collectClaudeProbeResponses(probeCtx, proc.stdin, proc.stdout)
	if err != nil {
		proc.cleanup(0)
		return agentproto.ClaudeCapabilitiesProbe{}, err
	}
	if !gotInit {
		proc.cleanup(0)
		if probeCtx.Err() != nil {
			return agentproto.ClaudeCapabilitiesProbe{}, probeCtx.Err()
		}
		return agentproto.ClaudeCapabilitiesProbe{}, errors.New("claude capability probe ended before initialize completed")
	}

	// Match T3 Code ClaudeProvider: when gateway model discovery is enabled with a custom endpoint,
	// give the probe process a brief detached grace period so Claude Code finishes refreshing its gateway cache.
	if proc.gatewayDiscEnabled && proc.effectiveBaseURL != "" {
		proc.cleanup(proc.gatewayGrace)
	} else {
		proc.cleanup(0)
	}

	populateClaudeProbeFooterMetadata(&out, configDir, proc.effCwd, proc.effectiveBaseURL)
	return out, nil
}

func startClaudeProbeProcess(
	probeCtx context.Context,
	bin, configDir, probeCwd string,
	baseEnv []string,
	configuredEnv map[string]string,
	pluginDirs []string,
) (*claudeProbeProcHandle, error) {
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
	probeEnv := BuildClaudeProbeEnvWithConfigured(baseEnv, configuredEnv, configDir, "")
	spawnCmd, spawnArgs, usedTrampoline := BuildEnvChdirTrampoline(bin, args, effCwd)
	cmd := exec.CommandContext(probeCtx, spawnCmd, spawnArgs...)
	agentsvc.HideCmdWindow(cmd)
	if !usedTrampoline && effCwd != "" {
		cmd.Dir = effCwd
	}
	cmd.Env = probeEnv
	cmd.Stderr = io.Discard

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		return nil, err
	}

	settingsEnv := readClaudeSettingsEnvFiles(claudeSettingsFiles(configDir, ""))
	effectiveBaseURL := strings.TrimSpace(configuredEnv["ANTHROPIC_BASE_URL"])
	if effectiveBaseURL == "" {
		effectiveBaseURL = strings.TrimSpace(settingsEnv["ANTHROPIC_BASE_URL"])
	}
	gatewayDiscEnabled := isTruthyEnvVal(agentsvc.FirstNonEmptyString(
		configuredEnv["CLAUDE_CODE_ENABLE_GATEWAY_MODEL_DISCOVERY"],
		settingsEnv["CLAUDE_CODE_ENABLE_GATEWAY_MODEL_DISCOVERY"],
		envLookup(probeEnv, "CLAUDE_CODE_ENABLE_GATEWAY_MODEL_DISCOVERY"),
	))
	gatewayGrace := 3 * time.Second
	if rawMs := agentsvc.FirstNonEmptyString(
		configuredEnv["CLAUDE_CODE_GATEWAY_MODEL_DISCOVERY_TIMEOUT_MS"],
		settingsEnv["CLAUDE_CODE_GATEWAY_MODEL_DISCOVERY_TIMEOUT_MS"],
		envLookup(probeEnv, "CLAUDE_CODE_GATEWAY_MODEL_DISCOVERY_TIMEOUT_MS"),
	); rawMs != "" {
		if ms, pErr := strconv.Atoi(rawMs); pErr == nil && ms > 0 {
			gatewayGrace = time.Duration(ms) * time.Millisecond
		}
	}
	return &claudeProbeProcHandle{
		cmd:                cmd,
		stdin:              stdin,
		stdout:             stdout,
		effCwd:             effCwd,
		effectiveBaseURL:   effectiveBaseURL,
		gatewayDiscEnabled: gatewayDiscEnabled,
		gatewayGrace:       gatewayGrace,
	}, nil
}

func collectClaudeProbeResponses(probeCtx context.Context, stdin io.Writer, stdout io.Reader) (agentproto.ClaudeCapabilitiesProbe, bool, error) {
	// Read stdout on a goroutine so a 4s sub-request deadline for get_settings/get_usage can stop
	// waiting WITHOUT killing the CLI process before gatewayGrace runs (matching T3 Code ClaudeProvider:553-612).
	respCh := make(chan claudeProbeControlResponse, 16)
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
			var msg claudeProbeControlResponse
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
		out         agentproto.ClaudeCapabilitiesProbe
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
					return agentproto.ClaudeCapabilitiesProbe{}, false, errors.New(errMsg)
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
			return out, gotInit, nil
		case <-probeCtx.Done():
			return out, gotInit, nil
		}
	}
	return out, gotInit, nil
}

func populateClaudeProbeFooterMetadata(out *agentproto.ClaudeCapabilitiesProbe, configDir, effCwd, effectiveBaseURL string) {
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
}

var claudeDatedIDSuffixRE = regexp.MustCompile(`-\d{8}$`)

func normalizeClaudeReportedSlug(slug string) string {
	clean := stripClaudeContextWindowSuffix(strings.TrimSpace(slug))
	return claudeDatedIDSuffixRE.ReplaceAllString(clean, "")
}

type claudeInitProbeModel struct {
	Value                 string   `json:"value"`
	ResolvedModel         string   `json:"resolvedModel"`
	DisplayName           string   `json:"displayName"`
	Description           string   `json:"description"`
	SupportsEffort        bool     `json:"supportsEffort"`
	SupportedEffortLevels []string `json:"supportedEffortLevels"`
	SupportsFastMode      *bool    `json:"supportsFastMode"`
}

// claudeProbeString accepts a JSON string and ignores any other JSON value. Older CLIs send a
// plugin's unquoted YAML `argument-hint: [a|b]` as an array, and one such field must not make
// the whole initialize response fail to decode (T3 Code #50299).
type claudeProbeString string

func (s *claudeProbeString) UnmarshalJSON(raw []byte) error {
	var text string
	if json.Unmarshal(raw, &text) != nil {
		text = ""
	}
	*s = claudeProbeString(text)
	return nil
}

type claudeInitProbeCommand struct {
	Name         claudeProbeString `json:"name"`
	Description  claudeProbeString `json:"description"`
	ArgumentHint claudeProbeString `json:"argumentHint"`
}

func parseClaudeInitProbeResponse(raw json.RawMessage, out *agentproto.ClaudeCapabilitiesProbe) {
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
		Models   []claudeInitProbeModel   `json:"models"`
		Commands []claudeInitProbeCommand `json:"commands"`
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

	parseClaudeInitModels(init.Models, out)
	mergeClaudeInitSlashCommands(init.Commands, out)
}

func parseClaudeInitModels(models []claudeInitProbeModel, out *agentproto.ClaudeCapabilitiesProbe) {
	defaultResolved := ""
	for _, m := range models {
		if strings.TrimSpace(m.Value) == "default" {
			defaultResolved = strings.TrimSpace(m.ResolvedModel)
			break
		}
	}

	builtInBySlug := make(map[string]agentproto.ModelOption)
	for _, bm := range agentproto.BuiltInClaudeModels() {
		builtInBySlug[strings.ToLower(bm.Model)] = bm
	}

	seenModels := make(map[string]bool)
	for _, m := range models {
		slug := strings.TrimSpace(m.Value)
		if slug == "" || slug == "default" {
			continue
		}
		// Record Bedrock/Vertex backend routes (matching T3 Code withClaudeCodeModelRoutes).
		wireModel := stripClaudeContextWindowSuffix(agentsvc.FirstNonEmptyString(strings.TrimSpace(m.ResolvedModel), slug))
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
		// Claude Code 2.1.337+ lists a model that ANTHROPIC_DEFAULT_*_MODEL names only as the
		// family rows, so those rows become that one model's row (T3 Code #51120).
		if routed := claudeRoutedFamilyModel(slug, m.ResolvedModel); routed != "" {
			slug = routed
			m.DisplayName = routed
		}
		key := strings.ToLower(slug)
		if seenModels[key] {
			continue
		}
		seenModels[key] = true
		out.Models = append(out.Models, buildClaudeInitModelOption(m, slug, defaultResolved))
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
}

// claudeFamilyAliases are the values Claude Code reports for the models that the
// ANTHROPIC_DEFAULT_*_MODEL variables name (T3 Code CLAUDE_CODE_FAMILY_ALIASES).
var claudeFamilyAliases = []string{"opus", "sonnet", "haiku", "fable"}

// claudeRoutedFamilyModel reports the model that ANTHROPIC_DEFAULT_*_MODEL points a family
// alias at, when Claude Code lists that model only as the family rows. It returns an empty
// string when the value is not a family alias, resolves to nothing, or resolves to a bundled
// catalog model (including a dated snapshot or a cloud-backend id), which keeps its own family
// row.
func claudeRoutedFamilyModel(slug, resolvedModel string) string {
	value := strings.ToLower(stripClaudeContextWindowSuffix(slug))
	resolved := stripClaudeContextWindowSuffix(resolvedModel)
	if resolved == "" || !slices.Contains(claudeFamilyAliases, value) {
		return ""
	}
	catalog := agentproto.BuiltInClaudeModels()
	lowered := strings.ToLower(resolved)
	if _, ok := agentproto.ResolveClaudeCatalogModel(catalog, lowered); ok {
		return ""
	}
	if _, ok := agentproto.ResolveClaudeCatalogModel(catalog, stripClaudeBackendDecoration(lowered)); ok {
		return ""
	}
	return resolved
}

func buildClaudeInitModelOption(m claudeInitProbeModel, slug, defaultResolved string) agentproto.ModelOption {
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
	bm, hasBuiltIn := agentproto.ResolveClaudeCatalogModel(agentproto.BuiltInClaudeModels(), slug)
	if !hasBuiltIn && strings.TrimSpace(m.ResolvedModel) != "" {
		bm, hasBuiltIn = agentproto.ResolveClaudeCatalogModel(agentproto.BuiltInClaudeModels(), m.ResolvedModel)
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

	opt := agentproto.ModelOption{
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
	return opt
}

func mergeClaudeInitSlashCommands(commands []claudeInitProbeCommand, out *agentproto.ClaudeCapabilitiesProbe) {
	// Merge slash commands preserving richer CLI descriptions/hints (including for `compact`) and inject `/usage-limits`.
	cmdIndex := map[string]int{"compact": 0}
	out.SlashCommands = []string{"compact"}
	out.SlashCommandDetails = []agentproto.ClaudeSlashCommand{{Name: "compact", Description: "Summarize conversation history to free context"}}
	for _, cmd := range commands {
		name := strings.TrimLeft(strings.TrimSpace(string(cmd.Name)), "/")
		if name == "" {
			continue
		}
		low := strings.ToLower(name)
		desc := strings.TrimSpace(string(cmd.Description))
		hint := strings.TrimSpace(string(cmd.ArgumentHint))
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
		out.SlashCommandDetails = append(out.SlashCommandDetails, agentproto.ClaudeSlashCommand{
			Name:         name,
			Description:  desc,
			ArgumentHint: hint,
		})
	}
	if _, exists := cmdIndex["usage-limits"]; !exists {
		out.SlashCommands = append(out.SlashCommands, "usage-limits")
		out.SlashCommandDetails = append(out.SlashCommandDetails, agentproto.ClaudeSlashCommand{
			Name:        "usage-limits",
			Description: "Inspect Claude usage quota and reset times",
		})
	}
	sort.Strings(out.SlashCommands[1:])
	sort.Slice(out.SlashCommandDetails[1:], func(i, j int) bool {
		return out.SlashCommandDetails[i+1].Name < out.SlashCommandDetails[j+1].Name
	})
}
