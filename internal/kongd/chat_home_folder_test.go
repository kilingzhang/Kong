package kongd

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/ctrlmcp"
	"kong/internal/kongproto"
)

// What a chat can do in the folder that the project's computer lends it.

// share adds a folder outside the project to what the project shares.
func (p *chatHomePair) share(t *testing.T, ctx context.Context, alias, dir string) {
	t.Helper()
	callInto(t, ctx, p.project.rpc, "agent.project.extra_roots.set", map[string]any{
		"project_id":  p.projectID,
		"extra_roots": []kongproto.ExtraRoot{{Alias: alias, Scope: kongproto.ExtraRootScopeDir, ReadOnly: true, HostPath: dir}},
	}, nil)
}

func TestToolsWorkInTheFolderOfAnotherComputer(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	p := newChatHomePair(t, ctx)
	sdk := t.TempDir()
	if err := os.WriteFile(filepath.Join(sdk, "SDK.txt"), []byte("sdk-5.5\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	p.share(t, ctx, "sdk", sdk)
	sess := p.create(t, ctx, nil)
	p.send(t, ctx, sess.ID, "first")

	// What the agent writes in its mount is on the project's computer.
	client := p.chat.transports.wsfsMounts.clientForSession(sess.ID)
	if client == nil {
		t.Fatal("the folder is not mounted")
	}
	wb := client.NewWriteBuffer("out.txt", true, true, false, nil)
	if err := client.StageWrite(ctx, wb, 0, []byte("from the agent\n")); err != nil {
		t.Fatal(err)
	}
	if err := client.FlushWriteBuffer(ctx, wb); err != nil {
		t.Fatal(err)
	}

	call := func(tool string, args map[string]any) string {
		t.Helper()
		out, err := p.tool(t, ctx, sess.ID, tool, args)
		if err != nil {
			t.Fatalf("%s %v: %v", tool, args, err)
		}
		return out
	}
	if out := call(ctrlmcp.ToolWorkspaceSearch, map[string]any{"kind": "content", "query": "sdk-5.5", "root_alias": "sdk"}); !strings.Contains(out, "SDK.txt") {
		t.Fatalf("a search in a shared folder: %s", out)
	}

	// Each computer names the files by its own paths: what the agent asks for by
	// its mount runs on the real folders, and the answer names the mount.
	mount := filepath.ToSlash(p.session(t, sess.ID).MountRoot())
	if out := call(ctrlmcp.ToolWorkspaceExec, map[string]any{"command": `cat "` + mount + `/out.txt" && pwd`}); !strings.Contains(out, "from the agent") || !strings.Contains(out, mount) {
		t.Fatalf("a command with paths of the mount: %s", out)
	}
	if out := call(ctrlmcp.ToolWorkspaceExec, map[string]any{"command": "cat SDK.txt", "cwd": mount + "/.kong-extra/sdk"}); !strings.Contains(out, "sdk-5.5") {
		t.Fatalf("a command in a shared folder: %s", out)
	}
	call(ctrlmcp.ToolWorkspaceGit, map[string]any{"action": "stage", "paths": []string{mount + "/out.txt"}})
	if out := call(ctrlmcp.ToolWorkspaceGit, map[string]any{"action": "status"}); !strings.Contains(out, "A  out.txt") {
		t.Fatalf("a file staged by its path in the mount: %s", out)
	}

	// A card belongs to the chat, so it is kept where the chat is.
	var saved struct {
		Path string `json:"path"`
	}
	if out := call(ctrlmcp.ToolRenderHTML, map[string]any{"html": "<p>hello</p>", "title": "Hello"}); json.Unmarshal([]byte(out), &saved) != nil || !strings.HasPrefix(saved.Path, p.chat.dir) {
		t.Fatalf("the card is at %q, want it under %q", saved.Path, p.chat.dir)
	}
}

func TestAMissingSharedFolderStopsTheTurn(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	p := newChatHomePair(t, ctx)
	p.share(t, ctx, "sdk", filepath.Join(t.TempDir(), "gone"))
	sess := p.create(t, ctx, nil)
	_, err := p.chat.rpc.CallRaw(ctx, "agent.turn.start", map[string]any{"session_id": sess.ID, "prompt": "first", "skip_translation": true})
	if err == nil || !strings.Contains(err.Error(), "sdk") {
		t.Fatalf("want an error that names the missing folder, got %v", err)
	}
	p.chat.engine.mu.Lock()
	defer p.chat.engine.mu.Unlock()
	if len(p.chat.engine.cwds) != 0 {
		t.Fatalf("the agent worked in %v", p.chat.engine.cwds)
	}
}

func TestTheProjectsComputerStaysAwakeOnlyDuringATurn(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	p := newChatHomePair(t, ctx)
	sess := p.create(t, ctx, map[string]any{"runtime_mode": agentproto.RuntimeModeReadOnly})
	p.send(t, ctx, sess.ID, "first")
	lease := func() (awake bool, mode string) {
		l, ok := p.project.transports.wsfs.store.LookupBySession(sess.ID)
		if !ok {
			t.Fatal("the chat has no lease")
		}
		return l.KeepsAwake(), l.Wire().RuntimeMode
	}
	eventually(t, "the project's computer to be free to sleep", func() bool { awake, _ := lease(); return !awake })
	if _, mode := lease(); mode != agentproto.RuntimeModeReadOnly {
		t.Fatalf("the folder is lent with %q", mode)
	}

	p.chat.engine.setHold(true)
	callInto(t, ctx, p.chat.rpc, "agent.turn.start", map[string]any{
		"session_id": sess.ID, "prompt": "second", "runtime_mode": agentproto.RuntimeModeWorkspaceWrite, "skip_translation": true,
	}, nil)
	eventually(t, "the agent to work", func() bool { return p.chat.agent.HasActiveTurn(sess.ID) })
	if awake, mode := lease(); !awake || mode != agentproto.RuntimeModeWorkspaceWrite {
		t.Fatalf("while the agent works: awake %v, lent with %q", awake, mode)
	}
	p.chat.engine.endHeldTurn("completed")
	eventually(t, "the project's computer to be free to sleep again", func() bool { awake, _ := lease(); return !awake })
	if !p.mounted(sess.ID) {
		t.Fatal("the folder is gone after the turn")
	}
}
