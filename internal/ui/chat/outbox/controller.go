package outbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"kong/internal/agentproto"
)

const (
	OutboxFileName = "mobile-outbox.json"
	StateQueued    = "queued"
	StateSending   = "sending"
	StateFailed    = "failed"
)

// Controller manages durable offline message queueing, editing, retries, and ordered draining.
type Controller struct {
	host         Host
	loaded       bool
	seq          uint64
	entries      []Entry
	inFlight     map[string]bool
	ForceEnabled bool
	TestSendHook func(entry Entry) error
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

func (c *Controller) ensureLoaded() {
	if c == nil || c.host == nil || c.loaded {
		return
	}
	c.loaded = true
	raw, err := os.ReadFile(c.outboxPath())
	if err != nil {
		return
	}
	var disk struct {
		Entries []Entry `json:"entries"`
	}
	if err := json.Unmarshal(raw, &disk); err != nil {
		return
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
		clean = append(clean, e)
	}
	c.entries = clean
}

func (c *Controller) save() {
	if c == nil || c.host == nil {
		return
	}
	path := c.outboxPath()
	if len(c.entries) == 0 {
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
		Entries: c.entries,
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
	return entry
}

func (c *Controller) matchesActiveGateway(e Entry) bool {
	if c == nil || c.host == nil {
		return true
	}
	return c.host.MatchesGatewayHostID(e.GatewayHostID)
}

// EntriesForSession returns queued or failed outbox items belonging to sessionID.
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
		if e.SessionID == sessionID && c.matchesActiveGateway(e) {
			out = append(out, e)
		}
	}
	return out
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

// DrainForServer dispatches at most one queued entry per session in FIFO order.
func (c *Controller) DrainForServer(sid string) {
	if c == nil {
		return
	}
	c.ensureLoaded()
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
		snapshot := *entry
		c.save()
		c.host.InvalidateAllWindows()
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
				c.RemoveEntry(entry.ID)
				c.DrainForServer(entry.ServerID)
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
