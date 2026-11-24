//go:build !ios && !android

package termsvc

import (
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/plugins/terminal"
	_ "kong/internal/fdlimit"
	"kong/internal/resourcediag"
)

var (
	ErrServiceClosed   = errors.New("termsvc: service closed")
	ErrSessionNotFound = errors.New("termsvc: session not found")
	ErrSessionExists   = errors.New("termsvc: session already exists")
	ErrInvalidParams   = errors.New("termsvc: invalid parameters")
)

const (
	// Turn off full-screen app mouse/focus/kitty modes if a child dies without cleanup.
	leftModes          = "\x1b[?9;1000;1002;1003;1004;1005;1006;1015;1016l\x1b[=0;1u\x1b[>4;0m\x1b[?25h"
	maxFrameChunkBytes = 512 << 10
	mirrorCoalesceRate = 8 * time.Millisecond // ~120fps max burst coalescing
)

var libEnvOnce sync.Once

// ensureGhosttyLibraryEnv locates libghostty-vt next to a parent .app bundle's
// Resources dir or standalone server tarball lib/ dir when MYGO_GHOSTTY_VT is unset.
func ensureGhosttyLibraryEnv() {
	libEnvOnce.Do(func() {
		if os.Getenv("MYGO_GHOSTTY_VT") != "" {
			return
		}
		exe, err := os.Executable()
		if err != nil {
			return
		}
		if real, err := filepath.EvalSymlinks(exe); err == nil {
			exe = real
		}
		exeDir := filepath.Dir(exe)
		parentDir := filepath.Dir(exeDir)
		libName := ghosttyLibFilename()
		for _, cand := range []string{
			filepath.Join(parentDir, "Resources", libName),
			filepath.Join(exeDir, "lib", libName),
			filepath.Join(exeDir, libName),
			filepath.Join(parentDir, "lib", libName),
		} {
			if info, err := os.Stat(cand); err == nil && !info.IsDir() {
				_ = os.Setenv("MYGO_GHOSTTY_VT", cand)
				return
			}
		}
	})
}

func ghosttyLibFilename() string {
	switch runtime.GOOS {
	case "darwin":
		return "libghostty-vt.dylib"
	case "windows":
		return "ghostty-vt.dll"
	default:
		return "libghostty-vt.so"
	}
}

type Service struct {
	onIndex       func([]SessionInfo)
	onEvent       func(Event)
	resourceEvent func(resourcediag.Event)
	toolLaunch    func(sessionID, path string, argv []string) (string, []string, bool, error)
	toolLimitExit func(resourcediag.ToolLimitExit)

	mu       sync.Mutex
	closed   bool
	sessions map[string]*session
}

func NewService(onIndex func([]SessionInfo), onEvent func(Event)) *Service {
	return NewServiceWithResourceEvents(onIndex, onEvent, nil)
}

// NewServiceWithResourceEvents reports PTY process ownership when configured.
func NewServiceWithResourceEvents(onIndex func([]SessionInfo), onEvent func(Event), resourceEvent func(resourcediag.Event)) *Service {
	return &Service{
		onIndex:       onIndex,
		onEvent:       onEvent,
		resourceEvent: resourceEvent,
		sessions:      make(map[string]*session),
	}
}

// ConfigureToolLaunch installs the execution host policy before serving terminals.
func (s *Service) ConfigureToolLaunch(
	launch func(sessionID, path string, argv []string) (string, []string, bool, error),
	onLimitExit func(resourcediag.ToolLimitExit),
) {
	s.toolLaunch = launch
	s.toolLimitExit = onLimitExit
}

