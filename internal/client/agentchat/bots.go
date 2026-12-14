package agentchat

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sort"
	"strings"
	"time"

	"kong/internal/agentproto"
)

// BotsHost provides gateway RPC hooks for BotsController.
type BotsHost interface {
	NormalizeServerID(serverID string) string
	QualifyServerEntityID(serverID, rawID string) string
	HasControlBackendFor(serverID string) bool
	ServerIDs() []string
	ServerLabel(serverID string) string
	RunAgentRPC(fn func())
	CallServerNode(ctx context.Context, serverID, method string, params, out any) error
	PostUIUpdate(fn func())
	InvalidateAllWindows()
}

// BotServerState caches one host's bots.
type BotServerState struct {
	Bots      []agentproto.BotView
	TimeZone  string
	Loaded    bool
	Loading   bool
	Err       string
	connected bool
}

// BotEntry is one bot as clients render it: the home host's view plus where it lives.
type BotEntry struct {
	agentproto.BotView
	ServerID string
	// HostLabel names the home host. It is empty when only one host has bots.
	HostLabel string
	// ChatSessionID and ProjectID are qualified with the home host.
	ChatSessionID string
	ProjectID     string
	Offline       bool
	// Assistant marks the one bot clients show as the user's assistant.
	Assistant bool
}

// BotsController merges the bots of every connected host.
type BotsController struct {
	host    BotsHost
	servers map[string]*BotServerState
	rev     uint64
	// all caches All() for rev, since rows and headers look bots up every frame.
	all    []BotEntry
	allRev uint64
	allOK  bool
}

// NewBotsController creates a BotsController backed by host.
func NewBotsController(host BotsHost) *BotsController {
	return &BotsController{host: host, servers: make(map[string]*BotServerState)}
}

func (c *BotsController) normSID(serverID string) string {
	if c != nil && c.host != nil {
		return c.host.NormalizeServerID(serverID)
	}
	if strings.TrimSpace(serverID) == "" {
		return localServerID
	}
	return serverID
}

func (c *BotsController) stateFor(serverID string) *BotServerState {
	sid := c.normSID(serverID)
	if c.servers == nil {
		c.servers = make(map[string]*BotServerState)
	}
	st := c.servers[sid]
	if st == nil {
		st = &BotServerState{}
		c.servers[sid] = st
	}
	return st
}

// Rev changes whenever any host's bot list changes, for render caches.
func (c *BotsController) Rev() uint64 {
	if c == nil {
		return 0
	}
	return c.rev
}

// ApplyList stores a host's bot list.
func (c *BotsController) ApplyList(serverID string, res agentproto.BotListResult) {
	st := c.stateFor(serverID)
	bots := make([]agentproto.BotView, len(res.Bots))
	for i := range res.Bots {
		bots[i] = res.Bots[i]
		bots[i].Bot = res.Bots[i].Bot.Clone()
	}
	st.Bots = bots
	if tz := strings.TrimSpace(res.TimeZone); tz != "" {
		st.TimeZone = tz
	}
	st.Loaded = true
	st.Loading = false
	st.Err = ""
	c.rev++
}

// HandleServerEvent applies an agent_bots_changed payload.
func (c *BotsController) HandleServerEvent(serverID string, raw json.RawMessage) bool {
	var res agentproto.BotListResult
	if json.Unmarshal(raw, &res) != nil {
		return false
	}
	c.ApplyList(serverID, res)
	return true
}

// RefreshForServerAsync reloads one host's bots.
func (c *BotsController) RefreshForServerAsync(serverID string) {
	c.RefreshThen(serverID, nil)
}

// RefreshThen reloads one host's bots, then calls onDone, when set, with the
// result.
func (c *BotsController) RefreshThen(serverID string, onDone func(error)) {
	if c == nil || c.host == nil {
		return
	}
	sid := c.normSID(serverID)
	st := c.stateFor(sid)
	if !c.host.HasControlBackendFor(sid) {
		if onDone != nil {
			onDone(errors.New("this computer is not connected"))
		}
		return
	}
	st.Loading = true
	c.host.RunAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		var res agentproto.BotListResult
		err := c.host.CallServerNode(ctx, sid, "agent.bots.list", nil, &res)
		c.host.PostUIUpdate(func() {
			cur := c.stateFor(sid)
			cur.Loading = false
			if err != nil {
				cur.Err = err.Error()
				// Retry on the next connection change instead of on every render.
				cur.Loaded = true
			} else {
				c.ApplyList(sid, res)
			}
			if onDone != nil {
				onDone(err)
			}
			c.host.InvalidateAllWindows()
		})
	})
}

