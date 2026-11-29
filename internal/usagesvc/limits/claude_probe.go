package limits

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"kong/internal/kongproto"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
)

func (m *Manager) claudeCLIUsageProbeDetailed(ctx context.Context) (usageRaw map[string]any, subType string, email string, status claudeCLIProbeStatus) {
	if m.getenv("CLAUDE_CLI_PROBE_DISABLE") == "1" {
		return nil, "", "", claudeCLIProbeUnsupported
	}
	bin := m.resolveClaudeProbeBinaryPath(ctx)
	if bin == "" {
		return nil, "", "", claudeCLIProbeUnsupported
	}

	probeCtx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()

	args := []string{
		"--output-format", "stream-json",
		"--input-format", "stream-json",
		"--verbose",
		"--no-session-persistence",
		"--allowedTools", "",
		"--setting-sources", "user,project,local",
		"--settings", `{"disableAllHooks":true}`,
		"--mcp-config", `{"mcpServers":{}}`,
	}
	if !claudeUsageHasManagedMCPConfig() {
		args = append(args, "--strict-mcp-config")
	}
	cmd := exec.CommandContext(probeCtx, bin, args...)
	hideCmdWindow(cmd)
	cmd.Env = m.buildClaudeProbeCommandEnv()
	cmd.Stderr = io.Discard

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, "", "", claudeCLIProbeFailed
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, "", "", claudeCLIProbeFailed
	}
	if err := cmd.Start(); err != nil {
		return nil, "", "", claudeCLIProbeFailed
	}
	defer func() {
		_ = stdin.Close()
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		_ = cmd.Wait()
	}()

	return readClaudeProbeControlStream(stdin, stdout)
}

func (m *Manager) resolveClaudeProbeBinaryPath(ctx context.Context) string {
	bin := m.claudeBin
	if bin == "" && m.claudeBinResolver != nil {
		bin = strings.TrimSpace(m.claudeBinResolver(ctx))
	}
	if bin == "" {
		bin = m.getenv("CLAUDE_BINARY_PATH")
	}
	if bin != "" {
		return bin
	}
	looked, err := exec.LookPath("claude")
	if err == nil {
		return looked
	}
	var candidates []string
	if runtime.GOOS == "windows" {
		if appData := strings.TrimSpace(m.getenv("APPDATA")); appData != "" {
			candidates = append(candidates,
				filepath.Join(appData, "npm", "claude.cmd"),
				filepath.Join(appData, "npm", "claude.exe"),
			)
		}
		if m.homeDir != "" {
			candidates = append(candidates,
				filepath.Join(m.homeDir, ".local", "bin", "claude.exe"),
				filepath.Join(m.homeDir, ".local", "bin", "claude.cmd"),
				filepath.Join(m.homeDir, "AppData", "Roaming", "npm", "claude.cmd"),
			)
		}
	} else {
		candidates = []string{
			filepath.Join(m.homeDir, ".local", "bin", "claude"),
			"/usr/local/bin/claude",
			"/opt/homebrew/bin/claude",
		}
	}
	for _, candidate := range candidates {
		if fi, stErr := os.Stat(candidate); stErr == nil && !fi.IsDir() {
			return candidate
		}
	}
	return ""
}

