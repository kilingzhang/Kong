package kit

import (
	"slices"
)

// SplitLeafWeight computes leaf multiplicity along axis for split balancing.
func SplitLeafWeight(n *SplitNode, axis string) int {
	if n == nil {
		return 0
	}
	if n.BlockID != "" {
		return 1
	}
	if n.Direction == axis {
		return SplitLeafWeight(n.First, axis) + SplitLeafWeight(n.Second, axis)
	}
	return max(SplitLeafWeight(n.First, axis), SplitLeafWeight(n.Second, axis))
}

// BalanceSplitTree redistributes split percentages proportionally across root's subtrees.
func BalanceSplitTree(root *SplitNode) {
	if root == nil || root.BlockID != "" {
		return
	}
	BalanceSplitTree(root.First)
	BalanceSplitTree(root.Second)
	w1 := SplitLeafWeight(root.First, root.Direction)
	w2 := SplitLeafWeight(root.Second, root.Direction)
	if w1+w2 > 0 {
		pct := 100 * float32(w1) / float32(w1+w2)
		if pct < 15 {
			pct = 15
		} else if pct > 85 {
			pct = 85
		}
		root.Percent = pct
	} else {
		root.Percent = 50
	}
}

// SplitTreeLeafDirectional splits TargetBlockID on the side specified by opts.NewFirst.
func SplitTreeLeafDirectional(root *SplitNode, opts SplitTreeLeafOpts) (*SplitNode, bool) {
	targetBlockID, newBlockID, direction, newFirst, splitID, firstLeafID, secondLeafID, percent :=
		opts.TargetBlockID, opts.NewBlockID, opts.Direction, opts.NewFirst, opts.SplitID, opts.FirstLeafID, opts.SecondLeafID, opts.Percent
	if root == nil {
		return nil, false
	}
	if root.BlockID != "" {
		if root.BlockID != targetBlockID {
			return root, false
		}
		existingLeaf := &SplitNode{ID: firstLeafID, BlockID: targetBlockID}
		addedLeaf := &SplitNode{ID: secondLeafID, BlockID: newBlockID}
		first, second := existingLeaf, addedLeaf
		if newFirst {
			first, second = addedLeaf, existingLeaf
		}
		return &SplitNode{
			ID:        splitID,
			Direction: direction,
			Percent:   percent,
			First:     first,
			Second:    second,
		}, true
	}
	if next, ok := SplitTreeLeafDirectional(root.First, opts); ok {
		root.First = next
		return root, true
	}
	if next, ok := SplitTreeLeafDirectional(root.Second, opts); ok {
		root.Second = next
		return root, true
	}
	return root, false
}

// SplitBlockSideWithPercent splits targetBlockID on side ("left"|"right"|"up"|"down"|"auto").
func (wl *WorkspaceLayout) SplitBlockSideWithPercent(targetBlockID, side, newKind string, anchorPct float32) string {
	win := wl.ActiveWindow()
	if win == nil {
		return ""
	}
	if targetBlockID == "" {
		targetBlockID = win.FocusedBlockID
	}
	if newKind == "" {
		newKind = BlockKindAgentChat
	}
	dir := "horizontal"
	newFirst := false
	switch side {
	case "left":
		dir = "horizontal"
		newFirst = true
	case "right":
		dir = "horizontal"
	case "up":
		dir = "vertical"
		newFirst = true
	case "down":
		dir = "vertical"
	case "auto":
		if blk := wl.Blocks[targetBlockID]; blk != nil && blk.LastBounds.H > blk.LastBounds.W {
			dir = "vertical"
		}
	}
	if anchorPct < 15 || anchorPct > 85 {
		anchorPct = 50
	}
	firstPct := anchorPct
	if newFirst {
		firstPct = 100 - anchorPct
	}
	newBlk := wl.CreateBlock(newKind)
	if src := wl.Blocks[targetBlockID]; src != nil {
		newBlk.ServerID = ServerIDForBlock(src)
		InheritAuxiliaryBlockOwner(newBlk, src)
	}
	splitID := wl.AllocID("split")
	firstLeafID := wl.AllocID("leaf")
	secondLeafID := wl.AllocID("leaf")
	placed := false
	for _, layer := range win.Layers {
		if next, ok := SplitTreeLeafDirectional(layer.Layout, SplitTreeLeafOpts{TargetBlockID: targetBlockID, NewBlockID: newBlk.ID, Direction: dir, NewFirst: newFirst, SplitID: splitID, FirstLeafID: firstLeafID, SecondLeafID: secondLeafID, Percent: firstPct}); ok {
			layer.Layout = next
			placed = true
			break
		}
	}
	if !placed {
		delete(wl.Blocks, newBlk.ID)
		return ""
	}
	win.FocusedBlockID = newBlk.ID
	win.ZoomedBlockID = ""
	return newBlk.ID
}

