package agentsvc

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"kong/internal/promptref"

	"github.com/dominicnunez/codex-sdk-go/appserver"
	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"
)

func TestFirstUserMessagesReadsOldestPageAndReusesPreview(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	first := map[string]any{
		"type": "userMessage", "id": "first",
		"content": []any{
			map[string]any{"type": "text", "text": "First prompt"},
			map[string]any{"type": "localImage", "path": "/tmp/shot.png"},
			map[string]any{"type": "localAudio", "path": "/tmp/clip.wav"},
			map[string]any{"type": "mention", "name": "file", "path": "/tmp/file.txt"},
			map[string]any{"type": "skill", "name": "review", "path": "/tmp/SKILL.md"},
		},
	}
	var itemCalls, fullReads int
	var olderServer bool
	tr := &mockTransport{onSend: func(_ context.Context, req protocol.Request) (protocol.Response, error) {
		switch req.Method {
		case "thread/read":
			var in protocol.ThreadReadParams
			if err := json.Unmarshal(req.Params, &in); err != nil {
				return protocol.Response{}, err
			}
			var turns []any
			if in.IncludeTurns != nil && *in.IncludeTurns {
				fullReads++
				turns = []any{map[string]any{"id": "earliest", "status": "completed", "items": []any{first}}}
			}
			body, _ := json.Marshal(map[string]any{"thread": m2ThreadWire(in.ThreadID, tmp, turns)})
			return protocol.Response{ID: req.ID, Result: body}, nil
		case "thread/items/list":
			itemCalls++
			if olderServer {
				return protocol.Response{ID: req.ID, Error: &protocol.Error{Code: -32601, Message: "unsupported"}}, nil
			}
			var in protocol.ThreadItemsListParams
			if err := json.Unmarshal(req.Params, &in); err != nil {
				return protocol.Response{}, err
			}
			if in.ThreadID == "offline" {
				return protocol.Response{}, errors.New("offline")
			}
			if in.SortDirection == nil || *in.SortDirection != protocol.SortDirectionAsc ||
				in.Limit == nil || *in.Limit != firstUserMessagePageSize || in.TurnID != nil {
				return protocol.Response{}, errors.New("expected a small ascending thread item page")
			}
			if in.Cursor == nil {
				return protocol.Response{ID: req.ID, Result: json.RawMessage(`{"data":[],"nextCursor":"next"}`)}, nil
			}
			body, _ := json.Marshal(map[string]any{"data": []any{map[string]any{"turnId": "earliest", "item": first}}})
			return protocol.Response{ID: req.ID, Result: body}, nil
		default:
			return protocol.Response{ID: req.ID, Result: json.RawMessage(`{}`)}, nil
		}
	}}
	proc := appserver.NewProcessFromClient(protocol.NewClient(tr))
	svc, err := New(Options{
		StateDir: filepath.Join(tmp, "state"),
		ProcessFactory: func(context.Context) (*appserver.Process, string, error) {
			return proc, "/opt/homebrew/bin/codex", nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	project, _, err := svc.AddProject("Repo", tmp)
	if err != nil {
		t.Fatal(err)
	}
	create := func(thread string) string {
		t.Helper()
		sess, _, err := svc.CreateSession(project.ID, "", "", "")
		if err != nil {
			t.Fatal(err)
		}
		if thread != "" {
			if _, _, err := svc.store.UpdateSession(sess.ID, func(s *Session) {
				s.BindProviderThread(DriverCodex, "codex:default", "", thread, 1)
			}); err != nil {
				t.Fatal(err)
			}
		}
		return sess.ID
	}
	existing, empty, offline := create("existing"), create(""), create("offline")
	got := svc.FirstUserMessages(ctx, []string{existing, empty, offline, existing}).Items
	if item := got[existing]; item == nil || item.ID != "first" || item.Text != "First prompt" ||
		len(item.Media) != 3 || len(item.Mentions) != 1 || len(item.Skills) != 1 {
		t.Fatalf("unexpected preview: %+v", item)
	}
	if item, ok := got[empty]; !ok || item != nil {
		t.Fatalf("empty session needs an explicit null entry: %+v", got)
	}
	if _, ok := got[offline]; ok {
		t.Fatalf("failed lookup should remain retryable: %+v", got)
	}
	if itemCalls != 3 || fullReads != 0 {
		t.Fatalf("provider history calls: items=%d full=%d", itemCalls, fullReads)
	}
	got[existing].Media[0].Path = "mutated"
	cached := svc.FirstUserMessages(ctx, []string{existing}).Items[existing]
	if cached == nil || cached.Media[0].Path != "/tmp/shot.png" || itemCalls != 3 {
		t.Fatalf("cached preview %+v, provider calls=%d", cached, itemCalls)
	}
	svc.firstMessages.invalidate(existing)
	olderServer = true
	got = svc.FirstUserMessages(ctx, []string{existing}).Items
	if item := got[existing]; item == nil || item.ID != "first" || fullReads != 1 {
		t.Fatalf("legacy fallback got %+v after %d full reads", item, fullReads)
	}
	_ = svc.FirstUserMessages(ctx, []string{existing})
	if fullReads != 1 {
		t.Fatalf("legacy preview re-read complete history %d times", fullReads)
	}
}

func TestFirstUserMessageProjectionBoundsPayloadAndKeepsInlineAttachments(t *testing.T) {
	svc := &Service{stateDir: t.TempDir()}
	png := append([]byte("\x89PNG\r\n\x1a\n"), make([]byte, 60000)...)
	wav := append([]byte("RIFF"), make([]byte, 60000)...)
	item := TurnItem{
		ID:   "user",
		Text: strings.Repeat("<", firstUserMessageTextLimit),
		Media: []MediaInput{
			{Kind: MediaKindImage, URL: "data:image/png;base64," + base64.StdEncoding.EncodeToString(png)},
			{Kind: MediaKindAudio, URL: "data:audio/wav;base64," + base64.StdEncoding.EncodeToString(wav)},
			{Kind: MediaKindFile, Path: "/tmp/file.txt"},
		},
	}
	preview := svc.projectFirstUserMessage(Session{ID: "session"}, item)
	wire, err := json.Marshal(preview)
	if err != nil || len(wire) > firstUserMessageJSONLimit || !preview.DetailTruncated || len(preview.Media) != 3 {
		t.Fatalf("preview json bytes=%d err=%v, flags=%+v", len(wire), err, preview.DetailTruncated)
	}
	for i, want := range [][]byte{png, wav} {
		media := preview.Media[i]
		stored, err := os.ReadFile(media.Path)
		if err != nil || string(stored) != string(want) || media.URL != "" {
			t.Fatalf("attachment %d not preserved as a local media reference: %v", i, err)
		}
	}
}

func TestFirstUserMessageProjectionPreservesCompleteReferences(t *testing.T) {
	svc := &Service{}
	sessionRef := promptref.SessionOpen + `{"session_id":"s2","agent_type":"codex","server_id":"local"}` + promptref.SessionClose
	quote := promptref.AssistantQuoteOpen + "local/thread/message?text=Copied%20quote&start=0&end=12)"
	provider := promptref.AssistantCitationsOpen + "Quoted material\n" +
		`[{"id":"assistant-quote-1","citation":{"version":1,"environmentId":"local","threadId":"thread","messageId":"message","text":"Copied quote","start":0,"end":12}}]` +
		"\n" + promptref.AssistantCitationsClose
	source := strings.Repeat("界", firstUserMessageTextLimit/3) + " " + sessionRef + " words " +
		quote + " [assistant-quote-1]" + provider
	item := TurnItem{
		Text:  source,
		Media: []MediaInput{{Kind: MediaKindFile, Path: "/tmp/reference.txt"}},
	}
	preview := svc.projectFirstUserMessage(Session{}, item)
	wire, err := json.Marshal(preview)
	if err != nil || len(wire) > firstUserMessageJSONLimit || !preview.DetailTruncated || len(preview.Media) != 1 {
		t.Fatalf("preview bytes=%d truncated=%v media=%v error=%v", len(wire), preview.DetailTruncated, preview.Media, err)
	}
	for _, ref := range []string{sessionRef, quote, "[assistant-quote-1]", provider} {
		if !strings.Contains(preview.Text, ref) {
			t.Errorf("missing complete reference %q", ref)
		}
	}
}

func TestFirstUserMessageProjectionRemovesIncompleteReferenceWire(t *testing.T) {
	svc := &Service{}
	for name, input := range map[string]string{
		"session ref":      "visible " + promptref.SessionOpen + `{"session_id":"s2"`,
		"partial opener":   "visible <session_ref\n…",
		"inline quote":     "visible " + promptref.AssistantQuoteOpen + "local/thread/message?text=raw",
		"provider quotes":  "visible [assistant-quote-1]" + promptref.AssistantCitationsOpen + "truncated JSON",
		"oversized quotes": "visible [assistant-quote-1]" + promptref.AssistantCitationsOpen + strings.Repeat("x", firstUserMessageJSONLimit) + promptref.AssistantCitationsClose,
	} {
		t.Run(name, func(t *testing.T) {
			item := svc.projectFirstUserMessage(Session{}, TurnItem{Text: input})
			if item.Text != "visible\n…" || !item.DetailTruncated {
				t.Fatalf("preview = %q, truncated = %v", item.Text, item.DetailTruncated)
			}
		})
	}
}