func (m *Manager) buildClaudeProbeCommandEnv() []string {
	// Check ~/.claude/settings.json before scrubbing inherited proxy vars.
	cfgDir := m.claudeConfigDir()
	explicitCfgDir := strings.TrimSpace(m.getenv("CLAUDE_CONFIG_DIR"))
	defaultCfgDir := ""
	if m.homeDir != "" {
		defaultCfgDir = filepath.Clean(filepath.Join(m.homeDir, ".claude"))
	}
	hasSettingsAuth := false
	hasSettingsBase := false
	if raw, err := os.ReadFile(filepath.Join(cfgDir, "settings.json")); err == nil {
		var st struct {
			Env map[string]string `json:"env"`
		}
		if json.Unmarshal(raw, &st) == nil {
			hasSettingsAuth = strings.TrimSpace(st.Env["ANTHROPIC_AUTH_TOKEN"]) != ""
			hasSettingsBase = strings.TrimSpace(st.Env["ANTHROPIC_BASE_URL"]) != ""
		}
	}

	baseEnv := os.Environ()
	stripKeys := map[string]bool{
		"CLAUDECODE":                    true,
		"CLAUDE_CODE_ENTRYPOINT":        true,
		"CLAUDE_CODE_SSE_PORT":          true,
		"CLAUDE_CODE_SESSION_ID":        true,
		"CLAUDE_CODE_ACTION":            true,
		"CLAUDE_CODE_GITHUB_EVENT_NAME": true,
		"CLAUDE_CODE_MODEL_CATALOG":     true,
		"CLAUDE_CODE_PARENT_SESSION_ID": true,
		"CLAUDE_CODE_REMOTE":            true,
		"CLAUDE_CODE_SIMPLE":            true,
		"CLAUDE_AGENT_SDK_VERSION":      true,
		"CLAUDE_CONFIG_DIR":             true,
		"ELECTRON_RUN_AS_NODE":          true,
		"FORCE_CODE_TERMINAL":           true,
	}
	filteredEnv := make([]string, 0, len(baseEnv)+8)
	for _, kv := range baseEnv {
		k, _, _ := strings.Cut(kv, "=")
		if stripKeys[k] {
			continue
		}
		if !hasSettingsAuth && k == "ANTHROPIC_AUTH_TOKEN" {
			continue
		}
		if !hasSettingsBase && k == "ANTHROPIC_BASE_URL" {
			continue
		}
		filteredEnv = append(filteredEnv, kv)
	}
	filteredEnv = append(filteredEnv,
		"MISE_OFFLINE=1",
		"CLAUDE_CODE_ENTRYPOINT=kong",
		"CLAUDE_CODE_AUTO_CONNECT_IDE=0",
		"CLAUDE_CODE_IDE_SKIP_AUTO_INSTALL=1",
		"ENABLE_CLAUDEAI_MCP_SERVERS=false",
	)
	// Only export CLAUDE_CONFIG_DIR for non-default custom directories: on macOS,
	// setting CLAUDE_CONFIG_DIR even to "~/.claude" makes Claude Code hash the path
	// and look up "Claude Code-credentials-<sha256[:8]>" instead of the default
	// "Claude Code-credentials" Keychain entry, reporting tokenSource="none".
	if explicitCfgDir != "" {
		resolvedCfg := filepath.Clean(m.expandPath(explicitCfgDir))
		if defaultCfgDir == "" || resolvedCfg != defaultCfgDir {
			filteredEnv = append(filteredEnv, "CLAUDE_CONFIG_DIR="+resolvedCfg)
		}
	}
	return filteredEnv
}

func readClaudeProbeControlStream(stdin io.Writer, stdout io.Reader) (usageRaw map[string]any, subType string, email string, status claudeCLIProbeStatus) {
	reqInit := `{"type":"control_request","request_id":"kong-init-1","request":{"subtype":"initialize"}}` + "\n"
	if _, err := io.WriteString(stdin, reqInit); err != nil {
		return nil, "", "", claudeCLIProbeFailed
	}

	type ctlResp struct {
		Type     string `json:"type"`
		Response struct {
			Subtype   string         `json:"subtype"`
			RequestID string         `json:"request_id"`
			Response  map[string]any `json:"response"`
		} `json:"response"`
	}

	sc := bufio.NewScanner(stdout)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	sentUsage := false
	for sc.Scan() {
		var msg ctlResp
		if json.Unmarshal(sc.Bytes(), &msg) != nil || msg.Type != "control_response" {
			continue
		}
		if msg.Response.RequestID == "kong-init-1" {
			if msg.Response.Subtype != "success" {
				return nil, "", "", claudeCLIProbeFailed
			}
			if acct, okA := msg.Response.Response["account"].(map[string]any); okA {
				email, _ = acct["email"].(string)
				subType, _ = acct["subscriptionType"].(string)
				tokSrc, _ := acct["tokenSource"].(string)
				apiProv, _ := acct["apiProvider"].(string)
				if apiProv != "" && apiProv != "firstParty" {
					return nil, "", "", claudeCLIProbeUnsupported
				}
				if claudeTokenSourceIsNonOAuth(tokSrc, subType) {
					return nil, "", "", claudeCLIProbeUnsupported
				}
			}
			if !sentUsage {
				sentUsage = true
				reqUsage := `{"type":"control_request","request_id":"kong-usage-1","request":{"subtype":"get_usage","skipBehaviors":true,"skip_behaviors":true}}` + "\n"
				if _, err := io.WriteString(stdin, reqUsage); err != nil {
					return nil, subType, email, claudeCLIProbeFailed
				}
			}
			continue
		}
		if msg.Response.RequestID == "kong-usage-1" {
			if msg.Response.Subtype != "success" {
				return nil, subType, email, claudeCLIProbeFailed
			}
			avail, _ := msg.Response.Response["rate_limits_available"].(bool)
			if !avail {
				return nil, subType, email, claudeCLIProbeUnsupported
			}
			rl, _ := msg.Response.Response["rate_limits"].(map[string]any)
			if sub, okS := msg.Response.Response["subscription_type"].(string); okS && sub != "" {
				subType = sub
			}
			return rl, subType, email, claudeCLIProbeOK
		}
	}
	return nil, subType, email, claudeCLIProbeFailed
}

