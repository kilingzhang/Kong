//go:build darwin && !ios

package wsfsmount

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"kong/internal/childproc"
	"kong/internal/kongproto"
	"kong/internal/wsfsclient"
)

const (
	fskitBundleID      = "app.kong.fskit"
	fskitExtensionName = "KongFSKitExtension.appex"
	// fskitModuleDisplayName is the name System Settings shows for the
	// extension, which is CFBundleDisplayName in its Info.plist.
	fskitModuleDisplayName = "Kong Remote Workspace FS"
	// fskitSettingsSheetURL opens the File System Extensions sheet, which is
	// where the switch for this extension is. The query is not documented.
	fskitSettingsSheetURL = "x-apple.systempreferences:com.apple.ExtensionsPreferences?extensionPointIdentifier=com.apple.fskit.fsmodule"
	// fskitEnabledModulesFile lists the file system modules the user turned
	// on, relative to the home directory.
	fskitEnabledModulesFile = "Library/Group Containers/group.com.apple.fskit.settings/enabledModules.plist"
)

// darwinFSKitMounter mounts remote workspaces through the bundled FSKit extension.
type darwinFSKitMounter struct {
	stateDir string
}

func newPlatformMounter(stateDir string) Mounter {
	return &darwinFSKitMounter{stateDir: stateDir}
}

// fskitModuleState is what the checks established about the extension.
type fskitModuleState int

const (
	// fskitModuleUnsupportedOS is a macOS release without the file system
	// resource type the extension mounts with.
	fskitModuleUnsupportedOS fskitModuleState = iota
	fskitModuleMissing
	fskitModuleOff
	// fskitModuleUnknown means the system did not say whether the module is
	// on, which is not the same as off.
	fskitModuleUnknown
	fskitModuleReady
)

// status is the code a device reports for the state. A state the system
// could not establish is reported as off, because the user still has to
// turn the module on before anything else helps.
func (s fskitModuleState) status() string {
	switch s {
	case fskitModuleUnsupportedOS:
		return kongproto.AttachedWorkspaceStatusUnsupportedOS
	case fskitModuleMissing:
		return kongproto.AttachedWorkspaceStatusFSKitMissing
	case fskitModuleReady:
		return kongproto.AttachedWorkspaceStatusReady
	default:
		return kongproto.AttachedWorkspaceStatusFSKitDisabled
	}
}

// fskitUnavailableDetail says what stops a mount in a state other than ready
// or unknown, for the error the caller shows.
func fskitUnavailableDetail(state fskitModuleState) string {
	switch state {
	case fskitModuleUnsupportedOS:
		return "remote workspace mounting needs macOS 26 or later"
	case fskitModuleMissing:
		return fskitExtensionName + " is missing from this Kong build; install a build that includes the file system extension"
	default:
		return fmt.Sprintf("%s is off. Turn on %q in System Settings -> General -> Login Items & Extensions -> File System Extensions",
			fskitExtensionName, fskitModuleDisplayName)
	}
}

// CheckAvailable checks whether the KongFSKitExtension appex can mount: the
// macOS release has what the extension needs, the extension is in the
// bundle, the system knows it, and the user turned it on.
func (m *darwinFSKitMounter) CheckAvailable() (bool, string) {
	state := m.moduleState()
	return state == fskitModuleReady, state.status()
}

// moduleState establishes what is known about the extension, in the order
// of what changes least often to what the user decides last.
func (m *darwinFSKitMounter) moduleState() fskitModuleState {
	switch strings.TrimSpace(os.Getenv("KONG_FSKIT_TEST_SOCKET")) {
	case "":
	case "off": // whatever this Mac has
		return fskitModuleMissing
	default:
		return fskitModuleReady
	}
	if !macOSSupportsFSKitURLResources() {
		return fskitModuleUnsupportedOS
	}
	appex, ok := bundledFSKitAppexPath()
	if !ok {
		return fskitModuleMissing
	}
	registered, err := fskitRegistered(appex)
	if err != nil {
		return fskitModuleUnknown
	}
	if !registered {
		// The system learns about an app extension when its app is registered.
		// Kong.app updates in place, which can leave a new or moved extension
		// unknown: it is missing from System Settings and nothing can be
		// turned on. Registering it is what makes the Settings sheet list it.
		if regErr := registerFSKitExtension(appex); regErr != nil {
			return fskitModuleUnknown
		}
	}
	out, err := pluginkitLines(fskitBundleIdentifier(appex))
	if err != nil {
		return fskitModuleUnknown
	}
	registered, state := fskitReportedState(out, appex, func(id string) fskitModuleState {
		return fskitUserChoice(id, fskitEnabledModulesPath())
	}, fskitMountAnswer)
	if !registered {
		return fskitModuleUnknown
	}
	return state
}

