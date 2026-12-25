package explorer

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"github.com/egoist/mygo/ui"
	"io"
	"kong/internal/assetviewer"
	"kong/internal/client/previewfs"
	"kong/internal/previewfmt"
	"os"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"kong/internal/ui/kit"
)

var filePreviewGitCache = previewfs.NewGitCache()

func (ex *Controller) filePreviewGitDiffForServer(serverID string, info previewfs.GitFileInfo, targetPath string) (string, string, error) {
	return previewfs.LoadGitDiff(ex.host.PreviewNodeCaller(serverID), info, targetPath)
}

// InvalidatePreviewGitCacheForRepo drops cached Git status for every previewed
// file under repoRoot. A Git action does not change file mod times, so without
// this the dirty badge would keep showing the pre-action status.
func (ex *Controller) InvalidatePreviewGitCacheForRepo(serverID, repoRoot string) {
	root := strings.TrimSpace(repoRoot)
	if root == "" {
		return
	}
	key := kit.QualifyServerEntityID(serverID, kit.CleanRemoteOrLocalPath(root))
	filePreviewGitCache.InvalidatePrefix(key)
}

// filePreviewDetails is what a preview shows after its content: Git status, a
// skill folder scan and an agent instruction stack. Each costs one or more
// round trips, so the text never waits for them.
type filePreviewDetails struct {
	// git is nil when the computer could not say.
	git          *previewfs.GitFileInfo
	agentContext *agentContextPreview
	skill        *skillPackageScan
}

type skillPackageScan struct {
	resources    []skillResource
	missing      []string
	folderTokens int
}

// loadFilePreviewDetails looks at what is around a file that was just read.
func (ex *Controller) loadFilePreviewDetails(parentCtx context.Context, path string, res fileLoadResult) *filePreviewDetails {
	ctx, cancel := context.WithTimeout(parentCtx, 10*time.Second)
	defer cancel()
	d := &filePreviewDetails{}
	var wg sync.WaitGroup
	wg.Go(func() {
		key := kit.QualifyServerEntityID(res.serverID, kit.CleanRemoteOrLocalPath(path))
		if info, ok := previewfs.LoadGitFileInfo(ctx, filePreviewGitCache, ex.host.PreviewNodeCaller(res.serverID), key, path, res.modTime); ok {
			d.git = &info
		}
	})
	if res.kind == fileKindMarkdown {
		pfs := ex.host.PreviewNodeFS(ctx, res.serverID)
		if fm := res.frontMatter; fm != nil && fm.IsSkill {
			wg.Go(func() {
				scan := &skillPackageScan{}
				scan.resources, scan.missing, scan.folderTokens = scanSkillPackage(pfs, path, fm.Body)
				d.skill = scan
			})
		}
		if isAgentInstructionFile(path) {
			wg.Go(func() { d.agentContext = parseAgentContextPreviewFS(pfs, path, res.text) })
		}
	}
	wg.Wait()
	return d
}

// loadOutcome is how much of a file came.
type loadOutcome uint8

const (
	cameWhole loadOutcome = iota // what a preview shows of it
	camePart                     // the beginning, and the rest is on its way
	// cameNoChange says that the copy on screen still is what the file holds.
	// The rest of the result is of that copy.
	cameNoChange
	// cameNoAnswer says that the computer could not be asked. The error text is
	// why, or "" when there is no connection to it.
	cameNoAnswer
)

