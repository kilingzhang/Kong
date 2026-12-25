//go:build !ios && !android

package wsfsclient

import (
	"context"
	"errors"
	"fmt"
	"path"
	"path/filepath"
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
	// Reattach asks the workspace host for the workspace again when it no
	// longer has the lease, for example after a restart. Without it a lost
	// lease ends the client.
	Reattach func(ctx context.Context) (kongproto.WorkspaceAttachment, error)
	// Working tells whether a turn of the session runs, so that the host
	// stays awake for it.
	Working func() bool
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
	// lease is the attachment requests are made on. A host that restarted
	// gives a new one for the same workspace.
	lease      atomic.Pointer[kongproto.WorkspaceAttachment]
	transport  Transport
	cache      *Cache
	rpcTimeout atomic.Int64
	onWarning  func(string)
	// onInvalMu guards onInval, because a mount sets it after construction.
	onInvalMu sync.RWMutex
	onInval   func([]string)
	onRevoked func()
	reattach  func(ctx context.Context) (kongproto.WorkspaceAttachment, error)
	working   func() bool

	writes       writeOrder
	workspaceGen atomic.Uint64
	// streamGen is the workspace generation up to which the change stream
	// delivered every change.
	streamGen atomic.Uint64
	// down means the host did not answer the last request. The next
	// successful lease renewal clears it.
	down atomic.Bool
	// answeredAt is when the host last gave or renewed the lease, in Unix
	// nanoseconds.
	answeredAt atomic.Int64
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
	pieces      pieceFetches
	walk        walkAhead
	tree        aheadFetch
	startTexts  aheadFetch
	large       largeFiles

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
		transport: opts.Transport,
		cache:     NewCache(opts.CacheMaxBytes),
		onWarning: opts.OnWarning,
		onInval:   opts.OnInvalidate,
		onRevoked: opts.OnRevoked,
		reattach:  opts.Reattach,
		working:   opts.Working,
		renewKick: make(chan struct{}, 1),
	}
	c.lease.Store(opts.Attachment.Clone())
	c.answeredAt.Store(time.Now().UnixNano())
	c.pieces.init()
	c.walk.init()
	c.large.init()
	c.tree.want()
	c.startTexts.want()
	sharedPages.join(c.cache)
	c.cache.SetExactNames(opts.Attachment.HostOS == "linux")
	c.rpcTimeout.Store(int64(timeout))
	c.workspaceGen.Store(opts.Attachment.InitialGen)
	c.streamGen.Store(opts.Attachment.InitialGen)

	bgCtx, cancel := context.WithCancel(context.Background())
	c.cancelBg = cancel
	c.pieces.ctx = bgCtx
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
	return *c.lease.Load().Clone()
}

// MaxWriteSeq returns the highest committed write_seq seen by this Runner client.
func (c *Client) MaxWriteSeq() uint64 {
	return c.writes.newest.Load()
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

// InTouch reports whether the host was heard a moment ago, and no request has
// gone unanswered since.
func (c *Client) InTouch() bool {
	return !c.IsDown() && (time.Since(time.Unix(0, c.answeredAt.Load())) < reportSilence || c.cache.reportsHeard())
}

// Ended reports whether the client is of no use any more: it was closed, or the
// host took the workspace back.
func (c *Client) Ended() bool {
	return c.closed.Load() || c.revoked.Load()
}

// RenewSoon renews the lease without waiting for its time, to tell the host
// that the session began or stopped working.
func (c *Client) RenewSoon() { c.kickRenew() }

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
		_ = c.transport.Call(ctx, "wsfs.lease.release", &kongproto.WSFSLeaseReleaseInput{WSFSAuth: c.auth()}, &kongproto.WSFSLeaseReleaseOutput{})
		cancel()
	}
	c.bgWG.Wait()
	sharedPages.leave(c.cache)
	c.cache.Clear()
}

func (c *Client) auth() kongproto.WSFSAuth {
	att := c.lease.Load()
	return kongproto.WSFSAuth{AttachmentID: att.AttachmentID, CapabilityToken: att.CapabilityToken}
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
	if err == nil || !IsLeaseExpired(err) && !(c.reattach != nil && isLeaseRefused(err)) {
		return err
	}
	// The device slept past the lease's expiration, or the link was down
	// longer than it, or the host restarted and forgot the lease. It is
	// renewed or asked for again here and the request is sent once more.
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
	err := c.callOnce(ctx, method, in, out)
	if repeatsAfterStall(method) && ctx.Err() == nil && isUnanswered(err) {
		// One request got lost while the link stayed up. A program sees an
		// error of the file for it, so the request goes out once more.
		err = c.callOnce(ctx, method, in, out)
	}
	if err != nil {
		msg := strings.ToLower(err.Error())
		if strings.Contains(msg, "offline") || strings.Contains(msg, "link_lost") || strings.Contains(msg, "connection refused") || strings.Contains(msg, "closed network connection") {
			c.down.Store(true)
			c.kickRenew()
		}
	}
	return err
}

