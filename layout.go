package main

import (
	"fmt"
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"slices"
)

const (
	blockKindAgentChat     = "agent-chat"
	blockKindFilePreview   = "file-preview"
	blockKindTerminal      = "terminal"
	blockKindExplorer      = "explorer"
	blockKindSwarmBoard    = "swarm-board"
	blockKindOrchestrator  = "orchestrator"
	blockKindWireInspector = "wire-inspector"
	blockKindGitChanges    = "git-changes"
	blockKindRightPanel    = "right-panel"

	layerKindTiled    = "tiled"
	layerKindFloating = "floating"
)

// SplitNode represents a binary split tree inside a WindowLayer.
// Internal nodes specify Direction ("horizontal" | "vertical") and Percent (15..85).
// Leaf nodes specify BlockID.
type SplitNode struct {
	ID        string
	Direction string // "horizontal", "vertical", or "" for leaf
	Percent   float32
	First     *SplitNode
	Second    *SplitNode
	BlockID   string
}

// WindowLayer represents either the base tiled layer or an elevated floating layer.
type WindowLayer struct {
	ID        string
	Kind      string     // "tiled" or "floating"
	Bounds    [4]float32 // normalized [x, y, w, h] in 0..1 for floating layers
	Minimized bool
	Layout    *SplitNode

	floatHandle ui.Handle
	lastBounds  ui.Rect
}

// WorkspaceWindow is one tab/window surface owning tiled + floating layers.
type WorkspaceWindow struct {
	ID             string
	Index          int
	Kind           string // primary demo block kind for tab title/icon
	FocusedBlockID string
	ZoomedBlockID  string
	Layers         []*WindowLayer

	canvasHandle ui.Handle
}

// UIBlock is a leaf panel hosted inside a SplitNode leaf.
type UIBlock struct {
	ID                       string
	Kind                     string
	ServerID                 string `json:"server_id,omitempty"`
	SessionID                string
	SideChatTabs             []string `json:"side_chat_tabs,omitempty"`
	Companion                bool     `json:"companion,omitempty"`
	OwnerSessionID           string   `json:"owner_session_id,omitempty"`
	OwnerChatBlockID         string   `json:"owner_chat_block_id,omitempty"`
	AgentSessionID           string
	DraftChatBlockID         string
	FilePath                 string
	TurnDiffSessionID        string
	TerminalID               string
	TerminalCwd              string
	ProjectID                string
	ExplorerRoot             string          `json:"explorer_root,omitempty"`
	ExplorerExpanded         map[string]bool `json:"explorer_expanded,omitempty"`
	ExplorerShowHidden       bool            `json:"explorer_show_hidden,omitempty"`
	ExplorerSelectedPath     string          `json:"explorer_selected_path,omitempty"`
	GitChangesBaseRef        string          `json:"git_changes_base_ref,omitempty"`
	GitChangesFileListHeight float32         `json:"git_changes_file_list_height,omitempty"`
	TerminalCommand          []string        `json:"-"`

	leafHandle      ui.Handle
	lastBounds      ui.Rect
	lastFocusWithin bool
}

type workspaceLayout struct {
	Windows        []*WorkspaceWindow
	ActiveWindowID string
	Blocks         map[string]*UIBlock
	nextID         int
	onCloseBlock   func(blockID string)
	onDeleteBlock  func(blockID string)
}

func newWorkspaceLayout() *workspaceLayout {
	wl := &workspaceLayout{
		Blocks: make(map[string]*UIBlock),
	}
	w1 := wl.addWindow(blockKindAgentChat)
	wl.ActiveWindowID = w1.ID
	return wl
}

func (wl *workspaceLayout) allocID(prefix string) string {
	wl.nextID++
	return fmt.Sprintf("%s-%d", prefix, wl.nextID)
}

