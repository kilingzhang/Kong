//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"kong/internal/agentproto"

	"pgregory.net/rapid"
)

// askFor returns a copy of the open ask a session answers, or nil.
func askFor(svc *Service, answererID string) *askRecord {
	svc.sched.asks.mu.Lock()
	defer svc.sched.asks.mu.Unlock()
	for _, a := range svc.asksLocked().asks {
		if a.Answerer == answererID && (a.State == askPending || !a.Delivered) {
			return cloneAsk(a)
		}
	}
	return nil
}

type askWorld struct {
	t    *testing.T
	svc  *Service
	drv  *crossEngineSteerMockDriver
	proj agentproto.Project
}

func newAskWorld(t *testing.T) *askWorld {
	t.Helper()
	svc, err := New(Options{StateDir: t.TempDir()})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	drv := &crossEngineSteerMockDriver{name: agentproto.EngineCodex}
	svc.RegisterDriver(drv)
	proj, _, err := svc.AddProject("Asks", t.TempDir())
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	return &askWorld{t: t, svc: svc, drv: drv, proj: proj}
}

// root starts a session the person talks to, in the middle of a turn.
func (w *askWorld) root(title string) agentproto.Session {
	w.t.Helper()
	sess, _, err := w.svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID:   w.proj.ID,
		Title:       title,
		Engine:      agentproto.EngineCodex,
		Model:       "gpt-5.3-codex",
		RuntimeMode: agentproto.RuntimeModeWorkspaceWrite,
	})
	if err != nil {
		w.t.Fatalf("CreateSession %s: %v", title, err)
	}
	if _, _, err := w.svc.StartTurnWithOptions(context.Background(), sess.ID, "Do the work", agentproto.TurnOptions{Translation: agentproto.TranslationSkip}); err != nil {
		w.t.Fatalf("StartTurn %s: %v", title, err)
	}
	w.turn(sess.ID)
	return sess
}

// ask starts a session with session_start and wake_when_done.
func (w *askWorld) ask(callerID, title string) string {
	w.t.Helper()
	args, _ := json.Marshal(map[string]any{"title": title, "prompt": "Find out " + title, "wake_when_done": true})
	raw, err := w.svc.HandleSessionStartMCP(context.Background(), callerID, args)
	if err != nil {
		w.t.Fatalf("session_start %s: %v", title, err)
	}
	var out struct {
		SessionID    string `json:"session_id"`
		WakeWhenDone bool   `json:"wake_when_done"`
	}
	if err := json.Unmarshal(raw, &out); err != nil || out.SessionID == "" || !out.WakeWhenDone {
		w.t.Fatalf("unexpected session_start result: %s (%v)", raw, err)
	}
	return out.SessionID
}

// turn waits for a turn of the session to be running, and returns its mock.
func (w *askWorld) turn(sessionID string) *crossEngineSteerMockSession {
	w.t.Helper()
	var ps *crossEngineSteerMockSession
	waitUntilWake(w.t, 3*time.Second, func() bool {
		w.drv.mu.Lock()
		ps = w.drv.activeSessions[sessionID]
		w.drv.mu.Unlock()
		if ps == nil {
			return false
		}
		ps.mu.Lock()
		defer ps.mu.Unlock()
		return ps.activeTurnID != ""
	}, "no turn started for "+sessionID)
	return ps
}

// end finishes the session's running turn with a last message.
func (w *askWorld) end(sessionID, text, status string) {
	w.t.Helper()
	ps := w.turn(sessionID)
	ps.mu.Lock()
	tid := ps.activeTurnID
	ps.mu.Unlock()
	if text != "" {
		ps.cfg.OnEvent(agentproto.SessionEvent{
			Type:      "item_completed",
			SessionID: sessionID,
			ThreadID:  ps.NativeThreadID(),
			TurnID:    tid,
			ItemID:    tid + "-last",
			Item:      &agentproto.TurnItem{ID: tid + "-last", Kind: "assistant", Text: text, Status: "completed"},
		})
	}
	ps.finishTurn(status)
	waitUntilWake(w.t, 3*time.Second, func() bool {
		ps.mu.Lock()
		next := ps.activeTurnID
		ps.mu.Unlock()
		return next != "" && next != tid || !w.svc.hasActiveOrStartingTurn(sessionID)
	}, "turn did not end for "+sessionID)
}

// prompts lists the prompts the session's turns started with.
func (w *askWorld) prompts(sessionID string) []string {
	w.drv.mu.Lock()
	defer w.drv.mu.Unlock()
	var out []string
	for i, p := range w.drv.startedPrompts {
		if w.drv.startedSessions[i] == sessionID {
			out = append(out, p)
		}
	}
	return out
}

