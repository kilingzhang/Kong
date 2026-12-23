//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"kong/internal/agentproto"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestWorktreeHandoffPromptFormatAndParse(t *testing.T) {
	cases := []struct {
		name   string
		branch string
		path   string
		body   string
	}{
		{
			name:   "branch and path with multi-paragraph body",
			branch: "feat/unified-mcp",
			path:   "/tmp/worktrees/kong-unified",
			body:   "Step 1: build registry.\n\nStep 2: wire RPC.",
		},
		{
			name:   "branch only",
			branch: "fix/handoff",
			path:   "",
			body:   "Run tests.",
		},
		{
			name:   "no metadata with multi-paragraph body",
			branch: "",
			path:   "",
			body:   "First paragraph.\n\nSecond paragraph.",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			formatted := FormatWorktreeHandoffPrompt(tc.branch, tc.path, tc.body)
			gotBranch, gotPath, gotBody, ok := ParseWorktreeHandoffPrompt(formatted)
			if !ok {
				t.Fatalf("ParseWorktreeHandoffPrompt failed for:\n%s", formatted)
			}
			if gotBranch != tc.branch || gotPath != tc.path || gotBody != tc.body {
				t.Fatalf("got (%q, %q, %q), want (%q, %q, %q)", gotBranch, gotPath, gotBody, tc.branch, tc.path, tc.body)
			}
		})
	}

	negatives := []string{
		"开个 wt",
		"<kong_worktree_handoff>\nbranch: a\nmissing close",
		"<kong_worktree_handoff>\nunknown: x\n\nbody\n</kong_worktree_handoff>",
		"prefix <kong_worktree_handoff>\nbranch: a\n\nbody\n</kong_worktree_handoff>",
	}
	for _, raw := range negatives {
		if _, _, _, ok := ParseWorktreeHandoffPrompt(raw); ok {
			t.Fatalf("expected ParseWorktreeHandoffPrompt to reject %q", raw)
		}
	}
}

func TestWorktreeHandoffTurnItemNormalization(t *testing.T) {
	svc := newCheckoutTestService(t)
	prompt := FormatWorktreeHandoffPrompt("feat/wt-test", "/tmp/wt/test", "Continue implementing task.")

	// 1. Live event decoration normalizes user item into system notification.
	liveItem := agentproto.TurnItem{
		ID:   "turn-1-user",
		Kind: "user",
		Text: prompt,
	}
	svc.DecorateTurnItemAttribution("sess-1", "turn-1", &liveItem)
	if liveItem.Kind != agentproto.TurnItemKindNotification ||
		liveItem.Source != agentproto.TurnItemSourceWorktreeHandoff ||
		liveItem.Text != "feat/wt-test" ||
		liveItem.Cwd != "/tmp/wt/test" ||
		liveItem.Status != agentproto.SubagentStatusCompleted {
		t.Fatalf("unexpected live normalized item: %+v", liveItem)
	}

	// 2. Hydration normalization handles both plain and <user_request>-wrapped envelopes.
	hyd := agentproto.HydrateResult{
		Session: agentproto.Session{ID: "sess-1"},
		Turns: []agentproto.HydrateTurn{
			{
				TurnID: "turn-2",
				Items: []agentproto.TurnItem{
					{
						ID:   "turn-2-user",
						Kind: "user",
						Text: "<user_request>\n" + prompt + "\n</user_request>",
					},
				},
			},
		},
	}
	svc.DecorateHydrateResultAttribution(&hyd)
	gotHyd := hyd.Turns[0].Items[0]
	if gotHyd.Kind != agentproto.TurnItemKindNotification ||
		gotHyd.Source != agentproto.TurnItemSourceWorktreeHandoff ||
		gotHyd.Text != "feat/wt-test" ||
		gotHyd.Cwd != "/tmp/wt/test" {
		t.Fatalf("unexpected hydrated normalized item: %+v", gotHyd)
	}

	// 3. applyTrackedItemMeta normalizes Codex/provider items too.
	tracked := agentproto.TurnItem{ID: "codex-u1", Kind: "user", Text: prompt}
	svc.ApplyTrackedItemMeta("sess-1", "turn-3", "", &tracked)
	if tracked.Kind != agentproto.TurnItemKindNotification || tracked.Source != agentproto.TurnItemSourceWorktreeHandoff {
		t.Fatalf("expected ApplyTrackedItemMeta to normalize handoff item, got %+v", tracked)
	}

	// 4. buildCompletedProviderTurnSnapshot does not prepend a duplicate raw user bubble
	// when the live item was already normalized, and normalizes trackedUser when live item is absent.
	tr := &activeTurnTracking{prompt: prompt, startedAtMs: 1000}
	evWithLiveNotif := agentproto.SessionEvent{
		TurnID: "turn-4",
		Status: "completed",
		TurnItems: []agentproto.TurnItem{
			{
				ID:     "turn-4-user",
				Kind:   agentproto.TurnItemKindNotification,
				Source: agentproto.TurnItemSourceWorktreeHandoff,
				Text:   "feat/wt-test",
				Cwd:    "/tmp/wt/test",
				Status: agentproto.SubagentStatusCompleted,
			},
			{ID: "turn-4-a1", Kind: "assistant", Text: "Done."},
		},
	}
	snap, built := svc.buildCompletedProviderTurnSnapshot("sess-1", agentproto.Session{ID: "sess-1"}, evWithLiveNotif, tr)
	if !built || snap == nil || len(snap.Items) != 2 {
		t.Fatalf("expected 2 items without duplicate user bubble, got %+v", snap)
	}
	if snap.Items[0].Kind != agentproto.TurnItemKindNotification {
		t.Fatalf("expected first item to remain notification, got %+v", snap.Items[0])
	}

	evNoLiveUser := agentproto.SessionEvent{
		TurnID: "turn-5",
		Status: "completed",
		TurnItems: []agentproto.TurnItem{
			{ID: "turn-5-a1", Kind: "assistant", Text: "Done."},
		},
	}
	snap2, built2 := svc.buildCompletedProviderTurnSnapshot("sess-1", agentproto.Session{ID: "sess-1"}, evNoLiveUser, tr)
	if !built2 || snap2 == nil || len(snap2.Items) != 2 {
		t.Fatalf("expected 2 items, got %+v", snap2)
	}
	if snap2.Items[0].Kind != agentproto.TurnItemKindNotification || snap2.Items[0].Source != agentproto.TurnItemSourceWorktreeHandoff {
		t.Fatalf("expected synthesized primary item to be normalized as worktree handoff notification, got %+v", snap2.Items[0])
	}
}

