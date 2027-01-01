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
	// ScrollMaxHeight caps the body of an opened card, which scrolls from there.
	ScrollMaxHeight = float32(240)
	// shellMaxHeight caps the output of a command.
	shellMaxHeight = float32(208)
	// FullMaxHeadLines caps the first lines an opened card shows.
	FullMaxHeadLines = 900
	// FullMaxTailLines caps the last lines it shows.
	FullMaxTailLines = 100
	// FullDiffBudget caps the lines of all files of an opened change.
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

// key names an item's card among those of its session.
func (it Item) key() string {
	if it.ItemKey != "" {
		return it.ItemKey
	}
	return it.ID
}

// failed reports whether the tool ended in an error.
func (it Item) failed() bool {
	return it.Status != "interrupted" && (it.Status == "failed" || it.ExitCode != nil && *it.ExitCode != 0)
}

// CardAction is a button in the corner of a card: Open runs, or else the text
// that Copy tells is copied.
type CardAction struct {
	Label   string
	Tooltip string
	Open    func()
	Copy    func() string
}

// CardPrep is what a card of a certain kind holds.
type CardPrep struct {
	// HasMore says that the body is longer when the card is opened, by
	// HiddenLines if they were counted.
	HasMore     bool
	HiddenLines int
	// Sections says that the body of the opened card has a header for each of its
	// files, which has the buttons.
	Sections bool
	// ScrollAlways has the body scroll without being opened.
	ScrollAlways bool
	Actions      []CardAction
	RenderHeader func()
	RenderBody   func(full bool)
}

// LineWindow says which lines a card shows: those before HeadEnd and those from
// TailStart on.
type LineWindow struct {
	HeadEnd     int
	TailStart   int
	HiddenCount int
}

// CardArgs says which step a card is of. Item tells it as it is now, and Image is
// the picture the step shows, if any.
type CardArgs struct {
	P           kit.Palette
	Tones       kit.AgentTones
	Tx          locales.Messages
	BlockID     string
	ProjectRoot string
	Session     SessionView
	Item        func() Item
	Image       *ImageView
}

// CardState is what a card keeps for its user in a pane: where it is scrolled to,
// and that its text was just copied.
type CardState struct {
	scroll ui.ScrollState
	// low is how high the body is before the card is opened.
	low    ui.Signal[float32]
	copied ui.Signal[bool]
	forget func()
}

// Rest puts a card back to its start, as when its step is opened again.
func (st *CardState) Rest() { st.scroll.ScrollTo(0, 0) }

// AtRest says that nothing would be lost with the state.
func (st *CardState) AtRest() bool { return st.scroll.Y() == 0 }

// copy puts text on the clipboard and says so for a moment.
func (st *CardState) copy(text string) {
	kit.PlayTouchHapticSuccess()
	window := ui.Current()
	window.WriteClipboard(text)
	if st.forget != nil {
		st.forget()
	}
	st.copied.Set(true)
	st.forget = window.After(1500*time.Millisecond, func() { st.copied.Set(false) })
}

// SchedulerEventCardArgs says which event of a chat a card is of.
type SchedulerEventCardArgs struct {
	P           kit.Palette
	Tones       kit.AgentTones
	Tx          locales.Messages
	Session     SessionView
	BlockID     string
	ProjectRoot string
	// ProseMdOpts is for its text, and PreviewMdOpts for its title and the one line
	// of the text beside it.
	ProseMdOpts   *markdown.Options
	PreviewMdOpts *markdown.Options
	Item          func() Item
}

// MarkdownOptsArgs says which card Markdown is shown in.
type MarkdownOptsArgs struct {
	P           kit.Palette
	Tones       kit.AgentTones
	CardPalette kit.CardPalette
	Tx          locales.Messages
	BlockID     string
	ProjectRoot string
}

// TraceStepCardArgs says which step the host makes the card of, one that this
// package has none for.
type TraceStepCardArgs struct {
	MarkdownOptsArgs
	CardMdOpts *markdown.Options
	Item       Item
}

// PullStatusArgs says of which card it is shown that the rest of its output is
// being fetched.
type PullStatusArgs struct {
	P         kit.Palette
	Tones     kit.AgentTones
	Tx        locales.Messages
	SessionID string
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

// ImageView is the picture a step shows. It keeps the last one that loaded while a
// newer version is on its way.
type ImageView struct {
	Target   kit.FilePreviewTarget
	Thumb    *ThumbEntry
	LastGood ThumbEntry
	serverID string
}

// HasThumbnail reports whether there is a picture to show.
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
