//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/autoreview"
	"kong/locales"
)

// Every computer says how bots may use it: by themselves, after asking, or
// not at all. The computer a bot lives on looks that up before the bot runs
// something there, and shows the card when it has to ask.

// computerSaveTimeout bounds saving the answer of a card on another computer.
const computerSaveTimeout = 8 * time.Second

// BotComputers finds the user's computers for bots.
type BotComputers struct {
	// Find names a computer by its ID or its name. Empty means this one.
	Find func(host string) (agentproto.ReviewComputer, error)
	// Access asks another computer how bots may use it, and changes that
	// first when set is not empty.
	Access func(ctx context.Context, id, set string) (string, error)
}

// SetBotComputers gives bots the way to the user's other computers.
func (s *Service) SetBotComputers(c BotComputers) {
	s.bots.mu.Lock()
	s.bots.computers = c
	s.bots.mu.Unlock()
}

// BotComputerAccess says how bots may use this computer.
func (s *Service) BotComputerAccess() agentproto.BotComputerAccess {
	s.bots.mu.Lock()
	defer s.bots.mu.Unlock()
	out := agentproto.BotComputerAccess{Access: s.bots.meta.Access, Home: len(s.bots.bots) > 0}
	if out.Access == "" {
		out.Access = agentproto.BotsFree
	}
	return out
}

// SetBotComputerAccess changes how bots may use this computer.
func (s *Service) SetBotComputerAccess(access string) (agentproto.BotComputerAccess, error) {
	if !agentproto.ValidBotsAccess(access) {
		return s.BotComputerAccess(), &agentproto.BotInvalidError{Field: "access", Reason: "use free, ask, or never"}
	}
	m := s.bots
	m.mu.Lock()
	before := m.meta.Access
	m.meta.Access = access
	err := s.saveBotsLocked()
	if err != nil {
		m.meta.Access = before
	}
	m.mu.Unlock()
	if err == nil && before != access {
		s.notifyBotScreen(agentproto.BotScreen{}) // the setting shows with the bots' browser
	}
	return s.BotComputerAccess(), err
}

// accessTo looks up how bots may use a computer. A setting that cannot be
// read counts as asking.
func (s *Service) accessTo(ctx context.Context, c agentproto.ReviewComputer) (string, error) {
	if c.Here {
		return s.BotComputerAccess().Access, nil
	}
	s.bots.mu.Lock()
	access := s.bots.computers.Access
	s.bots.mu.Unlock()
	if access == nil {
		return agentproto.BotsFree, nil
	}
	got, err := access(ctx, c.ID, "")
	if err == nil && !agentproto.ValidBotsAccess(got) {
		got = agentproto.BotsAsk
	}
	return got, err
}

func (s *Service) findComputer(host string) (agentproto.ReviewComputer, error) {
	s.bots.mu.Lock()
	find := s.bots.computers.Find
	s.bots.mu.Unlock()
	if find != nil {
		return find(strings.TrimSpace(host))
	}
	if isRemoteTargetServerID(host) {
		return agentproto.ReviewComputer{}, errors.New("no other computer is connected")
	}
	return agentproto.ReviewComputer{Here: true}, nil
}

// errBotsNever is what a bot hears about a computer it may not use.
func errBotsNever(c agentproto.ReviewComputer) error {
	if c.Here {
		return errors.New("The user does not let Bots change anything on this computer. Do not try it another way. Finish what you can without it, and tell them they can change this under Settings, Bots, Computer.")
	}
	return errors.New("The user does not let Bots use " + c.Name + ". Do not try it another way. Finish what you can without it, and tell them they can change this on that computer, under Settings, Bots, Computer.")
}

// toolComputer returns the computer a call of one of Kong's own tools would
// work on when the user has to be asked first, nil when it may go on to Auto
// Review, and an error when bots may not use that computer.
func (s *Service) toolComputer(ctx context.Context, tool string, risk agentproto.CapabilityRisk, args json.RawMessage) (*agentproto.ReviewComputer, error) {
	host, works := s.toolHost(tool, risk, args)
	if !works {
		return nil, nil
	}
	c, err := s.findComputer(host)
	if err != nil {
		// The tool itself says it better.
		return nil, nil
	}
	if c.Here && (!runsHere(tool, args) || risk == agentproto.CapabilityRiskRead || commandReads(args)) {
		return nil, nil
	}
	access, err := s.accessTo(ctx, c)
	switch {
	case err != nil:
		return nil, err
	case access == agentproto.BotsNever:
		return nil, errBotsNever(c)
	case access == agentproto.BotsAsk:
		return &c, nil
	}
	return nil, nil
}

// computerTools are the parts of kong_api that work with a computer's files
// and programs rather than with Kong.
var computerTools = []string{"fs.", "remote.", "terminal.", "workspace."}

