//go:build !ios && !android

package antigravity

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/kongproto"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	antigravityQuotaMethod         = "_antigravity/quota"
	antigravityQuotaCacheTTL       = 60 * time.Second
	antigravityQuotaRequestTimeout = 30 * time.Second
	antigravityQuotaMaxOutputBytes = 512 * 1024
	antigravityInteractiveAuthMark = "Authentication required. Please visit the URL"
)

var (
	agyQuotaHourWindowRe       = regexp.MustCompile(`^([1-9]\d?)h$`)
	agyQuotaDefaultGeminiRe    = regexp.MustCompile(`^gemini-(?:\d+h|daily|weekly|monthly|quota)$`)
	agyQuotaSharedThirdPartyRe = regexp.MustCompile(`^3p-(?:\d+h|daily|weekly|monthly|quota)$`)
	agyQuotaMinValidResetMs    = time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC).UnixMilli()
	agyQuotaSignedOutPhrases   = []string{
		"not logged into antigravity",
		"not logged in",
		"not signed in",
		"not authenticated",
		"not-authenticated",
		"unauthenticated",
		"run agy login",
		"please sign in",
		"please log in",
		"sign in to antigravity",
		"no credentials",
		"authentication required",
	}
	agyQuotaScrubbedEnvKeys = map[string]bool{
		"GEMINI_API_KEY":                 true,
		"GOOGLE_API_KEY":                 true,
		"GOOGLE_APPLICATION_CREDENTIALS": true,
		"GOOGLE_CLOUD_PROJECT":           true,
		"GOOGLE_CLOUD_LOCATION":          true,
		"GOOGLE_CLOUD_QUOTA_PROJECT":     true,
		"GOOGLE_GENAI_USE_VERTEXAI":      true,
		"GCLOUD_PROJECT":                 true,
		"CLOUDSDK_CORE_PROJECT":          true,
		"GEMINI_HOME":                    true,
		"BROWSER":                        true,
		"ELECTRON_RUN_AS_NODE":           true,
		"CHROME_CRASHPAD_PIPE_NAME":      true,
		"SSH_CONNECTION":                 true,
		"SSH_CLIENT":                     true,
		"SSH_TTY":                        true,
		"SSH_AUTH_SOCK":                  true,
	}
)

type antigravityQuotaState struct {
	mu               sync.Mutex
	cached           *kongproto.ProviderAccountLimits
	cachedAt         time.Time
	latchedModelPath string
	signedOutPath    string
	loginCheckedAt   time.Time
}

type agyACPQuotaBucket struct {
	BucketID          string   `json:"bucketId,omitempty"`
	DisplayName       string   `json:"displayName,omitempty"`
	Description       string   `json:"description,omitempty"`
	Window            string   `json:"window,omitempty"`
	RemainingFraction *float64 `json:"remainingFraction,omitempty"`
	RemainingAmount   *float64 `json:"remainingAmount,omitempty"`
	Disabled          bool     `json:"disabled,omitempty"`
	ResetTime         string   `json:"resetTime,omitempty"`
}

type agyACPQuotaGroup struct {
	DisplayName string              `json:"displayName,omitempty"`
	Description string              `json:"description,omitempty"`
	Buckets     []agyACPQuotaBucket `json:"buckets,omitempty"`
}

type agyACPQuotaResponse struct {
	Supported   bool               `json:"supported"`
	CheckedAt   string             `json:"checkedAt,omitempty"`
	Description string             `json:"description,omitempty"`
	Groups      []agyACPQuotaGroup `json:"groups"`
}

func (c *agyACPClient) SupportsQuota() bool {
	if c == nil || len(c.initRes.AgentCapabilities.Meta) == 0 {
		return false
	}
	agyMeta, ok := c.initRes.AgentCapabilities.Meta["antigravity"].(map[string]any)
	if !ok {
		return false
	}
	quota, _ := agyMeta["quota"].(bool)
	return quota
}

func (c *agyACPClient) AntigravityQuota(ctx context.Context, refresh bool) (agyACPQuotaResponse, error) {
	params := map[string]any{}
	if refresh {
		params["refresh"] = true
	}
	var res agyACPQuotaResponse
	err := c.Call(ctx, antigravityQuotaMethod, params, &res)
	return res, err
}

