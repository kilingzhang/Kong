//go:build !ios && !android

package agentsvc

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"
	"hash/fnv"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// lookupLiveItemPhaseAndKind returns the known Phase and Kind for an active item so agent_delta preserves commentary/final_answer identity.
func (s *Service) lookupLiveItemPhaseAndKind(sessionID, turnID, itemID string) (phase, kind string) {
	if sessionID == "" || itemID == "" {
		return "", ""
	}
	s.streams.streamMu.Lock()
	defer s.streams.streamMu.Unlock()
	st := s.streams.streamBySession[sessionID]
	if st == nil {
		return "", ""
	}
	if li := st.liveItems[streamItemMapKey(turnID, itemID)]; li != nil {
		return li.item.Phase, li.item.Kind
	}
	return "", ""
}

func (s *Service) overlayLiveStreamOnHydrate(sessionID, activeTurnID string, turns []HydrateTurn) ([]HydrateTurn, string) {
	out, active, _ := s.overlayLiveStreamOnHydrateWithSeq(sessionID, activeTurnID, turns, 0, activeTurnID)
	return out, active
}

// overlayLiveStreamOnHydrateWithSeq overlays active live-stream items onto turns
// and returns the highest SessionEvent seq guaranteed to be reflected in the
// returned turns. When persisted history was loaded starting at (preLoadSeq,
// preActiveTurnID) and a turn boundary occurred concurrently (for example a turn
// completed and cleared liveItems during disk load), it bounds the returned seq
// to preLoadSeq so clients never skip concurrent completion events.
func (s *Service) overlayLiveStreamOnHydrateWithSeq(sessionID, activeTurnID string, turns []HydrateTurn, preLoadSeq uint64, preActiveTurnID string) ([]HydrateTurn, string, uint64) {
	if sessionID == "" {
		return turns, activeTurnID, preLoadSeq
	}
	s.streams.streamMu.Lock()
	st := s.streams.streamBySession[sessionID]
	if st == nil {
		s.streams.streamMu.Unlock()
		return turns, activeTurnID, preLoadSeq
	}
	snapSeq := st.lastSeq
	streamActive := st.activeTurnID
	effActive := activeTurnID
	if effActive == "" && streamActive != "" {
		effActive = streamActive
	}
	plans := make(map[string]TurnItem, len(st.turnPlans))
	for tid, p := range st.turnPlans {
		plans[tid] = cloneTurnItem(p)
	}
	var liveForActive []TurnItem
	liveTurnStartMs := st.activeTurnStartMs
	if effActive != "" {
		prefix := effActive + "\x00"
		for _, k := range st.liveOrder {
			if !strings.HasPrefix(k, prefix) {
				continue
			}
			if li := st.liveItems[k]; li != nil && li.item.ID != "" {
				if li.item.Kind == "user" && li.item.StartedAtMs > 0 && (liveTurnStartMs <= 0 || li.item.StartedAtMs < liveTurnStartMs) {
					liveTurnStartMs = li.item.StartedAtMs
				}
				liveForActive = append(liveForActive, cloneTurnItem(li.item))
			}
		}
	}
	s.streams.streamMu.Unlock()
	resultSeq := snapSeq
	if snapSeq > preLoadSeq {
		sameActiveTurn := effActive != "" && len(liveForActive) > 0 && streamActive == effActive && (preActiveTurnID == effActive || preLoadSeq == 0)
		if !sameActiveTurn {
			resultSeq = preLoadSeq
		}
	}
	if liveTurnStartMs <= 0 {
		if cycleStart := s.currentTurnCycleStartedAt(sessionID); cycleStart > 0 {
			liveTurnStartMs = cycleStart
		}
	}

	for i := range turns {
		tid := turns[i].TurnID
		if p, ok := plans[tid]; ok && p.ID != "" {
			found := false
			for j := range turns[i].Items {
				if turns[i].Items[j].ID == p.ID {
					turns[i].Items[j] = p
					found = true
					break
				}
			}
			if !found {
				turns[i].Items = insertChecklistPlanItem(turns[i].Items, p)
			}
		}
	}

	if effActive == "" || len(liveForActive) == 0 {
		return turns, effActive, resultSeq
	}

	turnIdx := -1
	for i := range turns {
		if turns[i].TurnID == effActive {
			turnIdx = i
			break
		}
	}
	if turnIdx < 0 {
		turns = append(turns, HydrateTurn{
			TurnID:      effActive,
			Status:      string(protocol.TurnStatusInProgress),
			StartedAtMs: liveTurnStartMs,
		})
		turnIdx = len(turns) - 1
	} else if turns[turnIdx].StartedAtMs <= 0 && liveTurnStartMs > 0 {
		turns[turnIdx].StartedAtMs = liveTurnStartMs
	}

	ht := &turns[turnIdx]
	idxByID := make(map[string]int, len(ht.Items))
	for i := range ht.Items {
		if ht.Items[i].ID != "" {
			idxByID[ht.Items[i].ID] = i
		}
	}
	matchedSteerIdx := make(map[int]bool)
	for _, live := range liveForActive {
		idx, exists := idxByID[live.ID]
		if !exists && live.Kind == "user" && strings.HasPrefix(live.ID, "steer-") {
			for i := range ht.Items {
				if matchedSteerIdx[i] || ht.Items[i].Kind != "user" || ht.Items[i].Phase != "steer" {
					continue
				}
				if strings.TrimSpace(ht.Items[i].Text) == strings.TrimSpace(live.Text) && len(ht.Items[i].Media) == len(live.Media) {
					idx = i
					exists = true
					matchedSteerIdx[i] = true
					break
				}
			}
		}
		if exists {
			cur := &ht.Items[idx]
			if len(live.Text) > len(cur.Text) {
				cur.Text = live.Text
			}
			if len(live.ThoughtSummary) > len(cur.ThoughtSummary) {
				cur.ThoughtSummary = live.ThoughtSummary
			}
			if len(live.ThoughtText) > len(cur.ThoughtText) {
				cur.ThoughtText = live.ThoughtText
			}
			if len(live.Output) > len(cur.Output) {
				cur.Output = live.Output
			}
			if len(cur.Changes) == 0 && len(live.Changes) > 0 {
				cur.Changes = append([]FileChangeMeta(nil), live.Changes...)
			}
			if len(cur.Mentions) == 0 && len(live.Mentions) > 0 {
				cur.Mentions = append([]MentionInput(nil), live.Mentions...)
			}
			if cur.Phase == "" && live.Phase != "" {
				cur.Phase = live.Phase
			}
			if cur.Source == "" && live.Source != "" {
				cur.Source = live.Source
			}
			if cur.Kind == "subagent" {
				if len(live.Subagents) > 0 {
					cloned := make([]SubagentStateMeta, len(live.Subagents))
					for i, sub := range live.Subagents {
						sub.Workflow = sub.Workflow.Clone()
						cloned[i] = sub
					}
					cur.Subagents = cloned
				}
				if live.Status != "" {
					cur.Status = live.Status
				}
				if live.CompletedAtMs > 0 {
					cur.CompletedAtMs = live.CompletedAtMs
				}
				if live.DurationMs > 0 {
					cur.DurationMs = live.DurationMs
				}
			}
			if ht.Status == string(protocol.TurnStatusInProgress) && live.Status == "running" {
				cur.Status = "running"
			}
		} else if live.Kind == "user" && live.Phase != "steer" {
			if existingIdx := findMatchingTurnUserItemWithInput(ht.Items, live); existingIdx >= 0 {
				idxByID[live.ID] = existingIdx
			} else {
				ht.Items = insertPrimaryUserItem(ht.Items, live)
				clear(idxByID)
				for i := range ht.Items {
					if ht.Items[i].ID != "" {
						idxByID[ht.Items[i].ID] = i
					}
				}
			}
		} else {
			idxByID[live.ID] = len(ht.Items)
			ht.Items = append(ht.Items, live)
		}
	}
	return turns, effActive, resultSeq
}

