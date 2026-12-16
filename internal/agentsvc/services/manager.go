//go:build !ios && !android

package services

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"kong/internal/agentproto"
	"kong/internal/resourcediag"
)

var (
	ErrInvalidService   = errors.New("invalid session service")
	ErrServiceNotFound  = errors.New("session service not found")
	ErrServiceNameInUse = errors.New("session service name already running")
	ErrServiceLimit     = errors.New("session service limit reached")
)

const (
	maxServicesPerSession = 16
	defaultStartWait      = 1200 * time.Millisecond
	maxStartWait          = 10 * time.Second
	stopGrace             = 5 * time.Second
	stopWait              = 10 * time.Second
	stopPollInterval      = 50 * time.Millisecond
	adoptPollInterval     = 10 * time.Second
	stoppedRetention      = 7 * 24 * time.Hour
)

// Options configures the detached session service manager.
type Options struct {
	StateDir      string
	Now           func() time.Time
	EnvForSession func(sessionID string) []string
	Diag          func(category, event string, fields map[string]any)
	OnChanged     func(sessionID string, services []agentproto.SessionService)
	// OnEnded hears of a service that ended by itself after Start had returned.
	OnEnded func(agentproto.SessionService)
	// KeepOnClose leaves service processes running when the manager closes so a
	// Kong restart can adopt them. Tests normally set this to false.
	KeepOnClose bool
}

type managedService struct {
	svc      agentproto.SessionService
	cmd      *execCmd
	done     chan struct{}
	doneOnce sync.Once
	stopping bool
	adopted  bool
	removed  bool
	// up is set once whoever started it heard that it runs.
	up       bool
	pollStop chan struct{}
}

// Manager owns provider-independent long-running processes.
type Manager struct {
	mu           sync.Mutex
	opts         Options
	byID         map[string]*managedService
	bySess       map[string][]string
	starting     map[string]int
	startingName map[string][]string
	closed       bool
	now          func() time.Time
	state        *serviceStore
	endedAway    []agentproto.SessionService // ended while Kong was not running
}

// NewManager loads persisted service records and adopts processes that are
// still alive from a previous Kong process.
func NewManager(opts Options) (*Manager, error) {
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	m := &Manager{
		opts:         opts,
		byID:         make(map[string]*managedService),
		bySess:       make(map[string][]string),
		starting:     make(map[string]int),
		startingName: make(map[string][]string),
		now:          now,
		state:        newServiceStore(opts.StateDir),
	}
	records, err := m.state.loadAll()
	if err != nil {
		return nil, err
	}
	changed := make(map[string]bool)
	for _, record := range records {
		if !serviceIsLive(record.State) && record.UpdatedAtMs > 0 &&
			now().Sub(time.UnixMilli(record.UpdatedAtMs)) > stoppedRetention {
			_ = m.state.remove(record.SessionID, record.ID)
			continue
		}
		if record.State != agentproto.SessionServiceRunning && record.State != agentproto.SessionServiceStarting {
			m.index(&managedService{svc: record})
			continue
		}
		ms := &managedService{svc: record, adopted: true, up: true}
		if processAliveAt(record.PID, record.ProcStartedAtMicros) {
			ms.svc.State = agentproto.SessionServiceRunning
			ms.done = make(chan struct{})
			ms.pollStop = make(chan struct{})
			m.index(ms)
			go m.pollAdopted(ms)
		} else {
			ms.svc.State = agentproto.SessionServiceStopped
			ms.svc.Error = "process exited while Kong was not running"
			ms.svc.StoppedAtMs = now().UnixMilli()
			ms.svc.UpdatedAtMs = ms.svc.StoppedAtMs
			_ = m.state.save(ms.svc)
			m.index(ms)
			m.endedAway = append(m.endedAway, ms.svc)
		}
		changed[record.SessionID] = true
	}
	for sessionID := range changed {
		m.notify(sessionID)
	}
	return m, nil
}

