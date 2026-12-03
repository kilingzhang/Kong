package terminal

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
)

// Controller owns live terminal client views, backend session metadata, and
// stream reattachment lifecycles.
type Controller struct {
	host     Host
	mu       sync.Mutex
	sessions map[string]kongproto.SessionInfo
	views    map[string]*BlockView
	nextGen  uint64
}

// BlockView holds runtime stream/emulator handles and transient UI state for
// one terminal block.
type BlockView struct {
	BlockID      string
	TerminalID   string
	Attaching    bool
	attachGen    uint64
	Term         *PaneTerminal
	Conn         *kongrpc.StreamConn
	viewHandle   ui.Handle
	Info         kongproto.SessionInfo
	HasInfo      bool
	ErrMsg       string
	UnreadBell   bool
	lastBellSeq  uint64
	PendingFocus bool
	hoverFocused bool
	exitApplied  bool
	Staging      InputFindState
	chrome       appliedChromeState
}

// InputFindState tracks staged command injection and in-pane terminal search UI.
type InputFindState struct {
	SurfaceSized     bool
	surfaceSizedAt   time.Time
	PendingInput     string
	PendingSubmit    bool
	pendingStale     string
	lastStagedCmd    string
	lastStagedAt     time.Time
	focusBind        bool
	wantShowKB       bool
	focusRetries     int
	FindOpen         bool
	FindQuery        string
	findHandle       ui.Handle
	findPendingFocus bool
	FindStatus       SearchStatus
}

type appliedChromeState struct {
	appliedStruct  appliedStructuralOpts
	attachedRemote bool
	touchBarState  TouchState
}

// New constructs a terminal Controller backed by host.
func New(host Host) *Controller {
	return &Controller{
		host:     host,
		sessions: make(map[string]kongproto.SessionInfo),
		views:    make(map[string]*BlockView),
	}
}

// AttachedRemote reports whether v is currently attached to a remote session.
func (v *BlockView) AttachedRemote() bool {
	return v != nil && v.chrome.attachedRemote
}

// View returns the existing BlockView for blockID, or nil if none exists.
func (c *Controller) View(blockID string) *BlockView {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.views[blockID]
}

// ViewCount returns the number of active tracked terminal views.
func (c *Controller) ViewCount() int {
	if c == nil {
		return 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.views)
}

// EnsureView returns the BlockView for blockID, creating one if absent.
func (c *Controller) EnsureView(blockID string) *BlockView {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.views == nil {
		c.views = make(map[string]*BlockView)
	}
	v := c.views[blockID]
	if v == nil {
		v = &BlockView{BlockID: blockID}
		c.views[blockID] = v
	}
	return v
}

// RequestKeyboardFocus schedules terminal input focus and software keyboard
// activation so MyGo raises the iOS IME even when focus was previously cleared
// or the keyboard was hidden by the user.
func (v *BlockView) RequestKeyboardFocus(c *ui.Context) {
	if v == nil || c == nil {
		return
	}
	v.UnreadBell = false
	v.Staging.focusBind = true
	v.Staging.wantShowKB = true
	v.Staging.focusRetries = 0
	v.viewHandle.Focus(c)
	c.Invalidate()
}

// StepKeyboardFocus applies any pending focus or follow-up IME activation
// requested for v during the current build pass.
func (v *BlockView) StepKeyboardFocus(c *ui.Context) {
	if v == nil || c == nil {
		return
	}
	if v.PendingFocus {
		v.PendingFocus = false
		v.Staging.focusBind = true
		v.Staging.wantShowKB = true
		v.Staging.focusRetries = 0
	}
	if !v.Staging.wantShowKB {
		return
	}
	v.Staging.focusBind = true
	v.viewHandle.Focus(c)
	if v.viewHandle.Focused(c) {
		v.Staging.wantShowKB = false
		v.Staging.focusRetries = 0
		return
	}
	v.Staging.focusRetries++
	if v.Staging.focusRetries > 10 {
		v.Staging.wantShowKB = false
		v.Staging.focusRetries = 0
		return
	}
	c.After(16 * time.Millisecond)
}

// MarkPendingFocus requests keyboard focus on blockID's terminal on next frame.
func (c *Controller) MarkPendingFocus(blockID string, clearBell bool) {
	c.mu.Lock()
	v := c.views[blockID]
	if v != nil {
		if clearBell {
			v.UnreadBell = false
		}
		v.PendingFocus = true
	}
	c.mu.Unlock()
}

