//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"

	"kong/internal/agentproto"
)

// A Bot's mode is its chat's, one of the modes every chat has, and everything
// the Bot runs follows it. The engine holds it up as it does for any chat. What
// the engine asks becomes a card of the Bot (bots_approvals.go).

// botModes are the modes the user can pick for a Bot.
var botModes = []string{
	agentproto.RuntimeModeFullAccess, agentproto.RuntimeModeAuto,
	agentproto.RuntimeModeWorkspaceWrite, agentproto.RuntimeModeReadOnly,
}

// shareBotMode gives the Bot's other sessions the mode of its chat. The chats
// of a Workflow run have the mode their run began with, and a reviewer only
// reads: a stricter mode counts for them at once, a looser one never.
func (s *Service) shareBotMode(chat agentproto.Session) {
	if !chat.IsBotChat() || chat.BotID == "" {
		return
	}
	for _, other := range s.store.Snapshot().Sessions {
		if other.BotID != chat.BotID || other.ID == chat.ID || other.RuntimeMode == chat.RuntimeMode {
			continue
		}
		if other.Lineage.Kind != agentproto.LineageKindFlowNode || agentproto.RuntimeModeRank(chat.RuntimeMode) < agentproto.RuntimeModeRank(other.RuntimeMode) {
			s.setBotSessionMode(other.ID, chat.RuntimeMode)
		}
	}
	s.tellWorkComputers(agentproto.BotChanged{BotID: chat.BotID, RuntimeMode: chat.RuntimeMode})
}

func (s *Service) setBotSessionMode(sessionID, mode string) {
	updated, snap, err := s.store.UpdateSession(sessionID, func(st *agentproto.Session) { st.RuntimeMode = mode })
	if err != nil {
		s.diagEvent("agent", "bots.mode_failed", map[string]any{"session_id": sessionID, "error": err.Error()})
		return
	}
	s.notifyIndexChanged(snap)
	s.retargetQueuedTurnSelection(sessionID, updated.EffectiveUserSelection(), mode)
}

// leaveReviewedMode moves the sessions an older Kong ran under its own Auto Review to
// a mode: Auto when the user had that review on and the agent has a reviewer of
// its own, Workspace write when it has none, and Full access otherwise.
func (s *Service) leaveReviewedMode(metaJSON string) {
	var was struct {
		Review struct {
			On bool `json:"on"`
		} `json:"review"`
	}
	_ = json.Unmarshal([]byte(metaJSON), &was)
	for _, sess := range s.store.Snapshot().Sessions {
		if sess.BotID == "" || sess.RuntimeMode != agentproto.RuntimeModeReviewed {
			continue
		}
		mode := agentproto.RuntimeModeFullAccess
		if was.Review.On {
			mode = agentproto.RuntimeModeWorkspaceWrite
			switch agentproto.EngineForProfile(sess.EffectiveUserSelection()) {
			case agentproto.EngineCodex, agentproto.EngineClaude:
				mode = agentproto.RuntimeModeAuto
			}
		}
		s.setBotSessionMode(sess.ID, mode)
	}
}

// botMustAsk reports a session of a Bot whose engine has to ask Kong before it
// acts, because the user does not let Bots use its computer by themselves.
// Read only asks by itself and changes nothing.
func (s *Service) botMustAsk(ctx context.Context, sess agentproto.Session) bool {
	if s.bots == nil || sess.BotID == "" || agentproto.NormalizeRuntimeMode(sess.RuntimeMode) == agentproto.RuntimeModeReadOnly {
		return false
	}
	c, err := s.findComputer("")
	if err != nil {
		return false
	}
	access, err := s.accessTo(ctx, c)
	switch {
	case err != nil:
		return false
	case askedWhenStarted(sess):
		return access == agentproto.BotsNever
	}
	return access != agentproto.BotsFree
}

// askedWhenStarted reports a session on a computer other than the Bot's own.
// The user was asked about that computer when the session started, so only a
// no counts from then on.
func askedWhenStarted(sess agentproto.Session) bool {
	return sess.BotHost != ""
}