type fskitBridgeReq struct {
	Token   string `json:"token,omitempty"`
	Op      string `json:"op"` // "stat" | "readdir" | "read" | "write" | "mkdir" | "symlink" | "setattr" | "rename" | "remove" | "truncate"
	Path    string `json:"path"`
	NewPath string `json:"new_path,omitempty"`
	Target  string `json:"target,omitempty"`
	// Offset is the file offset, or the first entry of a directory page.
	Offset int64 `json:"offset,omitempty"`
	// Length is the number of bytes to read, or entries per directory page.
	Length    int     `json:"length,omitempty"`
	Verifier  uint64  `json:"verifier,omitempty"`
	DataB64   string  `json:"data_b64,omitempty"`
	Mode      *uint32 `json:"mode,omitempty"`
	Create    bool    `json:"create,omitempty"`
	Truncate  bool    `json:"truncate,omitempty"`
	Exclusive bool    `json:"exclusive,omitempty"`
	Recursive bool    `json:"recursive,omitempty"`
	Size      int64   `json:"size,omitempty"`
	MtimeMs   *int64  `json:"mtime_ms,omitempty"`
	AtimeMs   *int64  `json:"atime_ms,omitempty"`
}

type fskitBridgeResp struct {
	OK       bool                     `json:"ok"`
	Error    string                   `json:"error,omitempty"`
	Errno    string                   `json:"errno,omitempty"`
	Stat     *kongproto.WSFSStat      `json:"stat,omitempty"`
	Entries  []kongproto.WSFSDirEntry `json:"entries,omitempty"`
	Verifier uint64                   `json:"verifier,omitempty"`
	Total    int                      `json:"total,omitempty"`
	DataB64  string                   `json:"data_b64,omitempty"`
}

// TargetPath implements Mounter.
func (m *darwinFSKitMounter) TargetPath(attachmentID, repoName string) string {
	_, target := mountTargetPath(m.stateDir, attachmentID, repoName)
	return target
}

func (m *darwinFSKitMounter) Mount(ctx context.Context, client *wsfsclient.Client, repoName string) (*MountHandle, error) {
	if client == nil {
		return nil, wrapUnavailable(kongproto.AttachedWorkspaceStatusFSKitMissing, "wsfs client is nil")
	}
	client.TuneForOSMount()
	switch state := m.moduleState(); state {
	case fskitModuleReady:
	case fskitModuleUnknown:
		// Nothing says the module is off, so the mount itself answers.
	default:
		return nil, wrapUnavailable(state.status(), fskitUnavailableDetail(state))
	}

	att := client.Attachment()
	parentDir, targetPath := mountTargetPath(m.stateDir, att.AttachmentID, repoName)
	if err := os.MkdirAll(targetPath, 0o700); err != nil {
		return nil, err
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		removeMountPoint(parentDir, targetPath)
		return nil, fmt.Errorf("listen fskit bridge: %w", err)
	}
	token, err := newFSKitBridgeToken()
	if err != nil {
		_ = ln.Close()
		removeMountPoint(parentDir, targetPath)
		return nil, fmt.Errorf("generate fskit bridge token: %w", err)
	}

	bridge := &fskitSocketBridge{
		client:   client,
		listener: ln,
		token:    token,
		conns:    make(map[net.Conn]struct{}),
		listings: make(map[fskitListingKey]*fskitDirListing),
		served:   make(map[string]struct{}),
	}
	go bridge.serve()

	// Mount a loopback TCP backed volume with MNT_DONTBROWSE (`nobrowse`) when
	// invoked outside the test override.
	mounted := false
	if strings.TrimSpace(os.Getenv("KONG_FSKIT_TEST_SOCKET")) == "" {
		port := ln.Addr().(*net.TCPAddr).Port
		urlStr := fmt.Sprintf("kongws://127.0.0.1:%d/?token=%s", port, token)
		cmd := childproc.Command(ctx, "mount", "-F", "-t", "kongws", "-o", "nobrowse", urlStr, targetPath)
		if out, mErr := cmd.CombinedOutput(); mErr != nil {
			_ = bridge.close()
			removeMountPoint(parentDir, targetPath)
			return nil, wrapUnavailable(kongproto.AttachedWorkspaceStatusFSKitDisabled, fmt.Sprintf("fskit mount failed: %v (%s)", mErr, strings.TrimSpace(string(out))))
		}
		mounted = true
	}

	refresh := newFSKitKernelRefresh(mounted, client, targetPath, bridge.servedFiles, &bridge.kinds)
	if refresh != nil {
		bridge.refresh.Store(refresh)
		client.SetOnInvalidate(refresh.hostChanged)
		refresh.start()
	}

	return &MountHandle{
		AttachmentID: att.AttachmentID,
		MountRoot:    targetPath,
		Client:       client,
		unmountFn: func(force bool) error {
			var uErr error
			if mounted {
				args := []string{targetPath}
				if force {
					args = []string{"-f", targetPath}
				}
				uErr = runUnmount("umount", args...)
				if uErr != nil {
					uErr = runUnmount("diskutil", "unmount", "force", targetPath)
				}
			}
			if refresh != nil {
				client.SetOnInvalidate(nil)
				refresh.close()
			}
			_ = bridge.close()
			removeMountPoint(parentDir, targetPath)
			return uErr
		},
	}, nil
}

