package limits

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"kong/internal/kongproto"
	"math"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"
)

const (
	defaultGrokUsageURL       = "https://cli-chat-proxy.grok.com/v1/billing?format=credits"
	defaultGrokOIDCScopeKey   = "https://auth.x.ai::b1a00492-073a-47ea-816f-4c329264a828"
	defaultGrokLegacyScopeKey = "https://accounts.x.ai/sign-in"
	defaultGrokOIDCIssuer     = "https://auth.x.ai"
	defaultGrokOIDCClientID   = "b1a00492-073a-47ea-816f-4c329264a828"
	defaultGrokOIDCTokenURL   = "https://auth.x.ai/oauth2/token"
	defaultGrokRefreshMargin  = 5 * time.Minute
	grokAuthLockTimeout       = 5 * time.Second
)

var (
	grokTOMLOverrideSectionRE = regexp.MustCompile(`(?m)^\s*(?:\[\[?\s*)?["']?(?:auth|grok_com_config|endpoints)["']?\s*[.\]=]`)
	errGrokLockTimeout        = errors.New("grok auth lock timeout")
	errGrokAuthExpired        = errors.New("grok oidc refresh permanently rejected")
	errGrokLoggedOut          = errors.New("grok credentials removed")
)

type grokCredential struct {
	ScopeKey      string
	AuthFilePath  string // empty when loaded from GROK_AUTH env var
	Key           string
	AuthMode      string
	Email         string
	RefreshToken  string
	ExpiresAt     time.Time
	HasExpiresAt  bool
	OIDCIssuer    string
	OIDCClientID  string
	PrincipalType string
	PrincipalID   string
}

type grokCachedToken struct {
	SourceFP     string
	AccessToken  string
	RefreshToken string
	ExpiresAt    time.Time
	HasExpiresAt bool
}

func (c grokCredential) fingerprint() string {
	return sha256HexString(c.ScopeKey + "\x00" + c.Key + "\x00" + c.RefreshToken)
}

func (c grokCredential) isOIDC() bool {
	return strings.EqualFold(c.AuthMode, "oidc") || c.ScopeKey == defaultGrokOIDCScopeKey
}

func (c grokCredential) canRefreshOIDC() bool {
	return c.isOIDC() && c.RefreshToken != ""
}

func (c grokCredential) isExpired(now time.Time, margin time.Duration) bool {
	if !c.HasExpiresAt {
		return false
	}
	return !now.Add(margin).Before(c.ExpiresAt)
}

func (c *grokCachedToken) isExpired(now time.Time, margin time.Duration) bool {
	if c == nil || !c.HasExpiresAt {
		return false
	}
	return !now.Add(margin).Before(c.ExpiresAt)
}

