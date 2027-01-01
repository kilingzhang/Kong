package chat

import (
	"slices"
	"strconv"

	"github.com/egoist/mygo/ui"

	s "github.com/egoist/mygo/style"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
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

// earlierSteps is the row above an open turn's steps while earlier ones are not
// loaded. Like earlier history, they load when the person scrolls up to it.
func (cp chatPane) earlierSteps(turnID string) {
	pulls := &cp.Sv.OlderPull
	live.Show(func() bool { return pulls.EarlierSteps[turnID] != nil }, func() {
		loading := live.Of(func() bool { return pulls.StepsTurnID == turnID && (pulls.OlderBusy || pulls.PendingOlder != nil) })
		label := live.Of(func() string {
			if loading() {
				return cp.Tx.AgentStepsLoadingEarlier()
			}
			return cp.Tx.AgentStepsLoadEarlier()
		})
		load := ui.ButtonBase().Label(label).Style(
			s.AlignSelf(s.Start), s.MinHeight(24), s.Padding(2, 8), s.MarginLeft(-8), s.Radius(7), s.TextColor(cp.Tones.Tertiary),
			s.When(func() bool { return !loading() }, s.Hover(s.Background(cp.P.Hover), s.TextColor(cp.P.Text))))
		load.Children(func() {
			ui.Text(label).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightMedium), s.SingleLine(true))
		})
		load.OnClick(func() {
			if state := pulls.EarlierSteps[turnID]; state != nil && !loading() {
				state.Failed = false
				cp.agentLoadEarlierSteps(cp.sid(), turnID)
			}
		})
		cp.Pv.loadStepsUnder(load)
		cp.Pv.scrolledUpTo(load, func() {
			if state := pulls.EarlierSteps[turnID]; state != nil && !state.Failed && !loading() {
				cp.agentLoadEarlierSteps(cp.sid(), turnID)
			}
		})
	})
}

// stepStay is a step that stays where it is: the row of the messages it is in,
// the list in that, and where it is in the list.
type stepStay struct {
	row  string
	list ui.Element
	top  func() (float32, bool)
}

// stepStays is the point the messages hold as earlier steps load: they come in
// above what is read, which stays where it is.
func (m *messageList) stepStays() (i int, y float32, ok bool) {
	if m.drawnSeq == m.Sv.ContentSeq {
		m.stays = stepStay{}
		if len(m.Sv.OlderPull.EarlierSteps) > 0 && !m.keeps() {
			view := m.list.LayoutBounds()
			if list, top := m.Pv.stepRead(view); top != nil {
				if i := m.list.RowAt(max(0, list.LayoutBounds().Y-view.Y)); i >= 0 && i < len(m.rows.List) {
					m.stays = stepStay{m.rows.List[i].Key, list, top}
				}
			}
		}
	}
	at, row := m.stays, m.drawn[m.stays.row]
	i, known := m.at[at.row]
	if !known || !row.Valid() || !at.list.Valid() {
		return 0, 0, false
	}
	y, ok = at.top()
	return i, at.list.LayoutBounds().Y - row.LayoutBounds().Y + y, ok
}
