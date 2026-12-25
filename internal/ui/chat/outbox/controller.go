package outbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"kong/internal/agentproto"
)

const (
	OutboxFileName = "mobile-outbox.json"
	StateQueued    = "queued"
	StateSending   = "sending"
	StateFailed    = "failed"

	outboxRetryBaseDelay = 2 * time.Second
	outboxRetryMaxDelay  = 30 * time.Second
)

// Controller manages durable offline message queueing, editing, retries, and ordered draining.
type Controller struct {
	host            Host
	loaded          bool
	loading         bool
	dirtyDuringLoad bool
	loadDone        chan struct{}
	seq             uint64
	entries         []Entry
	inFlight        map[string]bool
	ForceEnabled    bool
	TestSendHook    func(entry Entry) error
	TestRunOnMain   func(fn func())
	TestRetryDelay  time.Duration

	retryMu         sync.Mutex
	retryTimer      *time.Timer
	retryGeneration uint64
	retryAttempt    int

	saveMu         sync.Mutex
	saveWake       chan struct{}
	savePending    bool
	pendingPath    string
	pendingEntries []Entry
}

// NewController creates an outbox Controller backed by host.
func NewController(host Host) *Controller {
	return &Controller{host: host}
}

// Enabled reports whether offline queueing should intercept disconnected mobile sends.
func (c *Controller) Enabled() bool {
	if c == nil || c.host == nil {
		return false
	}
	return !c.host.IsDesktopPlatform() || c.host.RuntimeReady() || c.ForceEnabled
}

func (c *Controller) outboxPath() string {
	return filepath.Join(c.host.AgentStateDir(), OutboxFileName)
}

func cloneOutboxEntries(src []Entry) []Entry {
	if len(src) == 0 {
		return nil
	}
	out := make([]Entry, len(src))
	for i, e := range src {
		out[i] = e
		if len(e.Attachments) > 0 {
			out[i].Attachments = slices.Clone(e.Attachments)
		}
		if len(e.Media) > 0 {
			out[i].Media = slices.Clone(e.Media)
		}
		if len(e.Skills) > 0 {
			out[i].Skills = slices.Clone(e.Skills)
		}
		if len(e.Mentions) > 0 {
			out[i].Mentions = slices.Clone(e.Mentions)
		}
	}
	return out
}

func parseOutboxDiskEntries(raw []byte) []Entry {
	var disk struct {
		Entries []Entry `json:"entries"`
	}
	if err := json.Unmarshal(raw, &disk); err != nil {
		return nil
	}
	clean := make([]Entry, 0, len(disk.Entries))
	for _, e := range disk.Entries {
		if strings.TrimSpace(e.ID) == "" || strings.TrimSpace(e.SessionID) == "" {
			continue
		}
		if e.State == StateSending || e.State == "" {
			e.State = StateQueued
		}
		if e.ServerID == "" {
			sid, _ := splitServerEntityID(e.SessionID)
			e.ServerID = sid
		}
		e.ClientMessageID = strings.TrimSpace(e.ClientMessageID)
		if e.ClientMessageID == "" {
			e.ClientMessageID = agentproto.NewClientMessageID()
		}
		clean = append(clean, e)
	}
	return clean
}

func writeOutboxDiskSnapshot(path string, entries []Entry) {
	if len(entries) == 0 {
		_ = os.Remove(path)
		return
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return
	}
	payload, err := json.MarshalIndent(struct {
		Version int     `json:"version"`
		Entries []Entry `json:"entries"`
	}{
		Version: 1,
		Entries: entries,
	}, "", "  ")
	if err != nil {
		return
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, payload, 0o600); err != nil {
		return
	}
	_ = os.Rename(tmp, path)
}

