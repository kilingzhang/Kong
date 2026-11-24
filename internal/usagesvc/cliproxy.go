package usagesvc

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	cliproxyCodexBase  = "https://chatgpt.com/backend-api/wham"
	cliproxyCreditURL  = cliproxyCodexBase + "/rate-limit-reset-credits"
	cliproxyGrokCLIVer = "1.0.77"
	cliproxyAgyURL     = agyDailyEndpoint + "/v1internal:retrieveUserQuotaSummary"
)

var cliproxyCreditNamespace = [16]byte{
	0x6f, 0x1c, 0x2a, 0x9e, 0x2d, 0x4b, 0x4c, 0x1e,
	0x9a, 0x7f, 0x3b, 0x8d, 0x5e, 0x0c, 0x1a, 0x42,
}

type cliproxyAuthFile struct {
	ID        string `json:"id"`
	AuthIndex string `json:"auth_index"`
	Provider  string `json:"provider"`
	Email     string `json:"email"`
	Disabled  bool   `json:"disabled"`
	ProjectID string `json:"project_id"`
	IDToken   *struct {
		ChatGPTAccountID string `json:"chatgpt_account_id"`
		ChatGPTPlanType  string `json:"chatgpt_plan_type"`
		PlanType         string `json:"plan_type"`
	} `json:"id_token"`
}

func cliproxyEndpointOriginAndPath(rawURL string) (endpoint string, valid bool) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", false
	}
	p := u.Path
	lower := strings.ToLower(p)
	if strings.HasSuffix(lower, "/management.html") {
		p = p[:len(p)-len("/management.html")]
	}
	p = strings.TrimRight(p, "/")
	return u.Scheme + "://" + u.Host + p, true
}

func cliproxyManagementURL(hubURL, relPath string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(hubURL))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", errors.New("The hub URL is not valid.")
	}
	p := u.Path
	lower := strings.ToLower(p)
	if strings.HasSuffix(lower, "/management.html") {
		p = p[:len(p)-len("/management.html")]
	}
	p = strings.TrimRight(p, "/")
	u.Path = p + "/v0/management/" + strings.TrimLeft(relPath, "/")
	if idx := strings.IndexByte(relPath, '?'); idx >= 0 {
		u.Path = p + "/v0/management/" + strings.TrimLeft(relPath[:idx], "/")
		u.RawQuery = relPath[idx+1:]
	} else {
		u.RawQuery = ""
	}
	u.Fragment = ""
	return u.String(), nil
}

func classifyCliproxyTransportError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return errors.New("The hub did not answer within 15 seconds.")
	}
	lower := strings.ToLower(err.Error())
	switch {
	case strings.Contains(lower, "x509:") || strings.Contains(lower, "certificate") || strings.Contains(lower, "tls:"):
		return errors.New("The hub's TLS certificate could not be verified.")
	case strings.Contains(lower, "connection refused"):
		return errors.New("Could not connect to the hub (connection refused).")
	case strings.Contains(lower, "no such host"):
		return errors.New("Could not resolve the hub hostname.")
	default:
		return fmt.Errorf("The hub request failed (%v).", err)
	}
}

func cliproxySourceLabel(id string, cfg LimitSourceConfig) string {
	if lbl := strings.TrimSpace(cfg.Label); lbl != "" {
		return lbl
	}
	if u, err := url.Parse(strings.TrimSpace(cfg.URL)); err == nil && u.Host != "" {
		return u.Host
	}
	if tr := strings.TrimSpace(id); tr != "" {
		return tr
	}
	return "Usage limit source"
}

