package explorer

import (
	"context"
	"io"
	"net/http"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/markdown"

	"kong/internal/agentproto"
	"kong/internal/client/previewfs"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
	"kong/locales"
)

// BlockRef is the narrow view of a WorkspaceLayout block needed by Explorer and
// FilePreview rendering and controller operations.
type BlockRef struct {
	ID                   string
	Kind                 string
	ServerID             string
	ProjectID            string
	SessionID            string
	FilePath             string
	TurnDiffSessionID    string
	ExplorerRoot         string
	ExplorerSelectedPath string
	ExplorerExpanded     map[string]bool
	ExplorerShowHidden   bool
	LastBoundsH          float32
}

func (b BlockRef) DefaultServerID() string {
	if sid := kit.NormalizeServerID(b.ServerID); sid != kit.LocalServerID {
		return sid
	}
	for _, candidate := range []string{b.SessionID, b.ProjectID} {
		if sid, _ := kit.SplitServerEntityID(candidate); sid != kit.LocalServerID {
			return sid
		}
	}
	return kit.LocalServerID
}

// PreviewSnapshot exposes read-only FilePreview metadata to workspace
// navigation, pane headers, and tests without leaking internal pane structs.
type PreviewSnapshot struct {
	Path                string
	ProjectRoot         string
	ServerID            string
	TurnDiffSessionID   string
	LocalMediaPath      string
	ErrText             string
	KindName            string
	TargetLine          int
	TargetEndLine       int
	TargetCol           int
	LineCount           int
	TokenEstimate       int
	FileSize            int64
	Loading             bool
	HasDiff             bool
	ShowingDiff         bool
	SoftWrap            bool
	Truncated           bool
	MarkdownPreviewMode bool
}

type AudioMeta struct {
	Duration   time.Duration
	SampleRate int
	Channels   int
	Format     string
	SizeBytes  int64
	ModTime    int64
	Err        string
}

type VideoLightboxOpts struct {
	Title    string
	Path     string
	Size     int64
	BlockID  string
	BaseDir  string
	Borrowed *ui.VideoPlayer
	OnReturn func(muted, loop bool)
	// WaitDetail is what to say beside a wait for the video.
	WaitDetail func(tx locales.Messages) string
	// Loaded is which parts of the video are on this device.
	Loaded func() []kit.LoadedPart
}

// PictureView is a picture to show in the viewer over the window.
type PictureView struct {
	Label         string
	Src           ui.ImageSource
	Width, Height int
	Size          int64
	GIFData       []byte
	// Small says that Src is a smaller version of the picture at Path on
	// ServerID, which the viewer loads itself.
	Small          bool
	ServerID, Path string
}

type RenderExplorerOpts struct {
	Theme       *ui.Theme
	Palette     kit.Palette
	BlockID     string
	FadeContent bool
	PaneW       float32
}

type RenderPreviewOpts struct {
	Theme       *ui.Theme
	Palette     kit.Palette
	BlockID     string
	FadeContent bool
	PaneW       float32
}

type FilesystemPort interface {
	RuntimeReady() bool
	UsesGatewayFS(serverID string) bool
	HasControlBackendFor(serverID string) bool
	CanOpenInLocalHostShell(serverID string) bool
	CallServerNode(ctx context.Context, serverID, method string, in, out any) error
	PreviewNodeCaller(serverID string) previewfs.CallFunc
	PreviewNodeFS(ctx context.Context, serverID string) previewfs.FS
	ReadNodeFile(ctx context.Context, serverID string, ask kongrpc.FileAsk, dst io.Writer) (kongrpc.FileSent, error)
	// ReadNodeImage reads a small version of a picture. unsupported says that
	// the computer runs an older Kong, which makes none.
	ReadNodeImage(ctx context.Context, serverID string, ask kongrpc.ImageAsk, dst io.Writer) (meta kongrpc.ImagePreviewMeta, unsupported bool, err error)
	FetchNodeMediaToCache(ctx context.Context, file pathfmt.MediaFile) (string, error)
	RemoteMediaStreamURL(serverID, path string) string
	// RemoteVideoLook says which lighter sizes the computer that has a video
	// makes of it, and RemoteLightVideoURL where those play from. ok is false
	// when it makes none.
	RemoteVideoLook(ctx context.Context, serverID, path string) (look kongproto.VideoLook, ok bool, err error)
	RemoteLightVideoURL(serverID, path string) string
	RemoteVideoProgress(serverID, path string) VideoProgress
	ProxyNodeFile(ctx context.Context, w http.ResponseWriter, r *http.Request, serverID, remotePath string) error
	CachedPathForServer(serverID, absPath string) (pathfmt.PathStat, bool)
	EvictCodeLinkStatCache(serverID, absPath string) bool
	InvalidateCodeLinkCachesForServer(serverID string)
	CacheRemoteAudioPath(key, localPath string)
	// FileSaveItems are the ways to save a file of another computer to the
	// device in hand, none for one that is on it.
	FileSaveItems(serverID, path string) []kit.ActionSheetItem
}

