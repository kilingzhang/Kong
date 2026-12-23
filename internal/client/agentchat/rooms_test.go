package agentchat

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"kong/internal/agentproto"
)

// roomsTestHost answers room calls from rooms and records kept per host, as
// kongd does.
type roomsTestHost struct {
	hosts   []string
	rooms   map[string][]agentproto.Room
	records map[string][]agentproto.RoomRecord // by raw room id
	calls   []string
	// opened answers a call that opens a room.
	opened func(id string) (agentproto.Room, error)
}

func (h *roomsTestHost) NormalizeServerID(id string) string {
	if id == "" {
		return localServerID
	}
	return id
}
func (h *roomsTestHost) QualifyServerEntityID(sid, raw string) string {
	if sid == localServerID || strings.HasPrefix(raw, "@") {
		return raw
	}
	return "@" + sid + "/" + raw
}
func (h *roomsTestHost) SplitServerEntityID(id string) (string, string) {
	if !strings.HasPrefix(id, "@") {
		return localServerID, id
	}
	sid, raw, _ := strings.Cut(id[1:], "/")
	return sid, raw
}

// ServerIDForDevice knows the computers that are connected: device "x" is "x-server".
func (h *roomsTestHost) ServerIDForDevice(hostID string) string {
	if sid := hostID + "-server"; slices.Contains(h.hosts, sid) {
		return sid
	}
	return hostID
}
func (h *roomsTestHost) HasControlBackendFor(sid string) bool { return slices.Contains(h.hosts, sid) }
func (h *roomsTestHost) ServerIDs() []string                  { return h.hosts }
func (h *roomsTestHost) RunAgentRPC(fn func())                { fn() }
func (h *roomsTestHost) PostUIUpdate(fn func())               { fn() }
func (h *roomsTestHost) InvalidateAllWindows()                {}

func (h *roomsTestHost) CallServerNode(_ context.Context, sid, method string, params, out any) error {
	raw, _ := json.Marshal(params)
	h.calls = append(h.calls, sid+" "+method+" "+string(raw))
	var in map[string]any
	_ = json.Unmarshal(raw, &in)
	switch method {
	case "agent.room.list":
		*out.(*struct {
			Rooms []agentproto.Room `json:"rooms"`
		}) = struct {
			Rooms []agentproto.Room `json:"rooms"`
		}{Rooms: h.rooms[sid]}
	case "agent.room.delta":
		after := int64(in["after_seq"].(float64))
		d := out.(*agentproto.RoomDelta)
		// One record a call, as a delta cut short by its byte limit.
		for _, rec := range h.records[in["room_id"].(string)] {
			if rec.Seq > after {
				d.Records = []agentproto.RoomRecord{rec}
				break
			}
		}
	case "agent.room.open":
		if h.opened == nil {
			return nil
		}
		id, _ := in["id"].(string)
		room, err := h.opened(id)
		raw, _ := json.Marshal(map[string]any{"room": room})
		_ = json.Unmarshal(raw, out)
		return err
	case "agent.room.say":
		for _, r := range h.rooms[sid] {
			if r.ID == in["room_id"] {
				r.Said++
				r.LastSeq++
				*out.(*struct {
					Room *agentproto.Room `json:"room"`
				}) = struct {
					Room *agentproto.Room `json:"room"`
				}{Room: &r}
			}
		}
	}
	return nil
}

func TestRoomsQualifyIDsOfOtherComputers(t *testing.T) {
	h := &roomsTestHost{hosts: []string{localServerID, "mini"}, rooms: map[string][]agentproto.Room{
		localServerID: {{ID: "room-1", ProjectID: "p1", Title: "Here", ChangedMs: 10, Members: []agentproto.RoomMember{{ID: "m1", SessionID: "s1"}}}},
		"mini":        {{ID: "room-1", ProjectID: "p9", Title: "There", ChangedMs: 20, Members: []agentproto.RoomMember{{ID: "m1", SessionID: "s9"}}}},
	}}
	c := NewRoomsController(h)
	list := c.Rooms()
	if len(list) != 2 || list[0].Title != "There" || list[1].Title != "Here" {
		t.Fatalf("rooms = %+v, want the most recently changed first", list)
	}
	there := list[0]
	if there.Key != "@mini/room-1" || there.ID != "room-1" || there.ProjectID != "@mini/p9" || there.Members[0].SessionID != "@mini/s9" {
		t.Fatalf("the other computer's room = %+v, want its ids qualified and its own id kept", there.Room)
	}
	if e, ok := c.Room("@mini/room-1"); !ok || e != there {
		t.Fatal("the room is not found by its key")
	}
	if e, m, ok := c.ForSession("@mini/s9"); !ok || e != there || m.ID != "m1" {
		t.Fatal("a member's session does not name its room")
	}
	if _, _, ok := c.ForSession("s9"); ok {
		t.Fatal("a session of this Mac with the same raw id names the other computer's room")
	}
}

