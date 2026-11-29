//go:build !ios && !android

package agentsvc_test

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

	"kong/internal/agentsvc"
	"kong/internal/agentsvc/codex"
)

func TestArtideckDeferredFeedbackSurvivesFailedContinuation(t *testing.T) {
	for _, automatic := range []bool{true, false} {
		name := "next user turn"
		if automatic {
			name = "automatic continuation"
		}
		t.Run(name, func(t *testing.T) {
			const feedback = "Choose compact sidebar"
			capture := &threadShellEnvCapture{}
			var attempts []string
			tr := &codexMockTransport{onSend: func(_ context.Context, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, error) {
				if req.Method == "turn/start" {
					attempts = append(attempts, string(req.Params))
					if len(attempts) == 1 {
						return agentsvc.MockJSONRPCResponse{}, errors.New("fixture rejected the first turn")
					}
				}
				return capture.onSend(req)
			}}
			svc, err := agentsvc.New(agentsvc.Options{
				StateDir: t.TempDir(),
				CodexTransportFactory: func(context.Context) (agentsvc.MockJSONRPCTransport, string, error) {
					return tr, "/usr/local/bin/codex", nil
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			svc.RegisterDriver(codex.NewDriver(codex.Options{Service: svc}))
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
			svc.TestSetExtRateLimitExhausted("artideck\x00" + session.ID)
			ctx := context.Background()
			out, err := svc.DeliverExtensionEvent(ctx, "Artideck", agentproto.DeliverExtensionEventInput{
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
					svc.TestRunTurnSettled(session.ID, svc.TestSessionTurnEpoch(session.ID), agentsvc.TurnOutcome{Status: "completed"}, "", false)
				} else {
					_, _, _ = svc.StartTurnWithOptions(ctx, session.ID, "Continue", agentproto.TurnOptions{})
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

func TestArtideckCommentsDeferUntilSubmitAndDocumentTitle(t *testing.T) {
	root := t.TempDir()
	docDir := filepath.Join(root, ".ryugi", "artifacts", "document", "translation-plugin")
	if err := os.MkdirAll(docDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(docDir, "doc.xml"), []byte(`<doc><h1 id="t1">Kong 会话翻译插件设计</h1><p>Body</p></doc>`), 0o644); err != nil {
		t.Fatal(err)
	}

	capture := &threadShellEnvCapture{}
	var prompts []string
	tr := &codexMockTransport{onSend: func(_ context.Context, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, error) {
		if req.Method == "turn/start" {
			prompts = append(prompts, string(req.Params))
		}
		return capture.onSend(req)
	}}
	svc, err := agentsvc.New(agentsvc.Options{
		StateDir: t.TempDir(),
		Version:  "test",
		CodexTransportFactory: func(context.Context) (agentsvc.MockJSONRPCTransport, string, error) {
			return tr, "/usr/local/bin/codex", nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	svc.RegisterDriver(codex.NewDriver(codex.Options{Service: svc}))
	t.Cleanup(func() { _ = svc.Close() })
	project, _, err := svc.AddProject("Deferred comments", root)
	if err != nil {
		t.Fatal(err)
	}
	session, _, err := svc.CreateSession(project.ID, "Deferred comments", "gpt-5.4", "medium")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	// Document artifact card should pick up the <h1> title from doc.xml automatically.
	artOut, err := svc.NotifyExtensionArtifact(ctx, agentproto.NotifyArtifactInput{
		PluginID: "artideck", SessionID: session.ID, ProjectRoot: root,
		Artifact: agentproto.ArtifactCardMeta{Kind: "document", Slug: "translation-plugin"},
	}, "timeline_card_only")
	if err != nil {
		t.Fatal(err)
	}
	if artOut.Artifact.Title != "Kong 会话翻译插件设计" {
		t.Fatalf("artifact title = %q, want %q", artOut.Artifact.Title, "Kong 会话翻译插件设计")
	}

	// Posting an inline comment must NOT wake the agent, emit a raw timeline card,
	// or auto-wake on turn settle.
	commentMsg := "Artideck comments document/translation-plugin (1 unread). z5opehEVXs [open] 2Y81lh_V · 34TYIOmJh6 Kong Developer 12:25: 需要支持按照单个 session 开启."
	out, err := svc.DeliverExtensionEvent(ctx, "Artideck", agentproto.DeliverExtensionEventInput{
		Protocol: 1, Host: "kong", Session: session.ID, Project: root, Artifact: "document/translation-plugin",
		Type: "ryugi-comments", WakeMessage: commentMsg, DeliveryMode: "queue",
		Event: json.RawMessage(fmt.Sprintf(`{"type":"ryugi-comments","project":%q,"artifact":"document/translation-plugin","unread":1}`, root)),
	})
	if err != nil || !out.Delivered || !out.Queued {
		t.Fatalf("comment delivery = %+v, %v", out, err)
	}
	if len(prompts) != 0 {
		t.Fatalf("inline comment unexpectedly woke the agent: %v", prompts)
	}
	if svc.HasPendingExtensionInbox(session.ID) || svc.HasPendingExtensionFeedback("artideck") {
		t.Fatal("deferred inline comment must not trigger unsolicited auto-wake or block updates")
	}
	for _, rec := range svc.TestLoadPersistedSchedulerEvents(session.ID) {
		if rec.Item != nil && rec.Item.ExtensionEvent != nil && rec.Item.ExtensionEvent.EventType == "ryugi-comments" {
			t.Fatalf("deferred inline comment should not persist a raw timeline notice card: %+v", rec.Item)
		}
	}

	// Submitting answers wakes the agent once and includes BOTH the submitted answers
	// AND the buffered inline comment.
	subOut, err := svc.DeliverExtensionEvent(ctx, "Artideck", agentproto.DeliverExtensionEventInput{
		Protocol: 1, Host: "kong", Session: session.ID, Project: root, Artifact: "document/translation-plugin",
		Type: "ryugi-answers", WakeMessage: "Artideck answers document/translation-plugin submitted (ask-1, 1 question).\nmode → bilingual",
		DeliveryMode: "queue",
		Event:        json.RawMessage(fmt.Sprintf(`{"type":"ryugi-answers","project":%q,"artifact":"document/translation-plugin","submit":"ask-1","questions":1}`, root)),
	})
	if err != nil || !subOut.Delivered {
		t.Fatalf("submit delivery = %+v, %v", subOut, err)
	}
	if len(prompts) != 1 {
		t.Fatalf("expected exactly 1 provider wake on submit, got %d (%v)", len(prompts), prompts)
	}
	if !strings.Contains(prompts[0], "mode → bilingual") || !strings.Contains(prompts[0], "需要支持按照单个 session 开启") {
		t.Fatalf("submit wake prompt must bundle answers and deferred comments:\n%s", prompts[0])
	}
}