func (s *Service) Create(p CreateParams) (SessionInfo, error) {
	ensureGhosttyLibraryEnv()

	id := strings.TrimSpace(p.ID)
	if id == "" {
		id = "term-" + randomHex(8)
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return SessionInfo{}, ErrServiceClosed
	}
	if _, exists := s.sessions[id]; exists {
		s.mu.Unlock()
		return SessionInfo{}, fmt.Errorf("%w: %s", ErrSessionExists, id)
	}
	s.mu.Unlock()

	cols := p.Cols
	if cols <= 0 {
		cols = 80
	}
	rows := p.Rows
	if rows <= 0 {
		rows = 24
	}
	cwd, err := resolveCwd(p.Cwd)
	if err != nil {
		return SessionInfo{}, fmt.Errorf("%w: %v", ErrInvalidParams, err)
	}
	cursorStyle := parseCursorStyle(p.Cursor)

	now := time.Now().UTC()
	sess := &session{
		svc:            s,
		id:             id,
		projectID:      strings.TrimSpace(p.ProjectID),
		agentSessionID: strings.TrimSpace(p.AgentSessionID),
		initialCwd:     cwd,
		cwd:            cwd,
		origCommand:    slices.Clone(p.Command),
		origEnv:        slices.Clone(p.Env),
		cols:           cols,
		rows:           rows,
		cellW:          8,
		cellH:          16,
		scrollback:     p.Scrollback,
		cursor:         cursorStyle,
		noBlink:        p.NoBlink,
		createdAt:      now,
		updatedAt:      now,
		subs:           make(map[*mirrorSub]struct{}),
	}

	if err := sess.startProcess(cwd, p.Command, true); err != nil {
		return SessionInfo{}, err
	}

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		sess.close()
		return SessionInfo{}, ErrServiceClosed
	}
	if _, exists := s.sessions[id]; exists {
		s.mu.Unlock()
		sess.close()
		return SessionInfo{}, fmt.Errorf("%w: %s", ErrSessionExists, id)
	}
	s.sessions[id] = sess
	info := sess.snapshotInfo()
	s.mu.Unlock()

	s.emitIndex()
	return info, nil
}

func (s *Service) List() []SessionInfo {
	s.mu.Lock()
	list := make([]SessionInfo, 0, len(s.sessions))
	for _, sess := range s.sessions {
		list = append(list, sess.snapshotInfo())
	}
	s.mu.Unlock()
	sort.Slice(list, func(i, j int) bool {
		if !list[i].CreatedAt.Equal(list[j].CreatedAt) {
			return list[i].CreatedAt.Before(list[j].CreatedAt)
		}
		return list[i].ID < list[j].ID
	})
	return list
}

func (s *Service) Get(id string) (SessionInfo, bool) {
	sess := s.getSession(id)
	if sess == nil {
		return SessionInfo{}, false
	}
	return sess.snapshotInfo(), true
}

func (s *Service) Resize(p ResizeParams) (SessionInfo, error) {
	if p.Cols <= 0 || p.Rows <= 0 {
		return SessionInfo{}, fmt.Errorf("%w: cols and rows must be positive", ErrInvalidParams)
	}
	sess := s.getSession(p.TerminalID)
	if sess == nil {
		return SessionInfo{}, ErrSessionNotFound
	}
	info, changed := sess.resize(p.Cols, p.Rows, p.CellWidth, p.CellHeight)
	if changed {
		s.emitIndex()
	}
	return info, nil
}

func (s *Service) Clear(id string) (bool, error) {
	sess := s.getSession(id)
	if sess == nil {
		return false, ErrSessionNotFound
	}
	return sess.clearScreen(), nil
}

func (s *Service) Restart(p RestartParams) (SessionInfo, error) {
	sess := s.getSession(p.TerminalID)
	if sess == nil {
		return SessionInfo{}, ErrSessionNotFound
	}
	info, err := sess.restart(p.Cwd, p.Command)
	if err != nil {
		return SessionInfo{}, err
	}
	s.emitIndex()
	return info, nil
}

// BindAgentSession binds an active or exited terminal session to an owning Agent Session.
func (s *Service) BindAgentSession(terminalID, agentSessionID string) (SessionInfo, error) {
	terminalID = strings.TrimSpace(terminalID)
	if terminalID == "" {
		return SessionInfo{}, fmt.Errorf("%w: terminal_id is required", ErrInvalidParams)
	}
	sess := s.getSession(terminalID)
	if sess == nil {
		return SessionInfo{}, ErrSessionNotFound
	}
	agentSessionID = strings.TrimSpace(agentSessionID)
	sess.mu.Lock()
	if sess.closed {
		sess.mu.Unlock()
		return SessionInfo{}, ErrSessionNotFound
	}
	changed := sess.agentSessionID != agentSessionID
	if changed {
		if err := sess.forgetResourceTerminalLocked(); err != nil {
			sess.mu.Unlock()
			return SessionInfo{}, err
		}
		if sess.resourceProcess.PID > 0 {
			sess.resourceProcess.SessionID = agentSessionID
			s.resourceEvent(sess.resourceProcess)
		}
		sess.agentSessionID = agentSessionID
		sess.updatedAt = time.Now().UTC()
	}
	info := sess.infoLocked()
	var subs []*mirrorSub
	if changed {
		subs = sess.subsLocked()
	}
	sess.mu.Unlock()

	if changed {
		for _, sub := range subs {
			sub.enqueueMeta(info)
		}
		s.emitIndex()
	}
	return info, nil
}

