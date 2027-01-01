package kit

import (
	"fmt"
	"slices"

	"github.com/egoist/mygo/ui"
)

const (
	BlockKindAgentChat     = "agent-chat"
	BlockKindFilePreview   = "file-preview"
	BlockKindTerminal      = "terminal"
	BlockKindExplorer      = "explorer"
	BlockKindWireInspector = "wire-inspector"
	BlockKindGitChanges    = "git-changes"
	BlockKindRightPanel    = "right-panel"
	BlockKindTasks         = "tasks"
	BlockKindSchedules     = "schedules"
	BlockKindWorkflows     = "workflows"

	LayerKindTiled    = "tiled"
	LayerKindFloating = "floating"

	ChatSlotPlaceholder = "__chat_slot__"
)

// ChatCanvasLane describes horizontal chat timeline/composer clearance around an inline card.
type ChatCanvasLane struct {
	Left       float32
	Width      float32
	InsetStart float32
	InsetEnd   float32
}

// OffCenter reports whether the reading column is shifted to clear a side panel.
func (lane ChatCanvasLane) OffCenter() bool {
	return lane.InsetStart != lane.InsetEnd
}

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

// SplitTreeLeafOpts parameterizes splitting a leaf node inside a SplitNode tree.
type SplitTreeLeafOpts struct {
	TargetBlockID string
	NewBlockID    string
	Direction     string
	NewFirst      bool
	SplitID       string
	FirstLeafID   string
	SecondLeafID  string
	Percent       float32
}

// WindowLayer represents either the base tiled layer or an elevated floating layer.
type WindowLayer struct {
	ID        string
	Kind      string     // "tiled" or "floating"
	Bounds    [4]float32 // normalized [x, y, w, h] in 0..1 for floating layers
	Minimized bool
	Layout    *SplitNode

	FloatHandle ui.Element
	LastBounds  ui.Rect
}

// WorkspaceWindow is one tab/window surface owning tiled + floating layers.
type WorkspaceWindow struct {
	ID             string
	Index          int
	Kind           string // primary demo block kind for tab title/icon
	FocusedBlockID string
	// EnteredBlockID is the pane the user last went into, by a press or the
	// keyboard. Something that opens beside it may be the one in use since.
	EnteredBlockID string `json:"-"`
	ZoomedBlockID  string
	Layers         []*WindowLayer

	CanvasHandle ui.Element
}

// UIBlock is a leaf panel hosted inside a SplitNode leaf.
type UIBlock struct {
	ID        string
	Kind      string
	ServerID  string `json:"server_id,omitempty"`
	SessionID string
	// RoomID is the room a chat block shows instead of a session.
	RoomID                   string   `json:"room_id,omitempty"`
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
	WorkbenchMode            string          `json:"workbench_mode,omitempty"`
	WorkbenchKey             string          `json:"workbench_key,omitempty"`
	ExplorerRoot             string          `json:"explorer_root,omitempty"`
	ExplorerExpanded         map[string]bool `json:"explorer_expanded,omitempty"`
	ExplorerShowHidden       bool            `json:"explorer_show_hidden,omitempty"`
	ExplorerSelectedPath     string          `json:"explorer_selected_path,omitempty"`
	GitChangesBaseRef        string          `json:"git_changes_base_ref,omitempty"`
	GitChangesFileListHeight float32         `json:"git_changes_file_list_height,omitempty"`
	TerminalCommand          []string        `json:"-"`

	LeafHandle ui.Element
	LastBounds ui.Rect
}

// SessionPaneLayout parks the split panes a window showed for one session slot
// while the window displays another session or draft.
type SessionPaneLayout struct {
	TiledTree      *SplitNode
	FloatingLayers []*WindowLayer
	Blocks         map[string]*UIBlock
}