func isAntigravitySubscriptionMethod(method string) bool {
	m := agentproto.NormalizeAntigravityAuthMethod(method)
	return m == agentproto.AntigravityAuthOAuthPersonal || m == agentproto.AntigravityAuthOAuthBusiness
}

func clampQuotaPercent(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
		return 0
	}
	if v > 100 {
		return 100
	}
	return v
}

func remainingFractionToUsedPercent(remaining float64) float64 {
	clamped := math.Max(0, math.Min(1, remaining))
	raw := (1 - clamped) * 100
	rounded := math.Round(raw*10_000) / 10_000
	// Never round a still-positive remaining fraction up to 100% (exhausted).
	if clamped > 0 && rounded >= 100 {
		return clampQuotaPercent(raw)
	}
	return clampQuotaPercent(rounded)
}

func parsePositiveQuotaISO(raw string) (string, int64, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", 0, false
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339} {
		if t, err := time.Parse(layout, trimmed); err == nil {
			ms := t.UTC().UnixMilli()
			if ms >= agyQuotaMinValidResetMs {
				return t.UTC().Format(time.RFC3339), ms, true
			}
			return "", 0, false
		}
	}
	return "", 0, false
}

func classifyAntigravityQuotaWindow(windowRaw, fallbackDisplay string) (kongproto.LimitWindowKind, int64, string) {
	raw := strings.ToLower(strings.TrimSpace(windowRaw))
	switch raw {
	case "weekly":
		return kongproto.LimitWindowWeekly, 7 * 24 * 60, "Weekly"
	case "monthly":
		return kongproto.LimitWindowMonthly, 30 * 24 * 60, "Monthly"
	case "daily":
		return kongproto.LimitWindowOther, 24 * 60, "Daily"
	}
	if m := agyQuotaHourWindowRe.FindStringSubmatch(raw); len(m) == 2 {
		if hours, err := strconv.ParseInt(m[1], 10, 64); err == nil && hours > 0 {
			return kongproto.LimitWindowSession, hours * 60, strconv.FormatInt(hours, 10) + "-hour"
		}
	}
	suffix := strings.TrimSpace(fallbackDisplay)
	if suffix == "" {
		suffix = "Quota"
	}
	return kongproto.LimitWindowOther, 0, suffix
}

func normalizeAntigravityBucketResetTime(resetRaw string, remaining float64, desc string, windowMins int64, refMs int64) string {
	iso, epochMs, ok := parsePositiveQuotaISO(resetRaw)
	if !ok {
		return ""
	}
	// Untouched rolling windows can report a full-window reset before any usage starts the clock.
	if remaining >= 1 && strings.TrimSpace(desc) == "" && windowMins > 0 && refMs > 0 {
		diff := epochMs - refMs - windowMins*60_000
		if diff < 0 {
			diff = -diff
		}
		if diff <= 60_000 {
			return ""
		}
	}
	return iso
}

func (d *Driver) antigravityQuotaIdentityLocked(extraTierName string) (email, planType string) {
	acct := d.computeAntigravityAccountLocked()
	email = kongproto.ValidEmailAddress(acct.AccountLabel)
	planType = agentsvc.FirstNonEmptyString(
		strings.TrimSpace(extraTierName),
		kongproto.AntigravityPlanLabel(d.agy.auth.persisted.AccountLabel),
	)
	return email, planType
}

