//go:build !ios && !android

package termsvc

import (
	"fmt"
	"github.com/egoist/mygo/plugins/terminal"
	"kong/internal/kongproto"
	"kong/internal/resourcediag"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

type session struct {
	svc *Service
	id  string

	mirrorMu sync.Mutex

	mu               sync.Mutex
	projectID        string
	agentSessionID   string
	agentSessionHost string
	title            string
	initialCwd       string
	cwd              string
	shell            string
	origCommand      []string
	origEnv          []string
	cols             int
	rows             int
	cellW            int
	cellH            int
	scrollback       int
	cursor           terminal.CursorStyle
	noBlink          bool
	theme            *terminal.Theme
	exited           bool
	exitCode         int
	bellSeq          uint64
	createdAt        time.Time
	updatedAt        time.Time
	closed           bool
	gen              uint64
	outputTail       []byte

	resourceProcess       resourcediag.Event
	resourceOwnershipFile string
	term                  *terminal.Terminal
	proc                  *ptyProc
	bridge                *ptyBridge
	readDone              chan struct{}
	subs                  map[*mirrorSub]struct{}
	rawTaps               map[uint64]func([]byte)
	nextRawTapID          uint64
}

func (s *session) snapshotInfo() kongproto.SessionInfo {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.infoLocked()
}

func (s *session) infoLocked() kongproto.SessionInfo {
	return kongproto.SessionInfo{
		ID:               s.id,
		ProjectID:        s.projectID,
		AgentSessionID:   s.agentSessionID,
		AgentSessionHost: s.agentSessionHost,
		Title:            s.title,
		Cwd:              s.cwd,
		InitialCwd:       s.initialCwd,
		Shell:            s.shell,
		Cols:             s.cols,
		Rows:             s.rows,
		Exited:           s.exited,
		ExitCode:         s.exitCode,
		BellSeq:          s.bellSeq,
		CreatedAt:        s.createdAt,
		UpdatedAt:        s.updatedAt,
	}
}

func (s *session) subsLocked() []*mirrorSub {
	out := make([]*mirrorSub, 0, len(s.subs))
	for sub := range s.subs {
		out = append(out, sub)
	}
	return out
}

type ptyOptions struct {
	Path   string
	Args   []string
	Dir    string
	Env    []string
	Cols   int
	Rows   int
	Width  int
	Height int

	limitReport *os.File
}

type toolLimitReceipt struct {
	file      *os.File
	sessionID string
}

func (s *session) startProcess(cwd string, cmdArgs []string, initTitle bool) error {
	path, args, err := resolveCommand(cmdArgs)
	if err != nil {
		return err
	}
	targetPath := path
	env := buildEnvironment(s.origEnv)
	var shellDir string
	useShellIntegration := filepath.Base(path) == "zsh"
	if useShellIntegration {
		env, shellDir, err = zshEnvironment(env)
		if err != nil {
			return err
		}
	}

	s.mu.Lock()
	cols, rows, cellW, cellH := s.cols, s.rows, s.cellW, s.cellH
	scrollback, cursor, noBlink := s.scrollback, s.cursor, s.noBlink
	theme := s.theme
	sessionID := s.agentSessionID
	s.mu.Unlock()

	var receipt *toolLimitReceipt
	var sender *os.File
	if s.svc.toolLaunch != nil && sessionID != "" && len(cmdArgs) > 0 && filepath.IsAbs(path) {
		var wrapped bool
		path, args, wrapped, err = s.svc.toolLaunch(sessionID, path, args)
		if err == nil && wrapped {
			var reader *os.File
			reader, sender, err = os.Pipe()
			if err == nil {
				receipt = &toolLimitReceipt{file: reader, sessionID: sessionID}
			}
		}
		if err != nil {
			if shellDir != "" {
				_ = os.RemoveAll(shellDir)
			}
			return err
		}
	}
	proc, err := startPTY(ptyOptions{
		Path:        path,
		Args:        args,
		Dir:         cwd,
		Env:         env,
		Cols:        cols,
		Rows:        rows,
		Width:       cols * cellW,
		Height:      rows * cellH,
		limitReport: sender,
	})
	if sender != nil {
		_ = sender.Close()
	}
	if err != nil {
		if receipt != nil {
			_ = receipt.file.Close()
		}
		if shellDir != "" {
			_ = os.RemoveAll(shellDir)
		}
		return err
	}

	bridge := newPTYBridge(proc, cols, rows, cellW, cellH)
	term, err := terminal.New(terminal.Options{
		Conn:             bridge,
		ShellIntegration: useShellIntegration,
		Scrollback:       scrollback,
		Cursor:           cursor,
		NoBlink:          noBlink,
		Theme:            theme,
		ClipboardRead:    terminal.ClipboardForward,
		OnTitle:          s.handleTitle,
		OnBell:           s.handleBell,
		OnNotify:         s.handleNotify,
	})
	if err != nil {
		_ = bridge.Close()
		_ = proc.Kill()
		if receipt != nil {
			_ = receipt.file.Close()
		}
		if shellDir != "" {
			_ = os.RemoveAll(shellDir)
		}
		return err
	}
	term.ResizePixels(cols, rows, cellW, cellH)

	readDone := make(chan struct{})
	var resourceProcess resourcediag.Event
	if s.svc.resourceEvent != nil {
		if pid := proc.Pid(); pid > 0 {
			identity, _ := resourcediag.ProcessIdentity(pid)
			resourceProcess = resourcediag.Event{
				Kind: "root_start", Group: "terminal", PID: pid, Started: identity.Started,
			}
		}
	}
	s.mu.Lock()
	s.gen++
	gen := s.gen
	s.shell = targetPath
	if initTitle || s.title == "" {
		s.title = filepath.Base(targetPath)
	}
	s.exited = false
	s.exitCode = 0
	s.term = term
	s.proc = proc
	s.bridge = bridge
	s.readDone = readDone
	resourceProcess.SessionID = s.agentSessionID
	s.resourceProcess = resourceProcess
	if resourceProcess.PID > 0 {
		s.svc.resourceEvent(resourceProcess)
	}
	s.mu.Unlock()

	go s.readPTY(ptyReadParams{
		Gen: gen, Proc: proc, Bridge: bridge, Term: term, ShellDir: shellDir,
		ReadDone: readDone, ResourceProcess: resourceProcess, Receipt: receipt,
	})
	return nil
}

type ptyReadParams struct {
	Gen             uint64
	Proc            *ptyProc
	Bridge          *ptyBridge
	Term            *terminal.Terminal
	ShellDir        string
	ReadDone        chan struct{}
	ResourceProcess resourcediag.Event
	Receipt         *toolLimitReceipt
}

func (s *session) readPTY(p ptyReadParams) {
	gen, proc, bridge, term := p.Gen, p.Proc, p.Bridge, p.Term
	shellDir, readDone, resourceProcess, receipt := p.ShellDir, p.ReadDone, p.ResourceProcess, p.Receipt
	defer close(readDone)
	defer func() {
		if shellDir != "" {
			_ = os.RemoveAll(shellDir)
		}
	}()

	waitDone := make(chan int, 1)
	go func() {
		code, err := proc.Wait()
		if receipt != nil {
			s.recordToolLimitExit(proc, receipt, code, err)
		}
		if resourceProcess.PID > 0 {
			s.mu.Lock()
			if s.gen == gen {
				resourceProcess = s.resourceProcess
				_ = s.forgetResourceTerminalLocked()
				s.resourceProcess = resourcediag.Event{}
			}
			resourceProcess.Kind = "root_exit"
			s.svc.resourceEvent(resourceProcess)
			s.mu.Unlock()
		}
		waitDone <- code
		// Drain buffered output written right before exit, then hang up any background
		// descendants still holding the slave fd open.
		select {
		case <-bridge.eofCh:
		case <-time.After(100 * time.Millisecond):
			_ = proc.Close()
		}
	}()

	buf := make([]byte, 64<<10)
	var prevFG int
	shellPID := proc.Pid()
	for {
		n, err := proc.Read(buf)
		if n > 0 {
			if fg := proc.Foreground(); fg != 0 {
				if prevFG != 0 && fg != prevFG && fg == shellPID {
					term.Feed([]byte(leftModes))
				}
				prevFG = fg
			}
			term.Feed(buf[:n])
			s.recordOutputTail(buf[:n])
			s.emitRawOutput(buf[:n])
			s.checkCwd(term)
			s.notifyMirrors()
		}
		if err != nil {
			s.emitRawOutput(nil)
			break
		}
	}

	code := <-waitDone

	s.mu.Lock()
	if s.closed || s.gen != gen {
		s.mu.Unlock()
		return
	}
	s.exited = true
	s.exitCode = code
	s.updatedAt = time.Now().UTC()
	info := s.infoLocked()
	subs := s.subsLocked()
	s.mu.Unlock()

	for _, sub := range subs {
		sub.enqueueMeta(info)
	}
	s.svc.emitEvent(kongproto.Event{
		TerminalID: s.id,
		Kind:       "exited",
		ExitCode:   code,
	})
	s.svc.emitIndex()
}

// markSpawnFailed records that the session has no process and no terminal after
// a failed restart, and wakes attached viewers with the exit state.
func (s *session) markSpawnFailed() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.exited = true
	s.exitCode = -1
	s.updatedAt = time.Now().UTC()
	info := s.infoLocked()
	subs := s.subsLocked()
	s.mu.Unlock()

	for _, sub := range subs {
		sub.enqueueMeta(info)
	}
	s.svc.emitEvent(kongproto.Event{TerminalID: s.id, Kind: "exited", ExitCode: -1})
	s.svc.emitIndex()
}

