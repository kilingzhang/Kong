package agentchat

import (
	"net/url"
	"reflect"
	"slices"
	"strings"
	"unicode"

	"kong/internal/agentproto"
	"kong/locales"
)

// TurnItemMapKey returns the lookup key used for indexing items by turn and item ID.
func TurnItemMapKey(turnID, itemID string) string {
	if itemID == "" {
		return ""
	}
	if turnID == "" {
		return ":" + itemID
	}
	return turnID + "\x00" + itemID
}

// ItemKey returns a stable UI key for it, lazily seeding UIKey from ID when unset.
func ItemKey(it *RenderItem) string {
	if it == nil {
		return ""
	}
	if it.UIKey != "" {
		return it.UIKey
	}
	if it.ID != "" {
		it.UIKey = it.ID
	}
	return it.UIKey
}

type turnErrorDismissal struct {
	message string
	turnID  string
}

// SetTurnError updates the turn error banner message and optional metadata on sv.
func (sv *SessionCore) SetTurnError(msg, resetAt, actionURL string) {
	if sv == nil {
		return
	}
	if msg != "" && sv.dismissedTurnError.message != msg {
		sv.dismissedTurnError = turnErrorDismissal{}
	}
	sv.TurnError = msg
	sv.TurnErrorResetAt = strings.TrimSpace(resetAt)
	sv.TurnErrorActionURL = strings.TrimSpace(actionURL)
}

// ClearTurnError resets any active turn error state on sv.
func (sv *SessionCore) ClearTurnError() {
	if sv == nil {
		return
	}
	sv.SetTurnError("", "", "")
	sv.dismissedTurnError = turnErrorDismissal{}
}

// HasVisibleTurnError reports whether to show the current turn error as a banner.
func (sv *SessionCore) HasVisibleTurnError() bool {
	if sv == nil || sv.TurnError == "" {
		return false
	}
	dismissed := sv.dismissedTurnError
	return dismissed.message != sv.TurnError ||
		(dismissed.turnID != "" && sv.LatestTurnID != "" && dismissed.turnID != sv.LatestTurnID)
}

// DismissTurnError hides the banner while retaining the underlying failure.
func (sv *SessionCore) DismissTurnError() {
	sv.dismissedTurnError = turnErrorDismissal{message: sv.TurnError, turnID: sv.LatestTurnID}
}

// IndexRenderItem registers it in sv's lookup maps and running command index.
func (sv *SessionCore) IndexRenderItem(it *RenderItem) {
	if sv == nil || it == nil {
		return
	}
	sv.UpdatePendingBackgroundCommand(it)
	if it.ID == "" {
		_ = ItemKey(it)
		return
	}
	if sv.ItemByID == nil {
		sv.ItemByID = make(map[string]*RenderItem)
	}
	if sv.ItemByTurnAndID == nil {
		sv.ItemByTurnAndID = make(map[string]*RenderItem)
	}
	if it.UIKey == "" {
		if existing := sv.ItemByID[it.ID]; existing != nil && existing != it &&
			existing.TurnID != "" && it.TurnID != "" && existing.TurnID != it.TurnID {
			it.UIKey = it.TurnID + ":" + it.ID
		} else {
			it.UIKey = it.ID
		}
	}
	sv.ItemByID[it.ID] = it
	if it.TurnID != "" {
		sv.ItemByTurnAndID[TurnItemMapKey(it.TurnID, it.ID)] = it
	}
	sv.ItemByTurnAndID[TurnItemMapKey("", it.ID)] = it
}

// RebuildItemIndexes reindexes a timeline after older history is inserted.
func (sv *SessionCore) RebuildItemIndexes() {
	sv.pendingBackgroundCommands = pendingBackgroundCommands{}
	sv.ItemByID = make(map[string]*RenderItem, len(sv.Items))
	sv.ItemByTurnAndID = make(map[string]*RenderItem, len(sv.Items))
	for _, it := range sv.Items {
		sv.IndexRenderItem(it)
	}
}

// ResetTimelineItems drops the timeline and all of its item indexes together.
func (sv *SessionCore) ResetTimelineItems() {
	sv.Items = nil
	sv.ItemByID = nil
	sv.ItemByTurnAndID = nil
	sv.pendingBackgroundCommands = pendingBackgroundCommands{}
}