// BlurAllViews drops keyboard focus across every tracked terminal view.
func (c *Controller) BlurAllViews(ctx *ui.Context) bool {
	if c == nil {
		return false
	}
	changed := false
	c.mu.Lock()
	views := make([]*BlockView, 0, len(c.views))
	for _, v := range c.views {
		if v != nil {
			if v.Staging.focusBind || v.Staging.wantShowKB || v.PendingFocus || v.hoverFocused {
				changed = true
			}
			v.Staging.focusBind = false
			v.Staging.wantShowKB = false
			v.PendingFocus = false
			v.hoverFocused = false
			views = append(views, v)
		}
	}
	c.mu.Unlock()
	for _, v := range views {
		v.viewHandle.CancelFocus(ctx)
	}
	if changed && ctx != nil {
		ctx.Invalidate()
	}
	return changed
}

// Shutdown closes all open client terminal emulators and stream connections.
func (c *Controller) Shutdown() {
	if c == nil {
		return
	}
	c.mu.Lock()
	views := c.views
	c.views = make(map[string]*BlockView)
	c.sessions = make(map[string]kongproto.SessionInfo)
	c.nextGen++
	c.mu.Unlock()

	for _, v := range views {
		if v == nil {
			continue
		}
		if v.Term != nil {
			_ = v.Term.Close()
			v.Term = nil
		}
		if v.Conn != nil {
			_ = v.Conn.Close()
			v.Conn = nil
		}
	}
}

// DetachView closes client-side VT/stream handles when parking a session's
// terminal without terminating its persistent PTY in kongd.
func (c *Controller) DetachView(blockID string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.nextGen++
	v := c.views[blockID]
	var term *PaneTerminal
	var conn *kongrpc.StreamConn
	if v != nil {
		v.attachGen = c.nextGen
		v.Attaching = false
		v.hoverFocused = false
		v.Staging.SurfaceSized = false
		term = v.Term
		conn = v.Conn
		v.Term = nil
		v.Conn = nil
	}
	c.mu.Unlock()

	if term != nil {
		_ = term.Close()
	}
	if conn != nil {
		_ = conn.Close()
	}
}

func (c *Controller) closeBackendSession(terminalID string) {
	if c == nil || c.host == nil || terminalID == "" {
		return
	}
	sid, rawID := kit.SplitServerEntityID(terminalID)
	go func(nodeID, id string) {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if c.host.HasControlBackendFor(nodeID) {
			_, _ = c.host.CallServerNode(ctx, nodeID, "terminal.close", map[string]string{"terminal_id": id}, nil)
		}
	}(sid, rawID)
}

// DeleteBlock releases client handles for blockID and closes the backend PTY if
// no other block references the same terminal ID.
func (c *Controller) DeleteBlock(blockID string) {
	if c == nil {
		return
	}
	var fallbackTermID string
	if c.host != nil {
		if meta, _, ok := c.host.FindTerminalBlock(blockID); ok {
			fallbackTermID = meta.TerminalID
		}
	}
	c.mu.Lock()
	c.nextGen++
	v := c.views[blockID]
	delete(c.views, blockID)
	c.mu.Unlock()

	var termID string
	if v != nil {
		termID = v.TerminalID
		if v.Term != nil {
			_ = v.Term.Close()
			v.Term = nil
		}
		if v.Conn != nil {
			_ = v.Conn.Close()
			v.Conn = nil
		}
	}
	if termID == "" {
		termID = fallbackTermID
	}
	if termID == "" {
		return
	}
	if c.host != nil && c.host.HasOtherTerminalBlock(termID, blockID) {
		return
	}
	c.closeBackendSession(termID)
}

// CloseUnboundForSession closes any known backend terminal sessions owned by
// sessionID that no longer have a live or parked UI block.
func (c *Controller) CloseUnboundForSession(sessionID string) {
	if c == nil || c.host == nil || sessionID == "" {
		return
	}
	c.mu.Lock()
	var remoteExtraIDs []string
	for tid, info := range c.sessions {
		if info.AgentSessionID == sessionID && len(c.host.MatchingTerminalBlockIDs(tid)) == 0 {
			remoteExtraIDs = append(remoteExtraIDs, tid)
		}
	}
	c.mu.Unlock()
	for _, tid := range remoteExtraIDs {
		c.closeBackendSession(tid)
	}
}

