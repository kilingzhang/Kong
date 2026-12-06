package agentchat

// pendingBackgroundCommands indexes only unfinished foreground commands. Once a
// model step promotes a command, later deltas have no work for that command.
// The reverse index lets in-place updates move an item from the unscoped bucket
// to its real turn, even when the caller has already set TurnID.
type pendingBackgroundCommands struct {
	byTurn map[string]map[*RenderItem]struct{}
	turnOf map[*RenderItem]string
}

func isRunningCommand(it *RenderItem) bool {
	return it != nil && it.Kind == "command" && !it.Completed && (it.Status == "" || it.Status == "running")
}

// UpdatePendingBackgroundCommand refreshes the index after an in-place change
// to a render item's kind, turn, completion, status, or Background flag.
func (sv *SessionCore) UpdatePendingBackgroundCommand(it *RenderItem) {
	p := &sv.pendingBackgroundCommands
	pending := isRunningCommand(it) && !it.Background
	if prev, ok := p.turnOf[it]; ok {
		if pending && prev == it.TurnID {
			return
		}
		p.remove(it, prev)
	}
	if !pending {
		return
	}
	if p.byTurn == nil {
		p.byTurn = make(map[string]map[*RenderItem]struct{})
		p.turnOf = make(map[*RenderItem]string)
	}
	bucket := p.byTurn[it.TurnID]
	if bucket == nil {
		bucket = make(map[*RenderItem]struct{})
		p.byTurn[it.TurnID] = bucket
	}
	bucket[it] = struct{}{}
	p.turnOf[it] = it.TurnID
}

func (p *pendingBackgroundCommands) remove(it *RenderItem, turnID string) {
	bucket := p.byTurn[turnID]
	delete(bucket, it)
	if len(bucket) == 0 {
		delete(p.byTurn, turnID)
	}
	delete(p.turnOf, it)
}

func (p *pendingBackgroundCommands) markTurn(turnID string) bool {
	bucket := p.byTurn[turnID]
	if len(bucket) == 0 {
		return false
	}
	for it := range bucket {
		it.Background = true
		delete(p.turnOf, it)
	}
	delete(p.byTurn, turnID)
	return true
}

// MarkBackgroundRunningTools flags still-running commands of turnID as background
// once the model has moved on to a later step. A step with no turn ID matches
// all turns, and a command with no turn ID can be promoted by any step.
func MarkBackgroundRunningTools(sv *SessionCore, turnID string) bool {
	if sv == nil || len(sv.pendingBackgroundCommands.byTurn) == 0 {
		return false
	}
	p := &sv.pendingBackgroundCommands
	if turnID == "" {
		for id := range p.byTurn {
			p.markTurn(id)
		}
		return true
	}
	changed := p.markTurn(turnID)
	return p.markTurn("") || changed
}

// SyncExplicitBackgroundCommands aligns the Background flag on unfinished commands
// with explicit server-reported background command IDs (used for non-PTY engines like Claude).
func SyncExplicitBackgroundCommands(sv *SessionCore, activeItemIDs []string) bool {
	if sv == nil {
		return false
	}
	active := make(map[string]bool, len(activeItemIDs))
	for _, id := range activeItemIDs {
		if id != "" {
			active[id] = true
		}
	}
	changed := false
	for _, it := range sv.Items {
		if !isRunningCommand(it) {
			continue
		}
		want := active[it.ID]
		if it.Background == want {
			continue
		}
		it.Background = want
		sv.UpdatePendingBackgroundCommand(it)
		changed = true
	}
	return changed
}