// WorkspaceLayout owns the tree of windows, layers, and leaf blocks for the workspace.
type WorkspaceLayout struct {
	Windows        []*WorkspaceWindow
	ActiveWindowID string
	// SessionWindowID is the session window to go back to from another side.
	SessionWindowID string
	Blocks          map[string]*UIBlock
	NextID          int
	OnCloseBlock    func(blockID string)
	OnDeleteBlock   func(blockID string)
}

// NewWorkspaceLayout constructs a WorkspaceLayout seeded with one chat window.
func NewWorkspaceLayout() *WorkspaceLayout {
	wl := &WorkspaceLayout{
		Blocks: make(map[string]*UIBlock),
	}
	w1 := wl.AddWindow(BlockKindAgentChat)
	wl.ActiveWindowID = w1.ID
	return wl
}

// AllocID generates a unique monotonic identifier with prefix for layout nodes and blocks.
func (wl *WorkspaceLayout) AllocID(prefix string) string {
	wl.NextID++
	return fmt.Sprintf("%s-%d", prefix, wl.NextID)
}

// CreateBlock allocates and registers a new UIBlock of the given kind.
func (wl *WorkspaceLayout) CreateBlock(kind string) *UIBlock {
	if kind == "" {
		kind = BlockKindAgentChat
	}
	id := wl.AllocID("block")
	blk := &UIBlock{
		ID:       id,
		Kind:     kind,
		ServerID: LocalServerID,
	}
	wl.Blocks[id] = blk
	return blk
}