// fskitServedLimit bounds the files a bridge remembers for a report that
// does not say which files changed.
const fskitServedLimit = 4096

// noteServed remembers a file the bridge handed out. At the limit the list
// starts over: it only has to cover what a program used lately.
func (b *fskitSocketBridge) noteServed(virtualPath string) {
	b.mu.Lock()
	if len(b.served) >= fskitServedLimit {
		b.served = make(map[string]struct{})
	}
	b.served[virtualPath] = struct{}{}
	b.mu.Unlock()
}

// servedFiles lists the files handed out since the list last started over.
func (b *fskitSocketBridge) servedFiles() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	paths := make([]string, 0, len(b.served))
	for virtualPath := range b.served {
		paths = append(paths, virtualPath)
	}
	slices.Sort(paths)
	return paths
}

func newFSKitBridgeToken() (string, error) {
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw[:]), nil
}

const (
	// fskitDefaultPageEntries is the page size the extension asks for.
	fskitDefaultPageEntries = 512
	fskitMaxPageEntries     = 4096
	// A snapshot is kept while the kernel reads a directory in pages, so the
	// caps bound what directories opened at the same time may hold.
	fskitMaxListings       = 32
	fskitMaxListingEntries = 128 << 10
	fskitListingMaxAge     = 10 * time.Minute
	// fskitRequestTimeout is longer than the workspace RPC timeout, so a
	// slow workspace host answers with its own reason instead of a cut-off.
	fskitRequestTimeout = 45 * time.Second
)

var errFSKitStaleListing = errors.New("directory listing is no longer kept")

type fskitListingKey struct {
	path     string
	verifier uint64
}

// fskitDirListing is one snapshot of a directory. The entries never change
// after creation; only usedAt is written again, under the bridge lock.
type fskitDirListing struct {
	entries []kongproto.WSFSDirEntry
	usedAt  time.Time
}

type fskitSocketBridge struct {
	client   *wsfsclient.Client
	listener net.Listener
	token    string
	// refresh is set once the workspace is mounted.
	refresh    atomic.Pointer[fskitKernelRefresh]
	companions fskitCompanions
	kinds      fskitKinds

	mu       sync.Mutex
	closed   bool
	conns    map[net.Conn]struct{}
	listings map[fskitListingKey]*fskitDirListing
	// served holds the files this bridge handed out, bounded, for a report
	// that does not say which files changed.
	served map[string]struct{}
	// order lists listing keys from least to most recently used.
	order        []fskitListingKey
	listingBytes int
}

func (b *fskitSocketBridge) close() error {
	b.mu.Lock()
	b.closed = true
	// Closing the listener stops new connections; a deadline makes the
	// reads of the existing ones return, so their goroutines end.
	for conn := range b.conns {
		_ = conn.SetDeadline(time.Now())
	}
	clear(b.conns)
	clear(b.listings)
	b.order = nil
	b.listingBytes = 0
	b.mu.Unlock()
	return b.listener.Close()
}

func (b *fskitSocketBridge) serve() {
	for {
		conn, err := b.listener.Accept()
		if err != nil {
			return
		}
		b.mu.Lock()
		if b.closed {
			b.mu.Unlock()
			_ = conn.Close()
			return
		}
		b.conns[conn] = struct{}{}
		b.mu.Unlock()
		go b.handleConn(conn)
	}
}

