package agentsvc_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/agentsvc/codex"
)

// hugeTurnTransport is a Codex with one turn of steps: a prompt, then
// commentary of answerBytes each.
type hugeTurnTransport struct {
	codexMockTransport
	steps, answerBytes int
}

func (h *hugeTurnTransport) handle(_ context.Context, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, error) {
	var result any = map[string]any{}
	switch req.Method {
	case "thread/read":
		result = map[string]any{"thread": map[string]any{
			"id": "thr-huge", "projectId": nil, "sessionId": "sess-huge", "cliVersion": "1.0.0",
			"createdAt": 1700000000, "cwd": "/tmp", "modelProvider": "openai", "preview": "",
			"source": "exec", "status": map[string]any{"type": "idle"},
			"updatedAt": 1700000000, "ephemeral": false, "turns": []any{}, "historyMode": "paginated",
		}}
	case "thread/turns/list":
		result = map[string]any{"data": []any{map[string]any{"id": "turn-huge", "status": "completed", "itemsView": "notLoaded", "items": []any{}}}}
	case "thread/items/list":
		var in struct {
			Cursor string `json:"cursor"`
			Limit  int    `json:"limit"`
		}
		if err := json.Unmarshal(req.Params, &in); err != nil {
			return agentsvc.MockJSONRPCResponse{}, err
		}
		from, _ := strconv.Atoi(in.Cursor)
		to := min(from+in.Limit, h.steps+1)
		data := []any{}
		for i := from; i < to; i++ {
			item := map[string]any{"type": "agentMessage", "id": fmt.Sprintf("step-%05d", i), "phase": "commentary", "text": strings.Repeat("z", h.answerBytes)}
			if i == 0 {
				item = map[string]any{"type": "userMessage", "id": "prompt", "content": []any{map[string]any{"type": "text", "text": "do all of it"}}}
			}
			data = append(data, map[string]any{"turnId": "turn-huge", "item": item})
		}
		page := map[string]any{"data": data}
		if to < h.steps+1 {
			page["nextCursor"] = strconv.Itoa(to)
		}
		result = page
	}
	body, err := json.Marshal(result)
	return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: body}, err
}

