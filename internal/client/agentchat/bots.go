package agentchat

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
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
	Bots []agentproto.BotView
	// TimeZone is the zone routines run in; TimeZoneSetting is the user's
	// choice, empty to follow the host.
	TimeZone        string
	TimeZoneSetting string
	// Apps are what the bots there can use, by name.
	Apps []agentproto.BotApp
	// Secrets are the names of the secrets they can use in commands.
	Secrets   []agentproto.BotSecret
	Loaded    bool
	Loading   bool
	Err       string
	again     unanswered
	connected bool
	// userPicture is the picture of the user's account there, kept while the
	// computer is away. userKnown says that it has answered.
	userPicture          agentproto.BotAvatarImage
	userAsked, userKnown bool
}

// BotEntry is one bot as clients render it: the home host's view plus where
// it lives. Primary is true for one entry at most, across every host.
type BotEntry struct {
	agentproto.BotView
	ServerID string
	// HostLabel names the home host. It is empty when only one host has bots.
	HostLabel string
	// ChatSessionID is qualified with the home host.
	ChatSessionID string
	Offline       bool
}

// BotSection is a named group of bots in the sidebar.
type BotSection struct {
	Name string
	Bots []BotEntry
}

// BotRoster is how clients list the bots: the main list with the primary bot
// first and the pinned ones after it, the user's sections, and the hidden bots.
type BotRoster struct {
	Main     []BotEntry
	Sections []BotSection
	Hidden   []BotEntry
}

// Tiles are the bots on top of the list: the primary one and the pinned ones.
func (r BotRoster) Tiles() []BotEntry { return r.Main[:r.tiles()] }

// Rows are the bots of the main list under the tiles.
func (r BotRoster) Rows() []BotEntry { return r.Main[r.tiles():] }

func (r BotRoster) tiles() int {
	if i := slices.IndexFunc(r.Main, func(e BotEntry) bool { return !e.Primary && !e.Pinned }); i >= 0 {
		return i
	}
	return len(r.Main)
}

// BotsUsage is the usage of every connected host's bots.
type BotsUsage struct {
	Days []string // oldest first
	Rows []BotsUsageRow
}

// BotsUsageRow is one bot's tokens from one source on one day.
type BotsUsageRow struct {
	agentproto.BotUsageRow
	ServerID string
}

// ErrBotHostOffline reports a call to a computer Kong is not connected to.
var ErrBotHostOffline = errors.New("this computer is not connected")

// BotsController merges the bots of every connected host.
type BotsController struct {
	host    BotsHost
	servers map[string]*BotServerState
	rev     uint64
	// all and roster are cached for rev, since rows and headers look bots up every frame.
	all       []BotEntry
	roster    BotRoster
	cachedRev uint64
	cached    bool
	// pictures holds uploaded avatars by content hash. A nil value is on its
	// way, or failed and is asked for again when a computer reconnects.
	pictures map[string][]byte
	// steppedBack names the primary bots this client asked to step back.
	steppedBack map[string]bool
	notices     botNotices
	signIns     map[appAccountKey]*AppSignIn
	device      botDevice
	screens     botScreens

	// OnNotice shows a bot's notification in this app, or removes it when the
	// notice says Clear. OnChanged runs after a host's list arrived.
	OnNotice func(agentproto.BotNotice)
	// TellsUser reports whether a computer has something else than its bots
	// that it tells the user about, and so has to know where they are.
	TellsUser func(serverID string) bool
	OnChanged func()
	// OnSignInPage opens the page of an app's sign-in on this device. A
	// device that can tell calls closed when the user closed the page.
	// OnSignInDone runs when the browser came back from it.
	OnSignInPage func(url string, closed func())
	OnSignInDone func()
	// OnDeviceApps runs when the user allowed or refused an app of this device.
	OnDeviceApps func()
	// OnBotComputer runs when what a computer keeps for bots changed, such as
	// the browser while it is downloaded.
	OnBotComputer func(serverID string)
}

// NewBotsController creates a BotsController backed by host.
func NewBotsController(host BotsHost) *BotsController {
	return &BotsController{host: host, servers: map[string]*BotServerState{}, pictures: map[string][]byte{}, steppedBack: map[string]bool{}, notices: newBotNotices(), signIns: map[appAccountKey]*AppSignIn{}, screens: newBotScreens()}
}

func (c *BotsController) stateFor(serverID string) *BotServerState {
	sid := c.host.NormalizeServerID(serverID)
	st := c.servers[sid]
	if st == nil {
		st = &BotServerState{}
		c.servers[sid] = st
	}
	return st
}

