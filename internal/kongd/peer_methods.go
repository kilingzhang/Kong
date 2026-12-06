//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"strings"
	"time"
)

func (s *Server) registerPeerMethods() {
	s.registerDeviceInventoryMethods()
	s.RegisterMethod("mesh.nodes.list", "Return all nodes visible across the interconnected server mesh along with live or cached session indexes.", false, func(_ context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
		if !canManageDevice(p) {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "Listing mesh nodes requires an authenticated owner or paired device.")
		}
		var in kongrpc.MeshNodesListInput
		if len(payload) > 0 && string(payload) != "null" {
			_ = json.Unmarshal(payload, &in)
		}
		return kongrpc.MeshNodesListOutput{
			IngressHostID: s.hostID,
			Nodes:         s.transports.peerHub.meshNodesSnapshot(sameUserManagement(p), !in.StatusOnly, !in.StatusOnly, nil, false),
		}, nil
	})

	s.RegisterMethod("mesh.links.stats", "Return live outbound/inbound link path, latency, and traffic counters for all mesh peers and connected clients.", false, func(ctx context.Context, p kongproto.Principal, _ json.RawMessage) (any, *kongproto.APIError) {
		if !canManageDevice(p) {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "Inspecting mesh link stats requires an authenticated owner or paired device.")
		}
		return s.collectMeshLinksStats(ctx), nil
	})

	s.RegisterMethod("mesh.tailscale.bootstrap", "Exchange a scoped peer credential and full NodeCard over an already Tailscale-authenticated peer session.", true, func(_ context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
		if p.Admission != kongproto.AdmissionTailscale {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "Tailscale mesh bootstrap requires a Tailscale-authenticated peer session.")
		}
		var in kongrpc.MeshTailscaleBootstrapInput
		if len(payload) > 0 && string(payload) != "null" {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
			}
		}
		peerHostID := strings.TrimSpace(in.PeerHostID)
		if peerHostID == "" {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "peer_host_id is required.")
		}
		if strings.EqualFold(peerHostID, strings.TrimSpace(s.hostID)) {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "Cannot bootstrap self host_id.")
		}
		if s.transports.pairing == nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeInternal, 500, "Pairing service is unavailable.")
		}
		label := firstNonEmptyString(in.PeerLabel, p.TailnetNode, p.TailnetLogin, peerHostID)
		tok, summary, err := s.transports.pairing.ensureTailscalePeerToken(peerHostID, label)
		if err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeInternal, 500, err.Error())
		}
		s.mu.Lock()
		card := s.currentNodeCardLocked()
		s.broadcastAllLocked("pairing_changed", map[string]any{"paired_client": summary})
		s.mu.Unlock()
		return kongrpc.MeshTailscaleBootstrapOutput{
			Token: tok,
			Card:  card,
		}, nil
	})

	s.RegisterMethod("mesh.profile.sync", "Reconcile a MeshProfile update received from a mesh peer.", true, func(_ context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
		if !canManageDevice(p) {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "Synchronizing mesh profile requires an authenticated owner or paired device.")
		}
		var in kongrpc.MeshProfileSyncInput
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
		}
		merged, changed, err := s.MergeIncomingMeshProfile(in.Profile)
		if err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeInternal, 500, err.Error())
		}
		if changed && s.transports.peerHub != nil && in.Hops < maxMeshProfileSyncHops {
			exclude := strings.TrimSpace(in.SenderHostID)
			if exclude == "" {
				exclude = strings.TrimSpace(p.PairedClientID)
			}
			s.transports.peerHub.BroadcastMeshProfileExcept(merged, exclude, in.Hops)
		}
		return kongrpc.MeshProfileSyncOutput{Profile: merged, Changed: changed}, nil
	})

	s.RegisterMethod("mesh.peers.reconcile", "Reconcile server-to-server mesh peer connections immediately.", true, func(ctx context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
		if !canManageDevice(p) {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "Reconciling mesh peers requires an authenticated owner or paired device.")
		}
		var in kongrpc.MeshPeersReconcileInput
		if len(payload) > 0 && string(payload) != "null" {
			_ = json.Unmarshal(payload, &in)
		}
		target := strings.TrimSpace(in.HostID)
		if in.ProbeOnce && target != "" {
			if s.transports.peerHub != nil {
				s.transports.peerHub.ProbePeerOnce(target)
			}
			return kongrpc.MeshNodesListOutput{
				IngressHostID: s.hostID,
				Nodes:         s.transports.peerHub.meshNodesSnapshot(sameUserManagement(p), false, false, nil, false),
			}, nil
		}
		if in.Retry || target != "" {
			s.mu.Lock()
			reg := s.meshSync.meshRegistrar
			s.mu.Unlock()
			if reg != nil {
				syncCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
				_ = reg.syncNow(syncCtx)
				cancel()
			}
		}
		if s.transports.peerHub != nil {
			s.transports.peerHub.Reconcile()
			if in.Retry || target != "" {
				s.transports.peerHub.RetryPeer(target)
			}
		}
		return kongrpc.MeshNodesListOutput{
			IngressHostID: s.hostID,
			Nodes:         s.transports.peerHub.meshNodesSnapshot(sameUserManagement(p), false, false, nil, false),
		}, nil
	})
}
