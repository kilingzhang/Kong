//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
)

func TestBotRPCRoundTrip(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	stateDir := t.TempDir()
	resolved, err := daemonctl.ResolveConfig(daemonctl.Config{
		StateDir:       stateDir,
		SocketPath:     filepath.Join(stateDir, "kong.sock"),
		DisableMCPHTTP: true,
	})
	if err != nil {
		t.Fatalf("ResolveConfig: %v", err)
	}
	srv, err := NewServer(resolved, nil)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	runErr := make(chan error, 1)
	go func() { runErr <- srv.Run(ctx) }()
	defer func() {
		srv.Shutdown()
		<-runErr
	}()
	for i := 0; i < 80; i++ {
		if _, statErr := os.Stat(resolved.SocketPath); statErr == nil {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	var (
		evMu   sync.Mutex
		events []agentproto.BotListResult
	)
	cl, _, err := kongrpc.Connect(ctx, kongrpc.ClientOptions{
		Config:      resolved,
		ClientLabel: "bots-test-client",
		OnEvent: func(ev kongrpc.SequencedEvent) {
			if ev.Type != "agent_bots_changed" {
				return
			}
			var res agentproto.BotListResult
			if json.Unmarshal(ev.Data, &res) == nil {
				evMu.Lock()
				events = append(events, res)
				evMu.Unlock()
			}
		},
	})
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	defer cl.Close(ctx)

	var list agentproto.BotListResult
	if err := cl.Call(ctx, "agent.bots.list", nil, &list); err != nil {
		t.Fatalf("agent.bots.list: %v", err)
	}
	if len(list.Bots) != 0 || list.TimeZone == "" {
		t.Fatalf("initial list = %+v", list)
	}

	var own agentproto.BotAvatarImage // the account running the test may have one
	if err := cl.Call(ctx, "agent.bots.user_picture.get", nil, &own); err != nil || (own.Hash == "") != (len(own.Data) == 0) {
		t.Fatalf("agent.bots.user_picture.get: %d bytes, hash %q, %v", len(own.Data), own.Hash, err)
	}

	var bot agentproto.BotView
	if err := cl.Call(ctx, "agent.bots.upsert", map[string]any{"name": "Scout", "label": "Watches CI", "profile": map[string]any{"engine": agentproto.EngineFake}}, &bot); err != nil {
		t.Fatalf("agent.bots.upsert: %v", err)
	}
	if bot.ID == "" || bot.ChatSessionID == "" || bot.State != agentproto.BotStateQuiet {
		t.Fatalf("created bot = %+v", bot)
	}

	waitFor := func(what string, ok func([]agentproto.BotListResult) bool) {
		t.Helper()
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			evMu.Lock()
			done := ok(events)
			evMu.Unlock()
			if done {
				return
			}
			time.Sleep(15 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for %s", what)
	}
	waitFor("create broadcast", func(evs []agentproto.BotListResult) bool {
		return len(evs) > 0 && len(evs[len(evs)-1].Bots) == 1
	})

	expectCode := func(err error, status int) {
		t.Helper()
		var apiErr *kongproto.APIError
		if !errors.As(err, &apiErr) || apiErr.Status != status {
			t.Fatalf("err = %v, want status %d", err, status)
		}
	}
	var dup agentproto.BotView
	expectCode(cl.Call(ctx, "agent.bots.upsert", map[string]any{"name": "scout"}, &dup), 409)
	// An update changes only what it names.
	if err := cl.Call(ctx, "agent.bots.upsert", map[string]any{"id": bot.ID, "name": "CI Guard", "pinned": true}, &dup); err != nil || dup.Name != "CI Guard" || dup.Label != "Watches CI" || !dup.Pinned {
		t.Fatalf("rename = %+v, %v", dup.Bot, err)
	}

	var ok struct {
		OK bool `json:"ok"`
	}
	call := func(method string, in, out any) {
		t.Helper()
		ok.OK = false
		if out == nil {
			out = &ok
		}
		if err := cl.Call(ctx, method, in, out); err != nil || out == any(&ok) && !ok.OK {
			t.Fatalf("%s = %+v, %v", method, out, err)
		}
	}
	// A routine: made, read with its webhook, paused, and deleted.
	var routine agentproto.BotRoutineView
	expectCode(cl.Call(ctx, "agent.bots.routines.save", map[string]any{"bot_id": "bot_missing", "name": "x"}, &routine), 404)
	expectCode(cl.Call(ctx, "agent.bots.routines.save", map[string]any{"bot_id": bot.ID, "name": "Deploys", "instruction": "Look.", "triggers": []any{map[string]any{"type": "schedule", "every_minutes": 1}}}, &routine), 400)
	call("agent.bots.routines.save", map[string]any{"bot_id": bot.ID, "name": "Deploys", "instruction": "Look.", "triggers": []any{map[string]any{"type": "webhook"}}}, &routine)
	var detail agentproto.BotRoutineDetail
	call("agent.bots.routines.get", agentproto.BotRoutineIDInput{ID: routine.ID}, &detail)
	if detail.Webhook == nil || detail.Webhook.Key == "" || !detail.Enabled {
		t.Fatalf("routine = %+v", detail)
	}
	// Another service starts it with the key as a bearer token.
	post := func(key string, want int) {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, detail.Webhook.Path, strings.NewReader(`{"deploy":"done"}`))
		req.Header.Set("Authorization", "Bearer "+key)
		rec := httptest.NewRecorder()
		srv.handleScheduledTaskWebhook(rec, req)
		if rec.Code != want {
			t.Fatalf("webhook = %d %s, want %d", rec.Code, rec.Body, want)
		}
	}
	post("wrong", 401)
	post(detail.Webhook.Key, 202)
	call("agent.bots.routines.enable", agentproto.BotRoutineEnableInput{ID: routine.ID}, nil)
	post(detail.Webhook.Key, 409)
	waitFor("the paused routine", func(evs []agentproto.BotListResult) bool {
		last := evs[len(evs)-1]
		return len(last.Bots) == 1 && len(last.Bots[0].Routines) == 1 && !last.Bots[0].Routines[0].Enabled
	})
	call("agent.bots.routines.delete", agentproto.BotRoutineIDInput{ID: routine.ID}, nil)
	expectCode(cl.Call(ctx, "agent.bots.routines.test", agentproto.BotRoutineIDInput{ID: routine.ID}, &ok), 400)
	expectCode(cl.Call(ctx, "agent.bots.offers.answer", agentproto.BotOfferAnswerInput{BotID: bot.ID, OfferID: "offer_gone", Accept: true}, &ok), 400)

	call("agent.bots.set_primary", agentproto.BotIDInput{ID: bot.ID}, nil)
	call("agent.bots.settings", map[string]any{"time_zone": "Europe/Paris"}, nil)
	expectCode(cl.Call(ctx, "agent.bots.settings", map[string]any{"time_zone": "Mars"}, &ok), 400)
	review := agentproto.BotReviewSettings{UpdatedAtMs: 5, Rules: []agentproto.BotReviewRule{{ID: "r1", Text: "Deleting mail", Action: agentproto.BotReviewAskFirst}}}
	var inUse agentproto.BotReviewSettings
	call("agent.bots.review.save", review, &inUse)
	call("agent.bots.review.save", agentproto.BotReviewSettings{Off: true, UpdatedAtMs: 4}, &inUse)
	if inUse.Off || len(inUse.Rules) != 1 {
		t.Fatalf("an older copy won: %+v", inUse)
	}
	expectCode(cl.Call(ctx, "agent.bots.review.save", agentproto.BotReviewSettings{UpdatedAtMs: 6, Rules: []agentproto.BotReviewRule{{ID: "r1", Action: "sometimes"}}}, &ok), 400)
	call("agent.bots.arrange", agentproto.BotArrangeInput{Bots: []agentproto.BotPlace{{ID: bot.ID, Section: "Work", Order: 3}}}, nil)
	call("agent.bots.list", nil, &list)
	if len(list.Review.Rules) != 1 || list.TimeZone != "Europe/Paris" || !list.Bots[0].Primary || list.Bots[0].Section != "Work" {
		t.Fatalf("list = %+v", list)
	}
	var usage agentproto.BotUsageResult
	call("agent.bots.usage", nil, &usage)
	if len(usage.Days) != 7 || usage.Rows == nil {
		t.Fatalf("usage = %+v", usage)
	}
	var copied agentproto.BotView
	call("agent.bots.duplicate", agentproto.BotDuplicateInput{ID: bot.ID, Name: "Scout copy"}, &copied)
	call("agent.bots.delete", agentproto.BotIDInput{ID: copied.ID}, nil)

	if err := cl.Call(ctx, "agent.bots.new_chat", agentproto.BotIDInput{ID: bot.ID}, &ok); err != nil || !ok.OK {
		t.Fatalf("new_chat = %+v, %v", ok, err)
	}
	if err := cl.Call(ctx, "agent.bots.delete", agentproto.BotIDInput{ID: bot.ID}, &ok); err != nil || !ok.OK {
		t.Fatalf("delete = %+v, %v", ok, err)
	}
	waitFor("delete broadcast", func(evs []agentproto.BotListResult) bool {
		return len(evs) > 0 && len(evs[len(evs)-1].Bots) == 0
	})
	expectCode(cl.Call(ctx, "agent.bots.delete", agentproto.BotIDInput{ID: bot.ID}, &ok), 404)
	expectCode(cl.Call(ctx, "agent.bots.new_chat", agentproto.BotIDInput{}, &ok), 404)
}
