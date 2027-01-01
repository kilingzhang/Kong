//go:build !ios && !android

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/agentsvc/flow"
	"kong/locales"
)

// serveFlowChats has the test gateway start a Workflow with a message, as the
// computer of a chat does: in a new chat, and in one that goes on.
func serveFlowChats(a *app, gw *FakeGateway, h *flowHome) {
	message := func(clientID, text, source string) agentproto.FlowMessage {
		h.clock += 1_000
		return agentproto.FlowMessage{TurnID: "msg-" + clientID, Item: agentproto.TurnItem{
			ID: "msg-" + clientID, Kind: "user", Status: "completed", Text: text, Source: source, ClientMessageID: clientID, StartedAtMs: h.clock, CompletedAtMs: h.clock,
		}}
	}
	begin := func(sess agentproto.Session, projectID, words string, in agentproto.FlowBegin) (agentproto.Flow, error) {
		in.Owner, _ = sess.FlowOwner()
		in.From, in.ProjectID, in.Wanted = sess.ID, projectID, words
		return h.begin(in)
	}
	gw.Handle("agent.session.create", func(_ context.Context, _ string, raw json.RawMessage) (any, error) {
		h.mu.Lock()
		defer h.mu.Unlock()
		var in struct {
			ProjectID   string                `json:"project_id"`
			Title       string                `json:"title"`
			Workflow    *agentproto.FlowBegin `json:"workflow"`
			Issue       *agentproto.IssueRef  `json:"issue"`
			Talk        agentproto.FlowTalk   `json:"flow_talk"`
			InitialTurn struct {
				Prompt string `json:"prompt"`
			} `json:"initial_turn"`
		}
		if err := json.Unmarshal(raw, &in); err != nil {
			return nil, err
		}
		h.calls = append(h.calls, "session.create "+string(raw))
		if in.Workflow == nil && in.Talk.About == "" {
			return nil, errors.New("this computer only makes chats that start a Workflow or are about one")
		}
		if h.refuse != nil {
			return nil, h.refuse
		}
		h.chats++
		sess := agentproto.Session{
			ID: fmt.Sprintf("sess-new-%d", h.chats), ProjectID: in.ProjectID, Title: in.Title, Status: "idle", MessageCount: 1, UpdatedAt: time.Now().UnixMilli(),
			UserSelection: agentproto.ExecutionProfile{Driver: agentproto.EngineCodex}, Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindRoot},
		}
		if in.Issue != nil {
			sess.Issue = &agentproto.IssueBinding{IssueRef: *in.Issue}
		}
		if sess.Talk = in.Talk; in.Workflow == nil {
			// Its agent is at work on the first message.
			sess.Status = "running"
			snap := a.chatCtrl().State.Index
			snap.Sessions = append(slices.Clone(snap.Sessions), sess)
			snap.Revision++
			return map[string]any{"session": sess, "index": snap, "attached": true, "turn_started": true, "turn_id": "turn-1"}, nil
		}
		f, err := begin(sess, in.ProjectID, in.InitialTurn.Prompt, *in.Workflow)
		if err != nil {
			return nil, err
		}
		snap := a.chatCtrl().State.Index
		snap.Sessions = append(slices.Clone(snap.Sessions), sess)
		snap.Revision++
		return map[string]any{"session": sess, "index": snap, "flow": f, "message": message(in.Workflow.Change, in.InitialTurn.Prompt, agentproto.TurnItemSourceFlowStart)}, nil
	})
	gw.Handle("agent.flow.begin_in_chat", func(_ context.Context, _ string, raw json.RawMessage) (any, error) {
		h.mu.Lock()
		defer h.mu.Unlock()
		var in struct {
			SessionID       string               `json:"session_id"`
			ClientMessageID string               `json:"client_message_id"`
			Workflow        agentproto.FlowBegin `json:"workflow"`
			Message         struct {
				Prompt string `json:"prompt"`
			} `json:"message"`
		}
		if err := json.Unmarshal(raw, &in); err != nil {
			return nil, err
		}
		h.calls = append(h.calls, "flow.begin_in_chat "+string(raw))
		sess, ok := a.chatCtrl().AgentFindSession(in.SessionID)
		if !ok {
			return nil, errors.New("no such chat")
		}
		f, err := begin(sess, sess.ProjectID, in.Message.Prompt, in.Workflow)
		return agentproto.FlowChatOutput{Session: sess, Flow: f, Message: message(in.ClientMessageID, in.Message.Prompt, agentproto.TurnItemSourceFlowStart)}, err
	})
	gw.Handle("agent.flow.answer_in_chat", func(_ context.Context, _ string, raw json.RawMessage) (any, error) {
		h.mu.Lock()
		defer h.mu.Unlock()
		var in struct {
			SessionID       string                      `json:"session_id"`
			ClientMessageID string                      `json:"client_message_id"`
			Answer          agentproto.FlowAnswerInChat `json:"answer"`
			Message         struct {
				Prompt string `json:"prompt"`
			} `json:"message"`
		}
		if err := json.Unmarshal(raw, &in); err != nil {
			return nil, err
		}
		h.calls = append(h.calls, "flow.answer_in_chat "+string(raw))
		if h.refuse != nil {
			return nil, h.refuse
		}
		sess, _ := a.chatCtrl().AgentFindSession(in.SessionID)
		in.Answer.Act.Text = in.Message.Prompt
		if err := h.act(in.Answer.Act); err != nil {
			return nil, err
		}
		return agentproto.FlowChatOutput{Session: sess, Flow: h.view(in.Answer.Act.Flow), Message: message(in.ClientMessageID, in.Message.Prompt, agentproto.TurnItemSourceFlowAnswer)}, nil
	})
}