func (b *fskitSocketBridge) handleConn(conn net.Conn) {
	defer conn.Close()
	defer func() {
		b.mu.Lock()
		delete(b.conns, conn)
		b.mu.Unlock()
	}()
	sc := bufio.NewScanner(conn)
	sc.Buffer(make([]byte, 0, 64<<10), 8<<20)
	enc := json.NewEncoder(conn)

	for sc.Scan() {
		var req fskitBridgeReq
		if err := json.Unmarshal(sc.Bytes(), &req); err != nil {
			_ = enc.Encode(fskitBridgeResp{OK: false, Error: err.Error(), Errno: "EINVAL"})
			continue
		}
		if b.token == "" || req.Token != b.token {
			_ = enc.Encode(fskitBridgeResp{OK: false, Error: "unauthorized", Errno: "EACCES"})
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), fskitRequestTimeout)
		resp := b.dispatch(ctx, req)
		cancel()
		if err := enc.Encode(resp); err != nil {
			return
		}
	}
}

func (b *fskitSocketBridge) dispatch(ctx context.Context, req fskitBridgeReq) fskitBridgeResp {
	if resp, ok := b.answerRefresh(ctx, req); ok {
		return resp
	}
	if resp, ok := b.companions.answer(&req); ok {
		return resp
	}
	switch req.Op {
	case "stat":
		st, err := b.client.Stat(ctx, req.Path)
		if err != nil {
			if wsfsclient.ClassifyError(err) == wsfsclient.ErrorKindNotFound {
				b.kinds.note(req.Path, fskitKindMissing)
			}
			return fskitFailure(err)
		}
		b.kinds.note(req.Path, st.Kind)
		b.kinds.told(req.Path, st)
		return fskitBridgeResp{OK: true, Stat: &st}
	case "readdir":
		return b.readdirPage(ctx, req)
	case "read":
		b.noteServed(req.Path)
		// A short result means the file ends inside the range, so the
		// caller relies on this returning as much as exists.
		data, _, err := b.client.ReadAt(ctx, req.Path, req.Offset, req.Length)
		if err != nil {
			return fskitFailure(err)
		}
		if b.readsOldSize(ctx, req) {
			return fskitBridgeResp{OK: false, Error: "the file changed on the workspace host", Errno: "ESTALE"}
		}
		return fskitReadResp(data)
	case "write":
		b.noteServed(req.Path)
		b.kinds.outOfStep(req.Path)
		raw, err := base64.StdEncoding.DecodeString(req.DataB64)
		if err != nil {
			return fskitBridgeResp{OK: false, Error: err.Error(), Errno: "EINVAL"}
		}
		wb := b.client.NewWriteBuffer(req.Path, req.Create, req.Truncate, req.Exclusive, req.Mode)
		if err := b.client.StageWrite(ctx, wb, req.Offset, raw); err != nil {
			return fskitFailure(err)
		}
		if err := b.client.FlushWriteBuffer(ctx, wb); err != nil {
			return fskitFailure(err)
		}
		if req.Create {
			b.kinds.created(req.Path, kongproto.WSFSKindFile)
		}
		return fskitBridgeResp{OK: true}
	case "truncate":
		if req.Size < 0 {
			return fskitBridgeResp{OK: false, Error: "negative file size", Errno: "EINVAL"}
		}
		b.kinds.outOfStep(req.Path)
		if err := b.client.Truncate(ctx, req.Path, req.Size); err != nil {
			return fskitFailure(err)
		}
		return fskitBridgeResp{OK: true}
	case "mkdir":
		mode := uint32(0o755)
		if req.Mode != nil {
			mode = *req.Mode
		}
		if err := b.client.Mkdir(ctx, req.Path, mode, false); err != nil {
			return fskitFailure(err)
		}
		b.kinds.created(req.Path, kongproto.WSFSKindDir)
		return fskitBridgeResp{OK: true}
	case "symlink":
		if _, err := b.client.Symlink(ctx, req.Path, req.Target); err != nil {
			return fskitFailure(err)
		}
		b.kinds.created(req.Path, kongproto.WSFSKindSymlink)
		return fskitBridgeResp{OK: true}
	case "setattr":
		b.kinds.outOfStep(req.Path)
		if _, err := b.client.SetAttr(ctx, req.Path, wsfsclient.SetAttrRequest{
			Mode:             req.Mode,
			AccessTimeUnixMs: req.AtimeMs,
			ModTimeUnixMs:    req.MtimeMs,
		}); err != nil {
			return fskitFailure(err)
		}
		return fskitBridgeResp{OK: true}
	case "rename":
		if err := b.client.Rename(ctx, req.Path, req.NewPath, true); err != nil {
			return fskitFailure(err)
		}
		b.companions.follow(req)
		b.kinds.moved(req.Path, req.NewPath)
		return fskitBridgeResp{OK: true}
	case "remove":
		if err := b.client.Remove(ctx, req.Path, req.Recursive); err != nil {
			return fskitFailure(err)
		}
		b.companions.follow(req)
		b.kinds.drop(req.Path)
		return fskitBridgeResp{OK: true}
	default:
		return fskitBridgeResp{OK: false, Error: fmt.Sprintf("unsupported op %q", req.Op), Errno: "ENOTSUP"}
	}
}

