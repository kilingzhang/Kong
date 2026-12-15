//go:build !ios && !android

package wsfsclient

import (
	"context"
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"kong/internal/kongproto"
)

const (
	defaultRPCTimeout = 8 * time.Second
	// osMountRPCTimeout gives a mounted file's reads and writes room on a
	// slow link: one request carries up to 4 MiB.
	osMountRPCTimeout         = 30 * time.Second
	scanStormOpsPerSecondCap  = 1200
	scanStormWarnThreshold    = 600
	defaultLeaseRenewInterval = 90 * time.Second
	// renewRetryInterval is how soon the lease is asked for again after an
	// attempt failed: the host may be asleep, off the network or starting.
	renewRetryInterval = 3 * time.Second
	// renewMinGap bounds how often requests that fail while the host is
	// away may wake the renewal loop.
	renewMinGap = time.Second
	// osMountCacheTTL bounds how long metadata and file pages stay cached
	// while serving an operating system mount.
	osMountCacheTTL = 3 * time.Second
)

var (
	ErrLinkDown  = errors.New("workspace host link unavailable")
	ErrScanStorm = errors.New("workspace scan rate limited; use workspace_search on host instead of full directory walk")
)

// Options configures a Runner-side WSFS Client bound to one WorkspaceAttachment lease.
type Options struct {
	Attachment    kongproto.WorkspaceAttachment
	Transport     Transport
	CacheMaxBytes int64
	RPCTimeout    time.Duration
	OnWarning     func(msg string)
	OnInvalidate  func(paths []string)
	OnRevoked     func()
}

// leaseRenewal makes one lease renewal run at a time. lastAt is when the
// last one answered, so a request that started before then need not ask
// again once it has waited for that renewal.
type leaseRenewal struct {
	mu     sync.Mutex
	lastAt time.Time
}

// Client manages cached POSIX I/O, causal write_seq ordering, coalesced
// write-through, and live invalidation for an attached remote workspace.
type Client struct {
	att        kongproto.WorkspaceAttachment
	transport  Transport
	cache      *Cache
	rpcTimeout atomic.Int64
	onWarning  func(string)
	// onInvalMu guards onInval, because a mount sets it after construction.
	onInvalMu sync.RWMutex
	onInval   func([]string)
	onRevoked func()

	maxWriteSeq  atomic.Uint64
	workspaceGen atomic.Uint64
	// streamGen is the workspace generation up to which the change stream
	// delivered every change.
	streamGen atomic.Uint64
	// down means the host did not answer the last request. The next
	// successful lease renewal clears it.
	down atomic.Bool
	// revoked means the host ended the lease. Nothing brings it back.
	revoked atomic.Bool
	closed  atomic.Bool
	osMount atomic.Bool
	// renewKick wakes the renewal loop when a request found the host away.
	renewKick chan struct{}

	stormMu     sync.Mutex
	stormWinAt  time.Time
	stormOps    int
	stormWarned bool
	renewal     leaseRenewal

	cancelBg context.CancelFunc
	bgWG     sync.WaitGroup
}

// New constructs a WSFS Runner client and immediately starts background lease
// renewal + `/api/wsfs/changes` invalidation streaming when a transport is provided.
func New(opts Options) *Client {
	timeout := opts.RPCTimeout
	if timeout <= 0 {
		timeout = defaultRPCTimeout
	}
	c := &Client{
		att:       opts.Attachment,
		transport: opts.Transport,
		cache:     NewCache(opts.CacheMaxBytes),
		onWarning: opts.OnWarning,
		onInval:   opts.OnInvalidate,
		onRevoked: opts.OnRevoked,
		renewKick: make(chan struct{}, 1),
	}
	c.rpcTimeout.Store(int64(timeout))
	c.workspaceGen.Store(opts.Attachment.InitialGen)
	c.streamGen.Store(opts.Attachment.InitialGen)

	bgCtx, cancel := context.WithCancel(context.Background())
	c.cancelBg = cancel
	if opts.Transport != nil {
		c.bgWG.Add(2)
		go func() {
			defer c.bgWG.Done()
			c.runChangesLoop(bgCtx)
		}()
		go func() {
			defer c.bgWG.Done()
			c.runRenewLoop(bgCtx)
		}()
	}
	return c
}