// fileLoadResult is what a file turned out to hold, or why it was not read.
type fileLoadResult struct {
	serverID string // the computer it was read from
	kind     fileContentKind
	errText  string
	outcome  loadOutcome
	// detailsPending says that loadFilePreviewDetails has more to tell.
	detailsPending bool
	size           int64
	modTime        time.Time
	// tag names the version of the content, "" where no name is known.
	tag string
	// localMediaPath is the copy on this device's disk of a file that is read
	// from there. One that is streamed has none.
	localMediaPath string
	streamed       bool
	readOnly       bool
	truncated      bool
	text           string
	tokens         int
	// assetKind is the viewer of a fileKindAsset result.
	assetKind   assetviewer.Kind
	csv         *csvPreviewData
	frontMatter *markdownFrontMatter
	jsonl       *jsonlPreviewData
	notebook    *notebookPreviewData
	patch       *kit.PatchPreviewData
	sqlite      *sqlitePreviewData
	config      *configPreviewData
	env         *envPreviewData
	// imgW and imgH are the size of the picture, of which imgSrc may be a
	// smaller version (imgSmall). imgBytes is how much its file takes.
	imgSrc     ui.ImageSource
	imgGIF     []byte
	imgW, imgH int
	imgBytes   int
	imgSmall   bool
}

// found reports whether there is something at the path, and it was read.
func (r *fileLoadResult) found() bool {
	return r.kind != fileKindNotFound && r.kind != fileKindError
}

// readable reports whether the result has text to show.
func (r *fileLoadResult) readable() bool {
	switch r.kind {
	case fileKindCode, fileKindMarkdown, fileKindCSV, fileKindHTML, fileKindJSONL,
		fileKindNotebook, fileKindPatch, fileKindConfig, fileKindEnv:
		return true
	case fileKindAsset:
		return r.text != ""
	}
	return false
}

// readAs is how a file is read.
type readAs uint8

const (
	asText readAs = iota
	asAsset
	asPicture
	asVideo
	asAudio
	asPDF
	asSQLite
	asPlist
)

// readAsNamed is how a file is read by its name.
func readAsNamed(path string) readAs {
	switch {
	case isAssetPath(path):
		return asAsset
	case kit.IsVideoPreviewExt(path):
		return asVideo
	case kit.IsAudioPreviewExt(path):
		return asAudio
	case kit.IsPDFPreviewExt(path):
		return asPDF
	case previewfmt.IsSQLitePath(path):
		return asSQLite
	case kit.IsImageFileExt(path):
		return asPicture
	case previewfmt.IsPlistPath(path) && kit.PlatformDesktop:
		return asPlist
	}
	return asText
}

// kindNamed is what a file holds by its name.
func kindNamed(path string) fileContentKind {
	switch readAsNamed(path) {
	case asAsset:
		return fileKindAsset
	case asPicture:
		return fileKindImage
	case asVideo:
		return fileKindVideo
	case asAudio:
		return fileKindAudio
	case asPDF:
		return fileKindPDF
	case asSQLite:
		return fileKindSQLite
	}
	return textKindNamed(path)
}

// textKindNamed is what a text holds by its name.
func textKindNamed(path string) fileContentKind {
	switch {
	case kit.IsMarkdownFileExt(path):
		return fileKindMarkdown
	case kit.IsCSVPreviewExt(path):
		return fileKindCSV
	case kit.IsHTMLPreviewExt(path):
		return fileKindHTML
	case previewfmt.IsJSONLExt(path):
		return fileKindJSONL
	case previewfmt.IsNotebookExt(path):
		return fileKindNotebook
	case previewfmt.IsPatchExt(path):
		return fileKindPatch
	case previewfmt.IsConfigExt(path), previewfmt.IsPlistPath(path):
		return fileKindConfig
	case previewfmt.IsEnvPath(path):
		return fileKindEnv
	}
	return fileKindCode
}

// loadFilePreviewData reads a file of this device's disk.
func loadFilePreviewData(path string, targetLine int) fileLoadResult {
	res := loadFilePreviewDataBase(path, targetLine)
	if res.text != "" {
		res.tokens = estimateTextTokens(res.text)
	}
	return res
}

