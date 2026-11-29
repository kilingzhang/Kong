//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"kong/internal/agentproto"
	"strings"

	"kong/internal/kongproto"
)

type DraftGetInput struct {
	Key string `json:"key"`
}

type DraftGetOutput struct {
	Found bool                      `json:"found"`
	Draft *agentproto.ComposerDraft `json:"draft,omitempty"`
}

type DraftListOutput struct {
	Drafts map[string]agentproto.ComposerDraft `json:"drafts,omitempty"`
}

type DraftPutInput struct {
	Draft agentproto.ComposerDraft `json:"draft"`
}

type DraftPutOutput struct {
	Saved   bool                     `json:"saved"`
	Changed bool                     `json:"changed"`
	Draft   agentproto.ComposerDraft `json:"draft"`
}

type DraftDeleteInput struct {
	Key string `json:"key"`
}

type DraftDeleteOutput struct {
	Deleted bool   `json:"deleted"`
	Key     string `json:"key"`
}

func (s *Server) registerDraftMethods() {
	s.RegisterMethod("draft.list", "List all persisted server-side composer drafts.", false, func(_ context.Context, p kongproto.Principal, _ json.RawMessage) (any, *kongproto.APIError) {
		if !canManageDevice(p) {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "Reading drafts requires an authenticated owner or paired device.")
		}
		if s.agent == nil {
			return DraftListOutput{}, nil
		}
		return DraftListOutput{Drafts: s.agent.ListDrafts()}, nil
	})

	s.RegisterMethod("draft.get", "Read one persisted server-side composer draft by key.", false, func(_ context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
		if !canManageDevice(p) {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "Reading drafts requires an authenticated owner or paired device.")
		}
		var in DraftGetInput
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
		}
		key := strings.TrimSpace(in.Key)
		if key == "" {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "draft key is required")
		}
		if s.agent == nil {
			return DraftGetOutput{}, nil
		}
		d, ok := s.agent.GetDraft(key)
		if !ok {
			return DraftGetOutput{}, nil
		}
		return DraftGetOutput{Found: true, Draft: &d}, nil
	})

	s.RegisterMethod("draft.put", "Save or clear a server-side composer draft and broadcast changes.", true, func(_ context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
		if !canManageDevice(p) {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "Updating drafts requires an authenticated owner or paired device.")
		}
		var in DraftPutInput
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
		}
		if s.agent == nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeInternal, 500, "agent service unavailable")
		}
		saved, changed, err := s.agent.PutDraft(in.Draft)
		if err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
		}
		return DraftPutOutput{Saved: true, Changed: changed, Draft: saved}, nil
	})

	s.RegisterMethod("draft.delete", "Delete a persisted server-side composer draft by key.", true, func(_ context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
		if !canManageDevice(p) {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "Deleting drafts requires an authenticated owner or paired device.")
		}
		var in DraftDeleteInput
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
		}
		key := strings.TrimSpace(in.Key)
		if key == "" {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "draft key is required")
		}
		if s.agent == nil {
			return DraftDeleteOutput{Key: key}, nil
		}
		deleted, err := s.agent.DeleteDraft(key)
		if err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeInternal, 500, err.Error())
		}
		return DraftDeleteOutput{Deleted: deleted, Key: key}, nil
	})
}