// syncConnections loads bots from newly connected hosts and marks dropped hosts offline.
func (c *BotsController) syncConnections() {
	if c == nil || c.host == nil {
		return
	}
	live := make(map[string]bool)
	for _, sid := range c.host.ServerIDs() {
		sid = c.normSID(sid)
		live[sid] = true
		st := c.stateFor(sid)
		if !st.connected {
			st.connected = true
			st.Loaded = false
			c.rev++
		}
		if !st.Loaded && !st.Loading {
			c.RefreshForServerAsync(sid)
		}
	}
	for sid, st := range c.servers {
		if !live[sid] && st.connected {
			st.connected = false
			c.rev++
		}
	}
}

// All returns every bot from every host in a stable order: the assistant
// first, then the other bots by creation, offline hosts last. The assistant
// is the earliest main bot on a connected host, or on any host when none is
// connected; a second main bot is listed as an extra bot.
func (c *BotsController) All() []BotEntry {
	if c == nil {
		return nil
	}
	c.syncConnections()
	if c.allOK && c.allRev == c.rev {
		return c.all
	}
	hostsWithBots := 0
	for _, st := range c.servers {
		if len(st.Bots) > 0 {
			hostsWithBots++
		}
	}
	var out []BotEntry
	for sid, st := range c.servers {
		for _, v := range st.Bots {
			e := BotEntry{
				BotView:       v,
				ServerID:      sid,
				ChatSessionID: c.host.QualifyServerEntityID(sid, v.ChatSessionID),
				ProjectID:     c.host.QualifyServerEntityID(sid, v.ProjectID),
				Offline:       !st.connected,
			}
			if hostsWithBots > 1 {
				e.HostLabel = c.host.ServerLabel(sid)
			}
			out = append(out, e)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Offline != out[j].Offline {
			return !out[i].Offline
		}
		if out[i].CreatedAt != out[j].CreatedAt {
			return out[i].CreatedAt < out[j].CreatedAt
		}
		if out[i].ServerID != out[j].ServerID {
			return out[i].ServerID < out[j].ServerID
		}
		return out[i].ID < out[j].ID
	})
	if i := slices.IndexFunc(out, func(e BotEntry) bool { return e.Main }); i >= 0 {
		main := out[i]
		main.Assistant = true
		out = append([]BotEntry{main}, slices.Delete(out, i, i+1)...)
	}
	c.all, c.allRev, c.allOK = out, c.rev, true
	return out
}

// Assistant returns the user's assistant.
func (c *BotsController) Assistant() (BotEntry, bool) {
	all := c.All()
	if len(all) > 0 && all[0].Assistant {
		return all[0], true
	}
	return BotEntry{}, false
}

// Extras returns every bot except the assistant.
func (c *BotsController) Extras() []BotEntry {
	all := c.All()
	if len(all) > 0 && all[0].Assistant {
		return all[1:]
	}
	return all
}

// Find returns one bot.
func (c *BotsController) Find(serverID, botID string) (BotEntry, bool) {
	sid := c.normSID(serverID)
	for _, e := range c.All() {
		if e.ServerID == sid && e.ID == botID {
			return e, true
		}
	}
	return BotEntry{}, false
}

// FindByChat returns the bot whose chat is the qualified session ID.
func (c *BotsController) FindByChat(qualifiedSessionID string) (BotEntry, bool) {
	if strings.TrimSpace(qualifiedSessionID) == "" {
		return BotEntry{}, false
	}
	for _, e := range c.All() {
		if e.ChatSessionID == qualifiedSessionID {
			return e, true
		}
	}
	return BotEntry{}, false
}

// AnyLoaded reports whether at least one host has answered agent.bots.list.
func (c *BotsController) AnyLoaded() bool {
	if c == nil {
		return false
	}
	for _, st := range c.servers {
		if st.Loaded {
			return true
		}
	}
	return false
}

