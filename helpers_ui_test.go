package main

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
)

// Chats that work for another chat (docs/specs/session-list.md): on this Mac and
// on another computer, in the list, in the chat's card, and beside it.

func helperFor(sess agentproto.Session, owner string, since time.Duration) agentproto.Session {
	sess.Lineage = agentproto.SessionLineage{Kind: agentproto.LineageKindRoot, SpawnedBySessionID: owner, ReportsBack: true}
	sess.CreatedAt = time.Now().Add(-since).UnixMilli()
	sess.UpdatedAt = sess.CreatedAt
	return sess
}

func atWork(sess agentproto.Session) agentproto.Session {
	sess.Status, sess.TurnStartedAt = "running", &sess.CreatedAt
	return sess
}

// newHelpersApp has the chat "Refunds and export" open. Two helpers of it are at
// work, one of them on build-box and asking for the user, one is done, and the
// archive of this Mac has three more.
func newHelpersApp(t *testing.T) *devicePair {
	t.Helper()
	asking := atWork(helperFor(sentSession("sess-check", deviceTestProj, "Check the totals", deviceTestThisHostID), "sess-lead", 3*time.Minute))
	asking.Lineage.SpawnedByDevice = deviceTestThisHostID
	asking.PendingCount = 1
	done := helperFor(sentSession("sess-done", deviceTestProj, "Read the bank's format", ""), "sess-lead", 9*time.Minute)
	done.UpdatedAt = time.Now().Add(-2 * time.Minute).UnixMilli()
	d := newDevicePairWith(t, nil,
		sentSession("sess-lead", deviceTestProj, "Refunds and export", ""),
		atWork(helperFor(sentSession("sess-table", deviceTestProj, "Write the export table", ""), "sess-lead", 4*time.Minute)),
		done,
		sentSession("sess-other", deviceTestProj, "Another chat", ""),
	)
	archived := func(id, title string, ago time.Duration) agentproto.Session {
		sess := helperFor(sentSession(id, deviceTestProj, title, ""), "sess-lead", ago)
		at := time.Now().Add(-ago / 2).UnixMilli()
		sess.ArchivedAt, sess.SettledAt = &at, &at
		return sess
	}
	archive := []agentproto.Session{archived("sess-old-1", "Find the old report", time.Hour), archived("sess-old-2", "Compare two parsers", 2*time.Hour), archived("sess-old-3", "List the currencies", 3*time.Hour)}
	d.gw.Handle("agent.index.archived.list", func(_ context.Context, node string, raw json.RawMessage) (any, error) {
		var in struct {
			OwnerID string `json:"owner_id"`
			Limit   int    `json:"limit"`
		}
		_ = json.Unmarshal(raw, &in)
		if node == deviceTestNodeID || in.OwnerID != "sess-lead" {
			return map[string]any{"archived_sessions": []agentproto.Session{}, "total": 0}, nil
		}
		return map[string]any{"archived_sessions": archive[:min(len(archive), in.Limit)], "total": len(archive)}, nil
	})
	d.gw.Handle("agent.session.unarchive", func(_ context.Context, _ string, raw json.RawMessage) (any, error) {
		var in struct {
			SessionID string `json:"session_id"`
		}
		_ = json.Unmarshal(raw, &in)
		snap := d.a.chatCtrl().State.Index
		sessions := slices.DeleteFunc(slices.Clone(snap.Sessions), func(s agentproto.Session) bool { return strings.HasPrefix(s.ID, "@") })
		for i, s := range archive {
			if s.ID == in.SessionID {
				s.ArchivedAt, s.SettledAt = nil, nil
				sessions, archive = append(sessions, s), slices.Delete(slices.Clone(archive), i, i+1)
				break
			}
		}
		return map[string]any{"index": agentproto.IndexSnapshot{Revision: snap.Revision + 1, Projects: snap.Projects, Sessions: sessions}}, nil
	})
	d.gw.Handle("agent.session.attach", func(_ context.Context, node string, raw json.RawMessage) (any, error) {
		var in struct {
			SessionID string `json:"session_id"`
		}
		_ = json.Unmarshal(raw, &in)
		sid := localServerID
		if node == deviceTestNodeID {
			sid = node
		}
		sess, _ := d.a.chatCtrl().AgentFindSessionAny(kit.QualifyServerEntityID(sid, in.SessionID))
		return agentproto.HydrateResult{Session: sess, LastSeq: 1, Turns: []agentproto.HydrateTurn{{TurnID: "t1", Status: "completed", Items: []agentproto.TurnItem{
			{ID: "u1", Kind: "user", Text: sess.Title}, {ID: "a1", Kind: "assistant", Text: "Working on it."},
		}}}}, nil
	})
	d.gw.Handle("agent.session.show_in_sessions", func(context.Context, string, json.RawMessage) (any, error) { return map[string]any{}, nil })
	d.livesOnBuildBox(asking)
	d.a.prefs.Interface.ThreadDetailsOpen = true
	d.tt.SetSize(1440, 860)
	d.settle()
	return d
}

