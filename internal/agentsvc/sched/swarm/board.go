//go:build !ios && !android

package swarm

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"kong/internal/agentproto"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	boardFileName   = "board.jsonl"
	planFileName    = "plan.json"
	membersFileName = "members.json"
)

// BoardStore manages thread-safe append-only board.jsonl logs, static plan.json files,
// member rosters (members.json), per-member rate limiting, cursor-paged <= 32 KiB deltas,
// and live narrator-free board state derivation under <stateDir>/swarms/<swarmID>/.
type BoardStore struct {
	stateDir string
	limiter  *RateLimiter
	nowFn    func() time.Time

	mu     sync.Mutex
	swarms map[string]*swarmData
}

type swarmData struct {
	mu           sync.Mutex
	swarmID      string
	dir          string
	loaded       bool
	headSeq      int64
	plan         *agentproto.SwarmPlan
	members      []MemberRecord
	messages     []agentproto.SwarmBoardMessage
	needsYouText string
	needsYouSeq  int64
}

// NewBoardStore constructs a BoardStore rooted at stateDir.
// If limiter is nil, a default RateLimiter (20 msgs / 10s) is created.
func NewBoardStore(stateDir string, limiter *RateLimiter, nowFn func() time.Time) *BoardStore {
	if nowFn == nil {
		nowFn = time.Now
	}
	if limiter == nil {
		limiter = NewRateLimiter(DefaultRateLimitMax, DefaultRateLimitWindow, nowFn)
	}
	return &BoardStore{
		stateDir: strings.TrimSpace(stateDir),
		limiter:  limiter,
		nowFn:    nowFn,
		swarms:   make(map[string]*swarmData),
	}
}

// Limiter returns the store's per-member RateLimiter.
func (bs *BoardStore) Limiter() *RateLimiter {
	return bs.limiter
}

// SwarmDir returns the on-disk directory path for swarmID.
func (bs *BoardStore) SwarmDir(swarmID string) (string, error) {
	id, err := validateSwarmID(swarmID)
	if err != nil {
		return "", err
	}
	if bs.stateDir == "" {
		return "", fmt.Errorf("%w: empty state dir", ErrInvalidArgument)
	}
	return filepath.Join(bs.stateDir, "swarms", id), nil
}

func validateSwarmID(raw string) (string, error) {
	id := strings.TrimSpace(raw)
	if id == "" || id == "." || id == ".." {
		return "", fmt.Errorf("%w: empty or invalid swarm_id", ErrInvalidArgument)
	}
	if strings.ContainsAny(id, "/\\\x00") || strings.Contains(id, "..") {
		return "", fmt.Errorf("%w: unsafe swarm_id %q", ErrInvalidArgument, id)
	}
	return id, nil
}

func (bs *BoardStore) getOrCreateSwarm(swarmID string, createIfMissing bool) (*swarmData, error) {
	id, err := validateSwarmID(swarmID)
	if err != nil {
		return nil, err
	}
	bs.mu.Lock()
	sd, ok := bs.swarms[id]
	if !ok {
		dir := ""
		if bs.stateDir != "" {
			dir = filepath.Join(bs.stateDir, "swarms", id)
		}
		if !createIfMissing && dir != "" {
			if _, statErr := os.Stat(dir); statErr != nil {
				bs.mu.Unlock()
				return nil, fmt.Errorf("%w: %s", ErrSwarmNotFound, id)
			}
		}
		sd = &swarmData{
			swarmID: id,
			dir:     dir,
		}
		bs.swarms[id] = sd
	}
	bs.mu.Unlock()

	sd.mu.Lock()
	if !sd.loaded {
		if err := sd.loadFromDiskLocked(); err != nil {
			sd.mu.Unlock()
			return nil, err
		}
		sd.loaded = true
	}
	sd.mu.Unlock()
	return sd, nil
}