func (s *session) recordToolLimitExit(proc *ptyProc, receipt *toolLimitReceipt, code int, waitErr error) {
	defer receipt.file.Close()
	if waitErr != nil || s.svc.toolLimitExit == nil {
		return
	}
	limits, confirmed := resourcediag.ReadInstalledToolLimits(receipt.file)
	if !confirmed {
		return
	}
	outcome := resourcediag.ToolLimitExit{
		SessionID: receipt.sessionID, PID: proc.Pid(), Limits: limits, Signal: proc.Signal(),
	}
	if outcome.Signal == 0 {
		outcome.ExitCode = &code
	}
	s.svc.toolLimitExit(outcome)
}

func (s *session) handleTitle(title string) {
	s.mu.Lock()
	if s.closed || s.title == title {
		s.mu.Unlock()
		return
	}
	s.title = title
	s.updatedAt = time.Now().UTC()
	info := s.infoLocked()
	subs := s.subsLocked()
	s.mu.Unlock()

	for _, sub := range subs {
		sub.enqueueMeta(info)
	}
	s.svc.emitEvent(kongproto.Event{
		TerminalID: s.id,
		Kind:       "title",
		Title:      title,
	})
}

func (s *session) handleBell() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.bellSeq++
	s.updatedAt = time.Now().UTC()
	info := s.infoLocked()
	subs := s.subsLocked()
	s.mu.Unlock()

	for _, sub := range subs {
		sub.enqueueMeta(info)
	}
	s.svc.emitEvent(kongproto.Event{
		TerminalID: s.id,
		Kind:       "bell",
	})
}

