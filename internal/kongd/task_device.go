//go:build !ios && !android

package kongd

import (
	"context"
	"sync"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/pathfmt"
)

// selectTaskDevice runs only for an explicit automatic placement request. The
// returned server ID is pinned to the new session before it starts executing.
func (s *Server) selectTaskDevice(ctx context.Context, requirements kongproto.DeviceRequirements, projectRoot string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if err := requirements.Validate(); err != nil {
		return "", err
	}
	requirements = requirements.Normalized()
	s.mu.Lock()
	localCard := s.currentNodeCardLocked()
	s.mu.Unlock()
	var best taskDeviceChoice
	if requirements.MatchesCard(localCard) {
		sample := s.localDeviceResources(projectRoot)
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
	peers := s.transports.peerHub.taskDevicePeers(requirements)
	var probes sync.WaitGroup
	choices := make([]taskDeviceChoice, len(peers))
	for i, peer := range peers {
		probes.Go(func() {
			var sample kongproto.DeviceResources
			err := peer.client.Call(ctx, "mesh.device.resources", map[string]string{"project_root": projectRoot}, &sample)
			if err == nil && requirements.MatchesResources(sample) {
				choices[i] = taskDeviceChoice{id: peer.id, activeTurns: sample.ActiveTurns}
			}
		})
	}
	probes.Wait()
	if err := ctx.Err(); err != nil {
		return "", err
	}
	for _, choice := range choices {
		if choice.preferredTo(best) {
			best = choice
		}
	}
	if best.id == "" {
		return "", kongproto.NewAPIError(kongproto.ErrCodeNoMatchingDevice, 409, "no online device meets the task requirements and can open the project directory")
	}
	return best.id, nil
}

type taskDevicePeer struct {
	id     string // the device's host ID, which every computer knows it by
	client *kongrpc.Client
}

func (h *peerHub) taskDevicePeers(requirements kongproto.DeviceRequirements) []taskDevicePeer {
	if h == nil {
		return nil
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	var peers []taskDevicePeer
	for id, p := range h.peers {
		p.mu.RLock()
		if p.online && p.client != nil && !p.closed && !p.record.Disabled && !p.authFailed && !p.caps.selfLoop &&
			!p.presence.dormant && p.presence.state != kongproto.NodePresenceRestarting && p.caps.card != nil && requirements.MatchesCard(*p.caps.card) {
			peers = append(peers, taskDevicePeer{id: pathfmt.FirstNonEmptyString(p.hostID, id), client: p.client})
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
