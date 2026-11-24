package usagesvc

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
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
	seenScopedID := make(map[string]bool)
	for _, entry := range readClaudeModelScopedFromMap(raw) {
		if entry.Utilization == nil || *entry.Utilization < 0 {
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
		wid := "seven_day_" + slug
		if seenScopedID[wid] {
			continue
		}
		seenScopedID[wid] = true
		windows = append(windows, LimitWindow{
			ID:                 wid,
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
			if kind != "weekly_scoped" || pct == nil || *pct < 0 {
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
			if slug == "" {
				slug = "model"
			}
			wid := "seven_day_" + slug
			if seenScopedID[wid] {
				continue
			}
			seenScopedID[wid] = true
			windows = append(windows, LimitWindow{
				ID:                 wid,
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
			uCur = strings.TrimSpace(uCur)
			lCur = strings.TrimSpace(lCur)
			uExp, okUE := strictInt64(usedMap["exponent"])
			lExp, okLE := strictInt64(limMap["exponent"])
			uAmt, okUA := strictInt64(usedMap["amount_minor"])
			lAmt, okLA := strictInt64(limMap["amount_minor"])
			if okUE && okLE && okUA && okLA && uCur != "" && uCur == lCur && uExp == lExp && uAmt >= 0 && lAmt > 0 {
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
				// Prefer explicit used_credits/monthly_limit ratio before utilization, rejecting negative values.
				if used := optFloat64(ex["used_credits"]); used != nil && *used >= 0 && mLim != nil && *mLim > 0 {
					v := ClampPercent((*used / *mLim) * 100.0)
					spendPct = &v
				} else if util := optFloat64(ex["utilization"]); util != nil && *util >= 0 {
					v := ClampPercent(*util)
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
		if paused || !usable || !okRL || resetsLeft64 < 0 {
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
		return &ResetCredits{AvailableCount: 0}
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
	defaultDir := ""
	if s.homeDir != "" {
		defaultDir = filepath.Clean(filepath.Join(s.homeDir, ".claude"))
	}
	candidates := []string{
		filepath.Join(cfgDir, ".claude.json"),
	}
	// Only fall back to ~/.claude.json when using the default ~/.claude config dir
	// (never leak default account identity into a custom CLAUDE_CONFIG_DIR).
	if defaultDir == "" || filepath.Clean(cfgDir) == defaultDir {
		candidates = append(candidates, filepath.Join(s.homeDir, ".claude.json"))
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

func claudeKeychainServiceName(cfgDir, defaultDir string) string {
	cleanCfg := filepath.Clean(strings.TrimSpace(cfgDir))
	cleanDef := filepath.Clean(strings.TrimSpace(defaultDir))
	if cleanCfg == "" || (cleanDef != "" && cleanCfg == cleanDef) {
		return "Claude Code-credentials"
	}
	sum := sha256.Sum256([]byte(cleanCfg))
	return "Claude Code-credentials-" + hex.EncodeToString(sum[:])[:8]
}

func (s *Service) claudeDirectOAuthToken() string {
	if tok := s.getenv("CLAUDE_CODE_OAUTH_TOKEN"); tok != "" {
		return tok
	}
	cfgDir := s.claudeConfigDir()
	parseCreds := func(raw []byte) string {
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
	if raw, err := os.ReadFile(filepath.Join(cfgDir, ".credentials.json")); err == nil {
		if tok := parseCreds(raw); tok != "" {
			return tok
		}
	}
	if runtime.GOOS == "darwin" && s.env == nil && os.Getenv("CI") != "true" {
		defaultDir := ""
		if s.homeDir != "" {
			defaultDir = filepath.Join(s.homeDir, ".claude")
		}
		svcName := claudeKeychainServiceName(cfgDir, defaultDir)
		kCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		cmd := exec.CommandContext(kCtx, "security", "find-generic-password", "-s", svcName, "-w")
		out, err := cmd.Output()
		cancel()
		if err == nil {
			if tok := parseCreds(bytes.TrimSpace(out)); tok != "" {
				return tok
			}
		}
	}
	return ""
}

func claudeManagedSettingsDir() string {
	switch runtime.GOOS {
	case "darwin":
		return "/Library/Application Support/ClaudeCode"
	case "windows":
		pd := os.Getenv("PROGRAMDATA")
		if pd == "" {
			pd = `C:\ProgramData`
		}
		return filepath.Join(pd, "ClaudeCode")
	default:
		return "/etc/claude-code"
	}
}

func claudeUsageHasManagedMCPConfig() bool {
	p := filepath.Join(claudeManagedSettingsDir(), "managed-mcp.json")
	if info, err := os.Stat(p); err == nil && !info.IsDir() {
		return true
	}
	return false
}

func claudeSettingsEnvMap(cfgDir string) map[string]string {
	var paths []string
	if strings.TrimSpace(cfgDir) != "" {
		paths = append(paths,
			filepath.Join(cfgDir, "settings.json"),
			filepath.Join(cfgDir, "remote-settings.json"),
		)
	}
	mDir := claudeManagedSettingsDir()
	paths = append(paths, filepath.Join(mDir, "managed-settings.json"))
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
			paths = append(paths, filepath.Join(mDir, "managed-settings.d", n))
		}
	}
	out := make(map[string]string)
	for _, p := range paths {
		raw, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		var doc struct {
			Env map[string]any `json:"env"`
		}
		if json.Unmarshal(raw, &doc) != nil {
			continue
		}
		for k, rv := range doc.Env {
			ck := strings.TrimSpace(k)
			if ck == "" {
				continue
			}
			switch tv := rv.(type) {
			case string:
				out[ck] = tv
			case bool:
				if tv {
					out[ck] = "true"
				} else {
					out[ck] = "false"
				}
			case float64:
				out[ck] = fmt.Sprintf("%g", tv)
			}
		}
	}
	return out
}

func isCustomClaudeEndpointURL(rawURL string) bool {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return false
	}
	u, err := url.Parse(trimmed)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return true
	}
	return !strings.EqualFold(u.Hostname(), "api.anthropic.com")
}

func isClaudeTruthyEnv(v string) bool {
	s := strings.ToLower(strings.TrimSpace(v))
	return s != "" && s != "0" && s != "false"
}

func (s *Service) isClaudeNonOfficialChannel() bool {
	settingsEnv := claudeSettingsEnvMap(s.claudeConfigDir())
	if isCustomClaudeEndpointURL(settingsEnv["ANTHROPIC_BASE_URL"]) ||
		strings.TrimSpace(settingsEnv["ANTHROPIC_AUTH_TOKEN"]) != "" ||
		strings.TrimSpace(settingsEnv["ANTHROPIC_API_KEY"]) != "" ||
		isClaudeTruthyEnv(settingsEnv["CLAUDE_CODE_USE_BEDROCK"]) ||
		isClaudeTruthyEnv(settingsEnv["CLAUDE_CODE_USE_VERTEX"]) ||
		isClaudeTruthyEnv(settingsEnv["CLAUDE_CODE_USE_FOUNDRY"]) {
		return true
	}
	if s.env != nil {
		if isCustomClaudeEndpointURL(s.getenv("ANTHROPIC_BASE_URL")) ||
			s.getenv("ANTHROPIC_AUTH_TOKEN") != "" ||
			s.getenv("ANTHROPIC_API_KEY") != "" {
			return true
		}
	} else {
		if strings.TrimSpace(os.Getenv("ANTHROPIC_API_KEY")) != "" {
			return true
		}
	}
	if isClaudeTruthyEnv(s.getenv("CLAUDE_CODE_USE_BEDROCK")) ||
		isClaudeTruthyEnv(s.getenv("CLAUDE_CODE_USE_VERTEX")) ||
		isClaudeTruthyEnv(s.getenv("CLAUDE_CODE_USE_FOUNDRY")) {
		return true
	}
	return false
}

func claudeTokenSourceIsNonOAuth(tokSrc, subType string) bool {
	norm := strings.NewReplacer(" ", "", "_", "", "-", "").Replace(strings.ToLower(strings.TrimSpace(tokSrc)))
	switch norm {
	case "apikey", "anthropicapikey", "anthropicauthtoken":
		return true
	case "none":
		return strings.TrimSpace(subType) == ""
	default:
		return false
	}
}

type claudeCLIProbeStatus int

const (
	claudeCLIProbeOK claudeCLIProbeStatus = iota
	claudeCLIProbeUnsupported
	claudeCLIProbeFailed
)

func (s *Service) claudeAPIBase() string {
	if u := s.getenv("CLAUDE_OAUTH_USAGE_BASE_URL"); u != "" {
		return strings.TrimRight(u, "/")
	}
	return claudeDefaultAPIBase
}

func (s *Service) claudeCLIUsageProbe(ctx context.Context) (usageRaw map[string]any, subType string, email string, ok bool) {
	u, sub, em, status := s.claudeCLIUsageProbeDetailed(ctx)
	return u, sub, em, status == claudeCLIProbeOK
}

func (s *Service) claudeCLIUsageProbeDetailed(ctx context.Context) (usageRaw map[string]any, subType string, email string, status claudeCLIProbeStatus) {
	if s.getenv("CLAUDE_CLI_PROBE_DISABLE") == "1" {
		return nil, "", "", claudeCLIProbeUnsupported
	}
	bin := s.claudeBin
	if bin == "" && s.claudeBinResolver != nil {
		bin = strings.TrimSpace(s.claudeBinResolver(ctx))
	}
	if bin == "" {
		bin = s.getenv("CLAUDE_BINARY_PATH")
	}
	if bin == "" {
		var err error
		bin, err = exec.LookPath("claude")
		if err != nil {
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
					bin = candidate
					break
				}
			}
		}
	}
	if bin == "" {
		return nil, "", "", claudeCLIProbeUnsupported
	}

	probeCtx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()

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
	baseEnv := os.Environ()
	stripKeys := map[string]bool{
		"CLAUDECODE":                   true,
		"CLAUDE_CODE_ENTRYPOINT":       true,
		"CLAUDE_CODE_SSE_PORT":         true,
		"CLAUDE_CODE_SESSION_ID":       true,
		"CLAUDE_CODE_ACTION":           true,
		"CLAUDE_CODE_GITHUB_EVENT_NAME": true,
		"CLAUDE_CODE_MODEL_CATALOG":    true,
		"CLAUDE_CODE_PARENT_SESSION_ID": true,
		"CLAUDE_CODE_REMOTE":           true,
		"CLAUDE_CODE_SIMPLE":           true,
		"CLAUDE_AGENT_SDK_VERSION":     true,
		"CLAUDE_CONFIG_DIR":            true,
		"ELECTRON_RUN_AS_NODE":         true,
		"FORCE_CODE_TERMINAL":          true,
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
	cmd.Env = filteredEnv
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
		s.claudeLastLimits = nil
		s.claudeLimitsAt = time.Time{}
		s.mu.Unlock()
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
			s.claudeLastLimits = nil
			s.claudeLimitsAt = time.Time{}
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
	s.claudeLastLimits = out
	s.claudeLimitsAt = now
	s.mu.Unlock()
	return out
}

func (s *Service) effectiveClaudeCLIVersion(ctx context.Context) string {
	s.mu.Lock()
	cached := s.claudeProbedCLIVer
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
				s.claudeProbedCLIVer = m[1]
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
	for _, acct := range s.claudeLastLimits {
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
	if s.claudePendingRedeemReqs == nil {
		s.claudePendingRedeemReqs = make(map[string]string)
	}
	if prevReq := s.claudePendingRedeemReqs[pendingKey]; prevReq != "" {
		requestID = prevReq
	} else if requestID != "" {
		s.claudePendingRedeemReqs[pendingKey] = requestID
	}
	s.mu.Unlock()

	clearPending := func() {
		s.mu.Lock()
		delete(s.claudePendingRedeemReqs, pendingKey)
		s.mu.Unlock()
	}
	invalidateLimits := func() {
		s.mu.Lock()
		s.claudeLimitsAt = time.Time{}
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
