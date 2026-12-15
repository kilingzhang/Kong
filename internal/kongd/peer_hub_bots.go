//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/agentsvc/ctrlmcp"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/pathfmt"
)

// Bots watch the user's sessions on every computer. The peer hub already
// keeps each linked computer's session list current, so it hands those lists
// to the agent service instead of anyone asking the computers.

// otherComputer is one of the user's other computers as this server holds
// it: its name, its client (nil while not connected), and its sessions.
type otherComputer struct {
	hostID   string
	name     string
	cli      *kongrpc.Client
	sessions []agentproto.Session
	projects []agentproto.Project
}

// otherComputers lists the user's other computers whose session list this
// server holds, including one that is not connected right now, once each.
func (h *peerHub) otherComputers() []otherComputer {
	if h == nil || h.server == nil {
		return nil
	}
	h.server.mu.Lock()
	seen := map[string]bool{strings.ToLower(strings.TrimSpace(h.server.hostID)): true}
	h.server.mu.Unlock()
	h.mu.RLock()
	peers := make([]*peerEntry, 0, len(h.peers))
	for _, p := range h.peers {
		peers = append(peers, p)
	}
	h.mu.RUnlock()
	sort.Slice(peers, func(i, j int) bool { return peers[i].record.ID < peers[j].record.ID })

	var out []otherComputer
	for _, p := range peers {
		p.mu.RLock()
		hid := strings.ToLower(strings.TrimSpace(p.hostID))
		if p.caps.selfLoop || !p.idx.hasIndex || (hid != "" && seen[hid]) {
			p.mu.RUnlock()
			continue
		}
		seen[hid] = hid != ""
		c := otherComputer{
			hostID:   firstNonEmptyString(p.hostID, p.record.ID),
			name:     pathfmt.DisplayHostLabel(firstNonEmptyString(p.label, p.record.Label)),
			sessions: slices.Clone(p.idx.agentIndex.Sessions),
			projects: slices.Clone(p.idx.agentIndex.Projects),
		}
		if p.online {
			c.cli = p.client
		}
		p.mu.RUnlock()
		out = append(out, c)
	}
	return out
}

// peerSessionLists returns the session list of each of the user's other
// computers, as this server holds it, including one that is not connected
// right now.
func (h *peerHub) peerSessionLists() []agentsvc.PeerSessions {
	var out []agentsvc.PeerSessions
	for _, c := range h.otherComputers() {
		out = append(out, agentsvc.PeerSessions{HostID: c.hostID, Name: c.name, Sessions: c.sessions, Projects: c.projects})
	}
	return out
}

// peerSessionSearchTimeout bounds how long a bot's session_search waits for
// another computer to search its transcripts.
const peerSessionSearchTimeout = 20 * time.Second

// searchSessionsOnPeers runs session_search on each of the user's other
// computers at once. Each searches its own transcripts, as its own caller,
// so the search never spreads further.
func (h *peerHub) searchSessionsOnPeers(ctx context.Context, args json.RawMessage) []agentsvc.PeerSearch {
	computers := h.otherComputers()
	out := make([]agentsvc.PeerSearch, len(computers))
	var wg sync.WaitGroup
	for i, c := range computers {
		out[i].Name = c.name
		if c.cli == nil {
			out[i].Err = errors.New("not connected right now")
			continue
		}
		wg.Add(1)
		go func(i int, cli *kongrpc.Client) {
			defer wg.Done()
			callCtx, cancel := context.WithTimeout(ctx, peerSessionSearchTimeout)
			defer cancel()
			var res agentproto.CapabilityInvokeResult
			err := cli.Call(callCtx, "capability.invoke", agentproto.CapabilityInvokeRequest{Name: ctrlmcp.ToolSessionSearch, Args: args}, &res)
			switch {
			case errors.Is(err, context.DeadlineExceeded):
				out[i].Err = errors.New("did not answer in time")
			case err != nil:
				out[i].Err = err
			default:
				out[i].Result = res.Result
			}
		}(i, c.cli)
	}
	wg.Wait()
	return out
}

// settlesSession reports whether delta shows a session that finished, failed,
// or waits on the user, which bots want to hear about. A session at work says
// nothing yet.
func settlesSession(delta agentproto.IndexDelta) bool {
	return slices.ContainsFunc(delta.UpsertedSessions, func(sess agentproto.Session) bool {
		return sess.PendingCount > 0 || !sess.HasActiveWork()
	})
}

// botDevices lists the user's computers for bots, this one included.
func (h *peerHub) botDevices() []agentsvc.BotDevice {
	if h == nil || h.server == nil {
		return nil
	}
	h.server.mu.Lock()
	self := agentsvc.BotDevice{HostID: h.server.hostID, Name: h.server.currentHostLabelLocked(), Online: true, Self: true}
	h.server.mu.Unlock()
	out := []agentsvc.BotDevice{self}
	for _, c := range h.otherComputers() {
		out = append(out, agentsvc.BotDevice{HostID: c.hostID, Name: c.name, Online: c.cli != nil})
	}
	return out
}

// sessionPeer finds the computer that holds sessionID among the user's other
// computers. cli is nil when that computer is not connected right now.
func (h *peerHub) sessionPeer(sessionID string) (cli *kongrpc.Client, name string, found bool) {
	for _, c := range h.otherComputers() {
		if slices.ContainsFunc(c.sessions, func(sess agentproto.Session) bool { return sess.ID == sessionID }) {
			return c.cli, c.name, true
		}
	}
	return nil, "", false
}

// readSessionOnPeer runs session_read on the computer that holds the session
// a bot asks for, as the bot's session list names it. handled is false for
// a session on this computer, or a caller that is not a bot's chat.
func (s *Server) readSessionOnPeer(ctx context.Context, svc *agentsvc.Service, callerSessionID string, args json.RawMessage) (json.RawMessage, bool, error) {
	var in struct {
		SessionID string `json:"session_id"`
	}
	_ = json.Unmarshal(args, &in)
	id := strings.TrimSpace(in.SessionID)
	if id == "" || strings.EqualFold(id, "self") || s.transports.peerHub == nil || !svc.SessionSeesEveryComputer(callerSessionID) {
		return nil, false, nil
	}
	if _, _, ok := svc.FindSessionAny(id); ok {
		return nil, false, nil
	}
	cli, name, found := s.transports.peerHub.sessionPeer(id)
	if !found {
		return nil, false, nil
	}
	if cli == nil {
		return nil, true, kongproto.NewAPIError(kongproto.ErrCodeClientUnavailable, 503, fmt.Sprintf("%s is not connected right now", name))
	}
	var out agentproto.CapabilityInvokeResult
	if err := cli.Call(ctx, "capability.invoke", agentproto.CapabilityInvokeRequest{Name: ctrlmcp.ToolSessionRead, Args: args}, &out); err != nil {
		return nil, true, fmt.Errorf("%s: %w", name, err)
	}
	return out.Result, true, nil
}
