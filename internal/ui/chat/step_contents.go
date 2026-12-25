package chat

import (
	"context"
	"encoding/json"
	"slices"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
)

// Steps arrive closed: with what their rows show, and without what shows once
// one is opened. That loads as a step is opened, and for the steps on screen a
// moment before anyone does, so that a far chat opens them as fast as a near
// one.

// stepsAheadMax is how many steps load together before anyone opened them.
const stepsAheadMax = 40

// agentPullItemDetailDeferred loads a step without a change to the view, for
// use while it is being drawn.
func (a *Controller) agentPullItemDetailDeferred(sessionID, turnID, itemID string) {
	a.pullSteps(sessionID, turnID, []string{itemID}, false)
}

// AgentPullItemDetail loads all a step holds that arrived closed.
func (a *Controller) AgentPullItemDetail(sessionID, turnID, itemID string) {
	if a.pullSteps(sessionID, turnID, []string{itemID}, false) {
		a.State.EnsureSessionView(sessionID).ContentSeq++
		a.Host.InvalidateAllWindows()
	}
}

// pullSteps loads all that steps of one turn hold, and reports whether it
// asked for any. ahead marks steps nobody opened yet: a reply that leaves some
// of them out, or fails, changes nothing.
func (a *Controller) pullSteps(sessionID, turnID string, itemIDs []string, ahead bool) bool {
	if sessionID == "" {
		return false
	}
	sv := a.State.EnsureSessionView(sessionID)
	ownerSID, _ := kit.SplitServerEntityID(sessionID)
	if a.agentPullUnsupported(sessionID, sv) || !a.gwMgr.HasControlBackendFor(ownerSID) {
		return false
	}
	var ids []string
	for _, id := range itemIDs {
		step := sv.LookupRenderItem(turnID, id)
		if id == "" || step == nil || !step.DetailMeta.DetailTruncated || step.DetailMeta.DetailLoading {
			continue
		}
		step.DetailMeta.DetailLoading, step.DetailMeta.DetailError = true, false
		step.DetailMeta.AskedAhead = step.DetailMeta.AskedAhead || ahead
		turnID = kit.FirstNonEmptyString(turnID, step.TurnID)
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		return false
	}
	params := map[string]any{"session_id": sessionID, "turn_id": turnID, "item_id": ids[0]}
	if len(ids) > 1 {
		params["item_ids"] = ids
	}
	sv.OlderPull.ActiveItemPulls++
	gen, refreshes := a.gwMgr.ServerGenFor(ownerSID), sv.OlderPull.Refreshes
	started := time.Now()
	run := func() {
		var res agentproto.ItemDetailResult
		_, err := a.gwMgr.CallAgentRPC(context.Background(), ownerSID, "agent.session.item_detail", params, &res)
		if len(res.Items) == 0 && (len(ids) == 1 || res.ItemID == ids[0]) {
			res.Item.ID = ids[0] // one alone, or all that a server gives that takes one at a time
			res.Items = []agentproto.TurnItem{res.Item}
		}
		a.Host.PostHubUIUpdate(func() {
			view := a.State.EnsureSessionView(sessionID)
			defer a.pruneHistoryAfterSessionWork(sessionID)
			defer a.Host.InvalidateAllWindows()
			view.OlderPull.ActiveItemPulls = max(0, view.OlderPull.ActiveItemPulls-1)
			stale := a.gwMgr.ServerGenFor(ownerSID) != gen || view.OlderPull.Refreshes != refreshes
			if !stale {
				a.recordStepPull(sessionID, turnID, ids[0], res, time.Since(started), err)
				if err != nil && kongproto.IsUnsupportedByPeer(err) {
					view.OlderPull.PullUnsupportedGen = gen
				}
			}
			sess, _ := a.AgentFindSession(sessionID)
			for _, id := range ids {
				step := view.LookupRenderItem(turnID, id)
				if step != nil {
					step.DetailMeta.DetailLoading = false
					step.DetailMeta.DetailError = !stale && !ahead && err != nil
				}
				at := slices.IndexFunc(res.Items, func(it agentproto.TurnItem) bool { return it.ID == id })
				if step != nil && !stale && err == nil && at >= 0 {
					applyPulledTurnItemDetail(step, res.Items[at], sess)
				}
				a.wholeStepArrived(view, sessionID, step, ahead, err)
			}
			view.ContentSeq++
			if !stale && err == nil {
				a.agentScheduleAutoItemPulls(sessionID, view)
			}
		})
	}
	if a.Host.RuntimeReady() {
		go run()
	} else {
		run()
	}
	return true
}

