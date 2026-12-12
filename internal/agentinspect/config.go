//go:build !ios && !android

package agentinspect

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"kong/internal/kongdb"
	"kong/internal/redact"
	"kong/internal/workshopslot"
)

type configSnapshot struct {
	V           int             `json:"v"`
	GeneratedAt string          `json:"generated_at"`
	Compact     map[string]any  `json:"compact"`
	Settings    []configSetting `json:"settings"`
}

type configSetting struct {
	Key           string   `json:"key"`
	Category      string   `json:"category"`
	Title         string   `json:"title"`
	Summary       string   `json:"summary"`
	Type          string   `json:"type"`
	Default       string   `json:"default,omitempty"`
	Min           *float64 `json:"min,omitempty"`
	Max           *float64 `json:"max,omitempty"`
	Options       []string `json:"options,omitempty"`
	Affects       []string `json:"affects,omitempty"`
	DependsOn     []string `json:"dependsOn,omitempty"`
	ConflictsWith []string `json:"conflictsWith,omitempty"`
	Scope         string   `json:"scope,omitempty"`
	Apply         string   `json:"apply"`
	Risk          string   `json:"risk"`
	Reversible    bool     `json:"reversible"`
	Keywords      []string `json:"keywords,omitempty"`
}

func runConfig(args []string) error {
	fs := flag.NewFlagSet("inspect config", flag.ContinueOnError)
	stateDir := fs.String("state-dir", "", "Kong state directory")
	key := fs.String("key", "", "describe one setting key and read its current value")
	category := fs.String("category", "", "list settings in one category")
	search := fs.String("search", "", "search setting keys, titles, summaries, and keywords")
	limit := fs.Int("limit", 20, "maximum entries for search or category")
	if err := fs.Parse(args); err != nil {
		return ErrUsage
	}
	cfg, err := resolveStateDir(*stateDir)
	if err != nil {
		return err
	}
	snapshot, snapshotErr := loadConfigSnapshot(cfg.StateDir)
	values, valuesErr := loadPreferenceValues(cfg.StateDir)

	if *key != "" {
		keyName := ptrTrim(key)
		setting, ok := findConfigSetting(snapshot, keyName)
		out := map[string]any{"key": keyName}
		if ok {
			out["setting"] = setting
		} else {
			out["setting_available"] = false
		}
		if valuesErr == nil {
			if value, exists := values[keyName]; exists {
				out["value"] = redactValue(value)
			} else {
				out["value_available"] = false
			}
		}
		if snapshotErr != nil {
			out["metadata_error"] = redact.Line(snapshotErr.Error())
		}
		return writeJSON(out)
	}

	if *category != "" {
		cat := strings.TrimSpace(*category)
		max := clampLimit(*limit)
		if max > 50 {
			max = 50
		}
		entries := make([]configSetting, 0, max)
		total := 0
		for _, setting := range snapshot.Settings {
			if setting.Category != cat {
				continue
			}
			total++
			if len(entries) < max {
				entries = append(entries, setting)
			}
		}
		return writeJSON(map[string]any{
			"category":  cat,
			"count":     len(entries),
			"total":     total,
			"limit":     max,
			"settings":  entries,
			"available": snapshotErr == nil,
		})
	}

	if *search != "" {
		query := strings.ToLower(strings.TrimSpace(*search))
		max := clampLimit(*limit)
		if max > 50 {
			max = 50
		}
		results := make([]configSetting, 0, max)
		for _, setting := range snapshot.Settings {
			haystack := strings.ToLower(strings.Join([]string{
				setting.Key, setting.Title, setting.Summary, strings.Join(setting.Keywords, " "),
			}, " "))
			if strings.Contains(haystack, query) {
				results = append(results, setting)
				if len(results) >= max {
					break
				}
			}
		}
		return writeJSON(map[string]any{
			"query":     query,
			"count":     len(results),
			"limit":     max,
			"results":   results,
			"available": snapshotErr == nil,
		})
	}

	out := map[string]any{
		"v":     1,
		"index": snapshot.Compact,
		"tools": []string{"config --key KEY", "config --search QUERY", "config --category NAME"},
		"note":  "Metadata is lazy. Query one key, category, or search term instead of loading everything.",
	}
	if snapshotErr != nil {
		out["available"] = false
		out["reason"] = redact.Line(snapshotErr.Error())
	} else {
		out["available"] = true
		out["generated_at"] = snapshot.GeneratedAt
	}
	return writeJSON(out)
}

func ptrTrim(value *string) string {
	if value == nil {
		return ""
	}
	return strings.TrimSpace(*value)
}

func loadConfigSnapshot(stateDir string) (configSnapshot, error) {
	var snapshot configSnapshot
	path := filepath.Join(workshopslot.RootDir(stateDir), "config-meta.json")
	if err := readJSONBounded(path, maxConfigBytes, &snapshot); err != nil {
		if os.IsNotExist(err) {
			return snapshot, fmt.Errorf("metadata snapshot not written yet; launch Kong once so it can publish it")
		}
		return snapshot, err
	}
	return snapshot, nil
}

func findConfigSetting(snapshot configSnapshot, key string) (configSetting, bool) {
	for _, setting := range snapshot.Settings {
		if setting.Key == key {
			return setting, true
		}
	}
	return configSetting{}, false
}

func loadPreferenceValues(stateDir string) (map[string]any, error) {
	db, exists, err := kongdb.OpenExistingStateDir(stateDir)
	if err != nil {
		return nil, err
	}
	if !exists {
		return nil, os.ErrNotExist
	}
	defer func() { _ = db.Close() }()

	out := make(map[string]any)
	loadedAny := false
	for _, cfgKey := range []string{"node_config", "mesh_profile"} {
		var raw map[string]any
		if _, ok, gErr := db.GetConfigJSON(cfgKey, &raw); gErr == nil && ok {
			flattenPreferenceValues("", raw, out)
			loadedAny = true
		}
	}
	if !loadedAny {
		return nil, os.ErrNotExist
	}
	return out, nil
}

func flattenPreferenceValues(prefix string, value any, out map[string]any) {
	switch typed := value.(type) {
	case map[string]any:
		for key, item := range typed {
			next := key
			if prefix != "" {
				next = prefix + "." + key
			}
			flattenPreferenceValues(next, item, out)
		}
	default:
		if prefix != "" {
			out[prefix] = value
		}
	}
}
