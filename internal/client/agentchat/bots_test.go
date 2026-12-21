package agentchat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"kong/internal/agentproto"
)

// botsTestHost answers bot calls from lists kept per host, as kongd does.
type botsTestHost struct {
	t     *testing.T
	mu    sync.Mutex
	hosts []string // connected, in order
	lists map[string]agentproto.BotListResult
	calls []string
	fail  string // a method that fails
	// userPictures are the pictures of the user's accounts, by computer.
	userPictures map[string]string
}

func (h *botsTestHost) NormalizeServerID(id string) string {
	if id == "" {
		return localServerID
	}
	return id
}
func (h *botsTestHost) QualifyServerEntityID(sid, raw string) string {
	if sid == localServerID {
		return raw
	}
	return "@" + sid + "/" + raw
}
func (h *botsTestHost) HasControlBackendFor(sid string) bool { return slices.Contains(h.hosts, sid) }
func (h *botsTestHost) ServerIDs() []string                  { return h.hosts }
func (h *botsTestHost) ServerLabel(sid string) string        { return "Mac " + sid }
func (h *botsTestHost) RunAgentRPC(fn func())                { fn() }
func (h *botsTestHost) PostUIUpdate(fn func())               { fn() }
func (h *botsTestHost) InvalidateAllWindows()                {}

func (h *botsTestHost) CallServerNode(_ context.Context, sid, method string, params, out any) error {
	raw, _ := json.Marshal(params)
	h.mu.Lock()
	defer h.mu.Unlock()
	if method != "agent.bots.list" {
		h.calls = append(h.calls, sid+" "+strings.TrimPrefix(method, "agent.bots.")+" "+string(raw))
	}
	if method == h.fail {
		return errors.New("refused")
	}
	list := h.lists[sid]
	list.Bots = slices.Clone(list.Bots)
	switch in := params.(type) {
	case agentproto.BotIDInput:
		switch method {
		case "agent.bots.set_primary":
			for i := range list.Bots {
				list.Bots[i].Primary = list.Bots[i].ID == in.ID
				list.Bots[i].PrimaryAtMs = 0
				if list.Bots[i].Primary {
					list.Bots[i].PrimaryAtMs = 1_000_000
				}
			}
			h.lists[sid] = list
		case "agent.bots.avatar.get":
			*out.(*agentproto.BotAvatarImage) = agentproto.BotAvatarImage{ID: in.ID, Hash: "h1", Data: []byte("png")}
		}
	case agentproto.BotReviewSettings:
		if in.UpdatedAtMs > list.Review.UpdatedAtMs {
			list.Review = in
			h.lists[sid] = list
		}
		*out.(*agentproto.BotReviewSettings) = list.Review
	case agentproto.BotUsageInput:
		*out.(*agentproto.BotUsageResult) = agentproto.BotUsageResult{Days: []string{"2026-12-14", "2026-12-15"}, Rows: []agentproto.BotUsageRow{{Day: "2026-12-15", BotID: "b-" + sid, Source: agentproto.BotUsageChat, Tokens: 10}}}
	}
	switch method {
	case "agent.bots.list":
		*out.(*agentproto.BotListResult) = list
	case "agent.bots.user_picture.get":
		*out.(*agentproto.BotAvatarImage) = agentproto.BotAvatarImage{Hash: h.userPictures[sid], Data: []byte(h.userPictures[sid])}
	}
	return nil
}

func testBot(id string, created int64, change func(*agentproto.BotView)) agentproto.BotView {
	v := agentproto.BotView{Bot: agentproto.Bot{ID: id, Name: strings.ToUpper(id), ChatSessionID: "chat-" + id, CreatedAt: created}}
	if change != nil {
		change(&v)
	}
	return v
}

func primaryAt(ms int64) func(*agentproto.BotView) {
	return func(v *agentproto.BotView) { v.Primary, v.PrimaryAtMs = true, ms }
}

