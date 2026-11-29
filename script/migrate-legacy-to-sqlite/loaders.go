//go:build !ios && !android

package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"kong/internal/agentsvc"
	"kong/internal/kongdb"
	"kong/internal/kongrpc"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

func loadLegacyPeerNodes(stateDir string, nowMs int64) ([]kongdb.PeerNodeRow, string, []string, error) {
	hostsPath := filepath.Join(stateDir, "hosts.json")
	raw, err := os.ReadFile(hostsPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, "", nil, nil
		}
		return nil, "", nil, err
	}
	var doc struct {
		Version int                  `json:"version"`
		Records []kongrpc.HostRecord `json:"records"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, "", nil, fmt.Errorf("parse %s: %w", hostsPath, err)
	}
	rows := make([]kongdb.PeerNodeRow, 0, len(doc.Records))
	for _, r := range doc.Records {
		if strings.TrimSpace(r.ID) == "" {
			continue
		}
		src := peerSourceForRecord(r)
		publicCopy := r
		publicCopy.Token = ""
		publicCopy.RelayURL = ""
		if src != "ssh" {
			nc := kongrpc.NodeCardFromHostRecord(r)
			publicCopy.Card = &nc
		}
		cardBytes, mErr := json.Marshal(publicCopy)
		if mErr != nil {
			return nil, "", nil, mErr
		}
		updMs := nowMs
		if ts, pErr := time.Parse(time.RFC3339, r.UpdatedAt); pErr == nil {
			updMs = ts.UnixMilli()
		}
		rows = append(rows, kongdb.PeerNodeRow{
			ID:           r.ID,
			HostID:       r.HostID,
			Label:        r.Label,
			Source:       src,
			NodeCardJSON: string(cardBytes),
			SSHEndpoint:  sshEndpointFromRecord(r),
			SSHAgent:     r.SSHAgent,
			AccessToken:  r.Token,
			RelaySecret:  r.RelayURL,
			Disabled:     r.Disabled,
			AuthFailed:   r.AuthFailed,
			AuthError:    r.AuthError,
			CreatedAtMs:  updMs,
			UpdatedAtMs:  updMs,
		})
	}
	return rows, hostsPath, nil, nil
}

func loadLegacyPairedDevices(serverDir string, preservedICloud []kongdb.PairedDeviceRow, nowMs int64) ([]kongdb.PairedDeviceRow, string, []string, error) {
	byID := make(map[string]kongdb.PairedDeviceRow)
	byHash := make(map[string]bool)
	for _, r := range preservedICloud {
		byID[r.ID] = r
		byHash[r.TokenSHA256] = true
	}
	if serverDir == "" {
		out := make([]kongdb.PairedDeviceRow, 0, len(byID))
		for _, r := range byID {
			out = append(out, r)
		}
		return out, "", nil, nil
	}
	pPath := filepath.Join(serverDir, "paired-clients.json")
	raw, err := os.ReadFile(pPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			out := make([]kongdb.PairedDeviceRow, 0, len(byID))
			for _, r := range byID {
				out = append(out, r)
			}
			return out, "", nil, nil
		}
		return nil, "", nil, err
	}
	var legacy map[string]struct {
		ID                 string    `json:"id"`
		Label              string    `json:"label"`
		CreatedAt          time.Time `json:"created_at"`
		LastSeenAt         time.Time `json:"last_seen_at"`
		ICloudPeerID       string    `json:"icloud_peer_id"`
		DesktopDeviceID    string    `json:"desktop_device_id"`
		HostScreenView     bool      `json:"host_screen_view"`
		HostDesktopControl bool      `json:"host_desktop_control"`
		AuthzVersion       int       `json:"authz_version"`
	}
	if err := json.Unmarshal(raw, &legacy); err != nil {
		return nil, "", nil, fmt.Errorf("parse %s: %w", pPath, err)
	}
	for hash, c := range legacy {
		hash = strings.TrimSpace(hash)
		if hash == "" || strings.TrimSpace(c.ID) == "" || byHash[hash] {
			continue
		}
		kind := "paired"
		deviceID := c.DesktopDeviceID
		if strings.TrimSpace(c.ICloudPeerID) != "" {
			kind = "icloud"
			deviceID = c.ICloudPeerID
		}
		createdMs := nowMs
		if !c.CreatedAt.IsZero() {
			createdMs = c.CreatedAt.UnixMilli()
		}
		var lastSeenMs int64
		if !c.LastSeenAt.IsZero() {
			lastSeenMs = c.LastSeenAt.UnixMilli()
		}
		authz := c.AuthzVersion
		if authz <= 0 {
			authz = 1
		}
		byID[c.ID] = kongdb.PairedDeviceRow{
			ID:             c.ID,
			TokenSHA256:    hash,
			Kind:           kind,
			DeviceID:       deviceID,
			Label:          c.Label,
			ScreenView:     c.HostScreenView,
			DesktopControl: c.HostDesktopControl,
			AuthzVersion:   authz,
			CreatedAtMs:    createdMs,
			LastSeenAtMs:   lastSeenMs,
		}
		byHash[hash] = true
	}
	out := make([]kongdb.PairedDeviceRow, 0, len(byID))
	for _, r := range byID {
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAtMs != out[j].CreatedAtMs {
			return out[i].CreatedAtMs < out[j].CreatedAtMs
		}
		return out[i].ID < out[j].ID
	})
	return out, pPath, nil, nil
}

func loadLegacyAgentStore(stateDir string, nowMs int64) (kongdb.AgentStoreState, string, []string, error) {
	storePath := filepath.Join(stateDir, "agent_store.json")
	raw, err := os.ReadFile(storePath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return kongdb.AgentStoreState{}, "", nil, nil
		}
		return kongdb.AgentStoreState{}, "", nil, err
	}
	var doc struct {
		SchemaVersion        int                         `json:"schema_version"`
		Revision             uint64                      `json:"revision"`
		Projects             []agentsvc.Project          `json:"projects"`
		Sessions             []agentsvc.Session          `json:"sessions"`
		Profiles             []agentsvc.ExecutionProfile `json:"profiles"`
		DismissedWarnings    []string                    `json:"dismissed_warnings"`
		BackgroundSessionIDs []string                    `json:"background_session_ids"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return kongdb.AgentStoreState{}, "", nil, fmt.Errorf("parse %s: %w", storePath, err)
	}

	bgSet := make(map[string]bool, len(doc.BackgroundSessionIDs))
	for _, id := range doc.BackgroundSessionIDs {
		bgSet[id] = true
	}

	projRows := make([]kongdb.ProjectRow, 0, len(doc.Projects))
	for i, p := range doc.Projects {
		if strings.TrimSpace(p.ID) == "" {
			continue
		}
		b, mErr := json.Marshal(p)
		if mErr != nil {
			return kongdb.AgentStoreState{}, "", nil, mErr
		}
		upd := p.UpdatedAt
		if upd <= 0 {
			upd = nowMs
		}
		projRows = append(projRows, kongdb.ProjectRow{
			ID:          p.ID,
			Name:        p.Name,
			RootPath:    p.RootPath,
			SortOrder:   i,
			Archived:    p.ArchivedAt != nil,
			DataJSON:    string(b),
			UpdatedAtMs: upd,
		})
	}

	sessRows := make([]kongdb.SessionRow, 0, len(doc.Sessions))
	for i, s := range doc.Sessions {
		if strings.TrimSpace(s.ID) == "" {
			continue
		}
		b, mErr := json.Marshal(s)
		if mErr != nil {
			return kongdb.AgentStoreState{}, "", nil, mErr
		}
		upd := s.UpdatedAt
		if upd <= 0 {
			upd = nowMs
		}
		sessRows = append(sessRows, kongdb.SessionRow{
			ID:          s.ID,
			ProjectID:   s.ProjectID,
			Provider:    agentsvc.EngineForProfile(s.UserSelection),
			Status:      s.Status,
			Archived:    s.ArchivedAt != nil,
			Background:  bgSet[s.ID],
			SortOrder:   i,
			DataJSON:    string(b),
			UpdatedAtMs: upd,
		})
	}

	profRows := make([]kongdb.ExecutionProfileRow, 0, len(doc.Profiles))
	for _, ep := range doc.Profiles {
		if strings.TrimSpace(ep.ID) == "" {
			continue
		}
		b, mErr := json.Marshal(ep)
		if mErr != nil {
			return kongdb.AgentStoreState{}, "", nil, mErr
		}
		profRows = append(profRows, kongdb.ExecutionProfileRow{
			ID:          ep.ID,
			DataJSON:    string(b),
			UpdatedAtMs: nowMs,
		})
	}

	return kongdb.AgentStoreState{
		Meta: kongdb.AgentStoreMeta{
			Revision:             doc.Revision,
			DismissedWarnings:    doc.DismissedWarnings,
			BackgroundSessionIDs: doc.BackgroundSessionIDs,
		},
		Projects:    projRows,
		Sessions:    sessRows,
		Profiles:    profRows,
		UpdatedAtMs: nowMs,
	}, storePath, nil, nil
}

