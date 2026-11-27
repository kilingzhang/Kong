package usagesvc

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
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

func (s *Service) claudeCLIUsageProbeDetailed(ctx context.Context) (usageRaw map[string]any, subType string, email string, status claudeCLIProbeStatus) {
	if s.getenv("CLAUDE_CLI_PROBE_DISABLE") == "1" {
		return nil, "", "", claudeCLIProbeUnsupported
	}
	bin := s.resolveClaudeProbeBinaryPath(ctx)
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
	cmd.Env = s.buildClaudeProbeCommandEnv()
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

func (s *Service) resolveClaudeProbeBinaryPath(ctx context.Context) string {
	bin := s.claudeBin
	if bin == "" && s.claudeBinResolver != nil {
		bin = strings.TrimSpace(s.claudeBinResolver(ctx))
	}
	if bin == "" {
		bin = s.getenv("CLAUDE_BINARY_PATH")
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
		if appData := strings.TrimSpace(s.getenv("APPDATA")); appData != "" {
			candidates = append(candidates,
				filepath.Join(appData, "npm", "claude.cmd"),
				filepath.Join(appData, "npm", "claude.exe"),
			)
		}
		if s.homeDir != "" {
			candidates = append(candidates,
				filepath.Join(s.homeDir, ".local", "bin", "claude.exe"),
				filepath.Join(s.homeDir, ".local", "bin", "claude.cmd"),
				filepath.Join(s.homeDir, "AppData", "Roaming", "npm", "claude.cmd"),
			)
		}
	} else {
		candidates = []string{
			filepath.Join(s.homeDir, ".local", "bin", "claude"),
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

func (s *Service) buildClaudeProbeCommandEnv() []string {
	// Check ~/.claude/settings.json before scrubbing inherited proxy vars.
	cfgDir := s.claudeConfigDir()
	explicitCfgDir := strings.TrimSpace(s.getenv("CLAUDE_CONFIG_DIR"))
	defaultCfgDir := ""
	if s.homeDir != "" {
		defaultCfgDir = filepath.Clean(filepath.Join(s.homeDir, ".claude"))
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
		resolvedCfg := filepath.Clean(s.expandPath(explicitCfgDir))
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

func (s *Service) probeClaudeLimits(ctx context.Context, refresh bool) []ProviderAccountLimits {
	if s.getenv("CLAUDE_USAGE_LIMITS_DISABLE") == "1" {
		return nil
	}
	if s.isClaudeNonOfficialChannel() {
		s.mu.Lock()
		s.quotas.claudeLastLimits = nil
		s.quotas.claudeLimitsAt = time.Time{}
		s.mu.Unlock()
		return nil
	}
	now := s.now().UTC()
	checkedAt := now.Format(time.RFC3339)

	s.mu.Lock()
	allowNet := s.allowNetworkFetch || s.httpClient != nil || s.claudeBin != ""
	client := s.httpClient
	if !refresh && !s.quotas.claudeLimitsAt.IsZero() && now.Sub(s.quotas.claudeLimitsAt) < claudeLimitsCacheTTL && s.quotas.claudeLastLimits != nil {
		cached := append([]ProviderAccountLimits(nil), s.quotas.claudeLastLimits...)
		s.mu.Unlock()
		return cached
	}
	s.mu.Unlock()

	if !allowNet {
		return nil
	}
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}

	email, orgUUID, _ := s.claudeAccountMeta()
	token := s.claudeDirectOAuthToken()
	baseURL := s.claudeAPIBase()

	var usageMap map[string]any
	var subType string
	var credits *ResetCredits
	var probeErr string

	if token != "" {
		cliVer := s.effectiveClaudeCLIVersion(ctx)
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
		cliUsage, cliSub, cliEmail, status := s.claudeCLIUsageProbeDetailed(ctx)
		switch status {
		case claudeCLIProbeOK:
			usageMap = cliUsage
			subType = cliSub
			if email == "" && cliEmail != "" {
				email = cliEmail
			}
		case claudeCLIProbeUnsupported:
			s.mu.Lock()
			s.quotas.claudeLastLimits = nil
			s.quotas.claudeLimitsAt = time.Time{}
			s.mu.Unlock()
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
		out := []ProviderAccountLimits{{
			Driver:            ProviderClaude,
			AccountKey:        email,
			Email:             email,
			WorkspaceID:       orgUUID,
			CheckedAt:         checkedAt,
			UnavailableReason: "probeFailed",
			Message:           probeErr,
		}}
		s.mu.Lock()
		s.quotas.claudeLastLimits = out
		s.quotas.claudeLimitsAt = now
		s.mu.Unlock()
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
	acct := ProviderAccountLimits{
		Driver:       ProviderClaude,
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
	out := []ProviderAccountLimits{acct}
	s.mu.Lock()
	s.quotas.claudeLastLimits = out
	s.quotas.claudeLimitsAt = now
	s.mu.Unlock()
	return out
}

func (s *Service) effectiveClaudeCLIVersion(ctx context.Context) string {
	s.mu.Lock()
	cached := s.quotas.claudeProbedCLIVer
	bin := s.claudeBin
	s.mu.Unlock()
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
			re := regexp.MustCompile(`\b(\d+\.\d+\.\d+)\b`)
			if m := re.FindStringSubmatch(string(out)); len(m) == 2 {
				s.mu.Lock()
				s.quotas.claudeProbedCLIVer = m[1]
				s.mu.Unlock()
				return m[1]
			}
		}
	}
	return claudeUsageCLIVersion
}

// WindowLimitsModel reports whether a Claude rate-limit window restricts `modelID`
// (matching T3 Code claudeUsageLimits.ts `windowLimitsModel`): generic windows (`five_hour`,
// `seven_day`, `monthly_spend`) apply to every model, whereas model-scoped weekly buckets
// (`seven_day_opus`, `seven_day_sonnet`, `seven_day_fable`, etc.) only block matching models.
func WindowLimitsModel(windowID, modelID string) bool {
	wid := strings.ToLower(strings.TrimSpace(windowID))
	if wid == "" || wid == "five_hour" || wid == "seven_day" || wid == "monthly_spend" {
		return true
	}
	if !strings.HasPrefix(wid, "seven_day_") {
		return true
	}
	scope := strings.TrimPrefix(wid, "seven_day_")
	if scope == "" || scope == "all" || scope == "overall" {
		return true
	}
	m := strings.ToLower(strings.TrimSpace(modelID))
	if m == "" {
		return false
	}
	// Normalize punctuation so "claude-opus-4-6" matches "opus" or "opus_4_6".
	normModel := strings.NewReplacer("-", "_", ".", "_", "/", "_").Replace(m)
	return strings.Contains(normModel, scope)
}

// HubPoolResetAt computes the earliest recovery timestamp across a pool of routed accounts
// when all accounts matching `modelID` are currently rate-limited (matching T3 Code `hubPoolResetAt`).
func HubPoolResetAt(accounts []ProviderAccountLimits, modelID string, now time.Time) string {
	var earliest time.Time
	for _, acct := range accounts {
		var acctReset time.Time
		acctLimited := false
		for _, w := range acct.Windows {
			if w.UsedPercent < 100 || !WindowLimitsModel(w.ID, modelID) {
				continue
			}
			acctLimited = true
			if ts, err := time.Parse(time.RFC3339, strings.TrimSpace(w.ResetsAt)); err == nil && ts.After(now) {
				if acctReset.IsZero() || ts.After(acctReset) {
					acctReset = ts
				}
			}
		}
		if !acctLimited {
			// At least one account in the pool is not limited.
			return ""
		}
		if !acctReset.IsZero() && (earliest.IsZero() || acctReset.Before(earliest)) {
			earliest = acctReset
		}
	}
	if earliest.IsZero() {
		return ""
	}
	return earliest.UTC().Format(time.RFC3339)
}

// Note: caller ConsumeResetCredit already holds s.redeemMu.
func (s *Service) consumeClaudeResetCredit(ctx context.Context, creditID, requestID string) (ConsumeResetCreditResult, error) {
	cfgDir := filepath.Clean(s.claudeConfigDir())
	creditID = strings.TrimSpace(creditID)
	s.mu.Lock()
	var knownCredits *ResetCredits
	for _, acct := range s.quotas.claudeLastLimits {
		if acct.Driver == ProviderClaude && acct.ResetCredits != nil {
			knownCredits = acct.ResetCredits
			break
		}
	}
	s.mu.Unlock()
	if creditID == "" && knownCredits != nil {
		creditID = strings.TrimSpace(knownCredits.NextCreditID)
	}
	if creditID == "" {
		return ConsumeResetCreditResult{Outcome: "noCredit"}, nil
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
			return ConsumeResetCreditResult{Outcome: "noCredit"}, nil
		}
	}

	// Idempotency coordinator scoped per configDir + creditID (matching T3 Code ResetCreditCoordinator):
	// reuse the same request_id across retries after unsettled failures, and clear it once settled.
	pendingKey := cfgDir + "\x00" + creditID
	s.mu.Lock()
	if s.quotas.claudePendingRedeemReqs == nil {
		s.quotas.claudePendingRedeemReqs = make(map[string]string)
	}
	if prevReq := s.quotas.claudePendingRedeemReqs[pendingKey]; prevReq != "" {
		requestID = prevReq
	} else if requestID != "" {
		s.quotas.claudePendingRedeemReqs[pendingKey] = requestID
	}
	s.mu.Unlock()

	clearPending := func() {
		s.mu.Lock()
		delete(s.quotas.claudePendingRedeemReqs, pendingKey)
		s.mu.Unlock()
	}
	invalidateLimits := func() {
		s.mu.Lock()
		s.quotas.claudeLimitsAt = time.Time{}
		s.mu.Unlock()
	}

	if !claudeGrantIDRE.MatchString(creditID) || !claudeRequestIDRE.MatchString(requestID) {
		clearPending()
		return ConsumeResetCreditResult{}, errors.New("Claude returned a malformed reset credit.")
	}
	token := s.claudeDirectOAuthToken()
	_, orgUUID, _ := s.claudeAccountMeta()
	if token == "" || orgUUID == "" {
		clearPending()
		return ConsumeResetCreditResult{}, errors.New("Sign in to Claude again to redeem resets.")
	}
	client := s.httpClient
	if client == nil {
		client = &http.Client{Timeout: 25 * time.Second}
	}
	cliVer := s.effectiveClaudeCLIVersion(ctx)
	endpoint := s.claudeAPIBase() + "/api/organizations/" + url.PathEscape(orgUUID) + "/reset_rate_limits"
	body, _ := json.Marshal(map[string]string{
		"program":    "cedar_ember",
		"grant_id":   creditID,
		"request_id": requestID,
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		clearPending()
		return ConsumeResetCreditResult{}, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("anthropic-beta", "oauth-2025-04-20")
	req.Header.Set("User-Agent", "claude-cli/"+cliVer+" (external, cli)")
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		// Unsettled network error: retain request_id for idempotent retry.
		return ConsumeResetCreditResult{}, errors.New("Claude could not redeem the reset.")
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusTooManyRequests {
		clearPending()
		return ConsumeResetCreditResult{}, errors.New("Claude is rate limiting resets. Try again soon.")
	}
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		clearPending()
		return ConsumeResetCreditResult{}, errors.New("Sign in to Claude again to redeem resets.")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return ConsumeResetCreditResult{}, errors.New("Claude could not redeem the reset.")
	}
	var resBody struct {
		Result string `json:"result"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&resBody); err != nil {
		return ConsumeResetCreditResult{}, errors.New("Claude could not redeem the reset.")
	}
	switch resBody.Result {
	case "reset":
		clearPending()
		invalidateLimits()
		// Post-redemption confirmation refresh (up to 4 attempts, 1s backoff) so limits reflect the reset.
		s.refreshClaudeLimitsAfterRedemption(ctx)
		return ConsumeResetCreditResult{Outcome: "reset"}, nil
	case "not_limited":
		clearPending()
		invalidateLimits()
		return ConsumeResetCreditResult{Outcome: "nothingToReset"}, nil
	case "already_used":
		clearPending()
		invalidateLimits()
		return ConsumeResetCreditResult{Outcome: "alreadyRedeemed"}, nil
	case "ineligible":
		clearPending()
		invalidateLimits()
		return ConsumeResetCreditResult{Outcome: "noCredit"}, nil
	case "cooldown":
		clearPending()
		return ConsumeResetCreditResult{}, errors.New("Claude resets are cooling down. Try again later.")
	default:
		// Unconfirmed: keep request_id so retry is idempotent.
		return ConsumeResetCreditResult{}, errors.New("Claude could not confirm the reset. If you are still limited in a moment, try again.")
	}
}

func (s *Service) refreshClaudeLimitsAfterRedemption(ctx context.Context) {
	if ctx == nil || ctx.Err() != nil {
		return
	}
	for attempt := 0; attempt < 4; attempt++ {
		lims := s.probeClaudeLimits(ctx, true)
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