func insertChecklistPlanItem(items []TurnItem, plan TurnItem) []TurnItem {
	// Place turn/plan/updated checklist before the trailing final assistant answer if one exists,
	// so it never trails the final answer or breaks segment extraction.
	insertAt := len(items)
	if insertAt > 0 && items[insertAt-1].Kind == "assistant" && items[insertAt-1].Phase != string(protocol.MessagePhaseCommentary) {
		insertAt--
	}
	out := make([]TurnItem, 0, len(items)+1)
	out = append(out, items[:insertAt]...)
	out = append(out, plan)
	out = append(out, items[insertAt:]...)
	return out
}

// --- Subagent Thread -> Parent Session Routing ---

func extractParentThreadFromThread(th protocol.Thread) string {
	if th.ParentThreadID != nil && strings.TrimSpace(*th.ParentThreadID) != "" {
		return strings.TrimSpace(*th.ParentThreadID)
	}
	if sub, ok := th.Source.Value.(*protocol.SessionSourceSubAgent); ok && sub != nil {
		if sp, ok := sub.SubAgent.(*protocol.SubAgentSourceThreadSpawn); ok && sp != nil {
			if p := strings.TrimSpace(sp.ThreadSpawn.ParentThreadID); p != "" {
				return p
			}
		}
		if spVal, ok := sub.SubAgent.(protocol.SubAgentSourceThreadSpawn); ok {
			if p := strings.TrimSpace(spVal.ThreadSpawn.ParentThreadID); p != "" {
				return p
			}
		}
	}
	if subVal, ok := th.Source.Value.(protocol.SessionSourceSubAgent); ok {
		if sp, ok := subVal.SubAgent.(*protocol.SubAgentSourceThreadSpawn); ok && sp != nil {
			if p := strings.TrimSpace(sp.ThreadSpawn.ParentThreadID); p != "" {
				return p
			}
		}
		if spVal, ok := subVal.SubAgent.(protocol.SubAgentSourceThreadSpawn); ok {
			if p := strings.TrimSpace(spVal.ThreadSpawn.ParentThreadID); p != "" {
				return p
			}
		}
	}
	return ""
}