func claudePlanDisplay(subType string) string {
	norm := strings.ToLower(strings.TrimSpace(subType))
	compact := strings.NewReplacer("_", "", "-", "", " ", "").Replace(norm)
	switch compact {
	case "pro", "claudepro", "claudeprosubscription":
		return "Pro"
	case "max5", "max5x", "claudemax5x", "claudemax5xsubscription":
		return "Max 5x"
	case "max20", "max20x", "claudemax20x", "claudemax20xsubscription":
		return "Max 20x"
	case "max", "claudemax", "claudemaxsubscription":
		return "Max"
	case "ultra", "claudeultra":
		return "Ultra"
	case "team", "claudeteam":
		return "Team"
	case "enterprise", "claudeenterprise":
		return "Enterprise"
	case "":
		return ""
	default:
		if len(subType) == 1 {
			return strings.ToUpper(subType)
		}
		return strings.ToUpper(subType[:1]) + subType[1:]
	}
}

func (m *Manager) probeClaudeLimits(ctx context.Context, refresh bool) []kongproto.ProviderAccountLimits {
	if m.getenv("CLAUDE_USAGE_LIMITS_DISABLE") == "1" {
		return nil
	}
	if m.isClaudeNonOfficialChannel() {
		m.mu.Lock()
		m.claude.lastLimits = nil
		m.claude.limitsAt = time.Time{}
		m.mu.Unlock()
		return nil
	}
	now := m.now().UTC()
	checkedAt := now.Format(time.RFC3339)

	m.mu.Lock()
	allowNet := m.allowNetworkFetch || m.httpClient != nil || m.claudeBin != ""
	client := m.httpClient
	if !refresh && !m.claude.limitsAt.IsZero() && now.Sub(m.claude.limitsAt) < claudeLimitsCacheTTL && m.claude.lastLimits != nil {
		cached := append([]kongproto.ProviderAccountLimits(nil), m.claude.lastLimits...)
		m.mu.Unlock()
		return cached
	}
	m.mu.Unlock()

	if !allowNet {
		return nil
	}
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}

	email, orgUUID, _ := m.claudeAccountMeta()
	token := m.claudeDirectOAuthToken()
	baseURL := m.claudeAPIBase()

	var usageMap map[string]any
	var subType string
	var credits *kongproto.ResetCredits
	var probeErr string

	if token != "" {
		cliVer := m.effectiveClaudeCLIVersion(ctx)
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/api/oauth/usage", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("anthropic-beta", "oauth-2025-04-20")
		req.Header.Set("User-Agent", "claude-code/"+cliVer)
		resp, err := client.Do(req)
		if err != nil {
			probeErr = err.Error()
		} else {
			raw, _ := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
			_ = resp.Body.Close()
			if resp.StatusCode >= 200 && resp.StatusCode < 300 {
				_ = json.Unmarshal(raw, &usageMap)
			} else {
				probeErr = fmt.Sprintf("Claude usage HTTP %d", resp.StatusCode)
			}
		}

		// Cedar ember reset credits endpoint
		if usageMap != nil {
			cReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/api/oauth/usage?cedar_ember=1&skip_spend=1", nil)
			cReq.Header.Set("Authorization", "Bearer "+token)
			cReq.Header.Set("anthropic-beta", "oauth-2025-04-20")
			cReq.Header.Set("User-Agent", "claude-cli/"+cliVer+" (external, cli)")
			if cResp, cErr := client.Do(cReq); cErr == nil {
				cRaw, _ := io.ReadAll(io.LimitReader(cResp.Body, 1<<20))
				_ = cResp.Body.Close()
				if cResp.StatusCode >= 200 && cResp.StatusCode < 300 {
					var cBody map[string]any
					if json.Unmarshal(cRaw, &cBody) == nil {
						credits = claudeResetCreditsFromBlock(cBody["cedar_ember"], now)
					}
				}
			}
		}
	} else {
		cliUsage, cliSub, cliEmail, status := m.claudeCLIUsageProbeDetailed(ctx)
		switch status {
		case claudeCLIProbeOK:
			usageMap = cliUsage
			subType = cliSub
			if email == "" && cliEmail != "" {
				email = cliEmail
			}
		case claudeCLIProbeUnsupported:
			m.mu.Lock()
			m.claude.lastLimits = nil
			m.claude.limitsAt = time.Time{}
			m.mu.Unlock()
			return nil
		default:
			if email == "" && cliEmail != "" {
				email = cliEmail
			}
			if email == "" {
				return nil
			}
			probeErr = "Claude CLI usage probe failed"
		}
	}

	if usageMap == nil {
		if email == "" {
			return nil
		}
		out := []kongproto.ProviderAccountLimits{{
			Driver:            kongproto.ProviderClaude,
			AccountKey:        email,
			Email:             email,
			WorkspaceID:       orgUUID,
			CheckedAt:         checkedAt,
			UnavailableReason: "probeFailed",
			Message:           probeErr,
		}}
		m.mu.Lock()
		m.claude.lastLimits = out
		m.claude.limitsAt = now
		m.mu.Unlock()
		return out
	}

	windows, zeroCap := claudeUsageToWindows(usageMap)
	if len(windows) == 0 && !zeroCap {
		return nil
	}
	if credits == nil && usageMap["cedar_ember"] != nil {
		credits = claudeResetCreditsFromBlock(usageMap["cedar_ember"], now)
	}
	acctKey := email
	if acctKey == "" {
		acctKey = "claude-default"
	}
	acct := kongproto.ProviderAccountLimits{
		Driver:       kongproto.ProviderClaude,
		AccountKey:   acctKey,
		Email:        email,
		WorkspaceID:  orgUUID,
		AuthMode:     "oauth",
		PlanType:     claudePlanDisplay(subType),
		CheckedAt:    checkedAt,
		Windows:      windows,
		ResetCredits: credits,
		ZeroSpendCap: zeroCap,
		Redeemable:   credits != nil && credits.NextCreditID != "" && token != "",
	}
	out := []kongproto.ProviderAccountLimits{acct}
	m.mu.Lock()
	m.claude.lastLimits = out
	m.claude.limitsAt = now
	m.mu.Unlock()
	return out
}

