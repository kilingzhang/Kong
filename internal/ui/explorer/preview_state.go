package explorer

import (
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"kong/internal/ui/kit"
	"time"
)

type fpMarkdownViewState struct {
	mdPreviewMode       bool
	mdOptsLightPlain    *markdown.Options
	mdOptsDarkPlain     *markdown.Options
	mdOptsLightKey      filePreviewMDOptsKey
	mdOptsDarkKey       filePreviewMDOptsKey
	mdOptsLightPlainKey filePreviewMDOptsKey
	mdOptsDarkPlainKey  filePreviewMDOptsKey
	mdOptsServerID      string
	mdOptsPath          string
	mdCodeLinkCache     map[string]filePreviewCodeLinkEntry
	mdCodeLinkRoot      string
	mdCodeLinkProjRoot  string
	mdCodeLinkServerID  string
	mdCodeLinkRemoteFS  bool
	mdCodeLinkLoadGen   uint64
	mdVirtual           mdVirtualDoc
	mdAnchor            string
	mdAnchorVer         uint64
	mdScroll            ui.ScrollState
}

type fpStructuredViewState struct {
	csvData               *csvPreviewData
	csvPath               string
	csvPreviewMode        bool
	csvList               ui.ListState
	csvSort               ui.SortOrder
	csvSortApplied        ui.SortOrder
	csvSortAppliedOK      bool
	csvSelected           int
	csvSelection          ui.Selection[int]
	htmlPreviewMode       bool
	structuredPreviewMode bool
	structuredPath        string
	jsonlData             *jsonlPreviewData
	jsonlUI               jsonlUIState
	notebookData          *notebookPreviewData
	notebookUI            notebookUIState
	patchData             *kit.PatchPreviewData
	patchUI               patchUIState
	sqliteData            *sqlitePreviewData
	sqliteUI              sqliteUIState
	configData            *configPreviewData
	configUI              configUIState
	envData               *envPreviewData
	envUI                 envUIState
	docView               *mygo.WebView
	docErr                string
	// docRouteID is the other computer whose HTML docView shows, "" else;
	// docRoute carries its traffic and docRoutePage makes views on it.
	docRouteID   string
	docRoute     kit.WebRoute
	docRoutePage *mygo.PageOptions
	docMount     *htmlPreviewMount
	// docKind is the file kind docView was made for.
	docKind fileContentKind
	asset   fpAssetState
}

type fpMediaViewState struct {
	videoPlayer     *ui.VideoPlayer
	mobileVideo     mobileVideoPreviewState
	localMediaPath  string
	videoPath       string
	videoModTime    time.Time
	videoErr        string
	videoMuted      bool
	videoLoop       bool
	imgSrc          ui.ImageSource
	imgGIF          []byte
	imgW            int
	imgH            int
	imgHash         [32]byte
	hasImgHash      bool
	imgViewport     ui.Handle
	imgZoom         float32
	imgBackdrop     uint8
	imgScroll       ui.ScrollState
	entrancePending bool
	entranceAt      time.Time
}

type fpEditState struct {
	editing          bool
	saving           bool
	externalModified bool
	saveErr          string
	savedAt          time.Time
	baseContent      string
	baseVersion      uint64
}

type mdOutlineItem struct {
	level int
	title string
	piece string
	slug  string
	line  int
}

type fpOutlineState struct {
	open     bool
	textHash uint64
	items    []mdOutlineItem
	scroll   ui.ScrollState
}

type previewSiblingItem struct {
	name  string
	path  string
	isDir bool
}

type fpSiblingState struct {
	open    bool
	loading bool
	dir     string
	errText string
	items   []previewSiblingItem
}

type diffGutterLabels struct{ old, new string }

type fpDiffViewState struct {
	diffRaw         string
	diffKind        string
	diffMovePath    string
	diffAdditions   int
	diffDeletions   int
	parsedAdditions int
	parsedDeletions int
	diffRows        []kit.DiffRow
	gutter          []diffGutterLabels
	diffHasHunks    bool
	diffMaxLine     int
	diffCopyText    string
	diffHasPayload  bool
	diffViewMode    bool
	diffScroll      ui.ScrollState
	diffCopiedAt    time.Time
	diffRowH        float32
	revision        uint64
	highlights      diffHighlights
	patch           *kit.PatchPreviewData // Set when the diff spans several files, shown one file at a time.
	patchUI         patchUIState
}
