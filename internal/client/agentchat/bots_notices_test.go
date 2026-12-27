package agentchat

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"kong/internal/agentproto"
)

func presenceCalls(h *botsTestHost) []string {
	var out []string
	for _, call := range h.calls {
		if sid, rest, _ := strings.Cut(call, " "); strings.HasPrefix(rest, "presence ") {
			var in agentproto.BotPresenceInput
			_ = json.Unmarshal([]byte(strings.TrimPrefix(rest, "presence ")), &in)
			text := sid
			if in.Focused {
				text += " focused"
			}
			if in.InUse {
				text += " in-use"
			}
			if in.Gone {
				text += " gone"
			}
			if in.BotID != "" {
				text += " " + in.BotID
			}
			out = append(out, text)
		}
	}
	h.calls = nil
	return out
}

func wantPresence(t *testing.T, h *botsTestHost, want ...string) {
	t.Helper()
	got := presenceCalls(h)
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Fatalf("presence sent = %q, want %q", got, want)
	}
}

func TestPresenceGoesToHostsWithBots(t *testing.T) {
	h := &botsTestHost{t: t, hosts: []string{localServerID, "game", "empty"}, lists: map[string]agentproto.BotListResult{
		localServerID: {Bots: []agentproto.BotView{testBot("a", 1, primaryAt(5))}},
		"game":        {Bots: []agentproto.BotView{testBot("g", 2, nil)}},
	}}
	c := NewBotsController(h)
	now := time.Unix(1000, 0)
	c.ReportPresence(now, BotPresence{Focused: true, InUse: true, ChatSessionID: "@game/chat-g"})
	// Only the bot's own host hears which bot is in front.
	wantPresence(t, h, "game focused in-use g", "local focused in-use")

	c.ReportPresence(now.Add(5*time.Second), BotPresence{Focused: true, InUse: true, ChatSessionID: "@game/chat-g", Idle: 5 * time.Second})
	wantPresence(t, h)
	c.ReportPresence(now.Add(30*time.Second), BotPresence{Focused: true, InUse: true, ChatSessionID: "@game/chat-g"})
	wantPresence(t, h, "game focused in-use g", "local focused in-use")
	c.ReportPresence(now.Add(31*time.Second), BotPresence{InUse: true})
	wantPresence(t, h, "game in-use", "local in-use")

	// A computer that comes back is told at once.
	h.hosts = []string{localServerID}
	c.ReportPresence(now.Add(32*time.Second), BotPresence{InUse: true})
	h.hosts = []string{localServerID, "game"}
	c.ReportPresence(now.Add(33*time.Second), BotPresence{InUse: true})
	wantPresence(t, h, "game in-use")

	c.ReportGone(context.Background())
	if got := presenceCalls(h); len(got) != 2 || !strings.HasSuffix(got[0], " gone") || !strings.HasSuffix(got[1], " gone") {
		t.Fatalf("leaving sent %q", got)
	}
}

// silentHost is a host with bots that hears nothing yet: a report stays on its
// way until it is given up.
type silentHost struct {
	*botsTestHost
	silent       bool
	began, ended chan agentproto.BotPresenceInput
}

func (h *silentHost) RunAgentRPC(fn func()) {
	if h.silent {
		go fn()
		return
	}
	fn()
}

func (h *silentHost) CallServerNode(ctx context.Context, sid, method string, params, out any) error {
	in, ok := params.(agentproto.BotPresenceInput)
	if !ok {
		return h.botsTestHost.CallServerNode(ctx, sid, method, params, out)
	}
	h.began <- in
	<-ctx.Done()
	h.ended <- in
	return ctx.Err()
}

func TestOnlyTheNewestPresenceIsOnItsWay(t *testing.T) {
	h := &silentHost{
		botsTestHost: &botsTestHost{t: t, hosts: []string{"game"}, lists: map[string]agentproto.BotListResult{
			"game": {Bots: []agentproto.BotView{testBot("g", 2, nil)}},
		}},
		began: make(chan agentproto.BotPresenceInput, 4), ended: make(chan agentproto.BotPresenceInput, 4),
	}
	c := NewBotsController(h)
	next := func(what string, from chan agentproto.BotPresenceInput) agentproto.BotPresenceInput {
		t.Helper()
		select {
		case in := <-from:
			return in
		case <-time.After(5 * time.Second):
			t.Fatalf("no report %s", what)
			return agentproto.BotPresenceInput{}
		}
	}
	c.All()
	h.silent = true
	now := time.Unix(1000, 0)
	c.ReportPresence(now, BotPresence{Focused: true, InUse: true})
	first := next("began", h.began)
	c.ReportPresence(now.Add(time.Second), BotPresence{InUse: true})
	second := next("began", h.began)
	if gone := next("was given up", h.ended); gone.Seq != first.Seq || second.Seq <= first.Seq || second.Focused {
		t.Fatalf("report %d gave way to %+v, and %d ended", first.Seq, second, gone.Seq)
	}
	select {
	case in := <-h.ended:
		t.Fatalf("the newest report %d was given up too", in.Seq)
	case <-time.After(50 * time.Millisecond):
	}
}

