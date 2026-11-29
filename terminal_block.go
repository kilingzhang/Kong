package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"github.com/egoist/mygo/plugins/sfsymbols"
	"github.com/egoist/mygo/ui"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

const chatSlotPlaceholder = "__chat_slot__"

var terminalClearIcon = kit.IconRef{
	Symbol:     "eraser",
	Weight:     sfsymbols.Medium,
	ActionSize: 15,
	SVG: ui.MustParseSVG([]byte(
		`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
			`<path d="m7.2 3.2 5.6 5.6-4.4 4.4H4.6L2.2 10.8a1.4 1.4 0 0 1 0-2L7.2 3.2z"/>` +
			`<path d="M5 6.4l4.6 4.6M8.4 13.2h5.1"/>` +
			`</svg>`,
	)),
}

// sessionPaneLayout parks the split panes a window showed for one session
// slot while the window displays another session or draft. The chat pane that
// changed session stays in the window; every other split pane travels here and
// comes back when the window returns to that session.
type sessionPaneLayout struct {
	TiledTree      *SplitNode
	FloatingLayers []*WindowLayer
	Blocks         map[string]*UIBlock
}

type terminalRuntime struct {
	mu       sync.Mutex
	cwdMu    sync.Mutex
	sessions map[string]kongproto.SessionInfo
	views    map[string]*terminalBlockView
	// sessionLayouts is keyed by sessionPaneOwnerKey and holds every parked
	// pane kind, not only terminals.
	sessionLayouts map[string]*sessionPaneLayout
	nextGen        uint64
	settingsCursor int
}

type terminalBlockView struct {
	blockID      string
	terminalID   string
	attaching    bool
	attachGen    uint64
	term         *paneTerminal
	conn         *kongrpc.StreamConn
	viewHandle   ui.Handle
	info         kongproto.SessionInfo
	hasInfo      bool
	errMsg       string
	unreadBell   bool
	lastBellSeq  uint64
	pendingFocus bool
	hoverFocused bool
	exitApplied  bool
	staging      terminalInputFindState
	chrome       terminalAppliedChromeState
}

type terminalInputFindState struct {
	surfaceSized     bool
	surfaceSizedAt   time.Time // wall-clock time when surface first sized
	pendingInput     string
	pendingSubmit    bool
	pendingStale     string
	lastStagedCmd    string
	lastStagedAt     time.Time
	focusBind        bool
	findOpen         bool
	findQuery        string
	findHandle       ui.Handle
	findPendingFocus bool
	findStatus       paneTerminalSearchStatus
}

type terminalAppliedChromeState struct {
	appliedStruct  terminalAppliedStructuralOpts
	attachedRemote bool
	touchBarState  terminalTouchState
}

func newTerminalRuntime() terminalRuntime {
	return terminalRuntime{
		sessions:       make(map[string]kongproto.SessionInfo),
		views:          make(map[string]*terminalBlockView),
		sessionLayouts: make(map[string]*sessionPaneLayout),
	}
}

func (a *app) shutdownTerminals() {
	a.term.mu.Lock()
	views := a.term.views
	a.term.views = make(map[string]*terminalBlockView)
	a.term.sessionLayouts = make(map[string]*sessionPaneLayout)
	a.term.sessions = make(map[string]kongproto.SessionInfo)
	a.term.nextGen++
	a.term.mu.Unlock()

	for _, v := range views {
		if v == nil {
			continue
		}
		if v.term != nil {
			_ = v.term.Close()
			v.term = nil
		}
		if v.conn != nil {
			_ = v.conn.Close()
			v.conn = nil
		}
	}
}

// detachTerminalBlockView closes client-side VT/stream handles when parking a
// session's terminal without terminating its persistent PTY in kongd/localSvc.
func (a *app) detachTerminalBlockView(blockID string) {
	a.term.mu.Lock()
	a.term.nextGen++
	v := a.term.views[blockID]
	var term *paneTerminal
	var conn *kongrpc.StreamConn
	if v != nil {
		v.attachGen = a.term.nextGen
		v.attaching = false
		v.hoverFocused = false
		v.staging.surfaceSized = false
		term = v.term
		conn = v.conn
		v.term = nil
		v.conn = nil
	}
	a.term.mu.Unlock()

	if term != nil {
		_ = term.Close()
	}
	if conn != nil {
		_ = conn.Close()
	}
}

func (a *app) findTerminalBlock(blockID string) (blk *UIBlock, stashKey string, stash *sessionPaneLayout) {
	if blockID == "" {
		return nil, "", nil
	}
	if a.layout != nil {
		if blk = a.layout.Blocks[blockID]; blk != nil {
			return blk, "", nil
		}
	}
	for k, st := range a.term.sessionLayouts {
		if st == nil {
			continue
		}
		if blk = st.Blocks[blockID]; blk != nil {
			return blk, k, st
		}
	}
	for _, hidden := range a.paneMaps.hiddenRightPanels {
		if hidden == nil {
			continue
		}
		if blk = hidden.SubBlocks[blockID]; blk != nil {
			return blk, "", nil
		}
	}
	return nil, "", nil
}

func (a *app) matchingTerminalBlockIDs(terminalID string) []string {
	if terminalID == "" {
		return nil
	}
	var ids []string
	if a.layout != nil {
		for id, blk := range a.layout.Blocks {
			if blk != nil && blk.Kind == blockKindTerminal && blk.TerminalID == terminalID {
				ids = append(ids, id)
			}
		}
	}
	for _, st := range a.term.sessionLayouts {
		if st == nil {
			continue
		}
		for id, blk := range st.Blocks {
			if blk != nil && blk.Kind == blockKindTerminal && blk.TerminalID == terminalID && !slices.Contains(ids, id) {
				ids = append(ids, id)
			}
		}
	}
	for _, hidden := range a.paneMaps.hiddenRightPanels {
		if hidden == nil {
			continue
		}
		for id, blk := range hidden.SubBlocks {
			if blk != nil && blk.Kind == blockKindTerminal && blk.TerminalID == terminalID && !slices.Contains(ids, id) {
				ids = append(ids, id)
			}
		}
	}
	return ids
}

func (a *app) closeTerminalBackendSession(terminalID string, _ bool) {
	if terminalID == "" {
		return
	}
	sid, rawID := splitServerEntityID(terminalID)
	go func(nodeID, id string) {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if a.hasControlBackendFor(nodeID) {
			_, _ = a.callServerNode(ctx, nodeID, "terminal.close", map[string]string{"terminal_id": id}, nil)
		}
	}(sid, rawID)
}

func (a *app) deleteTerminalBlock(blockID string) {
	blk, _, _ := a.findTerminalBlock(blockID)
	a.term.mu.Lock()
	a.term.nextGen++
	v := a.term.views[blockID]
	delete(a.term.views, blockID)
	a.term.mu.Unlock()

	var termID string
	var attachedRemote bool
	if v != nil {
		termID = v.terminalID
		attachedRemote = v.chrome.attachedRemote
		if v.term != nil {
			_ = v.term.Close()
			v.term = nil
		}
		if v.conn != nil {
			_ = v.conn.Close()
			v.conn = nil
		}
	}
	if termID == "" && blk != nil {
		termID = blk.TerminalID
	}
	if termID == "" {
		return
	}
	if a.hasOtherTerminalBlock(termID, blockID) {
		return
	}
	a.closeTerminalBackendSession(termID, attachedRemote)
}

func (a *app) hasOtherTerminalBlock(terminalID, exceptBlockID string) bool {
	if terminalID == "" {
		return false
	}
	for _, id := range a.matchingTerminalBlockIDs(terminalID) {
		if id != exceptBlockID {
			return true
		}
	}
	return false
}

func isExistingDir(dir string) bool {
	clean := strings.TrimSpace(dir)
	if clean == "" {
		return false
	}
	info, err := os.Stat(clean)
	return err == nil && info.IsDir()
}

func (a *app) isValidDirForServer(serverID, dir string) bool {
	clean := strings.TrimSpace(dir)
	if clean == "" {
		return false
	}
	if !a.canOpenInLocalHostShell(serverID) {
		return true
	}
	return isExistingDir(clean)
}

func (a *app) activeTerminalContext(anchorBlk *UIBlock) (cwd, projectID string) {
	targetSID := localServerID
	if anchorBlk != nil {
		targetSID = serverIDForBlock(anchorBlk)
	} else if a.agent.sidebarSearch.selectedProjectID != "" {
		targetSID, _ = splitServerEntityID(a.agent.sidebarSearch.selectedProjectID)
	}
	validDir := func(sid, dir string) bool {
		return a.isValidDirForServer(sid, dir)
	}

	if anchorBlk != nil {
		switch anchorBlk.Kind {
		case blockKindTerminal:
			if v := a.term.views[anchorBlk.ID]; v != nil {
				if dir := strings.TrimSpace(a.terminalLiveCwd(v, anchorBlk)); validDir(targetSID, dir) {
					return dir, anchorBlk.ProjectID
				}
			}
			if dir := strings.TrimSpace(a.terminalBlockCwd(anchorBlk)); validDir(targetSID, dir) {
				return dir, anchorBlk.ProjectID
			}
			if anchorBlk.ProjectID != "" {
				if proj, ok := a.agentFindProject(anchorBlk.ProjectID); ok && validDir(targetSID, proj.RootPath) {
					return proj.RootPath, proj.ID
				}
			}
		case blockKindAgentChat:
			if proj, ok := a.agentPaneProject(anchorBlk); ok {
				pSID, _ := splitServerEntityID(proj.ID)
				if validDir(pSID, proj.RootPath) {
					return proj.RootPath, proj.ID
				}
			}
		case blockKindFilePreview, blockKindExplorer:
			pid := anchorBlk.ProjectID
			if pid == "" && a.layout != nil {
				if win := a.layout.windowContainingBlock(anchorBlk.ID); win != nil {
					if chatBlk := a.primaryChatBlockInWindow(win); chatBlk != nil {
						if proj, ok := a.agentPaneProject(chatBlk); ok {
							pid = proj.ID
						}
					}
				}
			}
			if anchorBlk.Kind == blockKindExplorer {
				if root := strings.TrimSpace(anchorBlk.ExplorerRoot); validDir(targetSID, root) {
					return root, pid
				}
			}
			if p := strings.TrimSpace(anchorBlk.FilePath); p != "" {
				if dir := filepath.Dir(p); validDir(targetSID, dir) {
					return dir, pid
				}
			}
			if pid != "" {
				pSID, _ := splitServerEntityID(pid)
				if proj, ok := a.agentFindProject(pid); ok && validDir(pSID, proj.RootPath) {
					return proj.RootPath, proj.ID
				}
			}
		}
		if !a.canOpenInLocalHostShell(targetSID) {
			return "", anchorBlk.ProjectID
		}
	}
	if a.agent.sidebarSearch.selectedProjectID != "" {
		pSID, _ := splitServerEntityID(a.agent.sidebarSearch.selectedProjectID)
		if proj, ok := a.agentFindProject(a.agent.sidebarSearch.selectedProjectID); ok && validDir(pSID, proj.RootPath) {
			return proj.RootPath, proj.ID
		}
	}
	if !a.canOpenInLocalHostShell(targetSID) {
		return "", ""
	}
	for _, proj := range a.agentUserProjects() {
		pSID, _ := splitServerEntityID(proj.ID)
		if pSID == localServerID && isExistingDir(proj.RootPath) {
			return proj.RootPath, proj.ID
		}
	}
	home, _ := os.UserHomeDir()
	return home, ""
}

func (a *app) terminalLiveCwd(v *terminalBlockView, blk *UIBlock) string {
	var term *paneTerminal
	var info kongproto.SessionInfo
	if a != nil && v != nil {
		a.term.mu.Lock()
		term, info = v.term, v.info
		a.term.mu.Unlock()
	}
	if term != nil {
		if dir := strings.TrimSpace(term.Dir()); dir != "" {
			return dir
		}
	}
	if dir := strings.TrimSpace(info.Cwd); dir != "" {
		return dir
	}
	if dir := strings.TrimSpace(info.InitialCwd); dir != "" {
		return dir
	}
	return strings.TrimSpace(a.terminalBlockCwd(blk))
}

func (a *app) terminalBlockCwd(blk *UIBlock) string {
	if blk == nil {
		return ""
	}
	a.term.cwdMu.Lock()
	cwd := blk.TerminalCwd
	a.term.cwdMu.Unlock()
	return cwd
}

func (a *app) setTerminalBlockCwd(blk *UIBlock, cwd string) {
	if blk == nil {
		return
	}
	a.term.cwdMu.Lock()
	blk.TerminalCwd = cwd
	a.term.cwdMu.Unlock()
}

func (a *app) terminalCreateParamsForServer(serverID, cwd, projectID, agentSessionID string, command []string) kongproto.CreateParams {
	if len(command) == 0 && a.canOpenInLocalHostShell(serverID) {
		switch a.prefs.Terminal.ShellMode {
		case "zsh":
			if runtime.GOOS == "windows" {
				if p, err := exec.LookPath("zsh"); err == nil && p != "" {
					command = []string{p}
				}
			} else {
				command = []string{"/bin/zsh"}
			}
		case "bash":
			if runtime.GOOS == "windows" {
				if p, err := exec.LookPath("bash"); err == nil && p != "" {
					command = []string{p}
				}
			} else {
				command = []string{"/bin/bash"}
			}
		case "powershell":
			if p, err := exec.LookPath("pwsh.exe"); err == nil && p != "" {
				command = []string{p}
			} else if p, err := exec.LookPath("powershell.exe"); err == nil && p != "" {
				command = []string{p}
			}
		case "cmd":
			if p, err := exec.LookPath("cmd.exe"); err == nil && p != "" {
				command = []string{p}
			} else {
				command = []string{"cmd.exe"}
			}
		case "custom":
			if fields := strings.Fields(a.prefs.Terminal.CustomShell); len(fields) > 0 {
				command = fields
			}
		}
	}
	_, rawProjID := splitServerEntityID(projectID)
	_, rawSessID := splitServerEntityID(agentSessionID)
	return kongproto.CreateParams{
		ProjectID:      rawProjID,
		AgentSessionID: rawSessID,
		Cwd:            cwd,
		Command:        command,
		Scrollback:     a.terminalScrollbackBytesFromPrefs(),
		Cursor:         a.prefs.Terminal.CursorStyle,
		NoBlink:        !a.prefs.Terminal.CursorBlink,
	}
}

func (a *app) bindTerminalBlockOwnerFromAnchor(blk *UIBlock, anchorBlk *UIBlock) {
	a.bindAuxiliaryBlockOwnerFromAnchor(blk, anchorBlk)
}

func (a *app) initTerminalBlockContextDefaults(blk *UIBlock, anchorBlk *UIBlock) {
	if blk == nil {
		return
	}
	cwd, pid := a.activeTerminalContext(anchorBlk)
	if strings.TrimSpace(a.terminalBlockCwd(blk)) == "" {
		a.setTerminalBlockCwd(blk, cwd)
	}
	if blk.ProjectID == "" {
		blk.ProjectID = pid
	}
	if sid, _ := splitServerEntityID(blk.ProjectID); sid != localServerID {
		blk.ServerID = sid
	} else if anchorBlk != nil {
		blk.ServerID = serverIDForBlock(anchorBlk)
	}
}

func (a *app) initStandaloneTerminalBlockDefaults(blk *UIBlock, anchorBlk *UIBlock) {
	if blk == nil {
		return
	}
	a.clearAuxiliaryBlockOwner(blk)
	a.initTerminalBlockContextDefaults(blk, anchorBlk)
}

func (a *app) initTerminalBlockDefaults(blk *UIBlock, anchorBlk *UIBlock) {
	if blk == nil {
		return
	}
	a.bindTerminalBlockOwnerFromAnchor(blk, anchorBlk)
	if anchorBlk == nil && blk.AgentSessionID != "" {
		if win := a.ensureLayout().windowContainingBlock(blk.ID); win != nil {
			for _, id := range leafBlockIDsInWindow(win) {
				if chatBlk := a.ensureLayout().Blocks[id]; chatBlk != nil && chatBlk.Kind == blockKindAgentChat && chatBlk.SessionID == blk.AgentSessionID {
					anchorBlk = chatBlk
					break
				}
			}
		}
	}
	a.initTerminalBlockContextDefaults(blk, anchorBlk)
}

func (a *app) openNewTerminalInWorkspace(mode, direction string) string {
	wl := a.ensureLayout()
	win := wl.activeWindow()
	var anchor *UIBlock
	if win != nil {
		anchor = wl.Blocks[win.FocusedBlockID]
	}
	var newID string
	standaloneTab := mode == "tab"
	switch mode {
	case "tab":
		w := wl.addWindow(blockKindTerminal)
		if w != nil {
			newID = w.FocusedBlockID
		}
	case "float":
		newID = wl.addFloatingLayer(blockKindTerminal)
	default:
		if anchor == nil {
			w := wl.addWindow(blockKindTerminal)
			if w != nil {
				newID = w.FocusedBlockID
			}
			standaloneTab = true
		} else {
			if direction == "" {
				direction = "horizontal"
			}
			newID = wl.splitBlock(anchor.ID, direction, blockKindTerminal)
			if a.prefs.Interface.AutoBalance && win != nil {
				for _, l := range win.Layers {
					balanceSplitTree(l.Layout)
				}
			}
		}
	}
	if newID != "" {
		if blk := wl.Blocks[newID]; blk != nil {
			if standaloneTab {
				a.initStandaloneTerminalBlockDefaults(blk, anchor)
			} else {
				a.initTerminalBlockDefaults(blk, anchor)
			}
			v := a.ensureTerminalViewStruct(blk.ID)
			v.pendingFocus = true
		}
		a.recordWorkspaceNav()
		a.invalidateAllWindows()
	}
	return newID
}

func (a *app) ensureTerminalViewStruct(blockID string) *terminalBlockView {
	a.term.mu.Lock()
	defer a.term.mu.Unlock()
	if a.term.views == nil {
		a.term.views = make(map[string]*terminalBlockView)
	}
	v := a.term.views[blockID]
	if v == nil {
		v = &terminalBlockView{blockID: blockID}
		a.term.views[blockID] = v
	}
	return v
}

func newClientTerminalID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "term-" + strconv.FormatInt(time.Now().UnixNano(), 16)
	}
	return "term-" + hex.EncodeToString(b[:])
}

func (a *app) attachTerminalClient(blk *UIBlock, v *terminalBlockView) {
	if blk == nil || v == nil || v.attaching || v.term != nil {
		return
	}
	targetSID := serverIDForBlock(blk)
	blk.ServerID = targetSID
	if strings.TrimSpace(a.terminalBlockCwd(blk)) == "" && a.canOpenInLocalHostShell(targetSID) {
		a.initTerminalBlockDefaults(blk, nil)
		targetSID = serverIDForBlock(blk)
	}

	if !a.hasControlBackendFor(targetSID) {
		v.attaching = false
		v.errMsg = a.msg().RemoteHostNotConnected(a.serverLabel(targetSID))
		return
	}

	a.term.mu.Lock()
	a.term.nextGen++
	gen := a.term.nextGen
	v.attachGen = gen
	v.attaching = true
	v.errMsg = ""
	a.term.mu.Unlock()

	if a.hasControlBackendFor(targetSID) {
		serverGen := a.serverGenFor(targetSID)
		_, existingRawID := splitServerEntityID(blk.TerminalID)
		hadExistingID := existingRawID != ""
		if !hadExistingID {
			existingRawID = newClientTerminalID()
			blk.TerminalID = qualifyServerEntityID(targetSID, existingRawID)
		}
		a.term.mu.Lock()
		v.terminalID = blk.TerminalID
		a.term.mu.Unlock()
		params := a.terminalCreateParamsForServer(targetSID, a.terminalBlockCwd(blk), blk.ProjectID, blk.AgentSessionID, blk.TerminalCommand)
		params.ID = existingRawID
		blockID := blk.ID

		go func(tryGet bool, rawID string) {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()

			var info kongproto.SessionInfo
			var err error
			if tryGet {
				_, err = a.callServerNode(ctx, targetSID, "terminal.get", map[string]string{"terminal_id": rawID}, &info)
				if err != nil {
					tryGet = false
				}
			}
			if !tryGet {
				_, err = a.callServerNode(ctx, targetSID, "terminal.create", params, &info)
				if err != nil {
					a.agentRunOnMain(func() {
						a.finishTerminalAttachError(targetSID, blockID, gen, serverGen, err)
					})
					return
				}
			}

			rawTermID := info.ID
			qualifiedInfo := qualifySingleTerminalInfo(targetSID, info)
			onMeta := func(meta kongproto.SessionInfo) {
				qMeta := qualifySingleTerminalInfo(targetSID, meta)
				a.agentRunOnMain(func() {
					a.applyTerminalMeta(blockID, qMeta)
				})
			}
			streamCli := a.activeKongdClient()
			if streamCli == nil {
				a.agentRunOnMain(func() {
					a.finishTerminalAttachError(targetSID, blockID, gen, serverGen, hostNotConnectedError{serverID: targetSID})
				})
				return
			}
			conn, err := streamCli.DialNodeTerminalStream(context.Background(), a.targetNodeID(targetSID), rawTermID, onMeta)
			if err != nil {
				a.agentRunOnMain(func() {
					if curBlk, _, _ := a.findTerminalBlock(blockID); curBlk == nil {
						a.closeTerminalBackendSession(qualifiedInfo.ID, true)
						return
					}
					a.finishTerminalAttachError(targetSID, blockID, gen, serverGen, err)
				})
				return
			}
			a.agentRunOnMain(func() {
				if a.serverGenFor(targetSID) != serverGen {
					_ = conn.Close()
					return
				}
				a.bindTerminalConn(blockID, gen, conn, qualifiedInfo, true)
			})
		}(hadExistingID, existingRawID)
		return
	}

	// Stateless client never spawns an in-process PTY service; terminals run on kongd.
	v.attaching = false
	v.errMsg = a.msg().TerminalConnecting()
}

func (a *app) finishTerminalAttachError(serverID, blockID string, gen, serverGen uint64, err error) {
	if a.serverGenFor(serverID) != serverGen {
		return
	}
	a.term.mu.Lock()
	v := a.term.views[blockID]
	if v == nil || v.attachGen != gen {
		a.term.mu.Unlock()
		return
	}
	v.attaching = false
	v.errMsg = err.Error()
	a.term.mu.Unlock()
	a.invalidateAllWindows()
}
