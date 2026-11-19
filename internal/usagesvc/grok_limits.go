package usagesvc

import (
	"context"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const defaultGrokUsageURL = "https://cli-chat-proxy.grok.com/v1/billing?format=credits"

var grokTOMLOverrideSectionRE = regexp.MustCompile(`(?m)^\s*(?:\[\[?\s*)?["']?(?:auth|grok_com_config|endpoints)["']?\s*[.\]=]`)

func parseGrokUsageResponse(raw []byte, checkedAt string) ([]LimitWindow, bool) {
	var body struct {
		Config *struct {
			CreditUsagePercent *float64 `json:"creditUsagePercent"`
			CurrentPeriod      *struct {
				Type  string `json:"type"`
				Start any    `json:"start"`
				End   string `json:"end"`
			} `json:"currentPeriod"`
		} `json:"config"`
	}
	if json.Unmarshal(raw, &body) != nil || body.Config == nil {
		return nil, false
	}
	p := body.Config.CurrentPeriod
	pType := ""
	if p != nil {
		pType = strings.TrimPrefix(p.Type, "USAGE_PERIOD_TYPE_")
	}
	kind := LimitWindowOther
	label := "Subscription"
	switch pType {
	case "WEEKLY":
		kind = LimitWindowWeekly
		label = "Weekly"
	case "MONTHLY":
		kind = LimitWindowMonthly
		label = "Monthly"
	}

	var startMs, endMs int64
	var okStart, okEnd bool
	if p != nil {
		if sStr, ok := p.Start.(string); ok {
			if st, okT := parseISO8601Strict(sStr); okT {
				startMs = st.UnixMilli()
				okStart = true
			}
		}
		if et, okT := parseISO8601Strict(p.End); okT {
			endMs = et.UnixMilli()
			okEnd = true
		}
	}
	var durMins int64
	if okStart && okEnd && endMs > startMs {
		durMins = int64(math.Round(float64(endMs-startMs) / 60000.0))
	}

	usedPtr := body.Config.CreditUsagePercent
	var used float64
	if usedPtr == nil {
		if (kind == LimitWindowWeekly || kind == LimitWindowMonthly) && okStart && okEnd && startMs < endMs {
			used = 0
		} else {
			return nil, true
		}
	} else {
		used = *usedPtr
		if math.IsNaN(used) || math.IsInf(used, 0) {
			return nil, true
		}
	}

	resetsAt := ""
	if okEnd && endMs > 0 {
		resetsAt = time.UnixMilli(endMs).UTC().Format(time.RFC3339)
	}
	return []LimitWindow{{
		ID:                 "subscription",
		Kind:               kind,
		Label:              label,
		UsedPercent:        ClampPercent(used),
		WindowDurationMins: durMins,
		ResetsAt:           resetsAt,
	}}, true
}

func parseISO8601Strict(v string) (time.Time, bool) {
	if v == "" || v != strings.TrimSpace(v) {
		return time.Time{}, false
	}
	if t, err := time.Parse(time.RFC3339Nano, v); err == nil {
		return t, true
	}
	if t, err := time.Parse(time.RFC3339, v); err == nil {
		return t, true
	}
	return time.Time{}, false
}

func (s *Service) readGrokCredential() (email, token string, ok bool) {
	if s.getenv("GROK_LIMITS_DISABLE") == "1" {
		return "", "", false
	}
	if s.getenv("XAI_API_KEY") != "" {
		return "", "", false
	}
	for _, k := range []string{
		"GROK_OIDC_ISSUER", "GROK_OIDC_CLIENT_ID",
		"GROK_OAUTH2_ISSUER", "GROK_OAUTH2_CLIENT_ID",
		"GROK_OAUTH2_PRINCIPAL_TYPE", "GROK_OAUTH2_PRINCIPAL_ID",
		"GROK_AUTH_PROVIDER_COMMAND", "GROK_LOCAL_AUTH",
		"GROK_CLI_CHAT_PROXY_BASE_URL", "GROK_MODELS_BASE_URL",
		"GROK_CONFIG", "GROK_CONFIG_PATH",
	} {
		if s.getenv(k) != "" {
			return "", "", false
		}
	}

	home := s.getenv("GROK_HOME")
	if home == "" {
		home = filepath.Join(s.homeDir, ".grok")
	} else {
		home = s.expandPath(home)
	}
	for _, cfgPath := range []string{
		filepath.Join(home, "config.toml"),
		filepath.Join(home, "managed_config.toml"),
		filepath.Join(home, "requirements.toml"),
		"/etc/grok/managed_config.toml",
		"/etc/grok/requirements.toml",
	} {
		if raw, err := os.ReadFile(cfgPath); err == nil {
			if grokTOMLOverrideSectionRE.Match(raw) {
				return "", "", false
			}
		}
	}

	authRaw := []byte(s.getenv("GROK_AUTH"))
	if len(authRaw) == 0 {
		var err error
		authRaw, err = os.ReadFile(filepath.Join(home, "auth.json"))
		if err != nil {
			return "", "", false
		}
	}
	var creds map[string]struct {
		Key      string `json:"key"`
		AuthMode string `json:"auth_mode"`
		Email    string `json:"email"`
	}
	if json.Unmarshal(authRaw, &creds) != nil || len(creds) == 0 {
		return "", "", false
	}
	c, ok1 := creds["https://auth.x.ai::b1a00492-073a-47ea-816f-4c329264a828"]
	if !ok1 {
		c, ok1 = creds["https://accounts.x.ai/sign-in"]
	}
	if !ok1 || c.AuthMode == "api_key" || strings.TrimSpace(c.Key) == "" {
		return strings.TrimSpace(c.Email), "", false
	}
	return strings.TrimSpace(c.Email), strings.TrimSpace(c.Key), true
}

func (s *Service) probeGrokLimits(ctx context.Context, refresh bool) []ProviderAccountLimits {
	now := s.now().UTC()
	checkedAt := now.Format(time.RFC3339)

	s.mu.Lock()
	allowNet := s.allowNetworkFetch || s.httpClient != nil
	client := s.httpClient
	if !refresh && !s.grokLimitsAt.IsZero() && now.Sub(s.grokLimitsAt) < 60*time.Second && s.grokLastLimits != nil {
		cached := append([]ProviderAccountLimits(nil), s.grokLastLimits...)
		s.mu.Unlock()
		return cached
	}
	s.mu.Unlock()

	if !allowNet {
		return nil
	}
	email, token, ok := s.readGrokCredential()
	if !ok {
		return nil
	}
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}

	usageURL := s.getenv("GROK_USAGE_URL")
	if usageURL == "" {
		usageURL = defaultGrokUsageURL
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, usageURL, nil)
	if err != nil {
		return nil
	}
	req.Header.Set("Authorization", "Bearer "+token)

	acctKey := email
	if acctKey == "" {
		acctKey = "grok:" + sha256HexString(token)
	}
	resp, err := client.Do(req)
	if err != nil {
		out := []ProviderAccountLimits{{
			Driver:            ProviderGrok,
			AccountKey:        acctKey,
			Email:             email,
			CheckedAt:         checkedAt,
			UnavailableReason: "probeFailed",
			Message:           "Grok could not read usage limits.",
		}}
		s.mu.Lock()
		s.grokLastLimits = out
		s.grokLimitsAt = now
		s.mu.Unlock()
		return out
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode == http.StatusForbidden {
		var errBody struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(raw, &errBody) == nil && strings.Contains(errBody.Error, "WKE=privacy-mode:") {
			out := []ProviderAccountLimits{{
				Driver:            ProviderGrok,
				AccountKey:        acctKey,
				Email:             email,
				CheckedAt:         checkedAt,
				UnavailableReason: "probeFailed",
				Message:           "Switch your xAI account to Privacy Mode to show Grok usage limits.",
			}}
			s.mu.Lock()
			s.grokLastLimits = out
			s.grokLimitsAt = now
			s.mu.Unlock()
			return out
		}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		out := []ProviderAccountLimits{{
			Driver:            ProviderGrok,
			AccountKey:        acctKey,
			Email:             email,
			CheckedAt:         checkedAt,
			UnavailableReason: "probeFailed",
			Message:           "Grok could not read usage limits.",
		}}
		s.mu.Lock()
		s.grokLastLimits = out
		s.grokLimitsAt = now
		s.mu.Unlock()
		return out
	}

	windows, valid := parseGrokUsageResponse(raw, checkedAt)
	if !valid || len(windows) == 0 {
		return nil
	}
	out := []ProviderAccountLimits{{
		Driver:     ProviderGrok,
		AccountKey: acctKey,
		Email:      email,
		CheckedAt:  checkedAt,
		Windows:    windows,
	}}
	s.mu.Lock()
	s.grokLastLimits = out
	s.grokLimitsAt = now
	s.mu.Unlock()
	return out
}
