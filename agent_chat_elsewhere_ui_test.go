package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"kong/internal/agentproto"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
)

// newChatElsewhere opens a chat that lives with its agent on the build box and
// works in a project of this Mac. Each computer has one file.
func newChatElsewhere(t *testing.T) (*devicePair, string) {
	t.Helper()
	d := newDevicePair(t)
	d.gw.Handle("fs.stat", func(_ context.Context, node string, raw json.RawMessage) (any, error) {
		var in kongrpc.FSStatInput
		_ = json.Unmarshal(raw, &in)
		here := node != deviceTestNodeID
		exists := here && strings.HasPrefix(in.Path, "/Users/someone/Kong/") || !here && strings.HasPrefix(in.Path, "/home/agent/")
		return kongrpc.FSStatOutput{Exists: exists, Path: in.Path}, nil
	})
	d.livesOnBuildBox(sentSession("sess-away", deviceTestProj, "Works in this Mac's folder", deviceTestThisHostID))
	id := "@" + deviceTestNodeID + "/sess-away"
	d.a.chatCtrl().SwitchBlockSession(d.blk, id)
	d.tt.SetSize(1280, 800)
	d.tt.Frame()
	return d, id
}

// What a chat is about comes from two computers: its messages and its agent
// from the one it lives on, its folder from the one with the project.
func TestChatElsewhereUsesTheFolderHere(t *testing.T) {
	d, id := newChatElsewhere(t)
	chat, ws := d.a.chatCtrl(), d.a.wsCtrl()
	if got := d.a.blockWorkspaceServerID(d.blk); got != deviceTestNodeID {
		t.Fatalf("the chat is on %q", got)
	}
	if got := chat.BlockFilesServerID(d.blk); got != localServerID {
		t.Fatalf("its folder is on %q", got)
	}
	if server, root, _, ok := ws.AgentBlockEffectiveServerAndRoot(d.blk); !ok || server != localServerID || root != "/Users/someone/Kong" {
		t.Fatalf("the panels show %q on %q", root, server)
	}

	// A file is looked up in the folder first, then where the agent lives.
	for path, want := range map[string]string{
		"/Users/someone/Kong/main.go":    localServerID,
		"/home/agent/.codex/picture.png": deviceTestNodeID,
		"/nowhere/at/all.txt":            localServerID,
	} {
		var got string
		for range 200 { // the answers of the two computers come one after the other
			if got = chat.FileServerID(d.blk.ID, path); got == deviceTestNodeID {
				break
			}
			d.tt.Frame()
		}
		if got != want {
			t.Errorf("%s is looked for on %q, want %q", path, got, want)
		}
	}

	// Whatever opens beside the chat belongs to it and shows the folder.
	for _, kind := range []string{kit.BlockKindTerminal, kit.BlockKindFilePreview, kit.BlockKindGitChanges} {
		blk := ws.EnsureLayout().CreateBlock(kind)
		ws.BindAuxiliaryBlockOwnerFromAnchor(blk, d.blk)
		blk.ProjectID = deviceTestProj
		if got := kit.ServerIDForBlock(blk); got != localServerID {
			t.Errorf("%s opens on %q", kind, got)
		}
		if got := d.a.blockWorkspaceServerID(blk); got != localServerID {
			t.Errorf("%s works on %q", kind, got)
		}
		if kind == kit.BlockKindTerminal && blk.AgentSessionID != id {
			t.Errorf("the terminal belongs to %q", blk.AgentSessionID)
		}
	}
}

// A terminal runs in the folder and belongs to a chat on another computer.
func TestTerminalKnowsTheComputerOfItsChat(t *testing.T) {
	d, id := newChatElsewhere(t)
	params := d.a.term.CreateParamsForServer(localServerID, "/Users/someone/Kong", deviceTestProj, id, nil)
	if params.AgentSessionID != "sess-away" || params.AgentSessionHost != deviceTestHostID || params.ProjectID != deviceTestProj {
		t.Fatalf("the terminal starts with %+v", params)
	}
	own := d.a.term.CreateParamsForServer(localServerID, "", deviceTestProj, "sess-here", nil)
	if own.AgentSessionID != "sess-here" || own.AgentSessionHost != "" {
		t.Fatalf("a terminal of a chat here starts with %+v", own)
	}
	info := kongproto.SessionInfo{ID: "term-1", ProjectID: deviceTestProj, AgentSessionID: params.AgentSessionID, AgentSessionHost: params.AgentSessionHost}
	if got := d.a.gwMgr().QualifyTerminalInfo(localServerID, info); got.ID != "term-1" || got.ProjectID != deviceTestProj || got.AgentSessionID != id {
		t.Fatalf("a terminal here reads as %+v", got)
	}
	// The other way round: a folder on the build box, the chat on this Mac.
	info.AgentSessionHost = deviceTestThisHostID
	if got := d.a.gwMgr().QualifyTerminalInfo(deviceTestNodeID, info); got.ID != "@"+deviceTestNodeID+"/term-1" || got.AgentSessionID != "sess-away" {
		t.Fatalf("a terminal there reads as %+v", got)
	}
}

// A message names a session by its bare ID, wherever that session lives.
func TestLinkOpensAChatOnAnotherComputer(t *testing.T) {
	d, id := newChatElsewhere(t)
	d.a.chatCtrl().SwitchBlockSession(d.blk, "")
	d.a.chatCtrl().OpenLinkedSession(localServerID, "sess-away", d.blk.ID)
	if d.blk.SessionID != id {
		t.Fatalf("the link opened %q, want %q", d.blk.SessionID, id)
	}
}

// A project whose computer this app does not know is not offered for new work.
func TestUnknownProjectsAreNotOffered(t *testing.T) {
	d := newDevicePair(t)
	sess := sentSession("sess-far", "proj-far", "Folder on a computer this app does not know", devicesLaptopHostID)
	d.a.gwMgr().RecordServerAgentIndex(deviceTestNodeID, agentproto.IndexSnapshot{
		Revision: 1, Sessions: []agentproto.Session{sess},
		ProjectRefs: []agentproto.Project{{ID: "proj-far", Name: "Far", RootPath: "/mnt/far", Host: &agentproto.ProjectHost{Device: devicesLaptopHostID, RootPath: "/Users/someone/Far"}}},
	})
	chat := d.a.chatCtrl()
	sess, ok := chat.AgentFindSession("@" + deviceTestNodeID + "/sess-far")
	if !ok {
		t.Fatal("the chat is missing")
	}
	if proj, ok := chat.AgentFindProject(sess.ProjectID); !ok || proj.Name != "Far" {
		t.Fatalf("the chat has no project to stand under: %+v", proj)
	}
	for _, proj := range chat.AgentUserProjects() {
		if proj.Name == "Far" {
			t.Fatal("the project is offered")
		}
	}
	d.a.gwMgr().SetRememberedNewSessionProjectID(sess.ProjectID)
	if proj, _ := chat.AgentDefaultProject(); proj.Name == "Far" {
		t.Fatal("a new chat starts in it")
	}
}
