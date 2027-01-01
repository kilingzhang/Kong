package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/citation"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/chat"
	"kong/internal/ui/kit"
	"kong/internal/ui/workspace"
)

// computersWithFiles is a devicePair whose computers have the files given by
// node, then path. The laptop runs Windows and refuses a path under /tmp. This
// Mac has what is on its disk.
type computersWithFiles struct {
	*devicePair
	files map[string]map[string]string
}

func newComputersWithFiles(t *testing.T, files map[string]map[string]string) *computersWithFiles {
	t.Helper()
	d := &computersWithFiles{newDeviceTrio(t), files}
	read := func(node, path string) (string, bool, error) {
		if node == devicesLaptopNodeID && strings.HasPrefix(path, "/tmp/") {
			return "", false, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "path must be absolute or start with ~")
		}
		if node != devicesLaptopNodeID && node != deviceTestNodeID {
			data, err := os.ReadFile(path)
			return string(data), err == nil, nil
		}
		text, ok := d.files[node][path]
		return text, ok, nil
	}
	d.gw.Handle("fs.stat", func(_ context.Context, node string, raw json.RawMessage) (any, error) {
		var in kongrpc.FSStatInput
		_ = json.Unmarshal(raw, &in)
		text, ok, err := read(node, in.Path)
		return kongrpc.FSStatOutput{Exists: ok, Path: in.Path, Size: int64(len(text))}, err
	})
	d.gw.Handle("fs.read", func(_ context.Context, node string, raw json.RawMessage) (any, error) {
		var in kongrpc.FSReadInput
		_ = json.Unmarshal(raw, &in)
		text, ok, err := read(node, in.Path)
		if err == nil && !ok {
			err = kongproto.NewAPIError(kongproto.ErrCodeNotFound, 404, "no such file")
		}
		if err != nil {
			return nil, err
		}
		return kongrpc.FSReadOutput{Path: in.Path, Content: base64.StdEncoding.EncodeToString([]byte(text)), Encoding: "base64", Size: int64(len(text)), EOF: true}, nil
	})
	return d
}

func (d *computersWithFiles) open(session string, items ...*chat.AgentRenderItem) {
	d.Helper()
	sv := d.a.chatCtrl().State.EnsureSessionView(session)
	sv.Hydration.Hydrated = true
	sv.Items = items
	sv.ContentSeq++
	d.a.chatCtrl().SwitchBlockSession(d.blk, session)
	d.frames()
}

func (d *computersWithFiles) frames() {
	for range 6 {
		d.tt.Frame()
	}
}

// shows checks the file tab: which computer it reads, what kind, how long.
func (d *computersWithFiles) shows(what, server, kind string, size int) {
	d.Helper()
	blk := rightPanelTab(d.a, workspace.RPKindFile)
	if blk == nil {
		d.Errorf("%s: no file opened", what)
		return
	}
	got, _ := d.a.explorer().PreviewSnapshot(blk.ID)
	if got.ServerID != server || got.KindName != kind || int(got.FileSize) != size {
		d.Errorf("%s: %s of %d bytes on %q (%s), want %s of %d bytes on %q", what, got.KindName, got.FileSize, got.ServerID, got.ErrText, kind, size, server)
	}
	if kind != "not_found" && blk.ServerID != server {
		d.Errorf("%s: the tab belongs to %q", what, blk.ServerID)
	}
}

const (
	bothComputersChat = "@" + deviceTestNodeID + "/sess-both"
	siteRoot          = "/Users/someone/Site"
)