// SplitNodeContainsBlock reports whether n contains blockID.
func SplitNodeContainsBlock(n *SplitNode, blockID string) bool {
	if n == nil || blockID == "" {
		return false
	}
	if n.BlockID != "" {
		return n.BlockID == blockID
	}
	return SplitNodeContainsBlock(n.First, blockID) || SplitNodeContainsBlock(n.Second, blockID)
}

// FindSplitParent returns the direct parent split node holding blockID.
func FindSplitParent(n *SplitNode, blockID string) *SplitNode {
	if n == nil || n.BlockID != "" || blockID == "" {
		return nil
	}
	if SplitNodeContainsBlock(n.First, blockID) {
		if n.First.BlockID == blockID {
			return n
		}
		return FindSplitParent(n.First, blockID)
	}
	if SplitNodeContainsBlock(n.Second, blockID) {
		if n.Second.BlockID == blockID {
			return n
		}
		return FindSplitParent(n.Second, blockID)
	}
	return nil
}

// SplitPercentNear reports whether two split percentages match within tolerance.
func SplitPercentNear(a, b float32) bool {
	d := a - b
	return d >= -1.0 && d <= 1.0
}

// ApplyGoldenRatioActive cycles the focused split between 61.8:38.2, 38.2:61.8, and 50:50.
func (wl *WorkspaceLayout) ApplyGoldenRatioActive() bool {
	win := wl.ActiveWindow()
	if win == nil || win.FocusedBlockID == "" {
		return false
	}
	for i := len(win.Layers) - 1; i >= 0; i-- {
		layer := win.Layers[i]
		if layer.Minimized {
			continue
		}
		parent := FindSplitParent(layer.Layout, win.FocusedBlockID)
		if parent == nil {
			continue
		}
		inFirst := SplitNodeContainsBlock(parent.First, win.FocusedBlockID)
		wantMajor := GoldenSplitPct
		if !inFirst {
			wantMajor = 100 - GoldenSplitPct
		}
		wantMinor := 100 - wantMajor
		switch {
		case !SplitPercentNear(parent.Percent, wantMajor) && !SplitPercentNear(parent.Percent, wantMinor):
			parent.Percent = wantMajor
		case SplitPercentNear(parent.Percent, wantMajor):
			parent.Percent = wantMinor
		default:
			parent.Percent = 50
		}
		return true
	}
	return false
}

// FocusBlockInDirection moves focus to the nearest pane in dir ("left"|"right"|"up"|"down").
func (wl *WorkspaceLayout) FocusBlockInDirection(dir string) string {
	win := wl.ActiveWindow()
	if win == nil {
		return ""
	}
	cur := wl.Blocks[win.FocusedBlockID]
	var visibleIDs []string
	for _, layer := range win.Layers {
		if layer.Minimized {
			continue
		}
		CollectLeafBlockIDs(layer.Layout, &visibleIDs)
	}
	if len(visibleIDs) <= 1 {
		return ""
	}
	if cur == nil || cur.LastBounds.W <= 0 || cur.LastBounds.H <= 0 {
		idx := slices.Index(visibleIDs, win.FocusedBlockID)
		step := 1
		if dir == "left" || dir == "up" {
			step = -1
		}
		next := visibleIDs[(idx+step+len(visibleIDs))%len(visibleIDs)]
		win.FocusedBlockID = next
		return next
	}
	cx := cur.LastBounds.X + cur.LastBounds.W/2
	cy := cur.LastBounds.Y + cur.LastBounds.H/2
	bestID := ""
	bestScore := float32(1e9)
	for _, id := range visibleIDs {
		if id == cur.ID {
			continue
		}
		cand := wl.Blocks[id]
		if cand == nil || cand.LastBounds.W <= 0 || cand.LastBounds.H <= 0 {
			continue
		}
		nx := cand.LastBounds.X + cand.LastBounds.W/2
		ny := cand.LastBounds.Y + cand.LastBounds.H/2
		var primary, cross float32
		switch dir {
		case "left":
			if nx >= cx-2 {
				continue
			}
			primary = cx - nx
			cross = AbsF(ny - cy)
		case "right":
			if nx <= cx+2 {
				continue
			}
			primary = nx - cx
			cross = AbsF(ny - cy)
		case "up":
			if ny >= cy-2 {
				continue
			}
			primary = cy - ny
			cross = AbsF(nx - cx)
		case "down":
			if ny <= cy+2 {
				continue
			}
			primary = ny - cy
			cross = AbsF(nx - cx)
		}
		score := primary + cross*2
		if score < bestScore {
			bestScore = score
			bestID = id
		}
	}
	if bestID != "" {
		win.FocusedBlockID = bestID
	}
	return bestID
}

