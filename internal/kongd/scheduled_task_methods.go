//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"io"
	"kong/internal/agentproto"
	"net/http"
	"net/url"
	"strings"

	"kong/internal/agentsvc"
	"kong/internal/kongproto"
)

const (
	webhookMaxBodyBytes = 1024 * 1024 // 1 MiB
	webhookOutcomeHdr   = "X-Kong-Hook-Outcome"
)

func (s *Server) dispatchScheduledTaskMethod(ctx context.Context, method string, payload json.RawMessage) (json.RawMessage, *kongproto.APIError) {
	if s.agent == nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeInternal, 500, "agent service unavailable")
	}
	switch method {
	case "agent.scheduled_tasks.list":
		return marshalResp(s.agent.ListScheduledTasks())

	case "agent.scheduled_tasks.upsert":
		var in agentproto.ScheduledTaskUpsertInput
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
		}
		task, err := s.agent.UpsertScheduledTask(ctx, in)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(map[string]any{"task": task})

	case "agent.scheduled_tasks.set_enabled":
		var in agentproto.ScheduledTaskSetEnabledInput
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
		}
		task, err := s.agent.SetScheduledTaskEnabled(in)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(map[string]any{"task": task})

	case "agent.scheduled_tasks.delete":
		var in agentproto.ScheduledTaskDeleteInput
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.ID) == "" {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "id is required")
		}
		if err := s.agent.DeleteScheduledTask(in.ID); err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(map[string]any{"id": strings.TrimSpace(in.ID)})

	case "agent.scheduled_tasks.run_now":
		var in agentproto.ScheduledTaskRunNowInput
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.ID) == "" {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "id is required")
		}
		res, err := s.agent.RunScheduledTaskNow(ctx, in.ID)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(res)

	case "agent.scheduled_tasks.rotate_webhook_token":
		var in agentproto.ScheduledTaskRotateWebhookTokenInput
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.ID) == "" {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "id is required")
		}
		task, err := s.agent.RotateScheduledTaskWebhookToken(in.ID)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(map[string]any{"task": task})

	case "agent.scheduled_tasks.webhook_deliveries.list":
		var in agentproto.ScheduledTaskListWebhookDeliveriesInput
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.ID) == "" {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "id is required")
		}
		res, err := s.agent.ListScheduledTaskWebhookDeliveries(in.ID)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(res)

	case "agent.scheduled_tasks.webhook_deliveries.get":
		var in agentproto.ScheduledTaskGetWebhookDeliveryInput
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.ID) == "" || strings.TrimSpace(in.DeliveryID) == "" {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "id and delivery_id are required")
		}
		res, err := s.agent.GetScheduledTaskWebhookDelivery(in.ID, in.DeliveryID)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(res)

	case "agent.scheduled_tasks.webhook_deliveries.delete":
		var in agentproto.ScheduledTaskDeleteWebhookDeliveriesInput
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.ID) == "" {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "id is required")
		}
		hasTargets := in.All || strings.TrimSpace(in.DeliveryID) != ""
		if !hasTargets {
			for _, id := range in.DeliveryIDs {
				if strings.TrimSpace(id) != "" {
					hasTargets = true
					break
				}
			}
		}
		if !hasTargets {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "delivery_id, delivery_ids, or all is required")
		}
		res, err := s.agent.DeleteScheduledTaskWebhookDeliveries(in)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(res)

	default:
		return nil, kongproto.NewAPIError(kongproto.ErrCodeMethodNotFound, 404, "unknown scheduled task method")
	}
}

func (s *Server) scheduledTaskWebhookBaseURL() string {
	s.mu.Lock()
	listeners := append([]kongproto.ListenerInfo(nil), s.listeners...)
	s.mu.Unlock()
	for _, ln := range listeners {
		ep := strings.TrimSpace(ln.Endpoint)
		if strings.HasPrefix(ep, "https://") || strings.HasPrefix(ep, "http://") {
			return strings.TrimRight(ep, "/")
		}
		for _, addr := range ln.Addresses {
			addr = strings.TrimSpace(addr)
			if strings.HasPrefix(addr, "https://") || strings.HasPrefix(addr, "http://") {
				return strings.TrimRight(addr, "/")
			}
		}
	}
	return ""
}