// Start launches one detached service for sessionID under defaultCwd.
func (m *Manager) Start(ctx context.Context, sessionID, projectID, defaultCwd string, req agentproto.SessionServiceStartRequest) (agentproto.SessionServiceStartResult, error) {
	if m == nil {
		return agentproto.SessionServiceStartResult{}, ErrInvalidService
	}
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return agentproto.SessionServiceStartResult{}, fmt.Errorf("%w: session_id is required", ErrInvalidService)
	}
	command := strings.TrimSpace(req.Command)
	if command == "" {
		return agentproto.SessionServiceStartResult{}, fmt.Errorf("%w: command is required", ErrInvalidService)
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		name = serviceNameFromCommand(command)
	}
	if len(name) > 80 {
		return agentproto.SessionServiceStartResult{}, fmt.Errorf("%w: name is too long", ErrInvalidService)
	}
	cwd, err := resolveServiceCwd(defaultCwd, req.Cwd)
	if err != nil {
		return agentproto.SessionServiceStartResult{}, err
	}
	if req.Port < 0 || req.Port > 65535 {
		return agentproto.SessionServiceStartResult{}, fmt.Errorf("%w: invalid port", ErrInvalidService)
	}
	if req.Port > 0 && probeTCP(req.Port, 300*time.Millisecond) {
		return agentproto.SessionServiceStartResult{}, fmt.Errorf("%w: port %d is already in use", ErrInvalidService, req.Port)
	}

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return agentproto.SessionServiceStartResult{}, errors.New("session service manager closed")
	}
	running := 0
	for _, id := range m.bySess[sessionID] {
		ms := m.byID[id]
		if ms == nil || !serviceIsLive(ms.svc.State) {
			continue
		}
		running++
		if strings.EqualFold(ms.svc.Name, name) {
			m.mu.Unlock()
			return agentproto.SessionServiceStartResult{}, fmt.Errorf("%w: %s", ErrServiceNameInUse, name)
		}
	}
	for _, reserved := range m.startingName[sessionID] {
		if strings.EqualFold(reserved, name) {
			m.mu.Unlock()
			return agentproto.SessionServiceStartResult{}, fmt.Errorf("%w: %s", ErrServiceNameInUse, name)
		}
	}
	if running+m.starting[sessionID] >= maxServicesPerSession {
		m.mu.Unlock()
		return agentproto.SessionServiceStartResult{}, ErrServiceLimit
	}
	m.starting[sessionID]++
	m.startingName[sessionID] = append(m.startingName[sessionID], name)
	m.mu.Unlock()
	released := false
	releaseStart := func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		if released {
			return
		}
		released = true
		m.releaseStartLocked(sessionID, name)
	}
	defer releaseStart()

	id := newServiceID()
	now := m.now()
	record := agentproto.SessionService{
		ID:          id,
		SessionID:   sessionID,
		ProjectID:   strings.TrimSpace(projectID),
		Name:        name,
		Command:     command,
		Cwd:         cwd,
		Port:        req.Port,
		State:       agentproto.SessionServiceStarting,
		CreatedAtMs: now.UnixMilli(),
		UpdatedAtMs: now.UnixMilli(),
	}
	logPath, logFile, err := m.state.openLog(sessionID, id, now)
	if err != nil {
		return agentproto.SessionServiceStartResult{}, err
	}
	record.LogPath = logPath
	env := m.serviceEnv(sessionID, id, req.Env)
	cmd, err := newDetachedCommand(command, cwd, env, logFile)
	if err != nil {
		_ = logFile.Close()
		return agentproto.SessionServiceStartResult{}, err
	}
	if err := cmd.Start(); err != nil {
		_ = logFile.Close()
		record.State = agentproto.SessionServiceFailed
		record.Error = err.Error()
		record.StoppedAtMs = m.now().UnixMilli()
		record.UpdatedAtMs = record.StoppedAtMs
		_ = m.state.save(record)
		return agentproto.SessionServiceStartResult{}, err
	}
	_ = logFile.Close()
	record.PID = cmd.PID()
	record.PGID = cmd.PGID()
	record.StartedAtMs = m.now().UnixMilli()
	record.UpdatedAtMs = record.StartedAtMs
	record.ProcStartedAtMicros = processStartedAtMicros(record.PID)
	record.State = agentproto.SessionServiceRunning

	ms := &managedService{svc: record, cmd: cmd, done: make(chan struct{})}
	m.mu.Lock()
	if m.closed {
		m.releaseStartLocked(sessionID, name)
		released = true
		m.mu.Unlock()
		_ = cmd.Kill(true)
		_ = cmd.Wait()
		return agentproto.SessionServiceStartResult{}, errors.New("session service manager closed")
	}
	m.indexLocked(ms)
	m.releaseStartLocked(sessionID, name)
	released = true
	if err := m.state.save(record); err != nil {
		m.removeLocked(record.ID)
		m.mu.Unlock()
		_ = cmd.Kill(true)
		_ = cmd.Wait()
		return agentproto.SessionServiceStartResult{}, err
	}
	// Start the reaper before releasing the lock so Close cannot observe a
	// running service whose wait goroutine has not started yet.
	go m.wait(ms)
	m.mu.Unlock()
	m.notify(sessionID)

	waitMs := req.WaitMs
	if waitMs <= 0 {
		waitMs = int(defaultStartWait / time.Millisecond)
	}
	deadline := time.Duration(waitMs) * time.Millisecond
	if deadline > maxStartWait {
		deadline = maxStartWait
	}
	select {
	case <-ms.done:
		record = m.snapshot(id)
		tail, _, _ := m.Logs(sessionID, id, 80)
		return agentproto.SessionServiceStartResult{Service: record, LogTail: tail}, fmt.Errorf("service exited during startup: %s", firstNonEmptyString(record.Error, "process exited"))
	case <-time.After(deadline):
	}

	result := agentproto.SessionServiceStartResult{Service: m.handOver(ms)}
	if req.Port > 0 {
		result.PortOpen = probeTCP(req.Port, 500*time.Millisecond)
	} else if detected := m.detectPort(id); detected > 0 {
		saved := false
		m.mu.Lock()
		if ms := m.byID[id]; ms != nil {
			ms.svc.Port = detected
			ms.svc.UpdatedAtMs = m.now().UnixMilli()
			record = ms.svc
			saved = true
		}
		m.mu.Unlock()
		if saved {
			_ = m.state.save(record)
			result.Service = record
			result.PortOpen = true
			m.notify(sessionID)
		}
	}
	return result, nil
}