type WorkspacePort interface {
	Block(blockID string) (BlockRef, bool)
	ExplorerBlocks() []BlockRef
	ServerLabel(serverID string) string
	// FileServers returns the computer that has a file which a pane names, and
	// the one to ask when it turns out not to, or "".
	FileServers(blockID, path string) (serverID, other string)
	SelectedProjectID() string
	FindProject(projectID string) (agentproto.Project, bool)
	FindSession(sessionID string) (agentproto.Session, bool)
	OpenFileInRightPanel(rpID, projectRoot string, target kit.FilePreviewTarget) bool
	// ShowOpenFileTab switches blockID's panel to the tab already showing target.
	ShowOpenFileTab(blockID, projectRoot string, target kit.FilePreviewTarget) bool
	OpenInternalBrowserURL(anchorBlockID, serverID, rawURL string) bool
	// HeldKeys are the modifier keys held, and WebLinkWorksOutside reports
	// whether an address named on serverID opens in this computer's browser.
	HeldKeys() ui.Modifiers
	WebLinkWorksOutside(serverID, rawURL string) bool
	// OpenWebRoute leases the route web views of serverID's content load
	// through; false when they load from this computer.
	OpenWebRoute(serverID string) (kit.WebRoute, bool)
	EnterPhoneThreadView()
	// EnsureRightPanel opens the Right Panel that content requested by
	// sourceBlockID lands in, and names the pane that stands for the source.
	EnsureRightPanel(sourceBlockID string) (rpID, sourceID string, ok bool)
	// OpenRightPanelExplorer shows the Files tab, rooted at rootOverride or at
	// the source's project, and returns the tab's block.
	OpenRightPanelExplorer(sourceBlockID, rootOverride, serverID string) (blockID string, ok bool)
	EnsureRightPanelSplitViewerWidth(rpID string)
	EnsureRightPanelSplitViewerWidthForPane(explorerBlockID string)
	AddRecentDocument(path string)
	SetExplorerServerID(blockID, serverID string)
	SetExplorerRoot(blockID, rootPath string)
	SetExplorerExpanded(blockID string, expanded map[string]bool)
	ToggleExplorerExpanded(blockID, path string) bool
	ToggleExplorerShowHidden(blockID string) bool
	SetExplorerSelectedPath(blockID, path string)
	RevealFileInExplorer(sourceBlockID, projectRoot, targetPath, serverID string)
	SetFilePreviewBlockMeta(blockID, serverID, filePath, turnDiffSessionID string)
	RecordWorkspaceNav()
	PostUIUpdate(fn func())
	InvalidateAllWindows()
}

