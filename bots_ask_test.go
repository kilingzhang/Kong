//go:build !ios && !android

package main

import (
	"context"
	"encoding/json"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/ui/kit"
)

// botAnswers collects what the app answers the cards of a Bot with.
func (s *botsScene) botAnswers() chan agentproto.RequestDecision {
	got := make(chan agentproto.RequestDecision, 8)
	s.gw.Handle("agent.request.respond", func(_ context.Context, _ string, params json.RawMessage) (any, error) {
		var in struct {
			Decision agentproto.RequestDecision `json:"decision"`
		}
		if err := json.Unmarshal(params, &in); err != nil {
			return nil, err
		}
		got <- in.Decision
		return map[string]any{}, nil
	})
	return got
}

func (s *botsScene) click(t *testing.T, label string) {
	t.Helper()
	if err := s.tt.Click(label); err != nil {
		t.Fatalf("%v in %q", err, s.tt.Texts())
	}
	s.frames(2)
}

func wantBotAnswer(t *testing.T, got chan agentproto.RequestDecision, want agentproto.RequestDecision) {
	t.Helper()
	want.HandlerAttribution = "user"
	select {
	case d := <-got:
		if len(d.Answers) == 0 {
			d.Answers = nil
		}
		if !reflect.DeepEqual(d, want) {
			t.Fatalf("answer = %+v, want %+v", d, want)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("no answer, want %+v", want)
	}
}

// TestBotAsksInTheChat answers what a Bot leaves to the user right in the
// conversation, on the Mac and on the phone.
func TestBotAsksInTheChat(t *testing.T) {
	for name, scene := range map[string]func(*testing.T) *botsScene{
		"mac":   func(t *testing.T) *botsScene { return newBotsScene(t, 1060, 900, nil) },
		"phone": func(t *testing.T) *botsScene { return newPhoneBotsScene(t, nil) },
	} {
		t.Run(name, func(t *testing.T) {
			s := scene(t)
			openDesktopBotChat(s.a, s.gw, s.tt, "", s.morning()[:1]...)
			got, tx := s.botAnswers(), s.a.msg()
			yes, no := agentproto.RequestDecision{Action: "accept"}, agentproto.RequestDecision{Action: "decline"}
			always, never := yes, no
			always.AlwaysAllow, never.NeverAllow = true, true

			command := agentproto.PendingRequest{ID: "cmd", Kind: agentproto.PendingRequestCommandExecution, Command: "git push origin main", Review: &agentproto.RequestReview{
				Title: "Push 3 commits", Why: "A push to main publishes it.", Rule: "Push to the main branch",
				Warnings: []string{agentproto.BotReviewCannotUndo, agentproto.BotReviewSharesData},
			}}
			mail := agentproto.PendingRequest{ID: "mail", Kind: agentproto.PendingRequestMcpElicitation, ServerName: "gmail", ToolName: "send_email", ToolArguments: `{"subject":"Receipt"}`, Review: &agentproto.RequestReview{
				Title: "Email the receipt to finance", AskRuleID: "r1", AskRule: "send any email",
			}}
			computer := agentproto.PendingRequest{ID: "exec", Kind: agentproto.PendingRequestDynamicToolCall, ServerName: "kong-ctrlmcp", ToolNamespace: "kong-ctrlmcp", ToolName: "remote_exec", ToolArguments: `{"command":["df","-h"]}`,
				Review: &agentproto.RequestReview{Title: tx.BotsComputerAsk("Sam's laptop"), Computer: &agentproto.ReviewComputer{ID: "laptop", Name: "Sam's laptop"}}}
			deletes := agentproto.PendingRequest{ID: "del", Kind: agentproto.PendingRequestPermissions, ServerName: "kong-ctrlmcp", ToolNamespace: "kong-ctrlmcp", ToolName: "session_delete", ToolArguments: `{"session_ids":["sess-1"]}`}
			s.asks(command, computer)
			s.shot(t, "asks-"+name)
			// A card is for the user to decide, so it stands on their side.
			said, _ := s.tt.Find("Good morning. Two things need you today.")
			if card, ok := s.tt.Find("Push 3 commits"); !ok || name == "mac" && card.X < said.X+100 {
				t.Fatalf("the card starts at %v, what the Bot says at %v", card.X, said.X)
			}
			for _, step := range []struct {
				card    agentproto.PendingRequest
				shows   []string
				answers map[string]agentproto.RequestDecision
			}{
				{command, []string{"Push 3 commits", "A push to main publishes it.", "git push origin main", tx.BotsReviewCannotUndo(), tx.BotsReviewSharesData(), tx.BotsReviewAlwaysSaves("Push to the main branch")},
					map[string]agentproto.RequestDecision{tx.AgentReqAllowOnce(): yes, tx.BotsReviewAlwaysAllow(): always, tx.BotsReviewSkip(): no}},
				{mail, []string{"gmail · send_email", "Receipt", tx.BotsReviewStoppedByRule("send any email")},
					map[string]agentproto.RequestDecision{tx.BotsReviewAllow(): yes, tx.BotsReviewNotNow(): no}},
				{computer, []string{tx.BotsComputerAsk("Sam's laptop"), tx.BotsComputerAskNote()},
					map[string]agentproto.RequestDecision{tx.AgentReqAllowOnce(): yes, tx.BotsReviewAlwaysAllow(): always, tx.BotsReviewDenyOnce(): no, tx.BotsReviewNever(): never}},
				{deletes, []string{tx.CtrlConfirmDeleteSessionsTitleFmt(1), "sess-1"},
					map[string]agentproto.RequestDecision{tx.BotsReviewAllow(): yes, tx.BotsReviewDeny(): no}},
			} {
				for label, want := range step.answers {
					s.asks(step.card)
					for _, text := range step.shows {
						if !s.tt.HasText(text) {
							t.Errorf("%s: missing %q in %q", step.card.ID, text, s.tt.Texts())
						}
					}
					s.click(t, label)
					wantBotAnswer(t, got, want)
				}
			}
		})
	}
}

// TestBotQuestionInTheChat sends an answer with one tap, and several with a
// button. The input below stays free for the user's own words.
func TestBotQuestionInTheChat(t *testing.T) {
	for name, scene := range map[string]func(*testing.T) *botsScene{
		"mac":   func(t *testing.T) *botsScene { return newBotsScene(t, 1060, 900, nil) },
		"phone": func(t *testing.T) *botsScene { return newPhoneBotsScene(t, nil) },
	} {
		t.Run(name, func(t *testing.T) {
			s := scene(t)
			openDesktopBotChat(s.a, s.gw, s.tt, "", s.morning()[:1]...)
			got, tx := s.botAnswers(), s.a.msg()
			when := agentproto.PendingQuestion{ID: "when", Question: "When should you meet Mira?", Options: []agentproto.PendingQuestionOption{{Label: "At 3"}, {Label: "At 5"}}}
			bring := agentproto.PendingQuestion{ID: "bring", Question: "What should I ask Mira to bring?", IsMultiSelect: true, Options: []agentproto.PendingQuestionOption{
				{Label: "The keys", Description: "So you can get into the flat before the movers come."}, {Label: "The contract", Description: "You both have to sign page four."}, {Label: "Nothing", Description: "I only confirm the time."}}}
			one := agentproto.PendingRequest{ID: "one", Kind: agentproto.PendingRequestUserInput, Questions: []agentproto.PendingQuestion{when}}

			s.asks(one)
			if s.tt.HasText(tx.AgentSubmit()) || !s.tt.HasText(tx.BotsAskWriteInstead()) {
				t.Fatalf("one question needs no button to send: %q", s.tt.Texts())
			}
			s.click(t, "At 5")
			wantBotAnswer(t, got, agentproto.RequestDecision{Action: "accept", Answers: map[string][]string{"when": {"At 5"}}})
			s.asks(one)
			s.click(t, tx.AgentSkip())
			wantBotAnswer(t, got, agentproto.RequestDecision{Action: "decline"})

			s.asks(agentproto.PendingRequest{ID: "two", Kind: agentproto.PendingRequestUserInput, Questions: []agentproto.PendingQuestion{when, bring}})
			s.click(t, "At 3")
			s.click(t, "At 5")
			_ = s.tt.Click(tx.AgentSubmit())
			select {
			case d := <-got:
				t.Fatalf("sent before every question has an answer: %+v", d)
			case <-time.After(50 * time.Millisecond):
			}
			s.click(t, "The keys")
			s.click(t, "Nothing")
			s.click(t, "The contract")
			s.click(t, "Nothing")
			s.shot(t, "asks-question-"+name)
			s.click(t, tx.AgentSubmit())
			wantBotAnswer(t, got, agentproto.RequestDecision{Action: "accept", Answers: map[string][]string{"when": {"At 5"}, "bring": {"The keys", "The contract"}}})

			s.asks(agentproto.PendingRequest{ID: "open", Kind: agentproto.PendingRequestUserInput, Questions: []agentproto.PendingQuestion{{ID: "q", Question: "What is the flat's address?"}}})
			if !s.tt.HasText(tx.BotsAskWrite()) {
				t.Fatalf("an open question says where to answer: %q", s.tt.Texts())
			}
			sent := make(chan string, 1)
			s.gw.Handle("agent.turn.start", func(_ context.Context, _ string, params json.RawMessage) (any, error) {
				select {
				case sent <- string(params):
				default:
				}
				return map[string]any{"turn_id": "t9"}, nil
			})
			clickNamed(t, s.tt, ui.RoleTextField, tx.BotsMessagePlaceholder("Assistant"))
			s.tt.Type("Rua Nova 12")
			s.frames(2)
			if name == "phone" { // its Enter key begins a new line
				clickNamed(t, s.tt, ui.RoleButton, tx.AgentSend())
			} else {
				s.tt.Key(0, ui.KeyEnter)
			}
			s.frames(2)
			select {
			case raw := <-sent:
				if !strings.Contains(raw, "Rua Nova 12") {
					t.Fatalf("sent %s", raw)
				}
			case <-time.After(3 * time.Second):
				t.Fatalf("the input does not send while a question is open: %q", s.tt.Texts())
			}
		})
	}
}

// seedBotWork adds work that the Bot does elsewhere: one piece that runs, one
// that has just ended, and one that shows an open question.
func seedBotWork(a *app) []string {
	titles := []string{"Read forty pages", "Finish check-in quietly", "Complete check-in report"}
	idx := a.chatCtrl().State.Index
	project := idx.Sessions[0].ProjectID
	for i, title := range titles {
		sess := agentproto.Session{
			ID: kit.QualifyServerEntityID(localServerID, "work-"+strconv.Itoa(i)), ProjectID: project, Title: title, Status: "idle", BotID: "b1", HasUnread: true,
			UserSelection: agentproto.ExecutionProfile{Driver: agentproto.EngineCodex}, UpdatedAt: time.Now().UnixMilli(),
		}
		switch i {
		case 0:
			sess.Status = "running"
		case 2:
			sess.PendingCount, sess.PendingApprovalCount = 1, 1
			a.chatCtrl().State.EnsureSessionView(sess.ID).PendingRequests = []agentproto.PendingRequest{{ID: "req-1", SessionID: sess.ID, Kind: agentproto.PendingRequestCommandExecution, Command: "true"}}
		}
		idx.Sessions = append(idx.Sessions, sess)
	}
	a.gwMgr().RecordLocalAgentIndex(agentproto.IndexSnapshot{Revision: 3, Projects: idx.Projects, Sessions: idx.Sessions})
	return titles
}

// TestBotWorkIsInNoList keeps what a Bot does elsewhere out of every list of
// sessions. The Bot looks after it.
func TestBotWorkIsInNoList(t *testing.T) {
	absent := func(t *testing.T, tt *ui.Tester, where string, titles []string) {
		t.Helper()
		if !tt.HasText("Fix the release script") {
			t.Fatalf("%s does not list the user's own session: %q", where, tt.Texts())
		}
		for _, title := range titles {
			if tt.HasText(title) {
				t.Errorf("%s lists a Bot's work %q", where, title)
			}
		}
	}
	t.Run("mac", func(t *testing.T) {
		a, gw, tt, _ := newBotsDesktopTestApp(t)
		seedPhoneBots(a, gw, testAssistant())
		titles := seedBotWork(a)
		tt.Frame()
		tt.Frame()
		absent(t, tt, "the sidebar", titles)
	})
	t.Run("phone", func(t *testing.T) {
		a, gw, tt, tx := newMobileHomeTestApp(t)
		seedPhoneBots(a, gw, testAssistant())
		idx := a.chatCtrl().State.Index
		idx.Sessions[0].HasUnread = true
		titles := seedBotWork(a)
		a.wsCtrl().PhoneShell.TabAutoSeeded = true
		tt.Frame()
		for _, tab := range []string{tx.MobileTabPulse(), tx.MobileTabSessions()} {
			clickNamed(t, tt, ui.RoleTab, tab)
			absent(t, tt, tab, titles)
		}
	})
}
