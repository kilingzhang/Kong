//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"kong/internal/agentproto"
)

// ErrTaskDeviceUnavailable is that no computer can run an agent as asked.
var ErrTaskDeviceUnavailable = errors.New("task device unavailable")

// startedSession is the chat a session_start made. Of one on another computer
// it knows what that computer answered.
type startedSession struct {
	agentproto.Session
	device   string // the computer that holds it, empty for this one
	computer string // and its name
}

// fields is what the caller hears about a chat it started.
func (st startedSession) fields() map[string]any {
	out := map[string]any{
		"session_id": st.ID,
		"title":      st.Title,
		"status":     st.Status,
		"server_id":  firstNonEmptyString(st.device, st.UserSelection.ServerID),
	}
	if st.computer != "" {
		out["computer"] = st.computer
	}
	return out
}

// placeSessionStart chooses the computer that holds a new chat, nil for this
// one, and fills in its project and the computer that holds that. A chat lives
// on the computer that runs its agent: the one that was asked for, or that
// fits what the task needs, or else the caller's. Work on a project the caller
// is not in stays with that project's computer.
func (s *Service) placeSessionStart(ctx context.Context, caller *agentproto.Session, in *sessionStartMCPInput) (*SessionComputer, error) {
	if strings.TrimSpace(in.ProjectID) == "" {
		if caller != nil {
			in.ProjectID = caller.ProjectID
		} else if snap := s.Index(); len(snap.Projects) > 0 {
			in.ProjectID = snap.Projects[0].ID
		}
	}
	if callFromElsewhere(ctx) != nil {
		if in.ProjectHost == s.thisComputer() {
			in.ProjectHost = ""
		}
		return nil, nil
	}
	want, err := s.wantedComputer(ctx, caller, in)
	if err != nil {
		return nil, err
	}
	if strings.EqualFold(strings.TrimSpace(in.Context), "fork") {
		return s.placeFork(ctx, in, want)
	}
	in.ProjectHost = s.projectHome(caller, in.ProjectID)
	if want == nil && in.ServerID == "" && in.DeviceRequirements == nil && in.ProjectHost != "" && (caller == nil || caller.ProjectID != in.ProjectID) {
		return s.findSessionComputer(in.ProjectHost)
	}
	return want, nil
}

// wantedComputer is the other computer a session_start asks for, or that fits
// what it needs, or nil.
func (s *Service) wantedComputer(ctx context.Context, caller *agentproto.Session, in *sessionStartMCPInput) (*SessionComputer, error) {
	want := strings.TrimSpace(in.ServerID)
	picked := want == "" && in.DeviceRequirements != nil
	if picked {
		if s.elsewhere.selectTaskDevice == nil {
			return nil, fmt.Errorf("%w: automatic selection is not configured", ErrTaskDeviceUnavailable)
		}
		var err error
		if want, err = s.elsewhere.selectTaskDevice(ctx, *agentproto.CloneDeviceRequirements(in.DeviceRequirements), ""); err != nil {
			return nil, fmt.Errorf("%w: %w", ErrTaskDeviceUnavailable, err)
		}
	}
	if want = s.otherDevice(want); want == "" {
		return nil, nil
	}
	at, err := s.findSessionComputer(want)
	if err == nil && picked {
		err = s.mayPickFor(ctx, caller, *at)
	}
	if err != nil {
		return nil, err
	}
	return at, nil
}

// otherDevice is the computer that a choice names, or "" for this one.
func (s *Service) otherDevice(serverID string) string {
	if at := agentproto.NamedComputer(serverID); at != s.thisComputer() {
		return at
	}
	return ""
}

func (s *Service) findSessionComputer(id string) (*SessionComputer, error) {
	computers := s.otherComputers()
	at := slices.IndexFunc(computers, func(c SessionComputer) bool { return c.HostID == id || strings.EqualFold(c.Name, id) })
	if at < 0 {
		return nil, fmt.Errorf("%q is not one of the user's computers. session_targets lists them", id)
	}
	if !computers[at].Online {
		return nil, fmt.Errorf("%s is offline", computers[at].name())
	}
	return &computers[at], nil
}

// projectHome finds the computer that holds a project, empty for this one.
func (s *Service) projectHome(caller *agentproto.Session, projectID string) string {
	if caller != nil && caller.ProjectID == projectID {
		return caller.ProjectHost
	}
	if _, ok := s.store.FindProject(projectID); ok {
		return ""
	}
	for _, c := range s.otherComputers() {
		if slices.ContainsFunc(c.Projects, func(p agentproto.Project) bool { return p.ID == projectID && p.ArchivedAt == nil }) {
			return c.HostID
		}
	}
	return ""
}

