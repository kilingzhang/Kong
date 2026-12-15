package chat

import (
	"context"
	"encoding/json"
	"errors"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/locales"
)

// appCardHost is the app around the cards.
type appCardHost struct {
	*botChatHost
	connected []string
	answers   []string
	fail      error
	menu      []kit.ActionSheetItem
}

func (h *appCardHost) ConnectBotApp(_, appID, accountID string) {
	h.connected = append(h.connected, appID+"/"+accountID)
}
func (h *appCardHost) TouchControlSize(_ *ui.Context, v float32) float32 { return v }
func (h *appCardHost) TouchHapticSelection(*ui.Context)                  {}
func (h *appCardHost) BlockWorkspaceServerID(*kit.UIBlock) string        { return kit.LocalServerID }
func (h *appCardHost) OpenBotApp(_, appID string)                        { h.connected = append(h.connected, "open "+appID) }
func (h *appCardHost) AttachAdaptiveMenuButton(_ *ui.Context, _ kit.Palette, _ ui.Element, _, _ string, items []kit.ActionSheetItem) {
	h.menu = items
}

// appCardServer is the computer the bot lives on.
type appCardServer struct {
	offerServer
	h *appCardHost
}

func (s *appCardServer) CallServerNode(ctx context.Context, sid, method string, params, out any) error {
	if method == "agent.bots.list" {
		return s.offerServer.CallServerNode(ctx, sid, method, params, out)
	}
	var raw strings.Builder
	enc := json.NewEncoder(&raw)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(params)
	s.h.answers = append(s.h.answers, strings.TrimPrefix(method, "agent.bots.")+" "+strings.TrimSpace(raw.String()))
	if v, ok := out.(*agentproto.BotView); ok {
		*v = s.list.Bots[0]
		v.DraftsOff = *params.(agentproto.BotUpsertInput).DraftsOff
	}
	return s.h.fail
}

func botAppEvent(turnID, id, kind string, d agentproto.BotEventDetail) *AgentRenderItem {
	return &AgentRenderItem{ID: id, TurnID: turnID, Kind: "scheduler_event", SchedulerEvent: &agentproto.SchedulerEventMeta{
		Module: agentproto.SchedulerModuleBot, EventKind: kind, CreatedAtMs: 1000, Bot: &d,
	}}
}

func draftEvent(turnID, id string, d agentproto.BotDraft) *AgentRenderItem {
	return botAppEvent(turnID, id, agentproto.BotEventDraft, agentproto.BotEventDetail{BotID: "b1", Draft: &d})
}

func TestDraftKeepsItsPlace(t *testing.T) {
	open := agentproto.BotDraft{ID: "d1", State: agentproto.BotDraftOpen}
	sent := open
	sent.State = agentproto.BotDraftSent
	items := projectBotTurns([]*AgentRenderItem{
		userSays("t1", "Write to Ann"), draftEvent("t1", "e1", open),
		{ID: "t1-last", TurnID: "t1", Kind: "assistant", Text: "It waits for you.", Completed: true},
		userSays("t2", "Thanks"), draftEvent("t2", "e2", sent),
	}, "")
	if got, want := rowsOf(items), "t1-user t1-last bot-draft-d1 t2-user"; got != want {
		t.Fatalf("rows = %s, want %s", got, want)
	}
	if d := items[2].SchedulerEvent.Bot.Draft; d.State != agentproto.BotDraftSent {
		t.Fatalf("the card shows %+v", d)
	}
}

