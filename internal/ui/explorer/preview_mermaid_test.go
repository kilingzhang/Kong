package explorer

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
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

func TestMermaidCardRestoresDiagramAfterSourceView(t *testing.T) {
	ex, host := newTestController()
	const source = "```mermaid\ngraph LR\n A[Alpha] --> B[Beta]\n```"
	opts := &markdown.Options{
		Code: map[string]func(*ui.Context, *markdown.CodeBlockView){
			"mermaid": func(c *ui.Context, b *markdown.CodeBlockView) {
				ex.RenderMermaidBlock(c, kit.Colors(c.Theme().Dark), b)
			},
		},
	}
	shown := true
	tt := ui.NewTester(func(c *ui.Context) {
		if shown {
			markdown.View(c, source, opts)
		}
	}, 800, 550)
	const diagram = "Mermaid · Flowchart"
	tt.Frame()
	if _, ok := tt.Find(diagram); !ok {
		t.Fatalf("diagram did not render: %v", tt.Texts())
	}
	if err := tt.Click(host.Msg().FilePreviewModeSource()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if _, ok := tt.Find(diagram); ok || !tt.HasText("A[Alpha]") {
		t.Fatalf("the source view still showed the diagram or lost its text: %v", tt.Texts())
	}
	if err := tt.Click(host.Msg().FilePreviewModeRendered()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if _, ok := tt.Find(diagram); !ok {
		t.Fatal("switching back did not restore the diagram")
	}
	shown = false
	tt.Frame()
	shown = true
	tt.Frame()
	if _, ok := tt.Find(diagram); !ok {
		t.Fatal("reopening the card did not render the diagram")
	}
}