// UpdateAgentSession updates cached info and rebinds agent session ownership
// on a promoted draft terminal block.
func (c *Controller) UpdateAgentSession(blockID, terminalID, agentSessionID string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	v := c.views[blockID]
	remote := v != nil && v.chrome.attachedRemote
	if v != nil && v.HasInfo {
		v.Info.AgentSessionID = agentSessionID
	}
	c.mu.Unlock()
	c.BindAgentSession(terminalID, agentSessionID, remote)
}

// LiveCwd returns the freshest working directory known for blockID.
func (c *Controller) LiveCwd(blockID, fallbackCwd string) string {
	var term *PaneTerminal
	var info kongproto.SessionInfo
	if c != nil && blockID != "" {
		c.mu.Lock()
		if v := c.views[blockID]; v != nil {
			term, info = v.Term, v.Info
		}
		c.mu.Unlock()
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
	return strings.TrimSpace(fallbackCwd)
}

// CreateParamsForServer builds terminal.create RPC arguments from preferences
// and block metadata.
func (c *Controller) CreateParamsForServer(serverID, cwd, projectID, agentSessionID string, command []string) kongproto.CreateParams {
	tp := c.host.TerminalPrefs()
	if len(command) == 0 && c.host.CanOpenInLocalHostShell(serverID) {
		switch tp.ShellMode {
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
			if fields := strings.Fields(tp.CustomShell); len(fields) > 0 {
				command = fields
			}
		}
	}
	_, rawProjID := kit.SplitServerEntityID(projectID)
	_, rawSessID := kit.SplitServerEntityID(agentSessionID)
	return kongproto.CreateParams{
		ProjectID:      rawProjID,
		AgentSessionID: rawSessID,
		Cwd:            cwd,
		Command:        command,
		Scrollback:     c.ScrollbackBytesFromPrefs(),
		Cursor:         tp.CursorStyle,
		NoBlink:        !tp.CursorBlink,
	}
}

func newClientTerminalID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "term-" + strconv.FormatInt(time.Now().UnixNano(), 16)
	}
	return "term-" + hex.EncodeToString(b[:])
}

// AttachClient opens or attaches to a persistent terminal stream on meta.ServerID.
func (c *Controller) AttachClient(meta BlockMeta, v *BlockView) {
	if c == nil || c.host == nil || meta.BlockID == "" || v == nil || v.Attaching || v.Term != nil {
		return
	}
	targetSID := kit.NormalizeServerID(meta.ServerID)
	c.host.SetBlockServerID(meta.BlockID, targetSID)
	if strings.TrimSpace(meta.Cwd) == "" && c.host.CanOpenInLocalHostShell(targetSID) {
		c.host.InitBlockDefaultsIfEmpty(meta.BlockID)
		if updated, _, ok := c.host.FindTerminalBlock(meta.BlockID); ok {
			meta = updated
			targetSID = kit.NormalizeServerID(meta.ServerID)
		}
	}

	if !c.host.HasControlBackendFor(targetSID) {
		v.Attaching = false
		v.ErrMsg = c.host.Msg().RemoteHostNotConnected(c.host.ServerLabel(targetSID))
		return
	}

	c.mu.Lock()
	c.nextGen++
	gen := c.nextGen
	v.attachGen = gen
	v.Attaching = true
	v.ErrMsg = ""
	c.mu.Unlock()

	serverGen := c.host.ServerGenFor(targetSID)
	_, existingRawID := kit.SplitServerEntityID(meta.TerminalID)
	hadExistingID := existingRawID != ""
	if !hadExistingID {
		existingRawID = newClientTerminalID()
		meta.TerminalID = kit.QualifyServerEntityID(targetSID, existingRawID)
		c.host.SetBlockTerminalID(meta.BlockID, meta.TerminalID)
	}
	c.mu.Lock()
	v.TerminalID = meta.TerminalID
	c.mu.Unlock()
	params := c.CreateParamsForServer(targetSID, meta.Cwd, meta.ProjectID, meta.AgentSessionID, meta.Command)
	params.ID = existingRawID
	blockID := meta.BlockID

	go func(tryGet bool, rawID string) {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()

		var info kongproto.SessionInfo
		var err error
		if tryGet {
			_, err = c.host.CallServerNode(ctx, targetSID, "terminal.get", map[string]string{"terminal_id": rawID}, &info)
			if err != nil {
				tryGet = false
			}
		}
		if !tryGet {
			_, err = c.host.CallServerNode(ctx, targetSID, "terminal.create", params, &info)
			if err != nil {
				c.host.RunOnMain(func() {
					c.finishAttachError(targetSID, blockID, gen, serverGen, err)
				})
				return
			}
		}

		rawTermID := info.ID
		qualifiedInfo := c.host.QualifySingleTerminalInfo(targetSID, info)
		onMeta := func(meta kongproto.SessionInfo) {
			qMeta := c.host.QualifySingleTerminalInfo(targetSID, meta)
			c.host.RunOnMain(func() {
				c.applyMeta(blockID, qMeta)
			})
		}
		streamCli := c.host.ActiveKongdClient()
		if streamCli == nil {
			c.host.RunOnMain(func() {
				c.finishAttachError(targetSID, blockID, gen, serverGen, c.host.HostNotConnectedError(targetSID))
			})
			return
		}
		conn, err := streamCli.DialNodeTerminalStream(context.Background(), c.host.TargetNodeID(targetSID), rawTermID, onMeta)
		if err != nil {
			c.host.RunOnMain(func() {
				if _, _, ok := c.host.FindTerminalBlock(blockID); !ok {
					c.closeBackendSession(qualifiedInfo.ID)
					return
				}
				c.finishAttachError(targetSID, blockID, gen, serverGen, err)
			})
			return
		}
		c.host.RunOnMain(func() {
			if c.host.ServerGenFor(targetSID) != serverGen {
				_ = conn.Close()
				return
			}
			c.bindConn(blockID, gen, conn, qualifiedInfo, true)
		})
	}(hadExistingID, existingRawID)
}

