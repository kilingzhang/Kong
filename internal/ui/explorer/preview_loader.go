package explorer

import (
	"bytes"
	"context"
	"crypto/sha256"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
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

	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
)

var filePreviewGitCache = previewfs.NewGitCache()

func (ex *Controller) loadGitFileInfoForServer(serverID, targetPath string, modTime time.Time) previewfs.GitFileInfo {
	if targetPath == "" {
		return previewfs.GitFileInfo{}
	}
	key := kit.QualifyServerEntityID(serverID, kit.CleanRemoteOrLocalPath(targetPath))
	return previewfs.LoadGitFileInfo(filePreviewGitCache, ex.host.PreviewNodeCaller(serverID), key, targetPath, modTime)
}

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

// filePreviewDetails is what a remote preview shows after its content: Git
// status, a skill folder scan and an agent instruction stack. Each costs one or
// more round trips to the host, so the text never waits for them.
type filePreviewDetails struct {
	git          previewfs.GitFileInfo
	agentContext *agentContextPreview
	skill        *skillPackageScan
}

type skillPackageScan struct {
	resources    []skillResource
	missing      []string
	folderTokens int
}

// remoteDetailsPending marks a loaded remote file whose details still need
// loadFilePreviewDetailsRemote.
func remoteDetailsPending(res fileLoadResult) fileLoadResult {
	res.detailsPending = !res.modTime.IsZero()
	return res
}

// loadFilePreviewDetailsRemote fetches Git status, the skill folder scan and
// the agent instruction stack at the same time.
func (ex *Controller) loadFilePreviewDetailsRemote(parentCtx context.Context, serverID, path string, res fileLoadResult) filePreviewDetails {
	ctx, cancel := context.WithTimeout(parentCtx, 10*time.Second)
	defer cancel()
	var d filePreviewDetails
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		d.git = ex.loadGitFileInfoForServer(serverID, path, res.modTime)
	}()
	if res.kind == fileKindMarkdown {
		pfs := ex.host.PreviewNodeFS(ctx, serverID)
		if fm := res.frontMatter; fm != nil && fm.IsSkill {
			wg.Add(1)
			go func() {
				defer wg.Done()
				scan := &skillPackageScan{}
				scan.resources, scan.missing, scan.folderTokens = scanSkillPackage(pfs, path, fm.Body)
				d.skill = scan
			}()
		}
		if isAgentInstructionFile(path) {
			wg.Add(1)
			go func() {
				defer wg.Done()
				d.agentContext = parseAgentContextPreviewFS(pfs, path, res.text)
			}()
		}
	}
	wg.Wait()
	return d
}

func (fp *filePreviewPane) applyLoadDetails(d filePreviewDetails) {
	fp.git = d.git
	fp.agentContext = d.agentContext
	if fm := fp.frontMatter; d.skill != nil && fm != nil && fm.IsSkill {
		fm.Resources, fm.MissingRefs, fm.FolderTokens = d.skill.resources, d.skill.missing, d.skill.folderTokens
	}
}

