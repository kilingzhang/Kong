//go:build !ios && !android

package agentsvc

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"kong/internal/agentproto"
)

func newClientTurnTestService(t *testing.T) (*Service, *crossEngineSteerMockDriver, agentproto.Session) {
	t.Helper()
	svc, err := New(Options{StateDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })

	driver := &crossEngineSteerMockDriver{name: agentproto.DriverClaude}
	svc.RegisterDriver(driver)
	project, _, err := svc.AddProject("Weak network", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: project.ID,
		Title:     "Weak network",
		Engine:    agentproto.EngineClaude,
		Model:     "claude-opus-4-6",
	})
	if err != nil {
		t.Fatal(err)
	}
	return svc, driver, sess
}

func clientTurnStartedPrompts(driver *crossEngineSteerMockDriver) []string {
	driver.mu.Lock()
	defer driver.mu.Unlock()
	return append([]string(nil), driver.startedPrompts...)
}

func TestClientMessageIDReplayAndBusyQueue(t *testing.T) {
	svc, driver, sess := newClientTurnTestService(t)
	ctx := context.Background()
	const firstClientID = "cmid-weak-network-first"

	first, err := svc.StartTurnWithClientMessageID(ctx, sess.ID, "Keep working", agentproto.TurnOptions{
		ClientMessageID: firstClientID,
		Translation:     agentproto.TranslationSkip,
	})
	if err != nil {
		t.Fatalf("first start: %v", err)
	}
	if first.TurnID == "" || !first.Dispatched || first.Replayed {
		t.Fatalf("first start did not dispatch as a new turn: %+v", first)
	}

	replay, err := svc.StartTurnWithClientMessageID(ctx, sess.ID, "Keep working", agentproto.TurnOptions{
		ClientMessageID: firstClientID,
		Translation:     agentproto.TranslationSkip,
	})
	if err != nil {
		t.Fatalf("replay: %v", err)
	}
	if replay.TurnID != first.TurnID || !replay.Dispatched || !replay.Replayed {
		t.Fatalf("replay = %+v, want replayed turn %q", replay, first.TurnID)
	}
	if prompts := clientTurnStartedPrompts(driver); len(prompts) != 1 {
		t.Fatalf("provider starts = %v, want one turn", prompts)
	}

	const followUpClientID = "cmid-weak-network-follow-up"
	busy, err := svc.StartTurnWithClientMessageID(ctx, sess.ID, "Follow up", agentproto.TurnOptions{
		ClientMessageID: followUpClientID,
		Translation:     agentproto.TranslationSkip,
	})
	if err != nil {
		t.Fatalf("busy enqueue: %v", err)
	}
	if busy.TurnID != "" || busy.Queued == nil || busy.Dispatched || busy.Replayed {
		t.Fatalf("busy start = %+v, want newly queued turn", busy)
	}
	queuedID := busy.Queued.ID

	busyReplay, err := svc.StartTurnWithClientMessageID(ctx, sess.ID, "Follow up", agentproto.TurnOptions{
		ClientMessageID: followUpClientID,
		Translation:     agentproto.TranslationSkip,
	})
	if err != nil {
		t.Fatalf("queued replay: %v", err)
	}
	if busyReplay.Queued == nil || busyReplay.Queued.ID != queuedID || !busyReplay.Replayed {
		t.Fatalf("queued replay = %+v, want replayed queue id %q", busyReplay, queuedID)
	}
	if queued := svc.QueuedTurns(sess.ID); len(queued) != 1 || queued[0].ClientMessageID != followUpClientID {
		t.Fatalf("queued turns = %+v, want one turn with client id %q", queued, followUpClientID)
	}
	if prompts := clientTurnStartedPrompts(driver); len(prompts) != 1 {
		t.Fatalf("provider starts = %v after retries, want one turn", prompts)
	}
}

