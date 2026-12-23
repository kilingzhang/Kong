//go:build !ios && !android

package wsfs

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"kong/internal/agentproto"
	"kong/internal/kongproto"
)

var (
	ErrLeaseNotFound   = errors.New("workspace attachment lease not found")
	ErrUnauthorized    = errors.New("workspace capability token rejected")
	ErrLeaseExpired    = errors.New("workspace attachment lease expired")
	ErrReadOnly        = os.ErrPermission
	ErrInvalidPath     = errors.New("invalid workspace path")
	ErrSymlinkEscape   = errors.New("path escapes authorized root")
	ErrVirtualGitWrite = os.ErrPermission
	// ErrWithheld refuses a change to a file that the other computer is not
	// shown, since it would replace what the project has there.
	ErrWithheld = os.ErrPermission
)

// CreateLeaseOptions configures creating one WorkspaceAttachment lease on Host A.
type CreateLeaseOptions struct {
	AttachmentID  string
	HostDeviceKey string
	SessionID     string
	WorktreeID    string
	RepoName      string
	RootPath      string
	RuntimeMode   string
	ExtraRoots    []kongproto.ExtraRoot
	// Withhold names the files of the workspace that are not shown on the
	// other computer.
	Withhold func(rel string) bool
	TTL      time.Duration
}

type mountedExtraRoot struct {
	cfg  kongproto.ExtraRoot
	root *os.Root
}

// Lease represents an active Workspace Host authorization bound to a session.
//
// The access mode and the expiration in Attachment change while the lease
// lives; read them through Wire and ReadOnly.
type Lease struct {
	Attachment    kongproto.WorkspaceAttachment
	RootPath      string
	workspaceRoot *os.Root
	extraRoots    map[string]mountedExtraRoot
	wildcardRoot  *kongproto.ExtraRoot
	watcher       *leaseWatcher
	readOnly      readOnlyCreated
	withhold      func(rel string) bool
	// awake is set while a turn runs; releaseSleep lets the computer sleep again.
	awake        bool
	releaseSleep func()
	// sleepTimer lets the computer sleep when the computer that runs the turn
	// is not heard of any more.
	sleepTimer *time.Timer

	mu       sync.Mutex
	writeSeq uint64
	// numberMu makes the number of a change follow the order in which the
	// changed file was looked at.
	numberMu    sync.Mutex
	writeWaitCh chan struct{}
	idempKeys   map[string]kongproto.WSFSWriteOutput
	idempOrder  []string
	expiresAt   time.Time
	released    bool
}

// LeaseStore owns all active WorkspaceAttachment leases on the Workspace Host.
type LeaseStore struct {
	mu          sync.RWMutex
	byID        map[string]*Lease
	bySession   map[string]string
	ttl         time.Duration
	disableLock bool
}

// NewLeaseStore initializes a Workspace Host file-service lease store.
func NewLeaseStore() *LeaseStore {
	return &LeaseStore{
		byID:      make(map[string]*Lease),
		bySession: make(map[string]string),
		ttl:       time.Duration(kongproto.WSFSDefaultLeaseTTLMs) * time.Millisecond,
	}
}

// SetDisableSleepLock disables OS sleep assertion acquisition (intended for unit tests).
func (s *LeaseStore) SetDisableSleepLock(disable bool) {
	s.mu.Lock()
	s.disableLock = disable
	s.mu.Unlock()
}

// LendLease returns the lease of a session that lives on another computer,
// which keeps this computer awake only as long as that one renews it.
//
// A session keeps one lease for as long as it uses the same directories: the
// other computer stays mounted on it between turns, so replacing it would pull
// the workspace away from a live agent. The access mode follows opts. A lease
// is created when the session has none or uses other directories now.
func (s *LeaseStore) LendLease(opts CreateLeaseOptions) (*Lease, error) {
	lease, ok := s.LookupBySession(opts.SessionID)
	if !ok || !lease.reuse(opts, s.leaseTTL()) {
		var err error
		if lease, err = s.CreateLease(opts); err != nil {
			return nil, err
		}
	}
	s.mu.RLock()
	lock := !s.disableLock
	s.mu.RUnlock()
	lease.keepAwake(lock)
	lease.sleepAfter(s.leaseTTL())
	return lease, nil
}

// sleepAfter lets this computer sleep unless it is called again within d.
func (l *Lease) sleepAfter(d time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.released {
		return
	}
	if l.sleepTimer != nil {
		l.sleepTimer.Stop()
	}
	l.sleepTimer = time.AfterFunc(d, l.letSleep)
}

