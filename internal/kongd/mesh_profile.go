//go:build !ios && !android

package kongd

import (
	"bytes"
	"context"
	"encoding/json"
	"kong/internal/agentproto"
	"maps"
	"os"
	"strings"
	"time"

	"github.com/egoist/mygo/i18n"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/transport/meshconn"
)

const (
	meshProfileConfigKey     = "mesh_profile"
	devicePrefsLegacyKey     = "device_preferences_legacy"
	workspaceLayoutConfigKey = "workspace_layout"
	maxWorkspaceLayoutBytes  = 512 * 1024
)

// captureLegacyDevicePreferencesLocked preserves the raw MeshProfile document
// that predates per-device screen, notification, shortcut, update, terminal
// interaction, remote-desktop, and composer-last-project storage. Each client
// asks for it once through server.bootstrap, adopts the moved values into its
// own client-preferences.json, and never asks again.
func (s *Server) captureLegacyDevicePreferencesLocked() {
	if s.db == nil {
		return
	}
	var existing json.RawMessage
	if _, ok, err := s.db.GetConfigJSON(devicePrefsLegacyKey, &existing); err == nil && ok && len(existing) > 0 {
		return
	}
	var raw json.RawMessage
	if _, ok, err := s.db.GetConfigJSON(meshProfileConfigKey, &raw); err != nil || !ok || len(raw) == 0 {
		return
	}
	// sidebar_width left the MeshProfile schema with the per-device pivot, so
	// its presence identifies a profile written before the split.
	if bytes.Index(raw, []byte(`"sidebar_width"`)) < 0 {
		return
	}
	_ = s.db.PutConfigJSON(devicePrefsLegacyKey, 1, s.hostID, time.Now().UnixMilli(), raw)
}

// LegacyDevicePreferencesRaw returns the captured pre-migration MeshProfile
// snapshot for one-time per-device settings adoption.
func (s *Server) LegacyDevicePreferencesRaw() json.RawMessage {
	s.docs.configMu.Lock()
	defer s.docs.configMu.Unlock()
	s.captureLegacyDevicePreferencesLocked()
	if s.db == nil {
		return nil
	}
	var raw json.RawMessage
	if _, ok, err := s.db.GetConfigJSON(devicePrefsLegacyKey, &raw); err != nil || !ok {
		return nil
	}
	return raw
}

