package limits

import (
	"context"
	"encoding/json"
	"io"
	"kong/internal/kongproto"
	"kong/internal/sqlitero"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const defaultOpenCodeGoUsageURL = "https://opencode.ai/zen/go/v1/usage"

func readOpenCodeStoredKeys(dbPath string) []string {
	db, err := sqlitero.Open(dbPath)
	if err != nil {
		return nil
	}
	defer db.Close()

	tbl, ok := db.Table("credential")
	if !ok {
		return nil
	}
	intCol, okI := tbl.ColIndex["integration_id"]
	valCol, okV := tbl.ColIndex["value"]
	if !okI || !okV {
		return nil
	}
	actCol, hasAct := tbl.ColIndex["active"]
	createdCol, hasCreated := tbl.ColIndex["time_created"]
	idCol, _ := tbl.ColIndex["id"]
	maxCol := max(max(intCol, valCol), max(actCol, max(createdCol, idCol)))

	type rowItem struct {
		integrationID string
		active        int64
		created       int64
		id            string
		key           string
	}
	var items []rowItem
	_ = db.ScanTableCols(tbl.RootPage, maxCol, tbl.RowidAliasCol, func(_ int64, cols []sqlitero.Value) error {
		integ, _ := sqlitero.SafeTextCol(cols, intCol)
		if integ != "opencode" && integ != "opencode-go" {
			return nil
		}
		var act int64 = 1
		if hasAct {
			if a, okA := sqlitero.SafeIntCol(cols, actCol); okA {
				if a == 0 {
					return nil
				}
				act = a
			}
		}
		valStr, _ := sqlitero.SafeTextCol(cols, valCol)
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
			created, _ = sqlitero.SafeIntCol(cols, createdCol)
		}
		id, _ := sqlitero.SafeTextCol(cols, idCol)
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

func (m *Manager) readOpenCodeGoAPIKeys() []string {
	if m.getenv("OPENCODE_LIMITS_DISABLE") == "1" {
		return nil
	}
	dirs := m.openCodeDataDirs()
	dataDir := ""
	if len(dirs) > 0 {
		dataDir = dirs[0]
	} else {
		dataHome := strings.TrimSpace(m.getenv("XDG_DATA_HOME"))
		if dataHome == "" || !filepath.IsAbs(dataHome) {
			dataHome = filepath.Join(m.homeDir, ".local", "share")
		}
		dataDir = filepath.Join(dataHome, "opencode")
	}

	authContent := m.getenv("OPENCODE_AUTH_CONTENT")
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
		goKey = strings.TrimSpace(m.getenv("OPENCODE_API_KEY"))
	}

	var stored []string
	dbFile := m.getenv("OPENCODE_DB")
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

func (m *Manager) probeOpenCodeGoLimits(ctx context.Context, refresh bool) []kongproto.ProviderAccountLimits {
	now := m.now().UTC()
	checkedAt := now.Format(time.RFC3339)

	m.mu.Lock()
	allowNet := m.allowNetworkFetch || m.httpClient != nil
	client := m.httpClient
	if !refresh && !m.openCode.limitsAt.IsZero() && now.Sub(m.openCode.limitsAt) < 60*time.Second && m.openCode.lastLimits != nil {
		cached := append([]kongproto.ProviderAccountLimits(nil), m.openCode.lastLimits...)
		m.mu.Unlock()
		return cached
	}
	m.mu.Unlock()

	if !allowNet {
		return nil
	}
	keys := m.readOpenCodeGoAPIKeys()
	if len(keys) == 0 {
		return nil
	}
	if client == nil {
		client = &http.Client{Timeout: 5 * time.Second}
	}

	usageURL := m.getenv("OPENCODE_GO_USAGE_URL")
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

	// Magpie names the key the same way, so its reading and this one are one
	// account.
	acctKey := "opencode-go/" + sha256HexString(usedKey)[:10]
	if reqErr != nil {
		out := []kongproto.ProviderAccountLimits{{
			Driver:            kongproto.ProviderOpenCode,
			AccountKey:        acctKey,
			CheckedAt:         checkedAt,
			UnavailableReason: "probeFailed",
			Message:           "OpenCode Go could not read usage.",
		}}
		m.mu.Lock()
		m.openCode.lastLimits = out
		m.openCode.limitsAt = now
		m.mu.Unlock()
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
		m.mu.Lock()
		m.openCode.lastLimits = out
		m.openCode.limitsAt = now
		m.mu.Unlock()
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
		m.mu.Lock()
		m.openCode.lastLimits = out
		m.openCode.limitsAt = now
		m.mu.Unlock()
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
	m.mu.Lock()
	m.openCode.lastLimits = out
	m.openCode.limitsAt = now
	m.mu.Unlock()
	return out
}