var claudeCLIVerRE = regexp.MustCompile(`\b(\d+\.\d+\.\d+)\b`)

func (m *Manager) effectiveClaudeCLIVersion(ctx context.Context) string {
	m.mu.Lock()
	cached := m.claude.probedCLIVer
	bin := m.claudeBin
	m.mu.Unlock()
	if cached != "" {
		return cached
	}
	if bin != "" {
		vCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		cmd := exec.CommandContext(vCtx, bin, "--version")
		hideCmdWindow(cmd)
		out, err := cmd.CombinedOutput()
		cancel()
		if err == nil {
			if match := claudeCLIVerRE.FindStringSubmatch(string(out)); len(match) == 2 {
				m.mu.Lock()
				m.claude.probedCLIVer = match[1]
				m.mu.Unlock()
				return match[1]
			}
		}
	}
	return claudeUsageCLIVersion
}

// Note: caller ConsumeResetCredit already holds m.redeemMu.
func (m *Manager) consumeClaudeResetCredit(ctx context.Context, creditID, requestID string) (kongproto.ConsumeResetCreditResult, error) {
	cfgDir := filepath.Clean(m.claudeConfigDir())
	creditID = strings.TrimSpace(creditID)
	m.mu.Lock()
	var knownCredits *kongproto.ResetCredits
	for _, acct := range m.claude.lastLimits {
		if acct.Driver == kongproto.ProviderClaude && acct.ResetCredits != nil {
			knownCredits = acct.ResetCredits
			break
		}
	}
	m.mu.Unlock()
	if creditID == "" && knownCredits != nil {
		creditID = strings.TrimSpace(knownCredits.NextCreditID)
	}
	if creditID == "" {
		return kongproto.ConsumeResetCreditResult{Outcome: "noCredit"}, nil
	}
	if knownCredits != nil && len(knownCredits.Options) > 0 {
		validOpt := false
		for _, opt := range knownCredits.Options {
			if opt.CreditID == creditID {
				validOpt = true
				break
			}
		}
		if !validOpt && knownCredits.NextCreditID != creditID {
			return kongproto.ConsumeResetCreditResult{Outcome: "noCredit"}, nil
		}
	}

	// Idempotency coordinator scoped per configDir + creditID (matching T3 Code ResetCreditCoordinator):
	// reuse the same request_id across retries after unsettled failures, and clear it once settled.
	pendingKey := cfgDir + "\x00" + creditID
	m.mu.Lock()
	if m.claude.pendingRedeemReqs == nil {
		m.claude.pendingRedeemReqs = make(map[string]string)
	}
	if prevReq := m.claude.pendingRedeemReqs[pendingKey]; prevReq != "" {
		requestID = prevReq
	} else if requestID != "" {
		m.claude.pendingRedeemReqs[pendingKey] = requestID
	}
	m.mu.Unlock()

	clearPending := func() {
		m.mu.Lock()
		delete(m.claude.pendingRedeemReqs, pendingKey)
		m.mu.Unlock()
	}
	invalidateLimits := func() {
		m.mu.Lock()
		m.claude.limitsAt = time.Time{}
		m.mu.Unlock()
	}

	if !claudeGrantIDRE.MatchString(creditID) || !claudeRequestIDRE.MatchString(requestID) {
		clearPending()
		return kongproto.ConsumeResetCreditResult{}, errors.New("Claude returned a malformed reset credit.")
	}
	token := m.claudeDirectOAuthToken()
	_, orgUUID, _ := m.claudeAccountMeta()
	if token == "" || orgUUID == "" {
		clearPending()
		return kongproto.ConsumeResetCreditResult{}, errors.New("Sign in to Claude again to redeem resets.")
	}
	client := m.httpClient
	if client == nil {
		client = &http.Client{Timeout: 25 * time.Second}
	}
	cliVer := m.effectiveClaudeCLIVersion(ctx)
	endpoint := m.claudeAPIBase() + "/api/organizations/" + url.PathEscape(orgUUID) + "/reset_rate_limits"
	body, _ := json.Marshal(map[string]string{
		"program":    "cedar_ember",
		"grant_id":   creditID,
		"request_id": requestID,
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		clearPending()
		return kongproto.ConsumeResetCreditResult{}, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("anthropic-beta", "oauth-2025-04-20")
	req.Header.Set("User-Agent", "claude-cli/"+cliVer+" (external, cli)")
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		// Unsettled network error: retain request_id for idempotent retry.
		return kongproto.ConsumeResetCreditResult{}, errors.New("Claude could not redeem the reset.")
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusTooManyRequests {
		clearPending()
		return kongproto.ConsumeResetCreditResult{}, errors.New("Claude is rate limiting resets. Try again soon.")
	}
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		clearPending()
		return kongproto.ConsumeResetCreditResult{}, errors.New("Sign in to Claude again to redeem resets.")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return kongproto.ConsumeResetCreditResult{}, errors.New("Claude could not redeem the reset.")
	}
	var resBody struct {
		Result string `json:"result"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&resBody); err != nil {
		return kongproto.ConsumeResetCreditResult{}, errors.New("Claude could not redeem the reset.")
	}
	switch resBody.Result {
	case "reset":
		clearPending()
		invalidateLimits()
		// Post-redemption confirmation refresh (up to 4 attempts, 1s backoff) so limits reflect the reset.
		m.refreshClaudeLimitsAfterRedemption(ctx)
		return kongproto.ConsumeResetCreditResult{Outcome: "reset"}, nil
	case "not_limited":
		clearPending()
		invalidateLimits()
		return kongproto.ConsumeResetCreditResult{Outcome: "nothingToReset"}, nil
	case "already_used":
		clearPending()
		invalidateLimits()
		return kongproto.ConsumeResetCreditResult{Outcome: "alreadyRedeemed"}, nil
	case "ineligible":
		clearPending()
		invalidateLimits()
		return kongproto.ConsumeResetCreditResult{Outcome: "noCredit"}, nil
	case "cooldown":
		clearPending()
		return kongproto.ConsumeResetCreditResult{}, errors.New("Claude resets are cooling down. Try again later.")
	default:
		// Unconfirmed: keep request_id so retry is idempotent.
		return kongproto.ConsumeResetCreditResult{}, errors.New("Claude could not confirm the reset. If you are still limited in a moment, try again.")
	}
}

func (m *Manager) refreshClaudeLimitsAfterRedemption(ctx context.Context) {
	if ctx == nil || ctx.Err() != nil {
		return
	}
	for attempt := 0; attempt < 4; attempt++ {
		lims := m.probeClaudeLimits(ctx, true)
		if len(lims) > 0 {
			stillExhausted := false
			for _, w := range lims[0].Windows {
				if (w.ID == "five_hour" || w.ID == "seven_day") && w.UsedPercent >= 100 {
					stillExhausted = true
					break
				}
			}
			if !stillExhausted {
				return
			}
		}
		if attempt == 3 {
			return
		}
		t := time.NewTimer(time.Second)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-t.C:
		}
	}
}