func parseAntigravityACPQuotaResponse(resp agyACPQuotaResponse, method, accountEmail, planType string, now time.Time) kongproto.ProviderAccountLimits {
	checkedAt := now.UTC().Format(time.RFC3339)
	refMs := now.UTC().UnixMilli()
	if iso, ms, ok := parsePositiveQuotaISO(resp.CheckedAt); ok {
		checkedAt = iso
		refMs = ms
	}
	base := kongproto.ProviderAccountLimits{
		Driver:     kongproto.ProviderAntigravity,
		AccountKey: "antigravity-" + agentproto.NormalizeAntigravityAuthMethod(method),
		Email:      kongproto.ValidEmailAddress(accountEmail),
		PlanType:   strings.TrimSpace(planType),
		AuthMode:   agentproto.NormalizeAntigravityAuthMethod(method),
		CheckedAt:  checkedAt,
	}
	if !resp.Supported {
		base.UnavailableReason = "unsupported"
		return base
	}
	seen := make(map[string]int)
	var windows []kongproto.LimitWindow
	for _, grp := range resp.Groups {
		for _, b := range grp.Buckets {
			if b.Disabled || b.RemainingFraction == nil {
				continue
			}
			id := strings.TrimSpace(b.BucketID)
			rem := *b.RemainingFraction
			if id == "" || math.IsNaN(rem) || math.IsInf(rem, 0) {
				continue
			}
			kind, winMins, suffix := classifyAntigravityQuotaWindow(b.Window, b.DisplayName)
			family := agyQuotaFamilyLabel(id, grp.DisplayName, b.DisplayName)
			label := family
			if !strings.EqualFold(family, suffix) {
				label = family + " · " + suffix
			}
			w := kongproto.LimitWindow{
				ID:                 id,
				Kind:               kind,
				Label:              label,
				UsedPercent:        remainingFractionToUsedPercent(rem),
				WindowDurationMins: winMins,
				ResetsAt:           normalizeAntigravityBucketResetTime(b.ResetTime, rem, b.Description, winMins, refMs),
			}
			if idx, exists := seen[id]; exists {
				windows[idx] = w
			} else {
				seen[id] = len(windows)
				windows = append(windows, w)
			}
		}
	}
	base.Windows = windows
	return base
}

func agyQuotaFamilyLabel(bucketID, groupName, bucketName string) string {
	switch {
	case strings.HasPrefix(bucketID, "gemini-argon-"):
		return agentsvc.FirstNonEmptyString(groupName, "Gemini Argon")
	case strings.HasPrefix(bucketID, "gemini-carbon-"):
		return agentsvc.FirstNonEmptyString(groupName, "Gemini Carbon")
	case agyQuotaDefaultGeminiRe.MatchString(bucketID) || strings.HasPrefix(bucketID, "gemini-"):
		return "Gemini"
	case agyQuotaSharedThirdPartyRe.MatchString(bucketID) || strings.HasPrefix(bucketID, "3p-"):
		return "Claude & GPT (shared)"
	default:
		return agentsvc.FirstNonEmptyString(groupName, bucketName, bucketID)
	}
}

type agyCLIUsageBucket struct {
	ID                string   `json:"id,omitempty"`
	Name              string   `json:"name,omitempty"`
	Description       string   `json:"description,omitempty"`
	Window            string   `json:"window,omitempty"`
	RemainingFraction *float64 `json:"remaining_fraction,omitempty"`
	ResetTime         string   `json:"reset_time,omitempty"`
	Disabled          bool     `json:"disabled,omitempty"`
}

type agyCLIUsageEnvelope struct {
	Status         string `json:"status"`
	NumTurns       *int   `json:"num_turns,omitempty"`
	ConversationID string `json:"conversation_id,omitempty"`
	Command        *struct {
		Name string `json:"name"`
		Data struct {
			Groups []struct {
				Name    string              `json:"name,omitempty"`
				Buckets []agyCLIUsageBucket `json:"buckets,omitempty"`
			} `json:"groups"`
		} `json:"data"`
	} `json:"command,omitempty"`
}

func antigravityCLIOutputShowsModelTurn(stdout string) bool {
	for _, rawLine := range strings.Split(stdout, "\n") {
		line := strings.TrimSpace(rawLine)
		if !strings.HasPrefix(line, "{") {
			continue
		}
		var env agyCLIUsageEnvelope
		if json.Unmarshal([]byte(line), &env) != nil {
			continue
		}
		if (env.NumTurns != nil && *env.NumTurns > 0) || strings.TrimSpace(env.ConversationID) != "" {
			return true
		}
	}
	return false
}