func (sd *swarmData) loadFromDiskLocked() error {
	if sd.dir == "" {
		return nil
	}
	if data, err := os.ReadFile(filepath.Join(sd.dir, planFileName)); err == nil && len(data) > 0 {
		var p agentproto.SwarmPlan
		if err := json.Unmarshal(data, &p); err != nil {
			return fmt.Errorf("parse %s: %w", planFileName, err)
		}
		sd.plan = &p
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("read %s: %w", planFileName, err)
	}

	if data, err := os.ReadFile(filepath.Join(sd.dir, membersFileName)); err == nil && len(data) > 0 {
		var members []MemberRecord
		if err := json.Unmarshal(data, &members); err != nil {
			return fmt.Errorf("parse %s: %w", membersFileName, err)
		}
		sd.members = members
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("read %s: %w", membersFileName, err)
	}

	f, err := os.Open(filepath.Join(sd.dir, boardFileName))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("open %s: %w", boardFileName, err)
	}
	defer f.Close()

	scanner := bufio.NewScanner(f)
	// Allow lines up to 4 MiB so large archived posts never fail hydration.
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var msg agentproto.SwarmBoardMessage
		if err := json.Unmarshal([]byte(line), &msg); err != nil {
			return fmt.Errorf("parse %s line: %w", boardFileName, err)
		}
		if msg.Seq > sd.headSeq {
			sd.headSeq = msg.Seq
		}
		sd.messages = append(sd.messages, msg)
	}
	if err := scanner.Err(); err != nil {
		return fmt.Errorf("scan %s: %w", boardFileName, err)
	}
	return nil
}

func (sd *swarmData) ensureDirLocked() error {
	if sd.dir == "" {
		return nil
	}
	return os.MkdirAll(sd.dir, 0o755)
}

