package chat

import (
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	markdownui "kong/internal/ui/chat/markdown"
	translationui "kong/internal/ui/chat/translation"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

func TestSettledEmptyReplyFallbackRegistersCitation(t *testing.T) {
	const (
		blockID = "block-settled-fallback"
		session = "sess-settled-fallback"
		text    = "The release note is already correct; only the citation metadata was missing."
	)

	fake := newFakeChatHost()
	ctrl, _ := newTestChatController(fake)
	ctrl.Host = &userBubbleTestHost{
		backgroundRunningTestHost: &backgroundRunningTestHost{fakeChatHost: fake},
		trans:                     &translationui.Controller{},
		md:                        markdownui.New(&userBubbleMDHost{}),
		layout:                    fake.layout,
	}
	fake.layout.Blocks[blockID] = &kit.UIBlock{ID: blockID, SessionID: session}

	item := &AgentRenderItem{
		ID: "commentary-1", TurnID: "turn-settled", Kind: "commentary",
		Phase: "commentary", Completed: true, Status: "completed", Text: text,
	}

	tt := ui.NewTesterWith(func() {
		cp := testPane(ctrl, fake.layout.Blocks[blockID], 520)
		ui.Column().Style(s.Padding(16)).Children(func() {
			trace{
				chatPane: cp, Key: "turn-settled",
				Seg:     live.Just(AgentTurnSegment{TurnID: "turn-settled", TraceItems: []*AgentRenderItem{item}}),
				Sum:     live.Just(AgentTurnTraceSummary{}),
				NoReply: live.Just(true),
			}.render()
		})
	}, 520, 420, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	t.Cleanup(tt.Close)
	tt.Frame()

	if !tt.HasText(text) {
		t.Fatalf("the last thing it said does not stand for the answer; texts=%v", tt.Texts())
	}
	places := ctrl.State.EnsurePaneView(blockID).Places[item.ID]
	if len(places) == 0 {
		t.Fatal("what stands for the answer can't be quoted")
	}
	if bounds := places[0].LayoutBounds(); bounds.H <= 0 {
		t.Fatalf("it stands at %#v, want a visible height", bounds)
	}
}
