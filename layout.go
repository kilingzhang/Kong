package main

import (
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/glass"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentsvc"
	"kong/locales"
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
	ID                   string
	Kind                 string
	ServerID             string `json:"server_id,omitempty"`
	SessionID            string
	SideChatTabs         []string `json:"side_chat_tabs,omitempty"`
	Companion            bool     `json:"companion,omitempty"`
	OwnerSessionID       string   `json:"owner_session_id,omitempty"`
	OwnerChatBlockID     string   `json:"owner_chat_block_id,omitempty"`
	AgentSessionID       string
	DraftChatBlockID     string
	FilePath             string
	TurnDiffSessionID    string
	TerminalID           string
	TerminalCwd          string
	ProjectID            string
	ExplorerRoot         string          `json:"explorer_root,omitempty"`
	ExplorerExpanded     map[string]bool `json:"explorer_expanded,omitempty"`
	ExplorerShowHidden   bool            `json:"explorer_show_hidden,omitempty"`
	ExplorerSelectedPath string          `json:"explorer_selected_path,omitempty"`
	GitChangesBaseRef        string  `json:"git_changes_base_ref,omitempty"`
	GitChangesFileListHeight float32 `json:"git_changes_file_list_height,omitempty"`
	TerminalCommand          []string `json:"-"`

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
		if next, ok := splitTreeLeafWithPercent(layer.Layout, targetBlockID, newBlk.ID, direction, splitID, firstLeafID, secondLeafID, percent); ok {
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
		Bounds: [4]float32{0.30 - offset, goldenFourth + offset, goldenInv, goldenInv},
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
		a.initExplorerSplit(nb, src)
	case blockKindFilePreview:
		a.initFilePreviewFloat(nb, src)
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

func splitTreeLeafDirectional(root *SplitNode, targetBlockID, newBlockID, direction string, newFirst bool, splitID, firstLeafID, secondLeafID string, percent float32) (*SplitNode, bool) {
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
	if next, ok := splitTreeLeafDirectional(root.First, targetBlockID, newBlockID, direction, newFirst, splitID, firstLeafID, secondLeafID, percent); ok {
		root.First = next
		return root, true
	}
	if next, ok := splitTreeLeafDirectional(root.Second, targetBlockID, newBlockID, direction, newFirst, splitID, firstLeafID, secondLeafID, percent); ok {
		root.Second = next
		return root, true
	}
	return root, false
}

func (wl *workspaceLayout) splitBlockSide(targetBlockID, side, newKind string) string {
	return wl.splitBlockSideWithPercent(targetBlockID, side, newKind, 50)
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
		if next, ok := splitTreeLeafDirectional(layer.Layout, targetBlockID, newBlk.ID, dir, newFirst, splitID, firstLeafID, secondLeafID, firstPct); ok {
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
		wantMajor := goldenSplitPct
		if !inFirst {
			wantMajor = 100 - goldenSplitPct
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
			Bounds: [4]float32{0.30 - offset, goldenFourth + offset, goldenInv, goldenInv},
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
	return splitTreeLeafWithPercent(root, targetBlockID, newBlockID, direction, splitID, firstLeafID, secondLeafID, 50)
}

func splitTreeLeafWithPercent(root *SplitNode, targetBlockID, newBlockID, direction, splitID, firstLeafID, secondLeafID string, percent float32) (*SplitNode, bool) {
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
	if next, ok := splitTreeLeafWithPercent(root.First, targetBlockID, newBlockID, direction, splitID, firstLeafID, secondLeafID, percent); ok {
		root.First = next
		return root, true
	}
	if next, ok := splitTreeLeafWithPercent(root.Second, targetBlockID, newBlockID, direction, splitID, firstLeafID, secondLeafID, percent); ok {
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

func (a *app) windowTabMeta(tx locales.Messages, w *WorkspaceWindow) (string, iconRef) {
	if w != nil {
		wl := a.ensureLayout()
		if blk := wl.Blocks[w.FocusedBlockID]; blk != nil {
			if blk.Kind == blockKindTerminal {
				return a.terminalBlockTitle(tx, blk), terminalIcon
			}
			if blk.SessionID != "" {
				if sess, ok := a.agentFindSession(blk.SessionID); ok {
					if title := strings.TrimSpace(sess.Title); title != "" {
						return title, terminalIcon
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
							return title, terminalIcon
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
					return a.terminalBlockTitle(tx, blk), terminalIcon
				}
			}
		}
		if blk := wl.Blocks[w.FocusedBlockID]; blk != nil && blk.Kind == blockKindFilePreview && blk.FilePath != "" {
			return filepath.Base(blk.FilePath), a.blockIcon(blk)
		}
		return tx.LayoutTabPrefix(w.Index), workspaceIcon
	}
	return tx.AgentPaneTitle(), workspaceIcon
}

// leafAction is the icon-only control in a pane header. the reference app keeps these
// quiet until hover, so the header reads as a title rather than a toolbar.
func leafAction(c *ui.Context, p uiPalette, tone ui.Color, key string, icon iconRef, label string, action func()) {
	size := float32(24)
	radius := float32(6)
	if usesTouchControls(c) {
		size = 40
		radius = 8
	}
	b := ui.ButtonBase(c.Key(key)).Size(size, size).Shrink(0).Radius(radius).Center().Label(label).Tooltip(label)
	if b.Pressed() {
		b.Background(p.Pressed)
	} else if touchHover(c, b) {
		b.Background(p.Hover)
	}
	applyTouchPressScale(c, b, 0.92, c.Preferences().ReduceMotion)
	b.Children(func() { icon.actionView(c, tone) })
	b.OnClick(func() {
		playTouchHapticSelection(c)
		if action != nil {
			action()
		}
	})
}

func (a *app) ensureSecondaryInspectorVisible(win *WorkspaceWindow, tiledIDs []string, primaryID string) {
	if a == nil || win == nil || !a.viewport.SlideOverInspector || len(tiledIDs) <= 1 || primaryID == "" {
		return
	}
	if a.compactInspectorLastCount == nil {
		a.compactInspectorLastCount = make(map[string]int)
	}
	if a.compactInspectorLastFocus == nil {
		a.compactInspectorLastFocus = make(map[string]string)
	}
	secCount := len(tiledIDs) - 1
	prevCount := a.compactInspectorLastCount[win.ID]
	prevFocus := a.compactInspectorLastFocus[win.ID]
	focusSwitchedToSec := win.FocusedBlockID != "" && win.FocusedBlockID != primaryID && win.FocusedBlockID != prevFocus
	if secCount > prevCount || focusSwitchedToSec {
		a.setSlideOverInspectorOpen(win, true)
	}
	a.compactInspectorLastCount[win.ID] = secCount
	a.compactInspectorLastFocus[win.ID] = win.FocusedBlockID
}

func (a *app) workspaceLayoutView(c *ui.Context, t *ui.Theme, p uiPalette, m UIMetrics, h, shown float32) {
	tx := a.tx(c)
	wl := a.ensureLayout()
	win := wl.activeWindow()
	if win == nil {
		return
	}

	// Layer Canvas: Tiled Layer (each leaf IS a top-level glass pane) + Floating Layers (overlay)
	canvasEl := ui.Box(c.Key("layer-canvas-" + win.ID)).Bind(&win.canvasHandle).Fill()
	canvasEl.Children(func() {
		var tiled *WindowLayer
		var floats []*WindowLayer
		for _, l := range win.Layers {
			if l.Kind == layerKindTiled {
				tiled = l
			} else {
				floats = append(floats, l)
			}
		}

		if tiled != nil {
			var tiledIDs []string
			collectLeafBlockIDs(tiled.Layout, &tiledIDs)
			tiledW := win.canvasHandle.Bounds(c).W
			if tiledW <= 0 {
				tiledW = a.estimatedCanvasWidth(c)
			}
			singleVisibleID := ""
			primaryID := a.phonePrimaryBlockID(win, tiled)
			if win.ZoomedBlockID != "" && slices.Contains(tiledIDs, win.ZoomedBlockID) {
				singleVisibleID = win.ZoomedBlockID
			} else if a.phoneWorkspace && len(tiledIDs) > 1 {
				if slices.Contains(tiledIDs, win.FocusedBlockID) {
					singleVisibleID = win.FocusedBlockID
				} else {
					singleVisibleID = tiledIDs[0]
				}
			} else if a.viewport.SlideOverInspector && len(tiledIDs) > 1 && primaryID != "" {
				a.ensureSecondaryInspectorVisible(win, tiledIDs, primaryID)
				singleVisibleID = primaryID
			}
			type phoneNavStackState struct {
				lastVisibleID string
				leavingID     string
				dir           int
				animating     bool
				primed        bool
			}
			nav := ui.Local(canvasEl, "phone-nav-stack-"+win.ID, func() phoneNavStackState {
				return phoneNavStackState{}
			})
			if singleVisibleID != "" {
				disableNavAnim := a.agentMotionDisabled(c) || c.Instant()
				paneW := max(1, tiledW)
				if a.phoneWorkspace && len(tiledIDs) > 1 && primaryID != "" {
					if nav.lastVisibleID != "" && nav.lastVisibleID != singleVisibleID {
						if !disableNavAnim && wl.Blocks[nav.lastVisibleID] != nil {
							nav.leavingID = nav.lastVisibleID
							if singleVisibleID == primaryID {
								nav.dir = -1
							} else {
								nav.dir = 1
								if a.useTouchUI(c) && a.viewport.KeyboardOpen {
									a.blurFocusedInputs(c)
								}
							}
							nav.animating = true
							nav.primed = false
							canvasEl.Jump("phone-nav-t-"+win.ID, 0)
						} else {
							if singleVisibleID != primaryID && a.useTouchUI(c) && a.viewport.KeyboardOpen {
								a.blurFocusedInputs(c)
							}
							nav.animating = false
							nav.leavingID = ""
						}
					}
					nav.lastVisibleID = singleVisibleID
				} else {
					nav.lastVisibleID = singleVisibleID
					nav.animating = false
					nav.leavingID = ""
				}

				if nav.animating && (disableNavAnim || wl.Blocks[nav.leavingID] == nil || nav.leavingID == singleVisibleID) {
					nav.animating = false
					nav.leavingID = ""
				}

				canSwipePopPane := a.useTouchUI(c) && a.phoneWorkspace && len(tiledIDs) > 1 && primaryID != "" && singleVisibleID != primaryID
				if blk := wl.Blocks[singleVisibleID]; blk != nil {
					if nav.animating {
						var navT float32
						if !nav.primed {
							nav.primed = true
							navT = canvasEl.Jump("phone-nav-t-"+win.ID, 0)
							c.AnimationFrame()
						} else {
							navT = canvasEl.AnimateTo("phone-nav-t-"+win.ID, 1, a.gestureNavAnim(c))
						}
						if navT >= 0.996 {
							nav.animating = false
							nav.leavingID = ""
						} else {
							leavingBlk := wl.Blocks[nav.leavingID]
							var underBlk, overBlk *UIBlock
							var underX, overX, scrimAlpha, shadowAlpha float32
							var overIgnore bool
							if nav.dir > 0 {
								// Pushing new secondary pane from right over primary.
								underBlk = leavingBlk
								overBlk = blk
								underX = -0.22 * paneW * navT
								overX = (1 - navT) * paneW
								scrimAlpha = 0.16 * navT
								shadowAlpha = 0.22 * (1 - 0.35*navT)
							} else {
								// Popping secondary pane off to right, revealing primary.
								underBlk = blk
								overBlk = leavingBlk
								underX = -0.22 * paneW * (1 - navT)
								overX = navT * paneW
								scrimAlpha = 0.16 * (1 - navT)
								shadowAlpha = 0.22 * (1 - navT)
								overIgnore = true
							}
							ui.Box(c.Key("phone-nav-under-"+underBlk.ID)).Absolute().Top(0).Left(0).Bottom(0).Width(paneW).
								ZIndex(0).Translate(underX, 0).IgnoreInput(nav.dir > 0).Children(func() {
								a.renderLeafBlock(c, t, p, m, wl, win, tiled, underBlk, h, shown, tiledW, true, true, true, len(tiledIDs) <= 1)
							})
							if scrimAlpha > 0.004 {
								ui.Box(c).Absolute().Fill().ZIndex(1).Background(ui.RGBA(0, 0, 0, scrimAlpha)).IgnoreInput(true)
							}
							ui.Box(c.Key("phone-nav-over-"+overBlk.ID)).Absolute().Top(0).Left(0).Bottom(0).Width(paneW).
								ZIndex(2).Translate(overX, 0).Background(p.Canvas).
								Shadow(-10, 0, 26, 0, ui.RGBA(0, 0, 0, shadowAlpha)).
								IgnoreInput(overIgnore).Children(func() {
								a.renderLeafBlock(c, t, p, m, wl, win, tiled, overBlk, h, shown, tiledW, true, true, true, len(tiledIDs) <= 1)
							})
							a.compactPanePopOffset = ui.Point{}
							goto afterTiledSinglePane
						}
					}
					if canSwipePopPane && !a.isMediaScrubberPreview(blk) {
						paneHost := ui.Box(c.Key("compact-pane-pop-" + singleVisibleID)).Fill().ZIndex(2).Background(p.Canvas)
						dragOpts := ui.DraggableOptions{
							Axis:      ui.Horizontal,
							Bounds:    &ui.Rect{W: paneW},
							Rigid:     true,
							Snap:      ui.Nearest(ui.Point{}, ui.Point{X: paneW}),
							Animation: a.gestureNavAnim(c),
						}
						// Panes with wide horizontal content (code, diffs, tabs, terminal) restrict
						// swipe-right-to-pop to a 28pt left-edge start zone on paneHost itself so
						// mid-screen horizontal panning never pops the pane, while taps, vertical
						// scrolling, and long-press text selection on the left margin pass through.
						edgeOnlyPop := blk.Kind != blockKindExplorer
						if edgeOnlyPop {
							edgeTop := max(float32(44), h)
							if blk.Kind == blockKindRightPanel {
								edgeTop = max(float32(88), h+44)
							}
							dragOpts.StartBounds = &ui.Rect{X: 0, Y: edgeTop, W: 28, H: 100000}
						}
						paneHost.Draggable(&a.compactPanePopOffset, dragOpts)
						dragX := paneHost.DragOffset().X
						draggingPop := paneHost.Dragging()
						transitioningPop := paneHost.Transitioning()
						if !draggingPop && a.compactPanePopOffset.X >= paneW*0.5 &&
							(disableNavAnim || !transitioningPop || dragX >= paneW*0.92) {
							a.compactPanePopOffset = ui.Point{}
							nav.lastVisibleID = primaryID
							nav.animating = false
							nav.leavingID = ""
							a.touchHapticLight(c)
							a.popToPrimaryPane()
							c.Invalidate()
							if primaryBlk := wl.Blocks[primaryID]; primaryBlk != nil {
								a.renderLeafBlock(c, t, p, m, wl, win, tiled, primaryBlk, h, shown, tiledW, true, true, true, len(tiledIDs) <= 1)
							}
						} else {
							if dragX > 0.5 {
								frac := max(float32(0), min(float32(1), dragX/paneW))
								paneHost.Shadow(-10, 0, 26, 0, ui.RGBA(0, 0, 0, 0.22*(1-frac)))
								if primaryBlk := wl.Blocks[primaryID]; primaryBlk != nil {
									parallaxX := -0.22 * max(float32(0), paneW-dragX)
									ui.Box(c.Key("compact-pane-underlay-"+primaryID)).Absolute().Top(0).Left(0).Bottom(0).Width(paneW).
										ZIndex(0).Translate(parallaxX, 0).IgnoreInput(true).Children(func() {
										a.renderLeafBlock(c, t, p, m, wl, win, tiled, primaryBlk, h, shown, tiledW, true, true, true, len(tiledIDs) <= 1)
									})
									scrimAlpha := 0.16 * (1 - frac)
									ui.Box(c).Absolute().Fill().ZIndex(1).Background(ui.RGBA(0, 0, 0, scrimAlpha)).IgnoreInput(true)
								}
							}
							paneHost.Children(func() {
								a.renderLeafBlock(c, t, p, m, wl, win, tiled, blk, h, shown, tiledW, true, true, true, len(tiledIDs) <= 1)
							})
						}
					} else {
						a.compactPanePopOffset = ui.Point{}
						topRightEdge := a.prefs.Interface.Layout != 2 || shown <= 0.01
						a.renderLeafBlock(c, t, p, m, wl, win, tiled, blk, h, shown, tiledW, true, topRightEdge, true, len(tiledIDs) <= 1)
					}
				}
			afterTiledSinglePane:
			} else {
				if a.phoneWorkspace && len(tiledIDs) == 1 {
					nav.lastVisibleID = tiledIDs[0]
				} else {
					nav.lastVisibleID = ""
				}
				nav.animating = false
				nav.leavingID = ""
				a.compactPanePopOffset = ui.Point{}
				topRightEdge := a.prefs.Interface.Layout != 2 || shown <= 0.01
				a.renderSplitNode(c, t, p, m, wl, win, tiled, tiled.Layout, h, shown, tiledW, true, topRightEdge, true, len(tiledIDs) <= 1)
			}

			if a.viewport.SlideOverInspector && len(tiledIDs) > 1 && win.ZoomedBlockID == "" && primaryID != "" {
				var secondaryIDs []string
				for _, id := range tiledIDs {
					if id != primaryID {
						secondaryIDs = append(secondaryIDs, id)
					}
				}
				if len(secondaryIDs) > 0 {
					inspOpen := a.isSlideOverInspectorOpen(win)
					if !inspOpen {
						a.compactSlideOverOffset = ui.Point{}
					}
					target := boolToFloat(inspOpen)
					mode := motionMode(a.motion)
					var inspProg float32
					if mode == motionOff || c.Preferences().ReduceMotion {
						inspProg = canvasEl.Jump("slideover-inspector-"+win.ID, target)
					} else {
						inspProg = canvasEl.AnimateTo("slideover-inspector-"+win.ID, target, sidebarAnimation(mode))
					}
					inspProg = max(0, min(inspProg, 1))
					if inspProg > 0.001 || inspOpen {
						secID := secondaryIDs[0]
						if slices.Contains(secondaryIDs, win.FocusedBlockID) {
							secID = win.FocusedBlockID
						}
						if secBlk := wl.Blocks[secID]; secBlk != nil {
							inspW := min(float32(480), max(float32(340), tiledW*0.62))
							inspW = min(inspW, max(float32(280), tiledW-24))
							scrim := ui.ButtonBase(c.Key("slideover-inspector-scrim-" + win.ID)).Absolute().Fill().ZIndex(18).
								Background(ui.RGBA(0, 0, 0, 0.28*inspProg)).AccessHidden(!inspOpen).IgnoreInput(!inspOpen)
							scrim.OnClick(func() {
								a.popToPrimaryPane()
								c.Invalidate()
							})
							if inspOpen {
								c.OnShortcut(0, ui.KeyEscape, func() {
									a.popToPrimaryPane()
									c.Invalidate()
								})
							}
							inspSurf := p.Pane
							if inspSurf.A < 255 {
								inspSurf = p.Canvas.Mix(inspSurf, float32(inspSurf.A)/255)
								inspSurf.A = 255
							}
							inspCol := ui.Column(c.Key("slideover-inspector-"+win.ID)).Absolute().Top(0).Right(0).Bottom(0).
								Width(inspW).ZIndex(19).Translate((1-inspProg)*inspW, 0).
								BorderWidth(0, 0, 0, 1).BorderColor(p.Border).
								Shadow(-10, 0, 28, 0, ui.RGBA(0, 0, 0, 0.24*inspProg)).Clip().IgnoreInput(!inspOpen)
							if inspProg > 0.001 && inspProg < 0.999 {
								inspCol.Cache()
							}
							a.applyMobileOverlayPaneGlass(c, inspCol, inspSurf)
							dismissedBySwipe := false
							if inspOpen && a.useTouchUI(c) {
								inspCol.Draggable(&a.compactSlideOverOffset, ui.DraggableOptions{
									Axis:      ui.Horizontal,
									Bounds:    &ui.Rect{W: inspW},
									Rigid:     true,
									Snap:      ui.Nearest(ui.Point{}, ui.Point{X: inspW}),
									Animation: a.gestureNavAnim(c),
								})
								inspDragX := inspCol.DragOffset().X
								if !inspCol.Dragging() && a.compactSlideOverOffset.X >= inspW*0.5 &&
									(!inspCol.Transitioning() || inspDragX >= inspW*0.92) {
									a.compactSlideOverOffset = ui.Point{}
									a.touchHapticLight(c)
									a.popToPrimaryPane()
									canvasEl.Jump("slideover-inspector-"+win.ID, 0)
									scrim.Background(ui.RGBA(0, 0, 0, 0))
									inspCol.Opacity(0).Shadow(0, 0, 0, 0, ui.RGBA(0, 0, 0, 0))
									c.Invalidate()
									dismissedBySwipe = true
								} else if inspDragX > 0 {
									fade := max(float32(0), 1-inspDragX/max(1, inspW))
									scrim.Background(ui.RGBA(0, 0, 0, 0.28*inspProg*fade))
									inspCol.Shadow(-10, 0, 28, 0, ui.RGBA(0, 0, 0, 0.24*inspProg*fade))
								}
							}
							if !dismissedBySwipe {
								inspCol.Children(func() {
									a.renderLeafBlock(c, t, p, m, wl, win, tiled, secBlk, h, shown, inspW, false, true, true, false)
								})
							}
						}
					}
				}
			}
		}

		var minimized []*WindowLayer
		for z, fl := range floats {
			if fl.Minimized {
				minimized = append(minimized, fl)
				continue
			}
			a.renderFloatingLayer(c, t, p, m, wl, win, fl, 20+z)
		}

		if len(minimized) > 0 {
			ui.Row(c.Key("minimized-float-dock")).Absolute().Right(12).Bottom(12).Gap(6).ZIndex(100).Children(func() {
				for _, fl := range minimized {
					var ids []string
					collectLeafBlockIDs(fl.Layout, &ids)
					title := tx.LayoutLayerFloating()
					if len(ids) > 0 {
						if blk := wl.Blocks[ids[0]]; blk != nil {
							title = a.blockTitle(tx, blk)
						}
					}
					restoreLbl := tx.LayoutRestoreFloat(title)
					restoreH := workspaceControlSize(c, 26)
					restoreBtn := ui.ButtonBase(c.Key("restore-"+fl.ID)).
						Height(restoreH).Padding(0, 11).Radius(restoreH / 2).Center().Shrink(0).
						Label(restoreLbl)
					a.applyPillButtonSurface(restoreBtn, c, p, restoreH/2, false, a.pillMotionDisabled(c), 0.96)
					restoreBtn.Children(func() {
						ui.Text(c, restoreLbl).FontSize(11).FontWeight(500).TextColor(p.Text).SingleLine()
					})
					restoreBtn.OnClick(func() {
						fl.Minimized = false
						wl.bringLayerToFront(fl.ID)
					})
				}
			})
		}
	})
}

func (a *app) renderSplitNode(c *ui.Context, t *ui.Theme, p uiPalette, m UIMetrics, wl *workspaceLayout, win *WorkspaceWindow, layer *WindowLayer, node *SplitNode, h, shown, availW float32, isTopLeft, isTopRight, isTopRow, isOnlyTiled bool) {
	if node == nil {
		return
	}
	if node.BlockID != "" {
		if blk := wl.Blocks[node.BlockID]; blk != nil {
			a.renderLeafBlock(c, t, p, m, wl, win, layer, blk, h, shown, availW, isTopLeft, isTopRight, isTopRow, isOnlyTiled)
		}
		return
	}

	if node.Percent < 15 {
		node.Percent = 15
	} else if node.Percent > 85 {
		node.Percent = 85
	}

	firstW, secondW := availW, availW
	if node.Direction != "vertical" {
		firstW = availW * (node.Percent / 100)
		secondW = availW * ((100 - node.Percent) / 100)
	}

	// Panes meet on the split's own one point line, with no gap and no
	// padding, matching the measured the reference app window. Scope the split divider
	// tone via ui.Themed without altering the root background or child panes.
	splitTheme := *t
	splitTheme.Border = a.splitDividerColor(t.Dark, p)
	ui.Themed(c, &splitTheme).Fill().Background(ui.Color{}).Children(func() {
		firstFn := func() {
			ui.Themed(c, t).Fill().Background(ui.Color{}).Children(func() {
				firstTopRight := isTopRight && node.Direction == "vertical"
				a.renderSplitNode(c, t, p, m, wl, win, layer, node.First, h, shown, firstW, isTopLeft, firstTopRight, isTopRow, false)
			})
		}
		secondFn := func() {
			ui.Themed(c, t).Fill().Background(ui.Color{}).Children(func() {
				secondTopRight := isTopRight && node.Direction != "vertical"
				a.renderSplitNode(c, t, p, m, wl, win, layer, node.Second, h, shown, secondW, false, secondTopRight, isTopRow && node.Direction != "vertical", false)
			})
		}
		resetPct := float32(50)
		if a.prefs.Interface.GoldenSplits {
			resetPct = goldenSplitPct
		}
		if node.Direction == "vertical" {
			ui.SplitVerticalPercent(c.Key(node.ID), &node.Percent, firstFn, secondFn).
				Fill().SplitReset(resetPct)
		} else {
			ui.SplitPercent(c.Key(node.ID), &node.Percent, firstFn, secondFn).
				Fill().SplitReset(resetPct)
		}
	})
}

func (a *app) renderFloatingLayer(c *ui.Context, t *ui.Theme, p uiPalette, m UIMetrics, wl *workspaceLayout, win *WorkspaceWindow, fl *WindowLayer, z int) {
	tx := a.tx(c)
	canvas := win.canvasHandle.Bounds(c)

	box := ui.Column(c.Key("float-box-"+fl.ID)).
		Bind(&fl.floatHandle).
		Absolute().
		ZIndex(z).
		Radius(m.FloatingRadius).
		Border(1, p.Rim).
		Shadow(0, 10, 24, 0, ui.RGBA(0, 0, 0, .22)).
		Clip()
	if a.phoneWorkspace {
		box.Left(4).Top(4).Right(4).Bottom(4)
	} else {
		box.LeftPercent(fl.Bounds[0] * 100).
			TopPercent(fl.Bounds[1] * 100).
			WidthPercent(fl.Bounds[2] * 100).
			HeightPercent(fl.Bounds[3] * 100)
	}
	if b := fl.floatHandle.Bounds(c); b.W > 0 {
		fl.lastBounds = b
	}
	floatW := fl.lastBounds.W
	if floatW <= 0 {
		cw := canvas.W
		if cw <= 0 {
			cw = 900
		}
		floatW = cw * fl.Bounds[2]
	}

	if a.material == 0 && a.prefs.Interface.GlassPanes {
		surf := a.agentSurfaces(t, p)
		box.Material(glass.Glass{Tint: surf.PopoverBg.Alpha(0.84), Clarity: 0.15})
	} else {
		box.Background(p.Pane)
	}

	boxHovered := box.Hovered()
	var floatIDs []string
	collectLeafBlockIDs(fl.Layout, &floatIDs)
	floatActive := c.WindowActive() && slices.Contains(floatIDs, win.FocusedBlockID)

	box.Children(func() {
		dragBarH := float32(30)
		if a.useTouchUI(c) {
			dragBarH = 38
		}
		dragBar := ui.Row(c.Key("float-drag-"+fl.ID)).Height(dragBarH).Shrink(0).Padding(0, 10).Gap(6).
			AlignItems(ui.Center).Background(p.SelectedInactive).Cursor(ui.CursorGrab)
		if dx, dy, held := dragBar.Dragged(); held && !a.phoneWorkspace && canvas.W > 0 && canvas.H > 0 {
			wl.bringLayerToFront(fl.ID)
			fl.Bounds[0] = min(1-fl.Bounds[2], max(0, fl.Bounds[0]+dx/canvas.W))
			fl.Bounds[1] = min(1-fl.Bounds[3], max(0, fl.Bounds[1]+dy/canvas.H))
		}
		dragBar.Children(func() {
			layerFloating.actionView(c, p.Muted)
			ui.Text(c, tx.LayoutLayerFloating()).FontSize(m.CaptionFont).TextColor(p.Muted)
			ui.Box(c).Grow(1)
			if floatActive || boxHovered || a.useTouchUI(c) {
				leafAction(c, p, p.Muted, "min-"+fl.ID, minimizeIcon, tx.LayoutMinimize(), func() {
					fl.Minimized = true
					if slices.Contains(floatIDs, win.FocusedBlockID) {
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
				})
				leafAction(c, p, p.Muted, "close-float-"+fl.ID, closeIcon, tx.LayoutClosePane(), func() {
					wl.closeFloatingLayer(fl.ID)
					a.syncAgentAttachments()
					a.recordWorkspaceNav()
				})
			}
		})
		ui.Box(c).Height(1).Shrink(0).Background(p.Border)
		ui.Box(c.Key("float-body-" + fl.ID)).Grow(1).MinHeight(0).Children(func() {
			if win.ZoomedBlockID != "" && slices.Contains(floatIDs, win.ZoomedBlockID) {
				if blk := wl.Blocks[win.ZoomedBlockID]; blk != nil {
					a.renderLeafBlock(c, t, p, m, wl, win, fl, blk, 0, 1, floatW, false, false, false, len(floatIDs) <= 1)
				}
			} else {
				a.renderSplitNode(c, t, p, m, wl, win, fl, fl.Layout, 0, 1, floatW, false, false, false, len(floatIDs) <= 1)
			}
		})
	})
}

func projectMonogram(name string) string {
	clean := strings.TrimSpace(name)
	if clean == "" {
		return "•"
	}
	parts := strings.FieldsFunc(clean, func(r rune) bool {
		return r == '-' || r == '_' || r == '.' || r == '/' || unicode.IsSpace(r)
	})
	if len(parts) >= 2 {
		r1, _ := utf8.DecodeRuneInString(parts[0])
		r2, _ := utf8.DecodeRuneInString(parts[1])
		if r1 != utf8.RuneError && r2 != utf8.RuneError && r1 < 0x80 && r2 < 0x80 {
			return strings.ToUpper(string(r1) + string(r2))
		}
	}
	runes := []rune(clean)
	if runes[0] >= 0x80 {
		return string(runes[0])
	}
	if len(runes) == 1 {
		return strings.ToUpper(string(runes[0]))
	}
	for _, r := range runes[1:] {
		if (r >= 'A' && r <= 'Z') || unicode.IsDigit(r) {
			return strings.ToUpper(string([]rune{runes[0], r}))
		}
	}
	if runes[1] < 0x80 {
		return strings.ToUpper(string(runes[:2]))
	}
	return strings.ToUpper(string(runes[0]))
}

func (a *app) reconcilePaneProjectPicker(blk *UIBlock) {
	if blk == nil || blk.Kind != blockKindAgentChat {
		return
	}
	pv := a.agent.panes[blk.ID]
	if pv == nil || pv.projectPickerVal == "" {
		return
	}
	picked := pv.projectPickerVal
	pv.projectPickerVal = ""
	if picked == "__add_project__" {
		a.agentOpenProjectPicker(blk.ID)
		return
	}
	if strings.HasPrefix(picked, "__add_remote_project__:") {
		sid := strings.TrimPrefix(picked, "__add_remote_project__:")
		a.openRemoteProjectPicker(sid, blk.ID)
		return
	}
	if picked == virtualCreationProjectID {
		if wl := a.ensureLayout(); wl != nil {
			if win := wl.activeWindow(); win != nil {
				win.FocusedBlockID = blk.ID
			}
		}
		a.openCreationSession(false)
		return
	}
	a.agentSelectProjectForPane(blk.ID, picked)
}

func (a *app) blockTitle(tx locales.Messages, blk *UIBlock) string {
	if blk != nil && blk.Kind == blockKindExplorer {
		return a.explorerRootLabel(blk, a.explorerRoot(blk))
	}
	if blk != nil && blk.Kind == blockKindFilePreview {
		if blk.TurnDiffSessionID != "" {
			return tx.AgentTurnDiffTitle()
		}
		if blk.FilePath != "" {
			return filepath.Base(blk.FilePath)
		}
		return tx.FilePreviewPaneTitle()
	}
	if blk != nil && blk.Kind == blockKindTerminal {
		return a.terminalBlockTitle(tx, blk)
	}
	if blk != nil && blk.Kind == blockKindSwarmBoard {
		return tx.SwarmBoardTitle()
	}
	if blk != nil && blk.Kind == blockKindOrchestrator {
		return tx.SchedOrcPaneTitle()
	}
	if blk != nil && blk.Kind == blockKindWireInspector {
		return tx.WireInspectorPaneTitle()
	}
	if blk != nil && blk.Kind == blockKindGitChanges {
		return tx.GitChangesPaneTitle()
	}
	if blk != nil && blk.Kind == blockKindRightPanel {
		return tx.WorkspaceToggleChangesTooltip()
	}
	if blk != nil && blk.SessionID != "" {
		if sess, ok := a.agentFindSession(blk.SessionID); ok {
			if title := strings.TrimSpace(sess.Title); title != "" {
				return title
			}
			if sess.IsSubagent() {
				return formatAgentSubagentSessionTitle(sess)
			}
			if sess.IsSideChat() {
				if sess.IsRetainedSideChat() {
					return tx.AgentSideChatBranch()
				}
				return tx.AgentSideChatFleeting()
			}
			return tx.AgentUntitledSession()
		}
	}
	return tx.AgentPaneTitle()
}

func (a *app) blockIcon(blk *UIBlock) iconRef {
	if blk != nil && blk.Kind == blockKindExplorer {
		return explorerIcon
	}
	if blk != nil && blk.Kind == blockKindFilePreview {
		if blk.TurnDiffSessionID != "" {
			return agentDiffIcon
		}
		return filePreviewIconForPath(blk.FilePath)
	}
	if blk != nil && blk.Kind == blockKindTerminal {
		return terminalIcon
	}
	if blk != nil && blk.Kind == blockKindSwarmBoard {
		return agentCollabIcon
	}
	if blk != nil && blk.Kind == blockKindOrchestrator {
		return agentPlanRunIcon
	}
	if blk != nil && blk.Kind == blockKindWireInspector {
		return wireInspectorIcon
	}
	if blk != nil && blk.Kind == blockKindGitChanges {
		return agentDiffIcon
	}
	if blk != nil && blk.Kind == blockKindRightPanel {
		return wsChangesPanelIcon
	}
	if blk != nil && blk.SessionID != "" {
		if sess, ok := a.agentFindSession(blk.SessionID); ok {
			if sess.IsSubagent() {
				return agentSubagentProviderIcon(sess.UserSelection.Model, sess.EffectiveEngine())
			}
			if sess.IsSideChat() {
				return agentSideChatIcon
			}
		}
		return terminalIcon
	}
	return workspaceIcon
}

// paneSurfaceStyle returns the surface of a tiled pane. the reference app keeps the active
// pane lifted above the window base and steps an inactive split pane below it.
// In the Glass style both washes remain translucent with tightly matched
// transmission, so desktop and split-view backdrops scale together cleanly.
func (a *app) paneSurfaceStyle(t *ui.Theme, p uiPalette, isSingleInLayer, activePane bool) (bg ui.Color, fadeContent bool) {
	fadeMode := a.prefs.Interface.FadeInactive
	if fadeMode == "" {
		fadeMode = "Surface & Content"
	}
	fadeSurface := !isSingleInLayer && !activePane && (fadeMode == "Surface & Content" || fadeMode == "Surface")
	fadeContent = !isSingleInLayer && !activePane && (fadeMode == "Surface & Content" || fadeMode == "Content")
	_, active, inactive, _ := a.mainSurfaces(t, p)
	if fadeSurface {
		return inactive, fadeContent
	}
	return active, fadeContent
}

func (a *app) renderLeafBlock(c *ui.Context, t *ui.Theme, p uiPalette, m UIMetrics, wl *workspaceLayout, win *WorkspaceWindow, layer *WindowLayer, blk *UIBlock, h, shown, availW float32, isTopLeft, isTopRight, isTopRow, isSingleInLayer bool) {
	tx := a.tx(c)
	isTiled := layer.Kind == layerKindTiled

	leaf := ui.Column(c.Key("leaf-" + blk.ID)).Bind(&blk.leafHandle).Fill()
	a.trackLayoutGuide(a.blockTitle(tx, blk), &blk.leafHandle)
	if b := blk.leafHandle.Bounds(c); b.W > 0 {
		blk.lastBounds = b
	}
	leafW := blk.leafHandle.Bounds(c).W
	if leafW <= 0 {
		leafW = availW
	}
	focusWithin := leaf.FocusWithin()
	if leaf.PressedInside() || (focusWithin && !blk.lastFocusWithin) {
		win.FocusedBlockID = blk.ID
		if layer.Kind == layerKindFloating {
			wl.bringLayerToFront(layer.ID)
		}
	}
	blk.lastFocusWithin = focusWithin
	focused := win.FocusedBlockID == blk.ID
	isActivePane := isSingleInLayer || focused

	bg, fadeContent := a.paneSurfaceStyle(t, p, isSingleInLayer, isActivePane)
	if isTiled {
		// Tiled panes are square and borderless; the window's own rounded
		// clip shapes the outer corners. A transparent surface leaves the
		// shell's native material showing, which is what carries the glass.
		leaf.Label(tx.ContentPaneLabel()).Radius(m.PaneRadius).Clip()
		if bg.A > 0 {
			leaf.Background(bg)
		}
		switch {
		case a.prefs.Interface.HighlightActive && c.WindowActive() && focused:
			leaf.Border(1.5, p.Accent)
		case a.prefs.Interface.HighlightActive:
			leaf.Border(1.5, p.Border)
		}
	} else {
		leaf.Clip()
	}

	hovered := leaf.Hovered()
	noHover := effectiveNoHover(c)
	if a.prefs.Interface.FocusMouse && hovered && c.WindowActive() && isTiled && win.FocusedBlockID != blk.ID {
		win.FocusedBlockID = blk.ID
		focused = true
		isActivePane = true
		bg, fadeContent = a.paneSurfaceStyle(t, p, isSingleInLayer, isActivePane)
		if blk.Kind == blockKindTerminal {
			v := a.ensureTerminalViewStruct(blk.ID)
			v.unreadBell = false
			v.pendingFocus = true
		}
	}
	showHeaderActions := (c.WindowActive() && focused) || hovered || noHover || (a.useTouchUI(c) && isActivePane)

	leaf.Children(func() {
		isCreationPane := false
		isSideChatPane := false
		var companionSess agentsvc.Session
		var creationPV *agentPaneView
		if blk.Kind == blockKindAgentChat {
			proj, _ := a.agentPaneProject(blk)
			isCreationPane = proj.IsCreation()
			if blk.SessionID != "" {
				if sess, ok := a.agentFindSession(blk.SessionID); ok {
					if !isCreationPane {
						isCreationPane = sess.IsCreation()
					}
					if !isCreationPane && sess.IsHiddenChild() {
						isSideChatPane = true
						companionSess = sess
					}
				}
			}
			if isCreationPane {
				creationPV = a.agent.ensurePaneView(blk.ID)
			}
		}
		if !isCreationPane {
			if pv := a.agent.panes[blk.ID]; pv != nil && pv.creationPopoverOpen {
				pv.creationPopoverOpen = false
			}
		}
		if isTiled || !isSingleInLayer || isSideChatPane {
			includesSidebarToggle := blk.ID == a.compactTogglePane
			bar := c.TitleBar()
			controlInset := float32(116)
			if !a.isDesktopPlatform() {
				controlInset = a.touchControlSize(c, 28) + 8
			} else if a.fullScreen {
				controlInset = 40
			} else if bar.Left > 0 {
				controlInset = max(controlInset, max(float32(bar.Left)+8, 84)+36)
			} else if bar.Right > 0 {
				// Windows/Linux caption buttons sit on the top-right; top-left only needs
				// room for the sidebar toggle and back/forward buttons.
				controlInset = 88
			}
			left := float32(14)
			if !isTiled {
				left = 10
			}
			if isTiled && isTopLeft {
				left = 16 + max(float32(0), 1-shown)*controlInset
			}
			if includesSidebarToggle {
				left = 4
				if a.isDesktopPlatform() && bar.Left > 0 {
					left = float32(bar.Left) + 8
				}
			}
			right := float32(7)
			if leafW > 0 && leafW < 180 {
				left = min(left, 8)
				right = 5
			}
			if isTiled && isTopRow && isTopRight && a.isDesktopPlatform() && bar.Right > 0 {
				right = max(right, float32(bar.Right)+8)
			}
			hdrHeight := m.PaneHeaderHeight
			if isTiled && isTopRow && (a.compactWorkspace || a.prefs.Interface.Layout != 0) {
				hdrHeight = max(h, m.PaneHeaderHeight)
			}
			creationW := leafW
			if isTiled && availW > 0 && win.canvasHandle.Bounds(c).W > 0 {
				creationW = availW
			}
			var creationHdr creationHeaderLayout
			if isCreationPane {
				creationHdr = computeCreationHeaderLayout(creationW, showHeaderActions, isSingleInLayer, a.effectiveCreationStatus().PendingReady)
			}
			isRegularAgentChat := blk.Kind == blockKindAgentChat && !isSideChatPane && !isCreationPane
			wsPopoverOpen := false
			if isRegularAgentChat {
				if chatPV := a.agent.panes[blk.ID]; chatPV != nil && chatPV.workspacePopoverOpen {
					wsPopoverOpen = true
				}
				if a.prefs.Interface.ThreadDetailsOpen || a.findOwnedRightPanelBlock(win, blk) != nil {
					wsPopoverOpen = true
				}
			}
			headerVisible := blk.Kind != blockKindRightPanel && (isSideChatPane || isCreationPane || wsPopoverOpen || a.prefs.Interface.HeaderBehavior == "Always show" || (a.prefs.Interface.HeaderBehavior == "Show on hover" && (noHover || hovered || (creationPV != nil && creationPV.creationPopoverOpen))))
			if headerVisible {
				// Over the glass material the reference app draws the pane glyph and its
				// title at the theme's full content color, the same tone as
				// the terminal text below, and quiets only the header
				// actions. The Classic style keeps the older quiet ladder.
				hdrIconColor := p.Muted
				hdrTextColor := p.Text
				headerActionTone := p.Muted
				if a.material == 0 && a.prefs.Interface.GlassPanes {
					hdrIconColor = p.Text
					hdrTextColor = p.Text
					headerActionTone = p.Text.Alpha(chromeFaintAlpha)
				}
				if !isSingleInLayer {
					if isActivePane {
						if a.material != 0 {
							hdrIconColor = p.Accent
						}
					} else if fadeContent {
						hdrTextColor = p.Muted
						hdrIconColor = p.Tertiary
					}
				}
				a.reconcilePaneProjectPicker(blk)
				surf := a.agentSurfaces(t, p)
				hdr := ui.Row(c.Key("leaf-hdr-"+blk.ID)).Height(hdrHeight).Shrink(0).Padding(0, right, 0, left).Gap(6).AlignItems(ui.Center).Clip()
				if isRegularAgentChat {
					a.attachAgentHeaderContextMenu(c, p, hdr, tx, wl, win, layer, blk, isTiled, isSingleInLayer)
				}
				if isTiled && a.isDesktopPlatform() {
					hdr.DragWindow()
				} else if a.phoneWorkspace && a.useTouchUI(c) && isTiled && !isSingleInLayer && layer != nil && layer.Layout != nil {
					var hdrTiledIDs []string
					collectLeafBlockIDs(layer.Layout, &hdrTiledIDs)
					if len(hdrTiledIDs) > 1 {
						hdr.Draggable(&a.compactHeaderSwipeOffset, ui.DraggableOptions{
							Axis:   ui.Horizontal,
							Bounds: &ui.Rect{X: -96, W: 192},
							Snap: func(pt ui.Point) ui.Point {
								curIdx := max(0, slices.Index(hdrTiledIDs, blk.ID))
								if pt.X <= -gestureHeaderSwipeStep {
									nextID := hdrTiledIDs[(curIdx+1)%len(hdrTiledIDs)]
									win.FocusedBlockID = nextID
									if win.ZoomedBlockID != "" && win.ZoomedBlockID != nextID {
										win.ZoomedBlockID = ""
									}
									a.recordWorkspaceNav()
									a.touchHapticSelection(c)
									c.Invalidate()
								} else if pt.X >= gestureHeaderSwipeStep {
									prevID := hdrTiledIDs[(curIdx-1+len(hdrTiledIDs))%len(hdrTiledIDs)]
									win.FocusedBlockID = prevID
									if win.ZoomedBlockID != "" && win.ZoomedBlockID != prevID {
										win.ZoomedBlockID = ""
									}
									a.recordWorkspaceNav()
									a.touchHapticSelection(c)
									c.Invalidate()
								}
								return ui.Point{}
							},
							Animation: a.gestureDragAnim(c),
						})
						hdr.Translate(-hdr.DragOffset().X*0.85, 0)
					}
				}
				if fadeContent {
					hdr.Opacity(0.75)
				}
				hdr.Children(func() {
					phonePrimaryID := ""
					var tiledPaneIDs []string
					if isTiled && !isSingleInLayer && layer.Layout != nil {
						collectLeafBlockIDs(layer.Layout, &tiledPaneIDs)
						phonePrimaryID = a.phonePrimaryBlockID(win, layer)
					}
					inSlideInspector := a.viewport.SlideOverInspector && isTiled && len(tiledPaneIDs) > 1 && win.ZoomedBlockID == "" && phonePrimaryID != "" && blk.ID != phonePrimaryID
					if includesSidebarToggle {
						if a.phoneWorkspace && phonePrimaryID != "" && phonePrimaryID != blk.ID {
							a.renderPhonePaneBack(c, p, win, phonePrimaryID, blk.ID)
						} else if a.usesPhoneSessionRoot() {
							a.renderPhoneSessionListBack(c, p, blk.ID)
						} else {
							a.compactSidebarToggle(c, p, false)
						}
					} else if inSlideInspector && phonePrimaryID != "" {
						a.renderPhonePaneBack(c, p, win, phonePrimaryID, blk.ID)
					}
					proj, hasProj := a.agentPaneProject(blk)
					if !(isSideChatPane && len(blk.SideChatTabs) > 1) {
						if blk.Kind == blockKindAgentChat && (hasProj || blk.SessionID != "") && surf.HeaderHairline.A > 0 {
							ui.Box(c.Key("leaf-hdr-hairline-" + blk.ID)).Absolute().Left(0).Right(0).Bottom(0).Height(0.5).Background(surf.HeaderHairline)
						} else if blk.Kind == blockKindTerminal && surf.HeaderHairline.A > 0 {
							ui.Box(c.Key("leaf-hdr-hairline-" + blk.ID)).Absolute().Left(0).Right(0).Bottom(0).Height(0.5).Background(surf.HeaderHairline)
						} else if blk.Kind == blockKindExplorer || blk.Kind == blockKindGitChanges {
							ui.Box(c.Key("leaf-hdr-hairline-" + blk.ID)).Absolute().Left(0).Right(0).Bottom(0).Height(0.5).Background(p.Border.Alpha(0.85))
						}
					}
					if isSideChatPane {
						tones := a.agentChatTones(t, p)
						showClose := isTiled || !isSingleInLayer
						showUnzoom := win.ZoomedBlockID == blk.ID && (leafW <= 0 || leafW >= 110)
						if companionSess.IsSubagent() {
							a.renderAgentSubagentHeader(c, p, tones, tx, wl, blk, companionSess, leafW, headerActionTone, showUnzoom, showClose)
						} else {
							a.renderAgentSideChatHeader(c, p, tones, tx, wl, blk, companionSess, leafW, headerActionTone, showUnzoom, showClose)
						}
						return
					}
					ui.Row(c.Key("leaf-hdr-title-" + blk.ID)).Grow(1).Shrink(1).MinWidth(0).Gap(5).AlignItems(ui.Center).Clip().Children(func() {
						if blk.Kind == blockKindTerminal {
							v := a.term.views[blk.ID]
							termIconColor := hdrIconColor
							if a.prefs.Interface.TabColor == "Always" || (a.prefs.Interface.TabColor == "When active" && isActivePane && c.WindowActive()) {
								termIconColor = p.Accent
							}
							ui.Box(c).Size(16, 16).Center().Shrink(0).Children(func() {
								terminalIcon.standardView(c, termIconColor)
							})
							ui.Text(c, a.terminalBlockTitle(tx, blk)).FontSize(m.FontSize).FontWeight(500).TextColor(hdrTextColor).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
							if cwdShort := formatTerminalShortCwd(a.terminalLiveCwd(v, blk)); cwdShort != "" && (leafW <= 0 || leafW >= 240) {
								shownCwd := cwdShort
								if a.phoneWorkspace {
									if base := filepath.Base(a.terminalLiveCwd(v, blk)); base != "" && base != "." && base != "/" {
										shownCwd = base
									}
								}
								cwdBg := p.SurfaceSubtle
								if a.material == 0 {
									cwdBg = p.Text.Alpha(0.08)
								}
								ui.Box(c.Key("term-cwd-"+blk.ID)).Height(18).Padding(0, 6).Radius(5).Center().Shrink(0).
									Background(cwdBg).Children(func() {
									ui.Text(c, shownCwd).FontSize(10.5).TextColor(p.Muted).SingleLine().MaxWidth(150).Ellipsis("…")
								})
							}
							if v != nil && v.unreadBell {
								ui.Box(c.Key("term-bell-dot-" + blk.ID)).Center().Shrink(0).Children(func() {
									renderPixelPendingBeacon(c, 8, t.Dark, p)
								})
							}
						} else if blk.Kind == blockKindAgentChat && hasProj {
							showBadge := leafW <= 0 || leafW >= 95
							showName := !(a.phoneWorkspace || (leafW > 0 && (leafW < 180 || (showHeaderActions && leafW < 280) || (isCreationPane && creationW > 0 && creationW < 460))))
							if showBadge || showName {
								crumbChildren := func() {
									if showBadge {
										badgeBg, badgeFg := projectBadgeColors(t.Dark, p, proj.Name)
										badge := ui.Box(c.Key("hdr-proj-badge-"+blk.ID)).Size(20, 20).Radius(5).Center().Shrink(0).
											Background(badgeBg)
										if a.material == 0 {
											badge.Border(0.5, p.Border)
										}
										badge.Children(func() {
											ui.Text(c, projectMonogram(proj.Name)).FontSize(10.5).FontWeight(700).TextColor(badgeFg).SingleLine()
										})
									}
									if showName {
										name := proj.Name
										if isCreationPane {
											// Creation Mode is the fixed leading crumb; keep it
											// whole and let the session title take the truncation.
											name = tx.CreationSessionTitle()
										}
										ui.Text(c, name).FontSize(m.FontSize).TextColor(p.Muted).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
									}
								}
								if isCreationPane {
									crumb := ui.ButtonBase(c.Key("hdr-mode-crumb-"+blk.ID)).Height(workspaceControlSize(c, 22)).Padding(0, 4).Radius(6).Gap(5).
										AlignItems(ui.Center).Shrink(1).MinWidth(0).Label(tx.CreationSessionTitle()).
										Tooltip(tx.CreationOpenWorkshop())
									if crumb.Pressed() {
										crumb.Background(p.Pressed)
									} else if touchHover(c, crumb) {
										crumb.Background(p.Hover)
									}
									applyTouchPressScale(c, crumb, 0.96, a.agentMotionDisabled(c))
									crumb.Children(crumbChildren)
									crumb.OnClick(func() {
										a.touchHapticSelection(c)
										a.openCreativeWorkshop()
									})
								} else {
									pv := a.agent.ensurePaneView(blk.ID)
									sel := ui.SelectBase(c, &pv.projectPickerVal)
									crumb := sel.Trigger
									crumb.Height(workspaceControlSize(c, 22)).Padding(0, 4).Radius(6).Gap(5).AlignItems(ui.Center).Shrink(1).MinWidth(0).
										Label(tx.AgentHeaderProjectCrumb(a.projectDisplayName(tx, proj))).
										Tooltip(displayHomePath(proj.RootPath))
									if crumb.Pressed() {
										crumb.Background(p.Pressed)
									} else if touchHover(c, crumb) {
										crumb.Background(p.Hover)
									}
									applyTouchPressScale(c, crumb, 0.96, a.agentMotionDisabled(c))
									crumb.Children(crumbChildren)
									a.populateAgentProjectPopup(c, sel, t, p, a.agentChatTones(t, p), tx, proj.ID)
								}
								if showName {
									ui.Text(c, "/").FontSize(m.FontSize).TextColor(p.Tertiary).SingleLine().Shrink(0)
								}
							}
							sessTitle := tx.AgentUntitledSession()
							if blk.SessionID != "" {
								if sess, ok := a.agentFindSession(blk.SessionID); ok && strings.TrimSpace(sess.Title) != "" {
									sessTitle = strings.TrimSpace(sess.Title)
								}
							}
							sessBtn := ui.ButtonBase(c.Key("hdr-sess-crumb-"+blk.ID)).Height(workspaceControlSize(c, 22)).Padding(0, 4).Radius(6).Gap(4).
								AlignItems(ui.Center).Shrink(1).MinWidth(0).Label(sessTitle)
							if sessBtn.Pressed() {
								sessBtn.Background(p.Pressed)
							} else if touchHover(c, sessBtn) {
								sessBtn.Background(p.Hover)
							}
							applyTouchPressScale(c, sessBtn, 0.96, a.agentMotionDisabled(c))
							sessBtn.Children(func() {
								ui.Text(c, sessTitle).FontSize(m.FontSize).FontWeight(500).TextColor(hdrTextColor).SingleLine().Ellipsis("…")
							})
							sessBtn.OnClick(func() {
								a.touchHapticSelection(c)
								a.openQuickPalette(false)
								c.Services().Invalidate()
							})
						} else if blk.Kind == blockKindExplorer {
							// The Explorer keeps exactly one title row: this pane
							// header, with the accent glyph and semibold root name
							// that its old in-content header used.
							explorerIcon.standardView(c, p.Accent).Shrink(0)
							explorerTitle := ui.Text(c, a.blockTitle(tx, blk)).FontSize(12.5).FontWeight(600).TextColor(p.Text).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
							if root := a.explorerRoot(blk); root != "" {
								explorerTitle.Tooltip(displayHomePath(root))
							}
						} else if blk.Kind == blockKindFilePreview || blk.Kind == blockKindGitChanges || blk.SessionID != "" {
							hdrIcon := a.blockIcon(blk)
							hdrIcon.standardView(c, hdrIconColor).Shrink(0)
							ui.Text(c, a.blockTitle(tx, blk)).FontSize(m.FontSize).FontWeight(500).TextColor(hdrTextColor).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
						}
						if isCreationPane && creationHdr.showStatusPill {
							a.renderCreationHeaderStatusPill(c, t, p, m, tx, blk, creationPV, creationHdr)
						}
						if blk.Kind == blockKindFilePreview {
							if fp := a.filePreviews[blk.ID]; fp != nil && fp.targetLine > 0 {
								lineTag := ":" + strconv.Itoa(fp.targetLine)
								if fp.targetEndLine > fp.targetLine {
									lineTag += "-" + strconv.Itoa(fp.targetEndLine)
								}
								ui.Text(c, lineTag).FontSize(m.CaptionFont).TextColor(p.Muted).FontFeatures("tnum").SingleLine().Shrink(0)
							}
						}
					})

					if isCreationPane {
						a.renderCreationHeaderActions(c, t, p, m, tx, blk, creationHdr)
					}

					if blk.Kind == blockKindAgentChat && isCreationPane && blk.SessionID != "" && !(showHeaderActions && leafW > 0 && leafW < 280) {
						if leafW <= 0 || leafW >= 320 {
							if sv := a.agent.sessions[blk.SessionID]; sv != nil && strings.TrimSpace(sv.turnDiff) != "" {
								diffLbl := tx.AgentHeaderDiffAction()
								diffBtn := ui.ButtonBase(c.Key("turn-diff-hdr-"+blk.ID)).
									Height(22).Padding(0, 9).Radius(11).Gap(4).
									AlignItems(ui.Center).Justify(ui.Center).
									Label(diffLbl).Shrink(0)
								stylePillControl(c, diffBtn, p.Accent, false, a.pillMotionDisabled(c), false)
								diffBtn.Children(func() {
									agentDiffIcon.standardView(c, p.Accent).Shrink(0)
									ui.Text(c, diffLbl).FontSize(max(10.5, m.CaptionFont)).FontWeight(500).TextColor(p.Accent).SingleLine()
								})
								diffBtn.OnClick(func() {
									a.agentOpenTurnDiffPreview(blk.ID, blk.SessionID, tx)
								})
							}
						}
					}

					explorerChrome := false
					explorerRootPath := ""
					if blk.Kind == blockKindExplorer {
						explorerRootPath = a.explorerRoot(blk)
						explorerChrome = a.explorerHeaderChromeVisible(blk, explorerRootPath)
					}
					if showHeaderActions || explorerChrome || wsPopoverOpen {
						actionGap := float32(6)
						if leafW > 0 && leafW < 280 {
							actionGap = 2
						}
						if isRegularAgentChat && !a.compactWorkspace {
							canClosePane := !(isTiled && isSingleInLayer && len(win.Layers) == 1 && len(wl.Windows) <= 1)
							hdrPaneW := leafW
							if isTiled {
								if availW > 0 {
									hdrPaneW = availW
								} else {
									hdrPaneW = a.estimatedCanvasWidth(c)
								}
							}
							a.renderAgentWorkspaceHeaderActions(c, t, p, m, tx, wl, win, blk, headerActionTone, actionGap, canClosePane, hdrPaneW)
							return
						}
						type paneAction struct {
							label string
							run   func()
						}
						var overflow []paneAction
						addAction := func(color ui.Color, key string, icon iconRef, label string, run func()) {
							if a.compactWorkspace {
								overflow = append(overflow, paneAction{label: label, run: run})
								return
							}
							leafAction(c, p, color, key, icon, label, run)
						}
						renderActions := func() {
							if a.phoneWorkspace && isTiled && !isSingleInLayer && layer.Layout != nil {
								var paneIDs []string
								collectLeafBlockIDs(layer.Layout, &paneIDs)
								for _, pid := range paneIDs {
									targetID := pid
									targetBlk := wl.Blocks[targetID]
									if targetBlk == nil {
										continue
									}
									lbl := a.blockTitle(tx, targetBlk)
									if targetID == blk.ID {
										lbl = "✓ " + lbl
									}
									overflow = append(overflow, paneAction{
										label: lbl,
										run: func() {
											win.FocusedBlockID = targetID
											if win.ZoomedBlockID != "" && win.ZoomedBlockID != targetID {
												win.ZoomedBlockID = ""
											}
											a.recordWorkspaceNav()
											c.Services().Invalidate()
										},
									})
								}
							}
							if a.compactWorkspace {
								if isRegularAgentChat {
									if a.canQuickOpenRemoteDesktop(blk) {
										overflow = append(overflow, paneAction{
											label: a.remoteDesktopTooltipForBlock(tx, blk),
											run:   func() { a.openRemoteDesktopForBlock(blk) },
										})
									}
									if blk.SessionID != "" {
										overflow = append(overflow, paneAction{
											label: tx.WorkspaceForceRefreshTooltip(),
											run:   func() { a.agentForceRefreshSession(blk.SessionID) },
										})
									}
									overflow = append(overflow,
										paneAction{
											label: tx.WorkspaceMenuTooltip(),
											run:   func() { a.openAgentWorkspacePopover(c, blk.ID, "") },
										},
										paneAction{
											label: tx.WorkspaceToggleTerminalTooltip(),
											run:   func() { a.toggleWorkspaceTerminalSplit(blk.ID) },
										},
										paneAction{
											label: tx.WorkspaceToggleChangesTooltip(),
											run:   func() { a.toggleWorkspaceRightPanel(blk.ID) },
										},
									)
								}
								overflow = append(overflow, paneAction{
									label: tx.PaletteTitle(),
									run:   func() { a.openQuickPalette(false) },
								})
							}
							if explorerChrome {
								// These used to sit in a second header row inside
								// the Explorer content. Keep them in the single
								// pane header, left of the pane chrome.
								addAction(p.Muted, "explorer-hidden-"+blk.ID, func() iconRef {
									if blk.ExplorerShowHidden {
										return eyeSlashIcon
									}
									return eyeIcon
								}(), func() string {
									if blk.ExplorerShowHidden {
										return tx.ExplorerHideHidden()
									}
									return tx.ExplorerShowHidden()
								}(), func() {
									blk.ExplorerShowHidden = !blk.ExplorerShowHidden
									c.Services().Invalidate()
								})
								addAction(p.Muted, "explorer-refresh-"+blk.ID, refreshIcon, tx.ExplorerRefresh(), func() {
									a.refreshExplorerPane(blk.ID)
								})
								if a.canOpenInLocalHostShell(a.explorerServerID(blk)) {
									addAction(p.Muted, "explorer-reveal-"+blk.ID, folderIcon, tx.ExplorerRevealRoot(), func() {
										if a.runtimeReady {
											go func(pth string) { mygo.Shell.ShowItemInFolder(pth) }(explorerRootPath)
										}
									})
								}
							}
							if blk.Kind == blockKindGitChanges && showHeaderActions {
								addAction(headerActionTone, "changes-refresh-"+blk.ID, refreshIcon, tx.ExplorerRefresh(), func() {
									a.refreshGitChangesPane(blk.ID, true)
								})
								wrapTone := headerActionTone
								if gp := a.gitChanges[blk.ID]; gp != nil && gp.softWrap {
									wrapTone = p.Accent
								}
								addAction(wrapTone, "changes-wrap-"+blk.ID, wrapLinesIcon, tx.FilePreviewToggleWrap(), func() {
									gp := a.ensureGitChangesPane(blk.ID)
									gp.softWrap = !gp.softWrap
									c.Services().Invalidate()
								})
								zoomLabel := tx.LayoutZoom()
								zoomGlyph := zoomIcon
								if win.ZoomedBlockID == blk.ID {
									zoomLabel = tx.LayoutUnzoom()
									zoomGlyph = unzoomIcon
								}
								if (!isSingleInLayer || win.ZoomedBlockID == blk.ID) && (leafW <= 0 || leafW >= 110) {
									addAction(headerActionTone, "zoom-"+blk.ID, zoomGlyph, zoomLabel, func() {
										wl.toggleZoom(blk.ID)
									})
								}
								if !(isTiled && isSingleInLayer && len(win.Layers) == 1 && len(wl.Windows) <= 1) {
									addAction(headerActionTone, "close-"+blk.ID, closeIcon, tx.LayoutClosePane(), func() {
										wl.closeBlock(blk.ID)
										a.syncAgentAttachments()
										a.recordWorkspaceNav()
									})
								}
								return
							}
							if !showHeaderActions {
								return
							}
							// The Explorer header also carries the Explorer's own
							// chrome (hidden toggle, refresh, reveal). Pane chrome
							// joins it only when the title still has room.
							explorerRoom := func(minWidth float32) bool {
								return blk.Kind != blockKindExplorer || leafW <= 0 || leafW >= minWidth
							}
							splitKind := blockKindAgentChat
							if blk.Kind == blockKindExplorer {
								splitKind = blockKindExplorer
							}
							if blk.Kind == blockKindTerminal {
								splitKind = blockKindTerminal
								if leafW <= 0 || leafW >= 200 {
									addAction(headerActionTone, "term-find-"+blk.ID, searchIcon, tx.TerminalActionFind(), func() {
										a.openTerminalFind(blk.ID)
									})
									addAction(headerActionTone, "term-clear-"+blk.ID, terminalClearIcon, tx.TerminalActionClear(), func() {
										v := a.term.views[blk.ID]
										a.clearTerminalBlock(blk.ID, blk.TerminalID, v != nil && v.attachedRemote)
									})
								}
							}
							showSplits := ((isSingleInLayer && (leafW <= 0 || leafW >= 140)) || (!isSingleInLayer && (leafW <= 0 || leafW >= 240))) && explorerRoom(430)
							if showSplits {
								peerSplitPct := float32(50)
								if a.prefs.Interface.GoldenSplits {
									peerSplitPct = goldenSplitPct
								}
								addAction(headerActionTone, "split-h-"+blk.ID, splitHorizontal, tx.LayoutSplitH(), func() {
									newID := wl.splitBlockWithPercent(blk.ID, "horizontal", splitKind, peerSplitPct)
									if newID != "" && splitKind == blockKindTerminal {
										a.initTerminalBlockDefaults(wl.Blocks[newID], blk)
										v := a.ensureTerminalViewStruct(newID)
										v.pendingFocus = true
									}
									if newID != "" && splitKind == blockKindExplorer {
										a.initExplorerSplit(wl.Blocks[newID], blk)
									}
									if a.prefs.Interface.AutoBalance && !a.prefs.Interface.GoldenSplits {
										balanceSplitTree(layer.Layout)
									}
									a.recordWorkspaceNav()
								})
								addAction(headerActionTone, "split-v-"+blk.ID, splitVertical, tx.LayoutSplitV(), func() {
									newID := wl.splitBlockWithPercent(blk.ID, "vertical", splitKind, peerSplitPct)
									if newID != "" && splitKind == blockKindTerminal {
										a.initTerminalBlockDefaults(wl.Blocks[newID], blk)
										v := a.ensureTerminalViewStruct(newID)
										v.pendingFocus = true
									}
									if newID != "" && splitKind == blockKindExplorer {
										a.initExplorerSplit(wl.Blocks[newID], blk)
									}
									if a.prefs.Interface.AutoBalance && !a.prefs.Interface.GoldenSplits {
										balanceSplitTree(layer.Layout)
									}
									a.recordWorkspaceNav()
								})
								if blk.Kind != blockKindTerminal && (leafW <= 0 || leafW >= 200) {
									addAction(headerActionTone, "split-term-"+blk.ID, terminalIcon, tx.LayoutSplitTerminal(), func() {
										newID := wl.splitBlockWithPercent(blk.ID, "horizontal", blockKindTerminal, goldenSplitPct)
										if newID != "" {
											a.initTerminalBlockDefaults(wl.Blocks[newID], blk)
											v := a.ensureTerminalViewStruct(newID)
											v.pendingFocus = true
										}
										a.recordWorkspaceNav()
									})
								}
								if blk.Kind != blockKindExplorer && (leafW <= 0 || leafW >= 200) {
									addAction(headerActionTone, "split-explorer-"+blk.ID, explorerIcon, tx.LayoutSplitExplorer(), func() {
										a.openExplorerInWorkspace(blk.ID, "")
									})
								}
								if blk.Kind == blockKindAgentChat && !isSideChatPane && !isCreationPane && blk.SessionID != "" && (leafW <= 0 || leafW >= 240) {
									sideChatTip := tx.AgentSideChatNew()
									if reason := a.agentSideChatDisabledReason(tx, blk); reason != "" {
										sideChatTip = reason
									}
									addAction(headerActionTone, "split-sidechat-"+blk.ID, agentSideChatIcon, sideChatTip, func() {
										a.agentStartSideChat(blk.ID, "")
									})
									if sv := a.agent.sessions[blk.SessionID]; sv != nil && sv.swarmBoard != nil {
										addAction(headerActionTone, "open-swarm-board-"+blk.ID, agentCollabIcon, tx.SwarmBoardOpenTooltip(), func() {
											a.ensureSwarmBoardSplitOpen(blk.ID, blk.SessionID)
										})
									}
								}
							}
							if isTiled && (leafW <= 0 || leafW >= 280) && explorerRoom(470) {
								addAction(headerActionTone, "float-"+blk.ID, layerFloating, tx.LayoutAddFloat(), func() {
									a.floatBlockToNewLayer(wl, blk)
								})
							}
							if !isSingleInLayer && (leafW <= 0 || leafW >= 155) && explorerRoom(360) {
								addAction(headerActionTone, "swap-"+blk.ID, swapIcon, tx.LayoutSwapNext(), func() {
									wl.swapWithNext(blk.ID)
								})
							}
							zoomLabel := tx.LayoutZoom()
							zoomGlyph := zoomIcon
							if win.ZoomedBlockID == blk.ID {
								zoomLabel = tx.LayoutUnzoom()
								zoomGlyph = unzoomIcon
							}
							if (!isSingleInLayer || win.ZoomedBlockID == blk.ID) && (leafW <= 0 || leafW >= 110) {
								addAction(headerActionTone, "zoom-"+blk.ID, zoomGlyph, zoomLabel, func() {
									wl.toggleZoom(blk.ID)
								})
							}
							if !(isTiled && isSingleInLayer && len(win.Layers) == 1 && len(wl.Windows) <= 1) {
								addAction(headerActionTone, "close-"+blk.ID, closeIcon, tx.LayoutClosePane(), func() {
									if blk.Kind == blockKindSwarmBoard {
										a.closeSwarmBoardBlock(blk)
									} else if blk.Kind == blockKindOrchestrator {
										a.closeOrchestratorPaneBlock(blk)
									} else if blk.Kind == blockKindWireInspector {
										a.closeWireInspectorBlock(blk)
									}
									wl.closeBlock(blk.ID)
									a.syncAgentAttachments()
									a.recordWorkspaceNav()
								})
							}
						}
						if a.compactWorkspace {
							renderActions()
							if a.phoneWorkspace && isTiled && len(tiledPaneIDs) > 1 && blk.ID == phonePrimaryID {
								var firstSecondary string
								for _, pid := range tiledPaneIDs {
									if pid != phonePrimaryID {
										firstSecondary = pid
										break
									}
								}
								if firstSecondary != "" {
									pillH := min(float32(36), max(float32(28), hdrHeight-8))
									if a.useTouchUI(c) {
										pillH = min(float32(40), max(float32(36), hdrHeight-6))
									}
									pillLabel := tx.AgentInspectorCountLabel(len(tiledPaneIDs) - 1)
									pill := ui.ButtonBase(c.Key("pane-switch-"+firstSecondary)).
										Height(pillH).Padding(0, 11).Radius(pillH/2).Center().Shrink(0).
										Background(p.SurfaceSubtle).Border(0.5, p.Border).
										Label(pillLabel)
									fg := p.Text
									if pill.Pressed() {
										pill.Background(p.Pressed)
									} else if touchHover(c, pill) {
										pill.Background(p.Hover)
									}
									applyTouchPressScale(c, pill, 0.94, a.agentMotionDisabled(c))
									pill.Children(func() {
										ui.Text(c, pillLabel).FontSize(12).FontWeight(500).TextColor(fg).SingleLine()
									})
									targetID := firstSecondary
									pill.OnClick(func() {
										a.touchHapticSelection(c)
										win.FocusedBlockID = targetID
										if win.ZoomedBlockID != "" && win.ZoomedBlockID != targetID {
											win.ZoomedBlockID = ""
										}
										a.recordWorkspaceNav()
										c.Services().Invalidate()
									})
								}
							}
							if a.viewport.SlideOverInspector && isTiled && len(tiledPaneIDs) > 1 && win.ZoomedBlockID == "" && blk.ID == phonePrimaryID {
								inspOpen := a.isSlideOverInspectorOpen(win)
								inspH := min(float32(36), max(float32(28), hdrHeight-8))
								if a.useTouchUI(c) {
									inspH = min(float32(40), max(float32(36), hdrHeight-6))
								}
								inspLabel := tx.AgentInspectorCountLabel(len(tiledPaneIDs) - 1)
								inspBtn := ui.ButtonBase(c.Key("inspector-toggle-"+win.ID)).
									Height(inspH).Padding(0, 10).Radius(8).Center().Shrink(0).
									Label(inspLabel).Tooltip(tx.AgentInspectorOpenLabel())
								fg := p.Muted
								if inspOpen {
									inspBtn.Background(p.SelectedInactive).Border(0.5, p.Border)
									fg = p.Text
								} else if inspBtn.Pressed() {
									inspBtn.Background(p.Pressed)
									fg = p.Text
								} else if touchHover(c, inspBtn) {
									inspBtn.Background(p.Hover)
									fg = p.Text
								}
								applyTouchPressScale(c, inspBtn, 0.94, a.agentMotionDisabled(c))
								inspBtn.Children(func() {
									ui.Text(c, inspLabel).FontSize(11.5).FontWeight(500).TextColor(fg).SingleLine()
								})
								inspBtn.OnClick(func() {
									a.touchHapticSelection(c)
									a.setSlideOverInspectorOpen(win, !a.isSlideOverInspectorOpen(win))
									c.Services().Invalidate()
								})
							}
							if isRegularAgentChat && !a.isDesktopPlatform() && a.canQuickOpenRemoteDesktop(blk) {
								size := a.touchControlSize(c, 28)
								desktopTip := a.remoteDesktopTooltipForBlock(tx, blk)
								desktopActive := a.isRemoteDesktopActiveForBlock(blk)
								dBtn := ui.ButtonBase(c.Key("pane-desktop-"+blk.ID)).Size(size, size).
									Center().Shrink(0).Radius(8).Label(desktopTip).Tooltip(desktopTip).
									AccessSelected(desktopActive)
								dTone := headerActionTone
								if desktopActive {
									dBtn.Background(p.AccentContainer)
									dTone = p.AccentOnContainer
								} else if dBtn.Pressed() {
									dBtn.Background(p.Pressed)
									dTone = p.Text
								} else if touchHover(c, dBtn) {
									dBtn.Background(p.Hover)
									dTone = p.Text
								}
								applyTouchPressScale(c, dBtn, 0.92, a.agentMotionDisabled(c))
								dBtn.Children(func() { wsRemoteDesktopIcon.standardView(c, dTone) })
								dBtn.OnClick(func() {
									playTouchHapticLight(c)
									a.openRemoteDesktopForBlock(blk)
								})
							}
							if len(overflow) > 0 {
								size := a.touchControlSize(c, 28)
								label := tx.LayoutPaneActions()
								btn := ui.ButtonBase(c.Key("pane-overflow-"+blk.ID)).Size(size, size).
									Center().Shrink(0).Radius(8).Label(label).Tooltip(label)
								if btn.Pressed() {
									btn.Background(p.Pressed)
								} else if touchHover(c, btn) {
									btn.Background(p.Hover)
								}
								applyTouchPressScale(c, btn, 0.92, a.agentMotionDisabled(c))
								btn.Children(func() { (iconRef{symbol: "ellipsis"}).standardView(c, headerActionTone) })
								overflowItems := make([]phoneActionSheetItem, 0, len(overflow))
								for _, action := range overflow {
									act := action
									overflowItems = append(overflowItems, phoneActionSheetItem{
										label: act.label,
										run: func() {
											a.touchHapticSelection(c)
											act.run()
										},
									})
								}
								a.attachAdaptiveMenuButton(c, p, btn, "pane-overflow-sheet-"+blk.ID, label, overflowItems)
								if isRegularAgentChat {
									a.renderAgentWorkspacePopoverSheet(c, t, p, m, tx, blk, btn)
								}
							} else if isRegularAgentChat {
								a.renderAgentWorkspacePopoverSheet(c, t, p, m, tx, blk, hdr)
							}
						} else {
							ui.Row(c.Key("leaf-hdr-actions-" + blk.ID)).Shrink(0).Gap(actionGap).AlignItems(ui.Center).Children(renderActions)
						}
					}
				})
			} else if isTiled {
				ui.Box(c).Height(10).Shrink(0).DragWindow()
			}
		}

		contentPaneW := leafW
		if isTiled {
			if availW > 0 {
				contentPaneW = availW
			} else {
				contentPaneW = a.estimatedCanvasWidth(c)
			}
		}

		switch blk.Kind {
		case blockKindFilePreview:
			a.renderFilePreviewBlock(c, t, p, m, blk, fadeContent, contentPaneW)
		case blockKindExplorer:
			a.renderExplorerBlock(c, t, p, m, blk, fadeContent)
		case blockKindTerminal:
			a.renderTerminalBlock(c, t, p, m, blk, fadeContent)
		case blockKindSwarmBoard:
			a.renderSwarmBoardBlock(c, t, p, m, blk, fadeContent, contentPaneW)
		case blockKindOrchestrator:
			a.renderOrchestratorPaneBlock(c, t, p, m, blk, fadeContent, contentPaneW)
		case blockKindWireInspector:
			a.renderWireInspectorBlock(c, t, p, m, blk, fadeContent, contentPaneW)
		case blockKindGitChanges:
			a.renderGitChangesBlock(c, t, p, m, blk, fadeContent, contentPaneW)
		case blockKindRightPanel:
			a.renderRightPanelBlock(c, t, p, m, blk, fadeContent, contentPaneW, isTiled && isTopRow && isTopRight)
		default:
			a.renderAgentChatBlock(c, t, p, m, blk, fadeContent, contentPaneW)
		}
	})
}

func (a *app) estimatedCanvasWidth(c *ui.Context) float32 {
	winW, _ := c.Size()
	if winW <= 0 {
		return 900
	}
	if a.prefs.Interface.Layout != 0 && !a.collapsed && a.prefs.Interface.ToolbarBehavior != "Hidden" {
		sideW := max(float32(0), a.effectiveSidebarWidth(winW))
		return max(320, winW-sideW)
	}
	return winW
}
