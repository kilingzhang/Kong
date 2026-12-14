//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/ctrlmcp"
	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
)

// A bot on one computer sees the sessions on the user's other computers in
// its heartbeat and its session list, and reads them where they live. Other
// sessions keep to their own computer.
func TestBotSeesAndReadsSessionsOnOtherComputers(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	srvA, dirA, _ := startLinkedTestServer(t, daemonctl.Config{ExtraListeners: []string{"tcp://127.0.0.1:0"}})
	srvB, dirB, cardB := startLinkedTestServer(t, daemonctl.Config{ExtraListeners: []string{"tcp://127.0.0.1:0"}})
	connect := func(dir string) *kongrpc.Client {
		cli, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{Config: daemonctl.Config{
			StateDir: dir, SocketPath: filepath.Join(dir, "s.sock"), Endpoint: "unix://" + filepath.Join(dir, "s.sock"),
		}})
		if err != nil {
			t.Fatalf("connect: %v", err)
		}
		t.Cleanup(func() { cli.Close(context.Background()) })
		return cli
	}
	cliA, cliB := connect(dirA), connect(dirB)
	tokBforA, _, err := cliB.MintPairedClient(ctx, "Server A")
	if err != nil {
		t.Fatalf("mint token on B: %v", err)
	}
	projB, _, err := srvB.agent.AddProject("ProjB", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sessB, _, err := srvB.agent.CreateSession(projB.ID, "Ship the iPad build", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cliA.CallRaw(ctx, "hosts.put", kongproto.HostsPutInput{Host: kongproto.HostRecord{
		ID: "host:node-b", Label: "Mac B", Endpoints: []string{deviceEndpoint(cardB)}, Card: &cardB, Token: tokBforA,
	}}); err != nil {
		t.Fatalf("A hosts.put B: %v", err)
	}
	deadline := time.Now().Add(20 * time.Second)
	for {
		if cli, _, found := srvA.transports.peerHub.sessionPeer(sessB.ID); found && cli != nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("A never held B's session list")
		}
		time.Sleep(50 * time.Millisecond)
	}

	bot, err := srvA.agent.UpsertBot(ctx, agentproto.BotUpsertInput{
		Name: "Watcher", Profile: agentproto.NewUserSelectionProfile(agentproto.EngineFake, "", "", ""),
		RuntimeMode: agentproto.RuntimeModeWorkspaceWrite, DecidesFor: agentproto.BotDecidesOwnWork,
		QuietHours: agentproto.DefaultBotQuietHours(), Enabled: true,
	})
	if err != nil {
		t.Fatalf("UpsertBot: %v", err)
	}

	// B goes by the name the app shows for it.
	nameB := ""
	for _, node := range srvA.transports.peerHub.meshNodesSnapshot(true, false, false, nil, true) {
		if node.ID == "host:node-b" {
			nameB = node.Label
		}
	}
	if nameB == "" {
		t.Fatal("B has no name")
	}

	// The heartbeat's source.
	var heard bool
	for _, peer := range srvA.transports.peerHub.peerSessionLists() {
		heard = heard || (peer.Name == nameB && slices.ContainsFunc(peer.Sessions, func(s agentproto.Session) bool { return s.ID == sessB.ID }))
	}
	if !heard {
		t.Fatalf("heartbeat sessions miss B's session: %+v", srvA.transports.peerHub.peerSessionLists())
	}

	// The bot's session list, with the computer each session is on.
	call := func(sessionID, tool, args string) (json.RawMessage, error) {
		return srvA.sched.Gateway.CallTool(ctx, sessionID, tool, json.RawMessage(args))
	}
	raw, err := call(bot.ChatSessionID, ctrlmcp.ToolSessionList, `{}`)
	if err != nil {
		t.Fatalf("session_list: %v", err)
	}
	var list struct {
		Sessions []struct {
			SessionID string `json:"session_id"`
			Computer  string `json:"computer"`
		} `json:"sessions"`
	}
	if err := json.Unmarshal(raw, &list); err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(list.Sessions, func(e struct {
		SessionID string `json:"session_id"`
		Computer  string `json:"computer"`
	}) bool {
		return e.SessionID == sessB.ID && e.Computer == nameB
	}) {
		t.Fatalf("bot's session_list = %s, want B's session on %s", raw, nameB)
	}

	// The bot reads it on B.
	readArgs := `{"session_id":"` + sessB.ID + `","view":"summary"}`
	raw, err = call(bot.ChatSessionID, ctrlmcp.ToolSessionRead, readArgs)
	if err != nil {
		t.Fatalf("session_read on B: %v", err)
	}
	var summary struct {
		SessionID string `json:"session_id"`
		Title     string `json:"title"`
	}
	if err := json.Unmarshal(raw, &summary); err != nil || summary.SessionID != sessB.ID || summary.Title != "Ship the iPad build" {
		t.Fatalf("session_read on B = %s (%v)", raw, err)
	}

	// The bot's search runs on B too.
	type searchHits struct {
		Hits []struct {
			SessionID string `json:"session_id"`
			Computer  string `json:"computer"`
		} `json:"hits"`
		Unsearched []struct {
			Computer string `json:"computer"`
		} `json:"unsearched_computers"`
	}
	raw, err = call(bot.ChatSessionID, ctrlmcp.ToolSessionSearch, `{"query":"ipad build"}`)
	if err != nil {
		t.Fatalf("session_search: %v", err)
	}
	var found searchHits
	if err := json.Unmarshal(raw, &found); err != nil || len(found.Hits) != 1 || found.Hits[0].SessionID != sessB.ID || found.Hits[0].Computer != nameB || len(found.Unsearched) != 0 {
		t.Fatalf("bot's session_search = %s (%v), want B's session from %q", raw, err, nameB)
	}

	// Any other session keeps to its own computer.
	projA, _, err := srvA.agent.AddProject("ProjA", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sessA, _, err := srvA.agent.CreateSession(projA.ID, "Local work", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, handled, _ := srvA.readSessionOnPeer(ctx, srvA.agent, sessA.ID, json.RawMessage(readArgs)); handled {
		t.Fatal("an ordinary session read a session on another computer")
	}
	raw, err = call(sessA.ID, ctrlmcp.ToolSessionList, `{"project_id":"*"}`)
	if err != nil {
		t.Fatalf("session_list: %v", err)
	}
	if err := json.Unmarshal(raw, &list); err != nil || slices.ContainsFunc(list.Sessions, func(e struct {
		SessionID string `json:"session_id"`
		Computer  string `json:"computer"`
	}) bool {
		return e.SessionID == sessB.ID
	}) {
		t.Fatalf("an ordinary session listed another computer's session: %s", raw)
	}
	raw, err = call(sessA.ID, ctrlmcp.ToolSessionSearch, `{"query":"ipad build"}`)
	if err != nil {
		t.Fatalf("session_search: %v", err)
	}
	found = searchHits{}
	if err := json.Unmarshal(raw, &found); err != nil || len(found.Hits) != 0 {
		t.Fatalf("an ordinary session found another computer's session: %s (%v)", raw, err)
	}
}

// Only a session that starts waiting on the user, or waits on a new
// request, wakes the heartbeat early.
func TestNewlyWaitingSessions(t *testing.T) {
	waiting := func(id, req string) agentproto.Session {
		return agentproto.Session{ID: id, PendingCount: 1, TopPending: &agentproto.PendingRequestSummary{ID: req}}
	}
	before := agentproto.IndexSnapshot{Sessions: []agentproto.Session{waiting("a", "r1"), {ID: "b"}, waiting("c", "r3")}}
	delta := agentproto.IndexDelta{UpsertedSessions: []agentproto.Session{
		waiting("a", "r1"),        // same request
		waiting("b", "r2"),        // started waiting
		waiting("c", "r4"),        // a new request
		{ID: "d", Title: "quiet"}, // not waiting
		waiting("e", "r5"),        // new and waiting
	}}
	var got []string
	for _, s := range newlyWaitingSessions(before, delta) {
		got = append(got, s.ID)
	}
	if !slices.Equal(got, []string{"b", "c", "e"}) {
		t.Fatalf("newly waiting = %v, want b c e", got)
	}
}