// placeFork keeps a copy on the computer of the chat it copies: it goes on
// from what the agent there remembers.
func (s *Service) placeFork(ctx context.Context, in *sessionStartMCPInput, want *SessionComputer) (*SessionComputer, error) {
	var holder *SessionComputer
	if at, _, ok := s.chatElsewhere(ctx, in.SourceSessionID); ok {
		holder = &at
	}
	if want != nil && (holder == nil || holder.HostID != want.HostID) {
		return nil, errors.New("a copy stays on the computer of the chat it copies. Use context \"fresh\" to start on another computer, and say in the prompt what the new chat needs to know: it can read this one with session_read")
	}
	return holder, nil
}

// startElsewhere has another computer make a chat and send its first message.
func (s *Service) startElsewhere(ctx context.Context, at *SessionComputer, caller *agentproto.Session, in sessionStartMCPInput) (startedSession, error) {
	in.ProjectHost = firstNonEmptyString(in.ProjectHost, s.thisComputer())
	in.ServerID, in.DeviceRequirements = "", nil
	args, err := json.Marshal(in)
	if err != nil {
		return startedSession{}, err
	}
	call := agentproto.SessionToolInput{Tool: agentproto.CtrlMCPToolSessionStart, Args: args, Caller: s.asCaller(caller)}
	call.Caller.Talk = s.talkForJob(ctx, caller)
	ask, err := s.sessionStartAsk(ctx, caller, in)
	if err != nil {
		return startedSession{}, err
	}
	if ask != nil {
		call.Caller.Ask = s.askElsewhere(ask.ID, at.HostID)
	}
	raw, err := s.askComputerTo(ctx, *at, call)
	var made struct {
		SessionID   string `json:"session_id"`
		ProjectID   string `json:"project_id"`
		Title       string `json:"title"`
		Status      string `json:"status"`
		RuntimeMode string `json:"runtime_mode"`
	}
	if err == nil {
		err = json.Unmarshal(raw, &made)
	}
	if err != nil {
		if ask != nil {
			s.cancelAsk(ask.ID)
		}
		return startedSession{}, err
	}
	if ask != nil {
		s.askTo(ask.ID, made.SessionID, made.Title)
		s.askSent(ask.ID)
	}
	return startedSession{
		Session: agentproto.Session{ID: made.SessionID, ProjectID: made.ProjectID, Title: made.Title, Status: made.Status, RuntimeMode: made.RuntimeMode},
		device:  at.HostID, computer: at.name(),
	}, nil
}

// agentFor is the agent, model and effort of the chat that a session_start asks
// for on this computer. What it leaves out is the caller's, whose model and
// effort go only with the caller's agent. Nothing is swapped: an agent or a
// model that is not there is refused with what is.
func (s *Service) agentFor(ctx context.Context, caller *agentproto.Session, in sessionStartMCPInput) (engine, model, effort string, err error) {
	var own agentproto.ExecutionProfile
	if caller != nil {
		own = caller.EffectiveUserSelection()
		engine = agentproto.EngineForProfile(own)
	}
	model, effort = strings.TrimSpace(in.Model), strings.TrimSpace(in.ReasoningEffort)
	named := strings.ToLower(strings.TrimSpace(in.Agent))
	if known, ok := agentproto.ParseEngine(named); ok {
		named = known
	}
	if named != "" && named != engine {
		if agents := s.InstalledAgents(ctx); !slices.Contains(agents, named) {
			return "", "", "", fmt.Errorf("%s is not installed on %s, which has %s", named, s.thisComputerName(), strings.Join(agents, ", "))
		}
		return named, model, effort, nil
	}
	if model != "" && named == "" && caller != nil && model != own.Model {
		if other := s.agentWithModel(ctx, engine, model); other != "" {
			return "", "", "", fmt.Errorf("%s is a model of %s, and this chat would run %s. Name the agent too, with agent %q", model, other, engine, other)
		}
	}
	return engine, firstNonEmptyString(model, own.Model), firstNonEmptyString(effort, own.Effort), nil
}

// agentWithModel is the agent on this computer that has a model which engine
// does not list, or "".
func (s *Service) agentWithModel(ctx context.Context, engine, model string) string {
	has := func(agent string) (has, known bool) {
		models, err := s.ProviderModels(ctx, agent, "", false)
		_, has = agentproto.FindModelOption(models, model)
		return has, err == nil && len(models) > 0
	}
	if ok, known := has(engine); ok || !known {
		return ""
	}
	for _, agent := range s.InstalledAgents(ctx) {
		if agent == engine {
			continue
		}
		if ok, _ := has(agent); ok {
			return agent
		}
	}
	return ""
}