type MediaAndMarkdownPort interface {
	MainWindow() *mygo.Window
	OpenImagePreview(PictureView)
	OpenVideoLightbox(opts VideoLightboxOpts)
	IsVideoLightboxPlayer(player *ui.VideoPlayer) bool
	ReleaseBorrowedVideoPlayer(player *ui.VideoPlayer)
	SwapVideoLightboxPlayer(old, player *ui.VideoPlayer)
	PauseInlineMarkdownVideo()
	ProbeAudioMeta(source string) AudioMeta
	AudioPlaybackState(source string) (active, playing bool, pos, dur time.Duration, errMsg string)
	ToggleAudioPlayback(source string)
	SeekAudioPlayback(frac float64)
	StopAudioPlayback()
	ScheduleAudioPlaybackRefresh(c *ui.Context, disableMotion bool)
	NewMarkdownImageLoader(serverID, baseDir string, remoteFS bool) func(string) (ui.ImageSource, error)
	ConfigureMarkdownRichTokens(opts *markdown.Options, getServices func() ui.Services, getTx func() locales.Messages, dark bool, p kit.Palette)
	ConfigureMarkdownCodeBlock(opts *markdown.Options, sourceBlockID string)
	ConfigureMarkdownMediaBlock(opts *markdown.Options, serverID, sourceBlockID, baseDir string, remoteFS bool, whole func() string)
	FilePreviewMarkdownMaxWidth(paneW float32) float32
	AgentChatColumnMaxWidth(canvasW float32) float32
	EstimatedCanvasWidth(c *ui.Context) float32
}

type ShellChromePort interface {
	IsDesktopPlatform() bool
	IsCompactViewport() bool
	IsPhoneWorkspace() bool
	UseTouchUI(c *ui.Context) bool
	TouchControlSize(c *ui.Context, standard float32) float32
	TouchHapticSelection(c *ui.Context)
	// AttachContextMenu opens items on a right click or a long press of el.
	AttachContextMenu(c *ui.Context, p kit.Palette, el ui.Element, key, title string, items func() []kit.ActionSheetItem)
	MotionDisabled(c *ui.Context) bool
	PillMotionDisabled(c *ui.Context) bool
	Language() string
	Tx(c *ui.Context) locales.Messages
	Msg() locales.Messages
	ThemePalette(dark bool, p kit.Palette) kit.Palette
	ChatTones(t *ui.Theme, p kit.Palette) kit.PreviewTones
	CardColors(t *ui.Theme, p kit.Palette, tones kit.PreviewTones) kit.PreviewCardColors
	AgentSurfaces(t *ui.Theme, p kit.Palette) kit.AgentSurfaceSpec
	InactivePaneSurface(t *ui.Theme, p kit.Palette) ui.Color
	UIFontFamily() string
	MonoFontFamily() string
	MonoFontFamilyPref() string
	ContentFontSize() float32
	ContentFontDelta() float32
	ScaledCardMonoFont(base float32) float32
	ProseLineHeight() float32
	QueueToast(kind, title, body string)
	AttachPanelSelectable(c *ui.Context, blockID string, source kit.TextSelectionSource, el ui.Element)
	SyncPanelEditorSelection(c *ui.Context, blockID string, source kit.TextSelectionSource, ed *editor.State, edEl ui.Element)
	CanAddToChat(blockID string) bool
	PanelSelection(blockID string) (source kit.TextSelectionSource, text string, ok bool)
	AddToChat(c *ui.Context, blockID string, source kit.TextSelectionSource, text string)
}

// DocumentTranslation is consecutive pieces of a Markdown file to translate.
type DocumentTranslation struct {
	ServerID  string
	Pieces    []string
	ToEnglish bool
	Outline   string
	// Force asks for a new translation of what is already saved.
	Force bool
}

// TranslationPort is the Phrase Translate plugin, for reading documents.
type TranslationPort interface {
	// DocumentTranslationMode reports whether the plugin is on for serverID,
	// and whether replies there read in the translation alone.
	DocumentTranslationMode(serverID string) (on, translationOnly bool)
	// TranslateDocument calls done on the UI thread with a translation for
	// each piece, "" for one that could not be translated, or with why none
	// could; not at all once ctx ended.
	TranslateDocument(ctx context.Context, req DocumentTranslation, done func(translated []string, errText string))
	// OpenTranslationSettings opens the plugin's page for serverID.
	OpenTranslationSettings(serverID string)
}

type Host interface {
	FilesystemPort
	WorkspacePort
	MediaAndMarkdownPort
	ShellChromePort
	TranslationPort
}