func TestBotNoticesShowHereAndGo(t *testing.T) {
	unread := func(v *agentproto.BotView) { v.UnreadCount = 1 }
	h := &botsTestHost{t: t, hosts: []string{localServerID, "game"}, lists: map[string]agentproto.BotListResult{
		"game": {Bots: []agentproto.BotView{testBot("g", 2, unread), testBot("r", 3, nil)}},
	}}
	c := NewBotsController(h)
	var got []string
	c.OnNotice = func(n agentproto.BotNotice) {
		if n.Clear {
			got = append(got, "clear "+n.BotID)
			return
		}
		got = append(got, n.Title+" in "+n.ChatSessionID+": "+n.Text)
	}
	want := func(list ...string) {
		t.Helper()
		if !slices.Equal(got, list) {
			t.Fatalf("notices = %q, want %q", got, list)
		}
		got = nil
	}
	// What was read while this app was away is cleared when it is back.
	c.All()
	want("clear r")

	send := func(n agentproto.BotNotice) {
		raw, _ := json.Marshal(n)
		if c.HandleServerEvent("game", "agent_bot_notice", raw) {
			t.Fatal("a notice does not change the bot list")
		}
	}
	n := agentproto.BotNotice{BotID: "g", ChatSessionID: "chat-g", Title: "G", Text: "Done.", ClientIDs: []string{"another app"}}
	send(n)
	want()
	n.ClientIDs = append(n.ClientIDs, c.notices.clientID)
	send(n)
	want("G in @game/chat-g: Done.")

	// A list that says read too early does not take back a fresh notice.
	h.lists["game"] = agentproto.BotListResult{Bots: []agentproto.BotView{testBot("g", 2, nil)}}
	c.ApplyList("game", h.lists["game"])
	want()
	c.notices.shown["g"] = shownBotNotice{"game", time.Now().Add(-time.Minute)}
	c.ApplyList("game", h.lists["game"])
	want("clear g")

	send(n)
	got = nil
	send(agentproto.BotNotice{BotID: "g", Clear: true})
	want("clear g")
}

func TestUnreadCountsListedBots(t *testing.T) {
	h := &botsTestHost{t: t, hosts: []string{localServerID}, lists: map[string]agentproto.BotListResult{localServerID: {Bots: []agentproto.BotView{
		testBot("a", 1, func(v *agentproto.BotView) { v.UnreadCount = 3 }),
		testBot("b", 2, func(v *agentproto.BotView) { v.AttentionCount, v.Section = 1, "Work" }),
		testBot("c", 3, nil),
		testBot("d", 4, func(v *agentproto.BotView) { v.UnreadCount, v.Hidden = 1, true }),
	}}}}
	if n := NewBotsController(h).Roster().Unread(); n != 2 {
		t.Fatalf("unread bots = %d, want 2", n)
	}
}

// Every computer with bots hears what is in front and how busy the user is.
// Only this computer's own server is told that the app runs beside it, and a
// bot's chat is named by its bot wherever that bot lives.
func TestPresenceSaysWhatIsInFront(t *testing.T) {
	h := &botsTestHost{t: t, hosts: []string{localServerID, "game"}, lists: map[string]agentproto.BotListResult{
		localServerID: {Bots: []agentproto.BotView{testBot("a", 1, primaryAt(5))}},
		"game":        {Bots: []agentproto.BotView{testBot("g", 2, nil)}},
	}}
	c := NewBotsController(h)
	sent := func() map[string]agentproto.BotPresenceInput {
		out := map[string]agentproto.BotPresenceInput{}
		for _, call := range h.calls {
			if sid, rest, _ := strings.Cut(call, " "); strings.HasPrefix(rest, "presence ") {
				var in agentproto.BotPresenceInput
				if err := json.Unmarshal([]byte(strings.TrimPrefix(rest, "presence ")), &in); err != nil {
					t.Fatal(err)
				}
				out[sid] = in
			}
		}
		h.calls = nil
		return out
	}
	now := time.Unix(1000, 0)
	front := agentproto.UserFront{Subject: "session:sess-1", Title: "Fix the build", SinceMs: 990_000}
	c.ReportPresence(now, BotPresence{Focused: true, Here: true, Device: "Mac", Pace: agentproto.UserPaceSteady, ChatSessionID: "@game/sess-1", Front: front})
	got := sent()
	for _, sid := range []string{localServerID, "game"} {
		in := got[sid]
		if in.Front != front || in.Pace != agentproto.UserPaceSteady || !in.Here || in.InUse || in.Device != "Mac" {
			t.Fatalf("%s heard %+v", sid, in)
		}
		if in.SameComputer != (sid == localServerID) {
			t.Fatalf("%s heard same computer = %v", sid, in.SameComputer)
		}
	}

	// A change of pace is a change worth telling.
	c.ReportPresence(now.Add(time.Second), BotPresence{Focused: true, Here: true, Device: "Mac", Pace: agentproto.UserPaceBusy, ChatSessionID: "@game/sess-1", Front: front})
	if got := sent(); len(got) != 2 || got["game"].Pace != agentproto.UserPaceBusy {
		t.Fatalf("after the pace changed: %+v", got)
	}

	c.ReportPresence(now.Add(2*time.Second), BotPresence{Focused: true, Here: true, ChatSessionID: "@game/chat-g", Front: agentproto.UserFront{SinceMs: 1_001_000}})
	got = sent()
	want := agentproto.UserFront{Subject: "bot:g", Title: testBot("g", 2, nil).Name, SinceMs: 1_001_000}
	if got[localServerID].Front != want || got["game"].Front != want || got[localServerID].BotID != "" || got["game"].BotID != "g" {
		t.Fatalf("with a bot's chat in front: %+v", got)
	}
}