func rosterText(r BotRoster) string {
	names := func(list []BotEntry) string {
		var out []string
		for _, e := range list {
			name := e.ID
			if e.Primary {
				name += "*"
			}
			if e.Pinned {
				name += "!"
			}
			if e.Offline {
				name += "(off)"
			}
			out = append(out, name)
		}
		return strings.Join(out, " ")
	}
	text := names(r.Main)
	for _, sec := range r.Sections {
		text += fmt.Sprintf(" | %s: %s", sec.Name, names(sec.Bots))
	}
	if len(r.Hidden) > 0 {
		text += " | hidden: " + names(r.Hidden)
	}
	return text
}

func wantRoster(t *testing.T, c *BotsController, want string) {
	t.Helper()
	if got := rosterText(c.Roster()); got != want {
		t.Fatalf("roster = %q, want %q", got, want)
	}
}

func TestBotRosterGroupsAndMovesBots(t *testing.T) {
	in := func(section string, order int) func(*agentproto.BotView) {
		return func(v *agentproto.BotView) { v.Section, v.Order = section, order }
	}
	h := &botsTestHost{t: t, hosts: []string{localServerID, "game"}, lists: map[string]agentproto.BotListResult{
		localServerID: {Bots: []agentproto.BotView{
			testBot("a", 1, nil),
			testBot("p", 9, primaryAt(5)),
			testBot("pin", 3, func(v *agentproto.BotView) { v.Pinned = true }),
			testBot("r1", 4, in("Research", 0)),
			testBot("gone", 5, func(v *agentproto.BotView) { v.Hidden = true }),
		}},
		"game": {Bots: []agentproto.BotView{testBot("r2", 2, in("research", 1)), testBot("b", 2, nil)}},
	}}
	c := NewBotsController(h)
	wantRoster(t, c, "p* pin! a b | Research: r1 r2 | hidden: gone")
	if e, ok := c.FindByChat("@game/chat-b"); !ok || e.ID != "b" || e.HostLabel != "Mac game" {
		t.Fatalf("bot by chat = %+v %v", e, ok)
	}
	if !c.NameTaken(" B ", "") || c.NameTaken("b", "b") || c.NameTaken("new", "") {
		t.Fatal("a name is taken by any other bot on any computer")
	}
	find := func(id string) BotEntry {
		for _, e := range c.All() {
			if e.ID == id {
				return e
			}
		}
		t.Fatalf("no bot %q", id)
		return BotEntry{}
	}
	arrange := func(places BotPlaces) {
		t.Helper()
		if len(places) == 0 {
			t.Fatal("nothing moved")
		}
		c.ArrangeAsync(places, nil)
	}
	arrange(c.Roster().MoveNextTo(find("b"), find("a"), false))
	wantRoster(t, c, "p* pin! b a | Research: r1 r2 | hidden: gone")
	arrange(c.Roster().MoveNextTo(find("a"), find("r1"), true))
	wantRoster(t, c, "p* pin! b | Research: r1 a r2 | hidden: gone")
	// The primary bot stays first; a bot dropped on it lands right below.
	arrange(c.Roster().MoveNextTo(find("b"), find("p"), false))
	wantRoster(t, c, "p* b! pin! | Research: r1 a r2 | hidden: gone")
	if places := c.Roster().MoveNextTo(find("p"), find("b"), true); places != nil {
		t.Fatalf("the primary bot moved: %+v", places)
	}
	arrange(c.Roster().MoveToSection(find("a"), ""))
	// A pinned bot is a tile above the sections, so moving it into one unpins it.
	arrange(c.Roster().MoveToSection(find("pin"), "Ops"))
	wantRoster(t, c, "p* b! a | Ops: pin | Research: r1 r2 | hidden: gone")
	arrange(c.Roster().RenameSection("research", "Lab"))
	wantRoster(t, c, "p* b! a | Lab: r1 r2 | Ops: pin | hidden: gone")
	arrange(c.Roster().RenameSection("Lab", ""))
	if len(c.Roster().Sections) != 1 {
		t.Fatalf("sections = %+v, want Ops alone", c.Roster().Sections)
	}

	h.fail = "agent.bots.arrange"
	var failed error
	c.ArrangeAsync(c.Roster().MoveToSection(find("a"), "Ops"), func(err error) { failed = err })
	if failed == nil || find("a").Section != "" {
		t.Fatalf("a refused move must go back: err=%v section=%q", failed, find("a").Section)
	}
}