// TestClientMessageIDConcurrentEnqueueSingleEntry covers the retry that slips
// between a leader's replay-record store and its flight removal. Every round
// sends one key from several goroutines at a busy session and must end with
// exactly one queue entry.
func TestClientMessageIDConcurrentEnqueueSingleEntry(t *testing.T) {
	svc, _, sess := newClientTurnTestService(t)
	ctx := context.Background()
	if _, err := svc.UpdateSession(sess.ID, func(st *agentproto.Session) {
		st.Status = "running"
	}); err != nil {
		t.Fatal(err)
	}

	rounds := 400
	if testing.Short() {
		rounds = 60
	}
	const retries = 8
	for round := 0; round < rounds; round++ {
		clientID := fmt.Sprintf("cmid-concurrent-enqueue-%d", round)
		errs := make([]error, retries)
		var wg sync.WaitGroup
		for i := 0; i < retries; i++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				_, errs[i] = svc.EnqueueTurnWithClientMessageID(ctx, agentproto.StartTurnOptions{
					SessionID:       sess.ID,
					Prompt:          "Retry from weak network",
					ClientMessageID: clientID,
					SkipTranslation: true,
				})
			}(i)
		}
		wg.Wait()
		for i, err := range errs {
			if err != nil {
				t.Fatalf("round %d retry %d: %v", round, i, err)
			}
		}
		queued := svc.QueuedTurns(sess.ID)
		matching := 0
		for _, qt := range queued {
			if qt.ClientMessageID == clientID {
				matching++
			}
		}
		if matching != 1 {
			t.Fatalf("round %d: %d queue entries for one client message id, want 1 (queue %+v)", round, matching, queued)
		}
		for _, qt := range queued {
			if qt.ClientMessageID == clientID {
				if _, _, _, err := svc.RemoveQueuedTurn(sess.ID, qt.ID); err != nil {
					t.Fatalf("round %d: remove: %v", round, err)
				}
			}
		}
	}
}

// TestSteerQueuedTurnUpgradesClientMessageReplay covers a queued message that
// the user steers into the running turn: the message is delivered, so its
// client_message_id must resolve to that turn and a retry must replay it
// instead of queueing a duplicate.
func TestSteerQueuedTurnUpgradesClientMessageReplay(t *testing.T) {
	svc, driver, sess := newClientTurnTestService(t)
	ctx := context.Background()
	const clientID = "cmid-steer-queued"

	_, liveTurn, err := svc.StartTurnWithOptions(ctx, sess.ID, "Long running work", agentproto.TurnOptions{Translation: agentproto.TranslationSkip})
	if err != nil {
		t.Fatalf("start live turn: %v", err)
	}
	if liveTurn == "" {
		t.Fatal("live turn id is empty")
	}
	driver.mu.Lock()
	driver.steerHook = func(_ context.Context, req ProviderTurnRequest) (string, bool, error) {
		return req.TurnIDHint, true, nil
	}
	driver.mu.Unlock()

	queued, err := svc.EnqueueTurnWithClientMessageID(ctx, agentproto.StartTurnOptions{
		SessionID:       sess.ID,
		Prompt:          "Steer me into the turn",
		ClientMessageID: clientID,
		SkipTranslation: true,
	})
	if err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	if queued.Queued == nil || queued.TurnID != "" {
		t.Fatalf("enqueue = %+v, want queued", queued)
	}
	if res, ok := svc.ExistingClientTurn(sess.ID, clientID); !ok || res.Queued == nil || res.Queued.ID != queued.Queued.ID {
		t.Fatalf("replay before steer = %+v ok=%v, want queue id %q", res, ok, queued.Queued.ID)
	}

	steered, err := svc.SteerQueuedTurn(ctx, sess.ID, queued.Queued.ID)
	if err != nil {
		t.Fatalf("steer queued turn: %v", err)
	}
	if !steered.Steered || steered.TurnID != liveTurn {
		t.Fatalf("steer result = %+v, want steered into %q", steered, liveTurn)
	}
	if got := svc.QueuedTurns(sess.ID); len(got) != 0 {
		t.Fatalf("queue after steer = %+v, want empty", got)
	}

	res, ok := svc.ExistingClientTurn(sess.ID, clientID)
	if !ok || res.TurnID != liveTurn || res.Queued != nil {
		t.Fatalf("replay after steer = %+v ok=%v, want turn %q", res, ok, liveTurn)
	}

	retry, err := svc.EnqueueTurnWithClientMessageID(ctx, agentproto.StartTurnOptions{
		SessionID:       sess.ID,
		Prompt:          "Steer me into the turn",
		ClientMessageID: clientID,
		SkipTranslation: true,
	})
	if err != nil {
		t.Fatalf("retry after steer: %v", err)
	}
	if retry.TurnID != liveTurn || retry.Queued != nil {
		t.Fatalf("retry after steer = %+v, want replay of %q", retry, liveTurn)
	}
	if got := svc.QueuedTurns(sess.ID); len(got) != 0 {
		t.Fatalf("retry after steer queued a duplicate: %+v", got)
	}
}