func TestAppCards(t *testing.T) {
	tx := locales.In("en")
	mail := agentproto.BotDraft{ID: "d1", Kind: agentproto.BotDraftEmail, State: agentproto.BotDraftOpen, App: "Gmail", CatalogID: "gmail", Account: "Work",
		To: []string{"ann@example.com"}, Subject: "Launch on Friday", Body: "Hi Ann,\n\nthe build is ready. We can launch on Friday.\n\nBest", Files: []string{"notes.pdf"}}
	post := agentproto.BotDraft{ID: "d2", Kind: agentproto.BotDraftMessage, State: agentproto.BotDraftSent, App: "Slack", CatalogID: "slack", To: []string{"C1"}, ToName: "#launch", Body: "We launch on Friday."}
	h := &appCardHost{}
	server := &appCardServer{h: h}
	server.list = agentproto.BotListResult{
		Bots: []agentproto.BotView{{Bot: agentproto.Bot{ID: "b1", Name: "Assistant", Primary: true, ChatSessionID: "chat-b1"}}},
		Apps: []agentproto.BotApp{
			{ID: "a1", CatalogID: "linear", Name: "Linear", Accounts: []agentproto.BotAppAccount{{ID: "1", State: agentproto.BotAppNeedsAuth}}},
			{ID: "a2", CatalogID: "notion", Name: "Notion", Accounts: []agentproto.BotAppAccount{{ID: "1", State: agentproto.BotAppReady}}},
		},
	}
	h.botChatHost = &botChatHost{fakeChatHost: newFakeChatHost(), bots: agentchat.NewBotsController(server)}
	ctrl, _ := newTestChatController(h.fakeChatHost)
	ctrl.Host = h
	connect := func(id, app string) *AgentRenderItem {
		name := map[string]string{"a1": "Linear", "a2": "Notion", "gone": "Asana"}[app]
		return botAppEvent("t1", id, agentproto.BotEventConnect, agentproto.BotEventDetail{BotID: "b1", Connect: &agentproto.BotConnectCard{AppID: app, AccountID: "1", Name: name, CatalogID: strings.ToLower(name)}})
	}
	items := projectBotTurns([]*AgentRenderItem{connect("c1", "a1"), connect("c2", "a2"), connect("c3", "gone"), draftEvent("t1", "e1", mail), draftEvent("t1", "e2", post)}, "")
	sv := &SessionView{}
	tt := ui.NewTester(func(c *ui.Context) { drawBotRows(c, ctrl, tx, sv, items) }, 600, 860)
	frames := func() { tt.Frame(); tt.Frame() }
	shot := func(name string) {
		if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
			tt.Advance(time.Second)
			if f, err := os.Create(filepath.Join(dir, name)); err == nil {
				_ = png.Encode(f, tt.Image())
				_ = f.Close()
			}
		}
	}
	frames()
	shot("bot-app-cards-light.png")
	tt.SetDark(true)
	frames()
	shot("bot-app-cards-dark.png")
	for _, want := range []string{"Assistant needs you to sign in", "Connected", "This app was removed", "Gmail", "Work", "Needs approval", "notes.pdf", "Sent to #launch"} {
		if !tt.HasText(want) {
			t.Errorf("%q is missing, texts=%v", want, tt.Texts())
		}
	}
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
		frames()
	}
	click(tx.BotsAppsConnect())
	if !slices.Equal(h.connected, []string{"a1/1"}) {
		t.Fatalf("connected = %q", h.connected)
	}

	// The app did not take it, so the card stays as the user left it.
	ed := ctrl.botDrafts["d1"]
	ed.subject, ed.to = "Launch on Monday", `"Doe, Ann" <ann@example.com>; bob@example.com`
	frames()
	h.fail = errors.New("Mailbox is full")
	click(tx.BotsDraftSend())
	want := `drafts.answer {"bot_id":"b1","draft_id":"d1","send":true,"to":["\"Doe, Ann\" <ann@example.com>","bob@example.com"],"subject":"Launch on Monday"}`
	if !slices.Equal(h.answers, []string{want}) {
		t.Fatalf("answers = %q\nwant %q", h.answers, want)
	}
	if !tt.HasText("Mailbox is full") || !tt.HasText(tx.BotsDraftRetry()) {
		t.Fatalf("texts = %v", tt.Texts())
	}
	h.menu[1].Run()
	frames()
	if h.answers[1] != `upsert {"id":"b1","drafts_off":true}` || !tt.HasText(tx.BotsDraftChoiceFailed()) {
		t.Fatalf("answers = %q, texts = %v", h.answers, tt.Texts())
	}
	h.fail = nil
	h.menu[1].Run()
	frames()
	if !h.menu[1].Checked || h.menu[0].Checked || tt.HasText(tx.BotsDraftChoiceFailed()) {
		t.Fatalf("menu = %+v", h.menu)
	}
	click(tx.BotsDraftDiscard())
	if h.answers[3] != `drafts.answer {"bot_id":"b1","draft_id":"d1","send":false}` {
		t.Fatalf("answers = %q", h.answers)
	}
}

