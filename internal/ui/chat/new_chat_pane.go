package chat

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// newChat is the pane of a chat in which nothing was said yet: the message box
// stands in the middle, under a greeting and before a sky.
type newChat struct {
	chatPane
	// Proj is the project the chat is for.
	Proj func() agentproto.Project
	// Begun is for a chat the computer has made already.
	Begun bool
}

func (n newChat) render() {
	off := func() bool {
		proj := n.Proj()
		return (proj.IsCreation() || n.Sess().IsCreation()) && !n.creationEnabledForProject(proj.ID)
	}
	live.Show(off, func() {
		n.RenderNotice("creation-disabled-"+n.Blk.ID, "info", n.Tx.CreationModeDisabled())
	}, func() {
		live.Sync(n.follow)
		n.page()
	})
}

// follow has the box go by the project: by what was written and picked there
// last.
func (n newChat) follow() {
	proj := n.Proj()
	if !n.Begun {
		n.Pv.DevicePlacement.SelectHost(n.paneChatServerID(n.Blk))
		n.ensurePaneComposerDraftRestored(n.Blk, n.Pv, proj.ID)
		n.syncDraftComposerSelection(n.Blk, n.Pv, proj.ID)
		return
	}
	sess := n.Sess()
	kept := sess.EffectiveUserSelection()
	if strings.TrimSpace(kept.Model) == "" && strings.TrimSpace(kept.Effort) == "" &&
		agentproto.NormalizeRuntimeMode(sess.RuntimeMode) != agentproto.RuntimeModeReadOnly {
		n.syncEmptySessionComposerSelection(n.Blk, n.Pv, proj.ID)
	}
}

// sidePad is the room beside the box.
func (n newChat) sidePad() float32 {
	switch vp := n.Host.Viewport(); {
	case vp.DockedComposer && vp.IsCompact():
		return 12
	case vp.IsShort():
		return 16
	}
	return 20
}

func (n newChat) page() {
	most := func() float32 { return n.Host.AgentNewSessionMaxWidth(n.PaneW()) }
	lane := live.Of(func() kit.ChatCanvasLane { return n.Host.ResolveTDChatLane(n.Blk, n.PaneW(), n.sidePad(), most()) })
	page := ui.Column().Key("new-chat-"+n.Blk.ID).Style(s.Width(s.Fill), s.Height(s.Fill), s.MinWidth(0), s.Overflow(s.Clip), s.Align(s.Center),
		s.PaddingTop(16), s.PaddingBottom(20),
		s.PaddingLeft(live.Of(func() float32 { return n.sidePad() + lane().InsetStart })),
		s.PaddingRight(live.Of(func() float32 { return n.sidePad() + lane().InsetEnd })))
	n.sky(page)
	page.Children(func() {
		// What is above the middle and what is below it stand in the golden
		// ratio.
		ui.Box().Style(s.Grow(kit.GoldenMinor), s.MinHeight(4))
		middle := ui.Column().Style(s.Width(s.Fill), s.MaxWidth(live.Of(most)), s.MinWidth(0), s.Gap(13), s.Align(s.Center))
		middle.OnPointer(func(ui.PointerEvent) {}) // a press here is none on the sky
		middle.Children(func() {
			n.setupNotices()
			greeting := live.Of(func() string { return n.talkGreeting(n.Tx, n.Blk) })
			ui.Text(greeting).Style(s.FontSize(kit.FontDisplay), s.FontWeight(kit.WeightMedium), s.TextColor(n.P.Text), s.TextAlign(s.Center)).
				Role(ui.RoleHeading).Level(1)
			n.connectionNotice(nil)
			if !n.Begun {
				kit.RenderDevicePlacementNoMatch("new-session-placement-"+n.Blk.ID, n.P, n.Tx, &n.Pv.DevicePlacement)
			}
			n.translationFailed()
			n.sendNotices()
			b := newComposer(n.chatPane, true)
			b.Width, b.Submit = func() float32 { return lane().Width }, n.submit
			b.render()
			n.flowSteps()
		})
		ui.Box().Style(s.Grow(kit.GoldenInv), s.MinHeight(8))
	})
}

func (n newChat) submit(text string) {
	if (strings.TrimSpace(text) == "" && !agentHasSendableContent(n.Pv)) || n.Pv.Creating.CreatingSession {
		return
	}
	if !kit.MotionContextDisabled() {
		n.Pv.Cosmos.TriggerSubmitPulse(ui.Current().Now())
	}
	n.AgentSubmitOrSteer(n.Blk.ID, AgentPrepareSubmitText(n.Pv, text))
}

// sky draws the sky behind the page, which answers the pointer. It holds still
// while the user works in another window, so an idle Kong left open beside other
// apps redraws nothing.
func (n newChat) sky(page ui.Element) {
	c, sky := ui.Current(), &n.Pv.Cosmos
	rests := live.Of(func() bool { return n.Host.IsMainSurfaceHidden() || kit.WorkspaceResizeMoving() })
	away := func() bool { return !c.WindowActive().Get() }
	kit.NewSessionCosmos(page, n.P, sky, func() kit.NewSessionCosmosOpts {
		return kit.NewSessionCosmosOpts{
			SeedOverride: n.State.CosmosSeedOverride, MotionDisabled: rests() || kit.PageBehindSheet(), Paused: away(),
		}
	})
	if kit.MotionContextDisabled() {
		return
	}
	answers := func() bool { return ui.Untrack(func() bool { return !rests() && !away() }) }
	page.OnPointerMove(func(x, y float32) {
		live.Quiet()
		if answers() {
			sky.RecordPointer(c.Now(), x, y, true)
		}
	}).OnHover(func(in bool) {
		live.Quiet()
		if !in {
			sky.RecordPointer(c.Now(), 0, 0, false)
		}
	}).OnPointer(func(ev ui.PointerEvent) {
		live.Quiet()
		if ev.Kind == ui.PointerPress && ev.Button == 0 && answers() {
			sky.SummonStarfuryClick(c.Now(), n.State.CosmosSeedOverride, ev.X, ev.Y)
		}
	})
}