func parseGrokUsageResponse(raw []byte, checkedAt string) ([]kongproto.LimitWindow, bool) {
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
	kind := kongproto.LimitWindowOther
	label := "Subscription"
	switch pType {
	case "WEEKLY":
		kind = kongproto.LimitWindowWeekly
		label = "Weekly"
	case "MONTHLY":
		kind = kongproto.LimitWindowMonthly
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
		if (kind == kongproto.LimitWindowWeekly || kind == kongproto.LimitWindowMonthly) && okStart && okEnd && startMs < endMs {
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
	return []kongproto.LimitWindow{{
		ID:                 "subscription",
		Kind:               kind,
		Label:              label,
		UsedPercent:        kongproto.ClampPercent(used),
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

func (m *Manager) grokRefreshMargin() time.Duration {
	raw := strings.TrimSpace(m.getenv("GROK_AUTH_EARLY_INVALIDATION_SECS"))
	if raw == "" {
		return defaultGrokRefreshMargin
	}
	secs, err := strconv.Atoi(raw)
	if err != nil || secs < 0 {
		return defaultGrokRefreshMargin
	}
	return time.Duration(secs) * time.Second
}

func parseGrokAuthBytes(authRaw []byte, authFilePath string) (grokCredential, bool) {
	var creds map[string]struct {
		Key           string `json:"key"`
		AuthMode      string `json:"auth_mode"`
		Email         string `json:"email"`
		RefreshToken  string `json:"refresh_token"`
		ExpiresAt     string `json:"expires_at"`
		OIDCIssuer    string `json:"oidc_issuer"`
		OIDCClientID  string `json:"oidc_client_id"`
		PrincipalType string `json:"principal_type"`
		PrincipalID   string `json:"principal_id"`
	}
	if json.Unmarshal(authRaw, &creds) != nil || len(creds) == 0 {
		return grokCredential{}, false
	}
	scopeKey := defaultGrokOIDCScopeKey
	c, ok1 := creds[scopeKey]
	if !ok1 {
		scopeKey = defaultGrokLegacyScopeKey
		c, ok1 = creds[scopeKey]
	}
	if !ok1 || c.AuthMode == "api_key" {
		return grokCredential{}, false
	}
	cred := grokCredential{
		ScopeKey:      scopeKey,
		AuthFilePath:  authFilePath,
		Key:           strings.TrimSpace(c.Key),
		AuthMode:      strings.TrimSpace(c.AuthMode),
		Email:         strings.TrimSpace(c.Email),
		RefreshToken:  strings.TrimSpace(c.RefreshToken),
		OIDCIssuer:    strings.TrimSpace(c.OIDCIssuer),
		OIDCClientID:  strings.TrimSpace(c.OIDCClientID),
		PrincipalType: strings.TrimSpace(c.PrincipalType),
		PrincipalID:   strings.TrimSpace(c.PrincipalID),
	}
	if exp, okExp := parseISO8601Strict(strings.TrimSpace(c.ExpiresAt)); okExp {
		cred.ExpiresAt = exp
		cred.HasExpiresAt = true
	}
	if cred.Key == "" && !cred.canRefreshOIDC() {
		return grokCredential{}, false
	}
	return cred, true
}

func (m *Manager) readGrokCredential() (grokCredential, bool) {
	if m.getenv("GROK_LIMITS_DISABLE") == "1" {
		return grokCredential{}, false
	}
	if m.getenv("XAI_API_KEY") != "" {
		return grokCredential{}, false
	}
	for _, k := range []string{
		"GROK_OIDC_ISSUER", "GROK_OIDC_CLIENT_ID",
		"GROK_OAUTH2_ISSUER", "GROK_OAUTH2_CLIENT_ID",
		"GROK_OAUTH2_PRINCIPAL_TYPE", "GROK_OAUTH2_PRINCIPAL_ID",
		"GROK_AUTH_PROVIDER_COMMAND", "GROK_LOCAL_AUTH",
		"GROK_CLI_CHAT_PROXY_BASE_URL", "GROK_MODELS_BASE_URL",
		"GROK_CONFIG", "GROK_CONFIG_PATH",
	} {
		if m.getenv(k) != "" {
			return grokCredential{}, false
		}
	}

	home := m.getenv("GROK_HOME")
	if home == "" {
		home = filepath.Join(m.homeDir, ".grok")
	} else {
		home = m.expandPath(home)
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
				return grokCredential{}, false
			}
		}
	}

	authRaw := []byte(m.getenv("GROK_AUTH"))
	authPath := ""
	if len(authRaw) == 0 {
		authPath = filepath.Join(home, "auth.json")
		var err error
		authRaw, err = os.ReadFile(authPath)
		if err != nil {
			return grokCredential{}, false
		}
	}
	return parseGrokAuthBytes(authRaw, authPath)
}

func (m *Manager) resolveGrokOIDCTokenEndpoint(ctx context.Context, client *http.Client, issuer string) (string, error) {
	if override := strings.TrimSpace(m.getenv("GROK_OIDC_TOKEN_URL")); override != "" {
		return override, nil
	}
	cleanIssuer := strings.TrimRight(strings.TrimSpace(issuer), "/")
	if cleanIssuer == "" || cleanIssuer == defaultGrokOIDCIssuer {
		return defaultGrokOIDCTokenURL, nil
	}
	discReq, err := http.NewRequestWithContext(ctx, http.MethodGet, cleanIssuer+"/.well-known/openid-configuration", nil)
	if err != nil {
		return "", err
	}
	discResp, err := client.Do(discReq)
	if err != nil {
		return "", err
	}
	defer discResp.Body.Close()
	if discResp.StatusCode < 200 || discResp.StatusCode >= 300 {
		return "", errors.New("oidc discovery failed")
	}
	var doc struct {
		TokenEndpoint string `json:"token_endpoint"`
	}
	if err := json.NewDecoder(io.LimitReader(discResp.Body, 256<<10)).Decode(&doc); err != nil {
		return "", err
	}
	ep := strings.TrimSpace(doc.TokenEndpoint)
	if ep == "" {
		return "", errors.New("missing token_endpoint in oidc discovery")
	}
	u, err := url.Parse(ep)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return "", errors.New("invalid token_endpoint in oidc discovery")
	}
	return ep, nil
}

func isPermanentOIDCRefreshError(statusCode int, raw []byte) bool {
	if statusCode == http.StatusUnauthorized {
		return true
	}
	if statusCode != http.StatusBadRequest && statusCode != http.StatusForbidden {
		return false
	}
	var body struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(raw, &body) != nil {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(body.Error)) {
	case "invalid_grant", "unauthorized_client", "invalid_client", "invalid_token", "access_denied":
		return true
	default:
		return false
	}
}

// persistGrokAuthCredential updates only key, expires_at, and refresh_token on the target
// scope entry in auth.json while preserving all unknown fields and other scopes atomically.
func persistGrokAuthCredential(authPath, scopeKey, accessToken, refreshToken string, expiresAt time.Time, hasExpires bool) error {
	raw, err := os.ReadFile(authPath)
	if err != nil {
		return err
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(raw, &doc); err != nil || doc == nil {
		return errors.New("unparseable auth.json")
	}
	entryRaw, exists := doc[scopeKey]
	if !exists {
		return errGrokLoggedOut
	}
	var entry map[string]any
	if err := json.Unmarshal(entryRaw, &entry); err != nil || entry == nil {
		return errors.New("unparseable auth.json scope entry")
	}
	entry["key"] = accessToken
	if refreshToken != "" {
		entry["refresh_token"] = refreshToken
	}
	if hasExpires {
		entry["expires_at"] = expiresAt.UTC().Format(time.RFC3339Nano)
	}
	updatedEntry, err := json.Marshal(entry)
	if err != nil {
		return err
	}
	doc[scopeKey] = updatedEntry
	out, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	out = append(out, '\n')

	dir := filepath.Dir(authPath)
	tmp, err := os.CreateTemp(dir, "auth.json.kong-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(out); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, authPath); err != nil {
		return err
	}
	cleanup = false
	return nil
}

type grokOIDCRefreshInput struct {
	client       *http.Client
	cred         grokCredential
	fp           string
	staleToken   string
	refreshToken string
	now          time.Time
	margin       time.Duration
}

// refreshGrokOIDCToken safely refreshes a Grok OIDC access token under ~/.grok/auth.json.lock,
// adopting sibling-refreshed tokens to avoid rotating refresh-token reuse races with Grok CLI.
func (m *Manager) refreshGrokOIDCToken(
	ctx context.Context,
	client *http.Client,
	cred grokCredential,
	staleToken string,
	now time.Time,
	margin time.Duration,
) (grokCredential, error) {
	m.grok.refreshMu.Lock()
	defer m.grok.refreshMu.Unlock()

	var lock *grokAuthLock
	if cred.AuthFilePath != "" {
		var err error
		lock, err = acquireGrokAuthLock(ctx, cred.AuthFilePath, now, grokAuthLockTimeout)
		if err != nil {
			if errors.Is(err, errGrokLockTimeout) {
				// A sibling Grok process may be mid-refresh; adopt its token if it already landed.
				if raw, rErr := os.ReadFile(cred.AuthFilePath); rErr == nil {
					if diskCred, okDisk := parseGrokAuthBytes(raw, cred.AuthFilePath); okDisk {
						if diskCred.Key != "" && diskCred.Key != staleToken && !diskCred.isExpired(now, margin) {
							return diskCred, nil
						}
					}
				}
			}
			return grokCredential{}, err
		}
		defer func() { _ = lock.Close() }()

		// Re-read auth.json under lock in case a sibling Grok process already refreshed or logged out.
		raw, rErr := os.ReadFile(cred.AuthFilePath)
		if rErr != nil {
			if os.IsNotExist(rErr) {
				return grokCredential{}, errGrokLoggedOut
			}
			return grokCredential{}, rErr
		}
		diskCred, okDisk := parseGrokAuthBytes(raw, cred.AuthFilePath)
		if !okDisk {
			return grokCredential{}, errGrokLoggedOut
		}
		if diskCred.Key != "" && diskCred.Key != staleToken && !diskCred.isExpired(now, margin) {
			m.mu.Lock()
			m.grok.failedRefreshFP = ""
			m.grok.memToken = nil
			m.mu.Unlock()
			return diskCred, nil
		}
		cred = diskCred
	}

	if !cred.canRefreshOIDC() {
		return grokCredential{}, errGrokAuthExpired
	}

	fp := cred.fingerprint()

	adopted, memRT, ok, blocked := m.tryAdoptGrokMemToken(cred, fp, staleToken, now, margin)
	if blocked {
		return grokCredential{}, errGrokAuthExpired
	}
	if ok {
		return adopted, nil
	}

	refreshToken := cred.RefreshToken
	if memRT != "" {
		refreshToken = memRT
	}

	newAccess, newRefresh, newExpires, hasExpires, siblingCred, err := m.exchangeGrokOIDCToken(ctx, grokOIDCRefreshInput{
		client:       client,
		cred:         cred,
		fp:           fp,
		staleToken:   staleToken,
		refreshToken: refreshToken,
		now:          now,
		margin:       margin,
	})
	if err != nil {
		return grokCredential{}, err
	}
	if siblingCred != nil {
		return *siblingCred, nil
	}

	persisted := false
	if cred.AuthFilePath != "" {
		if err := persistGrokAuthCredential(cred.AuthFilePath, cred.ScopeKey, newAccess, newRefresh, newExpires, hasExpires); err == nil {
			persisted = true
		}
	}

	updated := cred
	updated.Key = newAccess
	updated.RefreshToken = newRefresh
	updated.ExpiresAt = newExpires
	updated.HasExpiresAt = hasExpires

	m.mu.Lock()
	m.grok.failedRefreshFP = ""
	if persisted {
		m.grok.memToken = nil
	} else {
		m.grok.memToken = &grokCachedToken{
			SourceFP:     fp,
			AccessToken:  newAccess,
			RefreshToken: newRefresh,
			ExpiresAt:    newExpires,
			HasExpiresAt: hasExpires,
		}
	}
	m.mu.Unlock()

	return updated, nil
}

func (m *Manager) tryAdoptGrokMemToken(
	cred grokCredential,
	fp, staleToken string,
	now time.Time,
	margin time.Duration,
) (adopted grokCredential, memRT string, ok bool, blocked bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.grok.failedRefreshFP == fp {
		return grokCredential{}, "", false, true
	}
	// If auth.json was read-only or loaded from GROK_AUTH, reuse a valid in-memory refreshed token.
	if m.grok.memToken != nil && m.grok.memToken.SourceFP == fp &&
		m.grok.memToken.AccessToken != "" && m.grok.memToken.AccessToken != staleToken &&
		!m.grok.memToken.isExpired(now, margin) {
		adopted = cred
		adopted.Key = m.grok.memToken.AccessToken
		if m.grok.memToken.RefreshToken != "" {
			adopted.RefreshToken = m.grok.memToken.RefreshToken
		}
		adopted.ExpiresAt = m.grok.memToken.ExpiresAt
		adopted.HasExpiresAt = m.grok.memToken.HasExpiresAt
		return adopted, "", true, false
	}
	if m.grok.memToken != nil && m.grok.memToken.SourceFP == fp && m.grok.memToken.RefreshToken != "" {
		memRT = m.grok.memToken.RefreshToken
	}
	return grokCredential{}, memRT, false, false
}

func (m *Manager) exchangeGrokOIDCToken(ctx context.Context, in grokOIDCRefreshInput) (
	newAccess, newRefresh string,
	newExpires time.Time,
	hasExpires bool,
	siblingCred *grokCredential,
	err error,
) {
	tokenEndpoint, err := m.resolveGrokOIDCTokenEndpoint(ctx, in.client, in.cred.OIDCIssuer)
	if err != nil {
		return "", "", time.Time{}, false, nil, err
	}
	clientID := in.cred.OIDCClientID
	if clientID == "" {
		clientID = defaultGrokOIDCClientID
	}

	form := url.Values{
		"grant_type":    {"refresh_token"},
		"client_id":     {clientID},
		"refresh_token": {in.refreshToken},
	}
	if in.cred.PrincipalType != "" {
		form.Set("principal_type", in.cred.PrincipalType)
	}
	if in.cred.PrincipalID != "" {
		form.Set("principal_id", in.cred.PrincipalID)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, tokenEndpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return "", "", time.Time{}, false, nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")

	resp, err := in.client.Do(req)
	if err != nil {
		return "", "", time.Time{}, false, nil, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 256<<10))

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		if isPermanentOIDCRefreshError(resp.StatusCode, raw) {
			// Check whether disk changed concurrently before declaring permanent failure.
			if in.cred.AuthFilePath != "" {
				if diskRaw, rErr := os.ReadFile(in.cred.AuthFilePath); rErr == nil {
					if diskCred, okDisk := parseGrokAuthBytes(diskRaw, in.cred.AuthFilePath); okDisk && diskCred.RefreshToken != in.refreshToken {
						if diskCred.Key != "" && diskCred.Key != in.staleToken && !diskCred.isExpired(in.now, in.margin) {
							return "", "", time.Time{}, false, &diskCred, nil
						}
						return "", "", time.Time{}, false, nil, errors.New("grok oidc sibling rotation detected")
					}
				}
			}
			m.mu.Lock()
			m.grok.failedRefreshFP = in.fp
			m.grok.memToken = nil
			m.mu.Unlock()
			return "", "", time.Time{}, false, nil, errGrokAuthExpired
		}
		return "", "", time.Time{}, false, nil, errors.New("grok oidc refresh http error")
	}

	var tokResp struct {
		AccessToken  string  `json:"access_token"`
		RefreshToken string  `json:"refresh_token"`
		ExpiresIn    float64 `json:"expires_in"`
	}
	if err := json.Unmarshal(raw, &tokResp); err != nil || strings.TrimSpace(tokResp.AccessToken) == "" {
		return "", "", time.Time{}, false, nil, errors.New("invalid grok oidc token response")
	}

	newAccess = strings.TrimSpace(tokResp.AccessToken)
	newRefresh = strings.TrimSpace(tokResp.RefreshToken)
	if newRefresh == "" {
		newRefresh = in.refreshToken
	}
	if tokResp.ExpiresIn > 0 && !math.IsNaN(tokResp.ExpiresIn) && !math.IsInf(tokResp.ExpiresIn, 0) {
		newExpires = in.now.Add(time.Duration(tokResp.ExpiresIn * float64(time.Second))).UTC()
		hasExpires = true
	}
	return newAccess, newRefresh, newExpires, hasExpires, nil, nil
}

func (m *Manager) doGrokBillingRequest(ctx context.Context, client *http.Client, usageURL string, cred grokCredential) (int, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, usageURL, nil)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Authorization", "Bearer "+cred.Key)
	if cred.ScopeKey == defaultGrokLegacyScopeKey && !cred.isOIDC() {
		req.Header.Set("X-XAI-Token-Auth", "xai-grok-cli")
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	return resp.StatusCode, raw, nil
}

func (m *Manager) isGrokCLIInstalled(ctx context.Context) bool {
	if m.grokBin != "" {
		fi, err := os.Stat(m.grokBin)
		return err == nil && !fi.IsDir()
	}
	if m.grokBinResolver != nil {
		return strings.TrimSpace(m.grokBinResolver(ctx)) != ""
	}
	if m.httpClient != nil || m.getenv("GROK_AUTH") != "" || m.getenv("GROK_USAGE_URL") != "" {
		return true
	}

	exeNames := []string{"grok"}
	if runtime.GOOS == "windows" {
		exeNames = []string{"grok.exe", "grok.cmd", "grok"}
	}
	if m.env != nil {
		for _, dir := range filepath.SplitList(m.getenv("PATH")) {
			if strings.TrimSpace(dir) == "" {
				continue
			}
			for _, name := range exeNames {
				if fi, err := os.Stat(filepath.Join(dir, name)); err == nil && !fi.IsDir() {
					return true
				}
			}
		}
	} else if bin, err := exec.LookPath("grok"); err == nil && strings.TrimSpace(bin) != "" {
		return true
	}

	var candidates []string
	if runtime.GOOS == "windows" {
		if appData := strings.TrimSpace(m.getenv("APPDATA")); appData != "" {
			candidates = append(candidates,
				filepath.Join(appData, "npm", "grok.cmd"),
				filepath.Join(appData, "npm", "grok.exe"),
			)
		}
		if m.homeDir != "" {
			candidates = append(candidates,
				filepath.Join(m.homeDir, ".local", "bin", "grok.exe"),
				filepath.Join(m.homeDir, ".local", "bin", "grok.cmd"),
			)
		}
	} else {
		if m.homeDir != "" {
			candidates = append(candidates, filepath.Join(m.homeDir, ".local", "bin", "grok"))
		}
		candidates = append(candidates, "/usr/local/bin/grok", "/opt/homebrew/bin/grok")
	}
	for _, c := range candidates {
		if fi, err := os.Stat(c); err == nil && !fi.IsDir() {
			return true
		}
	}
	return false
}

func (m *Manager) probeGrokLimits(ctx context.Context, refresh bool) []kongproto.ProviderAccountLimits {
	if !m.isGrokCLIInstalled(ctx) {
		m.mu.Lock()
		m.grok.lastLimits = nil
		m.grok.limitsAt = time.Time{}
		m.mu.Unlock()
		return nil
	}
	now := m.now().UTC()
	checkedAt := now.Format(time.RFC3339)

	m.mu.Lock()
	allowNet := m.allowNetworkFetch || m.httpClient != nil
	client := m.httpClient
	if !refresh && !m.grok.limitsAt.IsZero() && now.Sub(m.grok.limitsAt) < 60*time.Second && m.grok.lastLimits != nil {
		cached := append([]kongproto.ProviderAccountLimits(nil), m.grok.lastLimits...)
		m.mu.Unlock()
		return cached
	}
	m.mu.Unlock()

	if !allowNet {
		return nil
	}
	cred, ok := m.readGrokCredential()
	if !ok {
		return nil
	}
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}

	usageURL := m.getenv("GROK_USAGE_URL")
	if usageURL == "" {
		usageURL = defaultGrokUsageURL
	}

	margin := m.grokRefreshMargin()
	acctKey := cred.Email
	if acctKey == "" {
		keyMaterial := cred.Key
		if keyMaterial == "" {
			keyMaterial = cred.RefreshToken
		}
		acctKey = "grok:" + sha256HexString(keyMaterial)
	}

	cacheResult := func(out []kongproto.ProviderAccountLimits) []kongproto.ProviderAccountLimits {
		m.mu.Lock()
		m.grok.lastLimits = out
		m.grok.limitsAt = now
		m.mu.Unlock()
		return out
	}
	expiredResult := func() []kongproto.ProviderAccountLimits {
		return cacheResult([]kongproto.ProviderAccountLimits{{
			Driver:            kongproto.ProviderGrok,
			AccountKey:        acctKey,
			Email:             cred.Email,
			CheckedAt:         checkedAt,
			UnavailableReason: "authUnavailable",
			Message:           "Grok session expired. Run `grok login` to show usage limits.",
		}})
	}
	failedResult := func() []kongproto.ProviderAccountLimits {
		return cacheResult([]kongproto.ProviderAccountLimits{{
			Driver:            kongproto.ProviderGrok,
			AccountKey:        acctKey,
			Email:             cred.Email,
			CheckedAt:         checkedAt,
			UnavailableReason: "probeFailed",
			Message:           "Grok could not read usage limits.",
		}})
	}

	// Reuse a valid in-memory refreshed token if auth.json is read-only or sourced from GROK_AUTH.
	fp := cred.fingerprint()
	m.mu.Lock()
	if m.grok.memToken != nil && m.grok.memToken.SourceFP == fp &&
		m.grok.memToken.AccessToken != "" && !m.grok.memToken.isExpired(now, margin) {
		cred.Key = m.grok.memToken.AccessToken
		if m.grok.memToken.RefreshToken != "" {
			cred.RefreshToken = m.grok.memToken.RefreshToken
		}
		cred.ExpiresAt = m.grok.memToken.ExpiresAt
		cred.HasExpiresAt = m.grok.memToken.HasExpiresAt
	}
	m.mu.Unlock()

	refreshed := false
	if cred.canRefreshOIDC() && (cred.Key == "" || cred.isExpired(now, margin)) {
		updated, rErr := m.refreshGrokOIDCToken(ctx, client, cred, cred.Key, now, margin)
		if rErr != nil {
			if errors.Is(rErr, errGrokLoggedOut) {
				return nil
			}
			if errors.Is(rErr, errGrokAuthExpired) {
				return expiredResult()
			}
			return failedResult()
		}
		cred = updated
		refreshed = true
	}

	if cred.Key == "" {
		return expiredResult()
	}

	statusCode, raw, err := m.doGrokBillingRequest(ctx, client, usageURL, cred)
	if err != nil {
		return failedResult()
	}

	// Reactive OIDC refresh on HTTP 401 (e.g., server-side early revocation or missing expires_at).
	if statusCode == http.StatusUnauthorized && !refreshed && cred.canRefreshOIDC() {
		updated, rErr := m.refreshGrokOIDCToken(ctx, client, cred, cred.Key, now, margin)
		if rErr != nil {
			if errors.Is(rErr, errGrokLoggedOut) {
				return nil
			}
			if errors.Is(rErr, errGrokAuthExpired) {
				return expiredResult()
			}
			return failedResult()
		}
		cred = updated
		statusCode, raw, err = m.doGrokBillingRequest(ctx, client, usageURL, cred)
		if err != nil {
			return failedResult()
		}
	}

	if statusCode == http.StatusUnauthorized {
		return expiredResult()
	}
	if statusCode == http.StatusForbidden {
		var errBody struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(raw, &errBody) == nil && strings.Contains(errBody.Error, "WKE=privacy-mode:") {
			return cacheResult([]kongproto.ProviderAccountLimits{{
				Driver:            kongproto.ProviderGrok,
				AccountKey:        acctKey,
				Email:             cred.Email,
				CheckedAt:         checkedAt,
				UnavailableReason: "probeFailed",
				Message:           "Switch your xAI account to Privacy Mode to show Grok usage limits.",
			}})
		}
	}
	if statusCode < 200 || statusCode >= 300 {
		return failedResult()
	}

	windows, valid := parseGrokUsageResponse(raw, checkedAt)
	if !valid || len(windows) == 0 {
		return nil
	}
	return cacheResult([]kongproto.ProviderAccountLimits{{
		Driver:     kongproto.ProviderGrok,
		AccountKey: acctKey,
		Email:      cred.Email,
		CheckedAt:  checkedAt,
		Windows:    windows,
	}})
}