// recordStepPull notes a slow or failed load of steps.
func (a *Controller) recordStepPull(sessionID, turnID, itemID string, res agentproto.ItemDetailResult, took time.Duration, err error) {
	if err == nil && took < 500*time.Millisecond {
		return
	}
	size := 0
	if raw, encErr := json.Marshal(res.Items); encErr == nil && err == nil {
		size = len(raw)
	}
	a.recordAgentPullDiag("item_detail", sessionID, turnID, itemID, size, took, err)
}

// withWholeStep calls use with a step and all it holds, once that is loaded.
func (a *Controller) withWholeStep(sessionID string, step *AgentRenderItem, use func(*AgentRenderItem)) {
	if !step.DetailMeta.DetailTruncated {
		use(step)
		return
	}
	sv := a.State.EnsureSessionView(sessionID)
	key := agentchat.TurnItemMapKey(step.TurnID, step.ID)
	if sv.wholeStepWaits == nil {
		sv.wholeStepWaits = make(map[string][]func(*AgentRenderItem))
	}
	sv.wholeStepWaits[key] = append(sv.wholeStepWaits[key], use)
	a.AgentPullItemDetail(sessionID, step.TurnID, step.ID)
	if waits := sv.wholeStepWaits[key]; len(waits) > 0 && !step.DetailMeta.DetailLoading {
		delete(sv.wholeStepWaits, key)
		ownerSID, _ := kit.SplitServerEntityID(sessionID)
		a.Host.QueueToast("info", a.Host.Msg().RemoteHostNotConnected(a.gwMgr.ServerLabel(ownerSID)), "")
	}
}

// wholeStepArrived hands a loaded step to those who wait for it.
func (a *Controller) wholeStepArrived(sv *SessionView, sessionID string, step *AgentRenderItem, ahead bool, err error) {
	if step == nil {
		return
	}
	key := agentchat.TurnItemMapKey(step.TurnID, step.ID)
	waits := sv.wholeStepWaits[key]
	switch {
	case len(waits) == 0:
	case !step.DetailMeta.DetailTruncated:
		delete(sv.wholeStepWaits, key)
		for _, use := range waits {
			use(step)
		}
	case ahead:
		a.AgentPullItemDetail(sessionID, step.TurnID, step.ID)
	default:
		delete(sv.wholeStepWaits, key)
		if err != nil {
			a.Host.QueueErrorToast(err)
		}
	}
}

// loadAheadOnScreen marks the row of steps that load ahead once it is on
// screen.
func loadAheadOnScreen(row ui.Element, pv *PaneView, steps ...*AgentRenderItem) {
	if pv == nil || !slices.ContainsFunc(steps, loadsAhead) {
		return
	}
	row.DrawOver(func(_ *ui.Painter, r ui.Rect) {
		view := pv.MdLayout.ChatViewportBounds
		if view.H > 0 && r.Y+r.H >= view.Y && r.Y <= view.Y+view.H {
			pv.ScrollAnchor.closedSteps = append(pv.ScrollAnchor.closedSteps, steps...)
		}
	})
}

func loadsAhead(step *AgentRenderItem) bool {
	if step == nil || step.ID == "" {
		return false
	}
	meta := &step.DetailMeta
	return meta.DetailTruncated && !meta.DetailLoading && !meta.DetailError && !meta.AskedAhead
}