func (s *Service) registerChildThread(parentThreadID, childThreadID string) {
	parent := strings.TrimSpace(parentThreadID)
	child := strings.TrimSpace(childThreadID)
	if parent == "" || child == "" || parent == child {
		return
	}
	s.subagents.subagentMu.Lock()
	if s.subagents.parentThreadByChild == nil {
		s.subagents.parentThreadByChild = make(map[string]string)
	}
	s.subagents.parentThreadByChild[child] = parent
	s.subagents.subagentMu.Unlock()
}

func (s *Service) resolveSessionByThreadID(threadID string) (Session, Project, bool) {
	cur := strings.TrimSpace(threadID)
	if cur == "" {
		return Session{}, Project{}, false
	}
	if sess, proj, ok := s.store.FindSessionByThreadID(cur); ok {
		return sess, proj, true
	}
	for depth := 0; depth < 8; depth++ {
		s.subagents.subagentMu.RLock()
		parent := s.subagents.parentThreadByChild[cur]
		s.subagents.subagentMu.RUnlock()
		if parent == "" || parent == cur {
			return Session{}, Project{}, false
		}
		if sess, proj, ok := s.store.FindSessionByThreadID(parent); ok {
			return sess, proj, true
		}
		cur = parent
	}
	return Session{}, Project{}, false
}

func (s *Service) resolveTurnIDForThread(sess Session, rawThreadID, rawTurnID string) string {
	if rawThreadID == "" || sess.HasNativeThreadID(rawThreadID) {
		return rawTurnID
	}
	if active := s.activeTurn(sess.ID); active != "" {
		return active
	}
	return rawTurnID
}

