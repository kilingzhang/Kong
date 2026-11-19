//go:build !ios && !android

package swarm

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"kong/internal/agentsvc"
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
	plan         *agentsvc.SwarmPlan
	members      []MemberRecord
	messages     []agentsvc.SwarmBoardMessage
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
		var p agentsvc.SwarmPlan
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
		var msg agentsvc.SwarmBoardMessage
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
func (bs *BoardStore) InitSwarm(swarmID string, plan agentsvc.SwarmPlan, initialMembers []MemberRecord) error {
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
func (bs *BoardStore) WritePlan(swarmID string, plan agentsvc.SwarmPlan) error {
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
func (bs *BoardStore) Plan(swarmID string) (*agentsvc.SwarmPlan, error) {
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
func (bs *BoardStore) AppendMessage(swarmID string, msg agentsvc.SwarmBoardMessage, enforceRateLimit bool) (agentsvc.SwarmBoardMessage, error) {
	sd, err := bs.getOrCreateSwarm(swarmID, true)
	if err != nil {
		return agentsvc.SwarmBoardMessage{}, err
	}

	sender := strings.ToLower(strings.TrimSpace(msg.Sender))
	if sender == "" {
		return agentsvc.SwarmBoardMessage{}, fmt.Errorf("%w: sender is required", ErrInvalidArgument)
	}
	if strings.TrimSpace(msg.Text) == "" {
		return agentsvc.SwarmBoardMessage{}, fmt.Errorf("%w: message text is required", ErrInvalidArgument)
	}
	if enforceRateLimit && sender != "system" && bs.limiter != nil {
		if !bs.limiter.Allow(sd.swarmID, sender) {
			return agentsvc.SwarmBoardMessage{}, fmt.Errorf("%w: member %s exceeded board post limit", ErrRateLimited, sender)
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
			return agentsvc.SwarmBoardMessage{}, err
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

// HeadSeq returns the latest committed sequence number for swarmID.
func (bs *BoardStore) HeadSeq(swarmID string) (int64, error) {
	sd, err := bs.getOrCreateSwarm(swarmID, false)
	if err != nil {
		return 0, err
	}
	sd.mu.Lock()
	defer sd.mu.Unlock()
	return sd.headSeq, nil
}

// ReadMessagesSince returns up to limit messages with seq > since in oldest-first order.
func (bs *BoardStore) ReadMessagesSince(swarmID string, since int64, limit int) (msgs []agentsvc.SwarmBoardMessage, headSeq int64, hasMore bool, err error) {
	sd, err := bs.getOrCreateSwarm(swarmID, false)
	if err != nil {
		return nil, 0, false, err
	}
	if limit <= 0 {
		limit = DefaultReadLimit
	}
	if limit > MaxReadLimit {
		limit = MaxReadLimit
	}

	sd.mu.Lock()
	defer sd.mu.Unlock()

	headSeq = sd.headSeq
	for _, m := range sd.messages {
		if m.Seq <= since {
			continue
		}
		if len(msgs) >= limit {
			hasMore = true
			break
		}
		msgs = append(msgs, cloneMessage(m))
	}
	return msgs, headSeq, hasMore, nil
}

// ReadRecentMessages returns the most recent limit messages in oldest-first order.
func (bs *BoardStore) ReadRecentMessages(swarmID string, limit int) (msgs []agentsvc.SwarmBoardMessage, headSeq int64, hasMore bool, err error) {
	sd, err := bs.getOrCreateSwarm(swarmID, false)
	if err != nil {
		return nil, 0, false, err
	}
	if limit <= 0 {
		limit = DefaultReadLimit
	}
	if limit > MaxReadLimit {
		limit = MaxReadLimit
	}

	sd.mu.Lock()
	defer sd.mu.Unlock()

	headSeq = sd.headSeq
	start := 0
	if len(sd.messages) > limit {
		start = len(sd.messages) - limit
		hasMore = true
	}
	msgs = make([]agentsvc.SwarmBoardMessage, 0, len(sd.messages)-start)
	for _, m := range sd.messages[start:] {
		msgs = append(msgs, cloneMessage(m))
	}
	return msgs, headSeq, hasMore, nil
}

// ReadMessagesBySeqs returns the exact messages matching seqs in ascending sequence order.
func (bs *BoardStore) ReadMessagesBySeqs(swarmID string, seqs []int64) ([]agentsvc.SwarmBoardMessage, int64, error) {
	sd, err := bs.getOrCreateSwarm(swarmID, false)
	if err != nil {
		return nil, 0, err
	}
	want := make(map[int64]bool, len(seqs))
	for _, s := range seqs {
		if s > 0 {
			want[s] = true
		}
	}

	sd.mu.Lock()
	defer sd.mu.Unlock()

	var out []agentsvc.SwarmBoardMessage
	for _, m := range sd.messages {
		if want[m.Seq] {
			out = append(out, cloneMessage(m))
		}
	}
	return out, sd.headSeq, nil
}

// UnreadMentionsFor returns unread messages with seq > afterSeq from other senders targeting member,
// along with the maximum sequence number among them.
func (bs *BoardStore) UnreadMentionsFor(swarmID string, member MemberRecord, afterSeq int64) ([]agentsvc.SwarmBoardMessage, int64, error) {
	sd, err := bs.getOrCreateSwarm(swarmID, false)
	if err != nil {
		return nil, 0, err
	}
	sd.mu.Lock()
	defer sd.mu.Unlock()

	return unreadMentionsLocked(sd, member, afterSeq), sd.headSeq, nil
}

func unreadMentionsLocked(sd *swarmData, member MemberRecord, afterSeq int64) []agentsvc.SwarmBoardMessage {
	var matched []agentsvc.SwarmBoardMessage
	for _, m := range sd.messages {
		if m.Seq <= afterSeq {
			continue
		}
		if strings.EqualFold(m.Sender, member.Name) {
			continue
		}
		if MatchesMention(m.Mentions, member.Name, member.Channels, sd.plan) {
			matched = append(matched, cloneMessage(m))
		}
	}
	return matched
}

// DeriveSnapshot derives the live narrator-free board snapshot directly from plan.json, members.json,
// board.jsonl, and optional live session runtime state.
func (bs *BoardStore) DeriveSnapshot(swarmID string, runtimeLookup func(MemberRecord) MemberRuntimeState) (BoardSnapshot, error) {
	sd, err := bs.getOrCreateSwarm(swarmID, false)
	if err != nil {
		return BoardSnapshot{}, err
	}
	sd.mu.Lock()
	defer sd.mu.Unlock()
	return deriveSnapshotLocked(sd, runtimeLookup), nil
}

func deriveSnapshotLocked(sd *swarmData, runtimeLookup func(MemberRecord) MemberRuntimeState) BoardSnapshot {
	snap := BoardSnapshot{
		SwarmID: sd.swarmID,
		HeadSeq: sd.headSeq,
		Plan:    clonePlan(sd.plan),
	}

	lastPostSeq := make(map[string]int64, len(sd.members))
	lastPostDone := make(map[string]bool, len(sd.members))
	lastPostMentionsCoord := make(map[string]bool, len(sd.members))
	lastAssignedSeq := make(map[string]int64, len(sd.members))
	lastCoordReplyTo := make(map[string]int64, len(sd.members))
	memberChannels := make(map[string][]string, len(sd.members))

	for _, rec := range sd.members {
		name := strings.ToLower(rec.Name)
		memberChannels[name] = rec.Channels
	}

	var latestAlertSeq int64
	var latestAlertText string

	for _, msg := range sd.messages {
		sender := strings.ToLower(strings.TrimSpace(msg.Sender))
		if msg.Kind == MessageKindAlert && sender == "system" {
			latestAlertSeq = msg.Seq
			latestAlertText = strings.TrimSpace(msg.Text)
		}

		shots := ParseScreenshots(msg.Seq, msg.Sender, msg.Text, msg.CreatedAtMs)
		if len(shots) > 0 {
			snap.Screenshots = append(snap.Screenshots, shots...)
		} else if strings.TrimSpace(msg.ScreenshotPath) != "" {
			snap.Screenshots = append(snap.Screenshots, ScreenshotEntry{
				Seq:         msg.Seq,
				Sender:      msg.Sender,
				Path:        strings.TrimSpace(msg.ScreenshotPath),
				Caption:     strings.TrimSpace(msg.ScreenshotTitle),
				CreatedAtMs: msg.CreatedAtMs,
			})
		}

		if sender != "" && sender != "system" {
			lastPostSeq[sender] = msg.Seq
			lastPostDone[sender] = msg.Done
			lastPostMentionsCoord[sender] = !msg.Done && MentionsCoordinator(msg.Mentions)
		}

		for _, rec := range sd.members {
			name := strings.ToLower(rec.Name)
			if sender == name {
				continue
			}
			if MatchesMention(msg.Mentions, name, memberChannels[name], sd.plan) {
				// Peer [done] broadcasts (e.g. "@all [done]") notify completion and must not reopen
				// already-finished workers back to idle/pending work.
				if !msg.Done || rec.Role == agentsvc.SessionRoleCoordinator {
					lastAssignedSeq[name] = msg.Seq
				}
				if sender == agentsvc.SessionRoleCoordinator {
					lastCoordReplyTo[name] = msg.Seq
				}
			}
		}
	}

	// Alert from board.jsonl applies only if no non-system activity happened after it.
	alertReason := sd.needsYouText
	if alertReason == "" && latestAlertSeq > 0 && latestAlertSeq == sd.headSeq {
		alertReason = latestAlertText
	}

	waitingSet := make(map[string]bool)
	snap.Members = make([]agentsvc.SwarmMemberStatus, 0, len(sd.members))

	for _, rec := range sd.members {
		name := strings.ToLower(rec.Name)
		var rt MemberRuntimeState
		if runtimeLookup != nil {
			rt = runtimeLookup(rec)
		}

		profile := rec.Profile.Clone()
		if rt.Profile != nil {
			profile = rt.Profile.Clone()
		}

		derived := StatusIdle
		switch {
		case rec.Killed || (rt.Found && rt.Status == "archived"):
			derived = StatusKilled
		case rt.Found && (rt.Status == "running" || rt.PendingCount > 0):
			derived = StatusWorking
		case rec.Role == agentsvc.SessionRoleCoordinator:
			switch {
			case rt.Found && rt.Status == "error":
				derived = StatusNeedsYou
				if snap.NeedsYouReason == "" {
					if strings.TrimSpace(rt.LastError) != "" {
						snap.NeedsYouReason = "Coordinator error: " + strings.TrimSpace(rt.LastError)
					} else {
						snap.NeedsYouReason = "Coordinator encountered an error"
					}
				}
			case rt.Found && rt.PendingApprovalCount > 0:
				derived = StatusNeedsYou
				if snap.NeedsYouReason == "" {
					snap.NeedsYouReason = "Coordinator is waiting for user input"
				}
			case alertReason != "":
				derived = StatusNeedsYou
				if snap.NeedsYouReason == "" {
					snap.NeedsYouReason = alertReason
				}
			case lastPostDone[name] && lastAssignedSeq[name] <= lastPostSeq[name]:
				derived = StatusDone
			default:
				derived = StatusIdle
			}
		default:
			switch {
			case lastPostDone[name] && lastAssignedSeq[name] <= lastPostSeq[name]:
				derived = StatusDone
			case rt.Found && (rt.Status == "error" || rt.PendingApprovalCount > 0):
				derived = StatusWaitingOnCoordinator
				waitingSet[rec.Name] = true
			case lastPostMentionsCoord[name] && lastCoordReplyTo[name] < lastPostSeq[name]:
				derived = StatusWaitingOnCoordinator
				waitingSet[rec.Name] = true
			default:
				derived = StatusIdle
			}
		}

		snap.Members = append(snap.Members, agentsvc.SwarmMemberStatus{
			Name:            rec.Name,
			SessionID:       rec.SessionID,
			Role:            rec.Role,
			Archetype:       rec.Archetype,
			DerivedStatus:   derived,
			Profile:         profile,
			WorktreeLeaseID: rec.WorktreeLeaseID,
			SpawnedBy:       rec.SpawnedBy,
			LastSeq:         lastPostSeq[name],
			OrcPromoted:     rec.OrcPromoted || (rec.Archetype == ArchetypeScopedEdit && rt.OrcEnabled),
		})
	}

	if snap.NeedsYouReason == "" && alertReason != "" {
		snap.NeedsYouReason = alertReason
	}
	if len(waitingSet) > 0 {
		snap.WaitingOnCoordinator = make([]string, 0, len(waitingSet))
		for name := range waitingSet {
			snap.WaitingOnCoordinator = append(snap.WaitingOnCoordinator, name)
		}
		sort.Strings(snap.WaitingOnCoordinator)
	}
	return snap
}

// ReadBoardDelta constructs a cursor-paged SwarmBoardDelta strictly bounded to <= min(maxBytes, MaxBoardDeltaBytes)
// (at most 32 KiB) so kongd MaxMessageBytes and MaxEventBacklog limits are never exceeded.
func (bs *BoardStore) ReadBoardDelta(
	swarmID string,
	afterSeq int64,
	maxBytes int,
	runtimeLookup func(MemberRecord) MemberRuntimeState,
) (agentsvc.SwarmBoardDelta, error) {
	sd, err := bs.getOrCreateSwarm(swarmID, false)
	if err != nil {
		return agentsvc.SwarmBoardDelta{}, err
	}
	limit := maxBytes
	if limit <= 0 || limit > MaxBoardDeltaBytes {
		limit = MaxBoardDeltaBytes
	}

	sd.mu.Lock()
	defer sd.mu.Unlock()

	snap := deriveSnapshotLocked(sd, runtimeLookup)
	delta := agentsvc.SwarmBoardDelta{
		SwarmID:              sd.swarmID,
		AfterSeq:             afterSeq,
		LastSeq:              afterSeq,
		Plan:                 snap.Plan,
		Members:              snap.Members,
		NeedsYouReason:       snap.NeedsYouReason,
		WaitingOnCoordinator: snap.WaitingOnCoordinator,
	}

	// Collect all messages strictly newer than afterSeq.
	var pending []agentsvc.SwarmBoardMessage
	for _, m := range sd.messages {
		if m.Seq > afterSeq {
			pending = append(pending, cloneMessage(m))
		}
	}

	if len(pending) == 0 {
		// Ensure even a metadata-only frame respects the byte budget.
		trimDeltaMetadataToBudget(&delta, limit)
		return delta, nil
	}

	// On incremental pages (afterSeq > 0), omit static Plan if including it leaves little room for messages.
	if afterSeq > 0 {
		if sz, ok := marshaledSize(delta); !ok || sz > limit/2 {
			delta.Plan = nil
		}
	}

	for i, msg := range pending {
		remainingAfter := len(pending) - 1 - i
		candidate := delta
		candidate.Messages = append(slices.Clone(delta.Messages), msg)
		candidate.LastSeq = msg.Seq
		candidate.HasMore = remainingAfter > 0

		if sz, ok := marshaledSize(candidate); ok && sz <= limit {
			delta = candidate
			continue
		}

		// If at least one message is already packed, end this page cleanly so the cursor advances.
		if len(delta.Messages) > 0 {
			delta.HasMore = true
			break
		}

		// First message alone overflowed limit: reclaim metadata space first, then truncate this wire message
		// (board.jsonl on disk stays untouched) so cursor progress is always guaranteed within <= limit.
		if delta.Plan != nil {
			delta.Plan = nil
			candidate.Plan = nil
			if sz, ok := marshaledSize(candidate); ok && sz <= limit {
				delta = candidate
				continue
			}
		}

		fitted := fitSingleMessageToDelta(delta, msg, remainingAfter > 0, limit)
		delta = fitted
		break
	}

	return delta, nil
}

func fitSingleMessageToDelta(base agentsvc.SwarmBoardDelta, msg agentsvc.SwarmBoardMessage, hasMore bool, limit int) agentsvc.SwarmBoardDelta {
	// Progressively shed optional metadata if base envelope alone exceeds limit (e.g. very small custom maxBytes).
	tryFit := func(env agentsvc.SwarmBoardDelta) (agentsvc.SwarmBoardDelta, bool) {
		cand := env
		cand.LastSeq = msg.Seq
		cand.HasMore = hasMore
		emptyMsg := msg
		emptyMsg.Text = ""
		cand.Messages = []agentsvc.SwarmBoardMessage{emptyMsg}
		emptySize, ok := marshaledSize(cand)
		if !ok || emptySize > limit {
			return agentsvc.SwarmBoardDelta{}, false
		}
		// Binary search the maximum UTF-8 prefix of msg.Text that fits inside limit.
		const suffix = "...[truncated]"
		lo, hi := 0, len(msg.Text)
		best := emptyMsg
		for lo <= hi {
			mid := lo + (hi-lo)/2
			m := msg
			if mid < len(msg.Text) {
				if mid > len(suffix) {
					m.Text = truncateUTF8(msg.Text, mid-len(suffix)) + suffix
				} else {
					m.Text = truncateUTF8(msg.Text, mid)
				}
			}
			cand.Messages[0] = m
			if sz, ok := marshaledSize(cand); ok && sz <= limit {
				best = m
				lo = mid + 1
			} else {
				hi = mid - 1
			}
		}
		cand.Messages[0] = best
		return cand, true
	}

	if res, ok := tryFit(base); ok {
		return res
	}
	base.Plan = nil
	if res, ok := tryFit(base); ok {
		return res
	}
	base.Members = nil
	base.WaitingOnCoordinator = nil
	if res, ok := tryFit(base); ok {
		return res
	}
	base.NeedsYouReason = ""
	if res, ok := tryFit(base); ok {
		return res
	}
	// Extreme minimal fallback if caller requested an impracticably tiny budget.
	minMsg := agentsvc.SwarmBoardMessage{
		Seq:    msg.Seq,
		Sender: msg.Sender,
	}
	base.Messages = []agentsvc.SwarmBoardMessage{minMsg}
	base.LastSeq = msg.Seq
	base.HasMore = hasMore
	return base
}

func trimDeltaMetadataToBudget(delta *agentsvc.SwarmBoardDelta, limit int) {
	if sz, ok := marshaledSize(*delta); ok && sz <= limit {
		return
	}
	delta.Plan = nil
	if sz, ok := marshaledSize(*delta); ok && sz <= limit {
		return
	}
	delta.Members = nil
	if sz, ok := marshaledSize(*delta); ok && sz <= limit {
		return
	}
	delta.WaitingOnCoordinator = nil
	if sz, ok := marshaledSize(*delta); ok && sz <= limit {
		return
	}
	if delta.NeedsYouReason != "" {
		truncateNeedsYouReasonToBudget(delta, limit)
	}
}

func truncateNeedsYouReasonToBudget(delta *agentsvc.SwarmBoardDelta, limit int) {
	full := delta.NeedsYouReason
	delta.NeedsYouReason = ""
	if sz, ok := marshaledSize(*delta); !ok || sz > limit {
		return
	}
	const suffix = "...[truncated]"
	lo, hi := 0, len(full)
	best := ""
	for lo <= hi {
		mid := lo + (hi-lo)/2
		cand := full
		if mid < len(full) {
			if mid > len(suffix) {
				cand = truncateUTF8(full, mid-len(suffix)) + suffix
			} else {
				cand = truncateUTF8(full, mid)
			}
		}
		delta.NeedsYouReason = cand
		if sz, ok := marshaledSize(*delta); ok && sz <= limit {
			best = cand
			lo = mid + 1
		} else {
			hi = mid - 1
		}
	}
	delta.NeedsYouReason = best
}

func marshaledSize(v any) (int, bool) {
	b, err := json.Marshal(v)
	if err != nil {
		return 0, false
	}
	return len(b), true
}

func truncateUTF8(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	idx := maxBytes
	for idx > 0 && !utf8.RuneStart(s[idx]) {
		idx--
	}
	return s[:idx]
}

func clonePlan(p *agentsvc.SwarmPlan) *agentsvc.SwarmPlan {
	if p == nil {
		return nil
	}
	cp := *p
	cp.Tasks = slices.Clone(p.Tasks)
	cp.Threads = slices.Clone(p.Threads)
	return &cp
}

func cloneMessage(m agentsvc.SwarmBoardMessage) agentsvc.SwarmBoardMessage {
	m.Mentions = slices.Clone(m.Mentions)
	return m
}