// CloseByAgentSession closes all terminal sessions bound to agentSessionID.
func (s *Service) CloseByAgentSession(agentSessionID string) int {
	agentSessionID = strings.TrimSpace(agentSessionID)
	if agentSessionID == "" {
		return 0
	}
	return s.CloseMatching(func(info SessionInfo) bool {
		return info.AgentSessionID == agentSessionID
	})
}

// CloseByProject closes all terminal sessions created under projectID.
func (s *Service) CloseByProject(projectID string) int {
	projectID = strings.TrimSpace(projectID)
	if projectID == "" {
		return 0
	}
	return s.CloseMatching(func(info SessionInfo) bool {
		return info.ProjectID == projectID
	})
}

// CloseMatching terminates every terminal session for which match(info) reports true.
func (s *Service) CloseMatching(match func(SessionInfo) bool) int {
	if match == nil {
		return 0
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return 0
	}
	candidates := make([]*session, 0, len(s.sessions))
	for _, sess := range s.sessions {
		candidates = append(candidates, sess)
	}
	s.mu.Unlock()

	closed := 0
	for _, sess := range candidates {
		info := sess.snapshotInfo()
		if match(info) && s.CloseSession(info.ID) {
			closed++
		}
	}
	return closed
}

func (s *Service) CloseSession(id string) bool {
	s.mu.Lock()
	sess, ok := s.sessions[id]
	if ok {
		delete(s.sessions, id)
	}
	closedSvc := s.closed
	s.mu.Unlock()
	if !ok {
		return false
	}
	sess.close()
	if !closedSvc {
		s.emitIndex()
	}
	return true
}

func (s *Service) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	sessions := make([]*session, 0, len(s.sessions))
	for _, sess := range s.sessions {
		sessions = append(sessions, sess)
	}
	s.sessions = make(map[string]*session)
	s.mu.Unlock()

	var wg sync.WaitGroup
	for _, sess := range sessions {
		wg.Add(1)
		go func(target *session) {
			defer wg.Done()
			target.close()
		}(sess)
	}
	wg.Wait()
	return nil
}

func (s *Service) AttachInMemory(id string, onMeta func(SessionInfo)) (*StreamConn, SessionInfo, error) {
	sess := s.getSession(id)
	if sess == nil {
		return nil, SessionInfo{}, ErrSessionNotFound
	}
	serverRWC, clientRWC := newInMemoryFramePipe()
	sub, info, err := sess.attach(serverRWC)
	if err != nil {
		_ = serverRWC.Close()
		_ = clientRWC.Close()
		return nil, SessionInfo{}, err
	}
	go sub.serve()
	return NewClientStreamConn(clientRWC, onMeta), info, nil
}

// SubscribeRawOutput registers a low-overhead observer that receives unmodified PTY bytes
// read from terminal session id (and a nil slice on PTY EOF/close). The returned function
// unsubscribes the observer immediately so steady-state overhead returns to zero.
func (s *Service) SubscribeRawOutput(id string, onOutput func([]byte)) (func(), error) {
	sess := s.getSession(id)
	if sess == nil {
		return nil, ErrSessionNotFound
	}
	if onOutput == nil {
		return func() {}, nil
	}
	sess.mu.Lock()
	if sess.closed {
		sess.mu.Unlock()
		return nil, ErrSessionNotFound
	}
	if sess.rawTaps == nil {
		sess.rawTaps = make(map[uint64]func([]byte))
	}
	sess.nextRawTapID++
	tapID := sess.nextRawTapID
	sess.rawTaps[tapID] = onOutput
	exited := sess.exited
	sess.mu.Unlock()
	if exited {
		onOutput(nil)
	}
	return func() {
		sess.mu.Lock()
		delete(sess.rawTaps, tapID)
		sess.mu.Unlock()
	}, nil
}

