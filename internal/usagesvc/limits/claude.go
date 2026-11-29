package limits

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"kong/internal/kongproto"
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
	claudeModelSlugRE      = regexp.MustCompile(`[^a-z0-9]+`)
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

type claudeScopedWindowRaw struct {
	DisplayName string   `json:"display_name"`
	Utilization *float64 `json:"utilization"`
	ResetsAt    *string  `json:"resets_at"`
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

func claudeUsageToWindows(raw map[string]any) (windows []kongproto.LimitWindow, zeroSpendCap bool) {
	if raw == nil {
		return nil, false
	}
	if fh, ok := raw["five_hour"].(map[string]any); ok {
		if util := optFloat64(fh["utilization"]); util != nil {
			res := ""
			if rs, okR := fh["resets_at"].(string); okR {
				res = normalizeISOUTC(rs)
			}
			windows = append(windows, kongproto.LimitWindow{
				ID:                 "five_hour",
				Kind:               kongproto.LimitWindowSession,
				Label:              "Session",
				UsedPercent:        kongproto.ClampPercent(*util),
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
			windows = append(windows, kongproto.LimitWindow{
				ID:                 "seven_day",
				Kind:               kongproto.LimitWindowWeekly,
				Label:              "Weekly",
				UsedPercent:        kongproto.ClampPercent(*util),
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
		slug := claudeModelSlugRE.ReplaceAllString(strings.ToLower(strings.TrimSpace(entry.DisplayName)), "_")
		slug = strings.Trim(slug, "_")
		if slug == "" {
			slug = "model"
		}
		wid := "seven_day_" + slug
		if seenScopedID[wid] {
			continue
		}
		seenScopedID[wid] = true
		windows = append(windows, kongproto.LimitWindow{
			ID:                 wid,
			Kind:               kongproto.LimitWindowWeekly,
			Label:              "Weekly · " + entry.DisplayName,
			UsedPercent:        kongproto.ClampPercent(*entry.Utilization),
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
			slug := claudeModelSlugRE.ReplaceAllString(strings.ToLower(strings.TrimSpace(disp)), "_")
			slug = strings.Trim(slug, "_")
			if slug == "" {
				slug = "model"
			}
			wid := "seven_day_" + slug
			if seenScopedID[wid] {
				continue
			}
			seenScopedID[wid] = true
			windows = append(windows, kongproto.LimitWindow{
				ID:                 wid,
				Kind:               kongproto.LimitWindowWeekly,
				Label:              "Weekly · " + disp,
				UsedPercent:        kongproto.ClampPercent(*pct),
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
				v := kongproto.ClampPercent(float64(uAmt) / float64(lAmt) * 100.0)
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
					v := kongproto.ClampPercent((*used / *mLim) * 100.0)
					spendPct = &v
				} else if util := optFloat64(ex["utilization"]); util != nil && *util >= 0 {
					v := kongproto.ClampPercent(*util)
					spendPct = &v
				}
			}
		}
	}
	if spendPct != nil {
		windows = append(windows, kongproto.LimitWindow{
			ID:          "monthly_spend",
			Kind:        kongproto.LimitWindowMonthly,
			Label:       "Monthly spend",
			UsedPercent: *spendPct,
		})
	}
	return windows, zeroSpendCap
}

func claudeResetCreditsFromBlock(block any, now time.Time) *kongproto.ResetCredits {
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
		return &kongproto.ResetCredits{AvailableCount: 0}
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

	var opts []kongproto.ResetCreditOption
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
			opts = append(opts, kongproto.ResetCreditOption{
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

	out := &kongproto.ResetCredits{
		AvailableCount: totalAvail,
		Options:        opts,
	}
	if nextGrant != nil {
		out.NextCreditID = nextGrant.id
		out.NextExpiresAt = nextGrant.endsAt
	}
	return out
}

func (m *Manager) claudeConfigDir() string {
	dir := m.getenv("CLAUDE_CONFIG_DIR")
	if dir == "" {
		return filepath.Join(m.homeDir, ".claude")
	}
	return m.expandPath(dir)
}

func (m *Manager) claudeAccountMeta() (email, orgUUID, planLabel string) {
	cfgDir := m.claudeConfigDir()
	defaultDir := ""
	if m.homeDir != "" {
		defaultDir = filepath.Clean(filepath.Join(m.homeDir, ".claude"))
	}
	candidates := []string{
		filepath.Join(cfgDir, ".claude.json"),
	}
	// Only fall back to ~/.claude.json when using the default ~/.claude config dir
	// (never leak default account identity into a custom CLAUDE_CONFIG_DIR).
	if defaultDir == "" || filepath.Clean(cfgDir) == defaultDir {
		candidates = append(candidates, filepath.Join(m.homeDir, ".claude.json"))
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

func (m *Manager) claudeDirectOAuthToken() string {
	if tok := m.getenv("CLAUDE_CODE_OAUTH_TOKEN"); tok != "" {
		return tok
	}
	cfgDir := m.claudeConfigDir()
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
	if runtime.GOOS == "darwin" && m.env == nil && os.Getenv("CI") != "true" {
		defaultDir := ""
		if m.homeDir != "" {
			defaultDir = filepath.Join(m.homeDir, ".claude")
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

func (m *Manager) isClaudeNonOfficialChannel() bool {
	settingsEnv := claudeSettingsEnvMap(m.claudeConfigDir())
	if isCustomClaudeEndpointURL(settingsEnv["ANTHROPIC_BASE_URL"]) ||
		strings.TrimSpace(settingsEnv["ANTHROPIC_AUTH_TOKEN"]) != "" ||
		strings.TrimSpace(settingsEnv["ANTHROPIC_API_KEY"]) != "" ||
		isClaudeTruthyEnv(settingsEnv["CLAUDE_CODE_USE_BEDROCK"]) ||
		isClaudeTruthyEnv(settingsEnv["CLAUDE_CODE_USE_VERTEX"]) ||
		isClaudeTruthyEnv(settingsEnv["CLAUDE_CODE_USE_FOUNDRY"]) {
		return true
	}
	if m.env != nil {
		if isCustomClaudeEndpointURL(m.getenv("ANTHROPIC_BASE_URL")) ||
			m.getenv("ANTHROPIC_AUTH_TOKEN") != "" ||
			m.getenv("ANTHROPIC_API_KEY") != "" {
			return true
		}
	} else {
		if strings.TrimSpace(os.Getenv("ANTHROPIC_API_KEY")) != "" {
			return true
		}
	}
	if isClaudeTruthyEnv(m.getenv("CLAUDE_CODE_USE_BEDROCK")) ||
		isClaudeTruthyEnv(m.getenv("CLAUDE_CODE_USE_VERTEX")) ||
		isClaudeTruthyEnv(m.getenv("CLAUDE_CODE_USE_FOUNDRY")) {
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

func (m *Manager) claudeAPIBase() string {
	if u := m.getenv("CLAUDE_OAUTH_USAGE_BASE_URL"); u != "" {
		return strings.TrimRight(u, "/")
	}
	return claudeDefaultAPIBase
}