func loadLegacyScheduledTasks(stateDir string, nowMs int64) ([]kongdb.ScheduledTaskRow, string, string, error) {
	p := filepath.Join(stateDir, "scheduled_tasks.json")
	raw, err := os.ReadFile(p)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, "", "", nil
		}
		return nil, "", "", err
	}
	var doc struct {
		Tasks            []json.RawMessage `json:"tasks"`
		Deliveries       json.RawMessage   `json:"deliveries,omitempty"`
		ReplayKeys       json.RawMessage   `json:"replay_keys,omitempty"`
		Pending          json.RawMessage   `json:"pending,omitempty"`
		TurnAttributions json.RawMessage   `json:"turn_attributions,omitempty"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, "", "", fmt.Errorf("parse %s: %w", p, err)
	}
	rows := make([]kongdb.ScheduledTaskRow, 0, len(doc.Tasks))
	for _, item := range doc.Tasks {
		var hdr struct {
			Task struct {
				ID        string `json:"id"`
				ProjectID string `json:"project_id"`
				Enabled   bool   `json:"enabled"`
				UpdatedAt string `json:"updated_at"`
			} `json:"task"`
		}
		if json.Unmarshal(item, &hdr) != nil || strings.TrimSpace(hdr.Task.ID) == "" {
			continue
		}
		updMs := nowMs
		if ts, pErr := time.Parse(time.RFC3339Nano, hdr.Task.UpdatedAt); pErr == nil {
			updMs = ts.UnixMilli()
		} else if ts, pErr := time.Parse(time.RFC3339, hdr.Task.UpdatedAt); pErr == nil {
			updMs = ts.UnixMilli()
		}
		rows = append(rows, kongdb.ScheduledTaskRow{
			ID:          hdr.Task.ID,
			ProjectID:   hdr.Task.ProjectID,
			Enabled:     hdr.Task.Enabled,
			DataJSON:    string(item),
			UpdatedAtMs: updMs,
		})
	}
	metaObj := map[string]json.RawMessage{}
	if len(doc.Deliveries) > 0 && string(doc.Deliveries) != "null" {
		metaObj["deliveries"] = doc.Deliveries
	}
	if len(doc.ReplayKeys) > 0 && string(doc.ReplayKeys) != "null" {
		metaObj["replay_keys"] = doc.ReplayKeys
	}
	if len(doc.Pending) > 0 && string(doc.Pending) != "null" {
		metaObj["pending"] = doc.Pending
	}
	if len(doc.TurnAttributions) > 0 && string(doc.TurnAttributions) != "null" {
		metaObj["turn_attributions"] = doc.TurnAttributions
	}
	metaJSON := ""
	if len(metaObj) > 0 {
		if b, mErr := json.Marshal(metaObj); mErr == nil {
			metaJSON = string(b)
		}
	}
	return rows, metaJSON, p, nil
}

func loadLegacyWorktreeLeases(stateDir string, nowMs int64) ([]kongdb.WorktreeLeaseRow, string, error) {
	p := filepath.Join(stateDir, "worktrees", "leases.json")
	raw, err := os.ReadFile(p)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, "", nil
		}
		return nil, "", err
	}
	var doc struct {
		Leases []agentsvc.WorktreeLease `json:"leases"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, "", fmt.Errorf("parse %s: %w", p, err)
	}
	rows := make([]kongdb.WorktreeLeaseRow, 0, len(doc.Leases))
	for _, lease := range doc.Leases {
		if strings.TrimSpace(lease.ID) == "" {
			continue
		}
		b, mErr := json.Marshal(lease)
		if mErr != nil {
			return nil, "", mErr
		}
		upd := lease.CreatedAt
		if upd <= 0 {
			upd = nowMs
		}
		rows = append(rows, kongdb.WorktreeLeaseRow{
			ID:          lease.ID,
			ProjectID:   lease.ProjectID,
			SessionID:   lease.SessionID,
			DataJSON:    string(b),
			UpdatedAtMs: upd,
		})
	}
	return rows, p, nil
}