func (c *Controller) ensureLoaded() {
	if c == nil || c.host == nil || c.loaded {
		return
	}
	c.loaded = true
	path := c.outboxPath()
	if !c.host.RuntimeReady() {
		raw, err := os.ReadFile(path)
		if err != nil {
			c.loaded = !errors.Is(err, os.ErrPermission)
			return
		}
		c.entries = parseOutboxDiskEntries(raw)
		return
	}
	c.loading = true
	done := make(chan struct{})
	c.loadDone = done
	go func() {
		defer close(done)
		raw, err := os.ReadFile(path)
		var clean []Entry
		if err == nil {
			clean = parseOutboxDiskEntries(raw)
		}
		mygo.RunOnMain(func() {
			c.loading = false
			if errors.Is(err, os.ErrPermission) {
				// The phone was not unlocked since it restarted: what is
				// queued is still in the file, so it is read again later.
				c.loaded = false
				return
			}
			if len(clean) == 0 {
				return
			}
			existing := make(map[string]struct{}, len(c.entries))
			for _, e := range c.entries {
				existing[e.ID] = struct{}{}
			}
			merged := make([]Entry, 0, len(clean)+len(c.entries))
			touchedSessions := make(map[string]struct{}, len(clean))
			for _, e := range clean {
				if _, dup := existing[e.ID]; dup {
					continue
				}
				merged = append(merged, e)
				touchedSessions[e.SessionID] = struct{}{}
			}
			merged = append(merged, c.entries...)
			c.entries = merged
			for sid := range touchedSessions {
				c.host.BumpSessionContentSeq(sid)
			}
			if c.dirtyDuringLoad {
				c.dirtyDuringLoad = false
				c.save()
			}
			c.host.InvalidateAllWindows()
			c.DrainForAllConnected()
		})
	}()
}

func (c *Controller) runSaveWorker(wake chan struct{}, waitLoad <-chan struct{}) {
	if waitLoad != nil {
		<-waitLoad
	}
	for range wake {
		for {
			c.saveMu.Lock()
			if !c.savePending {
				c.saveMu.Unlock()
				break
			}
			path := c.pendingPath
			snap := c.pendingEntries
			c.pendingEntries = nil
			c.savePending = false
			c.saveMu.Unlock()
			writeOutboxDiskSnapshot(path, snap)
		}
	}
}

func (c *Controller) save() {
	if c == nil || c.host == nil {
		return
	}
	path := c.outboxPath()
	if c.loading {
		c.dirtyDuringLoad = true
	}
	snap := cloneOutboxEntries(c.entries)
	if !c.host.RuntimeReady() {
		writeOutboxDiskSnapshot(path, snap)
		return
	}
	c.saveMu.Lock()
	c.pendingPath = path
	c.pendingEntries = snap
	c.savePending = true
	if c.saveWake == nil {
		ch := make(chan struct{}, 1)
		c.saveWake = ch
		go c.runSaveWorker(ch, c.loadDone)
	}
	wake := c.saveWake
	c.saveMu.Unlock()
	select {
	case wake <- struct{}{}:
	default:
	}
}

// IsServerOffline reports whether serverID currently lacks an active control backend.
func (c *Controller) IsServerOffline(sid string) bool {
	if c == nil || c.host == nil {
		return false
	}
	return !c.host.HasControlBackendFor(normalizeServerID(sid))
}

// IsRetryableNetErr reports whether err indicates a transient network interruption
// that should keep the entry queued rather than marked failed.
func IsRetryableNetErr(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	low := strings.ToLower(err.Error())
	for _, needle := range []string{
		"not connected",
		"disconnected",
		"connection refused",
		"connection reset",
		"broken pipe",
		"unexpected eof",
		"eof",
		"use of closed network connection",
		"network is unreachable",
		"no route to host",
		"i/o timeout",
		"timed out",
		"deadline exceeded",
		"offline",
	} {
		if strings.Contains(low, needle) {
			return true
		}
	}
	return false
}