// WriteInput writes raw bytes directly to the PTY of terminal session id without requiring
// a VT mirror attachment.
func (s *Service) WriteInput(id string, data []byte) error {
	sess := s.getSession(id)
	if sess == nil {
		return ErrSessionNotFound
	}
	sess.mu.Lock()
	if sess.closed || sess.bridge == nil {
		sess.mu.Unlock()
		return ErrSessionNotFound
	}
	bridge := sess.bridge
	sess.mu.Unlock()
	if len(data) == 0 {
		return nil
	}
	_, err := bridge.Write(data)
	return err
}

// AttachFrameConn attaches a FrameReadWriteCloser (e.g. a WebSocket connection)
// to terminal session id and blocks until the stream or session closes.
func (s *Service) AttachFrameConn(id string, rwc FrameReadWriteCloser) error {
	sess := s.getSession(id)
	if sess == nil {
		return ErrSessionNotFound
	}
	sub, _, err := sess.attach(rwc)
	if err != nil {
		return err
	}
	sub.serve()
	return nil
}

func (s *Service) getSession(id string) *session {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	return s.sessions[id]
}

func (s *Service) emitIndex() {
	if s.onIndex == nil {
		return
	}
	s.mu.Lock()
	closed := s.closed
	s.mu.Unlock()
	if closed {
		return
	}
	s.onIndex(s.List())
}

func (s *Service) emitEvent(ev Event) {
	if s.onEvent == nil {
		return
	}
	s.mu.Lock()
	closed := s.closed
	s.mu.Unlock()
	if closed {
		return
	}
	s.onEvent(ev)
}

type ptyBridge struct {
	proc     *ptyProc
	mu       sync.Mutex
	lastCols int
	lastRows int
	lastW    int
	lastH    int
	eofCh    chan struct{}
	eofOnce  sync.Once
}

func newPTYBridge(proc *ptyProc, cols, rows, cellW, cellH int) *ptyBridge {
	return &ptyBridge{
		proc:     proc,
		lastCols: cols,
		lastRows: rows,
		lastW:    cols * cellW,
		lastH:    rows * cellH,
		eofCh:    make(chan struct{}),
	}
}

func (b *ptyBridge) Read([]byte) (int, error) {
	<-b.eofCh
	return 0, io.EOF
}

func (b *ptyBridge) Write(p []byte) (int, error) {
	select {
	case <-b.proc.Exited():
		return len(p), nil
	default:
	}
	return b.proc.Write(p)
}

func (b *ptyBridge) ResizePixels(cols, rows, cellW, cellH int) error {
	cols = max(cols, 1)
	rows = max(rows, 1)
	w := cols * max(cellW, 0)
	h := rows * max(cellH, 0)

	b.mu.Lock()
	if cols == b.lastCols && rows == b.lastRows && w == b.lastW && h == b.lastH {
		b.mu.Unlock()
		return nil
	}
	b.lastCols, b.lastRows, b.lastW, b.lastH = cols, rows, w, h
	b.mu.Unlock()

	select {
	case <-b.proc.Exited():
		return nil
	default:
	}
	return b.proc.Resize(cols, rows, w, h)
}

func (b *ptyBridge) Close() error {
	b.eofOnce.Do(func() {
		close(b.eofCh)
	})
	return b.proc.Close()
}