func loadFilePreviewDataBase(path string, targetLine int) fileLoadResult {
	info, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return fileLoadResult{kind: fileKindNotFound}
		}
		return fileLoadResult{kind: fileKindError, errText: err.Error()}
	}
	if info.IsDir() {
		return fileLoadResult{kind: fileKindDirectory, size: info.Size(), modTime: info.ModTime()}
	}

	res := fileLoadResult{size: info.Size(), modTime: info.ModTime()}
	switch readAsNamed(path) {
	case asAsset:
		return loadAssetPreview(path, info.Size(), info.ModTime(), func() ([]byte, bool, error) {
			return readFileHead(path, kit.FilePreviewMaxBytes)
		})
	case asVideo:
		res.kind = fileKindVideo
		return res
	case asAudio:
		res.kind = fileKindAudio
		return res
	case asPDF:
		res.kind = fileKindPDF
		return res
	case asPicture:
		if info.Size() > kit.FilePreviewMaxImageSize {
			return hexResult(info.Size(), info.ModTime())
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return fileLoadResult{kind: fileKindError, errText: err.Error()}
		}
		res = pictureResult(path, data, info.Size(), info.ModTime())
		res.tag = fmt.Sprintf("%x", sha256.Sum256(data))
		return res
	case asSQLite:
		res.kind, res.sqlite = fileKindSQLite, loadSQLitePreview(context.Background(), path)
		return res
	case asPlist:
		res.kind = fileKindConfig
		res.readPlist(path)
		return res
	}

	limit := int64(kit.FilePreviewMaxBytes)
	if targetLine > 0 && info.Size() > limit {
		limit = int64(kit.FilePreviewMaxLineBytes)
	}
	raw, truncated, err := readFileHead(path, limit)
	if err != nil {
		return fileLoadResult{kind: fileKindError, errText: err.Error()}
	}

	return classifyLoadedTextBytes(path, info.Size(), info.ModTime(), raw, truncated)
}

// pictureResult shows the picture in data, or the bytes of one that cannot be
// drawn.
func pictureResult(path string, data []byte, size int64, modTime time.Time) fileLoadResult {
	var src ui.ImageSource
	var err error
	if strings.EqualFold(kit.RemotePathExt(path), ".svg") {
		src, err = ui.ParseSVG(data)
	} else {
		src, err = ui.DecodeBitmap(data)
	}
	if err != nil || src == nil {
		return hexResult(size, modTime)
	}
	w, h := ui.ImageSize(src)
	return fileLoadResult{
		kind: fileKindImage, size: size, modTime: modTime, imgSrc: src, imgGIF: kit.ImagePreviewGIFData(data),
		imgW: int(w + 0.5), imgH: int(h + 0.5), imgBytes: len(data),
	}
}

// readPlist reads the property list at path: its source where that is text,
// and what it holds.
func (r *fileLoadResult) readPlist(path string) {
	r.config = loadPlistPreview(path)
	raw, err := os.ReadFile(path)
	if err != nil {
		return
	}
	if bytes.IndexByte(raw[:min(len(raw), 8192)], 0) < 0 && utf8.Valid(raw) {
		r.text = string(raw)
	} else if r.config != nil {
		r.text = r.config.Raw
	}
	r.tokens = estimateTextTokens(r.text)
}

// readFileHead reads up to limit bytes of a local file and whether more follow.
func readFileHead(path string, limit int64) ([]byte, bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, false, err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, false, err
	}
	if int64(len(raw)) > limit {
		return raw[:limit], true, nil
	}
	return raw, false, nil
}

// isAssetPath reports whether path opens in the viewer page by its name alone.
func isAssetPath(path string) bool {
	return assetviewer.KindOf(path) != assetviewer.None && !strings.EqualFold(kit.RemotePathExt(path), ".key")
}

// hexResult shows a file as bytes, read a page at a time.
func hexResult(size int64, modTime time.Time) fileLoadResult {
	return fileLoadResult{kind: fileKindAsset, assetKind: assetviewer.Hex, size: size, modTime: modTime}
}