// Enqueue persists a new offline turn item and notifies windows.
func (c *Controller) Enqueue(req EnqueueRequest) Entry {
	c.ensureLoaded()
	sid, _ := splitServerEntityID(req.SessionID)
	c.seq++
	id := fmt.Sprintf("outbox-%d-%d", time.Now().UnixMilli(), c.seq)
	gwHostID := ""
	if c.host != nil {
		gwHostID = strings.TrimSpace(c.host.ActiveGatewayHostID())
	}
	entry := Entry{
		ID:              id,
		GatewayHostID:   gwHostID,
		SessionID:       req.SessionID,
		ServerID:        normalizeServerID(sid),
		BlockID:         req.BlockID,
		Prompt:          req.Prompt,
		ClientMessageID: strings.TrimSpace(req.ClientMessageID),
		Engine:          strings.TrimSpace(req.Engine),
		Model:           req.Model,
		Effort:          req.Effort,
		SandboxMode:     req.SandboxMode,
		ServiceTier:     req.ServiceTier,
		Attachments:     append([]string(nil), req.Attachments...),
		Media:           append([]agentproto.MediaInput(nil), req.Media...),
		Skills:          append([]agentproto.SkillInput(nil), req.Skills...),
		Mentions:        append([]agentproto.MentionInput(nil), req.Mentions...),
		CreatedAtMs:     time.Now().UnixMilli(),
		State:           StateQueued,
		SkipTranslation: req.SkipTranslation,
	}
	c.entries = append(c.entries, entry)
	c.save()
	c.host.BumpSessionContentSeq(req.SessionID)
	c.host.InvalidateAllWindows()
	c.scheduleRetry()
	return entry
}

func (c *Controller) matchesActiveGateway(e Entry) bool {
	if c == nil || c.host == nil {
		return true
	}
	return c.host.MatchesGatewayHostID(e.GatewayHostID)
}

// EntriesForSession returns queued or failed outbox items belonging to
// sessionID. An entry whose message the server already holds is left out: the
// timeline shows the server's copy, and the next drain removes the entry.
func (c *Controller) EntriesForSession(sessionID string) []Entry {
	if c == nil || sessionID == "" {
		return nil
	}
	c.ensureLoaded()
	if len(c.entries) == 0 {
		return nil
	}
	var out []Entry
	for _, e := range c.entries {
		if e.SessionID == sessionID && c.matchesActiveGateway(e) && !c.delivered(e) {
			out = append(out, e)
		}
	}
	return out
}

// delivered reports whether the server's copy of e's message is in its
// session's timeline, which settles e whatever state it is in.
func (c *Controller) delivered(e Entry) bool {
	return c.host != nil && e.ClientMessageID != "" && c.host.DeliveredClientMessage(e.SessionID, e.ClientMessageID)
}

// removeDelivered drops every entry whose message the server already holds.
func (c *Controller) removeDelivered() {
	kept := c.entries[:0]
	var settled []string
	for _, e := range c.entries {
		if c.matchesActiveGateway(e) && c.delivered(e) {
			settled = append(settled, e.SessionID)
			if c.inFlight != nil {
				delete(c.inFlight, e.ID)
			}
			continue
		}
		kept = append(kept, e)
	}
	if len(settled) == 0 {
		return
	}
	c.entries = kept
	c.save()
	for _, sid := range settled {
		c.host.BumpSessionContentSeq(sid)
	}
	c.host.InvalidateAllWindows()
	if len(c.entries) == 0 {
		c.cancelRetry()
	}
}

// RemoveEntry deletes an outbox entry by ID and updates listeners.
func (c *Controller) RemoveEntry(id string) bool {
	if c == nil || id == "" {
		return false
	}
	for i, e := range c.entries {
		if e.ID != id {
			continue
		}
		sessID := e.SessionID
		c.entries = append(c.entries[:i], c.entries[i+1:]...)
		if c.inFlight != nil {
			delete(c.inFlight, id)
		}
		c.save()
		c.host.BumpSessionContentSeq(sessID)
		c.host.InvalidateAllWindows()
		if len(c.entries) == 0 {
			c.cancelRetry()
		}
		return true
	}
	return false
}

