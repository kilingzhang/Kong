//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"strings"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
)

func overlayStoreHasNewerThanKnown(overlays *OverlayStore, sessionID string, known []agentproto.KnownTurnFingerprint) bool {
	if overlays == nil || len(known) == 0 {
		return false
	}
	serverMax := overlays.SessionMaxOverlayUpdatedAtMs(sessionID)
	if serverMax <= 0 {
		return false
	}
	var clientMax int64
	hasVersion := false
	for _, kt := range known {
		if kt.OverlayVersion == nil {
			continue
		}
		hasVersion = true
		if *kt.OverlayVersion > clientMax {
			clientMax = *kt.OverlayVersion
		}
	}
	return hasVersion && serverMax > clientMax
}

func (s *Server) hydrateSessionWithOverlaysAndKnownTurns(
	ctx context.Context,
	sessionID string,
	known []agentproto.KnownTurnFingerprint,
) (agentproto.HydrateResult, error) {
	skipPaginatedPrefix := overlayStoreHasNewerThanKnown(s.overlays, sessionID, known)
	var hydrateOverlays func([]agentproto.HydrateTurn)
	if s.overlays != nil {
		hydrateOverlays = func(turns []agentproto.HydrateTurn) {
			s.overlays.HydrateTurns(sessionID, turns)
		}
	}
	hyd, err := s.agent.HydrateSessionWithKnownTurnsAndOverlays(ctx, sessionID, known, skipPaginatedPrefix, hydrateOverlays)
	if err != nil {
		return hyd, err
	}
	s.hydrateResultExtras(sessionID, &hyd)
	return hyd, nil
}

func (s *Server) hydrateResultExtras(sessionID string, hyd *agentproto.HydrateResult) {
	if s == nil || hyd == nil {
		return
	}
	if s.overlays != nil {
		s.overlays.HydratePendingRequests(sessionID, hyd.PendingRequests)
		s.overlays.HydrateAnsweredInputs(sessionID, hyd.AnsweredInputs)
	}
	if s.translator != nil && len(hyd.PendingRequests) > 0 && s.translator.sessionTranslationEligible(sessionID) {
		for _, req := range hyd.PendingRequests {
			if req.ExtensionOverlays[kongrpc.TranslationPluginID] == nil {
				s.translator.TranslatePendingRequestAsync(req, false)
			}
		}
	}
}

