//go:build !ios && !android

package agentsvc

import (
	"context"
	"errors"
	"strings"
	"testing"

	"kong/internal/agentproto"
)

func rollbackChat(t *testing.T, dir string) (*Service, agentproto.Session) {
	t.Helper()
	svc, err := New(Options{StateDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	proj, _, err := svc.AddProject("proj", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{ProjectID: proj.ID, Engine: agentproto.EngineOpenCode})
	if err != nil {
		t.Fatal(err)
	}
	if sess, _, err = svc.store.UpdateSession(sess.ID, func(st *agentproto.Session) {
		st.BindProviderThread(agentproto.DriverACP, "acp:opencode", "oc-thr", 1000)
		st.MessageCount = 2
	}); err != nil {
		t.Fatal(err)
	}
	turn := func(id string, at int64) agentproto.HydrateTurn {
		return agentproto.HydrateTurn{TurnID: id, Status: "completed", StartedAtMs: at,
			Items: []agentproto.TurnItem{{ID: "u-" + id, Kind: "user", Text: id, StartedAtMs: at}}}
	}
	svc.saveLocalHistory(LocalHistoryNamespaceACP, sess.ID, PersistedSessionHistory{ThreadID: "oc-thr",
		Turns: []agentproto.HydrateTurn{turn("one", 1000), turn("two", 2000)}})
	svc.EmitSchedulerEvent(sess.ID, agentproto.SchedulerEventMeta{Module: "goal", EventKind: "goal_set", Title: "card", TargetTurnID: "two", CreatedAtMs: 2001})
	return svc, sess
}

func wantRestored(t *testing.T, svc *Service, sessionID string) {
	t.Helper()
	cur, _, _ := svc.store.FindSession(sessionID)
	if cur.ActiveNativeThreadID() != "oc-thr" || cur.MessageCount != 2 || cur.Rollback != nil || (cur.SideChat != nil && cur.SideChat.ContextDigest != "") {
		t.Fatalf("session not restored: %+v", cur)
	}
	if hist := svc.loadLocalHistory(LocalHistoryNamespaceACP, sessionID); len(hist.Turns) != 2 || hist.ThreadID != "oc-thr" {
		t.Fatalf("history not restored: %+v", hist)
	}
	if evs := svc.loadPersistedSchedulerEvents(sessionID); len(evs) != 1 {
		t.Fatalf("cards not restored: %+v", evs)
	}
	if _, ok := svc.loadRollbackRecord(sessionID); ok {
		t.Fatal("the record must be gone")
	}
}

func TestUndoRollbackRestoresTheChat(t *testing.T) {
	svc, sess := rollbackChat(t, t.TempDir())
	defer func() { _ = svc.Close() }()
	pre, err := svc.PreviewRollback(context.Background(), sess.ID, "")
	if err != nil || pre.Messages != 1 || !pre.Summary {
		t.Fatalf("preview = %+v, %v", pre, err)
	}
	wantTurns := svc.loadLocalHistory(LocalHistoryNamespaceACP, sess.ID).Turns
	if len(wantTurns) != 2 {
		t.Fatal("a preview must change nothing")
	}
	if _, err := svc.RevertSession(context.Background(), sess.ID, "gone", ""); err == nil {
		t.Fatal("a message that is not there must be refused")
	}
	res, err := svc.RollbackSession(context.Background(), sess.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	if rb := res.Session.Rollback; rb == nil || !rb.Summary || rb.Unfinished || len(res.Turns) != 1 {
		t.Fatalf("after rollback: %+v, %d turns", rb, len(res.Turns))
	}
	if _, err := svc.UndoRollback(context.Background(), sess.ID); err != nil {
		t.Fatal(err)
	}
	wantRestored(t, svc, sess.ID)
}

// The server dies after the histories were shortened and before the session
// moved to its branch, or halfway through an undo.
func TestRestartRestoresAnUnfinishedRollback(t *testing.T) {
	dir := t.TempDir()
	svc, sess := rollbackChat(t, dir)
	if _, err := svc.RollbackSession(context.Background(), sess.ID, 1); err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.store.UpdateSession(sess.ID, func(st *agentproto.Session) {
		mark := *st.Rollback
		mark.Unfinished = true
		st.Rollback = &mark
	}); err != nil {
		t.Fatal(err)
	}
	if err := svc.Close(); err != nil {
		t.Fatal(err)
	}
	again, err := New(Options{StateDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = again.Close() }()
	wantRestored(t, again, sess.ID)
}

func TestNoMessageStartsDuringARollback(t *testing.T) {
	svc, sess := rollbackChat(t, t.TempDir())
	defer func() { _ = svc.Close() }()
	if !svc.beginRollback(sess.ID) {
		t.Fatal("could not begin")
	}
	if _, _, err := svc.StartTurn(context.Background(), sess.ID, "hi", "", ""); err == nil {
		t.Fatal("a message must wait for the rollback")
	}
	if _, err := svc.RollbackSession(context.Background(), sess.ID, 1); err == nil {
		t.Fatal("a second rollback must be refused")
	}
}

type rewindDriver struct {
	crossEngineSteerMockDriver
	rewind func() error
}

func (d *rewindDriver) RewindTo(context.Context, agentproto.Session, agentproto.Project, BranchPoint) error {
	return d.rewind()
}

// The server dies while an agent rewinds. Whether the agent still knows the
// removed message is unknown, so it must not continue its old conversation.
func TestRestartFinishesARollbackAroundANativeRewind(t *testing.T) {
	dir := t.TempDir()
	svc, sess := rollbackChat(t, dir)
	hist := svc.loadLocalHistory(LocalHistoryNamespaceACP, sess.ID)
	for i := range hist.Turns {
		hist.Turns[i].Anchor = &agentproto.NativeAnchor{ThreadID: "oc-thr", Start: hist.Turns[i].TurnID}
	}
	svc.saveLocalHistory(LocalHistoryNamespaceACP, sess.ID, hist)
	svc.RegisterDriver(&rewindDriver{crossEngineSteerMockDriver{name: agentproto.DriverACP}, func() error { panic("server dies") }})
	func() {
		defer func() { _ = recover() }()
		_, _ = svc.RollbackSession(context.Background(), sess.ID, 1)
	}()
	if cur, _, _ := svc.store.FindSession(sess.ID); cur.Rollback == nil || !cur.Rollback.Unfinished {
		t.Fatalf("the rollback was not marked: %+v", cur.Rollback)
	}
	if err := svc.Close(); err != nil {
		t.Fatal(err)
	}
	again, err := New(Options{StateDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = again.Close() }()
	cur, _, _ := again.store.FindSession(sess.ID)
	if rb := cur.Rollback; rb == nil || rb.Unfinished || !rb.Final || !rb.Summary {
		t.Fatalf("mark = %+v", rb)
	}
	if cur.ActiveNativeThreadID() != "" || cur.MessageCount != 1 || cur.SideChat == nil ||
		!strings.Contains(cur.SideChat.ContextDigest, "one") || strings.Contains(cur.SideChat.ContextDigest, "two") {
		t.Fatalf("not finished: %+v, side chat %+v", cur, cur.SideChat)
	}
	if hist := again.loadLocalHistory(LocalHistoryNamespaceACP, sess.ID); len(hist.Turns) != 1 {
		t.Fatalf("%d turns are left", len(hist.Turns))
	}
	if _, ok := again.loadRollbackRecord(sess.ID); ok {
		t.Fatal("the record must be gone")
	}
}

// A rollback that removed nothing must not look like one that worked.
func TestRollbackWithoutReadableHistoryIsRefused(t *testing.T) {
	svc, sess := rollbackChat(t, t.TempDir())
	defer func() { _ = svc.Close() }()
	svc.saveLocalHistory(LocalHistoryNamespaceACP, sess.ID, PersistedSessionHistory{})
	if _, err := svc.RollbackSession(context.Background(), sess.ID, 1); !errors.Is(err, errRollbackTurnNotFound) {
		t.Fatalf("err = %v", err)
	}
}
