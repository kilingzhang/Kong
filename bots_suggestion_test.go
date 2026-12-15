//go:build !ios && !android

package main

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/ui/chat"
)

// offersReply puts a next message for the user in the main Bot's field, after
// a chat whose last answer began with a hook of the model.
func (s *botsScene) offersReply(t *testing.T, ask, answer, text string) *chat.PaneView {
	t.Helper()
	s.a.prefs.Developer.PromptSuggestions = true
	hook := agentproto.TurnItem{ID: "t3-hook", Kind: "hook", Status: "completed", Source: "hook_run", ToolName: "sessionStart", StartedAtMs: s.at(10, 0)}
	openDesktopBotChat(s.a, s.gw, s.tt, "", append(s.morning(), agentproto.HydrateTurn{TurnID: "t3", Status: "completed", Items: []agentproto.TurnItem{
		userWrites("t3-user", ask, s.at(10, 0)), hook, botNotes("t3-note", "One moment.", s.at(10, 0)), botSays("t3-last", answer, s.at(10, 1)),
	}})...)
	blk := s.a.wsCtrl().EnsureLayout().BotChatBlock()
	sv := s.a.chatCtrl().State.EnsureSessionView(blk.SessionID)
	sv.PromptSuggestion = &agentproto.PromptSuggestion{TurnID: "t3", Text: text}
	s.frames(4)
	return s.a.chatCtrl().State.EnsurePaneView(blk.ID)
}

// TestBotChatSuggestionHasAButton takes the suggestion in the field of a Bot's
// chat with a click, on the Mac and on the phone.
func TestBotChatSuggestionHasAButton(t *testing.T) {
	take := func(t *testing.T, s *botsScene, pv *chat.PaneView, text string, finger bool) {
		t.Helper()
		accept := s.a.msg().AgentPromptSuggestionAcceptAction()
		btn, ok := s.tt.AccessByRole(ui.RoleButton, accept)
		if !ok {
			t.Fatalf("no button takes the suggestion; texts=%v", s.tt.Texts())
		}
		if finger && btn.Bounds.H < 44 {
			t.Fatalf("the button is too small for a finger: %+v", btn.Bounds)
		}
		clickNamed(t, s.tt, ui.RoleButton, accept)
		s.frames(3)
		if pv.Draft != text || !pv.CompFocus.ComposerFocused {
			t.Fatalf("the suggestion should be in the focused field: draft=%q focused=%v", pv.Draft, pv.CompFocus.ComposerFocused)
		}
		if _, ok := s.tt.AccessByRole(ui.RoleButton, accept); ok {
			t.Fatal("the button should go once the suggestion is taken")
		}
		if _, ok := s.tt.AccessByRole(ui.RoleButton, s.a.msg().AgentSend()); !ok {
			t.Fatal("the taken suggestion should be ready to send")
		}
	}
	noHook := func(t *testing.T, s *botsScene) {
		t.Helper()
		if s.tt.HasText(s.a.msg().AgentStepHookDoneFmt("sessionStart")) {
			t.Fatalf("a Bot's chat shows no hooks; texts=%v", s.tt.Texts())
		}
		if !s.tt.HasText("One moment.") {
			t.Fatalf("a hook should not hide what the Bot says first; texts=%v", s.tt.Texts())
		}
	}
	t.Run("mac", func(t *testing.T) {
		s := newBotsScene(t, 1060, 640, nil)
		text := "What is on my calendar today?"
		pv := s.offersReply(t, "Are you there?", "I'm here. What do you need?", text)
		noHook(t, s)
		s.shot(t, "15-suggestion")
		take(t, s, pv, text, false)
		s.shot(t, "15-suggestion-taken")
	})
	t.Run("phone", func(t *testing.T) {
		s := newPhoneBotsScene(t, nil)
		text := "帮我看看今天有什么安排"
		pv := s.offersReply(t, "在吗", "在，有什么事直接说。", text)
		noHook(t, s)
		s.shot(t, "phone-11-suggestion")
		take(t, s, pv, text, true)
		s.shot(t, "phone-11-suggestion-taken")
	})
	t.Run("phone-long", func(t *testing.T) {
		s := newPhoneBotsScene(t, nil)
		s.a.prefs.Interface.Language = "en"
		text := "Check whether the landlord has answered about the window and put the visit in my calendar"
		pv := s.offersReply(t, "Are you there?", "I'm here. What do you need?", text)
		s.shot(t, "phone-12-suggestion-long")
		take(t, s, pv, text, true)
		s.shot(t, "phone-12-suggestion-long-taken")
	})
	t.Run("typing", func(t *testing.T) {
		s := newPhoneBotsScene(t, nil)
		pv := s.offersReply(t, "在吗", "在，有什么事直接说。", "帮我看看今天有什么安排")
		pv.Draft = "你好"
		s.frames(3)
		if _, ok := s.tt.AccessByRole(ui.RoleButton, s.a.msg().AgentPromptSuggestionAcceptAction()); ok {
			t.Fatal("writing something else should put the suggestion away")
		}
	})
}
