//go:build !ios && !android

package room

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"kong/internal/agentproto"
)

// With is one member asked for: an agent on a computer
// (docs/specs/hive.md 4.1). What it leaves out is filled in before the
// member starts: the opener's own agent, and that agent's default model.
type With struct {
	Agent           string `json:"agent,omitempty"`
	Model           string `json:"model,omitempty"`
	ReasoningEffort string `json:"reasoning_effort,omitempty"`
	ServiceTier     string `json:"service_tier,omitempty"`
	Name            string `json:"name,omitempty"`
	Computer        string `json:"computer,omitempty"`
}

// Opener is the chat that asks for members, with its computer when that is not
// this one.
type Opener struct {
	agentproto.Session
	Computer     string
	ComputerName string
}

// MemberStarter starts the session of a member Kong adds, in the opener's
// project, never with a looser permission mode than the opener's. It gets the
// member with its agent named, and its computer as a server id, "" for this
// one.
type MemberStarter func(ctx context.Context, opener Opener, w With, title string) (agentproto.Session, error)

// startMembers starts a session for each member asked for, naming none yet.
// Every member is checked against its computer first, so a refused one
// leaves no sessions of the others behind.
func (m *Module) startMembers(ctx context.Context, opener Opener, with []With, title string) ([]MemberSpec, error) {
	places := make([]place, len(with))
	for i, w := range with {
		p, err := m.placeMember(ctx, opener, w)
		if err != nil {
			return nil, err
		}
		places[i] = p
	}
	var out []MemberSpec
	for _, p := range places {
		sess, err := m.startMember(ctx, opener, p.with, title)
		if err != nil {
			return nil, fmt.Errorf("room: start a member: %w", err)
		}
		sel := sess.EffectiveUserSelection()
		out = append(out, MemberSpec{SessionID: sess.ID, Name: p.with.Name, Agent: agentproto.EngineForProfile(sel), Model: sel.Model, Computer: p.with.Computer, ComputerName: p.computerName, Retitle: true})
	}
	return out, nil
}

// place is a member settled on an agent of a computer.
type place struct {
	with With
	// computerName is the computer's name, "" for this one.
	computerName string
}

// placeMember checks one member against the computer it is to run on and
// fills in what it leaves out. Nothing is swapped: what is not there is
// refused with what is (docs/specs/hive.md 4.1, 4.9).
func (m *Module) placeMember(ctx context.Context, opener Opener, w With) (place, error) {
	w.Agent, w.Model = strings.TrimSpace(w.Agent), strings.TrimSpace(w.Model)
	w.ReasoningEffort, w.ServiceTier = strings.TrimSpace(w.ReasoningEffort), strings.TrimSpace(w.ServiceTier)
	if m.computers == nil {
		if strings.TrimSpace(w.Computer) != "" {
			return place{}, errors.New("room: members on other computers are not available here")
		}
		return place{with: w}, nil
	}
	id, name, local, err := m.computers.Resolve(strings.TrimSpace(w.Computer))
	if err != nil {
		return place{}, fmt.Errorf("room: %w", err)
	}
	if !local {
		if !m.computers.Reachable(id) {
			return place{}, fmt.Errorf("room: %s is out of reach now", name)
		}
		if why := m.computers.CannotHold(id); why != "" {
			return place{}, fmt.Errorf("room: %s cannot hold a member: %s", name, why)
		}
	}
	agents, err := m.computers.Agents(ctx, id)
	if err != nil {
		return place{}, fmt.Errorf("room: %s did not say which agents it has: %w", name, err)
	}
	if len(agents) == 0 {
		return place{}, fmt.Errorf("room: %s has no agent installed", name)
	}
	named := w.Model != ""
	if w.Agent == "" {
		w = ownAgent(opener, w, id, local, agents[0])
	}
	w.Agent = agentproto.NormalizeEngine(w.Agent)
	if !slices.Contains(agents, w.Agent) {
		return place{}, fmt.Errorf("room: %s is not installed on %s, which has %s", w.Agent, name, strings.Join(agents, ", "))
	}
	// A model taken over from the opener runs there already, whether or not
	// the agent lists it.
	if named {
		models, err := m.computers.Models(ctx, id, w.Agent)
		if err != nil {
			return place{}, fmt.Errorf("room: %s did not say which models %s has: %w", name, w.Agent, err)
		}
		if err := checkModel(w, name, models); err != nil {
			return place{}, err
		}
	}
	p := place{with: w}
	p.with.Computer = ""
	if !local {
		p.with.Computer, p.computerName = id, name
	}
	return p, nil
}

// ownAgent fills a member asked for without an agent with the opener's own.
// The opener's model goes with it only on the opener's computer; elsewhere,
// and with no opener yet, the agent's default there is used.
func ownAgent(opener Opener, w With, id string, local bool, first string) With {
	own := opener.EffectiveUserSelection()
	if opener.ID == "" || strings.TrimSpace(own.Driver) == "" {
		w.Agent = first
		return w
	}
	w.Agent = agentproto.EngineForProfile(own)
	here := strings.EqualFold(opener.Computer, id) || local && opener.Computer == ""
	if w.Model == "" && here {
		w.Model = own.Model
		if w.ReasoningEffort == "" {
			w.ReasoningEffort = own.Effort
		}
		if w.ServiceTier == "" {
			w.ServiceTier = own.ServiceTier
		}
	}
	return w
}

// checkModel refuses a model, effort, or speed the computer's own list does
// not have. An agent that lists no models takes any name.
func checkModel(w With, computer string, models []agentproto.ModelOption) error {
	if len(models) == 0 {
		return nil
	}
	opt, ok := agentproto.FindModelOption(models, w.Model)
	if !ok {
		return fmt.Errorf("room: %s on %s has no model %s; it has %s", w.Agent, computer, w.Model, modelNames(models))
	}
	if w.ReasoningEffort != "" && len(opt.SupportedEfforts) > 0 && !slices.Contains(opt.SupportedEfforts, w.ReasoningEffort) {
		return fmt.Errorf("room: %s on %s takes the efforts %s, not %s", w.Model, computer, strings.Join(opt.SupportedEfforts, ", "), w.ReasoningEffort)
	}
	if strings.EqualFold(w.ServiceTier, "fast") && !opt.SupportsFast() {
		return fmt.Errorf("room: %s on %s has no fast speed", w.Model, computer)
	}
	return nil
}

// modelNames names models for a refusal, cut so a long list stays readable.
func modelNames(models []agentproto.ModelOption) string {
	const most = 20
	var names []string
	for _, o := range models {
		if len(names) == most {
			names = append(names, fmt.Sprintf("and %d more", len(models)-most))
			break
		}
		names = append(names, o.Model)
	}
	return strings.Join(names, ", ")
}