func (s *Server) dispatchAgentSessionHydrateMethod(ctx context.Context, caller *clientState, method string, payload json.RawMessage) (json.RawMessage, *kongproto.APIError) {
	switch method {
	case "agent.session.attach":
		var in struct {
			SessionID   string                            `json:"session_id"`
			Hydrate     bool                              `json:"hydrate"`
			AfterSeq    *uint64                           `json:"after_seq"`
			BatchReplay bool                              `json:"batch_replay"`
			KnownTurns  []agentproto.KnownTurnFingerprint `json:"known_turns,omitempty"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "session_id is required")
		}
		sess, found := s.findActiveSession(in.SessionID)
		if !found {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeNotFound, 404, agentsvc.ErrSessionNotFound.Error())
		}
		if !in.Hydrate && !overlayStoreHasNewerThanKnown(s.overlays, in.SessionID, in.KnownTurns) {
			var goalCopy *agentproto.GoalState
			if sess.Schedulers.Goal != nil {
				goalCopy = sess.Schedulers.Goal.Clone()
			}
			turnDiff := s.agent.TurnDiffForSession(in.SessionID)
			warnings := s.agent.WarningsForSession(in.SessionID)
			modelReroute := s.agent.ModelRerouteForSession(in.SessionID)
			if in.AfterSeq != nil {
				replayed, lastSeq, ok := s.attachAndReplayAgentSession(caller, in.SessionID, *in.AfterSeq, in.BatchReplay)
				if ok {
					var respEvents []agentproto.SessionEvent
					if caller == nil || !in.BatchReplay {
						respEvents = replayed
					}
					hyd := agentproto.HydrateResult{
						Session:             sess,
						Replayed:            true,
						ReplayedEvents:      respEvents,
						ActiveTurnID:        s.agent.ActiveTurnID(in.SessionID),
						PendingRequests:     s.agent.PendingRequests(in.SessionID),
						AnsweredInputs:      s.agent.AnsweredInputsForSession(in.SessionID),
						QueuedTurns:         s.agent.QueuedTurns(in.SessionID),
						PendingSystemEvents: s.agent.PendingSystemEvents(in.SessionID),
						TokenUsage:          s.agent.TokenUsageForSession(in.SessionID),
						TurnDiff:            turnDiff,
						Goal:                goalCopy,
						Warnings:            warnings,
						ModelReroute:        modelReroute,
						LastSeq:             lastSeq,
						PromptSuggestion:    s.agent.PromptSuggestionForAttach(in.SessionID),
					}
					s.hydrateResultExtras(in.SessionID, &hyd)
					return marshalResp(hyd)
				}
				// Replay ring overflowed or restarted; fall through to full HydrateSession so no items are lost.
			} else {
				if caller != nil {
					s.attachAgentSession(caller, in.SessionID)
				}
				hyd := agentproto.HydrateResult{
					Session:             sess,
					ActiveTurnID:        s.agent.ActiveTurnID(in.SessionID),
					PendingRequests:     s.agent.PendingRequests(in.SessionID),
					AnsweredInputs:      s.agent.AnsweredInputsForSession(in.SessionID),
					QueuedTurns:         s.agent.QueuedTurns(in.SessionID),
					PendingSystemEvents: s.agent.PendingSystemEvents(in.SessionID),
					TokenUsage:          s.agent.TokenUsageForSession(in.SessionID),
					TurnDiff:            turnDiff,
					Goal:                goalCopy,
					Warnings:            warnings,
					ModelReroute:        modelReroute,
					LastSeq:             s.agent.SessionLastSeq(in.SessionID),
					PromptSuggestion:    s.agent.PromptSuggestionForAttach(in.SessionID),
				}
				s.hydrateResultExtras(in.SessionID, &hyd)
				return marshalResp(hyd)
			}
		} else if caller != nil {
			s.attachAgentSession(caller, in.SessionID)
		}
		hyd, err := s.hydrateSessionWithOverlaysAndKnownTurns(ctx, in.SessionID, in.KnownTurns)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(hyd)

	case "agent.session.refresh":
		var in struct {
			SessionID  string                            `json:"session_id"`
			KnownTurns []agentproto.KnownTurnFingerprint `json:"known_turns,omitempty"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "session_id is required")
		}
		if _, found := s.findActiveSession(in.SessionID); !found {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeNotFound, 404, agentsvc.ErrSessionNotFound.Error())
		}
		if caller != nil {
			s.attachAgentSession(caller, in.SessionID)
		}
		hyd, err := s.hydrateSessionWithOverlaysAndKnownTurns(ctx, in.SessionID, in.KnownTurns)
		if err != nil {
			return nil, mapAgentError(err)
		}
		return marshalResp(hyd)

	case "agent.session.older_turns":
		var in struct {
			SessionID    string `json:"session_id"`
			BeforeTurnID string `json:"before_turn_id"`
			BeforeItemID string `json:"before_item_id"` // set for one turn's earlier steps
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "session_id is required")
		}
		var resp agentproto.OlderTurnsResult
		var err error
		if in.BeforeItemID != "" {
			resp, err = s.agent.LoadEarlierSteps(ctx, in.SessionID, in.BeforeTurnID, in.BeforeItemID)
		} else {
			resp, err = s.agent.LoadOlderTurns(ctx, in.SessionID, in.BeforeTurnID)
		}
		if err != nil {
			return nil, mapAgentError(err)
		}
		if s.overlays != nil {
			s.overlays.HydrateTurns(in.SessionID, resp.Turns)
		}
		return marshalResp(resp)
	default:
		return nil, errAgentMethodUnhandled
	}
}
