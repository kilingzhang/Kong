//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/botaction"
)

// Every computer says how bots may use it: by themselves, after asking, or
// not at all. The computer a bot lives on looks that up before the bot runs
// something there, and shows the card when it has to ask.

// computerSaveTimeout bounds saving the answer of a card on another computer.
const computerSaveTimeout = 8 * time.Second

// BotComputers finds the user's computers for bots.
type BotComputers struct {
	// Find names a computer by its ID or its name. Empty means this one.
	Find func(host string) (agentproto.CardComputer, error)
	// Access asks another computer how bots may use it, and changes that
	// first when set is not empty.
	Access func(ctx context.Context, id, set string) (string, error)
	// HasPrimary asks another computer whether the primary bot lives there.
	HasPrimary func(ctx context.Context, id string) (bool, error)
	// Digest asks another computer for the digest it keeps of one of its
	// sessions, and PutDigest has it keep a newer one.
	Digest    func(ctx context.Context, id, sessionID string) (agentproto.SessionDigest, bool, error)
	PutDigest func(ctx context.Context, id string, d agentproto.SessionDigest) error
	// Words asks another computer for what the user wrote on it, and Interests
	// for its list of what they care about.
	Words     func(ctx context.Context, id string, in agentproto.UserWordsInput) (agentproto.UserWordsResult, error)
	Interests func(ctx context.Context, id string) (agentproto.InterestsNote, error)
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
func (s *Service) accessTo(ctx context.Context, c agentproto.CardComputer) (string, error) {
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

func (s *Service) findComputer(host string) (agentproto.CardComputer, error) {
	s.bots.mu.Lock()
	find := s.bots.computers.Find
	s.bots.mu.Unlock()
	if find != nil {
		return find(strings.TrimSpace(host))
	}
	if agentproto.NamedComputer(host) != "" {
		return agentproto.CardComputer{}, errors.New("no other computer is connected")
	}
	return agentproto.CardComputer{Here: true}, nil
}

// errBotsNever is what a bot hears about a computer it may not use.
func errBotsNever(c agentproto.CardComputer) error {
	if c.Here {
		return errors.New("The user does not let Bots change anything on this computer. Do not try it another way. Finish what you can without it, and tell them they can change this under Settings, Bots, Computer.")
	}
	return errors.New("The user does not let Bots use " + c.Name + ". Do not try it another way. Finish what you can without it, and tell them they can change this on that computer, under Settings, Bots, Computer.")
}

// toolComputer returns the computer a call of one of Kong's own tools would
// work on when the user has to be asked first, nil when it may go on, and an
// error when bots may not use that computer.
func (s *Service) toolComputer(ctx context.Context, sessionID, tool string, risk agentproto.CapabilityRisk, args json.RawMessage) (*agentproto.CardComputer, error) {
	if tool == agentproto.CtrlMCPToolRoomOpen || tool == agentproto.CtrlMCPToolRoomInvite {
		return s.hiveComputer(ctx, args)
	}
	host, works := s.toolHost(ctx, sessionID, tool, risk, args)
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

// hiveComputer is toolComputer for the members a hive gets: each works on the
// computer it is put on, or on the one of the project. On this one every step
// of a member's is checked by itself.
func (s *Service) hiveComputer(ctx context.Context, args json.RawMessage) (*agentproto.CardComputer, error) {
	var in struct {
		ProjectID string `json:"project_id"`
		With      []struct {
			Computer string `json:"computer"`
		} `json:"with"`
	}
	if json.Unmarshal(args, &in) != nil {
		return nil, nil
	}
	var asks []agentproto.CardComputer
	for _, w := range in.With {
		host := strings.TrimSpace(w.Computer)
		if host == "" {
			host = s.projectHome(nil, strings.TrimSpace(in.ProjectID))
		}
		c, err := s.findComputer(host)
		if err != nil || c.Here || slices.ContainsFunc(asks, func(a agentproto.CardComputer) bool { return a.ID == c.ID }) {
			continue
		}
		access, err := s.accessTo(ctx, c)
		switch {
		case err != nil:
			return nil, err
		case access == agentproto.BotsNever:
			return nil, errBotsNever(c)
		case access == agentproto.BotsAsk:
			asks = append(asks, c)
		}
	}
	switch len(asks) {
	case 0:
		return nil, nil
	case 1:
		return &asks[0], nil
	}
	return nil, fmt.Errorf("The user wants to be asked before Bots use %s and before they use %s, and Kong asks about one computer at a time. Call this again with members on only one of them", asks[0].Name, asks[1].Name)
}

// computerTools are the parts of kong_api that work with a computer's files
// and programs rather than with Kong.
var computerTools = []string{"fs.", "remote.", "terminal.", "workspace."}

// toolHost returns the computer a session's call works on, empty for this one,
// and whether the call does anything there.
func (s *Service) toolHost(ctx context.Context, sessionID, tool string, risk agentproto.CapabilityRisk, args json.RawMessage) (host string, works bool) {
	var in struct {
		Action    string `json:"action"`
		Method    string `json:"method"`
		Host      string `json:"host"`
		ServerID  string `json:"server_id"`
		KeepOn    string `json:"keep_on"`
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
	case agentproto.CtrlMCPToolScheduleSave:
		// The runs work there, or on the computer that keeps the task.
		in.Host = firstNonEmptyString(in.ServerID, in.KeepOn)
	case agentproto.CtrlMCPToolSessionStart:
		if in.ServerID == "" {
			host = s.startHost(ctx, sessionID, args)
			return host, host != ""
		}
	}
	return firstNonEmptyString(in.Host, in.ServerID), in.Host != "" || in.ServerID != "" || runsHere(tool, args)
}

// startHost returns the other computer a new chat goes to when the call names
// none: the one of the chat it copies, or of the project.
func (s *Service) startHost(ctx context.Context, sessionID string, args json.RawMessage) string {
	var in sessionStartMCPInput
	if json.Unmarshal(args, &in) != nil || in.DeviceRequirements != nil { // wantedComputer checks what it picks
		return ""
	}
	caller, _, ok := s.store.FindSession(sessionID)
	if !ok {
		return ""
	}
	at, err := s.placeSessionStart(ctx, &caller, &in)
	if err != nil || at == nil {
		return ""
	}
	return at.HostID
}

// mayPickFor refuses a computer picked for a bot that the user has a say in:
// nobody was asked about it, as the call did not name it.
func (s *Service) mayPickFor(ctx context.Context, caller *agentproto.Session, at SessionComputer) error {
	if caller == nil || caller.BotID == "" {
		return nil
	}
	c := agentproto.CardComputer{ID: at.HostID, Name: at.name()}
	access, err := s.accessTo(ctx, c)
	switch {
	case err != nil:
		return err
	case access == agentproto.BotsNever:
		return errBotsNever(c)
	case access == agentproto.BotsAsk:
		return fmt.Errorf("%s fits, but the user wants to be asked before Bots use it. Call this again with server_id %q instead of device_requirements, and Kong asks them", c.Name, at.HostID)
	}
	return nil
}

// userSessionHost returns the other computer one of the user's own sessions
// works on. What a bot's work does there is checked step by step.
func (s *Service) userSessionHost(sessionID string) string {
	if at, sess, ok := s.chatElsewhere(context.Background(), sessionID); ok {
		if sess.BotID != "" {
			return ""
		}
		return at.HostID
	}
	return ""
}

func usesComputer(method string) bool {
	return slices.ContainsFunc(computerTools, func(area string) bool { return strings.HasPrefix(method, area) })
}

// runsHere reports a call that runs a program or changes files on this
// computer, when it names no other.
func runsHere(tool string, args json.RawMessage) bool {
	switch tool {
	case agentproto.CtrlMCPToolRemoteExec, agentproto.CtrlMCPToolRemoteControl, agentproto.CtrlMCPToolServiceStart, agentproto.CtrlMCPToolSecretRun:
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

// sessionComputer checks an action of a bot's session here against what the
// user lets Bots do on this computer. Looking and the bots' own folders are
// always free. ask is the card to show.
func (s *Service) sessionComputer(ctx context.Context, sess agentproto.Session, proj agentproto.Project, a botaction.Action) (ask *agentproto.CardComputer, err error) {
	c, err := s.findComputer("")
	if err != nil {
		return nil, nil
	}
	own := s.ownBotFolders()
	if sess.IsBotChat() {
		own = s.botFolders(sess, proj)
	}
	cwd := firstNonEmptyString(a.Cwd, s.resolveSessionCwd(sess, proj))
	a.InPlace = a.Kind == botaction.KindFiles && botaction.FilesInside(own, cwd, a.Files)
	if a.Harmless() {
		return nil, nil
	}
	access, err := s.accessTo(ctx, c)
	switch {
	case err != nil:
		return nil, nil
	case access == agentproto.BotsNever:
		return nil, errBotsNever(c)
	case access == agentproto.BotsAsk && !askedWhenStarted(sess):
		return &c, nil
	}
	return nil, nil
}

// askComputer is the card about a computer bots may not use by themselves.
func (s *Service) askComputer(sessionID string, c agentproto.CardComputer) *agentproto.RequestCard {
	tx := s.botMessages(sessionID)
	title := tx.BotsComputerAsk(c.Name)
	if c.Here {
		title = tx.BotsComputerAskHere()
	}
	return &agentproto.RequestCard{Title: title, Computer: &c}
}

// answerComputer keeps what the user said about a computer for good, and
// reports whether it could be saved.
func (s *Service) answerComputer(c agentproto.CardComputer, access string) bool {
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