func TestClientMessageIDCoalescesConcurrentRetries(t *testing.T) {
	svc, driver, sess := newClientTurnTestService(t)
	ctx := context.Background()
	const clientID = "cmid-concurrent-retry"

	entered := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	driver.mu.Lock()
	driver.onStartHook = func() {
		once.Do(func() { close(entered) })
		<-release
	}
	driver.mu.Unlock()

	type result struct {
		res agentproto.EnqueueTurnResult
		err error
	}
	results := make(chan result, 2)
	start := func() {
		res, err := svc.StartTurnWithClientMessageID(ctx, sess.ID, "Retry from weak network", agentproto.TurnOptions{
			ClientMessageID: clientID,
			Translation:     agentproto.TranslationSkip,
		})
		results <- result{res: res, err: err}
	}

	go start()
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("provider start did not begin")
	}
	go start()
	time.Sleep(20 * time.Millisecond)
	close(release)

	var first agentproto.EnqueueTurnResult
	replays := 0
	for i := 0; i < 2; i++ {
		select {
		case got := <-results:
			if got.err != nil {
				t.Fatalf("concurrent retry: %v", got.err)
			}
			if got.res.Replayed {
				replays++
			}
			if i == 0 {
				first = got.res
				continue
			}
			if got.res.TurnID != first.TurnID {
				t.Fatalf("concurrent retry turn = %q, want %q", got.res.TurnID, first.TurnID)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("concurrent retry did not return")
		}
	}
	if first.TurnID == "" {
		t.Fatal("concurrent retry did not return a turn")
	}
	if replays != 1 {
		t.Fatalf("replayed answers = %d, want only the waiting retry marked replayed", replays)
	}
	if prompts := clientTurnStartedPrompts(driver); len(prompts) != 1 {
		t.Fatalf("provider starts = %v, want one turn", prompts)
	}
}

func TestQueuedReplayDoesNotDowngradeStartedTurn(t *testing.T) {
	svc, _, sess := newClientTurnTestService(t)
	const clientID = "cmid-queue-then-start"
	key := clientTurnKey(sess.ID, clientID)

	svc.turnRT.runtimeMu.Lock()
	svc.rememberClientTurnStartLocked(sess.ID, clientID, "turn-started")
	svc.turnRT.runtimeMu.Unlock()

	svc.storeClientTurnResult(key, agentproto.EnqueueTurnResult{
		Session: sess,
		Queued:  &agentproto.QueuedTurn{ID: "qturn-stale", Prompt: "Stale queue replay"},
	})

	res, ok := svc.ExistingClientTurn(sess.ID, clientID)
	if !ok {
		t.Fatal("started turn record was lost")
	}
	if res.TurnID != "turn-started" || res.Queued != nil {
		t.Fatalf("replay = %+v, want started turn without a queued fallback", res)
	}
}

func TestActiveTurnErrorPreservesLiveTurn(t *testing.T) {
	svc, driver, sess := newClientTurnTestService(t)
	ctx := context.Background()

	liveSess, liveTurn, err := svc.StartTurnWithOptions(ctx, sess.ID, "Long running work", agentproto.TurnOptions{Translation: agentproto.TranslationSkip})
	if err != nil {
		t.Fatalf("start live turn: %v", err)
	}
	if liveTurn == "" || svc.activeTurn(liveSess.ID) != liveTurn {
		t.Fatalf("live turn = %q, active = %q", liveTurn, svc.activeTurn(liveSess.ID))
	}

	driver.mu.Lock()
	driver.startErr = errors.New("claude session already has an active turn")
	driver.mu.Unlock()

	_, _, err = svc.StartTurnWithOptions(ctx, liveSess.ID, "Retry from iOS", agentproto.TurnOptions{Translation: agentproto.TranslationSkip})
	if !IsTurnInProgressError(err) {
		t.Fatalf("start error = %v, want active-turn error", err)
	}
	if got := svc.activeTurn(liveSess.ID); got != liveTurn {
		t.Fatalf("active turn after rejected start = %q, want %q", got, liveTurn)
	}
	stored, _, ok := svc.store.FindSession(liveSess.ID)
	if !ok {
		t.Fatal("session disappeared")
	}
	if stored.Status != "running" || stored.TurnStartPending || stored.LastError != "" {
		t.Fatalf("session after rejected start = status %q pending %v error %q", stored.Status, stored.TurnStartPending, stored.LastError)
	}

	queued, err := svc.StartTurnWithClientMessageID(ctx, liveSess.ID, "Queue this retry", agentproto.TurnOptions{
		ClientMessageID: "cmid-after-active-turn-error",
		Translation:     agentproto.TranslationSkip,
	})
	if err != nil {
		t.Fatalf("retry after active-turn error: %v", err)
	}
	if queued.Queued == nil || queued.TurnID != "" {
		t.Fatalf("retry after active-turn error = %+v, want queued", queued)
	}
	if got := svc.activeTurn(liveSess.ID); got != liveTurn {
		t.Fatalf("active turn after queueing retry = %q, want %q", got, liveTurn)
	}

	enqueuedDirect, err := svc.EnqueueTurn(ctx, agentproto.StartTurnOptions{
		SessionID:       liveSess.ID,
		Prompt:          "Direct EnqueueTurn when provider busy",
		SkipTranslation: true,
	})
	if err != nil {
		t.Fatalf("EnqueueTurn after active-turn error: %v", err)
	}
	if enqueuedDirect.Queued == nil || enqueuedDirect.TurnID != "" {
		t.Fatalf("EnqueueTurn after active-turn error = %+v, want queued", enqueuedDirect)
	}
}

