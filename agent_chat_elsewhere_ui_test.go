package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/chat"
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

// A message that waits for the computer with the files stays above the message
// box, with the computer it waits for.
func TestAMessageWaitingForTheFilesSaysWhichComputer(t *testing.T) {
	d := newDeviceTrio(t)
	const prompt = "What does the art style look like?"
	queue := []agentproto.QueuedTurn{{ID: "q1", Prompt: prompt, CreatedAtMs: 1}}
	c := d.a.chatCtrl()
	for i := range c.State.Index.Sessions {
		if c.State.Index.Sessions[i].ID == "sess-in" {
			c.State.Index.Sessions[i].FolderWait = &agentproto.FolderWait{SinceMs: 1, Queue: queue}
		}
	}
	c.SwitchBlockSession(d.blk, "sess-in")
	c.ApplyAgentSessionEvent(agentproto.SessionEvent{SessionID: "sess-in", Type: "queue_updated", QueuedTurns: queue})
	want := d.a.msg().ChatFilesSlowFmt("laptop")
	for _, size := range []struct {
		name string
		w, h int
	}{{"desktop", 1280, 800}, {"narrow", 560, 800}} {
		d.tt.SetSize(size.w, size.h)
		for range 4 {
			d.tt.Frame()
		}
		d.snapshot("folder-wait-" + size.name)
		if !d.tt.HasText(want) {
			t.Errorf("%s: no notice %q in %q", size.name, want, d.tt.Texts())
		}
		if !d.tt.HasText(prompt) {
			t.Errorf("%s: the waiting message is not shown", size.name)
		}
	}
}

// A reply shows pictures from both computers of a chat: one of the project,
// and one the agent left outside it on its own computer. The project's
// computer runs Windows and cannot even read the second path.
func TestReplyShowsPicturesOfBothComputers(t *testing.T) {
	const inProject, besideAgent = "/Users/someone/Site/docs/original.png", "/tmp/trial/realistic.png"
	var picture bytes.Buffer
	pixels := image.NewRGBA(image.Rect(0, 0, 240, 160))
	draw.Draw(pixels, pixels.Bounds(), image.NewUniform(color.RGBA{R: 70, G: 120, B: 200, A: 255}), image.Point{}, draw.Src)
	if err := png.Encode(&picture, pixels); err != nil {
		t.Fatal(err)
	}
	d := newDeviceTrio(t)
	has := func(node, path string) (bool, error) {
		if node == devicesLaptopNodeID && strings.HasPrefix(path, "/tmp/") {
			return false, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "path must be absolute or start with ~")
		}
		return node == devicesLaptopNodeID && path == inProject || node == deviceTestNodeID && path == besideAgent, nil
	}
	d.gw.Handle("fs.stat", func(_ context.Context, node string, raw json.RawMessage) (any, error) {
		var in kongrpc.FSStatInput
		_ = json.Unmarshal(raw, &in)
		ok, err := has(node, in.Path)
		return kongrpc.FSStatOutput{Exists: ok, Path: in.Path}, err
	})
	d.gw.Handle("fs.read", func(_ context.Context, node string, raw json.RawMessage) (any, error) {
		var in kongrpc.FSReadInput
		_ = json.Unmarshal(raw, &in)
		ok, err := has(node, in.Path)
		if err == nil && !ok {
			err = kongproto.NewAPIError(kongproto.ErrCodeNotFound, 404, "no such file")
		}
		if err != nil {
			return nil, err
		}
		return kongrpc.FSReadOutput{Path: in.Path, Content: base64.StdEncoding.EncodeToString(picture.Bytes()), Encoding: "base64", Size: int64(picture.Len()), EOF: true}, nil
	})

	id := "@" + deviceTestNodeID + "/sess-both"
	sv := d.a.chatCtrl().State.EnsureSessionView(id)
	sv.Hydration.Hydrated = true
	sv.Items = []*chat.AgentRenderItem{
		{ID: "u1", TurnID: "t1", Kind: "user", Completed: true, Status: "completed", Text: "Make it realistic"},
		{ID: "a1", TurnID: "t1", Kind: "assistant", Phase: "final_answer", Completed: true, Status: "completed",
			Text: "Trial:\n\n![The trial](" + besideAgent + ")\n\nOriginal:\n\n![The original](docs/original.png)\n"},
	}
	sv.ContentSeq++
	d.a.chatCtrl().SwitchBlockSession(d.blk, id)
	for range 6 {
		d.tt.Frame()
	}
	d.snapshot("pictures-of-both-computers")
	for _, name := range []string{"The trial", "The original"} {
		if _, ok := d.tt.AccessByRole(ui.RoleImage, name); !ok {
			t.Errorf("%q is not shown: %q", name, d.tt.Texts())
		}
	}
	if missing := d.a.msg().FilePreviewNotFoundTitle(); d.tt.HasText(missing) {
		t.Errorf("a picture reads %q", missing)
	}
}
