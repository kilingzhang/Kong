//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"strings"
	"time"
)

func (s *Server) registerPeerMethods() {
	s.RegisterMethod("mesh.nodes.list", "Return all nodes visible across the interconnected server mesh along with live or cached session indexes.", false, func(_ context.Context, p Principal, payload json.RawMessage) (any, *APIError) {
		if !canManageDevice(p) {
			return nil, NewAPIError(ErrCodeRefused, 403, "Listing mesh nodes requires an authenticated owner or paired device.")
		}
		var in MeshNodesListInput
		if len(payload) > 0 && string(payload) != "null" {
			_ = json.Unmarshal(payload, &in)
		}
		return MeshNodesListOutput{
			IngressHostID: s.hostID,
			Nodes:         s.transports.peerHub.meshNodesSnapshot(sameUserManagement(p), !in.StatusOnly, !in.StatusOnly, nil, false),
		}, nil
	})

	s.RegisterMethod("mesh.profile.sync", "Reconcile a MeshProfile update received from a mesh peer.", true, func(_ context.Context, p Principal, payload json.RawMessage) (any, *APIError) {
		if !canManageDevice(p) {
			return nil, NewAPIError(ErrCodeRefused, 403, "Synchronizing mesh profile requires an authenticated owner or paired device.")
		}
		var in MeshProfileSyncInput
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
		}
		merged, changed, err := s.MergeIncomingMeshProfile(in.Profile)
		if err != nil {
			return nil, NewAPIError(ErrCodeInternal, 500, err.Error())
		}
		if changed && !in.Forwarded && s.transports.peerHub != nil {
			s.transports.peerHub.BroadcastMeshProfile(merged)
		}
		return MeshProfileSyncOutput{Profile: merged, Changed: changed}, nil
	})

	s.RegisterMethod("mesh.peers.reconcile", "Reconcile server-to-server mesh peer connections immediately.", true, func(ctx context.Context, p Principal, payload json.RawMessage) (any, *APIError) {
		if !canManageDevice(p) {
			return nil, NewAPIError(ErrCodeRefused, 403, "Reconciling mesh peers requires an authenticated owner or paired device.")
		}
		var in MeshPeersReconcileInput
		if len(payload) > 0 && string(payload) != "null" {
			_ = json.Unmarshal(payload, &in)
		}
		target := strings.TrimSpace(in.HostID)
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
		return MeshNodesListOutput{
			IngressHostID: s.hostID,
			Nodes:         s.transports.peerHub.meshNodesSnapshot(sameUserManagement(p), false, false, nil, false),
		}, nil
	})
}
