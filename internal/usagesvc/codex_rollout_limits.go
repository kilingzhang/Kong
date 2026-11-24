package usagesvc

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const codexRolloutTailReadBytes = 256 * 1024

// ReadCodexAuthIdentity extracts email, ChatGPT account/workspace ID, plan type, and auth mode
// from Codex's auth.json (resolving CODEX_HOME or ~/.codex when codexHome is empty).
func ReadCodexAuthIdentity(codexHome string) (email, accountID, plan, authMode string) {
	codexHome = strings.TrimSpace(codexHome)
	if codexHome == "" {
		codexHome = strings.TrimSpace(os.Getenv("CODEX_HOME"))
	}
	if codexHome == "" {
		homeDir, err := os.UserHomeDir()
		if err != nil || homeDir == "" {
			return "", "", "", ""
		}
		codexHome = filepath.Join(homeDir, ".codex")
	} else if strings.HasPrefix(codexHome, "~/") {
		if homeDir, err := os.UserHomeDir(); err == nil && homeDir != "" {
			codexHome = filepath.Join(homeDir, codexHome[2:])
		}
	}
	raw, err := os.ReadFile(filepath.Join(codexHome, "auth.json"))
	if err != nil {
		return "", "", "", ""
	}
	var doc struct {
		AuthMode string `json:"auth_mode"`
		Tokens   struct {
			IDToken   string `json:"id_token"`
			AccountID string `json:"account_id"`
		} `json:"tokens"`
	}
	if json.Unmarshal(raw, &doc) != nil {
		return "", "", "", ""
	}
	authMode = strings.TrimSpace(doc.AuthMode)
	accountID = strings.TrimSpace(doc.Tokens.AccountID)
	parts := strings.Split(doc.Tokens.IDToken, ".")
	if len(parts) < 2 {
		return "", accountID, "", authMode
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return "", accountID, "", authMode
	}
	var claims struct {
		Email string         `json:"email"`
		Auth  map[string]any `json:"https://api.openai.com/auth"`
	}
	if json.Unmarshal(payload, &claims) == nil {
		email = strings.TrimSpace(claims.Email)
		if id, ok := claims.Auth["chatgpt_account_id"].(string); ok && strings.TrimSpace(id) != "" {
			accountID = strings.TrimSpace(id)
		}
		if p, ok := claims.Auth["chatgpt_plan_type"].(string); ok {
			plan = strings.TrimSpace(p)
		}
	}
	return email, accountID, plan, authMode
}

func (s *Service) readCodexAuthIdentity() (email, accountID, plan, authMode string) {
	codexHome := s.getenv("CODEX_HOME")
	if codexHome == "" {
		if s.homeDir == "" {
			return "", "", "", ""
		}
		codexHome = filepath.Join(s.homeDir, ".codex")
	} else {
		codexHome = s.expandPath(codexHome)
	}
	return ReadCodexAuthIdentity(codexHome)
}

type codexRolloutRateWindow struct {
	UsedPercent   float64 `json:"used_percent"`
	WindowMinutes int64   `json:"window_minutes"`
	ResetsAt      int64   `json:"resets_at"`
}

type codexRolloutRateLimits struct {
	LimitID         string                  `json:"limit_id"`
	PlanType        string                  `json:"plan_type"`
	Primary         *codexRolloutRateWindow `json:"primary"`
	Secondary       *codexRolloutRateWindow `json:"secondary"`
	Credits         *codexRolloutCredits    `json:"credits"`
	IndividualLimit *struct {
		RemainingPercent float64 `json:"remaining_percent"`
		ResetsAt         int64   `json:"resets_at"`
	} `json:"individual_limit"`
}

type codexRolloutCredits struct {
	HasCredits bool   `json:"has_credits"`
	Unlimited  bool   `json:"unlimited"`
	Balance    string `json:"balance"`
}