// CloseOtherBlocks closes every pane in the active window except keepID and alsoKeep.
func (wl *WorkspaceLayout) CloseOtherBlocks(keepID string, alsoKeep ...string) int {
	win := wl.ActiveWindow()
	if win == nil {
		return 0
	}
	if keepID == "" {
		keepID = win.FocusedBlockID
	}
	var allIDs []string
	for _, l := range win.Layers {
		CollectLeafBlockIDs(l.Layout, &allIDs)
	}
	closed := 0
	for _, id := range allIDs {
		if id == keepID || slices.Contains(alsoKeep, id) {
			continue
		}
		if wl.CloseBlock(id) {
			closed++
		}
	}
	return closed
}

// BalanceActiveWindow balances all split trees in the active window.
func (wl *WorkspaceLayout) BalanceActiveWindow() bool {
	win := wl.ActiveWindow()
	if win == nil {
		return false
	}
	for _, l := range win.Layers {
		BalanceSplitTree(l.Layout)
	}
	return true
}

// ToggleFloatFocusedPane docks or floats the focused pane, or floats a copy when single.
func (wl *WorkspaceLayout) ToggleFloatFocusedPane() (string, *UIBlock) {
	win := wl.ActiveWindow()
	if win == nil {
		return "", nil
	}
	focusedID := win.FocusedBlockID
	blk := wl.Blocks[focusedID]
	if blk == nil {
		return "", nil
	}
	for i, l := range win.Layers {
		var ids []string
		CollectLeafBlockIDs(l.Layout, &ids)
		if !slices.Contains(ids, focusedID) {
			continue
		}
		if l.Kind == LayerKindFloating {
			next, _ := RemoveTreeLeaf(l.Layout, focusedID)
			if next == nil {
				win.Layers = slices.Delete(win.Layers, i, i+1)
			} else {
				l.Layout = next
			}
			var tiledIDs []string
			for _, tl := range win.Layers {
				if tl.Kind == LayerKindTiled {
					CollectLeafBlockIDs(tl.Layout, &tiledIDs)
					break
				}
			}
			if len(tiledIDs) > 0 {
				target := tiledIDs[len(tiledIDs)-1]
				for _, tl := range win.Layers {
					if tl.Kind == LayerKindTiled {
						tl.Layout, _ = SplitTreeLeaf(tl.Layout, target, focusedID, "horizontal", wl.AllocID("split"), wl.AllocID("leaf"), wl.AllocID("leaf"))
						break
					}
				}
				win.FocusedBlockID = focusedID
				return focusedID, nil
			}
			win.Layers = append([]*WindowLayer{{
				ID:     wl.AllocID("layer"),
				Kind:   LayerKindTiled,
				Bounds: [4]float32{0, 0, 1, 1},
				Layout: &SplitNode{ID: wl.AllocID("leaf"), BlockID: focusedID},
			}}, win.Layers...)
			return focusedID, nil
		}
		if len(ids) <= 1 {
			return wl.AddFloatingLayerFrom(blk.Kind, blk), blk
		}
		next, _ := RemoveTreeLeaf(l.Layout, focusedID)
		l.Layout = next
		floatCount := 0
		for _, fl := range win.Layers {
			if fl.Kind == LayerKindFloating {
				floatCount++
			}
		}
		offset := float32(floatCount%4) * 0.04
		win.Layers = append(win.Layers, &WindowLayer{
			ID:     wl.AllocID("float"),
			Kind:   LayerKindFloating,
			Bounds: [4]float32{0.30 - offset, GoldenFourth + offset, GoldenInv, GoldenInv},
			Layout: &SplitNode{ID: wl.AllocID("leaf"), BlockID: focusedID},
		})
		win.FocusedBlockID = focusedID
		win.ZoomedBlockID = ""
		return focusedID, nil
	}
	return "", nil
}

// MinimizeFocusedFloating minimizes the floating layer holding focus and focuses another visible pane.
func (wl *WorkspaceLayout) MinimizeFocusedFloating() bool {
	win := wl.ActiveWindow()
	if win == nil {
		return false
	}
	for _, l := range win.Layers {
		if l.Kind != LayerKindFloating || l.Minimized {
			continue
		}
		var ids []string
		CollectLeafBlockIDs(l.Layout, &ids)
		if slices.Contains(ids, win.FocusedBlockID) {
			l.Minimized = true
			for _, other := range win.Layers {
				if !other.Minimized {
					var oids []string
					CollectLeafBlockIDs(other.Layout, &oids)
					if len(oids) > 0 {
						win.FocusedBlockID = oids[0]
						break
					}
				}
			}
			return true
		}
	}
	return false
}