func parseAntigravityCLIUsageWindows(stdout string, now time.Time) ([]kongproto.LimitWindow, bool) {
	refMs := now.UTC().UnixMilli()
	for _, rawLine := range strings.Split(stdout, "\n") {
		line := strings.TrimSpace(rawLine)
		if !strings.HasPrefix(line, "{") {
			continue
		}
		var env agyCLIUsageEnvelope
		if json.Unmarshal([]byte(line), &env) != nil {
			continue
		}
		if env.Status != "SUCCESS" || env.Command == nil || env.Command.Name != "usage" {
			continue
		}
		seen := make(map[string]int)
		var windows []kongproto.LimitWindow
		for _, grp := range env.Command.Data.Groups {
			for _, b := range grp.Buckets {
				if b.Disabled || b.RemainingFraction == nil {
					continue
				}
				id := strings.TrimSpace(b.ID)
				rem := *b.RemainingFraction
				if id == "" || math.IsNaN(rem) || math.IsInf(rem, 0) {
					continue
				}
				kind, winMins, suffix := classifyAntigravityQuotaWindow(b.Window, b.Name)
				family := agyQuotaFamilyLabel(id, grp.Name, b.Name)
				label := family
				if !strings.EqualFold(family, suffix) {
					label = family + " · " + suffix
				}
				w := kongproto.LimitWindow{
					ID:                 id,
					Kind:               kind,
					Label:              label,
					UsedPercent:        remainingFractionToUsedPercent(rem),
					WindowDurationMins: winMins,
					ResetsAt:           normalizeAntigravityBucketResetTime(b.ResetTime, rem, b.Description, winMins, refMs),
				}
				if idx, exists := seen[id]; exists {
					windows[idx] = w
				} else {
					seen[id] = len(windows)
					windows = append(windows, w)
				}
			}
		}
		return windows, true
	}
	return nil, false
}

func antigravityCLIOutputLooksSignedOut(output string) bool {
	if strings.TrimSpace(output) == "" {
		return false
	}
	lower := strings.ToLower(output)
	for _, phrase := range agyQuotaSignedOutPhrases {
		if strings.Contains(lower, phrase) {
			return true
		}
	}
	for _, line := range strings.Split(output, "\n") {
		idx := strings.Index(line, "AGY_ERROR:")
		if idx < 0 {
			continue
		}
		var parsed struct {
			Status    string `json:"status"`
			ErrorCode int    `json:"error_code"`
		}
		if json.Unmarshal([]byte(strings.TrimSpace(line[idx+len("AGY_ERROR:"):])), &parsed) == nil {
			if strings.EqualFold(parsed.Status, "UNAUTHENTICATED") || parsed.ErrorCode == 401 {
				return true
			}
		}
	}
	return false
}

func hasAntigravityFileCredentials(acpDir string) bool {
	if strings.TrimSpace(acpDir) == "" {
		return false
	}
	if st, err := os.Stat(filepath.Join(acpDir, "antigravity-oauth-token")); err == nil && !st.IsDir() && st.Size() > 0 {
		return true
	}
	ok, _ := hasValidAntigravityTokenFile(filepath.Join(acpDir, "acp_token.json"))
	return ok
}

func prepareAntigravityUsageCLISlot(profileDir string, auth persistedAntigravityAuth) (string, func(), error) {
	cleanProfile := strings.TrimSpace(profileDir)
	if cleanProfile == "" {
		return "", func() {}, nil
	}
	realACPDir := filepath.Join(cleanProfile, "antigravity-acp")
	if !hasAntigravityFileCredentials(realACPDir) {
		return "", func() {}, nil
	}
	helperRoot := antigravityHelperProfileDir(cleanProfile)
	if helperRoot == "" {
		return "", func() {}, nil
	}
	disposableBase := filepath.Join(helperRoot, "disposable")
	if err := os.MkdirAll(disposableBase, 0o700); err != nil {
		return "", nil, err
	}
	if runtime.GOOS != "windows" {
		_ = os.Chmod(disposableBase, 0o700)
	}
	slotDir, err := os.MkdirTemp(disposableBase, "quota-")
	if err != nil {
		return "", nil, err
	}
	if runtime.GOOS != "windows" {
		_ = os.Chmod(slotDir, 0o700)
	}
	cleanup := func() {
		_ = os.RemoveAll(slotDir)
	}
	cliDir := filepath.Join(slotDir, ".gemini", "antigravity-cli")
	configDir := filepath.Join(slotDir, ".gemini", "config")
	for _, dir := range []string{cliDir, configDir} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			cleanup()
			return "", nil, err
		}
		if runtime.GOOS != "windows" {
			_ = os.Chmod(dir, 0o700)
		}
	}
	for _, name := range []string{"settings.json", "acp_token.json", "antigravity-oauth-token"} {
		linkOrCopyAntigravityAuthFile(filepath.Join(realACPDir, name), filepath.Join(cliDir, name))
	}
	settingsPath := filepath.Join(cliDir, "settings.json")
	if _, err := os.Stat(settingsPath); err != nil {
		writeAntigravityProfileSettings(settingsPath, agentproto.NormalizeAntigravityAuthMethod(auth.Method), auth.GCPProject, auth.GCPLocation)
	}
	return slotDir, cleanup, nil
}

