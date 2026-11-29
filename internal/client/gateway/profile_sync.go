package gateway

import (
	"context"
	"strings"
	"sync"
	"time"

	"kong/internal/client/prefs"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
)

// ProfileSyncHost bridges MeshProfile / NodeConfig RPC synchronization to the UI shell.
type ProfileSyncHost interface {
	Gateway() Client
	Prefs() *prefs.Preferences
	IsInlineTestGateway() bool
	RunAgentRPC(fn func())
	PostUIUpdate(fn func())
	TargetNodeID(nodeID string) string
	StoreNodeConfig(nodeID string, nc kongproto.NodeConfig)
	NodeConfigFor(serverID string) (kongproto.NodeConfig, bool)
	HasControlBackendFor(serverID string) bool
	OnFavoriteModelsUpdated(favs []string)
	OnMeshProfileAppliedLive(mp kongproto.MeshProfile)
	InvalidateSettingsAndAllWindows()
}

// ProfileSync coordinates MeshProfile and per-node NodeConfig synchronization with the ingress gateway.
type ProfileSync struct {
	host          ProfileSyncHost
	mu            sync.RWMutex
	meshProfile   kongproto.MeshProfile
	serverProfile kongproto.MeshProfile
	loaded        bool
	pushing       bool
	pending       bool
}

// NewProfileSync constructs a ProfileSync controller backed by host.
func NewProfileSync(host ProfileSyncHost) *ProfileSync {
	return &ProfileSync{host: host}
}

// Loaded reports whether a server MeshProfile has been hydrated.
func (s *ProfileSync) Loaded() bool {
	if s == nil {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.loaded
}

// Current returns the latest client-side projected MeshProfile.
func (s *ProfileSync) Current() kongproto.MeshProfile {
	if s == nil {
		return kongproto.MeshProfile{}
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.meshProfile
}

// ResetOnGatewaySwitch clears cached profile hydration state when switching ingress gateways.
func (s *ProfileSync) ResetOnGatewaySwitch() {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.loaded = false
	s.pending = false
	s.serverProfile = kongproto.MeshProfile{}
	s.mu.Unlock()
}

// ApplyServerLive projects an authoritative MeshProfile pushed by the server onto
// in-memory prefs and live UI state without echoing config.mesh.set back.
func (s *ProfileSync) ApplyServerLive(mp kongproto.MeshProfile) {
	if s == nil || s.host == nil {
		return
	}
	kongrpc.NormalizeMeshProfile(&mp)
	s.mu.Lock()
	if mp.Revision > s.serverProfile.Revision || !s.loaded {
		s.serverProfile = mp
	}
	if s.loaded && prefs.MeshProfilesVisuallyEqual(s.meshProfile, mp) && mp.Revision <= s.meshProfile.Revision {
		s.mu.Unlock()
		return
	}
	s.meshProfile = mp
	s.loaded = true
	s.mu.Unlock()

	if p := s.host.Prefs(); p != nil {
		prefs.ApplyMeshProfileToPrefs(p, mp)
	}
	s.host.OnMeshProfileAppliedLive(mp)
}

// PushMeshProfileAsync persists personal preference changes to the ingress gateway
// via config.mesh.set (dirty-checked; zero local disk writes).
func (s *ProfileSync) PushMeshProfileAsync() {
	if s == nil || s.host == nil {
		return
	}
	gw := s.host.Gateway()
	if gw == nil {
		return
	}
	p := s.host.Prefs()
	if p == nil {
		return
	}
	s.mu.RLock()
	loaded := s.loaded
	base := s.meshProfile
	serverBase := s.serverProfile
	s.mu.RUnlock()
	if !loaded {
		return
	}
	if serverBase.Version == 0 {
		serverBase = base
	}

	next := prefs.PrefsToMeshProfile(*p, base)
	if prefs.MeshProfilesVisuallyEqual(base, next) {
		return
	}
	inline := s.host.IsInlineTestGateway()
	s.mu.Lock()
	s.meshProfile = next
	if s.serverProfile.Version == 0 {
		s.serverProfile = base
	}
	s.loaded = true
	if inline {
		reqBase := s.serverProfile
		s.mu.Unlock()
		s.pushMeshProfileInline(gw, next, reqBase)
		return
	}
	if s.pushing {
		s.pending = true
		s.mu.Unlock()
		return
	}
	s.pushing = true
	s.pending = false
	s.mu.Unlock()

	s.host.RunAgentRPC(func() {
		s.drainMeshProfileQueue()
	})
}

func (s *ProfileSync) pushMeshProfileInline(gw Client, next, reqBase kongproto.MeshProfile) {
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	var out kongproto.MeshProfile
	if _, err := gw.CallNode(ctx, "", "config.mesh.set", map[string]any{"profile": next, "base": reqBase}, &out); err != nil {
		return
	}
	s.mu.Lock()
	if out.Revision >= s.serverProfile.Revision {
		s.serverProfile = out
	}
	reconciledOther := !prefs.MeshProfilesVisuallyEqual(next, out)
	if prefs.MeshProfilesVisuallyEqual(next, s.meshProfile) && out.Revision >= s.meshProfile.Revision {
		s.meshProfile = out
		s.loaded = true
	}
	s.mu.Unlock()
	if reconciledOther {
		s.ApplyServerLive(out)
	}
}

func (s *ProfileSync) drainMeshProfileQueue() {
	for {
		curGW := s.host.Gateway()
		s.mu.Lock()
		if curGW == nil || !s.loaded {
			s.pushing = false
			s.pending = false
			s.mu.Unlock()
			return
		}
		profile := s.meshProfile
		reqBase := s.serverProfile
		if reqBase.Version == 0 {
			reqBase = profile
		}
		s.pending = false
		s.mu.Unlock()

		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		var out kongproto.MeshProfile
		_, err := curGW.CallNode(ctx, "", "config.mesh.set", map[string]any{"profile": profile, "base": reqBase}, &out)
		cancel()

		var syncOut *kongproto.MeshProfile
		s.mu.Lock()
		if err == nil {
			if out.Revision >= s.serverProfile.Revision {
				s.serverProfile = out
			}
			if !s.pending {
				if out.Revision >= s.meshProfile.Revision {
					s.meshProfile = out
					s.loaded = true
				}
				if !prefs.MeshProfilesVisuallyEqual(profile, out) {
					copied := out
					syncOut = &copied
				}
			}
		}
		if !s.pending {
			s.pushing = false
			s.mu.Unlock()
			if syncOut != nil {
				applied := *syncOut
				s.host.PostUIUpdate(func() {
					s.ApplyServerLive(applied)
				})
			}
			return
		}
		s.mu.Unlock()
	}
}

// PushNodeConfigAsync updates machine-local NodeConfig on target nodeID via config.node.set.
func (s *ProfileSync) PushNodeConfigAsync(nodeID string, nc kongproto.NodeConfig, apiKey *string, clearAPIKey bool, onDone func(kongproto.NodeConfig, error)) {
	if s == nil || s.host == nil {
		return
	}
	gw := s.host.Gateway()
	if gw == nil {
		if onDone != nil {
			onDone(nc, context.Canceled)
		}
		return
	}
	target := s.host.TargetNodeID(nodeID)
	payload := map[string]any{"config": nc}
	if apiKey != nil && strings.TrimSpace(*apiKey) != "" {
		payload["translation_api_key"] = strings.TrimSpace(*apiKey)
	}
	if clearAPIKey {
		payload["clear_translation_api_key"] = true
	}
	s.host.RunAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		var out kongproto.NodeConfig
		_, err := gw.CallNode(ctx, target, "config.node.set", payload, &out)
		if err == nil {
			if len(nc.Integrations.FavoriteModels) > 0 && len(out.Integrations.FavoriteModels) == 0 {
				out.Integrations.FavoriteModels = append([]string(nil), nc.Integrations.FavoriteModels...)
			}
			s.host.StoreNodeConfig(nodeID, out)
		}
		if err == nil && target == "" {
			favs := append([]string(nil), out.Integrations.FavoriteModels...)
			s.host.PostUIUpdate(func() {
				s.host.OnFavoriteModelsUpdated(favs)
				if onDone != nil {
					onDone(out, nil)
				}
			})
			return
		}
		if onDone != nil {
			s.host.PostUIUpdate(func() {
				onDone(out, err)
			})
		}
	})
}