// keepAwake keeps this computer awake until letSleep. Without lock it is only
// noted.
func (l *Lease) keepAwake(lock bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.released || l.awake {
		return
	}
	l.awake = true
	if lock {
		l.releaseSleep = acquireHostSleepLock("Kong remote agent session " + l.Attachment.SessionID)
	}
}

func (l *Lease) letSleep() {
	l.mu.Lock()
	release := l.releaseSleep
	l.awake, l.releaseSleep = false, nil
	if l.sleepTimer != nil {
		l.sleepTimer.Stop()
		l.sleepTimer = nil
	}
	l.mu.Unlock()
	if release != nil {
		release()
	}
}

// KeepsAwake reports whether the lease keeps this computer awake.
func (l *Lease) KeepsAwake() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.awake
}

func (s *LeaseStore) leaseTTL() time.Duration {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.ttl
}

// reuse takes the access mode of opts and extends the lease when it shares
// exactly the directories opts names.
func (l *Lease) reuse(opts CreateLeaseOptions, ttl time.Duration) bool {
	if resolvedDir(opts.RootPath) != l.RootPath || !l.sharesExtraRoots(opts.ExtraRoots) {
		return false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.released {
		return false
	}
	l.expiresAt = time.Now().Add(ttl)
	l.Attachment.ExpiresAtUnixMs = l.expiresAt.UnixMilli()
	l.Attachment.RuntimeMode = agentproto.NormalizeRuntimeMode(opts.RuntimeMode)
	l.Attachment.InitialGen = l.watcher.currentGen()
	l.withhold = opts.Withhold
	return true
}

func (l *Lease) sharesExtraRoots(want []kongproto.ExtraRoot) bool {
	dirs, wildcard := 0, false
	for _, er := range want {
		if strings.TrimSpace(er.Scope) == kongproto.ExtraRootScopeAll {
			if l.wildcardRoot == nil || l.wildcardRoot.ReadOnly != er.ReadOnly {
				return false
			}
			wildcard = true
			continue
		}
		have, ok := l.extraRoots[strings.TrimSpace(er.Alias)]
		if !ok || have.cfg.ReadOnly != er.ReadOnly || have.cfg.HostPath != resolvedDir(er.HostPath) {
			return false
		}
		dirs++
	}
	return dirs == len(l.extraRoots) && wildcard == (l.wildcardRoot != nil)
}

// SharedRoots are the folders the lease shares besides the workspace, with
// where each is on this computer.
func (l *Lease) SharedRoots() []kongproto.ExtraRoot {
	out := make([]kongproto.ExtraRoot, 0, len(l.extraRoots)+1)
	for _, er := range l.extraRoots {
		out = append(out, er.cfg)
	}
	if l.wildcardRoot != nil {
		out = append(out, *l.wildcardRoot)
	}
	return out
}

// resolvedDir is the form a lease keeps its directories in.
func resolvedDir(dir string) string {
	dir = filepath.Clean(strings.TrimSpace(dir))
	if abs, err := filepath.Abs(dir); err == nil {
		dir = abs
	}
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		dir = real
	}
	return dir
}

// Wire returns the lease record as the agent runner receives it.
func (l *Lease) Wire() *kongproto.WorkspaceAttachment {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.Attachment.Clone()
}

// ReadOnly reports whether the session may only read right now.
func (l *Lease) ReadOnly() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.Attachment.RuntimeMode == agentproto.RuntimeModeReadOnly
}

// AttachmentID names what a session shares. It is the same for every lease of
// the session, so the agent runner mounts the workspace at the same path each
// time. The capability token is what tells one lease from the next.
func AttachmentID(hostDeviceKey, sessionID string) string {
	var id [8]byte
	if sessionID = strings.TrimSpace(sessionID); sessionID == "" {
		_, _ = rand.Read(id[:])
	} else {
		sum := sha256.Sum256([]byte(strings.TrimSpace(hostDeviceKey) + "\x00" + sessionID))
		copy(id[:], sum[:])
	}
	return "att-" + hex.EncodeToString(id[:])
}

