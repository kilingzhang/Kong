package usagesvc

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	agyDefaultOAuthBase     = "https://oauth2.googleapis.com"
	agyDefaultUserInfoURL   = "https://www.googleapis.com/oauth2/v2/userinfo"
	agyDailyEndpoint        = "https://daily-cloudcode-pa.googleapis.com"
	agyProdEndpoint         = "https://cloudcode-pa.googleapis.com"
	agyLimitsCacheTTL       = 60 * time.Second
	agyAccessTokenMarginMs  = int64(60_000)
	agySummaryUntouchedSlop = int64(60_000)
)

type antigravityCachedToken struct {
	Fingerprint string
	AccountKey  string
	Email       string
	AccessToken string
	ExpiresAtMs int64
}

type agyTokenCandidate struct {
	canonicalPath string
	authMethod    string // "oauth-personal" | "oauth-business"
	clientID      string
	clientSecret  string
	refreshToken  string
	accessToken   string
	expiryDateMs  int64
	projectID     string
}

type agyQuotaRaw struct {
	RemainingFraction *float64 `json:"remainingFraction"`
	ResetTime         string   `json:"resetTime"`
}

type agyBucketRaw struct {
	BucketID          string   `json:"bucketId"`
	Window            string   `json:"window"`
	DisplayName       string   `json:"displayName"`
	Description       *string  `json:"description"`
	Disabled          bool     `json:"disabled"`
	RemainingFraction *float64 `json:"remainingFraction"`
	ResetTime         string   `json:"resetTime"`
}

type agySummaryResponseRaw struct {
	Groups []struct {
		DisplayName string         `json:"displayName"`
		Buckets     []agyBucketRaw `json:"buckets"`
	} `json:"groups"`
	Buckets []agyBucketRaw `json:"buckets"`
}

type agyModelsResponseRaw struct {
	Models map[string]struct {
		ModelProvider   string       `json:"modelProvider"`
		QuotaInfo       *agyQuotaRaw `json:"quotaInfo"`
		WeeklyQuotaInfo *agyQuotaRaw `json:"weeklyQuotaInfo"`
	} `json:"models"`
}

func antigravityUserAgent() string {
	plat := runtime.GOOS
	if plat == "windows" {
		plat = "win32"
	}
	arch := runtime.GOARCH
	switch arch {
	case "amd64":
		arch = "x64"
	case "386":
		arch = "ia32"
	}
	return fmt.Sprintf("antigravity/hub/2.24.0 (aidev_client; os_type=%s; arch=%s; cl=963137146)", plat, arch)
}

func sha256HexString(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func normalizeISOUTC(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t.UTC().Format(time.RFC3339)
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t.UTC().Format(time.RFC3339)
	}
	return ""
}

func ParseAntigravitySummaryWindows(raw []byte, requestedAtMs int64) ([]LimitWindow, error) {
	var summary agySummaryResponseRaw
	if err := json.Unmarshal(raw, &summary); err != nil {
		return nil, err
	}

	type bucketGroup struct {
		displayName string
		buckets     []agyBucketRaw
	}
	var groups []bucketGroup
	hasGroupBuckets := false
	for _, g := range summary.Groups {
		if len(g.Buckets) > 0 {
			hasGroupBuckets = true
			break
		}
	}
	if hasGroupBuckets {
		for _, g := range summary.Groups {
			groups = append(groups, bucketGroup{displayName: g.DisplayName, buckets: g.Buckets})
		}
	} else if len(summary.Buckets) > 0 {
		groups = append(groups, bucketGroup{buckets: summary.Buckets})
	}

	seen := make(map[string]bool)
	var out []LimitWindow
	for _, grp := range groups {
		for _, b := range grp.buckets {
			if b.Disabled || strings.TrimSpace(b.BucketID) == "" || b.RemainingFraction == nil {
				continue
			}
			remFrac := *b.RemainingFraction
			if math.IsNaN(remFrac) || math.IsInf(remFrac, 0) {
				continue
			}
			grpName := strings.TrimSpace(grp.displayName)
			var family string
			switch {
			case strings.HasPrefix(b.BucketID, "gemini-argon-"):
				family = grpName
				if family == "" {
					family = "Gemini Argon"
				}
			case strings.HasPrefix(b.BucketID, "gemini-carbon-"):
				family = grpName
				if family == "" {
					family = "Gemini Carbon"
				}
			case strings.HasPrefix(b.BucketID, "gemini-"):
				family = "Gemini"
			case strings.HasPrefix(b.BucketID, "3p-"):
				family = "Claude & GPT (shared)"
			default:
				family = grpName
				if family == "" {
					family = b.BucketID
				}
			}

			var kind LimitWindowKind
			var winMins int64
			var suffix string
			switch b.Window {
			case "weekly":
				kind = LimitWindowWeekly
				winMins = 7 * 24 * 60
				suffix = "Weekly"
			case "5h":
				kind = LimitWindowSession
				winMins = 5 * 60
				suffix = "5-hour"
			default:
				kind = LimitWindowOther
				suffix = strings.TrimSpace(b.DisplayName)
				if suffix == "" {
					suffix = "Quota"
				}
			}

			resetAt := normalizeISOUTC(b.ResetTime)
			if resetAt != "" && remFrac == 1 && b.Description == nil && winMins > 0 && requestedAtMs > 0 {
				if rtMs := parseTimeMs(resetAt); rtMs > 0 {
					diff := rtMs - requestedAtMs - winMins*60_000
					if diff < 0 {
						diff = -diff
					}
					if diff <= agySummaryUntouchedSlop {
						resetAt = ""
					}
				}
			}

			if seen[b.BucketID] {
				continue
			}
			seen[b.BucketID] = true
			clamped := max(0.0, min(1.0, remFrac))
			out = append(out, LimitWindow{
				ID:                 b.BucketID,
				Kind:               kind,
				Label:              fmt.Sprintf("%s · %s", family, suffix),
				UsedPercent:        (1.0 - clamped) * 100.0,
				WindowDurationMins: winMins,
				ResetsAt:           resetAt,
			})
		}
	}
	return out, nil
}