func (d *devicePair) inSidebar(title string) bool {
	return slices.ContainsFunc(d.tt.AccessAll(), func(n ui.AccessInfo) bool {
		return n.Role == ui.RoleButton && n.Name == title && n.Bounds.X < 100 && n.Bounds.W > 150
	})
}

// besideChat reports whether a pane beside the first one shows a chat.
func (d *devicePair) besideChat(id string) bool {
	for _, b := range d.a.wsCtrl().EnsureLayout().Blocks {
		if b.SessionID == id && b.ID != d.blk.ID {
			return true
		}
	}
	return false
}

func TestTheCardOfAChatListsItsHelpers(t *testing.T) {
	d := newHelpersApp(t)
	tx := d.a.msg()
	if err := d.tt.Click("Working"); err != nil {
		t.Log("Working is open or empty: ", err)
	}
	d.settle()
	for _, title := range []string{"Write the export table", "Check the totals", "Read the bank's format"} {
		if d.inSidebar(title) {
			t.Errorf("the helper %q has a row in the list", title)
		}
	}
	if !d.inSidebar("Refunds and export") {
		t.Fatalf("the chat has no row: %v", d.tt.Texts())
	}
	d.shows(tx.HelpersTitle() + " · 2")
	d.shows(tx.HelperNeedsYou())
	d.until("the archive counts under Finished", func() bool {
		_, ok := d.tt.Find("4")
		return ok
	})
	d.showsNot("Read the bank's format")
	d.snapshot("helpers-card")

	d.press(ui.RoleButton, tx.HelpersFinished())
	for _, title := range []string{"Read the bank's format", "Find the old report", "List the currencies"} {
		d.shows(title)
	}
	// What needs the user stands above what works, wherever it runs.
	asks, _ := d.tt.Find("Check the totals")
	works, _ := d.tt.Find("Write the export table")
	if asks.Y >= works.Y {
		t.Errorf("the helper that asks stands at %v, under one at work at %v", asks.Y, works.Y)
	}
	d.snapshot("helpers-card-finished")
	d.tt.SetDark(true)
	d.snapshot("helpers-card-dark")
	d.tt.SetDark(false)

	// Pressing one opens it beside the chat, with its own header, and the card's
	// chat stays.
	d.press(ui.RoleButton, "Write the export table")
	if !d.besideChat("sess-table") || d.blk.SessionID != "sess-lead" {
		t.Fatalf("the helper did not open beside its chat: %+v", d.a.wsCtrl().EnsureLayout().Blocks)
	}
	d.shows(tx.HelperLabel())
	d.snapshot("helpers-beside")

	// Its header takes it into the list, and out of it.
	d.press(ui.RoleButton, tx.HelperShowInList())
	d.until("a row for the helper", func() bool { return d.inSidebar("Write the export table") })
	d.snapshot("helpers-in-list")
	d.press(ui.RoleButton, tx.HelperTakeOutOfList())
	d.until("no row for the helper", func() bool { return !d.inSidebar("Write the export table") })
	if n := d.gw.CallCount("agent.session.show_in_sessions"); n != 2 {
		t.Errorf("the computer was told %d times, want 2", n)
	}
}

// The archive gives back a helper that is opened from the card, and the list
// gets no row for it.
func TestAnArchivedHelperOpensFromTheCard(t *testing.T) {
	d := newHelpersApp(t)
	d.press(ui.RoleButton, d.a.msg().HelpersFinished())
	d.shows("Compare two parsers")
	d.press(ui.RoleButton, "Compare two parsers")
	d.until("the helper beside its chat", func() bool {
		return d.besideChat("sess-old-2")
	})
	if d.inSidebar("Compare two parsers") {
		t.Error("an archived helper that was opened has a row")
	}
}

