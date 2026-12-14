//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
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

	var bot agentproto.BotView
	if err := cl.Call(ctx, "agent.bots.upsert", agentproto.BotUpsertInput{
		Name:        "Scout",
		Role:        "Watches CI",
		Profile:     agentproto.NewUserSelectionProfile(agentproto.EngineFake, "", "", ""),
		RuntimeMode: agentproto.RuntimeModeWorkspaceWrite,
		DecidesFor:  agentproto.BotDecidesOwnWork,
		QuietHours:  agentproto.DefaultBotQuietHours(),
		Enabled:     true,
	}, &bot); err != nil {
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
	expectCode(cl.Call(ctx, "agent.bots.upsert", agentproto.BotUpsertInput{
		Name: "scout", Profile: agentproto.NewUserSelectionProfile(agentproto.EngineFake, "", "", ""), Enabled: true,
	}, &dup), 409)

	var instr agentproto.BotInstructionsResult
	if err := cl.Call(ctx, "agent.bots.instructions.get", agentproto.BotIDInput{ID: bot.ID}, &instr); err != nil || instr.Revision != 1 {
		t.Fatalf("instructions.get = %+v, %v", instr, err)
	}
	var rev agentproto.BotRevisionResult
	if err := cl.Call(ctx, "agent.bots.instructions.save", agentproto.BotFileSaveInput{ID: bot.ID, Text: "# Scout\n\nWatch CI.", BaseRevision: 1}, &rev); err != nil || rev.Revision != 2 {
		t.Fatalf("instructions.save = %+v, %v", rev, err)
	}
	expectCode(cl.Call(ctx, "agent.bots.instructions.save", agentproto.BotFileSaveInput{ID: bot.ID, Text: "stale", BaseRevision: 1}, &rev), 409)

	var ok struct {
		OK bool `json:"ok"`
	}
	// The user, or the assistant for them, adds a watch item, which gives the
	// bot its heartbeat; then removes it.
	expectCode(cl.Call(ctx, "agent.bots.watch.add", agentproto.BotWatchAddInput{Text: "CI on main turns red"}, &ok), 400)
	expectCode(cl.Call(ctx, "agent.bots.watch.add", agentproto.BotWatchAddInput{ID: "bot_missing", Text: "CI on main turns red"}, &ok), 404)
	expectCode(cl.Call(ctx, "agent.bots.watch.add", agentproto.BotWatchAddInput{ID: bot.ID, Text: "CI on main turns red", EveryMinutes: 5}, &ok), 400)
	if err := cl.Call(ctx, "agent.bots.watch.add", agentproto.BotWatchAddInput{ID: bot.ID, Text: "CI on main turns red", EveryMinutes: 60}, &ok); err != nil || !ok.OK {
		t.Fatalf("watch.add = %+v, %v", ok, err)
	}
	var watched agentproto.BotListResult
	if err := cl.Call(ctx, "agent.bots.list", nil, &watched); err != nil || len(watched.Bots) != 1 || len(watched.Bots[0].Watch) != 1 || watched.Bots[0].HeartbeatTaskID == "" {
		t.Fatalf("list after watch.add = %+v, %v; want the item and a heartbeat", watched, err)
	}
	if w := watched.Bots[0].Watch[0]; w.Text != "CI on main turns red" || w.EveryMinutes != 60 {
		t.Fatalf("watch item = %+v", w)
	}
	itemID := watched.Bots[0].Watch[0].ID
	expectCode(cl.Call(ctx, "agent.bots.watch.remove", agentproto.BotWatchRemoveInput{ID: bot.ID}, &ok), 400)
	expectCode(cl.Call(ctx, "agent.bots.watch.remove", agentproto.BotWatchRemoveInput{ID: "bot_missing", ItemID: itemID}, &ok), 404)
	if err := cl.Call(ctx, "agent.bots.watch.remove", agentproto.BotWatchRemoveInput{ID: bot.ID, ItemID: itemID}, &ok); err != nil || !ok.OK {
		t.Fatalf("watch.remove = %+v, %v", ok, err)
	}
	expectCode(cl.Call(ctx, "agent.bots.watch.remove", agentproto.BotWatchRemoveInput{ID: bot.ID, ItemID: itemID}, &ok), 400)
	waitFor("watch removal broadcast", func(evs []agentproto.BotListResult) bool {
		last := evs[len(evs)-1]
		return len(last.Bots) == 1 && len(last.Bots[0].Watch) == 0 && last.Bots[0].HeartbeatTaskID != ""
	})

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
	expectCode(cl.Call(ctx, "agent.bots.instructions.get", agentproto.BotIDInput{}, &instr), 400)
}

// TestScheduleSaveRiskConfirmsForBotsUnlessTheUserAsked checks that a bot
// chat or its work must ask before saving a scheduled task, except in a bot
// chat turn the user directs, while other sessions save as before.
func TestScheduleSaveRiskConfirmsForBotsUnlessTheUserAsked(t *testing.T) {
	chat := &agentproto.Session{ID: "chat", BotID: "b1", Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindBot}}
	work := &agentproto.Session{ID: "work", BotID: "b1"}
	cases := []struct {
		name     string
		sess     *agentproto.Session
		directed bool
		want     agentproto.CapabilityRisk
	}{
		{"no session", nil, false, agentproto.CapabilityRiskWrite},
		{"ordinary session", &agentproto.Session{ID: "s1"}, true, agentproto.CapabilityRiskWrite},
		{"bot chat, user turn", chat, true, agentproto.CapabilityRiskWrite},
		{"bot chat, routine turn", chat, false, agentproto.CapabilityRiskConfirm},
		{"bot work, user turn", work, true, agentproto.CapabilityRiskConfirm},
	}
	for _, tc := range cases {
		directed := tc.directed
		risk := scheduleSaveRisk(func(string) bool { return directed })
		if got := risk(tc.sess, nil); got != tc.want {
			t.Errorf("%s: risk = %q, want %q", tc.name, got, tc.want)
		}
	}
}
