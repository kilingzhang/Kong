package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dominicnunez/codex-sdk-go/appserver"
	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"
)

func batch1SessionEventWait(t *testing.T, ch <-chan SessionEvent, pred func(SessionEvent) bool) SessionEvent {
	t.Helper()
	deadline := time.After(3 * time.Second)
	for {
		select {
		case ev := <-ch:
			if pred(ev) {
				return ev
			}
		case <-deadline:
			t.Fatal("timed out waiting for expected SessionEvent")
			return SessionEvent{}
		}
	}
}

func TestBatch1ThreadServiceOpsAndReview(t *testing.T) {
	tmp := t.TempDir()
	repoDir := filepath.Join(tmp, "repo")
	otherDir := filepath.Join(tmp, "other-repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(otherDir, 0o755); err != nil {
		t.Fatal(err)
	}

	tr := &mockTransport{}
	client := protocol.NewClient(tr)
	proc := appserver.NewProcessFromClient(client)

	var (
		mu             sync.Mutex
		calls          []string
		reviewPayloads []map[string]any
		metadataCalls  []map[string]any
		shellCalls     []map[string]any
		guardianCalls  []map[string]any
		injectCalls    []map[string]any
	)

	m2BaseTransportHandlers(repoDir, tr, func(ctx context.Context, req protocol.Request) (protocol.Response, bool, error) {
		mu.Lock()
		calls = append(calls, req.Method)
		mu.Unlock()

		switch req.Method {
		case "thread/resume":
			b, _ := json.Marshal(map[string]any{
				"approvalPolicy":    "on-request",
				"approvalsReviewer": "user",
				"cwd":               repoDir,
				"model":             "gpt-5.4",
				"modelProvider":     "openai",
				"sandbox":           map[string]any{"type": "workspaceWrite"},
				"thread":            m2ThreadWire("thr-m2", repoDir, []any{}),
			})
			return protocol.Response{ID: req.ID, Result: b}, true, nil
		case "thread/fork":
			b, _ := json.Marshal(map[string]any{
				"approvalPolicy":    "on-request",
				"approvalsReviewer": "user",
				"cwd":               repoDir,
				"model":             "gpt-5.4",
				"modelProvider":     "openai",
				"sandbox":           map[string]any{"type": "workspaceWrite"},
				"thread":            m2ThreadWire("thr-forked-1", repoDir, []any{}),
			})
			return protocol.Response{ID: req.ID, Result: b}, true, nil

		case "thread/rollback":
			b, _ := json.Marshal(map[string]any{
				"thread": m2ThreadWire("thr-m2", repoDir, []any{}),
			})
			return protocol.Response{ID: req.ID, Result: b}, true, nil

		case "thread/revert":
			b, _ := json.Marshal(map[string]any{
				"thread": m2ThreadWire("thr-m2", repoDir, []any{}),
			})
			return protocol.Response{ID: req.ID, Result: b}, true, nil

		case "thread/read":
			var p struct {
				ThreadID string `json:"threadId"`
			}
			_ = json.Unmarshal(req.Params, &p)
			if p.ThreadID == "thr-paginated" {
				pgThr := m2ThreadWire("thr-paginated", repoDir, []any{})
				pgThr["historyMode"] = "paginated"
				b, _ := json.Marshal(map[string]any{
					"thread":               pgThr,
					"turnsBackwardsCursor": "cur-t-1",
				})
				return protocol.Response{ID: req.ID, Result: b}, true, nil
			}
			return protocol.Response{}, false, nil

		case "thread/turns/list":
			b, _ := json.Marshal(map[string]any{
				"data": []any{
					map[string]any{
						"id":         "turn-page-1",
						"status":     "completed",
						"itemsView":  "summary",
						"durationMs": 140,
						"items":      []any{},
					},
				},
			})
			return protocol.Response{ID: req.ID, Result: b}, true, nil

		case "thread/items/list":
			b, _ := json.Marshal(map[string]any{
				"data": []any{
					map[string]any{
						"turnId": "turn-page-1",
						"item": map[string]any{
							"type": "userMessage",
							"id":   "pg-u-1",
							"content": []any{
								map[string]any{"type": "text", "text": "paginated question"},
							},
						},
					},
					map[string]any{
						"turnId": "turn-page-1",
						"item": map[string]any{
							"type": "agentMessage",
							"id":   "pg-a-1",
							"text": "paginated answer",
						},
					},
				},
			})
			return protocol.Response{ID: req.ID, Result: b}, true, nil

		case "thread/list":
			var p struct {
				Archived *bool `json:"archived"`
			}
			_ = json.Unmarshal(req.Params, &p)
			if p.Archived != nil && *p.Archived {
				archThr := m2ThreadWire("thr-ext-arch", repoDir, []any{})
				archThr["name"] = "Archived External"
				b, _ := json.Marshal(map[string]any{"data": []any{archThr}})
				return protocol.Response{ID: req.ID, Result: b}, true, nil
			}
			extMatch := m2ThreadWire("thr-ext-active", repoDir, []any{})
			extMatch["name"] = "Synced Active"
			extOther := m2ThreadWire("thr-ext-other", otherDir, []any{})
			extOther["name"] = "Unrelated Repo Thread"
			b, _ := json.Marshal(map[string]any{"data": []any{extMatch, extOther}})
			return protocol.Response{ID: req.ID, Result: b}, true, nil

		case "thread/loaded/list":
			b, _ := json.Marshal(map[string]any{"data": []string{"thr-m2", "thr-forked-1"}})
			return protocol.Response{ID: req.ID, Result: b}, true, nil

		case "thread/goal/clear":
			b, _ := json.Marshal(map[string]any{"cleared": true})
			return protocol.Response{ID: req.ID, Result: b}, true, nil

		case "thread/goal/set", "thread/goal/get":
			budget := int64(50000)
			b, _ := json.Marshal(map[string]any{
				"goal": map[string]any{
					"createdAt":       1700000100,
					"objective":       "Ship Batch 1",
					"status":          "active",
					"threadId":        "thr-m2",
					"timeUsedSeconds": 12,
					"tokenBudget":     budget,
					"tokensUsed":      1200,
					"updatedAt":       1700000200,
				},
			})
			return protocol.Response{ID: req.ID, Result: b}, true, nil

		case "thread/attachment/add":
			b, _ := json.Marshal(map[string]any{
				"attachment": map[string]any{
					"attachmentType": "note",
					"createdAt":      1700000300,
					"id":             "att-1",
					"identityKey":    "k-1",
					"payload":        map[string]any{"body": "check"},
				},
				"outcome": "created",
			})
			return protocol.Response{ID: req.ID, Result: b}, true, nil

		case "thread/attachment/list":
			b, _ := json.Marshal(map[string]any{
				"data": []any{
					map[string]any{
						"attachmentType": "note",
						"createdAt":      1700000300,
						"id":             "att-1",
						"identityKey":    "k-1",
						"payload":        map[string]any{"body": "check"},
					},
				},
			})
			return protocol.Response{ID: req.ID, Result: b}, true, nil

		case "thread/attachmentOwner/list":
			b, _ := json.Marshal(map[string]any{
				"data": []any{
					map[string]any{"archived": false, "threadId": "thr-m2"},
				},
			})
			return protocol.Response{ID: req.ID, Result: b}, true, nil

		case "thread/metadata/update":
			var raw map[string]any
			_ = json.Unmarshal(req.Params, &raw)
			mu.Lock()
			metadataCalls = append(metadataCalls, raw)
			mu.Unlock()
			b, _ := json.Marshal(map[string]any{"thread": m2ThreadWire("thr-m2", repoDir, []any{})})
			return protocol.Response{ID: req.ID, Result: b}, true, nil

		case "thread/shellCommand":
			var raw map[string]any
			_ = json.Unmarshal(req.Params, &raw)
			mu.Lock()
			shellCalls = append(shellCalls, raw)
			mu.Unlock()
			return protocol.Response{ID: req.ID, Result: json.RawMessage(`{}`)}, true, nil

		case "thread/approveGuardianDeniedAction":
			var raw map[string]any
			_ = json.Unmarshal(req.Params, &raw)
			mu.Lock()
			guardianCalls = append(guardianCalls, raw)
			mu.Unlock()
			return protocol.Response{ID: req.ID, Result: json.RawMessage(`{}`)}, true, nil

		case "thread/inject_items":
			var raw map[string]any
			_ = json.Unmarshal(req.Params, &raw)
			mu.Lock()
			injectCalls = append(injectCalls, raw)
			mu.Unlock()
			return protocol.Response{ID: req.ID, Result: json.RawMessage(`{}`)}, true, nil

		case "thread/unsubscribe":
			b, _ := json.Marshal(map[string]any{"status": "unsubscribed"})
			return protocol.Response{ID: req.ID, Result: b}, true, nil

		case "review/start":
			var raw map[string]any
			_ = json.Unmarshal(req.Params, &raw)
			mu.Lock()
			reviewPayloads = append(reviewPayloads, raw)
			mu.Unlock()
			b, _ := json.Marshal(map[string]any{
				"reviewThreadId": "thr-m2",
				"turn":           map[string]any{"id": "turn-rev-1", "status": "inProgress", "items": []any{}},
			})
			return protocol.Response{ID: req.ID, Result: b}, true, nil
		}
		return protocol.Response{}, false, nil
	})

	evCh := make(chan SessionEvent, 64)
	svc, err := New(Options{
		StateDir: filepath.Join(tmp, "state"),
		OnSessionEvent: func(ev SessionEvent) {
			evCh <- ev
		},
		ProcessFactory: func(context.Context) (*appserver.Process, string, error) {
			return proc, "/opt/homebrew/bin/codex", nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	proj, _, err := svc.AddProject("Batch1", repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSession(proj.ID, "Primary", "gpt-5.4", "medium")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.StartTurn(context.Background(), sess.ID, "hello", "gpt-5.4", "medium"); err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()

	// 1. ForkSession + Title + ForkedFromID
	forked, snap, err := svc.ForkSession(ctx, ForkSessionOptions{
		SessionID:  sess.ID,
		LastTurnID: "turn-1",
		Title:      "Fork Branch",
	})
	if err != nil {
		t.Fatalf("ForkSession: %v", err)
	}
	if forked.Lineage.ForkedFromID != sess.ID || forked.ActiveNativeThreadID() != "thr-forked-1" || forked.Title != "Fork Branch" {
		t.Fatalf("unexpected forked session: %+v", forked)
	}
	if !slices.ContainsFunc(snap.Sessions, func(s Session) bool { return s.ID == forked.ID }) {
		t.Fatalf("expected forked session in IndexSnapshot")
	}

	// 2. Rollback & Revert
	if _, err := svc.RollbackSession(ctx, sess.ID, 1); err != nil {
		t.Fatalf("RollbackSession: %v", err)
	}
	if _, err := svc.RevertSession(ctx, sess.ID, "turn-1"); err != nil {
		t.Fatalf("RevertSession: %v", err)
	}

	// 3. Paginated HydrateSession fallback (thread.turns empty + turnsBackwardsCursor)
	pgSess, _, err := svc.CreateSession(proj.ID, "Paginated", "gpt-5.4", "medium")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := svc.store.UpdateSessionAny(pgSess.ID, false, func(s *Session) bool {
		s.SetActiveNativeThreadID("thr-paginated")
		return true
	}); err != nil {
		t.Fatal(err)
	}
	pgHyd, err := svc.HydrateSession(ctx, pgSess.ID)
	if err != nil {
		t.Fatalf("paginated HydrateSession: %v", err)
	}
	if len(pgHyd.Turns) != 1 || len(pgHyd.Turns[0].Items) != 2 || pgHyd.Turns[0].Items[1].Text != "paginated answer" {
		t.Fatalf("unexpected paginated hydrate turns: %+v", pgHyd.Turns)
	}

	// 4. Archive -> Unarchive -> Delete
	archSnap, err := svc.ArchiveSession(ctx, forked.ID)
	if err != nil {
		t.Fatalf("ArchiveSession: %v", err)
	}
	if !slices.ContainsFunc(archSnap.ArchivedSessions, func(s Session) bool { return s.ID == forked.ID }) {
		t.Fatalf("expected archived session in ArchivedSessions")
	}
	if _, unarchSnap, err := svc.UnarchiveSession(ctx, forked.ID); err != nil ||
		!slices.ContainsFunc(unarchSnap.Sessions, func(s Session) bool { return s.ID == forked.ID }) {
		t.Fatalf("UnarchiveSession failed: %v", err)
	}
	if delSnap, err := svc.DeleteSession(ctx, forked.ID); err != nil ||
		slices.ContainsFunc(delSnap.Sessions, func(s Session) bool { return s.ID == forked.ID }) {
		t.Fatalf("DeleteSession failed: %v", err)
	}

	// 5. Thread readState notification -> MarkSessionRead
	tr.emitNotify(ctx, "thread/readState/changed", map[string]any{
		"threadId": "thr-m2",
		"readState": map[string]any{
			"revision":    "r2",
			"firstUnread": map[string]any{"type": "turn", "turnId": "turn-m2-1"},
		},
	})
	deadline := time.Now().Add(2 * time.Second)
	for {
		cur, _, ok := svc.store.FindSession(sess.ID)
		if ok && cur.HasUnread {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for HasUnread on session")
		}
		time.Sleep(10 * time.Millisecond)
	}
	marked, _, err := svc.MarkSessionRead(sess.ID)
	if err != nil || marked.HasUnread {
		t.Fatalf("MarkSessionRead failed: %+v err=%v", marked, err)
	}
	// Re-broadcasting the same already-acknowledged firstUnread turn must not resurrect HasUnread.
	tr.emitNotify(ctx, "thread/readState/changed", map[string]any{
		"threadId": "thr-m2",
		"readState": map[string]any{
			"revision":    "r2-rebroadcast",
			"firstUnread": map[string]any{"type": "turn", "turnId": "turn-m2-1"},
		},
	})
	time.Sleep(30 * time.Millisecond)
	if cur, _, ok := svc.store.FindSession(sess.ID); !ok || cur.HasUnread {
		t.Fatalf("expected re-broadcast of acknowledged unread turn to stay read, got %+v", cur)
	}

	// 6. SyncExternalThreads & ListLoadedThreads & ListThreadTurns/Items
	imported, syncSnap, err := svc.SyncExternalThreads(ctx, proj.ID, true)
	if err != nil {
		t.Fatalf("SyncExternalThreads: %v", err)
	}
	if imported != 2 {
		t.Fatalf("expected 2 matching threads imported (ignoring unrelated cwd), got %d", imported)
	}
	if !slices.ContainsFunc(syncSnap.Sessions, func(s Session) bool { return s.ActiveNativeThreadID() == "thr-ext-active" }) ||
		!slices.ContainsFunc(syncSnap.ArchivedSessions, func(s Session) bool { return s.ActiveNativeThreadID() == "thr-ext-arch" }) {
		t.Fatalf("expected active and archived imported sessions in snapshot: %+v", syncSnap)
	}
	loaded, err := svc.ListLoadedThreads(ctx, "", 50)
	if err != nil || len(loaded.Data) != 2 {
		t.Fatalf("ListLoadedThreads failed: %+v err=%v", loaded, err)
	}
	if _, err := svc.ListThreads(ctx, protocol.ThreadListParams{Cwd: &repoDir}); err != nil {
		t.Fatalf("ListThreads: %v", err)
	}
	if _, err := svc.ListThreadsJSON(ctx, protocol.ThreadListParamsJSON{}); err != nil {
		t.Fatalf("ListThreadsJSON: %v", err)
	}
	if turns, err := svc.ListThreadTurns(ctx, sess.ID, "", 20, false); err != nil || len(turns.Data) != 1 {
		t.Fatalf("ListThreadTurns: %+v err=%v", turns, err)
	}
	if items, err := svc.ListThreadItems(ctx, sess.ID, "", "", 20); err != nil || len(items.Data) != 2 {
		t.Fatalf("ListThreadItems: %+v err=%v", items, err)
	}

	// 7. Thread Goal Set / Get / Clear
	budget := int64(50000)
	goal, err := svc.SetThreadGoal(ctx, ThreadGoalSetOptions{
		SessionID:   sess.ID,
		Objective:   "Ship Batch 1",
		TokenBudget: &budget,
	})
	if err != nil || goal == nil || goal.Objective != "Ship Batch 1" || goal.MaxTokens != 50000 {
		t.Fatalf("SetThreadGoal failed: %+v err=%v", goal, err)
	}
	gotGoal, err := svc.GetThreadGoal(ctx, sess.ID)
	if err != nil || gotGoal == nil || gotGoal.Objective != "Ship Batch 1" {
		t.Fatalf("GetThreadGoal failed: %+v err=%v", gotGoal, err)
	}
	if err := svc.ClearThreadGoal(ctx, sess.ID); err != nil {
		t.Fatalf("ClearThreadGoal: %v", err)
	}
	if cleared, _, _ := svc.store.FindSession(sess.ID); cleared.Schedulers.Goal != nil {
		t.Fatalf("expected local goal cleared, got %+v", cleared.Schedulers.Goal)
	}

	// 8. Attachments Add / List / Owners / Remove
	att, outcome, err := svc.AddThreadAttachment(ctx, sess.ID, "note", "k-1", json.RawMessage(`{"body":"check"}`))
	if err != nil || att.ID != "att-1" || outcome == "" {
		t.Fatalf("AddThreadAttachment failed: %+v outcome=%q err=%v", att, outcome, err)
	}
	if atts, _, err := svc.ListThreadAttachments(ctx, sess.ID, "", 20); err != nil || len(atts) != 1 {
		t.Fatalf("ListThreadAttachments failed: %+v err=%v", atts, err)
	}
	if owners, _, err := svc.ListThreadAttachmentOwners(ctx, "note", "k-1", "", 20, nil); err != nil || len(owners) != 1 {
		t.Fatalf("ListThreadAttachmentOwners failed: %+v err=%v", owners, err)
	}
	if err := svc.RemoveThreadAttachment(ctx, sess.ID, "note", "k-1"); err != nil {
		t.Fatalf("RemoveThreadAttachment failed: %v", err)
	}

	// 9. MetadataUpdate, ShellCommand, ApproveGuardianDeniedAction, InjectItems, Unsubscribe
	br := "feat/batch1"
	if err := svc.UpdateThreadMetadata(ctx, ThreadMetadataPatch{SessionID: sess.ID, Branch: &br}); err != nil {
		t.Fatalf("UpdateThreadMetadata: %v", err)
	}
	if err := svc.RunThreadShellCommand(ctx, sess.ID, "go version", nil); err != nil {
		t.Fatalf("RunThreadShellCommand: %v", err)
	}
	if err := svc.ApproveGuardianAction(ctx, sess.ID, json.RawMessage(`{"id":"act-1"}`)); err != nil {
		t.Fatalf("ApproveGuardianAction: %v", err)
	}
	if err := svc.InjectThreadItems(ctx, sess.ID, []json.RawMessage{
		json.RawMessage(`{"type":"enteredReviewMode","id":"inj-1","review":"injected"}`),
	}); err != nil {
		t.Fatalf("InjectThreadItems: %v", err)
	}
	unsubStatus, err := svc.UnsubscribeSessionThread(ctx, sess.ID)
	if err != nil || unsubStatus != "unsubscribed" {
		t.Fatalf("UnsubscribeSessionThread: status=%q err=%v", unsubStatus, err)
	}

	// 10. Review.Start across all 4 target kinds with inline delivery
	targets := []ReviewStartOptions{
		{SessionID: sess.ID, TargetKind: "uncommittedChanges"},
		{SessionID: sess.ID, TargetKind: "baseBranch", Branch: "main"},
		{SessionID: sess.ID, TargetKind: "commit", CommitSHA: "deadbeef", CommitTitle: "fix"},
		{SessionID: sess.ID, TargetKind: "custom", Instructions: "Check security invariants"},
	}
	for _, opts := range targets {
		if _, tid, err := svc.StartReview(ctx, opts); err != nil || tid != "turn-rev-1" {
			t.Fatalf("StartReview(%s): tid=%q err=%v", opts.TargetKind, tid, err)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if len(reviewPayloads) != 4 {
		t.Fatalf("expected 4 review/start calls, got %d", len(reviewPayloads))
	}
	for i, rp := range reviewPayloads {
		if rp["delivery"] != "inline" {
			t.Fatalf("review[%d] delivery=%v, want inline", i, rp["delivery"])
		}
		tgt, _ := rp["target"].(map[string]any)
		if tgt["type"] != targets[i].TargetKind {
			t.Fatalf("review[%d] target type=%v, want %s", i, tgt["type"], targets[i].TargetKind)
		}
	}
	if len(metadataCalls) != 1 || len(shellCalls) != 1 || len(guardianCalls) != 1 || len(injectCalls) != 1 {
		t.Fatalf("missing expected auxiliary calls: meta=%d shell=%d guard=%d inj=%d",
			len(metadataCalls), len(shellCalls), len(guardianCalls), len(injectCalls))
	}
}

func TestBatch1ThreadItemsNotificationsAndApprovals(t *testing.T) {
	tmp := t.TempDir()
	repoDir := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}

	tr := &mockTransport{}
	client := protocol.NewClient(tr)
	proc := appserver.NewProcessFromClient(client)

	hydratedItems := []any{
		map[string]any{"type": "enteredReviewMode", "id": "rev-en-1", "review": "Checking uncommitted diffs"},
		map[string]any{
			"type":          "imageGeneration",
			"id":            "img-gen-1",
			"status":        "completed",
			"fileId":        "file-gen-1",
			"result":        "generated",
			"savedPath":     filepath.Join(repoDir, "gen.png"),
			"revisedPrompt": "Warm clay geometric icon",
		},
		map[string]any{
			"type":   "imageGeneration",
			"id":     "img-gen-fail",
			"fileId": "file-gen-fail",
			"status": "failed",
			"failure": map[string]any{
				"type":    "usageLimitExceeded",
				"limitId": "img-daily",
			},
		},
		map[string]any{
			"type": "hookPrompt",
			"id":   "hk-1",
			"fragments": []any{
				map[string]any{"hookRunId": "run-7", "text": "Pre-commit hook hint"},
			},
		},
		map[string]any{"type": "sleep", "id": "slp-1", "durationMs": 2500},
		map[string]any{
			"type":      "functionCallOutput",
			"id":        "fco-1",
			"name":      "lookupDocs",
			"namespace": "docs",
			"output":    "matched 3 pages",
		},
		map[string]any{"type": "exitedReviewMode", "id": "rev-ex-1", "review": "2 findings noted"},
		map[string]any{"type": "futureWidgetAlpha", "id": "unk-alpha", "payload": 1},
		map[string]any{"type": "futureWidgetBeta", "id": "unk-beta", "payload": 2},
	}

	m2BaseTransportHandlers(repoDir, tr, func(ctx context.Context, req protocol.Request) (protocol.Response, bool, error) {
		if req.Method == "thread/read" {
			b, _ := json.Marshal(map[string]any{
				"thread": m2ThreadWire("thr-m2", repoDir, []any{
					map[string]any{
						"id":         "turn-hyd-1",
						"status":     "completed",
						"durationMs": 500,
						"items":      hydratedItems,
					},
				}),
			})
			return protocol.Response{ID: req.ID, Result: b}, true, nil
		}
		return protocol.Response{}, false, nil
	})

	evCh := make(chan SessionEvent, 128)
	svc, err := New(Options{
		StateDir: filepath.Join(tmp, "state"),
		OnSessionEvent: func(ev SessionEvent) {
			evCh <- ev
		},
		ProcessFactory: func(context.Context) (*appserver.Process, string, error) {
			return proc, "/opt/homebrew/bin/codex", nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	proj, _, err := svc.AddProject("Batch1-Items", repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSession(proj.ID, "Items & Approvals", "gpt-5.4", "medium")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.StartTurn(context.Background(), sess.ID, "go", "gpt-5.4", "medium"); err != nil {
		t.Fatal(err)
	}

	// 1. Hydrate all 6+1 new ThreadItem types
	hyd, err := svc.HydrateSession(context.Background(), sess.ID)
	if err != nil {
		t.Fatalf("HydrateSession: %v", err)
	}
	if len(hyd.Turns) != 1 || len(hyd.Turns[0].Items) != 9 {
		t.Fatalf("expected 9 converted Batch 1 items, got %+v", hyd.Turns)
	}
	gotKinds := make([]string, 0, 9)
	gotIDs := make([]string, 0, 9)
	for _, it := range hyd.Turns[0].Items {
		gotKinds = append(gotKinds, it.Kind)
		gotIDs = append(gotIDs, it.ID)
	}
	wantKinds := []string{"review_entered", "image_gen", "image_gen", "hook_prompt", "sleep", "tool_output", "review_exited", "unknown_item", "unknown_item"}
	if !slices.Equal(gotKinds, wantKinds) {
		t.Fatalf("kinds=%v, want %v", gotKinds, wantKinds)
	}
	if hyd.Turns[0].Items[7].ID != "unk-alpha" || hyd.Turns[0].Items[8].ID != "unk-beta" {
		t.Fatalf("unknown item IDs collision: %q %q", gotIDs[7], gotIDs[8])
	}
	if len(hyd.Turns[0].Items[1].Media) != 1 || hyd.Turns[0].Items[2].Status != "failed" || !strings.Contains(hyd.Turns[0].Items[2].Output, "img-daily") {
		t.Fatalf("image_gen conversion mismatch: ok=%+v fail=%+v", hyd.Turns[0].Items[1], hyd.Turns[0].Items[2])
	}

	// 2. Programmatic DynamicToolCall handler + AuthTokensRefresh + AttestationGenerate
	svc.RegisterDynamicTool("calc", func(_ context.Context, p protocol.DynamicToolCallParams) (protocol.DynamicToolCallResponse, error) {
		return protocol.DynamicToolCallResponse{
			Success: true,
			ContentItems: []protocol.DynamicToolCallOutputContentItemWrapper{
				{Value: &protocol.InputTextDynamicToolCallOutputContentItem{Text: "42"}},
			},
		}, nil
	})
	resp, err := tr.sendServerRequest(context.Background(), "dyn-prog-1", "item/tool/call", map[string]any{
		"callId":    "c-prog",
		"threadId":  "thr-m2",
		"turnId":    "turn-m2-1",
		"tool":      "calc",
		"arguments": map[string]any{"expr": "6*7"},
	})
	if err != nil {
		t.Fatalf("programmatic dynamicToolCall failed: %v", err)
	}
	if !strings.Contains(string(resp.Result), `"success":true`) || !strings.Contains(string(resp.Result), "42") {
		t.Fatalf("unexpected programmatic dynamicToolCall result: %s", string(resp.Result))
	}

	// Interactive DynamicToolCall -> Accept with text, and another -> Decline ensuring non-null contentItems: []
	var wg sync.WaitGroup
	wg.Add(1)
	var interactiveResp protocol.Response
	go func() {
		defer wg.Done()
		interactiveResp, _ = tr.sendServerRequest(context.Background(), "dyn-ui-1", "item/tool/call", map[string]any{
			"callId":    "c-ui-1",
			"threadId":  "thr-m2",
			"turnId":    "turn-m2-1",
			"tool":      "userConfirmDeploy",
			"namespace": "ops",
			"arguments": map[string]any{"env": "staging"},
		})
	}()
	req1 := waitForPendingReq(t, svc, sess.ID)
	if req1.Kind != PendingRequestDynamicToolCall || req1.ToolName != "userConfirmDeploy" || req1.ToolNamespace != "ops" {
		t.Fatalf("unexpected PendingRequestDynamicToolCall: %+v", req1)
	}
	if err := svc.RespondRequest(context.Background(), sess.ID, req1.ID, RequestDecision{
		Action:  "accept",
		Answers: map[string][]string{"output": {"approved token"}},
	}); err != nil {
		t.Fatalf("RespondRequest accept dynamic tool: %v", err)
	}
	wg.Wait()
	if !strings.Contains(string(interactiveResp.Result), `"success":true`) || !strings.Contains(string(interactiveResp.Result), "approved token") {
		t.Fatalf("unexpected interactive dynamic tool accept response: %s", string(interactiveResp.Result))
	}

	wg.Add(1)
	var declineResp protocol.Response
	go func() {
		defer wg.Done()
		declineResp, _ = tr.sendServerRequest(context.Background(), "dyn-ui-2", "item/tool/call", map[string]any{
			"callId":    "c-ui-2",
			"threadId":  "thr-m2",
			"turnId":    "turn-m2-1",
			"tool":      "dangerTool",
			"arguments": map[string]any{},
		})
	}()
	req2 := waitForPendingReq(t, svc, sess.ID)
	if err := svc.RespondRequest(context.Background(), sess.ID, req2.ID, RequestDecision{Action: "decline"}); err != nil {
		t.Fatalf("RespondRequest decline dynamic tool: %v", err)
	}
	wg.Wait()
	if !strings.Contains(string(declineResp.Result), `"contentItems":[]`) || !strings.Contains(string(declineResp.Result), `"success":false`) {
		t.Fatalf("decline dynamic tool response must have non-null empty contentItems array, got: %s", string(declineResp.Result))
	}

	svc.SetAuthTokensRefreshHandler(func(context.Context, protocol.ChatgptAuthTokensRefreshParams) (protocol.ChatgptAuthTokensRefreshResponse, error) {
		return protocol.ChatgptAuthTokensRefreshResponse{AccessToken: "fresh-tok", ChatgptAccountID: "acc-1"}, nil
	})
	authResp, err := tr.sendServerRequest(context.Background(), "auth-1", "account/chatgptAuthTokens/refresh", map[string]any{"reason": "unauthorized"})
	if err != nil || !strings.Contains(string(authResp.Result), "fresh-tok") {
		t.Fatalf("AuthTokensRefresh failed: resp=%s err=%v", string(authResp.Result), err)
	}

	svc.SetAttestationHandler(func(context.Context) (string, error) {
		return "attest-xyz", nil
	})
	attResp, err := tr.sendServerRequest(context.Background(), "att-1", "attestation/generate", map[string]any{"nonce": "n1"})
	if err != nil || !strings.Contains(string(attResp.Result), "attest-xyz") {
		t.Fatalf("AttestationGenerate failed: resp=%s err=%v", string(attResp.Result), err)
	}

	// Verify handler error propagation works cleanly too.
	svc.SetAttestationHandler(func(context.Context) (string, error) {
		return "", errors.New("tpm unavailable")
	})
	errResp, err := tr.sendServerRequest(context.Background(), "att-2", "attestation/generate", map[string]any{"nonce": "n2"})
	if err == nil && errResp.Error == nil {
		t.Fatalf("expected error from failing attestation handler, got %+v", errResp)
	}

	// 3. Batch 1 Notifications -> SessionEvents & Hydrate extras
	ctx := context.Background()
	tr.emitNotify(ctx, "turn/diff/updated", map[string]any{
		"threadId": "thr-m2",
		"turnId":   "turn-m2-1",
		"diff":     "--- a/x.go\n+++ b/x.go\n@@ -1 +1 @@\n-old\n+new\n",
	})
	batch1SessionEventWait(t, evCh, func(e SessionEvent) bool {
		return e.Type == "turn_diff_updated" && strings.Contains(e.Text, "+new")
	})

	tr.emitNotify(ctx, "warning", map[string]any{
		"threadId": "thr-m2",
		"message":  "approaching quota",
	})
	batch1SessionEventWait(t, evCh, func(e SessionEvent) bool {
		return e.Type == "warning" && e.Text == "approaching quota"
	})

	tr.emitNotify(ctx, "guardianWarning", map[string]any{
		"threadId": "thr-m2",
		"message":  "unsafe path warning",
	})
	batch1SessionEventWait(t, evCh, func(e SessionEvent) bool {
		return e.Type == "guardian_warning" && e.Text == "unsafe path warning"
	})

	rationale := "Denied rm -rf by guardian"
	targetItem := "cmd-denied-1"
	tr.emitNotify(ctx, "item/autoApprovalReview/completed", map[string]any{
		"action":         map[string]any{"cmd": "rm -rf"},
		"completedAtMs":  1700000500,
		"decisionSource": "agent",
		"review": map[string]any{
			"status":    "denied",
			"rationale": rationale,
		},
		"reviewId":     "rev-g-1",
		"startedAtMs":  1700000400,
		"targetItemId": targetItem,
		"threadId":     "thr-m2",
		"turnId":       "turn-m2-1",
	})
	batch1SessionEventWait(t, evCh, func(e SessionEvent) bool {
		return e.Type == "guardian_warning" && e.Text == rationale
	})

	tr.emitNotify(ctx, "model/rerouted", map[string]any{
		"fromModel": "gpt-5.4",
		"toModel":   "gpt-5.4-safe",
		"reason":    "highRiskCyberActivity",
		"threadId":  "thr-m2",
		"turnId":    "turn-m2-1",
	})
	batch1SessionEventWait(t, evCh, func(e SessionEvent) bool {
		return e.Type == "model_rerouted" && strings.Contains(e.Text, "gpt-5.4-safe")
	})

	tr.emitNotify(ctx, "thread/goal/updated", map[string]any{
		"threadId": "thr-m2",
		"goal": map[string]any{
			"createdAt":       1,
			"objective":       "Updated Objective",
			"status":          "active",
			"threadId":        "thr-m2",
			"timeUsedSeconds": 3,
			"tokensUsed":      50,
			"updatedAt":       2,
		},
	})
	batch1SessionEventWait(t, evCh, func(e SessionEvent) bool {
		return e.Type == "thread_goal_updated" && e.Goal != nil && e.Goal.Objective == "Updated Objective"
	})

	hydAfter, err := svc.HydrateSession(ctx, sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	if hydAfter.TurnDiff == "" || hydAfter.Goal == nil || hydAfter.Goal.Objective != "Updated Objective" ||
		len(hydAfter.Warnings) != 3 || hydAfter.ModelReroute == "" {
		t.Fatalf("hydrate missing Batch 1 runtime metadata: diff=%q goal=%+v warns=%v reroute=%q",
			hydAfter.TurnDiff, hydAfter.Goal, hydAfter.Warnings, hydAfter.ModelReroute)
	}

	tr.emitNotify(ctx, "thread/goal/cleared", map[string]any{"threadId": "thr-m2"})
	batch1SessionEventWait(t, evCh, func(e SessionEvent) bool { return e.Type == "thread_goal_cleared" })
}

func TestCodexGoalNotificationsIgnoredWhenCrossEngineSchedulerActive(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	repoDir := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}

	tr := &mockTransport{}
	client := protocol.NewClient(tr)
	proc := appserver.NewProcessFromClient(client)
	m2BaseTransportHandlers(repoDir, tr, nil)

	evCh := make(chan SessionEvent, 64)
	svc, err := New(Options{
		StateDir: filepath.Join(tmp, "state"),
		OnSessionEvent: func(ev SessionEvent) {
			evCh <- ev
		},
		ProcessFactory: func(context.Context) (*appserver.Process, string, error) {
			return proc, "/opt/homebrew/bin/codex", nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	svc.RegisterSlashCommandHandler(func(context.Context, string, string, bool) (SlashCommandResult, error) {
		return SlashCommandResult{}, nil
	})

	proj, _, err := svc.AddProject("GoalIgnore", repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSession(proj.ID, "Goal Guard", "gpt-5.4", "medium")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.StartTurn(ctx, sess.ID, "go", "gpt-5.4", "medium"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.store.UpdateSession(sess.ID, func(st *Session) {
		st.Schedulers.Goal = &GoalState{
			Status:    "active",
			Objective: "Archive entire site",
			CreatedAt: 100,
			UpdatedAt: 100,
		}
	}); err != nil {
		t.Fatal(err)
	}

	tr.emitNotify(ctx, "thread/goal/cleared", map[string]any{"threadId": "thr-m2"})
	tr.emitNotify(ctx, "thread/goal/updated", map[string]any{
		"threadId": "thr-m2",
		"goal": map[string]any{
			"createdAt": 1,
			"objective": "Stale Codex Goal",
			"status":    "paused",
			"threadId":  "thr-m2",
			"updatedAt": 2,
		},
	})

	// Flush notification goroutine via an unrelated notification that is still forwarded.
	tr.emitNotify(ctx, "turn/diff/updated", map[string]any{
		"diff":     "diff --git a/x b/x",
		"threadId": "thr-m2",
		"turnId":   "turn-check",
	})
	batch1SessionEventWait(t, evCh, func(e SessionEvent) bool {
		if e.Type == "thread_goal_cleared" || e.Type == "thread_goal_updated" {
			t.Fatalf("unexpected Codex native goal event while cross-engine scheduler is active: %+v", e)
		}
		return e.Type == "turn_diff_updated"
	})

	gotSess, _, ok := svc.store.FindSession(sess.ID)
	if !ok {
		t.Fatal("session missing")
	}
	if gotSess.Schedulers.Goal == nil || gotSess.Schedulers.Goal.Objective != "Archive entire site" || gotSess.Schedulers.Goal.Status != "active" {
		t.Fatalf("cross-engine goal state was overwritten by Codex notification: %+v", gotSess.Schedulers.Goal)
	}
	gotGoal, err := svc.GetThreadGoal(ctx, sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	if gotGoal == nil || gotGoal.Objective != "Archive entire site" {
		t.Fatalf("GetThreadGoal did not return Kong scheduler goal: %+v", gotGoal)
	}
}

func TestBatch1RollbackUsesThreadRevertOnModernCodex0169(t *testing.T) {
	tmp := t.TempDir()
	repoDir := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}

	tr := &mockTransport{}
	client := protocol.NewClient(tr)
	proc := appserver.NewProcessFromClient(client)

	var (
		mu            sync.Mutex
		legacyMode    bool
		descTurns     = []string{"turn-3", "turn-2", "turn-1"}
		rollbackCalls int
		revertCalls   []protocol.ThreadRevertParams
	)
	makeTurnWire := func(id string) map[string]any {
		return map[string]any{
			"id":         id,
			"status":     "completed",
			"durationMs": 50,
			"items": []any{
				map[string]any{"type": "agentMessage", "id": "item-" + id, "text": "reply-" + id},
			},
		}
	}

	m2BaseTransportHandlers(repoDir, tr, func(ctx context.Context, req protocol.Request) (protocol.Response, bool, error) {
		switch req.Method {
		case "thread/resume":
			var in struct {
				ThreadID string `json:"threadId"`
			}
			_ = json.Unmarshal(req.Params, &in)
			if in.ThreadID == "" {
				in.ThreadID = "thr-m2"
			}
			b, _ := json.Marshal(map[string]any{
				"approvalPolicy":    "on-request",
				"approvalsReviewer": "user",
				"cwd":               repoDir,
				"model":             "gpt-5.4",
				"modelProvider":     "openai",
				"sandbox":           map[string]any{"type": "workspaceWrite"},
				"thread":            m2ThreadWire(in.ThreadID, repoDir, []any{}),
			})
			return protocol.Response{ID: req.ID, Result: b}, true, nil

		case "thread/rollback":
			var in struct {
				ThreadID string `json:"threadId"`
			}
			_ = json.Unmarshal(req.Params, &in)
			mu.Lock()
			rollbackCalls++
			legacy := legacyMode
			mu.Unlock()
			if !legacy {
				return protocol.Response{
					ID:    req.ID,
					Error: &protocol.Error{Code: -32600, Message: "Invalid request: unknown variant `thread/rollback`"},
				}, true, nil
			}
			b, _ := json.Marshal(map[string]any{
				"thread": m2ThreadWire(in.ThreadID, repoDir, []any{}),
			})
			return protocol.Response{ID: req.ID, Result: b}, true, nil

		case "thread/turns/list":
			var in struct {
				ThreadID string `json:"threadId"`
			}
			_ = json.Unmarshal(req.Params, &in)
			mu.Lock()
			legacy := legacyMode
			turnsCopy := append([]string(nil), descTurns...)
			mu.Unlock()
			if legacy {
				return protocol.Response{
					ID:    req.ID,
					Error: &protocol.Error{Code: -32601, Message: "Method not found"},
				}, true, nil
			}
			data := make([]any, 0, len(turnsCopy))
			if in.ThreadID != "thr-zero" {
				for _, tid := range turnsCopy {
					data = append(data, makeTurnWire(tid))
				}
			}
			b, _ := json.Marshal(map[string]any{"data": data})
			return protocol.Response{ID: req.ID, Result: b}, true, nil

		case "thread/revert":
			var in protocol.ThreadRevertParams
			_ = json.Unmarshal(req.Params, &in)
			mu.Lock()
			legacy := legacyMode
			if !legacy {
				revertCalls = append(revertCalls, in)
				idx := slices.Index(descTurns, in.BeforeTurnID)
				if idx >= 0 {
					descTurns = descTurns[idx+1:]
				}
			}
			mu.Unlock()
			if legacy {
				return protocol.Response{
					ID:    req.ID,
					Error: &protocol.Error{Code: -32601, Message: "Method not found"},
				}, true, nil
			}
			b, _ := json.Marshal(map[string]any{
				"thread": m2ThreadWire(in.ThreadID, repoDir, []any{}),
			})
			return protocol.Response{ID: req.ID, Result: b}, true, nil

		case "thread/read":
			var in struct {
				ThreadID string `json:"threadId"`
			}
			_ = json.Unmarshal(req.Params, &in)
			if in.ThreadID == "thr-zero" {
				b, _ := json.Marshal(map[string]any{"thread": m2ThreadWire("thr-zero", repoDir, []any{})})
				return protocol.Response{ID: req.ID, Result: b}, true, nil
			}
			mu.Lock()
			turnsCopy := append([]string(nil), descTurns...)
			mu.Unlock()
			asc := make([]any, 0, len(turnsCopy))
			for i := len(turnsCopy) - 1; i >= 0; i-- {
				asc = append(asc, makeTurnWire(turnsCopy[i]))
			}
			b, _ := json.Marshal(map[string]any{"thread": m2ThreadWire(in.ThreadID, repoDir, asc)})
			return protocol.Response{ID: req.ID, Result: b}, true, nil
		}
		return protocol.Response{}, false, nil
	})

	svc, err := New(Options{
		StateDir: filepath.Join(tmp, "state"),
		ProcessFactory: func(context.Context) (*appserver.Process, string, error) {
			return proc, "/opt/homebrew/bin/codex", nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	ctx := context.Background()
	proj, _, err := svc.AddProject("Batch1", repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSession(proj.ID, "ModernRevert", "gpt-5.4", "medium")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.StartTurn(ctx, sess.ID, "hello", "gpt-5.4", "medium"); err != nil {
		t.Fatal(err)
	}

	// 1. numTurns=1 on [turn-3, turn-2, turn-1] -> thread/revert beforeTurnId=turn-3 (no thread/rollback).
	hyd1, err := svc.RollbackSession(ctx, sess.ID, 1)
	if err != nil {
		t.Fatalf("RollbackSession(1): %v", err)
	}
	mu.Lock()
	if rollbackCalls != 0 || len(revertCalls) != 1 || revertCalls[0].BeforeTurnID != "turn-3" {
		mu.Unlock()
		t.Fatalf("expected 1 thread/revert(beforeTurnId=turn-3) and 0 rollbacks, got rev=%+v rb=%d", revertCalls, rollbackCalls)
	}
	descTurns = []string{"turn-3", "turn-2", "turn-1"}
	mu.Unlock()
	if len(hyd1.Turns) != 2 || hyd1.Turns[0].TurnID != "turn-1" || hyd1.Turns[1].TurnID != "turn-2" {
		t.Fatalf("expected retained turns [turn-1 turn-2], got %+v", hyd1.Turns)
	}

	// 2. numTurns=2 on [turn-3, turn-2, turn-1] -> thread/revert beforeTurnId=turn-2.
	hyd2, err := svc.RollbackSession(ctx, sess.ID, 2)
	if err != nil {
		t.Fatalf("RollbackSession(2): %v", err)
	}
	mu.Lock()
	if rollbackCalls != 0 || len(revertCalls) != 2 || revertCalls[1].BeforeTurnID != "turn-2" {
		mu.Unlock()
		t.Fatalf("expected 2nd thread/revert(beforeTurnId=turn-2) and 0 rollbacks, got rev=%+v rb=%d", revertCalls, rollbackCalls)
	}
	mu.Unlock()
	if len(hyd2.Turns) != 1 || hyd2.Turns[0].TurnID != "turn-1" {
		t.Fatalf("expected retained turn [turn-1], got %+v", hyd2.Turns)
	}

	// 3. Zero-turn thread returns cleanly without calling thread/rollback or thread/revert.
	zeroSess, _, err := svc.CreateSession(proj.ID, "ZeroTurns", "gpt-5.4", "medium")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := svc.store.UpdateSessionAny(zeroSess.ID, false, func(s *Session) bool {
		s.SetActiveNativeThreadID("thr-zero")
		return true
	}); err != nil {
		t.Fatal(err)
	}
	zeroHyd, err := svc.RollbackSession(ctx, zeroSess.ID, 1)
	if err != nil {
		t.Fatalf("zero-turn RollbackSession: %v", err)
	}
	mu.Lock()
	if rollbackCalls != 0 || len(revertCalls) != 2 {
		mu.Unlock()
		t.Fatalf("expected zero-turn rollback not to invoke RPC rewind, got rev=%+v rb=%d", revertCalls, rollbackCalls)
	}
	mu.Unlock()
	if len(zeroHyd.Turns) != 0 {
		t.Fatalf("expected zero-turn hydrate empty, got %+v", zeroHyd.Turns)
	}

	// 4. Modern v2 propagates thread/revert errors directly (never falls back to removed thread/rollback).
	revertErrRes, err := svc.RevertSession(ctx, sess.ID, "turn-missing")
	_ = revertErrRes
	mu.Lock()
	// Reset to fail revert on modern v2 by toggling legacyMode (which makes thread/turns/list & thread/revert return -32601).
	legacyMode = true
	descTurns = []string{"turn-3", "turn-2", "turn-1"}
	mu.Unlock()
	if _, err := svc.RollbackSession(ctx, sess.ID, 1); err == nil {
		t.Fatalf("expected v2 RollbackSession to propagate turns/list/revert error without calling thread/rollback")
	}
	mu.Lock()
	if rollbackCalls != 0 {
		mu.Unlock()
		t.Fatalf("expected v2 server never to call thread/rollback, got %d", rollbackCalls)
	}
	mu.Unlock()

	// 5. Explicitly legacy server (< 0.115.0) dispatches RollbackSession and RevertSession directly to thread/rollback.
	trLegacy := &mockTransport{}
	clientLegacy := protocol.NewClient(trLegacy)
	procLegacy := appserver.NewProcessFromClient(clientLegacy)
	var (
		legacyMu       sync.Mutex
		legacyCalls    []string
		legacyNumTurns []uint32
	)
	m2BaseTransportHandlers(repoDir, trLegacy, func(ctx context.Context, req protocol.Request) (protocol.Response, bool, error) {
		legacyMu.Lock()
		legacyCalls = append(legacyCalls, req.Method)
		legacyMu.Unlock()
		switch req.Method {
		case "thread/rollback":
			var p protocol.ThreadRollbackParams
			_ = json.Unmarshal(req.Params, &p)
			legacyMu.Lock()
			legacyNumTurns = append(legacyNumTurns, p.NumTurns)
			legacyMu.Unlock()
			b, _ := json.Marshal(map[string]any{"thread": m2ThreadWire("thr-m2", repoDir, []any{})})
			return protocol.Response{ID: req.ID, Result: b}, true, nil
		case "thread/read":
			b, _ := json.Marshal(map[string]any{
				"thread": m2ThreadWire("thr-m2", repoDir, []any{
					makeTurnWire("turn-1"),
					makeTurnWire("turn-2"),
					makeTurnWire("turn-3"),
				}),
			})
			return protocol.Response{ID: req.ID, Result: b}, true, nil
		case "thread/turns/list", "thread/revert":
			return protocol.Response{
				ID:    req.ID,
				Error: &protocol.Error{Code: -32601, Message: "Method not found"},
			}, true, nil
		}
		return protocol.Response{}, false, nil
	})
	legacySvc, err := New(Options{
		StateDir:      filepath.Join(tmp, "state-legacy"),
		ServerVersion: "0.110.0",
		ProcessFactory: func(context.Context) (*appserver.Process, string, error) {
			return procLegacy, "/opt/homebrew/bin/codex", nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer legacySvc.Close()
	if legacySvc.ProtocolProfile().Mode != ProtocolModeLegacy || legacySvc.ProtocolProfile().UseThreadRevert {
		t.Fatalf("expected legacy protocol profile for 0.110.0, got %+v", legacySvc.ProtocolProfile())
	}
	lProj, _, err := legacySvc.AddProject("LegacyBatch1", repoDir)
	if err != nil {
		t.Fatal(err)
	}
	lSess, _, err := legacySvc.CreateSession(lProj.ID, "Legacy", "gpt-5.4", "medium")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := legacySvc.StartTurn(ctx, lSess.ID, "hello", "gpt-5.4", "medium"); err != nil {
		t.Fatal(err)
	}
	if _, err := legacySvc.RollbackSession(ctx, lSess.ID, 1); err != nil {
		t.Fatalf("legacy RollbackSession: %v", err)
	}
	if _, err := legacySvc.RevertSession(ctx, lSess.ID, "turn-2"); err != nil {
		t.Fatalf("legacy RevertSession: %v", err)
	}
	legacyMu.Lock()
	gotCalls := append([]string(nil), legacyCalls...)
	gotNumTurns := append([]uint32(nil), legacyNumTurns...)
	legacyMu.Unlock()
	if slices.Contains(gotCalls, "thread/turns/list") || slices.Contains(gotCalls, "thread/revert") {
		t.Fatalf("expected legacy profile not to invoke v2 turns/list or revert, got %v", gotCalls)
	}
	if len(gotNumTurns) != 2 || gotNumTurns[0] != 1 || gotNumTurns[1] != 2 {
		t.Fatalf("expected legacy thread/rollback numTurns [1 2], got %v", gotNumTurns)
	}
}
