package usagesvc

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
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
	db, err := openSQLiteRO(dbPath)
	if err != nil {
		return "", "", ""
	}
	defer db.Close()

	tbl, ok := db.table("ItemTable")
	if !ok {
		return "", "", ""
	}
	keyCol, okK := tbl.colIndex["key"]
	valCol, okV := tbl.colIndex["value"]
	if !okK || !okV {
		return "", "", ""
	}
	prefixMax := -1
	if keyCol < valCol {
		prefixMax = keyCol
	}
	fullMax := max(keyCol, valCol)
	_ = db.scanTableFiltered(
		tbl.rootPage,
		prefixMax,
		fullMax,
		tbl.rowidAliasCol,
		func(_ int64, prefix []sqliteValue, _ []int) bool {
			if prefixMax < 0 || keyCol >= len(prefix) {
				return true
			}
			k, _ := prefix[keyCol].textVal()
			return k == "cursorAuth/accessToken" || k == "cursorAuth/cachedEmail" || k == "cursorAuth/stripeMembershipType"
		},
		func(_ int64, cols []sqliteValue) error {
			k, _ := safeTextCol(cols, keyCol)
			v, _ := safeTextCol(cols, valCol)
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
	if cached := s.cursorSessions[cred.CacheKey]; cached != nil && now.Before(cached.ExpiresAt) {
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
	if s.cursorSessions == nil {
		s.cursorSessions = make(map[string]*cursorSession)
	}
	s.cursorSessions[cred.CacheKey] = sess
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

func fetchCursorAccountUsage(ctx context.Context, client *http.Client, sess *cursorSession, sinceMs, untilMs int64) ([]UsageRecord, error) {
	if sinceMs < 0 || sinceMs > untilMs {
		return nil, errors.New("invalid cursor date window")
	}

	scopes := make([]*int64, 0, 1+len(sess.TeamIDs))
	scopes = append(scopes, nil)
	for _, tid := range sess.TeamIDs {
		t := tid
		scopes = append(scopes, &t)
	}

	readScope := func(teamID *int64) ([]UsageRecord, error) {
		type pageSpan struct {
			start   int
			end     int
			overlap int
		}
		var normalized []*UsageRecord
		var pages []pageSpan
		var prevEvents []map[string]any
		var total *int

		fetchPage := func(pageNum int) (int, []map[string]any, bool, error) {
			reqMap := map[string]any{
				"page":      pageNum,
				"pageSize":  cursorPageSize,
				"startDate": strconv.FormatInt(sinceMs, 10),
				"endDate":   strconv.FormatInt(untilMs, 10),
			}
			if teamID != nil {
				reqMap["teamId"] = *teamID
				reqMap["userId"] = sess.UserID
			}
			reqBytes, _ := json.Marshal(reqMap)
			pCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
			raw, code, err := cursorDashboardPost(pCtx, client, sess.Endpoint, "GetFilteredUsageEvents", sess.AccessToken, reqBytes)
			cancel()
			if code == http.StatusUnauthorized || code == http.StatusForbidden {
				return 0, nil, false, errors.New("Sign in to Cursor again to read account usage.")
			}
			if err != nil || code < 200 || code >= 300 {
				return 0, nil, false, errors.New("Account usage request failed")
			}
			var body map[string]any
			if json.Unmarshal(raw, &body) != nil || body == nil {
				return 0, nil, false, errors.New("Invalid account usage page")
			}
			if _, hasErr := body["error"]; hasErr {
				return 0, nil, false, errors.New("Account usage error response")
			}
			if _, hasMsg := body["message"]; hasMsg {
				return 0, nil, false, errors.New("Account usage error response")
			}
			if _, hasCode := body["code"]; hasCode {
				return 0, nil, false, errors.New("Account usage error response")
			}
			count := -1
			if rawCnt, hasCnt := body["totalUsageEventsCount"]; hasCnt && rawCnt != nil {
				c, okC := strictInt64(rawCnt)
				if !okC {
					return 0, nil, false, errors.New("Inconsistent account usage page")
				}
				count = int(c)
			}
			var rawEvs []any
			if len(body) == 0 || (len(body) == 1 && count >= 0) {
				rawEvs = nil
			} else {
				arr, okArr := body["usageEventsDisplay"].([]any)
				if !okArr || len(arr) > cursorPageSize {
					return 0, nil, false, errors.New("Inconsistent account usage page")
				}
				rawEvs = arr
			}
			evs := make([]map[string]any, 0, len(rawEvs))
			for _, item := range rawEvs {
				if m, okM := item.(map[string]any); okM {
					evs = append(evs, m)
				} else {
					evs = append(evs, map[string]any{})
				}
			}
			return count, evs, count >= 0, nil
		}

		// Fetch page 1 first to learn total count, then prefetch in batches of up to 6 pages.
		type pageRes struct {
			cnt    int
			hasCnt bool
			evs    []map[string]any
			err    error
		}
		prefetch := make(map[int]chan pageRes)
		sem := make(chan struct{}, cursorPagePrefetch)
		startPrefetch := func(p int) {
			if _, exists := prefetch[p]; exists {
				return
			}
			ch := make(chan pageRes, 1)
			prefetch[p] = ch
			go func() {
				sem <- struct{}{}
				cnt, evs, hasCnt, err := fetchPage(p)
				<-sem
				ch <- pageRes{cnt: cnt, hasCnt: hasCnt, evs: evs, err: err}
			}()
		}

		for pageNum := 1; ; pageNum++ {
			maxPages := 1000
			if total != nil {
				maxPages = int(math.Ceil(float64(*total)/cursorPageSize))*2 + 1
			}
			if pageNum > maxPages {
				return nil, errors.New("Account usage page limit exceeded")
			}
			var pr pageRes
			if ch, ok := prefetch[pageNum]; ok {
				pr = <-ch
				delete(prefetch, pageNum)
			} else {
				pr.cnt, pr.evs, pr.hasCnt, pr.err = fetchPage(pageNum)
			}
			if pr.err != nil {
				return nil, pr.err
			}
			if pr.hasCnt {
				if total != nil && *total != pr.cnt {
					return nil, errors.New("Inconsistent account usage page")
				}
				c := pr.cnt
				total = &c
			}
			if total != nil && len(pr.evs) == cursorPageSize {
				estTotalPages := int(math.Ceil(float64(*total) / cursorPageSize))
				for p := pageNum + 1; p <= estTotalPages && p <= pageNum+cursorPagePrefetch; p++ {
					startPrefetch(p)
				}
			}

			start := len(normalized)
			mayOverlap := len(pr.evs) > 0 && len(prevEvents) > 0
			if mayOverlap {
				firstTS := pr.evs[0]["timestamp"]
				match := false
				for _, pe := range prevEvents {
					if fmt.Sprint(pe["timestamp"]) == fmt.Sprint(firstTS) {
						match = true
						break
					}
				}
				mayOverlap = match
			}
			overlap := 0
			if mayOverlap {
				prevCanon := make([]string, len(prevEvents))
				for i, pe := range prevEvents {
					prevCanon[i] = canonicalCursorJSON(pe)
				}
				curCanon := make([]string, len(pr.evs))
				for i, ce := range pr.evs {
					curCanon[i] = canonicalCursorJSON(ce)
				}
				overlap = cursorBoundaryOverlap(prevCanon, curCanon)
			}
			prevEvents = pr.evs

			for _, ev := range pr.evs {
				tu, hasTU := ev["tokenUsage"].(map[string]any)
				if !hasTU || tu == nil {
					normalized = append(normalized, nil)
					continue
				}
				tsMs, okTS := parseCursorEventTS(ev["timestamp"])
				model, _ := ev["model"].(string)
				if !okTS || model == "" {
					return nil, errors.New("Invalid account usage event")
				}
				if tsMs < sinceMs || tsMs > untilMs {
					normalized = append(normalized, nil)
					continue
				}
				inTok := nonNegInt64(tu["inputTokens"])
				cachedTok := nonNegInt64(tu["cacheReadTokens"])
				cwTok := nonNegInt64(tu["cacheWriteTokens"])
				outTok := nonNegInt64(tu["outputTokens"])
				totals := TokenTotals{
					UncachedInputTokens: inTok,
					CachedInputTokens:   cachedTok,
					CacheCreationTokens: cwTok,
					OutputTokens:        outTok,
				}
				var repCost *float64
				if cents := optFloat64(tu["totalCents"]); cents != nil && *cents >= 0 {
					v := *cents / 100.0
					repCost = &v
				}
				sid, _ := ev["conversationId"].(string)
				ident, _ := json.Marshal([]any{teamID, tsMs, model, sid, totals, repCost})
				normalized = append(normalized, &UsageRecord{
					Provider:        ProviderCursor,
					TimestampMs:     tsMs,
					Model:           model,
					RateModel:       cursorRateModel(model),
					SessionID:       sid,
					Totals:          totals,
					ReportedCostUSD: repCost,
					Speed:           SpeedStandard,
					DedupeKey:       sha256HexString(string(ident)),
				})
			}
			pages = append(pages, pageSpan{start: start, end: len(normalized), overlap: overlap})
			if len(pr.evs) < cursorPageSize {
				break
			}
		}

		rawCount := len(normalized)
		if total != nil && rawCount < *total {
			return nil, errors.New("Incomplete account usage pages")
		}
		removalsRemaining := 0
		if total != nil {
			removalsRemaining = rawCount - *total
		}
		occurrences := make(map[string]int)
		var records []UsageRecord
		for _, pg := range pages {
			rem := pg.overlap
			if removalsRemaining < rem {
				rem = removalsRemaining
			}
			removalsRemaining -= rem
			for idx := pg.start; idx < pg.end; idx++ {
				rec := normalized[idx]
				normalized[idx] = nil
				if idx < pg.start+rem || rec == nil {
					continue
				}
				occ := occurrences[rec.DedupeKey]
				occurrences[rec.DedupeKey] = occ + 1
				cp := *rec
				cp.DedupeKey = fmt.Sprintf("cursor-account:%s:%s:%d", sess.AccountKey, rec.DedupeKey, occ)
				records = append(records, cp)
			}
		}
		if removalsRemaining != 0 {
			return nil, errors.New("Inconsistent account usage boundaries")
		}
		return records, nil
	}

	var allRecords []UsageRecord
	for _, tid := range scopes {
		recs, err := readScope(tid)
		if err != nil {
			return nil, err
		}
		allRecords = append(allRecords, recs...)
	}
	return allRecords, nil
}

func parseCursorEventTS(raw any) (int64, bool) {
	switch v := raw.(type) {
	case string:
		trimmed := strings.TrimSpace(v)
		if trimmed == "" {
			return 0, false
		}
		if n, err := strconv.ParseInt(trimmed, 10, 64); err == nil && n >= 0 {
			return n, true
		}
		if f, err := strconv.ParseFloat(trimmed, 64); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) && f >= 0 {
			return int64(f), true
		}
		return 0, false
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
			return 0, false
		}
		return int64(v), true
	case json.Number:
		if n, err := v.Int64(); err == nil && n >= 0 {
			return n, true
		}
	}
	return 0, false
}

func (s *Service) loadCursorAccountCacheLocked() {
	if s.cursorCacheLoaded {
		return
	}
	s.cursorCacheLoaded = true
	if s.stateDir == "" {
		return
	}
	raw, err := os.ReadFile(filepath.Join(s.stateDir, cursorAccountCacheFile))
	if err != nil {
		return
	}
	var disk cursorAccountCacheDisk
	if json.Unmarshal(raw, &disk) != nil || disk.Version != 1 || disk.Entries == nil {
		return
	}
	s.cursorCache = disk.Entries
}

func (s *Service) saveCursorAccountCacheLocked() {
	if s.stateDir == "" {
		return
	}
	data, err := json.Marshal(cursorAccountCacheDisk{
		Version: 1,
		Entries: s.cursorCache,
	})
	if err != nil {
		return
	}
	_ = writeFileAtomic(filepath.Join(s.stateDir, cursorAccountCacheFile), data, 0o600)
}

func (s *Service) scanCursor(
	ctx context.Context,
	agg *aggregator,
	windowStartMs int64,
	retentionCutoffMs int64,
	forceRefresh bool,
) []UsageSource {
	creds := discoverCursorCredentials(s)
	if len(creds) == 0 {
		return nil
	}
	s.mu.Lock()
	allowNet := s.allowNetworkFetch || s.httpClient != nil
	baseClient := s.httpClient
	s.loadCursorAccountCacheLocked()
	if s.cursorCache == nil {
		s.cursorCache = make(map[string]*cursorAccountCacheEntry)
	}
	if s.cursorLastFail == nil {
		s.cursorLastFail = make(map[string]time.Time)
	}
	s.mu.Unlock()

	if !allowNet {
		return nil
	}
	client := cursorNoRedirectClient(baseClient)
	now := s.now()
	nowMs := now.UnixMilli()
	retStartMs := retentionCutoffMs
	if retStartMs <= 0 && windowStartMs > 0 {
		retStartMs = windowStartMs
	}

	byAccount := make(map[string]UsageSource)
	for _, cred := range creds {
		s.mu.Lock()
		cached := s.cursorCache[cred.CacheKey]
		failAt := s.cursorLastFail[cred.CacheKey]
		s.mu.Unlock()

		isFresh := cached != nil &&
			cached.SinceMs <= retStartMs &&
			nowMs-cached.FetchedAtMs < cursorAccountTTL.Milliseconds()
		recentFail := !failAt.IsZero() && now.Sub(failAt) < cursorAccountTTL

		var fetchErr string
		if forceRefresh || (!isFresh && !recentFail) {
			sess, err := s.ensureCursorSession(ctx, client, cred)
			if err != nil {
				fetchErr = err.Error()
			} else {
				if cached != nil && cached.AccountKey != sess.AccountKey {
					cached = nil
				}
				fetchSince := retStartMs
				if cached != nil && cached.SinceMs <= retStartMs && cached.UntilMs-cursorRefetchOverlap.Milliseconds() >= retStartMs {
					fetchSince = cached.UntilMs - cursorRefetchOverlap.Milliseconds()
				}
				fetched, fErr := fetchCursorAccountUsage(ctx, client, sess, fetchSince, nowMs)
				if fErr != nil {
					fetchErr = fErr.Error()
				} else {
					var merged []UsageRecord
					if cached != nil {
						for _, rec := range cached.Records {
							if rec.TimestampMs >= retStartMs && (rec.TimestampMs < fetchSince || rec.TimestampMs > nowMs) {
								merged = append(merged, rec)
							}
						}
					}
					for _, rec := range fetched {
						if rec.TimestampMs >= fetchSince && rec.TimestampMs <= nowMs {
							merged = append(merged, rec)
						}
					}
					nextEntry := &cursorAccountCacheEntry{
						AccountKey:  sess.AccountKey,
						SinceMs:     retStartMs,
						UntilMs:     nowMs,
						FetchedAtMs: nowMs,
						Records:     merged,
					}
					s.mu.Lock()
					s.cursorCache[cred.CacheKey] = nextEntry
					delete(s.cursorLastFail, cred.CacheKey)
					s.saveCursorAccountCacheLocked()
					s.mu.Unlock()
					cached = nextEntry
				}
			}
			if fetchErr != "" {
				s.mu.Lock()
				s.cursorLastFail[cred.CacheKey] = now
				s.mu.Unlock()
			}
		}

		if cached == nil {
			if fetchErr != "" {
				byAccount["cursor-account"] = UsageSource{
					Fingerprint: SourceFingerprint{
						HostID:           "cursor.com",
						Provider:         ProviderCursor,
						ResolvedHomePath: "cursor-account",
					},
					Status:  SourceStatusFailed,
					Message: fetchErr,
				}
			}
			continue
		}

		sourcePath := "cursor-account:" + cached.AccountKey
		sessions := make(map[string]struct{})
		for _, rec := range cached.Records {
			if windowStartMs > 0 && rec.TimestampMs < windowStartMs {
				continue
			}
			if agg.add(rec) && rec.SessionID != "" {
				sessions[rec.SessionID] = struct{}{}
			}
		}
		status := SourceStatusOK
		if fetchErr != "" {
			status = SourceStatusPartial
		}
		byAccount[sourcePath] = UsageSource{
			Fingerprint: SourceFingerprint{
				HostID:           "cursor.com",
				Provider:         ProviderCursor,
				ResolvedHomePath: sourcePath,
				VolumeID:         cached.AccountKey,
			},
			Status:           status,
			ScannedFiles:     1,
			DistinctSessions: len(sessions),
			Message:          fetchErr,
		}
	}

	out := make([]UsageSource, 0, len(byAccount))
	for _, src := range byAccount {
		out = append(out, src)
	}
	return out
}

func (s *Service) probeCursorLimits(ctx context.Context, refresh bool) []ProviderAccountLimits {
	creds := discoverCursorCredentials(s)
	if len(creds) == 0 {
		return nil
	}
	now := s.now().UTC()
	checkedAt := now.Format(time.RFC3339)

	s.mu.Lock()
	allowNet := s.allowNetworkFetch || s.httpClient != nil
	baseClient := s.httpClient
	if !refresh && !s.cursorLimitsAt.IsZero() && now.Sub(s.cursorLimitsAt) < 60*time.Second && s.cursorLastLimits != nil {
		cached := append([]ProviderAccountLimits(nil), s.cursorLastLimits...)
		s.mu.Unlock()
		return cached
	}
	s.mu.Unlock()
	if !allowNet {
		return nil
	}

	client := cursorNoRedirectClient(baseClient)
	var out []ProviderAccountLimits
	for _, cred := range creds {
		accKey := cred.Email
		if accKey == "" {
			accKey = cred.CacheKey
		}
		accessToken := cred.AccessToken
		if accessToken == "" && cred.APIKey != "" {
			if cred.Endpoint != defaultCursorEndpoint {
				out = append(out, ProviderAccountLimits{
					Driver:            ProviderCursor,
					AccountKey:        accKey,
					Email:             cred.Email,
					PlanType:          cred.PlanType,
					CheckedAt:         checkedAt,
					UnavailableReason: "unsupported",
					Message:           "Cursor usage for an API key requires the default Cursor endpoint.",
				})
				continue
			}
			var err error
			accessToken, err = exchangeCursorAPIKey(ctx, client, cred.Endpoint, cred.APIKey)
			if err != nil {
				out = append(out, ProviderAccountLimits{
					Driver:            ProviderCursor,
					AccountKey:        accKey,
					Email:             cred.Email,
					PlanType:          cred.PlanType,
					CheckedAt:         checkedAt,
					UnavailableReason: "probeFailed",
					Message:           "Cursor could not read usage limits.",
				})
				continue
			}
		}

		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, cred.Endpoint+"/aiserver.v1.DashboardService/GetCurrentPeriodUsage", bytes.NewReader([]byte("{}")))
		req.Header.Set("Authorization", "Bearer "+accessToken)
		req.Header.Set("connect-protocol-version", "1")
		req.Header.Set("x-cursor-client-type", "cli")
		req.Header.Set("Content-Type", "application/json")
		resp, err := client.Do(req)
		if err != nil || resp.StatusCode < 200 || resp.StatusCode >= 300 {
			if resp != nil {
				_ = resp.Body.Close()
			}
			out = append(out, ProviderAccountLimits{
				Driver:            ProviderCursor,
				AccountKey:        accKey,
				Email:             cred.Email,
				PlanType:          cred.PlanType,
				CheckedAt:         checkedAt,
				UnavailableReason: "probeFailed",
				Message:           "Cursor could not read usage limits.",
			})
			continue
		}
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		_ = resp.Body.Close()
		var body struct {
			BillingCycleStart any `json:"billingCycleStart"`
			BillingCycleEnd   any `json:"billingCycleEnd"`
			PlanUsage         *struct {
				TotalPercentUsed *float64 `json:"totalPercentUsed"`
				AutoPercentUsed  *float64 `json:"autoPercentUsed"`
				ApiPercentUsed   *float64 `json:"apiPercentUsed"`
			} `json:"planUsage"`
		}
		if json.Unmarshal(raw, &body) != nil || body.PlanUsage == nil {
			out = append(out, ProviderAccountLimits{
				Driver:            ProviderCursor,
				AccountKey:        accKey,
				Email:             cred.Email,
				PlanType:          cred.PlanType,
				CheckedAt:         checkedAt,
				UnavailableReason: "unsupported",
			})
			continue
		}
		startMs, okS := parseCursorEventTS(body.BillingCycleStart)
		endMs, okE := parseCursorEventTS(body.BillingCycleEnd)
		resetsAt := ""
		var durMins int64
		if okE && endMs > 0 {
			resetsAt = time.UnixMilli(endMs).UTC().Format(time.RFC3339)
			if okS && startMs > 0 && endMs > startMs {
				durMins = int64(math.Round(float64(endMs-startMs) / 60000.0))
			}
		}

		type wSpec struct {
			id    string
			label string
			val   *float64
		}
		specs := []wSpec{
			{id: "totalPercentUsed", label: "Overall", val: body.PlanUsage.TotalPercentUsed},
			{id: "autoPercentUsed", label: "Cursor Models", val: body.PlanUsage.AutoPercentUsed},
			{id: "apiPercentUsed", label: "Other Models", val: body.PlanUsage.ApiPercentUsed},
		}
		var windows []LimitWindow
		for _, ws := range specs {
			if ws.val == nil || math.IsNaN(*ws.val) || math.IsInf(*ws.val, 0) {
				continue
			}
			windows = append(windows, LimitWindow{
				ID:                 ws.id,
				Kind:               LimitWindowMonthly,
				Label:              ws.label,
				UsedPercent:        ClampPercent(*ws.val),
				WindowDurationMins: durMins,
				ResetsAt:           resetsAt,
			})
		}
		if len(windows) == 0 {
			out = append(out, ProviderAccountLimits{
				Driver:            ProviderCursor,
				AccountKey:        accKey,
				Email:             cred.Email,
				PlanType:          cred.PlanType,
				CheckedAt:         checkedAt,
				UnavailableReason: "unsupported",
			})
			continue
		}
		out = append(out, ProviderAccountLimits{
			Driver:     ProviderCursor,
			AccountKey: accKey,
			Email:      cred.Email,
			PlanType:   cred.PlanType,
			CheckedAt:  checkedAt,
			Windows:    windows,
		})
	}

	s.mu.Lock()
	s.cursorLastLimits = append([]ProviderAccountLimits(nil), out...)
	s.cursorLimitsAt = now
	s.mu.Unlock()
	return out
}