// UnindexRenderItemID removes entries for itemID (and optional turnID) from sv's indexes.
func (sv *SessionCore) UnindexRenderItemID(turnID, itemID string) {
	if sv == nil || itemID == "" {
		return
	}
	if p := &sv.pendingBackgroundCommands; len(p.turnOf) > 0 {
		if it := sv.LookupRenderItem(turnID, itemID); it != nil {
			if prev, ok := p.turnOf[it]; ok {
				p.remove(it, prev)
			}
		}
	}
	if sv.ItemByID != nil {
		delete(sv.ItemByID, itemID)
	}
	if sv.ItemByTurnAndID != nil {
		if turnID != "" {
			delete(sv.ItemByTurnAndID, TurnItemMapKey(turnID, itemID))
		}
		delete(sv.ItemByTurnAndID, TurnItemMapKey("", itemID))
	}
}

// LookupRenderItem resolves the item matching (turnID, itemID), falling back to unscoped ID matches.
func (sv *SessionCore) LookupRenderItem(turnID, itemID string) *RenderItem {
	if sv == nil || itemID == "" {
		return nil
	}
	if sv.ItemByTurnAndID != nil {
		if turnID != "" {
			if hit := sv.ItemByTurnAndID[TurnItemMapKey(turnID, itemID)]; hit != nil {
				return hit
			}
			if unscoped := sv.ItemByTurnAndID[TurnItemMapKey("", itemID)]; unscoped != nil && (unscoped.TurnID == "" || unscoped.TurnID == turnID) {
				return unscoped
			}
		} else if hit := sv.ItemByTurnAndID[TurnItemMapKey("", itemID)]; hit != nil {
			return hit
		}
	}
	if sv.ItemByID != nil {
		if hit := sv.ItemByID[itemID]; hit != nil && (turnID == "" || hit.TurnID == "" || hit.TurnID == turnID) {
			return hit
		}
	}
	return nil
}

// HasRunningCompactionItem reports whether sv contains an unfinished compaction timeline item.
func (sv *SessionCore) HasRunningCompactionItem() bool {
	if sv == nil {
		return false
	}
	for i := len(sv.Items) - 1; i >= 0; i-- {
		it := sv.Items[i]
		if it != nil && it.Kind == "compaction" && (!it.Completed || it.Status == "running") {
			return true
		}
	}
	return false
}

// IsCompacting reports whether sv currently has compaction in progress.
func (sv *SessionCore) IsCompacting() bool {
	return sv != nil && (sv.Compacting || sv.HasRunningCompactionItem())
}

// MaskAnsweredUserInput clones questions and redacts secret answers for timeline persistence and display.
func MaskAnsweredUserInput(questions []agentproto.PendingQuestion, answers map[string][]string) ([]agentproto.PendingQuestion, map[string][]string) {
	qsCopy := make([]agentproto.PendingQuestion, len(questions))
	secretByID := make(map[string]bool, len(questions))
	for i, q := range questions {
		qc := q
		if len(q.Options) > 0 {
			qc.Options = slices.Clone(q.Options)
		}
		qsCopy[i] = qc
		if q.IsSecret {
			secretByID[q.ID] = true
		}
	}
	var masked map[string][]string
	if len(answers) > 0 {
		masked = make(map[string][]string, len(answers))
		for qid, vals := range answers {
			if secretByID[qid] {
				for _, v := range vals {
					if strings.TrimSpace(v) != "" {
						masked[qid] = []string{"••••••"}
						break
					}
				}
				continue
			}
			var clean []string
			for _, v := range vals {
				if s := strings.TrimSpace(v); s != "" {
					clean = append(clean, s)
				}
			}
			if len(clean) > 0 {
				masked[qid] = clean
			}
		}
	}
	return qsCopy, masked
}

func CloneStrings(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	return append([]string(nil), in...)
}

func CloneSkills(in []agentproto.SkillInput) []agentproto.SkillInput {
	if len(in) == 0 {
		return nil
	}
	return append([]agentproto.SkillInput(nil), in...)
}