func cliproxyManagementRequest(ctx context.Context, client *http.Client, hub LimitSourceConfig, relPath string, body any) ([]byte, error) {
	targetURL, err := cliproxyManagementURL(hub.URL, relPath)
	if err != nil {
		return nil, err
	}
	method := http.MethodGet
	var reader io.Reader
	if body != nil {
		method = http.MethodPost
		raw, mErr := json.Marshal(body)
		if mErr != nil {
			return nil, mErr
		}
		reader = bytes.NewReader(raw)
	}
	reqCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, method, targetURL, reader)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(hub.ManagementKey))
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, classifyCliproxyTransportError(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		rawErr, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		if detail := extractCliproxyErrorDetail(rawErr); detail != "" {
			return nil, fmt.Errorf("The hub answered with HTTP %d (%s).", resp.StatusCode, detail)
		}
		return nil, fmt.Errorf("The hub answered with HTTP %d.", resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 8<<20))
}

func extractCliproxyErrorDetail(raw []byte) string {
	var body struct {
		Error  any    `json:"error"`
		Detail string `json:"detail"`
	}
	if json.Unmarshal(raw, &body) != nil {
		return ""
	}
	if s := strings.TrimSpace(body.Detail); s != "" {
		return s
	}
	switch v := body.Error.(type) {
	case string:
		return strings.TrimSpace(v)
	case map[string]any:
		if d, ok := v["detail"].(string); ok && strings.TrimSpace(d) != "" {
			return strings.TrimSpace(d)
		}
		if m, ok := v["message"].(string); ok && strings.TrimSpace(m) != "" {
			return strings.TrimSpace(m)
		}
	}
	return ""
}

func cliproxyFetchAuthFileModels(ctx context.Context, client *http.Client, hub LimitSourceConfig, authFileID string) []string {
	if strings.TrimSpace(authFileID) == "" {
		return nil
	}
	raw, err := cliproxyManagementRequest(ctx, client, hub, "auth-files/models?name="+url.QueryEscape(authFileID), nil)
	if err != nil {
		return nil
	}
	var doc struct {
		Models []struct {
			ID string `json:"id"`
		} `json:"models"`
	}
	if json.Unmarshal(raw, &doc) != nil {
		var strs struct {
			Models []string `json:"models"`
		}
		if json.Unmarshal(raw, &strs) == nil && len(strs.Models) > 0 {
			return strs.Models
		}
		return nil
	}
	out := make([]string, 0, len(doc.Models))
	for _, m := range doc.Models {
		if id := strings.TrimSpace(m.ID); id != "" {
			out = append(out, id)
		}
	}
	return out
}

