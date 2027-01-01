package explorer

import (
	"strings"
	"time"

	"github.com/egoist/mygo/ui/editor"

	"kong/internal/client/previewfs"
	"kong/internal/ui/kit"
)

func previewHostBlockID(blockID string) string {
	return strings.TrimSuffix(blockID, "#preview")
}

// ============================================================================
// Preview Routing
// ============================================================================

// openFilePreviewFromBlock shows target as a Right Panel tab beside the block
// that asked for it.
func (ex *Controller) openFilePreviewFromBlock(sourceBlockID, projectRoot string, target kit.FilePreviewTarget) {
	if target.Path == "" {
		return
	}
	ex.host.EnterPhoneThreadView()
	rpID, sourceID, ok := ex.host.EnsureRightPanel(sourceBlockID)
	if !ok {
		return
	}
	if target.ServerID == "" {
		target.ServerID, target.OtherServerID = ex.host.FileServers(sourceID, target.Path)
	}
	if target.IsDir {
		ex.openExplorerInWorkspaceForServer(sourceBlockID, target.Path, target.ServerID, target.OtherServerID)
		return
	}
	if ex.host.OpenFileInRightPanel(rpID, projectRoot, target) {
		ex.host.RecordWorkspaceNav()
		ex.host.InvalidateAllWindows()
	}
}

// ============================================================================
// Preview Pane Model & Loader
// ============================================================================

type fileContentKind uint8

const (
	fileKindEmpty fileContentKind = iota
	fileKindCode
	fileKindMarkdown
	fileKindImage
	fileKindAudio
	fileKindVideo
	fileKindCSV
	fileKindHTML
	fileKindPDF
	fileKindAsset
	fileKindJSONL
	fileKindNotebook
	fileKindPatch
	fileKindSQLite
	fileKindConfig
	fileKindEnv
	fileKindNotFound
	fileKindDirectory
	fileKindError
)

// filePreviewElsewhere is where a pane's file can be when its computer does not
// have it, see kit.FilePreviewTarget.
type filePreviewElsewhere struct {
	serverID string
	attached bool
	// first says that the pane was opened for serverID, and shows the file of
	// the other computer because that one has it.
	first bool
}

type filePreviewPane struct {
	blockID           string
	serverID          string
	elsewhere         filePreviewElsewhere
	path              string
	projectRoot       string
	turnDiffSessionID string
	crumbExpanded     bool
	targetLine        int
	targetEndLine     int
	targetCol         int
	load              fpLoadState
	kind              fileContentKind
	errText           string
	fileSize          int64
	modTime           time.Time
	truncated         bool
	// readOnly marks text that saving would change the encoding of.
	readOnly       bool
	lineCount      int
	langName       string
	textContent    string
	frontMatter    *markdownFrontMatter
	agentContext   *agentContextPreview
	tokenEstimate  int
	git            previewfs.GitFileInfo
	gitDiffLoading bool
	gitDiffErr     string
	edState        editor.State
	mdView         fpMarkdownViewState
	richView       fpStructuredViewState
	mediaView      fpMediaViewState
	softWrap       bool
	// opened tells the file on screen from the one before, and arrivals how
	// often the pane went to what it shows; the last one seen came in softly.
	opened, arrivals, arrivalSeen int
	diffView                      fpDiffViewState
	edit                          fpEditState
	outline                       fpOutlineState
	siblings                      fpSiblingState
	translation                   docTranslation
}

func newFilePreviewPane() *filePreviewPane {
	fp := &filePreviewPane{
		serverID: kit.LocalServerID,
		softWrap: true,
		edState: editor.State{
			ReadOnly:    true,
			LineNumbers: editor.LineNumbersOn,
			LineHeight:  1.55,
			Font:        editor.Font{Size: 12.5},
		},
	}
	fp.clearDiff()
	return fp
}
