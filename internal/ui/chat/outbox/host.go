package outbox

import (
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"

	"github.com/egoist/mygo/ui"
)

const localServerID = "local"

// Entry represents a durably persisted offline composer message queued for a session.
type Entry struct {
	ID              string                    `json:"id"`
	GatewayHostID   string                    `json:"gatewayHostId,omitempty"`
	SessionID       string                    `json:"sessionId"`
	ServerID        string                    `json:"serverId"`
	BlockID         string                    `json:"blockId,omitempty"`
	Prompt          string                    `json:"prompt"`
	ClientMessageID string                    `json:"clientMessageId,omitempty"`
	Engine          string                    `json:"engine,omitempty"`
	Model           string                    `json:"model,omitempty"`
	Effort          string                    `json:"effort,omitempty"`
	SandboxMode     string                    `json:"sandboxMode,omitempty"`
	ServiceTier     string                    `json:"serviceTier,omitempty"`
	Attachments     []string                  `json:"attachments,omitempty"`
	Media           []agentproto.MediaInput   `json:"media,omitempty"`
	Skills          []agentproto.SkillInput   `json:"skills,omitempty"`
	Mentions        []agentproto.MentionInput `json:"mentions,omitempty"`
	CreatedAtMs     int64                     `json:"createdAtMs"`
	State           string                    `json:"state"`
	LastError       string                    `json:"lastError,omitempty"`
	Attempts        int                       `json:"attempts,omitempty"`
	SkipTranslation bool                      `json:"skipTranslation,omitempty"`
}

// EnqueueRequest captures the turn payload when queueing an offline message.
type EnqueueRequest struct {
	SessionID       string
	BlockID         string
	Prompt          string
	ClientMessageID string
	Engine          string
	Model           string
	Effort          string
	SandboxMode     string
	ServiceTier     string
	Attachments     []string
	Media           []agentproto.MediaInput
	Skills          []agentproto.SkillInput
	Mentions        []agentproto.MentionInput
	SkipTranslation bool
}

// RenderOpts configures timeline outbox rendering.
type RenderOpts struct {
	Palette        kit.Palette
	SecondaryColor ui.Color
	Tx             locales.Messages
	BlockID        string
	SessionID      string
	// RenderMarkdown draws the queued prompt with the transcript's user-message
	// Markdown style. When nil, the bubble falls back to plain text.
	RenderMarkdown func(c *ui.Context, src string, tone ui.Color) ui.Element
	// RenderBody draws the full user bubble body (inline chips, citation cards,
	// and deduplicated media). When set and returning true, fallback chips are skipped.
	RenderBody func(c *ui.Context, body ui.Element, item Entry) bool
	// RenderSpeaker, when set, puts the message next to the picture of the user.
	RenderSpeaker func(c *ui.Context, message func())
}

// Host provides platform, draft-restore, dispatch, and styling hooks for outbox items.
type Host interface {
	IsDesktopPlatform() bool
	RuntimeReady() bool
	AgentStateDir() string
	ActiveGatewayHostID() string
	MatchesGatewayHostID(saved string) bool
	HasControlBackendFor(serverID string) bool
	BumpSessionContentSeq(sessionID string)
	InvalidateAllWindows()
	RestoreDraftToBlock(blockID, prompt string, atts []string, media []agentproto.MediaInput, skills []agentproto.SkillInput, mentions []agentproto.MentionInput)
	DispatchEntry(entry Entry, onResult func(error))
	// DeliveredClientMessage reports whether the server's copy of the user
	// message clientMessageID is already in the session's timeline.
	DeliveredClientMessage(sessionID, clientMessageID string) bool
	TranslationEnabledFor(sessionID, engine string) bool
	IsTranslationError(err error) bool
	FormatError(err error) string
	ContentFontSize() float32
	ProseLineHeight() float32
	MotionDisabled(c *ui.Context) bool
	TouchControlSize(c *ui.Context, minPx float32) float32
	TouchHapticLight(c *ui.Context)
	TouchHapticSelection(c *ui.Context)
	IsAudioPath(path string) bool
	FileIcon(path string) kit.IconRef
	OptimisticMediaLabel(trimmed string, media []agentproto.MediaInput, atts []string) string
}
