//go:build !ios && !android

package agentsvc

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"kong/internal/agentproto"
)

// titlingDriver is an engine that writes titles itself, as Claude and Codex do.
type titlingDriver struct {
	*fakeUnifiedDriver

	mu      sync.Mutex
	prompts []string
	answer  func(ctx context.Context, prompt string) (string, error)
}

func newTitlingDriver(name string) *titlingDriver {
	return &titlingDriver{fakeUnifiedDriver: &fakeUnifiedDriver{driverName: name}}
}

func (d *titlingDriver) GenerateSessionTitle(ctx context.Context, _ agentproto.Session, prompt string) (string, error) {
	d.mu.Lock()
	d.prompts = append(d.prompts, prompt)
	answer := d.answer
	d.mu.Unlock()
	if answer != nil {
		return answer(ctx, prompt)
	}
	return "Native title", nil
}

func (d *titlingDriver) titlePrompts() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]string(nil), d.prompts...)
}

// firstWords is an answer long enough to count as the agent's first words.
var firstWords = "I will look at how the login page sends people back. " + strings.Repeat("The redirect runs twice. ", 6)

type runningTurnEnv struct {
	*auxTestEnv
	drv  *titlingDriver
	sess agentproto.Session
}

// newRunningTurn starts a turn on a session that still has its placeholder
// title. wait is how long the title waits for the agent's first words.
func newRunningTurn(t *testing.T, prompt string, wait time.Duration) *runningTurnEnv {
	t.Helper()
	env := newAuxTestEnv(t, nil)
	env.svc.turnRT.titleWait = wait
	drv := newTitlingDriver(agentproto.DriverCodex)
	env.svc.RegisterDriver(drv)
	r := &runningTurnEnv{auxTestEnv: env, drv: drv, sess: env.placeholderSession(t, agentproto.EngineCodex)}
	r.begin("turn-1", prompt)
	return r
}

func (r *runningTurnEnv) begin(turnID, prompt string) {
	r.svc.markTurnSlotActive(r.sess.ID)
	r.svc.beginTurnTracking(r.sess.ID, prompt, r.sess.EffectiveUserSelection(), false, false)
	r.svc.setTurnTrackingID(r.sess.ID, turnID)
	r.svc.recordLastTurnUserPrompt(r.sess.ID, turnID, prompt, false, r.sess)
}

func (r *runningTurnEnv) says(text string) {
	r.svc.handleDriverSessionEvent(r.sess.ID, agentproto.SessionEvent{Type: "agent_delta", TurnID: "turn-1", ItemID: "msg-1", Delta: text})
}

func (r *runningTurnEnv) ends(status, reply string) {
	r.svc.handleDriverSessionEvent(r.sess.ID, agentproto.SessionEvent{
		Type: "turn_completed", TurnID: "turn-1", Status: status,
		TurnItems: []agentproto.TurnItem{{ID: "msg-1", Kind: "assistant", Text: reply, Status: "completed"}},
	})
}

func (r *runningTurnEnv) running() bool {
	r.svc.sched.schedMu.Lock()
	defer r.svc.sched.schedMu.Unlock()
	return r.svc.sched.turnTrackBySess[r.sess.ID] != nil
}

func (r *runningTurnEnv) waitForTitle(t *testing.T, want string) {
	t.Helper()
	auxWaitFor(t, "the title "+want, func() bool {
		got := r.session(t, r.sess.ID)
		return got.Title == want && !got.TitleAuto && !got.TitlePending
	})
}

// A long turn is named from the user's message and the agent's first words,
// once, while it still works.
func TestTitleArrivesWhileTheTurnStillWorks(t *testing.T) {
	r := newRunningTurn(t, auxUserPrompt, time.Hour)
	r.says("I will look.")
	if got := r.drv.titlePrompts(); len(got) != 0 {
		t.Fatalf("a title was asked for before the first words: %q", got)
	}
	r.says(firstWords)
	r.waitForTitle(t, "Native title")
	if !r.running() {
		t.Fatal("the turn ended, so this does not show a title during a turn")
	}
	r.says(firstWords)
	r.ends("completed", auxAssistantReply)
	auxWaitFor(t, "the turn to settle", func() bool { return r.session(t, r.sess.ID).Status != "running" })

	prompts := r.drv.titlePrompts()
	if len(prompts) != 1 {
		t.Fatalf("the title was asked for %d times, want once", len(prompts))
	}
	for _, want := range []string{"USER: " + auxUserPrompt, "ASSISTANT: I will look.I will look at how the login page", sessionTitleUnclear} {
		if !strings.Contains(prompts[0], want) {
			t.Errorf("the title prompt lacks %q: %q", want, prompts[0])
		}
	}
	if !r.hasDiag("session.title_sample", "origin", "early", "status", agentproto.TitleStatusUpdated) {
		t.Fatal("the log does not say that the title was written early")
	}
}

