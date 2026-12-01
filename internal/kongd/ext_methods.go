//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"fmt"
	"kong/internal/agentproto"
	"strings"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
)

func canManageExtensions(p kongproto.Principal) bool {
	return canManageDevice(p)
}

func (s *Server) registerExtensionMethods() {
	s.registerExtensionCatalogMethods()
	s.registerExtensionLifecycleMethods()
	s.registerExtensionRuntimeMethods()
	s.registerExtensionOverlayMethods()
}

func (s *Server) registerExtensionCatalogMethods() {
	s.RegisterMethod("plugin.catalog", "List installed extension bundles and the official integration catalog", false, func(ctx context.Context, _ kongproto.Principal, _ json.RawMessage) (any, *kongproto.APIError) {
		if s.extMgr == nil {
			return kongrpc.PluginCatalogOutput{Catalog: kongrpc.BuiltInExtensionCatalog()}, nil
		}
		out := s.extMgr.CatalogSnapshot(ctx)
		s.mu.Lock()
		out.Plugins = s.listPluginsLocked()
		s.mu.Unlock()
		return out, nil
	})

	s.RegisterMethod("plugin.status", "Inspect detailed status for one installed extension bundle", false, func(ctx context.Context, _ kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
		var in struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.ID) == "" {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "id is required")
		}
		st, err := s.extMgr.Status(ctx, in.ID)
		if err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeNotFound, 404, err.Error())
		}
		return st, nil
	})

	s.RegisterMethod("plugin.check_update", "Check for and apply an official Artideck update (optionally forcing a runtime restart)", false, func(ctx context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
		if !canManageExtensions(p) {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "Checking for extension updates requires an owner or local peer session.")
		}
		var in kongrpc.PluginCheckUpdateInput
		if err := json.Unmarshal(payload, &in); err != nil || agentproto.CanonicalArtideckPluginID(in.ID) != "artideck" {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "id must be artideck")
		}
		status, err := s.extMgr.Status(ctx, "artideck")
		if err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeNotFound, 404, err.Error())
		}
		if !isManagedArtideck(status.Record) {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "Update checks require enabled Artideck from the official catalog.")
		}
		if s.lifecycle.artideckUpdateContext.Err() != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeClientUnavailable, 503, "Extension update worker is shutting down.")
		}
		nextState, nextErr, trigger := s.extMgr.beginArtideckUpdateRequest(in.Force)
		if trigger {
			select {
			case s.lifecycle.artideckUpdateRequests <- struct{}{}:
			default:
			}
		}
		if nextState != "" {
			status.UpdateState = nextState
			status.UpdateError = nextErr
		}
		return status, nil
	})

	s.RegisterMethod("plugin.doctor", "Run diagnostic checks on installed extension bundles", false, func(ctx context.Context, _ kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
		var in kongrpc.PluginDoctorInput
		if len(payload) > 0 {
			_ = json.Unmarshal(payload, &in)
		}
		return s.extMgr.Doctor(ctx, strings.TrimSpace(in.ID)), nil
	})

	s.RegisterMethod("plugin.logs", "Read recent logs for an installed extension bundle", false, func(_ context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
		if !canManageExtensions(p) {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "Reading extension logs requires an owner or local peer session.")
		}
		var in kongrpc.PluginLogsInput
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.ID) == "" {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "id is required")
		}
		out, err := s.extMgr.Logs(in.ID, in.MaxBytes)
		if err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
		}
		return out, nil
	})
}

func (s *Server) registerExtensionLifecycleMethods() {
	s.RegisterMethod("plugin.install", "Install an official or signed extension bundle", true, func(ctx context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
		if !canManageExtensions(p) {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "Installing extensions requires an owner or local peer session.")
		}
		var in kongrpc.PluginInstallInput
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
		}
		if in.AllowLocal && !sameUserManagement(p) && p.Transport != "internal" {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "--allow-local requires a same-user local Unix socket connection.")
		}
		out, err := s.extMgr.Install(ctx, in)
		if err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
		}
		return out, nil
	})

	s.RegisterMethod("plugin.upgrade", "Upgrade an installed extension bundle to a newer version", true, func(ctx context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
		if !canManageExtensions(p) {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "Upgrading extensions requires an owner or local peer session.")
		}
		var in kongrpc.PluginInstallInput
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
		}
		if in.AllowLocal && !sameUserManagement(p) && p.Transport != "internal" {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "--allow-local requires a same-user local Unix socket connection.")
		}
		out, err := s.extMgr.Install(ctx, in)
		if err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
		}
		return out, nil
	})

	s.RegisterMethod("plugin.enable", "Enable an installed extension bundle", true, func(ctx context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
		if !canManageExtensions(p) {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "Managing extensions requires an owner or local peer session.")
		}
		var in struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.ID) == "" {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "id is required")
		}
		out, err := s.extMgr.SetEnabled(ctx, in.ID, true)
		if err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
		}
		return out, nil
	})

	s.RegisterMethod("plugin.disable", "Disable an installed extension bundle", true, func(ctx context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
		if !canManageExtensions(p) {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "Managing extensions requires an owner or local peer session.")
		}
		var in struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.ID) == "" {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "id is required")
		}
		out, err := s.extMgr.SetEnabled(ctx, in.ID, false)
		if err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
		}
		return out, nil
	})

	s.RegisterMethod("plugin.configure", "Update global settings or project overrides for an extension bundle", true, func(ctx context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
		if !canManageExtensions(p) {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "Configuring extensions requires an owner or local peer session.")
		}
		var in kongrpc.PluginConfigureInput
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.ID) == "" {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "id is required")
		}
		out, err := s.extMgr.Configure(ctx, in)
		if err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
		}
		return out, nil
	})

	s.RegisterMethod("plugin.uninstall", "Stop all processes and uninstall an extension bundle cleanly", true, func(ctx context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
		if !canManageExtensions(p) {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "Uninstalling extensions requires an owner or local peer session.")
		}
		var in kongrpc.PluginUninstallInput
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.ID) == "" {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "id is required")
		}
		out, err := s.extMgr.Uninstall(ctx, in)
		if err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
		}
		return out, nil
	})
}

