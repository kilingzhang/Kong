package agentproto

import (
	"encoding/json"
	"strings"
)

// ExitCodeExtensionUnsubscribe matches Artideck cmd-comment-watch.cjs UNSUBSCRIBE_EXIT_CODE (10),
// instructing external comment/event watchers to unsubscribe and terminate cleanly when the
// target Kong session has been archived, deleted, or closed (e.g. burned fleeting sidechat).
const ExitCodeExtensionUnsubscribe = 10

// Canonical TurnItem kinds and SessionEvent types emitted by extension bundles.
const (
	TurnItemKindExtensionArtifact = "extension_artifact"
	TurnItemKindExtensionEvent    = "extension_event"

	SessionEventArtifactNotified = "extension_artifact_notified"
	SessionEventExtensionEvent   = "extension_event_delivered"
	SessionEventExtensionOverlay = "extension_overlay_updated"
)

// TranslationPhrase holds one reusable English expression extracted from a reply.
type TranslationPhrase struct {
	Expression string `json:"expression"`
	Meaning    string `json:"meaning"`
	Example    string `json:"example"`
}

// TurnItemOverlay stores non-polluting display metadata attached to a TurnItem by a Kong-layer plugin
// (for example, user prompt original text or assistant bilingual translation). Overlays are strictly
// presentation data and are never sent back into agent conversation history.
type TurnItemOverlay struct {
	PluginID     string              `json:"plugin_id"`
	Kind         string              `json:"kind"`   // "user_translation" | "assistant_translation"
	Status       string              `json:"status"` // "translating" | "ready" | "error"
	SourceLang   string              `json:"source_lang,omitempty"`
	TargetLang   string              `json:"target_lang,omitempty"`
	OriginalText string              `json:"original_text,omitempty"`
	Translated   string              `json:"translated_text,omitempty"`
	ReadingText  string              `json:"reading_text,omitempty"`
	Phrases      []TranslationPhrase `json:"phrases,omitempty"`
	Error        string              `json:"error,omitempty"`
	ProviderKey  string              `json:"provider_key,omitempty"`
	UpdatedAtMs  int64               `json:"updated_at_ms,omitempty"`
}

// Clone returns a deep copy of TurnItemOverlay.
func (o *TurnItemOverlay) Clone() *TurnItemOverlay {
	if o == nil {
		return nil
	}
	cp := *o
	if len(o.Phrases) > 0 {
		cp.Phrases = append([]TranslationPhrase(nil), o.Phrases...)
	}
	return &cp
}

// CloneOverlayMap returns a deep copy of an overlay map.
func CloneOverlayMap(src map[string]*TurnItemOverlay) map[string]*TurnItemOverlay {
	if len(src) == 0 {
		return nil
	}
	dst := make(map[string]*TurnItemOverlay, len(src))
	for k, v := range src {
		if v != nil {
			dst[k] = v.Clone()
		}
	}
	return dst
}

// ArtifactCardMeta represents an interactive artifact card rendered inline in a session timeline.
// By default (open_mode = "timeline_card_only"), creating or updating an artifact appends or updates
// this card without stealing focus or launching an external browser; clicking opens the WebView preview.
type ArtifactCardMeta struct {
	ID           string                   `json:"id"`
	PluginID     string                   `json:"plugin_id"`
	PluginName   string                   `json:"plugin_name,omitempty"`
	Kind         string                   `json:"kind"` // "artboard" | "document" | "whiteboard" | "html" | "slides" | "verify" | "storyboard" | "preview" | "library"
	Slug         string                   `json:"slug"`
	Title        string                   `json:"title,omitempty"`
	Summary      string                   `json:"summary,omitempty"`
	Status       string                   `json:"status,omitempty"` // "ready" | "review_requested" | "commented" | "submitted" | "approved" | "rejected"
	ProjectID    string                   `json:"project_id,omitempty"`
	SessionID    string                   `json:"session_id,omitempty"`
	ProjectRoot  string                   `json:"project_root,omitempty"`
	ArtifactPath string                   `json:"artifact_path,omitempty"`
	PreviewRoute string                   `json:"preview_route,omitempty"` // e.g. "/ext/artideck/hub/..."
	BoardRoute   string                   `json:"board_route,omitempty"`   // e.g. "/ext/artideck/board/..."
	UnreadCount  int                      `json:"unread_count,omitempty"`
	Round        int                      `json:"round,omitempty"`
	Verdict      string                   `json:"verdict,omitempty"`
	CreatedAtMs  int64                    `json:"created_at_ms,omitempty"`
	UpdatedAtMs  int64                    `json:"updated_at_ms,omitempty"`
	OpaqueID     string                   `json:"opaque_id,omitempty"` // Artideck's alternate artifact URL identifier.
	Feedback     *ArtifactFeedbackReceipt `json:"feedback,omitempty"`
}