// An agent that works in silence gets its title from the message alone.
func TestTitleDoesNotWaitForASilentAgent(t *testing.T) {
	r := newRunningTurn(t, auxUserPrompt, 10*time.Millisecond)
	r.waitForTitle(t, "Native title")
	if !r.running() {
		t.Fatal("the turn ended")
	}
	if prompts := r.drv.titlePrompts(); len(prompts) != 1 || !strings.HasSuffix(prompts[0], "USER: "+auxUserPrompt+"\n") {
		t.Fatalf("title prompts = %q", prompts)
	}
}

// The timer of a turn that has ended leaves the next turn alone.
func TestTitleTimerBelongsToItsOwnTurn(t *testing.T) {
	r := newRunningTurn(t, auxUserPrompt, time.Hour)
	first := r.svc.takeTurnTracking(r.sess.ID)
	r.begin("turn-2", "And the logout page")
	first.titleTimer.Reset(0)
	time.Sleep(50 * time.Millisecond)
	if got := r.drv.titlePrompts(); len(got) != 0 {
		t.Fatalf("an ended turn asked for a title: %q", got)
	}
}

// The placeholder of a long message is that message cut short, not an earlier
// one.
func TestLongFirstMessageIsReadOnce(t *testing.T) {
	long := "The login page sends people back to the login page after they signed in with a passkey on a second device"
	sess := agentproto.Session{Title: deriveSessionTitle(long), TitleAuto: true}
	if !strings.HasSuffix(sess.Title, "…") {
		t.Fatalf("the placeholder is not cut: %q", sess.Title)
	}
	if got := openingAndLatest(sess, long, ""); len(got) != 1 || got[0].Text != long {
		t.Fatalf("conversation = %+v, want the message once", got)
	}
}

// A message that names no subject keeps the placeholder until the turn ends.
// The early answer costs none of the session's attempts.
func TestUnclearTitleWaitsForTheEndOfTheTurn(t *testing.T) {
	r := newRunningTurn(t, "look at this", time.Hour)
	r.drv.answer = func(_ context.Context, prompt string) (string, error) {
		if strings.Contains(prompt, sessionTitleUnclear) {
			return "Unclear.", nil
		}
		return "Login redirect loop", nil
	}
	r.says(firstWords)
	auxWaitFor(t, "the unclear record", func() bool { return r.hasDiag("session.title_sample", "status", "unclear") })
	auxWaitFor(t, "the placeholder", func() bool {
		got := r.session(t, r.sess.ID)
		return got.Title == auxPlaceholder && got.TitleAuto && !got.TitlePending
	})
	if got := r.titleAttempts(r.sess.ID); got != 0 {
		t.Fatalf("the early title spent %d attempts", got)
	}
	r.ends("completed", auxAssistantReply)
	r.waitForTitle(t, "Login redirect loop")
}

// A turn can end while its early title is still being written. A title that
// then turns out unclear is made again from the whole answer.
func TestTurnEndsWhileItsEarlyTitleIsWritten(t *testing.T) {
	for _, early := range []string{"Login loop", sessionTitleUnclear} {
		t.Run(early, func(t *testing.T) {
			r := newRunningTurn(t, auxUserPrompt, time.Hour)
			release := make(chan struct{})
			r.drv.answer = func(ctx context.Context, prompt string) (string, error) {
				if !strings.Contains(prompt, sessionTitleUnclear) {
					return "Whole answer title", nil
				}
				select {
				case <-release:
					return early, nil
				case <-ctx.Done():
					return "", ctx.Err()
				}
			}
			r.says(firstWords)
			r.ends("completed", auxAssistantReply)
			auxWaitFor(t, "the end of the turn to defer to the early title", func() bool {
				r.svc.turnRT.runtimeMu.Lock()
				defer r.svc.turnRT.runtimeMu.Unlock()
				entry := r.svc.turnRT.titleSamples[r.sess.ID]
				return entry != nil && entry.retry != nil
			})
			close(release)
			want, asked := "Login loop", 1
			if early == sessionTitleUnclear {
				want, asked = "Whole answer title", 2
			}
			r.waitForTitle(t, want)
			if got := r.drv.titlePrompts(); len(got) != asked {
				t.Fatalf("the title was asked for %d times, want %d", len(got), asked)
			}
		})
	}
}

