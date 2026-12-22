package main

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
)

// TestBotModeWithAgent: a bot has the modes of any chat, picked beside its agent
// and model, and saving only the mode leaves the agent alone.
func TestBotModeWithAgent(t *testing.T) {
	for name, scene := range map[string]func(*testing.T) *botsScene{
		"mac":   func(t *testing.T) *botsScene { return newBotsScene(t, 1060, 760, nil) },
		"phone": func(t *testing.T) *botsScene { return newPhoneBotsScene(t, nil) },
	} {
		t.Run(name, func(t *testing.T) {
			s := scene(t)
			var saved agentproto.BotUpsertInput
			s.gw.Handle("agent.bots.upsert", func(_ context.Context, _ string, params json.RawMessage) (any, error) {
				if err := json.Unmarshal(params, &saved); err != nil {
					return nil, err
				}
				view := s.team(nil)[0]
				view.RuntimeMode = *saved.RuntimeMode
				return view, nil
			})
			openDesktopBotChat(s.a, s.gw, s.tt, "", s.morning()[:1]...)
			tx := s.a.msg()
			e, _ := s.a.bots().Primary()
			s.a.botsUI().OpenAgent(e)
			s.frames(8)
			if !s.tt.HasText(tx.SchedTaskFieldRuntimeMode()) || !s.tt.HasText(tx.AgentSandboxFullAccess()) {
				t.Fatalf("no mode beside the agent: %q", s.tt.Texts())
			}
			s.shot(t, name+"-bot-mode")
			if err := s.tt.Click(tx.AgentSandboxFullAccess()); err != nil {
				t.Fatal(err)
			}
			s.frames(30)
			s.shot(t, name+"-bot-mode-open")
			if err := s.tt.Click(tx.AgentSandboxReadOnly()); err != nil {
				t.Fatal(err)
			}
			s.frames(30)
			if saved.ID != "" {
				t.Fatalf("a pick is a draft until Save: %+v", saved)
			}
			if !s.tt.HasText(tx.AgentSandboxReadOnly()) {
				t.Fatalf("the field does not name the mode picked: %q", s.tt.Texts())
			}
			s.shot(t, name+"-bot-mode-picked")
			clickNamed(t, s.tt, ui.RoleButton, tx.BotsSave())
			s.frames(30)
			if saved.ID != e.ID || saved.RuntimeMode == nil || *saved.RuntimeMode != agentproto.RuntimeModeReadOnly || saved.Profile != nil {
				t.Fatalf("saved %+v", saved)
			}
			if s.tt.HasText(tx.BotsAgentDesc(e.Name)) {
				t.Fatal("the dialog stays open")
			}
		})
	}
}