// A Bot's card looks its room up by key, with no list on screen: after a
// restart that lookup alone must load the computer's rooms.
func TestRoomLookupLoadsTheRoomsOfAConnectedComputer(t *testing.T) {
	h := &roomsTestHost{hosts: []string{localServerID}, rooms: map[string][]agentproto.Room{
		localServerID: {{ID: "room-1", Title: "Ledger", Bot: "bot-1"}},
	}}
	c := NewRoomsController(h)
	if e, ok := c.Room("room-1"); !ok || e.Title != "Ledger" {
		t.Fatalf("room = %+v, %v; want it loaded by the lookup", e, ok)
	}
}

func TestRoomsApplyChangesAndReadRecordsOnlyWhenShown(t *testing.T) {
	h := &roomsTestHost{hosts: []string{localServerID}, rooms: map[string][]agentproto.Room{
		localServerID: {{ID: "room-1", Title: "Ledger", LastSeq: 2}},
	}, records: map[string][]agentproto.RoomRecord{
		"room-1": {{Seq: 1, Kind: agentproto.RoomRecordOpen}, {Seq: 2, Kind: agentproto.RoomRecordSay}, {Seq: 3, Kind: agentproto.RoomRecordSay}},
	}}
	c := NewRoomsController(h)
	c.Rooms()
	raw, _ := json.Marshal(agentproto.Room{ID: "room-1", Title: "Ledger", LastSeq: 3, State: agentproto.RoomStatePaused})
	rev := c.Rev()
	if !c.HandleServerEvent("", raw) || c.Rev() == rev {
		t.Fatal("a changed room is not applied")
	}
	e, _ := c.Room("room-1")
	if e.State != agentproto.RoomStatePaused || len(e.Records) != 0 {
		t.Fatalf("room = %+v with %d records, want the new state and no records read before something shows it", e.Room, len(e.Records))
	}
	c.Watch("room-1")
	if len(e.Records) != 3 || e.ReadSeq != 3 {
		t.Fatalf("records = %d up to %d, want all three read one delta after another", len(e.Records), e.ReadSeq)
	}
	// The next change brings the record it adds.
	h.records["room-1"] = append(h.records["room-1"], agentproto.RoomRecord{Seq: 4, Kind: agentproto.RoomRecordSay})
	raw, _ = json.Marshal(agentproto.Room{ID: "room-1", LastSeq: 4})
	c.HandleServerEvent(localServerID, raw)
	if e.ReadSeq != 4 {
		t.Fatalf("read up to %d, want the shown room to follow its records", e.ReadSeq)
	}
	if c.HandleServerEvent(localServerID, json.RawMessage(`{"title":"no id"}`)) {
		t.Fatal("a room without an id is applied")
	}
}

func TestRoomCallsSendTheComputersOwnIDs(t *testing.T) {
	h := &roomsTestHost{hosts: []string{localServerID, "mini"}, rooms: map[string][]agentproto.Room{
		"mini": {{ID: "room-7", Title: "Far"}},
	}}
	c := NewRoomsController(h)
	c.Rooms()
	var got error = errSentinel
	c.Say("@mini/room-7", "m2", "hi", func(err error) { got = err })
	if got != nil {
		t.Fatalf("say = %v", got)
	}
	last := h.calls[len(h.calls)-1]
	if !strings.HasPrefix(last, "mini agent.room.say ") || !strings.Contains(last, `"room_id":"room-7"`) || !strings.Contains(last, `"to":"m2"`) {
		t.Fatalf("call = %s, want the room's own id sent to its computer", last)
	}
	if e, _ := c.Room("@mini/room-7"); e.Said != 1 {
		t.Fatal("the room a call returns is not applied at once")
	}
	got = errSentinel
	c.Say("@gone/room-1", "", "hi", func(err error) { got = err })
	if got != ErrRoomHostOffline {
		t.Fatalf("say to an unknown room = %v, want ErrRoomHostOffline", got)
	}
	// Opening from a chat goes to the chat's computer with raw ids.
	c.Open(RoomOpenRequest{ProjectID: "@mini/p1", SessionID: "@mini/s1", Goal: "Fix it", With: []RoomWith{{Agent: "claude", Model: "opus", ReasoningEffort: "high", ServiceTier: "fast", Computer: "host-win"}}}, nil)
	last = h.calls[len(h.calls)-1]
	if !strings.HasPrefix(last, "mini agent.room.open ") || !strings.Contains(last, `"project_id":"p1"`) || !strings.Contains(last, `"session_id":"s1"`) || !strings.Contains(last, `"with":[{"agent":"claude","model":"opus","reasoning_effort":"high","service_tier":"fast","computer":"host-win"}]`) {
		t.Fatalf("open = %s", last)
	}
}