func (ex *Controller) loadRemoteMediaPreviewData(parentCtx context.Context, serverID, path string, st kongrpc.FSStatOutput, modTime time.Time) (fileLoadResult, bool) {
	if isAssetPath(path) {
		read := func() ([]byte, bool, error) {
			raw, _, truncated, err := ex.host.ReadNodeFileBytes(parentCtx, serverID, path, kit.FilePreviewMaxBytes)
			return raw, truncated, err
		}
		return remoteDetailsPending(loadAssetPreview(path, st.Size, modTime, read)), true
	}

	if kit.IsVideoPreviewExt(path) {
		if ex.host.RuntimeReady() {
			if streamURL := ex.host.RemoteMediaStreamURL(serverID, path); streamURL != "" {
				return remoteDetailsPending(fileLoadResult{
					kind: fileKindVideo, size: st.Size, modTime: modTime, localMediaPath: streamURL,
				}), true
			}
		}
		if st.Size > kit.FilePreviewMaxRemoteVideoSize {
			return remoteDetailsPending(hexResult(st.Size, modTime)), true
		}
		localPath, dlErr := ex.host.FetchNodeMediaToCache(parentCtx, serverID, path, st.Size, modTime, kit.FilePreviewMaxRemoteVideoSize, ".mp4")
		if dlErr != nil {
			return fileLoadResult{kind: fileKindError, errText: dlErr.Error()}, true
		}
		return remoteDetailsPending(fileLoadResult{
			kind: fileKindVideo, size: st.Size, modTime: modTime, localMediaPath: localPath,
		}), true
	}

	if kit.IsAudioPreviewExt(path) {
		if ex.host.CanOpenInLocalHostShell(serverID) && kit.FileExistsOnDisk(path) {
			return remoteDetailsPending(fileLoadResult{
				kind: fileKindAudio, size: st.Size, modTime: modTime,
			}), true
		}
		if st.Size > kit.FilePreviewMaxRemoteAudioSize {
			return remoteDetailsPending(hexResult(st.Size, modTime)), true
		}
		localPath, dlErr := ex.host.FetchNodeMediaToCache(parentCtx, serverID, path, st.Size, modTime, kit.FilePreviewMaxRemoteAudioSize, ".wav")
		if dlErr != nil {
			return fileLoadResult{kind: fileKindError, errText: dlErr.Error()}, true
		}
		key := kit.QualifyServerEntityID(kit.NormalizeServerID(serverID), path)
		ex.host.CacheRemoteAudioPath(key, localPath)
		return remoteDetailsPending(fileLoadResult{
			kind: fileKindAudio, size: st.Size, modTime: modTime, localMediaPath: localPath,
		}), true
	}

	if kit.IsPDFPreviewExt(path) || st.Kind == "pdf" {
		if st.Size > kit.FilePreviewMaxRemotePDFSize {
			return remoteDetailsPending(hexResult(st.Size, modTime)), true
		}
		localPath, dlErr := ex.host.FetchNodeMediaToCache(parentCtx, serverID, path, st.Size, modTime, kit.FilePreviewMaxRemotePDFSize, ".pdf")
		if dlErr != nil {
			return fileLoadResult{kind: fileKindError, errText: dlErr.Error()}, true
		}
		return remoteDetailsPending(fileLoadResult{
			kind: fileKindPDF, size: st.Size, modTime: modTime, localMediaPath: localPath,
		}), true
	}

	if previewfmt.IsSQLitePath(path) || st.Kind == "sqlite" {
		if kit.PlatformDesktop && st.Size <= kit.FilePreviewMaxRemoteSQLiteSize {
			localPath, dlErr := ex.host.FetchNodeMediaToCache(parentCtx, serverID, path, st.Size, modTime, kit.FilePreviewMaxRemoteSQLiteSize, ".sqlite")
			if dlErr != nil {
				return fileLoadResult{kind: fileKindError, errText: dlErr.Error()}, true
			}
			return remoteDetailsPending(fileLoadResult{
				kind: fileKindSQLite, size: st.Size, modTime: modTime,
				localMediaPath: localPath, sqlite: loadSQLitePreview(parentCtx, localPath),
			}), true
		}
		return remoteDetailsPending(hexResult(st.Size, modTime)), true
	}

	if kit.IsImageFileExt(path) || st.Kind == "image" {
		if st.Size > kit.FilePreviewMaxImageSize {
			return remoteDetailsPending(hexResult(st.Size, modTime)), true
		}
		data, rErr := ex.host.ReadNodeFileBytesFast(parentCtx, serverID, path, st.Size, kit.FilePreviewMaxImageSize)
		if rErr != nil {
			return fileLoadResult{kind: fileKindError, errText: rErr.Error()}, true
		}
		var src ui.ImageSource
		var err error
		if strings.EqualFold(kit.RemotePathExt(path), ".svg") {
			src, err = ui.ParseSVG(data)
		} else {
			src, err = ui.DecodeBitmap(data)
		}
		if err != nil || src == nil {
			return remoteDetailsPending(hexResult(st.Size, modTime)), true
		}
		w, h := ui.ImageSize(src)
		return remoteDetailsPending(fileLoadResult{
			kind: fileKindImage, size: st.Size, modTime: modTime, imgSrc: src,
			imgGIF: kit.ImagePreviewGIFData(data), imgW: int(w + 0.5), imgH: int(h + 0.5),
			imgHash: sha256.Sum256(data), hasImgHash: true,
		}), true
	}
	return fileLoadResult{}, false
}