type session struct {
	svc *Service
	id  string

	mirrorMu sync.Mutex

	mu             sync.Mutex
	projectID      string
	agentSessionID string
	title          string
	initialCwd     string
	cwd            string
	shell          string
	origCommand    []string
	origEnv        []string
	cols           int
	rows           int
	cellW          int
	cellH          int
	scrollback     int
	cursor         terminal.CursorStyle
	noBlink        bool
	theme          *terminal.Theme
	exited         bool
	exitCode       int
	bellSeq        uint64
	createdAt      time.Time
	updatedAt      time.Time
	closed         bool
	gen            uint64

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

func (s *session) snapshotInfo() SessionInfo {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.infoLocked()
}

func (s *session) infoLocked() SessionInfo {
	return SessionInfo{
		ID:             s.id,
		ProjectID:      s.projectID,
		AgentSessionID: s.agentSessionID,
		Title:          s.title,
		Cwd:            s.cwd,
		InitialCwd:     s.initialCwd,
		Shell:          s.shell,
		Cols:           s.cols,
		Rows:           s.rows,
		Exited:         s.exited,
		ExitCode:       s.exitCode,
		BellSeq:        s.bellSeq,
		CreatedAt:      s.createdAt,
		UpdatedAt:      s.updatedAt,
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

	go s.readPTY(gen, proc, bridge, term, shellDir, readDone, resourceProcess, receipt)
	return nil
}

func (s *session) readPTY(gen uint64, proc *ptyProc, bridge *ptyBridge, term *terminal.Terminal, shellDir string, readDone chan struct{}, resourceProcess resourcediag.Event, receipt *toolLimitReceipt) {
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
	s.svc.emitEvent(Event{
		TerminalID: s.id,
		Kind:       "exited",
		ExitCode:   code,
	})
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
	s.svc.emitEvent(Event{
		TerminalID: s.id,
		Kind:       "title",
		Title:      title,
	})
	s.svc.emitIndex()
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
	s.svc.emitEvent(Event{
		TerminalID: s.id,
		Kind:       "bell",
	})
	s.svc.emitIndex()
}

func (s *session) handleNotify(title, body string) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.updatedAt = time.Now().UTC()
	s.mu.Unlock()

	s.svc.emitEvent(Event{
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
	s.svc.emitEvent(Event{
		TerminalID: s.id,
		Kind:       "cwd",
		Cwd:        dir,
	})
	s.svc.emitIndex()
}

func (s *session) notifyMirrors() {
	s.mu.Lock()
	subs := s.subsLocked()
	s.mu.Unlock()
	for _, sub := range subs {
		sub.notify()
	}
}

func (s *session) resize(cols, rows, cellW, cellH int) (SessionInfo, bool) {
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

func (s *session) restart(newCwd string, newCmd []string) (SessionInfo, error) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return SessionInfo{}, ErrSessionNotFound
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
		return SessionInfo{}, fmt.Errorf("%w: %v", ErrInvalidParams, err)
	}

	// Stop existing PTY + terminal and reset attached mirrors under mirrorMu so
	// no Mirror.Frame runs on the freed terminal.
	s.mirrorMu.Lock()
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		s.mirrorMu.Unlock()
		return SessionInfo{}, ErrSessionNotFound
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
		return SessionInfo{}, err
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

func (s *session) attach(rwc FrameReadWriteCloser) (*mirrorSub, SessionInfo, error) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil, SessionInfo{}, ErrSessionNotFound
	}
	info := s.infoLocked()
	sub := &mirrorSub{
		sess:        s,
		rwc:         rwc,
		wake:        make(chan struct{}, 1),
		done:        make(chan struct{}),
		pendingMeta: &info,
	}
	s.subs[sub] = struct{}{}
	s.mu.Unlock()
	sub.notify()
	return sub, info, nil
}

func (s *session) detach(sub *mirrorSub) {
	s.mu.Lock()
	delete(s.subs, sub)
	s.mu.Unlock()
}

type mirrorSub struct {
	sess *session
	rwc  FrameReadWriteCloser
	wake chan struct{}
	done chan struct{}

	mu          sync.Mutex
	closed      bool
	pendingMeta *SessionInfo
	mirror      *terminal.Mirror
	mirrorTerm  *terminal.Terminal
	needReset   bool

	closeOnce sync.Once
	writeMu   sync.Mutex
}

func (sub *mirrorSub) notify() {
	select {
	case sub.wake <- struct{}{}:
	default:
	}
}

func (sub *mirrorSub) enqueueMeta(info SessionInfo) {
	cp := info
	sub.mu.Lock()
	if !sub.closed {
		sub.pendingMeta = &cp
	}
	sub.mu.Unlock()
	sub.notify()
}

func (sub *mirrorSub) takeMeta() *SessionInfo {
	sub.mu.Lock()
	defer sub.mu.Unlock()
	m := sub.pendingMeta
	sub.pendingMeta = nil
	return m
}

func (sub *mirrorSub) markReset() {
	sub.mu.Lock()
	sub.needReset = true
	sub.mu.Unlock()
	sub.notify()
}

func (sub *mirrorSub) resetMirror() {
	sub.mu.Lock()
	m := sub.mirror
	sub.mirror = nil
	sub.mirrorTerm = nil
	sub.needReset = false
	sub.mu.Unlock()
	if m != nil {
		m.Close()
	}
}

func (sub *mirrorSub) close() {
	sub.closeOnce.Do(func() {
		sub.mu.Lock()
		sub.closed = true
		m := sub.mirror
		sub.mirror = nil
		sub.mirrorTerm = nil
		sub.mu.Unlock()
		if m != nil {
			m.Close()
		}
		close(sub.done)
		_ = sub.rwc.Close()
		sub.sess.detach(sub)
	})
}

func (sub *mirrorSub) writeFrame(frame []byte) error {
	sub.writeMu.Lock()
	defer sub.writeMu.Unlock()
	return sub.rwc.WriteFrame(frame)
}

func (sub *mirrorSub) sendFrameChunks(cols, rows int, frame []byte) error {
	for len(frame) > 0 {
		chunk := frame
		if len(chunk) > maxFrameChunkBytes {
			chunk = frame[:maxFrameChunkBytes]
		}
		if err := sub.writeFrame(encodeFrameMsg(cols, rows, chunk)); err != nil {
			return err
		}
		frame = frame[len(chunk):]
	}
	return nil
}

func (sub *mirrorSub) nextFrame() (frame []byte, cols, rows int, due, ok bool) {
	sess := sub.sess
	sess.mirrorMu.Lock()
	defer sess.mirrorMu.Unlock()

	sess.mu.Lock()
	closed := sess.closed
	term := sess.term
	sess.mu.Unlock()
	if closed {
		return nil, 0, 0, false, false
	}
	if term == nil {
		// Wait across PTY/terminal replacement in restart without closing the
		// viewer stream; startProcess and enqueueMeta wake the pump once ready.
		return nil, 0, 0, false, true
	}

	sub.mu.Lock()
	if sub.closed {
		sub.mu.Unlock()
		return nil, 0, 0, false, false
	}
	if sub.mirrorTerm != term || sub.mirror == nil {
		if sub.mirror != nil {
			sub.mirror.Close()
			sub.mirror = nil
		}
		m, err := term.NewMirror()
		if err != nil {
			sub.mu.Unlock()
			return nil, 0, 0, false, false
		}
		sub.mirror = m
		sub.mirrorTerm = term
		sub.needReset = false
	} else if sub.needReset {
		sub.mirror.Reset()
		sub.needReset = false
	}
	m := sub.mirror
	sub.mu.Unlock()

	frame, due = m.Frame()
	cols, rows = term.Size()
	return frame, cols, rows, due, true
}

func (sub *mirrorSub) serve() {
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		sub.pump()
	}()
	sub.readLoop()
	sub.close()
	wg.Wait()
}