// hugeTurnChat opens a chat with one turn of that many steps.
func hugeTurnChat(t *testing.T, steps, answerBytes int) (svc *agentsvc.Service, sessionID string) {
	t.Helper()
	tr := &hugeTurnTransport{steps: steps, answerBytes: answerBytes}
	tr.codexMockTransport.onSend = tr.handle
	tmp := t.TempDir()
	repo := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	svc, err := agentsvc.New(agentsvc.Options{
		StateDir: filepath.Join(tmp, "state"),
		CodexTransportFactory: func(context.Context) (agentsvc.MockJSONRPCTransport, string, error) {
			return tr, "/opt/homebrew/bin/codex", nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	svc.RegisterDriver(codex.NewDriver(codex.Options{Service: svc}))
	t.Cleanup(func() { _ = svc.Close() })
	proj, _, err := svc.AddProject("Huge", repo)
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSession(proj.ID, "Huge", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.TestStore().UpdateSession(sess.ID, func(s *agentproto.Session) {
		s.SetActiveNativeThreadID("thr-huge")
	}); err != nil {
		t.Fatal(err)
	}
	return svc, sess.ID
}

// Steps asked for together come in one reply that stays small: those that do
// not fit wait until someone opens them, and then come whole.
func TestSeveralStepsComeInOneReply(t *testing.T) {
	ctx := context.Background()
	ids := make([]string, 200)
	for i := range ids {
		ids[i] = fmt.Sprintf("step-%05d", i+1)
	}
	for _, tc := range []struct{ bytes, asked, want int }{
		{4 << 10, 3, 3},
		{4 << 10, 200, 125},
		{100 << 10, 2, 0},
	} {
		svc, sessionID := hugeTurnChat(t, len(ids), tc.bytes)
		got, err := svc.LoadItemDetails(ctx, sessionID, "turn-huge", ids[:tc.asked]...)
		if err != nil {
			t.Fatal(err)
		}
		if len(got.Items) != tc.want {
			t.Errorf("%d of %d steps of %d KB came, want %d", len(got.Items), tc.asked, tc.bytes>>10, tc.want)
		}
		for i, it := range got.Items {
			if it.ID != ids[i] || len(it.Text) != tc.bytes || it.DetailTruncated {
				t.Fatalf("step %d is %s with %d bytes, closed %v", i, it.ID, len(it.Text), it.DetailTruncated)
			}
		}
		one, err := svc.LoadItemDetails(ctx, sessionID, "turn-huge", ids[0])
		if err != nil || one.ItemID != ids[0] || len(one.Item.Text) != tc.bytes || len(one.Items) != 0 {
			t.Errorf("one step came as %q with %d bytes and %d others: %v", one.ItemID, len(one.Item.Text), len(one.Items), err)
		}
	}
}

// A turn too large for one page arrives as its prompt and newest steps, and
// the pages before them reach every other step once.
func TestAHugeTurnLoadsNewestStepsFirst(t *testing.T) {
	const steps = 3000
	svc, sessionID := hugeTurnChat(t, steps, 4096)
	ctx := context.Background()

	opened, err := svc.HydrateSession(ctx, sessionID)
	if err != nil {
		t.Fatal(err)
	}
	if len(opened.Turns) != 1 {
		t.Fatalf("opened %d turns, want 1", len(opened.Turns))
	}
	turn := opened.Turns[0]
	if turn.Items[0].ID != "prompt" || turn.Items[len(turn.Items)-1].ID != fmt.Sprintf("step-%05d", steps) {
		t.Fatalf("opened from %s to %s, want the prompt and the newest steps", turn.Items[0].ID, turn.Items[len(turn.Items)-1].ID)
	}
	if size := agentsvc.TestTurnWireBytes(turn); size > agentsvc.TestPageBytes+64<<10 {
		t.Fatalf("opened turn is %d bytes", size)
	}

	var got []string
	for _, it := range turn.Items[1:] {
		got = append(got, it.ID)
	}
	before, pages := turn.EarlierStepsBefore, 0
	for before != "" {
		page, err := svc.LoadEarlierSteps(ctx, sessionID, "turn-huge", before)
		if err != nil {
			t.Fatal(err)
		}
		if page.BeforeItemID != before || len(page.Turns) != 1 || len(page.Turns[0].Items) == 0 {
			t.Fatalf("page before %s = %+v", before, page.BeforeItemID)
		}
		if size := agentsvc.TestTurnWireBytes(page.Turns[0]); size > agentsvc.TestPageBytes+64<<10 {
			t.Fatalf("page before %s is %d bytes", before, size)
		}
		var ids []string
		for _, it := range page.Turns[0].Items {
			ids = append(ids, it.ID)
		}
		got = append(ids, got...)
		before, pages = page.Turns[0].EarlierStepsBefore, pages+1
		if pages > 100 {
			t.Fatal("paging does not end")
		}
	}
	want := make([]string, steps)
	for i := range want {
		want[i] = fmt.Sprintf("step-%05d", i+1)
	}
	if !slices.Equal(got, want) {
		t.Fatalf("got %d steps, want each of %d once in order", len(got), steps)
	}
	if pages < 2 {
		t.Fatalf("steps came in %d earlier pages, want several", pages)
	}
}

// A page is never cut where the next one could not name the place, and
// carries steps to show however large they are.
func TestFitTurnsKeepsStepsToShow(t *testing.T) {
	items := []agentproto.TurnItem{{ID: "prompt", Kind: "user"}}
	for i := range 40 {
		items = append(items, agentproto.TurnItem{ID: fmt.Sprintf("s%d", i), Kind: "assistant", Text: strings.Repeat("z", 256<<10)})
	}
	turns := []agentproto.HydrateTurn{{TurnID: "t", Items: items}}
	fitted := agentsvc.TestFitTurns(turns, agentsvc.TestPageBytes)
	if len(fitted[0].Items) != 21 || fitted[0].EarlierStepsBefore != "s20" || fitted[0].ItemCount != 41 {
		t.Fatalf("items=%d of %d before=%q, want the prompt and 20 steps from s20 of 41", len(fitted[0].Items), fitted[0].ItemCount, fitted[0].EarlierStepsBefore)
	}
	if len(turns[0].Items) != 41 || turns[0].EarlierStepsBefore != "" {
		t.Fatal("the turns given must be left as they are")
	}
}

// Small steps still come a bounded number at a time, and a page never starts
// at a card that reading the turn alone might not carry.
func TestFitTurnsBoundsTheStepsOfAPage(t *testing.T) {
	items := []agentproto.TurnItem{{ID: "prompt", Kind: "user"}}
	for i := range 1200 {
		kind := "command"
		if i == 700 {
			kind = "scheduler_event"
		}
		items = append(items, agentproto.TurnItem{ID: fmt.Sprintf("s%d", i), Kind: kind})
	}
	fitted := agentsvc.TestFitTurns([]agentproto.HydrateTurn{{TurnID: "t", Items: items}}, agentsvc.TestPageBytes)
	if len(fitted[0].Items) != 1+501 || fitted[0].EarlierStepsBefore != "s699" {
		t.Fatalf("items=%d before=%q, want the prompt and 501 steps from s699", len(fitted[0].Items), fitted[0].EarlierStepsBefore)
	}
}