// Attachment returns a clone of the bound lease descriptor.
func (c *Client) Attachment() kongproto.WorkspaceAttachment {
	return *c.att.Clone()
}

// MaxWriteSeq returns the highest committed write_seq seen by this Runner client.
func (c *Client) MaxWriteSeq() uint64 {
	return c.maxWriteSeq.Load()
}

// WorkspaceGen returns the latest workspace generation seen from Host A.
func (c *Client) WorkspaceGen() uint64 {
	return c.workspaceGen.Load()
}

// CacheBytes returns current memory cache usage.
func (c *Client) CacheBytes() int64 {
	return c.cache.BytesUsed()
}

// IsDown reports whether Host A link health has tripped or been revoked.
func (c *Client) IsDown() bool {
	return c.down.Load() || c.revoked.Load() || c.closed.Load()
}

// kickRenew asks the renewal loop to ask the host again. A loop that is
// already on its way need not be told twice.
func (c *Client) kickRenew() {
	select {
	case c.renewKick <- struct{}{}:
	default:
	}
}

// Close clears memory caches, stops background loops, and optionally releases the lease.
func (c *Client) Close(releaseLease bool) {
	if c.closed.Swap(true) {
		return
	}
	if c.cancelBg != nil {
		c.cancelBg()
	}
	if releaseLease && c.transport != nil && !c.down.Load() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = c.transport.Call(ctx, "wsfs.lease.release", kongproto.WSFSLeaseReleaseInput{WSFSAuth: c.auth()}, &kongproto.WSFSLeaseReleaseOutput{})
		cancel()
	}
	c.cache.Clear()
	c.bgWG.Wait()
}

func (c *Client) auth() kongproto.WSFSAuth {
	return kongproto.WSFSAuth{
		AttachmentID:    c.att.AttachmentID,
		CapabilityToken: c.att.CapabilityToken,
	}
}

func (c *Client) callRPC(ctx context.Context, method string, in, out any) error {
	if c.IsDown() {
		// A request that finds the host marked away asks for it again, so
		// that the workspace comes back without waiting for the timer.
		if !c.closed.Load() && !c.revoked.Load() {
			c.kickRenew()
		}
		return ErrLinkDown
	}
	if c.transport == nil {
		return ErrLinkDown
	}
	startedAt := time.Now()
	err := c.callTransport(ctx, method, in, out)
	if err == nil || !IsLeaseExpired(err) {
		return err
	}
	// The device slept past the lease's expiration, or the link was down
	// longer than it. The lease is renewed here and the request is sent
	// once more.
	if !c.renewLease(ctx, startedAt) {
		return err
	}
	return c.callTransport(ctx, method, in, out)
}

// callTransport sends one request and notes when the host is away. Requests
// keep failing fast until a lease renewal reaches the host again.
func (c *Client) callTransport(ctx context.Context, method string, in, out any) error {
	if c.transport == nil {
		return ErrLinkDown
	}
	if ctx == nil {
		ctx = context.Background()
	}
	callCtx, cancel := context.WithTimeout(ctx, time.Duration(c.rpcTimeout.Load()))
	defer cancel()
	err := c.transport.Call(callCtx, method, in, out)
	if err != nil {
		msg := strings.ToLower(err.Error())
		if strings.Contains(msg, "offline") || strings.Contains(msg, "link_lost") || strings.Contains(msg, "connection refused") || strings.Contains(msg, "closed network connection") {
			c.down.Store(true)
			c.kickRenew()
		}
	}
	return err
}

// renewLease renews the lease for a request that found it expired and tells
// whether the request is worth sending again.
func (c *Client) renewLease(ctx context.Context, since time.Time) bool {
	c.renewal.mu.Lock()
	defer c.renewal.mu.Unlock()
	if c.revoked.Load() || c.closed.Load() {
		return false
	}
	// A renewal that finished after this request started covers it.
	if c.renewal.lastAt.After(since) {
		return true
	}
	return c.renew(ctx) == nil
}

// renew extends the lease and marks the host as answering again. Both
// callers hold renewal.mu, which is what keeps lastAt true.
func (c *Client) renew(ctx context.Context) error {
	var out kongproto.WSFSLeaseRenewOutput
	if err := c.callTransport(ctx, "wsfs.lease.renew", kongproto.WSFSLeaseRenewInput{WSFSAuth: c.auth()}, &out); err != nil {
		return err
	}
	c.observeGen(out.WorkspaceGen)
	c.renewal.lastAt = time.Now()
	c.down.Store(false)
	return nil
}

