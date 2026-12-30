package toolcards

import (
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

const (
	// ScrollMaxHeight caps expandable scrollable tool-card bodies.
	ScrollMaxHeight = float32(240)
	// FullMaxHeadLines caps leading lines in expanded tool cards.
	FullMaxHeadLines = 900
	// FullMaxTailLines caps trailing lines in expanded tool cards.
	FullMaxTailLines = 100
	// FullDiffBudget caps rendered diff rows in expanded file_change cards.
	FullDiffBudget = 1000

	maxThumbCacheEntries              = 64
	imageThumbRevalidateLocalTTL      = 1 * time.Second
	imageNoCopyRecheck                = 2 * time.Second
	imageThumbRevalidateRemoteOKTTL   = 5 * time.Minute
	imageThumbRevalidateRemoteFailTTL = 10 * time.Second
	imageThumbRevalidateRemoteMaxTTL  = 5 * time.Minute
	remoteImageFetchMaxConcurrent     = 6
)

// Item carries the tool-card projection of a timeline render item.
type Item struct {
	ItemKey            string
	ID                 string
	TurnID             string
	Kind               string
	Source             string
	Text               string
	Command            string
	Cwd                string
	Output             string
	ExitCode           *int32
	Actions            []agentproto.CommandActionMeta
	Changes            []agentproto.FileChangeMeta
	Query              string
	Status             string
	Completed          bool
	Media              []agentproto.MediaInput
	Subagents          []agentproto.SubagentStateMeta
	SchedulerEvent     *agentproto.SchedulerEventMeta
	ApprovalOutcome    string
	HandlerAttribution string
	DetailTruncated    bool
	FoundCount         int
}

// CardAction describes a floating open or copy button on a tool card.
type CardAction struct {
	Kind    string // "open" | "copy"
	Key     string
	Label   string
	Tooltip string
	Payload string
	OnOpen  func()
}

// CardPrep holds the prepared header, body renderer, and disclosure metadata of a tool card.
type CardPrep struct {
	HasMore      bool
	HiddenLines  int
	StickyTop    bool
	ScrollAlways bool
	Actions      []CardAction
	RenderHeader func()
	RenderBody   func(expandedView bool)
}

// LineWindow describes a compacted head/tail line slice with hidden count.
type LineWindow struct {
	HeadEnd     int
	TailStart   int
	HiddenCount int
}

// CardArgs configures rendering of a single tool card.
type CardArgs struct {
	T           *ui.Theme
	P           kit.Palette
	Tones       kit.AgentTones
	Tx          locales.Messages
	TraceMdOpts *markdown.Options
	BlockID     string
	Session     SessionView
	ProjectRoot string
	Item        *Item
	Image       *ImageView
}

// SchedulerEventCardArgs configures rendering of a chronological scheduler/goal milestone card.
type SchedulerEventCardArgs struct {
	T             *ui.Theme
	P             kit.Palette
	Tones         kit.AgentTones
	Tx            locales.Messages
	Session       SessionView
	BlockID       string
	ProjectRoot   string
	ProseMdOpts   *markdown.Options
	PreviewMdOpts *markdown.Options
	Item          *Item
}

// MarkdownOptsArgs configures markdown options resolution for a tool card.
type MarkdownOptsArgs struct {
	T           *ui.Theme
	P           kit.Palette
	Tones       kit.AgentTones
	CardPalette kit.CardPalette
	BlockID     string
	ProjectRoot string
	Tx          locales.Messages
}

// TraceStepCardArgs configures host-provided fallback trace step card preparation.
type TraceStepCardArgs struct {
	Palette     kit.Palette
	Tones       kit.AgentTones
	CardPalette kit.CardPalette
	Tx          locales.Messages
	CardMdOpts  *markdown.Options
	BlockID     string
	ProjectRoot string
	Item        *Item
}

// PullStatusArgs configures truncated item detail pull status rendering.
type PullStatusArgs struct {
	T         *ui.Theme
	P         kit.Palette
	Tones     kit.AgentTones
	Tx        locales.Messages
	SessionID string
	Session   SessionView
	Item      *Item
	Key       string
}

// ThumbEntry caches decoded image metadata, pixel source, and revalidation timestamps.
// Note: maintains exact 6-bool cap for archlint.
type ThumbEntry struct {
	Loaded       bool
	Loading      bool
	Revalidating bool
	OK           bool
	IsPreview    bool
	HasHash      bool
	// RemoteSID and RemotePath are where the picture came from, and Tag is the
	// version of it, when it came from another computer just now.
	RemoteSID  string
	RemotePath string
	Tag        string
	// LocalPath is the file of a picture read from this device, and DataURI
	// the address that holds a picture itself.
	LocalPath string
	DataURI   string
	// WebAddress is where a picture from the web came from, and WebName the
	// file name it is saved under.
	WebAddress  string
	WebName     string
	Src         ui.ImageSource
	GIFData     []byte
	W           int
	H           int
	OrigW       int
	OrigH       int
	Size        int64
	ContentHash [32]byte
	// Failure says why the last load failed; Failures counts the loads that
	// failed in a row, which spaces out the next ones.
	Failure    kit.ImageFailure
	Failures   int
	CheckedAt  time.Time
	LastUsedAt time.Time
}

// ImageView keeps the last successful image decode bound to a timeline step element.
type ImageView struct {
	Target   kit.FilePreviewTarget
	Thumb    *ThumbEntry
	LastGood ThumbEntry
	serverID string
}

// HasThumbnail reports whether a decoded image source is ready to draw.
func (v *ImageView) HasThumbnail() bool {
	return v != nil && v.LastGood.Src != nil
}

// RemoteImage is a picture as another computer sent it.
type RemoteImage struct {
	Data []byte
	// TotalSize, OrigW and OrigH are those of the file. IsPreview says that Data
	// is a smaller version of it.
	TotalSize int64
	OrigW     int
	OrigH     int
	IsPreview bool
	// TooLarge pictures are not sent.
	TooLarge bool
	// Tag names the version, and Unchanged says that it still is the one asked
	// with, and that nothing was sent.
	Tag       string
	Unchanged bool
}

type cardPrepArgs struct {
	t            *ui.Theme
	p            kit.Palette
	tones        kit.AgentTones
	ct           kit.CardPalette
	tx           locales.Messages
	cardMdOpts   *markdown.Options
	blockID      string
	sv           SessionView
	projectRoot  string
	item         *Item
	primaryAct   *agentproto.CommandActionMeta
	image        *ImageView
	failed       bool
	cardHovered  bool
	showFullBody bool
}
