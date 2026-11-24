package resourcediag

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
)

type markerFileID struct {
	Device             uint32 `json:"device"`
	Inode              uint64 `json:"inode"`
	CreatedSeconds     int64  `json:"created_seconds"`
	CreatedNanoseconds int64  `json:"created_nanoseconds"`
}

type markerOwner struct {
	group     string
	sessionID string
}

// SessionMarkers keeps a private directory of marker files for the shared
// Codex and Antigravity children of one Kong server.
type SessionMarkers struct {
	stateDir       string
	mu             sync.Mutex
	dir            string
	zshDir         string
	closed         bool
	files          map[markerOwner]string
	owners         map[markerFileID]markerOwner
	nativeSessions map[string]string
	sessionEnabled func(string) bool
	hostOff        bool
	aliasDirReady  bool

	discoveryMu sync.Mutex
	confirmed   map[int]confirmedMarker
}

type confirmedMarker struct {
	started   int64
	ownership MarkerOwnership
	file      markerFileID
}

// MarkerProof is the file identity a process was observed holding when a
// session exceeded its cap. Recovery requires a fresh native descriptor lookup.
type MarkerProof struct {
	Process Identity     `json:"process"`
	Group   string       `json:"group"`
	File    markerFileID `json:"file"`
}

func (m *SessionMarkers) Proofs(sessionID string, processes []Identity) []MarkerProof {
	if m == nil || sessionID == "" {
		return nil
	}
	m.discoveryMu.Lock()
	defer m.discoveryMu.Unlock()
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return nil
	}
	var proofs []MarkerProof
	for _, process := range processes {
		cached, ok := m.confirmed[process.PID]
		if !ok || cached.started != process.Started || cached.ownership.SessionID != sessionID {
			continue
		}
		if owner, ok := m.owners[cached.file]; ok && owner.sessionID == sessionID {
			proofs = append(proofs, MarkerProof{Process: process, Group: owner.group, File: cached.file})
		}
	}
	return proofs
}

type markerDiscovery = func([]Process, map[int]Event) map[int]MarkerOwnership

func newRecoveryDiscovery(discover markerDiscovery, requests []recheckRequest) markerDiscovery {
	var candidates map[Identity]map[markerFileID]markerOwner
	for _, request := range requests {
		event := request.event
		for _, proof := range event.MarkerProofs {
			if event.SessionID == "" || proof.Process.PID <= 0 || proof.Process.Started <= 0 || proof.File.Inode == 0 ||
				(proof.Group != "codex" && proof.Group != "antigravity") || !slices.Contains(event.Processes, proof.Process) {
				continue
			}
			if candidates == nil {
				candidates = make(map[Identity]map[markerFileID]markerOwner)
			}
			owners := candidates[proof.Process]
			if owners == nil {
				owners = make(map[markerFileID]markerOwner)
				candidates[proof.Process] = owners
			}
			owner := markerOwner{sessionID: event.SessionID, group: proof.Group}
			if existing, ok := owners[proof.File]; ok && existing != owner {
				owner = markerOwner{}
			}
			owners[proof.File] = owner
		}
	}
	if len(candidates) == 0 {
		return discover
	}
	return func(table []Process, roots map[int]Event) map[int]MarkerOwnership {
		recovered := recoverMarkerOwnership(table, candidates)
		if discover == nil {
			return recovered
		}
		current := discover(table, roots)
		if len(recovered) == 0 {
			return current
		}
		for pid, marker := range current {
			if saved, ok := recovered[pid]; ok && (saved.Conflict || saved.SessionID != marker.SessionID) {
				marker = MarkerOwnership{Conflict: true}
			}
			recovered[pid] = marker
		}
		return recovered
	}
}

func NewSessionMarkers(stateDir string) *SessionMarkers {
	if runtime.GOOS != "darwin" || stateDir == "" {
		return nil
	}
	return &SessionMarkers{
		stateDir:       stateDir,
		files:          make(map[markerOwner]string),
		owners:         make(map[markerFileID]markerOwner),
		nativeSessions: make(map[string]string),
		confirmed:      make(map[int]confirmedMarker),
	}
}

func (m *SessionMarkers) ensureDirLocked() error {
	if m.closed {
		return errors.New("session marker registry is closed")
	}
	if m.dir != "" {
		return nil
	}
	parent, err := filepath.Abs(m.stateDir)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(parent, 0700); err != nil {
		return err
	}
	dir, err := os.MkdirTemp(parent, ".resource-markers-")
	if err != nil {
		return err
	}
	m.dir = dir
	return nil
}