func (sub *mirrorSub) readLoop() {
	for {
		msg, err := sub.rwc.ReadFrame()
		if err != nil {
			return
		}
		if len(msg) == 0 {
			continue
		}
		switch msg[0] {
		case OpInput:
			if len(msg) > 1 {
				sub.sess.sendInput(msg[1:])
			}
		case OpResize:
			if len(msg) >= 9 {
				cols := int(binary.BigEndian.Uint16(msg[1:3]))
				rows := int(binary.BigEndian.Uint16(msg[3:5]))
				cellW := int(binary.BigEndian.Uint16(msg[5:7]))
				cellH := int(binary.BigEndian.Uint16(msg[7:9]))
				if cols > 0 && rows > 0 {
					_, _ = sub.sess.svc.Resize(ResizeParams{
						TerminalID: sub.sess.id,
						Cols:       cols,
						Rows:       rows,
						CellWidth:  cellW,
						CellHeight: cellH,
					})
				}
			}
		case OpClear:
			sub.sess.clearScreen()
		case OpTheme:
			if len(msg) > 1 {
				var wt wireTheme
				if json.Unmarshal(msg[1:], &wt) == nil {
					sub.sess.useTheme(wireToTheme(wt))
				}
			}
		case OpReset:
			sub.markReset()
		}
	}
}