// Stop terminates one service by id or name.
func (m *Manager) Stop(ctx context.Context, sessionID, serviceID string) (agentproto.SessionService, error) {
	if m == nil {
		return agentproto.SessionService{}, ErrServiceNotFound
	}
	ms := m.find(sessionID, serviceID)
	if ms == nil {
		return agentproto.SessionService{}, ErrServiceNotFound
	}
	m.mu.Lock()
	if !serviceIsLive(ms.svc.State) {
		out := ms.svc
		m.mu.Unlock()
		return out, nil
	}
	ms.stopping = true
	cmd := ms.cmd
	pgid := ms.svc.PGID
	pid := ms.svc.PID
	adopted := ms.adopted
	done := ms.done
	m.mu.Unlock()

	if adopted && !processAliveAt(pid, ms.svc.ProcStartedAtMicros) {
		m.markStopped(ms.svc.ID, nil, "")
		return m.snapshot(ms.svc.ID), nil
	}
	if cmd != nil {
		_ = cmd.Terminate(stopGrace)
	} else {
		terminateDetached(pgid, pid, stopGrace)
	}
	if adopted {
		// Adopted processes have no exec.Cmd wait goroutine. Observe the
		// process table so Stop can return as soon as the group is gone
		// instead of waiting for the next slow adoption poll.
		m.waitForAdoptedExit(ms.svc.PID, ms.svc.ProcStartedAtMicros, done)
		m.markStopped(ms.svc.ID, nil, "")
	} else if done != nil {
		select {
		case <-done:
		case <-time.After(stopWait):
			terminateDetached(pgid, pid, 0)
		}
	}
	if ctx != nil {
		select {
		case <-ctx.Done():
		default:
		}
	}
	return m.snapshot(ms.svc.ID), nil
}

