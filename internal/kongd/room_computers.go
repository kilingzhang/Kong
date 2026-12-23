//go:build !ios && !android

package kongd

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/sched/room"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/pathfmt"
)

// roomComputers tells rooms which of the user's computers exist and which
// Kong's network reaches now, and what each has to offer a member, always
// asked of that computer itself (docs/specs/hive.md 4.9).
type roomComputers struct{ s *Server }

var _ room.Computers = roomComputers{}

// peerReach is one other computer as rooms see it.
type peerReach struct {
	id, label string
	online    bool
	// client reaches it while it is online.
	client *kongrpc.Client
	// mount is why it cannot open another computer's files, or "ready".
	mount string
}

func (c roomComputers) peers() []peerReach {
	h := c.s.transports.peerHub
	if h == nil {
		return nil
	}
	h.mu.RLock()
	entries := make([]*peerEntry, 0, len(h.peers))
	for _, p := range h.peers {
		entries = append(entries, p)
	}
	h.mu.RUnlock()
	var out []peerReach
	for _, p := range entries {
		p.mu.RLock()
		if !p.caps.selfLoop && !p.closed {
			r := peerReach{
				id:     pathfmt.FirstNonEmptyString(p.hostID, p.record.ID),
				label:  pathfmt.FirstNonEmptyString(p.label, p.record.Label),
				online: p.online, client: p.client,
				mount: kongproto.AttachedWorkspaceStatusReady,
			}
			if p.caps.card != nil {
				r.mount = p.caps.card.Capabilities.MountStatus()
			}
			out = append(out, r)
		}
		p.mu.RUnlock()
	}
	return out
}

func (c roomComputers) peer(id string) (peerReach, bool) {
	for _, p := range c.peers() {
		if strings.EqualFold(id, p.id) {
			return p, true
		}
	}
	return peerReach{}, false
}

func (c roomComputers) Resolve(ref string) (string, string, bool, error) {
	ref = strings.TrimSpace(ref)
	c.s.mu.Lock()
	selfID, selfLabel := c.s.hostID, c.s.currentHostLabelLocked()
	c.s.mu.Unlock()
	if ref == "" || strings.EqualFold(ref, "local") || strings.EqualFold(ref, selfID) || strings.EqualFold(ref, selfLabel) {
		return selfID, selfLabel, true, nil
	}
	for _, p := range c.peers() {
		if strings.EqualFold(ref, p.id) || strings.EqualFold(ref, p.label) {
			return p.id, p.label, false, nil
		}
	}
	return "", "", false, fmt.Errorf("no computer called %s among the user's devices", ref)
}

func (c roomComputers) Reachable(id string) bool {
	p, ok := c.peer(id)
	return ok && p.online
}

// CannotHold explains a computer's mount status to the agent that named it.
func (c roomComputers) CannotHold(id string) string {
	p, ok := c.peer(id)
	if !ok {
		return ""
	}
	switch p.mount {
	case kongproto.AttachedWorkspaceStatusReady:
		return ""
	case kongproto.AttachedWorkspaceStatusFSKitDisabled:
		return "Kong's file access is switched off there; the person can turn it on with Set Up in the hive's Add members"
	case kongproto.AttachedWorkspaceStatusFSKitMissing:
		return "the Kong there has no file access extension; it needs an update"
	case kongproto.AttachedWorkspaceStatusWinFspMissing:
		return "WinFsp is not installed there; the person can install it with Set Up in the hive's Add members"
	case kongproto.AttachedWorkspaceStatusFuseUnavailable:
		return "FUSE3 is not available there"
	case kongproto.AttachedWorkspaceStatusUnsupportedOS:
		return "its system cannot open another computer's files"
	case kongproto.AttachedWorkspaceStatusOldKong:
		return "the Kong there is too old; it needs an update"
	}
	return p.mount
}

// self reports whether id is this computer.
func (c roomComputers) self(id string) bool {
	c.s.mu.Lock()
	defer c.s.mu.Unlock()
	return id == "" || strings.EqualFold(id, c.s.hostID)
}

func (c roomComputers) Agents(ctx context.Context, id string) ([]string, error) {
	if c.self(id) {
		return c.s.agent.InstalledAgents(ctx), nil
	}
	p, ok := c.peer(id)
	if !ok || p.client == nil {
		return nil, errComputerAway
	}
	var binaries map[string]agentproto.ProviderBinaryState
	if err := p.client.Call(ctx, "provider.binary.list", nil, &binaries); err != nil {
		return nil, err
	}
	return agentproto.InstalledAgents(binaries), nil
}

func (c roomComputers) Models(ctx context.Context, id, agent string) ([]agentproto.ModelOption, error) {
	if c.self(id) {
		return c.s.agent.ProviderModels(ctx, agent, "", false)
	}
	p, ok := c.peer(id)
	if !ok || p.client == nil {
		return nil, errComputerAway
	}
	var out struct {
		Models []agentproto.ModelOption `json:"models"`
	}
	if err := p.client.Call(ctx, "provider.models.list", map[string]string{"driver": agent}, &out); err != nil {
		return nil, err
	}
	return out.Models, nil
}

// errComputerAway is a computer that went out of reach meanwhile.
var errComputerAway = errors.New("it is out of reach now")

// computerAgent is one agent a computer has, as session_targets lists it.
type computerAgent struct {
	Agent string `json:"agent"`
	// DefaultModel runs when a member names no model, when the agent says.
	DefaultModel string   `json:"default_model,omitempty"`
	Models       []string `json:"models,omitempty"`
	// MoreModels counts the models left out of a long list.
	MoreModels int `json:"more_models,omitempty"`
}

const (
	// listedModels bounds how many models of one agent session_targets names.
	listedModels = 30
	// listAgentsFor bounds how long one computer may take to list its agents.
	listAgentsFor = 5 * time.Second
)

// listAgents is what a computer has to offer a member. A computer that does
// not answer in time lists none.
func (c roomComputers) listAgents(ctx context.Context, id string) []computerAgent {
	ctx, cancel := context.WithTimeout(ctx, listAgentsFor)
	defer cancel()
	agents, err := c.Agents(ctx, id)
	if err != nil {
		return nil
	}
	out := make([]computerAgent, len(agents))
	var asks sync.WaitGroup
	for i, agent := range agents {
		out[i].Agent = agent
		asks.Go(func() {
			models, err := c.Models(ctx, id, agent)
			if err != nil {
				return
			}
			for _, o := range models {
				if o.IsDefault {
					out[i].DefaultModel = o.Model
				}
				if len(out[i].Models) < listedModels {
					out[i].Models = append(out[i].Models, o.Model)
				} else {
					out[i].MoreModels++
				}
			}
		})
	}
	asks.Wait()
	return out
}