func (m *SessionMarkers) SessionPath(group, sessionID string) (string, error) {
	if m == nil || sessionID == "" || (group != "codex" && group != "antigravity") {
		return "", errors.New("invalid session marker owner")
	}
	owner := markerOwner{group: group, sessionID: sessionID}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.ensureDirLocked(); err != nil {
		return "", err
	}
	if path := m.files[owner]; path != "" {
		return path, nil
	}
	file, err := os.CreateTemp(m.dir, "session-")
	if err != nil {
		return "", err
	}
	path := file.Name()
	id, err := markerFileIdentity(file)
	closeErr := file.Close()
	if err != nil || closeErr != nil {
		_ = os.Remove(path)
		return "", errors.Join(err, closeErr)
	}
	m.files[owner], m.owners[id] = path, owner
	return path, nil
}

// CodexZshStartupDir contains a shim that opens the marker from Codex's
// thread-local environment and restores the user's normal zsh startup path.
func (m *SessionMarkers) CodexZshStartupDir() (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.ensureDirLocked(); err != nil {
		return "", err
	}
	if m.zshDir != "" {
		return m.zshDir, nil
	}
	dir := filepath.Join(m.dir, "zsh")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(dir, ".zshenv"), []byte(codexZshStartup), 0600); err != nil {
		return "", err
	}
	m.zshDir = dir
	return dir, nil
}

const codexZshStartup = `if [[ -n $KONG_ZSH_RESOURCE_MARKER ]]; then
  { exec {__kong_resource_marker_fd}<"$KONG_ZSH_RESOURCE_MARKER"; } 2>/dev/null || :
  unset __kong_resource_marker_fd
fi
if [[ $KONG_ZSH_ORIGINAL_ZDOTDIR_SET == 1 ]]; then
  export ZDOTDIR="$KONG_ZSH_ORIGINAL_ZDOTDIR"
else
  unset ZDOTDIR
fi
unset KONG_ZSH_RESOURCE_MARKER KONG_ZSH_ORIGINAL_ZDOTDIR KONG_ZSH_ORIGINAL_ZDOTDIR_SET
if [[ -r "${ZDOTDIR-$HOME}/.zshenv" ]]; then
  builtin source "${ZDOTDIR-$HOME}/.zshenv"
fi
`

func (m *SessionMarkers) AntigravityAliasDir() (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.ensureDirLocked(); err != nil {
		return "", err
	}
	dir := filepath.Join(m.dir, "antigravity")
	if !m.aliasDirReady {
		if err := os.MkdirAll(dir, 0700); err != nil {
			return "", err
		}
		if err := m.updateHookSwitchLocked(dir); err != nil {
			return "", err
		}
		m.aliasDirReady = true
	}
	return dir, nil
}

func antigravityAliasPath(dir, conversationID string) string {
	hash := sha256.Sum256([]byte(conversationID))
	return filepath.Join(dir, fmt.Sprintf("%x", hash))
}

// BindAntigravity links an ACP conversation to its Kong session before that
// conversation can run a command. An ambiguous binding fails closed.
func (m *SessionMarkers) BindAntigravity(nativeID, sessionID string) error {
	if nativeID == "" {
		return errors.New("empty Antigravity conversation ID")
	}
	path, err := m.SessionPath("antigravity", sessionID)
	if err != nil {
		return err
	}
	aliases, err := m.AntigravityAliasDir()
	if err != nil {
		return err
	}
	alias := antigravityAliasPath(aliases, nativeID)
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return errors.New("session marker registry is closed")
	}
	if err := os.Symlink(path, alias); err != nil {
		if !errors.Is(err, os.ErrExist) {
			return err
		}
		target, err := os.Readlink(alias)
		if err != nil || target != path {
			// A native ID cannot identify two Kong sessions. Remove the
			// readable binding and reserve the name until the server exits.
			if target != "" {
				_ = os.Remove(alias)
				_ = os.Mkdir(alias, 0700)
			}
			delete(m.nativeSessions, nativeID)
			return errors.New("Antigravity conversation has conflicting Kong session bindings")
		}
	}
	m.nativeSessions[nativeID] = sessionID
	return nil
}

// ForgetSession drops markers for a session whose execution has stopped. A
// reused session ID receives a new marker file on its next execution.
func (m *SessionMarkers) ForgetSession(sessionID string) {
	if m == nil || sessionID == "" {
		return
	}
	m.discoveryMu.Lock()
	defer m.discoveryMu.Unlock()
	m.mu.Lock()
	defer m.mu.Unlock()
	for owner, path := range m.files {
		if owner.sessionID == sessionID {
			_ = os.Remove(path)
			delete(m.files, owner)
		}
	}
	for id, owner := range m.owners {
		if owner.sessionID == sessionID {
			delete(m.owners, id)
		}
	}
	for nativeID, owner := range m.nativeSessions {
		if owner == sessionID {
			_ = os.Remove(antigravityAliasPath(filepath.Join(m.dir, "antigravity"), nativeID))
			delete(m.nativeSessions, nativeID)
		}
	}
	for pid, process := range m.confirmed {
		if process.ownership.SessionID == sessionID {
			delete(m.confirmed, pid)
		}
	}
}

func (m *SessionMarkers) Close() {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.closed = true
	if m.dir != "" {
		_ = os.RemoveAll(m.dir)
		m.dir = ""
	}
}
