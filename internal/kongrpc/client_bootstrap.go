package kongrpc

import (
	"context"
	"errors"
	"kong/internal/kongproto"
	"maps"
	"net/http"
	"strings"
	"time"
)

// ClientBootstrapOptions configures server.bootstrap payload slimming and
// conditional cache-hit / delta catch-up on connect and reconnect.
type ClientBootstrapOptions struct {
	OmitArchived       bool
	OmitMutationIndex  bool
	KnownIndexRevision uint64
	KnownInstanceID    string
	KnownPeerRevisions map[string]kongproto.PeerIndexCursor
	// NeedLegacyDevicePreferences requests the one-time pre-migration MeshProfile
	// snapshot used to adopt per-device settings on this installation.
	NeedLegacyDevicePreferences bool
}

// SetNeedLegacyDevicePreferences controls whether later bootstraps ask the
// server for the one-time per-device settings migration snapshot.
func (c *Client) SetNeedLegacyDevicePreferences(need bool) {
	if c == nil {
		return
	}
	c.needLegacyDevicePrefs.Store(need)
}

// RecordAgentIndexRevision updates the client's cached AgentIndex revision so
// subsequent Reconnect/Bootstrap calls can skip or delta-catch-up an index.
func (c *Client) RecordAgentIndexRevision(rev uint64) {
	if c == nil || rev == 0 {
		return
	}
	c.mu.Lock()
	if rev > c.lastIndexRev {
		c.lastIndexRev = rev
	}
	c.mu.Unlock()
}

// RecordPeerAgentIndexRevision updates the client's cached watermark for one
// mesh peer so subsequent Reconnect/Bootstrap calls skip unchanged peer indexes
// or receive compact deltas inside MeshNodes.
func (c *Client) RecordPeerAgentIndexRevision(nodeID, instanceID string, rev uint64) {
	id := strings.TrimSpace(nodeID)
	inst := strings.TrimSpace(instanceID)
	if c == nil || id == "" || inst == "" || rev == 0 {
		return
	}
	c.mu.Lock()
	if c.lastPeerRevs == nil {
		c.lastPeerRevs = make(map[string]kongproto.PeerIndexCursor)
	}
	prev := c.lastPeerRevs[id]
	if prev.InstanceID != inst || rev > prev.Revision {
		c.lastPeerRevs[id] = kongproto.PeerIndexCursor{InstanceID: inst, Revision: rev}
	}
	c.mu.Unlock()
}

func (c *Client) Bootstrap(ctx context.Context) (BootstrapOutput, uint64, error) {
	var out BootstrapOutput
	var in *BootstrapInput
	c.mu.Lock()
	wantTickets := c.opts.WantDataTickets || (!strings.HasPrefix(c.endpoint, "unix://") && c.opts.CustomDial == nil)
	lite := c.opts.LiteBootstrap
	omitArch := c.opts.Bootstrap.OmitArchived
	knownInst := c.lastInstanceID
	knownRev := c.lastIndexRev
	if knownInst == "" && c.opts.Bootstrap.KnownInstanceID != "" {
		knownInst = strings.TrimSpace(c.opts.Bootstrap.KnownInstanceID)
		knownRev = c.opts.Bootstrap.KnownIndexRevision
	}
	var knownPeers map[string]kongproto.PeerIndexCursor
	if len(c.lastPeerRevs) > 0 {
		knownPeers = maps.Clone(c.lastPeerRevs)
	} else if len(c.opts.Bootstrap.KnownPeerRevisions) > 0 {
		knownPeers = maps.Clone(c.opts.Bootstrap.KnownPeerRevisions)
	}
	needLegacy := c.needLegacyDevicePrefs.Load()
	c.mu.Unlock()
	if wantTickets || lite || omitArch || (knownRev > 0 && knownInst != "") || len(knownPeers) > 0 || needLegacy {
		in = &BootstrapInput{
			WantDataTickets:             wantTickets,
			Lite:                        lite,
			OmitArchived:                omitArch,
			KnownIndexRevision:          knownRev,
			KnownInstanceID:             knownInst,
			KnownPeerRevisions:          knownPeers,
			NeedLegacyDevicePreferences: needLegacy,
		}
	}
	seq, err := c.Call(ctx, "server.bootstrap", in, &out)
	if err != nil && !lite {
		var apiErr *kongproto.APIError
		if errors.As(err, &apiErr) && (apiErr.Code == kongproto.ErrCodeTooLarge || apiErr.Status == http.StatusRequestEntityTooLarge) {
			var liteOut BootstrapOutput
			liteSeq, liteErr := c.Call(ctx, "server.bootstrap", &BootstrapInput{
				WantDataTickets:             wantTickets,
				Lite:                        true,
				OmitArchived:                omitArch,
				KnownIndexRevision:          knownRev,
				KnownInstanceID:             knownInst,
				NeedLegacyDevicePreferences: needLegacy,
			}, &liteOut)
			if liteErr == nil {
				out, seq, err = liteOut, liteSeq, nil
			}
		}
	}
	if err != nil {
		return out, seq, err
	}
	now := time.Now()
	c.mu.Lock()
	c.status = out.ServerStatus
	if inst := strings.TrimSpace(out.ServerStatus.InstanceID); inst != "" {
		if c.lastInstanceID != "" && c.lastInstanceID != inst {
			c.lastIndexRev = 0
		}
		c.lastInstanceID = inst
	}
	if !out.AgentIndexUnchanged {
		if n := len(out.AgentIndexDeltas); n > 0 {
			if rev := out.AgentIndexDeltas[n-1].Revision; rev > c.lastIndexRev {
				c.lastIndexRev = rev
			}
		} else if out.AgentIndex.Revision > 0 {
			c.lastIndexRev = out.AgentIndex.Revision
		}
	}
	if len(out.MeshNodes) > 0 {
		if c.lastPeerRevs == nil {
			c.lastPeerRevs = make(map[string]kongproto.PeerIndexCursor, len(out.MeshNodes))
		}
		for _, node := range out.MeshNodes {
			if node.IsIngress {
				continue
			}
			id := strings.TrimSpace(node.ID)
			inst := strings.TrimSpace(node.InstanceID)
			if id == "" || inst == "" {
				continue
			}
			switch {
			case node.AgentIndexUnchanged:
				if prev, ok := knownPeers[id]; ok && prev.InstanceID == inst && prev.Revision > 0 {
					c.lastPeerRevs[id] = prev
				}
			case len(node.AgentIndexDeltas) > 0:
				rev := node.AgentIndexDeltas[len(node.AgentIndexDeltas)-1].Revision
				if rev > 0 {
					c.lastPeerRevs[id] = kongproto.PeerIndexCursor{InstanceID: inst, Revision: rev}
				}
			case node.AgentIndex.Revision > 0:
				c.lastPeerRevs[id] = kongproto.PeerIndexCursor{InstanceID: inst, Revision: node.AgentIndex.Revision}
			}
		}
	}
	if out.State.Revision >= c.state.Revision {
		c.state = out.State
	}
	if len(out.DataTickets) > 0 {
		exp := now.Add(12 * time.Second)
		for tid, tok := range out.DataTickets {
			c.dataTickets[tid] = cachedDataTicket{token: tok, expiresAt: exp}
		}
	}
	c.mu.Unlock()
	return out, seq, nil
}
