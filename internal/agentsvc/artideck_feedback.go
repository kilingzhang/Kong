//go:build !ios && !android

package agentsvc

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

var ryugiReviewRef = regexp.MustCompile(`^(artboard|document)/[a-z0-9][a-z0-9-]*$`)
var ryugiOpaqueID = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,128}$`)

func normalizeExtensionWorkspace(root string) string {
	if strings.TrimSpace(root) == "" {
		return ""
	}
	root = filepath.Clean(root)
	if real, err := filepath.EvalSymlinks(root); err == nil {
		return real
	}
	return root
}

func ryugiFeedback(in DeliverExtensionEventInput, sid, workspace string, nowMs int64) (*ArtifactFeedbackReceipt, bool, error) {
	if in.PluginID != "ryugi" || in.Protocol != 1 {
		return nil, false, nil
	}
	if in.Host != "kong" || in.Session != sid || workspace == "" {
		return nil, false, errors.New("Ryugi watcher event must identify its Kong session and workspace")
	}
	if in.Type != "ryugi-choices" && in.Type != "ryugi-answers" {
		return nil, false, nil
	}
	var raw struct {
		Type      string `json:"type"`
		Project   string `json:"project"`
		Artifact  string `json:"artifact"`
		Submit    string `json:"submit"`
		Round     string `json:"round"`
		Groups    int    `json:"groups"`
		Questions int    `json:"questions"`
		Withdrawn bool   `json:"withdrawn"`
	}
	if err := json.Unmarshal(in.Event, &raw); err != nil {
		return nil, false, err
	}
	if raw.Type != in.Type || in.Type != in.NormalizedEventType() || raw.Artifact != in.Artifact ||
		!ryugiReviewRef.MatchString(raw.Artifact) || normalizeExtensionWorkspace(raw.Project) != workspace {
		return nil, false, errors.New("Ryugi watcher event does not match its artifact and workspace")
	}
	kind, _ := splitArtifactRef(raw.Artifact)
	count := raw.Questions
	switch in.Type {
	case "ryugi-choices":
		if kind != "artboard" || raw.Round == "" {
			return nil, false, nil
		}
		count = raw.Groups
	case "ryugi-answers":
		if kind != "document" || raw.Submit == "" {
			return nil, false, nil
		}
	}
	summary := strings.TrimSpace(in.DisplaySummary)
	if summary == "" {
		// Legacy fallback: upstream wake messages start with an English status and
		// instruction, followed by the CLI's brief lines.
		_, brief, _ := strings.Cut(in.WakeMessage, "\n")
		summary = projectRyugiReviewBrief(brief)
	}
	sum := sha256.Sum256([]byte(strings.Join([]string{
		"ryugi", sid, workspace, raw.Artifact, raw.Type, raw.Round, raw.Submit,
	}, "\x00")))
	return &ArtifactFeedbackReceipt{
		EventID: "extevt-" + hex.EncodeToString(sum[:16]), EventType: in.Type,
		SubmissionID: raw.Submit, RoundID: raw.Round, Count: count, Summary: summary, SubmittedAtMs: nowMs,
	}, raw.Withdrawn, nil
}

// The CLI's brief uses indented records for individual choices or answers.
// Its headings and follow-up commands belong in the watcher notice.
func projectRyugiReviewBrief(brief string) string {
	first, _, _ := strings.Cut(brief, "\n")
	if !strings.HasPrefix(strings.ToLower(strings.TrimSpace(first)), "comment list") {
		return strings.TrimSpace(brief)
	}
	var choices []string
	for _, line := range strings.Split(brief, "\n") {
		if strings.HasPrefix(line, "  ") && strings.TrimSpace(line) != "" {
			choices = append(choices, strings.TrimSpace(line))
		}
	}
	return strings.Join(choices, "\n")
}

func readRyugiArtifactOpaqueID(workspace, ref string) string {
	root, err := os.OpenRoot(workspace)
	if err != nil {
		return ""
	}
	defer root.Close()
	return readRyugiArtifactOpaqueIDInRoot(root, ref)
}

func readRyugiArtifactOpaqueIDInRoot(root *os.Root, ref string) string {
	if !ryugiReviewRef.MatchString(ref) {
		return ""
	}
	f, err := root.Open(filepath.Join(".ryugi", "artifacts", filepath.FromSlash(ref), ".artifact-id"))
	if err != nil {
		return ""
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > 129 {
		return ""
	}
	raw, err := io.ReadAll(io.LimitReader(f, 130))
	id := strings.TrimSpace(string(raw))
	if err != nil || !ryugiOpaqueID.MatchString(id) {
		return ""
	}
	return id
}

func readRyugiDocumentTitle(workspace, ref string) string {
	if !strings.HasPrefix(ref, "document/") || !ryugiReviewRef.MatchString(ref) || workspace == "" {
		return ""
	}
	root, err := os.OpenRoot(workspace)
	if err != nil {
		return ""
	}
	defer root.Close()
	f, err := root.Open(filepath.Join(".ryugi", "artifacts", filepath.FromSlash(ref), "doc.xml"))
	if err != nil {
		return ""
	}
	defer f.Close()
	dec := xml.NewDecoder(io.LimitReader(f, 8192))
	for {
		tok, err := dec.Token()
		if err != nil {
			return ""
		}
		se, ok := tok.(xml.StartElement)
		if !ok || !strings.EqualFold(se.Name.Local, "h1") {
			continue
		}
		var text strings.Builder
		depth := 1
		for depth > 0 {
			inner, err := dec.Token()
			if err != nil {
				return strings.TrimSpace(text.String())
			}
			switch t := inner.(type) {
			case xml.StartElement:
				depth++
			case xml.EndElement:
				depth--
			case xml.CharData:
				text.Write(t)
			}
		}
		return strings.TrimSpace(text.String())
	}
}

func sameExtensionArtifact(card, target *ArtifactCardMeta) bool {
	if card == nil || target == nil || card.PluginID != target.PluginID || card.Kind != target.Kind ||
		(card.ProjectRoot != target.ProjectRoot &&
			normalizeExtensionWorkspace(card.ProjectRoot) != normalizeExtensionWorkspace(target.ProjectRoot)) {
		return false
	}
	return card.Slug == target.Slug ||
		card.OpaqueID != "" && card.OpaqueID == target.Slug ||
		target.OpaqueID != "" && (card.Slug == target.OpaqueID || card.OpaqueID == target.OpaqueID)
}

// persistExtensionNotice commits the notice and the original card update together.
func (s *Service) persistExtensionNotice(sessionID string, notice persistedSchedulerEvent) (
	updated, existing persistedSchedulerEvent, err error,
) {
	s.sched.schedEventsMu.Lock()
	defer s.sched.schedEventsMu.Unlock()
	records := slices.Clone(s.loadPersistedSchedulerEventsLocked(sessionID))
	ev := notice.Item.ExtensionEvent
	for _, rec := range records {
		if rec.Item != nil && rec.Item.ExtensionEvent != nil && rec.Item.ExtensionEvent.PluginID == ev.PluginID &&
			rec.Item.ExtensionEvent.EventID == ev.EventID {
			return updated, rec, nil
		}
	}
	if ev.Artifact != nil && (ev.Artifact.Feedback != nil || ev.Withdrawal != nil) {
		for i := len(records) - 1; i >= 0; i-- {
			rec := records[i]
			if rec.Item == nil || !sameExtensionArtifact(rec.Item.ArtifactCard, ev.Artifact) {
				continue
			}
			card := rec.Item.ArtifactCard.Clone()
			if ev.Withdrawal != nil && !card.Feedback.MatchesWithdrawal(ev.Withdrawal) {
				break
			}
			card.Status = ev.Artifact.Status
			card.Feedback = ev.Artifact.Feedback
			if ev.Artifact.OpaqueID != "" {
				card.OpaqueID = ev.Artifact.OpaqueID
			}
			card.UpdatedAtMs = ev.CreatedAtMs
			cardItem := *rec.Item
			cardItem.ArtifactCard = card
			cardItem.Status = card.Status
			rec.Item = &cardItem
			records[i] = rec
			updated = rec
			break
		}
	}
	records = boundSchedulerEventHistory(append(records, notice))
	err = s.savePersistedSchedulerEventsLocked(sessionID, records)
	return updated, existing, err
}

// clearExtensionWake removes accepted wake requests from the durable inbox.
func (s *Service) clearExtensionWake(sessionID string, eventIDs map[string]bool) error {
	s.sched.schedEventsMu.Lock()
	defer s.sched.schedEventsMu.Unlock()
	records := slices.Clone(s.loadPersistedSchedulerEventsLocked(sessionID))
	for i := range records {
		if eventIDs[records[i].ID] {
			records[i].ExtensionWake = ""
		}
	}
	return s.savePersistedSchedulerEventsLocked(sessionID, records)
}

func (s *Service) persistExtensionArtifact(sessionID, turnID string, item TurnItem, requestReview bool) (persistedSchedulerEvent, error) {
	s.sched.schedEventsMu.Lock()
	defer s.sched.schedEventsMu.Unlock()
	records := slices.Clone(s.loadPersistedSchedulerEventsLocked(sessionID))
	for i, rec := range records {
		if rec.Item == nil {
			continue
		}
		prior := rec.Item.ArtifactCard
		if sameExtensionArtifact(prior, item.ArtifactCard) && (rec.ID == item.ID || prior.OpaqueID != "" || item.ArtifactCard.OpaqueID != "") {
			card := item.ArtifactCard.Clone()
			card.CreatedAtMs = prior.CreatedAtMs
			if prior.Feedback != nil && !requestReview && !ryugiReviewReopened(prior) {
				card.Status = prior.Status
				card.Feedback = prior.Feedback
			}
			if card.OpaqueID == "" {
				card.OpaqueID = prior.OpaqueID
			}
			card.ID = prior.ID
			item.ID = rec.ID
			item.Status = card.Status
			item.ArtifactCard = card
			item.StartedAtMs = rec.Item.StartedAtMs
			item.CompletedAtMs = rec.Item.CompletedAtMs
			turnID = rec.TurnID
			records[i] = newPersistedExtensionItem(turnID, item)
			return records[i], s.savePersistedSchedulerEventsLocked(sessionID, records)
		}
	}
	rec := newPersistedExtensionItem(turnID, item)
	records = boundSchedulerEventHistory(append(records, rec))

	return rec, s.savePersistedSchedulerEventsLocked(sessionID, records)
}

// extensionWorkspace verifies the origin of watcher events and restores the
// actual project root on cards emitted from a linked worktree.
func extensionWorkspace(session Session, project Project, provided string) string {
	root := normalizeExtensionWorkspace(project.RootPath)
	worktree := normalizeExtensionWorkspace(session.WorktreePath)
	origin := normalizeExtensionWorkspace(provided)
	if origin == "" {
		return ""
	}
	for _, candidate := range []string{worktree, root} {
		if candidate != "" && origin == candidate {
			return candidate
		}
	}
	return ""
}

// ResolveRyugiReviewRef returns the canonical workspace artifact reference
// for a review link, including links that contain Ryugi's opaque ID.
func ResolveRyugiReviewRef(workspace, ref string) string {
	ref = strings.Trim(strings.TrimSpace(ref), "/")
	kind, id, valid := strings.Cut(ref, "/")
	if !valid || (kind != "document" && kind != "artboard") || !ryugiOpaqueID.MatchString(id) {
		return ""
	}
	root, err := os.OpenRoot(workspace)
	if err != nil {
		return ""
	}
	defer root.Close()
	kindPath := filepath.Join(".ryugi", "artifacts", kind)
	if ryugiReviewRef.MatchString(ref) {
		if info, err := root.Stat(filepath.Join(kindPath, id)); err == nil && info.IsDir() {
			return ref
		}
	}
	dir, err := root.Open(kindPath)
	if err != nil {
		return ""
	}
	defer dir.Close()
	names, err := dir.Readdirnames(-1)
	if err != nil {
		return ""
	}
	var match string
	for _, name := range names {
		candidate := kind + "/" + name
		if readRyugiArtifactOpaqueIDInRoot(root, candidate) == id {
			if match != "" {
				return ""
			}
			match = candidate
		}
	}
	return match
}

// ryugiReviewReopened inspects the runtime's latest review state when an
// existing artifact is announced again. Reopening never changes old notices.
func ryugiReviewReopened(card *ArtifactCardMeta) bool {
	if card.PluginID != "ryugi" || card.Feedback == nil {
		return false
	}
	ref := ResolveRyugiReviewRef(card.ProjectRoot, card.Kind+"/"+card.Slug)
	if ref == "" {
		return false
	}
	root, err := os.OpenRoot(card.ProjectRoot)
	if err != nil {
		return false
	}
	defer root.Close()
	read := func(relativePath string, dst any) bool {
		file, err := root.Open(filepath.Join(".ryugi", "artifacts", relativePath))
		if err != nil {
			return false
		}
		defer file.Close()
		return json.NewDecoder(io.LimitReader(file, 1<<20)).Decode(dst) == nil
	}
	switch card.Kind {
	case "artboard":
		var state struct {
			Rounds []struct {
				ID    string `json:"id"`
				State string `json:"state"`
			} `json:"rounds"`
		}
		return read(filepath.Join(".state", ref, "rounds.json"), &state) && len(state.Rounds) > 0 && state.Rounds[len(state.Rounds)-1].State == "open"
	case "document":
		var state struct {
			Latest struct {
				ID        string `json:"id"`
				Withdrawn bool   `json:"withdrawn"`
			} `json:"latest"`
		}
		if !read(filepath.Join(".state", ref, "asks.json"), &state) {
			return false
		}
		if state.Latest.Withdrawn && state.Latest.ID == card.Feedback.SubmissionID {
			return true
		}
		var comments struct {
			Threads []struct {
				ID     string `json:"id"`
				Anchor struct {
					Submit *bool    `json:"submit"`
					Asks   []string `json:"asks"`
					Of     string   `json:"of"`
				} `json:"anchor"`
			} `json:"threads"`
		}
		if !read(filepath.Join(ref, "comments.json"), &comments) {
			return false
		}
		withdrawn := make(map[string]bool)
		submitted := make(map[string]bool)
		for _, thread := range comments.Threads {
			if thread.Anchor.Submit != nil && !*thread.Anchor.Submit {
				withdrawn[thread.Anchor.Of] = true
			}
		}
		for _, thread := range comments.Threads {
			if thread.Anchor.Submit != nil && *thread.Anchor.Submit && !withdrawn[thread.ID] {
				for _, id := range thread.Anchor.Asks {
					submitted[id] = true
				}
			}
		}
		if len(submitted) == 0 {
			return false
		}
		file, err := root.Open(filepath.Join(".ryugi", "artifacts", ref, "doc.xml"))
		if err != nil {
			return false
		}
		defer file.Close()
		decoder := xml.NewDecoder(io.LimitReader(file, 1<<20))
		decoder.Strict = false
		for {
			token, err := decoder.Token()
			if err != nil {
				return false
			}
			element, ok := token.(xml.StartElement)
			if !ok || element.Name.Local != "ask" {
				continue
			}
			for _, attr := range element.Attr {
				if attr.Name.Local == "id" && attr.Value != "" && !submitted[attr.Value] {
					return true
				}
			}
		}
	}
	return false
}
