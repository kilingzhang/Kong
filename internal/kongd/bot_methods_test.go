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
	"kong/internal/agentsvc/fake"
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
	// Without an agent of the test's own, the helper below would start the
	// Codex of the computer that runs the test. Its turn lasts until stopped.
	srv.agent.RegisterDriver(&recordingDriver{name: agentproto.EngineFake, hold: true, Driver: fake.NewDriverWithOptions(fake.Options{ComplianceMode: true, Service: srv.agent})})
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
	call("agent.bots.arrange", agentproto.BotArrangeInput{Bots: []agentproto.BotPlace{{ID: bot.ID, Section: "Work", Order: 3}}}, nil)
	call("agent.bots.list", nil, &list)
	if list.TimeZone != "Europe/Paris" || !list.Bots[0].Primary || list.Bots[0].Section != "Work" {
		t.Fatalf("list = %+v", list)
	}
	var usage agentproto.BotUsageResult
	call("agent.bots.usage", nil, &usage)
	if len(usage.Days) != 7 || usage.Rows == nil {
		t.Fatalf("usage = %+v", usage)
	}
	// What the bots know of the user, their guidance, what they said, and
	// their helpers.
	call("agent.bots.presence", agentproto.BotPresenceInput{ClientID: "mac", Platform: "darwin", Device: "Mac", Seq: 1, Here: true, Focused: true, Front: agentproto.UserFront{Subject: "session:sess-abcdef", Title: "Fix the build"}}, nil)
	call("agent.user.trace", agentproto.UserTraceInput{Traces: []agentproto.UserTrace{{Kind: agentproto.UserTraceRead, Subject: "session:sess-abcdef", Detail: "Fix the build", Device: "Mac"}}}, nil)
	expectCode(cl.Call(ctx, "agent.user.trace", agentproto.UserTraceInput{Traces: []agentproto.UserTrace{{Kind: "made_up", Subject: "session:x"}}}, &ok), 400)
	var attention agentproto.BotAttentionView
	call("agent.bots.attention.get", nil, &attention)
	if !strings.Contains(attention.Situation, "at Mac, on Fix the build") || len(attention.Traces) != 1 || attention.Traces[0].Kind != agentproto.UserTraceRead {
		t.Fatalf("attention = %+v", attention)
	}
	call("agent.bots.attention.set", agentproto.BotAttentionSetInput{Senses: agentproto.BotSenses{PaceOff: true}}, &attention)
	if !attention.Senses.PaceOff || attention.Senses.ActsOff {
		t.Fatalf("senses = %+v", attention.Senses)
	}
	call("agent.bots.attention.clear", nil, nil)
	var cleared agentproto.BotAttentionView
	call("agent.bots.attention.get", nil, &cleared)
	if len(cleared.Traces) != 0 {
		t.Fatalf("after clearing: %+v", cleared.Traces)
	}
	// What the user cares about: they put it there, and take it off for good.
	subject := "A garden that looks after itself"
	var care agentproto.Interest
	call("agent.bots.interests.save", agentproto.BotInterestSaveInput{Subject: &subject}, &care)
	expectCode(cl.Call(ctx, "agent.bots.interests.save", agentproto.BotInterestSaveInput{}, &ok), 400)
	expectCode(cl.Call(ctx, "agent.bots.interests.save", agentproto.BotInterestSaveInput{ID: "care-gone", Subject: &subject}, &ok), 400)
	expectCode(cl.Call(ctx, "agent.bots.interests.list", agentproto.BotInterestsInput{BotID: "bot_missing"}, &ok), 404)
	cares := func() (v agentproto.BotInterestsView) {
		call("agent.bots.interests.list", agentproto.BotInterestsInput{BotID: bot.ID}, &v)
		return v
	}
	if v := cares(); len(v.Interests) != 1 || v.Interests[0].ID != care.ID || v.Interests[0].Subject != subject || v.Interests[0].State != agentproto.InterestActive || v.Reader != bot.ID {
		t.Fatalf("what the user cares about = %+v", v)
	}
	call("agent.bots.interests.remove", agentproto.BotInterestRemoveInput{ID: care.ID}, nil)
	if v := cares(); len(v.Interests) != 0 {
		t.Fatalf("after taking it off: %+v", v)
	}
	// Another computer hears that it was taken off, so that it stays away there.
	var shared agentproto.InterestsNote
	call("agent.user.interests", nil, &shared)
	if len(shared.Interests) != 1 || shared.Interests[0].State != agentproto.InterestRemoved {
		t.Fatalf("shared = %+v", shared)
	}
	// What the bots work on of their own accord.
	var works agentproto.BotOwnWorkView
	call("agent.bots.own.list", nil, &works)
	if works.Work == nil || len(works.Work) != 0 {
		t.Fatalf("own work = %+v", works)
	}
	expectCode(cl.Call(ctx, "agent.bots.own.list", agentproto.BotOwnWorkInput{BotID: "bot_missing"}, &ok), 404)
	call("agent.bots.attention.set", agentproto.BotAttentionSetInput{Senses: agentproto.BotSenses{WordsOff: true}}, &attention)
	expectCode(cl.Call(ctx, "agent.bots.interests.read", nil, &ok), 400)
	var words agentproto.UserWordsResult
	call("agent.user.words", agentproto.UserWordsInput{}, &words)
	if len(words.Words) != 0 || !cares().Off {
		t.Fatalf("switched off, and yet %+v", words)
	}
	call("agent.bots.attention.set", agentproto.BotAttentionSetInput{}, &attention)
	var guidance agentproto.BotGuidance
	call("agent.bots.guidance.get", nil, &guidance)
	if guidance.Text == "" || guidance.Edited {
		t.Fatalf("guidance = %+v", guidance)
	}
	call("agent.bots.guidance.set", agentproto.BotGuidanceSetInput{Text: "Tell me only what is broken."}, &guidance)
	if guidance.Text != "Tell me only what is broken." || !guidance.Edited {
		t.Fatalf("guidance after the change = %+v", guidance)
	}
	var sayings struct {
		Sayings []agentproto.BotSayingView `json:"sayings"`
	}
	call("agent.bots.sayings.list", agentproto.BotSayingsInput{BotID: bot.ID}, &sayings)
	expectCode(cl.Call(ctx, "agent.bots.sayings.react", agentproto.BotSayingReactInput{BotID: bot.ID, ID: "say-gone", Taken: agentproto.BotTakenUseful}, &ok), 400)
	var helpers struct {
		Helpers []agentproto.BotHelperView `json:"helpers"`
	}
	// The webhook above started the routine in a helper.
	call("agent.bots.work.list", agentproto.BotHelpersInput{BotID: bot.ID}, &helpers)
	if len(sayings.Sayings) != 0 || len(helpers.Helpers) != 1 || helpers.Helpers[0].About != "Deploys" || helpers.Helpers[0].Answer != agentproto.BotHelperAnswerNone {
		t.Fatalf("sayings %+v and helpers %+v", sayings.Sayings, helpers.Helpers)
	}
	expectCode(cl.Call(ctx, "agent.bots.work.stop", agentproto.BotHelperStopInput{BotID: bot.ID, ID: "sess-gone"}, &ok), 400)
	expectCode(cl.Call(ctx, "agent.bots.work.tell", agentproto.BotHelperTellInput{BotID: bot.ID, ID: "sess-gone", Text: "Stop at ten."}, &ok), 400)
	stopped := helpers.Helpers[0].ID
	call("agent.bots.work.stop", agentproto.BotHelperStopInput{BotID: bot.ID, ID: stopped}, nil)
	helpers.Helpers = nil
	call("agent.bots.work.list", nil, &helpers)
	if len(helpers.Helpers) != 0 {
		t.Fatalf("after stopping it: %+v", helpers.Helpers)
	}
	var digest struct {
		Digest *agentproto.SessionDigest `json:"digest"`
	}
	call("agent.session.digest.put", agentproto.SessionDigest{SessionID: list.Bots[0].ChatSessionID, Text: "Talk about the release.", Position: 4}, nil)
	call("agent.session.digest.get", agentproto.SessionDigestInput{SessionID: list.Bots[0].ChatSessionID}, &digest)
	if digest.Digest == nil || digest.Digest.Text != "Talk about the release." || digest.Digest.Position != 4 {
		t.Fatalf("digest = %+v", digest.Digest)
	}
	var talks agentproto.BotView
	call("agent.bots.upsert", map[string]any{"id": bot.ID, "talk_effort": "medium"}, &talks)
	if talks.TalkEffort != "medium" {
		t.Fatalf("talk effort = %q", talks.TalkEffort)
	}
	expectCode(cl.Call(ctx, "agent.bots.upsert", map[string]any{"id": bot.ID, "talk_effort": "enormous"}, &talks), 400)
	call("agent.bots.upsert", map[string]any{"id": bot.ID, "own_effort": "low"}, &talks)
	if talks.OwnEffort != "low" {
		t.Fatalf("own effort = %q", talks.OwnEffort)
	}
	expectCode(cl.Call(ctx, "agent.bots.upsert", map[string]any{"id": bot.ID, "own_effort": "enormous"}, &talks), 400)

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
