package markdown

import (
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"kong/locales"
)

// Controller owns shared interactive Markdown behavior for chat and preview views:
// shell code-block run buttons, rich inline tokens, and inline media cards/playback.
type Controller struct {
	host        Host
	InlineVideo InlineVideoState
	inlineStats map[string]inlineMediaStat
}

// New constructs a Markdown Controller backed by host.
func New(host Host) *Controller {
	return &Controller{host: host}
}

// InlineVideoState holds the single active inline Markdown video player.
type InlineVideoState struct {
	Key     string
	Path    string
	ModTime time.Time
	Player  *ui.VideoPlayer
	Muted   bool
	Loop    bool
	ErrMsg  string
}

// MediaKind identifies the classified media type of a Markdown image/media destination.
type MediaKind uint8

const (
	MediaNone MediaKind = iota
	MediaVideo
	MediaAudio
	MediaImage
)

// Tones carries resolved foreground, card, and popover colors for Markdown tokens and cards.
type Tones struct {
	Secondary     s.Color
	Tertiary      s.Color
	CardBg        s.Color
	CardBorder    s.Color
	PopoverBg     s.Color
	PopoverBorder s.Color
}

// ImageThumb is what is known of an inline image: the zero one is of an address
// that Kong does not load, of which only the name shows.
type ImageThumb struct {
	Src     ui.ImageSource
	OK      bool
	Loading bool
	Failure kit.ImageFailure
	Raw     any
}

// PreviewImage is one image of a document, which its preview can move to.
type PreviewImage struct {
	Label string
	Load  func() ImageThumb
}

// VideoPreviewRequest describes an inline video handover to the modal lightbox player.
type VideoPreviewRequest struct {
	Title      string
	Path       string
	ModTime    time.Time
	Size       int64
	BlockID    string
	BaseDir    string
	Borrowed   *ui.VideoPlayer
	FromInline bool
}

// Host provides application state and sibling UI navigation callbacks needed by
// Markdown widgets without importing sibling internal/ui packages.
type Host interface {
	Tx() locales.Messages
	Language() string
	Viewport() kit.ViewportProfile
	RuntimeReady() bool
	InvalidateAllWindows()
	ThemePalette(dark bool, base kit.Palette) kit.Palette
	ChatTones(t *ui.Theme, p kit.Palette) Tones
	MonoFontFamily() string
	ScaledCardMonoFont(base float32) float32
	QueueToast(kind, title, body string)

	NormalizeServerID(serverID string) string
	CanOpenInLocalHostShell(serverID string) bool
	StageCommandInWorkspaceTerminal(sourceBlockID, rawCommand string) string

	LoadMarkdownImage(serverID, baseDir, rawDest string) ImageThumb
	RetryMarkdownImage(serverID, baseDir, rawDest string)
	// LoadWebPicture loads the picture at an https address, and
	// RetryWebPicture asks again for one that failed.
	LoadWebPicture(address string) ImageThumb
	RetryWebPicture(address string)
	// OpenImagePreview previews images[index] of the images of a document.
	OpenImagePreview(images []PreviewImage, index int)
	OpenVideoPreview(req VideoPreviewRequest)
	IsVideoPlayerInLightbox(player *ui.VideoPlayer) bool
	DetachInlineVideoIfBorrowed(player *ui.VideoPlayer)
	OpenFilePreviewFromBlock(blockID, baseDir, path, serverID string)

	PauseExplorerVideoPreviews()
	StopAudioPlayback()
	ResolvedAudioSource(serverID, source string) string
	RemoteAudioLoading(serverID, source string) bool
	AudioPlaybackState(source string) (active, playing bool, pos, dur time.Duration)
	AudioDurationMeta(source string) time.Duration
	ToggleAudioPlaybackForServer(serverID, source string)
	SeekAudioPlayback(frac float64)
}
