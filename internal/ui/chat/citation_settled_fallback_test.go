package chat

import (
	"testing"

	"github.com/egoist/mygo/ui"

	markdownui "kong/internal/ui/chat/markdown"
	translationui "kong/internal/ui/chat/translation"
	"kong/internal/ui/kit"
	"kong/locales"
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

	sv := ctrl.State.EnsureSessionView(session)
	pv := ctrl.State.EnsurePaneView(blockID)
	tx := locales.In("en")
	item := &AgentRenderItem{
		ID: "commentary-1", TurnID: "turn-settled", Kind: "commentary",
		Phase: "commentary", Completed: true, Status: "completed", Text: text,
	}

	tt := ui.NewTesterWith(func(c *ui.Context) {
		p := kit.Colors(c.Theme().Dark)
		ui.Column(c).Padding(16).Children(func() {
			chatCol := ui.Column(c.Key("chat-col")).FillWidth().Selectable()
			chatCol.Bind(&pv.MdLayout.ChatColHandle)
			pv.MdLayout.ChatColID = chatCol.ID()
			chatCol.Children(func() {
				ctrl.renderSettledEmptyReplyFallbackNote(c, AgentTimelineTraceCtx{
					T: c.Theme(), P: p, Tones: kit.AgentChatTones(0, c.Theme(), p), Tx: tx,
					Pv: pv, BlockID: blockID, Sv: sv, ProjectRoot: "/tmp", TraceKey: "turn-settled",
				}, AgentTurnSegment{TurnID: "turn-settled", TraceItems: []*AgentRenderItem{item}}, nil)
			})
		})
	}, 520, 420, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	tt.Frame()

	roots := pv.Citations.CitationMessageElementIDs[item.ID]
	if len(roots) == 0 {
		t.Fatal("settled fallback text did not register a citation root")
	}
	for _, root := range roots {
		if pv.Citations.CitationMessageIDs[root] != item.ID {
			t.Fatalf("citation root %d maps to %q, want %q", root, pv.Citations.CitationMessageIDs[root], item.ID)
		}
	}
	if bounds := pv.MdLayout.itemBounds[item.ID]; bounds.H <= 0 {
		t.Fatalf("settled fallback citation bounds = %#v, want a visible height", bounds)
	}
}
