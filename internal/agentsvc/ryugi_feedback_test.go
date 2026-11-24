//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dominicnunez/codex-sdk-go/appserver"
	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"
)

func TestRyugiFeedbackReceiptPersistsOnOriginalCard(t *testing.T) {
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
	announceArtifact := func(kind, slug string) NotifyArtifactOutput {
		t.Helper()
		out, err := svc.NotifyExtensionArtifact(ctx, NotifyArtifactInput{
			PluginID: "ryugi", SessionID: session.ID, ProjectRoot: root,
			Artifact: ArtifactCardMeta{Kind: kind, Slug: slug},
		}, "timeline_card_only")
		if err != nil || !out.Recorded {
			t.Fatalf("notify returned %+v, %v", out, err)
		}
		return out
	}
	artifactRoot := filepath.Join(root, ".ryugi", "artifacts")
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
	if canonical := ResolveRyugiReviewRef(root, "artboard/mXQ2Vk123"); canonical != "artboard/review" {
		t.Fatalf("canonical reference = %q", canonical)
	}
	announce := func(kind string) NotifyArtifactOutput { return announceArtifact(kind, "review") }
	sibling, _, err := svc.CreateSession(project.ID, "A different session", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.NotifyExtensionArtifact(ctx, NotifyArtifactInput{
		PluginID: "ryugi", SessionID: sibling.ID, ProjectRoot: root,
		Artifact: ArtifactCardMeta{Kind: "artboard", Slug: "review"},
	}, "timeline_card_only"); err != nil {
		t.Fatal(err)
	}
	card := announceArtifact("artboard", "mXQ2Vk123")
	doc := announce("document")
	deliver := func(typ, artifact, eventBody, message string) DeliverExtensionEventOutput {
		t.Helper()
		in := DeliverExtensionEventInput{
			Protocol: 1, Host: "kong", Session: session.ID, Project: root, Artifact: artifact,
			Type: typ, WakeMessage: message, DeliveryMode: "notify_only",
			Event: json.RawMessage(fmt.Sprintf(`{"type":%q,"project":%q,"artifact":%q,%s}`, typ, root, artifact, eventBody)),
		}
		out, err := svc.DeliverExtensionEvent(ctx, "Ryugi", in)
		if err != nil || !out.Delivered {
			t.Fatalf("deliver returned %+v, %v", out, err)
		}
		return out
	}
	deliver("ryugi-comments", "document/review", `"unread":1`, "ordinary comment")
	deliver("ryugi-answers", "document/review", `"submit":"ask-1","withdrawn":true`, "withdrawn answers")
	accepted := deliver("ryugi-choices", "artboard/review", `"submit":"review-1","round":"r1","groups":2`,
		"Ryugi choices artboard/review round r1 submitted (review-1, 2 groups). Draw the next round from these choices and the threads.\nComment list artboard/review\nGroups · 2 items\n  Navigation: Sidebar\n  Density: Compact\nMore: follow-up command")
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

func TestRyugiFeedbackWakeRetriesAfterFailedWakeAndRestart(t *testing.T) {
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
	in := DeliverExtensionEventInput{
		Protocol: 1, Host: "kong", Session: session.ID, Project: root, Artifact: artifact,
		Type: "ryugi-answers", WakeMessage: "Ryugi answers submitted.\nchoice → A",
		Event: json.RawMessage(fmt.Sprintf(`{"type":"ryugi-answers","project":%q,"artifact":%q,"submit":"one","questions":1}`, root, artifact)),
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := svc.DeliverExtensionEvent(canceled, "Ryugi", in); !errors.Is(err, context.Canceled) {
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
	if _, _, err := svc.store.UpdateSession(session.ID, func(s *Session) { s.Status = "running" }); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		out, err := svc.DeliverExtensionEvent(ctx, "Ryugi", in)
		if err != nil || !out.Delivered || !out.Deduplicated {
			t.Fatalf("retried wake = %+v, %v", out, err)
		}
	}
	if queued := svc.QueuedTurns(session.ID); len(queued) != 1 || !strings.Contains(queued[0].Prompt, "choice → A") {
		t.Fatalf("want one queued wake with original payload, got %+v", queued)
	}
	if records := svc.loadPersistedSchedulerEvents(session.ID); len(records) != 1 || records[0].ExtensionWake != "" {
		t.Fatalf("want one accepted notice, got %+v", records)
	}
}

func TestRyugiDeferredFeedbackSurvivesFailedContinuation(t *testing.T) {
	for _, automatic := range []bool{true, false} {
		name := "next user turn"
		if automatic {
			name = "automatic continuation"
		}
		t.Run(name, func(t *testing.T) {
			const feedback = "Choose compact sidebar"
			capture := &threadShellEnvCapture{}
			var attempts []string
			tr := &mockTransport{onSend: func(_ context.Context, req protocol.Request) (protocol.Response, error) {
				if req.Method == "turn/start" {
					attempts = append(attempts, string(req.Params))
					if len(attempts) == 1 {
						return protocol.Response{}, errors.New("fixture rejected the first turn")
					}
				}
				return capture.onSend(req)
			}}
			proc := appserver.NewProcessFromClient(protocol.NewClient(tr))
			svc, err := New(Options{
				StateDir: t.TempDir(),
				ProcessFactory: func(context.Context) (*appserver.Process, string, error) {
					return proc, "/usr/local/bin/codex", nil
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = svc.Close() })
			root := t.TempDir()
			project, _, err := svc.AddProject("Deferred review", root)
			if err != nil {
				t.Fatal(err)
			}
			session, _, err := svc.CreateSession(project.ID, "Deferred review", "gpt-5.4", "medium")
			if err != nil {
				t.Fatal(err)
			}
			now := time.Now()
			svc.extInbox.rates["ryugi\x00"+session.ID] = &extDeliveryRateState{
				windowStart: now, countInWindow: maxExtensionDeliveriesPerMinute, dedup: make(map[string]time.Time),
			}
			ctx := context.Background()
			out, err := svc.DeliverExtensionEvent(ctx, "Ryugi", DeliverExtensionEventInput{
				Protocol: 1, Host: "kong", Session: session.ID, Project: root, Artifact: "document/review",
				Type: "ryugi-answers", WakeMessage: "Answers submitted.\n" + feedback,
				Event: json.RawMessage(fmt.Sprintf(`{"type":"ryugi-answers","project":%q,"artifact":"document/review","submit":"deferred","questions":1}`, root)),
			})
			if err != nil || !out.Delivered || !out.RateLimited || !svc.HasPendingExtensionInbox(session.ID) {
				t.Fatalf("expected a pending deferred receipt, got %+v, %v", out, err)
			}
			start := func() {
				t.Helper()
				if automatic {
					svc.runTurnSettled(session.ID, svc.sessionTurnEpoch(session.ID), TurnOutcome{Status: "completed"}, "", false)
				} else {
					_, _, _ = svc.StartTurnWithOptions(ctx, session.ID, "Continue", TurnOptions{})
				}
			}
			start()
			if !svc.HasPendingExtensionInbox(session.ID) {
				t.Fatal("failed startup consumed deferred feedback")
			}
			start()
			if svc.HasPendingExtensionInbox(session.ID) {
				t.Fatal("successful startup did not acknowledge deferred feedback")
			}
			if len(attempts) != 2 {
				t.Fatalf("expected two provider start attempts, got %d", len(attempts))
			}
			for _, prompt := range attempts {
				if strings.Count(prompt, feedback) != 1 {
					t.Fatalf("each start must contain the pending feedback exactly once: %s", prompt)
				}
			}
		})
	}
}
