package explorer

import (
	"context"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/markdown"
	"kong/internal/client/previewfs"
	"kong/internal/ui/kit"
	"time"
)

// ============================================================================
// Right-Split Preview Routing
// ============================================================================

func (ex *Controller) openFilePreviewFromBlock(sourceBlockID, projectRoot string, target kit.FilePreviewTarget) {
	if target.Path == "" {
		return
	}
	ex.host.EnterPhoneThreadView()
	if rpID := ex.host.RightPanelOwningSubBlock(sourceBlockID); rpID != "" {
		if ex.host.OpenFileInRightPanel(rpID, projectRoot, target) {
			return
		}
	}
	blockID, defaultSID, ok := ex.host.EnsureTiledFilePreviewBlock(sourceBlockID)
	if !ok {
		return
	}
	if target.ServerID == "" {
		target.ServerID = defaultSID
	}
	fp := ex.ensureFilePreviewPane(blockID)
	ex.openPreviewTargetFromPane(blockID, fp, target, projectRoot)
	ex.host.RecordWorkspaceNav()
	ex.host.InvalidateAllWindows()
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
	fileKindJSONL
	fileKindNotebook
	fileKindPatch
	fileKindSQLite
	fileKindConfig
	fileKindEnv
	fileKindNotFound
	fileKindDirectory
	fileKindBinary
	fileKindError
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
	openSourceOnLoad  bool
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
	lineCount         int
	langName          string
	textContent       string
	frontMatter       *markdownFrontMatter
	agentContext      *agentContextPreview
	tokenEstimate     int
	git               previewfs.GitFileInfo
	contextCopiedAt   time.Time
	gitDiffLoading    bool
	gitDiffErr        string
	edState           editor.State
	mdView            fpMarkdownViewState
	mdOptsLight       *markdown.Options
	mdOptsDark        *markdown.Options
	richView          fpStructuredViewState
	mediaView         fpMediaViewState
	softWrap          bool
	copiedAt          time.Time
	diffView          fpDiffViewState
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