// callOnce sends one request within the client's time limit for one.
func (c *Client) callOnce(ctx context.Context, method string, in, out any) error {
	callCtx, cancel := context.WithTimeout(ctx, time.Duration(c.rpcTimeout.Load()))
	defer cancel()
	if req, ok := in.(leasedRequest); ok {
		req.SetAuth(c.auth())
	}
	return c.transport.Call(callCtx, method, in, out)
}

// leasedRequest is a request made on the lease, by embedding WSFSAuth.
type leasedRequest interface{ SetAuth(kongproto.WSFSAuth) }

// Call sends a workspace request that is not a file operation, such as running
// a command. request makes it for a lease and the number of the last change
// made here, which the host has to have seen. It takes as long as ctx allows.
func (c *Client) Call(ctx context.Context, method string, request func(auth kongproto.WSFSAuth, writeSeq uint64) any, out any) error {
	return c.With(ctx, func(auth kongproto.WSFSAuth, writeSeq uint64) error {
		return c.transport.Call(ctx, method, request(auth, writeSeq), out)
	})
}

// With gives do the current lease, and once more with a renewed one when the
// host no longer accepts it.
func (c *Client) With(ctx context.Context, do func(auth kongproto.WSFSAuth, writeSeq uint64) error) error {
	if c.Ended() || c.transport == nil {
		return ErrLinkDown
	}
	startedAt := time.Now()
	err := do(c.auth(), c.MaxWriteSeq())
	if err != nil && (IsLeaseExpired(err) || c.reattach != nil && isLeaseRefused(err)) && c.renewLease(ctx, startedAt) {
		return do(c.auth(), c.MaxWriteSeq())
	}
	return err
}

// repeatsAfterStall names the requests that only look at the workspace, which
// are sent once more when they got no answer.
func repeatsAfterStall(method string) bool {
	switch method {
	case "wsfs.stat", "wsfs.readdir_plus", "wsfs.tree", "wsfs.read", "wsfs.read_files", "wsfs.read_bulk":
		return true
	}
	return false
}

// isUnanswered tells that a request ran out of time without an answer, on a
// link that was not reported down.
func isUnanswered(err error) bool {
	if apiErr, ok := kongproto.AsAPIError(err); ok {
		return apiErr.Code == kongproto.ErrCodeDeadlineExceeded || apiErr.Code == kongproto.ErrCodeStalled
	}
	return errors.Is(err, context.DeadlineExceeded)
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
	err := c.renew(ctx)
	if isLeaseGone(err) && c.reattach != nil {
		err = c.attachAgain(ctx)
	}
	return err == nil
}

// attachAgain gets a new lease from a host that no longer has this one. The
// caller holds renewal.mu.
func (c *Client) attachAgain(ctx context.Context) error {
	att, err := c.reattach(ctx)
	if err != nil {
		return err
	}
	c.takeLease(att)
	c.renewal.lastAt = time.Now()
	return nil
}

// Reuse lets the client go on with att, a lease of the same workspace that the
// caller got from the host.
func (c *Client) Reuse(att kongproto.WorkspaceAttachment) {
	c.renewal.mu.Lock()
	defer c.renewal.mu.Unlock()
	c.takeLease(att)
	c.renewal.lastAt = time.Now()
}

func (c *Client) takeLease(att kongproto.WorkspaceAttachment) {
	if old := c.lease.Load(); old.CapabilityToken != att.CapabilityToken {
		// A new lease counts its changes from the start, and nobody told
		// this client what changed in between.
		c.writes.newest.Store(0)
		c.workspaceGen.Store(att.InitialGen)
		c.streamGen.Store(att.InitialGen)
		c.forgetAll()
	}
	c.lease.Store(att.Clone())
	c.answeredAt.Store(time.Now().UnixNano())
	c.down.Store(false)
}

