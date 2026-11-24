//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"kong/internal/agentsvc"
)

func canManageExtensions(p Principal) bool {
	if sameUserManagement(p) || p.Transport == "internal" {
		return true
	}
	switch p.Admission {
	case AdmissionTailscaleOwner, AdmissionPairedBearer:
		return true
	default:
		return false
	}
}

func (s *Server) registerExtensionMethods() {
	s.RegisterMethod("plugin.catalog", "List installed extension bundles and the official integration catalog", false, func(ctx context.Context, _ Principal, _ json.RawMessage) (any, *APIError) {
		if s.extMgr == nil {
			return PluginCatalogOutput{Catalog: BuiltInExtensionCatalog()}, nil
		}
		out := s.extMgr.CatalogSnapshot(ctx)
		s.mu.Lock()
		out.Plugins = s.listPluginsLocked()
		s.mu.Unlock()
		return out, nil
	})

	s.RegisterMethod("plugin.status", "Inspect detailed status for one installed extension bundle", false, func(ctx context.Context, _ Principal, payload json.RawMessage) (any, *APIError) {
		var in struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.ID) == "" {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "id is required")
		}
		st, err := s.extMgr.Status(ctx, in.ID)
		if err != nil {
			return nil, NewAPIError(ErrCodeNotFound, 404, err.Error())
		}
		return st, nil
	})

	s.RegisterMethod("plugin.check_update", "Check for and apply an official Ryugi update when idle", false, func(ctx context.Context, p Principal, payload json.RawMessage) (any, *APIError) {
		if !canManageExtensions(p) {
			return nil, NewAPIError(ErrCodeRefused, 403, "Checking for extension updates requires an owner or local peer session.")
		}
		var in struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.ID) != "ryugi" {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "id must be ryugi")
		}
		status, err := s.extMgr.Status(ctx, "ryugi")
		if err != nil {
			return nil, NewAPIError(ErrCodeNotFound, 404, err.Error())
		}
		if !isManagedRyugi(status.Record) {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "Update checks require enabled Ryugi from the official catalog.")
		}
		if s.ryugiUpdateContext.Err() != nil {
			return nil, NewAPIError(ErrCodeClientUnavailable, 503, "Extension update worker is shutting down.")
		}
		if status.UpdateState != "checking" && status.UpdateState != "applying" {
			select {
			case s.ryugiUpdateRequests <- struct{}{}:
			default:
			}
			status.UpdateState = "checking"
			status.UpdateError = ""
		}
		return status, nil
	})

	s.RegisterMethod("plugin.install", "Install an official or signed extension bundle", true, func(ctx context.Context, p Principal, payload json.RawMessage) (any, *APIError) {
		if !canManageExtensions(p) {
			return nil, NewAPIError(ErrCodeRefused, 403, "Installing extensions requires an owner or local peer session.")
		}
		var in PluginInstallInput
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
		}
		if in.AllowLocal && !sameUserManagement(p) && p.Transport != "internal" {
			return nil, NewAPIError(ErrCodeRefused, 403, "--allow-local requires a same-user local Unix socket connection.")
		}
		out, err := s.extMgr.Install(ctx, in)
		if err != nil {
			return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
		}
		return out, nil
	})

	s.RegisterMethod("plugin.upgrade", "Upgrade an installed extension bundle to a newer version", true, func(ctx context.Context, p Principal, payload json.RawMessage) (any, *APIError) {
		if !canManageExtensions(p) {
			return nil, NewAPIError(ErrCodeRefused, 403, "Upgrading extensions requires an owner or local peer session.")
		}
		var in PluginInstallInput
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
		}
		if in.AllowLocal && !sameUserManagement(p) && p.Transport != "internal" {
			return nil, NewAPIError(ErrCodeRefused, 403, "--allow-local requires a same-user local Unix socket connection.")
		}
		out, err := s.extMgr.Install(ctx, in)
		if err != nil {
			return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
		}
		return out, nil
	})

	s.RegisterMethod("plugin.rollback", "Roll back an installed extension bundle to its previous version", true, func(ctx context.Context, p Principal, payload json.RawMessage) (any, *APIError) {
		if !canManageExtensions(p) {
			return nil, NewAPIError(ErrCodeRefused, 403, "Rolling back extensions requires an owner or local peer session.")
		}
		var in PluginRollbackInput
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.ID) == "" {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "id is required")
		}
		out, err := s.extMgr.Rollback(ctx, in.ID)
		if err != nil {
			return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
		}
		return out, nil
	})

	s.RegisterMethod("plugin.enable", "Enable an installed extension bundle", true, func(ctx context.Context, p Principal, payload json.RawMessage) (any, *APIError) {
		if !canManageExtensions(p) {
			return nil, NewAPIError(ErrCodeRefused, 403, "Managing extensions requires an owner or local peer session.")
		}
		var in struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.ID) == "" {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "id is required")
		}
		out, err := s.extMgr.SetEnabled(ctx, in.ID, true)
		if err != nil {
			return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
		}
		return out, nil
	})

	s.RegisterMethod("plugin.disable", "Disable an installed extension bundle", true, func(ctx context.Context, p Principal, payload json.RawMessage) (any, *APIError) {
		if !canManageExtensions(p) {
			return nil, NewAPIError(ErrCodeRefused, 403, "Managing extensions requires an owner or local peer session.")
		}
		var in struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.ID) == "" {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "id is required")
		}
		out, err := s.extMgr.SetEnabled(ctx, in.ID, false)
		if err != nil {
			return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
		}
		return out, nil
	})

	s.RegisterMethod("plugin.configure", "Update global settings or project overrides for an extension bundle", true, func(ctx context.Context, p Principal, payload json.RawMessage) (any, *APIError) {
		if !canManageExtensions(p) {
			return nil, NewAPIError(ErrCodeRefused, 403, "Configuring extensions requires an owner or local peer session.")
		}
		var in PluginConfigureInput
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.ID) == "" {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "id is required")
		}
		out, err := s.extMgr.Configure(ctx, in)
		if err != nil {
			return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
		}
		return out, nil
	})

	s.RegisterMethod("plugin.uninstall", "Stop all processes and uninstall an extension bundle cleanly", true, func(ctx context.Context, p Principal, payload json.RawMessage) (any, *APIError) {
		if !canManageExtensions(p) {
			return nil, NewAPIError(ErrCodeRefused, 403, "Uninstalling extensions requires an owner or local peer session.")
		}
		var in PluginUninstallInput
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.ID) == "" {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "id is required")
		}
		out, err := s.extMgr.Uninstall(ctx, in)
		if err != nil {
			return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
		}
		return out, nil
	})

	s.RegisterMethod("plugin.doctor", "Run diagnostic checks on installed extension bundles", false, func(ctx context.Context, _ Principal, payload json.RawMessage) (any, *APIError) {
		var in PluginDoctorInput
		if len(payload) > 0 {
			_ = json.Unmarshal(payload, &in)
		}
		return s.extMgr.Doctor(ctx, strings.TrimSpace(in.ID)), nil
	})

	s.RegisterMethod("plugin.logs", "Read recent logs for an installed extension bundle", false, func(_ context.Context, p Principal, payload json.RawMessage) (any, *APIError) {
		if !canManageExtensions(p) {
			return nil, NewAPIError(ErrCodeRefused, 403, "Reading extension logs requires an owner or local peer session.")
		}
		var in PluginLogsInput
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.ID) == "" {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "id is required")
		}
		out, err := s.extMgr.Logs(in.ID, in.MaxBytes)
		if err != nil {
			return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
		}
		return out, nil
	})

	s.RegisterMethod("plugin.view_ticket", "Issue a short-lived isolated view ticket for /ext/<plugin-id>/*", false, func(ctx context.Context, p Principal, payload json.RawMessage) (any, *APIError) {
		if p.Kind == "anonymous" && !s.cfg.AllowAnonymous {
			return nil, NewAPIError(ErrCodeRefused, 403, "Authentication required.")
		}
		var in PluginIssueViewTicketInput
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.PluginID) == "" {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "plugin_id is required")
		}
		if strings.TrimSpace(in.PluginID) == "ryugi" && p.Kind != "anonymous" {
			session, project, projectRoot, allowed := s.extMgr.resolveRyugiPreview(in, sameUserManagement(p) || p.Transport == "internal")
			if !allowed {
				return nil, NewAPIError(ErrCodeRefused, 403, "The artifact workspace must belong to the requested session or a registered project.")
			}
			in.ProjectRoot = projectRoot
			if session.ID != "" {
				if err := s.extMgr.prepareRyugiPreview(ctx, session, project, projectRoot, in.Subpath); err != nil {
					return nil, NewAPIError(ErrCodeClientUnavailable, 503, err.Error())
				}
			}
		}
		out, err := s.extMgr.IssueViewTicket(in, p)
		if err != nil {
			return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
		}
		return out, nil
	})

	s.RegisterMethod("plugin.deliver_event", "Deliver an external review/comment event from an active extension monitor", true, func(ctx context.Context, p Principal, payload json.RawMessage) (any, *APIError) {
		if !sameUserManagement(p) && p.Transport != "internal" {
			return nil, NewAPIError(ErrCodeRefused, 403, "plugin.deliver_event requires a local Unix peer.")
		}
		var in PluginDeliverEventRPCInput
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
		}
		pid := strings.TrimSpace(in.PluginID)
		if pid == "" {
			pid = strings.TrimSpace(in.Event.PluginID)
		}
		if pid == "" {
			pid = "ryugi"
		}
		in.Event.PluginID = pid
		if s.extMgr == nil {
			return nil, NewAPIError(ErrCodeNotSupported, 501, "extension manager unavailable")
		}
		if pid == "ryugi" {
			s.extMgr.ryugiUseMu.RLock()
			defer s.extMgr.ryugiUseMu.RUnlock()
		}
		out, err := s.extMgr.DeliverEvent(ctx, s.agent, in.Event)
		if err != nil {
			return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
		}
		return out, nil
	})

	s.RegisterMethod("plugin.notify_artifact", "Record an artifact timeline card from an extension CLI or URL interceptor", true, func(ctx context.Context, p Principal, payload json.RawMessage) (any, *APIError) {
		if !sameUserManagement(p) && p.Transport != "internal" {
			return nil, NewAPIError(ErrCodeRefused, 403, "plugin.notify_artifact requires a local Unix peer.")
		}
		var in agentsvc.NotifyArtifactInput
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
		}
		if s.extMgr == nil || s.agent == nil {
			return agentsvc.NotifyArtifactOutput{}, nil
		}
		out, err := s.extMgr.NotifyArtifact(ctx, s.agent, in)
		if err != nil {
			return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
		}
		return out, nil
	})

	s.RegisterMethod("plugin.notify_url", "Capture an intercepted browser URL from __kong_ext_open into a timeline card", true, func(ctx context.Context, p Principal, payload json.RawMessage) (any, *APIError) {
		if !sameUserManagement(p) && p.Transport != "internal" {
			return nil, NewAPIError(ErrCodeRefused, 403, "plugin.notify_url requires a local Unix peer.")
		}
		var in struct {
			URL         string `json:"url"`
			SessionID   string `json:"session_id,omitempty"`
			ProjectRoot string `json:"project_root,omitempty"`
		}
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
		}
		kind, slug, ok := parseRyugiArtifactURL(in.URL, true)
		if !ok {
			return map[string]any{"captured": false}, nil
		}
		notifyIn := agentsvc.NotifyArtifactInput{
			PluginID:    "ryugi",
			SessionID:   strings.TrimSpace(in.SessionID),
			ProjectRoot: strings.TrimSpace(in.ProjectRoot),
			Artifact: agentsvc.ArtifactCardMeta{
				PluginID:   "ryugi",
				PluginName: "Ryugi",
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

	s.RegisterMethod("plugin.overlay.put", "Store a non-polluting display overlay for a session TurnItem and broadcast to attached clients", true, func(_ context.Context, p Principal, payload json.RawMessage) (any, *APIError) {
		if !canManageExtensions(p) {
			return nil, NewAPIError(ErrCodeRefused, 403, "Storing plugin overlays requires an owner or paired client session.")
		}
		var in PluginOverlayPutInput
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
		}
		pid := strings.TrimSpace(in.PluginID)
		if pid == "" {
			pid = strings.TrimSpace(in.Overlay.PluginID)
		}
		in.Overlay.PluginID = pid
		if s.overlays == nil {
			return nil, NewAPIError(ErrCodeNotSupported, 501, "overlay store unavailable")
		}
		sid := strings.TrimSpace(in.SessionID)
		if s.agent != nil && sid != "" {
			if _, _, ok := s.agent.FindSession(sid); !ok {
				return PluginOverlayPutOutput{
					Stored:    false,
					PluginID:  pid,
					SessionID: sid,
					ItemID:    strings.TrimSpace(in.ItemID),
				}, nil
			}
		}
		if err := s.overlays.Put(pid, sid, in.ItemID, in.ContentHash, in.Overlay); err != nil {
			return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
		}
		s.emitAgentSessionEvent(agentsvc.SessionEvent{
			SessionID: sid,
			ItemID:    strings.TrimSpace(in.ItemID),
			Type:      agentsvc.SessionEventExtensionOverlay,
			Overlay:   in.Overlay.Clone(),
		})
		return PluginOverlayPutOutput{
			Stored:    true,
			PluginID:  pid,
			SessionID: sid,
			ItemID:    strings.TrimSpace(in.ItemID),
			Overlay:   in.Overlay,
		}, nil
	})

	s.RegisterMethod("plugin.overlay.get", "Look up a cached plugin overlay by content hash across sessions", true, func(_ context.Context, p Principal, payload json.RawMessage) (any, *APIError) {
		if !canManageExtensions(p) {
			return nil, NewAPIError(ErrCodeRefused, 403, "Reading plugin overlays requires an owner or paired client session.")
		}
		var in PluginOverlayGetInput
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
		}
		if s.overlays == nil {
			return PluginOverlayGetOutput{Found: false}, nil
		}
		ov, ok := s.overlays.LookupByContentHash(in.PluginID, in.ContentHash)
		if !ok {
			return PluginOverlayGetOutput{Found: false}, nil
		}
		return PluginOverlayGetOutput{
			Found:   true,
			Overlay: ov.Clone(),
		}, nil
	})
}
