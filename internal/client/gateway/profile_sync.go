package gateway

import (
	"context"
	"sync"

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
	OnLocalNodeConfigUpdated(nc kongproto.NodeConfig)
	OnMeshProfileAppliedLive(mp kongproto.MeshProfile)
	InvalidateSettingsAndAllWindows()
}

// ProfileSync coordinates MeshProfile and per-node NodeConfig synchronization with the ingress gateway.
type ProfileSync struct {
	host          ProfileSyncHost
	mu            sync.RWMutex
	meshProfile   kongproto.MeshProfile
	serverProfile kongproto.MeshProfile
	gatewayGen    uint64
	loaded        bool
	pushing       bool
	pending       bool
	dirty         bool
	nodeQueue     *nodeConfigQueue
}

// NewProfileSync constructs a ProfileSync controller backed by host.
func NewProfileSync(host ProfileSyncHost) *ProfileSync {
	return &ProfileSync{
		host:      host,
		nodeQueue: newNodeConfigQueue(),
	}
}

func (s *ProfileSync) currentGatewayGen() uint64 {
	if s == nil {
		return 0
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.gatewayGen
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
	s.pushing = false
	s.pending = false
	s.dirty = false
	s.meshProfile = kongproto.MeshProfile{}
	s.serverProfile = kongproto.MeshProfile{}
	s.gatewayGen++
	nq := s.nodeQueue
	s.mu.Unlock()
	if nq != nil {
		nq.reset()
	}
}

func preserveUnsupportedRevealFields(serverMP *kongproto.MeshProfile, local kongproto.MeshInterfaceConfig) {
	if serverMP == nil {
		return
	}
	if serverMP.Interface.StreamRevealEffect == "" && local.StreamRevealEffect != "" {
		serverMP.Interface.StreamRevealEffect = local.StreamRevealEffect
	}
	if serverMP.Interface.StreamRevealUnit == "" && local.StreamRevealUnit != "" {
		serverMP.Interface.StreamRevealUnit = local.StreamRevealUnit
	}
}

// ApplyServerLive projects an authoritative MeshProfile pushed by the server onto
// in-memory prefs and live UI state, reconciling pending offline edits when dirty.
func (s *ProfileSync) ApplyServerLive(mp kongproto.MeshProfile) {
	if s == nil || s.host == nil {
		return
	}
	s.mu.Lock()
	var localFallback kongproto.MeshInterfaceConfig
	if s.loaded {
		localFallback = s.meshProfile.Interface
	} else if p := s.host.Prefs(); p != nil {
		localFallback = kongproto.MeshInterfaceConfig{
			StreamRevealEffect: p.Interface.StreamRevealEffect,
			StreamRevealUnit:   p.Interface.StreamRevealUnit,
		}
	}
	preserveUnsupportedRevealFields(&mp, localFallback)
	kongrpc.NormalizeMeshProfile(&mp)
	prevServerBase := s.serverProfile
	if !s.loaded || mp.Revision > s.serverProfile.Revision ||
		(mp.Revision == s.serverProfile.Revision && !prefs.MeshProfilesVisuallyEqual(s.serverProfile, mp)) {
		s.serverProfile = mp
	}
	if s.dirty {
		clientProf := s.meshProfile
		if !s.loaded {
			// Prefs changed before the first hydration. Project them so the
			// incoming server profile is reconciled against the local edit
			// instead of silently overwriting it.
			if p := s.host.Prefs(); p != nil {
				clientProf = prefs.PrefsToMeshProfile(*p, kongproto.MeshProfile{})
			}
		}
		var basePtr *kongproto.MeshProfile
		if prevServerBase.Version != 0 {
			cp := prevServerBase
			basePtr = &cp
		}
		reconciled := kongrpc.ReconcileClientMeshProfileSet(mp, basePtr, clientProf)
		kongrpc.NormalizeMeshProfile(&reconciled)
		s.meshProfile = reconciled
		s.loaded = true
		alreadySynced := prefs.MeshProfilesVisuallyEqual(mp, reconciled)
		if alreadySynced {
			s.dirty = false
		}
		s.mu.Unlock()
		if p := s.host.Prefs(); p != nil {
			prefs.ApplyMeshProfileToPrefs(p, reconciled)
		}
		s.host.OnMeshProfileAppliedLive(reconciled)
		if !alreadySynced {
			s.FlushPending()
		}
		return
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
// via config.mesh.set, marking dirty if offline or if an RPC fails so reconnect retries.
func (s *ProfileSync) PushMeshProfileAsync() {
	if s == nil || s.host == nil {
		return
	}
	gw := s.host.Gateway()
	p := s.host.Prefs()
	if p == nil {
		return
	}
	s.mu.RLock()
	loaded := s.loaded
	base := s.meshProfile
	serverBase := s.serverProfile
	dirty := s.dirty
	s.mu.RUnlock()
	if !loaded {
		// No server profile yet. Keep the change marked dirty so the first
		// hydration reconciles and pushes it instead of dropping it.
		s.mu.Lock()
		s.dirty = true
		s.mu.Unlock()
		return
	}
	if serverBase.Version == 0 {
		serverBase = base
	}

	next := prefs.PrefsToMeshProfile(*p, base)
	if !dirty && prefs.MeshProfilesVisuallyEqual(base, next) {
		return
	}
	inline := s.host.IsInlineTestGateway()
	s.mu.Lock()
	s.meshProfile = next
	if s.serverProfile.Version == 0 {
		s.serverProfile = base
	}
	s.loaded = true
	s.dirty = true
	if gw == nil {
		s.mu.Unlock()
		return
	}
	if inline {
		reqBase := s.serverProfile
		gen := s.gatewayGen
		s.mu.Unlock()
		s.pushMeshProfileInline(gw, next, reqBase, gen)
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

// FlushPending pushes any unacknowledged local MeshProfile edits after reconnecting.
func (s *ProfileSync) FlushPending() {
	if s == nil || s.host == nil {
		return
	}
	gw := s.host.Gateway()
	if gw == nil {
		return
	}
	inline := s.host.IsInlineTestGateway()
	s.mu.Lock()
	if !s.loaded || !s.dirty || s.pushing {
		s.mu.Unlock()
		return
	}
	if inline {
		next := s.meshProfile
		reqBase := s.serverProfile
		if reqBase.Version == 0 {
			reqBase = next
		}
		gen := s.gatewayGen
		s.mu.Unlock()
		s.pushMeshProfileInline(gw, next, reqBase, gen)
		return
	}
	s.pushing = true
	s.pending = false
	s.mu.Unlock()

	s.host.RunAgentRPC(func() {
		s.drainMeshProfileQueue()
	})
}

func (s *ProfileSync) applyReconciledServerProfile(pushed, out kongproto.MeshProfile, gen uint64) {
	if s == nil || s.host == nil {
		return
	}
	kongrpc.NormalizeMeshProfile(&out)
	s.mu.Lock()
	if s.gatewayGen != gen || !s.loaded || s.pushing || s.pending {
		s.mu.Unlock()
		return
	}
	if out.Revision < s.serverProfile.Revision {
		s.mu.Unlock()
		return
	}
	if !prefs.MeshProfilesVisuallyEqual(s.meshProfile, pushed) {
		s.mu.Unlock()
		return
	}
	s.serverProfile = out
	s.meshProfile = out
	s.dirty = false
	s.mu.Unlock()

	if p := s.host.Prefs(); p != nil {
		prefs.ApplyMeshProfileToPrefs(p, out)
	}
	s.host.OnMeshProfileAppliedLive(out)
}

func (s *ProfileSync) pushMeshProfileInline(gw Client, next, reqBase kongproto.MeshProfile, gen uint64) {
	ctx := context.Background()
	var out kongproto.MeshProfile
	if err := gw.CallNode(ctx, "", "config.mesh.set", map[string]any{"profile": next, "base": reqBase}, &out); err != nil {
		return
	}
	preserveUnsupportedRevealFields(&out, next.Interface)
	kongrpc.NormalizeMeshProfile(&out)
	s.mu.Lock()
	if s.gatewayGen != gen {
		s.mu.Unlock()
		return
	}
	if out.Revision >= s.serverProfile.Revision {
		s.serverProfile = out
	}
	reconciledOther := !prefs.MeshProfilesVisuallyEqual(next, out)
	if !reconciledOther && prefs.MeshProfilesVisuallyEqual(next, s.meshProfile) {
		s.dirty = false
		if out.Revision >= s.meshProfile.Revision {
			s.meshProfile = out
			s.loaded = true
		}
	}
	s.mu.Unlock()
	if reconciledOther {
		s.applyReconciledServerProfile(next, out, gen)
	}
}

func (s *ProfileSync) drainMeshProfileQueue() {
	for {
		curGW := s.host.Gateway()
		s.mu.Lock()
		gen := s.gatewayGen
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

		ctx := context.Background()
		var out kongproto.MeshProfile
		err := curGW.CallNode(ctx, "", "config.mesh.set", map[string]any{"profile": profile, "base": reqBase}, &out)

		var syncOut *kongproto.MeshProfile
		s.mu.Lock()
		if s.gatewayGen != gen {
			s.pushing = false
			s.pending = false
			s.mu.Unlock()
			return
		}
		if err == nil {
			preserveUnsupportedRevealFields(&out, profile.Interface)
			kongrpc.NormalizeMeshProfile(&out)
			if out.Revision >= s.serverProfile.Revision {
				s.serverProfile = out
			}
			if !s.pending {
				if !prefs.MeshProfilesVisuallyEqual(profile, out) {
					copied := out
					syncOut = &copied
				} else if prefs.MeshProfilesVisuallyEqual(profile, s.meshProfile) {
					s.dirty = false
					if out.Revision >= s.meshProfile.Revision {
						s.meshProfile = out
						s.loaded = true
					}
				}
			}
		}
		if !s.pending {
			s.pushing = false
			s.mu.Unlock()
			if syncOut != nil {
				pushed := profile
				applied := *syncOut
				s.host.PostUIUpdate(func() {
					s.applyReconciledServerProfile(pushed, applied, gen)
				})
			}
			return
		}
		s.mu.Unlock()
	}
}