func (s *Server) registerExtensionRuntimeMethods() {
	s.RegisterMethod("plugin.artideck_lan_link", "Issue a one-time Artideck browser link on the selected LAN", false, func(ctx context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
		if !canManageExtensions(p) {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "An authenticated Kong owner is required to issue an Artideck link.")
		}
		if s.extMgr == nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeNotSupported, 501, "extension manager unavailable")
		}
		var in kongrpc.ArtideckLANLinkInput
		if len(payload) > 0 && json.Unmarshal(payload, &in) != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "invalid Artideck link request")
		}
		out, err := s.extMgr.issueArtideckLANLink(ctx, in, isPrincipalLocal(p))
		if err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeClientUnavailable, 503, err.Error())
		}
		return out, nil
	})

	s.RegisterMethod("plugin.revoke_view_ticket", "Revoke an active isolated view ticket when its preview surface closes", false, func(_ context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
		if p.Kind == "anonymous" && !s.cfg.AllowAnonymous {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "Authentication required.")
		}
		var in kongrpc.PluginRevokeViewTicketInput
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.PluginID) == "" || strings.TrimSpace(in.Ticket) == "" {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "plugin_id and ticket are required")
		}
		id := agentproto.CanonicalArtideckPluginID(in.PluginID)
		revoked := s.extMgr.RevokeViewTicket(id, in.Ticket)
		if revoked && id == "artideck" && s.extMgr.IsWaitingForArtideckUpdate() {
			s.signalArtideckIdle()
		}
		return map[string]bool{"revoked": revoked}, nil
	})

	s.RegisterMethod("plugin.view_ticket", "Issue a short-lived isolated view ticket for /ext/<plugin-id>/*", false, func(ctx context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
		if p.Kind == "anonymous" && !s.cfg.AllowAnonymous {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "Authentication required.")
		}
		var in kongrpc.PluginIssueViewTicketInput
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.PluginID) == "" {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "plugin_id is required")
		}
		in.PluginID = agentproto.CanonicalArtideckPluginID(in.PluginID)
		if in.SidebarActionID != "" {
			out, apiErr := s.extMgr.issueSidebarViewTicket(ctx, in, p)
			if apiErr != nil {
				return nil, apiErr
			}
			return out, nil
		}
		if in.PluginID == "artideck" && p.Kind != "anonymous" {
			scope, allowed := s.extMgr.resolveArtideckPreview(in, isPrincipalLocal(p))
			if !allowed {
				return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "The artifact workspace must belong to the requested session or a registered project.")
			}
			in.ProjectRoot = scope.root
			if scope.artifact != "" {
				in.Subpath = scope.artifact
			}
			if scope.projectID != "" {
				if apiErr := s.extMgr.prepareArtideckPreview(ctx, scope, in.Subpath); apiErr != nil {
					return nil, apiErr
				}
			}
		}
		out, err := s.extMgr.IssueViewTicket(in, p)
		if err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
		}
		return out, nil
	})

	s.RegisterMethod("plugin.deliver_event", "Deliver an external review/comment event from an active extension monitor", true, func(ctx context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
		if !sameUserManagement(p) && p.Transport != "internal" {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "plugin.deliver_event requires a local Unix peer.")
		}
		var in kongrpc.PluginDeliverEventRPCInput
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
		}
		pid := agentproto.CanonicalArtideckPluginID(in.PluginID)
		if pid == "" {
			pid = agentproto.CanonicalArtideckPluginID(in.Event.PluginID)
		}
		if pid == "" {
			pid = agentproto.ArtideckPluginID
		}
		in.Event.PluginID = pid
		if s.extMgr == nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeNotSupported, 501, "extension manager unavailable")
		}
		release := s.extMgr.acquirePluginUseRLock(pid)
		defer release()
		out, err := s.extMgr.DeliverEvent(ctx, s.agent, in.Event)
		if err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
		}
		return out, nil
	})

	s.RegisterMethod("plugin.notify_artifact", "Record an artifact timeline card from an extension CLI or URL interceptor", true, func(ctx context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
		if !sameUserManagement(p) && p.Transport != "internal" {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "plugin.notify_artifact requires a local Unix peer.")
		}
		var in agentproto.NotifyArtifactInput
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
		}
		if s.extMgr == nil || s.agent == nil {
			return agentproto.NotifyArtifactOutput{}, nil
		}
		out, err := s.extMgr.NotifyArtifact(ctx, s.agent, in)
		if err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
		}
		return out, nil
	})

	s.RegisterMethod("plugin.notify_url", "Capture an intercepted browser URL from __kong_ext_open into a timeline card", true, func(ctx context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
		if !sameUserManagement(p) && p.Transport != "internal" {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "plugin.notify_url requires a local Unix peer.")
		}
		var in struct {
			URL              string `json:"url"`
			SessionID        string `json:"session_id,omitempty"`
			ProviderThreadID string `json:"provider_thread_id,omitempty"`
			ProjectRoot      string `json:"project_root,omitempty"`
		}
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
		}
		kind, slug, ok := kongproto.ParseArtideckArtifactURLInternal(in.URL, true)
		if !ok && s.extMgr != nil {
			s.extMgr.mu.RLock()
			origin := s.extMgr.artideck.lan.status.URL
			s.extMgr.mu.RUnlock()
			kind, slug, ok = kongproto.ParseArtideckLANArtifactURL(in.URL, origin)
		}
		if !ok {
			return map[string]any{"captured": false}, nil
		}
		notifyIn := agentproto.NotifyArtifactInput{
			PluginID:         "artideck",
			SessionID:        strings.TrimSpace(in.SessionID),
			ProviderThreadID: strings.TrimSpace(in.ProviderThreadID),
			ProjectRoot:      strings.TrimSpace(in.ProjectRoot),
			Artifact: agentproto.ArtifactCardMeta{
				PluginID:   "artideck",
				PluginName: "Artideck",
				Kind:       kind,
				Slug:       slug,
				Title:      fmt.Sprintf("%s/%s", kind, slug),
				Status:     "ready",
			},
		}
		if s.extMgr != nil && s.agent != nil {
			_, _ = s.extMgr.NotifyArtifact(ctx, s.agent, notifyIn)
		}
		return map[string]any{"captured": true}, nil
	})
}

