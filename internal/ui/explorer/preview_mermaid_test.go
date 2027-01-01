package explorer

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"kong/internal/previewfmt"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

func drawMermaid(code string, dark bool) *mermaidRendered {
	theme, _ := mermaidThemeFor(dark, kit.Colors(dark), "", "")
	return previewfmt.RenderMermaidSVG(code, theme)
}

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

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for _, dark := range []bool{false, true} {
				res := drawMermaid(tc.code, dark)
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
	res := drawMermaid("notADiagramType\n  foo --> bar\n", false)
	if res == nil || res.SVG != nil {
		t.Fatalf("expected nil svg for unknown diagram type, got %+v", res)
	}
}

func TestMermaidRenderCacheHits(t *testing.T) {
	code := "flowchart LR\n  A[Alpha] --> B[Beta]\n"
	r1 := drawMermaid(code, false)
	r2 := drawMermaid(code, false)
	if r1 == nil || r1.SVG == nil || r1 != r2 {
		t.Fatalf("expected cached pointer reuse, got r1=%p r2=%p", r1, r2)
	}
}

func TestDiagramAndItsSource(t *testing.T) {
	ex, host := newTestController()
	shown := true
	tt := host.open(t, 800, 550, func(_ *ui.Theme, p kit.Palette) {
		live.Show(func() bool { return shown }, func() {
			markdown.View("```mermaid\ngraph LR\n A[Alpha] --> B[Beta]\n```", &markdown.Options{
				Code: map[string]func(*markdown.CodeBlockView){"mermaid": func(b *markdown.CodeBlockView) { ex.RenderMermaidBlock(p, b) }},
			})
		})
	})
	tx := host.Tx()
	diagram := func() (ui.AccessInfo, bool) { return tt.AccessByRole(ui.RoleImage, "Mermaid · Flowchart") }
	at, ok := diagram()
	if !ok || at.Bounds.W < 50 || at.Bounds.H < 20 {
		t.Fatalf("the diagram: %v, %+v, %v", ok, at.Bounds, tt.Texts())
	}
	tt.click(tx.FilePreviewModeSource())
	if _, ok := diagram(); ok || !tt.HasText("A[Alpha]") {
		t.Fatalf("the source shows %v", tt.Texts())
	}
	tt.click(tx.FilePreviewModeRendered())
	if at, ok = diagram(); !ok {
		t.Fatal("the diagram did not come back")
	}
	tt.ClickAt(ui.Point{X: at.Bounds.X + at.Bounds.W/2, Y: at.Bounds.Y + at.Bounds.H/2})
	if v := host.viewer; v.Src == nil || v.Label != "Mermaid · Flowchart" || v.Width < 50 {
		t.Errorf("a click opens %+v", v)
	}
	tt.set(func() { shown = false })
	tt.set(func() { shown = true })
	if _, ok := diagram(); !ok {
		t.Fatal("the card shows no diagram when it opens again")
	}
}

func TestDiagramFitsItsCard(t *testing.T) {
	at := func(w, h, room float32) mermaidFit { return fitMermaid(&mermaidRendered{Width: w, Height: h}, room) }
	for _, tc := range []struct {
		name string
		got  mermaidFit
		want mermaidFit
	}{
		{"small", at(300, 200, 800), mermaidFit{w: 300, h: 200}},
		{"a little wide", at(1000, 400, 820), mermaidFit{w: 800, h: 320}},
		{"very wide", at(2000, 200, 820), mermaidFit{w: 1560, h: 156, aside: true}},
		{"high", at(500, 1000, 820), mermaidFit{w: 500, h: 1000, upward: true}},
		{"wide and high", at(2000, 4000, 820), mermaidFit{w: 1560, h: 3120, aside: true, upward: true}},
		{"no room yet", at(500, 300, 0), mermaidFit{w: 500, h: 300}},
	} {
		if tc.got != tc.want {
			t.Errorf("%s: %+v, want %+v", tc.name, tc.got, tc.want)
		}
	}
}
