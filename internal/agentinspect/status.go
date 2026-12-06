//go:build !ios && !android

package agentinspect

import (
	"context"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"time"

	"kong/internal/creation"
	"kong/internal/daemonctl"
	"kong/internal/kongdb"
	"kong/internal/kongproto"
	"kong/internal/redact"
	"kong/internal/workshopslot"
)

// redactValue walks JSON-shaped values and redacts strings. Structs are
// round-tripped through JSON first so toolchain or status structs cannot leak
// absolute home paths into agent output.
func redactValue(v any) any {
	switch value := v.(type) {
	case string:
		return redact.Line(value)
	case []any:
		out := make([]any, len(value))
		for i, item := range value {
			out[i] = redactValue(item)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(value))
		for key, item := range value {
			out[key] = redactValue(item)
		}
		return out
	case nil, bool, float64, float32, int, int64, int32, uint, uint64, uint32:
		return v
	default:
		raw, err := json.Marshal(value)
		if err != nil {
			return v
		}
		var generic any
		if json.Unmarshal(raw, &generic) != nil {
			return v
		}
		return redactValue(generic)
	}
}

func runStatus(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("inspect status", flag.ContinueOnError)
	stateDir := fs.String("state-dir", "", "Kong state directory")
	if err := fs.Parse(args); err != nil {
		return ErrUsage
	}
	cfg, err := resolveStateDir(*stateDir)
	if err != nil {
		return err
	}

	probeCtx, cancel := context.WithTimeout(ctx, 900*time.Millisecond)
	serverStatus, probeErr := daemonctl.ProbeStatus(probeCtx, cfg.SocketPath)
	cancel()

	active, _ := workshopslot.ReadActiveSlotState(cfg.StateDir)
	tc := creation.ResolveToolchain(cfg.StateDir)
	features, _ := workshopslot.ListFeatures(cfg.StateDir)
	versions, versionIdx, _ := workshopslot.ListSavedVersions(cfg.StateDir, "", "")
	baseline, _ := workshopslot.LoadActiveBaseline(cfg.StateDir)

	root := creationRoot(cfg.StateDir)
	repoDir := workshopslot.RepoDir(cfg.StateDir)
	_, repoErr := os.Stat(filepath.Join(repoDir, "go.mod"))

	bundleInfo := map[string]any{}
	_ = readJSONBounded(filepath.Join(root, "bundle_info.json"), 128<<10, &bundleInfo)

	featureSummary := make([]map[string]any, 0, len(features))
	for _, fp := range features {
		featureSummary = append(featureSummary, map[string]any{
			"id":      fp.ID,
			"title":   redact.Line(fp.Title),
			"enabled": fp.Enabled,
			"status":  fp.Status,
		})
	}
	versionSummary := make([]map[string]any, 0, len(versions))
	for _, v := range versions {
		versionSummary = append(versionSummary, map[string]any{
			"id":              v.ID,
			"name":            redact.Line(v.Name),
			"needs_rebuild":   v.NeedsRebuild,
			"created_at":      v.CreatedAt,
			"artifact_cached": v.ArtifactCached,
		})
	}

	serverSummary := map[string]any{"running": false, "socket": redact.Line(cfg.SocketPath)}
	if probeErr != nil {
		serverSummary["error"] = redact.Line(probeErr.Error())
	} else {
		serverSummary = map[string]any{
			"running":      serverStatus.Running,
			"version":      serverStatus.Version,
			"pid":          serverStatus.PID,
			"endpoint":     redact.Line(serverStatus.Endpoint),
			"uptime_sec":   serverStatus.UptimeSec,
			"client_count": serverStatus.ClientCount,
		}
	}

	creationSummary := map[string]any{
		"root_dir":         redact.Line(root),
		"repo_dir":         redact.Line(repoDir),
		"repo_ready":       repoErr == nil,
		"active_slot":      active.ActiveSlot,
		"active_build_id":  active.BuildID,
		"active_version":   active.VersionID,
		"upgraded_from":    active.UpgradedFromSlot,
		"fallback_reason":  active.Reason,
		"baseline_version": baselineVersion(baseline),
		"toolchain":        redactValue(tc),
		"feature_count":    len(features),
		"features":         featureSummary,
		"version_count":    len(versions),
		"working_version":  versionIdx.WorkingVersionID,
		"versions":         versionSummary,
		"bundle_info":      redactValue(bundleInfo),
	}
	if receipt, receiptErr := workshopslot.PendingReceipt(cfg.StateDir); receiptErr == nil && receipt != nil {
		steps := make([]map[string]any, 0, len(receipt.Steps))
		for _, step := range receipt.Steps {
			steps = append(steps, map[string]any{
				"name":    step.Name,
				"passed":  step.Passed,
				"summary": redact.Line(step.Summary),
			})
		}
		creationSummary["pending_build"] = map[string]any{
			"build_id":       receipt.BuildID,
			"base_version":   receipt.BaseVersion,
			"built_at":       receipt.BuiltAt,
			"server_changed": receipt.ServerChanged,
			"changed_files":  len(receipt.ChangedFiles),
			"steps":          steps,
		}
	}

	agyAuthSummary := map[string]any{"method": "oauth-personal", "has_api_key": false}
	var agyAuthDisk struct {
		Method            string `json:"method"`
		APIKey            string `json:"api_key"`
		GCPProject        string `json:"gcp_project"`
		GCPLocation       string `json:"gcp_location"`
		ExplicitLoggedOut bool   `json:"explicit_logged_out"`
	}
	if db, exists, dbErr := kongdb.OpenExistingStateDir(cfg.StateDir); dbErr == nil && exists {
		if _, ok, cErr := db.GetConfigJSON("antigravity_auth_config", &agyAuthDisk); cErr == nil && ok {
			if strings.TrimSpace(agyAuthDisk.Method) != "" {
				agyAuthSummary["method"] = agyAuthDisk.Method
			}
			agyAuthSummary["has_api_key"] = strings.TrimSpace(agyAuthDisk.APIKey) != ""
			if agyAuthDisk.GCPProject != "" {
				agyAuthSummary["gcp_project"] = redact.Line(agyAuthDisk.GCPProject)
			}
			if agyAuthDisk.GCPLocation != "" {
				agyAuthSummary["gcp_location"] = redact.Line(agyAuthDisk.GCPLocation)
			}
			agyAuthSummary["explicit_logged_out"] = agyAuthDisk.ExplicitLoggedOut
		}
		_ = db.Close()
	}
	_, agyTokenErr := os.Stat(filepath.Join(cfg.StateDir, "providers", "antigravity", "default", "antigravity-acp", "acp_token.json"))
	agyAuthSummary["has_oauth_token"] = agyTokenErr == nil

	recentErrors := recentLogErrors(cfg.StateDir, 5)
	out := map[string]any{
		"v":            1,
		"generated_at": time.Now().UTC().Format(time.RFC3339),
		"app_version":  kongproto.Version,
		"state_dir":    redact.Line(cfg.StateDir),
		"server":       serverSummary,
		"antigravity":  agyAuthSummary,
		"creation":     creationSummary,
		"paths": map[string]any{
			"client_log":  redact.Line(filepath.Join(cfg.StateDir, "diagnostics", "client.log")),
			"build_logs":  redact.Line(filepath.Join(cfg.StateDir, "diagnostics", "builds")),
			"server_logs": redact.Line(filepath.Join(cfg.StateDir, "servers")),
			"database":    redact.Line(filepath.Join(cfg.StateDir, kongdb.FileName)),
		},
		"recent_errors": recentErrors,
	}
	return writeJSON(out)
}