func TestFilesOfAChatOpenFromTheComputerThatHasThem(t *testing.T) {
	const besideAgent, inProject, onlyCopy = "/tmp/trial/notes.txt", siteRoot + "/main.go", siteRoot + "/gone.go"
	d := newComputersWithFiles(t, map[string]map[string]string{
		devicesLaptopNodeID: {inProject: "package site"},
		deviceTestNodeID:    {besideAgent: "notes", inProject: "an old copy of the project", onlyCopy: "deleted in the project"},
	})
	d.open(bothComputersChat)
	open := func(path string) {
		d.a.explorer().OpenFilePreviewFromBlock(d.blk.ID, siteRoot, kit.FilePreviewTarget{Path: path})
	}
	open(besideAgent) // nobody has asked for it yet
	d.shows("a file beside the agent", deviceTestNodeID, "code", len("notes"))
	d.files[deviceTestNodeID][besideAgent] = "longer notes"
	d.a.explorer().SyncFilePreviewAfterFileChange(bothComputersChat, []agentproto.FileChangeMeta{{Path: besideAgent, Kind: "update"}}, true)
	d.shows("after the agent changed it", deviceTestNodeID, "code", len("longer notes"))

	for _, tc := range []struct {
		path, kind string
		size       int
	}{{inProject, "code", len("package site")}, {onlyCopy, "not_found", 0}} {
		d := newComputersWithFiles(t, d.files)
		d.open(bothComputersChat)
		for range 20 { // the answers of the computers come one after the other
			if got := d.a.chatCtrl().FileServerID(d.blk.ID, tc.path); got != devicesLaptopNodeID {
				t.Fatalf("%s is looked for on %q", tc.path, got)
			}
			time.Sleep(2 * time.Millisecond)
			d.tt.Frame()
		}
		d.a.explorer().OpenFilePreviewFromBlock(d.blk.ID, siteRoot, kit.FilePreviewTarget{Path: tc.path})
		d.shows(tc.path, devicesLaptopNodeID, tc.kind, tc.size)
	}
}

// A file that a computer lacks, or cannot give while it is off, is not taken
// from the same place on this Mac.
func TestAFileOfAnotherComputerIsNotReadHere(t *testing.T) {
	here := filepath.Join(t.TempDir(), "notes.txt")
	if err := os.WriteFile(here, []byte("this Mac's own"), 0o600); err != nil {
		t.Fatal(err)
	}
	d := newComputersWithFiles(t, nil)
	d.open("@" + devicesLaptopNodeID + "/sess-laptop")
	d.a.explorer().OpenFilePreviewFromBlock(d.blk.ID, siteRoot, kit.FilePreviewTarget{Path: here})
	d.shows("a file the laptop lacks", devicesLaptopNodeID, "not_found", 0)
}

func TestMentionUnderAMessageOpensTheProjectsFile(t *testing.T) {
	const path = siteRoot + "/docs/plan.txt"
	d := newComputersWithFiles(t, map[string]map[string]string{devicesLaptopNodeID: {path: "the plan"}})
	d.open(bothComputersChat, &chat.AgentRenderItem{
		ID: "u1", TurnID: "t1", Kind: "user", Completed: true, Status: "completed", Text: "Follow this",
		Mentions: []agentproto.MentionInput{{Name: "plan.txt", Path: path}},
	})
	click(t, d.tt, "@plan.txt")
	d.frames()
	d.shows("the mention", devicesLaptopNodeID, "code", len("the plan"))
}

func TestVideoOnThisMacPlaysInAChatAboutAnotherComputersProject(t *testing.T) {
	clip := filepath.Join(t.TempDir(), "clip.mp4")
	if err := os.WriteFile(clip, []byte("not really a video"), 0o600); err != nil {
		t.Fatal(err)
	}
	d := newComputersWithFiles(t, nil)
	d.open("sess-in", &chat.AgentRenderItem{
		ID: "a1", TurnID: "t1", Kind: "assistant", Phase: "final_answer", Completed: true, Status: "completed",
		Text: "Here it is:\n\n![The clip](" + clip + ")\n",
	})
	d.frames()
	d.snapshot("video-on-this-mac")
	if !d.tt.HasText("The clip") {
		t.Fatalf("no video card in %q", d.tt.Texts())
	}
	for _, text := range d.tt.Texts() {
		if strings.Contains(text, d.a.msg().FilePreviewNotFoundTitle()) {
			t.Errorf("the card reads %q", text)
		}
	}
}

// A picture the agent draws again on its own computer is asked for again.
func TestPicturesOfBothComputersAreRefreshed(t *testing.T) {
	d := newComputersWithFiles(t, nil)
	d.open(bothComputersChat)
	thumbs := map[string]*chat.AgentThumbEntry{}
	for _, node := range []string{devicesLaptopNodeID, deviceTestNodeID} {
		thumbs[node] = &chat.AgentThumbEntry{Loaded: true, OK: true, CheckedAt: time.Now()}
		d.a.toolCards().SeedThumb([]string{"@" + node + "/tmp/trial/picture.png"}, thumbs[node])
	}
	d.a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{SessionID: bothComputersChat, Type: "turn_completed", TurnID: "t1", Status: "completed"})
	for node, thumb := range thumbs {
		if !thumb.CheckedAt.IsZero() {
			t.Errorf("the picture on %s stays as it is", node)
		}
	}
}

