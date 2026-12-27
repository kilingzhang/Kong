package chat

import (
	"strings"
	"testing"

	"kong/internal/agentproto"
	"kong/locales"
)

// Writing to its own files takes one line, however often it happens. Other
// files are quiet work, and so is everything without a folder to tell by.
func TestBotActsNoteTheBotsOwnFiles(t *testing.T) {
	tx := locales.In("en")
	wrote := func(id string, paths ...string) *AgentRenderItem {
		it := &AgentRenderItem{ID: id, Kind: "file_change", Status: "completed", Completed: true}
		for _, p := range paths {
			it.Changes = append(it.Changes, agentproto.FileChangeMeta{Path: p, Kind: "update"})
		}
		return it
	}
	lines := func(folder string, items ...*AgentRenderItem) (out []string) {
		for _, act := range botActs(tx, "/bots/workspace", folder, items, true) {
			out = append(out, act.text)
		}
		return out
	}

	got := lines(`C:\state\bots\b1`, wrote("1", `C:\state\bots\b1\USER.md`), wrote("2", `C:\state\bots\b1\memory\2026-12-17.md`))
	if len(got) != 1 || got[0] != tx.BotsDidNote() {
		t.Fatalf("own files: %q", got)
	}
	got = lines("/state/bots/b1", wrote("1", "/state/bots/b1/MEMORY.md"), wrote("2", "/state/bots/b10/MEMORY.md", "/bots/workspace/list.md"))
	if len(got) != 2 || got[0] != tx.BotsDidNote() || got[1] != tx.BotsDidFiles(2) {
		t.Fatalf("mixed files: %q", got)
	}
	if got = lines("", wrote("1", "/state/bots/b1/USER.md")); len(got) != 1 || got[0] != tx.BotsDidFiles(1) {
		t.Fatalf("no folder: %q", got)
	}
	refused := wrote("1", "/bots/workspace/list.md")
	refused.Status = "declined"
	if got = lines("/state/bots/b1", refused, &AgentRenderItem{ID: "2", Kind: "command", Command: "rm a", Status: "declined", Completed: true}); len(got) != 0 {
		t.Fatalf("refused steps: %q", got)
	}
	ran := func(id, command string) *AgentRenderItem {
		return &AgentRenderItem{ID: id, Kind: "command", Command: command, Status: "completed", Completed: true}
	}
	if got = lines("/state/bots/b1", ran("1", `cat "/state/bots/b1/USER.md"`)); len(got) != 0 {
		t.Fatalf("reading its own files: %q", got)
	}
	got = lines("/state/bots/b1", ran("1", "ls /state/bots/b1/memory"), ran("2", "go test ./..."))
	if len(got) != 1 || got[0] != tx.BotsDidWork() {
		t.Fatalf("its own files and real work: %q", got)
	}
}

// What the bot does with Kong's tools never shows as the name of one.
func TestBotActsNeverNameATool(t *testing.T) {
	tx := locales.In("en")
	step := func(name, args, status string) *AgentRenderItem {
		return &AgentRenderItem{ID: name + args, Kind: "mcp_tool", ToolServer: "kong-ctrlmcp-direct", ToolName: name, Query: args, Status: status, Completed: true}
	}
	for _, name := range agentproto.CtrlMCPDirectToolNames() {
		for _, args := range []string{`{}`, `{"action":"add","content":"likes tea"}`, `{"action":"search"}`, `{"action":"save"}`, `{"action":"set","when":"always"}`} {
			for _, status := range []string{"completed", "failed"} {
				for _, act := range botActs(tx, "", "/state/bots/b1", []*AgentRenderItem{step(name, args, status)}, true) {
					for _, line := range append(act.steps, act.text) {
						if strings.Contains(line, "ctrlmcp") || strings.Contains(line, "_") {
							t.Errorf("%s %s %s reads %q", name, args, status, line)
						}
					}
				}
			}
		}
	}
	// A helper the bot starts is a line that names its work and opens it.
	began := step("work", `{"action":"start","about":"Reading the release notes","task":"Read them."}`, "completed")
	began.Output = `{"id":"sess-0123456789abcdef","started":true,"about":"Reading the release notes","answer":"user"}`
	if acts := botActs(tx, "", "/state/bots/b1", []*AgentRenderItem{began}, true); len(acts) != 1 || acts[0].text != tx.CtrlMcpSessionStartNamedFmt("Reading the release notes") || acts[0].sessionID != "sess-0123456789abcdef" {
		t.Errorf("a started helper reads %+v", acts)
	}
	began.Output = `{"id":"help-1","waiting":true,"about":"Reading the release notes"}`
	if acts := botActs(tx, "", "/state/bots/b1", []*AgentRenderItem{began}, true); len(acts) != 1 || acts[0].sessionID != "" {
		t.Errorf("a helper that waits reads %+v", acts)
	}
	kept := botActs(tx, "", "/state/bots/b1", []*AgentRenderItem{step("bot_memory", `{"action":"add","content":"likes tea"}`, "completed")}, true)
	if len(kept) != 1 || kept[0].text != tx.BotsDidNote() {
		t.Errorf("remembering reads %+v", kept)
	}
}
