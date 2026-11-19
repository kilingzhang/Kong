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
	"sort"
	"strings"
	"time"
)

const (
	claudeDefaultAPIBase  = "https://api.anthropic.com"
	claudeSessionMins     = int64(5 * 60)
	claudeWeekMins        = int64(7 * 24 * 60)
	claudeUsageCLIVersion = "2.1.273"
	claudeLimitsCacheTTL  = 60 * time.Second
)

var (
	claudeGrantIDRE        = regexp.MustCompile(`^[a-z0-9_-]{1,40}$`)
	claudeRequestIDRE      = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
	claudeCompleteTSRE     = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:\d{2})$`)
	claudeResetKindOrder   = []string{"session", "weekly", "fable", "full"}
	claudeResetKindDetails = map[string]struct {
		label string
		desc  string
	}{
		"session": {label: "5-hour reset", desc: "Refills your 5-hour limit."},
		"weekly":  {label: "Weekly reset", desc: "Refills your weekly limit."},
		"fable":   {label: "Fable reset", desc: "Refills your Fable allowance and gives back what Fable used on your weekly limit. It doesn't reset your whole week."},
		"full":    {label: "Full reset", desc: "Refills your 5-hour and weekly limits."},
	}
)

type claudeUsageWindowRaw struct {
	Utilization *float64 `json:"utilization"`
	ResetsAt    *string  `json:"resets_at"`
}

type claudeScopedWindowRaw struct {
	DisplayName string   `json:"display_name"`
	Utilization *float64 `json:"utilization"`
	ResetsAt    *string  `json:"resets_at"`
}

type claudeSpendMoneyRaw struct {
	AmountMinor int64  `json:"amount_minor"`
	Currency    string `json:"currency"`
	Exponent    int64  `json:"exponent"`
}

type claudeExtraUsageRaw struct {
	IsEnabled    bool     `json:"is_enabled"`
	MonthlyLimit *float64 `json:"monthly_limit"`
	UsedCredits  *float64 `json:"used_credits"`
	Utilization  *float64 `json:"utilization"`
}

type claudeUsagePayloadRaw struct {
	FiveHour     *claudeUsageWindowRaw    `json:"five_hour"`
	SevenDay     *claudeUsageWindowRaw    `json:"seven_day"`
	ModelScoped  []claudeScopedWindowRaw  `json:"model_scoped"`
	Spend        *struct {
		Enabled bool                 `json:"enabled"`
		Used    *claudeSpendMoneyRaw `json:"used"`
		Limit   *claudeSpendMoneyRaw `json:"limit"`
	} `json:"spend"`
	ExtraUsage *claudeExtraUsageRaw `json:"extra_usage"`
	CedarEmber any                  `json:"cedar_ember"`
	Limits     []struct {
		Kind     string   `json:"kind"`
		Percent  *float64 `json:"percent"`
		ResetsAt *string  `json:"resets_at"`
		Scope    *struct {
			Model *struct {
				DisplayName string `json:"display_name"`
			} `json:"model"`
		} `json:"scope"`
	} `json:"limits"`
	Extra map[string]any `json:"-"`
}

func readClaudeModelScopedFromMap(raw map[string]any) []claudeScopedWindowRaw {
	if arr, ok := raw["model_scoped"].([]any); ok && len(arr) > 0 {
		out := make([]claudeScopedWindowRaw, 0, len(arr))
		for _, item := range arr {
			b, err := json.Marshal(item)
			if err != nil {
				continue
			}
			var e claudeScopedWindowRaw
			if json.Unmarshal(b, &e) == nil && e.DisplayName != "" {
				out = append(out, e)
			}
		}
		if len(out) > 0 {
			return out
		}
	}
	var out []claudeScopedWindowRaw
	for k, v := range raw {
		if !strings.HasPrefix(k, "seven_day_") {
			continue
		}
		m, ok := v.(map[string]any)
		if !ok {
			continue
		}
		util, okU := optFloat64FromPtr(m["utilization"])
		if !okU {
			continue
		}
		suffix := strings.TrimPrefix(k, "seven_day_")
		name := suffix
		if len(suffix) > 0 {
			name = strings.ToUpper(suffix[:1]) + suffix[1:]
		}
		var resetsAt *string
		if s, okR := m["resets_at"].(string); okR {
			resetsAt = &s
		}
		out = append(out, claudeScopedWindowRaw{
			DisplayName: name,
			Utilization: util,
			ResetsAt:    resetsAt,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].DisplayName < out[j].DisplayName })
	return out
}

func optFloat64FromPtr(v any) (*float64, bool) {
	if v == nil {
		return nil, false
	}
	f := optFloat64(v)
	return f, f != nil
}

func claudeUsageToWindows(raw map[string]any) (windows []LimitWindow, zeroSpendCap bool) {
	if raw == nil {
		return nil, false
	}
	if fh, ok := raw["five_hour"].(map[string]any); ok {
		if util := optFloat64(fh["utilization"]); util != nil {
			res := ""
			if rs, okR := fh["resets_at"].(string); okR {
				res = normalizeISOUTC(rs)
			}
			windows = append(windows, LimitWindow{
				ID:                 "five_hour",
				Kind:               LimitWindowSession,
				Label:              "Session",
				UsedPercent:        ClampPercent(*util),
				WindowDurationMins: claudeSessionMins,
				ResetsAt:           res,
			})
		}
	}
	if sd, ok := raw["seven_day"].(map[string]any); ok {
		if util := optFloat64(sd["utilization"]); util != nil {
			res := ""
			if rs, okR := sd["resets_at"].(string); okR {
				res = normalizeISOUTC(rs)
			}
			windows = append(windows, LimitWindow{
				ID:                 "seven_day",
				Kind:               LimitWindowWeekly,
				Label:              "Weekly",
				UsedPercent:        ClampPercent(*util),
				WindowDurationMins: claudeWeekMins,
				ResetsAt:           res,
			})
		}
	}
	for _, entry := range readClaudeModelScopedFromMap(raw) {
		if entry.Utilization == nil {
			continue
		}
		res := ""
		if entry.ResetsAt != nil {
			res = normalizeISOUTC(*entry.ResetsAt)
		}
		slug := regexp.MustCompile(`[^a-z0-9]+`).ReplaceAllString(strings.ToLower(strings.TrimSpace(entry.DisplayName)), "_")
		slug = strings.Trim(slug, "_")
		if slug == "" {
			slug = "model"
		}
		windows = append(windows, LimitWindow{
			ID:                 "seven_day_" + slug,
			Kind:               LimitWindowWeekly,
			Label:              "Weekly · " + entry.DisplayName,
			UsedPercent:        ClampPercent(*entry.Utilization),
			WindowDurationMins: claudeWeekMins,
			ResetsAt:           res,
		})
	}

	// Support `/api/oauth/usage` `limits[]` format used in CLIProxy/OAuth endpoints.
	if lims, ok := raw["limits"].([]any); ok {
		for _, item := range lims {
			lm, okM := item.(map[string]any)
			if !okM {
				continue
			}
			kind, _ := lm["kind"].(string)
			pct := optFloat64(lm["percent"])
			if kind != "weekly_scoped" || pct == nil {
				continue
			}
			scope, _ := lm["scope"].(map[string]any)
			modelObj, _ := scope["model"].(map[string]any)
			disp, _ := modelObj["display_name"].(string)
			if disp == "" {
				continue
			}
			res := ""
			if rs, okR := lm["resets_at"].(string); okR {
				res = normalizeISOUTC(rs)
			}
			slug := regexp.MustCompile(`[^a-z0-9]+`).ReplaceAllString(strings.ToLower(strings.TrimSpace(disp)), "_")
			slug = strings.Trim(slug, "_")
			windows = append(windows, LimitWindow{
				ID:                 "seven_day_" + slug,
				Kind:               LimitWindowWeekly,
				Label:              "Weekly · " + disp,
				UsedPercent:        ClampPercent(*pct),
				WindowDurationMins: claudeWeekMins,
				ResetsAt:           res,
			})
		}
	}

	var spendPct *float64
	if spendMap, ok := raw["spend"].(map[string]any); ok {
		enabled, _ := spendMap["enabled"].(bool)
		usedMap, _ := spendMap["used"].(map[string]any)
		limMap, _ := spendMap["limit"].(map[string]any)
		if enabled && usedMap != nil && limMap != nil {
			uCur, _ := usedMap["currency"].(string)
			lCur, _ := limMap["currency"].(string)
			uExp, okUE := strictInt64(usedMap["exponent"])
			lExp, okLE := strictInt64(limMap["exponent"])
			uAmt, okUA := strictInt64(usedMap["amount_minor"])
			lAmt, okLA := strictInt64(limMap["amount_minor"])
			if okUE && okLE && okUA && okLA && uCur == lCur && uExp == lExp && lAmt > 0 {
				v := ClampPercent(float64(uAmt) / float64(lAmt) * 100.0)
				spendPct = &v
			}
		}
	}
	if ex, ok := raw["extra_usage"].(map[string]any); ok && ex != nil {
		isEn, _ := ex["is_enabled"].(bool)
		if isEn {
			mLim := optFloat64(ex["monthly_limit"])
			if mLim != nil && *mLim == 0 {
				zeroSpendCap = true
			} else if spendPct == nil {
				if util := optFloat64(ex["utilization"]); util != nil {
					v := ClampPercent(*util)
					spendPct = &v
				} else if used := optFloat64(ex["used_credits"]); used != nil && mLim != nil && *mLim > 0 {
					v := ClampPercent((*used / *mLim) * 100.0)
					spendPct = &v
				}
			}
		}
	}
	if spendPct != nil {
		windows = append(windows, LimitWindow{
			ID:          "monthly_spend",
			Kind:        LimitWindowMonthly,
			Label:       "Monthly spend",
			UsedPercent: *spendPct,
		})
	}
	return windows, zeroSpendCap
}

func claudeResetCreditsFromBlock(block any, now time.Time) *ResetCredits {
	m, ok := block.(map[string]any)
	if !ok || m == nil {
		return nil
	}
	elig, _ := m["eligible"].(bool)
	if !elig {
		return nil
	}
	grantsRaw, _ := m["grants"].([]any)
	type claudeGrant struct {
		id              string
		resetsLeft      int
		endsAt          string
		givesBackWeekly bool
		grantType       string
		clears          []string
	}
	var live []claudeGrant
	for _, item := range grantsRaw {
		gm, okG := item.(map[string]any)
		if !okG {
			continue
		}
		id, _ := gm["id"].(string)
		if !claudeGrantIDRE.MatchString(id) {
			continue
		}
		paused, _ := gm["paused"].(bool)
		usable, _ := gm["usable_now"].(bool)
		resetsLeft64, okRL := strictInt64(gm["resets_left"])
		if paused || !usable || !okRL {
			continue
		}
		endsAt := ""
		if ea, okE := gm["ends_at"].(string); okE && ea != "" {
			if !claudeCompleteTSRE.MatchString(ea) {
				continue
			}
			parsed, pErr := time.Parse(time.RFC3339Nano, ea)
			if pErr != nil || !parsed.After(now) {
				continue
			}
			endsAt = parsed.UTC().Format(time.RFC3339)
		}
		gbw, _ := gm["gives_back_weekly"].(bool)
		gType, _ := gm["type"].(string)
		var clears []string
		if clArr, okC := gm["clears"].([]any); okC {
			for _, cv := range clArr {
				if cs, okS := cv.(string); okS {
					clears = append(clears, cs)
				}
			}
		}
		live = append(live, claudeGrant{
			id:              id,
			resetsLeft:      int(resetsLeft64),
			endsAt:          endsAt,
			givesBackWeekly: gbw,
			grantType:       gType,
			clears:          clears,
		})
	}
	if len(live) == 0 {
		return nil
	}

	nextID, _ := m["next_grant_id"].(string)
	var nextGrant *claudeGrant
	for i := range live {
		if live[i].id == nextID {
			nextGrant = &live[i]
			break
		}
	}

	grantKind := func(g claudeGrant) string {
		if g.givesBackWeekly {
			return "fable"
		}
		if g.grantType == "session" || g.grantType == "weekly" || g.grantType == "full" {
			return g.grantType
		}
		hasSession := false
		hasOther := false
		for _, c := range g.clears {
			if c == "five_hour" {
				hasSession = true
			} else {
				hasOther = true
			}
		}
		if hasSession && !hasOther {
			return "session"
		}
		if hasOther && !hasSession {
			return "weekly"
		}
		return "full"
	}

	byKind := make(map[string][]claudeGrant)
	totalAvail := 0
	for _, g := range live {
		totalAvail += g.resetsLeft
		if g.resetsLeft == 0 {
			continue
		}
		k := grantKind(g)
		byKind[k] = append(byKind[k], g)
	}

	var opts []ResetCreditOption
	if nextGrant != nil {
		for _, k := range claudeResetKindOrder {
			gs := byKind[k]
			if len(gs) == 0 {
				continue
			}
			sum := 0
			for _, g := range gs {
				sum += g.resetsLeft
			}
			meta := claudeResetKindDetails[k]
			opts = append(opts, ResetCreditOption{
				CreditID:       gs[0].id,
				Label:          meta.label,
				Description:    meta.desc,
				AvailableCount: sum,
				ExpiresAt:      gs[0].endsAt,
			})
		}
	} else {
		totalAvail = 0
	}

	out := &ResetCredits{
		AvailableCount: totalAvail,
		Options:        opts,
	}
	if nextGrant != nil {
		out.NextCreditID = nextGrant.id
		out.NextExpiresAt = nextGrant.endsAt
	}
	return out
}

func (s *Service) claudeConfigDir() string {
	dir := s.getenv("CLAUDE_CONFIG_DIR")
	if dir == "" {
		return filepath.Join(s.homeDir, ".claude")
	}
	return s.expandPath(dir)
}

func (s *Service) claudeAccountMeta() (email, orgUUID, planLabel string) {
	cfgDir := s.claudeConfigDir()
	candidates := []string{
		filepath.Join(cfgDir, ".claude.json"),
		filepath.Join(s.homeDir, ".claude.json"),
	}
	for _, p := range candidates {
		raw, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		var doc struct {
			OAuthAccount *struct {
				EmailAddress     string `json:"emailAddress"`
				OrganizationUUID string `json:"organizationUuid"`
				BillingType      string `json:"billingType"`
			} `json:"oauthAccount"`
		}
		if json.Unmarshal(raw, &doc) == nil && doc.OAuthAccount != nil {
			email = strings.TrimSpace(doc.OAuthAccount.EmailAddress)
			orgUUID = strings.TrimSpace(doc.OAuthAccount.OrganizationUUID)
			return email, orgUUID, planLabel
		}
	}
	return "", "", ""
}

func (s *Service) claudeDirectOAuthToken() string {
	if tok := s.getenv("CLAUDE_CODE_OAUTH_TOKEN"); tok != "" {
		return tok
	}
	if runtime.GOOS == "darwin" {
		return ""
	}
	raw, err := os.ReadFile(filepath.Join(s.claudeConfigDir(), ".credentials.json"))
	if err != nil {
		return ""
	}
	var doc struct {
		ClaudeAiOAuth *struct {
			AccessToken string `json:"accessToken"`
		} `json:"claudeAiOauth"`
	}
	if json.Unmarshal(raw, &doc) == nil && doc.ClaudeAiOAuth != nil {
		return strings.TrimSpace(doc.ClaudeAiOAuth.AccessToken)
	}
	return ""
}

func (s *Service) claudeAPIBase() string {
	if u := s.getenv("CLAUDE_OAUTH_USAGE_BASE_URL"); u != "" {
		return strings.TrimRight(u, "/")
	}
	return claudeDefaultAPIBase
}

func (s *Service) claudeCLIUsageProbe(ctx context.Context) (usageRaw map[string]any, subType string, email string, ok bool) {
	if s.getenv("CLAUDE_CLI_PROBE_DISABLE") == "1" {
		return nil, "", "", false
	}
	bin := s.claudeBin
	if bin == "" {
		bin = s.getenv("CLAUDE_BINARY_PATH")
	}
	if bin == "" {
		var err error
		bin, err = exec.LookPath("claude")
		if err != nil {
			for _, candidate := range []string{
				filepath.Join(s.homeDir, ".local", "bin", "claude"),
				"/usr/local/bin/claude",
				"/opt/homebrew/bin/claude",
			} {
				if fi, stErr := os.Stat(candidate); stErr == nil && !fi.IsDir() {
					bin = candidate
					break
				}
			}
		}
	}
	if bin == "" {
		return nil, "", "", false
	}

	probeCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	// Check ~/.claude/settings.json before scrubbing inherited proxy vars.
	cfgDir := s.claudeConfigDir()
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

	cmd := exec.CommandContext(probeCtx, bin,
		"--output-format", "stream-json",
		"--input-format", "stream-json",
		"--verbose",
		"--no-session-persistence",
		"--settings", `{"disableAllHooks":true}`,
		"--mcp-config", `{"mcpServers":{}}`,
	)
	baseEnv := os.Environ()
	filteredEnv := make([]string, 0, len(baseEnv)+4)
	for _, kv := range baseEnv {
		if strings.HasPrefix(kv, "CLAUDE_CODE_MODEL_CATALOG=") {
			continue
		}
		if !hasSettingsAuth && strings.HasPrefix(kv, "ANTHROPIC_AUTH_TOKEN=") {
			continue
		}
		if !hasSettingsBase && strings.HasPrefix(kv, "ANTHROPIC_BASE_URL=") {
			continue
		}
		if strings.HasPrefix(kv, "FORCE_CODE_TERMINAL=") {
			continue
		}
		filteredEnv = append(filteredEnv, kv)
	}
	filteredEnv = append(filteredEnv,
		"CLAUDE_CODE_AUTO_CONNECT_IDE=0",
		"CLAUDE_CODE_IDE_SKIP_AUTO_INSTALL=1",
		"ENABLE_CLAUDEAI_MCP_SERVERS=false",
	)
	if cfgDir != "" {
		filteredEnv = append(filteredEnv, "CLAUDE_CONFIG_DIR="+cfgDir)
	}
	cmd.Env = filteredEnv
	cmd.Stderr = io.Discard

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, "", "", false
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, "", "", false
	}
	if err := cmd.Start(); err != nil {
		return nil, "", "", false
	}
	defer func() {
		_ = stdin.Close()
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		_ = cmd.Wait()
	}()

	reqInit := `{"type":"control_request","request_id":"kong-init-1","request":{"subtype":"initialize"}}` + "\n"
	if _, err := io.WriteString(stdin, reqInit); err != nil {
		return nil, "", "", false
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
				return nil, "", "", false
			}
			if acct, okA := msg.Response.Response["account"].(map[string]any); okA {
				email, _ = acct["email"].(string)
				subType, _ = acct["subscriptionType"].(string)
				tokSrc, _ := acct["tokenSource"].(string)
				apiProv, _ := acct["apiProvider"].(string)
				if apiProv != "" && apiProv != "firstParty" {
					return nil, "", "", false
				}
				if tokSrc == "none" && subType == "" {
					return nil, "", "", false
				}
			}
			if !sentUsage {
				sentUsage = true
				reqUsage := `{"type":"control_request","request_id":"kong-usage-1","request":{"subtype":"get_usage","skipBehaviors":true,"skip_behaviors":true}}` + "\n"
				if _, err := io.WriteString(stdin, reqUsage); err != nil {
					return nil, subType, email, false
				}
			}
			continue
		}
		if msg.Response.RequestID == "kong-usage-1" {
			if msg.Response.Subtype != "success" {
				return nil, subType, email, false
			}
			avail, _ := msg.Response.Response["rate_limits_available"].(bool)
			if !avail {
				return nil, subType, email, false
			}
			rl, _ := msg.Response.Response["rate_limits"].(map[string]any)
			if sub, okS := msg.Response.Response["subscription_type"].(string); okS && sub != "" {
				subType = sub
			}
			return rl, subType, email, true
		}
	}
	return nil, subType, email, false
}

func claudePlanDisplay(subType string) string {
	switch strings.ToLower(strings.TrimSpace(subType)) {
	case "pro":
		return "Pro"
	case "max":
		return "Max"
	case "ultra":
		return "Ultra"
	case "team":
		return "Team"
	case "enterprise":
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
	now := s.now().UTC()
	checkedAt := now.Format(time.RFC3339)

	s.mu.Lock()
	allowNet := s.allowNetworkFetch || s.httpClient != nil || s.claudeBin != ""
	client := s.httpClient
	if !refresh && !s.claudeLimitsAt.IsZero() && now.Sub(s.claudeLimitsAt) < claudeLimitsCacheTTL && s.claudeLastLimits != nil {
		cached := append([]ProviderAccountLimits(nil), s.claudeLastLimits...)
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

	email, _, _ := s.claudeAccountMeta()
	token := s.claudeDirectOAuthToken()
	baseURL := s.claudeAPIBase()

	var usageMap map[string]any
	var subType string
	var credits *ResetCredits
	var probeErr string

	if token != "" {
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/api/oauth/usage", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("anthropic-beta", "oauth-2025-04-20")
		req.Header.Set("User-Agent", "claude-code/"+claudeUsageCLIVersion)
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
			cReq.Header.Set("User-Agent", "claude-cli/"+claudeUsageCLIVersion+" (external, cli)")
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
		cliUsage, cliSub, cliEmail, okCLI := s.claudeCLIUsageProbe(ctx)
		if okCLI {
			usageMap = cliUsage
			subType = cliSub
			if email == "" && cliEmail != "" {
				email = cliEmail
			}
		} else if cliEmail == "" && email == "" {
			return nil
		} else {
			return nil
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
			CheckedAt:         checkedAt,
			UnavailableReason: "probeFailed",
			Message:           probeErr,
		}}
		s.mu.Lock()
		s.claudeLastLimits = out
		s.claudeLimitsAt = now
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
	s.claudeLastLimits = out
	s.claudeLimitsAt = now
	s.mu.Unlock()
	return out
}

func (s *Service) consumeClaudeResetCredit(ctx context.Context, creditID, requestID string) (ConsumeResetCreditResult, error) {
	if !claudeGrantIDRE.MatchString(creditID) || !claudeRequestIDRE.MatchString(requestID) {
		return ConsumeResetCreditResult{}, errors.New("Claude returned a malformed reset credit.")
	}
	token := s.claudeDirectOAuthToken()
	_, orgUUID, _ := s.claudeAccountMeta()
	if token == "" || orgUUID == "" {
		return ConsumeResetCreditResult{}, errors.New("Sign in to Claude again to redeem resets.")
	}
	client := s.httpClient
	if client == nil {
		client = &http.Client{Timeout: 25 * time.Second}
	}
	endpoint := s.claudeAPIBase() + "/api/organizations/" + url.PathEscape(orgUUID) + "/reset_rate_limits"
	body, _ := json.Marshal(map[string]string{
		"program":    "cedar_ember",
		"grant_id":   creditID,
		"request_id": requestID,
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return ConsumeResetCreditResult{}, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("anthropic-beta", "oauth-2025-04-20")
	req.Header.Set("User-Agent", "claude-cli/"+claudeUsageCLIVersion+" (external, cli)")
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return ConsumeResetCreditResult{}, errors.New("Claude could not redeem the reset.")
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusTooManyRequests {
		return ConsumeResetCreditResult{}, errors.New("Claude is rate limiting resets. Try again soon.")
	}
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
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
		return ConsumeResetCreditResult{Outcome: "reset"}, nil
	case "not_limited":
		return ConsumeResetCreditResult{Outcome: "nothingToReset"}, nil
	case "already_used":
		return ConsumeResetCreditResult{Outcome: "alreadyRedeemed"}, nil
	case "ineligible":
		return ConsumeResetCreditResult{Outcome: "noCredit"}, nil
	case "cooldown":
		return ConsumeResetCreditResult{}, errors.New("Claude resets are cooling down. Try again later.")
	default:
		return ConsumeResetCreditResult{}, errors.New("Claude could not confirm the reset. If you are still limited in a moment, try again.")
	}
}
