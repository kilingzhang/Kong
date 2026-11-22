//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"

	"kong/internal/promptref"

	"github.com/dominicnunez/codex-sdk-go/appserver"
	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"
)

const (
	firstUserMessageCacheLimit = 128
	firstUserMessageJSONLimit  = 48 * 1024
	firstUserMessageTextLimit  = 16 * 1024
	firstUserMessagePageLimit  = 16
	firstUserMessagePageSize   = uint32(8)
)

type cachedFirstUserMessage struct {
	threadID string
	item     TurnItem
}

type firstUserMessageCache struct {
	mu         sync.Mutex
	items      map[string]cachedFirstUserMessage
	generation uint64
}

func (c *firstUserMessageCache) find(sess Session) (*TurnItem, uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.items[sess.ID]
	if !ok || entry.threadID != sess.ActiveNativeThreadID() {
		return nil, c.generation
	}
	item := cloneTurnItem(entry.item)
	return &item, c.generation
}

func (c *firstUserMessageCache) cache(sess Session, item TurnItem, generation uint64) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.generation != generation {
		// A rewind invalidated an in-flight read.
		return false
	}
	if c.items == nil {
		c.items = make(map[string]cachedFirstUserMessage)
	}
	if _, exists := c.items[sess.ID]; !exists && len(c.items) == firstUserMessageCacheLimit {
		for id := range c.items {
			delete(c.items, id)
			break
		}
	}
	c.items[sess.ID] = cachedFirstUserMessage{threadID: sess.ActiveNativeThreadID(), item: cloneTurnItem(item)}
	return true
}

func (c *firstUserMessageCache) invalidate(sessionID string) {
	c.mu.Lock()
	delete(c.items, sessionID)
	c.generation++
	c.mu.Unlock()
}

// FirstUserMessages reads the first user message on demand for each session card.
func (s *Service) FirstUserMessages(ctx context.Context, sessionIDs []string) FirstUserMessagesResult {
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	result := FirstUserMessagesResult{Items: make(map[string]*TurnItem)}
	process := sync.OnceValues(func() (*appserver.Process, error) {
		proc, _, err := s.ensureProcess(ctx)
		return proc, err
	})
	seen := make(map[string]bool)
	for _, id := range sessionIDs[:min(len(sessionIDs), FirstUserMessagesBatchLimit)] {
		if ctx.Err() != nil {
			break
		}
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		sess, proj, ok := s.store.FindSessionAny(id)
		if !ok {
			result.Items[id] = nil
			continue
		}
		cached, generation := s.firstMessages.find(sess)
		if cached != nil {
			result.Items[id] = cached
			continue
		}

		var item *TurnItem
		switch {
		case sess.EffectiveEngine() == EngineAntigravity:
			item = s.firstAntigravityUserMessage(sess)
		case sess.ActiveNativeThreadID() != "":
			proc, err := process()
			if err != nil {
				continue
			}
			item, err = s.firstCodexUserMessage(ctx, proc, sess, proj)
			if err != nil {
				continue
			}
		}
		if item == nil {
			if sess.Status != "running" {
				result.Items[id] = nil
			}
			continue
		}
		preview := s.projectFirstUserMessage(sess, *item)
		if s.firstMessages.cache(sess, preview, generation) {
			result.Items[id] = &preview
		}
	}
	return result
}

func (s *Service) firstAntigravityUserMessage(sess Session) *TurnItem {
	history := s.loadAntigravitySessionData(sess.ID)
	tid := firstNonEmptyString(sess.ActiveNativeThreadID(), history.ThreadID)
	turns, _ := dedupeAntigravityTranscriptShadowTurns(history.Turns, tid)
	if len(turns) == 0 {
		liveTurns, liveActive := s.overlayLiveStreamOnHydrate(sess.ID, s.activeTurn(sess.ID), nil)
		if len(liveTurns) > 0 {
			turns = liveTurns
		} else if s.shouldHydrateExternalAntigravityTranscript(sess, history, liveActive, liveTurns) {
			turns = s.hydrateExternalAntigravityTranscript(tid, history.ExternalAppDataDir)
		}
	}
	sideChatForked := sess.SideChat != nil && sess.SideChat.ForkedFromParent
	for _, turn := range turns {
		if sideChatForked && !sideChatOwnsTurn(sess, turn.TurnID) {
			continue
		}
		for _, item := range turn.Items {
			if item.Kind == "user" {
				item.Text = unwrapAntigravityTranscriptUserText(item.Text)
				return &item
			}
		}
	}
	return nil
}