// ArtifactFeedbackReceipt describes an explicit Artideck review submission.
type ArtifactFeedbackReceipt struct {
	EventID       string `json:"event_id"`
	EventType     string `json:"event_type"`
	SubmissionID  string `json:"submission_id,omitempty"`
	RoundID       string `json:"round_id,omitempty"`
	Summary       string `json:"summary,omitempty"`
	Count         int    `json:"count,omitempty"`
	SubmittedAtMs int64  `json:"submitted_at_ms"`
}

// MatchesWithdrawal reports whether the watcher has withdrawn this review.
func (r *ArtifactFeedbackReceipt) MatchesWithdrawal(withdrawal *ArtifactFeedbackReceipt) bool {
	if r == nil || withdrawal == nil || r.EventType != withdrawal.EventType || r.RoundID != withdrawal.RoundID {
		return false
	}
	return withdrawal.SubmissionID == "" || r.SubmissionID == withdrawal.SubmissionID
}

// Clone returns a deep copy of ArtifactCardMeta.
func (a *ArtifactCardMeta) Clone() *ArtifactCardMeta {
	if a == nil {
		return nil
	}
	cp := *a
	if a.Feedback != nil {
		feedback := *a.Feedback
		cp.Feedback = &feedback
	}
	return &cp
}

// ExtensionEventMeta describes a structured automated trigger notice card delivered by an extension
// (such as Artideck comment/choice/answer submissions), rendered in chronological timeline order.
type ExtensionEventMeta struct {
	EventID            string                   `json:"event_id"`
	PluginID           string                   `json:"plugin_id"`
	PluginName         string                   `json:"plugin_name,omitempty"`
	EventType          string                   `json:"event_type"` // e.g. "ryugi-comments" | "ryugi-choices" | "ryugi-answers"
	Title              string                   `json:"title"`
	Body               string                   `json:"body,omitempty"`
	DisplaySummary     string                   `json:"display_summary,omitempty"`
	SessionID          string                   `json:"session_id,omitempty"`
	Artifact           *ArtifactCardMeta        `json:"artifact,omitempty"`
	Withdrawal         *ArtifactFeedbackReceipt `json:"withdrawal,omitempty"`
	ReceiptToken       string                   `json:"receipt_token,omitempty"`
	HandlerAttribution string                   `json:"handler_attribution,omitempty"`
	CreatedAtMs        int64                    `json:"created_at_ms,omitempty"`
}

// Clone returns a deep copy of ExtensionEventMeta.
func (e *ExtensionEventMeta) Clone() *ExtensionEventMeta {
	if e == nil {
		return nil
	}
	cp := *e
	cp.Artifact = e.Artifact.Clone()
	if e.Withdrawal != nil {
		withdrawal := *e.Withdrawal
		cp.Withdrawal = &withdrawal
	}
	return &cp
}

// ExtensionInboxItem persists a pending external review/comment event in a session's inbox
// so events arriving while a Swarm or standard turn is busy are never dropped.
type ExtensionInboxItem struct {
	ID               string            `json:"id"`
	EventID          string            `json:"event_id"`
	PluginID         string            `json:"plugin_id"`
	SessionID        string            `json:"session_id"`
	ProjectRoot      string            `json:"project_root,omitempty"`
	ArtifactSlug     string            `json:"artifact_slug,omitempty"`
	EventType        string            `json:"event_type"`
	Title            string            `json:"title"`
	WakeMessage      string            `json:"wake_message"`
	DeliveryMode     string            `json:"delivery_mode,omitempty"` // "queue" | "steer" | "notify_only"
	ReceiptToken     string            `json:"receipt_token,omitempty"`
	Artifact         *ArtifactCardMeta `json:"artifact,omitempty"`
	RawPayload       json.RawMessage   `json:"raw_payload,omitempty"`
	CreatedAtMs      int64             `json:"created_at_ms"`
	ConsumedAtMs     *int64            `json:"consumed_at_ms,omitempty"`
	DeferUntilSubmit bool              `json:"defer_until_submit,omitempty"`
}