func (w *askWorld) prompt(sessionID string, n int) string {
	if p := w.prompts(sessionID); len(p) > n {
		return p[n]
	}
	return ""
}

// stillAsleep checks a session gets no new turn for a moment.
func (w *askWorld) stillAsleep(sessionID string, turns int, why string) {
	w.t.Helper()
	time.Sleep(80 * time.Millisecond)
	if got := len(w.prompts(sessionID)); got != turns {
		w.t.Fatalf("%s: %d turns, want %d: %q", why, got, turns, w.prompts(sessionID))
	}
}

func TestAsksSentTogetherWakeOnce(t *testing.T) {
	t.Run("all_answers_in_one_wake", func(t *testing.T) {
		w := newAskWorld(t)
		lead := w.root("Lead")
		var helpers []string
		for _, title := range []string{"Helper 1", "Helper 2", "Helper 3"} {
			helpers = append(helpers, w.ask(lead.ID, title))
		}
		for _, id := range helpers {
			w.turn(id)
			if a := askFor(w.svc, id); a == nil || !strings.Contains(w.prompt(id, 0), "ref: "+a.ID) {
				t.Fatalf("expected the first message of %s to carry its ask, got %q", id, w.prompt(id, 0))
			}
		}
		w.end(lead.ID, "Asked three helpers.", "completed")
		w.end(helpers[0], "First: the cache is stale.\nMore detail.", "completed")
		w.end(helpers[1], "Second: tests pass.", "completed")
		w.stillAsleep(lead.ID, 1, "woken before every helper answered")

		w.end(helpers[2], "Third: nothing found.", "completed")
		waitUntilWake(t, 3*time.Second, func() bool { return len(w.prompts(lead.ID)) == 2 }, "lead was not woken with the answers")
		wake := w.prompt(lead.ID, 1)
		for _, want := range []string{"title: 3 answers", "Helper 1 answered:\nFirst: the cache is stale.\nMore detail.", "Helper 2 answered:\nSecond: tests pass.", "Helper 3 answered:\nThird: nothing found."} {
			if !strings.Contains(wake, want) {
				t.Fatalf("wake is missing %q:\n%s", want, wake)
			}
		}
		w.stillAsleep(lead.ID, 2, "woken more than once")
		for _, id := range helpers {
			if a := askFor(w.svc, id); a != nil {
				t.Fatalf("ask to %s still open: %+v", id, a)
			}
		}
	})

	t.Run("a_failure_wakes_at_once_and_late_answers_still_come", func(t *testing.T) {
		w := newAskWorld(t)
		lead := w.root("Lead")
		broken := w.ask(lead.ID, "Broken")
		slow := w.ask(lead.ID, "Slow")
		w.turn(broken)
		w.turn(slow)
		w.end(lead.ID, "Asked two helpers.", "completed")

		w.end(broken, "", "failed")
		waitUntilWake(t, 3*time.Second, func() bool { return len(w.prompts(lead.ID)) == 2 }, "a failure did not wake the lead")
		if wake := w.prompt(lead.ID, 1); !strings.Contains(wake, "status: failed") || !strings.Contains(wake, "Broken did not answer") || strings.Contains(wake, "Slow") {
			t.Fatalf("unexpected failure wake:\n%s", wake)
		}
		w.end(lead.ID, "Noted.", "completed")

		w.end(slow, "Slow: done at last.", "completed")
		waitUntilWake(t, 3*time.Second, func() bool { return len(w.prompts(lead.ID)) == 3 }, "the late answer never came")
		if wake := w.prompt(lead.ID, 2); !strings.Contains(wake, "Slow answered:\nSlow: done at last.") {
			t.Fatalf("unexpected late wake:\n%s", wake)
		}
	})
}

func TestAnAnswerWaitsForTheAnswerersOwnAsks(t *testing.T) {
	w := newAskWorld(t)
	lead := w.root("Lead")
	mid := w.ask(lead.ID, "Middle")
	w.end(lead.ID, "Asked the middle.", "completed")

	w.turn(mid)
	leaf := w.ask(mid, "Leaf")
	w.end(mid, "Waiting for the leaf.", "completed")
	w.stillAsleep(lead.ID, 1, "the middle answered before its own ask came back")
	if a := askFor(w.svc, mid); a == nil || a.State != askPending {
		t.Fatalf("expected the ask to the middle to stay open, got %+v", a)
	}

	w.end(leaf, "Leaf: the bug is in parse.go.", "completed")
	waitUntilWake(t, 3*time.Second, func() bool { return len(w.prompts(mid)) == 2 }, "the middle was not woken with the leaf's answer")
	if wake := w.prompt(mid, 1); !strings.Contains(wake, "Leaf answered:\nLeaf: the bug is in parse.go.") {
		t.Fatalf("unexpected wake for the middle:\n%s", wake)
	}
	w.end(mid, "Middle: parse.go drops the last token.", "completed")
	waitUntilWake(t, 3*time.Second, func() bool { return len(w.prompts(lead.ID)) == 2 }, "the lead was not woken")
	if wake := w.prompt(lead.ID, 1); !strings.Contains(wake, "Middle answered:\nMiddle: parse.go drops the last token.") || strings.Contains(wake, "Waiting for the leaf") {
		t.Fatalf("expected the middle's final answer, got:\n%s", wake)
	}
}

