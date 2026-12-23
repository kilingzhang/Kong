package explorer

import (
	"context"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/markdown"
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
		target.ServerID = ex.host.FileServerID(sourceID, target.Path)
	}
	if target.IsDir {
		ex.openExplorerInWorkspaceForServer(sourceBlockID, target.Path, target.ServerID)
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

// loadArrival says how freshly read content takes over the pane.
type loadArrival uint8

const (
	arriveAtTarget loadArrival = iota // at the requested line, or the top
	arriveAsSource                    // the same, in source view
	arriveInPlace                     // the file already on screen: keep the reader's place
)

type filePreviewPane struct {
	blockID           string
	serverID          string
	path              string
	projectRoot       string
	turnDiffSessionID string
	crumbExpanded     bool
	targetLine        int
	targetEndLine     int
	targetCol         int
	arrival           loadArrival
	pendingJumpSeq    uint64
	appliedJumpSeq    uint64
	loadGen           uint64
	loadCancel        context.CancelFunc
	loading           bool
	kind              fileContentKind
	errText           string
	fileSize          int64
	modTime           time.Time
	truncated         bool
	// readOnly marks text that saving would change the encoding of.
	readOnly        bool
	lineCount       int
	langName        string
	textContent     string
	frontMatter     *markdownFrontMatter
	agentContext    *agentContextPreview
	tokenEstimate   int
	git             previewfs.GitFileInfo
	contextCopiedAt time.Time
	gitDiffLoading  bool
	gitDiffErr      string
	edState         editor.State
	mdView          fpMarkdownViewState
	mdOptsLight     *markdown.Options
	mdOptsDark      *markdown.Options
	richView        fpStructuredViewState
	mediaView       fpMediaViewState
	softWrap        bool
	copiedAt        time.Time
	diffView        fpDiffViewState
	edit            fpEditState
	outline         fpOutlineState
	siblings        fpSiblingState
	translation     docTranslation
}

func newFilePreviewPane() *filePreviewPane {
	return &filePreviewPane{
		serverID: kit.LocalServerID,
		softWrap: true,
		edState: editor.State{
			ReadOnly:    true,
			LineNumbers: editor.LineNumbersOn,
			LineHeight:  1.55,
			Font:        ui.Font{Size: 12.5},
		},
	}
}