func loadLegacyDrafts(stateDir string, nowMs int64) ([]kongdb.DraftRow, string, error) {
	for _, name := range []string{"drafts.json", "agent_drafts.json"} {
		p := filepath.Join(stateDir, name)
		raw, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		var doc struct {
			Entries map[string]json.RawMessage `json:"entries"`
			Drafts  map[string]json.RawMessage `json:"drafts"`
		}
		if json.Unmarshal(raw, &doc) != nil {
			continue
		}
		src := doc.Entries
		if len(src) == 0 {
			src = doc.Drafts
		}
		if len(src) == 0 {
			return nil, p, nil
		}
		rows := make([]kongdb.DraftRow, 0, len(src))
		for k, val := range src {
			var meta struct {
				SessionID string `json:"session_id"`
				ProjectID string `json:"project_id"`
				UpdatedAt int64  `json:"updated_at"`
			}
			_ = json.Unmarshal(val, &meta)
			upd := meta.UpdatedAt
			if upd <= 0 {
				upd = nowMs
			}
			rows = append(rows, kongdb.DraftRow{
				Key:         k,
				SessionID:   meta.SessionID,
				ProjectID:   meta.ProjectID,
				DataJSON:    string(val),
				UpdatedAtMs: upd,
			})
		}
		return rows, p, nil
	}
	return nil, "", nil
}

