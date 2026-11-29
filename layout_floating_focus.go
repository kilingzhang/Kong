package main

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"kong/locales"
	"path/filepath"
	"slices"
	"strings"
)

func (wl *workspaceLayout) focusBlockInDirection(dir string) string {
	win := wl.activeWindow()
	if win == nil {
		return ""
	}
	cur := wl.Blocks[win.FocusedBlockID]
	var visibleIDs []string
	for _, layer := range win.Layers {
		if layer.Minimized {
			continue
		}
		collectLeafBlockIDs(layer.Layout, &visibleIDs)
	}
	if len(visibleIDs) <= 1 {
		return ""
	}
	if cur == nil || cur.lastBounds.W <= 0 || cur.lastBounds.H <= 0 {
		idx := slices.Index(visibleIDs, win.FocusedBlockID)
		step := 1
		if dir == "left" || dir == "up" {
			step = -1
		}
		next := visibleIDs[(idx+step+len(visibleIDs))%len(visibleIDs)]
		win.FocusedBlockID = next
		return next
	}
	cx := cur.lastBounds.X + cur.lastBounds.W/2
	cy := cur.lastBounds.Y + cur.lastBounds.H/2
	bestID := ""
	bestScore := float32(1e9)
	for _, id := range visibleIDs {
		if id == cur.ID {
			continue
		}
		cand := wl.Blocks[id]
		if cand == nil || cand.lastBounds.W <= 0 || cand.lastBounds.H <= 0 {
			continue
		}
		nx := cand.lastBounds.X + cand.lastBounds.W/2
		ny := cand.lastBounds.Y + cand.lastBounds.H/2
		var primary, cross float32
		switch dir {
		case "left":
			if nx >= cx-2 {
				continue
			}
			primary = cx - nx
			cross = absF32(ny - cy)
		case "right":
			if nx <= cx+2 {
				continue
			}
			primary = nx - cx
			cross = absF32(ny - cy)
		case "up":
			if ny >= cy-2 {
				continue
			}
			primary = cy - ny
			cross = absF32(nx - cx)
		case "down":
			if ny <= cy+2 {
				continue
			}
			primary = ny - cy
			cross = absF32(nx - cx)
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

func absF32(v float32) float32 {
	if v < 0 {
		return -v
	}
	return v
}

func (wl *workspaceLayout) closeOtherBlocks(keepID string, alsoKeep ...string) int {
	win := wl.activeWindow()
	if win == nil {
		return 0
	}
	if keepID == "" {
		keepID = win.FocusedBlockID
	}
	var allIDs []string
	for _, l := range win.Layers {
		collectLeafBlockIDs(l.Layout, &allIDs)
	}
	closed := 0
	for _, id := range allIDs {
		if id == keepID || slices.Contains(alsoKeep, id) {
			continue
		}
		if wl.closeBlock(id) {
			closed++
		}
	}
	return closed
}

func (wl *workspaceLayout) balanceActiveWindow() bool {
	win := wl.activeWindow()
	if win == nil {
		return false
	}
	for _, l := range win.Layers {
		balanceSplitTree(l.Layout)
	}
	return true
}

// toggleFloatFocusedPane docks a floating pane back, detaches a tiled pane
// into a floating layer, or, when it is the only tiled pane, floats a copy.
// The second result is the source block when a copy was created.
func (wl *workspaceLayout) toggleFloatFocusedPane() (string, *UIBlock) {
	win := wl.activeWindow()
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
		collectLeafBlockIDs(l.Layout, &ids)
		if !slices.Contains(ids, focusedID) {
			continue
		}
		if l.Kind == layerKindFloating {
			// Dock back into tiled layer if tiled exists.
			next, _ := removeTreeLeaf(l.Layout, focusedID)
			if next == nil {
				win.Layers = slices.Delete(win.Layers, i, i+1)
			} else {
				l.Layout = next
			}
			var tiledIDs []string
			for _, tl := range win.Layers {
				if tl.Kind == layerKindTiled {
					collectLeafBlockIDs(tl.Layout, &tiledIDs)
					break
				}
			}
			if len(tiledIDs) > 0 {
				target := tiledIDs[len(tiledIDs)-1]
				for _, tl := range win.Layers {
					if tl.Kind == layerKindTiled {
						tl.Layout, _ = splitTreeLeaf(tl.Layout, target, focusedID, "horizontal", wl.allocID("split"), wl.allocID("leaf"), wl.allocID("leaf"))
						break
					}
				}
				win.FocusedBlockID = focusedID
				return focusedID, nil
			}
			win.Layers = append([]*WindowLayer{{
				ID:     wl.allocID("layer"),
				Kind:   layerKindTiled,
				Bounds: [4]float32{0, 0, 1, 1},
				Layout: &SplitNode{ID: wl.allocID("leaf"), BlockID: focusedID},
			}}, win.Layers...)
			return focusedID, nil
		}
		// Detach from tiled if at least one tiled pane remains; otherwise create a new floating pane.
		if len(ids) <= 1 {
			return wl.addFloatingLayerFrom(blk.Kind, blk), blk
		}
		next, _ := removeTreeLeaf(l.Layout, focusedID)
		l.Layout = next
		floatCount := 0
		for _, fl := range win.Layers {
			if fl.Kind == layerKindFloating {
				floatCount++
			}
		}
		offset := float32(floatCount%4) * 0.04
		win.Layers = append(win.Layers, &WindowLayer{
			ID:     wl.allocID("float"),
			Kind:   layerKindFloating,
			Bounds: [4]float32{0.30 - offset, kit.GoldenFourth + offset, kit.GoldenInv, kit.GoldenInv},
			Layout: &SplitNode{ID: wl.allocID("leaf"), BlockID: focusedID},
		})
		win.FocusedBlockID = focusedID
		win.ZoomedBlockID = ""
		return focusedID, nil
	}
	return "", nil
}

func (wl *workspaceLayout) minimizeFocusedFloating() bool {
	win := wl.activeWindow()
	if win == nil {
		return false
	}
	for _, l := range win.Layers {
		if l.Kind != layerKindFloating || l.Minimized {
			continue
		}
		var ids []string
		collectLeafBlockIDs(l.Layout, &ids)
		if slices.Contains(ids, win.FocusedBlockID) {
			l.Minimized = true
			for _, other := range win.Layers {
				if !other.Minimized {
					var oids []string
					collectLeafBlockIDs(other.Layout, &oids)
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

func (wl *workspaceLayout) minimizeAllFloating() bool {
	win := wl.activeWindow()
	if win == nil {
		return false
	}
	changed := false
	for _, l := range win.Layers {
		if l.Kind == layerKindFloating && !l.Minimized {
			l.Minimized = true
			changed = true
		}
	}
	if changed {
		for _, l := range win.Layers {
			if !l.Minimized {
				var ids []string
				collectLeafBlockIDs(l.Layout, &ids)
				if len(ids) > 0 {
					win.FocusedBlockID = ids[0]
					break
				}
			}
		}
	}
	return changed
}

func collectLeafBlockIDs(n *SplitNode, out *[]string) {
	if n == nil {
		return
	}
	if n.BlockID != "" {
		*out = append(*out, n.BlockID)
		return
	}
	collectLeafBlockIDs(n.First, out)
	collectLeafBlockIDs(n.Second, out)
}

func splitTreeLeaf(root *SplitNode, targetBlockID, newBlockID, direction, splitID, firstLeafID, secondLeafID string) (*SplitNode, bool) {
	return splitTreeLeafWithPercent(root, splitTreeLeafOpts{targetBlockID: targetBlockID, newBlockID: newBlockID, direction: direction, splitID: splitID, firstLeafID: firstLeafID, secondLeafID: secondLeafID, percent: 50})
}

func splitTreeLeafWithPercent(root *SplitNode, opts splitTreeLeafOpts) (*SplitNode, bool) {
	targetBlockID, newBlockID, direction, splitID, firstLeafID, secondLeafID, percent :=
		opts.targetBlockID, opts.newBlockID, opts.direction, opts.splitID, opts.firstLeafID, opts.secondLeafID, opts.percent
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
	if next, ok := splitTreeLeafWithPercent(root.First, opts); ok {
		root.First = next
		return root, true
	}
	if next, ok := splitTreeLeafWithPercent(root.Second, opts); ok {
		root.Second = next
		return root, true
	}
	return root, false
}

func removeTreeLeaf(root *SplitNode, targetBlockID string) (*SplitNode, bool) {
	if root == nil {
		return nil, false
	}
	if root.BlockID == targetBlockID {
		return nil, true
	}
	if next, removed := removeTreeLeaf(root.First, targetBlockID); removed {
		if next == nil {
			return root.Second, true
		}
		root.First = next
		return root, true
	}
	if next, removed := removeTreeLeaf(root.Second, targetBlockID); removed {
		if next == nil {
			return root.First, true
		}
		root.Second = next
		return root, true
	}
	return root, false
}

func swapTreeLeaves(root *SplitNode, blockA, blockB string) {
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

func cloneSplitTree(n *SplitNode) *SplitNode {
	if n == nil {
		return nil
	}
	return &SplitNode{
		ID:        n.ID,
		Direction: n.Direction,
		Percent:   n.Percent,
		First:     cloneSplitTree(n.First),
		Second:    cloneSplitTree(n.Second),
		BlockID:   n.BlockID,
	}
}

func replaceLeafBlockID(n *SplitNode, oldBlockID, newBlockID string) bool {
	if n == nil || oldBlockID == "" {
		return false
	}
	if n.BlockID == oldBlockID {
		n.BlockID = newBlockID
		return true
	}
	return replaceLeafBlockID(n.First, oldBlockID, newBlockID) ||
		replaceLeafBlockID(n.Second, oldBlockID, newBlockID)
}

func replaceLeafWithSubtree(n *SplitNode, targetBlockID string, sub *SplitNode) (*SplitNode, bool) {
	if n == nil || sub == nil || targetBlockID == "" {
		return n, false
	}
	if n.BlockID == targetBlockID {
		return sub, true
	}
	if next, ok := replaceLeafWithSubtree(n.First, targetBlockID, sub); ok {
		n.First = next
		return n, true
	}
	if next, ok := replaceLeafWithSubtree(n.Second, targetBlockID, sub); ok {
		n.Second = next
		return n, true
	}
	return n, false
}

func collectSplitNodeIDs(n *SplitNode, used map[string]struct{}) {
	if n == nil {
		return
	}
	if n.ID != "" {
		used[n.ID] = struct{}{}
	}
	collectSplitNodeIDs(n.First, used)
	collectSplitNodeIDs(n.Second, used)
}

func (wl *workspaceLayout) ensureUniqueSplitTreeIDs(n *SplitNode, used map[string]struct{}) {
	if n == nil {
		return
	}
	if _, clash := used[n.ID]; n.ID == "" || clash {
		prefix := "split"
		if n.BlockID != "" {
			prefix = "leaf"
		}
		n.ID = wl.allocID(prefix)
	}
	used[n.ID] = struct{}{}
	wl.ensureUniqueSplitTreeIDs(n.First, used)
	wl.ensureUniqueSplitTreeIDs(n.Second, used)
}

func (wl *workspaceLayout) windowContainingBlock(blockID string) *WorkspaceWindow {
	if wl == nil || blockID == "" {
		return nil
	}
	for _, w := range wl.Windows {
		for _, l := range w.Layers {
			var ids []string
			collectLeafBlockIDs(l.Layout, &ids)
			if slices.Contains(ids, blockID) {
				return w
			}
		}
	}
	return nil
}

func (wl *workspaceLayout) focusWorkspaceBlock(win *WorkspaceWindow, blockID string) bool {
	if win == nil || blockID == "" {
		return false
	}
	for _, layer := range win.Layers {
		if !splitNodeContainsBlock(layer.Layout, blockID) {
			continue
		}
		wl.ActiveWindowID = win.ID
		win.FocusedBlockID = blockID
		if layer.Kind == layerKindFloating {
			layer.Minimized = false
			wl.bringLayerToFront(layer.ID)
		} else if win.ZoomedBlockID != blockID {
			win.ZoomedBlockID = ""
		}
		return true
	}
	return false
}

// ============================================================================
// Window / Layer / SplitNode UI Renderer
// ============================================================================

func (a *app) ensureLayout() *workspaceLayout {
	if a.layout == nil {
		a.layout = newWorkspaceLayout()
	}
	return a.layout
}

func (a *app) windowTabMeta(tx locales.Messages, w *WorkspaceWindow) (string, kit.IconRef) {
	if w != nil {
		wl := a.ensureLayout()
		if blk := wl.Blocks[w.FocusedBlockID]; blk != nil {
			if blk.Kind == blockKindTerminal {
				return a.terminalBlockTitle(tx, blk), kit.TerminalIcon
			}
			if blk.SessionID != "" {
				if sess, ok := a.agentFindSession(blk.SessionID); ok {
					if title := strings.TrimSpace(sess.Title); title != "" {
						return title, kit.TerminalIcon
					}
				}
			}
		}
		for _, layer := range w.Layers {
			var ids []string
			collectLeafBlockIDs(layer.Layout, &ids)
			for _, id := range ids {
				if blk := wl.Blocks[id]; blk != nil && blk.Kind == blockKindAgentChat && blk.SessionID != "" {
					if sess, ok := a.agentFindSession(blk.SessionID); ok {
						if title := strings.TrimSpace(sess.Title); title != "" {
							return title, kit.TerminalIcon
						}
					}
				}
			}
		}
		for _, layer := range w.Layers {
			var ids []string
			collectLeafBlockIDs(layer.Layout, &ids)
			for _, id := range ids {
				if blk := wl.Blocks[id]; blk != nil && blk.Kind == blockKindTerminal {
					return a.terminalBlockTitle(tx, blk), kit.TerminalIcon
				}
			}
		}
		if blk := wl.Blocks[w.FocusedBlockID]; blk != nil && blk.Kind == blockKindFilePreview && blk.FilePath != "" {
			return filepath.Base(blk.FilePath), a.blockIcon(blk)
		}
		return tx.LayoutTabPrefix(w.Index), kit.WorkspaceIcon
	}
	return tx.AgentPaneTitle(), kit.WorkspaceIcon
}

// leafAction is the icon-only control in a pane header. the reference app keeps these
// quiet until hover, so the header reads as a title rather than a toolbar.
func leafAction(c *ui.Context, p kit.Palette, tone ui.Color, key string, icon kit.IconRef, label string, action func()) {
	size := float32(24)
	radius := float32(6)
	if kit.UsesTouchControls(c) {
		size = 40
		radius = 8
	}
	b := ui.ButtonBase(c.Key(key)).Size(size, size).Shrink(0).Radius(radius).Center().Label(label).Tooltip(label)
	if b.Pressed() {
		b.Background(p.Pressed)
	} else if kit.TouchHover(c, b) {
		b.Background(p.Hover)
	}
	kit.ApplyTouchPressScale(c, b, 0.92, c.Preferences().ReduceMotion)
	b.Children(func() { icon.ActionView(c, tone) })
	b.OnClick(func() {
		kit.PlayTouchHapticSelection(c)
		if action != nil {
			action()
		}
	})
}

func (a *app) ensureSecondaryInspectorVisible(win *WorkspaceWindow, tiledIDs []string, primaryID string) {
	if a == nil || win == nil || !a.viewport.SlideOverInspector || len(tiledIDs) <= 1 || primaryID == "" {
		return
	}
	if a.compactNavB.compactInspectorLastCount == nil {
		a.compactNavB.compactInspectorLastCount = make(map[string]int)
	}
	if a.compactNavB.compactInspectorLastFocus == nil {
		a.compactNavB.compactInspectorLastFocus = make(map[string]string)
	}
	secCount := len(tiledIDs) - 1
	prevCount := a.compactNavB.compactInspectorLastCount[win.ID]
	prevFocus := a.compactNavB.compactInspectorLastFocus[win.ID]
	focusSwitchedToSec := win.FocusedBlockID != "" && win.FocusedBlockID != primaryID && win.FocusedBlockID != prevFocus
	if secCount > prevCount || focusSwitchedToSec {
		a.setSlideOverInspectorOpen(win, true)
	}
	a.compactNavB.compactInspectorLastCount[win.ID] = secCount
	a.compactNavB.compactInspectorLastFocus[win.ID] = win.FocusedBlockID
}