// revoke marks the lease as ended by the host. Requests fail from now on,
// and the owner is told once, on its own goroutine: the owner unmounts the
// workspace, which waits for the background loops of this client to end.
func (c *Client) revoke() {
	if c.revoked.Swap(true) {
		return
	}
	c.cache.Clear()
	if c.onRevoked != nil {
		go c.onRevoked()
	}
}

// TuneForOSMount adapts the client to an operating system mount, where
// programs browse and build the tree as if it were a local disk.
//
// A mount cannot refuse a directory walk, so the scan-rate limit is off.
// Cached metadata and file pages are read again after a short time, which
// bounds how long a change the change stream did not report stays visible.
// Writes are no longer flushed to disk on the workspace host one by one:
// they land in the host's page cache, as on a local disk, and a flush the
// operating system passes on reaches the host through Sync.
// Requests get more time, because one of them can carry 4 MiB on a link
// slower than a local network.
func (c *Client) TuneForOSMount() {
	c.osMount.Store(true)
	c.cache.SetTTLs(osMountCacheTTL, osMountCacheTTL)
	c.rpcTimeout.Store(int64(osMountRPCTimeout))
}

// Sync flushes a file's written data on the workspace host. It answers the
// flush request of a mounted file where the operating system delivers one.
func (c *Client) Sync(ctx context.Context, mountRelPath string) error {
	rootAlias, relPath, special := ParseVirtualPath(mountRelPath)
	if special != "" {
		return nil
	}
	var out kongproto.WSFSSyncOutput
	err := c.callRPC(ctx, "wsfs.sync", kongproto.WSFSSyncInput{
		WSFSAuth:  c.auth(),
		RootAlias: rootAlias,
		Path:      relPath,
	}, &out)
	if ClassifyError(err) == ErrorKindUnsupported {
		// The host runs a Kong without wsfs.sync, whose writes were all
		// flushed one by one: there is nothing left to flush.
		return nil
	}
	return err
}

func (c *Client) checkScanStorm(p string) error {
	if c.osMount.Load() {
		return nil
	}
	if strings.HasPrefix(strings.TrimLeft(p, "/"), ".git") {
		return nil
	}
	now := time.Now()
	c.stormMu.Lock()
	defer c.stormMu.Unlock()
	if now.Sub(c.stormWinAt) >= time.Second {
		c.stormWinAt = now
		c.stormOps = 0
		c.stormWarned = false
	}
	c.stormOps++
	if c.stormOps == scanStormWarnThreshold && !c.stormWarned && c.onWarning != nil {
		c.stormWarned = true
		go c.onWarning("High metadata scan rate on attached workspace; prefer workspace_search for repo-wide search.")
	}
	if c.stormOps > scanStormOpsPerSecondCap {
		return ErrScanStorm
	}
	return nil
}

// Stat returns file or directory metadata, serving virtual entries locally
// and consulting memory cache before RPC.
func (c *Client) Stat(ctx context.Context, mountRelPath string) (kongproto.WSFSStat, error) {
	rootAlias, relPath, special := ParseVirtualPath(mountRelPath)
	switch special {
	case "no_index":
		return kongproto.WSFSStat{Name: VirtualNoIndexFile, Kind: kongproto.WSFSKindFile, Size: 0, Mode: 0444, ReadOnly: true}, nil
	case "extra_dir":
		if len(c.att.ExtraRoots) == 0 {
			return kongproto.WSFSStat{}, fmt.Errorf("no extra_roots authorized")
		}
		return kongproto.WSFSStat{Name: VirtualExtraDir, Kind: kongproto.WSFSKindDir, Mode: 0555, ReadOnly: true}, nil
	}
	if st, neg, ok := c.cache.GetStat(rootAlias, relPath); ok {
		if neg {
			return kongproto.WSFSStat{}, fmt.Errorf("not found (cached)")
		}
		return st, nil
	}
	if err := c.checkScanStorm(relPath); err != nil {
		return kongproto.WSFSStat{}, err
	}
	// The host's answer describes the file when the request reached it. A
	// write made meanwhile knows better, so the answer is kept out of the
	// cache in that case.
	since := c.cache.Clock()
	var out kongproto.WSFSStatOutput
	err := c.callRPC(ctx, "wsfs.stat", kongproto.WSFSStatInput{
		WSFSAuth:  c.auth(),
		RootAlias: rootAlias,
		Path:      relPath,
	}, &out)
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "not_found") || strings.Contains(strings.ToLower(err.Error()), "no such file") {
			c.reportChanged(c.cache.ObserveStat(rootAlias, relPath, kongproto.WSFSStat{}, true, since), mountRelPath)
		}
		return kongproto.WSFSStat{}, err
	}
	c.observeGen(out.WorkspaceGen)
	c.reportChanged(c.cache.ObserveStat(rootAlias, relPath, out.Stat, false, since), mountRelPath)
	return out.Stat, nil
}

