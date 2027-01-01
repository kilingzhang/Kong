package explorer

import (
	"context"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"time"
)

type fpMarkdownViewState struct {
	mdPreviewMode bool
	// doc is the text as the rendered view shows it.
	doc *markdownDoc
	// codeLinks are the files that names in code were found to stand for, and
	// looks counts how often they and the pictures were to be looked for anew.
	codeLinks map[string]codeLink
	looks     int
	mdScroll  *ui.ScrollState
	// jump is the heading to go to next, by its slug.
	jump string
	// writing is the file while it is changed in the rendered view, which
	// formatted says it can be. carry is how far down, from 0 to 1, the view
	// that shows next goes on, and below 0 when it need not.
	writing   kit.MarkdownField
	formatted bool
	carry     float32
}

type fpStructuredViewState struct {
	csvData               *csvPreviewData
	csvPreviewMode        bool
	csvSort               ui.SortOrder
	csvScroll             *ui.ScrollState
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
	movie          moviePlayer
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
	imgSmall    bool
	imgStop     context.CancelFunc
	imgFailed   bool
	imgZoom     float32
	imgBackdrop uint8
	imgScroll   *ui.ScrollState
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
	open   bool
	scroll *ui.ScrollState
}

// fpSiblingState is the list of the files next to the one on screen.
type fpSiblingState struct {
	open bool
	// dir is the folder that was asked for since the list opened, and folder
	// what is known of it.
	dir    string
	folder *explorerDirData
}

type fpDiffViewState struct {
	diffRaw         string
	diffKind        string
	diffMovePath    string
	diffAdditions   int
	diffDeletions   int
	parsedAdditions int
	parsedDeletions int
	diffRows        []kit.DiffRow
	diffHasHunks    bool
	diffMaxLine     int
	diffCopyText    string
	diffHasPayload  bool
	diffViewMode    bool
	diffScroll      *ui.ScrollState
	revision        uint64
	highlights      diffHighlights
	patch           *kit.PatchPreviewData // Set when the diff spans several files, shown one file at a time.
	patchUI         patchUIState
}