// The agent reads the files of its own computer, so a note can name one.
func TestAFileOfTheAgentsComputerGoesIntoTheMessage(t *testing.T) {
	const besideAgent = "/tmp/trial/notes.txt"
	d := newComputersWithFiles(t, map[string]map[string]string{deviceTestNodeID: {besideAgent: "notes"}})
	d.open(bothComputersChat)
	d.a.explorer().OpenFilePreviewFromBlock(d.blk.ID, siteRoot, kit.FilePreviewTarget{Path: besideAgent, ServerID: deviceTestNodeID})
	panesSettle(d.tt)
	d.frames()
	click(t, d.tt, d.a.msg().FilePreviewAddFileToChat())
	d.frames()
	notes := citation.Collect(d.pane().Draft)
	if len(notes) != 1 || notes[0].Citation.Path != besideAgent || notes[0].Citation.EnvironmentID != "" {
		t.Fatalf("the draft is %q", d.pane().Draft)
	}
}

// A note names the computer of its file by the ID every device knows.
func TestANoteOpensTheFileOnItsComputer(t *testing.T) {
	const path = "/srv/site/readme.txt"
	d := newComputersWithFiles(t, map[string]map[string]string{deviceTestNodeID: {path: "read me"}})
	note := citation.Citation{Version: citation.Version, Path: path, StartLine: 1, EndLine: 1, Text: "read me", EnvironmentID: deviceTestHostID}
	d.open("sess-here", &chat.AgentRenderItem{
		ID: "u1", TurnID: "t1", Kind: "user", Completed: true, Status: "completed", Text: citation.Serialize(note) + " what is this?",
	})
	click(t, d.tt, citation.Label(note))
	d.frames()
	d.shows("the note", deviceTestNodeID, "code", len("read me"))
}

// The agent put a folder into the home folder of its own computer, and the
// project is on a Windows one, which refuses the path that the link leads to.
func TestFolderInAReplyOpensOnTheAgentsComputer(t *testing.T) {
	const written, folder = "~/Downloads/trial", "/Users/someone/Downloads/trial"
	d := newComputersWithFiles(t, nil)
	refused := kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "path must be absolute or start with ~")
	d.gw.Handle("fs.stat", func(_ context.Context, node string, raw json.RawMessage) (any, error) {
		var in kongrpc.FSStatInput
		_ = json.Unmarshal(raw, &in)
		if node == deviceTestNodeID && (in.Path == written || in.Path == folder) {
			return kongrpc.FSStatOutput{Exists: true, IsDir: true, Kind: "directory", Path: folder}, nil
		}
		if in.Path == folder {
			return nil, context.DeadlineExceeded // not known yet when the link is clicked
		}
		return kongrpc.FSStatOutput{Path: in.Path}, nil
	})
	d.gw.Handle("fs.list", func(_ context.Context, node string, raw json.RawMessage) (any, error) {
		var in kongrpc.FSListInput
		_ = json.Unmarshal(raw, &in)
		if node != deviceTestNodeID || in.Path != folder {
			return nil, refused
		}
		return kongrpc.FSListOutput{Path: folder, Entries: []kongrpc.FSEntry{{Name: "turntable.mp4", Path: folder + "/turntable.mp4"}}}, nil
	})
	d.open(bothComputersChat, &chat.AgentRenderItem{
		ID: "a1", TurnID: "t1", Kind: "assistant", Phase: "final_answer", Completed: true, Status: "completed",
		Text: "Files are in `" + written + "`",
	})
	d.frames()
	click(t, d.tt, written)
	d.frames()
	blk := rightPanelTab(d.a, workspace.RPKindFiles)
	if blk == nil {
		t.Fatal("no Files tab opened")
	}
	if blk.ServerID != deviceTestNodeID || blk.ExplorerRoot != folder || !d.tt.HasText("turntable.mp4") {
		t.Fatalf("shows %s on %q: %q", blk.ExplorerRoot, blk.ServerID, d.tt.Texts())
	}
}