func (ex *Controller) loadRemotePlistPreviewData(parentCtx context.Context, serverID, path string, st kongrpc.FSStatOutput, modTime time.Time) (fileLoadResult, bool) {
	if !(previewfmt.IsPlistPath(path) && st.Size <= kit.FilePreviewMaxBytes && kit.PlatformDesktop) {
		return fileLoadResult{}, false
	}
	localPath, dlErr := ex.host.FetchNodeMediaToCache(parentCtx, serverID, path, st.Size, modTime, kit.FilePreviewMaxBytes, ".plist")
	if dlErr != nil {
		return fileLoadResult{}, false
	}
	data := loadPlistPreview(localPath)
	text := ""
	if raw, rErr := os.ReadFile(localPath); rErr == nil {
		sample := raw
		if len(sample) > 8192 {
			sample = sample[:8192]
		}
		if bytes.IndexByte(sample, 0) < 0 && utf8.Valid(raw) {
			text = string(raw)
		} else if data != nil {
			text = data.Raw
		}
	}
	res := fileLoadResult{
		kind: fileKindConfig, size: st.Size, modTime: modTime,
		localMediaPath: localPath, text: text, config: data,
	}
	if res.text != "" {
		res.tokens = estimateTextTokens(res.text)
	}
	return remoteDetailsPending(res), true
}

// remotePreviewMayBeText reports whether path's extension leaves it on the
// text path, so its first bytes can be requested before fs.stat answers.
func remotePreviewMayBeText(path string) bool {
	return !isAssetPath(path) && !kit.IsVideoPreviewExt(path) && !kit.IsAudioPreviewExt(path) && !kit.IsPDFPreviewExt(path) &&
		!previewfmt.IsSQLitePath(path) && !kit.IsImageFileExt(path) && !previewfmt.IsPlistPath(path)
}

type remoteTextRead struct {
	raw       []byte
	total     int64
	truncated bool
	err       error
}