func canonicalCompactJSON(raw json.RawMessage) ([]byte, error) {
	var buf bytes.Buffer
	if err := json.Compact(&buf, raw); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func (s *Server) loadMeshProfileLocked() kongproto.MeshProfile {
	if s.docs.meshProfileLoaded {
		return s.meshProfile
	}
	s.docs.meshProfileLoaded = true
	s.captureLegacyDevicePreferencesLocked()
	p := kongproto.DefaultMeshProfile()
	if s.db != nil {
		if _, ok, err := s.db.GetConfigJSON(meshProfileConfigKey, &p); err == nil && ok {
			kongrpc.NormalizeMeshProfile(&p)
		} else {
			p = kongproto.DefaultMeshProfile()
		}
	}
	// One-time adoption: seed MeshProfile.Network from existing node-local
	// IrohRelays so nodes upgrading from pre-MeshProfile relays propagate them
	// across all peers and mobile clients automatically.
	if p.Network.IrohRelaysUpdatedAtUnix == 0 && len(p.Network.IrohRelays) == 0 && !p.Network.IrohDisableDefaultRelays {
		nc := s.loadNodeConfigLocked()
		netSrc := nc.Network
		if len(netSrc.IrohRelays) == 0 && strings.TrimSpace(netSrc.IrohRelayURL) == "" && !netSrc.IrohDisableDefaultRelays {
			netSrc = s.currentNetworkSettingsSnapshot()
		}
		if relays, _, err := meshconn.NormalizeCustomIrohRelays(netSrc.IrohRelays, netSrc.IrohRelayURL); err == nil && (len(relays) > 0 || netSrc.IrohDisableDefaultRelays) {
			ts := nc.UpdatedAtUnixMs / 1000
			if ts <= 0 {
				ts = time.Now().Unix()
			}
			p.Network = kongproto.MeshNetworkConfig{
				IrohRelays:               relays,
				IrohDisableDefaultRelays: netSrc.IrohDisableDefaultRelays,
				IrohRelaysUpdatedAtUnix:  ts,
			}
			if p.Revision == 0 {
				p.Revision = 1
			}
			if p.UpdatedAtUnixMs == 0 {
				p.UpdatedAtUnixMs = time.Now().UnixMilli()
			}
			if p.OriginHostID == "" {
				p.OriginHostID = s.hostID
			}
			_ = s.saveMeshProfileLocked(p)
		}
	}
	s.meshProfile = p
	return s.meshProfile
}

func (s *Server) saveMeshProfileLocked(p kongproto.MeshProfile) error {
	kongrpc.NormalizeMeshProfile(&p)
	if s.db != nil {
		rev := p.Revision
		if rev == 0 {
			rev = 1
		}
		if err := s.db.PutConfigJSON(meshProfileConfigKey, int64(rev), p.OriginHostID, p.UpdatedAtUnixMs, p); err != nil {
			return err
		}
	}
	s.meshProfile = p
	s.docs.meshProfileLoaded = true
	return nil
}

// MeshProfileSnapshot returns a copy of this node's current MeshProfile.
func (s *Server) MeshProfileSnapshot() kongproto.MeshProfile {
	s.docs.configMu.Lock()
	defer s.docs.configMu.Unlock()
	return s.loadMeshProfileLocked()
}

func meshProfileContentEqual(a, b kongproto.MeshProfile) bool {
	a.Revision, b.Revision = 0, 0
	a.UpdatedAtUnixMs, b.UpdatedAtUnixMs = 0, 0
	a.OriginHostID, b.OriginHostID = "", ""
	a.Interface.SidebarSessionGroupsUpdatedAtMs, b.Interface.SidebarSessionGroupsUpdatedAtMs = 0, 0
	ab, errA := json.Marshal(a)
	bb, errB := json.Marshal(b)
	return errA == nil && errB == nil && bytes.Equal(ab, bb)
}

func applyMeshProfileCommitMetadata(cur kongproto.MeshProfile, next *kongproto.MeshProfile, nowMs int64) {
	if next == nil {
		return
	}
	next.Interface.SidebarSessionGroupsUpdatedAtMs = cur.Interface.SidebarSessionGroupsUpdatedAtMs
	if !maps.Equal(cur.Interface.SidebarSessionGroups, next.Interface.SidebarSessionGroups) {
		next.Interface.SidebarSessionGroupsUpdatedAtMs = max(nowMs, cur.Interface.SidebarSessionGroupsUpdatedAtMs+1)
	}
	curIDs := make(map[string]bool, len(cur.Themes.Custom))
	for _, th := range cur.Themes.Custom {
		if th.ID != "" {
			curIDs[th.ID] = true
		}
	}
	nextIDs := make(map[string]bool, len(next.Themes.Custom))
	for _, th := range next.Themes.Custom {
		if th.ID != "" {
			nextIDs[th.ID] = true
		}
	}
	for id := range nextIDs {
		if next.Themes.DeletedIDs != nil {
			delete(next.Themes.DeletedIDs, id)
		}
	}
	for id := range curIDs {
		if !nextIDs[id] && next.Themes.DeletedIDs[id] == 0 {
			if next.Themes.DeletedIDs == nil {
				next.Themes.DeletedIDs = make(map[string]int64)
			}
			next.Themes.DeletedIDs[id] = nowMs
		}
	}
	if len(next.Themes.DeletedIDs) == 0 {
		next.Themes.DeletedIDs = nil
	}
}

func (s *Server) applyMeshProfileSideEffects(p kongproto.MeshProfile) {
	if s.agent != nil {
		s.agent.SetPromptSuggestionsEnabled(p.Developer.PromptSuggestions)
		s.agent.SetSidebarSessionGroups(p.Interface.SidebarSessionGroups)
		s.agent.ConfigureArchivePolicy(context.Background(), agentproto.ArchivePolicyConfig{
			SettledAfter: p.Archive.AutoArchiveSettledAfter,
		})
		s.agent.ConfigureLoopGuard(p.Agent)
	}
	if p.Network.IrohRelaysUpdatedAtUnix > 0 || len(p.Network.IrohRelays) > 0 || p.Network.IrohDisableDefaultRelays {
		s.applyMeshNetworkRelays(p.Network)
	}
}

func (s *Server) applyMeshNetworkRelays(netCfg kongproto.MeshNetworkConfig) {
	wantRelays, wantCSV, err := meshconn.NormalizeCustomIrohRelays(netCfg.IrohRelays, "")
	if err != nil {
		return
	}
	wantDisableDef := netCfg.IrohDisableDefaultRelays

	s.mu.Lock()
	curNet := s.settings
	s.mu.Unlock()
	if curNet.Hostname == "" {
		curNet = defaultServerSettings()
	}
	if slicesEqualRelays(curNet.IrohRelays, wantRelays) &&
		strings.TrimSpace(curNet.IrohRelayURL) == wantCSV &&
		curNet.IrohDisableDefaultRelays == wantDisableDef {
		return
	}

	nextNet := curNet
	nextNet.IrohRelays = wantRelays
	nextNet.IrohRelayURL = wantCSV
	nextNet.IrohDisableDefaultRelays = wantDisableDef
	nc, _, err := s.saveNetworkSettings(nextNet)
	if err != nil {
		return
	}
	s.mu.Lock()
	s.settings = nextNet
	s.mu.Unlock()

	s.reconcileDirectAndAddresses()
	s.mu.Lock()
	s.broadcastAllLocked("node_config_changed", nc)
	s.broadcastAllLocked("server_settings_changed", s.statusLocked(nil))
	s.mu.Unlock()
}

func slicesEqualRelays(a, b []kongproto.CustomIrohRelay) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func (s *Server) syncNetworkRelaysToMeshProfile(relays []kongproto.CustomIrohRelay, disableDefaultRelays bool) {
	norm, _, err := meshconn.NormalizeCustomIrohRelays(relays, "")
	if err != nil {
		return
	}
	s.docs.configMu.Lock()
	cur := s.loadMeshProfileLocked()
	if slicesEqualRelays(cur.Network.IrohRelays, norm) && cur.Network.IrohDisableDefaultRelays == disableDefaultRelays {
		s.docs.configMu.Unlock()
		return
	}
	nowUnix := time.Now().Unix()
	if nowUnix <= cur.Network.IrohRelaysUpdatedAtUnix {
		nowUnix = cur.Network.IrohRelaysUpdatedAtUnix + 1
	}
	next := cur
	next.Network = kongproto.MeshNetworkConfig{
		IrohRelays:               norm,
		IrohDisableDefaultRelays: disableDefaultRelays,
		IrohRelaysUpdatedAtUnix:  nowUnix,
	}
	next.Revision = cur.Revision + 1
	next.UpdatedAtUnixMs = time.Now().UnixMilli()
	next.OriginHostID = s.hostID
	if err := s.saveMeshProfileLocked(next); err != nil {
		s.docs.configMu.Unlock()
		return
	}
	s.docs.configMu.Unlock()

	s.mu.Lock()
	s.broadcastAllLocked("mesh_profile_changed", next)
	s.mu.Unlock()
	if s.docs.onMeshProfileUpdated != nil {
		s.docs.onMeshProfileUpdated(next)
	}
}

// MergeIncomingMeshProfile reconciles a replicated MeshProfile received from a
// mesh peer, persisting and broadcasting only when the profile actually changes.
func (s *Server) MergeIncomingMeshProfile(incoming kongproto.MeshProfile) (kongproto.MeshProfile, bool, error) {
	s.docs.configMu.Lock()
	cur := s.loadMeshProfileLocked()
	merged, changed := kongrpc.MergeMeshProfiles(cur, incoming)
	if !changed {
		s.docs.configMu.Unlock()
		return cur, false, nil
	}
	if err := s.saveMeshProfileLocked(merged); err != nil {
		s.docs.configMu.Unlock()
		return cur, false, err
	}
	s.docs.configMu.Unlock()

	// Broadcast mesh_profile_changed before applying side effects so connected
	// clients update their in-memory MeshProfile (including IrohRelays) before
	// receiving node_config_changed / server_settings_changed.
	s.mu.Lock()
	s.broadcastAllLocked("mesh_profile_changed", merged)
	s.mu.Unlock()
	s.applyMeshProfileSideEffects(merged)
	return merged, true, nil
}

// currentLocale resolves Kong's active UI locale from the server-owned
// MeshProfile, falling back to MYGO_LOCALE or the host OS locale.
func (s *Server) currentLocale() string {
	s.docs.configMu.Lock()
	p := s.loadMeshProfileLocked()
	s.docs.configMu.Unlock()

	lang := strings.TrimSpace(p.Interface.Language)
	if lang != "" && !strings.EqualFold(lang, "auto") && !strings.EqualFold(lang, "system") {
		if norm := i18n.Normalize(lang); norm != "" {
			return norm
		}
		return lang
	}
	if env := i18n.Normalize(os.Getenv("MYGO_LOCALE")); env != "" {
		return env
	}
	return i18n.Locale()
}

func (s *Server) loadWorkspaceLayoutLocked() kongproto.WorkspaceLayoutDocument {
	if s.docs.workspaceLayoutLoaded {
		return s.docs.workspaceLayout
	}
	s.docs.workspaceLayoutLoaded = true
	doc := kongproto.WorkspaceLayoutDocument{Version: 1}
	if s.db != nil {
		var parsed kongproto.WorkspaceLayoutDocument
		if _, ok, err := s.db.GetConfigJSON(workspaceLayoutConfigKey, &parsed); err == nil && ok {
			if parsed.Version == 0 {
				parsed.Version = 1
			}
			doc = parsed
		}
	}
	s.docs.workspaceLayout = doc
	return s.docs.workspaceLayout
}

func (s *Server) WorkspaceLayoutSnapshot() kongproto.WorkspaceLayoutDocument {
	s.docs.configMu.Lock()
	defer s.docs.configMu.Unlock()
	return s.loadWorkspaceLayoutLocked()
}

func (s *Server) registerConfigMethods() {
	s.RegisterMethod("config.mesh.get", "Read the mesh-wide personal MeshProfile document.", false, func(_ context.Context, p kongproto.Principal, _ json.RawMessage) (any, *kongproto.APIError) {
		if !canManageDevice(p) {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "Reading mesh profile requires an authenticated owner or paired device.")
		}
		return s.MeshProfileSnapshot(), nil
	})

	s.RegisterMethod("config.mesh.set", "Update the mesh-wide personal MeshProfile and replicate changes across mesh peers.", true, func(_ context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
		if !canManageDevice(p) {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "Updating mesh profile requires an authenticated owner or paired device.")
		}
		var in kongproto.MeshProfileSetInput
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
		}
		s.docs.configMu.Lock()
		cur := s.loadMeshProfileLocked()
		next := kongrpc.ReconcileClientMeshProfileSet(cur, in.Base, in.Profile)
		nowMs := time.Now().UnixMilli()
		applyMeshProfileCommitMetadata(cur, &next, nowMs)
		if meshProfileContentEqual(cur, next) {
			s.docs.configMu.Unlock()
			return cur, nil
		}
		next.Revision = cur.Revision + 1
		next.UpdatedAtUnixMs = nowMs
		next.OriginHostID = s.hostID
		if err := s.saveMeshProfileLocked(next); err != nil {
			s.docs.configMu.Unlock()
			return nil, kongproto.NewAPIError(kongproto.ErrCodeInternal, 500, err.Error())
		}
		s.docs.configMu.Unlock()

		s.mu.Lock()
		s.broadcastAllLocked("mesh_profile_changed", next)
		s.mu.Unlock()
		s.applyMeshProfileSideEffects(next)
		if s.docs.onMeshProfileUpdated != nil {
			s.docs.onMeshProfileUpdated(next)
		}
		return next, nil
	})

	s.RegisterMethod("config.node.get", "Read this node's machine-local NodeConfig (secrets redacted).", false, func(_ context.Context, p kongproto.Principal, _ json.RawMessage) (any, *kongproto.APIError) {
		if !canManageDevice(p) {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "Reading node config requires an authenticated owner or paired device.")
		}
		return s.RedactedNodeConfig(), nil
	})

	s.RegisterMethod("config.node.set", "Update this node's machine-local NodeConfig.", true, func(ctx context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
		if !canManageDevice(p) {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "Updating node config requires an authenticated owner or paired device.")
		}
		var in kongproto.NodeConfigSetInput
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
		}
		updated, apiErr := s.updateNodeConfig(ctx, in.Config)
		if apiErr != nil {
			return nil, apiErr
		}
		return updated, nil
	})

	s.RegisterMethod("workspace.layout.get", "Read the persisted server-side workspace layout snapshot.", false, func(_ context.Context, p kongproto.Principal, _ json.RawMessage) (any, *kongproto.APIError) {
		if !canManageDevice(p) {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "Reading workspace layout requires an authenticated owner or paired device.")
		}
		return s.WorkspaceLayoutSnapshot(), nil
	})

	s.RegisterMethod("workspace.layout.put", "Persist the server-side workspace layout snapshot and notify connected clients.", true, func(_ context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
		if !canManageDevice(p) {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "Updating workspace layout requires an authenticated owner or paired device.")
		}
		var in kongproto.WorkspaceLayoutPutInput
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
		}
		if len(in.Layout) > maxWorkspaceLayoutBytes {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "workspace layout exceeds 512 KiB limit")
		}
		compact, err := canonicalCompactJSON(in.Layout)
		if err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "workspace layout must be a valid JSON object")
		}

		s.docs.configMu.Lock()
		cur := s.loadWorkspaceLayoutLocked()
		curCompact, _ := canonicalCompactJSON(cur.Layout)
		if len(curCompact) > 0 && bytes.Equal(curCompact, compact) {
			s.docs.configMu.Unlock()
			return cur, nil
		}
		next := kongproto.WorkspaceLayoutDocument{
			Version:         1,
			Revision:        cur.Revision + 1,
			UpdatedAtUnixMs: time.Now().UnixMilli(),
			Layout:          json.RawMessage(compact),
		}
		if s.db != nil {
			if err := s.db.PutConfigJSON(workspaceLayoutConfigKey, int64(next.Revision), s.hostID, next.UpdatedAtUnixMs, next); err != nil {
				s.docs.configMu.Unlock()
				return nil, kongproto.NewAPIError(kongproto.ErrCodeInternal, 500, err.Error())
			}
		}
		s.docs.workspaceLayout = next
		s.docs.workspaceLayoutLoaded = true
		s.docs.configMu.Unlock()

		s.mu.Lock()
		s.broadcastAllLocked("workspace_layout_changed", next)
		s.mu.Unlock()
		return next, nil
	})
}