// recheckMissing asks the host again about a path that a failed request found
// missing, and about the folders above it, as far as the cache has them. Every
// further try of a program would otherwise fail the same way for as long as
// those copies live.
func (c *Client) recheckMissing(ctx context.Context, err error, mountRelPath string) {
	if err == nil || ClassifyError(err) != ErrorKindNotFound {
		return
	}
	for p := path.Clean(mountRelPath); p != "." && p != "/"; p = path.Dir(p) {
		rootAlias, relPath, _ := ParseVirtualPath(p)
		if !c.cache.ExpireStat(rootAlias, relPath) {
			continue
		}
		if _, err := c.Stat(ctx, p); err == nil {
			return
		}
	}
}

// reportChanged tells the mount of a change the cache found by itself.
func (c *Client) reportChanged(changed bool, mountRelPath string) {
	if changed {
		c.reportInvalidated([]string{mountRelPath})
	}
}

// ReaddirPlus lists all directory entries with stats in minimal RTTs and seeds stat cache.
func (c *Client) ReaddirPlus(ctx context.Context, mountRelPath string) ([]kongproto.WSFSDirEntry, error) {
	rootAlias, relPath, special := ParseVirtualPath(mountRelPath)
	switch special {
	case "no_index":
		return nil, fmt.Errorf("not a directory")
	case "extra_dir":
		entries := make([]kongproto.WSFSDirEntry, 0, len(c.att.ExtraRoots))
		for _, er := range c.att.ExtraRoots {
			entries = append(entries, kongproto.WSFSDirEntry{
				Name: er.Alias,
				Stat: kongproto.WSFSStat{Name: er.Alias, Kind: kongproto.WSFSKindDir, Mode: 0555, ReadOnly: er.ReadOnly},
			})
		}
		return entries, nil
	}
	if cached, ok := c.cache.GetDir(rootAlias, relPath); ok {
		return cached, nil
	}
	if err := c.checkScanStorm(relPath); err != nil {
		return nil, err
	}

	since := c.cache.Clock()
	var all []kongproto.WSFSDirEntry
	cursor := 0
	for {
		var out kongproto.WSFSReaddirPlusOutput
		err := c.callRPC(ctx, "wsfs.readdir_plus", kongproto.WSFSReaddirPlusInput{
			WSFSAuth:  c.auth(),
			RootAlias: rootAlias,
			Path:      relPath,
			Cursor:    cursor,
			Limit:     kongproto.WSFSDefaultReaddirLimit,
		}, &out)
		if err != nil {
			return nil, err
		}
		c.observeGen(out.WorkspaceGen)
		all = append(all, out.Entries...)
		if !out.HasMore || out.NextCursor <= cursor {
			break
		}
		cursor = out.NextCursor
	}
	if rootAlias == "" && relPath == "." {
		all = append(all, kongproto.WSFSDirEntry{
			Name: VirtualNoIndexFile,
			Stat: kongproto.WSFSStat{Name: VirtualNoIndexFile, Kind: kongproto.WSFSKindFile, Size: 0, Mode: 0444, ReadOnly: true},
		})
		if len(c.att.ExtraRoots) > 0 {
			all = append(all, kongproto.WSFSDirEntry{
				Name: VirtualExtraDir,
				Stat: kongproto.WSFSStat{Name: VirtualExtraDir, Kind: kongproto.WSFSKindDir, Mode: 0555, ReadOnly: true},
			})
		}
	}
	slices.SortFunc(all, func(a, b kongproto.WSFSDirEntry) int {
		return strings.Compare(a.Name, b.Name)
	})
	if changed := c.cache.PutDir(rootAlias, relPath, all, since); len(changed) > 0 {
		for i, name := range changed {
			changed[i] = path.Join(mountRelPath, name)
		}
		c.reportInvalidated(changed)
	}
	return all, nil
}

