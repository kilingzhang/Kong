package bots

import (
	"fmt"
	"slices"
	"testing"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
)

// What a Bot started stays on its page when it is archived: more of it comes
// when asked for, a search finds it, and opening it gives it back
// (docs/specs/session-list.md 6).
func TestTheBotsPageListsItsArchivedWork(t *testing.T) {
	app := newFakeApp(bot("b1", "Assistant", func(v *agentproto.BotView) { v.Primary = true }))
	app.work = []WorkSession{{ID: "w-now", Title: "Trim docs", ProjectName: "Kong", MayShowInList: true}}
	for i := range 130 {
		app.archivedWork = append(app.archivedWork, WorkSession{ID: fmt.Sprintf("w-old-%03d", i), Title: fmt.Sprintf("Old errand %03d", i), Archived: true})
	}
	ctl := New(app)
	app.shown = "chat-b1"
	ctl.SetProfileOpen(true)
	tt := show(t, app, ctl, "chat-b1")
	click(t, tt, ui.RoleRadio, tx.BotsProfileTabSessions())
	inOrder(t, tt, "Trim docs", "Old errand 000")

	retype(t, tt, tx.BotsSessionsSearch(), "errand 129")
	click(t, tt, ui.RoleButton, "Old errand 129")
	if !slices.Equal(app.workOpens, []string{"w-old-129"}) {
		t.Fatalf("opened %v, want the archived one in Sessions", app.workOpens)
	}
	click(t, tt, ui.RoleButton, tx.BotsSearchClear())

	st := ctl.pages["local/b1"]
	if st == nil {
		t.Fatalf("no page of the Bot among %v", ctl.pages)
	}
	end := func() {
		st.workScroll.ScrollTo(0, st.workScroll.MaxY())
		frames(tt)
	}
	end()
	click(t, tt, ui.RoleButton, tx.ShowMoreFmt(50))
	end()
	click(t, tt, ui.RoleButton, tx.ShowMoreFmt(30))
	end()
	if !tt.HasText("Old errand 129") || tt.HasText(tx.ShowMoreFmt(30)) {
		t.Errorf("the end of the list shows %v", tt.Texts())
	}
}