func cliproxyListAuthFiles(ctx context.Context, client *http.Client, hub LimitSourceConfig) ([]cliproxyAuthFile, error) {
	raw, err := cliproxyManagementRequest(ctx, client, hub, "auth-files", nil)
	if err != nil {
		return nil, err
	}
	var res struct {
		Files []cliproxyAuthFile `json:"files"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return nil, errors.New("The hub could not list accounts.")
	}
	return res.Files, nil
}

func cliproxyAPICall(
	ctx context.Context,
	client *http.Client,
	hub LimitSourceConfig,
	acct cliproxyAuthFile,
	headers map[string]string,
	targetURL string,
	data any,
) (string, error) {
	payload := map[string]any{
		"auth_index": acct.AuthIndex,
		"method":     "GET",
		"url":        targetURL,
		"header":     headers,
	}
	if data != nil {
		b, err := json.Marshal(data)
		if err != nil {
			return "", err
		}
		payload["method"] = "POST"
		payload["data"] = string(b)
	}
	raw, err := cliproxyManagementRequest(ctx, client, hub, "api-call", payload)
	if err != nil {
		return "", err
	}
	var apiResp struct {
		StatusCode int    `json:"status_code"`
		Body       string `json:"body"`
	}
	if err := json.Unmarshal(raw, &apiResp); err != nil {
		return "", errors.New("Invalid hub api-call response.")
	}
	if apiResp.StatusCode < 200 || apiResp.StatusCode >= 300 {
		return "", fmt.Errorf("The provider refused the hub request (HTTP %d).", apiResp.StatusCode)
	}
	return apiResp.Body, nil
}

func cliproxyCreditRedeemRequestID(accountID, creditID string) string {
	h := sha1.New()
	_, _ = h.Write(cliproxyCreditNamespace[:])
	_, _ = h.Write([]byte(accountID + ":" + creditID))
	sum := h.Sum(nil)
	sum[6] = (sum[6] & 0x0f) | 0x50
	sum[8] = (sum[8] & 0x3f) | 0x80
	hx := hex.EncodeToString(sum[:16])
	return fmt.Sprintf("%s-%s-%s-%s-%s", hx[0:8], hx[8:12], hx[12:16], hx[16:20], hx[20:32])
}

func cliproxyCodexHeaders(acct cliproxyAuthFile) map[string]string {
	h := map[string]string{
		"Authorization": "Bearer $TOKEN$",
		"Content-Type":  "application/json",
		"OpenAI-Beta":   "codex-1",
		"Originator":    "Codex Desktop",
	}
	if acct.IDToken != nil && strings.TrimSpace(acct.IDToken.ChatGPTAccountID) != "" {
		h["Chatgpt-Account-Id"] = strings.TrimSpace(acct.IDToken.ChatGPTAccountID)
	}
	return h
}

func cliproxyReadHubAccount(
	ctx context.Context,
	client *http.Client,
	hubID string,
	hubLabel string,
	endpoint string,
	hub LimitSourceConfig,
	acct cliproxyAuthFile,
	now time.Time,
) (ProviderAccountLimits, bool) {
	checkedAt := now.UTC().Format(time.RFC3339)
	wsID := ""
	if acct.IDToken != nil {
		wsID = strings.TrimSpace(acct.IDToken.ChatGPTAccountID)
	}
	base := ProviderAccountLimits{
		Email:          strings.TrimSpace(acct.Email),
		WorkspaceID:    wsID,
		CheckedAt:      checkedAt,
		SourceID:       hubID,
		SourceLabel:    hubLabel,
		SourceEndpoint: endpoint,
		HubAccountID:   acct.ID,
	}
	if base.Email != "" {
		base.AccountKey = base.Email
	} else {
		base.AccountKey = "hub:" + hubID + ":" + acct.ID
	}

	failReading := func(driver ProviderKind, cause error) ProviderAccountLimits {
		cp := base
		cp.Driver = driver
		cp.UnavailableReason = "probeFailed"
		if cause != nil && strings.TrimSpace(cause.Error()) != "" {
			cp.Message = strings.TrimSpace(cause.Error())
		} else {
			cp.Message = "The hub could not read this account's usage."
		}
		return cp
	}

	// Best-effort fetch routed model list for this hub account.
	if models := cliproxyFetchAuthFileModels(ctx, client, hub, acct.ID); len(models) > 0 {
		base.Models = models
	}

	switch acct.Provider {
	case "codex":
		base.Driver = ProviderCodex
		hdr := cliproxyCodexHeaders(acct)
		body, err := cliproxyAPICall(ctx, client, hub, acct, hdr, cliproxyCodexBase+"/usage", nil)
		if err != nil {
			return failReading(ProviderCodex, err), true
		}
		var usage struct {
			PlanType  string `json:"plan_type"`
			RateLimit *struct {
				PrimaryWindow *struct {
					UsedPercent        float64 `json:"used_percent"`
					ResetAt            *int64  `json:"reset_at"`
					LimitWindowSeconds *int64  `json:"limit_window_seconds"`
				} `json:"primary_window"`
				SecondaryWindow *struct {
					UsedPercent        float64 `json:"used_percent"`
					ResetAt            *int64  `json:"reset_at"`
					LimitWindowSeconds *int64  `json:"limit_window_seconds"`
				} `json:"secondary_window"`
			} `json:"rate_limit"`
			Credits *struct {
				HasCredits bool   `json:"has_credits"`
				Unlimited  bool   `json:"unlimited"`
				Balance    string `json:"balance"`
			} `json:"credits"`
		}
		if json.Unmarshal([]byte(body), &usage) != nil {
			return failReading(ProviderCodex, nil), true
		}
		planType := strings.TrimSpace(usage.PlanType)
		if planType == "" && acct.IDToken != nil {
			if acct.IDToken.PlanType != "" {
				planType = acct.IDToken.PlanType
			} else {
				planType = acct.IDToken.ChatGPTPlanType
			}
		}
		base.PlanType = planType

		var windows []LimitWindow
		isMonthlyFallback := strings.EqualFold(planType, "free") || strings.EqualFold(planType, "go")
		if usage.RateLimit != nil {
			if pw := usage.RateLimit.PrimaryWindow; pw != nil {
				kind := LimitWindowSession
				label := "Session"
				var mins int64 = 5 * 60
				if pw.LimitWindowSeconds != nil && *pw.LimitWindowSeconds > 0 {
					mins = *pw.LimitWindowSeconds / 60
				} else if isMonthlyFallback {
					kind = LimitWindowMonthly
					label = "Monthly"
					mins = 30 * 24 * 60
				}
				res := ""
				if pw.ResetAt != nil && *pw.ResetAt > 0 {
					res = time.Unix(*pw.ResetAt, 0).UTC().Format(time.RFC3339)
				}
				windows = append(windows, LimitWindow{
					ID:                 "primary",
					Kind:               kind,
					Label:              label,
					UsedPercent:        ClampPercent(pw.UsedPercent),
					WindowDurationMins: mins,
					ResetsAt:           res,
				})
			}
			if sw := usage.RateLimit.SecondaryWindow; sw != nil {
				var mins int64 = 7 * 24 * 60
				if sw.LimitWindowSeconds != nil && *sw.LimitWindowSeconds > 0 {
					mins = *sw.LimitWindowSeconds / 60
				}
				res := ""
				if sw.ResetAt != nil && *sw.ResetAt > 0 {
					res = time.Unix(*sw.ResetAt, 0).UTC().Format(time.RFC3339)
				}
				windows = append(windows, LimitWindow{
					ID:                 "secondary",
					Kind:               LimitWindowWeekly,
					Label:              "Weekly",
					UsedPercent:        ClampPercent(sw.UsedPercent),
					WindowDurationMins: mins,
					ResetsAt:           res,
				})
			}
		}
		base.Windows = windows
		if usage.Credits != nil {
			cand := &AccountCredits{
				HasCredits: usage.Credits.HasCredits,
				Unlimited:  usage.Credits.Unlimited,
				Balance:    NormalizeCreditsBalance(usage.Credits.Balance),
			}
			if HasDisplayableCredits(cand) {
				base.Credits = cand
			}
		}

		// Query available reset credits.
		if cBody, cErr := cliproxyAPICall(ctx, client, hub, acct, hdr, cliproxyCreditURL, nil); cErr == nil {
			var cl struct {
				Credits []struct {
					ID        string `json:"id"`
					Status    string `json:"status"`
					ResetType string `json:"reset_type"`
					ExpiresAt string `json:"expires_at"`
				} `json:"credits"`
			}
			if json.Unmarshal([]byte(cBody), &cl) == nil {
				type credItem struct {
					id  string
					exp time.Time
					iso string
				}
				var avail []credItem
				for _, cr := range cl.Credits {
					if cr.ResetType == "codex_rate_limits" && cr.Status == "available" {
						if expT, okT := parseISO8601Strict(cr.ExpiresAt); okT && expT.After(now) {
							avail = append(avail, credItem{id: cr.ID, exp: expT, iso: expT.UTC().Format(time.RFC3339)})
						}
					}
				}
				if len(avail) > 0 {
					// Sort earliest expiry first.
					for i := 0; i < len(avail); i++ {
						for j := i + 1; j < len(avail); j++ {
							if avail[j].exp.Before(avail[i].exp) {
								avail[i], avail[j] = avail[j], avail[i]
							}
						}
					}
					base.ResetCredits = &ResetCredits{
						AvailableCount: len(avail),
						NextCreditID:   avail[0].id,
						NextExpiresAt:  avail[0].iso,
					}
					base.Redeemable = true
				}
			}
		}
		return base, true

	case "claude":
		base.Driver = ProviderClaude
		base.PlanType = "Claude Subscription"
		hdr := map[string]string{
			"Authorization":  "Bearer $TOKEN$",
			"anthropic-beta": "oauth-2025-04-20",
			"User-Agent":     "claude-code/" + claudeUsageCLIVersion,
		}
		body, err := cliproxyAPICall(ctx, client, hub, acct, hdr, "https://api.anthropic.com/api/oauth/usage", nil)
		if err != nil {
			return failReading(ProviderClaude, err), true
		}
		var rawMap map[string]any
		if json.Unmarshal([]byte(body), &rawMap) != nil {
			return failReading(ProviderClaude, nil), true
		}
		wins, zeroCap := claudeUsageToWindows(rawMap)
		base.Windows = wins
		base.ZeroSpendCap = zeroCap
		return base, true

	case "xai":
		base.Driver = ProviderGrok
		hdr := map[string]string{
			"Authorization":        "Bearer $TOKEN$",
			"x-xai-token-auth":     "xai-grok-cli",
			"x-grok-client-version": cliproxyGrokCLIVer,
			"User-Agent":           "grok-cli/" + cliproxyGrokCLIVer,
		}
		body, err := cliproxyAPICall(ctx, client, hub, acct, hdr, defaultGrokUsageURL, nil)
		if err != nil {
			return failReading(ProviderGrok, err), true
		}
		wins, okG := parseGrokUsageResponse([]byte(body), checkedAt)
		if !okG {
			return failReading(ProviderGrok, nil), true
		}
		base.Windows = wins
		return base, true

	case "antigravity":
		base.Driver = ProviderAntigravity
		project := strings.TrimSpace(acct.ProjectID)
		if project == "" {
			return failReading(ProviderAntigravity, nil), true
		}
		hdr := map[string]string{
			"Authorization": "Bearer $TOKEN$",
			"Content-Type":  "application/json",
			"User-Agent":    antigravityUserAgent(),
		}
		reqMs := now.UnixMilli()
		body, err := cliproxyAPICall(ctx, client, hub, acct, hdr, cliproxyAgyURL, map[string]string{"project": project})
		if err != nil {
			return failReading(ProviderAntigravity, err), true
		}
		wins, wErr := ParseAntigravitySummaryWindows([]byte(body), reqMs)
		if wErr != nil || len(wins) == 0 {
			return failReading(ProviderAntigravity, wErr), true
		}
		base.Windows = wins
		if uiBody, uiErr := cliproxyAPICall(ctx, client, hub, acct, hdr, agyDefaultUserInfoURL, nil); uiErr == nil {
			var ui struct {
				ID    string `json:"id"`
				Email string `json:"email"`
			}
			if json.Unmarshal([]byte(uiBody), &ui) == nil {
				if ui.ID != "" {
					// Match local Antigravity accountKey so identical Google accounts merge without leaking identity when fingerprinted.
					base.AccountKey = sha256HexString("google-account\x00" + ui.ID)
					base.Email = ""
					base.WorkspaceID = ""
					base.WorkspaceName = ""
				} else if ui.Email != "" && base.Email == "" {
					base.Email = strings.TrimSpace(ui.Email)
				}
			}
		}
		return base, true

	default:
		return ProviderAccountLimits{}, false
	}
}

func keepLastGoodHubReadings(prev []ProviderAccountLimits, next []ProviderAccountLimits) []ProviderAccountLimits {
	if len(prev) == 0 {
		return next
	}
	out := make([]ProviderAccountLimits, len(next))
	copy(out, next)
	for i := range out {
		cur := out[i]
		if cur.UnavailableReason != "probeFailed" {
			continue
		}
		if cur.Email == "" && cur.WorkspaceID == "" && cur.WorkspaceName == "" {
			continue
		}
		for _, p := range prev {
			if p.SourceID == cur.SourceID &&
				p.SourceEndpoint == cur.SourceEndpoint &&
				p.HubAccountID == cur.HubAccountID &&
				p.Driver == cur.Driver &&
				p.Email == cur.Email &&
				p.WorkspaceID == cur.WorkspaceID &&
				p.WorkspaceName == cur.WorkspaceName &&
				p.UnavailableReason == "" &&
				(len(p.Windows) > 0 || HasDisplayableCredits(p.Credits)) {
				out[i] = p
				break
			}
		}
	}
	return out
}

func (s *Service) probeCliproxyLimitSources(ctx context.Context, refresh bool) ([]ProviderAccountLimits, []string) {
	now := s.now()
	s.mu.Lock()
	client := s.httpClient
	if !refresh && !s.hubLimitsAt.IsZero() && now.Sub(s.hubLimitsAt) < 60*time.Second && s.hubLastLimits != nil {
		accts := append([]ProviderAccountLimits(nil), s.hubLastLimits...)
		errs := append([]string(nil), s.hubLastErrors...)
		s.mu.Unlock()
		return accts, errs
	}
	sources := mapsCloneLimitSources(s.settings.LimitSources)
	prevGood := append([]ProviderAccountLimits(nil), s.hubLastLimits...)
	s.mu.Unlock()

	if len(sources) == 0 {
		return nil, nil
	}
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}

	var ids []string
	for id, cfg := range sources {
		if cfg.Enabled {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return nil, nil
	}
	// Stable ordering.
	for i := 0; i < len(ids); i++ {
		for j := i + 1; j < len(ids); j++ {
			if ids[j] < ids[i] {
				ids[i], ids[j] = ids[j], ids[i]
			}
		}
	}

	type hubResult struct {
		accounts []ProviderAccountLimits
		errMsg   string
	}
	results := make([]hubResult, len(ids))
	var wg sync.WaitGroup
	for idx, id := range ids {
		cfg := sources[id]
		wg.Add(1)
		go func(i int, sourceID string, hub LimitSourceConfig) {
			defer wg.Done()
			lbl := cliproxySourceLabel(sourceID, hub)
			if strings.TrimSpace(hub.ManagementKey) == "" {
				results[i] = hubResult{errMsg: lbl + ": No management key configured."}
				return
			}
			ep, _ := cliproxyEndpointOriginAndPath(hub.URL)
			files, err := cliproxyListAuthFiles(ctx, client, hub)
			if err != nil {
				results[i] = hubResult{errMsg: lbl + ": " + err.Error()}
				return
			}
			var enabled []cliproxyAuthFile
			for _, f := range files {
				if f.Disabled {
					continue
				}
				switch f.Provider {
				case "codex", "claude", "xai", "antigravity":
					enabled = append(enabled, f)
				}
			}
			if len(enabled) == 0 {
				results[i] = hubResult{errMsg: lbl + ": No accounts reported."}
				return
			}
			out := make([]ProviderAccountLimits, len(enabled))
			keep := make([]bool, len(enabled))
			sem := make(chan struct{}, 4)
			var fwg sync.WaitGroup
			for j, af := range enabled {
				fwg.Add(1)
				go func(pos int, acct cliproxyAuthFile) {
					defer fwg.Done()
					sem <- struct{}{}
					defer func() { <-sem }()
					lim, ok := cliproxyReadHubAccount(ctx, client, sourceID, lbl, ep, hub, acct, now)
					out[pos] = lim
					keep[pos] = ok
				}(j, af)
			}
			fwg.Wait()
			var filtered []ProviderAccountLimits
			for j, ok := range keep {
				if ok {
					filtered = append(filtered, out[j])
				}
			}
			results[i] = hubResult{accounts: filtered}
		}(idx, id, cfg)
	}
	wg.Wait()

	var allAccounts []ProviderAccountLimits
	var allErrors []string
	for _, r := range results {
		if r.errMsg != "" {
			allErrors = append(allErrors, r.errMsg)
		}
		allAccounts = append(allAccounts, r.accounts...)
	}
	allAccounts = keepLastGoodHubReadings(prevGood, allAccounts)

	s.mu.Lock()
	s.hubLastLimits = append([]ProviderAccountLimits(nil), allAccounts...)
	s.hubLastErrors = append([]string(nil), allErrors...)
	s.hubLimitsAt = now
	s.mu.Unlock()
	return allAccounts, allErrors
}

func (s *Service) consumeCliproxyResetCredit(ctx context.Context, in ConsumeResetCreditInput) (ConsumeResetCreditResult, error) {
	s.mu.Lock()
	hub, ok := s.settings.LimitSources[in.SourceID]
	client := s.httpClient
	s.mu.Unlock()
	if !ok || !hub.Enabled {
		return ConsumeResetCreditResult{}, errors.New("The CLIProxyAPI hub was not found or is disabled.")
	}
	if strings.TrimSpace(hub.ManagementKey) == "" {
		return ConsumeResetCreditResult{}, errors.New("No management key configured.")
	}
	if client == nil {
		client = &http.Client{Timeout: 25 * time.Second}
	}

	files, err := cliproxyListAuthFiles(ctx, client, hub)
	if err != nil {
		return ConsumeResetCreditResult{}, err
	}
	var target *cliproxyAuthFile
	for i := range files {
		if files[i].ID == in.AccountID && !files[i].Disabled && files[i].Provider == "codex" {
			target = &files[i]
			break
		}
	}
	if target == nil {
		return ConsumeResetCreditResult{}, errors.New("The Codex hub account is missing or disabled.")
	}

	acctKey := target.ID
	if target.IDToken != nil && strings.TrimSpace(target.IDToken.ChatGPTAccountID) != "" {
		acctKey = strings.TrimSpace(target.IDToken.ChatGPTAccountID)
	}
	reqID := cliproxyCreditRedeemRequestID(acctKey, in.CreditID)

	body, err := cliproxyAPICall(
		ctx,
		client,
		hub,
		*target,
		cliproxyCodexHeaders(*target),
		cliproxyCreditURL+"/consume",
		map[string]string{
			"redeem_request_id": reqID,
			"credit_id":         in.CreditID,
		},
	)
	if err != nil {
		return ConsumeResetCreditResult{}, err
	}
	var res struct {
		Code string `json:"code"`
	}
	if json.Unmarshal([]byte(body), &res) != nil {
		return ConsumeResetCreditResult{}, errors.New("The hub returned an unexpected reset-credit response.")
	}
	var outcome string
	switch res.Code {
	case "reset":
		outcome = "reset"
	case "nothing_to_reset":
		outcome = "nothingToReset"
	case "no_credit":
		outcome = "noCredit"
	case "already_redeemed":
		outcome = "alreadyRedeemed"
	default:
		return ConsumeResetCreditResult{}, errors.New("The hub returned an unexpected reset-credit response.")
	}

	if outcome != "reset" && outcome != "alreadyRedeemed" {
		return ConsumeResetCreditResult{Outcome: outcome}, nil
	}

	warning := ""
	if _, rErr := cliproxyManagementRequest(ctx, client, hub, "reset-quota", map[string]string{
		"auth_index": target.AuthIndex,
	}); rErr != nil {
		warning = "Credit redeemed, but the hub cooldown could not be cleared. Routing may resume after its cooldown expires."
	}

	// Force cache invalidation for next Limits() read.
	s.mu.Lock()
	s.hubLimitsAt = time.Time{}
	s.mu.Unlock()
	return ConsumeResetCreditResult{
		Outcome: outcome,
		Warning: warning,
	}, nil
}

func mapsCloneLimitSources(m map[string]LimitSourceConfig) map[string]LimitSourceConfig {
	if len(m) == 0 {
		return nil
	}
	cp := make(map[string]LimitSourceConfig, len(m))
	for k, v := range m {
		cp[k] = v
	}
	return cp
}

// Unused import guards in case strconv isn't referenced directly after edits:
var _ = strconv.Itoa
