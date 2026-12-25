package bots

import (
	"slices"
	"testing"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
)

func TestWhenABotSpeaks(t *testing.T) {
	app := newFakeApp(bot("b1", "Assistant", func(v *agentproto.BotView) { v.Primary = true }))
	ctl := New(app)
	ctl.SetProfileOpen(true)
	tt := show(t, app, ctl, "chat-b1")
	open := func() {
		t.Helper()
		run(t, app.menus["bot-profile-menu-"+kit.LocalServerID+"/b1"](), tx.BotsVoice())
		tt.Frame()
		tt.Frame()
	}

	open()
	click(t, tt, ui.RoleButton, tx.BotsSave())
	if calls := app.takeCalls(); len(calls) != 0 {
		t.Fatalf("nothing changed, yet %q", calls)
	}
	open()
	click(t, tt, ui.RoleRadio, tx.BotsVoiceAlways())
	click(t, tt, ui.RoleButton, tx.BotsSave())
	if calls := app.takeCalls(); !slices.Equal(calls, []string{`upsert {"id":"b1","voice":"always"}`}) {
		t.Fatalf("calls = %q", calls)
	}
}