// CreateLease authorizes RootPath + validated ExtraRoots for a single session.
func (s *LeaseStore) CreateLease(opts CreateLeaseOptions) (*Lease, error) {
	rootPath := filepath.Clean(strings.TrimSpace(opts.RootPath))
	if rootPath == "" {
		return nil, fmt.Errorf("workspace root path is required")
	}
	info, err := os.Stat(rootPath)
	if err != nil || !info.IsDir() {
		return nil, fmt.Errorf("workspace root %q is unavailable: %w", rootPath, err)
	}
	rootPath = resolvedDir(rootPath)

	wsRoot, err := os.OpenRoot(rootPath)
	if err != nil {
		return nil, fmt.Errorf("open workspace root %q: %w", rootPath, err)
	}

	attID := strings.TrimSpace(opts.AttachmentID)
	if attID == "" {
		attID = AttachmentID(opts.HostDeviceKey, opts.SessionID)
	}
	var tokRaw [32]byte
	if _, err := rand.Read(tokRaw[:]); err != nil {
		_ = wsRoot.Close()
		return nil, err
	}
	capTok := hex.EncodeToString(tokRaw[:])

	extraMap := make(map[string]mountedExtraRoot)
	var watchDirs []string
	var wireExtras []kongproto.ExtraRoot
	var wildcard *kongproto.ExtraRoot
	cleanupExtras := func() {
		_ = wsRoot.Close()
		for _, er := range extraMap {
			if er.root != nil {
				_ = er.root.Close()
			}
		}
	}

	for _, er := range opts.ExtraRoots {
		scope := strings.TrimSpace(er.Scope)
		if scope == "" {
			scope = kongproto.ExtraRootScopeDir
		}
		if scope == kongproto.ExtraRootScopeAll {
			cp := kongproto.ExtraRoot{
				Alias:    "*",
				Scope:    kongproto.ExtraRootScopeAll,
				ReadOnly: er.ReadOnly,
			}
			wildcard = &cp
			wireExtras = append(wireExtras, cp.WireCopy())
			continue
		}
		alias := strings.TrimSpace(er.Alias)
		hostDir := filepath.Clean(strings.TrimSpace(er.HostPath))
		if alias == "" || hostDir == "" {
			continue
		}
		hostDir = resolvedDir(hostDir)
		r, err := os.OpenRoot(hostDir)
		if err != nil {
			cleanupExtras()
			return nil, fmt.Errorf("open extra_root %q (%s): %w", alias, hostDir, err)
		}
		cp := kongproto.ExtraRoot{
			Alias:    alias,
			Scope:    kongproto.ExtraRootScopeDir,
			ReadOnly: er.ReadOnly,
			HostPath: hostDir,
		}
		extraMap[alias] = mountedExtraRoot{cfg: cp, root: r}
		watchDirs = append(watchDirs, hostDir)
		wireExtras = append(wireExtras, cp.WireCopy())
	}

	watcher, err := newLeaseWatcher(attID, rootPath, watchDirs)
	if err != nil {
		cleanupExtras()
		return nil, fmt.Errorf("start fs watcher: %w", err)
	}

	ttl := opts.TTL
	if ttl <= 0 {
		ttl = s.leaseTTL()
	}
	expiresAt := time.Now().Add(ttl)

	repoName := strings.TrimSpace(opts.RepoName)
	if repoName == "" {
		repoName = filepath.Base(rootPath)
	}
	mode := agentproto.NormalizeRuntimeMode(opts.RuntimeMode)
	hostShell := detectHostShell()

	lease := &Lease{
		Attachment: kongproto.WorkspaceAttachment{
			AttachmentID:    attID,
			HostDeviceKey:   strings.TrimSpace(opts.HostDeviceKey),
			HostOS:          runtime.GOOS,
			HostArch:        runtime.GOARCH,
			HostShell:       hostShell,
			SessionID:       strings.TrimSpace(opts.SessionID),
			WorktreeID:      strings.TrimSpace(opts.WorktreeID),
			RepoName:        repoName,
			RuntimeMode:     mode,
			ExtraRoots:      wireExtras,
			CapabilityToken: capTok,
			InitialGen:      watcher.currentGen(),
			ExpiresAtUnixMs: expiresAt.UnixMilli(),
		},
		RootPath:      rootPath,
		workspaceRoot: wsRoot,
		extraRoots:    extraMap,
		wildcardRoot:  wildcard,
		watcher:       watcher,
		withhold:      opts.Withhold,
		idempKeys:     make(map[string]kongproto.WSFSWriteOutput),
		expiresAt:     expiresAt,
	}

	var replaced *Lease
	s.mu.Lock()
	if sid := strings.TrimSpace(opts.SessionID); sid != "" {
		if oldID, exists := s.bySession[sid]; exists {
			replaced = s.byID[oldID]
			delete(s.byID, oldID)
		}
		s.bySession[sid] = attID
	}
	s.byID[attID] = lease
	s.mu.Unlock()

	if replaced != nil {
		replaced.close()
	}
	return lease, nil
}