// A hive shows as soon as the person sends it, with its members on their way,
// and its computer's word takes that one's place, or it goes.
func TestAHiveShowsBeforeItsComputerHasOpenedIt(t *testing.T) {
	h := &roomsTestHost{hosts: []string{localServerID, "mini"}}
	c := NewRoomsController(h)
	ask := RoomOpenRequest{
		ID: agentproto.NewRoomID(1000, 7), ProjectID: "@mini/p1", SessionID: "@mini/s1", Goal: "Fix it\nIt fails at night",
		Opener: RoomWith{Agent: "codex", Name: "Jade"}, With: []RoomWith{{Agent: "claude", Name: "Opal"}},
	}
	e := c.Expect(ask, 1000)
	if !e.Starting || !e.Live() || e.Title != "Fix it" || e.Home != "@mini/s1" || e.Lead != "m1" ||
		len(e.Members) != 2 || e.Members[0].Name != "Jade" || e.Members[0].SessionID != "@mini/s1" || e.Members[1].Name != "Opal" {
		t.Fatalf("the hive on its way = %+v", e.Room)
	}
	if len(e.Records) != 3 || e.Records[0].Open == nil || e.Records[0].Open.Goal != ask.Goal || e.ReadSeq != e.LastSeq {
		t.Fatalf("its records = %+v, want what the person said and who joins", e.Records)
	}
	if got, ok := c.Room(e.Key); !ok || got != e {
		t.Fatal("the hive on its way is not found by its key")
	}

	h.opened = func(id string) (agentproto.Room, error) {
		return agentproto.Room{ID: id, ProjectID: "p1", Title: "Fix the build", State: agentproto.RoomStateWorking}, nil
	}
	var opened *RoomEntry
	c.Open(ask, func(e *RoomEntry, err error) {
		if err != nil {
			t.Error(err)
		}
		opened = e
	})
	if opened == nil || opened.Starting || opened.Key != e.Key || opened.Title != "Fix the build" || len(c.Rooms()) != 1 {
		t.Fatalf("the computer's hive = %+v, want it in the place of the one on its way", opened)
	}

	ask.ID = agentproto.NewRoomID(2000, 8)
	gone := c.Expect(ask, 2000)
	h.opened = func(string) (agentproto.Room, error) { return agentproto.Room{}, errSentinel }
	var why error
	c.Open(ask, func(_ *RoomEntry, err error) { why = err })
	if _, ok := c.Room(gone.Key); ok || why == nil {
		t.Fatalf("a hive that could not start stays, with %v", why)
	}
}

type sentinelErr struct{}

func (sentinelErr) Error() string { return "not called" }

var errSentinel error = sentinelErr{}

// Deleting a room drops it at once on the Mac that asked, and on every other
// client when the computer says so.
func TestDeletedRoomsLeaveTheList(t *testing.T) {
	h := &roomsTestHost{hosts: []string{localServerID}, rooms: map[string][]agentproto.Room{
		localServerID: {{ID: "room-1", Title: "Ledger"}, {ID: "room-2", Title: "Uploads"}},
	}}
	c := NewRoomsController(h)
	if len(c.Rooms()) != 2 {
		t.Fatal("rooms are not loaded")
	}
	var got error = sentinelErr{}
	c.Delete("room-1", func(err error) { got = err })
	if got != nil || len(h.calls) == 0 || !strings.Contains(h.calls[len(h.calls)-1], `agent.room.delete {"room_id":"room-1"}`) {
		t.Fatalf("delete: %v, calls %q", got, h.calls)
	}
	if _, ok := c.Room("room-1"); ok {
		t.Fatal("the deleted room still shows")
	}
	raw, _ := json.Marshal(agentproto.Room{ID: "room-2", State: agentproto.RoomStateDeleted})
	if !c.HandleServerEvent(localServerID, raw) {
		t.Fatal("the deletion is not applied")
	}
	if list := c.Rooms(); len(list) != 0 {
		t.Fatalf("rooms = %+v, want none", list)
	}
}

// A room is on its project's computer, and each member's chat with its agent.
func TestRoomsNameChatsByTheirOwnComputer(t *testing.T) {
	h := &roomsTestHost{hosts: []string{localServerID, "tower"}, rooms: map[string][]agentproto.Room{
		"tower": {{ID: "room-1", ProjectID: "p", Home: "s-lead", Members: []agentproto.RoomMember{
			{ID: "m1", SessionID: "s-lead", Computer: "laptop", ChatHost: "laptop"},
			{ID: "m2", SessionID: "s-there"},
			{ID: "m3", SessionID: "s-driven", Computer: "laptop"},
		}}},
	}}
	c := NewRoomsController(h)
	c.Rev()
	e, ok := c.Room("@tower/room-1")
	if !ok || e.Home != "@laptop/s-lead" || e.Members[1].SessionID != "@tower/s-there" || e.Members[2].SessionID != "@tower/s-driven" {
		t.Fatalf("room %+v", e)
	}
	// The app gets to know the lead's computer only now.
	h.hosts = append(h.hosts, "laptop-server")
	c.Rev()
	if got, ok := c.ForHome("@laptop-server/s-lead"); !ok || got != e || e.Members[0].SessionID != e.Home {
		t.Fatalf("the chat a room lives in is not found: %+v", e)
	}
	c.Open(RoomOpenRequest{ID: "room-2", ProjectID: "@tower/p", SessionID: "@laptop-server/s-2", Goal: "x"}, nil)
	if call := h.calls[len(h.calls)-1]; !strings.HasPrefix(call, "tower agent.room.open ") || !strings.Contains(call, `"session_id":"s-2"`) || !strings.Contains(call, `"project_id":"p"`) {
		t.Fatalf("opened with %s", call)
	}
}