// binaryResult is a file that turned out not to be text.
func binaryResult(path string, size int64, modTime time.Time, head []byte) fileLoadResult {
	res := hexResult(size, modTime)
	// A .key file is a Keynote deck when it is a zip and a text key otherwise.
	if strings.EqualFold(kit.RemotePathExt(path), ".key") && bytes.HasPrefix(head, []byte("PK")) {
		res.assetKind = assetviewer.Document
	}
	return res
}

// loadAssetPreview loads a file the viewer page shows. The page reads it
// itself; read fetches the source of the formats that are also text.
func loadAssetPreview(path string, size int64, modTime time.Time, read func() ([]byte, bool, error)) fileLoadResult {
	res := fileLoadResult{kind: fileKindAsset, assetKind: assetviewer.KindOf(path), size: size, modTime: modTime}
	if size > assetPreviewMaxBytes {
		return hexResult(size, modTime)
	}
	if !assetviewer.HasSource(path) {
		return res
	}
	raw, truncated, err := read()
	if err != nil {
		return fileLoadResult{kind: fileKindError, errText: err.Error()}
	}
	if slices.Index(raw[:min(len(raw), 8192)], 0) >= 0 {
		// A compiler's object file is not a model.
		if strings.EqualFold(kit.RemotePathExt(path), ".obj") {
			return hexResult(size, modTime)
		}
		return res
	}
	if truncated {
		raw = trimIncompleteUTF8AndLastLine(raw)
	}
	res.text, res.truncated = string(raw), truncated
	res.tokens = estimateTextTokens(res.text)
	return res
}

// classifyLoadedTextBytes classifies raw without touching any filesystem. A
// skill's folder scan and an instruction file's @ references need the owning
// host, so loadFilePreviewDetails adds them.
func classifyLoadedTextBytes(path string, size int64, modTime time.Time, raw []byte, truncated bool) fileLoadResult {
	csvFile := kit.IsCSVPreviewExt(path)
	// Windows tools often save text as UTF-16. Saving it back would change its
	// encoding, so it opens read only.
	utf16 := !csvFile && (bytes.HasPrefix(raw, []byte{0xff, 0xfe}) || bytes.HasPrefix(raw, []byte{0xfe, 0xff}))
	if utf16 {
		raw = []byte(decodeCSVText(raw[:len(raw)&^1]))
	}
	sampleLen := min(len(raw), 8192)
	if !csvFile && sampleLen > 0 && slices.Index(raw[:sampleLen], 0) >= 0 {
		return binaryResult(path, size, modTime, raw)
	}

	var text string
	if csvFile {
		text = decodeCSVText(raw)
		if strings.ContainsRune(text, '\x00') {
			return binaryResult(path, size, modTime, raw)
		}
		if truncated {
			text = string(trimIncompleteUTF8AndLastLine([]byte(text)))
		}
	} else {
		if truncated {
			raw = trimIncompleteUTF8AndLastLine(raw)
		}
		text = string(raw)
	}

	res := fileLoadResult{
		kind: textKindNamed(path), size: size, modTime: modTime, text: text, truncated: truncated, readOnly: utf16,
	}
	switch res.kind {
	case fileKindMarkdown:
		res.frontMatter = parseMarkdownFrontMatter(path, text)
	case fileKindCSV:
		res.csv = parseCSVPreview(text, path)
	case fileKindJSONL:
		res.jsonl = parseJSONLPreview(text)
	case fileKindNotebook:
		res.notebook = parseNotebookPreview(text)
	case fileKindPatch:
		res.patch = kit.ParsePatchPreview(text)
	case fileKindConfig:
		res.config = parseConfigPreview(text, path)
	case fileKindEnv:
		res.env = parseEnvPreview(text)
	}
	return res
}

func trimIncompleteUTF8AndLastLine(b []byte) []byte {
	for len(b) > 0 && !utf8.Valid(b[max(0, len(b)-4):]) {
		b = b[:len(b)-1]
	}
	if nl := strings.LastIndexByte(string(b), '\n'); nl > 0 {
		return b[:nl+1]
	}
	return b
}