// FetchNodeConfigAsync fetches authoritative NodeConfig for target nodeID via config.node.get.
func (s *ProfileSync) FetchNodeConfigAsync(nodeID string, onDone func(kongproto.NodeConfig, error)) {
	if s == nil || s.host == nil {
		return
	}
	gw := s.host.Gateway()
	if gw == nil {
		return
	}
	target := s.host.TargetNodeID(nodeID)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
		var out kongproto.NodeConfig
		_, err := gw.CallNode(ctx, target, "config.node.get", struct{}{}, &out)
		if err == nil {
			s.host.StoreNodeConfig(nodeID, out)
		}
		if err == nil && target == "" {
			favs := append([]string(nil), out.Integrations.FavoriteModels...)
			s.host.PostUIUpdate(func() {
				s.host.OnFavoriteModelsUpdated(favs)
				if onDone != nil {
					onDone(out, nil)
				}
			})
			return
		}
		if onDone != nil {
			s.host.PostUIUpdate(func() {
				onDone(out, err)
			})
		}
	}()
}

// EnsureNodeConfigLoadedAsync fetches serverID's NodeConfig when missing or forced.
func (s *ProfileSync) EnsureNodeConfigLoadedAsync(serverID string, force bool) {
	if s == nil || s.host == nil {
		return
	}
	sid := strings.TrimSpace(serverID)
	if sid == "" {
		sid = LocalServerID
	}
	if !s.host.HasControlBackendFor(sid) {
		return
	}
	if !force {
		if _, ok := s.host.NodeConfigFor(sid); ok {
			return
		}
	}
	s.FetchNodeConfigAsync(sid, func(_ kongproto.NodeConfig, err error) {
		if err != nil {
			return
		}
		s.host.InvalidateSettingsAndAllWindows()
	})
}