func TestIsTurnInProgressError(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		want bool
	}{
		{name: "sentinel", err: ErrTurnInProgress, want: true},
		{name: "wrapped sentinel", err: fmt.Errorf("remote start: %w", ErrTurnInProgress), want: true},
		{name: "claude active turn", err: errors.New("claude session already has an active turn"), want: true},
		{name: "session turn active", err: errors.New("session turn already active"), want: true},
		{name: "turn in progress", err: errors.New("turn is already in progress"), want: true},
		{name: "pi already processing", err: errors.New("Agent is already processing. Specify streamingBehavior ('steer' or 'followUp') to queue the message."), want: true},
		{name: "unrelated", err: errors.New("provider process exited"), want: false},
		{name: "nil", err: nil, want: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := IsTurnInProgressError(tc.err); got != tc.want {
				t.Fatalf("IsTurnInProgressError(%v) = %v, want %v", tc.err, got, tc.want)
			}
		})
	}
}

// TestClientMessageIDStampsTheTurnItStarted covers the identity a client uses
// to show one copy of a message whose send reply was lost: the opening user
// item of the turn carries the starting client message id; steered items and
// other turns do not.
func TestClientMessageIDStampsTheTurnItStarted(t *testing.T) {
	svc, _, sess := newClientTurnTestService(t)
	ctx := context.Background()
	const clientID = "cmid-stamped-turn"

	res, err := svc.StartTurnWithClientMessageID(ctx, sess.ID, "Keep working", agentproto.TurnOptions{
		ClientMessageID: clientID,
		Translation:     agentproto.TranslationSkip,
	})
	if err != nil || res.TurnID == "" {
		t.Fatalf("start = %+v, %v", res, err)
	}
	if got := svc.ClientMessageIDForTurn(sess.ID, res.TurnID); got != clientID {
		t.Fatalf("ClientMessageIDForTurn = %q, want %q", got, clientID)
	}

	opening := agentproto.TurnItem{Kind: "user", ID: res.TurnID + "-user", Text: "Keep working"}
	svc.DecorateTurnItemAttribution(sess.ID, res.TurnID, &opening)
	if opening.ClientMessageID != clientID {
		t.Fatalf("opening item client id = %q, want %q", opening.ClientMessageID, clientID)
	}
	steer := agentproto.TurnItem{Kind: "user", ID: "steer-1", Text: "Also check tests", Phase: "steer"}
	svc.DecorateTurnItemAttribution(sess.ID, res.TurnID, &steer)
	if steer.ClientMessageID != "" {
		t.Fatalf("steered item client id = %q, want none", steer.ClientMessageID)
	}
	other := agentproto.TurnItem{Kind: "user", ID: "turn-other-user", Text: "Unrelated"}
	svc.DecorateTurnItemAttribution(sess.ID, "turn-other", &other)
	if other.ClientMessageID != "" {
		t.Fatalf("other turn's item client id = %q, want none", other.ClientMessageID)
	}

	hydrated := agentproto.HydrateResult{
		Session: agentproto.Session{ID: sess.ID},
		Turns: []agentproto.HydrateTurn{{TurnID: res.TurnID, Items: []agentproto.TurnItem{
			{Kind: "user", ID: res.TurnID + "-user", Text: "Keep working"},
			{Kind: "user", ID: "steer-1", Text: "Also check tests", Phase: "steer"},
		}}},
	}
	svc.DecorateHydrateResultAttribution(&hydrated)
	if items := hydrated.Turns[0].Items; items[0].ClientMessageID != clientID || items[1].ClientMessageID != "" {
		t.Fatalf("hydrated client ids = %q, %q; want %q and none", items[0].ClientMessageID, items[1].ClientMessageID, clientID)
	}
}