// loadStepsOnScreen loads the closed steps a frame showed, one reply at a time.
func (a *Controller) loadStepsOnScreen(sessionID string, sv *SessionView, pv *PaneView) {
	steps := pv.ScrollAnchor.closedSteps
	pv.ScrollAnchor.closedSteps = nil
	if sv.OlderPull.ActiveItemPulls > 0 {
		return // the frame after it shows them again
	}
	turnID := ""
	var ids []string
	for _, step := range steps {
		if len(ids) == 0 && loadsAhead(step) {
			turnID = step.TurnID
		}
		if loadsAhead(step) && step.TurnID == turnID && len(ids) < stepsAheadMax {
			ids = append(ids, step.ID)
		}
	}
	a.pullSteps(sessionID, turnID, ids, true)
}

func applyPulledTurnItemDetail(dst *AgentRenderItem, full agentproto.TurnItem, sess agentproto.Session) {
	if dst == nil {
		return
	}
	text := full.Text
	if dst.Kind == "user" {
		text = AgentUserMessageText(text, sess)
	}
	if text != "" || full.Text == "" {
		dst.Text = text
	}
	if full.ThoughtSummary != "" || dst.ThoughtSummary == "" || agentchat.TextLooksTruncated(dst.ThoughtSummary) {
		dst.ThoughtSummary = full.ThoughtSummary
	}
	if full.ThoughtText != "" || dst.ThoughtText == "" || agentchat.TextLooksTruncated(dst.ThoughtText) {
		dst.ThoughtText = full.ThoughtText
	}
	if full.Command != "" {
		dst.Command = agentproto.UnwrapShellCommand(full.Command)
	}
	if full.Cwd != "" {
		dst.Cwd = full.Cwd
	}
	if full.Output != "" || agentchat.TextLooksTruncated(dst.Output) {
		dst.Output = full.Output
	}
	if full.Query != "" {
		dst.Query = full.Query
	}
	if len(full.Actions) > 0 {
		acts := append([]agentproto.CommandActionMeta(nil), full.Actions...)
		for i := range acts {
			if acts[i].Command != "" {
				acts[i].Command = agentproto.UnwrapShellCommand(acts[i].Command)
			}
		}
		dst.Actions = acts
	}
	if len(full.Changes) > 0 {
		dst.Changes = append([]agentproto.FileChangeMeta(nil), full.Changes...)
	}
	if len(full.Attachments) > 0 {
		dst.Attachments = agentchat.CloneStrings(full.Attachments)
	}
	if len(full.Media) > 0 {
		dst.Media = agentchat.CloneMedia(full.Media)
	}
	if len(full.Skills) > 0 {
		dst.Skills = agentchat.CloneSkills(full.Skills)
	}
	if len(full.Mentions) > 0 {
		dst.Mentions = agentchat.CloneMentions(full.Mentions)
	}
	if full.Citations != nil {
		dst.Citations = agentchat.CloneCitations(full.Citations)
	}
	if len(full.Subagents) > 0 {
		dst.Subagents = agentchat.CloneSubagents(full.Subagents)
	}
	if len(full.SystemEvents) > 0 {
		dst.SystemEvents = agentproto.ClonePendingSystemEventSlice(full.SystemEvents)
	}
	dst.DetailMeta.HasDetail = dst.DetailMeta.HasDetail || full.HasDetail
	dst.DetailMeta.DetailTruncated = false
	dst.DetailMeta.DetailError = false
}

func agentIsAutoPullProseKind(kind string) bool {
	switch kind {
	case "user", "assistant", "commentary", "plan":
		return true
	default:
		return false
	}
}

func (a *Controller) agentScheduleAutoItemPulls(sessionID string, sv *SessionView) {
	if sessionID == "" || sv == nil || a.agentPullUnsupported(sessionID, sv) {
		return
	}
	const maxConcurrentAutoPulls = 2
	for i := len(sv.Items) - 1; i >= 0 && sv.OlderPull.ActiveItemPulls < maxConcurrentAutoPulls; i-- {
		it := sv.Items[i]
		if it == nil || it.ID == "" || !it.Completed || it.Status == "running" {
			continue
		}
		if !agentIsAutoPullProseKind(it.Kind) {
			continue
		}
		if !it.DetailMeta.DetailTruncated || it.DetailMeta.DetailLoading || it.DetailMeta.DetailError {
			continue
		}
		a.agentPullItemDetailDeferred(sessionID, it.TurnID, it.ID)
	}
}
