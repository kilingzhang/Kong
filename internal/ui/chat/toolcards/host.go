package toolcards

import (
	"context"
	"io"
	"net/http"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"kong/internal/agentproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
	"kong/locales"
)

// Host provides app shell, gateway, markdown, preview, and pane-scroll services to tool cards.
type Host interface {
	BlockSessionID(blockID string) string
	// FilesServerID returns the computer with the folder that a pane's chat works
	// in, and FileServerID the one that has a file the chat names.
	FilesServerID(blockID string) string
	FileServerID(blockID, path string) string
	UsesGatewayFS(serverID string) bool
	CanOpenInLocalHostShell(serverID string) bool
	HasControlBackendFor(serverID string) bool
	ReadNodeImage(ctx context.Context, serverID string, ask kongrpc.ImageAsk, dst io.Writer) (meta kongrpc.ImagePreviewMeta, unsupported bool, err error)
	ReadNodeFileBytes(ctx context.Context, serverID, path string, maxBytes int64) (raw []byte, totalSize int64, truncated bool, err error)
	// KeptNodeImage is the picture as this device last got it.
	KeptNodeImage(serverID string, ask kongrpc.ImageAsk) (content []byte, meta kongrpc.ImagePreviewMeta, ok bool)
	RemoteMediaStreamURL(serverID, remotePath string) string
	CachedFileExistsForServer(serverID, path string) (exists bool, pending bool)
	RuntimeReady() bool
	InvalidateAllWindows()

	CardColors(t *ui.Theme, p kit.Palette, tones kit.AgentTones) kit.CardPalette
	MonoFontFamily() string
	ScaledCardMonoFont(base float32) float32
	MotionDisabled(c *ui.Context) bool
	ScrollGlideAnim() ui.Animation
	AgentProgress(el ui.Element, key string, active bool, c *ui.Context) float32
	TouchHapticSelection(c *ui.Context)

	TrackDisclosureAnchor(blockID, anchorKey string, el ui.Element)
	ArmDisclosureAnchor(blockID, anchorKey string, el ui.Element, disableMotion bool)
	SetDisclosureAnimating(blockID string)
	HoldScrollFrames(blockID string, frames int)

	CardMarkdownOptions(c *ui.Context, args MarkdownOptsArgs) *markdown.Options
	PrepareTraceStepCard(c *ui.Context, args TraceStepCardArgs) (CardPrep, bool)
	ResolveMediaCandidates(raw, baseDir string, remote bool, extOK func(string) bool) []string

	OpenFilePreviewFromBlock(blockID, projectRoot string, target kit.FilePreviewTarget)
	OpenImagePreviewFromThumb(label string, thumb *ThumbEntry)
	// OpenImagePreviewSet previews images[index] of the images of one card.
	OpenImagePreviewSet(images []PreviewImage, index int)
	OpenVideoPreview(title, path, blockID, baseDir string)
	PreviewMedia(blockID, projectRoot string, m agentproto.MediaInput, label string)
	MediaDisplayName(tx locales.Messages, m agentproto.MediaInput) string
	ActionBlockedToast(title, detail string)

	ResolveSchedulerEventCopy(tx locales.Messages, meta *agentproto.SchedulerEventMeta, title, detail string) (string, string)
	ParseGoalCompletedDetail(raw string) (summary, evidence string, ok bool)
}

// SessionView exposes per-session disclosure, scroll, copy, and detail-pull state.
type SessionView interface {
	IsToolFullExpanded(itemKey, itemID string) bool
	SetToolFullExpanded(itemKey, itemID string, expanded bool)
	IsToolExpanded(itemKey, itemID string) bool
	SetToolExpanded(itemKey, itemID string, expanded bool)
	ToolScrollState(key string) *ui.ScrollState
	PeekToolScrollState(key string) *ui.ScrollState
	ToolCompactHeight(key string) float32
	SetToolCompactHeight(key string, h float32)
	CloseToolNavsForItem(key string)
	ToolNavOpenPtr(navKey string) *bool
	ToggleToolNav(navKey string)
	ToolSectionOffset(itemID string, idx int) float32
	SetToolSectionOffsets(itemID string, offsets []float32)
	CopiedToolState() (key string, at time.Time)
	SetCopiedToolState(key string, at time.Time)
	BumpDisclosureExpandSeq()
	PullItemDetail(sessionID, turnID, itemID string)
	RenderItemPullStatus(c *ui.Context, args PullStatusArgs)
	IsMergedGoalCompleted(blockID, itemID string) bool
}

// Controller owns tool-card rendering and the shared image thumbnail cache.
type Controller struct {
	host   Host
	thumbs map[string]*ThumbEntry
	// noCopyAt is when a picture of a computer that is away was last found to
	// have no copy here, so that drawing does not ask the disk on every frame.
	noCopyAt map[string]time.Time
	memo     *toolCardMemo
	// webClient downloads web pictures in place of http.DefaultClient.
	webClient *http.Client
}

// NewController constructs a toolcards controller backed by host.
func NewController(host Host) *Controller {
	return &Controller{
		host:     host,
		thumbs:   make(map[string]*ThumbEntry),
		noCopyAt: make(map[string]time.Time),
		memo:     newToolCardMemo(),
	}
}

// ThumbCache returns the controller's in-memory image thumbnail map.
func (ctrl *Controller) ThumbCache() map[string]*ThumbEntry {
	if ctrl == nil {
		return nil
	}
	if ctrl.thumbs == nil {
		ctrl.thumbs = make(map[string]*ThumbEntry)
	}
	return ctrl.thumbs
}

// SeedThumb inserts entry into the in-memory thumbnail cache under all non-empty keys.
func (ctrl *Controller) SeedThumb(keys []string, entry *ThumbEntry) {
	if ctrl == nil || entry == nil {
		return
	}
	if ctrl.thumbs == nil {
		ctrl.thumbs = make(map[string]*ThumbEntry)
	}
	if entry.LastUsedAt.IsZero() {
		entry.LastUsedAt = time.Now()
	}
	for _, k := range keys {
		if k == "" {
			continue
		}
		if _, exists := ctrl.thumbs[k]; !exists {
			ctrl.evictImageThumbCacheIfNeeded()
		}
		ctrl.thumbs[k] = entry
	}
}