func (c *BotsController) call(serverID, method string, timeout time.Duration, in, out any, deliver func(error)) {
	if c == nil || c.host == nil {
		return
	}
	sid := c.normSID(serverID)
	if !c.host.HasControlBackendFor(sid) {
		if deliver != nil {
			deliver(errors.New("this computer is not connected"))
		}
		return
	}
	c.host.RunAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		err := c.host.CallServerNode(ctx, sid, method, in, out)
		c.host.PostUIUpdate(func() {
			if deliver != nil {
				deliver(err)
			}
			c.host.InvalidateAllWindows()
		})
	})
}

// UpsertAsync creates or updates a bot on serverID.
func (c *BotsController) UpsertAsync(serverID string, in agentproto.BotUpsertInput, onDone func(agentproto.BotView, error)) {
	var out agentproto.BotView
	c.call(serverID, "agent.bots.upsert", 60*time.Second, in, &out, func(err error) {
		if err == nil {
			c.mergeView(serverID, out)
		}
		if onDone != nil {
			onDone(out, err)
		}
	})
}

// mergeView applies one returned view immediately so the UI does not wait for the broadcast.
func (c *BotsController) mergeView(serverID string, v agentproto.BotView) {
	st := c.stateFor(serverID)
	for i := range st.Bots {
		if st.Bots[i].ID == v.ID {
			st.Bots[i] = v
			c.rev++
			return
		}
	}
	st.Bots = append(st.Bots, v)
	c.rev++
}

// DeleteAsync deletes a bot.
func (c *BotsController) DeleteAsync(serverID, botID string, onDone func(error)) {
	var out struct {
		OK bool `json:"ok"`
	}
	c.call(serverID, "agent.bots.delete", 60*time.Second, agentproto.BotIDInput{ID: botID}, &out, func(err error) {
		if err == nil {
			st := c.stateFor(serverID)
			for i := range st.Bots {
				if st.Bots[i].ID == botID {
					st.Bots = append(st.Bots[:i:i], st.Bots[i+1:]...)
					c.rev++
					break
				}
			}
		}
		if onDone != nil {
			onDone(err)
		}
	})
}

// NewChatAsync clears a bot chat's working context.
func (c *BotsController) NewChatAsync(serverID, botID string, onDone func(error)) {
	var out struct {
		OK bool `json:"ok"`
	}
	c.call(serverID, "agent.bots.new_chat", 30*time.Second, agentproto.BotIDInput{ID: botID}, &out, onDone)
}

// InstructionsAsync reads BOT.md.
func (c *BotsController) InstructionsAsync(serverID, botID string, onDone func(agentproto.BotInstructionsResult, error)) {
	var out agentproto.BotInstructionsResult
	c.call(serverID, "agent.bots.instructions.get", 15*time.Second, agentproto.BotIDInput{ID: botID}, &out, func(err error) {
		if onDone != nil {
			onDone(out, err)
		}
	})
}

// SaveInstructionsAsync saves BOT.md.
func (c *BotsController) SaveInstructionsAsync(serverID string, in agentproto.BotFileSaveInput, onDone func(agentproto.BotRevisionResult, error)) {
	var out agentproto.BotRevisionResult
	c.call(serverID, "agent.bots.instructions.save", 15*time.Second, in, &out, func(err error) {
		if onDone != nil {
			onDone(out, err)
		}
	})
}

// RemoveWatchAsync removes one item from a bot's watch list.
func (c *BotsController) RemoveWatchAsync(serverID, botID, itemID string, onDone func(error)) {
	var out struct {
		OK bool `json:"ok"`
	}
	c.call(serverID, "agent.bots.watch.remove", 15*time.Second, agentproto.BotWatchRemoveInput{ID: botID, ItemID: itemID}, &out, onDone)
}

// IsRevisionConflict reports whether err is a stale-revision save.
func IsRevisionConflict(err error) bool {
	return err != nil && strings.Contains(err.Error(), agentproto.ErrBotRevisionConflict.Error())
}

// IsMainExists reports whether err says the host already has an assistant.
func IsMainExists(err error) bool {
	return err != nil && strings.Contains(err.Error(), agentproto.ErrBotMainExists.Error())
}

// IsNameTaken reports whether err is a duplicate bot name.
func IsNameTaken(err error) bool {
	return err != nil && strings.Contains(err.Error(), agentproto.ErrBotNameTaken.Error())
}
