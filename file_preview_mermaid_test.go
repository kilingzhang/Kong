package main

import (
	"bytes"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"

	"kong/internal/testpreview"
)

func TestParseMermaidFlowchart(t *testing.T) {
	d := parseMermaidDiagram("flowchart TD\n  A[Start] --> B{Ready?}\n  B -->|yes| C[Ship]\n  B -->|no| D[Wait]\n  C --> E((Done))\n")
	if d == nil || d.Kind != "flow" || d.Flow == nil {
		t.Fatalf("diagram = %+v", d)
	}
	if len(d.Flow.Nodes) != 5 || len(d.Flow.Edges) != 4 {
		t.Fatalf("nodes=%d edges=%d", len(d.Flow.Nodes), len(d.Flow.Edges))
	}
	if d.Flow.Nodes[1].Shape != "diamond" || d.Flow.Edges[1].Label != "yes" {
		t.Fatalf("node/edge parse = %+v / %+v", d.Flow.Nodes[1], d.Flow.Edges[1])
	}
	if d.Flow.Nodes[0].Label != "Start" {
		t.Fatalf("label = %q", d.Flow.Nodes[0].Label)
	}
}

func TestParseMermaidSequence(t *testing.T) {
	d := parseMermaidDiagram("sequenceDiagram\n  participant U as User\n  participant A as Agent\n  U->>A: Ask\n  A-->>U: Answer\n")
	if d == nil || d.Kind != "sequence" || d.Sequence == nil {
		t.Fatalf("diagram = %+v", d)
	}
	if len(d.Sequence.Participants) != 2 || len(d.Sequence.Messages) != 2 {
		t.Fatalf("participants=%d messages=%d", len(d.Sequence.Participants), len(d.Sequence.Messages))
	}
	if !d.Sequence.Messages[1].Dotted || d.Sequence.Messages[0].Text != "Ask" {
		t.Fatalf("messages = %+v", d.Sequence.Messages)
	}
}

func TestParseMermaidUnsupported(t *testing.T) {
	if got := parseMermaidDiagram("mindmap\n  root((Kong))\n"); got != nil {
		t.Fatalf("unsupported parsed: %+v", got)
	}
}

func TestMermaidMarkdownHeadlessSnapshots(t *testing.T) {
	dir := os.Getenv("KONG_RENDER_DIR")
	if dir == "" {
		t.Skip("KONG_RENDER_DIR not set")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	saveSnapshot := func(name string, tt *testpreview.Tester) {
		t.Helper()
		var buf bytes.Buffer
		if err := png.Encode(&buf, tt.Image()); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name+".png"), buf.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	_, a, proj, s1, _, _, _, _, _ := setupFilePreviewAgentApp(t, "zh-Hans")
	tt := testpreview.NewTester(t, a.view, 1280, 820)
	tt.SetTitleBar(ui.TitleBar{Height: defaultTitleBarHeight, Left: 74, Bottom: 32})
	a.bindActivePaneToSession(s1.ID)
	tt.Frame()
	chatID := a.ensureLayout().activeWindow().FocusedBlockID

	path := filepath.Join(proj.RootPath, "diagram.md")
	text := "# 流程\n\n```mermaid\nflowchart TD\n  A[收到需求] --> B{能复现吗?}\n  B -->|能| C[写测试]\n  B -->|不能| D[补日志]\n  C --> E((修复))\n  D --> E\n```\n\n```mermaid\nsequenceDiagram\n  participant U as 用户\n  participant A as Agent\n  U->>A: 描述问题\n  A-->>U: 给出修复\n```\n"
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	a.openFilePreviewFromBlock(chatID, proj.RootPath, filePreviewTarget{Path: path})
	tt.Frame()
	saveSnapshot("mermaid-light", tt)

	a.prefs.Interface.Scheme = 2
	tt.SetDark(true)
	tt.Frame()
	saveSnapshot("mermaid-dark", tt)
}