func extractSubagentStates(it *protocol.CollabAgentToolCallThreadItem) []SubagentStateMeta {
	if it == nil {
		return nil
	}
	seen := make(map[string]SubagentStateMeta, len(it.AgentsStates)+len(it.ReceiverThreadIds))
	order := make([]string, 0, len(it.AgentsStates)+len(it.ReceiverThreadIds))
	for _, rcv := range it.ReceiverThreadIds {
		id := strings.TrimSpace(rcv)
		if id == "" {
			continue
		}
		if _, ok := seen[id]; !ok {
			seen[id] = SubagentStateMeta{ThreadID: id, Status: "running"}
			order = append(order, id)
		}
	}
	if len(it.AgentsStates) > 0 {
		extra := make([]string, 0, len(it.AgentsStates))
		for k := range it.AgentsStates {
			id := strings.TrimSpace(k)
			if id == "" {
				continue
			}
			if _, ok := seen[id]; !ok {
				extra = append(extra, id)
			}
		}
		sort.Strings(extra)
		order = append(order, extra...)
		for k, st := range it.AgentsStates {
			id := strings.TrimSpace(k)
			if id == "" {
				continue
			}
			seen[id] = SubagentStateMeta{
				ThreadID: id,
				Status:   string(st.Status),
				Message:  strings.TrimSpace(derefString(st.Message)),
			}
		}
	}
	if len(order) == 0 {
		return nil
	}
	out := make([]SubagentStateMeta, 0, len(order))
	for _, id := range order {
		out = append(out, seen[id])
	}
	return out
}

func (s *Service) noteSubagentLinksFromItem(threadID string, raw protocol.ThreadItem) {
	switch it := raw.(type) {
	case *protocol.CollabAgentToolCallThreadItem:
		if it == nil {
			return
		}
		parent := strings.TrimSpace(it.SenderThreadId)
		if parent == "" {
			parent = strings.TrimSpace(threadID)
		}
		for _, rcv := range it.ReceiverThreadIds {
			s.registerChildThread(parent, rcv)
		}
		for agentID := range it.AgentsStates {
			s.registerChildThread(parent, agentID)
		}
	case *protocol.SubAgentActivityThreadItem:
		if it != nil {
			s.registerChildThread(threadID, it.AgentThreadID)
		}
	}
}

// --- Inline Base64 ImageGeneration Materialization ---

func decodeInlineImageResult(raw string) ([]byte, string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, "", false
	}
	payload := trimmed
	extHint := ""
	if strings.HasPrefix(strings.ToLower(trimmed), "data:image/") {
		comma := strings.IndexByte(trimmed, ',')
		if comma < 0 {
			return nil, "", false
		}
		header := strings.ToLower(trimmed[:comma])
		switch {
		case strings.Contains(header, "image/png"):
			extHint = ".png"
		case strings.Contains(header, "image/jpeg"), strings.Contains(header, "image/jpg"):
			extHint = ".jpg"
		case strings.Contains(header, "image/webp"):
			extHint = ".webp"
		case strings.Contains(header, "image/gif"):
			extHint = ".gif"
		}
		payload = strings.TrimSpace(trimmed[comma+1:])
	}
	// Strip any embedded whitespace/newlines inside base64 payloads.
	cleanB64 := strings.Map(func(r rune) rune {
		if r == ' ' || r == '\t' || r == '\r' || r == '\n' {
			return -1
		}
		return r
	}, payload)
	if cleanB64 == "" {
		return nil, "", false
	}
	data, err := base64.StdEncoding.DecodeString(cleanB64)
	if err != nil {
		data, err = base64.RawStdEncoding.DecodeString(cleanB64)
		if err != nil || len(data) == 0 {
			return nil, "", false
		}
	}
	if len(data) < 8 {
		return nil, "", false
	}
	ext := detectImageMagicExt(data)
	if ext == "" {
		ext = extHint
	}
	if ext == "" {
		return nil, "", false
	}
	return data, ext, true
}

