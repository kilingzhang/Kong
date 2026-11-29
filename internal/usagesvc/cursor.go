package usagesvc

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"kong/internal/sqlitero"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	defaultCursorEndpoint  = "https://api2.cursor.sh"
	cursorAccountCacheFile = "usage_cursor_account_cache_v1.json"
	cursorAccountTTL       = 60 * time.Second
	cursorRefetchOverlap   = time.Hour
	cursorPageSize         = 1000
	cursorPagePrefetch     = 6
)

var cursorRateModelSuffixRE = regexp.MustCompile(`(?:-thinking)?(?:-(?:none|minimal|low|medium|high|xhigh|max))?(?:-fast)?$`)

// cursorRateModel normalizes Cursor model IDs for LiteLLM lookup.
func cursorRateModel(model string) string {
	base := strings.TrimPrefix(model, "cursor-")
	base = cursorRateModelSuffixRE.ReplaceAllString(base, "")
	if strings.HasPrefix(base, "grok-") {
		return "xai/" + base
	}
	return base
}

type cursorCredential struct {
	Endpoint    string
	AccessToken string
	APIKey      string
	Email       string
	PlanType    string
	CacheKey    string
}

type cursorAccountCacheEntry struct {
	AccountKey  string        `json:"accountKey"`
	SinceMs     int64         `json:"sinceMs"`
	UntilMs     int64         `json:"untilMs"`
	FetchedAtMs int64         `json:"fetchedAtMs"`
	Records     []UsageRecord `json:"records,omitempty"`
}

type cursorAccountCacheDisk struct {
	Version int                                 `json:"version"`
	Entries map[string]*cursorAccountCacheEntry `json:"entries,omitempty"`
}

type cursorSession struct {
	Endpoint    string
	AccessToken string
	AccountKey  string
	TeamIDs     []int64
	UserID      int64
	ExpiresAt   time.Time
}

