package main

import (
	"os"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/locales"
)

// Picking another model while a turn runs offers to wait for the next turn. All
// three buttons fit the dialog in both languages, on a desktop and on a phone.
func TestSwitchDialogOffersTheNextTurn(t *testing.T) {
	for _, tc := range []struct {
		name, lang string
		w, h       int
	}{
		{"desktop-en", "en", 1180, 760},
		{"desktop-zh", "zh-Hans", 1180, 760},
		{"phone-en", "en", 375, 812},
		{"phone-zh", "zh-Hans", 375, 812},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newAgentTestHarness(t, nil)
			a := newApp()
			a.prefs.Interface.Language = tc.lang
			a.setTestAgentService(h.svc)
			proj, _, err := h.svc.AddProject("Kong", h.repoDir)
			if err != nil {
				t.Fatal(err)
			}
			sess, snap, err := h.svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
				ProjectID: proj.ID, Title: "Running", Engine: agentproto.EngineCodex, Model: "gpt-a",
			})
			if err != nil {
				t.Fatal(err)
			}
			for i := range snap.Sessions {
				snap.Sessions[i].Status = "running"
			}
			a.chatCtrl().ApplyAgentIndex(snap)
			a.chatCtrl().State.EnsureSessionView(sess.ID).Hydration.Hydrated = true

			tt := newTester(t, a)
			tt.SetLocale(tc.lang)
			tt.SetSize(tc.w, tc.h)
			a.chatCtrl().BindActivePaneToSession(sess.ID)
			tt.Frame()
			layout := a.wsCtrl().EnsureLayout()
			blk := layout.Blocks[layout.ActiveWindow().FocusedBlockID]
			pv := a.chatCtrl().State.EnsurePaneView(blk.ID)
			tx := locales.In(tc.lang)
			a.chatCtrl().SelectComposerEngineAndModel(tx, blk, pv, localServerID, agentproto.EngineCodex, "gpt-b", true)
			tt.Frame()
			tt.Advance(time.Second) // the sheet of a phone slides in
			tt.Frame()
			savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "switch-confirm-"+tc.name, tt.Tester)

			var row float32
			for i, label := range []string{tx.AgentSwitchConfirmNextTurn(), tx.AgentSwitchConfirmCancel(), tx.AgentSwitchConfirmAction()} {
				b, ok := tt.AccessByRole(ui.RoleButton, label)
				if !ok || b.Bounds.X < 0 || b.Bounds.X+b.Bounds.W > float32(tc.w) {
					t.Fatalf("button %q does not fit: %+v found=%v", label, b.Bounds, ok)
				}
				if i == 0 {
					row = b.Bounds.Y
				} else if tc.w > 400 && b.Bounds.Y != row {
					t.Fatalf("button %q left the row", label)
				}
			}
			click(t, tt, tx.AgentSwitchConfirmNextTurn())
			tt.Frame()
			if a.chatCtrl().State.MediaModals.SwitchConfirm.Open {
				t.Fatal("the dialog stayed open")
			}
			if model, _, _, _ := a.chatCtrl().AgentResolvePaneTurnOptions(blk, pv); model != "gpt-b" {
				t.Fatalf("the composer shows %q, want the pick for the next turn", model)
			}
		})
	}
}