func loadLegacyLiveActivity(stateDir, serverDir string, nowMs int64) ([]kongdb.LiveActivityDeviceRow, string, error) {
	candidates := []string{}
	if serverDir != "" {
		candidates = append(candidates,
			filepath.Join(serverDir, "liveactivity-devices.json"),
			filepath.Join(serverDir, "liveactivity_devices.json"),
		)
	}
	candidates = append(candidates,
		filepath.Join(stateDir, "liveactivity-devices.json"),
		filepath.Join(stateDir, "liveactivity_devices.json"),
	)
	for _, p := range candidates {
		raw, err := os.ReadFile(p)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return nil, "", err
		}
		var wrapped struct {
			Devices []json.RawMessage `json:"devices"`
		}
		if json.Unmarshal(raw, &wrapped) == nil && len(wrapped.Devices) > 0 {
			rows := make([]kongdb.LiveActivityDeviceRow, 0, len(wrapped.Devices))
			for _, item := range wrapped.Devices {
				var meta struct {
					DeviceID string `json:"device_id"`
				}
				if json.Unmarshal(item, &meta) != nil || strings.TrimSpace(meta.DeviceID) == "" {
					continue
				}
				rows = append(rows, kongdb.LiveActivityDeviceRow{
					DeviceID:    strings.TrimSpace(meta.DeviceID),
					DataJSON:    string(item),
					UpdatedAtMs: nowMs,
				})
			}
			return rows, p, nil
		}
		var devices map[string]json.RawMessage
		if json.Unmarshal(raw, &devices) == nil {
			rows := make([]kongdb.LiveActivityDeviceRow, 0, len(devices))
			for id, val := range devices {
				if strings.TrimSpace(id) == "" || id == "devices" {
					continue
				}
				rows = append(rows, kongdb.LiveActivityDeviceRow{
					DeviceID:    strings.TrimSpace(id),
					DataJSON:    string(val),
					UpdatedAtMs: nowMs,
				})
			}
			return rows, p, nil
		}
		return nil, p, nil
	}
	return nil, "", nil
}

func loadLegacyTurnOverlays(stateDir string, nowMs int64) ([]kongdb.TurnOverlayRow, []string, []string) {
	dir := filepath.Join(stateDir, "extensions-data", "overlays")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, nil, nil
	}
	var rows []kongdb.TurnOverlayRow
	var files []string
	var warnings []string
	for _, ent := range entries {
		if ent.IsDir() || !strings.HasSuffix(ent.Name(), ".json") {
			continue
		}
		full := filepath.Join(dir, ent.Name())
		raw, rErr := os.ReadFile(full)
		if rErr != nil || len(raw) == 0 || !json.Valid(raw) {
			warnings = append(warnings, fmt.Sprintf("skipped invalid overlay JSON %s", full))
			continue
		}
		scopeID := strings.TrimSuffix(ent.Name(), ".json")
		updMs := nowMs
		if info, iErr := ent.Info(); iErr == nil {
			updMs = info.ModTime().UnixMilli()
		}
		rows = append(rows, kongdb.TurnOverlayRow{
			ScopeID:     scopeID,
			ItemID:      "__plugin_state__",
			DataJSON:    strings.TrimSpace(string(raw)),
			UpdatedAtMs: updMs,
		})
		files = append(files, full)
	}
	return rows, files, warnings
}

