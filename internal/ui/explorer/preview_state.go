package explorer

import (
	"context"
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
	mdVirtual           mdVirtualDoc
	mdAnchor            string
	mdAnchorVer         uint64
	mdScroll            ui.ScrollState
	// writing is the file while it is changed in the rendered view, which
	// formatted says it can be. carry has that view go on where the other one
	// was, for some frames.
	writing   kit.MarkdownField
	formatted bool
	carry     fpMarkdownCarry
}

// fpMarkdownCarry is how far down a document was read, from 0 to 1.
type fpMarkdownCarry struct {
	part   float32
	frames int
}

type fpStructuredViewState struct {
	// csvData is what the table shows: csvRead, in the order of csvSort.
	csvData, csvRead      *csvPreviewData
	csvPreviewMode        bool
	csvList               ui.ListState
	csvSort               ui.SortOrder
	csvSortApplied        ui.SortOrder
	csvSortAppliedOK      bool
	csvSelected           int
	csvSelection          ui.Selection[int]
	htmlPreviewMode       bool
	structuredPreviewMode bool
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
	videoPlayer    *ui.VideoPlayer
	mobileVideo    mobileVideoPreviewState
	stream         videoStream
	localMediaPath string
	videoPath      string
	videoModTime   time.Time
	videoErr       string
	videoMuted     bool
	videoLoop      bool
	imgSrc         ui.ImageSource
	imgGIF         []byte
	imgW           int
	imgH           int
	// imgSmall says that imgSrc is a smaller version. imgStop ends the request
	// for the picture itself, and is nil without one. One that failed is made
	// again once the computer answers.
	imgSmall        bool
	imgStop         context.CancelFunc
	imgFailed       bool
	imgViewport     ui.Handle
	imgZoom         float32
	imgBackdrop     uint8
	imgScroll       ui.ScrollState
	entrancePending bool
	entranceAt      time.Time
}

func (m *fpMediaViewState) showPicture(f *fileCopy) {
	m.imgSrc, m.imgGIF, m.imgW, m.imgH, m.imgSmall = f.imgSrc, f.imgGIF, f.imgW, f.imgH, f.imgSmall
	m.imgFailed = false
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

// fpSiblingState is the list of the files next to the one on screen.
type fpSiblingState struct {
	open bool
	// dir is the folder that was asked for since the list opened, and folder
	// what is known of it.
	dir    string
	folder *explorerDirData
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