// The mark of a helper that needs the user is on the row of its chat, and
// pressing the row opens the question, on whichever computer it is.
func TestARowLeadsToTheQuestionOfItsHelper(t *testing.T) {
	d := newHelpersApp(t)
	tx := d.a.msg()
	d.press(ui.RoleButton, "Another chat")
	if d.blk.SessionID != "sess-other" {
		t.Fatalf("the pane shows %s", d.blk.SessionID)
	}
	d.press(ui.RoleButton, "Refunds and export")
	if want := "@" + deviceTestNodeID + "/sess-check"; d.blk.SessionID != want {
		t.Fatalf("the row opened %s, want the helper that asks, %s", d.blk.SessionID, want)
	}
	d.shows(tx.HelperPartOf("Refunds and export"))
	d.snapshot("helpers-question")
	// The line above it leads back to the chat.
	d.press(ui.RoleButton, tx.HelperPartOf("Refunds and export"))
	if d.blk.SessionID != "sess-lead" {
		t.Fatalf("the way to the owner led to %s", d.blk.SessionID)
	}
}

// Five hundred helpers change neither the rows nor what the card draws.
func TestManyHelpersAreAFewLines(t *testing.T) {
	d := newHelpersApp(t)
	tx := d.a.msg()
	rows := func() (n int) {
		for _, node := range d.tt.AccessAll() {
			if node.Role == ui.RoleButton && node.Bounds.X < 100 && node.Bounds.W > 150 {
				n++
			}
		}
		return n
	}
	before := rows()
	snap := d.a.chatCtrl().State.Index
	sessions := slices.DeleteFunc(slices.Clone(snap.Sessions), func(s agentproto.Session) bool { return strings.HasPrefix(s.ID, "@") })
	for i := range 500 {
		sess := helperFor(sentSession(fmt.Sprintf("sess-part-%03d", i), deviceTestProj, fmt.Sprintf("Part %03d", i), ""), "sess-lead", time.Minute)
		if i%2 == 0 {
			sess = atWork(sess)
		}
		sessions = append(sessions, sess)
	}
	d.a.gwMgr().RecordServerAgentIndex(localServerID, agentproto.IndexSnapshot{Revision: snap.Revision + 1, Projects: snap.Projects, Sessions: sessions})
	d.settle()
	if after := rows(); after != before {
		t.Errorf("the list has %d buttons with 500 helpers, %d without", after, before)
	}
	d.shows(tx.HelpersTitle() + " · 252")
	parts := func() (n int) {
		for _, node := range d.tt.AccessAll() {
			if node.Role == ui.RoleButton && strings.HasPrefix(node.Name, "Part ") {
				n++
			}
		}
		return n
	}
	if n := parts(); n == 0 || n > 6 {
		t.Errorf("the card draws %d helpers at once", n)
	}
	d.press(ui.RoleButton, tx.ShowMoreFmt(12))
	if n := parts(); n < 7 || n > 40 {
		t.Errorf("the card draws %d helpers after asking for more", n)
	}
	d.snapshot("helpers-many")
}

// On the phone the list is as short, and the way from a chat to its helper and
// back is one press each.
func TestHelpersOnThePhone(t *testing.T) {
	d := newHelpersApp(t)
	tx := d.a.msg()
	d.tt.SetSize(390, 844)
	d.settle()
	showAllPhoneSessions(d.a)
	d.settle()
	for _, title := range []string{"Write the export table", "Check the totals", "Read the bank's format"} {
		if d.tt.HasText(title) {
			t.Errorf("the helper %q has a row on the phone", title)
		}
	}
	d.snapshot("helpers-phone-list")
	d.press(ui.RoleButton, "Refunds and export")
	d.shows(tx.HelperPartOf("Refunds and export"))
	d.snapshot("helpers-phone-question")
	d.press(ui.RoleButton, tx.HelperPartOf("Refunds and export"))
	d.shows("Refunds and export")
	d.showsNot(tx.HelperPartOf("Refunds and export"))
	// Its details list the helpers, and Back leads from one to the chat again.
	d.press(ui.RoleButton, tx.LayoutPaneActions())
	d.press(ui.RoleButton, tx.WorkspaceMenuTooltip())
	d.shows(tx.HelpersTitle() + " · 2")
	d.snapshot("helpers-phone-details")
	d.press(ui.RoleButton, "Write the export table")
	d.shows(tx.HelperLabel())
	d.snapshot("helpers-phone-helper")
	d.press(ui.RoleButton, tx.NavBack())
	d.shows("Refunds and export")
	d.showsNot("Write the export table")
}