func baselineVersion(base *kongproto.Baseline) string {
	if base == nil {
		return ""
	}
	return base.Version
}

func recentLogErrors(stateDir string, limit int) []map[string]any {
	if limit <= 0 {
		return nil
	}
	var out []map[string]any
	for _, source := range []string{"client", "server", "build"} {
		lines := tailSource(stateDir, source, 400)
		for i := len(lines) - 1; i >= 0 && len(out) < limit; i-- {
			entry, ok := errorLogEntry(source, lines[i])
			if !ok {
				continue
			}
			out = append(out, entry)
		}
		if len(out) >= limit {
			break
		}
	}
	if out == nil {
		return []map[string]any{}
	}
	return out
}

func errorLogEntry(source, line string) (map[string]any, bool) {
	var parsed map[string]any
	if json.Unmarshal([]byte(line), &parsed) == nil {
		message, hasError := parsed["error"].(string)
		level, _ := parsed["level"].(string)
		if !hasError || strings.TrimSpace(message) == "" {
			if !strings.EqualFold(strings.TrimSpace(level), "error") {
				return nil, false
			}
			message, _ = parsed["event"].(string)
		}
		return map[string]any{
			"source": source,
			"ts":     parsed["ts"],
			"event":  parsed["event"],
			"error":  redact.Line(message),
		}, true
	}
	lower := strings.ToLower(line)
	if !strings.Contains(lower, "panic:") &&
		!strings.Contains(lower, "fatal error:") &&
		!strings.Contains(lower, "error:") &&
		!strings.Contains(lower, "failed to") {
		return nil, false
	}
	return map[string]any{"source": source, "line": redact.Line(line)}, true
}
