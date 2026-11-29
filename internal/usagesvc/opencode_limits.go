package usagesvc

import (
	"context"
	"encoding/json"
	"io"
	"kong/internal/kongproto"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const defaultOpenCodeGoUsageURL = "https://opencode.ai/zen/go/v1/usage"

func readOpenCodeStoredKeys(dbPath string) []string {
	db, err := openSQLiteRO(dbPath)
	if err != nil {
		return nil
	}
	defer db.Close()

	tbl, ok := db.table("credential")
	if !ok {
		return nil
	}
	intCol, okI := tbl.colIndex["integration_id"]
	valCol, okV := tbl.colIndex["value"]
	if !okI || !okV {
		return nil
	}
	actCol, hasAct := tbl.colIndex["active"]
	createdCol, hasCreated := tbl.colIndex["time_created"]
	idCol, _ := tbl.colIndex["id"]
	maxCol := max(max(intCol, valCol), max(actCol, max(createdCol, idCol)))

	type rowItem struct {
		integrationID string
		active        int64
		created       int64
		id            string
		key           string
	}
	var items []rowItem
	_ = db.scanTableCols(tbl.rootPage, maxCol, tbl.rowidAliasCol, func(_ int64, cols []sqliteValue) error {
		integ, _ := safeTextCol(cols, intCol)
		if integ != "opencode" && integ != "opencode-go" {
			return nil
		}
		var act int64 = 1
		if hasAct {
			if a, okA := safeIntCol(cols, actCol); okA {
				if a == 0 {
					return nil
				}
				act = a
			}
		}
		valStr, _ := safeTextCol(cols, valCol)
		var stored struct {
			Type     string `json:"type"`
			Key      string `json:"key"`
			Metadata *struct {
				Server string `json:"server"`
			} `json:"metadata"`
		}
		if json.Unmarshal([]byte(valStr), &stored) != nil || stored.Type != "key" {
			return nil
		}
		if stored.Metadata != nil && stored.Metadata.Server != "" {
			if u, uErr := url.Parse(stored.Metadata.Server); uErr == nil {
				canon := u.Scheme + "://" + u.Host + strings.TrimRight(u.Path, "/")
				if canon != "https://opencode.ai/console" {
					return nil
				}
			}
		}
		k := strings.TrimSpace(stored.Key)
		if k == "" {
			return nil
		}
		var created int64
		if hasCreated {
			created, _ = safeIntCol(cols, createdCol)
		}
		id, _ := safeTextCol(cols, idCol)
		items = append(items, rowItem{
			integrationID: integ,
			active:        act,
			created:       created,
			id:            id,
			key:           k,
		})
		return nil
	})

	pick := func(integ string) string {
		var best *rowItem
		for i := range items {
			it := &items[i]
			if it.integrationID != integ {
				continue
			}
			if best == nil || it.active > best.active ||
				(it.active == best.active && it.created > best.created) ||
				(it.active == best.active && it.created == best.created && it.id > best.id) {
				best = it
			}
		}
		if best == nil {
			return ""
		}
		return best.key
	}
	var out []string
	if k := pick("opencode"); k != "" {
		out = append(out, k)
	}
	if k := pick("opencode-go"); k != "" {
		out = append(out, k)
	}
	return out
}

func (s *Service) readOpenCodeGoAPIKeys() []string {
	if s.getenv("OPENCODE_LIMITS_DISABLE") == "1" {
		return nil
	}
	dirs := s.openCodeDataDirs()
	dataDir := ""
	if len(dirs) > 0 {
		dataDir = dirs[0]
	} else {
		dataHome := strings.TrimSpace(s.getenv("XDG_DATA_HOME"))
		if dataHome == "" || !filepath.IsAbs(dataHome) {
			dataHome = filepath.Join(s.homeDir, ".local", "share")
		}
		dataDir = filepath.Join(dataHome, "opencode")
	}

	authContent := s.getenv("OPENCODE_AUTH_CONTENT")
	inlineOverride := authContent != ""
	if !inlineOverride {
		if raw, err := os.ReadFile(filepath.Join(dataDir, "auth.json")); err == nil {
			authContent = string(raw)
		}
	}
	var goKey string
	if authContent != "" {
		var authMap map[string]json.RawMessage
		if json.Unmarshal([]byte(authContent), &authMap) == nil {
			if rawGo, ok := authMap["opencode-go"]; ok {
				var apiAuth struct {
					Type string `json:"type"`
					Key  string `json:"key"`
				}
				if json.Unmarshal(rawGo, &apiAuth) == nil && apiAuth.Type == "api" {
					goKey = strings.TrimSpace(apiAuth.Key)
				}
			}
		}
	}
	if goKey == "" {
		goKey = strings.TrimSpace(s.getenv("OPENCODE_API_KEY"))
	}

	var stored []string
	dbFile := s.getenv("OPENCODE_DB")
	if dbFile == "" {
		dbFile = "opencode.db"
	}
	if !inlineOverride && dbFile != ":memory:" {
		dbPath := dbFile
		if !filepath.IsAbs(dbPath) {
			dbPath = filepath.Join(dataDir, dbFile)
		}
		stored = readOpenCodeStoredKeys(dbPath)
	}

	seen := make(map[string]bool)
	var keys []string
	for _, k := range append(stored, goKey) {
		k = strings.TrimSpace(k)
		if k != "" && !seen[k] {
			seen[k] = true
			keys = append(keys, k)
		}
	}
	return keys
}

func (s *Service) probeOpenCodeGoLimits(ctx context.Context, refresh bool) []kongproto.ProviderAccountLimits {
	now := s.now().UTC()
	checkedAt := now.Format(time.RFC3339)

	s.mu.Lock()
	allowNet := s.allowNetworkFetch || s.httpClient != nil
	client := s.httpClient
	if !refresh && !s.quotas.openCodeLimitsAt.IsZero() && now.Sub(s.quotas.openCodeLimitsAt) < 60*time.Second && s.quotas.openCodeLastLimits != nil {
		cached := append([]kongproto.ProviderAccountLimits(nil), s.quotas.openCodeLastLimits...)
		s.mu.Unlock()
		return cached
	}
	s.mu.Unlock()

	if !allowNet {
		return nil
	}
	keys := s.readOpenCodeGoAPIKeys()
	if len(keys) == 0 {
		return nil
	}
	if client == nil {
		client = &http.Client{Timeout: 5 * time.Second}
	}

	usageURL := s.getenv("OPENCODE_GO_USAGE_URL")
	if usageURL == "" {
		usageURL = defaultOpenCodeGoUsageURL
	}

	var usedKey string
	var rawBody []byte
	var statusCode int
	var reqErr error

	for _, k := range keys {
		usedKey = k
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, usageURL, nil)
		if err != nil {
			reqErr = err
			break
		}
		req.Header.Set("Authorization", "Bearer "+k)
		resp, err := client.Do(req)
		if err != nil {
			reqErr = err
			statusCode = 0
			break
		}
		rawBody, _ = io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		statusCode = resp.StatusCode
		_ = resp.Body.Close()
		if statusCode != http.StatusUnauthorized && statusCode != http.StatusForbidden {
			break
		}
	}

	acctKey := sha256HexString("opencode-go\x00" + usedKey)
	if reqErr != nil {
		out := []kongproto.ProviderAccountLimits{{
			Driver:            kongproto.ProviderOpenCode,
			AccountKey:        acctKey,
			CheckedAt:         checkedAt,
			UnavailableReason: "probeFailed",
			Message:           "OpenCode Go could not read usage.",
		}}
		s.mu.Lock()
		s.quotas.openCodeLastLimits = out
		s.quotas.openCodeLimitsAt = now
		s.mu.Unlock()
		return out
	}
	if statusCode == http.StatusForbidden {
		return nil
	}
	if statusCode < 200 || statusCode >= 300 {
		out := []kongproto.ProviderAccountLimits{{
			Driver:            kongproto.ProviderOpenCode,
			AccountKey:        acctKey,
			CheckedAt:         checkedAt,
			UnavailableReason: "probeFailed",
			Message:           "OpenCode Go could not read usage.",
		}}
		s.mu.Lock()
		s.quotas.openCodeLastLimits = out
		s.quotas.openCodeLimitsAt = now
		s.mu.Unlock()
		return out
	}

	var body struct {
		Usage *struct {
			Rolling struct {
				Percent  float64 `json:"percent"`
				ResetsAt string  `json:"resetsAt"`
			} `json:"rolling"`
			Weekly struct {
				Percent  float64 `json:"percent"`
				ResetsAt string  `json:"resetsAt"`
			} `json:"weekly"`
			Monthly struct {
				Percent  float64 `json:"percent"`
				ResetsAt string  `json:"resetsAt"`
			} `json:"monthly"`
		} `json:"usage"`
	}
	if json.Unmarshal(rawBody, &body) != nil || body.Usage == nil {
		out := []kongproto.ProviderAccountLimits{{
			Driver:            kongproto.ProviderOpenCode,
			AccountKey:        acctKey,
			CheckedAt:         checkedAt,
			UnavailableReason: "probeFailed",
			Message:           "OpenCode Go could not read usage.",
		}}
		s.mu.Lock()
		s.quotas.openCodeLastLimits = out
		s.quotas.openCodeLimitsAt = now
		s.mu.Unlock()
		return out
	}

	windows := []kongproto.LimitWindow{
		{
			ID:                 "go_rolling",
			Kind:               kongproto.LimitWindowSession,
			Label:              "Go · Session",
			WindowDurationMins: 5 * 60,
			UsedPercent:        kongproto.ClampPercent(body.Usage.Rolling.Percent),
			ResetsAt:           normalizeISOUTC(body.Usage.Rolling.ResetsAt),
		},
		{
			ID:                 "go_weekly",
			Kind:               kongproto.LimitWindowWeekly,
			Label:              "Go · Weekly",
			WindowDurationMins: 7 * 24 * 60,
			UsedPercent:        kongproto.ClampPercent(body.Usage.Weekly.Percent),
			ResetsAt:           normalizeISOUTC(body.Usage.Weekly.ResetsAt),
		},
		{
			ID:          "go_monthly",
			Kind:        kongproto.LimitWindowMonthly,
			Label:       "Go · Monthly",
			UsedPercent: kongproto.ClampPercent(body.Usage.Monthly.Percent),
			ResetsAt:    normalizeISOUTC(body.Usage.Monthly.ResetsAt),
		},
	}

	out := []kongproto.ProviderAccountLimits{{
		Driver:     kongproto.ProviderOpenCode,
		AccountKey: acctKey,
		CheckedAt:  checkedAt,
		Windows:    windows,
	}}
	s.mu.Lock()
	s.quotas.openCodeLastLimits = out
	s.quotas.openCodeLimitsAt = now
	s.mu.Unlock()
	return out
}
