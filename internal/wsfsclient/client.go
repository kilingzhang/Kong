//go:build !ios && !android

package wsfsclient

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"kong/internal/kongproto"
)

const (
	defaultRPCTimeout         = 8 * time.Second
	maxCoalesceBufferBytes    = 512 << 10 // 512 KiB per open write handle before auto-flush
	scanStormOpsPerSecondCap  = 1200
	scanStormWarnThreshold    = 600
	defaultLeaseRenewInterval = 90 * time.Second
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

type writeSegment struct {
	offset int64
	data   []byte
}

// WriteBuffer holds pending coalesced writes for one open file handle.
type WriteBuffer struct {
	mu        sync.Mutex
	rootAlias string
	path      string
	mode      *uint32
	truncate  bool
	create    bool
	exclusive bool
	segments  []writeSegment
	totalSize int
}

// Client manages cached POSIX I/O, causal write_seq ordering, coalesced
// write-through, and live invalidation for an attached remote workspace.
type Client struct {
	att        kongproto.WorkspaceAttachment
	transport  Transport
	cache      *Cache
	rpcTimeout time.Duration
	onWarning  func(string)
	onInval    func([]string)
	onRevoked  func()

	maxWriteSeq  atomic.Uint64
	workspaceGen atomic.Uint64
	down         atomic.Bool
	closed       atomic.Bool

	stormMu     sync.Mutex
	stormWinAt  time.Time
	stormOps    int
	stormWarned bool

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
		att:        opts.Attachment,
		transport:  opts.Transport,
		cache:      NewCache(opts.CacheMaxBytes),
		rpcTimeout: timeout,
		onWarning:  opts.OnWarning,
		onInval:    opts.OnInvalidate,
		onRevoked:  opts.OnRevoked,
	}
	c.workspaceGen.Store(opts.Attachment.InitialGen)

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
	return c.down.Load() || c.closed.Load()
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
		return ErrLinkDown
	}
	if c.transport == nil {
		return ErrLinkDown
	}
	if ctx == nil {
		ctx = context.Background()
	}
	callCtx, cancel := context.WithTimeout(ctx, c.rpcTimeout)
	defer cancel()
	err := c.transport.Call(callCtx, method, in, out)
	if err != nil {
		msg := strings.ToLower(err.Error())
		if strings.Contains(msg, "offline") || strings.Contains(msg, "link_lost") || strings.Contains(msg, "connection refused") || strings.Contains(msg, "closed network connection") {
			c.down.Store(true)
		}
	}
	return err
}

func (c *Client) checkScanStorm(p string) error {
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
	var out kongproto.WSFSStatOutput
	err := c.callRPC(ctx, "wsfs.stat", kongproto.WSFSStatInput{
		WSFSAuth:  c.auth(),
		RootAlias: rootAlias,
		Path:      relPath,
	}, &out)
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "not_found") || strings.Contains(strings.ToLower(err.Error()), "no such file") {
			c.cache.PutStat(rootAlias, relPath, kongproto.WSFSStat{}, true)
		}
		return kongproto.WSFSStat{}, err
	}
	c.observeGen(out.WorkspaceGen)
	c.cache.PutStat(rootAlias, relPath, out.Stat, false)
	return out.Stat, nil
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
	c.cache.PutDir(rootAlias, relPath, all)
	return all, nil
}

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

	st, statErr := c.Stat(ctx, mountRelPath)
	if statErr == nil && (st.OnDemandOnly || st.Size > kongproto.WSFSDefaultCacheBypassBytes) {
		var out kongproto.WSFSReadOutput
		err := c.callRPC(ctx, "wsfs.read_bulk", kongproto.WSFSReadInput{
			WSFSAuth:  c.auth(),
			RootAlias: rootAlias,
			Path:      relPath,
			Offset:    offset,
			Length:    length,
		}, &out)
		if err != nil {
			return nil, false, err
		}
		c.observeGen(out.WorkspaceGen)
		return out.Data, out.EOF, nil
	}

	if statErr == nil && offset >= st.Size {
		return []byte{}, true, nil
	}

	var result []byte
	cur := offset
	remaining := length
	eofReached := false

	for remaining > 0 {
		pageIdx := cur / DefaultPageBytes
		pageOff := int(cur % DefaultPageBytes)
		pageData, ok := c.cache.GetPage(rootAlias, relPath, pageIdx)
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
				return nil, false, err
			}
			c.observeGen(out.WorkspaceGen)
			c.cache.PutStat(rootAlias, relPath, out.Stat, false)
			pageData = out.Data
			if out.Stat.Size <= kongproto.WSFSDefaultCacheBypassBytes {
				c.cache.PutPage(rootAlias, relPath, pageIdx, pageData, out.WorkspaceGen)
			}
			eofReached = out.EOF
		}
		if pageOff >= len(pageData) {
			eofReached = true
			break
		}
		avail := len(pageData) - pageOff
		take := min(remaining, avail)
		result = append(result, pageData[pageOff:pageOff+take]...)
		cur += int64(take)
		remaining -= take
		if take < DefaultPageBytes-pageOff || len(pageData) < DefaultPageBytes {
			eofReached = true
			break
		}
	}
	return result, eofReached, nil
}