// toolHost returns the computer a call names, empty for this one, and
// whether the call does anything there.
func (s *Service) toolHost(tool string, risk agentproto.CapabilityRisk, args json.RawMessage) (host string, works bool) {
	var in struct {
		Action    string `json:"action"`
		Method    string `json:"method"`
		Host      string `json:"host"`
		ServerID  string `json:"server_id"`
		SessionID string `json:"session_id"`
		Params    struct {
			SessionID string `json:"session_id"`
			Camel     string `json:"sessionId"`
		} `json:"params"`
	}
	if json.Unmarshal(args, &in) != nil {
		return "", false
	}
	switch tool {
	case agentproto.CtrlMCPToolKongAPI:
		if in.Action != "call" {
			return "", false
		}
		if in.Host == "" && risk != agentproto.CapabilityRiskRead {
			in.Host = s.userSessionHost(firstNonEmptyString(in.Params.SessionID, in.Params.Camel))
		}
		return in.Host, risk != agentproto.CapabilityRiskRead || usesComputer(in.Method)
	case agentproto.CtrlMCPToolSessionSend:
		return s.userSessionHost(in.SessionID), true
	}
	return firstNonEmptyString(in.Host, in.ServerID), in.Host != "" || in.ServerID != "" || runsHere(tool, args)
}

// userSessionHost returns the other computer one of the user's own sessions
// works on. What a bot's work does there is checked step by step.
func (s *Service) userSessionHost(sessionID string) string {
	sess, _, ok := s.store.FindSession(strings.TrimSpace(sessionID))
	if !ok || sess.BotID != "" || !isRemoteTargetServerID(sess.UserSelection.ServerID) {
		return ""
	}
	return sess.UserSelection.ServerID
}

func usesComputer(method string) bool {
	return slices.ContainsFunc(computerTools, func(area string) bool { return strings.HasPrefix(method, area) })
}

// runsHere reports a call that runs a program or changes files on this
// computer, when it names no other.
func runsHere(tool string, args json.RawMessage) bool {
	switch tool {
	case agentproto.CtrlMCPToolRemoteExec, agentproto.CtrlMCPToolServiceStart, agentproto.CtrlMCPToolSecretRun:
		return true
	case agentproto.CtrlMCPToolBotRoutine:
		// A watch's command runs unattended later, with no reviewer then.
		var in botRoutineToolArgs
		return json.Unmarshal(args, &in) == nil && in.Action == "save" && in.Routine != nil &&
			slices.ContainsFunc(in.Routine.Triggers, func(t agentproto.BotTrigger) bool { return t.Command != "" && !lineReads(t.Command) })
	case agentproto.CtrlMCPToolKongAPI:
		var in struct {
			Method string `json:"method"`
		}
		return json.Unmarshal(args, &in) == nil && usesComputer(in.Method)
	}
	return false
}

// sessionComputer checks an action of a bot's session against the computer it
// works on. On this one, looking and the bots' own folders are always free,
// and ask is the card to show. Another computer was asked about when the
// session started, so only a no counts from then on.
func (s *Service) sessionComputer(ctx context.Context, sess agentproto.Session, proj agentproto.Project, a autoreview.Action) (ask *agentproto.ReviewComputer, err error) {
	c, err := s.findComputer(sess.UserSelection.ServerID)
	if err != nil {
		return nil, nil
	}
	if c.Here {
		own := s.ownBotFolders()
		if sess.ActsAsBot() {
			own = s.botFolders(sess, proj)
		}
		cwd := firstNonEmptyString(a.Cwd, s.resolveSessionCwd(sess, proj))
		a.InPlace = a.Kind == autoreview.KindFiles && autoreview.FilesInside(own, cwd, a.Files)
		if a.Harmless(agentproto.BotReviewSettings{}) {
			return nil, nil
		}
	}
	access, err := s.accessTo(ctx, c)
	switch {
	case err != nil:
		return nil, nil
	case access == agentproto.BotsNever:
		return nil, errBotsNever(c)
	case access == agentproto.BotsAsk && c.Here:
		return &c, nil
	}
	return nil, nil
}

// askComputer is the card about a computer bots may not use by themselves.
func (s *Service) askComputer(sessionID string, c agentproto.ReviewComputer) *agentproto.RequestReview {
	lang := ""
	if sess, _, ok := s.store.FindSession(sessionID); ok {
		if b, ok := s.Bot(sess.BotID); ok {
			lang = b.Language
		}
	}
	tx := locales.In(lang)
	title := tx.BotsComputerAsk(c.Name)
	if c.Here {
		title = tx.BotsComputerAskHere()
	}
	return &agentproto.RequestReview{Title: title, Computer: &c, Must: true}
}

// answerComputer keeps what the user said about a computer for good, and
// reports whether it could be saved.
func (s *Service) answerComputer(c agentproto.ReviewComputer, access string) bool {
	var err error
	if c.Here {
		_, err = s.SetBotComputerAccess(access)
	} else {
		s.bots.mu.Lock()
		save := s.bots.computers.Access
		s.bots.mu.Unlock()
		if save == nil {
			return false
		}
		ctx, cancel := context.WithTimeout(s.bots.ctx, computerSaveTimeout)
		defer cancel()
		_, err = save(ctx, c.ID, access)
	}
	if err != nil {
		s.diagEvent("agent", "bots.computer_access_failed", map[string]any{"computer": c.ID, "error": err.Error()})
	}
	return err == nil
}