// ForgetServers drops the bots of every host. The computer a phone goes
// through names the user's other computers its own way, so once the phone goes
// through another one, nothing connects under the old names again: their bots
// would stay beside the same bots under the new names, as if offline.
func (c *BotsController) ForgetServers() {
	for sid := range c.servers {
		c.forgetScreens(sid)
	}
	clear(c.servers)
	clear(c.notices.sent)
	c.rev++
}

// Rev changes whenever any host's bot list changes, for render caches.
func (c *BotsController) Rev() uint64 { return c.rev }

// ApplyList stores a host's bot list.
func (c *BotsController) ApplyList(serverID string, res agentproto.BotListResult) {
	st := c.stateFor(serverID)
	afterAway := !st.Loaded
	if afterAway {
		c.forgetScreens(c.host.NormalizeServerID(serverID))
	}
	st.Bots = res.Bots
	st.TimeZone, st.TimeZoneSetting = res.TimeZone, res.TimeZoneSetting
	st.Apps, st.Secrets = sortApps(res.Apps), res.Secrets
	st.Loaded, st.Loading, st.Err = true, false, ""
	st.again.answered()
	c.rev++
	c.keepOnePrimary()
	c.dropReadNotices(c.host.NormalizeServerID(serverID), afterAway)
	if c.OnChanged != nil {
		c.OnChanged()
	}
}

// HandleServerEvent applies a host's bot event: agent_bots_changed,
// agent_bot_notice, agent_bot_device_call, or agent_bot_screen. It reports
// whether something on screen may have changed.
func (c *BotsController) HandleServerEvent(serverID, event string, raw json.RawMessage) bool {
	switch event {
	case "agent_bot_notice":
		c.handleNotice(serverID, raw)
		return false
	case "agent_bot_device_call":
		c.handleDeviceCall(serverID, raw)
		return false
	case "agent_bot_screen":
		c.handleScreen(serverID, raw)
		return true
	}
	var res agentproto.BotListResult
	if json.Unmarshal(raw, &res) != nil {
		return false
	}
	c.ApplyList(serverID, res)
	return true
}

// RefreshForServerAsync reloads one host's bots.
func (c *BotsController) RefreshForServerAsync(serverID string) { c.RefreshThen(serverID, nil) }

// RefreshThen reloads one host's bots, then calls onDone, when set, with the result.
func (c *BotsController) RefreshThen(serverID string, onDone func(error)) {
	sid := c.host.NormalizeServerID(serverID)
	if c.host.HasControlBackendFor(sid) {
		c.stateFor(sid).Loading = true
	}
	var res agentproto.BotListResult
	c.call(sid, "agent.bots.list", 15*time.Second, nil, &res, func(err error) {
		switch {
		case err == nil:
			c.ApplyList(sid, res)
		case !errors.Is(err, ErrBotHostOffline):
			st := c.stateFor(sid)
			// Loaded, so the next try does not come with the next frame.
			st.Loading, st.Loaded, st.Err = false, true, err.Error()
			st.again.failed(c.host.PostUIUpdate, "bots", func() {
				if !st.Loading {
					c.RefreshForServerAsync(sid)
				}
			})
		}
		if onDone != nil {
			onDone(err)
		}
	})
}