func fskitReadResp(data []byte) fskitBridgeResp {
	return fskitBridgeResp{OK: true, DataB64: base64.StdEncoding.EncodeToString(data)}
}

// fskitFailure carries the reason a workspace operation failed and the errno
// it stands for, so the extension can tell a missing file from a full disk.
func fskitFailure(err error) fskitBridgeResp {
	return fskitBridgeResp{OK: false, Error: err.Error(), Errno: fskitErrno(wsfsclient.ClassifyError(err))}
}

func fskitErrno(kind wsfsclient.ErrorKind) string {
	switch kind {
	case wsfsclient.ErrorKindNotFound:
		return "ENOENT"
	case wsfsclient.ErrorKindExist:
		return "EEXIST"
	case wsfsclient.ErrorKindPermission:
		return "EACCES"
	case wsfsclient.ErrorKindNotEmpty:
		return "ENOTEMPTY"
	case wsfsclient.ErrorKindIsDirectory:
		return "EISDIR"
	case wsfsclient.ErrorKindNotDirectory:
		return "ENOTDIR"
	case wsfsclient.ErrorKindInvalid:
		return "EINVAL"
	case wsfsclient.ErrorKindLinkDown:
		return "ETIMEDOUT"
	case wsfsclient.ErrorKindBusy:
		return "EBUSY"
	case wsfsclient.ErrorKindTooLarge:
		return "EFBIG"
	case wsfsclient.ErrorKindNoSpace:
		return "ENOSPC"
	case wsfsclient.ErrorKindUnsupported:
		return "ENOTSUP"
	default:
		return "EIO"
	}
}

// readdirPage answers one page of a directory listing. A request without a
// verifier starts a listing from a snapshot taken now; the pages after it
// are served from that same snapshot, however long the kernel takes to ask.
func (b *fskitSocketBridge) readdirPage(ctx context.Context, req fskitBridgeReq) fskitBridgeResp {
	pageEntries := req.Length
	if pageEntries <= 0 {
		pageEntries = fskitDefaultPageEntries
	}
	pageEntries = min(pageEntries, fskitMaxPageEntries)
	if req.Offset < 0 {
		return fskitBridgeResp{OK: false, Error: "negative directory offset", Errno: "EINVAL"}
	}

	var listing *fskitDirListing
	verifier := req.Verifier
	if req.Verifier == 0 {
		entries, err := b.client.ReaddirPlus(ctx, req.Path)
		if err != nil {
			return fskitFailure(err)
		}
		created, id := b.rememberListing(req.Path, entries)
		listing = &created
		verifier = id
	} else {
		var ok bool
		listing, ok = b.listing(fskitListingKey{path: req.Path, verifier: req.Verifier})
		if !ok {
			return fskitBridgeResp{OK: false, Error: errFSKitStaleListing.Error(), Errno: "ESTALE"}
		}
	}
	if req.Offset > int64(len(listing.entries)) {
		return fskitBridgeResp{OK: false, Error: errFSKitStaleListing.Error(), Errno: "ESTALE"}
	}
	end := min(req.Offset+int64(pageEntries), int64(len(listing.entries)))
	return fskitBridgeResp{
		OK:       true,
		Entries:  listing.entries[req.Offset:end],
		Verifier: verifier,
		Total:    len(listing.entries),
	}
}

// rememberListing keeps one snapshot and returns the verifier that names it.
func (b *fskitSocketBridge) rememberListing(path string, entries []kongproto.WSFSDirEntry) (fskitDirListing, uint64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	now := time.Now()
	b.purgeListingsLocked(now)

	// A verifier of 0 asks for a new listing, so it is never handed out.
	verifier := b.client.DirGen(path) + 1
	key := fskitListingKey{path: path, verifier: verifier}
	for {
		if _, taken := b.listings[key]; !taken {
			break
		}
		key.verifier++
	}
	b.listings[key] = &fskitDirListing{entries: entries, usedAt: now}
	b.order = append(b.order, key)
	b.listingBytes += len(entries)
	b.purgeListingsLocked(now)
	return *b.listings[key], key.verifier
}

