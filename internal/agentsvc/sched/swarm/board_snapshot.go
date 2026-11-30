//go:build !ios && !android

package swarm

import (
	"encoding/json"
	"kong/internal/agentproto"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"
)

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
func (bs *BoardStore) ReadMessagesSince(swarmID string, since int64, limit int) (msgs []agentproto.SwarmBoardMessage, headSeq int64, hasMore bool, err error) {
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
func (bs *BoardStore) ReadRecentMessages(swarmID string, limit int) (msgs []agentproto.SwarmBoardMessage, headSeq int64, hasMore bool, err error) {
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
	msgs = make([]agentproto.SwarmBoardMessage, 0, len(sd.messages)-start)
	for _, m := range sd.messages[start:] {
		msgs = append(msgs, cloneMessage(m))
	}
	return msgs, headSeq, hasMore, nil
}

// ReadMessagesBySeqs returns the exact messages matching seqs in ascending sequence order.
func (bs *BoardStore) ReadMessagesBySeqs(swarmID string, seqs []int64) ([]agentproto.SwarmBoardMessage, int64, error) {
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

	var out []agentproto.SwarmBoardMessage
	for _, m := range sd.messages {
		if want[m.Seq] {
			out = append(out, cloneMessage(m))
		}
	}
	return out, sd.headSeq, nil
}

// UnreadMentionsFor returns unread messages with seq > afterSeq from other senders targeting member,
// along with the maximum sequence number among them.
func (bs *BoardStore) UnreadMentionsFor(swarmID string, member MemberRecord, afterSeq int64) ([]agentproto.SwarmBoardMessage, int64, error) {
	sd, err := bs.getOrCreateSwarm(swarmID, false)
	if err != nil {
		return nil, 0, err
	}
	sd.mu.Lock()
	defer sd.mu.Unlock()

	return unreadMentionsLocked(sd, member, afterSeq), sd.headSeq, nil
}

func unreadMentionsLocked(sd *swarmData, member MemberRecord, afterSeq int64) []agentproto.SwarmBoardMessage {
	var matched []agentproto.SwarmBoardMessage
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
				if !msg.Done || rec.Role == agentproto.SessionRoleCoordinator {
					lastAssignedSeq[name] = msg.Seq
				}
				if sender == agentproto.SessionRoleCoordinator {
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
	snap.Members = make([]agentproto.SwarmMemberStatus, 0, len(sd.members))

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
		case rt.Found && (rt.Status == "running" || rt.ActiveWork || rt.PendingCount > 0):
			derived = StatusWorking
		case rec.Role == agentproto.SessionRoleCoordinator:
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

		snap.Members = append(snap.Members, agentproto.SwarmMemberStatus{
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
) (agentproto.SwarmBoardDelta, error) {
	sd, err := bs.getOrCreateSwarm(swarmID, false)
	if err != nil {
		return agentproto.SwarmBoardDelta{}, err
	}
	limit := maxBytes
	if limit <= 0 || limit > MaxBoardDeltaBytes {
		limit = MaxBoardDeltaBytes
	}

	sd.mu.Lock()
	defer sd.mu.Unlock()

	snap := deriveSnapshotLocked(sd, runtimeLookup)
	delta := agentproto.SwarmBoardDelta{
		SwarmID:              sd.swarmID,
		AfterSeq:             afterSeq,
		LastSeq:              afterSeq,
		Plan:                 snap.Plan,
		Members:              snap.Members,
		NeedsYouReason:       snap.NeedsYouReason,
		WaitingOnCoordinator: snap.WaitingOnCoordinator,
	}

	// Collect all messages strictly newer than afterSeq.
	var pending []agentproto.SwarmBoardMessage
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

func fitSingleMessageToDelta(base agentproto.SwarmBoardDelta, msg agentproto.SwarmBoardMessage, hasMore bool, limit int) agentproto.SwarmBoardDelta {
	// Progressively shed optional metadata if base envelope alone exceeds limit (e.g. very small custom maxBytes).
	tryFit := func(env agentproto.SwarmBoardDelta) (agentproto.SwarmBoardDelta, bool) {
		cand := env
		cand.LastSeq = msg.Seq
		cand.HasMore = hasMore
		emptyMsg := msg
		emptyMsg.Text = ""
		cand.Messages = []agentproto.SwarmBoardMessage{emptyMsg}
		emptySize, ok := marshaledSize(cand)
		if !ok || emptySize > limit {
			return agentproto.SwarmBoardDelta{}, false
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
	minMsg := agentproto.SwarmBoardMessage{
		Seq:    msg.Seq,
		Sender: msg.Sender,
	}
	base.Messages = []agentproto.SwarmBoardMessage{minMsg}
	base.LastSeq = msg.Seq
	base.HasMore = hasMore
	return base
}

func trimDeltaMetadataToBudget(delta *agentproto.SwarmBoardDelta, limit int) {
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

func truncateNeedsYouReasonToBudget(delta *agentproto.SwarmBoardDelta, limit int) {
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

func clonePlan(p *agentproto.SwarmPlan) *agentproto.SwarmPlan {
	if p == nil {
		return nil
	}
	cp := *p
	cp.Tasks = slices.Clone(p.Tasks)
	cp.Threads = slices.Clone(p.Threads)
	return &cp
}

func cloneMessage(m agentproto.SwarmBoardMessage) agentproto.SwarmBoardMessage {
	m.Mentions = slices.Clone(m.Mentions)
	return m
}