func ParseAntigravityModelWindows(raw []byte) ([]LimitWindow, error) {
	var parsed agyModelsResponseRaw
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, err
	}

	var order []string
	byID := make(map[string]LimitWindow)

	modelIDs := make([]string, 0, len(parsed.Models))
	for id := range parsed.Models {
		modelIDs = append(modelIDs, id)
	}
	sort.Strings(modelIDs)

	for _, modelID := range modelIDs {
		m := parsed.Models[modelID]
		var family string
		switch {
		case m.ModelProvider == "MODEL_PROVIDER_GOOGLE" || strings.HasPrefix(modelID, "gemini-"):
			family = "Gemini"
		case m.ModelProvider == "MODEL_PROVIDER_ANTHROPIC" || strings.HasPrefix(modelID, "claude-"):
			family = "Claude"
		case m.ModelProvider == "MODEL_PROVIDER_OPENAI" || strings.HasPrefix(modelID, "gpt-"):
			family = "GPT"
		default:
			continue
		}

		entries := []struct {
			suffix string
			q      *agyQuotaRaw
		}{
			{suffix: "quota", q: m.QuotaInfo},
			{suffix: "weekly", q: m.WeeklyQuotaInfo},
		}
		for _, ent := range entries {
			if ent.q == nil || ent.q.RemainingFraction == nil {
				continue
			}
			rf := *ent.q.RemainingFraction
			if math.IsNaN(rf) || math.IsInf(rf, 0) {
				continue
			}
			id := strings.ToLower(family) + "-" + ent.suffix
			kind := LimitWindowOther
			labelSuffix := "Reported quota"
			var mins int64
			if ent.suffix == "weekly" {
				kind = LimitWindowWeekly
				labelSuffix = "Weekly"
				mins = 7 * 24 * 60
			}
			w := LimitWindow{
				ID:                 id,
				Kind:               kind,
				Label:              fmt.Sprintf("%s · %s", family, labelSuffix),
				UsedPercent:        (1.0 - max(0.0, min(1.0, rf))) * 100.0,
				WindowDurationMins: mins,
				ResetsAt:           normalizeISOUTC(ent.q.ResetTime),
			}
			prev, exists := byID[id]
			if !exists {
				order = append(order, id)
				byID[id] = w
			} else if w.UsedPercent > prev.UsedPercent {
				byID[id] = w
			}
		}
	}

	out := make([]LimitWindow, 0, len(order))
	for _, id := range order {
		out = append(out, byID[id])
	}
	return out, nil
}

func readAntigravityAuthMethod(tokenPath string) (string, bool) {
	candidates := []string{
		filepath.Join(filepath.Dir(tokenPath), "settings.json"),
		filepath.Join(filepath.Dir(filepath.Dir(tokenPath)), "settings.json"),
	}
	for _, sp := range candidates {
		raw, err := os.ReadFile(sp)
		if err != nil {
			continue
		}
		var doc struct {
			Auth struct {
				Type string `json:"type"`
			} `json:"auth"`
		}
		if json.Unmarshal(raw, &doc) == nil && strings.TrimSpace(doc.Auth.Type) != "" {
			switch strings.TrimSpace(doc.Auth.Type) {
			case "oauth-business":
				return "oauth-business", true
			case "oauth-personal":
				return "oauth-personal", true
			default:
				// Match T3 Code: gemini-api-key and agent-platform do not use OAuth quota probing.
				return "", false
			}
		}
	}
	return "oauth-personal", true
}