// List returns cloned services owned by sessionID.
func (m *Manager) List(sessionID string) []agentproto.SessionService {
	if m == nil {
		return nil
	}
	sessionID = strings.TrimSpace(sessionID)
	m.mu.Lock()
	ids := append([]string(nil), m.bySess[sessionID]...)
	out := make([]agentproto.SessionService, 0, len(ids))
	for _, id := range ids {
		if ms := m.byID[id]; ms != nil {
			out = append(out, ms.svc)
		}
	}
	m.mu.Unlock()
	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAtMs != out[j].CreatedAtMs {
			return out[i].CreatedAtMs < out[j].CreatedAtMs
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// Count returns the number of live services for sessionID.
func (m *Manager) Count(sessionID string) int {
	if m == nil {
		return 0
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	count := 0
	for _, id := range m.bySess[strings.TrimSpace(sessionID)] {
		if ms := m.byID[id]; ms != nil && serviceIsLive(ms.svc.State) {
			count++
		}
	}
	return count
}

// SessionIDs returns every session ID with a managed service record.
func (m *Manager) SessionIDs() []string {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	ids := make([]string, 0, len(m.bySess))
	for sessionID := range m.bySess {
		ids = append(ids, sessionID)
	}
	m.mu.Unlock()
	sort.Strings(ids)
	return ids
}

// Logs returns up to tail lines from one service log.
func (m *Manager) Logs(sessionID, serviceID string, tail int) (string, bool, error) {
	ms := m.find(sessionID, serviceID)
	if ms == nil {
		return "", false, ErrServiceNotFound
	}
	if tail <= 0 {
		tail = 200
	}
	return readLogTail(ms.svc.LogPath, tail)
}

// StopAllForSession stops every live service owned by sessionID.
func (m *Manager) StopAllForSession(ctx context.Context, sessionID string) {
	if m == nil {
		return
	}
	for _, service := range m.List(sessionID) {
		if serviceIsLive(service.State) {
			_, _ = m.Stop(ctx, sessionID, service.ID)
		}
	}
}

// DeleteSession stops every service owned by sessionID in parallel and removes
// its persisted records and logs. This is used when a session is permanently
// deleted so detached services cannot outlive their owner.
func (m *Manager) DeleteSession(ctx context.Context, sessionID string) {
	if m == nil {
		return
	}
	sessionID = strings.TrimSpace(sessionID)
	services := m.List(sessionID)
	var wg sync.WaitGroup
	for _, service := range services {
		if !serviceIsLive(service.State) {
			continue
		}
		wg.Add(1)
		go func(serviceID string) {
			defer wg.Done()
			_, _ = m.Stop(ctx, sessionID, serviceID)
		}(service.ID)
	}
	wg.Wait()
	m.mu.Lock()
	for _, service := range services {
		m.removeLocked(service.ID)
	}
	m.mu.Unlock()
	_ = m.state.removeSession(sessionID)
}

// Close stops manager bookkeeping. With KeepOnClose it deliberately leaves
// detached processes running so the next Kong process can adopt them.
func (m *Manager) Close(ctx context.Context) error {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil
	}
	m.closed = true
	pollStops := make([]chan struct{}, 0, len(m.byID))
	for _, ms := range m.byID {
		if ms.pollStop != nil {
			pollStops = append(pollStops, ms.pollStop)
		}
	}
	m.mu.Unlock()
	for _, ch := range pollStops {
		close(ch)
	}
	if m.opts.KeepOnClose {
		return nil
	}
	for _, service := range m.all() {
		if serviceIsLive(service.State) {
			_, _ = m.Stop(ctx, service.SessionID, service.ID)
		}
	}
	return nil
}

func (m *Manager) all() []agentproto.SessionService {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]agentproto.SessionService, 0, len(m.byID))
	for _, ms := range m.byID {
		out = append(out, ms.svc)
	}
	return out
}

func (m *Manager) wait(ms *managedService) {
	err := ms.cmd.Wait()
	var exitCode *int
	if ms.cmd.ProcessState() != nil {
		code := ms.cmd.ProcessState().ExitCode()
		exitCode = &code
	}
	m.mu.Lock()
	if ms.stopping || !serviceIsLive(ms.svc.State) {
		ms.svc.State = agentproto.SessionServiceStopped
	} else if err != nil {
		ms.svc.State = agentproto.SessionServiceFailed
		ms.svc.Error = err.Error()
	} else {
		ms.svc.State = agentproto.SessionServiceStopped
	}
	ms.svc.ExitCode = exitCode
	ms.svc.StoppedAtMs = m.now().UnixMilli()
	ms.svc.UpdatedAtMs = ms.svc.StoppedAtMs
	ms.closeDone()
	if ms.removed {
		m.mu.Unlock()
		return
	}
	record, alone, closed := ms.svc, ms.up && !ms.stopping, m.closed
	m.mu.Unlock()
	if alone && closed {
		return // its record still says it runs, so the next start reports it
	}
	_ = m.state.save(record)
	m.notify(record.SessionID)
	if alone && m.opts.OnEnded != nil {
		m.opts.OnEnded(record)
	}
}