// purgeListingsLocked drops snapshots that aged out, then the least recently
// used ones, until the count and entry caps hold. The newest key is kept.
func (b *fskitSocketBridge) purgeListingsLocked(now time.Time) {
	for i := 0; i < len(b.order); {
		key := b.order[i]
		listing := b.listings[key]
		if listing != nil && now.Sub(listing.usedAt) > fskitListingMaxAge {
			b.dropListingLocked(i)
			continue
		}
		i++
	}
	overCount := func() bool { return len(b.order) > fskitMaxListings }
	overEntries := func() bool { return b.listingBytes > fskitMaxListingEntries }
	for (overCount() || overEntries()) && len(b.order) > 1 {
		b.dropListingLocked(0)
	}
}

func (b *fskitSocketBridge) dropListingLocked(index int) {
	key := b.order[index]
	if listing, ok := b.listings[key]; ok {
		b.listingBytes -= len(listing.entries)
		delete(b.listings, key)
	}
	b.order = append(b.order[:index], b.order[index+1:]...)
}

func (b *fskitSocketBridge) listing(key fskitListingKey) (*fskitDirListing, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	listing, ok := b.listings[key]
	if !ok {
		return nil, false
	}
	listing.usedAt = time.Now()
	for i, k := range b.order {
		if k == key {
			copy(b.order[i:], b.order[i+1:])
			b.order[len(b.order)-1] = key
			break
		}
	}
	return listing, true
}

// bundledFSKitAppexPath locates KongFSKitExtension.appex in the owner Kong.app.
// The staged Kong Server helper runs from the state directory, so the launcher
// passes the path in KONG_FSKIT_APPEX_PATH; a helper or app that still runs
// inside Kong.app finds it by walking up from its own executable, and the
// standard install locations cover a server started by hand.
func bundledFSKitAppexPath() (string, bool) {
	isAppex := func(path string) bool {
		if filepath.Base(path) != fskitExtensionName {
			return false
		}
		info, err := os.Stat(path)
		return err == nil && info.IsDir()
	}
	if env := strings.TrimSpace(os.Getenv(kongproto.EnvFSKitAppexPath)); env != "" && isAppex(env) {
		return env, true
	}
	if exe, err := os.Executable(); err == nil {
		if resolved, rErr := filepath.EvalSymlinks(exe); rErr == nil {
			exe = resolved
		}
		dir := filepath.Dir(exe)
		for i := 0; i < 8; i++ {
			if appex := filepath.Join(dir, "Extensions", fskitExtensionName); isAppex(appex) {
				return appex, true
			}
			parent := filepath.Dir(dir)
			if parent == dir {
				break
			}
			dir = parent
		}
	}
	var apps []string
	if home, err := os.UserHomeDir(); err == nil {
		apps = append(apps, filepath.Join(home, "Applications", "Kong.app"))
	}
	apps = append(apps, "/Applications/Kong.app")
	for _, app := range apps {
		if appex := filepath.Join(app, "Contents", "Extensions", fskitExtensionName); isAppex(appex) {
			return appex, true
		}
	}
	return "", false
}

// fskitBundleIdentifier reads the identifier of the shipped extension: release
// builds derive it from the host app's bundle identifier, so the constant is
// only the default for a bundle whose Info.plist cannot be read.
func fskitBundleIdentifier(appex string) string {
	out, err := askSystemProgram("/usr/bin/plutil", "-extract", "CFBundleIdentifier", "raw", "-o", "-",
		filepath.Join(appex, "Contents", "Info.plist"))
	if id := strings.TrimSpace(string(out)); err == nil && id != "" {
		return id
	}
	return fskitBundleID
}

// askSystemProgram returns what a program of the system prints. A program that
// does not answer must not keep Kong waiting for ever.
func askSystemProgram(name string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), fskitAnswerTimeout)
	defer cancel()
	return childproc.Command(ctx, name, args...).Output()
}

// pluginkitLines returns what pluginkit prints for the module.
func pluginkitLines(bundleID string) (string, error) {
	out, err := askSystemProgram("/usr/bin/pluginkit", "-m", "-v", "-D", "-i", bundleID)
	if err != nil {
		return "", fmt.Errorf("query %s: %w", bundleID, err)
	}
	return string(out), nil
}