func TestHandleWorktreeHandoffMCPContinuationDispatch(t *testing.T) {
	t.Run("no continuation prompt does not dispatch turn", func(t *testing.T) {
		root, linked := checkoutTestRepo(t)
		svc := newCheckoutTestService(t)
		sess, proj := checkoutTestSession(t, svc, root)
		svc.SetWorktrees(&checkoutTestManager{
			leases: map[string]WorktreeLease{
				"lease": {ID: "lease", ProjectID: proj.ID, Path: linked, Branch: "wt/open-only"},
			},
		})
		dispatched := make(chan string, 1)
		svc.SetWorktreeTurnDispatcher(func(_ context.Context, _ string, prompt string, _ agentproto.TurnOptions) error {
			dispatched <- prompt
			return nil
		})

		rawResp, err := svc.HandleWorktreeHandoffMCP(context.Background(), sess.ID, json.RawMessage(`{"branch":"wt/open-only"}`))
		if err != nil {
			t.Fatalf("HandleWorktreeHandoffMCP: %v", err)
		}
		var res WorktreeMCPHandoffResult
		if err := json.Unmarshal(rawResp, &res); err != nil {
			t.Fatalf("unmarshal result: %v", err)
		}
		if !res.OK || res.ContinuationScheduled {
			t.Fatalf("expected ok=true continuation_scheduled=false, got %+v", res)
		}
		if !strings.Contains(res.Message, "without editing files") {
			t.Fatalf("expected guidance against editing in previous directory, got %q", res.Message)
		}
		select {
		case p := <-dispatched:
			t.Fatalf("unexpected continuation turn dispatched: %q", p)
		case <-time.After(120 * time.Millisecond):
		}
	})

	t.Run("continuation prompt wraps envelope and sets scheduler turn flags", func(t *testing.T) {
		root, linked := checkoutTestRepo(t)
		svc := newCheckoutTestService(t)
		sess, proj := checkoutTestSession(t, svc, root)
		svc.SetWorktrees(&checkoutTestManager{
			leases: map[string]WorktreeLease{
				"lease": {ID: "lease", ProjectID: proj.ID, Path: linked, Branch: "wt/implement"},
			},
		})
		type dispatchedCall struct {
			prompt string
			opts   agentproto.TurnOptions
		}
		dispatched := make(chan dispatchedCall, 1)
		svc.SetWorktreeTurnDispatcher(func(_ context.Context, _ string, prompt string, opts agentproto.TurnOptions) error {
			dispatched <- dispatchedCall{prompt: prompt, opts: opts}
			return nil
		})

		rawResp, err := svc.HandleWorktreeHandoffMCP(
			context.Background(),
			sess.ID,
			json.RawMessage(`{"branch":"wt/implement","continuation_prompt":"Implement step 1."}`),
		)
		if err != nil {
			t.Fatalf("HandleWorktreeHandoffMCP: %v", err)
		}
		var res WorktreeMCPHandoffResult
		if err := json.Unmarshal(rawResp, &res); err != nil {
			t.Fatalf("unmarshal result: %v", err)
		}
		if !res.OK || !res.ContinuationScheduled {
			t.Fatalf("expected ok=true continuation_scheduled=true, got %+v", res)
		}

		select {
		case call := <-dispatched:
			if !call.opts.IsSchedulerTurn || call.opts.Translation != agentproto.TranslationSkip {
				t.Fatalf("expected a scheduler turn sent as written, got %+v", call.opts)
			}
			if call.opts.FallbackTitleSeed != "Implement step 1." {
				t.Fatalf("expected FallbackTitleSeed preserved, got %q", call.opts.FallbackTitleSeed)
			}
			br, wt, body, ok := ParseWorktreeHandoffPrompt(call.prompt)
			if !ok || br != "wt/implement" || wt != linked || body != "Implement step 1." {
				t.Fatalf("unexpected wrapped continuation prompt: ok=%v br=%q wt=%q body=%q raw=%q", ok, br, wt, body, call.prompt)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for continuation turn dispatch")
		}
	})

	t.Run("queues_when_active_turn_exceeds_wait_budget", func(t *testing.T) {
		origFlush := worktreeHandoffFlushDelay
		origWait := worktreeHandoffWaitBudget
		origRetry := worktreeHandoffRetryDelay
		worktreeHandoffFlushDelay = 5 * time.Millisecond
		worktreeHandoffWaitBudget = 30 * time.Millisecond
		worktreeHandoffRetryDelay = 10 * time.Millisecond
		t.Cleanup(func() {
			worktreeHandoffFlushDelay = origFlush
			worktreeHandoffWaitBudget = origWait
			worktreeHandoffRetryDelay = origRetry
		})

		root, linked := checkoutTestRepo(t)
		svc := newCheckoutTestService(t)
		sess, proj := checkoutTestSession(t, svc, root)
		svc.SetWorktrees(&checkoutTestManager{
			leases: map[string]WorktreeLease{
				"lease": {ID: "lease", ProjectID: proj.ID, Path: linked, Branch: "wt/busy-queue"},
			},
		})
		svc.SetWorktreeTurnDispatcher(func(_ context.Context, _ string, _ string, _ agentproto.TurnOptions) error {
			return errors.New("unexpected immediate dispatch while active turn still busy")
		})
		if _, _, err := svc.store.UpdateSession(sess.ID, func(st *agentproto.Session) { st.Status = "running" }); err != nil {
			t.Fatal(err)
		}
		svc.MarkTurnSlotActive(sess.ID)

		rawResp, err := svc.HandleWorktreeHandoffMCP(
			context.Background(),
			sess.ID,
			json.RawMessage(`{"branch":"wt/busy-queue","continuation_prompt":"Queue if still busy"}`),
		)
		if err != nil {
			t.Fatalf("HandleWorktreeHandoffMCP: %v", err)
		}
		var res WorktreeMCPHandoffResult
		if err := json.Unmarshal(rawResp, &res); err != nil || !res.OK || !res.ContinuationScheduled {
			t.Fatalf("unexpected result: %+v (%v)", res, err)
		}

		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			if q := svc.QueuedTurns(sess.ID); len(q) != 0 {
				t.Fatalf("expected busy handoff not to enter user QueuedTurns, got %+v", q)
			}
			if pending := svc.PendingSystemEvents(sess.ID); len(pending) == 1 {
				if pending[0].Kind != agentproto.TurnItemSourceWorktreeHandoff || !strings.Contains(pending[0].Body, "Queue if still busy") {
					t.Fatalf("unexpected pending system continuation event: %+v", pending[0])
				}
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("expected busy handoff continuation in PendingSystemEvents, got %+v", svc.PendingSystemEvents(sess.ID))
	})

	t.Run("retries_once_on_transient_dispatch_error", func(t *testing.T) {
		origFlush := worktreeHandoffFlushDelay
		origWait := worktreeHandoffWaitBudget
		origRetry := worktreeHandoffRetryDelay
		worktreeHandoffFlushDelay = 5 * time.Millisecond
		worktreeHandoffWaitBudget = 30 * time.Millisecond
		worktreeHandoffRetryDelay = 10 * time.Millisecond
		t.Cleanup(func() {
			worktreeHandoffFlushDelay = origFlush
			worktreeHandoffWaitBudget = origWait
			worktreeHandoffRetryDelay = origRetry
		})

		root, linked := checkoutTestRepo(t)
		svc := newCheckoutTestService(t)
		sess, proj := checkoutTestSession(t, svc, root)
		svc.SetWorktrees(&checkoutTestManager{
			leases: map[string]WorktreeLease{
				"lease": {ID: "lease", ProjectID: proj.ID, Path: linked, Branch: "wt/retry"},
			},
		})
		var attempts atomic.Int32
		dispatched := make(chan string, 2)
		svc.SetWorktreeTurnDispatcher(func(_ context.Context, _ string, prompt string, _ agentproto.TurnOptions) error {
			if attempts.Add(1) == 1 {
				return errors.New("transient dispatch error")
			}
			dispatched <- prompt
			return nil
		})

		if _, err := svc.HandleWorktreeHandoffMCP(
			context.Background(),
			sess.ID,
			json.RawMessage(`{"branch":"wt/retry","continuation_prompt":"Retry after transient error"}`),
		); err != nil {
			t.Fatalf("HandleWorktreeHandoffMCP: %v", err)
		}
		select {
		case p := <-dispatched:
			if !strings.Contains(p, "Retry after transient error") {
				t.Fatalf("unexpected retried prompt: %q", p)
			}
			if got := attempts.Load(); got != 2 {
				t.Fatalf("expected 2 dispatch attempts, got %d", got)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for retried continuation dispatch")
		}
	})
}
