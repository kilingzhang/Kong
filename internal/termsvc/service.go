//go:build !ios && !android

package termsvc

import (
	"errors"
	"fmt"
	"io"
	_ "kong/internal/fdlimit"
	"kong/internal/kongproto"
	"kong/internal/resourcediag"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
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

	// How long a viewer waits for its next picture after one came. Each picture
	// is worked out here, sent, and has the viewer's window drawn anew, so a
	// program that prints without end gets one for each refresh of an ordinary
	// display, and a terminal somebody works in one for each of a fast one.
	printingFrameStep = 15 * time.Millisecond
	workedInFrameStep = 8 * time.Millisecond
	workedInFor       = time.Second // after a key, the mouse or a new size
	unseenFrameStep   = time.Second // for a viewer whose terminal nobody can see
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
	onIndex       func([]kongproto.SessionInfo)
	onEvent       func(kongproto.Event)
	resourceEvent func(resourcediag.Event)
	toolLaunch    func(sessionID, path string, argv []string) (string, []string, bool, error)
	toolLimitExit func(resourcediag.ToolLimitExit)

	mu                 sync.Mutex
	closed             bool
	sessions           map[string]*session
	closedHistoryOrder []string
	closedHistories    map[string][]byte
}

const maxClosedTermHistories = 16

func NewService(onIndex func([]kongproto.SessionInfo), onEvent func(kongproto.Event)) *Service {
	return NewServiceWithResourceEvents(onIndex, onEvent, nil)
}

// NewServiceWithResourceEvents reports PTY process ownership when configured.
func NewServiceWithResourceEvents(onIndex func([]kongproto.SessionInfo), onEvent func(kongproto.Event), resourceEvent func(resourcediag.Event)) *Service {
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

func (s *Service) Create(p kongproto.CreateParams) (kongproto.SessionInfo, error) {
	ensureGhosttyLibraryEnv()

	id := strings.TrimSpace(p.ID)
	if id == "" {
		id = "term-" + randomHex(8)
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return kongproto.SessionInfo{}, ErrServiceClosed
	}
	if _, exists := s.sessions[id]; exists {
		s.mu.Unlock()
		return kongproto.SessionInfo{}, fmt.Errorf("%w: %s", ErrSessionExists, id)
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
		return kongproto.SessionInfo{}, fmt.Errorf("%w: %v", ErrInvalidParams, err)
	}
	cursorStyle := parseCursorStyle(p.Cursor)

	now := time.Now().UTC()
	sess := &session{
		svc:              s,
		id:               id,
		projectID:        strings.TrimSpace(p.ProjectID),
		agentSessionID:   strings.TrimSpace(p.AgentSessionID),
		agentSessionHost: strings.TrimSpace(p.AgentSessionHost),
		initialCwd:       cwd,
		cwd:              cwd,
		origCommand:      slices.Clone(p.Command),
		origEnv:          slices.Clone(p.Env),
		cols:             cols,
		rows:             rows,
		cellW:            8,
		cellH:            16,
		scrollback:       p.Scrollback,
		cursor:           cursorStyle,
		noBlink:          p.NoBlink,
		createdAt:        now,
		updatedAt:        now,
		subs:             make(map[*mirrorSub]struct{}),
	}

	if err := sess.startProcess(cwd, p.Command, true); err != nil {
		return kongproto.SessionInfo{}, err
	}

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		sess.close()
		return kongproto.SessionInfo{}, ErrServiceClosed
	}
	if _, exists := s.sessions[id]; exists {
		s.mu.Unlock()
		sess.close()
		return kongproto.SessionInfo{}, fmt.Errorf("%w: %s", ErrSessionExists, id)
	}
	s.sessions[id] = sess
	info := sess.snapshotInfo()
	s.mu.Unlock()

	s.emitIndex()
	return info, nil
}

