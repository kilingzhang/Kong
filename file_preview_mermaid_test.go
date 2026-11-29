package main

import (
	"bytes"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"kong/internal/testpreview"
	"kong/internal/ui/kit"
)

func TestMermaidRenderAllCoreDiagramTypes(t *testing.T) {
	cases := []struct {
		name     string
		wantType string
		code     string
	}{
		{
			name:     "flowchart-subgraphs-cjk-newlines",
			wantType: "flowchart",
			code: `flowchart LR
  subgraph Discovery["发现层"]
    D1["iCloud Auto-Mesh\nCloudKit Private DB + KVS\n(仅存名片/HPKE加密凭证/中继配置)"]
    D2["局域网发现\nmDNS (_kong._tcp.local.)\n+ Ed25519签名UDP多播"]
    D3["手动配对\nPairingBundle v2 / 6位PIN"]
  end
  subgraph Transport["传输层"]
    T0["Tier 0: Local / LAN\nHTTPS :8421 (TLS Pinning)"]
    T1["Tier 1: Cross-Network\nIroh P2P (QUIC + 自动UDP打洞)\nTailscale (Auto/Built-in)"]
    T2["Tier 2: Fallback\n自建 kong-relay (内层E2E TLS)\nSSH ControlMaster 隧道"]
  end
  subgraph Sync["同步与终端"]
    S1["kong.control.v1 (WS)\nBootstrap + Index Delta + Event Replay"]
    S2["kong.terminal.v1 (Binary WS)\nPTY VT 帧流"]
  end
  Discovery --> Transport --> Sync
`,
		},
		{
			name:     "sequence-advanced",
			wantType: "sequence",
			code: `sequenceDiagram
  autonumber
  actor U as 用户
  participant K as Kong
  participant S as Server
  U->>K: 描述问题
  activate K
  K->>S: 发起同步
  Note right of S: 增量索引
  alt 命中缓存
    S-->>K: Delta 响应
  else 全量重建
    S-->>K: Bootstrap
  end
  deactivate K
  K-->>U: 渲染完成
`,
		},
		{
			name:     "state-v2",
			wantType: "state",
			code: `stateDiagram-v2
  [*] --> Idle
  Idle --> Streaming: send
  Streaming --> Settled: done
  Streaming --> Failed: error
  Settled --> [*]
`,
		},
		{
			name:     "class",
			wantType: "class",
			code: `classDiagram
  class Session {
    +string ID
    +Run() error
  }
  class Turn {
    +string Status
  }
  Session "1" --> "*" Turn : owns
`,
		},
		{
			name:     "er",
			wantType: "er",
			code: `erDiagram
  PROJECT ||--o{ SESSION : contains
  SESSION ||--o{ TURN : records
`,
		},
		{
			name:     "mindmap",
			wantType: "mindmap",
			code: `mindmap
  root((Kong))
    Preview
      Mermaid
      Markdown
    Mesh
      iCloud
      LAN
`,
		},
		{
			name:     "pie",
			wantType: "pie",
			code: `pie showData
  title Traffic Split
  "Local LAN" : 58
  "Iroh P2P" : 31
  "Relay" : 11
`,
		},
		{
			name:     "gantt",
			wantType: "gantt",
			code: `gantt
  title Release Plan
  dateFormat YYYY-MM-DD
  section Core
  Parser :done, a1, 2026-11-01, 3d
  UI     :active, a2, after a1, 4d
`,
		},
		{
			name:     "timeline",
			wantType: "timeline",
			code: `timeline
  title Kong Milestones
  2026-09 : Core Engine
  2026-10 : Multi-Host Mesh
  2026-11 : Pele Mermaid SVG
`,
		},
		{
			name:     "gitgraph",
			wantType: "gitGraph",
			code: `gitGraph
  commit id: "init"
  branch feat/mermaid
  checkout feat/mermaid
  commit id: "pele"
  checkout main
  merge feat/mermaid
`,
		},
		{
			name:     "xychart",
			wantType: "xychart",
			code: `xychart-beta
  title "Latency (ms)"
  x-axis [LAN, P2P, Relay]
  y-axis "ms" 0 --> 120
  bar [8, 28, 86]
`,
		},
		{
			name:     "quadrant",
			wantType: "quadrantChart",
			code: `quadrantChart
  title Rendering Tradeoffs
  x-axis Low Effort --> High Effort
  y-axis Low Quality --> High Quality
  "Pele SVG": [0.25, 0.92]
  "Regex Toy": [0.15, 0.2]
`,
		},
	}

	lightPal := kit.Colors(false)
	darkPal := kit.Colors(true)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for _, dark := range []bool{false, true} {
				pal := lightPal
				if dark {
					pal = darkPal
				}
				res := renderMermaidSVG(nil, tc.code, dark, pal, "", "")
				if res == nil || res.SVG == nil {
					t.Fatalf("dark=%v render failed: %+v", dark, res)
				}
				if string(res.DiagramType) != tc.wantType {
					t.Fatalf("dark=%v type = %q, want %q", dark, res.DiagramType, tc.wantType)
				}
				if res.Width <= 0 || res.Height <= 0 {
					t.Fatalf("dark=%v invalid size %vx%v", dark, res.Width, res.Height)
				}
				if strings.Contains(res.RawSVG, "color-mix(") {
					t.Fatalf("dark=%v unresolved color-mix in svg", dark)
				}
				if strings.Contains(res.RawSVG, `\n`) {
					t.Fatalf("dark=%v literal \\n leaked into rendered svg", dark)
				}
				if unsup := res.SVG.Unsupported(); len(unsup) > 0 {
					t.Fatalf("dark=%v svg has unsupported features for MyGo: %v", dark, unsup)
				}
			}
		})
	}
}