func (sub *mirrorSub) pump() {
	defer sub.close()

	var (
		lastFrameAt time.Time
		holdSince   time.Time
		timer       *time.Timer
		timerCh     <-chan time.Time
		dirty       bool
	)
	stopTimer := func() {
		if timer != nil {
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			timer = nil
			timerCh = nil
		}
	}
	armTimer := func(d time.Duration) {
		if d < time.Millisecond {
			d = time.Millisecond
		}
		if timer == nil {
			timer = time.NewTimer(d)
			timerCh = timer.C
			return
		}
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
		timer.Reset(d)
		timerCh = timer.C
	}
	defer stopTimer()

	for {
		if meta := sub.takeMeta(); meta != nil {
			if err := sub.writeFrame(encodeMetaMsg(*meta)); err != nil {
				return
			}
		}

		if dirty {
			if !lastFrameAt.IsZero() {
				if wait := mirrorCoalesceRate - time.Since(lastFrameAt); wait > 0 {
					if timerCh == nil {
						armTimer(wait)
					}
					goto waitNext
				}
			}
			frame, cols, rows, due, ok := sub.nextFrame()
			if !ok {
				return
			}
			if due {
				if holdSince.IsZero() {
					holdSince = time.Now()
				}
				rem := 1010*time.Millisecond - time.Since(holdSince)
				if rem <= 0 {
					rem = 16 * time.Millisecond
				}
				if timerCh == nil {
					armTimer(min(rem, 100*time.Millisecond))
				}
				goto waitNext
			}
			holdSince = time.Time{}
			dirty = false
			stopTimer()
			if len(frame) > 0 {
				if err := sub.sendFrameChunks(cols, rows, frame); err != nil {
					return
				}
				lastFrameAt = time.Now()
			}
		}

	waitNext:
		select {
		case <-sub.done:
			return
		case <-sub.wake:
			dirty = true
		case <-timerCh:
			timerCh = nil
			dirty = true
		}
	}
}

type inMemoryFrameEndpoint struct {
	in      <-chan []byte
	out     chan<- []byte
	closed  <-chan struct{}
	closeFn func()
}

func newInMemoryFramePipe() (FrameReadWriteCloser, FrameReadWriteCloser) {
	s2c := make(chan []byte, 256)
	c2s := make(chan []byte, 256)
	closed := make(chan struct{})
	var closeOnce sync.Once
	closeFn := func() {
		closeOnce.Do(func() {
			close(closed)
		})
	}
	serverEnd := &inMemoryFrameEndpoint{in: c2s, out: s2c, closed: closed, closeFn: closeFn}
	clientEnd := &inMemoryFrameEndpoint{in: s2c, out: c2s, closed: closed, closeFn: closeFn}
	return serverEnd, clientEnd
}

func (e *inMemoryFrameEndpoint) ReadFrame() ([]byte, error) {
	select {
	case <-e.closed:
		return nil, io.EOF
	case b := <-e.in:
		return b, nil
	}
}

func (e *inMemoryFrameEndpoint) WriteFrame(b []byte) error {
	cp := append([]byte(nil), b...)
	select {
	case <-e.closed:
		return io.ErrClosedPipe
	case e.out <- cp:
		return nil
	}
}

func (e *inMemoryFrameEndpoint) Close() error {
	e.closeFn()
	return nil
}

func resolveCwd(dir string) (string, error) {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil || home == "" {
			return "/", nil
		}
		return home, nil
	}
	if dir == "~" || strings.HasPrefix(dir, "~/") {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			if dir == "~" {
				dir = home
			} else {
				dir = filepath.Join(home, dir[2:])
			}
		}
	}
	dir = filepath.Clean(dir)
	info, err := os.Stat(dir)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", fmt.Errorf("not a directory: %s", dir)
	}
	return dir, nil
}

func resolveCommand(cmd []string) (string, []string, error) {
	if len(cmd) > 0 {
		path, err := exec.LookPath(cmd[0])
		if err != nil {
			return "", nil, err
		}
		return path, slices.Clone(cmd), nil
	}
	if runtime.GOOS == "windows" {
		for _, candidate := range []string{"pwsh.exe", "powershell.exe", strings.TrimSpace(os.Getenv("COMSPEC")), "cmd.exe"} {
			if candidate == "" {
				continue
			}
			if path, err := exec.LookPath(candidate); err == nil {
				return path, []string{filepath.Base(path)}, nil
			}
		}
		return "cmd.exe", []string{"cmd.exe"}, nil
	}
	shell := strings.TrimSpace(os.Getenv("SHELL"))
	if shell == "" {
		if runtime.GOOS == "darwin" {
			shell = "/bin/zsh"
		} else {
			shell = "/bin/sh"
		}
	}
	path, err := exec.LookPath(shell)
	if err != nil {
		if runtime.GOOS == "darwin" {
			path = "/bin/zsh"
		} else {
			path = "/bin/sh"
		}
	}
	return path, []string{"-" + filepath.Base(path)}, nil
}