// maxReadAttempts bounds how often a read starts over because the host changed
// the file under it. A file that changes all the time, such as a log, is then
// returned as it was read, which is what a local disk does.
const maxReadAttempts = 3

// ReadAt reads length bytes starting at offset. Files larger than 4 MiB bypass
// the memory LRU via `wsfs.read_bulk` to prevent evicting working-set source files.
func (c *Client) ReadAt(ctx context.Context, mountRelPath string, offset int64, length int) ([]byte, bool, error) {
	if length <= 0 {
		return []byte{}, false, nil
	}
	rootAlias, relPath, special := ParseVirtualPath(mountRelPath)
	if special == "no_index" {
		return []byte{}, true, nil
	}
	for attempt := 1; ; attempt++ {
		st, statErr := c.Stat(ctx, mountRelPath)
		if statErr == nil && (st.OnDemandOnly || st.Size > kongproto.WSFSDefaultCacheBypassBytes) {
			since := c.cache.Clock()
			var out kongproto.WSFSReadOutput
			err := c.callRPC(ctx, "wsfs.read_bulk", kongproto.WSFSReadInput{
				WSFSAuth:  c.auth(),
				RootAlias: rootAlias,
				Path:      relPath,
				Offset:    offset,
				Length:    length,
			}, &out)
			if err != nil {
				c.recheckMissing(ctx, err, mountRelPath)
				return nil, false, err
			}
			c.observeGen(out.WorkspaceGen)
			c.reportChanged(c.cache.ObserveStat(rootAlias, relPath, out.Stat, false, since), mountRelPath)
			return out.Data, out.EOF, nil
		}
		if statErr == nil && offset >= st.Size {
			return []byte{}, true, nil
		}
		data, eof, mixed, err := c.readPages(ctx, mountRelPath, offset, length)
		if err != nil || !mixed || attempt == maxReadAttempts {
			return data, eof, err
		}
	}
}

// readPages reads a range page by page, from the cache where it can. It
// returns mixed when the pages came from different versions of the file.
func (c *Client) readPages(ctx context.Context, mountRelPath string, offset int64, length int) (result []byte, eof, mixed bool, err error) {
	rootAlias, relPath, _ := ParseVirtualPath(mountRelPath)
	var first fileVersion
	cur := offset
	remaining := length
	for remaining > 0 {
		pageIdx := cur / DefaultPageBytes
		pageOff := int(cur % DefaultPageBytes)
		since := c.cache.Clock()
		pageData, version, ok := c.cache.GetPage(rootAlias, relPath, pageIdx)
		if !ok {
			var out kongproto.WSFSReadOutput
			err := c.callRPC(ctx, "wsfs.read", kongproto.WSFSReadInput{
				WSFSAuth:  c.auth(),
				RootAlias: rootAlias,
				Path:      relPath,
				Offset:    pageIdx * DefaultPageBytes,
				Length:    DefaultPageBytes,
			}, &out)
			if err != nil {
				c.recheckMissing(ctx, err, mountRelPath)
				return nil, false, false, err
			}
			c.observeGen(out.WorkspaceGen)
			c.reportChanged(c.cache.PutPage(rootAlias, relPath, pageIdx, out.Data, out.Stat, since), mountRelPath)
			pageData, version = out.Data, versionOf(out.Stat)
			eof = out.EOF
		}
		if cur == offset {
			first = version
		}
		mixed = mixed || version != first
		if pageOff >= len(pageData) {
			return result, true, mixed, nil
		}
		avail := len(pageData) - pageOff
		take := min(remaining, avail)
		result = append(result, pageData[pageOff:pageOff+take]...)
		cur += int64(take)
		remaining -= take
		if take < DefaultPageBytes-pageOff || len(pageData) < DefaultPageBytes {
			return result, true, mixed, nil
		}
	}
	return result, eof, mixed, nil
}

