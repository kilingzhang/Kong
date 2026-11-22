//go:build !ios && !android

package agentsvc

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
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
	claudeProbeTimeout = 20 * time.Second
	claudeProbeTTL     = 5 * time.Minute
)

var claudeEffortRank = map[string]int{
	"low":    1,
	"medium": 2,
	"high":   3,
	"xhigh":  4,
	"max":    5,
}

func claudeHasManagedMCPConfig() bool {
	var p string
	switch runtime.GOOS {
	case "darwin":
		p = "/Library/Application Support/ClaudeCode/managed-mcp.json"
	case "windows":
		p = `C:\Program Files\ClaudeCode\managed-mcp.json`
	default:
		p = "/etc/claude-code/managed-mcp.json"
	}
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

func buildClaudeProbeEnv(baseEnv []string, configDir string) []string {
	if baseEnv == nil {
		baseEnv = os.Environ()
	}
	out := make([]string, 0, len(baseEnv)+8)
	for _, kv := range baseEnv {
		k, _, ok := strings.Cut(kv, "=")
		if !ok || k == "" || claudeProbeStripVars[k] {
			continue
		}
		if strings.HasPrefix(k, "ANTHROPIC_") {
			continue
		}
		if k == "CLAUDE_CONFIG_DIR" && strings.TrimSpace(configDir) != "" {
			continue
		}
		out = append(out, kv)
	}
	out = append(out,
		"CLAUDE_CODE_ENTRYPOINT=kong",
		"ENABLE_CLAUDEAI_MCP_SERVERS=false",
		"CLAUDE_CODE_AUTO_CONNECT_IDE=0",
		"CLAUDE_CODE_IDE_SKIP_AUTO_INSTALL=1",
	)
	if dir := strings.TrimSpace(configDir); dir != "" {
		out = append(out, "CLAUDE_CONFIG_DIR="+dir)
	}
	return out
}

func readClaudeSettingsBaseURL(configDir, cwd string) string {
	var paths []string
	if dir := strings.TrimSpace(configDir); dir != "" {
		paths = append(paths, filepath.Join(dir, "settings.json"))
	}
	if c := strings.TrimSpace(cwd); c != "" {
		paths = append(paths,
			filepath.Join(c, ".claude", "settings.json"),
			filepath.Join(c, ".claude", "settings.local.json"),
		)
	}
	baseURL := ""
	for _, p := range paths {
		raw, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		var doc struct {
			Env map[string]string `json:"env"`
		}
		if json.Unmarshal(raw, &doc) == nil {
			if u := strings.TrimSpace(doc.Env["ANTHROPIC_BASE_URL"]); u != "" {
				baseURL = u
			}
		}
	}
	return baseURL
}

func customClaudeEndpointOrigin(rawURL string) string {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return ""
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return ""
	}
	host := strings.ToLower(u.Hostname())
	if host == "api.anthropic.com" || host == "claude.ai" {
		return ""
	}
	return u.Scheme + "://" + u.Host
}

func readClaudeOrgIDFromConfig(configDir string) string {
	home, _ := os.UserHomeDir()
	var candidates []string
	if strings.TrimSpace(configDir) != "" {
		candidates = append(candidates, filepath.Join(configDir, ".claude.json"))
	}
	if home != "" {
		candidates = append(candidates, filepath.Join(home, ".claude.json"))
	}
	for _, p := range candidates {
		raw, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		var doc struct {
			OAuthAccount *struct {
				OrganizationUUID string `json:"organizationUuid"`
			} `json:"oauthAccount"`
		}
		if json.Unmarshal(raw, &doc) == nil && doc.OAuthAccount != nil {
			if id := strings.TrimSpace(doc.OAuthAccount.OrganizationUUID); id != "" {
				return id
			}
		}
	}
	return ""
}

