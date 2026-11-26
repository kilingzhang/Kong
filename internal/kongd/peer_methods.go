//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
)

func (s *Server) registerPeerMethods() {
	s.RegisterMethod("mesh.nodes.list", "Return all nodes visible across the interconnected server mesh along with live or cached session indexes.", false, func(_ context.Context, p Principal, _ json.RawMessage) (any, *APIError) {
		if !canManageDevice(p) {
			return nil, NewAPIError(ErrCodeRefused, 403, "Listing mesh nodes requires an authenticated owner or paired device.")
		}
		return MeshNodesListOutput{
			IngressHostID: s.hostID,
			Nodes:         s.peerHub.MeshNodes(sameUserManagement(p)),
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
		if changed && !in.Forwarded && s.peerHub != nil {
			s.peerHub.BroadcastMeshProfile(merged)
		}
		return MeshProfileSyncOutput{Profile: merged, Changed: changed}, nil
	})

	s.RegisterMethod("mesh.peers.reconcile", "Reconcile server-to-server mesh peer connections immediately.", true, func(_ context.Context, p Principal, _ json.RawMessage) (any, *APIError) {
		if !canManageDevice(p) {
			return nil, NewAPIError(ErrCodeRefused, 403, "Reconciling mesh peers requires an authenticated owner or paired device.")
		}
		if s.peerHub != nil {
			s.peerHub.Reconcile()
		}
		return MeshNodesListOutput{
			IngressHostID: s.hostID,
			Nodes:         s.peerHub.MeshNodes(sameUserManagement(p)),
		}, nil
	})
}
