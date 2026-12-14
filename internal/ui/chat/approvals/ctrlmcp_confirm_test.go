package approvals

import (
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

type ctrlMCPConfirmTestHost struct {
	Host
	lastReqID  string
	lastAction string
}

func (*ctrlMCPConfirmTestHost) MonoFontFamily() string            { return kit.DefaultMonoFont }
func (*ctrlMCPConfirmTestHost) ScaledDocFont(base float32) float32 { return base }
func (*ctrlMCPConfirmTestHost) ScaledCardMonoFont(b float32) float32 { return b }
func (*ctrlMCPConfirmTestHost) Surfaces(t *ui.Theme, p kit.Palette) kit.AgentSurfaceSpec {
	return kit.AgentSurfaces(0, t, p)
}
func (*ctrlMCPConfirmTestHost) RequestInFlight(string) bool { return false }
func (h *ctrlMCPConfirmTestHost) RespondRequest(_ string, reqID string, dec agentproto.RequestDecision) {
	h.lastReqID = reqID
	h.lastAction = dec.Action
}

func TestControlMCPSemanticConfirmationCards(t *testing.T) {
	tx := locales.In("zh-Hans")
	host := &ctrlMCPConfirmTestHost{}
	ctrl := New(host)

	reqs := []agentproto.PendingRequest{
		{
			ID:            "req-del-1",
			Kind:          agentproto.PendingRequestPermissions,
			SessionID:     "sess-root",
			ServerName:    "kong-ctrlmcp",
			ToolName:      "session_delete",
			Reason:        "Delete 2 session(s): remove stale scratch branches",
			ToolArguments: `{"session_ids":["sess-old-1","sess-old-2"],"force_worktree_cleanup":true,"reason":"remove stale scratch branches"}`,
		},
		{
			ID:            "req-mode-1",
			Kind:          agentproto.PendingRequestPermissions,
			SessionID:     "sess-root",
			ServerName:    "kong-ctrlmcp",
			ToolName:      "session_update",
			Reason:        `Raise permission mode on session "Build Pipeline" (workspace-write -> full-access)`,
			ToolArguments: `{"session_id":"sess-build","runtime_mode":"full-access"}`,
		},
		{
			ID:            "req-kong-1",
			Kind:          agentproto.PendingRequestPermissions,
			SessionID:     "sess-root",
			ServerName:    "kong-ctrlmcp",
			ToolName:      "kong_api",
			Reason:        "Make a bot that watches CI",
			ToolArguments: `{"method":"agent.bots.upsert","params":{"name":"CI Watcher"},"host":"studio"}`,
		},
	}

	tester := ui.NewTester(func(c *ui.Context) {
		p := kit.Colors(c.Theme().Dark)
		tones := kit.AgentChatTones(0, c.Theme(), p)
		ui.Column(c.Key("confirm-harness")).Fill().Padding(16).Gap(14).Background(p.Canvas).Children(func() {
			for _, req := range reqs {
				ctrl.renderPendingRequestCard(c, reqRenderCtx{
					Theme:     c.Theme(),
					Palette:   p,
					Tones:     tones,
					Tx:        tx,
					Req:       req,
					SessionID: "sess-root",
					DisableMotion: true,
				}, 1, false)
			}
		})
	}, 620, 560)
	tester.Frame()

	if !tester.HasText(tx.CtrlConfirmDeleteSessionsTitleFmt(2)) {
		t.Fatalf("missing semantic delete title, got %v", tester.Texts())
	}
	if !tester.HasText(tx.CtrlConfirmDeleteWorktreeWarn()) {
		t.Fatalf("missing worktree cleanup warning, got %v", tester.Texts())
	}
	if !tester.HasText(tx.CtrlConfirmRaiseModeTitle()) {
		t.Fatalf("missing raise mode title, got %v", tester.Texts())
	}

	// The assistant's change in Kong names what it changes and where.
	if !tester.HasText(tx.CtrlConfirmKongChangeTitle()) || !tester.HasText("Make a bot that watches CI") || !tester.HasText("agent.bots.upsert · studio") {
		t.Fatalf("missing the Kong change card, got %v", tester.Texts())
	}

	if err := tester.Click(tx.CtrlConfirmDeleteSessionsButton()); err != nil {
		t.Fatalf("click confirm delete failed: %v", err)
	}
	if host.lastReqID != "req-del-1" || host.lastAction != "accept" {
		t.Fatalf("expected accept on req-del-1, got (%q, %q)", host.lastReqID, host.lastAction)
	}

	if err := tester.Click(tx.CtrlConfirmRaiseModeButton()); err != nil {
		t.Fatalf("click allow higher mode failed: %v", err)
	}
	if host.lastReqID != "req-mode-1" || host.lastAction != "accept" {
		t.Fatalf("expected accept on req-mode-1, got (%q, %q)", host.lastReqID, host.lastAction)
	}

	if err := tester.Click(tx.CtrlConfirmKongChangeButton()); err != nil {
		t.Fatalf("click allow Kong change failed: %v", err)
	}
	if host.lastReqID != "req-kong-1" || host.lastAction != "accept" {
		t.Fatalf("expected accept on req-kong-1, got (%q, %q)", host.lastReqID, host.lastAction)
	}

	if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		f, err := os.Create(filepath.Join(dir, "ctrlmcp_confirm_cards.png"))
		if err != nil {
			t.Fatal(err)
		}
		if err := png.Encode(f, tester.Image()); err != nil {
			_ = f.Close()
			t.Fatal(err)
		}
		_ = f.Close()
	}

	hashedReq := agentproto.PendingRequest{
		Kind:       agentproto.PendingRequestPermissions,
		ServerName: "kong-ctrlmcp_34d5132d",
		ToolName:   "mcp_kong-ctrlmcp_34d5132d_schedule_delete",
	}
	if title, ok := controlMCPConfirmationTitle(tx, hashedReq); !ok || title != tx.CtrlConfirmDeleteScheduleTitle() {
		t.Fatalf("expected hashed Antigravity schedule_delete confirmation title, got (%q, %v)", title, ok)
	}
}