// MinimizeAllFloating minimizes every unminimized floating layer in the active window.
func (wl *WorkspaceLayout) MinimizeAllFloating() bool {
	win := wl.ActiveWindow()
	if win == nil {
		return false
	}
	changed := false
	for _, l := range win.Layers {
		if l.Kind == LayerKindFloating && !l.Minimized {
			l.Minimized = true
			changed = true
		}
	}
	if changed {
		for _, l := range win.Layers {
			if !l.Minimized {
				var ids []string
				CollectLeafBlockIDs(l.Layout, &ids)
				if len(ids) > 0 {
					win.FocusedBlockID = ids[0]
					break
				}
			}
		}
	}
	return changed
}

// CollectLeafBlockIDs appends leaf block IDs from n in pre-order traversal.
func CollectLeafBlockIDs(n *SplitNode, out *[]string) {
	if n == nil {
		return
	}
	if n.BlockID != "" {
		*out = append(*out, n.BlockID)
		return
	}
	CollectLeafBlockIDs(n.First, out)
	CollectLeafBlockIDs(n.Second, out)
}

// SplitTreeLeaf splits targetBlockID evenly along direction.
func SplitTreeLeaf(root *SplitNode, targetBlockID, newBlockID, direction, splitID, firstLeafID, secondLeafID string) (*SplitNode, bool) {
	return SplitTreeLeafWithPercent(root, SplitTreeLeafOpts{TargetBlockID: targetBlockID, NewBlockID: newBlockID, Direction: direction, SplitID: splitID, FirstLeafID: firstLeafID, SecondLeafID: secondLeafID, Percent: 50})
}

// SplitTreeLeafWithPercent splits TargetBlockID with opts.Percent.
func SplitTreeLeafWithPercent(root *SplitNode, opts SplitTreeLeafOpts) (*SplitNode, bool) {
	targetBlockID, newBlockID, direction, splitID, firstLeafID, secondLeafID, percent :=
		opts.TargetBlockID, opts.NewBlockID, opts.Direction, opts.SplitID, opts.FirstLeafID, opts.SecondLeafID, opts.Percent
	if root == nil {
		return nil, false
	}
	if root.BlockID == targetBlockID {
		return &SplitNode{
			ID:        splitID,
			Direction: direction,
			Percent:   percent,
			First:     &SplitNode{ID: firstLeafID, BlockID: targetBlockID},
			Second:    &SplitNode{ID: secondLeafID, BlockID: newBlockID},
		}, true
	}
	if next, ok := SplitTreeLeafWithPercent(root.First, opts); ok {
		root.First = next
		return root, true
	}
	if next, ok := SplitTreeLeafWithPercent(root.Second, opts); ok {
		root.Second = next
		return root, true
	}
	return root, false
}

// RemoveTreeLeaf removes targetBlockID from root and collapses single-child internal splits.
func RemoveTreeLeaf(root *SplitNode, targetBlockID string) (*SplitNode, bool) {
	if root == nil {
		return nil, false
	}
	if root.BlockID == targetBlockID {
		return nil, true
	}
	if next, removed := RemoveTreeLeaf(root.First, targetBlockID); removed {
		if next == nil {
			return root.Second, true
		}
		root.First = next
		return root, true
	}
	if next, removed := RemoveTreeLeaf(root.Second, targetBlockID); removed {
		if next == nil {
			return root.First, true
		}
		root.Second = next
		return root, true
	}
	return root, false
}

// SwapTreeLeaves exchanges blockA and blockB inside root.
func SwapTreeLeaves(root *SplitNode, blockA, blockB string) {
	var leafA, leafB *SplitNode
	var walk func(*SplitNode)
	walk = func(n *SplitNode) {
		if n == nil {
			return
		}
		if n.BlockID == blockA {
			leafA = n
		} else if n.BlockID == blockB {
			leafB = n
		}
		walk(n.First)
		walk(n.Second)
	}
	walk(root)
	if leafA != nil && leafB != nil {
		leafA.BlockID, leafB.BlockID = leafB.BlockID, leafA.BlockID
	}
}

// CloneSplitTree returns a deep copy of n.
func CloneSplitTree(n *SplitNode) *SplitNode {
	if n == nil {
		return nil
	}
	return &SplitNode{
		ID:        n.ID,
		Direction: n.Direction,
		Percent:   n.Percent,
		First:     CloneSplitTree(n.First),
		Second:    CloneSplitTree(n.Second),
		BlockID:   n.BlockID,
	}
}