func loadLegacyConfigs(stateDir, serverDir, hostID string, nowMs int64) ([]kongdb.ConfigRow, []string, []string) {
	type cfgMapping struct {
		key  string
		path string
	}
	var mappings []cfgMapping
	if serverDir != "" {
		mappings = append(mappings,
			cfgMapping{"mesh_profile", filepath.Join(serverDir, "mesh_profile.json")},
			cfgMapping{"node_config", filepath.Join(serverDir, "node_config.json")},
			cfgMapping{"node_secrets", filepath.Join(serverDir, "node_secrets.json")},
			cfgMapping{"workspace_layout", filepath.Join(serverDir, "workspace_layout.json")},
			cfgMapping{"resource_protection", filepath.Join(serverDir, "resource_protection.json")},
			cfgMapping{"shared_state", filepath.Join(serverDir, "state.json")},
		)
	}
	mappings = append(mappings,
		cfgMapping{"remotehost", filepath.Join(stateDir, "remotehost.json")},
		cfgMapping{"worktree_settings", filepath.Join(stateDir, "worktree_settings.json")},
		cfgMapping{"agent_archive_policy", filepath.Join(stateDir, "agent_archive_policy.json")},
		cfgMapping{"agent_experimental", filepath.Join(stateDir, "agent_experimental.json")},
		cfgMapping{"antigravity_auth_config", filepath.Join(stateDir, "antigravity_auth_config.json")},
		cfgMapping{"antigravity_binary_config", filepath.Join(stateDir, "antigravity_binary_config.json")},
		cfgMapping{"antigravity_models_cache", filepath.Join(stateDir, "antigravity_models_cache.json")},
		cfgMapping{"claude_config", filepath.Join(stateDir, "claude-config.json")},
		cfgMapping{"claude_model_manifest", filepath.Join(stateDir, "model-manifest.json")},
		cfgMapping{"codex_binary_config", filepath.Join(stateDir, "codex_binary_config.json")},
		cfgMapping{"codex_models_cache", filepath.Join(stateDir, "codex_models_cache.json")},
		cfgMapping{"ext_models_cache", filepath.Join(stateDir, "ext_models_cache.json")},
		cfgMapping{"external_clis", filepath.Join(stateDir, "external-clis.json")},
	)

	var rows []kongdb.ConfigRow
	var files []string
	var warnings []string
	hasNodeConfig := false

	for _, m := range mappings {
		raw, err := os.ReadFile(m.path)
		if err != nil {
			continue
		}
		trimmed := strings.TrimSpace(string(raw))
		if trimmed == "" || !json.Valid([]byte(trimmed)) {
			warnings = append(warnings, fmt.Sprintf("skipped invalid JSON config %s", m.path))
			continue
		}
		if m.key == "node_config" {
			hasNodeConfig = true
		}
		var meta struct {
			Revision        int64  `json:"revision"`
			OriginHostID    string `json:"origin_host_id"`
			UpdatedAtUnixMs int64  `json:"updated_at_unix_ms"`
		}
		_ = json.Unmarshal([]byte(trimmed), &meta)
		rev := meta.Revision
		if rev <= 0 {
			rev = 1
		}
		upd := meta.UpdatedAtUnixMs
		if upd <= 0 {
			if info, iErr := os.Stat(m.path); iErr == nil {
				upd = info.ModTime().UnixMilli()
			} else {
				upd = nowMs
			}
		}
		origin := strings.TrimSpace(meta.OriginHostID)
		if origin == "" && (m.key == "node_config" || m.key == "shared_state") {
			origin = hostID
		}
		rows = append(rows, kongdb.ConfigRow{
			Key:          m.key,
			Revision:     rev,
			OriginHostID: origin,
			UpdatedAtMs:  upd,
			ValueJSON:    trimmed,
		})
		files = append(files, m.path)
	}
	if !hasNodeConfig && serverDir != "" {
		settingsPath := filepath.Join(serverDir, "settings.json")
		if raw, err := os.ReadFile(settingsPath); err == nil {
			var legacySettings kongrpc.ServerSettings
			if json.Unmarshal(raw, &legacySettings) == nil {
				nc := kongrpc.DefaultNodeConfig(legacySettings)
				if encoded, mErr := json.Marshal(nc); mErr == nil {
					rows = append(rows, kongdb.ConfigRow{
						Key:          "node_config",
						Revision:     1,
						OriginHostID: hostID,
						UpdatedAtMs:  nowMs,
						ValueJSON:    string(encoded),
					})
					files = append(files, settingsPath)
				}
			} else {
				warnings = append(warnings, fmt.Sprintf("skipped invalid legacy settings.json %s", settingsPath))
			}
		}
	}
	return rows, files, warnings
}