// NewWriteBuffer starts a coalesced write buffer for one open file handle.
func (c *Client) NewWriteBuffer(mountRelPath string, create, truncate, exclusive bool, mode *uint32) *WriteBuffer {
	rootAlias, relPath, _ := ParseVirtualPath(mountRelPath)
	return &WriteBuffer{
		rootAlias: rootAlias,
		path:      relPath,
		mode:      mode,
		create:    create,
		truncate:  truncate,
		exclusive: exclusive,
	}
}

// StageWrite appends a write chunk into wb and flushes immediately if exceeding 512 KiB.
func (c *Client) StageWrite(ctx context.Context, wb *WriteBuffer, offset int64, data []byte) error {
	if wb == nil {
		return nil
	}
	cp := make([]byte, len(data))
	copy(cp, data)

	wb.mu.Lock()
	wb.segments = append(wb.segments, writeSegment{offset: offset, data: cp})
	wb.totalSize += len(cp)
	needFlush := wb.totalSize >= maxCoalesceBufferBytes
	wb.mu.Unlock()

	if needFlush {
		return c.FlushWriteBuffer(ctx, wb)
	}
	return nil
}

// FlushWriteBuffer writes all coalesced segments synchronously to Host A,
// updating maxWriteSeq and invalidating local cache for the written path.
func (c *Client) FlushWriteBuffer(ctx context.Context, wb *WriteBuffer) error {
	if wb == nil {
		return nil
	}
	wb.mu.Lock()
	segs := wb.segments
	create := wb.create
	truncate := wb.truncate
	exclusive := wb.exclusive
	mode := wb.mode
	wb.segments = nil
	wb.totalSize = 0
	wb.create = false
	wb.truncate = false
	wb.exclusive = false
	wb.mu.Unlock()

	if len(segs) == 0 && !create && !truncate {
		return nil
	}
	if len(segs) == 0 {
		return c.writeChunkWithIdem(ctx, writeChunkRequest{
			rootAlias: wb.rootAlias,
			relPath:   wb.path,
			create:    create,
			truncate:  truncate,
			exclusive: exclusive,
			mode:      mode,
		})
	}
	coalesced := coalesceContiguousSegments(segs)
	for i, seg := range coalesced {
		isFirst := i == 0
		if err := c.writeChunkWithIdem(ctx, writeChunkRequest{
			rootAlias: wb.rootAlias,
			relPath:   wb.path,
			offset:    seg.offset,
			data:      seg.data,
			create:    isFirst && create,
			truncate:  isFirst && truncate,
			exclusive: isFirst && exclusive,
			mode:      mode,
		}); err != nil {
			return err
		}
	}
	return nil
}

func coalesceContiguousSegments(segs []writeSegment) []writeSegment {
	if len(segs) <= 1 {
		return segs
	}
	var out []writeSegment
	cur := writeSegment{
		offset: segs[0].offset,
		data:   append([]byte(nil), segs[0].data...),
	}
	for _, next := range segs[1:] {
		if cur.offset+int64(len(cur.data)) == next.offset {
			cur.data = append(cur.data, next.data...)
		} else {
			out = append(out, cur)
			cur = writeSegment{
				offset: next.offset,
				data:   append([]byte(nil), next.data...),
			}
		}
	}
	out = append(out, cur)
	return out
}

type writeChunkRequest struct {
	rootAlias string
	relPath   string
	offset    int64
	data      []byte
	create    bool
	truncate  bool
	exclusive bool
	mode      *uint32
}

