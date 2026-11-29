package main

import (
	chat "kong/internal/ui/chat"
	"encoding/json"
	"kong/internal/agentproto"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentsvc"
	"kong/internal/ui/kit"
)

func TestAgentMergeTypedFileMentions(t *testing.T) {
	root := t.TempDir()
	rel := "docs/specs/2026-11-19-host-permissions-and-shared-desktop.md"
	abs := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(abs, []byte("# Spec\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	got := chat.AgentMergeTypedFileMentions(
		"按照 @docs/specs/2026-11-19-host-permissions-and-shared-desktop.md 审查下当前实现",
		root,
		nil,
	)
	if len(got) != 1 {
		t.Fatalf("typed mentions = %+v, want one resolved file", got)
	}
	if got[0].Name != rel || got[0].Path != abs {
		t.Fatalf("typed mention = %+v, want name %q path %q", got[0], rel, abs)
	}

	got = chat.AgentMergeTypedFileMentions("查看 @docs/specs/2026-11-19-host-permissions-and-shared-desktop.md，然后继续", root, nil)
	if len(got) != 1 || got[0].Path != abs {
		t.Fatalf("punctuated typed mention = %+v, want %q", got, abs)
	}

	got = chat.AgentMergeTypedFileMentions("mail foo@bar.com and @docs/missing.md", root, nil)
	if len(got) != 0 {
		t.Fatalf("email or missing file became mentions: %+v", got)
	}

	selected := agentproto.MentionInput{Name: "README.md", Path: filepath.Join(root, "README.md")}
	got = chat.AgentMergeTypedFileMentions(
		"Read @README.md and @docs/specs/2026-11-19-host-permissions-and-shared-desktop.md",
		root,
		[]agentproto.MentionInput{selected},
	)
	if len(got) != 2 || got[0] != selected || got[1].Path != abs {
		t.Fatalf("selected and typed mentions did not merge uniquely: %+v", got)
	}
}

func TestAgentTypedFileReferenceReachesTurnInput(t *testing.T) {
	turnInputs := make(chan []any, 4)
	h, a, tt, proj, sess, _ := newM2AppHarness(t, func(_ *agentTestHarness, _ *testMockTransport, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, bool, error) {
		if req.Method == "turn/start" {
			var raw map[string]any
			_ = json.Unmarshal(req.Params, &raw)
			if inputs, ok := raw["input"].([]any); ok {
				turnInputs <- inputs
			}
		}
		return agentsvc.MockJSONRPCResponse{}, false, nil
	})

	rel := "docs/specs/2026-11-19-host-permissions-and-shared-desktop.md"
	abs := filepath.Join(proj.RootPath, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(abs, []byte("# Spec\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	<-turnInputs
	h.tr.emitNotify(t.Context(), "turn/completed", map[string]any{
		"threadId": "thr-m2",
		"turn":     map[string]any{"id": "turn-m2-1", "status": "completed", "items": []any{}},
	})
	h.waitForEvent(t, a, tt, "turn_completed")

	tx := a.msg()
	click(t, tt, tx.AgentComposerPlaceholder())
	tt.Type("按照 @docs/specs/2026-11-19-host-permissions-and-shared-desktop.md 审查下当前实现")
	tt.Key(0, ui.KeyEnter)
	waitForEventMatching(t, h, a, tt, func(ev agentproto.SessionEvent) bool {
		return ev.Type == "turn_started" && ev.SessionID == sess.ID
	})

	var inputs []any
	select {
	case inputs = <-turnInputs:
	default:
		t.Fatal("turn/start did not receive the submitted prompt")
	}
	hasText, hasMention := false, false
	for _, raw := range inputs {
		item, _ := raw.(map[string]any)
		switch item["type"] {
		case "text":
			hasText = strings.Contains(item["text"].(string), "@"+rel)
		case "mention":
			hasMention = item["name"] == rel && item["path"] == abs
		}
	}
	if !hasText || !hasMention {
		t.Fatalf("turn input text=%v mention=%v, want typed @%s as a mention: %+v", hasText, hasMention, rel, inputs)
	}
}

func TestAgentUserMessageRendersFileMentionOnce(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	a.setTestAgentService(h.svc)

	proj, _, err := h.svc.AddProject("Mention Display", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Mention Display", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	tt := newTester(t, a)
	tt.SetSize(1100, 900)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true})
	a.chatCtrl().BindActivePaneToSession(sess.ID)

	rel := "docs/specs/2026-11-19-host-permissions-and-shared-desktop.md"
	abs := filepath.Join(h.repoDir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(abs, []byte("# Spec\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentHydrateResult(agentproto.HydrateResult{
		Session: sess,
		LastSeq: 1,
		Turns: []agentproto.HydrateTurn{{
			TurnID: "turn-mention-display",
			Status: "completed",
			Items: []agentproto.TurnItem{
				{
					ID:       "user-mention-display",
					Kind:     "user",
					Status:   "completed",
					Text:     "按照 @" + rel + " 审查下当前实现",
					Mentions: []agentproto.MentionInput{{Name: rel, Path: abs}},
					Media:    []agentproto.MediaInput{{Kind: agentproto.MediaKindFile, Name: rel, Path: abs}},
				},
				{ID: "assistant-mention-display", Kind: "assistant", Phase: "final_answer", Status: "completed", Text: "Done"},
			},
		}},
	})
	tt.Frame()

	mentionButtons, fileButtons := 0, 0
	for _, info := range tt.AccessAll() {
		if info.Role != ui.RoleButton {
			continue
		}
		switch info.Name {
		case "@" + rel:
			mentionButtons++
		case rel:
			fileButtons++
		}
	}
	if mentionButtons != 1 || fileButtons != 0 {
		t.Fatalf("mention buttons=%d file buttons=%d, want one @ mention and no duplicate file chip; texts=%v", mentionButtons, fileButtons, tt.Texts())
	}
}