// onlyRun is the ID of the one run there is.
func (h *flowHome) onlyRun(t *testing.T) string {
	t.Helper()
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.runs) != 1 {
		t.Fatalf("there are %d runs", len(h.runs))
	}
	for id := range h.runs {
		return id
	}
	return ""
}

// TestAChatHandsWorkToAWorkflow starts a Workflow from the message box of a
// chat, follows the run on the line over the message box, answers what it
// asks there, and goes to its canvas (docs/specs/workflows.md 7).
func TestAChatHandsWorkToAWorkflow(t *testing.T) {
	a, gw, tt, tx := newBotsDesktopTestApp(t)
	flows := serveFlows(gw)
	serveFlowChats(a, gw, flows)
	seedPhoneBots(a, gw, testAssistant())
	flows.tell = func(s agentproto.FlowSummary) {
		raw, _ := json.Marshal(s)
		if !a.chatCtrl().HandleAgentServerEvent("agent_flow_changed", raw) {
			t.Error("the app did not take the change of the run")
		}
	}
	settleTasks(tt)
	a.chatCtrl().BindActivePaneToSession("sess-1")
	settleTasks(tt)
	layout := a.wsCtrl().EnsureLayout
	line := tx.FlowTitle() + " " + tx.FlowWordDevelopment()
	if flowButtonShows(tt, line) {
		t.Fatalf("a chat with no run shows a Workflow: %v", tt.Texts())
	}

	// /workflow in the message box puts the Workflow on: the box says which one
	// and what to write, and the message starts it.
	pane := a.chatCtrl().State.Panes[layout().ActiveWindow().FocusedBlockID]
	box := pane.ComposerPlace()
	tt.ClickAt(ui.Point{X: box.X + box.W/2, Y: box.Y + box.H/3})
	settleTasks(tt)
	tt.Type("/workflow")
	settleTasks(tt)
	shotTasks(tt, "root-chat-command")
	tt.Key(0, ui.KeyEnter)
	waitTasks(t, tt, "the Workflow in the message box", func() bool {
		return pane.Flow.On && pane.Draft == "" && tt.HasText(tx.FlowWordDevelopment()) && tt.HasText(tx.FlowBoxPlaceholder(tx.FlowWordDevelopment()))
	})
	tt.Type("Sign in with a passkey")
	settleTasks(tt)
	shotTasks(tt, "root-chat-hand-over")
	tt.Key(0, ui.KeyEnter)
	began := flows.wait(t, "flow.begin_in_chat")
	for _, want := range []string{`"session_id":"sess-1"`, `"template":"` + flow.BuiltInDevelopment + `"`, `"prompt":"Sign in with a passkey"`} {
		if !strings.Contains(began, want) {
			t.Fatalf("the start lacks %s: %s", want, began)
		}
	}

	// The chat keeps the message and goes on with its own agent, and the run is
	// a line over the message box.
	waitTasks(t, tt, "the line of the run", func() bool { return flowButtonShows(tt, line) })
	if layout().Side() != "" || flowButtonShows(tt, tx.FlowPhoneCanvas()) || !tt.HasText("Sign in with a passkey") || pane.Flow.On {
		t.Fatalf("after the start the app is on %q, the Workflow on=%v: %v", layout().Side(), pane.Flow.On, tt.Texts())
	}
	id := flows.onlyRun(t)
	shotTasks(tt, "root-chat-line")

	// The plan is written and the run asks: the answers are on the line.
	flows.finish(t, id, "Two items.")
	waitTasks(t, tt, "the question", func() bool { return flowButtonShows(tt, tx.FlowYesPlan()) })
	shotTasks(tt, "root-chat-asks")
	clickNamed(t, tt, ui.RoleButton, tx.FlowYesPlan())
	if act := flows.wait(t, "flow.act"); !strings.Contains(act, `"do":"answer"`) || !strings.Contains(act, `"node":"agree"`) {
		t.Fatalf("the answer sent %s", act)
	}
	waitTasks(t, tt, "the work after the answer", func() bool { return !flowButtonShows(tt, tx.FlowYesPlan()) })

	// The line opens to the map and the nodes, and the map leads to the
	// canvas of the run, with the way back to the chat.
	clickNamed(t, tt, ui.RoleButton, line)
	waitTasks(t, tt, "the opened line", func() bool {
		return flowButtonShows(tt, tx.FlowPhoneCanvas()) && flowButtonShows(tt, tx.FlowWordBuild())
	})
	shotTasks(tt, "root-chat-open")
	clickNamed(t, tt, ui.RoleButton, tx.FlowPhoneCanvas())
	waitTasks(t, tt, "the canvas", func() bool { return layout().InWorkflows() && tt.HasText(tx.FlowCanvas()) })
	if got := a.workflowsUI().Place(); got != "run\n"+id {
		t.Fatalf("the Workflow side shows %q", got)
	}
	if !a.chatCtrl().NavigateHistory(-1) {
		t.Fatal("there is no way back")
	}
	settleTasks(tt)
	if layout().Side() != "" || !flowButtonShows(tt, line) {
		t.Fatalf("the way back leads to %q: %v", layout().Side(), tt.Texts())
	}
}