func CloneMentions(in []agentproto.MentionInput) []agentproto.MentionInput {
	if len(in) == 0 {
		return nil
	}
	return append([]agentproto.MentionInput(nil), in...)
}

func CloneMedia(in []agentproto.MediaInput) []agentproto.MediaInput {
	if len(in) == 0 {
		return nil
	}
	return append([]agentproto.MediaInput(nil), in...)
}

func CloneStringSliceMap(in map[string][]string) map[string][]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string][]string, len(in))
	for k, v := range in {
		out[k] = append([]string(nil), v...)
	}
	return out
}

func CloneBoolMap(in map[string]bool) map[string]bool {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]bool, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func CloneStringMap(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func ClonePendingRequests(in []agentproto.PendingRequest) []agentproto.PendingRequest {
	if len(in) == 0 {
		return nil
	}
	out := make([]agentproto.PendingRequest, len(in))
	for i, r := range in {
		out[i] = agentproto.ClonePendingRequest(r)
	}
	return out
}

// MergeTokenUsageSpeed preserves cached output token throughput for the same model when a refresh omits it.
func MergeTokenUsageSpeed(prev, next *agentproto.TokenUsageSnapshot) *agentproto.TokenUsageSnapshot {
	if next == nil {
		return nil
	}
	merged := agentproto.CloneTokenUsage(next)
	if merged.TokensPerSecond <= 0 && prev != nil && prev.TokensPerSecond > 0 {
		if merged.SpeedModel == "" || prev.SpeedModel == "" || strings.EqualFold(merged.SpeedModel, prev.SpeedModel) {
			merged.TokensPerSecond = prev.TokensPerSecond
			if merged.SpeedModel == "" {
				merged.SpeedModel = prev.SpeedModel
			}
		}
	}
	return merged
}

// PendingRequestsEqual compares two PendingRequest slices treating empty and nil slices as equal.
func PendingRequestsEqual(a, b []agentproto.PendingRequest) bool {
	if len(a) == 0 && len(b) == 0 {
		return true
	}
	return reflect.DeepEqual(a, b)
}

func CloneQueuedTurn(qt agentproto.QueuedTurn) agentproto.QueuedTurn {
	qt.Attachments = CloneStrings(qt.Attachments)
	qt.Media = CloneMedia(qt.Media)
	qt.Skills = CloneSkills(qt.Skills)
	qt.Mentions = CloneMentions(qt.Mentions)
	return qt
}

func CloneQueuedTurns(list []agentproto.QueuedTurn) []agentproto.QueuedTurn {
	if len(list) == 0 {
		return nil
	}
	out := make([]agentproto.QueuedTurn, len(list))
	for i, qt := range list {
		out[i] = CloneQueuedTurn(qt)
	}
	return out
}

// QueuedTurnsEqual reports whether two QueuedTurn slices have matching queue fields and payload counts.
func QueuedTurnsEqual(a, b []agentproto.QueuedTurn) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].ID != b[i].ID || a[i].Prompt != b[i].Prompt ||
			a[i].ScheduledTaskID != b[i].ScheduledTaskID ||
			a[i].FreshContext != b[i].FreshContext ||
			len(a[i].Attachments) != len(b[i].Attachments) ||
			len(a[i].Media) != len(b[i].Media) ||
			len(a[i].Skills) != len(b[i].Skills) ||
			len(a[i].Mentions) != len(b[i].Mentions) {
			return false
		}
	}
	return true
}

// MergeServerQueuedTurns merges authoritative server queue items while retaining local optimistic items.
func MergeServerQueuedTurns(cur, incoming []agentproto.QueuedTurn) []agentproto.QueuedTurn {
	merged := CloneQueuedTurns(incoming)
	for _, item := range cur {
		if strings.HasPrefix(item.ID, "opt-queue-") {
			merged = append(merged, CloneQueuedTurn(item))
		}
	}
	return merged
}

// ClonePendingSystemEvents returns a shallow copy of pending system events (nil when empty).
func ClonePendingSystemEvents(list []agentproto.PendingSystemEvent) []agentproto.PendingSystemEvent {
	return agentproto.ClonePendingSystemEventSlice(list)
}