// Truncate sets file size on Host A synchronously.
func (c *Client) Truncate(ctx context.Context, mountRelPath string, size int64) error {
	rootAlias, relPath, _ := ParseVirtualPath(mountRelPath)
	var out kongproto.WSFSWriteOutput
	err := c.callRPC(ctx, "wsfs.write", kongproto.WSFSWriteInput{
		WSFSAuth:     c.auth(),
		RootAlias:    rootAlias,
		Path:         relPath,
		Offset:       0,
		TruncateSize: &size,
		DeferSync:    c.osMount.Load(),
	}, &out)
	if err != nil {
		c.recheckMissing(ctx, err, mountRelPath)
		return err
	}
	c.recordWriteSeq(out.WriteSeq)
	c.observeGen(out.WorkspaceGen)
	c.cache.InvalidatePath(rootAlias, relPath)
	c.cache.PutStat(rootAlias, relPath, out.Stat, false)
	return nil
}

// Mkdir creates a directory on Host A.
func (c *Client) Mkdir(ctx context.Context, mountRelPath string, mode uint32, all bool) error {
	rootAlias, relPath, _ := ParseVirtualPath(mountRelPath)
	var out kongproto.WSFSMkdirOutput
	err := c.callRPC(ctx, "wsfs.mkdir", kongproto.WSFSMkdirInput{
		WSFSAuth:  c.auth(),
		RootAlias: rootAlias,
		Path:      relPath,
		Mode:      mode,
		All:       all,
	}, &out)
	if err != nil {
		c.recheckMissing(ctx, err, mountRelPath)
		return err
	}
	c.recordWriteSeq(out.WriteSeq)
	c.observeGen(out.WorkspaceGen)
	c.cache.InvalidatePath(rootAlias, relPath)
	c.cache.PutStat(rootAlias, relPath, out.Stat, false)
	return nil
}

// Rename atomically moves/renames oldMountRel to newMountRel on Host A.
func (c *Client) Rename(ctx context.Context, oldMountRel, newMountRel string, replace bool) error {
	oldAlias, oldRel, _ := ParseVirtualPath(oldMountRel)
	newAlias, newRel, _ := ParseVirtualPath(newMountRel)
	if oldAlias != newAlias {
		return fmt.Errorf("cannot rename across different workspace roots")
	}
	var out kongproto.WSFSRenameOutput
	err := c.callRPC(ctx, "wsfs.rename", kongproto.WSFSRenameInput{
		WSFSAuth:  c.auth(),
		RootAlias: oldAlias,
		OldPath:   oldRel,
		NewPath:   newRel,
		Replace:   replace,
	}, &out)
	if err != nil {
		c.recheckMissing(ctx, err, oldMountRel)
		return err
	}
	c.recordWriteSeq(out.WriteSeq)
	c.observeGen(out.WorkspaceGen)
	// A moved or replaced path takes everything below it along.
	c.cache.InvalidateTree(oldAlias, oldRel)
	c.cache.InvalidateTree(newAlias, newRel)
	return nil
}

// Remove deletes a file or directory on Host A.
func (c *Client) Remove(ctx context.Context, mountRelPath string, recursive bool) error {
	rootAlias, relPath, _ := ParseVirtualPath(mountRelPath)
	var out kongproto.WSFSRemoveOutput
	err := c.callRPC(ctx, "wsfs.remove", kongproto.WSFSRemoveInput{
		WSFSAuth:  c.auth(),
		RootAlias: rootAlias,
		Path:      relPath,
		Recursive: recursive,
	}, &out)
	if err != nil {
		c.recheckMissing(ctx, err, mountRelPath)
		return err
	}
	c.recordWriteSeq(out.WriteSeq)
	c.observeGen(out.WorkspaceGen)
	c.cache.InvalidateTree(rootAlias, relPath)
	return nil
}

// Symlink creates mountRelPath as a symbolic link whose text is target.
func (c *Client) Symlink(ctx context.Context, mountRelPath, target string) (kongproto.WSFSStat, error) {
	rootAlias, relPath, special := ParseVirtualPath(mountRelPath)
	if special != "" {
		return kongproto.WSFSStat{}, fmt.Errorf("cannot create a link at a virtual path")
	}
	var out kongproto.WSFSSymlinkOutput
	err := c.callRPC(ctx, "wsfs.symlink", kongproto.WSFSSymlinkInput{
		WSFSAuth:  c.auth(),
		RootAlias: rootAlias,
		Path:      relPath,
		Target:    target,
	}, &out)
	if err != nil {
		c.recheckMissing(ctx, err, mountRelPath)
		return kongproto.WSFSStat{}, err
	}
	c.recordWriteSeq(out.WriteSeq)
	c.observeGen(out.WorkspaceGen)
	c.cache.InvalidatePath(rootAlias, relPath)
	c.cache.PutStat(rootAlias, relPath, out.Stat, false)
	return out.Stat, nil
}