func detectHostShell() string {
	if runtime.GOOS == "windows" {
		if sh := strings.TrimSpace(os.Getenv("COMSPEC")); sh != "" {
			return sh
		}
		return "powershell.exe"
	}
	if sh := strings.TrimSpace(os.Getenv("SHELL")); sh != "" {
		return sh
	}
	return "/bin/zsh"
}

// Authorize validates attachmentID and bearer capability token in constant time.
func (s *LeaseStore) Authorize(attachmentID, token string) (*Lease, error) {
	id := strings.TrimSpace(attachmentID)
	tok := strings.TrimSpace(token)
	s.mu.RLock()
	lease, ok := s.byID[id]
	s.mu.RUnlock()
	if !ok || lease == nil {
		return nil, ErrLeaseNotFound
	}
	if subtle.ConstantTimeCompare([]byte(lease.Attachment.CapabilityToken), []byte(tok)) != 1 {
		return nil, ErrUnauthorized
	}
	lease.mu.Lock()
	released := lease.released
	expired := time.Now().After(lease.expiresAt)
	lease.mu.Unlock()
	if released || expired {
		return nil, ErrLeaseExpired
	}
	return lease, nil
}

// LookupBySession returns the active lease for sessionID, if any.
func (s *LeaseStore) LookupBySession(sessionID string) (*Lease, bool) {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return nil, false
	}
	s.mu.RLock()
	id := s.bySession[sid]
	lease := s.byID[id]
	s.mu.RUnlock()
	if lease == nil {
		return nil, false
	}
	return lease, true
}

// Renew extends the lease's expiration and returns the new expiration with
// the workspace generation.
//
// A lease that ran out is renewed as well. A device that slept past the
// expiration comes back with the same token, and its lease stays with its
// session until the session releases or replaces it. A lease that was
// released, or another token, is refused.
//
// working tells whether the session runs a turn, which keeps this computer
// awake.
func (s *LeaseStore) Renew(attachmentID, token string, working bool) (int64, uint64, error) {
	id := strings.TrimSpace(attachmentID)
	s.mu.RLock()
	lease := s.byID[id]
	ttl := s.ttl
	lock := !s.disableLock
	s.mu.RUnlock()
	if lease == nil {
		return 0, 0, ErrLeaseNotFound
	}
	if subtle.ConstantTimeCompare([]byte(lease.Attachment.CapabilityToken), []byte(strings.TrimSpace(token))) != 1 {
		return 0, 0, ErrUnauthorized
	}

	if working {
		lease.keepAwake(lock)
		lease.sleepAfter(ttl)
	} else {
		lease.letSleep()
	}
	lease.mu.Lock()
	defer lease.mu.Unlock()
	if lease.released {
		return 0, 0, ErrLeaseExpired
	}
	nextExp := time.Now().Add(ttl)

	lease.expiresAt = nextExp
	lease.Attachment.ExpiresAtUnixMs = nextExp.UnixMilli()
	return nextExp.UnixMilli(), lease.watcher.currentGen(), nil
}

// Release revokes and closes one lease by ID.
func (s *LeaseStore) Release(attachmentID string) bool {
	id := strings.TrimSpace(attachmentID)
	s.mu.Lock()
	lease, ok := s.byID[id]
	if ok {
		delete(s.byID, id)
		if lease != nil && lease.Attachment.SessionID != "" {
			if cur := s.bySession[lease.Attachment.SessionID]; cur == id {
				delete(s.bySession, lease.Attachment.SessionID)
			}
		}
	}
	s.mu.Unlock()
	if lease != nil {
		lease.close()
		return true
	}
	return false
}

// ReleaseBySession revokes any lease bound to sessionID.
func (s *LeaseStore) ReleaseBySession(sessionID string) bool {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return false
	}
	s.mu.RLock()
	id := s.bySession[sid]
	s.mu.RUnlock()
	if id == "" {
		return false
	}
	return s.Release(id)
}

// CloseAll tears down all active leases cleanly on server shutdown.
func (s *LeaseStore) CloseAll() {
	s.mu.Lock()
	leases := make([]*Lease, 0, len(s.byID))
	for id, l := range s.byID {
		delete(s.byID, id)
		if l != nil {
			leases = append(leases, l)
		}
	}
	clear(s.bySession)
	s.mu.Unlock()
	for _, l := range leases {
		l.close()
	}
}