// handOver is what Start answers with. From here on, whoever started a service
// that runs hears of its end through OnEnded.
func (m *Manager) handOver(ms *managedService) agentproto.SessionService {
	m.mu.Lock()
	defer m.mu.Unlock()
	ms.up = serviceIsLive(ms.svc.State)
	return ms.svc
}

// EndedWhileAway returns once what ended while Kong was not running.
func (m *Manager) EndedWhileAway() []agentproto.SessionService {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := m.endedAway
	m.endedAway = nil
	return out
}

func (m *Manager) waitForAdoptedExit(pid int, startedAtMicros int64, done <-chan struct{}) {
	deadline := time.NewTimer(stopWait)
	defer deadline.Stop()
	ticker := time.NewTicker(stopPollInterval)
	defer ticker.Stop()
	for {
		if !processAliveAt(pid, startedAtMicros) {
			return
		}
		select {
		case <-done:
			return
		case <-ticker.C:
		case <-deadline.C:
			return
		}
	}
}

func (m *Manager) pollAdopted(ms *managedService) {
	ticker := time.NewTicker(adoptPollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ms.pollStop:
			return
		case <-ticker.C:
			if processAliveAt(ms.svc.PID, ms.svc.ProcStartedAtMicros) {
				continue
			}
			m.mu.Lock()
			alone := serviceIsLive(ms.svc.State) && !ms.stopping && !ms.removed && !m.closed
			m.mu.Unlock()
			m.markStopped(ms.svc.ID, nil, "")
			if alone && m.opts.OnEnded != nil {
				m.opts.OnEnded(m.snapshot(ms.svc.ID))
			}
			return
		}
	}
}

func (m *Manager) markStopped(id string, exitCode *int, errText string) {
	m.mu.Lock()
	ms := m.byID[id]
	if ms == nil {
		m.mu.Unlock()
		return
	}
	ms.svc.State = agentproto.SessionServiceStopped
	ms.svc.ExitCode = exitCode
	if errText != "" {
		ms.svc.Error = errText
	}
	ms.svc.StoppedAtMs = m.now().UnixMilli()
	ms.svc.UpdatedAtMs = ms.svc.StoppedAtMs
	if ms.done != nil {
		ms.closeDone()
	}
	if ms.removed {
		m.mu.Unlock()
		return
	}
	record := ms.svc
	m.mu.Unlock()
	_ = m.state.save(record)
	m.notify(record.SessionID)
}

func (m *Manager) detectPort(id string) int {
	m.mu.Lock()
	ms := m.byID[id]
	if ms == nil || ms.svc.State != agentproto.SessionServiceRunning {
		m.mu.Unlock()
		return 0
	}
	pid := ms.svc.PID
	m.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	descendants := make(map[int]bool)
	for _, child := range resourcediag.DescendantPIDs(pid) {
		descendants[child] = true
	}
	descendants[pid] = true
	for _, listener := range resourcediag.DiscoverAllListeningPorts(ctx) {
		if descendants[listener.PID] {
			return listener.Port
		}
	}
	return 0
}

func (m *Manager) find(sessionID, idOrName string) *managedService {
	if m == nil {
		return nil
	}
	sessionID = strings.TrimSpace(sessionID)
	key := strings.TrimSpace(idOrName)
	m.mu.Lock()
	defer m.mu.Unlock()
	var named *managedService
	for _, id := range m.bySess[sessionID] {
		ms := m.byID[id]
		if ms == nil {
			continue
		}
		if ms.svc.ID == key {
			return ms
		}
		if !strings.EqualFold(ms.svc.Name, key) {
			continue
		}
		// A stopped record may share its name with a later live instance.
		// Name-based management must address the live one.
		if serviceIsLive(ms.svc.State) {
			return ms
		}
		if named == nil || ms.svc.CreatedAtMs >= named.svc.CreatedAtMs {
			named = ms
		}
	}
	return named
}

func (m *Manager) snapshot(id string) agentproto.SessionService {
	m.mu.Lock()
	defer m.mu.Unlock()
	if ms := m.byID[id]; ms != nil {
		return ms.svc
	}
	return agentproto.SessionService{}
}

func (m *Manager) index(ms *managedService) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.indexLocked(ms)
}