// EditEntry restores an outbox entry's payload into the target block composer and removes it.
func (c *Controller) EditEntry(id, blockID string) bool {
	if c == nil || id == "" {
		return false
	}
	for _, e := range c.entries {
		if e.ID != id {
			continue
		}
		targetBlock := blockID
		if targetBlock == "" {
			targetBlock = e.BlockID
		}
		c.host.RestoreDraftToBlock(targetBlock, e.Prompt, e.Attachments, e.Media, e.Skills, e.Mentions)
		c.RemoveEntry(id)
		return true
	}
	return false
}

// RetryEntry resets a failed entry to queued and starts draining its server queue.
func (c *Controller) RetryEntry(id string) {
	if c == nil || id == "" {
		return
	}
	var sid string
	for i := range c.entries {
		if c.entries[i].ID == id {
			c.entries[i].State = StateQueued
			c.entries[i].LastError = ""
			sid = c.entries[i].ServerID
			break
		}
	}
	if sid == "" {
		return
	}
	c.save()
	c.host.InvalidateAllWindows()
	c.DrainForServer(sid)
}

func (c *Controller) markSkipTranslation(id string) {
	for i := range c.entries {
		if c.entries[i].ID == id {
			c.entries[i].SkipTranslation = true
			return
		}
	}
}

// DrainForAllConnected drains queued offline entries across every distinct target server.
func (c *Controller) DrainForAllConnected() {
	if c == nil {
		return
	}
	c.ensureLoaded()
	if len(c.entries) == 0 {
		return
	}
	seen := make(map[string]bool)
	for _, e := range c.entries {
		if !c.matchesActiveGateway(e) {
			continue
		}
		sid := normalizeServerID(e.ServerID)
		if seen[sid] {
			continue
		}
		seen[sid] = true
		c.DrainForServer(sid)
	}
}

// scheduleRetry arms a backoff retry for queued entries whose server still
// has a control backend. A reconnect event drains immediately; this timer
// covers a zombie socket that never produces one.
func (c *Controller) scheduleRetry() {
	if c == nil || c.host == nil {
		return
	}
	c.retryMu.Lock()
	defer c.retryMu.Unlock()
	if c.retryTimer != nil {
		return
	}
	if !c.hasQueuedOnlineEntry() {
		c.retryAttempt = 0
		return
	}
	c.retryAttempt++
	delay := c.retryDelay()
	gen := c.retryGeneration
	c.retryTimer = time.AfterFunc(delay, func() { c.fireRetry(gen) })
}

func (c *Controller) retryDelay() time.Duration {
	if c.TestRetryDelay > 0 {
		return c.TestRetryDelay
	}
	delay := outboxRetryBaseDelay
	for i := 1; i < c.retryAttempt && delay < outboxRetryMaxDelay; i++ {
		delay *= 2
	}
	if delay > outboxRetryMaxDelay {
		delay = outboxRetryMaxDelay
	}
	return delay
}

func (c *Controller) fireRetry(gen uint64) {
	c.runOnMain(func() {
		c.retryMu.Lock()
		if c.retryGeneration != gen || c.retryTimer == nil {
			c.retryMu.Unlock()
			return
		}
		c.retryTimer = nil
		c.retryMu.Unlock()
		c.DrainForAllConnected()
	})
}

func (c *Controller) cancelRetry() {
	c.retryMu.Lock()
	c.retryGeneration++
	if c.retryTimer != nil {
		c.retryTimer.Stop()
		c.retryTimer = nil
	}
	c.retryAttempt = 0
	c.retryMu.Unlock()
}