func (c *Controller) finishAttachError(serverID, blockID string, gen, serverGen uint64, err error) {
	if c.host.ServerGenFor(serverID) != serverGen {
		return
	}
	c.mu.Lock()
	v := c.views[blockID]
	if v == nil || v.attachGen != gen {
		c.mu.Unlock()
		return
	}
	v.Attaching = false
	v.ErrMsg = err.Error()
	c.mu.Unlock()
	c.host.InvalidateAllWindows()
}

// StageInput pastes cmd into blockID's live terminal or stages it while an
// exited or attaching shell restarts.
func (c *Controller) StageInput(blockID, cmd string, submit, debounce bool) {
	v := c.EnsureView(blockID)
	v.UnreadBell = false
	v.PendingFocus = true

	if debounce {
		now := time.Now()
		if v.Staging.lastStagedCmd == cmd && now.Sub(v.Staging.lastStagedAt) < 350*time.Millisecond {
			c.host.RecordWorkspaceNav()
			c.host.InvalidateAllWindows()
			return
		}
		v.Staging.lastStagedCmd = cmd
		v.Staging.lastStagedAt = now
	}

	if v.HasInfo && v.Info.Exited {
		if v.Term != nil {
			v.Staging.pendingStale = CurrentText(v.Term)
		}
		v.Staging.PendingInput = cmd
		v.Staging.PendingSubmit = submit
		v.Staging.SurfaceSized = false
		c.host.RecordWorkspaceNav()
		c.RestartBlock(blockID)
		return
	}

	if v.Term != nil && v.Staging.SurfaceSized && v.Staging.PendingInput == "" {
		v.Term.Paste(cmd)
		if submit {
			v.Term.Send([]byte("\r"))
		}
	} else {
		v.Staging.PendingInput = cmd
		v.Staging.PendingSubmit = submit
	}
	c.host.RecordWorkspaceNav()
	c.host.InvalidateAllWindows()
}

// SessionAgentID returns the owning agent session ID recorded for terminalID.
func (c *Controller) SessionAgentID(terminalID string) string {
	if c == nil || terminalID == "" {
		return ""
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.sessions[terminalID].AgentSessionID
}

// FormatShortCwd shortens cwd for display inside leaf headers and quick palette.
func FormatShortCwd(cwd string) string {
	return pathfmt.ShortenHome(cwd)
}