func buildAntigravityUsageCLIEnv(baseEnv []string, profileDir, isolatedHomeDir string) []string {
	isolatedHome := strings.TrimSpace(isolatedHomeDir)
	out := make([]string, 0, len(baseEnv)+6)
	for _, kv := range baseEnv {
		k, _, _ := strings.Cut(kv, "=")
		upper := strings.ToUpper(k)
		if agyQuotaScrubbedEnvKeys[upper] || strings.HasPrefix(upper, "ANTIGRAVITY_") || strings.HasPrefix(upper, "AGY_") {
			continue
		}
		if isolatedHome != "" && (upper == "HOME" || (runtime.GOOS == "windows" && upper == "USERPROFILE")) {
			continue
		}
		out = append(out, kv)
	}
	if isolatedHome != "" {
		out = append(out,
			"HOME="+isolatedHome,
			"AGY_ACP_FORCE_FILE_STORAGE=1",
			"AGY_CLI_FORCE_FILE_TOKEN_STORAGE=1",
		)
		if runtime.GOOS == "windows" {
			out = append(out, "USERPROFILE="+isolatedHome)
		}
	}
	if strings.TrimSpace(profileDir) != "" {
		out = append(out, "GEMINI_HOME="+profileDir)
	}
	out = append(out, "AGY_CLI_DISABLE_AUTO_UPDATE=true")
	return out
}

func (d *Driver) recordCachedAntigravityQuota(lim kongproto.ProviderAccountLimits) {
	d.agy.quota.mu.Lock()
	cp := lim
	if len(lim.Windows) > 0 {
		cp.Windows = append([]kongproto.LimitWindow(nil), lim.Windows...)
	}
	d.agy.quota.cached = &cp
	d.agy.quota.cachedAt = time.Now()
	d.agy.quota.mu.Unlock()
	if d.svc != nil && len(cp.Windows) > 0 {
		d.svc.NotifyRateLimitsUpdated(cp)
	}
}

func (d *Driver) clearCachedAntigravityQuota() {
	d.agy.quota.mu.Lock()
	d.agy.quota.cached = nil
	d.agy.quota.cachedAt = time.Time{}
	d.agy.quota.mu.Unlock()
}

// CachedUsageLimits implements agentsvc.CachedUsageLimitsProvider.
func (d *Driver) CachedUsageLimits() []kongproto.ProviderAccountLimits {
	if d == nil {
		return nil
	}
	d.agy.quota.mu.Lock()
	defer d.agy.quota.mu.Unlock()
	if d.agy.quota.cached == nil {
		return nil
	}
	cp := *d.agy.quota.cached
	if len(d.agy.quota.cached.Windows) > 0 {
		cp.Windows = append([]kongproto.LimitWindow(nil), d.agy.quota.cached.Windows...)
	}
	return []kongproto.ProviderAccountLimits{cp}
}