func TestMermaidRenderInvalidFallback(t *testing.T) {
	res := renderMermaidSVG(nil, "notADiagramType\n  foo --> bar\n", false, kit.Colors(false), "", "")
	if res == nil || res.SVG != nil {
		t.Fatalf("expected nil svg for unknown diagram type, got %+v", res)
	}
}

func TestMermaidRenderCacheHits(t *testing.T) {
	pal := kit.Colors(false)
	code := "flowchart LR\n  A[Alpha] --> B[Beta]\n"
	r1 := renderMermaidSVG(nil, code, false, pal, "", "")
	r2 := renderMermaidSVG(nil, code, false, pal, "", "")
	if r1 == nil || r1.SVG == nil || r1 != r2 {
		t.Fatalf("expected cached pointer reuse, got r1=%p r2=%p", r1, r2)
	}
}

func TestMermaidMarkdownToggleAndLightbox(t *testing.T) {
	_, a, proj, s1, _, _, _, _, _ := setupFilePreviewAgentApp(t, "zh-Hans")
	tt := testpreview.NewTester(t, a.view, 1280, 820)
	tt.SetTitleBar(ui.TitleBar{Height: defaultTitleBarHeight, Left: 74, Bottom: 32})
	a.bindActivePaneToSession(s1.ID)
	tt.Frame()
	chatID := a.ensureLayout().activeWindow().FocusedBlockID

	path := filepath.Join(proj.RootPath, "mesh.md")
	text := "# 组网\n\n```mermaid\nflowchart LR\n  subgraph Discovery[\"发现层\"]\n    D1[\"iCloud Auto-Mesh\\nCloudKit Private DB\"]\n    D2[\"局域网发现\\nmDNS\"]\n  end\n  subgraph Transport[\"传输层\"]\n    T0[\"Tier 0: LAN\"]\n    T1[\"Tier 1: Iroh P2P\"]\n  end\n  Discovery --> Transport\n```\n"
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	a.openFilePreviewFromBlock(chatID, proj.RootPath, filePreviewTarget{Path: path})
	tt.Frame()

	// Clicking the toggle switches to source view and back.
	if err := tt.Click(a.msg().FilePreviewModeSource()); err != nil {
		t.Fatalf("click mermaid source toggle: %v", err)
	}
	tt.Frame()
	if _, ok := tt.Find(a.msg().FilePreviewModeRendered()); !ok {
		t.Fatal("expected mermaid preview toggle after switching to source view")
	}
	if err := tt.Click(a.msg().FilePreviewModeRendered()); err != nil {
		t.Fatalf("click mermaid preview toggle: %v", err)
	}
	tt.Frame()
	if _, ok := tt.Find("Mermaid · Flowchart"); !ok {
		t.Fatal("expected mermaid svg element after toggling back")
	}

	// Clicking the zoom button opens the workspace lightbox with the SVG.
	if err := tt.Click(a.msg().AgentImagePreviewZoomIn()); err != nil {
		t.Fatalf("click mermaid zoom button: %v", err)
	}
	tt.Frame()
	if !a.agent.mediaModals.imagePreview.open || a.agent.mediaModals.imagePreview.src == nil {
		t.Fatalf("expected lightbox open with mermaid svg, got %+v", a.agent.mediaModals.imagePreview)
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
	tt := testpreview.NewTester(t, a.view, 1280, 920)
	tt.SetTitleBar(ui.TitleBar{Height: defaultTitleBarHeight, Left: 74, Bottom: 32})
	a.bindActivePaneToSession(s1.ID)
	tt.Frame()
	chatID := a.ensureLayout().activeWindow().FocusedBlockID

	path := filepath.Join(proj.RootPath, "diagram.md")
	text := "# 组网与多图表示例\n\n```mermaid\nflowchart LR\n  subgraph Discovery[\"发现层\"]\n    D1[\"iCloud Auto-Mesh\\nCloudKit Private DB + KVS\\n(仅存名片/HPKE加密凭证/中继配置)\"]\n    D2[\"局域网发现\\nmDNS (_kong._tcp.local.)\\n+ Ed25519签名UDP多播\"]\n    D3[\"手动配对\\nPairingBundle v2 / 6位PIN\"]\n  end\n  subgraph Transport[\"传输层\"]\n    T0[\"Tier 0: Local / LAN\\nHTTPS :8421 (TLS Pinning)\"]\n    T1[\"Tier 1: Cross-Network\\nIroh P2P (QUIC + 自动UDP打洞)\\nTailscale (Auto/Built-in)\"]\n    T2[\"Tier 2: Fallback\\n自建 kong-relay (内层E2E TLS)\\nSSH ControlMaster 隧道\"]\n  end\n  subgraph Sync[\"同步与终端\"]\n    S1[\"kong.control.v1 (WS)\\nBootstrap + Index Delta + Event Replay\"]\n    S2[\"kong.terminal.v1 (Binary WS)\\nPTY VT 帧流\"]\n  end\n  Discovery --> Transport --> Sync\n```\n\n```mermaid\nsequenceDiagram\n  participant U as 用户\n  participant K as Kong\n  participant S as Server\n  U->>K: 描述问题\n  K->>S: 同步上下文\n  Note right of S: 增量索引\n  S-->>K: Delta 响应\n  K-->>U: 渲染完成\n```\n\n```mermaid\nmindmap\n  root((Kong))\n    Preview\n      Mermaid\n      Markdown\n    Mesh\n      iCloud\n      Iroh P2P\n```\n"
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	a.openFilePreviewFromBlock(chatID, proj.RootPath, filePreviewTarget{Path: path})
	tt.Frame()
	tt.Frame()
	saveSnapshot("mermaid-light", tt)

	a.prefs.Interface.Scheme = 2
	tt.SetDark(true)
	tt.Frame()
	tt.Frame()
	saveSnapshot("mermaid-dark", tt)

	// Zoom the file preview pane to full width (~960pt, matching the chat column)
	// and capture both light and dark views plus the vector lightbox.
	if w := a.ensureLayout().activeWindow(); w != nil {
		w.ZoomedBlockID = w.FocusedBlockID
	}
	a.prefs.Interface.Scheme = 1
	tt.SetDark(false)
	tt.Frame()
	tt.Frame()
	saveSnapshot("mermaid-wide-light", tt)

	a.prefs.Interface.Scheme = 2
	tt.SetDark(true)
	tt.Frame()
	tt.Frame()
	saveSnapshot("mermaid-wide-dark", tt)
}