func (s *Service) discoverAntigravityTokens(_ int64) []agyTokenCandidate {
	envVal := strings.TrimSpace(s.getenv("ANTIGRAVITY_TOKEN_FILE"))
	if strings.EqualFold(envVal, "none") || strings.EqualFold(envVal, "off") {
		return nil
	}

	var rawPaths []string
	if envVal != "" {
		for _, p := range strings.Split(envVal, ",") {
			if clean := strings.TrimSpace(p); clean != "" {
				rawPaths = append(rawPaths, s.expandPath(clean))
			}
		}
	} else if s.stateDir != "" {
		// Match T3 Code strictly: only read acp_token.json inside Kong's own isolated Antigravity profiles.
		// Never touch ~/.gemini/oauth_creds.json (gemini-cli) or external IDE/CLI token files.
		if isAntigravityExplicitlyLoggedOut(s.stateDir) {
			return nil
		}
		matches, err := filepath.Glob(filepath.Join(s.stateDir, "providers", "antigravity", "*", "antigravity-acp", "acp_token.json"))
		if err == nil {
			sort.Strings(matches)
			rawPaths = append(rawPaths, matches...)
		}
	}

	seen := make(map[string]bool)
	var out []agyTokenCandidate
	for _, p := range rawPaths {
		abs, err := filepath.Abs(p)
		if err != nil {
			abs = filepath.Clean(p)
		}
		canon := abs
		if real, err := filepath.EvalSymlinks(abs); err == nil {
			canon = real
		}
		if seen[canon] {
			continue
		}
		seen[canon] = true

		authMethod, oauthSupported := readAntigravityAuthMethod(abs)
		if !oauthSupported {
			continue
		}

		raw, err := os.ReadFile(abs)
		if err != nil {
			continue
		}
		var doc struct {
			ClientID     string `json:"client_id"`
			ClientSecret string `json:"client_secret"`
			RefreshToken string `json:"refresh_token"`
			ProjectID    string `json:"project_id"`
		}
		if json.Unmarshal(raw, &doc) != nil {
			continue
		}
		if strings.TrimSpace(doc.ClientID) == "" ||
			strings.TrimSpace(doc.ClientSecret) == "" ||
			strings.TrimSpace(doc.RefreshToken) == "" {
			continue
		}
		out = append(out, agyTokenCandidate{
			canonicalPath: canon,
			authMethod:    authMethod,
			clientID:      strings.TrimSpace(doc.ClientID),
			clientSecret:  strings.TrimSpace(doc.ClientSecret),
			refreshToken:  strings.TrimSpace(doc.RefreshToken),
			projectID:     strings.TrimSpace(doc.ProjectID),
		})
	}
	return out
}