func TestAppStepLabels(t *testing.T) {
	tx := locales.In("en")
	for _, tc := range []struct {
		tool, args, status, want string
		running                  bool
	}{
		{agentproto.CtrlMCPToolBotApps, `{"action":"search","query":"mail"}`, "completed", "Looked through apps", false},
		{agentproto.CtrlMCPToolBotApps, `{"action":"add","custom":{"name":"Notes"}}`, "completed", "Added Notes", false},
		{agentproto.CtrlMCPToolBotApps, `{"action":"add","app":"linear"}`, "declined", "Add linear", false},
		{agentproto.CtrlMCPToolBotApps, `{"action":"connect","app":"Linear"}`, "completed", "Asked you to connect Linear", false},
		{agentproto.CtrlMCPToolBotApps, `{"action":"tools","app":"Linear"}`, "completed", "Looked up what Linear can do", false},
		{agentproto.CtrlMCPToolBotAppCall, `{"app":"Linear","tool":"create_issue"}`, "completed", "Linear: create issue", false},
		{agentproto.CtrlMCPToolBotAppCall, `{"app":"Linear","tool":"create_issue"}`, "", "Linear: create issue…", true},
		{agentproto.CtrlMCPToolBotAppCall, `{"app":"Linear","tool":"create_issue"}`, "failed", "Linear: create issue failed", false},
		{agentproto.CtrlMCPToolSecretRequest, `{"name":"LINEAR_API_KEY"}`, "completed", "Asked you for LINEAR_API_KEY", false},
		{agentproto.CtrlMCPToolSecretRun, `{"command":"x","secrets":["A_KEY","B_KEY"]}`, "", "Running a command with A_KEY, B_KEY…", true},
		{agentproto.CtrlMCPToolSecretRun, `{"command":"x","secrets":["A_KEY"]}`, "completed", "Ran a command with A_KEY", false},
		{agentproto.CtrlMCPToolPersonalApps, `{"app":"calendar","action":"list"}`, "completed", "Checked Calendar", false},
		{agentproto.CtrlMCPToolPersonalApps, `{"app":"health","action":"sleep"}`, "completed", "Checked Health", false},
		{agentproto.CtrlMCPToolPersonalApps, `{"app":"alarms","action":"timer"}`, "completed", "Made a change in Alarms", false},
		{agentproto.CtrlMCPToolPersonalApps, `{"app":"home","action":"set"}`, "", "Using Home…", true},
		{agentproto.CtrlMCPToolPersonalApps, `{"app":"location","action":"where"}`, "failed", "Could not use Location", false},
	} {
		item := &AgentRenderItem{Kind: "mcp_tool", ToolServer: "kong-ctrlmcp", ToolName: tc.tool, Query: tc.args, Status: tc.status}
		if got, _ := ControlMCPToolStepLabel(tx, item, tc.running); got != tc.want {
			t.Errorf("%s %s = %q, want %q", tc.tool, tc.args, got, tc.want)
		}
	}
}

func TestAtNamesAnApp(t *testing.T) {
	h := &appCardHost{}
	server := &appCardServer{h: h}
	server.list = agentproto.BotListResult{
		Bots: []agentproto.BotView{{Bot: agentproto.Bot{ID: "b1", Name: "Assistant", Primary: true, ChatSessionID: "chat-b1"}}},
		Apps: []agentproto.BotApp{
			{ID: "a1", CatalogID: "google-drive", Name: "Google Drive", Description: "Files", Accounts: []agentproto.BotAppAccount{{ID: "1", State: agentproto.BotAppReady}}},
			{ID: "a2", CatalogID: "linear", Name: "Linear", Accounts: []agentproto.BotAppAccount{{ID: "1", State: agentproto.BotAppNeedsAuth}}},
		},
	}
	h.botChatHost = &botChatHost{fakeChatHost: newFakeChatHost(), bots: agentchat.NewBotsController(server)}
	h.bots.RefreshForServerAsync(kit.LocalServerID)
	ctrl, _ := newTestChatController(h.fakeChatHost)
	ctrl.Host = h
	ctrl.State.Index.Sessions = []agentproto.Session{
		{ID: "chat-b1", Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindBot}},
		{ID: "plain"},
	}
	tx := locales.In("en")
	at := func(session, q string) (AgentComposerTriggerArgs, []AgentComposerPopupItem) {
		args := AgentComposerTriggerArgs{Blk: &kit.UIBlock{ID: "blk", Kind: kit.BlockKindAgentChat, SessionID: session}, Pv: &PaneView{}, Tx: tx,
			Trig: AgentComposerTrigger{Kind: "@", Start: 4, End: 5 + len(q), Query: q}}
		return args, ctrl.BuildAgentComposerPopupItems(args)
	}
	if _, items := at("plain", ""); len(items) != 0 {
		t.Fatalf("an ordinary session offers %+v", items)
	}
	_, items := at("chat-b1", "")
	if len(items) != 2 || items[0].subtitle != "Files" || items[1].subtitle != tx.BotsAppsNeedsAuth() {
		t.Fatalf("items = %+v", items)
	}
	args, items := at("chat-b1", "dri")
	if len(items) != 1 || items[0].Title != "Google Drive" {
		t.Fatalf("items = %+v", items)
	}
	args.Item = items[0]
	ui.NewTester(func(c *ui.Context) { ctrl.acceptAgentComposerPopupItem(c, args) }, 400, 400).Frame()
	if r := args.Pv.TriggerUI.PendingTextReplace; r == nil || *r != (AgentPendingReplace{Start: 4, End: 8, Text: "@Google Drive "}) || len(args.Pv.Mentions) != 0 {
		t.Fatalf("replace = %+v, mentions = %+v", r, args.Pv.Mentions)
	}
	chips := func(blk *kit.UIBlock) (texts []string) {
		for _, chip := range ctrl.agentComposerTokenChipRanges("ask @Google Drive and @Linear, not @Gmail", agentComposerTokenChipArgs{Blk: blk, Pv: args.Pv}) {
			texts = append(texts, chip.Text)
		}
		return texts
	}
	if got := chips(args.Blk); !slices.Equal(got, []string{"@Google Drive", "@Linear"}) {
		t.Fatalf("chips = %q", got)
	}
	if got := chips(&kit.UIBlock{ID: "blk2", Kind: kit.BlockKindAgentChat, SessionID: "plain"}); len(got) != 0 {
		t.Fatalf("an ordinary session marks %q", got)
	}
}