func TestEveryAskEndsWithAResult(t *testing.T) {
	t.Run("stop_withdraws_without_a_wake", func(t *testing.T) {
		w := newAskWorld(t)
		lead := w.root("Lead")
		helper := w.ask(lead.ID, "Helper")
		w.turn(helper)
		raw, _ := json.Marshal(map[string]any{"session_id": helper, "action": "stop"})
		if _, err := w.svc.HandleSessionSendMCP(context.Background(), lead.ID, raw); err != nil {
			t.Fatalf("session_send stop: %v", err)
		}
		w.end(lead.ID, "Stopped it.", "completed")
		w.stillAsleep(lead.ID, 1, "a withdrawn ask woke the lead")
		if a := askFor(w.svc, helper); a != nil {
			t.Fatalf("expected the withdrawn ask gone, got %+v", a)
		}
		w.svc.sched.asks.mu.Lock()
		left := w.svc.asksLocked().budgets[lead.ID].Left
		w.svc.sched.asks.mu.Unlock()
		if left != askLimit-1 {
			t.Fatalf("expected the loan back, %d asks left", left)
		}
	})

	t.Run("archiving_the_answerer_fails_the_ask", func(t *testing.T) {
		w := newAskWorld(t)
		lead := w.root("Lead")
		helper := w.ask(lead.ID, "Helper")
		w.turn(helper)
		w.end(lead.ID, "Asked.", "completed")
		if _, err := w.svc.ArchiveSession(context.Background(), helper); err != nil {
			t.Fatalf("ArchiveSession: %v", err)
		}
		waitUntilWake(t, 3*time.Second, func() bool { return len(w.prompts(lead.ID)) == 2 }, "the lead was not told")
		if wake := w.prompt(lead.ID, 1); !strings.Contains(wake, "Helper did not answer: its session was archived") {
			t.Fatalf("unexpected wake:\n%s", wake)
		}
	})

	t.Run("session_send_asks_a_session_that_is_busy", func(t *testing.T) {
		w := newAskWorld(t)
		lead := w.root("Lead")
		other := w.root("Other")
		raw, _ := json.Marshal(map[string]any{"session_id": other.ID, "prompt": "What did you find?", "wake_when_done": true})
		out, err := w.svc.HandleSessionSendMCP(context.Background(), lead.ID, raw)
		if err != nil || !strings.Contains(string(out), `"wake_when_done":true`) {
			t.Fatalf("session_send ask: %s %v", out, err)
		}
		w.end(lead.ID, "Asked the other.", "completed")
		// Its own turn ends first; the ask is read by the turn after it.
		w.end(other.ID, "Unrelated work done.", "completed")
		waitUntilWake(t, 3*time.Second, func() bool { return len(w.prompts(other.ID)) == 2 }, "the ask was never read")
		w.stillAsleep(lead.ID, 1, "woken with a turn that did not read the ask")
		w.end(other.ID, "Found: the port is taken.", "completed")
		waitUntilWake(t, 3*time.Second, func() bool { return len(w.prompts(lead.ID)) == 2 }, "the lead was not woken")
		if wake := w.prompt(lead.ID, 1); !strings.Contains(wake, "Other answered:\nFound: the port is taken.") {
			t.Fatalf("unexpected wake:\n%s", wake)
		}
	})
}

func TestHaveAnotherAgentCheck(t *testing.T) {
	w := newAskWorld(t)
	lead := w.root("Fix login")
	w.end(lead.ID, "Fixed: the token now refreshes.", "completed")
	if _, _, _, err := w.svc.store.UpdateSessionAny(lead.ID, false, func(st *agentproto.Session) bool {
		st.Issue = &agentproto.IssueBinding{IssueRef: agentproto.IssueRef{Device: "dev", ID: "i1"}}
		return true
	}); err != nil {
		t.Fatal(err)
	}

	checker, err := w.svc.CheckReply(context.Background(), lead.ID, &agentproto.ExecutionProfile{Driver: agentproto.EngineCodex, Model: "gpt-5.3-codex"})
	if err != nil {
		t.Fatalf("CheckReply: %v", err)
	}
	if checker.Issue != nil {
		t.Errorf("a chat that only checks a reply works on the task %+v", checker.Issue)
	}
	if checker.RuntimeMode != lead.RuntimeMode || checker.Lineage.SpawnedBySessionID != lead.ID {
		t.Fatalf("expected a checker in the session's mode %q spawned by it, got mode=%q lineage=%+v", lead.RuntimeMode, checker.RuntimeMode, checker.Lineage)
	}
	w.turn(checker.ID)
	if p := w.prompt(checker.ID, 0); !strings.Contains(p, fmt.Sprintf("session_read(session_id=%q)", lead.ID)) {
		t.Fatalf("checker was not told what to check:\n%s", p)
	}
	w.end(checker.ID, "Mostly holds up: no test covers expiry.", "completed")
	waitUntilWake(t, 3*time.Second, func() bool { return len(w.prompts(lead.ID)) == 2 }, "the session was not told what the check found")
	wake := w.prompt(lead.ID, 1)
	if !strings.Contains(wake, "answered:\nMostly holds up: no test covers expiry.") || !strings.Contains(wake, "The person asked for this check.") {
		t.Fatalf("unexpected check wake:\n%s", wake)
	}
}