// ProbeUsageLimits implements agentsvc.UsageLimitsProber using only official Antigravity channels:
// ACP `_antigravity/quota` when advertised by a live runtime, falling back to `agy -p /usage`.
func (d *Driver) ProbeUsageLimits(ctx context.Context, refresh bool) []kongproto.ProviderAccountLimits {
	if d == nil || d.svc == nil {
		return nil
	}
	d.agy.rt.mu.Lock()
	authCfg := d.agy.auth.persisted
	acct := d.computeAntigravityAccountLocked()
	email, planType := d.antigravityQuotaIdentityLocked("")
	activeClient := d.agy.rt.client
	if activeClient == nil {
		activeClient = d.agy.rt.restrictedClient
	}
	hasConnFactory := d.agy.rt.connFactory != nil
	d.agy.rt.mu.Unlock()

	if !acct.SignedIn || !isAntigravitySubscriptionMethod(authCfg.Method) {
		return nil
	}
	if !refresh {
		d.agy.quota.mu.Lock()
		if d.agy.quota.cached != nil && time.Since(d.agy.quota.cachedAt) < antigravityQuotaCacheTTL {
			cp := *d.agy.quota.cached
			if len(d.agy.quota.cached.Windows) > 0 {
				cp.Windows = append([]kongproto.LimitWindow(nil), d.agy.quota.cached.Windows...)
			}
			d.agy.quota.mu.Unlock()
			return []kongproto.ProviderAccountLimits{cp}
		}
		d.agy.quota.mu.Unlock()
	}

	// 1. Prefer ACP `_antigravity/quota` on an already-running client when advertised (#45176).
	if activeClient != nil && activeClient.SupportsQuota() {
		if lim, ok := d.probeAntigravityQuotaViaClient(ctx, activeClient, authCfg.Method, email, planType, refresh); ok {
			d.recordCachedAntigravityQuota(lim)
			return []kongproto.ProviderAccountLimits{lim}
		}
	}

	// 2. Fall back to official CLI `agy -p /usage --output-format json` (#43788) when not disabled.
	if hasConnFactory || strings.EqualFold(strings.TrimSpace(os.Getenv("ANTIGRAVITY_USAGE_LIMITS_DISABLE")), "1") {
		return d.CachedUsageLimits()
	}
	if lim, ok := d.probeAntigravityQuotaViaCLI(ctx, authCfg, email, planType, refresh); ok {
		d.recordCachedAntigravityQuota(lim)
		return []kongproto.ProviderAccountLimits{lim}
	}
	return d.CachedUsageLimits()
}

func (d *Driver) probeAntigravityQuotaViaClient(ctx context.Context, client *agyACPClient, method, accountEmail, planType string, refresh bool) (kongproto.ProviderAccountLimits, bool) {
	if client == nil || !client.SupportsQuota() {
		return kongproto.ProviderAccountLimits{}, false
	}
	qCtx, cancel := context.WithTimeout(ctx, antigravityQuotaRequestTimeout)
	defer cancel()
	resp, err := client.AntigravityQuota(qCtx, refresh)
	if err != nil {
		if isAntigravityMethodNotFound(err) {
			return kongproto.ProviderAccountLimits{}, false
		}
		if isAntigravityLoginRefused(err) {
			d.verifyLogin(ctx)
		}
		return kongproto.ProviderAccountLimits{
			Driver:            kongproto.ProviderAntigravity,
			AccountKey:        "antigravity-" + agentproto.NormalizeAntigravityAuthMethod(method),
			Email:             kongproto.ValidEmailAddress(accountEmail),
			PlanType:          strings.TrimSpace(planType),
			AuthMode:          agentproto.NormalizeAntigravityAuthMethod(method),
			CheckedAt:         time.Now().UTC().Format(time.RFC3339),
			UnavailableReason: "probeFailed",
			Message:           "Could not read Antigravity limits. Refresh limits to retry.",
		}, true
	}
	return parseAntigravityACPQuotaResponse(resp, method, accountEmail, planType, time.Now()), true
}