// flowPhoneApp is the app on a phone, with a computer that keeps Workflows.
func flowPhoneApp(t *testing.T) (*app, *ui.Tester, locales.Messages, *flowHome) {
	t.Helper()
	a, gw, tt, tx := newMobileHomeTestApp(t)
	// The message box asks the computer which agents it has.
	gw.Handle("provider.status", func(_ context.Context, _ string, raw json.RawMessage) (any, error) {
		var in struct {
			Driver string `json:"driver"`
		}
		_ = json.Unmarshal(raw, &in)
		if agentproto.NormalizeEngine(in.Driver) != agentproto.EngineCodex {
			return agentproto.ProviderStatusSnapshot{Driver: in.Driver}, nil
		}
		return agentproto.BuildCodexProviderStatusSnapshot(agentproto.DaemonStatus{
			Running: true, CodexPath: "/usr/local/bin/codex", Account: agentproto.AccountStatus{SignedIn: true},
		}), nil
	})
	flows := serveFlows(gw)
	serveFlowChats(a, gw, flows)
	seedPhoneBots(a, gw)
	flows.tell = func(s agentproto.FlowSummary) {
		raw, _ := json.Marshal(s)
		a.chatCtrl().HandleAgentServerEvent("agent_flow_changed", raw)
	}
	settleTasks(tt)
	return a, tt, tx, flows
}