func TestOnlyOnePrimaryBotAcrossComputers(t *testing.T) {
	h := &botsTestHost{t: t, hosts: []string{localServerID, "game"}, lists: map[string]agentproto.BotListResult{
		localServerID: {Bots: []agentproto.BotView{testBot("old", 1, primaryAt(10))}},
		"game":        {Bots: []agentproto.BotView{testBot("new", 2, primaryAt(20))}},
	}}
	c := NewBotsController(h)
	if e, ok := c.Primary(); !ok || e.ID != "new" {
		t.Fatalf("primary = %+v, want the one made primary last", e)
	}
	if want := []string{`local set_primary {"id":""}`}; !slices.Equal(h.calls, want) {
		t.Fatalf("calls = %v, want the older one cleared once", h.calls)
	}

	// Another choice clears the one on the other computer, whatever the clocks say.
	h.calls = nil
	c.SetPrimaryAsync(localServerID, "old", nil)
	wantRoster(t, c, "old* new")
	if want := []string{`local set_primary {"id":"old"}`, `game set_primary {"id":""}`}; !slices.Equal(h.calls, want) {
		t.Fatalf("calls = %v, want %v", h.calls, want)
	}

	// With its computer offline, the primary bot is still the primary bot.
	h.hosts = []string{"game"}
	wantRoster(t, c, "old*(off) new")
}

func TestBotPicturesUsageAndOffers(t *testing.T) {
	h := &botsTestHost{t: t, hosts: []string{localServerID, "game"}, lists: map[string]agentproto.BotListResult{
		localServerID: {TimeZone: "Europe/Paris", TimeZoneSetting: "Europe/Paris", Bots: []agentproto.BotView{testBot("a", 1, func(v *agentproto.BotView) {
			v.Primary, v.Avatar.Image = true, "h1"
			v.Offers = []agentproto.BotOffer{{ID: "o1", State: agentproto.BotOfferOpen}}
			v.Routines = []agentproto.BotRoutineView{{BotRoutine: agentproto.BotRoutine{ID: "rt_1", Enabled: true}}}
		})}},
	}}
	c := NewBotsController(h)
	e, _ := c.Primary()
	if c.Picture(e); string(c.Picture(e)) != "png" {
		t.Fatal("the picture did not load")
	}
	if n := len(h.calls); n != 1 {
		t.Fatalf("the picture was asked for %d times", n)
	}
	if setting, zone := c.TimeZone(); setting != "Europe/Paris" || zone != "Europe/Paris" {
		t.Fatalf("time zone = %q %q", setting, zone)
	}
	c.UsageAsync(7, func(u BotsUsage, err error) {
		if err != nil || len(u.Days) != 2 || len(u.Rows) != 2 || u.Rows[1].ServerID != "game" {
			t.Fatalf("usage = %+v, %v", u, err)
		}
	})
	c.AnswerOfferAsync(e, "o1", true, nil)
	if e, _ = c.Primary(); e.Offers[0].State != agentproto.BotOfferAccepted {
		t.Fatalf("offer = %+v, want accepted at once", e.Offers[0])
	}
	h.fail = "agent.bots.routines.enable"
	c.EnableRoutineAsync(e, "rt_1", false, nil)
	if e, _ = c.Primary(); !e.Routines[0].Enabled {
		t.Fatal("a switch the host refused must go back")
	}
}

