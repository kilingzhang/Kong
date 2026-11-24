package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/sfsymbols"
	"github.com/egoist/mygo/ui"

	"kong/internal/termsvc"
	"kong/locales"
)

const chatSlotPlaceholder = "__chat_slot__"

var terminalClearIcon = iconRef{
	symbol:     "eraser",
	weight:     sfsymbols.Medium,
	actionSize: 15,
	svg: ui.MustParseSVG([]byte(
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

type localTerminalService interface {
	Create(termsvc.CreateParams) (termsvc.SessionInfo, error)
	Get(string) (termsvc.SessionInfo, bool)
	AttachInMemory(string, func(termsvc.SessionInfo)) (*termsvc.StreamConn, termsvc.SessionInfo, error)
	Clear(string) (bool, error)
	Restart(termsvc.RestartParams) (termsvc.SessionInfo, error)
	BindAgentSession(string, string) (termsvc.SessionInfo, error)
	CloseByAgentSession(string) int
	CloseSession(string) bool
	Close() error
}

type terminalRuntime struct {
	mu       sync.Mutex
	cwdMu    sync.Mutex
	localSvc localTerminalService
	sessions map[string]termsvc.SessionInfo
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
	conn         *termsvc.StreamConn
	viewHandle   ui.Handle
	info         termsvc.SessionInfo
	hasInfo      bool
	errMsg       string
	unreadBell   bool
	lastBellSeq  uint64
	pendingFocus bool
	hoverFocused bool
	exitApplied  bool

	surfaceSized   bool
	surfaceSizedAt time.Time // wall-clock time when surface first sized
	pendingInput   string
	pendingSubmit  bool
	pendingStale   string
	lastStagedCmd  string
	lastStagedAt   time.Time
	focusBind      bool

	findOpen         bool
	findQuery        string
	findHandle       ui.Handle
	findPendingFocus bool
	findStatus       paneTerminalSearchStatus

	appliedStruct  terminalAppliedStructuralOpts
	attachedRemote bool
	touchBarState  terminalTouchState
}

func newTerminalRuntime() terminalRuntime {
	return terminalRuntime{
		sessions:       make(map[string]termsvc.SessionInfo),
		views:          make(map[string]*terminalBlockView),
		sessionLayouts: make(map[string]*sessionPaneLayout),
	}
}

func (a *app) shutdownTerminals() {
	a.term.mu.Lock()
	views := a.term.views
	a.term.views = make(map[string]*terminalBlockView)
	a.term.sessionLayouts = make(map[string]*sessionPaneLayout)
	svc := a.term.localSvc
	a.term.localSvc = nil
	a.term.sessions = make(map[string]termsvc.SessionInfo)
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
	if svc != nil {
		_ = svc.Close()
	}
}

// detachTerminalBlockView closes client-side VT/stream handles when parking a
// session's terminal without terminating its persistent PTY in kongd/localSvc.
func (a *app) detachTerminalBlockView(blockID string) {
	a.term.mu.Lock()
	a.term.nextGen++
	v := a.term.views[blockID]
	var term *paneTerminal
	var conn *termsvc.StreamConn
	if v != nil {
		v.attachGen = a.term.nextGen
		v.attaching = false
		v.hoverFocused = false
		v.surfaceSized = false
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
	return ids
}

func (a *app) closeTerminalBackendSession(terminalID string, remote bool) {
	if terminalID == "" {
		return
	}
	sid, rawID := splitServerEntityID(terminalID)
	if sid != localServerID {
		if client := a.serverClientFor(sid); client != nil {
			go func(id string) {
				ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
				defer cancel()
				_, _ = client.Call(ctx, "terminal.close", map[string]string{"terminal_id": id}, nil)
			}(rawID)
		}
		return
	}
	if (remote || (a.server.connected && a.server.client != nil)) && a.server.connected && a.server.client != nil {
		client := a.server.client
		go func(id string) {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			_, _ = client.Call(ctx, "terminal.close", map[string]string{"terminal_id": id}, nil)
		}(rawID)
		return
	}
	a.term.mu.Lock()
	svc := a.term.localSvc
	a.term.mu.Unlock()
	if svc != nil {
		_ = svc.CloseSession(rawID)
	}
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
		attachedRemote = v.attachedRemote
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
	if a.shouldUseRemoteFS(serverID) {
		return true
	}
	return isExistingDir(clean)
}

func (a *app) activeTerminalContext(anchorBlk *UIBlock) (cwd, projectID string) {
	targetSID := localServerID
	if anchorBlk != nil {
		targetSID = serverIDForBlock(anchorBlk)
	} else if a.agent.selectedProjectID != "" {
		targetSID, _ = splitServerEntityID(a.agent.selectedProjectID)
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
		if a.shouldUseRemoteFS(targetSID) {
			return "", anchorBlk.ProjectID
		}
	}
	if a.agent.selectedProjectID != "" {
		pSID, _ := splitServerEntityID(a.agent.selectedProjectID)
		if proj, ok := a.agentFindProject(a.agent.selectedProjectID); ok && validDir(pSID, proj.RootPath) {
			return proj.RootPath, proj.ID
		}
	}
	if a.shouldUseRemoteFS(targetSID) {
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
	var info termsvc.SessionInfo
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

func (a *app) terminalCreateParams(cwd, projectID, agentSessionID string, command []string) termsvc.CreateParams {
	return a.terminalCreateParamsForServer(localServerID, cwd, projectID, agentSessionID, command)
}

func (a *app) terminalCreateParamsForServer(serverID, cwd, projectID, agentSessionID string, command []string) termsvc.CreateParams {
	if len(command) == 0 && !a.shouldUseRemoteFS(serverID) {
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
	return termsvc.CreateParams{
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
	if platformDesktop && strings.TrimSpace(a.terminalBlockCwd(blk)) == "" && !a.shouldUseRemoteFS(targetSID) {
		a.initTerminalBlockDefaults(blk, nil)
		targetSID = serverIDForBlock(blk)
	}

	client := a.serverClientFor(targetSID)
	if (targetSID != localServerID || !platformDesktop) && client == nil {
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

	if client != nil {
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

			var info termsvc.SessionInfo
			var err error
			if tryGet {
				_, err = client.Call(ctx, "terminal.get", map[string]string{"terminal_id": rawID}, &info)
				if err != nil {
					tryGet = false
				}
			}
			if !tryGet {
				_, err = client.Call(ctx, "terminal.create", params, &info)
				if err != nil {
					a.agentRunOnMain(func() {
						a.finishTerminalAttachError(targetSID, blockID, gen, serverGen, err)
					})
					return
				}
			}

			rawTermID := info.ID
			qualifiedInfo := qualifySingleTerminalInfo(targetSID, info)
			onMeta := func(meta termsvc.SessionInfo) {
				qMeta := qualifySingleTerminalInfo(targetSID, meta)
				a.agentRunOnMain(func() {
					a.applyTerminalMeta(blockID, qMeta)
				})
			}
			conn, err := client.DialTerminalStream(context.Background(), rawTermID, onMeta)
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

	svc := a.ensureLocalTerminalService()
	if svc == nil {
		v.attaching = false
		v.errMsg = a.msg().TerminalConnecting()
		return
	}
	var info termsvc.SessionInfo
	var err error
	if blk.TerminalID != "" {
		var ok bool
		info, ok = svc.Get(blk.TerminalID)
		if !ok {
			blk.TerminalID = ""
		}
	}
	if blk.TerminalID == "" {
		info, err = svc.Create(a.terminalCreateParams(a.terminalBlockCwd(blk), blk.ProjectID, blk.AgentSessionID, blk.TerminalCommand))
		if err != nil {
			v.attaching = false
			v.errMsg = err.Error()
			return
		}
		blk.TerminalID = info.ID
	}
	blockID := blk.ID
	conn, meta, err := svc.AttachInMemory(info.ID, func(m termsvc.SessionInfo) {
		a.agentRunOnMain(func() {
			a.applyTerminalMeta(blockID, m)
		})
	})
	if err != nil {
		v.attaching = false
		v.errMsg = err.Error()
		return
	}
	a.bindTerminalConn(blockID, gen, conn, meta, false)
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

func (a *app) bindTerminalConn(blockID string, gen uint64, conn *termsvc.StreamConn, info termsvc.SessionInfo, remote bool) {
	blk, _, stash := a.findTerminalBlock(blockID)
	a.term.mu.Lock()
	v := a.term.views[blockID]
	if blk == nil || v == nil {
		a.term.mu.Unlock()
		_ = conn.Close()
		if blk == nil {
			a.closeTerminalBackendSession(info.ID, remote)
		}
		return
	}
	blk.TerminalID = info.ID
	if strings.TrimSpace(info.Cwd) != "" {
		a.setTerminalBlockCwd(blk, info.Cwd)
	}
	if info.ProjectID != "" {
		blk.ProjectID = info.ProjectID
	}
	needSyncAgentSess := blk.AgentSessionID != "" && info.AgentSessionID != blk.AgentSessionID
	if info.AgentSessionID != "" && blk.AgentSessionID == "" {
		blk.AgentSessionID = info.AgentSessionID
	}

	// If this block was parked into a session stash while connect was in flight,
	// save its TerminalID & metadata and drop the client stream with zero background redraws.
	if stash != nil {
		v.terminalID = info.ID
		v.info = info
		v.hasInfo = true
		v.lastBellSeq = info.BellSeq
		v.attaching = false
		v.errMsg = ""
		v.attachedRemote = remote
		a.term.sessions[info.ID] = info
		a.term.mu.Unlock()
		_ = conn.Close()
		if needSyncAgentSess {
			a.bindTerminalAgentSession(info.ID, blk.AgentSessionID, remote)
		}
		return
	}
	if v.attachGen != gen {
		a.term.mu.Unlock()
		_ = conn.Close()
		return
	}
	a.term.mu.Unlock()

	term, structOpts, err := a.newClientTerminal(blockID, conn, info.ID, remote)
	if err != nil {
		_ = conn.Close()
		v.attaching = false
		v.errMsg = err.Error()
		a.invalidateAllWindows()
		return
	}
	conn.BindTerminal(term)

	a.term.mu.Lock()
	if cur := a.term.views[blockID]; cur == nil || cur.attachGen != gen {
		a.term.mu.Unlock()
		_ = term.Close()
		_ = conn.Close()
		return
	}
	if v.term != nil {
		_ = v.term.Close()
	}
	if v.conn != nil {
		_ = v.conn.Close()
	}
	v.term = term
	a.startPlatformTerminal(blockID, term)
	v.conn = conn
	v.terminalID = info.ID
	v.info = info
	v.hasInfo = true
	v.lastBellSeq = info.BellSeq
	v.attaching = false
	v.errMsg = ""
	v.attachedRemote = remote
	v.appliedStruct = structOpts
	a.term.sessions[info.ID] = info
	a.term.mu.Unlock()

	if needSyncAgentSess {
		a.bindTerminalAgentSession(info.ID, blk.AgentSessionID, remote)
	}
	if v.findOpen && strings.TrimSpace(v.findQuery) != "" {
		term.Search(v.findQuery)
	}
	a.invalidateAllWindows()
}

func (a *app) reattachTerminalView(blockID string, v *terminalBlockView) {
	if v == nil {
		return
	}
	if v.term != nil {
		_ = v.term.Close()
		v.term = nil
	}
	if v.conn != nil {
		_ = v.conn.Close()
		v.conn = nil
	}
	v.attaching = false
	v.surfaceSized = false
	if a.layout != nil {
		if blk := a.layout.Blocks[blockID]; blk != nil {
			a.attachTerminalClient(blk, v)
		}
	}
}

func (a *app) clearTerminalBlock(blockID, terminalID string, remote bool) {
	v := a.term.views[blockID]
	if terminalID == "" && v != nil {
		terminalID = v.terminalID
	}
	if terminalID == "" {
		return
	}
	if v != nil && v.conn != nil {
		_ = v.conn.ClearScreen()
	}
	sid, rawID := splitServerEntityID(terminalID)
	if sid != localServerID {
		if client := a.serverClientFor(sid); client != nil {
			go func(id string) {
				ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
				defer cancel()
				_, _ = client.Call(ctx, "terminal.clear", map[string]string{"terminal_id": id}, nil)
			}(rawID)
		}
		return
	}
	if remote && a.server.connected && a.server.client != nil {
		client := a.server.client
		go func(id string) {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			_, _ = client.Call(ctx, "terminal.clear", map[string]string{"terminal_id": id}, nil)
		}(rawID)
		return
	}
	a.term.mu.Lock()
	svc := a.term.localSvc
	a.term.mu.Unlock()
	if svc != nil {
		_, _ = svc.Clear(rawID)
	}
}

func (a *app) restartTerminalBlock(blockID string) {
	if a.layout == nil {
		return
	}
	blk := a.layout.Blocks[blockID]
	if blk == nil || blk.Kind != blockKindTerminal {
		return
	}
	v := a.term.views[blockID]
	if v == nil {
		v = a.ensureTerminalViewStruct(blockID)
	}
	v.exitApplied = false
	v.errMsg = ""
	v.unreadBell = false
	v.surfaceSized = false

	targetSID := serverIDForBlock(blk)
	cwd := a.terminalLiveCwd(v, blk)
	if cwd == "" {
		cwd, _ = a.activeTerminalContext(blk)
	}
	_, rawTermID := splitServerEntityID(blk.TerminalID)
	params := termsvc.RestartParams{
		TerminalID: rawTermID,
		Cwd:        cwd,
		Command:    a.terminalCreateParamsForServer(targetSID, cwd, blk.ProjectID, blk.AgentSessionID, blk.TerminalCommand).Command,
	}

	client := a.serverClientFor(targetSID)
	if (v.attachedRemote || targetSID != localServerID) && client != nil && rawTermID != "" {
		serverGen := a.serverGenFor(targetSID)
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			var info termsvc.SessionInfo
			_, err := client.Call(ctx, "terminal.restart", params, &info)
			qInfo := qualifySingleTerminalInfo(targetSID, info)
			a.agentRunOnMain(func() {
				if a.serverGenFor(targetSID) != serverGen {
					return
				}
				if err != nil {
					v.errMsg = err.Error()
					a.invalidateAllWindows()
					return
				}
				a.applyTerminalMeta(blockID, qInfo)
				v.pendingFocus = true
				a.invalidateAllWindows()
			})
		}()
		return
	}
	if targetSID != localServerID {
		blk.TerminalID = ""
		a.reattachTerminalView(blockID, v)
		v.pendingFocus = true
		a.invalidateAllWindows()
		return
	}

	svc := a.ensureLocalTerminalService()
	if svc == nil {
		return
	}
	if params.TerminalID != "" {
		if info, err := svc.Restart(params); err == nil {
			a.applyTerminalMeta(blockID, info)
			v.pendingFocus = true
			a.invalidateAllWindows()
			return
		}
	}
	blk.TerminalID = ""
	a.reattachTerminalView(blockID, v)
	v.pendingFocus = true
	a.invalidateAllWindows()
}

func (a *app) openTerminalLink(blockID, link string) bool {
	var blk *UIBlock
	if a.layout != nil {
		blk = a.layout.Blocks[blockID]
	}
	v := a.term.views[blockID]
	baseDir := ""
	if v != nil {
		baseDir = a.terminalLiveCwd(v, blk)
	}
	if baseDir == "" && blk != nil {
		baseDir = a.terminalBlockCwd(blk)
	}
	target, ok := parseFilePreviewTarget(link, baseDir)
	if !ok {
		return false
	}
	a.openFilePreviewFromBlock(blockID, baseDir, target)
	return true
}

func (a *app) applyTerminalTitle(blockID, title string) {
	title = strings.TrimSpace(title)
	if title == "" {
		return
	}
	a.term.mu.Lock()
	v := a.term.views[blockID]
	changed := v != nil && v.info.Title != title
	if v != nil {
		v.info.Title = title
		v.hasInfo = true
	}
	a.term.mu.Unlock()
	if changed {
		a.invalidateAllWindows()
	}
}

func (a *app) applyTerminalMeta(blockID string, info termsvc.SessionInfo) {
	a.term.mu.Lock()
	v := a.term.views[blockID]
	if a.term.sessions == nil {
		a.term.sessions = make(map[string]termsvc.SessionInfo)
	}
	a.term.sessions[info.ID] = info
	if v != nil {
		wasExited := v.hasInfo && v.info.Exited
		v.info = info
		v.hasInfo = true
		if info.Exited && !wasExited {
			a.term.mu.Unlock()
			a.maybeApplyTerminalExitBehavior(blockID, info.ExitCode)
			a.invalidateAllWindows()
			return
		}
		if !info.Exited {
			v.exitApplied = false
		}
	}
	a.term.mu.Unlock()
	if blk, _, _ := a.findTerminalBlock(blockID); blk != nil && strings.TrimSpace(info.Cwd) != "" {
		a.setTerminalBlockCwd(blk, info.Cwd)
	}
	a.invalidateAllWindows()
}

func (a *app) applyTerminalSessionIndex(list []termsvc.SessionInfo) {
	a.term.mu.Lock()
	next := make(map[string]termsvc.SessionInfo, len(list)+len(a.term.sessions))
	for k, existing := range a.term.sessions {
		if strings.HasPrefix(k, "@") {
			next[k] = existing
		}
	}
	for _, info := range list {
		next[info.ID] = info
	}
	a.term.sessions = next
	var liveCwds []struct {
		blockID string
		cwd     string
	}
	for blockID, v := range a.term.views {
		if v == nil || v.terminalID == "" {
			continue
		}
		if info, ok := next[v.terminalID]; ok {
			v.info = info
			v.hasInfo = true
			if strings.TrimSpace(info.Cwd) != "" {
				liveCwds = append(liveCwds, struct {
					blockID string
					cwd     string
				}{blockID: blockID, cwd: info.Cwd})
			}
		}
	}
	a.term.mu.Unlock()
	for _, item := range liveCwds {
		if blk, _, _ := a.findTerminalBlock(item.blockID); blk != nil {
			a.setTerminalBlockCwd(blk, item.cwd)
		}
	}
	a.invalidateAllWindows()
}

func (a *app) isTerminalBlockFocusedAndActive(blockID string) bool {
	if a.layout == nil {
		return false
	}
	win := a.layout.activeWindow()
	if win == nil || win.FocusedBlockID != blockID || a.layout.Blocks[blockID] == nil {
		return false
	}
	if a.win == nil {
		return true
	}
	return mygo.FocusedWindow() == a.win && !a.windowMinimized
}

func (a *app) focusTerminalBySessionID(terminalID string) {
	if terminalID == "" || a.layout == nil {
		return
	}
	focusInWindows := func() bool {
		for _, w := range a.layout.Windows {
			for _, l := range w.Layers {
				var ids []string
				collectLeafBlockIDs(l.Layout, &ids)
				for _, id := range ids {
					if blk := a.layout.Blocks[id]; blk != nil && blk.Kind == blockKindTerminal && blk.TerminalID == terminalID {
						a.layout.ActiveWindowID = w.ID
						l.Minimized = false
						w.FocusedBlockID = id
						if v := a.term.views[id]; v != nil {
							v.unreadBell = false
							v.pendingFocus = true
						}
						a.invalidateAllWindows()
						return true
					}
				}
			}
		}
		return false
	}
	if focusInWindows() {
		return
	}
	var agentSessionID string
	var draftChatID, draftProjID string
	for key, st := range a.term.sessionLayouts {
		if st == nil {
			continue
		}
		for _, blk := range st.Blocks {
			if blk != nil && blk.Kind == blockKindTerminal && blk.TerminalID == terminalID {
				if blk.AgentSessionID != "" {
					agentSessionID = blk.AgentSessionID
				} else if rest, ok := strings.CutPrefix(key, "draft:"); ok {
					if parts := strings.SplitN(rest, ":", 2); len(parts) == 2 {
						draftChatID = parts[0]
						draftProjID = parts[1]
					}
				}
				break
			}
		}
		if agentSessionID != "" || draftChatID != "" {
			break
		}
	}
	if agentSessionID == "" {
		a.term.mu.Lock()
		if info, ok := a.term.sessions[terminalID]; ok && info.AgentSessionID != "" {
			agentSessionID = info.AgentSessionID
		}
		a.term.mu.Unlock()
	}
	if agentSessionID != "" {
		a.bindActivePaneToSession(agentSessionID)
		_ = focusInWindows()
		return
	}
	if draftChatID != "" {
		if chatBlk := a.layout.Blocks[draftChatID]; chatBlk != nil && chatBlk.Kind == blockKindAgentChat {
			if win := a.layout.windowContainingBlock(draftChatID); win != nil {
				a.layout.ActiveWindowID = win.ID
			}
			a.switchChatBlockToDraft(chatBlk, draftProjID)
			_ = focusInWindows()
		}
	}
}

func (a *app) handleTerminalEvent(ev termsvc.Event) {
	if ev.TerminalID == "" {
		return
	}
	matchingBlocks := a.matchingTerminalBlockIDs(ev.TerminalID)

	a.term.mu.Lock()
	info := a.term.sessions[ev.TerminalID]
	info.ID = ev.TerminalID
	switch ev.Kind {
	case "title":
		info.Title = ev.Title
	case "cwd":
		info.Cwd = ev.Cwd
	case "bell":
		info.BellSeq++
	case "exited":
		info.Exited = true
		info.ExitCode = ev.ExitCode
	}
	a.term.sessions[ev.TerminalID] = info
	for _, bid := range matchingBlocks {
		if v := a.term.views[bid]; v != nil {
			v.info = info
			v.hasInfo = true
			if ev.Kind == "bell" && !a.isTerminalBlockFocusedAndActive(bid) {
				v.unreadBell = true
			}
		}
	}
	a.term.mu.Unlock()
	if ev.Kind == "cwd" && strings.TrimSpace(ev.Cwd) != "" {
		for _, bid := range matchingBlocks {
			if blk, _, _ := a.findTerminalBlock(bid); blk != nil {
				a.setTerminalBlockCwd(blk, ev.Cwd)
			}
		}
	}

	tx := a.msg()
	sessTitle := strings.TrimSpace(info.Title)
	if sessTitle == "" {
		sessTitle = tx.TerminalPaneTitle()
	}

	switch ev.Kind {
	case "bell":
		if a.prefs.Notifications.Terminal && a.prefs.Notifications.Done.Enabled {
			anyFocused := false
			for _, bid := range matchingBlocks {
				if a.isTerminalBlockFocusedAndActive(bid) {
					anyFocused = true
					break
				}
			}
			if !anyFocused {
				tid := ev.TerminalID
				a.HandleActivity(ActivityEvent{
					ID:          "term-bell-" + tid,
					Title:       sessTitle,
					Body:        tx.TerminalBellNotice(),
					Status:      "done",
					ActionLabel: tx.TerminalOpenAction(),
					OnAction:    func() { a.focusTerminalBySessionID(tid) },
				})
			}
		}
	case "notify":
		if a.prefs.Notifications.Terminal && a.prefs.Notifications.Done.Enabled {
			tid := ev.TerminalID
			title := strings.TrimSpace(ev.Title)
			if title == "" {
				title = sessTitle
			}
			a.HandleActivity(ActivityEvent{
				ID:          "term-notify-" + tid,
				Title:       title,
				Body:        strings.TrimSpace(ev.Body),
				Status:      "done",
				ActionLabel: tx.TerminalOpenAction(),
				OnAction:    func() { a.focusTerminalBySessionID(tid) },
			})
		}
	case "exited":
		for _, bid := range matchingBlocks {
			a.maybeApplyTerminalExitBehavior(bid, ev.ExitCode)
		}
	}
	a.invalidateAllWindows()
}

func (a *app) maybeApplyTerminalExitBehavior(blockID string, exitCode int) {
	v := a.term.views[blockID]
	if v == nil || v.exitApplied {
		return
	}
	shouldClose := false
	switch a.prefs.Terminal.ExitBehavior {
	case "close-always":
		shouldClose = true
	case "close-clean":
		shouldClose = exitCode == 0
	}
	if !shouldClose || a.layout == nil {
		return
	}
	v.exitApplied = true
	if a.layout.Blocks[blockID] != nil {
		if win := a.layout.windowContainingBlock(blockID); win != nil && win.ID == a.layout.ActiveWindowID {
			if a.layout.closeBlock(blockID) {
				a.recordWorkspaceNav()
				a.invalidateAllWindows()
			}
			return
		}
	}
	_, stashKey, stash := a.findTerminalBlock(blockID)
	if stash != nil {
		a.removeStashedPane(stashKey, stash, blockID)
	}
}

func (a *app) onTerminalServerConnected(list []termsvc.SessionInfo) {
	a.applyTerminalSessionIndex(list)
	var toReattach []struct {
		id string
		v  *terminalBlockView
	}
	a.term.mu.Lock()
	for id, v := range a.term.views {
		if v == nil || a.layout == nil {
			continue
		}
		blk := a.layout.Blocks[id]
		if blk == nil || serverIDForBlock(blk) != localServerID {
			continue
		}
		if v.attachedRemote || v.term == nil {
			toReattach = append(toReattach, struct {
				id string
				v  *terminalBlockView
			}{id: id, v: v})
		}
	}
	a.term.mu.Unlock()
	for _, item := range toReattach {
		a.reattachTerminalView(item.id, item.v)
	}
	a.reconcileServerSessionTerminals(list)
}

func (a *app) onTerminalServerDisconnected() {
	var localViewIDs map[string]bool
	if a.layout != nil {
		localViewIDs = make(map[string]bool)
		for id, blk := range a.layout.Blocks {
			if blk != nil && serverIDForBlock(blk) != localServerID {
				localViewIDs[id] = false
			}
		}
		for _, st := range a.term.sessionLayouts {
			if st == nil {
				continue
			}
			for id, blk := range st.Blocks {
				if blk != nil && serverIDForBlock(blk) != localServerID {
					localViewIDs[id] = false
				}
			}
		}
	}
	a.term.mu.Lock()
	for id, v := range a.term.views {
		if v == nil || !v.attachedRemote {
			continue
		}
		if keepAlive, found := localViewIDs[id]; found && !keepAlive {
			continue
		}
		v.attachGen++
		v.attaching = false
		if v.term != nil {
			_ = v.term.Close()
			v.term = nil
		}
		if v.conn != nil {
			_ = v.conn.Close()
			v.conn = nil
		}
	}
	a.term.mu.Unlock()
}

func (a *app) handleTerminalServerEvent(evType string, data json.RawMessage) {
	switch evType {
	case "terminal_index_changed":
		var payload struct {
			Terminals []termsvc.SessionInfo `json:"terminals"`
		}
		if json.Unmarshal(data, &payload) == nil {
			a.applyTerminalSessionIndex(payload.Terminals)
		}
	case "terminal_event":
		var ev termsvc.Event
		if json.Unmarshal(data, &ev) == nil {
			a.handleTerminalEvent(ev)
		}
	}
}

func formatTerminalShortCwd(cwd string) string {
	return displayHomePath(cwd)
}

func (a *app) terminalBlockTitle(tx locales.Messages, blk *UIBlock) string {
	if blk == nil {
		return tx.TerminalPaneTitle()
	}
	var term *paneTerminal
	var info termsvc.SessionInfo
	var hasInfo bool
	a.term.mu.Lock()
	if v := a.term.views[blk.ID]; v != nil {
		term, info, hasInfo = v.term, v.info, v.hasInfo
	}
	sessionInfo, hasSessionInfo := a.term.sessions[blk.TerminalID]
	a.term.mu.Unlock()

	if term != nil {
		if title := strings.TrimSpace(term.Title()); title != "" {
			return title
		}
	}
	if hasInfo {
		if title := strings.TrimSpace(info.Title); title != "" {
			return title
		}
		if cwd := formatTerminalShortCwd(a.terminalLiveCwd(nil, blk)); cwd != "" {
			if dir := strings.TrimSpace(info.Cwd); dir != "" {
				return filepath.Base(dir)
			}
			if dir := strings.TrimSpace(info.InitialCwd); dir != "" {
				return filepath.Base(dir)
			}
			if base := filepath.Base(cwd); base != "" {
				return base
			}
		}
	}
	if blk.TerminalID != "" && hasSessionInfo {
		if title := strings.TrimSpace(sessionInfo.Title); title != "" {
			return title
		}
	}
	if cwd := strings.TrimSpace(a.terminalBlockCwd(blk)); cwd != "" {
		return filepath.Base(cwd)
	}
	return tx.TerminalPaneTitle()
}

func (a *app) openTerminalFind(blockID string) bool {
	if a.layout == nil {
		return false
	}
	blk := a.layout.Blocks[blockID]
	if blk == nil || blk.Kind != blockKindTerminal {
		return false
	}
	v := a.ensureTerminalViewStruct(blockID)
	v.findOpen = true
	v.findPendingFocus = true
	if v.term != nil && v.findQuery != "" {
		v.term.Search(v.findQuery)
	}
	a.invalidateAllWindows()
	return true
}

func (a *app) closeTerminalFind(blockID string) {
	v := a.term.views[blockID]
	if v == nil {
		return
	}
	v.findOpen = false
	v.findPendingFocus = false
	if v.term != nil {
		v.term.EndSearch()
	}
	v.findStatus = paneTerminalSearchStatus{}
	v.pendingFocus = true
	a.invalidateAllWindows()
}

func (a *app) activeTerminalBlock() (*UIBlock, *terminalBlockView) {
	if a.layout == nil {
		return nil, nil
	}
	win := a.layout.activeWindow()
	if win == nil {
		return nil, nil
	}
	blk := a.layout.Blocks[win.FocusedBlockID]
	if blk == nil || blk.Kind != blockKindTerminal {
		return nil, nil
	}
	return blk, a.term.views[blk.ID]
}

func (a *app) renderTerminalBlock(c *ui.Context, t *ui.Theme, p uiPalette, m UIMetrics, blk *UIBlock, fadeContent bool) {
	tx := a.tx(c)
	v := a.ensureTerminalViewStruct(blk.ID)
	a.term.mu.Lock()
	termInfo, termHasInfo := v.info, v.hasInfo
	a.term.mu.Unlock()
	if v.term == nil && !v.attaching && v.errMsg == "" {
		a.attachTerminalClient(blk, v)
	}

	if a.isTerminalBlockFocusedAndActive(blk.ID) {
		v.unreadBell = false
	}

	root := ui.Column(c.Key("term-root-" + blk.ID)).Grow(1).MinHeight(0).MinWidth(0)
	if fadeContent {
		root.Opacity(0.68)
	}

	root.Children(func() {
		area := ui.Box(c.Key("term-area-" + blk.ID)).Grow(1).MinHeight(0).FillWidth().Clip()
		if a.resolvedShellDark(t.Dark) != t.Dark {
			lightTh, darkTh := a.resolvedTerminalThemes()
			if a.resolvedShellDark(t.Dark) {
				area.Background(darkTh.Background)
			} else {
				area.Background(lightTh.Background)
			}
		}
		if a.prefs.Interface.FocusMouse && area.Hovered() && !v.hoverFocused {
			v.hoverFocused = true
			if a.layout != nil {
				if win := a.layout.activeWindow(); win != nil && win.FocusedBlockID != blk.ID {
					win.FocusedBlockID = blk.ID
					v.unreadBell = false
					v.pendingFocus = true
				}
			}
		} else if !area.Hovered() {
			v.hoverFocused = false
		}

		area.Children(func() {
			switch {
			case v.term != nil:
				termEl := a.renderTerminalSurface(c.Key("term-view-"+blk.ID), p, v)
				wallNow := time.Now()
				if !v.surfaceSized {
					v.surfaceSized = true
					v.surfaceSizedAt = wallNow
				}
				if v.pendingFocus {
					v.pendingFocus = false
					v.viewHandle.Focus(c)
				}
				if v.pendingInput != "" && !(termHasInfo && termInfo.Exited) {
					waited := wallNow.Sub(v.surfaceSizedAt)
					if waited >= 25*time.Millisecond && terminalReadyForStagedInput(v.term, termInfo.Shell, v.pendingStale, waited) {
						staged := v.pendingInput
						submit := v.pendingSubmit
						v.pendingInput = ""
						v.pendingSubmit = false
						v.pendingStale = ""
						v.term.Paste(staged)
						if submit {
							v.term.Send([]byte("\r"))
						}
						v.viewHandle.Focus(c)
					} else {
						c.After(30 * time.Millisecond)
					}
				}
				if termEl.Pressed() {
					v.unreadBell = false
					v.viewHandle.Focus(c)
				}
				if v.findOpen {
					a.renderTerminalFindOverlay(c, p, m, tx, blk.ID, v)
				}
			case v.errMsg != "":
				ui.Column(c.Key("term-err-" + blk.ID)).Fill().Center().Padding(24).Gap(10).Selectable().Children(func() {
					terminalIcon.standardView(c, p.Muted)
					ui.Text(c, tx.TerminalErrorTitle()).FontSize(14).FontWeight(600).TextColor(p.Text)
					ui.Text(c, displayHomeText(v.errMsg)).FontSize(12).TextColor(p.Muted).TextAlign(ui.Center)
					ui.Button(c.Key("term-retry-"+blk.ID), tx.TerminalRestartButton()).Height(28).Padding(0, 14).Radius(7).
						OnClick(func() {
							v.errMsg = ""
							a.reattachTerminalView(blk.ID, v)
						})
				})
			default:
				ui.Column(c.Key("term-loading-" + blk.ID)).Fill().Center().Gap(8).Children(func() {
					terminalIcon.standardView(c, p.Muted)
					ui.Text(c, tx.TerminalConnecting()).FontSize(13).TextColor(p.Muted)
				})
			}
		})

		if termHasInfo && termInfo.Exited {
			a.renderTerminalExitedStrip(c, t, p, m, tx, blk, termInfo)
		}
		if platformDesktop && (!a.isDesktopPlatform() || a.useTouchUI(c)) && v.term != nil {
			a.renderSimulatedMobileTerminalTouchBar(c, p, v)
		}
	})
}

func (a *app) renderTerminalFindOverlay(c *ui.Context, p uiPalette, _ UIMetrics, tx locales.Messages, blockID string, v *terminalBlockView) {
	status := v.findStatus
	if v.term != nil {
		status = v.term.SearchStatus()
		v.findStatus = status
	}

	bar := ui.Row(c.Key("term-find-bar-"+blockID)).
		Absolute().Top(10).Right(12).
		Height(34).Padding(0, 8, 0, 10).Gap(6).
		AlignItems(ui.Center).Radius(9).
		Background(p.SurfaceRaised).Border(1, p.BorderStrong)

	bar.Children(func() {
		searchIcon.standardView(c, p.Muted).Shrink(0)
		in := ui.TextInputBase(c.Key("term-find-input-"+blockID), &v.findQuery).
			Bind(&v.findHandle).
			Width(170).FontSize(12.5).
			TextColor(p.Text).PlaceholderColor(p.Muted).
			Placeholder(tx.TerminalFindPlaceholder()).
			Label(tx.TerminalFindPlaceholder())
		if v.findPendingFocus {
			v.findPendingFocus = false
			v.findHandle.Focus(c)
		}
		in.OnChange(func() {
			if v.term != nil {
				v.term.Search(v.findQuery)
			}
		})
		in.OnTextKey(func(k ui.TextKey) bool {
			switch k.Key {
			case ui.KeyEscape:
				a.closeTerminalFind(blockID)
				return true
			case ui.KeyEnter:
				if v.term != nil {
					if k.Mods&ui.Shift != 0 {
						v.term.SearchPrevious()
					} else {
						v.term.SearchNext()
					}
					return true
				}
			}
			return false
		})

		countText := ""
		if strings.TrimSpace(v.findQuery) != "" {
			if status.Total > 0 {
				countText = tx.TerminalFindMatches(strconv.Itoa(status.Selected), strconv.Itoa(status.Total))
			} else if !status.Searching {
				countText = tx.TerminalFindNoMatches()
			}
		}
		if countText != "" {
			ui.Text(c, countText).FontSize(11.5).FontFeatures("tnum").TextColor(p.Muted).SingleLine().Shrink(0)
		}

		navBtn := func(key string, glyph iconRef, tip string, disabled bool, fn func()) {
			btn := ui.ButtonBase(c.Key(key)).Size(22, 22).Radius(5).Center().KeepFocus().Label(tip).Tooltip(tip).Disabled(disabled)
			if !disabled {
				if btn.Pressed() {
					btn.Background(p.Pressed)
				} else if btn.Hovered() {
					btn.Background(p.Hover)
				}
			}
			tone := p.Muted
			if disabled {
				tone = p.Tertiary
			} else if btn.Hovered() || btn.Pressed() {
				tone = p.Text
			}
			btn.Children(func() { glyph.standardView(c, tone) })
			btn.OnClick(fn)
		}

		noMatches := status.Total == 0
		navBtn("term-find-prev-"+blockID, upChevronIcon(), tx.ShortcutActionClientFindPrevious(), noMatches, func() {
			if v.term != nil {
				v.term.SearchPrevious()
			}
		})
		navBtn("term-find-next-"+blockID, downChevronIcon(), tx.ShortcutActionClientFindNext(), noMatches, func() {
			if v.term != nil {
				v.term.SearchNext()
			}
		})
		navBtn("term-find-close-"+blockID, closeIcon, tx.TerminalFindClose(), false, func() {
			a.closeTerminalFind(blockID)
		})
	})
}

func upChevronIcon() iconRef   { return iconRef{symbol: "chevron.up"} }
func downChevronIcon() iconRef { return iconRef{symbol: "chevron.down"} }

func (a *app) renderTerminalExitedStrip(c *ui.Context, _ *ui.Theme, p uiPalette, _ UIMetrics, tx locales.Messages, blk *UIBlock, info termsvc.SessionInfo) {
	statusText := tx.TerminalExitedClean()
	if info.ExitCode != 0 {
		statusText = tx.TerminalExitedWithCode(strconv.Itoa(info.ExitCode))
	}

	bar := ui.Row(c.Key("term-exited-"+blk.ID)).
		FillWidth().Height(36).Shrink(0).
		Padding(0, 12).Gap(8).AlignItems(ui.Center).
		Background(p.SurfaceSubtle).Border(0.5, p.Border)

	bar.Children(func() {
		ui.Box(c).Size(7, 7).Radius(3.5).Background(p.Muted).Shrink(0)
		ui.Text(c, statusText).FontSize(12).TextColor(p.Muted).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
		ui.Button(c.Key("term-restart-"+blk.ID), tx.TerminalRestartButton()).
			Height(24).Padding(0, 10).Radius(6).FontSize(12).
			OnClick(func() { a.restartTerminalBlock(blk.ID) })
		wl := a.ensureLayout()
		if len(wl.Blocks) > 1 || len(wl.Windows) > 1 {
			ui.Button(c.Key("term-exit-close-"+blk.ID), tx.LayoutClosePane()).
				Height(24).Padding(0, 10).Radius(6).FontSize(12).
				OnClick(func() {
					wl.closeBlock(blk.ID)
					a.recordWorkspaceNav()
				})
		}
	})
}

func leafBlockIDsInWindow(win *WorkspaceWindow) []string {
	if win == nil {
		return nil
	}
	var out []string
	for _, l := range win.Layers {
		collectLeafBlockIDs(l.Layout, &out)
	}
	return out
}

// Session-scoped auxiliary pane ownership, stashing, restoration, and draft
// promotion live uniformly in session_panes.go across all UIBlock kinds.

func (a *app) bindTerminalAgentSession(terminalID, agentSessionID string, remote bool) {
	if terminalID == "" {
		return
	}
	termSID, rawTermID := splitServerEntityID(terminalID)
	sessSID, rawSessID := splitServerEntityID(agentSessionID)
	sid := termSID
	if sid == localServerID && sessSID != localServerID {
		sid = sessSID
	}
	if remote || sid != localServerID {
		client := a.serverClientFor(sid)
		if client == nil {
			return
		}
		go func(tid, asid string) {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			_, _ = client.Call(ctx, "terminal.bind_session", termsvc.BindSessionParams{
				TerminalID:     tid,
				AgentSessionID: asid,
			}, nil)
		}(rawTermID, rawSessID)
		return
	}
	a.term.mu.Lock()
	svc := a.term.localSvc
	a.term.mu.Unlock()
	if svc != nil {
		_, _ = svc.BindAgentSession(rawTermID, rawSessID)
	}
}

func (a *app) closeBlockInWindow(win *WorkspaceWindow, blockID string) {
	if a.layout == nil || win == nil || blockID == "" {
		return
	}
	wl := a.layout
	for i := len(win.Layers) - 1; i >= 0; i-- {
		layer := win.Layers[i]
		next, removed := removeTreeLeaf(layer.Layout, blockID)
		if !removed {
			continue
		}
		if next == nil {
			if layer.Kind == layerKindTiled {
				chatBlk := wl.createBlock(blockKindAgentChat)
				layer.Layout = &SplitNode{ID: wl.allocID("leaf"), BlockID: chatBlk.ID}
				win.FocusedBlockID = chatBlk.ID
			} else {
				win.Layers = slices.Delete(win.Layers, i, i+1)
			}
		} else {
			layer.Layout = next
		}
		if wl.onDeleteBlock != nil {
			wl.onDeleteBlock(blockID)
		}
		delete(wl.Blocks, blockID)
		if win.ZoomedBlockID == blockID {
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
			if len(rem) > 0 {
				win.FocusedBlockID = rem[0]
			}
		}
		return
	}
}

func (a *app) closeTerminalsForSession(sessionID string) {
	if sessionID == "" {
		return
	}
	if a.layout != nil {
		for _, w := range a.layout.Windows {
			var toClose []string
			for _, id := range leafBlockIDsInWindow(w) {
				if b := a.layout.Blocks[id]; b != nil && b.Kind == blockKindTerminal && b.AgentSessionID == sessionID {
					toClose = append(toClose, id)
				}
			}
			for _, bid := range toClose {
				a.closeBlockInWindow(w, bid)
			}
		}
	}
	stashKey := sessionPaneOwnerKey(sessionID, "", "")
	if st := a.term.sessionLayouts[stashKey]; st != nil {
		delete(a.term.sessionLayouts, stashKey)
		for bid := range st.Blocks {
			a.deletePaneBlock(bid)
		}
	}
	a.term.mu.Lock()
	svc := a.term.localSvc
	var remoteExtraIDs []string
	for tid, info := range a.term.sessions {
		if info.AgentSessionID == sessionID && len(a.matchingTerminalBlockIDs(tid)) == 0 {
			remoteExtraIDs = append(remoteExtraIDs, tid)
		}
	}
	a.term.mu.Unlock()
	sessSID, rawSessID := splitServerEntityID(sessionID)
	if svc != nil && sessSID == localServerID {
		svc.CloseByAgentSession(rawSessID)
	}
	for _, tid := range remoteExtraIDs {
		a.closeTerminalBackendSession(tid, true)
	}
}

func (a *app) reconcileServerSessionTerminals(list []termsvc.SessionInfo) {
	if len(list) == 0 || a.layout == nil {
		return
	}
	wl := a.layout
	for _, info := range list {
		if info.ID == "" || info.AgentSessionID == "" {
			continue
		}
		if len(a.matchingTerminalBlockIDs(info.ID)) > 0 {
			continue
		}
		if _, ok := a.agentFindSession(info.AgentSessionID); !ok {
			continue
		}
		var liveWin *WorkspaceWindow
		var liveChat *UIBlock
		for _, w := range wl.Windows {
			for _, id := range leafBlockIDsInWindow(w) {
				if b := wl.Blocks[id]; b != nil && b.Kind == blockKindAgentChat && b.SessionID == info.AgentSessionID {
					liveWin = w
					liveChat = b
					break
				}
			}
			if liveChat != nil {
				break
			}
		}
		if liveWin != nil && liveChat != nil {
			prevWinID := wl.ActiveWindowID
			prevFocus := liveWin.FocusedBlockID
			wl.ActiveWindowID = liveWin.ID
			anchorID := liveChat.ID
			direction := "horizontal"
			for _, id := range leafBlockIDsInWindow(liveWin) {
				if b := wl.Blocks[id]; b != nil && b.Kind == blockKindTerminal && b.AgentSessionID == info.AgentSessionID {
					anchorID = id
					direction = "vertical"
				}
			}
			newID := wl.splitBlock(anchorID, direction, blockKindTerminal)
			if newID != "" {
				if blk := wl.Blocks[newID]; blk != nil {
					sid, _ := splitServerEntityID(info.ID)
					blk.ServerID = sid
					blk.TerminalID = info.ID
					blk.ProjectID = info.ProjectID
					a.setTerminalBlockCwd(blk, info.Cwd)
					a.setAuxiliaryBlockOwner(blk, info.AgentSessionID, "")
				}
			}
			liveWin.FocusedBlockID = prevFocus
			wl.ActiveWindowID = prevWinID
			continue
		}

		stashKey := sessionPaneOwnerKey(info.AgentSessionID, "", "")
		if a.term.sessionLayouts == nil {
			a.term.sessionLayouts = make(map[string]*sessionPaneLayout)
		}
		st := a.term.sessionLayouts[stashKey]
		if st == nil {
			st = &sessionPaneLayout{Blocks: make(map[string]*UIBlock)}
			a.term.sessionLayouts[stashKey] = st
		} else if st.Blocks == nil {
			st.Blocks = make(map[string]*UIBlock)
		}
		blk := wl.createBlock(blockKindTerminal)
		delete(wl.Blocks, blk.ID)
		sid, _ := splitServerEntityID(info.ID)
		blk.ServerID = sid
		blk.TerminalID = info.ID
		blk.ProjectID = info.ProjectID
		a.setTerminalBlockCwd(blk, info.Cwd)
		a.setAuxiliaryBlockOwner(blk, info.AgentSessionID, "")
		st.Blocks[blk.ID] = blk
		if st.TiledTree == nil {
			st.TiledTree = &SplitNode{
				ID:        wl.allocID("split"),
				Direction: "horizontal",
				Percent:   50,
				First:     &SplitNode{ID: wl.allocID("leaf"), BlockID: chatSlotPlaceholder},
				Second:    &SplitNode{ID: wl.allocID("leaf"), BlockID: blk.ID},
			}
		} else {
			var ids []string
			collectLeafBlockIDs(st.TiledTree, &ids)
			target := chatSlotPlaceholder
			if len(ids) > 0 {
				target = ids[len(ids)-1]
			}
			next, ok := splitTreeLeaf(st.TiledTree, target, blk.ID, "vertical", wl.allocID("split"), wl.allocID("leaf"), wl.allocID("leaf"))
			if ok {
				st.TiledTree = next
			}
		}
	}
}