// PendingSystemEventsEqual reports whether two PendingSystemEvent slices are identical.
func PendingSystemEventsEqual(a, b []agentproto.PendingSystemEvent) bool {
	return slices.Equal(a, b)
}

// ScanSkillTokens extracts valid "$skill" tokens from draft matching enabled project skills.
func ScanSkillTokens(draft string, skills []agentproto.SkillMeta) []SkillToken {
	if len(skills) == 0 || !strings.Contains(draft, "$") {
		return nil
	}
	byName := buildSkillLookup(skills)
	if len(byName) == 0 {
		return nil
	}
	runes := []rune(draft)
	var out []SkillToken
	for i := 0; i < len(runes); i++ {
		if runes[i] != '$' {
			continue
		}
		if i > 0 && !unicode.IsSpace(runes[i-1]) {
			continue
		}
		j := i + 1
		for j < len(runes) && isSkillNameRune(runes[j]) {
			j++
		}
		if j == i+1 {
			continue
		}
		sk, ok := byName[strings.ToLower(string(runes[i+1:j]))]
		if !ok {
			continue
		}
		desc := strings.TrimSpace(sk.Description)
		if desc == "" {
			desc = strings.TrimSpace(sk.ShortDescription)
		}
		out = append(out, SkillToken{
			Start: i,
			End:   j,
			Name:  sk.Name,
			Desc:  desc,
			Path:  sk.Path,
		})
		i = j - 1
	}
	return out
}

func isSkillNameRune(r rune) bool {
	return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == ':'
}

func buildSkillLookup(skills []agentproto.SkillMeta) map[string]agentproto.SkillMeta {
	byName := make(map[string]agentproto.SkillMeta, len(skills)*2)
	byExt := make(map[string][]agentproto.SkillMeta)
	var extOrder []string
	for _, sk := range skills {
		name := strings.TrimSpace(sk.Name)
		if !sk.Enabled || name == "" {
			continue
		}
		lowerName := strings.ToLower(name)
		if _, exists := byName[lowerName]; !exists {
			byName[lowerName] = sk
		}
		if extID := SkillExtensionID(sk); extID != "" {
			base := SkillBaseName(sk, extID)
			lowerBase := strings.ToLower(base)
			if lowerBase != "" {
				nsKey := extID + ":" + lowerBase
				if _, exists := byName[nsKey]; !exists {
					byName[nsKey] = sk
				}
				if _, exists := byName[lowerBase]; !exists {
					byName[lowerBase] = sk
				}
			}
			if _, seen := byExt[extID]; !seen {
				extOrder = append(extOrder, extID)
			}
			byExt[extID] = append(byExt[extID], sk)
		}
	}
	for _, extID := range extOrder {
		if _, exists := byName[extID]; exists {
			continue
		}
		if extID == agentproto.ArtideckPluginID {
			if route, ok := byName[extID+":route"]; ok {
				byName[extID] = route
			}
			continue
		}
		if primary, ok := primaryExtensionSkill(extID, byExt[extID]); ok {
			byName[extID] = primary
		}
	}
	return byName
}

// SkillExtensionID returns the owning extension identifier for a skill metadata record.
func SkillExtensionID(sk agentproto.SkillMeta) string {
	scope := strings.TrimSpace(sk.Scope)
	if strings.HasPrefix(strings.ToLower(scope), "extension:") {
		if id := strings.ToLower(strings.TrimSpace(scope[len("extension:"):])); id != "" {
			return id
		}
	}
	if name := strings.TrimSpace(sk.Name); name != "" {
		if idx := strings.IndexByte(name, ':'); idx > 0 {
			ns := strings.ToLower(strings.TrimSpace(name[:idx]))
			if ns != "" && ns != "agents-skills" {
				return ns
			}
		}
	}
	slashPath := strings.ReplaceAll(strings.TrimSpace(sk.Path), "\\", "/")
	if idx := strings.Index(slashPath, "/extensions/"); idx >= 0 {
		rest := slashPath[idx+len("/extensions/"):]
		if slash := strings.IndexByte(rest, '/'); slash > 0 {
			return strings.ToLower(strings.TrimSpace(rest[:slash]))
		}
	}
	if idx := strings.Index(slashPath, "/claude-plugin-view/"); idx >= 0 {
		rest := slashPath[idx+len("/claude-plugin-view/"):]
		if slash := strings.IndexByte(rest, '/'); slash > 0 {
			seg := rest[:slash]
			if dash := strings.IndexByte(seg, '-'); dash > 0 {
				return strings.ToLower(strings.TrimSpace(seg[:dash]))
			}
			return strings.ToLower(strings.TrimSpace(seg))
		}
	}
	return ""
}