func (m *Manager) indexLocked(ms *managedService) {
	m.byID[ms.svc.ID] = ms
	for _, id := range m.bySess[ms.svc.SessionID] {
		if id == ms.svc.ID {
			return
		}
	}
	m.bySess[ms.svc.SessionID] = append(m.bySess[ms.svc.SessionID], ms.svc.ID)
}

func (m *Manager) releaseStartLocked(sessionID, name string) {
	if count := m.starting[sessionID]; count > 1 {
		m.starting[sessionID] = count - 1
	} else {
		delete(m.starting, sessionID)
	}
	reserved := m.startingName[sessionID]
	for i, existing := range reserved {
		if strings.EqualFold(existing, name) {
			reserved = append(reserved[:i], reserved[i+1:]...)
			break
		}
	}
	if len(reserved) == 0 {
		delete(m.startingName, sessionID)
	} else {
		m.startingName[sessionID] = reserved
	}
}

func (m *Manager) removeLocked(id string) {
	ms := m.byID[id]
	if ms == nil {
		return
	}
	ms.removed = true
	delete(m.byID, id)
	ids := m.bySess[ms.svc.SessionID]
	for i, existing := range ids {
		if existing == id {
			m.bySess[ms.svc.SessionID] = append(ids[:i], ids[i+1:]...)
			break
		}
	}
}

func (ms *managedService) closeDone() {
	if ms == nil || ms.done == nil {
		return
	}
	ms.doneOnce.Do(func() { close(ms.done) })
}

func (m *Manager) notify(sessionID string) {
	if m == nil || m.opts.OnChanged == nil || sessionID == "" {
		return
	}
	m.opts.OnChanged(sessionID, m.List(sessionID))
}

func (m *Manager) serviceEnv(sessionID, serviceID string, extra map[string]string) []string {
	var env []string
	if m.opts.EnvForSession != nil {
		env = append(env, m.opts.EnvForSession(sessionID)...)
	} else {
		env = append(env, os.Environ()...)
	}
	values := make(map[string]string, len(extra)+2)
	for k, v := range extra {
		if strings.TrimSpace(k) == "" {
			continue
		}
		values[k] = v
	}
	if _, ok := values["KONG_SESSION_ID"]; !ok {
		values["KONG_SESSION_ID"] = sessionID
	}
	values["KONG_SESSION_SERVICE_ID"] = serviceID
	keys := make([]string, 0, len(values))
	for k := range values {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		env = append(env, k+"="+values[k])
	}
	return env
}

func resolveServiceCwd(defaultCwd, requested string) (string, error) {
	root := strings.TrimSpace(defaultCwd)
	if root == "" {
		return "", fmt.Errorf("%w: session cwd is empty", ErrInvalidService)
	}
	root, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	if resolved, err := filepath.EvalSymlinks(root); err == nil && resolved != "" {
		root = resolved
	}
	target := strings.TrimSpace(requested)
	if target == "" {
		target = root
	} else if !filepath.IsAbs(target) {
		target = filepath.Join(root, target)
	}
	target, err = filepath.Abs(target)
	if err != nil {
		return "", err
	}
	if resolved, err := filepath.EvalSymlinks(target); err == nil && resolved != "" {
		target = resolved
	}
	info, err := os.Stat(target)
	if err != nil || !info.IsDir() {
		return "", fmt.Errorf("%w: cwd is not a directory", ErrInvalidService)
	}
	rel, err := filepath.Rel(root, target)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("%w: cwd must stay inside the session workspace", ErrInvalidService)
	}
	return target, nil
}

func serviceNameFromCommand(command string) string {
	fields := strings.Fields(command)
	if len(fields) == 0 {
		return "service"
	}
	base := filepath.Base(fields[0])
	if base == "" || base == "." || base == "/" {
		return "service"
	}
	if len(base) > 60 {
		base = base[:60]
	}
	return base
}

func newServiceID() string {
	var buf [8]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return fmt.Sprintf("svc_%d", time.Now().UnixNano())
	}
	return "svc_" + hex.EncodeToString(buf[:])
}

func serviceIsLive(state agentproto.SessionServiceState) bool {
	return state == agentproto.SessionServiceStarting || state == agentproto.SessionServiceRunning
}

func probeTCP(port int, timeout time.Duration) bool {
	if port <= 0 || port > 65535 {
		return false
	}
	conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), timeout)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

func firstNonEmptyString(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

var _ = io.Discard