// renew extends the lease and marks the host as answering again. Both
// callers hold renewal.mu, which is what keeps lastAt true.
func (c *Client) renew(ctx context.Context) error {
	var out kongproto.WSFSLeaseRenewOutput
	in := kongproto.WSFSLeaseRenewInput{Working: c.working != nil && c.working()}
	if err := c.callTransport(ctx, "wsfs.lease.renew", &in, &out); err != nil {
		return err
	}
	c.observeGen(out.WorkspaceGen)
	c.renewal.lastAt = time.Now()
	c.answeredAt.Store(time.Now().UnixNano())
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
// Cached metadata and file pages the host does not report on are read again
// after a short time, which bounds how long an earlier version stays visible.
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
	err := c.callRPC(ctx, "wsfs.sync", &kongproto.WSFSSyncInput{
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
		if len(c.lease.Load().ExtraRoots) == 0 {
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
	if k := normCacheKey(rootAlias, relPath); k.path != "." && c.awaitListing(ctx, parentKey(k)) {
		if st, neg, ok := c.cache.GetStat(rootAlias, relPath); ok {
			if neg {
				return kongproto.WSFSStat{}, fmt.Errorf("not found (cached)")
			}
			return st, nil
		}
	}
	if err := c.checkScanStorm(relPath); err != nil {
		return kongproto.WSFSStat{}, err
	}
	c.notCached()
	c.lookedUp(mountRelPath)
	// The host's answer describes the file when the request reached it. A
	// write made meanwhile knows better, so the answer is kept out of the
	// cache in that case.
	from := answer{asked: c.cache.Clock()}
	var out kongproto.WSFSStatOutput
	err := c.callRPC(ctx, "wsfs.stat", &kongproto.WSFSStatInput{
		RootAlias: rootAlias,
		Path:      relPath,
	}, &out)
	c.walk.answered(&c.walk.lookups)
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "not_found") || strings.Contains(strings.ToLower(err.Error()), "no such file") {
			c.reportChanged(c.cache.ObserveStat(rootAlias, relPath, kongproto.WSFSStat{}, true, from), mountRelPath)
		}
		return kongproto.WSFSStat{}, err
	}
	c.observeGen(out.WorkspaceGen)
	from.gen = out.WorkspaceGen
	c.reportChanged(c.cache.ObserveStat(rootAlias, relPath, out.Stat, false, from), mountRelPath)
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
		entries := make([]kongproto.WSFSDirEntry, 0, len(c.lease.Load().ExtraRoots))
		for _, er := range c.lease.Load().ExtraRoots {
			entries = append(entries, kongproto.WSFSDirEntry{
				Name: er.Alias,
				Stat: kongproto.WSFSStat{Name: er.Alias, Kind: kongproto.WSFSKindDir, Mode: 0555, ReadOnly: er.ReadOnly},
			})
		}
		return entries, nil
	}
	defer c.folderListed(mountRelPath)
	c.awaitListing(ctx, normCacheKey(rootAlias, relPath))
	if cached, ok := c.cache.GetDir(rootAlias, relPath); ok {
		return cached, nil
	}
	if err := c.checkScanStorm(relPath); err != nil {
		return nil, err
	}
	c.notCached()
	all, _, err := c.fetchListing(ctx, mountRelPath, 0)
	c.walk.answered(&c.walk.lists)
	return all, err
}

// fetchListing asks the host for the listing of a folder and caches it. One that
// takes more than maxRequests requests is given up, and whole is then false; 0
// sets no limit.
func (c *Client) fetchListing(ctx context.Context, mountRelPath string, maxRequests int) (all []kongproto.WSFSDirEntry, whole bool, err error) {
	rootAlias, relPath, _ := ParseVirtualPath(mountRelPath)
	from := answer{asked: c.cache.Clock(), reported: true}
	cursor := 0
	for requests := 1; ; requests++ {
		var out kongproto.WSFSReaddirPlusOutput
		err := c.callRPC(ctx, "wsfs.readdir_plus", &kongproto.WSFSReaddirPlusInput{
			RootAlias: rootAlias,
			Path:      relPath,
			Cursor:    cursor,
			Limit:     kongproto.WSFSDefaultReaddirLimit,
		}, &out)
		if err != nil {
			return nil, false, err
		}
		c.observeGen(out.WorkspaceGen)
		if requests == 1 {
			from.gen = out.WorkspaceGen
		}
		from.reported = from.reported && out.Reported
		all = append(all, out.Entries...)
		if !out.HasMore || out.NextCursor <= cursor {
			break
		}
		if requests == maxRequests {
			return nil, false, nil
		}
		cursor = out.NextCursor
	}
	return c.keepListing(mountRelPath, all, from), true, nil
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
			return c.readLarge(ctx, mountRelPath, offset, length, st)
		}
		if statErr == nil && offset >= st.Size {
			return []byte{}, true, nil
		}
		small := attempt == 1 && offset == 0 && st.Size <= smallFileBytes
		if small {
			c.smallRead(mountRelPath, c.cache.HasPage(rootAlias, relPath, 0))
		}
		data, eof, mixed, err := c.readPages(ctx, mountRelPath, offset, length, st)
		if small {
			c.walk.answered(&c.walk.reads)
		}
		if err != nil || !mixed || attempt == maxReadAttempts {
			return data, eof, err
		}
	}
}