func (s *Server) registerExtensionOverlayMethods() {
	s.RegisterMethod("plugin.overlay.put", "Store a non-polluting display overlay for a session TurnItem and broadcast to attached clients", true, func(_ context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
		if !canManageExtensions(p) {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "Storing plugin overlays requires an owner or paired client session.")
		}
		var in kongrpc.PluginOverlayPutInput
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
		}
		pid := strings.TrimSpace(in.PluginID)
		if pid == "" {
			pid = strings.TrimSpace(in.Overlay.PluginID)
		}
		in.Overlay.PluginID = pid
		if s.overlays == nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeNotSupported, 501, "overlay store unavailable")
		}
		sid := strings.TrimSpace(in.SessionID)
		if s.agent != nil && sid != "" {
			if _, _, ok := s.agent.FindSession(sid); !ok {
				return kongrpc.PluginOverlayPutOutput{
					Stored:    false,
					PluginID:  pid,
					SessionID: sid,
					ItemID:    strings.TrimSpace(in.ItemID),
				}, nil
			}
		}
		if err := s.overlays.Put(pid, sid, in.ItemID, in.ContentHash, in.Overlay); err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
		}
		s.emitAgentSessionEvent(agentproto.SessionEvent{
			SessionID: sid,
			ItemID:    strings.TrimSpace(in.ItemID),
			Type:      agentproto.SessionEventExtensionOverlay,
			Overlay:   in.Overlay.Clone(),
		})
		return kongrpc.PluginOverlayPutOutput{
			Stored:    true,
			PluginID:  pid,
			SessionID: sid,
			ItemID:    strings.TrimSpace(in.ItemID),
			Overlay:   in.Overlay,
		}, nil
	})

	s.RegisterMethod("plugin.overlay.get", "Look up a cached plugin overlay by content hash across sessions", true, func(_ context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
		if !canManageExtensions(p) {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "Reading plugin overlays requires an owner or paired client session.")
		}
		var in kongrpc.PluginOverlayGetInput
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
		}
		if s.overlays == nil {
			return kongrpc.PluginOverlayGetOutput{Found: false}, nil
		}
		ov, ok := s.overlays.LookupByContentHash(in.PluginID, in.ContentHash)
		if !ok {
			return kongrpc.PluginOverlayGetOutput{Found: false}, nil
		}
		return kongrpc.PluginOverlayGetOutput{
			Found:   true,
			Overlay: ov.Clone(),
		}, nil
	})
}