func cursorNoRedirectClient(base *http.Client) *http.Client {
	if base != nil {
		cp := *base
		cp.CheckRedirect = func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		}
		if cp.Timeout <= 0 || cp.Timeout > 15*time.Second {
			cp.Timeout = 15 * time.Second
		}
		return &cp
	}
	return &http.Client{
		Timeout: 15 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

func cursorEndpoint(s *Service) string {
	ep := strings.TrimSpace(s.getenv("CURSOR_API_ENDPOINT"))
	if ep == "" {
		ep = defaultCursorEndpoint
	}
	return strings.TrimRight(ep, "/")
}

func readCursorCliEmail(s *Service) string {
	home := strings.TrimSpace(s.getenv("CURSOR_CONFIG_DIR"))
	if home == "" {
		home = filepath.Join(s.homeDir, ".cursor")
	} else {
		home = s.expandPath(home)
	}
	raw, err := os.ReadFile(filepath.Join(home, "cli-config.json"))
	if err != nil {
		return ""
	}
	var doc struct {
		AuthInfo struct {
			Email string `json:"email"`
		} `json:"authInfo"`
	}
	if json.Unmarshal(raw, &doc) == nil {
		return strings.TrimSpace(doc.AuthInfo.Email)
	}
	return ""
}

func cursorStateDBPath(s *Service) string {
	if explicit := strings.TrimSpace(s.getenv("CURSOR_STATE_DB")); explicit != "" {
		if strings.EqualFold(explicit, "off") || strings.EqualFold(explicit, "none") {
			return ""
		}
		return s.expandPath(explicit)
	}
	switch runtime.GOOS {
	case "darwin":
		return filepath.Join(s.homeDir, "Library", "Application Support", "Cursor", "User", "globalStorage", "state.vscdb")
	case "windows":
		appData := s.getenv("APPDATA")
		if appData == "" {
			appData = filepath.Join(s.homeDir, "AppData", "Roaming")
		}
		return filepath.Join(appData, "Cursor", "User", "globalStorage", "state.vscdb")
	default:
		cfg := s.getenv("XDG_CONFIG_HOME")
		if cfg == "" {
			cfg = filepath.Join(s.homeDir, ".config")
		}
		return filepath.Join(cfg, "Cursor", "User", "globalStorage", "state.vscdb")
	}
}

func readCursorStateDBAuth(dbPath string) (accessToken, email, membership string) {
	if dbPath == "" {
		return "", "", ""
	}
	db, err := sqlitero.Open(dbPath)
	if err != nil {
		return "", "", ""
	}
	defer db.Close()

	tbl, ok := db.Table("ItemTable")
	if !ok {
		return "", "", ""
	}
	keyCol, okK := tbl.ColIndex["key"]
	valCol, okV := tbl.ColIndex["value"]
	if !okK || !okV {
		return "", "", ""
	}
	prefixMax := -1
	if keyCol < valCol {
		prefixMax = keyCol
	}
	fullMax := max(keyCol, valCol)
	_ = db.ScanTableFiltered(
		tbl.RootPage,
		prefixMax,
		fullMax,
		tbl.RowidAliasCol,
		func(_ int64, prefix []sqlitero.Value, _ []int) bool {
			if prefixMax < 0 || keyCol >= len(prefix) {
				return true
			}
			k, _ := prefix[keyCol].Text()
			return k == "cursorAuth/accessToken" || k == "cursorAuth/cachedEmail" || k == "cursorAuth/stripeMembershipType"
		},
		func(_ int64, cols []sqlitero.Value) error {
			k, _ := sqlitero.SafeTextCol(cols, keyCol)
			v, _ := sqlitero.SafeTextCol(cols, valCol)
			switch k {
			case "cursorAuth/accessToken":
				accessToken = strings.TrimSpace(v)
			case "cursorAuth/cachedEmail":
				email = strings.TrimSpace(v)
			case "cursorAuth/stripeMembershipType":
				membership = strings.TrimSpace(v)
			}
			return nil
		},
	)
	return accessToken, email, membership
}

func discoverCursorCredentials(s *Service) []cursorCredential {
	if s.getenv("CURSOR_USAGE_DISABLE") == "1" {
		return nil
	}
	ep := cursorEndpoint(s)
	cliEmail := readCursorCliEmail(s)

	var creds []cursorCredential
	if tok := strings.TrimSpace(s.getenv("CURSOR_AUTH_TOKEN")); tok != "" {
		creds = append(creds, cursorCredential{
			Endpoint:    ep,
			AccessToken: tok,
			Email:       cliEmail,
			CacheKey:    "token:" + sha256HexString(ep+"|"+tok),
		})
	}
	if apiKey := strings.TrimSpace(s.getenv("CURSOR_API_KEY")); apiKey != "" {
		creds = append(creds, cursorCredential{
			Endpoint: ep,
			APIKey:   apiKey,
			Email:    cliEmail,
			CacheKey: "api-key:" + sha256HexString(apiKey),
		})
	}
	if len(creds) == 0 {
		dbTok, dbEmail, membership := readCursorStateDBAuth(cursorStateDBPath(s))
		if dbTok != "" {
			if dbEmail == "" {
				dbEmail = cliEmail
			}
			creds = append(creds, cursorCredential{
				Endpoint:    ep,
				AccessToken: dbTok,
				Email:       dbEmail,
				PlanType:    membership,
				CacheKey:    "token:" + sha256HexString(ep+"|"+dbTok),
			})
		}
	}
	return creds
}

func exchangeCursorAPIKey(ctx context.Context, client *http.Client, endpoint, apiKey string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint+"/auth/exchange_user_api_key", bytes.NewReader([]byte("{}")))
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+apiKey)
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("cursor token exchange HTTP %d", resp.StatusCode)
	}
	var out struct {
		AccessToken string `json:"accessToken"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&out); err != nil {
		return "", err
	}
	if strings.TrimSpace(out.AccessToken) == "" {
		return "", errors.New("empty cursor accessToken")
	}
	return strings.TrimSpace(out.AccessToken), nil
}

func parseCursorJWTSubject(token string) (sub string, expUnix int64, ok bool) {
	parts := strings.Split(token, ".")
	if len(parts) < 2 || parts[1] == "" {
		return "", 0, false
	}
	dec, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return "", 0, false
	}
	var payload map[string]any
	if json.Unmarshal(dec, &payload) != nil {
		return "", 0, false
	}
	sub, _ = payload["sub"].(string)
	if strings.TrimSpace(sub) == "" {
		return "", 0, false
	}
	if exp, okE := strictInt64(payload["exp"]); okE {
		expUnix = exp
	}
	return sub, expUnix, true
}

func cursorDashboardPost(ctx context.Context, client *http.Client, endpoint, method, accessToken string, body []byte) ([]byte, int, error) {
	if len(body) == 0 {
		body = []byte("{}")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint+"/aiserver.v1.DashboardService/"+method, bytes.NewReader(body))
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	req.Header.Set("connect-protocol-version", "1")
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	return raw, resp.StatusCode, err
}

func (s *Service) ensureCursorSession(ctx context.Context, client *http.Client, cred cursorCredential) (*cursorSession, error) {
	now := s.now()
	s.mu.Lock()
	if cached := s.quotas.cursorSessions[cred.CacheKey]; cached != nil && now.Before(cached.ExpiresAt) {
		s.mu.Unlock()
		return cached, nil
	}
	s.mu.Unlock()

	accessToken := cred.AccessToken
	if accessToken == "" && cred.APIKey != "" {
		if cred.Endpoint != defaultCursorEndpoint {
			return nil, errors.New("Cursor API key requires the default Cursor endpoint")
		}
		var err error
		accessToken, err = exchangeCursorAPIKey(ctx, client, cred.Endpoint, cred.APIKey)
		if err != nil {
			return nil, err
		}
	}
	if accessToken == "" {
		return nil, errors.New("missing Cursor credentials")
	}

	sub, expUnix, ok := parseCursorJWTSubject(accessToken)
	accountKey := ""
	if ok {
		accountKey = sha256HexString(sub)
	} else {
		accountKey = sha256HexString(accessToken)
	}

	sessCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	var teamsResp struct {
		Teams []struct {
			ID int64 `json:"id"`
		} `json:"teams"`
	}
	var meResp struct {
		UserID int64 `json:"userId"`
	}
	var teamsErr, meErr error
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		raw, code, err := cursorDashboardPost(sessCtx, client, cred.Endpoint, "GetTeams", accessToken, nil)
		if err != nil || code < 200 || code >= 300 {
			teamsErr = fmt.Errorf("GetTeams HTTP %d %v", code, err)
			return
		}
		var errCheck map[string]any
		if json.Unmarshal(raw, &errCheck) != nil {
			teamsErr = errors.New("invalid GetTeams JSON")
			return
		}
		if _, hasErr := errCheck["error"]; hasErr {
			teamsErr = errors.New("GetTeams error response")
			return
		}
		if _, hasCode := errCheck["code"]; hasCode {
			teamsErr = errors.New("GetTeams error code")
			return
		}
		teamsErr = json.Unmarshal(raw, &teamsResp)
	}()
	go func() {
		defer wg.Done()
		raw, code, err := cursorDashboardPost(sessCtx, client, cred.Endpoint, "GetMe", accessToken, nil)
		if err != nil || code < 200 || code >= 300 {
			meErr = fmt.Errorf("GetMe HTTP %d %v", code, err)
			return
		}
		var errCheck map[string]any
		if json.Unmarshal(raw, &errCheck) != nil {
			meErr = errors.New("invalid GetMe JSON")
			return
		}
		if _, hasErr := errCheck["error"]; hasErr {
			meErr = errors.New("GetMe error response")
			return
		}
		if _, hasCode := errCheck["code"]; hasCode {
			meErr = errors.New("GetMe error code")
			return
		}
		meErr = json.Unmarshal(raw, &meResp)
	}()
	wg.Wait()

	if teamsErr != nil {
		return nil, teamsErr
	}
	if meErr != nil {
		return nil, meErr
	}
	if meResp.UserID <= 0 {
		return nil, errors.New("invalid Cursor account user")
	}
	teamSet := make(map[int64]bool)
	var teamIDs []int64
	for _, tm := range teamsResp.Teams {
		if tm.ID <= 0 {
			return nil, errors.New("invalid Cursor team id")
		}
		if !teamSet[tm.ID] {
			teamSet[tm.ID] = true
			teamIDs = append(teamIDs, tm.ID)
		}
	}

	ttl := 5 * time.Minute
	if expUnix > 0 {
		untilExp := time.Unix(expUnix, 0).Add(-30 * time.Second).Sub(now)
		if untilExp < 0 {
			untilExp = 0
		}
		if untilExp < ttl {
			ttl = untilExp
		}
	}
	sess := &cursorSession{
		Endpoint:    cred.Endpoint,
		AccessToken: accessToken,
		AccountKey:  accountKey,
		TeamIDs:     teamIDs,
		UserID:      meResp.UserID,
		ExpiresAt:   now.Add(ttl),
	}
	s.mu.Lock()
	if s.quotas.cursorSessions == nil {
		s.quotas.cursorSessions = make(map[string]*cursorSession)
	}
	s.quotas.cursorSessions[cred.CacheKey] = sess
	s.mu.Unlock()
	return sess, nil
}

func cursorBoundaryOverlap(previous, current []string) int {
	if len(previous) == 0 || len(current) == 0 {
		return 0
	}
	seq := make([]string, 0, len(current)+1+len(previous))
	seq = append(seq, current...)
	seq = append(seq, "")
	seq = append(seq, previous...)
	lengths := make([]int, len(seq))
	for i := 1; i < len(seq); i++ {
		l := lengths[i-1]
		for l > 0 && seq[i] != seq[l] {
			l = lengths[l-1]
		}
		if seq[i] == seq[l] {
			l++
		}
		lengths[i] = l
	}
	return lengths[len(seq)-1]
}

func canonicalCursorJSON(v any) string {
	switch val := v.(type) {
	case []any:
		var b strings.Builder
		b.WriteByte('[')
		for i, item := range val {
			if i > 0 {
				b.WriteByte(',')
			}
			b.WriteString(canonicalCursorJSON(item))
		}
		b.WriteByte(']')
		return b.String()
	case map[string]any:
		keys := make([]string, 0, len(val))
		for k := range val {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		var b strings.Builder
		b.WriteByte('{')
		for i, k := range keys {
			if i > 0 {
				b.WriteByte(',')
			}
			kb, _ := json.Marshal(k)
			b.Write(kb)
			b.WriteByte(':')
			b.WriteString(canonicalCursorJSON(val[k]))
		}
		b.WriteByte('}')
		return b.String()
	default:
		jb, _ := json.Marshal(v)
		if len(jb) == 0 {
			return "null"
		}
		return string(jb)
	}
}
