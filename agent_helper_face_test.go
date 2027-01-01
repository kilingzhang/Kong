package main

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/testpreview"
	"kong/internal/ui/chat"
	"kong/internal/ui/kit"
)

// A helper is the same character in its chat, in the list of helpers and on its
// own page, whatever it is known by there.
func TestAHelperKeepsItsCharacter(t *testing.T) {
	h, a, _, parent, _, subBeta, _, _ := seedSubagentUIApp(t, int(kit.MotionOff), "en")
	now := time.Now().UnixMilli()
	sv := a.chatCtrl().State.EnsureSessionView(parent.ID)
	for i, add := range []struct{ id, path, title, status string }{
		{"th-delta", "/root/font_sizes", "Font Sizes", agentproto.SubagentStatusRunning},
		{"th-eps", "/root/dark_colors", "Dark Colors", agentproto.SubagentStatusWaiting},
		{"th-zeta", "/root/old_themes", "Old Themes", agentproto.SubagentStatusFailed},
	} {
		started := now - int64(i+2)*11_000
		sub, _, _, err := h.svc.UpsertSubagentSession(agentproto.UpsertSubagentSessionOptions{
			ParentSessionID: parent.ID, ParentThreadID: "th-parent", ParentTurnID: "turn-2", ThreadID: add.id, SubagentID: "codex:" + add.id,
			AgentPath: add.path, Origin: agentproto.SubagentOriginProviderNative, Status: add.status, Model: "gpt-5.4", ReasoningEffort: "medium", StartedAtMs: started,
		})
		if err != nil {
			t.Fatal(err)
		}
		sv.Items = append(sv.Items, &chat.AgentRenderItem{
			ID: "subagent:" + add.id, TurnID: "turn-2", Kind: "subagent", Completed: add.status == agentproto.SubagentStatusFailed, Status: add.status, StartedAtMs: started,
			Subagents: []agentproto.SubagentStateMeta{{
				SubagentID: "codex:" + add.id, SessionID: sub.ID, ThreadID: add.id, AgentPath: add.path, Title: add.title,
				Origin: agentproto.SubagentOriginProviderNative, Model: "gpt-5.4", Status: add.status, StartedAtMs: started,
			}},
		})
	}
	a.chatCtrl().ApplyAgentIndex(h.svc.StoreSnapshot())
	looks := map[agentproto.BotAvatar]bool{}
	for _, it := range sv.Items {
		if it.Kind != "subagent" {
			continue
		}
		meta := it.Subagents[0]
		sess, ok := a.chatCtrl().AgentFindSessionAny(meta.SessionID)
		if !ok {
			t.Fatalf("%s has no session", meta.Title)
		}
		in := kit.SubagentSeed(meta)
		if on := kit.HelperSeed(&sess); in == "" || in != on {
			t.Errorf("%s is %q in the chat and %q on its page", meta.Title, in, on)
		}
		looks[kit.HelperLook(in)] = true
	}
	if len(looks) < 5 {
		t.Errorf("six helpers have only %d looks", len(looks))
	}

	a.prefs.Interface.ThreadDetailsOpen = true
	tt := testpreview.NewTester(t, a.inWindow(), 1440, 820)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true, TextScale: 1})
	a.chatCtrl().BindActivePaneToSession(parent.ID)
	tt.SetScale(2)
	frames := func() {
		for range 4 {
			tt.Frame()
		}
	}
	shot := func(name string) {
		if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
			writeRender(t, dir, name, tt)
		}
	}
	frames()
	press := func(part string) {
		t.Helper()
		for _, n := range tt.AccessAll() {
			if strings.Contains(n.Name, part) && n.Role == ui.RoleButton && n.Bounds.W > 0 {
				tt.ClickAt(ui.Point{X: n.Bounds.X + n.Bounds.W/2, Y: n.Bounds.Y + n.Bounds.H/2})
				frames()
				return
			}
		}
		t.Fatalf("nothing to press named %q: %v", part, tt.Texts())
	}
	press("5 subagents")
	press(a.tx().HelpersFinished())
	tt.MoveTo(ui.Point{X: 4, Y: 4})
	frames()
	for _, title := range []string{"Font Sizes", "Dark Colors", "Old Themes"} {
		if !tt.HasText(title) {
			t.Errorf("%q does not show: %v", title, tt.Texts())
		}
	}
	shot("helpers.png")
	tt.SetDark(true)
	frames()
	shot("helpers-dark.png")
	tt.SetDark(false)

	if !tt.HasText(a.tx().HelperNeedsYou()) {
		t.Errorf("the list does not say who waits for the user: %v", tt.Texts())
	}

	page := a.chatCtrl().State.EnsureSessionView(subBeta.ID)
	page.Hydration.Hydrated, page.Status = true, "running"
	_ = a.companion().OpenSubagentPane(subBeta.ID, a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID)
	frames()
	if !tt.HasText(a.tx().AgentSubagentRunsOnItsOwn()) {
		t.Errorf("the page of the helper does not show: %v", tt.Texts())
	}
	shot("helper-page.png")
}