// Rows of one line say how far the helpers are in a few signs, and search names
// what a helper works for.
func TestHelpersInCompactRowsAndSearch(t *testing.T) {
	d := newHelpersApp(t)
	tx := d.a.msg()
	d.press(ui.RoleButton, tx.SidebarRowsCompact())
	d.showsNot("2/3") // the question takes the room
	d.snapshot("helpers-compact")
	d.press(ui.RoleButton, tx.SidebarRowsComfortable())
	d.a.chatCtrl().State.SearchQuery = "export"
	d.settle()
	d.shows(tx.HelperInOwner("Refunds and export"))
	d.snapshot("helpers-search")
}

// A schedule is one row, which opens its newest run. The card of that names the
// schedule and lists the earlier ones, those in the archive too.
func TestTheCardOfARunListsTheEarlierOnes(t *testing.T) {
	run := func(id string, ago time.Duration) agentproto.Session {
		sess := sentSession(id, deviceTestProj, "Nightly report", "")
		sess.ScheduledTaskID = "nightly"
		sess.CreatedAt = time.Now().Add(-ago).UnixMilli()
		sess.UpdatedAt = sess.CreatedAt
		return sess
	}
	d := newDevicePairWith(t, nil, sentSession("sess-other", deviceTestProj, "Another chat", ""), run("run-1", 49*time.Hour), run("run-2", 25*time.Hour), run("run-3", time.Hour))
	tx := d.a.msg()
	d.gw.Handle("agent.scheduled_tasks.list", func(context.Context, string, json.RawMessage) (any, error) {
		return agentproto.ScheduledTaskListResult{Tasks: []agentproto.ScheduledTask{{ID: "nightly", Title: "Report every night", Enabled: true, ProjectID: deviceTestProj}}, TimeZone: "UTC"}, nil
	})
	d.gw.Handle("agent.index.archived.list", func(_ context.Context, node string, raw json.RawMessage) (any, error) {
		if node == deviceTestNodeID || !strings.Contains(string(raw), "nightly") {
			return map[string]any{"archived_sessions": []agentproto.Session{}, "total": 0}, nil
		}
		old := run("run-0", 300*time.Hour)
		old.ArchivedAt = &old.UpdatedAt
		return map[string]any{"archived_sessions": []agentproto.Session{old}, "total": 1}, nil
	})
	d.a.prefs.Interface.ThreadDetailsOpen = true
	d.tt.SetSize(1440, 860)
	d.settle()
	d.press(ui.RoleButton, tx.SidebarScheduledShelf())
	rows := 0
	for _, node := range d.tt.AccessAll() {
		if node.Role == ui.RoleButton && node.Name == "Nightly report" && node.Bounds.X < 100 && node.Bounds.W > 150 {
			rows++
		}
	}
	if rows != 1 {
		t.Errorf("the schedule has %d rows, want one: %v", rows, d.tt.Texts())
	}
	d.press(ui.RoleButton, "Nightly report")
	if d.blk.SessionID != "run-3" {
		t.Fatalf("the row opened %s, want the newest run", d.blk.SessionID)
	}
	d.shows(tx.HelperEarlierRuns())
	d.until("the name of the schedule", func() bool { return d.tt.HasText(tx.HelperPartOf("Report every night")) })
	d.until("all earlier runs", func() bool {
		n := 0
		for _, ago := range []time.Duration{25 * time.Hour, 49 * time.Hour, 300 * time.Hour} {
			if d.tt.HasText(kit.ChatTime(tx, time.UnixMilli(run("", ago).CreatedAt), time.Now())) {
				n++
			}
		}
		return n == 3
	})
	d.snapshot("helpers-schedule-run")
}
