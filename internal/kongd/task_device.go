//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"strings"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/pathfmt"
)

// selectTaskDevice picks the computer that runs an agent for whoever left that
// to Kong. projectHost is the one with the project, empty for this one; any
// other has to be able to open its files.
func (s *Server) selectTaskDevice(ctx context.Context, requirements kongproto.DeviceRequirements, projectHost string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if err := requirements.Validate(); err != nil {
		return "", err
	}
	requirements = requirements.Normalized()
	s.mu.Lock()
	localCard := s.currentNodeCardLocked()
	projectHost = pathfmt.FirstNonEmptyString(strings.TrimSpace(projectHost), s.hostID)
	atHome := projectHost == s.hostID
	s.mu.Unlock()
	var best taskDeviceChoice
	if requirements.MatchesCard(localCard) && (atHome || opensOtherFiles(localCard)) {
		sample := s.localDeviceResources()
		if requirements.MatchesResources(sample) {
			best = taskDeviceChoice{id: pathfmt.LocalServerID, activeTurns: sample.ActiveTurns}
			if best.activeTurns == 0 {
				return best.id, nil
			}
		}
	}

	// Only already-connected peers with matching static attributes need a live
	// request. The calls run at once, outside the mesh locks; the probe's short
	// budget in the method table keeps a slow device from holding the choice.
	peers := s.transports.peerHub.taskDevicePeers(requirements, projectHost)
	probes, cancel := context.WithCancel(ctx)
	defer cancel()
	answers := make(chan taskDeviceChoice, len(peers))
	for _, peer := range peers {
		go func() {
			var sample kongproto.DeviceResources
			err := peer.client.Call(probes, "mesh.device.resources", struct{}{}, &sample)
			if err != nil || !requirements.MatchesResources(sample) {
				answers <- taskDeviceChoice{}
				return
			}
			answers <- taskDeviceChoice{id: peer.id, activeTurns: sample.ActiveTurns}
		}()
	}
	for range peers {
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case choice := <-answers:
			if choice.id != "" && choice.activeTurns == 0 {
				// None is freer than this one, and the first to say so is the
				// quickest to reach.
				return choice.id, nil
			}
			if choice.preferredTo(best) {
				best = choice
			}
		}
	}
	if best.id == "" {
		return "", kongproto.NewAPIError(kongproto.ErrCodeNoMatchingDevice, 409, "no online device meets the task requirements and can open the project's files")
	}
	return best.id, nil
}

// opensOtherFiles reports whether a computer can work in the project folder of
// another one.
func opensOtherFiles(card kongproto.NodeCard) bool {
	return card.Capabilities.MountStatus() == kongproto.AttachedWorkspaceStatusReady
}

// registerDevicePick has the app learn which computer Kong picks for a new
// chat, which it then makes there.
func (s *Server) registerDevicePick() {
	s.RegisterMethod("mesh.device.pick", func(ctx context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
		if !isYourDevice(p) {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "Device management requires authentication.")
		}
		var in struct {
			Requirements kongproto.DeviceRequirements `json:"requirements"`
		}
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
		}
		id, err := s.selectTaskDevice(ctx, in.Requirements, "")
		if err != nil {
			return nil, mapAgentError(err)
		}
		if id == pathfmt.LocalServerID {
			s.mu.Lock()
			id = s.hostID
			s.mu.Unlock()
		}
		return map[string]string{"host_id": id}, nil
	})
}

type taskDevicePeer struct {
	id     string // the device's host ID, which every computer knows it by
	client *kongrpc.Client
}

func (h *peerHub) taskDevicePeers(requirements kongproto.DeviceRequirements, projectHost string) []taskDevicePeer {
	if h == nil {
		return nil
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	var peers []taskDevicePeer
	for id, p := range h.peers {
		p.mu.RLock()
		if p.online && p.client != nil && !p.closed && !p.record.Disabled && !p.caps.selfLoop &&
			!p.presence.dormant && p.presence.state != kongproto.NodePresenceRestarting && p.caps.card != nil && requirements.MatchesCard(*p.caps.card) {
			if id := pathfmt.FirstNonEmptyString(p.hostID, id); id == projectHost || opensOtherFiles(*p.caps.card) {
				peers = append(peers, taskDevicePeer{id: id, client: p.client})
			}
		}
		p.mu.RUnlock()
	}
	return peers
}

type taskDeviceChoice struct {
	id          string
	activeTurns int
}

// Prefer fewer running turns, then this device, then a stable peer ID.
func (c taskDeviceChoice) preferredTo(other taskDeviceChoice) bool {
	if c.id == "" {
		return false
	}
	if other.id == "" || c.activeTurns != other.activeTurns {
		return other.id == "" || c.activeTurns < other.activeTurns
	}
	if other.id == pathfmt.LocalServerID {
		return false
	}
	return c.id == pathfmt.LocalServerID || c.id < other.id
}
