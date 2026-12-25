package chat

import (
	"slices"
	"strconv"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
)

// A turn too large for one page arrives as its prompt and newest steps. The
// rest load the way older history does, newest first and a page at a time, as
// the person scrolls up through the open turn. Of the newest turn, the page
// right before what the chat opened with follows by itself.

func (sv *SessionView) setEarlierSteps(turnID, before string) {
	if before == "" {
		delete(sv.OlderPull.EarlierSteps, turnID)
		return
	}
	state := sv.OlderPull.EarlierSteps[turnID]
	if state == nil {
		if sv.OlderPull.EarlierSteps == nil {
			sv.OlderPull.EarlierSteps = make(map[string]*agentchat.EarlierStepsState)
		}
		state = &agentchat.EarlierStepsState{}
		sv.OlderPull.EarlierSteps[turnID] = state
	}
	state.Before, state.Failed = before, false
}

func (a *Controller) agentLoadEarlierSteps(sessionID, turnID string) {
	a.agentLoadOlder(sessionID, turnID, false)
}

// keepEarlierSteps puts the steps already loaded back above the ones a
// refresh carried for a turn too large for one page.
func (ms *agentHydrateMergeState) keepEarlierSteps(res agentproto.HydrateResult) {
	for _, t := range res.Turns {
		before := t.EarlierStepsBefore
		kept := false
		if before != "" && !ms.Force {
			if held, found := ms.heldBefore(t, before); found && len(held) > 0 {
				at := slices.IndexFunc(ms.items, func(it *AgentRenderItem) bool {
					return it != nil && it.TurnID == t.TurnID && it.ID == before
				})
				if at >= 0 {
					ms.items = slices.Insert(ms.items, at, held...)
					for _, it := range held {
						ms.byID[it.ID] = it
						ms.byTurnAndID[agentchat.TurnItemMapKey(it.TurnID, it.ID)] = it
					}
					// What is still missing is what was missing before.
					before, kept = "", true
					if state := ms.Sv.OlderPull.EarlierSteps[t.TurnID]; state != nil {
						before = state.Before
					}
				}
			}
		}
		if !kept {
			ms.Sv.setEarlierSteps(t.TurnID, "")
		}
		ms.Sv.setEarlierSteps(t.TurnID, before)
	}
}

// heldBefore lists the steps of t the view holds above the one named before
// that t does not carry, and whether it holds that step. Steps held from
// before one of them finished are not kept.
func (ms *agentHydrateMergeState) heldBefore(t agentproto.HydrateTurn, before string) ([]*AgentRenderItem, bool) {
	carried := make(map[string]bool, len(t.Items))
	for _, it := range t.Items {
		carried[it.ID] = true
	}
	var held []*AgentRenderItem
	for _, it := range ms.prevItems {
		if it == nil || it.Optimistic || it.TurnID != t.TurnID {
			continue
		}
		if it.ID == before {
			return held, true
		}
		if it.ID != "" && !carried[it.ID] {
			if !it.Completed || it.Status == "running" {
				return nil, false
			}
			held = append(held, it)
		}
	}
	return nil, false
}

// applyAgentEarlierSteps inserts a page of a turn's earlier steps above the
// ones shown.
func (a *Controller) applyAgentEarlierSteps(sessionID string, res agentproto.OlderTurnsResult) {
	sv := a.State.EnsureSessionView(sessionID)
	sv.OlderPull.OlderBusy = false
	sv.OlderPull.OlderError = false
	sv.OlderPull.PendingOlder = nil
	sv.OlderPull.StepsTurnID = ""
	sv.ContentSeq++
	defer a.Host.InvalidateAllWindows()
	if len(res.Turns) != 1 {
		return
	}
	t := res.Turns[0]
	state := sv.OlderPull.EarlierSteps[t.TurnID]
	if state == nil || state.Before != res.BeforeItemID {
		return // the view has moved on since it asked
	}
	at := slices.IndexFunc(sv.Items, func(it *AgentRenderItem) bool {
		return it != nil && it.TurnID == t.TurnID && it.ID == res.BeforeItemID
	})
	if at < 0 {
		return
	}
	sess, sessFound := a.AgentFindSession(sessionID)
	added := sv.renderUnheldItems([]agentproto.HydrateTurn{t}, sess)
	open := sv.Disclosures.WorkedFor[t.TurnID]
	sv.Items = slices.Insert(sv.Items, at, added...)
	sv.RebuildItemIndexes()
	if open {
		sv.keepTurnOpen(t.TurnID)
	}
	state.Ahead = true
	sv.setEarlierSteps(t.TurnID, t.EarlierStepsBefore)
	if t.EarlierStepsBefore == "" && t.ItemCount == 0 {
		// The view holds the whole turn, so it counts its steps itself.
		delete(sv.TurnServerItemCount, t.TurnID)
	}
	if !sessFound || agentchat.SessionUsesModelStepBackgroundPromotion(sess) {
		agentchat.RecomputeBackgroundRunningTools(sv.core())
	} else {
		agentchat.SyncExplicitBackgroundCommands(sv.core(), sess.BackgroundTaskItemIDs)
	}
	if sessFound {
		agentchat.FinalizeStaleTurnItemsForSession(sv.core(), sess)
	}
	a.agentScheduleAutoItemPulls(sessionID, sv)
	a.markAgentPanesPrependAnchor(sessionID)
}