func (s *Service) antigravityHTTPClient() *http.Client {
	if s.httpClient != nil {
		return s.httpClient
	}
	return &http.Client{
		Timeout: 10 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

func (s *Service) doAgyJSON(ctx context.Context, method, rawURL string, headers map[string]string, body []byte) ([]byte, error) {
	reqCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	var r io.Reader
	if body != nil {
		r = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(reqCtx, method, rawURL, r)
	if err != nil {
		return nil, err
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := s.antigravityHTTPClient().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("http %d", resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024))
}

func isAntigravityExplicitlyLoggedOut(stateDir string) bool {
	if strings.TrimSpace(stateDir) == "" {
		return false
	}
	raw, err := os.ReadFile(filepath.Join(filepath.Clean(stateDir), "antigravity_auth_config.json"))
	if err != nil {
		return false
	}
	var doc struct {
		ExplicitLoggedOut bool `json:"explicit_logged_out"`
	}
	return json.Unmarshal(raw, &doc) == nil && doc.ExplicitLoggedOut
}

func (s *Service) probeAntigravityLimits(ctx context.Context, refresh bool) []ProviderAccountLimits {
	now := s.now().UTC()
	nowMs := now.UnixMilli()

	cands := s.discoverAntigravityTokens(nowMs)
	if len(cands) == 0 {
		s.mu.Lock()
		s.agyLastLimits = nil
		s.agyLimitsAt = time.Time{}
		clear(s.agyTokenCache)
		s.mu.Unlock()
		return nil
	}

	s.mu.Lock()
	if !refresh && !s.agyLimitsAt.IsZero() && now.Sub(s.agyLimitsAt) < agyLimitsCacheTTL && len(s.agyLastLimits) > 0 {
		cp := append([]ProviderAccountLimits(nil), s.agyLastLimits...)
		s.mu.Unlock()
		return cp
	}
	oauthBase := s.agyOAuthURL
	customEndpoints := append([]string(nil), s.agyAPIEndpoints...)
	s.mu.Unlock()

	results := make([]ProviderAccountLimits, len(cands))
	var wg sync.WaitGroup
	for i, cand := range cands {
		wg.Add(1)
		go func(idx int, c agyTokenCandidate) {
			defer wg.Done()
			results[idx] = s.probeSingleAntigravityAccount(ctx, c, now, oauthBase, customEndpoints)
		}(i, cand)
	}
	wg.Wait()

	var nonEmpty []ProviderAccountLimits
	for _, r := range results {
		if r.Driver != "" {
			nonEmpty = append(nonEmpty, r)
		}
	}

	// Preserve last successful windows if all live probes failed transiently.
	hasWindows := false
	for _, a := range nonEmpty {
		if len(a.Windows) > 0 {
			hasWindows = true
			break
		}
	}

	s.mu.Lock()
	if hasWindows {
		s.agyLastLimits = append([]ProviderAccountLimits(nil), nonEmpty...)
		s.agyLimitsAt = now
	} else if len(s.agyLastLimits) > 0 {
		// Only retain cached windows for the same account; never leak a previous account's quota.
		probedKeys := make(map[string]bool, len(nonEmpty))
		for _, a := range nonEmpty {
			if a.AccountKey != "" {
				probedKeys[a.AccountKey] = true
			}
		}
		sameAccount := len(probedKeys) > 0
		for _, prev := range s.agyLastLimits {
			if prev.AccountKey == "" || !probedKeys[prev.AccountKey] {
				sameAccount = false
				break
			}
		}
		if sameAccount {
			nonEmpty = append([]ProviderAccountLimits(nil), s.agyLastLimits...)
		} else {
			s.agyLastLimits = nil
			s.agyLimitsAt = time.Time{}
		}
	}
	s.mu.Unlock()

	return nonEmpty
}

func (s *Service) probeSingleAntigravityAccount(
	ctx context.Context,
	cand agyTokenCandidate,
	now time.Time,
	oauthBase string,
	customEndpoints []string,
) ProviderAccountLimits {
	checkedAt := now.UTC().Format(time.RFC3339)
	nowMs := now.UnixMilli()

	fp := sha256HexString(cand.clientID + "\x00" + cand.refreshToken + "\x00" + cand.projectID)
	if cand.clientID == "" {
		fp = sha256HexString("oauth-creds\x00" + cand.refreshToken + "\x00" + cand.accessToken)
	}

	tokenEndpoint := agyDefaultOAuthBase + "/token"
	userInfoEndpoint := agyDefaultUserInfoURL
	if oauthBase != "" {
		base := strings.TrimRight(oauthBase, "/")
		tokenEndpoint = base + "/token"
		userInfoEndpoint = base + "/oauth2/v2/userinfo"
	}

	var accessToken, accountKey, email string
	s.mu.Lock()
	cached := s.agyTokenCache[cand.canonicalPath]
	if cached != nil && cached.Fingerprint == fp && cached.ExpiresAtMs > nowMs+agyAccessTokenMarginMs {
		accessToken = cached.AccessToken
		accountKey = cached.AccountKey
		email = cached.Email
	}
	s.mu.Unlock()

	if accessToken == "" {
		var expiresAtMs int64
		if cand.clientID != "" && cand.clientSecret != "" && cand.refreshToken != "" {
			form := url.Values{
				"client_id":     {cand.clientID},
				"client_secret": {cand.clientSecret},
				"refresh_token": {cand.refreshToken},
				"grant_type":    {"refresh_token"},
			}
			rawTok, err := s.doAgyJSON(ctx, http.MethodPost, tokenEndpoint, map[string]string{
				"Content-Type": "application/x-www-form-urlencoded",
			}, []byte(form.Encode()))
			if err != nil {
				return ProviderAccountLimits{
					Driver:            ProviderAntigravity,
					AccountKey:        fp,
					AuthMode:          cand.authMethod,
					PlanType:          cand.authMethod,
					CheckedAt:         checkedAt,
					UnavailableReason: "probeFailed",
					Message:           "Could not read Antigravity limits.",
				}
			}
			var tokResp struct {
				AccessToken string  `json:"access_token"`
				ExpiresIn   float64 `json:"expires_in"`
			}
			if err := json.Unmarshal(rawTok, &tokResp); err != nil || tokResp.AccessToken == "" || tokResp.ExpiresIn <= 0 {
				return ProviderAccountLimits{
					Driver:            ProviderAntigravity,
					AccountKey:        fp,
					AuthMode:          cand.authMethod,
					PlanType:          cand.authMethod,
					CheckedAt:         checkedAt,
					UnavailableReason: "probeFailed",
					Message:           "Could not decode Antigravity access token.",
				}
			}
			accessToken = tokResp.AccessToken
			expiresAtMs = nowMs + int64(tokResp.ExpiresIn*1000.0)
		} else {
			accessToken = cand.accessToken
			expiresAtMs = cand.expiryDateMs
		}

		accountKey = fp
		if rawUI, err := s.doAgyJSON(ctx, http.MethodGet, userInfoEndpoint, map[string]string{
			"Authorization": "Bearer " + accessToken,
		}, nil); err == nil {
			var uiDoc struct {
				ID    string `json:"id"`
				Email string `json:"email"`
			}
			if json.Unmarshal(rawUI, &uiDoc) == nil {
				if uiDoc.ID != "" {
					accountKey = sha256HexString("google-account\x00" + uiDoc.ID)
				}
				email = strings.TrimSpace(uiDoc.Email)
			}
		}

		s.mu.Lock()
		s.agyTokenCache[cand.canonicalPath] = &antigravityCachedToken{
			Fingerprint: fp,
			AccountKey:  accountKey,
			Email:       email,
			AccessToken: accessToken,
			ExpiresAtMs: expiresAtMs,
		}
		s.mu.Unlock()
	}

	endpoints := customEndpoints
	if len(endpoints) == 0 {
		if cand.authMethod == "oauth-business" {
			endpoints = []string{agyProdEndpoint, agyDailyEndpoint}
		} else {
			endpoints = []string{agyDailyEndpoint, agyProdEndpoint}
		}
	}

	reqBody := []byte("{}")
	if cand.projectID != "" {
		reqBody, _ = json.Marshal(map[string]string{"project": cand.projectID})
	}
	ua := antigravityUserAgent()

	fetchWindows := func(operation string, parse func(raw []byte, reqAtMs int64) ([]LimitWindow, error)) []LimitWindow {
		perEndpoint := make([][]LimitWindow, len(endpoints))
		var wg sync.WaitGroup
		for idx, ep := range endpoints {
			wg.Add(1)
			go func(pos int, base string) {
				defer wg.Done()
				reqAtMs := s.now().UnixMilli()
				urlStr := strings.TrimRight(base, "/") + "/v1internal:" + operation
				raw, err := s.doAgyJSON(ctx, http.MethodPost, urlStr, map[string]string{
					"Authorization": "Bearer " + accessToken,
					"User-Agent":    ua,
					"Content-Type":  "application/json",
				}, reqBody)
				if err != nil {
					return
				}
				wins, err := parse(raw, reqAtMs)
				if err == nil {
					perEndpoint[pos] = wins
				}
			}(idx, ep)
		}
		wg.Wait()

		seen := make(map[string]bool)
		var merged []LimitWindow
		for _, list := range perEndpoint {
			for _, w := range list {
				if !seen[w.ID] {
					seen[w.ID] = true
					merged = append(merged, w)
				}
			}
		}
		return merged
	}

	windows := fetchWindows("retrieveUserQuotaSummary", ParseAntigravitySummaryWindows)
	if len(windows) == 0 {
		windows = fetchWindows("fetchAvailableModels", func(raw []byte, _ int64) ([]LimitWindow, error) {
			return ParseAntigravityModelWindows(raw)
		})
	}

	if len(windows) == 0 {
		return ProviderAccountLimits{
			Driver:            ProviderAntigravity,
			AccountKey:        accountKey,
			Email:             email,
			AuthMode:          cand.authMethod,
			PlanType:          cand.authMethod,
			CheckedAt:         checkedAt,
			UnavailableReason: "probeFailed",
			Message:           "Antigravity did not return usable quota information.",
		}
	}

	return ProviderAccountLimits{
		Driver:     ProviderAntigravity,
		AccountKey: accountKey,
		Email:      email,
		AuthMode:   cand.authMethod,
		PlanType:   cand.authMethod,
		CheckedAt:  checkedAt,
		Windows:    windows,
	}
}
