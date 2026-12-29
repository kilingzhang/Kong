package agentchat

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"runtime"
	"slices"
	"sync"
	"time"

	"kong/internal/agentproto"
)

// botNoticeSettles is how long a notice waits for its chat to turn unread,
// before a read chat counts as the user having seen it.
const botNoticeSettles = 5 * time.Second

// BotPresence is where the user is in this app, as every computer with bots
// is told, so it knows who to notify.
type BotPresence struct {
	Focused       bool
	ChatSessionID string // the chat in front, qualified; empty for none
	InUse         bool
	Idle          time.Duration
	Language      string // the language tag the app shows
	// Device is this device's name, and Here says somebody is at it, whether
	// or not it may notify.
	Device string
	Here   bool
	// Front is what the chat in front is about, written for the computer it
	// lives on. A bot's chat needs none: its bot is named instead.
	Front agentproto.UserFront
	// Pace is how steadily the user types and clicks, a UserPace value.
	Pace int
}

type sentBotPresence struct {
	in agentproto.BotPresenceInput
	at time.Time
}

// botNotices is what BotsController keeps about notifications.
type botNotices struct {
	clientID string
	seq      uint64
	sent     map[string]sentBotPresence // by host
	// sending ends the report on its way to a host, once a newer one replaces it.
	sending map[string]context.CancelFunc
	shown   map[string]shownBotNotice // by bot ID
}

type shownBotNotice struct {
	serverID string
	at       time.Time
}

func newBotNotices() botNotices {
	var id [8]byte
	_, _ = rand.Read(id[:])
	return botNotices{
		clientID: hex.EncodeToString(id[:]), sent: map[string]sentBotPresence{},
		sending: map[string]context.CancelFunc{}, shown: map[string]shownBotNotice{},
	}
}

// ReportPresence tells every connected host with bots, or with something else to
// tell the user (TellsUser), where the user is, when that changed and otherwise often enough for them to keep trusting it. Only
// the newest report counts, so on a bad line they do not pile up.
func (c *BotsController) ReportPresence(now time.Time, p BotPresence) {
	c.syncConnections()
	watched, _ := c.FindByChat(p.ChatSessionID)
	for sid, st := range c.servers {
		if !st.connected || len(st.Bots) == 0 && (c.TellsUser == nil || !c.TellsUser(sid)) {
			delete(c.notices.sent, sid)
			continue
		}
		in := agentproto.BotPresenceInput{
			ClientID: c.notices.clientID, Platform: runtime.GOOS, Focused: p.Focused, InUse: p.InUse, Language: p.Language,
			Device: p.Device, Here: p.Here, Pace: p.Pace, Front: p.Front,
		}
		in.SameComputer = !in.IsPhone() && sid == localServerID
		if c.device.apps != (agentproto.DeviceApps{}) {
			in.Device, in.Apps = c.device.name(), c.device.apps
		}
		if watched.ID != "" {
			in.Front = agentproto.UserFront{Subject: agentproto.Subject(agentproto.SubjectBot, watched.ID), Title: watched.Name, SinceMs: p.Front.SinceMs}
		}
		if watched.ServerID == sid {
			in.BotID = watched.ID
		}
		last, told := c.notices.sent[sid]
		if told && last.in == in && now.Sub(last.at) < agentproto.BotPresenceEverySeconds*time.Second-time.Second {
			continue
		}
		c.notices.sent[sid] = sentBotPresence{in, now}
		c.notices.seq++
		in.Seq, in.IdleSeconds = c.notices.seq, int64(p.Idle.Seconds())
		if outdated := c.notices.sending[sid]; outdated != nil {
			outdated()
		}
		ctx, done := context.WithCancel(context.Background())
		c.notices.sending[sid] = done
		c.host.RunAgentRPC(func() {
			defer done()
			c.sendPresence(ctx, sid, in)
		})
	}
}

func (c *BotsController) sendPresence(ctx context.Context, serverID string, in agentproto.BotPresenceInput) {
	// A host that does not hear it trusts the last one for a while, and the next comes soon.
	_ = c.host.CallServerNode(ctx, serverID, "agent.bots.presence", in, nil)
}

// ReportGone tells the hosts that this app is closing, within ctx.
func (c *BotsController) ReportGone(ctx context.Context) {
	c.notices.seq++
	gone := agentproto.BotPresenceInput{ClientID: c.notices.clientID, Platform: runtime.GOOS, Seq: c.notices.seq, Gone: true}
	var wg sync.WaitGroup
	for sid := range c.notices.sent {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c.sendPresence(ctx, sid, gone)
		}()
	}
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-ctx.Done():
	}
	clear(c.notices.sent)
}

// handleNotice tells OnNotice about a notice this app shows, or one the user has seen.
func (c *BotsController) handleNotice(serverID string, raw json.RawMessage) {
	var n agentproto.BotNotice
	if json.Unmarshal(raw, &n) != nil || n.BotID == "" {
		return
	}
	if n.Clear {
		c.clearNotice(n.BotID)
		return
	}
	if !slices.Contains(n.ClientIDs, c.notices.clientID) {
		return
	}
	sid := c.host.NormalizeServerID(serverID)
	c.notices.shown[n.BotID] = shownBotNotice{sid, time.Now()}
	if c.OnNotice != nil {
		n.ChatSessionID = c.host.QualifyServerEntityID(sid, n.ChatSessionID)
		c.OnNotice(n)
	}
}

func (c *BotsController) clearNotice(botID string) {
	delete(c.notices.shown, botID)
	if c.OnNotice != nil {
		c.OnNotice(agentproto.BotNotice{BotID: botID, Clear: true})
	}
}

// dropReadNotices clears the notices of a host's bots that the user has read,
// in case this app missed being told: while it was away, the phone's alerts too.
func (c *BotsController) dropReadNotices(serverID string, afterAway bool) {
	st := c.servers[serverID]
	for _, v := range st.Bots {
		n, shown := c.notices.shown[v.ID]
		if shown && time.Since(n.at) < botNoticeSettles || !shown && !afterAway {
			continue
		}
		if v.UnreadCount == 0 && v.AttentionCount == 0 {
			c.clearNotice(v.ID)
		}
	}
	for id, n := range c.notices.shown {
		if n.serverID == serverID && !slices.ContainsFunc(st.Bots, func(v agentproto.BotView) bool { return v.ID == id }) {
			c.clearNotice(id)
		}
	}
}

// Unread counts the listed bots with something the user has not read.
func (r BotRoster) Unread() int {
	n := 0
	count := func(list []BotEntry) {
		for _, e := range list {
			if e.UnreadCount > 0 || e.AttentionCount > 0 {
				n++
			}
		}
	}
	count(r.Main)
	for _, sec := range r.Sections {
		count(sec.Bots)
	}
	return n
}