func (s *Service) List() []kongproto.SessionInfo {
	s.mu.Lock()
	list := make([]kongproto.SessionInfo, 0, len(s.sessions))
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

func (s *Service) Get(id string) (kongproto.SessionInfo, bool) {
	sess := s.getSession(id)
	if sess == nil {
		return kongproto.SessionInfo{}, false
	}
	return sess.snapshotInfo(), true
}

func (s *Service) Resize(p kongproto.ResizeParams) (kongproto.SessionInfo, error) {
	if p.Cols <= 0 || p.Rows <= 0 {
		return kongproto.SessionInfo{}, fmt.Errorf("%w: cols and rows must be positive", ErrInvalidParams)
	}
	sess := s.getSession(p.TerminalID)
	if sess == nil {
		return kongproto.SessionInfo{}, ErrSessionNotFound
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

func (s *Service) Restart(p kongproto.RestartParams) (kongproto.SessionInfo, error) {
	sess := s.getSession(p.TerminalID)
	if sess == nil {
		return kongproto.SessionInfo{}, ErrSessionNotFound
	}
	info, err := sess.restart(p.Cwd, p.Command)
	if err != nil {
		return kongproto.SessionInfo{}, err
	}
	s.emitIndex()
	return info, nil
}

// BindAgentSession binds an active or exited terminal session to an owning Agent Session.
func (s *Service) BindAgentSession(p kongproto.BindSessionParams) (kongproto.SessionInfo, error) {
	terminalID := strings.TrimSpace(p.TerminalID)
	if terminalID == "" {
		return kongproto.SessionInfo{}, fmt.Errorf("%w: terminal_id is required", ErrInvalidParams)
	}
	sess := s.getSession(terminalID)
	if sess == nil {
		return kongproto.SessionInfo{}, ErrSessionNotFound
	}
	agentSessionID, host := strings.TrimSpace(p.AgentSessionID), strings.TrimSpace(p.AgentSessionHost)
	sess.mu.Lock()
	if sess.closed {
		sess.mu.Unlock()
		return kongproto.SessionInfo{}, ErrSessionNotFound
	}
	changed := sess.agentSessionID != agentSessionID || sess.agentSessionHost != host
	if sess.agentSessionID != agentSessionID {
		if err := sess.forgetResourceTerminalLocked(); err != nil {
			sess.mu.Unlock()
			return kongproto.SessionInfo{}, err
		}
		if sess.resourceProcess.PID > 0 {
			sess.resourceProcess.SessionID = agentSessionID
			s.resourceEvent(sess.resourceProcess)
		}
	}
	if changed {
		sess.agentSessionID, sess.agentSessionHost = agentSessionID, host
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
	return s.CloseMatching(func(info kongproto.SessionInfo) bool {
		return info.AgentSessionID == agentSessionID
	})
}

// CloseByProject closes all terminal sessions created under projectID.
func (s *Service) CloseByProject(projectID string) int {
	projectID = strings.TrimSpace(projectID)
	if projectID == "" {
		return 0
	}
	return s.CloseMatching(func(info kongproto.SessionInfo) bool {
		return info.ProjectID == projectID
	})
}

// CloseMatching terminates every terminal session for which match(info) reports true.
func (s *Service) CloseMatching(match func(kongproto.SessionInfo) bool) int {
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
	if hist := sess.snapshotOutputTail(); len(hist) > 0 {
		s.mu.Lock()
		s.recordClosedHistoryLocked(id, hist)
		s.mu.Unlock()
	}
	sess.close()
	if !closedSvc {
		s.emitIndex()
	}
	return true
}

func (s *Service) recordClosedHistoryLocked(id string, hist []byte) {
	if id == "" || len(hist) == 0 {
		return
	}
	if s.closedHistories == nil {
		s.closedHistories = make(map[string][]byte, maxClosedTermHistories)
	}
	if _, exists := s.closedHistories[id]; exists {
		s.closedHistoryOrder = slices.DeleteFunc(s.closedHistoryOrder, func(v string) bool { return v == id })
	}
	for len(s.closedHistoryOrder) >= maxClosedTermHistories {
		oldest := s.closedHistoryOrder[0]
		s.closedHistoryOrder = s.closedHistoryOrder[1:]
		delete(s.closedHistories, oldest)
	}
	s.closedHistoryOrder = append(s.closedHistoryOrder, id)
	s.closedHistories[id] = slices.Clone(hist)
}

// ClosedHistory returns the bounded terminal output tail captured when session id closed.
func (s *Service) ClosedHistory(id string) ([]byte, bool) {
	if s == nil || id == "" {
		return nil, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	hist, ok := s.closedHistories[id]
	if !ok {
		return nil, false
	}
	return slices.Clone(hist), true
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
func (s *Service) AttachFrameConn(id string, rwc kongproto.FrameReadWriteCloser) error {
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

func (s *Service) emitEvent(ev kongproto.Event) {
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