// SetAttrRequest names the properties a SetAttr call changes. A nil field
// leaves that property unchanged.
type SetAttrRequest struct {
	Mode             *uint32
	AccessTimeUnixMs *int64
	ModTimeUnixMs    *int64
}

// SetAttr changes permission bits and file times on Host A.
func (c *Client) SetAttr(ctx context.Context, mountRelPath string, req SetAttrRequest) (kongproto.WSFSStat, error) {
	rootAlias, relPath, special := ParseVirtualPath(mountRelPath)
	if special != "" {
		return kongproto.WSFSStat{}, fmt.Errorf("cannot change a virtual path")
	}
	if req.Mode == nil && req.AccessTimeUnixMs == nil && req.ModTimeUnixMs == nil {
		// The request names nothing to change.
		return c.Stat(ctx, mountRelPath)
	}
	var out kongproto.WSFSSetAttrOutput
	err := c.callRPC(ctx, "wsfs.setattr", kongproto.WSFSSetAttrInput{
		WSFSAuth:         c.auth(),
		RootAlias:        rootAlias,
		Path:             relPath,
		Mode:             req.Mode,
		AccessTimeUnixMs: req.AccessTimeUnixMs,
		ModTimeUnixMs:    req.ModTimeUnixMs,
	}, &out)
	if ClassifyError(err) == ErrorKindUnsupported {
		// The host runs a Kong without wsfs.setattr. The change is dropped
		// rather than failing the program's chmod or touch.
		st, statErr := c.Stat(ctx, mountRelPath)
		return st, statErr
	}
	if err != nil {
		c.recheckMissing(ctx, err, mountRelPath)
		return kongproto.WSFSStat{}, err
	}
	c.recordWriteSeq(out.WriteSeq)
	c.observeGen(out.WorkspaceGen)
	c.cache.InvalidatePath(rootAlias, relPath)
	c.cache.PutStat(rootAlias, relPath, out.Stat, false)
	return out.Stat, nil
}

// DirGen identifies the cached listing snapshot of a directory. It changes
// whenever the listing is fetched again.
func (c *Client) DirGen(mountRelPath string) uint64 {
	rootAlias, relPath, _ := ParseVirtualPath(mountRelPath)
	return c.cache.DirGen(rootAlias, relPath)
}

// SetOnInvalidate sets the function told of changes the workspace host
// reported. It runs on the stream's goroutine, so it must only hand the
// paths to other work.
func (c *Client) SetOnInvalidate(fn func(paths []string)) {
	c.onInvalMu.Lock()
	c.onInval = fn
	c.onInvalMu.Unlock()
}

// InvalidatePaths drops cache entries for external host mutations (e.g. from workspace_exec).
func (c *Client) InvalidatePaths(paths []string) {
	if len(paths) == 0 {
		return
	}
	c.cache.InvalidatePaths(paths)
	c.reportInvalidated(paths)
}

// ForgetBelow drops the cached copies of a folder and everything below it,
// for a mount whose system has forgotten them as well.
func (c *Client) ForgetBelow(mountRelPath string) {
	rootAlias, relPath, _ := ParseVirtualPath(mountRelPath)
	c.cache.InvalidateTree(rootAlias, relPath)
}

// reportInvalidated tells the mount of changed paths. No paths means every
// cached entry was dropped because changes were missed.
func (c *Client) reportInvalidated(paths []string) {
	c.onInvalMu.RLock()
	fn := c.onInval
	c.onInvalMu.RUnlock()
	if fn != nil {
		fn(paths)
	}
}

// MountPathForHost maps a Host relative path to a native OS mount path on Runner.
func MountPathForHost(mountRoot, relPath string) string {
	clean := strings.Trim(strings.ReplaceAll(strings.TrimSpace(relPath), `\`, "/"), "/")
	if clean == "" || clean == "." {
		return mountRoot
	}
	return filepath.Join(mountRoot, filepath.FromSlash(clean))
}