func (s *session) handleNotify(title, body string) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.updatedAt = time.Now().UTC()
	s.mu.Unlock()

	s.svc.emitEvent(kongproto.Event{
		TerminalID: s.id,
		Kind:       "notify",
		Title:      title,
		Body:       body,
	})
}

func (s *session) checkCwd(term *terminal.Terminal) {
	dir := strings.TrimSpace(term.Dir())
	if dir == "" {
		return
	}
	s.mu.Lock()
	if s.closed || dir == s.cwd {
		s.mu.Unlock()
		return
	}
	s.cwd = dir
	s.updatedAt = time.Now().UTC()
	info := s.infoLocked()
	subs := s.subsLocked()
	s.mu.Unlock()

	for _, sub := range subs {
		sub.enqueueMeta(info)
	}
	s.svc.emitEvent(kongproto.Event{
		TerminalID: s.id,
		Kind:       "cwd",
		Cwd:        dir,
	})
}

func (s *session) notifyMirrors() {
	s.mu.Lock()
	subs := s.subsLocked()
	s.mu.Unlock()
	for _, sub := range subs {
		sub.notify()
	}
}

func (s *session) resize(cols, rows, cellW, cellH int) (kongproto.SessionInfo, bool) {
	cols = max(cols, 1)
	rows = max(rows, 1)

	s.mirrorMu.Lock()
	s.mu.Lock()
	if s.closed {
		info := s.infoLocked()
		s.mu.Unlock()
		s.mirrorMu.Unlock()
		return info, false
	}
	if cellW <= 0 {
		cellW = s.cellW
	}
	if cellH <= 0 {
		cellH = s.cellH
	}
	changed := s.cols != cols || s.rows != rows
	metricsChanged := changed || s.cellW != cellW || s.cellH != cellH
	s.cols = cols
	s.rows = rows
	s.cellW = cellW
	s.cellH = cellH
	if metricsChanged {
		s.updatedAt = time.Now().UTC()
	}
	term := s.term
	bridge := s.bridge
	info := s.infoLocked()
	subs := s.subsLocked()
	s.mu.Unlock()

	if term != nil && metricsChanged {
		term.ResizePixels(cols, rows, cellW, cellH)
	}
	if bridge != nil && metricsChanged {
		_ = bridge.ResizePixels(cols, rows, cellW, cellH)
	}
	s.mirrorMu.Unlock()

	if changed {
		for _, sub := range subs {
			sub.enqueueMeta(info)
		}
	} else {
		for _, sub := range subs {
			sub.notify()
		}
	}
	return info, changed
}