// SkillBaseName strips an extension namespace prefix from sk.Name when present.
func SkillBaseName(sk agentproto.SkillMeta, extID string) string {
	name := strings.TrimSpace(sk.Name)
	if extID != "" && strings.HasPrefix(strings.ToLower(name), extID+":") {
		return strings.TrimSpace(name[len(extID)+1:])
	}
	return name
}

func primaryExtensionSkill(extID string, extSkills []agentproto.SkillMeta) (agentproto.SkillMeta, bool) {
	if len(extSkills) == 0 {
		return agentproto.SkillMeta{}, false
	}
	wantUsing := "using-" + extID
	for _, sk := range extSkills {
		base := strings.ToLower(SkillBaseName(sk, extID))
		if base == extID || base == wantUsing {
			return sk, true
		}
	}
	for _, sk := range extSkills {
		if strings.EqualFold(SkillBaseName(sk, extID), "artifacts") {
			return sk, true
		}
	}
	return extSkills[0], true
}

// SummarizeTurnError extracts a concise localized HTTP or local-gateway summary for verbose turn errors.
func SummarizeTurnError(tx locales.Messages, raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	host, isLocal := extractErrorURLHost(trimmed)
	statusText := extractErrorHTTPStatus(trimmed)
	if statusText != "" && host != "" {
		if isLocal {
			return tx.AgentErrLocalGatewayStatusFmt(statusText, host)
		}
		return tx.AgentErrUpstreamStatusFmt(statusText, host)
	}
	if isLocal && host != "" {
		lower := strings.ToLower(trimmed)
		if strings.Contains(lower, "connection refused") ||
			strings.Contains(lower, "econnrefused") ||
			strings.Contains(lower, "connect error") ||
			strings.Contains(lower, "error sending request") ||
			strings.Contains(lower, "connection reset") ||
			strings.Contains(lower, "broken pipe") {
			return tx.AgentErrLocalGatewayUnreachableFmt(host)
		}
	}
	return ""
}

func extractErrorURLHost(s string) (host string, isLocal bool) {
	lower := strings.ToLower(s)
	idx := strings.Index(lower, "http://")
	if idx < 0 {
		idx = strings.Index(lower, "https://")
	}
	if idx < 0 {
		return "", false
	}
	rest := s[idx:]
	end := len(rest)
	for i := 0; i < len(rest); i++ {
		switch rest[i] {
		case ' ', '\t', '\r', '\n', ',', ';', ')', ']', '"', '\'':
			end = i
			i = len(rest)
		}
	}
	rawURL := strings.TrimRight(rest[:end], ".")
	u, err := url.Parse(rawURL)
	if err != nil || u.Host == "" {
		return "", false
	}
	hn := strings.ToLower(u.Hostname())
	local := hn == "127.0.0.1" || hn == "localhost" || hn == "::1"
	return u.Host, local
}

func extractErrorHTTPStatus(s string) string {
	lower := strings.ToLower(s)
	for _, marker := range []string{"unexpected status ", "status code ", "http status ", "http "} {
		pos := strings.Index(lower, marker)
		if pos < 0 {
			continue
		}
		after := strings.TrimSpace(s[pos+len(marker):])
		if len(after) < 3 || (after[0] != '4' && after[0] != '5') || after[1] < '0' || after[1] > '9' || after[2] < '0' || after[2] > '9' {
			continue
		}
		end := len(after)
		for i := 3; i < len(after); i++ {
			switch after[i] {
			case ':', ',', ';', '\r', '\n', '(':
				end = i
				i = len(after)
			}
		}
		cand := strings.TrimSpace(after[:end])
		if len(cand) > 40 {
			cand = after[:3]
		}
		return cand
	}
	return ""
}
