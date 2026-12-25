package agentchat

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"kong/internal/agentproto"
)

// refusals refuses the calls of one method for a while, and keeps what is for
// the main thread until the next frame.
type refusals struct {
	method string
	until  time.Time
	asked  int

	mu     sync.Mutex
	posted []func()
}

func (r *refusals) call(method string, answer func() error) error {
	if method == r.method {
		r.asked++
		if time.Now().Before(r.until) {
			return errors.New("no answer in time")
		}
	}
	return answer()
}

func (r *refusals) post(fn func()) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.posted = append(r.posted, fn)
}

// frame runs what was posted.
func (r *refusals) frame() {
	r.mu.Lock()
	now := r.posted
	r.posted = nil
	r.mu.Unlock()
	for _, fn := range now {
		fn()
	}
}

type refusedRooms struct {
	*roomsTestHost
	*refusals
}

func (h refusedRooms) PostUIUpdate(fn func()) { h.post(fn) }
func (h refusedRooms) CallServerNode(ctx context.Context, sid, method string, in, out any) error {
	return h.call(method, func() error { return h.roomsTestHost.CallServerNode(ctx, sid, method, in, out) })
}

type refusedBots struct {
	*botsTestHost
	*refusals
}

func (h refusedBots) PostUIUpdate(fn func()) { h.post(fn) }
func (h refusedBots) CallServerNode(ctx context.Context, sid, method string, in, out any) error {
	return h.call(method, func() error { return h.botsTestHost.CallServerNode(ctx, sid, method, in, out) })
}

type refusedIssues struct {
	*issuesTestHost
	*refusals
}

func (h refusedIssues) PostUIUpdate(fn func()) { h.post(fn) }
func (h refusedIssues) CallServerNode(ctx context.Context, sid, method string, in, out any) error {
	return h.call(method, func() error { return h.issuesTestHost.CallServerNode(ctx, sid, method, in, out) })
}

// A computer that did not say what it keeps is asked again by itself: its
// chats, Bots, and tasks are not missing until the next reconnect.
func TestAListThatDidNotComeIsAskedForAgain(t *testing.T) {
	stores := map[string]func(no *refusals) (look func(), there func() bool){
		"agent.room.list": func(no *refusals) (func(), func() bool) {
			h := &roomsTestHost{hosts: []string{"mini"}, rooms: map[string][]agentproto.Room{"mini": {{ID: "room-1"}}}}
			c := NewRoomsController(refusedRooms{h, no})
			return func() { c.Rev() }, func() bool { return len(c.servers["mini"].rooms) == 1 }
		},
		"agent.bots.list": func(no *refusals) (func(), func() bool) {
			h := &botsTestHost{hosts: []string{"mini"}, lists: map[string]agentproto.BotListResult{"mini": {Bots: []agentproto.BotView{testBot("b1", 1, nil)}}}}
			c := NewBotsController(refusedBots{h, no})
			return func() { c.AnyLoaded() }, func() bool { return len(c.servers["mini"].Bots) == 1 }
		},
		"agent.issue.list": func(no *refusals) (func(), func() bool) {
			h := newIssuesTestHost("mini")
			h.put("mini", agentproto.Issue{IssueSummary: agentproto.IssueSummary{ID: "issue-1"}})
			c := NewIssuesController(refusedIssues{h, no})
			return func() { c.Rev() }, func() bool { return len(c.servers["mini"].issues) == 1 }
		},
	}
	for method, store := range stores {
		t.Run(method, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				no := &refusals{method: method, until: time.Now().Add(12 * time.Second)}
				look, there := store(no)
				for range 100 {
					look()
					no.frame()
				}
				if no.asked != 1 || there() {
					t.Fatalf("asked %d times by 100 frames, want once", no.asked)
				}
				// Nothing draws meanwhile: only what is posted wakes the app.
				for range 30 {
					time.Sleep(time.Second)
					no.frame()
				}
				if !there() {
					t.Fatalf("still missing 30 s later, asked %d times", no.asked)
				}
				asked := no.asked
				time.Sleep(time.Hour)
				no.frame()
				if look(); no.asked != asked {
					t.Fatalf("asked again although it was answered: %d times, then %d", asked, no.asked)
				}
			})
		})
	}
}

// A group chat its computer cannot read is not asked for with every frame:
// each answer brings the next frame, so the calls would never end.
func TestRecordsThatWereRefusedWaitForAWhile(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := &roomsTestHost{hosts: []string{"mini"}, rooms: map[string][]agentproto.Room{"mini": {{ID: "room-1", LastSeq: 1}}},
			records: map[string][]agentproto.RoomRecord{"room-1": {{Seq: 1}, {Seq: 2}}}}
		no := &refusals{method: "agent.room.delta", until: time.Now().Add(time.Hour)}
		c := NewRoomsController(refusedRooms{h, no})
		c.Rev()
		no.frame()
		key := c.Rooms()[0].Key
		frames := func(n int) {
			for range n {
				c.Watch(key)
				no.frame()
				time.Sleep(16 * time.Millisecond)
			}
		}
		if frames(120); no.asked != 1 {
			t.Fatalf("asked %d times in 2 s of frames, want once", no.asked)
		}
		if frames(1200); no.asked < 2 || no.asked > 4 {
			t.Fatalf("asked %d times in 20 s of frames, want a few times", no.asked)
		}
		// Word from the room's computer is a reason to ask at once.
		no.until = time.Time{}
		h.rooms["mini"][0].LastSeq = 2
		c.apply("mini", h.rooms["mini"][0])
		for range 3 {
			no.frame()
		}
		if e, _ := c.Room(key); len(e.Records) != 2 {
			t.Fatalf("records = %d after a change of the room, want both at once (%s)", len(e.Records), strings.Join(h.calls, ", "))
		}
		time.Sleep(time.Hour)
	})
}