func (s *session) clearScreen() bool {
	s.mu.Lock()
	term := s.term
	closed := s.closed
	s.mu.Unlock()
	if closed || term == nil {
		return false
	}
	ok := term.ClearScreen()
	if ok {
		s.notifyMirrors()
	}
	return ok
}

func (s *session) useTheme(th *terminal.Theme) {
	if th == nil {
		return
	}
	s.mu.Lock()
	s.theme = th
	term := s.term
	closed := s.closed
	s.mu.Unlock()
	if !closed && term != nil {
		term.UseTheme(th)
	}
}

func (s *session) sendInput(p []byte) {
	if len(p) == 0 {
		return
	}
	s.mu.Lock()
	term := s.term
	closed := s.closed
	s.mu.Unlock()
	if !closed && term != nil {
		term.Send(p)
	}
}

func (s *session) restart(newCwd string, newCmd []string) (kongproto.SessionInfo, error) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return kongproto.SessionInfo{}, ErrSessionNotFound
	}
	cwdInput := strings.TrimSpace(newCwd)
	if cwdInput == "" {
		cwdInput = s.cwd
		if cwdInput == "" {
			cwdInput = s.initialCwd
		}
	}
	cmdArgs := newCmd
	if len(cmdArgs) == 0 {
		cmdArgs = s.origCommand
	} else {
		s.origCommand = slices.Clone(cmdArgs)
	}
	s.mu.Unlock()

	cwd, err := resolveCwd(cwdInput)
	if err != nil {
		return kongproto.SessionInfo{}, fmt.Errorf("%w: %v", ErrInvalidParams, err)
	}

	// Stop existing PTY + terminal and reset attached mirrors under mirrorMu so
	// no Mirror.Frame runs on the freed terminal.
	s.mirrorMu.Lock()
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		s.mirrorMu.Unlock()
		return kongproto.SessionInfo{}, ErrSessionNotFound
	}
	oldTerm := s.term
	oldProc := s.proc
	oldReadDone := s.readDone
	s.gen++
	s.term = nil
	s.proc = nil
	s.bridge = nil
	s.resourceProcess = resourcediag.Event{}
	s.initialCwd = cwd
	s.cwd = cwd
	s.updatedAt = time.Now().UTC()
	subs := s.subsLocked()
	s.mu.Unlock()

	for _, sub := range subs {
		sub.resetMirror()
	}
	s.mirrorMu.Unlock()

	terminateProcessAndTerm(oldTerm, oldProc, oldReadDone)

	if err := s.startProcess(cwd, cmdArgs, true); err != nil {
		// The old terminal is already gone; without an exit state attached
		// viewers would wait forever for frames that will never arrive.
		s.markSpawnFailed()
		return kongproto.SessionInfo{}, err
	}

	s.mu.Lock()
	info := s.infoLocked()
	subs = s.subsLocked()
	s.mu.Unlock()
	for _, sub := range subs {
		sub.enqueueMeta(info)
	}
	return info, nil
}