// defaultProbeClaudeCapabilities performs a zero-token local Claude Code CLI initialization handshake
// (matching T3 Code ClaudeProvider.probeClaudeCapabilities): never sends a user prompt, disables hooks
// and MCP servers, and collects account info, dynamic models, slash commands, and effort caps.
func defaultProbeClaudeCapabilities(ctx context.Context, binaryPath, configDir string, baseEnv []string) (ClaudeCapabilitiesProbe, error) {
	bin := strings.TrimSpace(binaryPath)
	if bin == "" {
		return ClaudeCapabilitiesProbe{}, errors.New("claude binary path is empty")
	}
	probeCtx, cancel := context.WithTimeout(ctx, claudeProbeTimeout)
	defer cancel()

	args := []string{
		"--input-format", "stream-json",
		"--output-format", "stream-json",
		"--verbose",
		"--no-session-persistence",
		"--settings", `{"disableAllHooks":true}`,
		"--mcp-config", `{"mcpServers":{}}`,
	}
	if !claudeHasManagedMCPConfig() {
		args = append(args, "--strict-mcp-config")
	}

	spawnCmd, spawnArgs, _ := buildEnvChdirTrampoline(bin, args, "")
	cmd := exec.CommandContext(probeCtx, spawnCmd, spawnArgs...)
	cmd.Env = buildClaudeProbeEnv(baseEnv, configDir)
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
	defer func() {
		_ = stdin.Close()
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		_ = cmd.Wait()
	}()

	initReq := `{"type":"control_request","request_id":"kong-probe-init","request":{"subtype":"initialize"}}` + "\n"
	if _, err := io.WriteString(stdin, initReq); err != nil {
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

	var (
		out         ClaudeCapabilitiesProbe
		gotInit     bool
		gotSettings bool
		gotUsage    bool
		subDeadline *time.Timer
	)
	defer func() {
		if subDeadline != nil {
			subDeadline.Stop()
		}
	}()

	sc := bufio.NewScanner(stdout)
	sc.Buffer(make([]byte, 0, 64*1024), 8*1024*1024)
	for sc.Scan() {
		line := sc.Bytes()
		if len(line) == 0 || line[0] != '{' {
			continue
		}
		var msg ctlResp
		if json.Unmarshal(line, &msg) != nil || msg.Type != "control_response" {
			continue
		}
		switch msg.Response.RequestID {
		case "kong-probe-init":
			if msg.Response.Subtype != "success" {
				errMsg := strings.TrimSpace(msg.Response.Error)
				if errMsg == "" {
					errMsg = "claude initialize probe failed"
				}
				return ClaudeCapabilitiesProbe{}, errors.New(errMsg)
			}
			gotInit = true
			parseClaudeInitProbeResponse(msg.Response.Response, &out)
			// Request get_settings and get_usage in parallel (matching T3 Code ClaudeProvider).
			settingsReq := `{"type":"control_request","request_id":"kong-probe-settings","request":{"subtype":"get_settings"}}` + "\n"
			if _, wErr := io.WriteString(stdin, settingsReq); wErr != nil {
				gotSettings = true
			}
			usageReq := `{"type":"control_request","request_id":"kong-probe-usage","request":{"subtype":"get_usage","skip_behaviors":true}}` + "\n"
			if _, wErr := io.WriteString(stdin, usageReq); wErr != nil {
				gotUsage = true
			}
			// Soft cap for optional get_settings/get_usage so slow network usage never blocks initialize.
			subDeadline = time.AfterFunc(6*time.Second, func() {
				_ = stdin.Close()
				if cmd.Process != nil {
					_ = cmd.Process.Kill()
				}
			})

		case "kong-probe-settings":
			gotSettings = true
			if msg.Response.Subtype == "success" {
				parseClaudeSettingsProbeResponse(msg.Response.Response, &out)
			}

		case "kong-probe-usage":
			gotUsage = true
			if msg.Response.Subtype == "success" {
				parseClaudeUsageProbeResponse(msg.Response.Response, &out)
			}
		}
		if gotInit && gotSettings && gotUsage {
			break
		}
	}
	if !gotInit {
		if probeCtx.Err() != nil {
			return ClaudeCapabilitiesProbe{}, probeCtx.Err()
		}
		return ClaudeCapabilitiesProbe{}, errors.New("claude capability probe ended before initialize completed")
	}

	out.WorkspaceID = readClaudeOrgIDFromConfig(configDir)
	if baseURL := readClaudeSettingsBaseURL(configDir, ""); baseURL != "" {
		out.CustomEndpoint = customClaudeEndpointOrigin(baseURL)
	}
	if out.CustomEndpoint == "" {
		for _, kv := range baseEnv {
			if k, v, ok := strings.Cut(kv, "="); ok && k == "ANTHROPIC_BASE_URL" {
				out.CustomEndpoint = customClaudeEndpointOrigin(v)
				break
			}
		}
	}
	if out.UsageLimits != nil {
		if out.Email != "" && out.UsageLimits.Email == "" {
			out.UsageLimits.Email = out.Email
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
			Name string `json:"name"`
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
			if _, exists := out.ModelRoutes[firstParty]; !exists {
				out.ModelRoutes[firstParty] = stripClaudeContextWindowSuffix(slug)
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
				// Match T3 Code withUltracodeToggle: normalize ultracode out of effort slider into xhigh + tier marker.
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
		if (m.SupportsFastMode != nil && *m.SupportsFastMode) || strings.Contains(strings.ToLower(slug), "opus-4-6") || strings.Contains(strings.ToLower(slug), "sonnet-4-6") {
			tiers = append(tiers, "fast")
		}
		if hasUltracode {
			tiers = append(tiers, "ultracode")
		}
		isDef := defaultResolved != "" && (strings.EqualFold(slug, defaultResolved) || strings.EqualFold(strings.TrimSpace(m.ResolvedModel), defaultResolved))
		defEff := ""
		if len(efforts) > 0 {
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
		out.Models = append(out.Models, ModelOption{
			ID:                     slug,
			Model:                  slug,
			DisplayName:            display,
			IsDefault:              isDef,
			DefaultReasoningEffort: defEff,
			SupportedEfforts:       efforts,
			InputModalities:        []string{"text", "image"},
			ServiceTiers:           tiers,
		})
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

	seenCmds := map[string]bool{"compact": true}
	out.SlashCommands = []string{"compact"}
	for _, cmd := range init.Commands {
		name := strings.TrimLeft(strings.TrimSpace(cmd.Name), "/")
		if name == "" {
			continue
		}
		low := strings.ToLower(name)
		if seenCmds[low] {
			continue
		}
		seenCmds[low] = true
		out.SlashCommands = append(out.SlashCommands, name)
	}
	sort.Strings(out.SlashCommands[1:])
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
	applyCap := func(settings map[string]any) {
		if settings == nil {
			return
		}
		if rawMax, ok := settings["maxEffortLevel"].(string); ok {
			lvl := strings.ToLower(strings.TrimSpace(rawMax))
			if claudeEffortRank[lvl] > 0 {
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
				if out.EffortCaps == nil {
					out.EffortCaps = make(map[string]string)
				}
				if prev := out.EffortCaps[modelKey]; prev == "" || claudeEffortRank[lvl] < claudeEffortRank[prev] {
					out.EffortCaps[modelKey] = lvl
				}
			}
		}
	}
	if len(parsed.Sources) > 0 {
		for _, src := range parsed.Sources {
			applyCap(src.Settings)
		}
	} else {
		applyCap(parsed.Effective)
	}
}

func applyClaudeEffortCaps(models []ModelOption, globalCap string, perModel map[string]string) []ModelOption {
	if globalCap == "" && len(perModel) == 0 {
		return models
	}
	out := make([]ModelOption, len(models))
	for i, m := range models {
		cp := m
		maxRank := 0
		if r := claudeEffortRank[globalCap]; r > 0 {
			maxRank = r
		}
		if capStr := perModel[m.Model]; capStr != "" {
			if r := claudeEffortRank[capStr]; r > 0 && (maxRank == 0 || r < maxRank) {
				maxRank = r
			}
		}
		if maxRank > 0 && len(m.SupportedEfforts) > 0 {
			filtered := make([]string, 0, len(m.SupportedEfforts))
			for _, e := range m.SupportedEfforts {
				if r := claudeEffortRank[strings.ToLower(e)]; r == 0 || r <= maxRank {
					filtered = append(filtered, e)
				}
			}
			cp.SupportedEfforts = filtered
			if len(filtered) > 0 {
				if r := claudeEffortRank[strings.ToLower(cp.DefaultReasoningEffort)]; r > maxRank {
					cp.DefaultReasoningEffort = filtered[len(filtered)-1]
				}
			}
		}
		out[i] = cp
	}
	return out
}

func mergeClaudeModels(probed []ModelOption, customModels []string, globalCap string, perModel map[string]string) []ModelOption {
	var base []ModelOption
	if len(probed) > 0 {
		base = append(base, probed...)
	} else {
		base = BuiltInClaudeModels()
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
			DefaultReasoningEffort: "high",
			SupportedEfforts:       []string{"low", "medium", "high", "max"},
			InputModalities:        []string{"text", "image"},
			ServiceTiers:           []string{"standard"},
		})
	}
	return applyClaudeEffortCaps(base, globalCap, perModel)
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
	if json.Unmarshal(raw, &resp) != nil || !resp.RateLimitsAvailable || resp.RateLimits == nil {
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

var claudeModelMinVersions = []ClaudeUpdateRequiredModel{
	{Slug: "claude-opus-4-6", Name: "Claude Opus 4.6", MinVersion: "2.1.0"},
	{Slug: "claude-sonnet-4-6", Name: "Claude Sonnet 4.6", MinVersion: "2.1.0"},
}

func compareSimpleSemver(a, b string) int {
	parse := func(s string) [3]int {
		clean := strings.TrimPrefix(strings.TrimSpace(s), "v")
		if idx := strings.IndexAny(clean, " -+"); idx > 0 {
			clean = clean[:idx]
		}
		parts := strings.Split(clean, ".")
		var out [3]int
		for i := 0; i < 3 && i < len(parts); i++ {
			n, _ := strconv.Atoi(parts[i])
			out[i] = n
		}
		return out
	}
	pa, pb := parse(a), parse(b)
	for i := 0; i < 3; i++ {
		if pa[i] < pb[i] {
			return -1
		}
		if pa[i] > pb[i] {
			return 1
		}
	}
	return 0
}

// ResolveClaudeUpdateRequiredModels returns newer built-in models that require upgrading the local Claude CLI.
func ResolveClaudeUpdateRequiredModels(version string) []ClaudeUpdateRequiredModel {
	v := strings.TrimSpace(version)
	if v == "" {
		return nil
	}
	var out []ClaudeUpdateRequiredModel
	for _, m := range claudeModelMinVersions {
		if compareSimpleSemver(v, m.MinVersion) < 0 {
			out = append(out, m)
		}
	}
	return out
}

// FormatClaudeVersionUpgradeMessage builds a concise upgrade advisory when the local CLI is older
// than the minimum version required by newer Claude models (matching T3 Code ClaudeModelCatalog.ts).
func FormatClaudeVersionUpgradeMessage(version string) string {
	reqs := ResolveClaudeUpdateRequiredModels(version)
	if len(reqs) == 0 {
		return ""
	}
	highest := reqs[0].MinVersion
	names := make([]string, 0, len(reqs))
	for _, r := range reqs {
		names = append(names, r.Name)
		if compareSimpleSemver(r.MinVersion, highest) > 0 {
			highest = r.MinVersion
		}
	}
	return "Update Claude Code CLI to v" + highest + "+ to unlock " + strings.Join(names, ", ") + "."
}
