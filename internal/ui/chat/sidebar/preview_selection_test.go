package sidebar

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

func popupContainsNamedNode(tt *ui.Tester, popup ui.AccessInfo, name string) bool {
	for _, info := range tt.AccessAll() {
		if info.Name != name || info.Bounds.W <= 0 || info.Bounds.H <= 0 {
			continue
		}
		if info.Bounds.X >= popup.Bounds.X-1 &&
			info.Bounds.X+info.Bounds.W <= popup.Bounds.X+popup.Bounds.W+1 &&
			info.Bounds.Y >= popup.Bounds.Y-1 &&
			info.Bounds.Y+info.Bounds.H <= popup.Bounds.Y+popup.Bounds.H+1 {
			return true
		}
	}
	return false
}

func TestHoverCardSelectionDisplayUpdates(t *testing.T) {
	now := time.Now()
	started := now.Add(-27 * time.Minute).UnixMilli()
	const title = "Device Connection Status and Metrics"

	host := &testHost{
		motion:   int(kit.MotionOff),
		projects: []agentproto.Project{{ID: "proj-1", Name: "Kong"}},
		sessions: []agentproto.Session{
			{
				ID:            "sess-1",
				ProjectID:     "proj-1",
				Title:         title,
				Status:        "running",
				TurnStartedAt: &started,
				UpdatedAt:     started,
				UserSelection: agentproto.ExecutionProfile{
					Driver: agentproto.DriverCodex,
					Model:  "auto/deepseek-v4.1-flash",
					Effort: "max",
				},
			},
		},
		selections: map[string]SessionSelectionDisplay{
			"sess-1": {
				Engine:     agentproto.EngineCodex,
				ModelLabel: "auto/deepseek-v4.1-flash",
				Effort:     "max",
			},
		},
	}

	shelves := ShelfState{WorkingExpanded: true}
	ctrl := New(host, &SearchState{ProjectFilterIDs: map[string]bool{}, MachineFilterIDs: map[string]bool{}}, &shelves, &PaletteState{}, new(string))
	tx := locales.In("zh-Hans")

	tt := ui.NewTester(func(c *ui.Context) {
		tTheme := &ui.Theme{Dark: false}
		p := kit.Colors(false)
		m := kit.Metrics(false)
		ui.Row(c).Fill().Background(p.Canvas).Children(func() {
			ui.Box(c).Width(288).FillHeight().Background(p.SurfaceSubtle).Children(func() {
				ctrl.RenderBody(c, tTheme, p, m, 10)
			})
			ui.Box(c).Grow(1).FillHeight().Background(p.Canvas)
		})
	}, 720, 760)
	tt.Frame()

	row, ok := tt.AccessByRole(ui.RoleButton, title)
	if !ok {
		t.Fatalf("missing session row %q; texts=%v", title, tt.Texts())
	}
	tt.Move(row.Bounds.X+row.Bounds.W/2, row.Bounds.Y+row.Bounds.H/2)
	tt.Frame()
	tt.Advance(200 * time.Millisecond)
	tt.Frame()

	card, ok := tt.AccessByRole(ui.RolePopup, title)
	if !ok {
		t.Fatalf("missing hover card popup %q; texts=%v", title, tt.Texts())
	}
	codexLabel := host.EngineDisplayLabel(tx, agentproto.EngineCodex)
	wantCodexModel := "auto/deepseek-v4.1-flash · " + kit.AgentEffortLabel(tx, "max")
	if !popupContainsNamedNode(tt, card, codexLabel) || !popupContainsNamedNode(tt, card, wantCodexModel) {
		t.Fatalf("expected initial Codex selection %q / %q in hover card; access=%+v", codexLabel, wantCodexModel, tt.AccessAll())
	}

	// Simulate cross-engine switch (effort cleared, new model display name shown).
	host.selections["sess-1"] = SessionSelectionDisplay{
		Engine:     agentproto.EngineAntigravity,
		ModelLabel: "Orchestrator (Neon)",
		Effort:     "",
	}
	tt.Frame()

	card, ok = tt.AccessByRole(ui.RolePopup, title)
	if !ok {
		t.Fatalf("missing hover card after engine switch; texts=%v", tt.Texts())
	}
	agyLabel := host.EngineDisplayLabel(tx, agentproto.EngineAntigravity)
	if !popupContainsNamedNode(tt, card, agyLabel) || !popupContainsNamedNode(tt, card, "Orchestrator (Neon)") {
		t.Fatalf("expected updated Antigravity selection %q / %q in hover card; access=%+v", agyLabel, "Orchestrator (Neon)", tt.AccessAll())
	}
	if popupContainsNamedNode(tt, card, wantCodexModel) || popupContainsNamedNode(tt, card, codexLabel) {
		t.Fatalf("stale Codex selection %q / %q still rendered in hover card", codexLabel, wantCodexModel)
	}

	// Simulate Orchestrator enabled on the session.
	host.selections["sess-1"] = SessionSelectionDisplay{
		Engine:       agentproto.EngineAntigravity,
		Orchestrator: true,
	}
	tt.Frame()

	card, ok = tt.AccessByRole(ui.RolePopup, title)
	if !ok {
		t.Fatalf("missing hover card in orchestrator mode; texts=%v", tt.Texts())
	}
	if !popupContainsNamedNode(tt, card, tx.SchedOrcCapsuleLabel()) {
		t.Fatalf("expected orchestrator label %q in hover card; access=%+v", tx.SchedOrcCapsuleLabel(), tt.AccessAll())
	}
	if popupContainsNamedNode(tt, card, "Orchestrator (Neon)") {
		t.Fatalf("stale model label still rendered in orchestrator mode")
	}
}
