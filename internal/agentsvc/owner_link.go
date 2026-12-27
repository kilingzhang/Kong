//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"kong/internal/agentproto"
)

// The owner link joins a chat to the hive, the run, or the Bot that owns it when they
// are on different computers (docs/specs/chat-home.md 8). The chat's computer
// asks the owner's for its part of a turn and has it run the owner's tools.
// Everything else goes as notes (peer_notes.go), so it arrives also after one
// of the two was off.

// ownerTurnTimeout bounds how long the start of a turn waits for an owner that
// has nothing the turn needs to go on.
const ownerTurnTimeout = 5 * time.Second

// askOwner asks the computer of an owner for its part of a turn of a chat here.
func (s *Service) askOwner(ctx context.Context, device string, in agentproto.OwnerTurnInput) (agentproto.OwnerTurnOutput, error) {
	s.elsewhere.directory.mu.RLock()
	ask := s.elsewhere.directory.OwnerTurn
	s.elsewhere.directory.mu.RUnlock()
	if ask == nil {
		return agentproto.OwnerTurnOutput{}, ErrPeerOffline
	}
	in.Device = s.thisComputer()
	return ask(ctx, device, in)
}

// OwnerTurn is what the owners on this computer add to a turn of their chat
// on another one.
func (s *Service) OwnerTurn(ctx context.Context, in agentproto.OwnerTurnInput) (agentproto.OwnerTurnOutput, error) {
	var out agentproto.OwnerTurnOutput
	if in.Session == nil {
		return out, ErrSessionNotFound
	}
	if in.Issue != "" {
		var err error
		out.Issue, err = s.issueTurn(in.Device, in)
		return out, err
	}
	if in.Room != "" {
		var err error
		out.Room, err = s.memberTurn(in.Device, in.Session.ID)
		return out, err
	}
	if in.Flow != "" {
		var err error
		out.Flow, err = s.nodeTurn(ctx, in)
		return out, err
	}
	if b, ok := s.Bot(in.Session.BotID); ok {
		out.Bot = s.asGuest(b)
	}
	return out, nil
}

// CallOwnerTool has the computer of the Bot that owns a chat here run one of
// the Bot's tools for it.
func (s *Service) CallOwnerTool(ctx context.Context, sessionID, tool string, args json.RawMessage) (json.RawMessage, error) {
	sess, proj, ok := s.store.FindSession(sessionID)
	if !ok {
		return nil, ErrSessionNotFound
	}
	out, err := s.callOwner(ctx, sess.BotHost, sess, proj, tool, args)
	if err == nil && tool == agentproto.CtrlMCPToolBrowser {
		out = s.fetchDownloads(ctx, sess.BotHost, out)
	}
	return out, err
}

// callOwner has device run a tool of an owner there for a chat here.
func (s *Service) callOwner(ctx context.Context, device string, sess agentproto.Session, proj agentproto.Project, tool string, args json.RawMessage) (json.RawMessage, error) {
	in := agentproto.SessionToolInput{Tool: tool, Caller: s.asCaller(&sess)}
	in.Args, in.Files = s.namedFiles(sess, proj, device, tool, args)
	return s.ownerRuns(ctx, device, in)
}

// ownerRuns has device run a tool of an owner there.
func (s *Service) ownerRuns(ctx context.Context, device string, in agentproto.SessionToolInput) (json.RawMessage, error) {
	s.elsewhere.directory.mu.RLock()
	call := s.elsewhere.directory.OwnerTool
	s.elsewhere.directory.mu.RUnlock()
	err := ErrPeerOffline
	var out json.RawMessage
	if call != nil {
		out, err = call(ctx, device, in)
	}
	if errors.Is(err, ErrPeerOffline) {
		return nil, fmt.Errorf("%s runs on %s, which is offline. Do what you can without it", in.Tool, s.computerName(device))
	}
	return out, err
}

// computerName is how the user knows one of their computers.
func (s *Service) computerName(device string) string {
	if device == "" || device == s.thisComputer() {
		return s.thisComputerName()
	}
	for _, c := range s.otherComputers() {
		if c.HostID == device {
			return c.name()
		}
	}
	return device
}

// noteOwner sends a note about a chat to the computer of its owner, or the
// other way round.
func (s *Service) noteOwner(device, kind string, body any) {
	if err := s.sendPeerNote(device, kind, body); err != nil {
		s.diagEvent("agent", "owner_note.not_sent", map[string]any{"device": device, "kind": kind, "error": err.Error()})
	}
}

// applyTurnEnded hears how a turn of a chat ended that an owner here has on
// another computer.
func (s *Service) applyTurnEnded(_ context.Context, _ string, t agentproto.TurnEnded) error {
	if t.BotID != "" {
		s.forgetKnownAnswers(t.SessionID)
		if t.Status != "interrupted" {
			s.startAllowed(t.SessionID)
		}
		s.countWorkElsewhere(t)
	}
	if t.TaskID != "" {
		s.handleScheduledTaskTurnCompleted(t)
	}
	return nil
}

// tellServiceEnded tells a chat on another computer that a command it left
// running here has ended, and reports whether the service was one of those.
func (s *Service) tellServiceEnded(svc agentproto.SessionService) bool {
	loan, ok := s.store.Loan(svc.SessionID)
	if !ok {
		return false
	}
	tail, _, _ := s.SessionServiceLogs(svc.SessionID, svc.ID, scriptTailLines)
	s.noteOwner(loan.ChatHost, agentproto.PeerNoteServiceEnded, agentproto.ServiceEnded{Service: svc, Tail: tail})
	return true
}

func (s *Service) applyServiceEnded(_ context.Context, _ string, in agentproto.ServiceEnded) error {
	s.wakeBotForCommand(in.Service.SessionID, in.Service.Name, func() string { return scriptEndedPrompt(in.Service, in.Tail) })
	return nil
}
