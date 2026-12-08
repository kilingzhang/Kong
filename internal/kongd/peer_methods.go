//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"fmt"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"strings"
	"time"
)

func (s *Server) registerPeerMethods() {
	s.registerDeviceInventoryMethods()
	s.registerMeshJournalMethods()
	s.RegisterMethod("mesh.nodes.list", func(_ context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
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

	s.RegisterMethod("mesh.link.status", func(_ context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
		if !canManageDevice(p) {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "Inspecting a mesh link requires an authenticated owner or paired device.")
		}
		var in kongproto.MeshLinkStatusInput
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.NodeID) == "" {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "node_id is required")
		}
		st, ok := s.meshLinkStatus(in.NodeID)
		if !ok {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeNotFound, 404, fmt.Sprintf("mesh node %q not found", in.NodeID))
		}
		return st, nil
	})

	s.RegisterMethod("mesh.links.stats", func(ctx context.Context, p kongproto.Principal, _ json.RawMessage) (any, *kongproto.APIError) {
		if !canManageDevice(p) {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "Inspecting mesh link stats requires an authenticated owner or paired device.")
		}
		return s.collectMeshLinksStats(ctx), nil
	})

	s.RegisterMethod("mesh.profile.sync", func(_ context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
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

	s.RegisterMethod("mesh.peers.reconcile", func(ctx context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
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
				s.transports.peerHub.KickPeer(target)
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
