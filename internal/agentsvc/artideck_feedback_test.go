//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"kong/internal/agentproto"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestArtideckFeedbackReceiptPersistsOnOriginalCard(t *testing.T) {
	ctx := context.Background()
	stateDir := t.TempDir()
	svc, err := New(Options{StateDir: stateDir, Version: "test"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	root := t.TempDir()
	project, _, err := svc.AddProject("Review", root)
	if err != nil {
		t.Fatal(err)
	}
	session, _, err := svc.CreateSession(project.ID, "Review", "", "")
	if err != nil {
		t.Fatal(err)
	}
	announceArtifact := func(kind, slug string) agentproto.NotifyArtifactOutput {
		t.Helper()
		out, err := svc.NotifyExtensionArtifact(ctx, agentproto.NotifyArtifactInput{
			PluginID: "artideck", SessionID: session.ID, ProjectRoot: root,
			Artifact: agentproto.ArtifactCardMeta{Kind: kind, Slug: slug},
		}, "timeline_card_only")
		if err != nil || !out.Recorded {
			t.Fatalf("notify returned %+v, %v", out, err)
		}
		return out
	}
	artifactRoot := filepath.Join(root, ".artideck", "artifacts")
	write := func(path, content string) {
		t.Helper()
		fullPath := filepath.Join(artifactRoot, path)
		if err := os.MkdirAll(filepath.Dir(fullPath), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(fullPath, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("artboard/review/.artifact-id", "mXQ2Vk123\n")
	if canonical := ResolveArtideckReviewRef(root, "artboard/mXQ2Vk123"); canonical != "artboard/review" {
		t.Fatalf("canonical reference = %q", canonical)
	}
	announce := func(kind string) agentproto.NotifyArtifactOutput { return announceArtifact(kind, "review") }
	sibling, _, err := svc.CreateSession(project.ID, "A different session", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.NotifyExtensionArtifact(ctx, agentproto.NotifyArtifactInput{
		PluginID: "artideck", SessionID: sibling.ID, ProjectRoot: root,
		Artifact: agentproto.ArtifactCardMeta{Kind: "artboard", Slug: "review"},
	}, "timeline_card_only"); err != nil {
		t.Fatal(err)
	}
	card := announceArtifact("artboard", "mXQ2Vk123")
	doc := announce("document")
	deliver := func(typ, artifact, eventBody, message string) agentproto.DeliverExtensionEventOutput {
		t.Helper()
		in := agentproto.DeliverExtensionEventInput{
			Protocol: 1, Host: "kong", Session: session.ID, Project: root, Artifact: artifact,
			Type: typ, WakeMessage: message, DeliveryMode: "notify_only",
			Event: json.RawMessage(fmt.Sprintf(`{"type":%q,"project":%q,"artifact":%q,%s}`, typ, root, artifact, eventBody)),
		}
		out, err := svc.DeliverExtensionEvent(ctx, "Artideck", in)
		if err != nil || !out.Delivered {
			t.Fatalf("deliver returned %+v, %v", out, err)
		}
		return out
	}
	deliver("ryugi-comments", "document/review", `"unread":1`, "ordinary comment")
	deliver("ryugi-answers", "document/review", `"submit":"ask-1","withdrawn":true`, "withdrawn answers")
	accepted := deliver("ryugi-choices", "artboard/review", `"submit":"review-1","round":"r1","groups":2`,
		"Artideck choices artboard/review round r1 submitted (review-1, 2 groups). Draw the next round from these choices and the threads.\nComment list artboard/review\nGroups · 2 items\n  Navigation: Sidebar\n  Density: Compact\nMore: follow-up command")
	if out := announce("artboard"); out.ItemID != card.ItemID || out.Artifact.Feedback == nil {
		t.Fatalf("re-announcing should preserve the receipt: %+v", out)
	}
	if err := svc.Close(); err != nil {
		t.Fatal(err)
	}
	svc, err = New(Options{StateDir: stateDir, Version: "test"})
	if err != nil {
		t.Fatal(err)
	}

	retry := deliver("ryugi-choices", "artboard/review", `"groups":2,"round":"r1","submit":"review-1"`, "brief regenerated on retry")
	if !retry.Deduplicated || retry.Receipt != accepted.Receipt {
		t.Fatalf("retry should use original receipt: %+v; original %+v", retry, accepted)
	}
	if svc.HasPendingExtensionInbox(session.ID) {
		t.Fatal("notify-only feedback must not appear in the wake inbox")
	}
	if records := svc.loadPersistedSchedulerEvents(sibling.ID); len(records) != 1 || records[0].Item.ArtifactCard.Feedback != nil {
		t.Fatalf("same-workspace sibling should not receive the review: %+v", records)
	}
	turns := svc.overlayPersistedSchedulerEvents(session.ID, nil)
	var cards, notices int
	for _, turn := range turns {
		for _, item := range turn.Items {
			switch item.ID {
			case card.ItemID:
				cards++
				got := item.ArtifactCard
				if got.Status != "submitted" || got.OpaqueID != "mXQ2Vk123" || got.Feedback == nil || got.Feedback.SubmissionID != "review-1" ||
					got.Feedback.EventID != accepted.Receipt || got.Feedback.Count != 2 ||
					got.Feedback.Summary != "Navigation: Sidebar\nDensity: Compact" {
					t.Fatalf("persisted artboard = %+v; receipt = %+v", got, got.Feedback)
				}
			case doc.ItemID:
				if item.ArtifactCard.Feedback != nil || item.ArtifactCard.Status != "ready" {
					t.Fatalf("a comment or a withdrawal completed the document: %+v", item.ArtifactCard)
				}
			}
			if item.ExtensionEvent != nil && item.ExtensionEvent.EventID == accepted.Receipt {
				notices++
			}
		}
	}
	if cards != 1 || notices != 1 {
		t.Fatalf("cards = %d, notices = %d", cards, notices)
	}
	write(".state/artboard/review/rounds.json", `{"rounds":[{"id":"r1","state":"submitted"},{"id":"r2","state":"open"}]}`)
	reopened := announce("artboard")
	if reopened.ItemID != card.ItemID || reopened.Artifact.Feedback != nil || reopened.Artifact.Status != "ready" {
		t.Fatalf("new artboard round should reopen the original card: %+v", reopened)
	}
	out := deliver("ryugi-choices", "artboard/review", `"submit":"review-1","round":"r1","groups":2`, "old retry")
	if !out.Deduplicated || out.Receipt != accepted.Receipt {
		t.Fatalf("old round receipt should remain deduplicated: %+v", out)
	}
	reopened = announce("artboard")
	if reopened.Artifact.Feedback != nil {
		t.Fatalf("a replay must not complete the new round: %+v", reopened.Artifact)
	}

	deliver("ryugi-answers", "document/review", `"submit":"ask-2","questions":1`, "answers submitted\nTheme → Dark")
	write(".state/document/review/asks.json", `{"latest":{"id":"ask-2","withdrawn":false}}`)
	write("document/review/comments.json", `{"threads":[{"id":"ask-2","anchor":{"submit":true,"asks":["theme"]}}]}`)
	write("document/review/doc.xml", `<doc><p><ask id="theme"/></p></doc>`)
	if out := announce("document"); out.Artifact.Feedback == nil || out.Artifact.Feedback.SubmissionID != "ask-2" {
		t.Fatalf("unchanged document questions lost their receipt: %+v", out.Artifact)
	}
	deliver("ryugi-answers", "document/review", `"submit":"too-old","withdrawn":true`, "old withdrawal")
	if out := announce("document"); out.Artifact.Feedback == nil || out.Artifact.Feedback.SubmissionID != "ask-2" {
		t.Fatalf("an old withdrawal cleared the active receipt: %+v", out.Artifact)
	}
	write("document/review/doc.xml", `<doc><p><ask id="layout-2"/></p></doc>`)
	if out := announce("document"); out.Artifact.Feedback != nil || out.Artifact.Status != "ready" {
		t.Fatalf("new document questions should reopen the review: %+v", out.Artifact)
	}
	deliver("ryugi-answers", "document/review", `"submit":"ask-3","questions":1`, "answers submitted\nLayout → Compact")
	deliver("ryugi-answers", "document/review", `"submit":"ask-3","withdrawn":true`, "matching withdrawal")
	for _, rec := range svc.loadPersistedSchedulerEvents(session.ID) {
		if rec.ID == doc.ItemID && (rec.Item.ArtifactCard.Feedback != nil || rec.Item.ArtifactCard.Status != "review_requested") {
			t.Fatalf("withdrawing the active submission should reopen the same card: %+v", rec.Item.ArtifactCard)
		}
	}
}

func TestArtideckFeedbackWakeRetriesAfterFailedWakeAndRestart(t *testing.T) {
	ctx := context.Background()
	stateDir := t.TempDir()
	svc, err := New(Options{StateDir: stateDir, Version: "test"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	root := t.TempDir()
	project, _, err := svc.AddProject("Review", root)
	if err != nil {
		t.Fatal(err)
	}
	session, _, err := svc.CreateSession(project.ID, "Review", "", "")
	if err != nil {
		t.Fatal(err)
	}
	const artifact = "document/review"
	in := agentproto.DeliverExtensionEventInput{
		Protocol: 1, Host: "kong", Session: session.ID, Project: root, Artifact: artifact,
		Type: "ryugi-answers", WakeMessage: "Artideck answers submitted.\nchoice → A",
		Event: json.RawMessage(fmt.Sprintf(`{"type":"ryugi-answers","project":%q,"artifact":%q,"submit":"one","questions":1}`, root, artifact)),
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := svc.DeliverExtensionEvent(canceled, "Artideck", in); !errors.Is(err, context.Canceled) {
		t.Fatalf("first wake error = %v", err)
	}
	if !svc.HasPendingExtensionInbox(session.ID) {
		t.Fatal("failed wake was not retained")
	}
	if err := svc.Close(); err != nil {
		t.Fatal(err)
	}
	svc, err = New(Options{StateDir: stateDir, Version: "test"})
	if err != nil {
		t.Fatal(err)
	}
	if !svc.HasPendingExtensionInbox(session.ID) {
		t.Fatal("failed wake did not survive restart")
	}
	if _, _, err := svc.store.UpdateSession(session.ID, func(s *agentproto.Session) { s.Status = "running" }); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		out, err := svc.DeliverExtensionEvent(ctx, "Artideck", in)
		if err != nil || !out.Delivered || !out.Deduplicated {
			t.Fatalf("retried wake = %+v, %v", out, err)
		}
	}
	if queued := svc.QueuedTurns(session.ID); len(queued) != 0 {
		t.Fatalf("expected user QueuedTurns empty for extension wake, got %+v", queued)
	}
	if pending := svc.PendingSystemEvents(session.ID); len(pending) != 1 || !strings.Contains(pending[0].Body, "choice → A") {
		t.Fatalf("want one pending system wake with original payload, got %+v", pending)
	}
	if records := svc.loadPersistedSchedulerEvents(session.ID); len(records) != 1 || records[0].ExtensionWake != extensionWakeRetry {
		t.Fatalf("want durable ExtensionWake retained while queued, got %+v", records)
	}

	drv := &crossEngineSteerMockDriver{name: session.EffectiveEngine()}
	svc.RegisterDriver(drv)
	if _, _, err := svc.store.UpdateSession(session.ID, func(s *agentproto.Session) { s.Status = "idle" }); err != nil {
		t.Fatal(err)
	}
	svc.drainNextQueuedTurn(session.ID)
	drv.mu.Lock()
	dispatchedCount := len(drv.startedPrompts)
	drv.mu.Unlock()
	if dispatchedCount != 1 {
		t.Fatalf("want 1 dispatched queued wake, got %d", dispatchedCount)
	}
	if records := svc.loadPersistedSchedulerEvents(session.ID); len(records) != 1 || records[0].ExtensionWake != "" {
		t.Fatalf("want ExtensionWake cleared after queued dispatch, got %+v", records)
	}
}

func TestExtensionWakeStartupReconciliationAndNonFeedbackRetention(t *testing.T) {
	origGrace := sessionWakeRestartGrace
	origRetry := extWakeReconcileRetryDelay
	sessionWakeRestartGrace = 30 * time.Millisecond
	extWakeReconcileRetryDelay = 10 * time.Millisecond
	t.Cleanup(func() {
		sessionWakeRestartGrace = origGrace
		extWakeReconcileRetryDelay = origRetry
	})

	ctx := context.Background()
	stateDir := t.TempDir()
	svc, err := New(Options{StateDir: stateDir, Version: "test"})
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	project, _, err := svc.AddProject("ExtReconcile", root)
	if err != nil {
		t.Fatal(err)
	}
	idleSess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID:   project.ID,
		Title:       "Idle Target",
		Engine:      agentproto.EngineCodex,
		Model:       "gpt-5.3-codex",
		RuntimeMode: agentproto.RuntimeModeWorkspaceWrite,
	})
	if err != nil {
		t.Fatal(err)
	}
	interruptSess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID:   project.ID,
		Title:       "Restart Interrupted Target",
		Engine:      agentproto.EngineCodex,
		Model:       "gpt-5.3-codex",
		RuntimeMode: agentproto.RuntimeModeWorkspaceWrite,
	})
	if err != nil {
		t.Fatal(err)
	}

	const artifact = "document/reconcile"
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	for _, sid := range []string{idleSess.ID, interruptSess.ID} {
		in := agentproto.DeliverExtensionEventInput{
			Protocol: 1, Host: "kong", Session: sid, Project: root, Artifact: artifact,
			Type: "ryugi-answers", WakeMessage: "Answers submitted for " + sid,
			Event: json.RawMessage(fmt.Sprintf(`{"type":"ryugi-answers","project":%q,"artifact":%q,"submit":%q,"questions":1}`, root, artifact, sid)),
		}
		if _, err := svc.DeliverExtensionEvent(canceled, "Artideck", in); !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled for %s, got %v", sid, err)
		}
	}
	if err := svc.Close(); err != nil {
		t.Fatal(err)
	}

	svc2, err := New(Options{StateDir: stateDir, Version: "test"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc2.Close() })
	drv := &crossEngineSteerMockDriver{name: agentproto.EngineCodex}
	svc2.RegisterDriver(drv)
	if _, _, err := svc2.store.UpdateSession(interruptSess.ID, func(s *agentproto.Session) {
		s.Status = "interrupted"
		s.InterruptedByRestart = true
	}); err != nil {
		t.Fatal(err)
	}

	svc2.ReconcilePendingExtensionWakes()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		drv.mu.Lock()
		n := len(drv.startedPrompts)
		drv.mu.Unlock()
		if n == 2 && !svc2.HasPendingExtensionInbox(idleSess.ID) && !svc2.HasPendingExtensionInbox(interruptSess.ID) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	drv.mu.Lock()
	gotCount := len(drv.startedPrompts)
	drv.mu.Unlock()
	if gotCount != 2 {
		t.Fatalf("expected 2 reconciled extension wakes, got %d", gotCount)
	}
	if svc2.HasPendingExtensionInbox(idleSess.ID) || svc2.HasPendingExtensionInbox(interruptSess.ID) {
		t.Fatal("expected extension inbox cleared for both sessions after startup reconciliation")
	}

	// Non-feedback extension event must remain unconsumed in inbox when wake delivery fails.
	sess3, _, err := svc2.CreateSession(project.ID, "NonFeedbackFail", "", "")
	if err != nil {
		t.Fatal(err)
	}
	_, err = svc2.DeliverExtensionEvent(canceled, "Artideck", agentproto.DeliverExtensionEventInput{
		Protocol:    1,
		Host:        "kong",
		Session:     sess3.ID,
		Project:     root,
		Artifact:    artifact,
		Type:        "review-note",
		EventID:     "ev-nonfeedback-1",
		WakeMessage: "Please address inline note",
		Event:       json.RawMessage(`{"type":"review-note","body":"Please address inline note"}`),
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled for failed non-feedback wake, got %v", err)
	}
	if !svc2.HasPendingExtensionInbox(sess3.ID) {
		t.Fatal("expected failed non-feedback extension event to stay pending in inbox")
	}
}