func (d *Driver) probeAntigravityQuotaViaCLI(ctx context.Context, authCfg persistedAntigravityAuth, accountEmail, planType string, refresh bool) (kongproto.ProviderAccountLimits, bool) {
	binState := d.binaryStatus(ctx)
	if !binState.Installed || binState.Compatibility == "legacy" || strings.TrimSpace(binState.ExecutablePath) == "" {
		return kongproto.ProviderAccountLimits{}, false
	}
	if sv, ok := agentproto.ParseSemverToken(normalizeAntigravityVersionString(binState.InstalledVersion)); !ok || !sv.AtLeast(1, 1, 11) {
		return kongproto.ProviderAccountLimits{}, false
	}
	exePath, baseEnv, release, err := d.AcquireAntigravityBinary(ctx)
	if err != nil {
		return kongproto.ProviderAccountLimits{}, false
	}
	defer release()

	d.agy.quota.mu.Lock()
	if d.agy.quota.latchedModelPath == exePath {
		d.agy.quota.mu.Unlock()
		return kongproto.ProviderAccountLimits{}, false
	}
	if !refresh && d.agy.quota.signedOutPath == exePath {
		d.agy.quota.mu.Unlock()
		return kongproto.ProviderAccountLimits{}, false
	}
	d.agy.quota.mu.Unlock()

	stdout, stderr, interactiveAuth, runErr := runAntigravityCLIUsageCommand(ctx, exePath, baseEnv, d.svc.AntigravityProfileRootDir(), authCfg)
	if antigravityCLIOutputShowsModelTurn(stdout) {
		d.agy.quota.mu.Lock()
		d.agy.quota.latchedModelPath = exePath
		d.agy.quota.mu.Unlock()
		return kongproto.ProviderAccountLimits{}, false
	}
	if interactiveAuth || antigravityCLIOutputLooksSignedOut(stderr+"\n"+stdout) {
		d.agy.quota.mu.Lock()
		d.agy.quota.signedOutPath = exePath
		d.agy.quota.mu.Unlock()
		d.verifyLogin(ctx)
		return kongproto.ProviderAccountLimits{}, false
	}
	now := time.Now()
	windows, parsed := parseAntigravityCLIUsageWindows(stdout, now)
	if !parsed || runErr != nil && len(windows) == 0 {
		return kongproto.ProviderAccountLimits{}, false
	}
	d.agy.quota.mu.Lock()
	if d.agy.quota.signedOutPath == exePath {
		d.agy.quota.signedOutPath = ""
	}
	d.agy.quota.mu.Unlock()
	method := agentproto.NormalizeAntigravityAuthMethod(authCfg.Method)
	return kongproto.ProviderAccountLimits{
		Driver:     kongproto.ProviderAntigravity,
		AccountKey: "antigravity-" + method,
		Email:      kongproto.ValidEmailAddress(accountEmail),
		PlanType:   strings.TrimSpace(planType),
		AuthMode:   method,
		CheckedAt:  now.UTC().Format(time.RFC3339),
		Windows:    windows,
	}, true
}

func runAntigravityCLIUsageCommand(ctx context.Context, exePath string, baseEnv []string, profileDir string, auth persistedAntigravityAuth) (stdout, stderr string, interactiveAuth bool, err error) {
	slotHome, cleanupSlot, slotErr := prepareAntigravityUsageCLISlot(profileDir, auth)
	if slotErr != nil {
		return "", "", false, slotErr
	}
	defer cleanupSlot()

	nullPath := "/dev/null"
	if runtime.GOOS == "windows" {
		nullPath = "NUL"
	}
	pCtx, cancel := context.WithTimeout(ctx, antigravityQuotaRequestTimeout)
	defer cancel()

	cmd := exec.CommandContext(pCtx, exePath, "-p", "/usage", "--output-format", "json", "--print-timeout", "20s", "--log-file", nullPath)
	agentsvc.HideCmdWindow(cmd)
	cmd.Stdin = nil
	if slotHome != "" {
		cmd.Dir = slotHome
	}
	cmd.Env = buildAntigravityUsageCLIEnv(baseEnv, profileDir, slotHome)
	cmd.WaitDelay = time.Second

	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		return "", "", false, err
	}
	stderrPipe, err := cmd.StderrPipe()
	if err != nil {
		return "", "", false, err
	}
	if err := cmd.Start(); err != nil {
		return "", "", false, err
	}

	var outBuf, errBuf bytes.Buffer
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, _ = io.Copy(&outBuf, io.LimitReader(stdoutPipe, antigravityQuotaMaxOutputBytes))
	}()
	go func() {
		defer wg.Done()
		sc := bufio.NewScanner(io.LimitReader(stderrPipe, antigravityQuotaMaxOutputBytes))
		sc.Buffer(make([]byte, 0, 8*1024), 128*1024)
		for sc.Scan() {
			line := sc.Text()
			errBuf.WriteString(line)
			errBuf.WriteByte('\n')
			if strings.Contains(line, antigravityInteractiveAuthMark) {
				interactiveAuth = true
				cancel()
				if cmd.Process != nil {
					_ = cmd.Process.Kill()
				}
				return
			}
		}
	}()
	wg.Wait()
	waitErr := cmd.Wait()
	if interactiveAuth {
		return outBuf.String(), errBuf.String(), true, errors.New("antigravity interactive sign-in required")
	}
	return outBuf.String(), errBuf.String(), false, waitErr
}