func buildEnvironment(extra []string) []string {
	env := os.Environ()
	set := func(kv string) {
		k, _, ok := strings.Cut(kv, "=")
		if !ok || k == "" {
			return
		}
		for i, e := range env {
			ek, _, hasEq := strings.Cut(e, "=")
			if !hasEq {
				continue
			}
			if (runtime.GOOS == "windows" && strings.EqualFold(ek, k)) || ek == k {
				env[i] = kv
				return
			}
		}
		env = append(env, kv)
	}
	set("TERM=xterm-256color")
	set("COLORTERM=truecolor")
	if os.Getenv("LANG") == "" && os.Getenv("LC_ALL") == "" && os.Getenv("LC_CTYPE") == "" {
		set("LANG=en_US.UTF-8")
	}
	for _, kv := range extra {
		set(kv)
	}
	return env
}

func parseCursorStyle(s string) terminal.CursorStyle {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "bar":
		return terminal.CursorBar
	case "underline":
		return terminal.CursorUnderline
	default:
		return terminal.CursorBlock
	}
}

func zshEnvironment(env []string) ([]string, string, error) {
	dir, err := os.MkdirTemp("", "kong-zsh-")
	if err != nil {
		return nil, "", err
	}
	if err := os.WriteFile(filepath.Join(dir, ".zshenv"), []byte(zshIntegration), 0o600); err != nil {
		_ = os.RemoveAll(dir)
		return nil, "", err
	}
	clean := make([]string, 0, len(env)+2)
	var original string
	var hadOriginal bool
	for _, entry := range env {
		if value, ok := strings.CutPrefix(entry, "ZDOTDIR="); ok {
			original, hadOriginal = value, true
		} else if !strings.HasPrefix(entry, "KONG_TERMINAL_ZDOTDIR=") {
			clean = append(clean, entry)
		}
	}
	if hadOriginal {
		clean = append(clean, "KONG_TERMINAL_ZDOTDIR="+original)
	}
	return append(clean, "ZDOTDIR="+dir), dir, nil
}

const zshIntegration = `if (( ${+KONG_TERMINAL_ZDOTDIR} )); then
  export ZDOTDIR=$KONG_TERMINAL_ZDOTDIR
  unset KONG_TERMINAL_ZDOTDIR
else
  unset ZDOTDIR
fi
[[ ! -r ${ZDOTDIR-$HOME}/.zshenv ]] || source -- "${ZDOTDIR-$HOME}/.zshenv"
[[ -o interactive ]] || return

typeset -gi __p9k_force_term_shell_integration=1

_kong_report_pwd() {
  emulate -L zsh
  setopt localoptions nomultibyte
  local p=$PWD out="" i c hex
  for (( i = 1; i <= ${#p}; i++ )); do
    c=${p[i]}
    case $c in
      [A-Za-z0-9._~/-]) out+=$c ;;
      *)
        printf -v hex '%%%02X' "'$c" 2>/dev/null || hex=$c
        out+=$hex
        ;;
    esac
  done
  printf '\e]7;file://%s%s\a' "${HOST:-localhost}" "$out"
}

_kong_mark_prompt() {
  local code=$?
  emulate -L zsh
  if ! zle; then
    printf '\e]133;D;%d\a' $code
  fi
  _kong_report_pwd
  [[ -o promptpercent ]] || return
  local start=$'%{\e]133;A;cl=line;redraw=1\a%}' input=$'%{\e]133;B\a%}'
  local continuation=$'%{\e]133;P;k=s\a%}'
  if [[ $PS1 != *$'\e]133;'* ]]; then
    PS1=$start${PS1//$'\n'/$'\n'$continuation}$input
  fi
  [[ $PS2 == *$'\e]133;'* ]] || PS2=$continuation$PS2$input
}
_kong_command_start() {
  printf '\e]133;C\a'
}
_kong_install_marks() {
  emulate -L zsh
  autoload -Uz add-zsh-hook
  add-zsh-hook -d precmd _kong_install_marks
  add-zsh-hook precmd _kong_mark_prompt
  add-zsh-hook preexec _kong_command_start
  _kong_mark_prompt
}
typeset -ga precmd_functions
precmd_functions+=(_kong_install_marks)
`

func randomHex(nBytes int) string {
	buf := make([]byte, nBytes)
	_, _ = rand.Read(buf)
	return hex.EncodeToString(buf)
}