func detectImageMagicExt(data []byte) string {
	switch {
	case len(data) >= 8 && bytes.Equal(data[:8], []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}):
		return ".png"
	case len(data) >= 3 && data[0] == 0xff && data[1] == 0xd8 && data[2] == 0xff:
		return ".jpg"
	case len(data) >= 12 && bytes.Equal(data[:4], []byte("RIFF")) && bytes.Equal(data[8:12], []byte("WEBP")):
		return ".webp"
	case len(data) >= 6 && (bytes.Equal(data[:6], []byte("GIF87a")) || bytes.Equal(data[:6], []byte("GIF89a"))):
		return ".gif"
	default:
		return ""
	}
}

func (s *Service) materializeInlineImage(sessionID, source, itemID, rawResult string) (string, bool) {
	data, ext, ok := decodeInlineImageResult(rawResult)
	if !ok {
		return "", false
	}
	return s.storeSessionMedia(sessionID, source, itemID, ext, data)
}

func (s *Service) storeSessionMedia(sessionID, source, itemID, ext string, data []byte) (string, bool) {
	baseDir := s.stateDir
	if baseDir == "" {
		baseDir = os.TempDir()
	}
	targetDir := filepath.Join(baseDir, "pasted-images", cleanSessionMediaKey(sessionID))
	if err := os.MkdirAll(targetDir, 0o700); err != nil {
		return "", false
	}
	h := fnv.New64a()
	_, _ = h.Write([]byte(itemID))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write(data)
	targetPath := filepath.Join(targetDir, fmt.Sprintf("%s-%016x%s", source, h.Sum64(), ext))
	if st, err := os.Stat(targetPath); err == nil && st.Size() == int64(len(data)) {
		if abs, aErr := filepath.Abs(targetPath); aErr == nil {
			return abs, true
		}
		return targetPath, true
	}
	tmpFile, err := os.CreateTemp(targetDir, source+"-*.tmp")
	if err != nil {
		return "", false
	}
	tmpPath := tmpFile.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	_ = tmpFile.Chmod(0o600)
	if _, err := tmpFile.Write(data); err != nil {
		_ = tmpFile.Close()
		return "", false
	}
	if err := tmpFile.Close(); err != nil {
		return "", false
	}
	if err := os.Rename(tmpPath, targetPath); err != nil {
		return "", false
	}
	cleanup = false
	if abs, err := filepath.Abs(targetPath); err == nil {
		targetPath = abs
	}
	return targetPath, true
}

func (s *Service) enrichSessionThreadItem(sessionID, threadID string, raw protocol.ThreadItem, ti *TurnItem) {
	if ti == nil {
		return
	}
	s.noteSubagentLinksFromItem(threadID, raw)
	if img, ok := raw.(*protocol.ImageGenerationThreadItem); ok && img != nil {
		if len(ti.Media) == 0 && img.Result != nil && *img.Result != "" {
			if saved, ok := s.materializeInlineImage(sessionID, "generated", img.ID, *img.Result); ok {
				ti.Media = []MediaInput{{
					Kind: MediaKindLocalImage,
					Path: saved,
					Name: filepath.Base(saved),
				}}
				if ti.Query == "" {
					ti.Query = saved
				}
				if ti.Status != "failed" {
					ti.Output = ""
				}
			}
		}
	}
}

// --- Persisted Answered User-Input Records ---

func cloneAnsweredInputRecord(r AnsweredInputRecord) AnsweredInputRecord {
	cp := r
	if len(r.Questions) > 0 {
		cp.Questions = make([]PendingQuestion, len(r.Questions))
		for i, q := range r.Questions {
			qc := q
			if len(q.Options) > 0 {
				qc.Options = append([]PendingQuestionOption(nil), q.Options...)
			}
			cp.Questions[i] = qc
		}
	}
	if len(r.Answers) > 0 {
		cp.Answers = make(map[string][]string, len(r.Answers))
		for k, vals := range r.Answers {
			cp.Answers[k] = append([]string(nil), vals...)
		}
	}
	return cp
}