func writeWebhookJSON(w http.ResponseWriter, status int, outcome string, body map[string]string, extraHeaders map[string]string) {
	for k, v := range extraHeaders {
		w.Header().Set(k, v)
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set(webhookOutcomeHdr, outcome)
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

// handleScheduledTaskWebhook serves /api/hooks/{hookId}/{token} for GET, POST, PUT, PATCH.
// Authentication is performed by the constant-time URL token and optional HMAC-SHA256 signature.
// A bot routine's address may also leave the token out and send it as a bearer token.
func (s *Server) handleScheduledTaskWebhook(w http.ResponseWriter, r *http.Request) {
	if s.agent == nil {
		writeWebhookJSON(w, http.StatusInternalServerError, "error", map[string]string{"error": "internal_error"}, nil)
		return
	}
	switch r.Method {
	case http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch:
	default:
		writeWebhookJSON(w, http.StatusMethodNotAllowed, "method_not_allowed", map[string]string{"error": "method_not_allowed"}, map[string]string{
			"Allow": "GET, POST, PUT, PATCH",
		})
		return
	}

	rest := strings.TrimPrefix(r.URL.Path, "/api/hooks/")
	parts := strings.SplitN(rest, "/", 2)
	if len(parts) == 1 {
		if bearer, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); ok {
			parts = append(parts, strings.TrimSpace(bearer))
		}
	}
	if len(parts) != 2 || strings.TrimSpace(parts[0]) == "" || strings.TrimSpace(parts[1]) == "" || strings.Contains(parts[1], "/") {
		writeWebhookJSON(w, http.StatusNotFound, "not_found", map[string]string{"error": "hook_not_found"}, nil)
		return
	}
	hookID, err := url.PathUnescape(parts[0])
	if err != nil || strings.TrimSpace(hookID) == "" {
		writeWebhookJSON(w, http.StatusNotFound, "not_found", map[string]string{"error": "hook_not_found"}, nil)
		return
	}
	token := parts[1]

	if r.ContentLength > webhookMaxBodyBytes {
		writeWebhookJSON(w, http.StatusRequestEntityTooLarge, "body_too_large", map[string]string{"error": "body_too_large"}, nil)
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, webhookMaxBodyBytes+1))
	if err != nil {
		writeWebhookJSON(w, http.StatusRequestEntityTooLarge, "body_too_large", map[string]string{"error": "body_too_large_or_unreadable"}, nil)
		return
	}
	if len(body) > webhookMaxBodyBytes {
		writeWebhookJSON(w, http.StatusRequestEntityTooLarge, "body_too_large", map[string]string{"error": "body_too_large"}, nil)
		return
	}

	headers := make(map[string]string, len(r.Header))
	for name, vals := range r.Header {
		if len(vals) > 0 {
			headers[strings.ToLower(name)] = strings.Join(vals, ", ")
		}
	}

	req := agentsvc.WebhookRequest{
		Method:   r.Method,
		Path:     "/api/hooks/" + url.PathEscape(hookID),
		Query:    r.URL.RawQuery,
		Headers:  headers,
		BodyText: string(body),
	}
	if status, found := s.agent.TriggerFlowWebhook(r.Context(), hookID, token, req); found {
		outcome := map[int]string{http.StatusAccepted: "accepted", http.StatusUnauthorized: "unauthorized", http.StatusGone: "over", http.StatusTooManyRequests: "rate_limited"}[status]
		if outcome == "" {
			outcome = "error"
		}
		writeWebhookJSON(w, status, outcome, map[string]string{"outcome": outcome}, nil)
		return
	}
	if status, found := s.agent.TriggerBotWebhook(hookID, token, req); found {
		outcome := map[int]string{http.StatusAccepted: "accepted", http.StatusUnauthorized: "unauthorized", http.StatusConflict: "paused"}[status]
		if outcome == "" {
			outcome = "rate_limited"
		}
		writeWebhookJSON(w, status, outcome, map[string]string{"outcome": outcome}, nil)
		return
	}
	res, err := s.agent.TriggerScheduledTaskWebhook(r.Context(), agentsvc.WebhookTriggerRequest{
		WebhookRequest: req,
		HookID:         hookID,
		Token:          token,
		Body:           body,
	})
	if err != nil {
		writeWebhookJSON(w, http.StatusInternalServerError, "error", map[string]string{"error": "internal_error"}, nil)
		return
	}

	switch res.Tag {
	case "accepted":
		writeWebhookJSON(w, http.StatusAccepted, res.Outcome, map[string]string{"delivery_id": res.DeliveryID, "outcome": res.Outcome}, nil)
	case "not_found":
		writeWebhookJSON(w, http.StatusNotFound, "not_found", map[string]string{"error": "hook_not_found"}, nil)
	case "rejected_signature":
		writeWebhookJSON(w, http.StatusUnauthorized, "rejected_signature", map[string]string{"error": "invalid_signature"}, nil)
	case "disabled":
		writeWebhookJSON(w, http.StatusConflict, "disabled", map[string]string{"error": "hook_disabled"}, nil)
	case "rate_limited":
		outcome := res.Outcome
		if outcome == "" {
			outcome = "rate_limited"
		}
		writeWebhookJSON(w, http.StatusTooManyRequests, outcome, map[string]string{"error": outcome}, nil)
	case "expired":
		writeWebhookJSON(w, http.StatusGone, "expired", map[string]string{"error": "delivery_too_old"}, nil)
	default:
		writeWebhookJSON(w, http.StatusInternalServerError, "error", map[string]string{"error": "internal_error"}, nil)
	}
}
