package toolcards

import (
	"context"
	"io"
	"net/http"
	"time"

	"github.com/egoist/mygo/ui/markdown"
	"kong/internal/agentproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
	"kong/locales"
)

// Host is what the cards need of the app.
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

	CardColors(p kit.Palette, tones kit.AgentTones) kit.CardPalette
	MonoFontFamily() string
	ScaledCardMonoFont(base float32) float32

	// HoldCard keeps a card where it is on the screen while it opens or closes.
	HoldCard(blockID string)

	CardMarkdownOptions(args MarkdownOptsArgs) *markdown.Options
	PrepareTraceStepCard(args TraceStepCardArgs) (CardPrep, bool)
	ResolveMediaCandidates(raw, baseDir string, remote bool, extOK func(string) bool) []string

	OpenFilePreviewFromBlock(blockID, projectRoot string, target kit.FilePreviewTarget)
	OpenImagePreviewFromThumb(label string, thumb *ThumbEntry)
	// OpenImagePreviewSet previews images[index] of the images of one card.
	OpenImagePreviewSet(images []PreviewImage, index int)
	OpenVideoPreview(title, path, blockID, baseDir string)
	PreviewMedia(blockID, projectRoot string, m agentproto.MediaInput, label string)
	MediaDisplayName(tx locales.Messages, m agentproto.MediaInput) string
	ActionBlockedToast(title, detail string)
}

// SessionView is what a session keeps of its cards: which are open, and the
// output that is still to come from its computer.
type SessionView interface {
	IsToolFullExpanded(itemKey, itemID string) bool
	SetToolFullExpanded(itemKey, itemID string, expanded bool)
	IsToolExpanded(itemKey, itemID string) bool
	SetToolExpanded(itemKey, itemID string, expanded bool)
	// ToolCard is the state of the card itemKey in this pane.
	ToolCard(itemKey string) *CardState
	PullItemDetail(sessionID, turnID, itemID string)
	RenderItemPullStatus(args PullStatusArgs)
	IsMergedGoalCompleted(blockID, itemID string) bool
}

// Controller draws the cards and keeps the small pictures of all chats.
type Controller struct {
	host   Host
	thumbs map[string]*ThumbEntry
	// noCopyAt is when a picture of a computer that is away was last found to
	// have no copy here, so that drawing does not ask the disk every time.
	noCopyAt map[string]time.Time
	found    map[string]foundCount
	// webClient downloads web pictures in place of http.DefaultClient.
	webClient *http.Client
}

// NewController returns the cards of the app behind host.
func NewController(host Host) *Controller {
	return &Controller{
		host:     host,
		thumbs:   make(map[string]*ThumbEntry),
		noCopyAt: make(map[string]time.Time),
		found:    make(map[string]foundCount),
	}
}

// foundCount is how much was found in output.
type foundCount struct {
	kind, output string
	n            int
}

// maxFoundCounts bounds them well above the steps on a screen; they start over
// when it is reached.
const maxFoundCounts = 512

// FoundCount says how many lines a search matched or how many entries a
// listing has. An output that was left out came with its count.
func (ctrl *Controller) FoundCount(item Item) int {
	if item.Output == "" {
		return item.FoundCount
	}
	if ctrl == nil {
		return agentproto.FoundCount(item.Actions, item.Output)
	}
	kind, key := agentproto.CommandStepKind(item.Actions), item.key()
	at, ok := ctrl.found[key]
	if ok && at.kind == kind && at.output == item.Output {
		return at.n
	}
	if len(ctrl.found) >= maxFoundCounts {
		clear(ctrl.found)
	}
	at = foundCount{kind, item.Output, agentproto.FoundCount(item.Actions, item.Output)}
	ctrl.found[key] = at
	return at.n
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