func (wl *workspaceLayout) createBlock(kind string) *UIBlock {
	if kind == "" {
		kind = blockKindAgentChat
	}
	id := wl.allocID("block")
	blk := &UIBlock{
		ID:       id,
		Kind:     kind,
		ServerID: localServerID,
	}
	wl.Blocks[id] = blk
	return blk
}

func (wl *workspaceLayout) activeWindow() *WorkspaceWindow {
	for _, w := range wl.Windows {
		if w.ID == wl.ActiveWindowID {
			return w
		}
	}
	if len(wl.Windows) > 0 {
		wl.ActiveWindowID = wl.Windows[0].ID
		return wl.Windows[0]
	}
	return nil
}

func (wl *workspaceLayout) addWindow(initialKind string) *WorkspaceWindow {
	if initialKind == "" {
		initialKind = blockKindAgentChat
	}
	blk := wl.createBlock(initialKind)
	winIdx := 1
	for _, existing := range wl.Windows {
		if existing.Index >= winIdx {
			winIdx = existing.Index + 1
		}
	}
	win := &WorkspaceWindow{
		ID:             wl.allocID("win"),
		Index:          winIdx,
		Kind:           initialKind,
		FocusedBlockID: blk.ID,
		Layers: []*WindowLayer{{
			ID:     wl.allocID("layer"),
			Kind:   layerKindTiled,
			Bounds: [4]float32{0, 0, 1, 1},
			Layout: &SplitNode{
				ID:      wl.allocID("leaf"),
				BlockID: blk.ID,
			},
		}},
	}
	wl.Windows = append(wl.Windows, win)
	wl.ActiveWindowID = win.ID
	return win
}

func (wl *workspaceLayout) closeWindow(winID string) {
	if len(wl.Windows) <= 1 {
		return
	}
	idx := -1
	for i, w := range wl.Windows {
		if w.ID == winID {
			idx = i
			break
		}
	}
	if idx < 0 {
		return
	}
	var bids []string
	for _, l := range wl.Windows[idx].Layers {
		collectLeafBlockIDs(l.Layout, &bids)
	}
	if wl.onCloseBlock != nil {
		for _, bid := range bids {
			wl.onCloseBlock(bid)
		}
		bids = nil
		for _, l := range wl.Windows[idx].Layers {
			collectLeafBlockIDs(l.Layout, &bids)
		}
	}
	for _, bid := range bids {
		if wl.onDeleteBlock != nil {
			wl.onDeleteBlock(bid)
		}
		delete(wl.Blocks, bid)
	}
	wl.Windows = slices.Delete(wl.Windows, idx, idx+1)
	if wl.ActiveWindowID == winID {
		wl.ActiveWindowID = wl.Windows[min(idx, len(wl.Windows)-1)].ID
	}
}

func (wl *workspaceLayout) splitBlock(targetBlockID, direction, newKind string) string {
	return wl.splitBlockWithPercent(targetBlockID, direction, newKind, 50)
}

