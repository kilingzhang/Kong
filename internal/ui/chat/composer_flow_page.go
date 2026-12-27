package chat

import (
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/client/gateway"
	"kong/internal/ui/kit"
	"kong/locales"
)

// The message box under the canvas of the Workflow page: that of a new chat,
// whose message starts the Workflow the page shows (docs/specs/workflows.md
// 4.6). It stands in no window, and its text is kept apart from what is written
// for a new chat of the project.

const flowPageBlock = "workflow-start"

// FlowPageBox describes the message box of the Workflow page.
type FlowPageBox struct {
	Theme   *ui.Theme
	Palette kit.Palette
	Tx      locales.Messages
	Pick    agentchat.FlowPick
	Width   float32
}

func (a *Controller) flowPageBox() (*kit.UIBlock, *PaneView) {
	wl := a.Host.EnsureLayout()
	blk := wl.Blocks[flowPageBlock]
	if blk == nil {
		blk = &kit.UIBlock{ID: flowPageBlock, Kind: kit.BlockKindAgentChat, ServerID: gateway.LocalServerID}
		wl.Blocks[flowPageBlock] = blk
	}
	pv := a.State.EnsurePaneView(flowPageBlock)
	pv.ApartDraft, pv.Flow.On, pv.Flow.Page = true, true, true
	return blk, pv
}

// FlowPageProject is the project the message box of the Workflow page starts a
// run in, and SetFlowPageProject turns it to another one.
func (a *Controller) FlowPageProject() (agentproto.Project, bool) {
	blk, _ := a.flowPageBox()
	return a.AgentPaneProject(blk)
}

func (a *Controller) SetFlowPageProject(projectID string) {
	if _, ok := a.AgentFindProject(projectID); ok {
		_, pv := a.flowPageBox()
		pv.TargetProjectID = projectID
	}
}

// FocusFlowPage puts the caret into the message box of the Workflow page.
func (a *Controller) FocusFlowPage() {
	_, pv := a.flowPageBox()
	pv.CompFocus.ComposerFocused = true // also where the page shows the box only next
	a.Host.InvalidateAllWindows()
}

// RenderFlowPageBox draws the message box of the Workflow page.
func (a *Controller) RenderFlowPageBox(c *ui.Context, o FlowPageBox) {
	blk, pv := a.flowPageBox()
	pv.Flow.Pick = o.Pick
	proj, ok := a.AgentPaneProject(blk)
	if !ok {
		return
	}
	tones, sid := a.Host.AgentChatTones(o.Theme, o.Palette), a.paneChatServerID(blk)
	pv.DevicePlacement.SelectHost(sid)
	a.ensurePaneComposerDraftRestored(blk, pv, "")
	a.syncDraftComposerSelection(blk, pv, proj.ID)
	effort := pv.PickerUI.EffortOverride
	if effort == "" {
		effort = a.Host.DefaultEffortForEngineModel(a.paneExecutionServerID(blk, pv), a.effectivePaneEngine(blk, pv), pv.PickerUI.ModelOverride)
	}
	// The page that shows a run and comes back leaves the caret where it is by
	// then.
	ui.Column(c.Key("flow-page-box")).FillWidth().OnUnmount(func() { pv.CompFocus.ComposerFocused = false }).Children(func() {
		a.renderAgentConnectionNotice(c, o.Palette, o.Tx, sid, nil, false)
		kit.RenderDevicePlacementNoMatch(c, "new-session-placement-"+blk.ID, o.Palette, o.Tx, &pv.DevicePlacement)
		a.renderSendFailure(c, o.Palette, o.Tx, blk, pv, nil)
		a.RenderAgentUnifiedComposer(c, AgentUnifiedComposerArgs{
			T: o.Theme, P: o.Palette, Tones: tones, Tx: o.Tx, Blk: blk, Pv: pv, Proj: proj, HasProj: true,
			EffModel: pv.PickerUI.ModelOverride, ShownEffort: effort, effSandbox: kit.FirstNonEmptyString(pv.PickerUI.SandboxOverride, agentproto.RuntimeModeFullAccess),
			IsDraft: true, columnWidth: o.Width, OnSubmit: func(raw string) {
				if strings.TrimSpace(raw) != "" || agentHasSendableContent(pv) {
					a.AgentSubmitOrSteer(blk.ID, AgentPrepareSubmitText(pv, raw))
				}
			},
		})
	})
}