func TestAutoReviewIsTheSameOnEveryComputer(t *testing.T) {
	rules := func(h *botsTestHost, sid string) string {
		var out []string
		for _, r := range h.lists[sid].Review.Rules {
			out = append(out, r.Action+":"+r.Text)
		}
		return strings.Join(out, " ")
	}
	old := agentproto.BotReviewSettings{UpdatedAtMs: 10, Rules: []agentproto.BotReviewRule{{ID: "r0", Text: "old", Action: agentproto.BotReviewAllow}}}
	newer := agentproto.BotReviewSettings{UpdatedAtMs: 20, Rules: []agentproto.BotReviewRule{{ID: "r1", Text: "emails", Action: agentproto.BotReviewAskFirst}}}
	h := &botsTestHost{t: t, hosts: []string{localServerID, "game"}, lists: map[string]agentproto.BotListResult{localServerID: {Review: old}, "game": {Review: newer}}}
	c := NewBotsController(h)
	if got := c.Review(); len(got.Rules) != 1 || got.Rules[0].ID != "r1" {
		t.Fatalf("review = %+v, want the newest", got)
	}
	if rules(h, localServerID) != "ask_first:emails" || len(h.calls) != 1 {
		t.Fatalf("the older computer has %q after %v", rules(h, localServerID), h.calls)
	}

	// A computer that is away gets the change when it is back.
	h.hosts = []string{localServerID}
	c.AllowAlwaysAsync("run the tests", func(err error) {
		if err != nil {
			t.Fatal(err)
		}
	})
	if rules(h, localServerID) != "ask_first:emails allow:run the tests" || rules(h, "game") != "ask_first:emails" {
		t.Fatalf("local %q, game %q", rules(h, localServerID), rules(h, "game"))
	}
	h.hosts = []string{localServerID, "game"}
	c.Review()
	if rules(h, "game") != rules(h, localServerID) {
		t.Fatalf("game has %q once it is back", rules(h, "game"))
	}

	// What no computer took is not shown as set.
	h.fail = "agent.bots.review.save"
	set := c.Review()
	set.On = true
	var failed error
	c.SetReviewAsync(set, func(err error) { failed = err })
	if failed == nil || c.Review().On {
		t.Fatalf("err = %v, on = %v", failed, c.Review().On)
	}
}

// TestUserPicture takes the picture of the computer the chat lives on, then
// another computer's, and asks each once until it reconnects.
func TestUserPicture(t *testing.T) {
	h := &botsTestHost{hosts: []string{localServerID, "dev"}, lists: map[string]agentproto.BotListResult{}, userPictures: map[string]string{localServerID: "me"}}
	c := NewBotsController(h)
	for range 3 {
		if pic, known := c.UserPicture("dev"); !known || string(pic.Data) != "me" {
			t.Fatalf("picture = %q, known = %v, want the other computer's", pic.Data, known)
		}
	}
	if want := []string{"dev user_picture.get null", localServerID + " user_picture.get null"}; !slices.Equal(h.calls, want) {
		t.Fatalf("calls = %q, want %q", h.calls, want)
	}

	// dev went away and came back with a picture of its own.
	h.hosts, h.calls = []string{localServerID}, nil
	if pic, known := c.UserPicture("dev"); !known || string(pic.Data) != "me" || len(h.calls) != 0 {
		t.Fatalf("picture = %q, known = %v, calls = %q while dev is away", pic.Data, known, h.calls)
	}
	h.hosts, h.userPictures["dev"] = []string{localServerID, "dev"}, "dev me"
	if pic, known := c.UserPicture("dev"); !known || string(pic.Data) != "dev me" {
		t.Fatalf("picture = %q, known = %v, want the chat's own computer's", pic.Data, known)
	}

	// Without any picture a person stands in, and Kong knows that at once.
	h = &botsTestHost{hosts: []string{localServerID}, lists: map[string]agentproto.BotListResult{}, fail: "agent.bots.user_picture.get"}
	if pic, known := NewBotsController(h).UserPicture(localServerID); !known || len(pic.Data) != 0 {
		t.Fatalf("picture = %q, known = %v, want none", pic.Data, known)
	}
}

func TestWorkingBotIsNotUnread(t *testing.T) {
	bot := testBot("a", 1, func(v *agentproto.BotView) { v.State, v.UnreadCount = agentproto.BotStateWorking, 2 })
	h := &botsTestHost{t: t, hosts: []string{localServerID}, lists: map[string]agentproto.BotListResult{
		localServerID: {Bots: []agentproto.BotView{bot}},
	}}
	if r := NewBotsController(h).Roster(); r.Main[0].UnreadCount != 0 || r.Unread() != 0 {
		t.Fatalf("a working bot reads as unread: %+v", r.Main[0])
	}
	bot.State = agentproto.BotStateQuiet
	h.lists[localServerID] = agentproto.BotListResult{Bots: []agentproto.BotView{bot}}
	if r := NewBotsController(h).Roster(); r.Main[0].UnreadCount != 2 || r.Unread() != 1 {
		t.Fatalf("the unread mark did not come back: %+v", r.Main[0])
	}
}