func (wl *workspaceLayout) splitBlockWithPercent(targetBlockID, direction, newKind string, percent float32) string {
	win := wl.activeWindow()
	if win == nil {
		return ""
	}
	if targetBlockID == "" {
		targetBlockID = win.FocusedBlockID
	}
	if direction == "" {
		direction = "horizontal"
	}
	if newKind == "" {
		newKind = blockKindAgentChat
	}
	if percent < 15 {
		percent = 15
	} else if percent > 85 {
		percent = 85
	}
	newBlk := wl.createBlock(newKind)
	if src := wl.Blocks[targetBlockID]; src != nil {
		newBlk.ServerID = serverIDForBlock(src)
		inheritAuxiliaryBlockOwner(newBlk, src)
	}
	splitID := wl.allocID("split")
	firstLeafID := wl.allocID("leaf")
	secondLeafID := wl.allocID("leaf")

	placed := false
	for _, layer := range win.Layers {
		if next, ok := splitTreeLeafWithPercent(layer.Layout, splitTreeLeafOpts{targetBlockID: targetBlockID, newBlockID: newBlk.ID, direction: direction, splitID: splitID, firstLeafID: firstLeafID, secondLeafID: secondLeafID, percent: percent}); ok {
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

func (wl *workspaceLayout) addFloatingLayer(kind string) string {
	return wl.addFloatingLayerFrom(kind, nil)
}

// addFloatingLayerFrom adds a floating layer whose block inherits the content
// identity of src, so a pane floated from the header shows the same session,
// file, or terminal context instead of an empty pane of the same kind.
func (wl *workspaceLayout) addFloatingLayerFrom(kind string, src *UIBlock) string {
	win := wl.activeWindow()
	if win == nil {
		return ""
	}
	if kind == "" {
		kind = blockKindAgentChat
	}
	blk := wl.createBlock(kind)
	if src != nil {
		copyBlockContentIdentity(blk, src)
	} else if focused := wl.Blocks[win.FocusedBlockID]; focused != nil {
		blk.ServerID = serverIDForBlock(focused)
		inheritAuxiliaryBlockOwner(blk, focused)
	}
	floatCount := 0
	for _, l := range win.Layers {
		if l.Kind == layerKindFloating {
			floatCount++
		}
	}
	offset := float32(floatCount%4) * 0.04
	layer := &WindowLayer{
		ID:     wl.allocID("float"),
		Kind:   layerKindFloating,
		Bounds: [4]float32{0.30 - offset, kit.GoldenFourth + offset, kit.GoldenInv, kit.GoldenInv},
		Layout: &SplitNode{
			ID:      wl.allocID("leaf"),
			BlockID: blk.ID,
		},
	}
	win.Layers = append(win.Layers, layer)
	win.FocusedBlockID = blk.ID
	win.ZoomedBlockID = ""
	return blk.ID
}

// copyBlockContentIdentity carries the fields that determine what a floated
// pane displays. Chat, terminal, and Explorer panes keep their existing
// "new floating pane of the same kind" behavior; only a file preview has no
// meaningful empty state, so it inherits the current file and target.
func copyBlockContentIdentity(dst, src *UIBlock) {
	if dst == nil || src == nil {
		return
	}
	dst.ServerID = serverIDForBlock(src)
	inheritAuxiliaryBlockOwner(dst, src)
	if src.Kind == blockKindFilePreview {
		dst.SessionID = src.SessionID
		dst.ProjectID = src.ProjectID
		dst.FilePath = src.FilePath
		dst.TurnDiffSessionID = src.TurnDiffSessionID
	} else if src.Kind == blockKindGitChanges {
		dst.SessionID = src.SessionID
		dst.ProjectID = src.ProjectID
		dst.GitChangesBaseRef = src.GitChangesBaseRef
		dst.GitChangesFileListHeight = src.GitChangesFileListHeight
	} else if src.Kind == blockKindRightPanel {
		dst.SessionID = src.SessionID
		dst.ProjectID = src.ProjectID
	}
}

// inheritAuxiliaryBlockOwner binds newly split or floated auxiliary panes
// (previews, explorers, terminals, or future pane kinds) to the same owning
// session slot as their source pane. Primary chat panes opt in separately via
// Companion when opened as a child split (side chat or subagent).
func inheritAuxiliaryBlockOwner(dst, src *UIBlock) {
	if dst == nil || src == nil || dst.Kind == blockKindAgentChat {
		return
	}
	if src.Kind == blockKindAgentChat && !src.Companion && len(src.SideChatTabs) == 0 {
		if src.SessionID != "" {
			dst.OwnerSessionID = src.SessionID
		} else {
			dst.OwnerChatBlockID = src.ID
		}
	} else {
		dst.OwnerSessionID = firstNonEmptyString(src.OwnerSessionID, src.AgentSessionID)
		dst.OwnerChatBlockID = firstNonEmptyString(src.OwnerChatBlockID, src.DraftChatBlockID)
	}
	if dst.Kind == blockKindTerminal {
		dst.AgentSessionID = dst.OwnerSessionID
		dst.DraftChatBlockID = dst.OwnerChatBlockID
	}
}

// initFloatedBlockCopy initializes the kind-specific state of a floating copy
// so it shows the same content as the pane it was floated from.
func (a *app) initFloatedBlockCopy(newID string, src *UIBlock) {
	wl := a.ensureLayout()
	nb := wl.Blocks[newID]
	if nb == nil || src == nil {
		return
	}
	switch src.Kind {
	case blockKindTerminal:
		a.initTerminalBlockDefaults(nb, src)
		v := a.ensureTerminalViewStruct(newID)
		v.pendingFocus = true
	case blockKindExplorer:
		a.explorer().InitExplorerSplit(nb.ID, src.ID)
	case blockKindFilePreview:
		a.explorer().InitFilePreviewFloat(nb.ID, src.ID)
	}
}

// floatBlockToNewLayer floats a copy of src that keeps the current pane
// content, including the file preview's loaded path and diff payload.
func (a *app) floatBlockToNewLayer(wl *workspaceLayout, src *UIBlock) string {
	if wl == nil || src == nil {
		return ""
	}
	newID := wl.addFloatingLayerFrom(src.Kind, src)
	if newID == "" {
		return ""
	}
	a.initFloatedBlockCopy(newID, src)
	return newID
}

// closeBlock closes the pane of blockID in the active window, and the
// window with it when it was the window's last pane and another window
// remains. It reports whether something closed: the last pane of the only
// window stays, for the caller that closes the window instead.
func (wl *workspaceLayout) closeBlock(blockID string) bool {
	return wl.closeBlockWithReplacement(blockID, false)
}

// replaceLast allows an orphaned side chat to close in the final workspace.
// Other panes keep the normal last-pane window-close shortcut behavior.
func (wl *workspaceLayout) closeBlockWithReplacement(blockID string, replaceLast bool) bool {
	win := wl.activeWindow()
	if win == nil {
		return false
	}
	found := false
	for _, layer := range win.Layers {
		var ids []string
		collectLeafBlockIDs(layer.Layout, &ids)
		if !slices.Contains(ids, blockID) {
			continue
		}
		found = true
		if layer.Kind == layerKindTiled && len(ids) == 1 && len(win.Layers) == 1 {
			if len(wl.Windows) > 1 {
				wl.closeWindow(win.ID)
				return true
			}
			if !replaceLast {
				return false
			}
		}
		break
	}
	if !found {
		return false
	}
	// Parking must run before removing the parent from its split tree. The
	// callback can remove its side-chat leaves and floating layers as well.
	if wl.onCloseBlock != nil {
		wl.onCloseBlock(blockID)
	}
	for i := len(win.Layers) - 1; i >= 0; i-- {
		layer := win.Layers[i]
		next, removed := removeTreeLeaf(layer.Layout, blockID)
		if !removed {
			continue
		}
		if next == nil {
			if layer.Kind == layerKindTiled {
				base := wl.createBlock(blockKindAgentChat)
				if closing := wl.Blocks[blockID]; closing != nil {
					base.ServerID = serverIDForBlock(closing)
				}
				next = &SplitNode{ID: wl.allocID("leaf"), BlockID: base.ID}
			} else {
				win.Layers = slices.Delete(win.Layers, i, i+1)
			}
		}
		layer.Layout = next
		if wl.onDeleteBlock != nil {
			wl.onDeleteBlock(blockID)
		}
		delete(wl.Blocks, blockID)
		if win.ZoomedBlockID == blockID {
			win.ZoomedBlockID = ""
		}
		if next != nil && next.BlockID != "" && win.ZoomedBlockID == next.BlockID {
			win.ZoomedBlockID = ""
		}
		if win.FocusedBlockID == blockID {
			var rem []string
			if next != nil {
				collectLeafBlockIDs(layer.Layout, &rem)
			}
			if len(rem) == 0 {
				for _, l := range win.Layers {
					if !l.Minimized {
						collectLeafBlockIDs(l.Layout, &rem)
					}
				}
			}
			if len(rem) == 0 {
				for _, l := range win.Layers {
					collectLeafBlockIDs(l.Layout, &rem)
				}
			}
			if len(rem) > 0 {
				win.FocusedBlockID = rem[0]
			}
		}
		return true
	}
	return false
}

func (wl *workspaceLayout) closeFloatingLayer(layerID string) {
	win := wl.activeWindow()
	if win == nil {
		return
	}
	for i := len(win.Layers) - 1; i >= 0; i-- {
		layer := win.Layers[i]
		if layer.Kind != layerKindFloating || layer.ID != layerID {
			continue
		}
		var bids []string
		collectLeafBlockIDs(layer.Layout, &bids)
		if wl.onCloseBlock != nil {
			for _, bid := range bids {
				wl.onCloseBlock(bid)
			}
			bids = nil
			collectLeafBlockIDs(layer.Layout, &bids)
		}
		for j, current := range win.Layers {
			if current == layer {
				win.Layers = slices.Delete(win.Layers, j, j+1)
				break
			}
		}
		for _, bid := range bids {
			if wl.onDeleteBlock != nil {
				wl.onDeleteBlock(bid)
			}
			delete(wl.Blocks, bid)
			if win.ZoomedBlockID == bid {
				win.ZoomedBlockID = ""
			}
		}
		if slices.Contains(bids, win.FocusedBlockID) {
			var rem []string
			for _, l := range win.Layers {
				if !l.Minimized {
					collectLeafBlockIDs(l.Layout, &rem)
				}
			}
			if len(rem) == 0 {
				for _, l := range win.Layers {
					collectLeafBlockIDs(l.Layout, &rem)
				}
			}
			if len(rem) > 0 {
				win.FocusedBlockID = rem[0]
			}
		}
		return
	}
}

func (wl *workspaceLayout) swapWithNext(blockID string) {
	win := wl.activeWindow()
	if win == nil {
		return
	}
	for _, layer := range win.Layers {
		var bids []string
		collectLeafBlockIDs(layer.Layout, &bids)
		idx := slices.Index(bids, blockID)
		if idx >= 0 && len(bids) > 1 {
			other := bids[(idx+1)%len(bids)]
			swapTreeLeaves(layer.Layout, blockID, other)
			return
		}
	}
}

func (wl *workspaceLayout) toggleZoom(blockID string) {
	win := wl.activeWindow()
	if win == nil {
		return
	}
	if win.ZoomedBlockID == blockID {
		win.ZoomedBlockID = ""
	} else {
		win.ZoomedBlockID = blockID
		win.FocusedBlockID = blockID
	}
}

func (wl *workspaceLayout) bringLayerToFront(layerID string) {
	win := wl.activeWindow()
	if win == nil {
		return
	}
	for i, l := range win.Layers {
		if l.ID == layerID && l.Kind == layerKindFloating && i < len(win.Layers)-1 {
			win.Layers = append(slices.Delete(win.Layers, i, i+1), l)
			return
		}
	}
}

func splitLeafWeight(n *SplitNode, axis string) int {
	if n == nil {
		return 0
	}
	if n.BlockID != "" {
		return 1
	}
	if n.Direction == axis {
		return splitLeafWeight(n.First, axis) + splitLeafWeight(n.Second, axis)
	}
	return max(splitLeafWeight(n.First, axis), splitLeafWeight(n.Second, axis))
}

func balanceSplitTree(root *SplitNode) {
	if root == nil || root.BlockID != "" {
		return
	}
	balanceSplitTree(root.First)
	balanceSplitTree(root.Second)
	w1 := splitLeafWeight(root.First, root.Direction)
	w2 := splitLeafWeight(root.Second, root.Direction)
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

func splitTreeLeafDirectional(root *SplitNode, opts splitTreeLeafOpts) (*SplitNode, bool) {
	targetBlockID, newBlockID, direction, newFirst, splitID, firstLeafID, secondLeafID, percent :=
		opts.targetBlockID, opts.newBlockID, opts.direction, opts.newFirst, opts.splitID, opts.firstLeafID, opts.secondLeafID, opts.percent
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
	if next, ok := splitTreeLeafDirectional(root.First, opts); ok {
		root.First = next
		return root, true
	}
	if next, ok := splitTreeLeafDirectional(root.Second, opts); ok {
		root.Second = next
		return root, true
	}
	return root, false
}

func (wl *workspaceLayout) splitBlockSideWithPercent(targetBlockID, side, newKind string, anchorPct float32) string {
	win := wl.activeWindow()
	if win == nil {
		return ""
	}
	if targetBlockID == "" {
		targetBlockID = win.FocusedBlockID
	}
	if newKind == "" {
		newKind = blockKindAgentChat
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
		if blk := wl.Blocks[targetBlockID]; blk != nil && blk.lastBounds.H > blk.lastBounds.W {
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
	newBlk := wl.createBlock(newKind)
	if src := wl.Blocks[targetBlockID]; src != nil {
		newBlk.ServerID = serverIDForBlock(src)
		inheritAuxiliaryBlockOwner(newBlk, src)
	}
	splitID := wl.allocID("split")
	firstLeafID := wl.allocID("leaf")
	secondLeafID := wl.allocID("leaf")
	placed := false
	for _, layer := range win.Layers {
		if next, ok := splitTreeLeafDirectional(layer.Layout, splitTreeLeafOpts{targetBlockID: targetBlockID, newBlockID: newBlk.ID, direction: dir, newFirst: newFirst, splitID: splitID, firstLeafID: firstLeafID, secondLeafID: secondLeafID, percent: firstPct}); ok {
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

func splitNodeContainsBlock(n *SplitNode, blockID string) bool {
	if n == nil || blockID == "" {
		return false
	}
	if n.BlockID != "" {
		return n.BlockID == blockID
	}
	return splitNodeContainsBlock(n.First, blockID) || splitNodeContainsBlock(n.Second, blockID)
}

func findSplitParent(n *SplitNode, blockID string) *SplitNode {
	if n == nil || n.BlockID != "" || blockID == "" {
		return nil
	}
	if splitNodeContainsBlock(n.First, blockID) {
		if n.First.BlockID == blockID {
			return n
		}
		return findSplitParent(n.First, blockID)
	}
	if splitNodeContainsBlock(n.Second, blockID) {
		if n.Second.BlockID == blockID {
			return n
		}
		return findSplitParent(n.Second, blockID)
	}
	return nil
}

func splitPercentNear(a, b float32) bool {
	d := a - b
	return d >= -1.0 && d <= 1.0
}

// applyGoldenRatioActive cycles the focused split container between 61.8:38.2,
// 38.2:61.8, and 50:50 relative to the currently focused pane.
func (wl *workspaceLayout) applyGoldenRatioActive() bool {
	win := wl.activeWindow()
	if win == nil || win.FocusedBlockID == "" {
		return false
	}
	for i := len(win.Layers) - 1; i >= 0; i-- {
		layer := win.Layers[i]
		if layer.Minimized {
			continue
		}
		parent := findSplitParent(layer.Layout, win.FocusedBlockID)
		if parent == nil {
			continue
		}
		inFirst := splitNodeContainsBlock(parent.First, win.FocusedBlockID)
		wantMajor := kit.GoldenSplitPct
		if !inFirst {
			wantMajor = 100 - kit.GoldenSplitPct
		}
		wantMinor := 100 - wantMajor
		switch {
		case !splitPercentNear(parent.Percent, wantMajor) && !splitPercentNear(parent.Percent, wantMinor):
			parent.Percent = wantMajor
		case splitPercentNear(parent.Percent, wantMajor):
			parent.Percent = wantMinor
		default:
			parent.Percent = 50
		}
		return true
	}
	return false
}