func (s *Service) readFallbackCodexRolloutLimits() []ProviderAccountLimits {
	codexHome := s.getenv("CODEX_HOME")
	if codexHome == "" {
		if s.homeDir == "" {
			return nil
		}
		codexHome = filepath.Join(s.homeDir, ".codex")
	} else {
		codexHome = s.expandPath(codexHome)
	}
	sessRoot := filepath.Join(codexHome, "sessions")
	type fileInfoEntry struct {
		path  string
		mtime time.Time
	}
	var files []fileInfoEntry
	_ = filepath.WalkDir(sessRoot, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if !strings.HasSuffix(strings.ToLower(d.Name()), ".jsonl") {
			return nil
		}
		if fi, fErr := d.Info(); fErr == nil {
			files = append(files, fileInfoEntry{path: path, mtime: fi.ModTime()})
		}
		return nil
	})
	if len(files) == 0 {
		return nil
	}
	sort.Slice(files, func(i, j int) bool {
		return files[i].mtime.After(files[j].mtime)
	})
	if len(files) > 10 {
		files = files[:10]
	}

	for _, fi := range files {
		f, err := os.Open(fi.path)
		if err != nil {
			continue
		}
		st, sErr := f.Stat()
		if sErr != nil {
			_ = f.Close()
			continue
		}
		offset := max(int64(0), st.Size()-codexRolloutTailReadBytes)
		if offset > 0 {
			_, _ = f.Seek(offset, io.SeekStart)
		}
		tail, rErr := io.ReadAll(io.LimitReader(f, codexRolloutTailReadBytes+1024))
		_ = f.Close()
		if rErr != nil || len(tail) == 0 {
			continue
		}
		lines := bytes.Split(tail, []byte{'\n'})
		for i := len(lines) - 1; i >= 0; i-- {
			line := bytes.TrimSpace(lines[i])
			if len(line) == 0 || !bytes.Contains(line, []byte(`"rate_limits"`)) {
				continue
			}
			var row struct {
				Payload struct {
					Type       string                  `json:"type"`
					RateLimits *codexRolloutRateLimits `json:"rate_limits"`
				} `json:"payload"`
			}
			if json.Unmarshal(line, &row) != nil || row.Payload.Type != "token_count" || row.Payload.RateLimits == nil {
				continue
			}
			rl := row.Payload.RateLimits
			if rl.LimitID != "" && rl.LimitID != "codex" {
				continue
			}
			var windows []LimitWindow
			addWin := func(id string, w *codexRolloutRateWindow, defMins int64) {
				if w == nil {
					return
				}
				mins := w.WindowMinutes
				if mins <= 0 {
					mins = defMins
				}
				kind := LimitWindowSession
				label := "Session"
				if mins >= 30*24*60 {
					kind = LimitWindowMonthly
					label = "Monthly"
				} else if mins >= 7*24*60 {
					kind = LimitWindowWeekly
					label = "Weekly"
				}
				var resetsAt string
				if w.ResetsAt > 0 {
					resetsAt = time.Unix(w.ResetsAt, 0).UTC().Format(time.RFC3339)
				}
				windows = append(windows, LimitWindow{
					ID:                 id,
					Kind:               kind,
					Label:              label,
					UsedPercent:        ClampPercent(w.UsedPercent),
					WindowDurationMins: mins,
					ResetsAt:           resetsAt,
				})
			}
			addWin("primary", rl.Primary, 300)
			addWin("secondary", rl.Secondary, 10080)
			if rl.IndividualLimit != nil {
				var resetsAt string
				if rl.IndividualLimit.ResetsAt > 0 {
					resetsAt = time.Unix(rl.IndividualLimit.ResetsAt, 0).UTC().Format(time.RFC3339)
				}
				windows = append(windows, LimitWindow{
					ID:          "individual",
					Kind:        LimitWindowMonthly,
					Label:       "Monthly credit limit",
					UsedPercent: ClampPercent(100.0 - rl.IndividualLimit.RemainingPercent),
					ResetsAt:    resetsAt,
				})
			}
			if len(windows) == 0 {
				continue
			}

			email, accountID, authPlan, authMode := s.readCodexAuthIdentity()
			plan := strings.TrimSpace(rl.PlanType)
			if plan == "" {
				plan = authPlan
			}
			key := email
			if key == "" {
				key = accountID
			}
			if key == "" {
				key = "codex-default"
			}
			var credits *AccountCredits
			if rl.Credits != nil {
				credits = &AccountCredits{
					HasCredits: rl.Credits.HasCredits,
					Unlimited:  rl.Credits.Unlimited,
					Balance:    NormalizeCreditsBalance(rl.Credits.Balance),
				}
			}
			return []ProviderAccountLimits{{
				Driver:      ProviderCodex,
				AccountKey:  key,
				Email:       email,
				WorkspaceID: accountID,
				AuthMode:    authMode,
				PlanType:    plan,
				CheckedAt:   s.now().UTC().Format(time.RFC3339),
				Windows:     windows,
				Credits:     credits,
			}}
		}
	}
	return nil
}