// ReplaceLeafBlockID rewrites oldBlockID to newBlockID in n.
func ReplaceLeafBlockID(n *SplitNode, oldBlockID, newBlockID string) bool {
	if n == nil || oldBlockID == "" {
		return false
	}
	if n.BlockID == oldBlockID {
		n.BlockID = newBlockID
		return true
	}
	return ReplaceLeafBlockID(n.First, oldBlockID, newBlockID) ||
		ReplaceLeafBlockID(n.Second, oldBlockID, newBlockID)
}

// ReplaceLeafWithSubtree substitutes sub for the leaf matching targetBlockID.
func ReplaceLeafWithSubtree(n *SplitNode, targetBlockID string, sub *SplitNode) (*SplitNode, bool) {
	if n == nil || sub == nil || targetBlockID == "" {
		return n, false
	}
	if n.BlockID == targetBlockID {
		return sub, true
	}
	if next, ok := ReplaceLeafWithSubtree(n.First, targetBlockID, sub); ok {
		n.First = next
		return n, true
	}
	if next, ok := ReplaceLeafWithSubtree(n.Second, targetBlockID, sub); ok {
		n.Second = next
		return n, true
	}
	return n, false
}

// CollectSplitNodeIDs collects every non-empty node ID present in n.
func CollectSplitNodeIDs(n *SplitNode, used map[string]struct{}) {
	if n == nil {
		return
	}
	if n.ID != "" {
		used[n.ID] = struct{}{}
	}
	CollectSplitNodeIDs(n.First, used)
	CollectSplitNodeIDs(n.Second, used)
}

// EnsureUniqueSplitTreeIDs reassigns colliding split/leaf node IDs against used.
func (wl *WorkspaceLayout) EnsureUniqueSplitTreeIDs(n *SplitNode, used map[string]struct{}) {
	if n == nil {
		return
	}
	if _, clash := used[n.ID]; n.ID == "" || clash {
		prefix := "split"
		if n.BlockID != "" {
			prefix = "leaf"
		}
		n.ID = wl.AllocID(prefix)
	}
	used[n.ID] = struct{}{}
	wl.EnsureUniqueSplitTreeIDs(n.First, used)
	wl.EnsureUniqueSplitTreeIDs(n.Second, used)
}

// WindowContainingBlock returns the WorkspaceWindow holding blockID, if any.
func (wl *WorkspaceLayout) WindowContainingBlock(blockID string) *WorkspaceWindow {
	if wl == nil || blockID == "" {
		return nil
	}
	for _, w := range wl.Windows {
		for _, l := range w.Layers {
			var ids []string
			CollectLeafBlockIDs(l.Layout, &ids)
			if slices.Contains(ids, blockID) {
				return w
			}
		}
	}
	return nil
}

// FocusWorkspaceBlock activates win and focuses blockID (unminimizing if floating).
func (wl *WorkspaceLayout) FocusWorkspaceBlock(win *WorkspaceWindow, blockID string) bool {
	if win == nil || blockID == "" {
		return false
	}
	for _, layer := range win.Layers {
		if !SplitNodeContainsBlock(layer.Layout, blockID) {
			continue
		}
		wl.ActiveWindowID = win.ID
		win.FocusedBlockID = blockID
		if layer.Kind == LayerKindFloating {
			layer.Minimized = false
			wl.BringLayerToFront(layer.ID)
		} else if win.ZoomedBlockID != blockID {
			win.ZoomedBlockID = ""
		}
		return true
	}
	return false
}

// IsDraftSideChatBlock reports whether blk is an unsent companion side-chat draft.
func IsDraftSideChatBlock(blk *UIBlock) bool {
	return blk != nil && blk.Kind == BlockKindAgentChat && blk.Companion && blk.SessionID == "" && blk.OwnerSessionID != ""
}

// SessionPaneOwnerKey names the parked layout slot for a live session or draft block.
func SessionPaneOwnerKey(sessionID, chatBlockID, draftProjectID string) string {
	if sessionID != "" {
		return "sess:" + sessionID
	}
	return "draft:" + chatBlockID + ":" + draftProjectID
}

// LeafBlockIDsInWindow returns every leaf block ID across all layers in win.
func LeafBlockIDsInWindow(win *WorkspaceWindow) []string {
	if win == nil {
		return nil
	}
	var out []string
	for _, l := range win.Layers {
		CollectLeafBlockIDs(l.Layout, &out)
	}
	return out
}