// A first turn the user stops is named as well.
func TestStoppedTurnGetsATitle(t *testing.T) {
	r := newRunningTurn(t, auxUserPrompt, time.Hour)
	r.ends("interrupted", "")
	r.waitForTitle(t, "Native title")
	if prompts := r.drv.titlePrompts(); len(prompts) != 1 || !strings.Contains(prompts[0], "USER: "+auxUserPrompt) {
		t.Fatalf("title prompts = %q", prompts)
	}
}

// A name the user types while the early title is written stays.
func TestRenameWinsOverAnEarlyTitle(t *testing.T) {
	r := newRunningTurn(t, auxUserPrompt, time.Hour)
	started := make(chan struct{})
	r.drv.answer = func(ctx context.Context, _ string) (string, error) {
		close(started)
		<-ctx.Done()
		return "Too late", nil
	}
	r.says(firstWords)
	<-started
	if _, _, err := r.svc.RenameSession(context.Background(), r.sess.ID, "My own name"); err != nil {
		t.Fatalf("RenameSession: %v", err)
	}
	auxWaitFor(t, "the superseded record", func() bool { return r.hasDiag("session.title_sample", "status", "superseded") })
	r.ends("completed", auxAssistantReply)
	auxWaitFor(t, "the turn to settle", func() bool { return r.session(t, r.sess.ID).Status != "running" })
	if got := r.session(t, r.sess.ID); got.Title != "My own name" || got.TitlePending {
		t.Fatalf("title = %q pending=%v", got.Title, got.TitlePending)
	}
	if got := r.drv.titlePrompts(); len(got) != 1 {
		t.Fatalf("the title was asked for %d times after a rename", len(got))
	}
}

// Regenerate Title works in the middle of a turn, reads what the turn holds so
// far, and says when it is done.
func TestRegenerateTitleDuringATurn(t *testing.T) {
	r := newRunningTurn(t, "Now fix the logout page", time.Hour)
	if _, _, err := r.svc.store.UpdateSession(r.sess.ID, func(st *agentproto.Session) {
		st.Title, st.TitleAuto = "Old name", false
	}); err != nil {
		t.Fatal(err)
	}
	r.says("The logout page keeps the cookie.")
	if _, _, err := r.svc.RegenerateSessionTitle(context.Background(), r.sess.ID); err != nil {
		t.Fatalf("RegenerateSessionTitle: %v", err)
	}
	r.waitForTitle(t, "Native title")
	if !r.running() {
		t.Fatal("the turn ended")
	}
	prompts := r.drv.titlePrompts()
	if len(prompts) != 1 || !strings.Contains(prompts[0], `The previous title was "Old name"`) ||
		!strings.Contains(prompts[0], "USER: Now fix the logout page\nASSISTANT: The logout page keeps the cookie.") {
		t.Fatalf("title prompts = %q", prompts)
	}
	auxWaitFor(t, "the title event", func() bool {
		events := r.titleEvents(r.sess.ID)
		return len(events) == 1 && events[0].Status == agentproto.TitleStatusUpdated
	})
}

// A generator that fails leaves a good title alone and says so.
func TestFailedRegenerationKeepsTheTitle(t *testing.T) {
	r := newRunningTurn(t, auxUserPrompt, time.Hour)
	r.drv.answer = func(context.Context, string) (string, error) { return "", errors.New("not signed in") }
	if _, _, err := r.svc.RegenerateSessionTitle(context.Background(), r.sess.ID); err != nil {
		t.Fatalf("RegenerateSessionTitle: %v", err)
	}
	auxWaitFor(t, "the failure event", func() bool {
		events := r.titleEvents(r.sess.ID)
		return len(events) == 1 && events[0].Status == agentproto.TitleStatusFailed && events[0].Error == "not signed in"
	})
	if got := r.session(t, r.sess.ID); got.Title != auxPlaceholder || got.TitlePending {
		t.Fatalf("title = %q pending=%v", got.Title, got.TitlePending)
	}
}

func TestAppendExchangeDoesNotRepeatTheRunningTurn(t *testing.T) {
	stored := []auxMessage{{Role: "USER", Text: "first"}, {Role: "ASSISTANT", Text: "done"}}
	withTurn := append(append([]auxMessage(nil), stored...), auxMessage{Role: "USER", Text: "second"})
	want := append(append([]auxMessage(nil), withTurn...), auxMessage{Role: "ASSISTANT", Text: "working"})
	for name, conv := range map[string][]auxMessage{"history without the turn": stored, "history with the turn": withTurn, "history with its answer": want} {
		got := appendExchange(append([]auxMessage(nil), conv...), "second", "working")
		if len(got) != len(want) || got[2] != want[2] || got[3] != want[3] {
			t.Errorf("%s: %+v, want %+v", name, got, want)
		}
	}
}