// loadFilePreviewContentRemote loads what the pane needs to show the file.
// Details that only decorate it come later from loadFilePreviewDetailsRemote.
func (ex *Controller) loadFilePreviewContentRemote(parentCtx context.Context, serverID, path string, targetLine int) fileLoadResult {
	if parentCtx == nil {
		parentCtx = context.Background()
	}
	if !ex.host.HasControlBackendFor(serverID) {
		return fileLoadResult{kind: fileKindError, errText: "host disconnected"}
	}

	// Each request is a round trip to the host, so read a likely text file
	// while fs.stat is in flight. The window matches the one chosen after
	// stat below: a file at or under FilePreviewMaxBytes reads whole either way.
	var early chan remoteTextRead
	if remotePreviewMayBeText(path) {
		limit := int64(kit.FilePreviewMaxBytes)
		if targetLine > 0 {
			limit = int64(kit.FilePreviewMaxLineBytes)
		}
		early = make(chan remoteTextRead, 1)
		go func() {
			raw, total, truncated, err := ex.host.ReadNodeFileBytes(parentCtx, serverID, path, limit)
			early <- remoteTextRead{raw: raw, total: total, truncated: truncated, err: err}
		}()
	}

	var st kongrpc.FSStatOutput
	err := ex.host.CallServerNode(parentCtx, serverID, "fs.stat", kongrpc.FSStatInput{Path: path}, &st)
	if err != nil {
		return fileLoadResult{kind: fileKindError, errText: err.Error()}
	}
	if !st.Exists {
		return fileLoadResult{kind: fileKindNotFound}
	}
	var modTime time.Time
	if st.ModTime != "" {
		if parsed, pErr := time.Parse(time.RFC3339, st.ModTime); pErr == nil {
			modTime = parsed
		}
	}
	if st.IsDir || st.Kind == "directory" {
		return fileLoadResult{kind: fileKindDirectory, size: st.Size, modTime: modTime}
	}
	if res, ok := ex.loadRemoteMediaPreviewData(parentCtx, serverID, path, st, modTime); ok {
		return res
	}
	if res, ok := ex.loadRemotePlistPreviewData(parentCtx, serverID, path, st, modTime); ok {
		return res
	}

	var rd remoteTextRead
	if early != nil {
		rd = <-early
	} else {
		limit := int64(kit.FilePreviewMaxBytes)
		if targetLine > 0 && st.Size > limit {
			limit = int64(kit.FilePreviewMaxLineBytes)
		}
		rd.raw, rd.total, rd.truncated, rd.err = ex.host.ReadNodeFileBytes(parentCtx, serverID, path, limit)
	}
	if rd.err != nil {
		return fileLoadResult{kind: fileKindError, errText: rd.err.Error()}
	}
	totalSize := rd.total
	if totalSize == 0 {
		totalSize = st.Size
	}
	res := classifyLoadedTextBytes(path, totalSize, modTime, rd.raw, rd.truncated)
	if res.text != "" {
		res.tokens = estimateTextTokens(res.text)
	}
	return remoteDetailsPending(res)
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

	if isAssetPath(path) {
		return loadAssetPreview(path, info.Size(), info.ModTime(), func() ([]byte, bool, error) {
			return readFileHead(path, kit.FilePreviewMaxBytes)
		})
	}

	if kit.IsVideoPreviewExt(path) {
		return fileLoadResult{kind: fileKindVideo, size: info.Size(), modTime: info.ModTime()}
	}

	if kit.IsAudioPreviewExt(path) {
		return fileLoadResult{kind: fileKindAudio, size: info.Size(), modTime: info.ModTime()}
	}

	if kit.IsPDFPreviewExt(path) {
		return fileLoadResult{kind: fileKindPDF, size: info.Size(), modTime: info.ModTime()}
	}

	if kit.IsImageFileExt(path) {
		if info.Size() > kit.FilePreviewMaxImageSize {
			return hexResult(info.Size(), info.ModTime())
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return fileLoadResult{kind: fileKindError, errText: err.Error()}
		}
		var src ui.ImageSource
		if strings.EqualFold(kit.RemotePathExt(path), ".svg") {
			src, err = ui.ParseSVG(data)
		} else {
			src, err = ui.DecodeBitmap(data)
		}
		if err != nil || src == nil {
			return hexResult(info.Size(), info.ModTime())
		}
		w, h := ui.ImageSize(src)
		return fileLoadResult{
			kind:       fileKindImage,
			size:       info.Size(),
			modTime:    info.ModTime(),
			imgSrc:     src,
			imgGIF:     kit.ImagePreviewGIFData(data),
			imgW:       int(w + 0.5),
			imgH:       int(h + 0.5),
			imgHash:    sha256.Sum256(data),
			hasImgHash: true,
		}
	}

	if previewfmt.IsSQLitePath(path) {
		return fileLoadResult{
			kind:    fileKindSQLite,
			size:    info.Size(),
			modTime: info.ModTime(),
			sqlite:  loadSQLitePreview(context.Background(), path),
		}
	}

	if previewfmt.IsPlistPath(path) {
		data := loadPlistPreview(path)
		text := ""
		if raw, err := os.ReadFile(path); err == nil {
			sample := raw
			if len(sample) > 8192 {
				sample = sample[:8192]
			}
			if bytes.IndexByte(sample, 0) < 0 && utf8.Valid(raw) {
				text = string(raw)
			} else if data != nil {
				text = data.Raw
			}
		}
		return fileLoadResult{
			kind:    fileKindConfig,
			size:    info.Size(),
			modTime: info.ModTime(),
			text:    text,
			config:  data,
		}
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
// host, so loadFilePreviewDetailsRemote adds them for remote previews.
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

	kind := fileKindCode
	var csvData *csvPreviewData
	var frontMatter *markdownFrontMatter
	var jsonlData *jsonlPreviewData
	var notebookData *notebookPreviewData
	var patchData *kit.PatchPreviewData
	var configData *configPreviewData
	var envData *envPreviewData
	switch {
	case kit.IsMarkdownFileExt(path):
		kind = fileKindMarkdown
		frontMatter = parseMarkdownFrontMatter(path, text)
	case csvFile:
		kind = fileKindCSV
		csvData = parseCSVPreview(text, path)
	case kit.IsHTMLPreviewExt(path):
		kind = fileKindHTML
	case previewfmt.IsJSONLExt(path):
		kind = fileKindJSONL
		jsonlData = parseJSONLPreview(text)
	case previewfmt.IsNotebookExt(path):
		kind = fileKindNotebook
		notebookData = parseNotebookPreview(text)
	case previewfmt.IsPatchExt(path):
		kind = fileKindPatch
		patchData = kit.ParsePatchPreview(text)
	case previewfmt.IsConfigExt(path), previewfmt.IsPlistPath(path):
		kind = fileKindConfig
		configData = parseConfigPreview(text, path)
	case previewfmt.IsEnvPath(path):
		kind = fileKindEnv
		envData = parseEnvPreview(text)
	}
	return fileLoadResult{
		readOnly:    utf16,
		kind:        kind,
		size:        size,
		modTime:     modTime,
		truncated:   truncated,
		text:        text,
		csv:         csvData,
		frontMatter: frontMatter,
		jsonl:       jsonlData,
		notebook:    notebookData,
		patch:       patchData,
		config:      configData,
		env:         envData,
	}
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

func (fp *filePreviewPane) applyLoadResult(ex *Controller, res fileLoadResult) {
	prevKind, prevPath := fp.kind, fp.path
	arrival := fp.arrival
	fp.arrival = arriveAtTarget
	fp.loading = false
	fp.kind = res.kind
	fp.errText = res.errText
	fp.fileSize = res.size
	fp.modTime = res.modTime
	fp.mediaView.localMediaPath = res.localMediaPath
	fp.truncated = res.truncated
	fp.readOnly = res.readOnly
	fp.richView.asset.kind = res.assetKind
	if res.detailsPending {
		// Keep the last Git status, skill scan and instruction stack of this
		// file on screen until loadFilePreviewDetailsRemote replaces them;
		// openTarget already cleared them when the file changed.
		if old := fp.frontMatter; old != nil && old.IsSkill && res.frontMatter != nil && res.frontMatter.IsSkill {
			res.frontMatter.Resources, res.frontMatter.MissingRefs, res.frontMatter.FolderTokens = old.Resources, old.MissingRefs, old.FolderTokens
		}
		if res.kind != fileKindMarkdown {
			fp.agentContext = nil
		}
	} else {
		fp.git = previewfs.GitFileInfo{}
		fp.agentContext = res.agentContext
	}
	fp.frontMatter = res.frontMatter
	fp.richView.jsonlData = res.jsonl
	fp.richView.notebookData = res.notebook
	fp.richView.patchData = res.patch
	fp.richView.sqliteData = res.sqlite
	fp.richView.configData = res.config
	fp.richView.envData = res.env
	fp.tokenEstimate = res.tokens
	fp.gitDiffLoading = false
	fp.gitDiffErr = ""
	fp.mediaView.imgSrc = res.imgSrc
	fp.mediaView.imgGIF = res.imgGIF
	fp.mediaView.imgW = res.imgW
	fp.mediaView.imgH = res.imgH
	fp.mediaView.imgHash = res.imgHash
	fp.mediaView.hasImgHash = res.hasImgHash
	fp.mdView.mdAnchor = ""
	fp.mdView.mdAnchorVer = 0
	if arrival != arriveInPlace {
		fp.mdView.mdScroll = ui.ScrollState{}
	}
	fp.mdView.mdVirtual.reset()
	clear(fp.mdView.mdCodeLinkCache)

	newCSV := res.kind == fileKindCSV && (prevKind != fileKindCSV || fp.richView.csvPath != fp.path || fp.richView.csvData == nil)
	if res.kind == fileKindCSV {
		if newCSV {
			fp.richView.csvPath = fp.path
			fp.resetCSVState(res.csv)
			fp.richView.csvPreviewMode = true
		} else {
			fp.richView.csvData = res.csv
			fp.richView.csvSortAppliedOK = false
		}
	} else if fp.richView.csvData != nil {
		fp.richView.csvData = nil
		fp.richView.csvPath = ""
		fp.richView.csvPreviewMode = false
	}

	structuredKind := res.kind == fileKindJSONL || res.kind == fileKindNotebook ||
		res.kind == fileKindPatch || res.kind == fileKindConfig
	if structuredKind {
		if prevKind != res.kind || prevPath != fp.path {
			fp.richView.structuredPath = fp.path
			fp.richView.jsonlUI = jsonlUIState{Expanded: make(map[int]bool)}
			fp.richView.notebookUI = notebookUIState{}
			fp.richView.patchUI = patchUIState{SoftWrap: true}
			fp.richView.configUI = configUIState{Expanded: make(map[string]bool)}
			fp.richView.structuredPreviewMode = true
		}
	} else {
		fp.richView.structuredPreviewMode = false
	}
	if res.kind == fileKindEnv {
		if prevKind != res.kind || prevPath != fp.path {
			fp.richView.envUI = envUIState{Reveal: make(map[int]bool)}
		}
	}

	if res.kind == fileKindHTML {
		if prevKind != fileKindHTML || prevPath != fp.path {
			fp.richView.htmlPreviewMode = true
		}
	} else {
		fp.richView.htmlPreviewMode = false
	}

	if res.kind == fileKindAsset && (prevKind != fileKindAsset || prevPath != fp.path) {
		fp.richView.asset.previewMode = true
	}

	// Deferred: an HTML page may load from fp.textContent, set below.
	defer ex.syncFilePreviewRichMedia(fp)

	if res.kind != fileKindCode && res.kind != fileKindMarkdown && res.kind != fileKindCSV &&
		res.kind != fileKindHTML && res.kind != fileKindJSONL && res.kind != fileKindNotebook &&
		res.kind != fileKindPatch && res.kind != fileKindConfig && res.kind != fileKindEnv &&
		!(res.kind == fileKindAsset && res.text != "") {
		fp.textContent = ""
		fp.lineCount = 0
		fp.langName = ""
		fp.edState.Buffer = nil
		fp.pendingJumpSeq = 0
		fp.appliedJumpSeq = 0
		return
	}

	scrollY := 0.0
	if arrival == arriveInPlace && fp.edState.Buffer != nil {
		scrollY = fp.edState.ScrollY()
	}
	fp.textContent = res.text
	buf := editor.NewBuffer(res.text)
	lang := editor.LanguageForText(kit.RemotePathBase(fp.path), res.text)
	buf.SetLanguage(lang)
	if lang != nil {
		fp.langName = lang.Name
	} else {
		fp.langName = ""
	}
	fp.lineCount = buf.LineCount()
	fp.edState.Buffer = buf
	fp.edState.ReadOnly = true
	fp.edState.SoftWrap = fp.softWrap
	fp.edState.LineNumbers = editor.LineNumbersOn
	fp.edState.NoScrollPastEnd = true
	fp.edState.KeepScrollbars = true

	if res.kind == fileKindMarkdown && (prevKind != fileKindMarkdown || prevPath != fp.path) {
		fp.mdView.mdPreviewMode = true
	}
	if arrival == arriveAsSource {
		fp.setPreviewMode(false)
	}
	if arrival == arriveInPlace {
		// A new buffer starts at the top.
		fp.edState.SetScrollY(scrollY)
		return
	}
	fp.triggerJump()
}

// ============================================================================
// File Type Helpers & Aesthetics
// ============================================================================