// DeliverExtensionEventInput accepts both Kong's canonical extension event fields and
// Artideck cmd-comment-watch.cjs Protocol v1 JSON stdin payloads.
type DeliverExtensionEventInput struct {
	// Artideck Protocol v1 fields (cmd-comment-watch.cjs stdin)
	Protocol    int             `json:"protocol,omitempty"`
	Host        string          `json:"host,omitempty"`
	Session     string          `json:"session,omitempty"`
	Project     string          `json:"project,omitempty"`
	Artifact    string          `json:"artifact,omitempty"`
	Type        string          `json:"type,omitempty"`
	WakeMessage string          `json:"wakeMessage,omitempty"`
	Event       json.RawMessage `json:"event,omitempty"`

	// Canonical Kong extension delivery fields
	PluginID         string            `json:"plugin_id,omitempty"`
	SessionID        string            `json:"session_id,omitempty"`
	ProviderThreadID string            `json:"provider_thread_id,omitempty"`
	EventID          string            `json:"event_id,omitempty"`
	EventType        string            `json:"event_type,omitempty"`
	Title            string            `json:"title,omitempty"`
	Body             string            `json:"body,omitempty"`
	DisplaySummary   string            `json:"display_summary,omitempty"`
	DeliveryMode     string            `json:"delivery_mode,omitempty"` // "wake_or_queue" | "steer_if_busy" | "notify_only"
	ReceiptToken     string            `json:"receipt_token,omitempty"`
	ArtifactRef      *ArtifactCardMeta `json:"artifact_ref,omitempty"`
}

// NormalizedSessionID returns the target session ID across Protocol v1 and Kong fields.
func (in DeliverExtensionEventInput) NormalizedSessionID() string {
	if s := strings.TrimSpace(in.SessionID); s != "" {
		return s
	}
	return strings.TrimSpace(in.Session)
}

// NormalizedEventType returns the event type across Protocol v1 and Kong fields.
func (in DeliverExtensionEventInput) NormalizedEventType() string {
	if t := strings.TrimSpace(in.EventType); t != "" {
		return t
	}
	if t := strings.TrimSpace(in.Type); t != "" {
		return t
	}
	return "artifact_event"
}

// NormalizedBody returns the human-readable review summary to wrap for the session.
func (in DeliverExtensionEventInput) NormalizedBody() string {
	if b := strings.TrimSpace(in.Body); b != "" {
		return b
	}
	return strings.TrimSpace(in.WakeMessage)
}

// DeliverExtensionEventOutput reports the result of delivering an extension event to a session.
type DeliverExtensionEventOutput struct {
	Delivered     bool   `json:"delivered"`
	Queued        bool   `json:"queued,omitempty"`
	Deduplicated  bool   `json:"deduplicated,omitempty"`
	RateLimited   bool   `json:"rate_limited,omitempty"`
	SessionClosed bool   `json:"session_closed,omitempty"`
	Unsubscribe   bool   `json:"unsubscribe,omitempty"`
	Receipt       string `json:"receipt,omitempty"`
	SessionID     string `json:"session_id,omitempty"`
}

// NotifyArtifactInput registers or updates an interactive artifact card in a session timeline
// and optionally requests user review (forwarding to Dispatcher when Leave Mode is active).
type NotifyArtifactInput struct {
	PluginID         string           `json:"plugin_id"`
	SessionID        string           `json:"session_id,omitempty"`
	ProviderThreadID string           `json:"provider_thread_id,omitempty"`
	ProjectRoot      string           `json:"project_root,omitempty"`
	RequestReview    bool             `json:"request_review,omitempty"`
	Artifact         ArtifactCardMeta `json:"artifact"`
}

// NotifyArtifactOutput reports the created/updated timeline card and resolved session ID.
type NotifyArtifactOutput struct {
	Recorded  bool             `json:"recorded"`
	SessionID string           `json:"session_id,omitempty"`
	ItemID    string           `json:"item_id,omitempty"`
	OpenMode  string           `json:"open_mode,omitempty"`
	Artifact  ArtifactCardMeta `json:"artifact"`
}

// ResolveSessionContextInput resolves an unambiguous active session for a workspace path
// when an extension CLI is invoked without an explicit --session / KONG_SESSION_ID.
type ResolveSessionContextInput struct {
	Cwd string `json:"cwd"`
}

// ResolveSessionContextOutput returns either the sole active session or an explicit ambiguity list.
type ResolveSessionContextOutput struct {
	Resolved          bool     `json:"resolved"`
	Ambiguous         bool     `json:"ambiguous,omitempty"`
	SessionID         string   `json:"session_id,omitempty"`
	ProjectID         string   `json:"project_id,omitempty"`
	ProjectRoot       string   `json:"project_root,omitempty"`
	CandidateSessions []string `json:"candidate_sessions,omitempty"`
}