// fskitRegistered reports whether pluginkit lists the extension at appex.
func fskitRegistered(appex string) (bool, error) {
	out, err := pluginkitLines(fskitBundleIdentifier(appex))
	if err != nil {
		return false, err
	}
	registered, _, _ := parsePluginkitElection(out, appex)
	return registered, nil
}

// parsePluginkitElection reads the output of `pluginkit -m -v -D`. One line
// is printed per registered copy: an election tag when the user made a
// choice, the identifier, a UUID, the registration time, and the bundle
// path. When nothing is known it prints "  (no matches)" and still exits 0,
// so the text decides, not the exit status. tagged says whether the line
// for appex carries a choice at all, and elected is true only for "+".
func parsePluginkitElection(out, appex string) (registered, elected, tagged bool) {
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		pathField := fields[len(fields)-1]
		if !strings.HasPrefix(pathField, "/") || !samePluginkitPath(pathField, appex) {
			continue
		}
		registered = true
		// "+" is elected for use, "-" is ignored, "!" is for the debugger
		// only, "=" is superseded by another copy, and "?" is unknown.
		if tag := fields[0]; len(fields) > 2 && strings.ContainsAny(tag, "+-!=?") {
			tagged = true
			elected = tag == "+"
		}
	}
	return registered, elected, tagged
}

// fskitReportedState reads the lines pluginkit printed for the module. An
// extension pluginkit does not list is not registered, and one it lists as
// not elected is off. Neither of the other lines says that the module is on.
// macOS 26 prints no choice for file system modules, so the user's own record
// is read. macOS 27 keeps that record from other programs, prints no choice on
// some Macs, and prints "+" on others for a module whose switch is off as well,
// so the system is asked to mount.
func fskitReportedState(out, appex string, userChoice func(id string) fskitModuleState, mountAnswer func() fskitModuleState) (registered bool, state fskitModuleState) {
	registered, elected, tagged := parsePluginkitElection(out, appex)
	switch {
	case !registered:
		return false, fskitModuleUnknown
	case tagged && !elected:
		return true, fskitModuleOff
	case !tagged:
		if choice := userChoice(fskitBundleIdentifier(appex)); choice != fskitModuleUnknown {
			return true, choice
		}
	}
	return true, mountAnswer()
}

const (
	// fskitNoWorkspaceURL is an address no workspace is served on.
	fskitNoWorkspaceURL = "kongws://127.0.0.1:1/"
	fskitAnswerTimeout  = 5 * time.Second
	// fskitReadyMaxAge is how long a module found on is taken to stay on,
	// because asking starts the extension and devices report their state often.
	fskitReadyMaxAge = time.Minute
)

// fskitReadyUntil is when a module found on has to be asked about again. An
// answer of off is not kept, so turning the switch on shows at once.
var fskitReadyUntil struct {
	sync.Mutex
	time.Time
}

// fskitMountAnswer asks the system to mount an address that leads nowhere.
// That never mounts anything, but the reason it fails says whether the module
// is on.
func fskitMountAnswer() fskitModuleState {
	fskitReadyUntil.Lock()
	defer fskitReadyUntil.Unlock()
	if time.Now().Before(fskitReadyUntil.Time) {
		return fskitModuleReady
	}
	dir, err := os.MkdirTemp("", "kong-fskit-")
	if err != nil {
		return fskitModuleUnknown
	}
	defer func() { _ = os.Remove(dir) }()
	ctx, cancel := context.WithTimeout(context.Background(), fskitAnswerTimeout)
	defer cancel()
	out, _ := childproc.Command(ctx, "/sbin/mount", "-F", "-t", "kongws", "-o", "nobrowse", fskitNoWorkspaceURL, dir).CombinedOutput()
	state := parseFSKitMountAnswer(string(out))
	if state == fskitModuleReady {
		fskitReadyUntil.Time = time.Now().Add(fskitReadyMaxAge)
	}
	return state
}

// parseFSKitMountAnswer reads why mount failed. It refuses a module that is
// off before starting it, and gets as far as loading the address with one
// that is on. It prints both in English whatever the language of the system.
func parseFSKitMountAnswer(out string) fskitModuleState {
	switch {
	case strings.Contains(out, "is disabled!"):
		return fskitModuleOff
	case strings.Contains(out, "Loading resource:"):
		return fskitModuleReady
	default:
		return fskitModuleUnknown
	}
}