func (s *session) close() {
	s.mirrorMu.Lock()
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		s.mirrorMu.Unlock()
		return
	}
	s.closed = true
	s.gen++
	oldTerm := s.term
	oldProc := s.proc
	oldReadDone := s.readDone
	s.term = nil
	s.proc = nil
	s.bridge = nil
	s.resourceProcess = resourcediag.Event{}
	subs := s.subsLocked()
	s.subs = make(map[*mirrorSub]struct{})
	taps := s.drainRawTapsLocked()
	s.mu.Unlock()

	for _, tap := range taps {
		tap(nil)
	}
	for _, sub := range subs {
		sub.close()
	}
	s.mirrorMu.Unlock()

	terminateProcessAndTerm(oldTerm, oldProc, oldReadDone)
}

func (s *session) recordOutputTail(p []byte) {
	if len(p) == 0 {
		return
	}
	const maxTermOutputTailBytes = 64 << 10
	s.mu.Lock()
	if len(p) >= maxTermOutputTailBytes {
		s.outputTail = append(s.outputTail[:0], p[len(p)-maxTermOutputTailBytes:]...)
	} else {
		combined := len(s.outputTail) + len(p)
		if combined > maxTermOutputTailBytes {
			drop := combined - maxTermOutputTailBytes
			copy(s.outputTail, s.outputTail[drop:])
			s.outputTail = s.outputTail[:len(s.outputTail)-drop]
		}
		s.outputTail = append(s.outputTail, p...)
	}
	s.mu.Unlock()
}

func (s *session) snapshotOutputTail() []byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.outputTail)
}

func (s *session) emitRawOutput(p []byte) {
	s.mu.Lock()
	if len(s.rawTaps) == 0 {
		s.mu.Unlock()
		return
	}
	taps := make([]func([]byte), 0, len(s.rawTaps))
	for _, fn := range s.rawTaps {
		taps = append(taps, fn)
	}
	s.mu.Unlock()
	var chunk []byte
	if p != nil {
		chunk = make([]byte, len(p))
		copy(chunk, p)
	}
	for _, fn := range taps {
		fn(chunk)
	}
}

func (s *session) drainRawTapsLocked() []func([]byte) {
	if len(s.rawTaps) == 0 {
		return nil
	}
	out := make([]func([]byte), 0, len(s.rawTaps))
	for _, fn := range s.rawTaps {
		out = append(out, fn)
	}
	s.rawTaps = nil
	return out
}

func terminateProcessAndTerm(term *terminal.Terminal, proc *ptyProc, readDone chan struct{}) {
	if term != nil {
		_ = term.Close()
	}
	if proc != nil {
		_ = proc.Close()
		select {
		case <-proc.Exited():
		case <-time.After(300 * time.Millisecond):
			_ = proc.Kill()
			select {
			case <-proc.Exited():
			case <-time.After(500 * time.Millisecond):
			}
		}
	}
	if readDone != nil {
		select {
		case <-readDone:
		case <-time.After(500 * time.Millisecond):
		}
	}
}