// keepTurnOpen opens every stretch of steps of an open turn. They are
// numbered from the top of the turn, so steps loaded above one must not
// close it.
func (sv *SessionView) keepTurnOpen(turnID string) {
	stretches := 1
	for _, it := range sv.Items {
		if it != nil && it.TurnID == turnID && (it.Kind == "user" || it.Kind == "assistant") {
			stretches++
		}
	}
	for n := 1; n < stretches; n++ {
		sv.Disclosures.WorkedFor[turnID+"-"+strconv.Itoa(n)] = true
	}
}

// renderTraceEarlierSteps heads the first stretch of a turn's steps, which is
// where its earlier ones belong.
func (a *Controller) renderTraceEarlierSteps(c *ui.Context, tc AgentTimelineTraceCtx, sessionID string, seg AgentTurnSegment) {
	if tc.TraceKey == seg.TurnID {
		a.renderAgentEarlierSteps(c, tc, sessionID, seg.TurnID)
	}
}

// renderAgentEarlierSteps is the row above an open turn's steps while earlier
// ones are not loaded. Like earlier history, they load when the person scrolls
// up to it.
func (a *Controller) renderAgentEarlierSteps(c *ui.Context, tc AgentTimelineTraceCtx, sessionID, turnID string) {
	sv, pv := tc.Sv, tc.Pv
	state := sv.OlderPull.EarlierSteps[turnID]
	if state == nil {
		return
	}
	loading := sv.OlderPull.StepsTurnID == turnID && (sv.OlderPull.OlderBusy || sv.OlderPull.PendingOlder != nil)
	label := tc.Tx.AgentStepsLoadEarlier()
	if loading {
		label = tc.Tx.AgentStepsLoadingEarlier()
	}
	key := "earlier-steps-" + turnID
	ui.Row(c.Key(key)).FillWidth().MinWidth(0).Children(func() {
		btn := ui.ButtonBase(c.Key(key+"-btn")).MinHeight(24).Padding(2, 8).Margin(0, 0, 0, -8).Radius(7).
			AlignItems(ui.Center).Label(label)
		color := tc.Tones.Tertiary
		if btn.Hovered() && !loading {
			btn.Background(tc.P.Hover)
			color = tc.P.Text
		}
		btn.Children(func() {
			ui.Text(c, label).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(color).SingleLine()
		})
		btn.OnClick(func() {
			if !loading {
				state.Failed = false
				a.agentLoadEarlierSteps(sessionID, turnID)
			}
		})
		if pv == nil {
			return
		}
		btn.Draw(func(_ *ui.Painter, r ui.Rect) {
			scrolledUp := state.Drawn && pv.Scroll.Y < state.ScrollY-0.5
			state.Drawn, state.ScrollY = true, pv.Scroll.Y
			view := pv.MdLayout.ChatViewportBounds
			inView := view.H > 0 && r.Y+r.H >= view.Y && r.Y <= view.Y+view.H
			if scrolledUp && inView && !pv.Creating.PinnedBottom && !pv.ScrollAnchor.DisclosureAnimating && !state.Failed {
				a.agentLoadEarlierSteps(sessionID, turnID)
			}
		})
	})
}