// TestPhoneChatHandsWorkToAWorkflow does the same on a phone: the command in
// the message box, the message, the line over the message box with the answers
// of a node that asks, and the line opened, all within the screen.
func TestPhoneChatHandsWorkToAWorkflow(t *testing.T) {
	a, tt, tx, flows := flowPhoneApp(t)
	ws := a.wsCtrl()
	settleTasks(tt)
	showAllPhoneSessions(a)
	settleTasks(tt)
	box, ok := tt.Find("Fix the release script")
	if !ok {
		t.Fatalf("no chat to press; texts=%v", tt.Texts())
	}
	tt.ClickAt(ui.Point{X: box.X + box.W/2, Y: box.Y + box.H/2})
	waitTasks(t, tt, "the chat", func() bool {
		return !ws.NavA.PhoneOnSessionList && tt.HasText("Two PRs are ready for review")
	})
	line := tx.FlowTitle() + " " + tx.FlowWordDevelopment()

	pane := a.chatCtrl().State.Panes[ws.EnsureLayout().ActiveWindow().FocusedBlockID]
	card := pane.ComposerPlace()
	tt.ClickAt(ui.Point{X: card.X + card.W/2, Y: card.Y + card.H/3})
	settleTasks(tt)
	tt.Type("/workflow")
	settleTasks(tt)
	shotTasks(tt, "phone-chat-command")
	// Return is a new line on a phone: the command is chosen with a finger.
	row, ok := tt.Find(tx.AgentSlashWorkflowDesc())
	if !ok {
		t.Fatalf("the commands do not offer /workflow: %v", tt.Texts())
	}
	tt.ClickAt(ui.Point{X: row.X + row.W/2, Y: row.Y + row.H/2})
	waitTasks(t, tt, "the Workflow in the message box", func() bool {
		return pane.Flow.On && pane.Draft == "" && tt.HasText(tx.FlowBoxPlaceholderTouch(tx.FlowWordDevelopment()))
	})
	tt.Type("Sign in with a passkey")
	settleTasks(tt)
	shotTasks(tt, "phone-chat-hand-over")
	// The button says which Workflow is on. Beside the hive's button there was
	// no room for the name on a phone, only for an icon and an arrow.
	if flowButtonShows(tt, tx.RoomOpenTitle()) {
		t.Error("the hive's button takes the room of the Workflow's name")
	}
	clickNamed(t, tt, ui.RoleButton, tx.FlowStart())
	if began := flows.wait(t, "flow.begin_in_chat"); !strings.Contains(began, `"session_id":"sess-1"`) || !strings.Contains(began, `"prompt":"Sign in with a passkey"`) {
		t.Fatalf("the start sent %s", began)
	}
	waitTasks(t, tt, "the line of the run", func() bool { return flowButtonShows(tt, line) })
	if ws.NavA.PhoneOnSessionList || ws.EnsureLayout().Side() != "" {
		t.Fatalf("after the start the phone left the chat for %q", ws.EnsureLayout().Side())
	}
	id := flows.onlyRun(t)
	flows.finish(t, id, "Two items.")
	waitTasks(t, tt, "the question", func() bool { return flowButtonShows(tt, tx.FlowYesPlan()) })
	within := func(when string) {
		t.Helper()
		for _, node := range tt.AccessAll() {
			if node.Role == ui.RoleButton && node.Bounds.W > 0 && node.Bounds.X+node.Bounds.W > 390 {
				t.Errorf("%s, %q reaches to %v, the screen is 390 wide", when, node.Name, node.Bounds.X+node.Bounds.W)
			}
		}
	}
	within("with the question")
	if tt.HasText("unhandled method") {
		t.Fatalf("the chat shows an error of the test's computer: %v", tt.Texts())
	}
	shotTasks(tt, "phone-chat-asks")
	clickNamed(t, tt, ui.RoleButton, line)
	waitTasks(t, tt, "the opened line", func() bool {
		return flowButtonShows(tt, tx.FlowPhoneCanvas()) && flowButtonShows(tt, tx.FlowWordPlan())
	})
	within("opened")
	shotTasks(tt, "phone-chat-open")
}