func buildAnsweredInputRecord(req PendingRequest, decision RequestDecision, attribution string) AnsweredInputRecord {
	secretByID := make(map[string]bool, len(req.Questions))
	for _, q := range req.Questions {
		if q.IsSecret {
			secretByID[q.ID] = true
		}
	}
	masked := make(map[string][]string, len(decision.Answers))
	for qid, vals := range decision.Answers {
		if secretByID[qid] {
			if len(vals) > 0 && strings.TrimSpace(vals[0]) != "" {
				masked[qid] = []string{"••••••"}
			}
			continue
		}
		cp := make([]string, 0, len(vals))
		for _, v := range vals {
			if s := strings.TrimSpace(v); s != "" {
				cp = append(cp, s)
			}
		}
		if len(cp) > 0 {
			masked[qid] = cp
		}
	}
	rec := AnsweredInputRecord{
		ID:                 req.ID,
		TurnID:             req.TurnID,
		ItemID:             req.ItemID,
		AtMs:               time.Now().UnixMilli(),
		Questions:          req.Questions,
		Answers:            masked,
		HandlerAttribution: attribution,
	}
	return cloneAnsweredInputRecord(rec)
}

func (s *Service) recordAnsweredInput(sessionID string, rec AnsweredInputRecord) {
	if sessionID == "" || len(rec.Questions) == 0 {
		return
	}
	cp := cloneAnsweredInputRecord(rec)
	s.streams.itemMetaMu.Lock()
	defer s.streams.itemMetaMu.Unlock()
	if s.streams.answeredInputsBySess == nil {
		s.streams.answeredInputsBySess = make(map[string][]AnsweredInputRecord)
	}
	list := s.streams.answeredInputsBySess[sessionID]
	replaced := false
	for i := range list {
		if cp.ID != "" && list[i].ID == cp.ID {
			list[i] = cp
			replaced = true
			break
		}
	}
	if !replaced {
		list = append(list, cp)
		if len(list) > maxAnsweredInputBySess {
			list = append([]AnsweredInputRecord(nil), list[len(list)-maxAnsweredInputBySess:]...)
		}
	}
	s.streams.answeredInputsBySess[sessionID] = list
}

func (s *Service) answeredInputsForSession(sessionID string) []AnsweredInputRecord {
	if sessionID == "" {
		return nil
	}
	s.streams.itemMetaMu.Lock()
	defer s.streams.itemMetaMu.Unlock()
	src := s.streams.answeredInputsBySess[sessionID]
	if len(src) == 0 {
		return nil
	}
	out := make([]AnsweredInputRecord, len(src))
	for i, r := range src {
		out[i] = cloneAnsweredInputRecord(r)
	}
	return out
}

func isSchemeURI(raw string) bool {
	s := strings.TrimSpace(raw)
	idx := strings.Index(s, "://")
	if idx <= 0 {
		return false
	}
	for i := 0; i < idx; i++ {
		ch := s[i]
		if i == 0 {
			if !((ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z')) {
				return false
			}
			continue
		}
		if !((ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') || ch == '+' || ch == '-' || ch == '.') {
			return false
		}
	}
	return true
}

func cleanPathPreservingURI(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || isSchemeURI(trimmed) {
		return trimmed
	}
	return filepath.Clean(trimmed)
}

func baseNamePreservingURI(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if isSchemeURI(trimmed) {
		idx := strings.Index(trimmed, "://")
		rest := strings.TrimRight(trimmed[idx+3:], "/")
		if slash := strings.LastIndexByte(rest, '/'); slash >= 0 && slash+1 < len(rest) {
			return rest[slash+1:]
		}
		if rest != "" {
			return rest
		}
		return trimmed
	}
	return filepath.Base(trimmed)
}