// fskitEnabledModulesPath is the file that lists the file system modules the
// user turned on, or empty when there is no home directory to look in.
func fskitEnabledModulesPath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, filepath.FromSlash(fskitEnabledModulesFile))
}

// fskitUserChoice reads the list of file system modules the user turned on,
// which System Settings rewrites as its switches move. The list names the
// modules that are on, so one it does not name is off. A list that cannot be
// read leaves the question open.
func fskitUserChoice(bundleID, listPath string) fskitModuleState {
	if listPath == "" {
		return fskitModuleUnknown
	}
	out, err := askSystemProgram("/usr/bin/plutil", "-convert", "json", "-o", "-", listPath)
	if err != nil {
		return fskitModuleUnknown
	}
	var enabled []string
	if err := json.Unmarshal(out, &enabled); err != nil {
		return fskitModuleUnknown
	}
	if slices.ContainsFunc(enabled, func(id string) bool {
		return strings.EqualFold(strings.TrimSpace(id), bundleID)
	}) {
		return fskitModuleReady
	}
	return fskitModuleOff
}

// macOSSystemVersion returns the macOS release, such as "26.5.2", or an
// empty string when the kernel does not report one.
func macOSSystemVersion() string {
	version, err := syscall.Sysctl("kern.osproductversion")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(version)
}

// macOSSupportsFSKitURLResources reports whether this macOS release can
// mount a file system module through a URL resource, which arrived in 26.0
// and is what the extension mounts with. A release that cannot be read is
// not taken for too old: the mount then reports what the system lacks.
func macOSSupportsFSKitURLResources() bool {
	major := macOSMajorRelease(macOSSystemVersion())
	return major < 0 || major >= 26
}

// macOSMajorRelease reads the major release of a version such as "26.5.2",
// and returns -1 when it is not one.
func macOSMajorRelease(version string) int {
	major, _, found := strings.Cut(version, ".")
	if !found {
		return -1
	}
	number, err := strconv.Atoi(major)
	if err != nil {
		return -1
	}
	return number
}

func samePluginkitPath(a, b string) bool {
	a, b = filepath.Clean(a), filepath.Clean(b)
	if a == b {
		return true
	}
	resolvedA, errA := filepath.EvalSymlinks(a)
	resolvedB, errB := filepath.EvalSymlinks(b)
	return errA == nil && errB == nil && resolvedA == resolvedB
}

// registerFSKitExtension makes pluginkit know the extension at appex. The
// system finds an extension when its app is registered, and an app updated
// in place can leave the new copy unknown, which hides it from System
// Settings.
func registerFSKitExtension(appex string) error {
	if out, err := exec.Command("/usr/bin/pluginkit", "-a", appex).CombinedOutput(); err != nil {
		return fmt.Errorf("register %s: %w (%s)", fskitExtensionName, err, strings.TrimSpace(string(out)))
	}
	return nil
}

// OpenMountSetup makes the system know the bundled KongFSKitExtension and
// opens the System Settings sheet that holds its switch.
func OpenMountSetup() error {
	if !macOSSupportsFSKitURLResources() {
		return fmt.Errorf("remote workspace mounting needs macOS 26 or later; this Mac runs macOS %s", macOSSystemVersion())
	}
	appex, ok := bundledFSKitAppexPath()
	if !ok {
		return fmt.Errorf("%s is missing from this Kong build; install a build that includes the file system extension", fskitExtensionName)
	}
	if registered, err := fskitRegistered(appex); err == nil && !registered {
		// An extension the system does not know is missing from the sheet
		// this opens, so the user would find nothing to turn on.
		if err := registerFSKitExtension(appex); err != nil {
			return err
		}
	}
	//archlint:allow ARCH-TCC macOS File System Extensions sheet is outside TCC permissionflow
	if err := exec.Command("open", fskitSettingsSheetURL).Start(); err == nil {
		return nil
	}
	//archlint:allow ARCH-TCC macOS Login Items & Extensions pane is outside TCC permissionflow
	return exec.Command("open", "x-apple.systempreferences:com.apple.LoginItems-Settings.extension").Start()
}

// CleanOrphanMounts unmounts leftover FSKit mounts in <stateDir>/ws on startup.
func CleanOrphanMounts(stateDir string) {
	cleanMountPoints(stateDir, func(targetPath string) {
		// Nothing answers for a mount of an earlier run, so a program that
		// still has a file open there does not keep it.
		_ = syscall.Unmount(targetPath, unix.MNT_FORCE)
	})
}