// ActiveWindow returns the active WorkspaceWindow, falling back to the first window.
func (wl *WorkspaceLayout) ActiveWindow() *WorkspaceWindow {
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

// AddWindow creates and selects a new workspace window seeded with initialKind.
func (wl *WorkspaceLayout) AddWindow(initialKind string) *WorkspaceWindow {
	if initialKind == "" {
		initialKind = BlockKindAgentChat
	}
	blk := wl.CreateBlock(initialKind)
	winIdx := 1
	for _, existing := range wl.Windows {
		if existing.Index >= winIdx {
			winIdx = existing.Index + 1
		}
	}
	win := &WorkspaceWindow{
		ID:             wl.AllocID("win"),
		Index:          winIdx,
		Kind:           initialKind,
		FocusedBlockID: blk.ID,
		Layers: []*WindowLayer{{
			ID:     wl.AllocID("layer"),
			Kind:   LayerKindTiled,
			Bounds: [4]float32{0, 0, 1, 1},
			Layout: &SplitNode{
				ID:      wl.AllocID("leaf"),
				BlockID: blk.ID,
			},
		}},
	}
	wl.Windows = append(wl.Windows, win)
	wl.ActiveWindowID = win.ID
	return win
}

// CloseWindow closes a session window when several are open, cleaning up its blocks.
func (wl *WorkspaceLayout) CloseWindow(winID string) {
	if len(wl.SessionWindows()) <= 1 {
		return
	}
	idx := -1
	for i, w := range wl.Windows {
		if w.ID == winID && w.HasSessions() {
			idx = i
			break
		}
	}
	if idx < 0 {
		return
	}
	var bids []string
	for _, l := range wl.Windows[idx].Layers {
		CollectLeafBlockIDs(l.Layout, &bids)
	}
	if wl.OnCloseBlock != nil {
		for _, bid := range bids {
			wl.OnCloseBlock(bid)
		}
		bids = nil
		for _, l := range wl.Windows[idx].Layers {
			CollectLeafBlockIDs(l.Layout, &bids)
		}
	}
	for _, bid := range bids {
		if wl.OnDeleteBlock != nil {
			wl.OnDeleteBlock(bid)
		}
		delete(wl.Blocks, bid)
	}
	wl.Windows = slices.Delete(wl.Windows, idx, idx+1)
	if left := wl.SessionWindows(); wl.ActiveWindowID == winID {
		wl.ActiveWindowID = left[min(idx, len(left)-1)].ID
	}
}

// SplitBlock splits targetBlockID evenly along direction into a new block of newKind.
func (wl *WorkspaceLayout) SplitBlock(targetBlockID, direction, newKind string) string {
	return wl.SplitBlockWithPercent(targetBlockID, direction, newKind, 50)
}

// SplitBlockWithPercent splits targetBlockID along direction using the given split percentage.
func (wl *WorkspaceLayout) SplitBlockWithPercent(targetBlockID, direction, newKind string, percent float32) string {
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
	newBlk := wl.CreateBlock(newKind)
	if src := wl.Blocks[targetBlockID]; src != nil {
		newBlk.ServerID = ServerIDForBlock(src)
		InheritAuxiliaryBlockOwner(newBlk, src)
	}
	if !wl.SplitExistingBlockWithPercent(targetBlockID, direction, newBlk.ID, percent) {
		delete(wl.Blocks, newBlk.ID)
		return ""
	}
	return newBlk.ID
}

// SplitExistingBlockWithPercent splits targetBlockID along direction placing an existing registered blockID.
func (wl *WorkspaceLayout) SplitExistingBlockWithPercent(targetBlockID, direction, existingBlockID string, percent float32) bool {
	win := wl.ActiveWindow()
	if win == nil || existingBlockID == "" || wl.Blocks[existingBlockID] == nil {
		return false
	}
	if targetBlockID == "" {
		targetBlockID = win.FocusedBlockID
	}
	if direction == "" {
		direction = "horizontal"
	}
	if percent < 15 {
		percent = 15
	} else if percent > 85 {
		percent = 85
	}
	splitID := wl.AllocID("split")
	firstLeafID := wl.AllocID("leaf")
	secondLeafID := wl.AllocID("leaf")

	placed := false
	for _, layer := range win.Layers {
		if next, ok := SplitTreeLeafWithPercent(layer.Layout, SplitTreeLeafOpts{TargetBlockID: targetBlockID, NewBlockID: existingBlockID, Direction: direction, SplitID: splitID, FirstLeafID: firstLeafID, SecondLeafID: secondLeafID, Percent: percent}); ok {
			layer.Layout = next
			placed = true
			break
		}
	}
	if !placed {
		return false
	}
	win.FocusedBlockID = existingBlockID
	win.ZoomedBlockID = ""
	return true
}

// AddFloatingLayer adds a new floating layer containing a pane of kind.
func (wl *WorkspaceLayout) AddFloatingLayer(kind string) string {
	return wl.AddFloatingLayerFrom(kind, nil)
}

// AddFloatingLayerFrom adds a floating layer whose block inherits content identity from src.
func (wl *WorkspaceLayout) AddFloatingLayerFrom(kind string, src *UIBlock) string {
	win := wl.ActiveWindow()
	if win == nil {
		return ""
	}
	if kind == "" {
		kind = BlockKindAgentChat
	}
	blk := wl.CreateBlock(kind)
	if src != nil {
		CopyBlockContentIdentity(blk, src)
	} else if focused := wl.Blocks[win.FocusedBlockID]; focused != nil {
		blk.ServerID = ServerIDForBlock(focused)
		InheritAuxiliaryBlockOwner(blk, focused)
	}
	floatCount := 0
	for _, l := range win.Layers {
		if l.Kind == LayerKindFloating {
			floatCount++
		}
	}
	offset := float32(floatCount%4) * 0.04
	layer := &WindowLayer{
		ID:     wl.AllocID("float"),
		Kind:   LayerKindFloating,
		Bounds: [4]float32{0.30 - offset, GoldenFourth + offset, GoldenInv, GoldenInv},
		Layout: &SplitNode{
			ID:      wl.AllocID("leaf"),
			BlockID: blk.ID,
		},
	}
	win.Layers = append(win.Layers, layer)
	win.FocusedBlockID = blk.ID
	win.ZoomedBlockID = ""
	return blk.ID
}

// ServerIDForBlock resolves the normalized server ID owning blk: for a chat the
// computer that keeps it, for everything else the one with the folder.
func ServerIDForBlock(blk *UIBlock) string {
	if blk == nil {
		return LocalServerID
	}
	if sid := NormalizeServerID(blk.ServerID); sid != LocalServerID {
		return sid
	}
	candidates := []string{blk.SessionID, blk.AgentSessionID, blk.ProjectID, blk.TerminalID}
	if blk.Kind != BlockKindAgentChat {
		candidates = []string{blk.TerminalID, blk.ProjectID}
		if blk.ProjectID == "" {
			candidates = append(candidates, blk.SessionID, blk.AgentSessionID)
		}
	}
	for _, candidate := range candidates {
		if sid, _ := SplitServerEntityID(candidate); sid != LocalServerID {
			return sid
		}
	}
	return LocalServerID
}

// CopyBlockContentIdentity carries content identity fields onto a floated copy of src.
func CopyBlockContentIdentity(dst, src *UIBlock) {
	if dst == nil || src == nil {
		return
	}
	dst.ServerID = ServerIDForBlock(src)
	InheritAuxiliaryBlockOwner(dst, src)
	if src.Kind == BlockKindGitChanges {
		dst.SessionID = src.SessionID
		dst.ProjectID = src.ProjectID
		dst.GitChangesBaseRef = src.GitChangesBaseRef
		dst.GitChangesFileListHeight = src.GitChangesFileListHeight
	} else if src.Kind == BlockKindRightPanel {
		dst.SessionID = src.SessionID
		dst.ProjectID = src.ProjectID
		dst.ExplorerRoot = src.ExplorerRoot
	}
}

// InheritAuxiliaryBlockOwner binds newly split or floated auxiliary panes to src's session slot.
func InheritAuxiliaryBlockOwner(dst, src *UIBlock) {
	if dst == nil || src == nil || dst.Kind == BlockKindAgentChat {
		return
	}
	if src.WorkbenchKey != "" {
		dst.WorkbenchKey = src.WorkbenchKey
		dst.WorkbenchMode = src.WorkbenchMode
		if src.ExplorerRoot != "" && dst.ExplorerRoot == "" {
			dst.ExplorerRoot = src.ExplorerRoot
		}
		if src.ProjectID != "" && dst.ProjectID == "" {
			dst.ProjectID = src.ProjectID
		}
	}
	if src.Kind == BlockKindAgentChat && !src.Companion && len(src.SideChatTabs) == 0 {
		if src.SessionID != "" {
			dst.OwnerSessionID = src.SessionID
		} else {
			dst.OwnerChatBlockID = src.ID
		}
	} else {
		dst.OwnerSessionID = FirstNonEmptyString(src.OwnerSessionID, src.AgentSessionID)
		dst.OwnerChatBlockID = FirstNonEmptyString(src.OwnerChatBlockID, src.DraftChatBlockID)
	}
	if dst.Kind == BlockKindTerminal {
		dst.AgentSessionID = dst.OwnerSessionID
		dst.DraftChatBlockID = dst.OwnerChatBlockID
	}
}

// CloseBlock closes blockID in the active window (or closes the window if it is the last pane).
func (wl *WorkspaceLayout) CloseBlock(blockID string) bool {
	return wl.CloseBlockWithReplacement(blockID, false)
}

// CloseBlockWithReplacement closes blockID, optionally replacing the final tiled pane with a fresh chat pane.
func (wl *WorkspaceLayout) CloseBlockWithReplacement(blockID string, replaceLast bool) bool {
	win := wl.ActiveWindow()
	if win == nil {
		return false
	}
	found := false
	for _, layer := range win.Layers {
		var ids []string
		CollectLeafBlockIDs(layer.Layout, &ids)
		if !slices.Contains(ids, blockID) {
			continue
		}
		found = true
		if layer.Kind == LayerKindTiled && len(ids) == 1 && len(win.Layers) == 1 {
			if len(wl.SessionWindows()) > 1 && win.HasSessions() {
				wl.CloseWindow(win.ID)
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
	if wl.OnCloseBlock != nil {
		wl.OnCloseBlock(blockID)
	}
	for i := len(win.Layers) - 1; i >= 0; i-- {
		layer := win.Layers[i]
		next, removed := RemoveTreeLeaf(layer.Layout, blockID)
		if !removed {
			continue
		}
		if next == nil {
			if layer.Kind == LayerKindTiled {
				base := wl.CreateBlock(BlockKindAgentChat)
				if closing := wl.Blocks[blockID]; closing != nil {
					base.ServerID = ServerIDForBlock(closing)
				}
				next = &SplitNode{ID: wl.AllocID("leaf"), BlockID: base.ID}
			} else {
				win.Layers = slices.Delete(win.Layers, i, i+1)
			}
		}
		layer.Layout = next
		if wl.OnDeleteBlock != nil {
			wl.OnDeleteBlock(blockID)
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
				CollectLeafBlockIDs(layer.Layout, &rem)
			}
			if len(rem) == 0 {
				for _, l := range win.Layers {
					if !l.Minimized {
						CollectLeafBlockIDs(l.Layout, &rem)
					}
				}
			}
			if len(rem) == 0 {
				for _, l := range win.Layers {
					CollectLeafBlockIDs(l.Layout, &rem)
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

// CloseFloatingLayer removes floating layerID from the active window and cleans up its blocks.
func (wl *WorkspaceLayout) CloseFloatingLayer(layerID string) {
	win := wl.ActiveWindow()
	if win == nil {
		return
	}
	for i := len(win.Layers) - 1; i >= 0; i-- {
		layer := win.Layers[i]
		if layer.Kind != LayerKindFloating || layer.ID != layerID {
			continue
		}
		var bids []string
		CollectLeafBlockIDs(layer.Layout, &bids)
		if wl.OnCloseBlock != nil {
			for _, bid := range bids {
				wl.OnCloseBlock(bid)
			}
			bids = nil
			CollectLeafBlockIDs(layer.Layout, &bids)
		}
		for j, current := range win.Layers {
			if current == layer {
				win.Layers = slices.Delete(win.Layers, j, j+1)
				break
			}
		}
		for _, bid := range bids {
			if wl.OnDeleteBlock != nil {
				wl.OnDeleteBlock(bid)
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
					CollectLeafBlockIDs(l.Layout, &rem)
				}
			}
			if len(rem) == 0 {
				for _, l := range win.Layers {
					CollectLeafBlockIDs(l.Layout, &rem)
				}
			}
			if len(rem) > 0 {
				win.FocusedBlockID = rem[0]
			}
		}
		return
	}
}

// SwapWithNext swaps blockID with the next leaf block inside its layer.
func (wl *WorkspaceLayout) SwapWithNext(blockID string) {
	win := wl.ActiveWindow()
	if win == nil {
		return
	}
	for _, layer := range win.Layers {
		var bids []string
		CollectLeafBlockIDs(layer.Layout, &bids)
		idx := slices.Index(bids, blockID)
		if idx >= 0 && len(bids) > 1 {
			other := bids[(idx+1)%len(bids)]
			SwapTreeLeaves(layer.Layout, blockID, other)
			return
		}
	}
}

// ToggleZoom toggles zoom state for blockID in the active window.
func (wl *WorkspaceLayout) ToggleZoom(blockID string) {
	win := wl.ActiveWindow()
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

// BringLayerToFront raises floating layerID to the top of the active window's layer stack.
func (wl *WorkspaceLayout) BringLayerToFront(layerID string) {
	win := wl.ActiveWindow()
	if win == nil {
		return
	}
	for i, l := range win.Layers {
		if l.ID == layerID && l.Kind == LayerKindFloating && i < len(win.Layers)-1 {
			win.Layers = append(slices.Delete(win.Layers, i, i+1), l)
			return
		}
	}
}