func writeJSONAtomic(path string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func appendJSONLine(path string, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	data = append(data, '\n')
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

// InitSwarm initializes a new Swarm directory with static plan.json and initial members.json.
func (bs *BoardStore) InitSwarm(swarmID string, plan agentproto.SwarmPlan, initialMembers []MemberRecord) error {
	sd, err := bs.getOrCreateSwarm(swarmID, true)
	if err != nil {
		return err
	}
	sd.mu.Lock()
	defer sd.mu.Unlock()

	if err := sd.ensureDirLocked(); err != nil {
		return err
	}
	planCopy := clonePlan(&plan)
	planCopy.Mode = NormalizeMode(planCopy.Mode)
	sd.plan = planCopy

	membersCopy := make([]MemberRecord, len(initialMembers))
	for i, m := range initialMembers {
		membersCopy[i] = m.Clone()
	}
	sd.members = membersCopy

	if sd.dir != "" {
		if err := writeJSONAtomic(filepath.Join(sd.dir, planFileName), sd.plan); err != nil {
			return err
		}
		if err := writeJSONAtomic(filepath.Join(sd.dir, membersFileName), sd.members); err != nil {
			return err
		}
	}
	return nil
}

// WritePlan atomically updates static plan.json for swarmID.
func (bs *BoardStore) WritePlan(swarmID string, plan agentproto.SwarmPlan) error {
	sd, err := bs.getOrCreateSwarm(swarmID, true)
	if err != nil {
		return err
	}
	sd.mu.Lock()
	defer sd.mu.Unlock()

	planCopy := clonePlan(&plan)
	planCopy.Mode = NormalizeMode(planCopy.Mode)
	sd.plan = planCopy
	if sd.dir != "" {
		return writeJSONAtomic(filepath.Join(sd.dir, planFileName), sd.plan)
	}
	return nil
}

// Plan returns a cloned copy of plan.json for swarmID.
func (bs *BoardStore) Plan(swarmID string) (*agentproto.SwarmPlan, error) {
	sd, err := bs.getOrCreateSwarm(swarmID, false)
	if err != nil {
		return nil, err
	}
	sd.mu.Lock()
	defer sd.mu.Unlock()
	return clonePlan(sd.plan), nil
}

// UpsertMember atomically adds or updates a member in members.json.
func (bs *BoardStore) UpsertMember(swarmID string, rec MemberRecord) error {
	sd, err := bs.getOrCreateSwarm(swarmID, true)
	if err != nil {
		return err
	}
	sd.mu.Lock()
	defer sd.mu.Unlock()

	nowMs := bs.nowFn().UnixMilli()
	cp := rec.Clone()
	cp.Name = strings.ToLower(strings.TrimSpace(cp.Name))
	cp.Channels = NormalizeChannels(cp.Channels)
	if cp.CreatedAtMs == 0 {
		cp.CreatedAtMs = nowMs
	}
	cp.UpdatedAtMs = nowMs

	replaced := false
	for i := range sd.members {
		if strings.EqualFold(sd.members[i].Name, cp.Name) {
			cp.CreatedAtMs = sd.members[i].CreatedAtMs
			sd.members[i] = cp
			replaced = true
			break
		}
	}
	if !replaced {
		sd.members = append(sd.members, cp)
	}
	if sd.dir != "" {
		return writeJSONAtomic(filepath.Join(sd.dir, membersFileName), sd.members)
	}
	return nil
}

// UpdateMember atomically mutates an existing member by roster name in members.json.
func (bs *BoardStore) UpdateMember(swarmID, name string, fn func(*MemberRecord) error) (MemberRecord, error) {
	sd, err := bs.getOrCreateSwarm(swarmID, false)
	if err != nil {
		return MemberRecord{}, err
	}
	sd.mu.Lock()
	defer sd.mu.Unlock()

	target := strings.ToLower(strings.TrimSpace(name))
	for i := range sd.members {
		if strings.EqualFold(sd.members[i].Name, target) {
			cp := sd.members[i].Clone()
			if err := fn(&cp); err != nil {
				return MemberRecord{}, err
			}
			cp.UpdatedAtMs = bs.nowFn().UnixMilli()
			cp.Channels = NormalizeChannels(cp.Channels)
			sd.members[i] = cp
			if sd.dir != "" {
				if err := writeJSONAtomic(filepath.Join(sd.dir, membersFileName), sd.members); err != nil {
					return MemberRecord{}, err
				}
			}
			return cp.Clone(), nil
		}
	}
	return MemberRecord{}, fmt.Errorf("%w: %s", ErrMemberNotFound, name)
}

// Members returns a cloned slice of all persisted members in swarmID.
func (bs *BoardStore) Members(swarmID string) ([]MemberRecord, error) {
	sd, err := bs.getOrCreateSwarm(swarmID, false)
	if err != nil {
		return nil, err
	}
	sd.mu.Lock()
	defer sd.mu.Unlock()

	out := make([]MemberRecord, len(sd.members))
	for i, m := range sd.members {
		out[i] = m.Clone()
	}
	return out, nil
}

// FindMember looks up a member by roster name in swarmID.
func (bs *BoardStore) FindMember(swarmID, name string) (MemberRecord, bool, error) {
	sd, err := bs.getOrCreateSwarm(swarmID, false)
	if err != nil {
		return MemberRecord{}, false, err
	}
	sd.mu.Lock()
	defer sd.mu.Unlock()

	target := strings.ToLower(strings.TrimSpace(name))
	for _, m := range sd.members {
		if strings.EqualFold(m.Name, target) {
			return m.Clone(), true, nil
		}
	}
	return MemberRecord{}, false, nil
}

// FindMemberBySession looks up a member by session ID in swarmID.
func (bs *BoardStore) FindMemberBySession(swarmID, sessionID string) (MemberRecord, bool, error) {
	sd, err := bs.getOrCreateSwarm(swarmID, false)
	if err != nil {
		return MemberRecord{}, false, err
	}
	sd.mu.Lock()
	defer sd.mu.Unlock()

	for _, m := range sd.members {
		if m.SessionID == sessionID {
			return m.Clone(), true, nil
		}
	}
	return MemberRecord{}, false, nil
}

// SetNeedsYouAlert records or clears a system-detected NeedsYou alert reason on the Swarm board.
func (bs *BoardStore) SetNeedsYouAlert(swarmID, reason string) error {
	sd, err := bs.getOrCreateSwarm(swarmID, false)
	if err != nil {
		return err
	}
	sd.mu.Lock()
	defer sd.mu.Unlock()
	sd.needsYouText = strings.TrimSpace(reason)
	if sd.needsYouText == "" {
		sd.needsYouSeq = 0
	} else {
		sd.needsYouSeq = sd.headSeq
	}
	return nil
}

// AppendMessage appends a message to board.jsonl with a strictly monotonic #seq.
// When enforceRateLimit is true and sender != "system", the per-member sliding-window
// rate limiter is enforced before sequence allocation or disk writes.
func (bs *BoardStore) AppendMessage(swarmID string, msg agentproto.SwarmBoardMessage, enforceRateLimit bool) (agentproto.SwarmBoardMessage, error) {
	sd, err := bs.getOrCreateSwarm(swarmID, true)
	if err != nil {
		return agentproto.SwarmBoardMessage{}, err
	}

	sender := strings.ToLower(strings.TrimSpace(msg.Sender))
	if sender == "" {
		return agentproto.SwarmBoardMessage{}, fmt.Errorf("%w: sender is required", ErrInvalidArgument)
	}
	if strings.TrimSpace(msg.Text) == "" {
		return agentproto.SwarmBoardMessage{}, fmt.Errorf("%w: message text is required", ErrInvalidArgument)
	}
	if enforceRateLimit && sender != "system" && bs.limiter != nil {
		if !bs.limiter.Allow(sd.swarmID, sender) {
			return agentproto.SwarmBoardMessage{}, fmt.Errorf("%w: member %s exceeded board post limit", ErrRateLimited, sender)
		}
	}

	sd.mu.Lock()
	defer sd.mu.Unlock()

	nextSeq := sd.headSeq + 1
	nowMs := msg.CreatedAtMs
	if nowMs <= 0 {
		nowMs = bs.nowFn().UnixMilli()
	}

	out := msg
	out.Seq = nextSeq
	out.SwarmID = sd.swarmID
	out.Sender = sender
	out.CreatedAtMs = nowMs
	if len(out.Mentions) == 0 {
		out.Mentions = ParseMentions(out.Text)
	} else {
		out.Mentions = slices.Clone(out.Mentions)
	}
	if !out.Done {
		out.Done = HasDoneMarker(out.Text)
	}
	if out.Kind == "" {
		if out.Done {
			out.Kind = MessageKindDone
		} else {
			out.Kind = MessageKindMessage
		}
	}
	if shots := ParseScreenshots(out.Seq, out.Sender, out.Text, out.CreatedAtMs); len(shots) > 0 {
		if out.ScreenshotPath == "" {
			out.ScreenshotPath = shots[0].Path
		}
		if out.ScreenshotTitle == "" {
			out.ScreenshotTitle = shots[0].Caption
		}
	}

	if sd.dir != "" {
		if err := appendJSONLine(filepath.Join(sd.dir, boardFileName), out); err != nil {
			return agentproto.SwarmBoardMessage{}, err
		}
	}

	sd.headSeq = nextSeq
	sd.messages = append(sd.messages, out)
	if sender != "system" && sd.needsYouText != "" {
		// New active board traffic clears stale idle deadlock alerts.
		sd.needsYouText = ""
		sd.needsYouSeq = 0
	}
	return cloneMessage(out), nil
}

// ListSwarmIDs returns sorted valid Swarm IDs known in memory or stored under <stateDir>/swarms/.
func (bs *BoardStore) ListSwarmIDs() []string {
	if bs == nil {
		return nil
	}
	seen := make(map[string]struct{})
	bs.mu.Lock()
	for id := range bs.swarms {
		if valid, err := validateSwarmID(id); err == nil {
			seen[valid] = struct{}{}
		}
	}
	stateDir := bs.stateDir
	bs.mu.Unlock()
	if stateDir != "" {
		if entries, err := os.ReadDir(filepath.Join(stateDir, "swarms")); err == nil {
			for _, ent := range entries {
				if !ent.IsDir() {
					continue
				}
				if valid, vErr := validateSwarmID(ent.Name()); vErr == nil {
					seen[valid] = struct{}{}
				}
			}
		}
	}
	if len(seen) == 0 {
		return nil
	}
	out := make([]string, 0, len(seen))
	for id := range seen {
		out = append(out, id)
	}
	slices.Sort(out)
	return out
}