func (s *Service) firstCodexUserMessage(ctx context.Context, proc *appserver.Process, sess Session, proj Project) (*TurnItem, error) {
	sideChatForked := sess.SideChat != nil && sess.SideChat.ForkedFromParent
	var ownTurnIDs []string
	if sess.SideChat != nil {
		ownTurnIDs = sess.SideChat.OwnTurnIDs
	}
	if sideChatForked && len(ownTurnIDs) == 0 {
		return nil, nil
	}
	if _, err := s.ensureHistoryThread(ctx, proc, sess, proj); err != nil {
		return nil, err
	}
	tid := sess.ActiveNativeThreadID()
	if s.ProtocolProfile().UsePaginatedHydration {
		params := protocol.ThreadItemsListParams{
			ThreadID:      tid,
			Limit:         protocol.Ptr(firstUserMessagePageSize),
			SortDirection: protocol.Ptr(protocol.SortDirectionAsc),
		}
		// Start at the first owned turn of a native side chat.
		if sideChatForked && len(ownTurnIDs) > 0 {
			params.TurnID = protocol.Ptr(ownTurnIDs[0])
		}
		for page := 0; page < firstUserMessagePageLimit; page++ {
			resp, err := proc.Client.Thread.ItemsList(ctx, params)
			if err != nil {
				var rpcErr *protocol.RPCError
				if page == 0 && errors.As(err, &rpcErr) && rpcErr.Code() == -32601 {
					break // Older binaries expose history through thread/read.
				}
				return nil, err
			}
			for _, entry := range resp.Data {
				if sideChatForked && !sideChatOwnsTurn(sess, entry.TurnID) {
					continue
				}
				if item := previewCodexUserItem(entry.Item.Value); item != nil {
					return item, nil
				}
			}
			if derefString(resp.NextCursor) == "" {
				return nil, nil
			}
			if page+1 == firstUserMessagePageLimit || derefString(resp.NextCursor) == derefString(params.Cursor) {
				return nil, errors.New("first user message exceeded the page limit")
			}
			params.Cursor = resp.NextCursor
		}
	}
	resp, err := proc.Client.Thread.Read(ctx, protocol.ThreadReadParams{
		ThreadID:     tid,
		IncludeTurns: protocol.Ptr(true),
	})
	if err != nil {
		return nil, err
	}
	for _, turn := range resp.Thread.Turns {
		if sideChatForked && !sideChatOwnsTurn(sess, turn.ID) {
			continue
		}
		for _, raw := range turn.Items {
			if item := previewCodexUserItem(raw.Value); item != nil {
				return item, nil
			}
		}
	}
	return nil, nil
}

func previewCodexUserItem(raw protocol.ThreadItem) *TurnItem {
	if user, ok := raw.(*protocol.UserMessageThreadItem); ok && user != nil {
		item, _ := convertThreadItemWithLimits(user, 0, 0)
		return &item
	}
	return nil
}

func (s *Service) projectFirstUserMessage(sess Session, item TurnItem) TurnItem {
	body := StripConversationContext(item.Text, sess)
	preview := TurnItem{
		ID:              truncateUTF8Bytes(item.ID, 256),
		Kind:            "user",
		Phase:           truncateUTF8Bytes(item.Phase, 32),
		Attachments:     item.Attachments,
		Media:           append([]MediaInput(nil), item.Media...),
		Skills:          item.Skills,
		Mentions:        item.Mentions,
		DetailTruncated: item.DetailTruncated,
	}
	for i := range preview.Media {
		m := &preview.Media[i]
		if len(m.URL) < 4096 {
			continue
		}
		switch {
		case m.Kind == MediaKindImage && strings.EqualFold(m.URL[:11], "data:image/"):
			if path, ok := s.materializeInlineImage(sess.ID, "preview-user", preview.ID, m.URL); ok {
				m.Kind, m.Path, m.URL = MediaKindLocalImage, path, ""
			}
		case m.Kind == MediaKindAudio && strings.EqualFold(m.URL[:11], "data:audio/"):
			if path, ok := s.materializeFirstMessageAudio(sess.ID, preview.ID, m.URL); ok {
				m.Kind, m.Path, m.URL = MediaKindLocalAudio, path, ""
			}
		}
	}
	// Fit the attachment metadata first, then spend the remaining budget on
	// complete references and prose in the prompt.
	textFieldOverhead := len(`,"text":""`) + len(`,"detail_truncated":true`)
	for {
		data, _ := json.Marshal(preview)
		textBudget := firstUserMessageJSONLimit - len(data) - textFieldOverhead
		if textBudget >= 0 {
			text, clipped := promptref.Preview(body, firstUserMessageTextLimit, textBudget)
			preview.Text = text
			preview.DetailTruncated = preview.DetailTruncated || clipped
			return preview
		}
		preview.DetailTruncated = true
		switch {
		case len(preview.Attachments) > 0:
			preview.Attachments = append([]string(nil), preview.Attachments[:len(preview.Attachments)/2]...)
		case len(preview.Media) > 0:
			preview.Media = append([]MediaInput(nil), preview.Media[:len(preview.Media)/2]...)
		case len(preview.Mentions) > 0:
			preview.Mentions = append([]MentionInput(nil), preview.Mentions[:len(preview.Mentions)/2]...)
		default:
			preview.Skills = append([]SkillInput(nil), preview.Skills[:len(preview.Skills)/2]...)
		}
	}
}

func (s *Service) materializeFirstMessageAudio(sessionID, itemID, uri string) (string, bool) {
	header, payload, found := strings.Cut(uri, ",")
	if !found || !strings.HasSuffix(strings.ToLower(header), ";base64") {
		return "", false
	}
	format, _, _ := strings.Cut(strings.ToLower(header[len("data:audio/"):]), ";")
	var ext string
	switch format {
	case "wav", "wave", "x-wav", "vnd.wave":
		ext = ".wav"
	case "mpeg", "mp3", "x-mp3":
		ext = ".mp3"
	case "mp4", "m4a", "x-m4a":
		ext = ".m4a"
	case "aac", "ogg", "flac", "webm", "opus":
		ext = "." + format
	default:
		return "", false
	}
	data, err := base64.StdEncoding.DecodeString(payload)
	if err != nil {
		data, err = base64.RawStdEncoding.DecodeString(payload)
		if err != nil {
			return "", false
		}
	}
	return s.storeSessionMedia(sessionID, "preview-user", itemID, ext, data)
}