func (l *Lease) close() {
	l.mu.Lock()
	if l.released {
		l.mu.Unlock()
		return
	}
	l.released = true
	if l.writeWaitCh != nil {
		close(l.writeWaitCh)
		l.writeWaitCh = nil
	}
	l.mu.Unlock()

	if l.watcher != nil {
		l.watcher.close(true)
	}
	l.letSleep()
	if l.workspaceRoot != nil {
		_ = l.workspaceRoot.Close()
	}
	for _, er := range l.extraRoots {
		if er.root != nil {
			_ = er.root.Close()
		}
	}
}

type resolvedTarget struct {
	root          *os.Root // non-nil when backed by os.Root
	rel           string   // clean slash-relative path inside os.Root (or "." for root)
	absHostPath   string   // set for wildcard "*" or virtual git resolution
	readOnly      bool
	isWildcard    bool
	virtualGitSub string // "", ".", "HEAD", "config", "hidden"
	rootAlias     string
}

func normalizeRelativeWSPath(raw string) (string, error) {
	trimmed := strings.TrimSpace(strings.ReplaceAll(raw, `\`, "/"))
	trimmed = strings.TrimLeft(trimmed, "/")
	if trimmed == "" || trimmed == "." {
		return ".", nil
	}
	cleaned := path.Clean("/" + trimmed)
	rel := strings.TrimPrefix(cleaned, "/")
	if rel == "" {
		rel = "."
	}
	if rel == ".." || strings.HasPrefix(rel, "../") {
		return "", ErrSymlinkEscape
	}
	return rel, nil
}

func (l *Lease) resolveTarget(rootAlias, rawPath string, write bool) (resolvedTarget, error) {
	sessionRO := l.ReadOnly()
	alias := strings.TrimSpace(rootAlias)
	rel, err := normalizeRelativeWSPath(rawPath)
	if err != nil {
		return resolvedTarget{}, err
	}

	if alias == kongproto.ExtraRootScopeAll {
		if l.wildcardRoot == nil {
			return resolvedTarget{}, fmt.Errorf("%w: wildcard extra_root '*' is not authorized on this lease", os.ErrPermission)
		}
		ro := sessionRO || l.wildcardRoot.ReadOnly
		if write && ro {
			return resolvedTarget{}, ErrReadOnly
		}
		absPath, err := resolveWildcardHostPath(rel)
		if err != nil {
			return resolvedTarget{}, err
		}
		return resolvedTarget{
			rel:         rel,
			absHostPath: absPath,
			readOnly:    ro,
			isWildcard:  true,
			rootAlias:   alias,
		}, nil
	}

	if alias != "" {
		lookupAlias := strings.TrimPrefix(alias, "extra:")
		er, ok := l.extraRoots[lookupAlias]
		if !ok {
			er, ok = l.extraRoots[alias]
		}
		if !ok {
			return resolvedTarget{}, os.ErrNotExist
		}
		ro := sessionRO || er.cfg.ReadOnly
		if write && ro {
			return resolvedTarget{}, ErrReadOnly
		}
		return resolvedTarget{
			root:        er.root,
			rel:         rel,
			absHostPath: filepath.Join(er.cfg.HostPath, filepath.FromSlash(rel)),
			readOnly:    ro,
			rootAlias:   lookupAlias,
		}, nil
	}

	// Main workspace root.
	if write && sessionRO {
		return resolvedTarget{}, ErrReadOnly
	}
	if l.withholds(rel) {
		if write {
			return resolvedTarget{}, ErrWithheld
		}
		return resolvedTarget{}, os.ErrNotExist
	}
	gitRel, isGit := gitRelativePath(l, rel)
	if isGit {
		sub := strings.TrimPrefix(gitRel, ".git")
		sub = strings.TrimPrefix(sub, "/")
		if sub == "" {
			sub = "."
		}
		if write {
			return resolvedTarget{}, ErrVirtualGitWrite
		}
		if sub != "." && sub != "HEAD" && sub != "config" {
			return resolvedTarget{virtualGitSub: "hidden", readOnly: true}, nil
		}
		return resolvedTarget{
			root:          l.workspaceRoot,
			rel:           gitRel,
			absHostPath:   filepath.Join(l.RootPath, ".git"),
			readOnly:      true,
			virtualGitSub: sub,
		}, nil
	}
	return resolvedTarget{
		root:        l.workspaceRoot,
		rel:         gitRel,
		absHostPath: filepath.Join(l.RootPath, filepath.FromSlash(gitRel)),
		readOnly:    sessionRO,
	}, nil
}

func (l *Lease) withholds(rel string) bool {
	l.mu.Lock()
	withhold := l.withhold
	l.mu.Unlock()
	return withhold != nil && withhold(rel)
}

// gitRelativePath returns rel with its first segment spelled ".git" when
// the host opens the .git directory for it, and reports whether it does.
// A host whose file system ignores case opens .git for ".GIT", so that
// spelling has to reach the same read-only view; on a host that tells the
// names apart, ".GIT" is another directory or nothing at all.
func gitRelativePath(l *Lease, rel string) (string, bool) {
	first, rest, hasRest := strings.Cut(rel, "/")
	if first == ".git" {
		return rel, true
	}
	if !strings.EqualFold(first, ".git") {
		return rel, false
	}
	// The name exists without being listed under that spelling when the
	// file system matched it to a differently cased entry.
	if _, err := l.workspaceRoot.Lstat(first); err != nil {
		return rel, false
	}
	dir, err := l.workspaceRoot.Open(".")
	if err == nil {
		entries, readErr := dir.ReadDir(-1)
		_ = dir.Close()
		if readErr != nil {
			return rel, false
		}
		for _, entry := range entries {
			if entry.Name() == first {
				return rel, false
			}
		}
	}
	if !hasRest {
		return ".git", true
	}
	return ".git/" + rest, true
}

func resolveWildcardHostPath(rel string) (string, error) {
	if rel == "" || rel == "." {
		if runtime.GOOS == "windows" {
			return "", nil
		}
		return "/", nil
	}
	if runtime.GOOS == "windows" {
		parts := strings.SplitN(rel, "/", 2)
		drive := parts[0]
		if len(drive) == 1 && ((drive[0] >= 'A' && drive[0] <= 'Z') || (drive[0] >= 'a' && drive[0] <= 'z')) {
			rest := ""
			if len(parts) == 2 {
				rest = filepath.FromSlash(parts[1])
			}
			return strings.ToUpper(drive) + `:\` + rest, nil
		}
		return `C:\` + filepath.FromSlash(rel), nil
	}
	return filepath.Clean("/" + filepath.FromSlash(rel)), nil
}

// resolveActualGitDir finds the real git directory on Host A, supporting both
// normal `.git` directories and worktree `.git` pointer files (`gitdir: ...`).
func (l *Lease) resolveActualGitDir() (string, bool) {
	dotGit := filepath.Join(l.RootPath, ".git")
	info, err := os.Stat(dotGit)
	if err != nil {
		return "", false
	}
	if info.IsDir() {
		return dotGit, true
	}
	raw, err := os.ReadFile(dotGit)
	if err != nil {
		return "", false
	}
	line := strings.TrimSpace(string(raw))
	const prefix = "gitdir:"
	if !strings.HasPrefix(strings.ToLower(line), prefix) {
		return "", false
	}
	target := strings.TrimSpace(line[len(prefix):])
	if target == "" {
		return "", false
	}
	if !filepath.IsAbs(target) {
		target = filepath.Join(l.RootPath, target)
	}
	return filepath.Clean(target), true
}

func sanitizeGitConfig(raw []byte) []byte {
	lines := strings.Split(string(raw), "\n")
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(strings.ToLower(trimmed), "url =") || strings.HasPrefix(strings.ToLower(trimmed), "url=") {
			k, v, ok := strings.Cut(line, "=")
			if ok {
				val := strings.TrimSpace(v)
				if u, err := url.Parse(val); err == nil && u.User != nil {
					u.User = nil
					line = k + "= " + u.String()
				}
			}
		}
		out = append(out, line)
	}
	return []byte(strings.Join(out, "\n"))
}

// ResolveHostPath maps a Runner workspace-relative or alias path back to a validated Host path
// (used by workspace.exec / workspace.search / workspace.git).
func (l *Lease) ResolveHostPath(rootAlias, rawPath string) (string, error) {
	t, err := l.resolveTarget(rootAlias, rawPath, false)
	if err != nil {
		return "", err
	}
	if t.virtualGitSub == "hidden" {
		return "", os.ErrNotExist
	}
	return t.absHostPath, nil
}