// Truncate sets file size on Host A synchronously.
func (c *Client) Truncate(ctx context.Context, mountRelPath string, size int64) error {
	rootAlias, relPath, _ := ParseVirtualPath(mountRelPath)
	var out kongproto.WSFSWriteOutput
	err := c.callRPC(ctx, "wsfs.write", &kongproto.WSFSWriteInput{
		RootAlias:    rootAlias,
		Path:         relPath,
		Offset:       0,
		TruncateSize: &size,
		DeferSync:    c.osMount.Load(),
	}, &out)
	if err != nil {
		c.changeFailed(ctx, err, mountRelPath)
		return err
	}
	c.changed(rootAlias, relPath, &out.Stat, out.WriteSeq, out.WorkspaceGen)
	return nil
}

// Mkdir creates a directory on Host A.
func (c *Client) Mkdir(ctx context.Context, mountRelPath string, mode uint32, all bool) error {
	rootAlias, relPath, _ := ParseVirtualPath(mountRelPath)
	var out kongproto.WSFSMkdirOutput
	err := c.callRPC(ctx, "wsfs.mkdir", &kongproto.WSFSMkdirInput{
		RootAlias: rootAlias,
		Path:      relPath,
		Mode:      mode,
		All:       all,
	}, &out)
	if err != nil {
		c.changeFailed(ctx, err, mountRelPath)
		return err
	}
	c.changed(rootAlias, relPath, &out.Stat, out.WriteSeq, out.WorkspaceGen)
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
	err := c.callRPC(ctx, "wsfs.rename", &kongproto.WSFSRenameInput{
		RootAlias: oldAlias,
		OldPath:   oldRel,
		NewPath:   newRel,
		Replace:   replace,
	}, &out)
	if err != nil {
		c.changeFailed(ctx, err, oldMountRel, newMountRel)
		return err
	}
	c.changed(oldAlias, oldRel, nil, out.WriteSeq, out.WorkspaceGen)
	if out.Stat != nil {
		c.changed(newAlias, newRel, out.Stat, out.WriteSeq, out.WorkspaceGen)
	} else {
		c.cache.Forget(newAlias, newRel)
	}
	return nil
}

// Remove deletes a file or directory on Host A.
func (c *Client) Remove(ctx context.Context, mountRelPath string, recursive bool) error {
	rootAlias, relPath, _ := ParseVirtualPath(mountRelPath)
	var out kongproto.WSFSRemoveOutput
	err := c.callRPC(ctx, "wsfs.remove", &kongproto.WSFSRemoveInput{
		RootAlias: rootAlias,
		Path:      relPath,
		Recursive: recursive,
	}, &out)
	if err != nil {
		c.changeFailed(ctx, err, mountRelPath)
		return err
	}
	c.changed(rootAlias, relPath, nil, out.WriteSeq, out.WorkspaceGen)
	return nil
}

// Symlink creates mountRelPath as a symbolic link whose text is target.
func (c *Client) Symlink(ctx context.Context, mountRelPath, target string) (kongproto.WSFSStat, error) {
	rootAlias, relPath, special := ParseVirtualPath(mountRelPath)
	if special != "" {
		return kongproto.WSFSStat{}, fmt.Errorf("cannot create a link at a virtual path")
	}
	var out kongproto.WSFSSymlinkOutput
	err := c.callRPC(ctx, "wsfs.symlink", &kongproto.WSFSSymlinkInput{
		RootAlias: rootAlias,
		Path:      relPath,
		Target:    target,
	}, &out)
	if err != nil {
		c.changeFailed(ctx, err, mountRelPath)
		return kongproto.WSFSStat{}, err
	}
	c.changed(rootAlias, relPath, &out.Stat, out.WriteSeq, out.WorkspaceGen)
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
	err := c.callRPC(ctx, "wsfs.setattr", &kongproto.WSFSSetAttrInput{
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
		c.changeFailed(ctx, err, mountRelPath)
		return kongproto.WSFSStat{}, err
	}
	c.changed(rootAlias, relPath, &out.Stat, out.WriteSeq, out.WorkspaceGen)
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

// CommandChanged takes in the paths a command on the host changed. What the
// host reported by itself up to that generation is known already.
func (c *Client) CommandChanged(paths []string, gen uint64) {
	if gen == 0 || c.streamGen.Load() < gen {
		c.InvalidatePaths(paths)
	}
}

// InvalidatePaths drops the cached copies of paths that changed on the host.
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
	c.cache.Forget(rootAlias, relPath)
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
