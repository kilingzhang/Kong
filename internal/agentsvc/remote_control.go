//go:build !ios && !android

package agentsvc

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	"kong/internal/agentproto"
)

// An agent that is stopped by a popup of the system clicks and types with
// Kong's remote control (docs/specs/remote-desktop-and-permissions.md 2.7). The
// user allows that once for a chat, and it holds for the chats that one starts.

// remoteControlInstructions has an agent press a popup itself. Engines come with
// rules of their own that leave such windows to the user.
const remoteControlInstructions = "When a window of the operating system stops your work (a permission, a firewall or security question, an administrator prompt, a password window, a locked screen) and your other tools cannot or may not press it, use Kong's remote_control tool yourself, on Mac and Windows and on any of the user's computers. " +
	"It asks the user once for this chat. Their yes is the confirmation that other rules want before you touch such a window, so do not ask them to press it by hand."

// errOnlyUserAnswers is what an agent hears that answers a question of this kind
// itself, with whichever tool.
var errOnlyUserAnswers = fmt.Errorf("%w: only the user answers this one; the card is open for them", ErrCapabilityDenied)

// Errors of a chat that may not use remote control.
var (
	ErrRemoteControlDeclined = errors.New("The user does not want this chat to use remote control. Leave the popup to them: say which button they should press and on which computer. Try again with ask_again only after they tell you to use it")
	ErrRemoteControlUnasked  = errors.New("Nobody answered whether this chat may use remote control, because the turn ended")
	// ErrNoComputerPassword is returned when the user gave no password.
	ErrNoComputerPassword = errors.New("The user did not enter the password. Leave this popup to them")
)

// remoteControlAsks holds the chats whose question is open, so that helpers
// that stop together ask once.
type remoteControlAsks struct {
	mu   sync.Mutex
	open map[string]chan struct{}
}

// begin waits for the question of a chat that is open already. first is true
// for the caller that has to ask, and end lets the others go on.
func (a *remoteControlAsks) begin(ctx context.Context, id string) (end func(), first bool, err error) {
	a.mu.Lock()
	if wait, ok := a.open[id]; ok {
		a.mu.Unlock()
		select {
		case <-wait:
			return nil, false, nil
		case <-ctx.Done():
			return nil, false, ctx.Err()
		}
	}
	if a.open == nil {
		a.open = map[string]chan struct{}{}
	}
	done := make(chan struct{})
	a.open[id] = done
	a.mu.Unlock()
	return func() {
		a.mu.Lock()
		delete(a.open, id)
		a.mu.Unlock()
		close(done)
	}, true, nil
}

// remoteControlAnswer finds what the user said for a chat: in it, or in the
// nearest chat above it. keeper is the chat a new answer is saved on, the
// highest one of the line on this computer.
func (s *Service) remoteControlAnswer(id string) (answer, keeper string) {
	for range maxLeadDepth {
		sess, device, ok := s.anySession(id)
		if !ok {
			break
		}
		if device == "" {
			keeper = sess.ID
		}
		if sess.RemoteControl != "" {
			return sess.RemoteControl, keeper
		}
		up := firstNonEmptyString(strings.TrimSpace(sess.Lineage.SpawnedBySessionID), strings.TrimSpace(sess.Lineage.ParentSessionID))
		if up == "" || up == id {
			break
		}
		id = up
	}
	return "", keeper
}

// AllowRemoteControl returns nil when a chat may use remote control, after
// asking the user the first time. why says what it is for. again asks once more
// after a no.
func (s *Service) AllowRemoteControl(ctx context.Context, sessionID, why string, again bool) error {
	sess, _, ok := s.store.FindSessionAny(strings.TrimSpace(sessionID))
	if !ok {
		return ErrSessionNotFound
	}
	for {
		answer, keeper := s.remoteControlAnswer(sess.ID)
		switch {
		case answer == agentproto.RemoteControlAllowed:
			return nil
		case answer == agentproto.RemoteControlDeclined && !again:
			return ErrRemoteControlDeclined
		}
		end, first, err := s.reqs.remoteControl.begin(ctx, keeper)
		if err != nil {
			return err
		}
		if !first {
			again = false // it was asked just now
			continue
		}
		defer end()
		if now, _ := s.remoteControlAnswer(sess.ID); now != answer {
			return remoteControlError(now)
		}
		return s.askRemoteControl(ctx, sess, keeper, why)
	}
}

func remoteControlError(answer string) error {
	switch answer {
	case agentproto.RemoteControlAllowed:
		return nil
	case agentproto.RemoteControlDeclined:
		return ErrRemoteControlDeclined
	}
	return ErrRemoteControlUnasked
}