func (c *Controller) hasQueuedOnlineEntry() bool {
	for _, e := range c.entries {
		if e.State != StateQueued || !c.matchesActiveGateway(e) {
			continue
		}
		if c.TestSendHook != nil || !c.IsServerOffline(e.ServerID) {
			return true
		}
	}
	return false
}

// Pending reports whether a message still has to go out.
func (c *Controller) Pending() bool {
	if c == nil {
		return false
	}
	for _, e := range c.entries {
		if e.State != StateFailed {
			return true
		}
	}
	return false
}

func (c *Controller) runOnMain(fn func()) {
	if c.TestRunOnMain != nil {
		c.TestRunOnMain(fn)
		return
	}
	if c.host != nil && c.host.RuntimeReady() {
		mygo.RunOnMain(fn)
		return
	}
	fn()
}

// DrainForServer dispatches at most one queued entry per session in FIFO order.
func (c *Controller) DrainForServer(sid string) {
	if c == nil {
		return
	}
	c.ensureLoaded()
	if len(c.entries) == 0 {
		return
	}
	c.removeDelivered()
	if len(c.entries) == 0 {
		return
	}
	sid = normalizeServerID(sid)
	if c.TestSendHook == nil && c.IsServerOffline(sid) {
		return
	}
	if c.inFlight == nil {
		c.inFlight = make(map[string]bool)
	}
	busySessions := make(map[string]bool)
	for _, e := range c.entries {
		if !c.matchesActiveGateway(e) {
			continue
		}
		if e.State == StateSending || c.inFlight[e.ID] {
			busySessions[e.SessionID] = true
		}
	}
	var dispatched []Entry
	for i := range c.entries {
		entry := &c.entries[i]
		if !c.matchesActiveGateway(*entry) || normalizeServerID(entry.ServerID) != sid || entry.State != StateQueued || busySessions[entry.SessionID] {
			continue
		}
		entry.State = StateSending
		entry.Attempts++
		entry.LastError = ""
		c.inFlight[entry.ID] = true
		busySessions[entry.SessionID] = true
		dispatched = append(dispatched, *entry)
	}
	if len(dispatched) == 0 {
		return
	}
	c.save()
	c.host.InvalidateAllWindows()
	for _, snapshot := range dispatched {
		c.dispatchEntry(snapshot)
	}
}

func (c *Controller) dispatchEntry(entry Entry) {
	onResult := func(err error) {
		finish := func() {
			if c.inFlight != nil {
				delete(c.inFlight, entry.ID)
			}
			if err == nil {
				server := entry.ServerID
				for _, e := range c.entries {
					if e.ID == entry.ID {
						server = e.ServerID // the chat may have moved
					}
				}
				c.RemoveEntry(entry.ID)
				c.DrainForServer(server)
				return
			}
			for i := range c.entries {
				if c.entries[i].ID != entry.ID {
					continue
				}
				if !c.host.IsTranslationError(err) && IsRetryableNetErr(err) {
					c.entries[i].State = StateQueued
					c.entries[i].LastError = ""
				} else {
					c.entries[i].State = StateFailed
					c.entries[i].LastError = c.host.FormatError(err)
				}
				break
			}
			c.save()
			c.host.InvalidateAllWindows()
			c.scheduleRetry()
		}
		if c.host.RuntimeReady() {
			mygo.RunOnMain(finish)
		} else {
			finish()
		}
	}

	if hook := c.TestSendHook; hook != nil {
		onResult(hook(entry))
		return
	}
	c.host.DispatchEntry(entry, onResult)
}

func normalizeServerID(id string) string {
	s := strings.TrimSpace(id)
	if s == "" || strings.EqualFold(s, localServerID) {
		return localServerID
	}
	return s
}

func splitServerEntityID(entityID string) (string, string) {
	if strings.HasPrefix(entityID, "@") {
		if slash := strings.IndexByte(entityID, '/'); slash > 1 {
			return entityID[1:slash], entityID[slash+1:]
		}
	}
	return localServerID, entityID
}