func (c *Client) writeChunkWithIdem(ctx context.Context, req writeChunkRequest) error {
	var rawID [8]byte
	_, _ = rand.Read(rawID[:])
	idemKey := hex.EncodeToString(rawID[:])

	var out kongproto.WSFSWriteOutput
	err := c.callRPC(ctx, "wsfs.write", kongproto.WSFSWriteInput{
		WSFSAuth:       c.auth(),
		RootAlias:      req.rootAlias,
		Path:           req.relPath,
		Offset:         req.offset,
		Data:           req.data,
		Create:         req.create,
		Truncate:       req.truncate,
		Exclusive:      req.exclusive,
		Mode:           req.mode,
		IdempotencyKey: idemKey,
	}, &out)
	if err != nil {
		return err
	}
	c.recordWriteSeq(out.WriteSeq)
	c.observeGen(out.WorkspaceGen)
	c.cache.InvalidatePath(req.rootAlias, req.relPath)
	c.cache.PutStat(req.rootAlias, req.relPath, out.Stat, false)
	return nil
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
	}, &out)
	if err != nil {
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
		return err
	}
	c.recordWriteSeq(out.WriteSeq)
	c.observeGen(out.WorkspaceGen)
	c.cache.InvalidatePath(oldAlias, oldRel)
	c.cache.InvalidatePath(newAlias, newRel)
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
		return err
	}
	c.recordWriteSeq(out.WriteSeq)
	c.observeGen(out.WorkspaceGen)
	c.cache.InvalidatePath(rootAlias, relPath)
	return nil
}

// InvalidatePaths drops cache entries for external host mutations (e.g. from workspace_exec).
func (c *Client) InvalidatePaths(paths []string) {
	if len(paths) == 0 {
		return
	}
	for _, p := range paths {
		c.cache.InvalidatePath("", p)
	}
	if c.onInval != nil {
		c.onInval(paths)
	}
}

func (c *Client) recordWriteSeq(seq uint64) {
	for {
		cur := c.maxWriteSeq.Load()
		if seq <= cur {
			return
		}
		if c.maxWriteSeq.CompareAndSwap(cur, seq) {
			return
		}
	}
}

func (c *Client) observeGen(gen uint64) {
	for {
		cur := c.workspaceGen.Load()
		if gen <= cur {
			return
		}
		if c.workspaceGen.CompareAndSwap(cur, gen) {
			return
		}
	}
}

func (c *Client) runRenewLoop(ctx context.Context) {
	ticker := time.NewTicker(defaultLeaseRenewInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if c.IsDown() {
				return
			}
			var out kongproto.WSFSLeaseRenewOutput
			if err := c.callRPC(ctx, "wsfs.lease.renew", kongproto.WSFSLeaseRenewInput{WSFSAuth: c.auth()}, &out); err == nil {
				c.observeGen(out.WorkspaceGen)
			}
		}
	}
}

func (c *Client) runChangesLoop(ctx context.Context) {
	for {
		if ctx.Err() != nil || c.IsDown() {
			return
		}
		rc, err := c.transport.OpenChangesStream(ctx, c.att.AttachmentID, c.att.CapabilityToken)
		if err != nil {
			select {
			case <-ctx.Done():
				return
			case <-time.After(750 * time.Millisecond):
				continue
			}
		}
		sc := bufio.NewScanner(rc)
		sc.Buffer(make([]byte, 0, 16<<10), 1<<20)
		for sc.Scan() {
			var ev kongproto.WSFSChangeEvent
			if json.Unmarshal(sc.Bytes(), &ev) != nil {
				continue
			}
			c.handleChangeEvent(ev)
		}
		_ = rc.Close()
		if c.IsDown() || ctx.Err() != nil {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(500 * time.Millisecond):
		}
	}
}

func (c *Client) handleChangeEvent(ev kongproto.WSFSChangeEvent) {
	c.observeGen(ev.WorkspaceGen)
	switch ev.Type {
	case "revoked":
		c.down.Store(true)
		c.cache.Clear()
		if c.onRevoked != nil {
			c.onRevoked()
		}
	case "changes":
		if ev.Reset {
			c.cache.Clear()
			return
		}
		// Self-echo suppression: our own Write/Mkdir/Rename/Remove already
		// updated and invalidated our cache synchronously.
		if ev.OriginAttachmentID == c.att.AttachmentID && ev.OriginWriteSeq > 0 && ev.OriginWriteSeq <= c.maxWriteSeq.Load() {
			return
		}
		if len(ev.ChangedPaths) > 0 {
			c.InvalidatePaths(ev.ChangedPaths)
		}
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