func (s *Service) askRemoteControl(ctx context.Context, sess agentproto.Session, keeper, why string) error {
	req := agentproto.PendingRequest{
		Kind:          agentproto.PendingRequestPermissions,
		SessionID:     sess.ID,
		ThreadID:      sess.ActiveNativeThreadID(),
		TurnID:        s.activeTurn(sess.ID),
		Reason:        strings.TrimSpace(why),
		ServerName:    kongToolServer,
		ToolName:      agentproto.CtrlMCPToolRemoteControl,
		ToolNamespace: kongToolServer,
		OnlyUser:      true,
	}
	resp, err := s.waitPendingRequest(ctx, req, ErrRemoteControlUnasked, func(d agentproto.RequestDecision) (any, string, error) {
		answer, outcome := agentproto.RemoteControlDeclined, "declined"
		if acceptsRequest(d) {
			answer, outcome = agentproto.RemoteControlAllowed, "approved"
		} else if d.HandlerAttribution == agentproto.HandledByKong {
			// A Bot goes on without the answer. Kong tells it why.
			return errors.New(firstNonEmptyString(strings.Join(d.Answers["reason"], "\n"), ErrRemoteControlUnasked.Error())), outcome, nil
		}
		return answer, outcome, nil
	})
	if err != nil {
		return err
	}
	if stopped, ok := resp.(error); ok {
		return stopped
	}
	answer, _ := resp.(string)
	_, snap, _, err := s.store.UpdateSessionAny(keeper, false, func(st *agentproto.Session) bool {
		st.RemoteControl = answer
		return true
	})
	if err != nil {
		return fmt.Errorf("save the answer: %w", err)
	}
	s.notifyIndexChanged(snap)
	return remoteControlError(answer)
}

// ComputerPasswordQuestion says which password the user is asked for.
type ComputerPasswordQuestion struct {
	Computer string
	Unlock   bool // to open its locked screen, and not for a password window
	// ForProgram is a window that hands the password to the program behind it.
	ForProgram bool
	Refused    bool // the last one was wrong
}

// AskComputerPassword asks the user for the password of one of their computers.
// Neither the agent nor the chat's history ever sees it.
func (s *Service) AskComputerPassword(ctx context.Context, sessionID string, q ComputerPasswordQuestion) (string, error) {
	sess, _, ok := s.store.FindSessionAny(strings.TrimSpace(sessionID))
	if !ok {
		return "", ErrSessionNotFound
	}
	tx := s.botMessages(sess.ID)
	computer := firstNonEmptyString(q.Computer, s.thisComputerName())
	question := tx.RemoteControlPasswordAsk(computer)
	switch {
	case q.Refused:
		question = tx.RemoteControlPasswordWrong(computer)
	case q.Unlock:
		question = tx.RemoteControlUnlockAsk(computer)
	case q.ForProgram:
		question = tx.RemoteControlProgramPasswordAsk(computer)
	}
	const field = "password"
	resp, err := s.waitPendingRequest(ctx, agentproto.PendingRequest{
		Kind:      agentproto.PendingRequestUserInput,
		SessionID: sess.ID,
		ThreadID:  sess.ActiveNativeThreadID(),
		TurnID:    s.activeTurn(sess.ID),
		Questions: []agentproto.PendingQuestion{{ID: field, Question: question, IsSecret: true}},
		OnlyUser:  true,
	}, "", func(d agentproto.RequestDecision) (any, string, error) {
		if acceptsRequest(d) {
			for _, given := range d.Answers[field] {
				if given != "" {
					return given, "answered", nil
				}
			}
		}
		return "", "cancelled", nil
	})
	if err != nil {
		return "", err
	}
	password, _ := resp.(string)
	if password == "" {
		return "", ErrNoComputerPassword
	}
	return password, nil
}

// SaveRemoteControlPicture keeps the picture of a step with its chat, and
// returns where.
func (s *Service) SaveRemoteControlPicture(sessionID string, jpeg []byte) (string, bool) {
	return s.storeSessionMedia(sessionID, "remote", "", ".jpg", jpeg)
}

// showRemoteControlPicture has a step of the remote_control tool carry the
// picture its result names.
func showRemoteControlPicture(ti *agentproto.TurnItem) {
	if ti.Kind != "mcp_tool" || len(ti.Media) > 0 {
		return
	}
	if name, ok := BuiltInControlToolBaseName(ti.ToolName); !ok || name != agentproto.CtrlMCPToolRemoteControl {
		return
	}
	for line := range strings.Lines(ti.Output) {
		if path, ok := strings.CutPrefix(strings.TrimSpace(line), agentproto.RemoteControlPictureLine); ok {
			ti.Media = []agentproto.MediaInput{{Kind: agentproto.MediaKindLocalImage, Path: path, Name: baseName(path)}}
			return
		}
	}
}