// TestAskLimitAcrossHops: however asks spread and come back, one request
// from the person leads to at most askLimit asks, and none are lost on the
// way: what is left, lent, and used always adds up to the limit.
func TestAskLimitAcrossHops(t *testing.T) {
	answeredTotal := 0
	defer func() {
		if answeredTotal == 0 && !t.Failed() {
			t.Fatal("no ask was ever answered")
		}
	}()
	rapid.Check(t, func(rt *rapid.T) {
		dir, err := os.MkdirTemp("", "asks")
		if err != nil {
			rt.Fatal(err)
		}
		defer os.RemoveAll(dir)
		svc, err := New(Options{StateDir: dir})
		if err != nil {
			rt.Fatal(err)
		}
		defer func() { _ = svc.Close() }()

		askers := []string{"root"}
		var open []string // answerers that have not answered
		made, answered := 0, 0
		steps := rapid.IntRange(1, 90).Draw(rt, "steps")
		for i := range steps {
			if len(open) == 0 || rapid.IntRange(0, 2).Draw(rt, "op") > 0 { // 0, which rapid favors, answers
				caller := askers[len(askers)-1] // deep chains are where a leak shows
				if rapid.Bool().Draw(rt, "any caller") {
					caller = rapid.SampledFrom(askers).Draw(rt, "caller")
				}
				a, err := svc.beginAsk(agentproto.Session{ID: caller}, false)
				if err != nil {
					if !errors.Is(err, ErrNoAsksLeft) {
						rt.Fatalf("beginAsk: %v", err)
					}
					continue
				}
				made++
				answerer := fmt.Sprintf("s%d", i)
				svc.askTo(a.ID, answerer, answerer)
				svc.askSent(a.ID)
				svc.noteAskTurnStarted(answerer, TurnOriginSystem, []string{a.ID})
				askers = append(askers, answerer)
				open = append(open, answerer)
			} else {
				idx := rapid.IntRange(0, len(open)-1).Draw(rt, "answer")
				svc.noteAskSessionIdle(open[idx], "completed", "done")
				if cur := askFor(svc, open[idx]); cur == nil || cur.State != askPending {
					open = slices.Delete(open, idx, idx+1)
					answered++
				}
			}
			if made > askLimit {
				rt.Fatalf("%d asks from one request", made)
			}
			svc.sched.asks.mu.Lock()
			total := made
			for id, b := range svc.asksLocked().budgets {
				if b.Left < 0 || b.Left > askLimit {
					svc.sched.asks.mu.Unlock()
					rt.Fatalf("%s has %d asks left", id, b.Left)
				}
				total += b.Left
			}
			svc.sched.asks.mu.Unlock()
			if total != askLimit {
				rt.Fatalf("left + used = %d, want %d", total, askLimit)
			}
		}
		answeredTotal += answered
		// The person speaking starts a new request.
		svc.noteAskTurnStarted("root", TurnOriginUser, nil)
		if _, err := svc.beginAsk(agentproto.Session{ID: "root"}, false); err != nil {
			rt.Fatalf("a new request could not ask: %v", err)
		}
	})
}

func TestThePersonRenewsAMembersAsks(t *testing.T) {
	svc, err := New(Options{StateDir: t.TempDir()})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = svc.Close() }()
	member := agentproto.Session{ID: "member"}
	for range askLimit {
		if _, err := svc.beginAsk(member, false); err != nil {
			break
		}
	}
	if _, err := svc.beginAsk(member, false); !errors.Is(err, ErrNoAsksLeft) {
		t.Fatalf("expected the request's asks used up, got %v", err)
	}
	svc.RenewAsks(member.ID)
	if _, err := svc.beginAsk(member, false); err != nil {
		t.Fatalf("the person's words did not start a new request: %v", err)
	}
}