// syncConnections loads bots from newly connected hosts and marks dropped hosts offline.
func (c *BotsController) syncConnections() {
	live := make(map[string]bool)
	for _, sid := range c.host.ServerIDs() {
		sid = c.host.NormalizeServerID(sid)
		live[sid] = true
		st := c.stateFor(sid)
		if !st.connected {
			st.connected, st.Loaded, st.userAsked = true, false, false
			c.rev++
			maps.DeleteFunc(c.pictures, func(_ string, data []byte) bool { return data == nil })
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

// primary finds the user's primary bot: the one made primary last, on a
// connected host when there is one.
func (c *BotsController) primary() (serverID, botID string) {
	var best agentproto.BotView
	bestLive := false
	for sid, st := range c.servers {
		for _, v := range st.Bots {
			if !v.Primary {
				continue
			}
			newer := cmp.Or(cmp.Compare(v.PrimaryAtMs, best.PrimaryAtMs), cmp.Compare(best.ID, v.ID)) > 0
			if botID == "" || (st.connected && !bestLive) || (st.connected == bestLive && newer) {
				serverID, botID, best, bestLive = sid, v.ID, v, st.connected
			}
		}
	}
	return serverID, botID
}

// keepOnePrimary asks other connected hosts to let go of their primary bot
// once two have one, so only one bot checks in on the user. Every client
// picks the same winner, the one made primary last.
func (c *BotsController) keepOnePrimary() {
	winner, _ := c.primary()
	for sid, st := range c.servers {
		if sid == winner || !st.connected {
			continue
		}
		for _, v := range st.Bots {
			if v.Primary && !c.steppedBack[v.ID] {
				c.steppedBack[v.ID] = true
				c.setPrimary(sid, "", nil)
			}
		}
	}
}

func (c *BotsController) refreshCache() {
	c.syncConnections()
	if c.cached && c.cachedRev == c.rev {
		return
	}
	primarySID, primaryID := c.primary()
	hostsWithBots := 0
	for _, st := range c.servers {
		if len(st.Bots) > 0 {
			hostsWithBots++
		}
	}
	var all []BotEntry
	for sid, st := range c.servers {
		for _, v := range st.Bots {
			v.Primary = sid == primarySID && v.ID == primaryID
			// A bot at work is not yet something new to read. Its dot waits
			// until it stops.
			if v.State == agentproto.BotStateWorking {
				v.UnreadCount = 0
			}
			e := BotEntry{BotView: v, ServerID: sid, ChatSessionID: c.host.QualifyServerEntityID(sid, v.ChatSessionID), Offline: !st.connected}
			if hostsWithBots > 1 {
				e.HostLabel = c.host.ServerLabel(sid)
			}
			all = append(all, e)
		}
	}
	slices.SortFunc(all, func(a, b BotEntry) int {
		return cmp.Or(
			firstTrue(a.Primary, b.Primary), firstTrue(a.Pinned, b.Pinned),
			cmp.Compare(a.Order, b.Order), cmp.Compare(a.CreatedAt, b.CreatedAt),
			cmp.Compare(a.ServerID, b.ServerID), cmp.Compare(a.ID, b.ID),
		)
	})
	var roster BotRoster
	for _, e := range all {
		switch {
		case e.Hidden:
			roster.Hidden = append(roster.Hidden, e)
		case e.Section == "" || e.Primary || e.Pinned:
			roster.Main = append(roster.Main, e)
		default:
			i := slices.IndexFunc(roster.Sections, func(s BotSection) bool { return strings.EqualFold(s.Name, e.Section) })
			if i < 0 {
				i = len(roster.Sections)
				roster.Sections = append(roster.Sections, BotSection{Name: e.Section})
			}
			roster.Sections[i].Bots = append(roster.Sections[i].Bots, e)
		}
	}
	slices.SortFunc(roster.Sections, func(a, b BotSection) int {
		return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})
	c.all, c.roster, c.cachedRev, c.cached = all, roster, c.rev, true
}

// firstTrue orders true before false.
func firstTrue(a, b bool) int {
	switch {
	case a == b:
		return 0
	case a:
		return -1
	}
	return 1
}

// All returns every bot of every host: the primary bot, then pinned bots,
// then by place in the sidebar and age.
func (c *BotsController) All() []BotEntry {
	c.refreshCache()
	return c.all
}

// Roster returns the bots grouped as the sidebar lists them.
func (c *BotsController) Roster() BotRoster {
	c.refreshCache()
	return c.roster
}

// Primary returns the user's primary bot.
func (c *BotsController) Primary() (BotEntry, bool) {
	if all := c.All(); len(all) > 0 && all[0].Primary {
		return all[0], true
	}
	return BotEntry{}, false
}

// Find returns one bot.
func (c *BotsController) Find(serverID, botID string) (BotEntry, bool) {
	sid := c.host.NormalizeServerID(serverID)
	for _, e := range c.All() {
		if e.ServerID == sid && e.ID == botID {
			return e, true
		}
	}
	return BotEntry{}, false
}

// FindByChat returns the bot whose chat is the qualified session ID.
func (c *BotsController) FindByChat(qualifiedSessionID string) (BotEntry, bool) {
	if qualifiedSessionID == "" {
		return BotEntry{}, false
	}
	for _, e := range c.All() {
		if e.ChatSessionID == qualifiedSessionID {
			return e, true
		}
	}
	return BotEntry{}, false
}

// NameTaken reports whether another bot, on any host, has this name.
func (c *BotsController) NameTaken(name, exceptBotID string) bool {
	name = agentproto.NormalizeBotName(name)
	return slices.ContainsFunc(c.All(), func(e BotEntry) bool { return e.ID != exceptBotID && strings.EqualFold(e.Name, name) })
}

// AnyLoaded reports whether at least one host has answered agent.bots.list.
func (c *BotsController) AnyLoaded() bool {
	c.syncConnections()
	for _, st := range c.servers {
		if st.Loaded {
			return true
		}
	}
	return false
}

func (c *BotsController) call(serverID, method string, timeout time.Duration, in, out any, deliver func(error)) {
	sid := c.host.NormalizeServerID(serverID)
	if !c.host.HasControlBackendFor(sid) {
		if deliver != nil {
			deliver(ErrBotHostOffline)
		}
		return
	}
	if out == nil {
		out = &struct {
			OK bool `json:"ok"`
		}{}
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

// callView runs a call that returns the changed bot and applies it at once,
// so the UI does not wait for the broadcast.
func (c *BotsController) callView(serverID, method string, in any, onDone func(agentproto.BotView, error)) {
	var out agentproto.BotView
	c.call(serverID, method, 60*time.Second, in, &out, func(err error) {
		if err == nil {
			st := c.stateFor(serverID)
			if i := slices.IndexFunc(st.Bots, func(v agentproto.BotView) bool { return v.ID == out.ID }); i >= 0 {
				st.Bots[i] = out
			} else {
				st.Bots = append(st.Bots, out)
			}
			c.rev++
			c.keepOnePrimary()
		}
		if onDone != nil {
			onDone(out, err)
		}
	})
}

// patch changes a cached bot ahead of the host's answer.
func (c *BotsController) patch(serverID, botID string, change func(*agentproto.BotView)) {
	st := c.stateFor(serverID)
	if i := slices.IndexFunc(st.Bots, func(v agentproto.BotView) bool { return v.ID == botID }); i >= 0 {
		change(&st.Bots[i])
		c.rev++
	}
}

// UpsertAsync creates or updates a bot on serverID.
func (c *BotsController) UpsertAsync(serverID string, in agentproto.BotUpsertInput, onDone func(agentproto.BotView, error)) {
	c.callView(serverID, "agent.bots.upsert", in, onDone)
}

// SetNotificationsOffAsync turns a bot's notifications off or on. The switch
// moves at once and goes back when the host refuses.
func (c *BotsController) SetNotificationsOffAsync(e BotEntry, off bool, onErr func(error)) {
	c.patch(e.ServerID, e.ID, func(v *agentproto.BotView) { v.NotificationsOff = off })
	c.UpsertAsync(e.ServerID, agentproto.BotUpsertInput{ID: e.ID, NotificationsOff: &off}, func(_ agentproto.BotView, err error) {
		if err != nil {
			c.patch(e.ServerID, e.ID, func(v *agentproto.BotView) { v.NotificationsOff = !off })
			onErr(err)
		}
	})
}

// DuplicateAsync copies a bot under a new name.
func (c *BotsController) DuplicateAsync(serverID, botID, name string, onDone func(agentproto.BotView, error)) {
	c.callView(serverID, "agent.bots.duplicate", agentproto.BotDuplicateInput{ID: botID, Name: name}, onDone)
}

// DeleteAsync deletes a bot.
func (c *BotsController) DeleteAsync(serverID, botID string, onDone func(error)) {
	c.call(serverID, "agent.bots.delete", 60*time.Second, agentproto.BotIDInput{ID: botID}, nil, func(err error) {
		if err == nil {
			st := c.stateFor(serverID)
			st.Bots = slices.DeleteFunc(slices.Clone(st.Bots), func(v agentproto.BotView) bool { return v.ID == botID })
			c.rev++
		}
		if onDone != nil {
			onDone(err)
		}
	})
}

// NewChatAsync clears a bot chat's working context.
func (c *BotsController) NewChatAsync(serverID, botID string, onDone func(error)) {
	c.call(serverID, "agent.bots.new_chat", 30*time.Second, agentproto.BotIDInput{ID: botID}, nil, onDone)
}

// PatAsync pats a bot. The line in its chat shows at once, and again as the
// host tells it to every device.
func (c *BotsController) PatAsync(serverID, botID string, at time.Time, onErr func(error)) {
	c.patch(serverID, botID, func(v *agentproto.BotView) { v.Pats, _ = agentproto.AddBotPat(v.Pats, at.UnixMilli()) })
	c.call(serverID, "agent.bots.pat", 30*time.Second, agentproto.BotPatInput{ID: botID, AtMs: at.UnixMilli()}, nil, func(err error) {
		if err != nil {
			onErr(err)
		}
	})
}

// ReactAsync puts an emoji on a message of a bot's chat, or takes it back. It
// shows at once, and goes again when the host refuses it.
func (c *BotsController) ReactAsync(serverID string, in agentproto.BotReactInput, onErr func(error)) {
	apply := func(in agentproto.BotReactInput) {
		c.patch(serverID, in.ID, func(v *agentproto.BotView) {
			if next, err := agentproto.ApplyReaction(v.Reactions, in); err == nil {
				v.Reactions = next
			}
		})
	}
	apply(in)
	c.call(serverID, "agent.bots.react", 30*time.Second, in, nil, func(err error) {
		if err != nil {
			in.Remove = !in.Remove
			apply(in)
			onErr(err)
		}
	})
}

// CheckInNowAsync has a bot look after the user now.
func (c *BotsController) CheckInNowAsync(serverID, botID string, onDone func(error)) {
	c.call(serverID, "agent.bots.check_in", 30*time.Second, agentproto.BotIDInput{ID: botID}, nil, onDone)
}

// TodayAsync loads what waits for the user with a bot and what it did today.
func (c *BotsController) TodayAsync(serverID, botID string, onDone func(agentproto.BotTodayResult, error)) {
	var out agentproto.BotTodayResult
	c.call(serverID, "agent.bots.today", 15*time.Second, agentproto.BotTodayInput{ID: botID}, &out, func(err error) { onDone(out, err) })
}

// MemoriesAsync loads what a bot remembers.
func (c *BotsController) MemoriesAsync(serverID, botID string, onDone func(agentproto.BotMemoriesResult, error)) {
	var out agentproto.BotMemoriesResult
	c.call(serverID, "agent.bots.memories", 15*time.Second, agentproto.BotMemoriesInput{ID: botID}, &out, func(err error) { onDone(out, err) })
}

// InterestsAsync loads what the user cares about, as a bot knows it.
func (c *BotsController) InterestsAsync(serverID, botID string, onDone func(agentproto.BotInterestsView, error)) {
	var out agentproto.BotInterestsView
	c.call(serverID, "agent.bots.interests.list", 15*time.Second, agentproto.BotInterestsInput{BotID: botID}, &out, func(err error) { onDone(out, err) })
}

// SaveInterestAsync puts something on the list of what the user cares about,
// or changes it.
func (c *BotsController) SaveInterestAsync(serverID string, in agentproto.BotInterestSaveInput, onDone func(agentproto.Interest, error)) {
	var out agentproto.Interest
	c.call(serverID, "agent.bots.interests.save", 15*time.Second, in, &out, func(err error) { onDone(out, err) })
}

// RemoveInterestAsync takes something off that list for good.
func (c *BotsController) RemoveInterestAsync(serverID, id string, onDone func(error)) {
	c.call(serverID, "agent.bots.interests.remove", 15*time.Second, agentproto.BotInterestRemoveInput{ID: id}, nil, onDone)
}

// ReadInterestsAsync has Kong read what the user wrote now instead of at night.
func (c *BotsController) ReadInterestsAsync(serverID string, onDone func(error)) {
	c.call(serverID, "agent.bots.interests.read", 15*time.Second, nil, nil, onDone)
}

// LifeAsync loads how a bot feels, its diary, trips, and album, and how it grew.
func (c *BotsController) LifeAsync(serverID, botID string, onDone func(agentproto.BotLife, error)) {
	var out agentproto.BotLife
	c.call(serverID, "agent.bots.life", 15*time.Second, agentproto.BotIDInput{ID: botID}, &out, func(err error) { onDone(out, err) })
}

// AlbumAsync puts a photo of a bot into its album, or takes one out.
func (c *BotsController) AlbumAsync(serverID, botID, file string, out bool, onDone func(error)) {
	c.call(serverID, "agent.bots.album", 15*time.Second, agentproto.BotAlbumInput{ID: botID, File: file, Out: out}, nil, onDone)
}

// RestAsync has a companion bot sleep, wake up, rest, or come home.
func (c *BotsController) RestAsync(serverID, botID, do string, onDone func(error)) {
	c.call(serverID, "agent.bots.rest", 15*time.Second, agentproto.BotRestInput{ID: botID, Do: do}, nil, onDone)
}

// SetCompanionAsync gives a bot a life of its own or takes it away. The switch
// moves at once and goes back when the host refuses.
func (c *BotsController) SetCompanionAsync(e BotEntry, on bool, onErr func(error)) {
	was := e.Companion
	c.patch(e.ServerID, e.ID, func(v *agentproto.BotView) { v.Companion = &on })
	c.UpsertAsync(e.ServerID, agentproto.BotUpsertInput{ID: e.ID, Companion: &on}, func(_ agentproto.BotView, err error) {
		if err != nil {
			c.patch(e.ServerID, e.ID, func(v *agentproto.BotView) { v.Companion = was })
			onErr(err)
		}
	})
}

// ForgetAsync has a bot forget one memory for good.
func (c *BotsController) ForgetAsync(serverID, botID, memoryID string, onDone func(error)) {
	c.call(serverID, "agent.bots.forget", 15*time.Second, agentproto.BotForgetInput{ID: botID, MemoryID: memoryID}, nil, onDone)
}

// SetPrimaryAsync makes a bot the user's primary bot in place of the one
// they have, on this host or another.
func (c *BotsController) SetPrimaryAsync(serverID, botID string, onDone func(error)) {
	home := c.host.NormalizeServerID(serverID)
	c.setPrimary(home, botID, func(err error) {
		if err == nil {
			delete(c.steppedBack, botID)
			for _, e := range slices.Clone(c.all) {
				if e.ServerID == home || e.Offline {
					continue
				}
				if st := c.servers[e.ServerID]; slices.ContainsFunc(st.Bots, func(v agentproto.BotView) bool { return v.ID == e.ID && v.Primary }) {
					c.patch(e.ServerID, e.ID, func(v *agentproto.BotView) { v.Primary = false })
					c.setPrimary(e.ServerID, "", nil)
				}
			}
			c.RefreshForServerAsync(home)
		}
		if onDone != nil {
			onDone(err)
		}
	})
}

func (c *BotsController) setPrimary(serverID, botID string, onDone func(error)) {
	c.call(serverID, "agent.bots.set_primary", 15*time.Second, agentproto.BotIDInput{ID: botID}, nil, func(err error) {
		if err == nil {
			c.patch(serverID, botID, func(v *agentproto.BotView) { v.Primary, v.PrimaryAtMs = true, time.Now().UnixMilli() })
		}
		if onDone != nil {
			onDone(err)
		}
	})
}

// BotPlaces says where bots sit in the sidebar, by the host they live on.
type BotPlaces map[string][]agentproto.BotPlace

func (p BotPlaces) add(e BotEntry, section string, pinned bool, order int) {
	if !e.Offline {
		p[e.ServerID] = append(p[e.ServerID], agentproto.BotPlace{ID: e.ID, Section: section, Pinned: pinned, Order: order})
	}
}

func (e BotEntry) same(o BotEntry) bool { return e.ServerID == o.ServerID && e.ID == o.ID }

// MoveNextTo returns the places after moved is dropped before or after
// target. It joins target's section, and the pinned bots when it lands among them.
func (r BotRoster) MoveNextTo(moved, target BotEntry, after bool) BotPlaces {
	if moved.Primary || moved.Offline || moved.same(target) {
		return nil
	}
	group, section := r.Main, ""
	for _, sec := range r.Sections {
		if slices.ContainsFunc(sec.Bots, target.same) {
			group, section = sec.Bots, sec.Name
		}
	}
	list := slices.DeleteFunc(slices.Clone(group), moved.same)
	i := slices.IndexFunc(list, target.same)
	if i < 0 {
		return nil
	}
	// Next to the primary bot are the pinned ones.
	pinned := target.Pinned || target.Primary
	if after || target.Primary {
		i++
	}
	list = slices.Insert(list, i, moved)
	places := BotPlaces{}
	for order, e := range list {
		if e.same(moved) {
			places.add(e, section, pinned, order)
		} else {
			places.add(e, e.Section, e.Pinned, order)
		}
	}
	return places
}

// MoveToSection returns the place of a bot moved to the end of a section, or
// of the main list when section is empty. It is not pinned there.
func (r BotRoster) MoveToSection(e BotEntry, section string) BotPlaces {
	order := 0
	for _, o := range r.Main {
		if section == "" {
			order = max(order, o.Order+1)
		}
	}
	for _, sec := range r.Sections {
		if strings.EqualFold(sec.Name, section) {
			section = sec.Name
			for _, o := range sec.Bots {
				order = max(order, o.Order+1)
			}
		}
	}
	places := BotPlaces{}
	places.add(e, section, false, order)
	return places
}

// RenameSection returns the places after a section takes another name. An
// empty name puts its bots back in the main list.
func (r BotRoster) RenameSection(from, to string) BotPlaces {
	places := BotPlaces{}
	for _, sec := range r.Sections {
		if strings.EqualFold(sec.Name, from) {
			for _, e := range sec.Bots {
				places.add(e, to, e.Pinned, e.Order)
			}
		}
	}
	return places
}

// ArrangeAsync moves bots in the sidebar. The list changes at once and goes
// back to what the host has when it refuses.
func (c *BotsController) ArrangeAsync(places BotPlaces, onErr func(error)) {
	for sid, list := range places {
		for _, p := range list {
			c.patch(sid, p.ID, func(v *agentproto.BotView) { v.Section, v.Pinned, v.Order = p.Section, p.Pinned, p.Order })
		}
		c.call(sid, "agent.bots.arrange", 15*time.Second, agentproto.BotArrangeInput{Bots: list}, nil, func(err error) {
			if err == nil {
				return
			}
			c.RefreshForServerAsync(sid)
			if onErr != nil {
				onErr(err)
			}
		})
	}
}

// Picture returns a bot's uploaded picture, loading it the first time it is
// asked for. It is nil for a built-in avatar and until the picture is here.
func (c *BotsController) Picture(e BotEntry) []byte {
	hash := e.Avatar.Image
	if hash == "" {
		return nil
	}
	data, known := c.pictures[hash]
	if !known && !e.Offline {
		c.pictures[hash] = nil
		var out agentproto.BotAvatarImage
		c.call(e.ServerID, "agent.bots.avatar.get", 30*time.Second, agentproto.BotIDInput{ID: e.ID}, &out, func(err error) {
			if err == nil {
				c.pictures[out.Hash] = out.Data
			}
		})
	}
	return data
}

// SetPictureAsync uploads a bot's picture, or goes back to its shape when data is empty.
func (c *BotsController) SetPictureAsync(serverID, botID string, data []byte, onDone func(error)) {
	c.callView(serverID, "agent.bots.avatar.set", agentproto.BotAvatarImage{ID: botID, Data: data}, func(v agentproto.BotView, err error) {
		if err == nil && v.Avatar.Image != "" {
			c.pictures[v.Avatar.Image] = data
		}
		if onDone != nil {
			onDone(err)
		}
	})
}

// TimeZone returns the zone the user chose for routines, empty to follow the
// computer, and the zone that gives. The primary bot's host answers for all.
func (c *BotsController) TimeZone() (setting, zone string) {
	sid, _ := c.primary()
	st := c.servers[sid]
	if st == nil {
		for _, id := range c.host.ServerIDs() {
			if s := c.servers[c.host.NormalizeServerID(id)]; s != nil && s.Loaded && s.TimeZone != "" {
				st = s
				break
			}
		}
	}
	if st == nil {
		return "", ""
	}
	return st.TimeZoneSetting, st.TimeZone
}

// SetTimeZoneAsync sets the zone routines run in, on every connected host.
func (c *BotsController) SetTimeZoneAsync(zone string, onDone func(error)) {
	var firstErr error
	ids := c.host.ServerIDs()
	left := len(ids)
	if left == 0 && onDone != nil {
		onDone(ErrBotHostOffline)
	}
	for _, sid := range ids {
		c.call(sid, "agent.bots.settings", 15*time.Second, agentproto.BotSettingsInput{TimeZone: &zone}, nil, func(err error) {
			firstErr = cmp.Or(firstErr, err)
			if err == nil {
				c.RefreshForServerAsync(sid)
			}
			if left--; left == 0 && onDone != nil {
				onDone(firstErr)
			}
		})
	}
}

// UsageAsync collects the last days of usage from every connected host.
func (c *BotsController) UsageAsync(days int, onDone func(BotsUsage, error)) {
	var all BotsUsage
	var firstErr error
	ids := c.host.ServerIDs()
	left := len(ids)
	if left == 0 {
		onDone(all, ErrBotHostOffline)
	}
	for _, sid := range ids {
		var out agentproto.BotUsageResult
		c.call(sid, "agent.bots.usage", 15*time.Second, agentproto.BotUsageInput{Days: days}, &out, func(err error) {
			firstErr = cmp.Or(firstErr, err)
			for _, day := range out.Days {
				if !slices.Contains(all.Days, day) {
					all.Days = append(all.Days, day)
				}
			}
			for _, r := range out.Rows {
				all.Rows = append(all.Rows, BotsUsageRow{BotUsageRow: r, ServerID: c.host.NormalizeServerID(sid)})
			}
			if left--; left > 0 {
				return
			}
			slices.Sort(all.Days)
			if len(all.Days) > 0 {
				// One computer that did not answer does not hide the others.
				firstErr = nil
			}
			onDone(all, firstErr)
		})
	}
}

// AnswerOfferAsync says yes or no to something a bot offered.
func (c *BotsController) AnswerOfferAsync(e BotEntry, offerID string, accept bool, onDone func(error)) {
	in := agentproto.BotOfferAnswerInput{BotID: e.ID, OfferID: offerID, Accept: accept}
	c.call(e.ServerID, "agent.bots.offers.answer", 60*time.Second, in, nil, func(err error) {
		if err == nil {
			state := agentproto.BotOfferDismissed
			if accept {
				state = agentproto.BotOfferAccepted
			}
			c.patch(e.ServerID, e.ID, func(v *agentproto.BotView) {
				v.Offers = slices.Clone(v.Offers)
				for i := range v.Offers {
					if v.Offers[i].ID == offerID {
						v.Offers[i].State = state
					}
				}
			})
		}
		if onDone != nil {
			onDone(err)
		}
	})
}

// RoutineDetailAsync loads a routine with its run history and webhook.
func (c *BotsController) RoutineDetailAsync(serverID, routineID string, onDone func(agentproto.BotRoutineDetail, error)) {
	var out agentproto.BotRoutineDetail
	c.call(serverID, "agent.bots.routines.get", 15*time.Second, agentproto.BotRoutineIDInput{ID: routineID}, &out, func(err error) { onDone(out, err) })
}

// EnableRoutineAsync pauses or resumes a routine. The switch moves at once
// and goes back when the host refuses.
func (c *BotsController) EnableRoutineAsync(e BotEntry, routineID string, enabled bool, onDone func(error)) {
	c.patch(e.ServerID, e.ID, func(v *agentproto.BotView) {
		v.Routines = slices.Clone(v.Routines)
		for i := range v.Routines {
			if v.Routines[i].ID == routineID {
				v.Routines[i].Enabled = enabled
			}
		}
	})
	c.call(e.ServerID, "agent.bots.routines.enable", 15*time.Second, agentproto.BotRoutineEnableInput{ID: routineID, Enabled: enabled}, nil, func(err error) {
		if err != nil {
			c.RefreshForServerAsync(e.ServerID)
		}
		if onDone != nil {
			onDone(err)
		}
	})
}

// SaveRoutineAsync changes a routine. A changed watch runs once before the
// host takes it, so the answer can take a while.
func (c *BotsController) SaveRoutineAsync(e BotEntry, in agentproto.BotRoutineSaveInput, onDone func(error)) {
	var saved agentproto.BotRoutineView
	c.call(e.ServerID, "agent.bots.routines.save", 90*time.Second, in, &saved, func(err error) {
		if err == nil {
			c.patch(e.ServerID, e.ID, func(v *agentproto.BotView) {
				v.Routines = slices.Clone(v.Routines)
				for i := range v.Routines {
					if v.Routines[i].ID == saved.ID {
						v.Routines[i] = saved
					}
				}
			})
		}
		onDone(err)
	})
}

// TestRoutineAsync runs a routine once now.
func (c *BotsController) TestRoutineAsync(serverID, routineID string, onDone func(error)) {
	c.call(serverID, "agent.bots.routines.test", 60*time.Second, agentproto.BotRoutineIDInput{ID: routineID}, nil, onDone)
}

// DeleteRoutineAsync deletes a routine.
func (c *BotsController) DeleteRoutineAsync(serverID, routineID string, onDone func(error)) {
	c.call(serverID, "agent.bots.routines.delete", 15*time.Second, agentproto.BotRoutineIDInput{ID: routineID}, nil, onDone)
}

// IsPrimaryExists reports whether err says the host already has a primary bot.
func IsPrimaryExists(err error) bool {
	return err != nil && strings.Contains(err.Error(), agentproto.ErrBotPrimaryExists.Error())
}

// IsNameTaken reports whether err is a duplicate bot name.
func IsNameTaken(err error) bool {
	return err != nil && strings.Contains(err.Error(), agentproto.ErrBotNameTaken.Error())
}
