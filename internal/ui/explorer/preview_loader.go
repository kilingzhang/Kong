package explorer

import (
	"bytes"
	"context"
	"crypto/sha256"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"io"
	"kong/internal/client/previewfs"
	"kong/internal/previewfmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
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
	key := kit.QualifyServerEntityID(serverID, filepath.Clean(targetPath))
	return previewfs.LoadGitFileInfo(filePreviewGitCache, ex.host.PreviewNodeCaller(serverID), key, targetPath, modTime)
}

func (ex *Controller) filePreviewGitDiffForServer(serverID string, info previewfs.GitFileInfo, targetPath string) (string, string, error) {
	return previewfs.LoadGitDiff(ex.host.PreviewNodeCaller(serverID), info, targetPath)
}

func (ex *Controller) attachRemoteFilePreviewGit(serverID, path string, modTime time.Time, res fileLoadResult) fileLoadResult {
	if !modTime.IsZero() {
		res.git = ex.loadGitFileInfoForServer(serverID, path, modTime)
	}
	return res
}

func (ex *Controller) loadRemoteMediaPreviewData(parentCtx context.Context, serverID, path string, st kongrpc.FSStatOutput, modTime time.Time) (fileLoadResult, bool) {
	if kit.IsVideoPreviewExt(path) {
		if ex.host.RuntimeReady() {
			if streamURL := ex.host.RemoteMediaStreamURL(serverID, path); streamURL != "" {
				return ex.attachRemoteFilePreviewGit(serverID, path, modTime, fileLoadResult{
					kind: fileKindVideo, size: st.Size, modTime: modTime, localMediaPath: streamURL,
				}), true
			}
		}
		if st.Size > kit.FilePreviewMaxRemoteVideoSize {
			return ex.attachRemoteFilePreviewGit(serverID, path, modTime, fileLoadResult{kind: fileKindBinary, size: st.Size, modTime: modTime}), true
		}
		localPath, dlErr := ex.host.FetchNodeMediaToCache(parentCtx, serverID, path, st.Size, modTime, kit.FilePreviewMaxRemoteVideoSize, ".mp4")
		if dlErr != nil {
			return fileLoadResult{kind: fileKindError, errText: dlErr.Error()}, true
		}
		return ex.attachRemoteFilePreviewGit(serverID, path, modTime, fileLoadResult{
			kind: fileKindVideo, size: st.Size, modTime: modTime, localMediaPath: localPath,
		}), true
	}

	if kit.IsAudioPreviewExt(path) {
		if ex.host.CanOpenInLocalHostShell(serverID) && kit.FileExistsOnDisk(path) {
			return ex.attachRemoteFilePreviewGit(serverID, path, modTime, fileLoadResult{
				kind: fileKindAudio, size: st.Size, modTime: modTime,
			}), true
		}
		if st.Size > kit.FilePreviewMaxRemoteAudioSize {
			return ex.attachRemoteFilePreviewGit(serverID, path, modTime, fileLoadResult{kind: fileKindBinary, size: st.Size, modTime: modTime}), true
		}
		localPath, dlErr := ex.host.FetchNodeMediaToCache(parentCtx, serverID, path, st.Size, modTime, kit.FilePreviewMaxRemoteAudioSize, ".wav")
		if dlErr != nil {
			return fileLoadResult{kind: fileKindError, errText: dlErr.Error()}, true
		}
		key := kit.QualifyServerEntityID(kit.NormalizeServerID(serverID), path)
		ex.host.CacheRemoteAudioPath(key, localPath)
		return ex.attachRemoteFilePreviewGit(serverID, path, modTime, fileLoadResult{
			kind: fileKindAudio, size: st.Size, modTime: modTime, localMediaPath: localPath,
		}), true
	}

	if kit.IsPDFPreviewExt(path) || st.Kind == "pdf" {
		if st.Size > kit.FilePreviewMaxRemotePDFSize {
			return ex.attachRemoteFilePreviewGit(serverID, path, modTime, fileLoadResult{kind: fileKindBinary, size: st.Size, modTime: modTime}), true
		}
		localPath, dlErr := ex.host.FetchNodeMediaToCache(parentCtx, serverID, path, st.Size, modTime, kit.FilePreviewMaxRemotePDFSize, ".pdf")
		if dlErr != nil {
			return fileLoadResult{kind: fileKindError, errText: dlErr.Error()}, true
		}
		return ex.attachRemoteFilePreviewGit(serverID, path, modTime, fileLoadResult{
			kind: fileKindPDF, size: st.Size, modTime: modTime, localMediaPath: localPath,
		}), true
	}

	if previewfmt.IsSQLitePath(path) || st.Kind == "sqlite" {
		if kit.PlatformDesktop && st.Size <= kit.FilePreviewMaxRemoteSQLiteSize {
			localPath, dlErr := ex.host.FetchNodeMediaToCache(parentCtx, serverID, path, st.Size, modTime, kit.FilePreviewMaxRemoteSQLiteSize, ".sqlite")
			if dlErr != nil {
				return fileLoadResult{kind: fileKindError, errText: dlErr.Error()}, true
			}
			return ex.attachRemoteFilePreviewGit(serverID, path, modTime, fileLoadResult{
				kind: fileKindSQLite, size: st.Size, modTime: modTime,
				localMediaPath: localPath, sqlite: loadSQLitePreview(parentCtx, localPath),
			}), true
		}
		return ex.attachRemoteFilePreviewGit(serverID, path, modTime, fileLoadResult{kind: fileKindBinary, size: st.Size, modTime: modTime}), true
	}

	if kit.IsImageFileExt(path) || st.Kind == "image" {
		if st.Size > kit.FilePreviewMaxImageSize {
			return ex.attachRemoteFilePreviewGit(serverID, path, modTime, fileLoadResult{kind: fileKindBinary, size: st.Size, modTime: modTime}), true
		}
		data, rErr := ex.host.ReadNodeFileBytesFast(parentCtx, serverID, path, st.Size, kit.FilePreviewMaxImageSize)
		if rErr != nil {
			return fileLoadResult{kind: fileKindError, errText: rErr.Error()}, true
		}
		var src ui.ImageSource
		var err error
		if strings.EqualFold(filepath.Ext(path), ".svg") {
			src, err = ui.ParseSVG(data)
		} else {
			src, err = ui.DecodeBitmap(data)
		}
		if err != nil || src == nil {
			return ex.attachRemoteFilePreviewGit(serverID, path, modTime, fileLoadResult{kind: fileKindBinary, size: st.Size, modTime: modTime}), true
		}
		w, h := ui.ImageSize(src)
		return ex.attachRemoteFilePreviewGit(serverID, path, modTime, fileLoadResult{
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
	return ex.attachRemoteFilePreviewGit(serverID, path, modTime, res), true
}

func (ex *Controller) loadFilePreviewDataRemote(parentCtx context.Context, serverID, path string, targetLine int) fileLoadResult {
	if parentCtx == nil {
		parentCtx = context.Background()
	}
	if !ex.host.HasControlBackendFor(serverID) {
		return fileLoadResult{kind: fileKindError, errText: "host disconnected"}
	}
	ctx, cancel := context.WithTimeout(parentCtx, 10*time.Second)
	defer cancel()

	var st kongrpc.FSStatOutput
	_, err := ex.host.CallServerNode(ctx, serverID, "fs.stat", kongrpc.FSStatInput{Path: path}, &st)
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

	limit := int64(kit.FilePreviewMaxBytes)
	if targetLine > 0 && st.Size > limit {
		limit = int64(kit.FilePreviewMaxLineBytes)
	}
	raw, totalSize, truncated, rErr := ex.host.ReadNodeFileBytes(ctx, serverID, path, limit)
	if rErr != nil {
		return fileLoadResult{kind: fileKindError, errText: rErr.Error()}
	}
	if totalSize == 0 {
		totalSize = st.Size
	}
	res := classifyLoadedTextBytesFS(ex.host.PreviewNodeFS(ctx, serverID), path, totalSize, modTime, raw, truncated)
	if res.text != "" {
		res.tokens = estimateTextTokens(res.text)
	}
	return ex.attachRemoteFilePreviewGit(serverID, path, modTime, res)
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
			return fileLoadResult{kind: fileKindBinary, size: info.Size(), modTime: info.ModTime()}
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return fileLoadResult{kind: fileKindError, errText: err.Error()}
		}
		var src ui.ImageSource
		if strings.EqualFold(filepath.Ext(path), ".svg") {
			src, err = ui.ParseSVG(data)
		} else {
			src, err = ui.DecodeBitmap(data)
		}
		if err != nil || src == nil {
			return fileLoadResult{kind: fileKindBinary, size: info.Size(), modTime: info.ModTime()}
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
	f, err := os.Open(path)
	if err != nil {
		return fileLoadResult{kind: fileKindError, errText: err.Error()}
	}
	defer f.Close()

	raw, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return fileLoadResult{kind: fileKindError, errText: err.Error()}
	}
	truncated := int64(len(raw)) > limit
	if truncated {
		raw = raw[:limit]
	}

	return classifyLoadedTextBytes(path, info.Size(), info.ModTime(), raw, truncated)
}

func classifyLoadedTextBytes(path string, size int64, modTime time.Time, raw []byte, truncated bool) fileLoadResult {
	return classifyLoadedTextBytesFS(previewfs.NoopFS{}, path, size, modTime, raw, truncated)
}

func classifyLoadedTextBytesFS(pfs previewfs.FS, path string, size int64, modTime time.Time, raw []byte, truncated bool) fileLoadResult {
	csvFile := kit.IsCSVPreviewExt(path)
	sampleLen := min(len(raw), 8192)
	if !csvFile && sampleLen > 0 && slices.Index(raw[:sampleLen], 0) >= 0 {
		return fileLoadResult{kind: fileKindBinary, size: size, modTime: modTime}
	}

	var text string
	if csvFile {
		text = decodeCSVText(raw)
		if strings.ContainsRune(text, '\x00') {
			return fileLoadResult{kind: fileKindBinary, size: size, modTime: modTime}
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
	var agentContext *agentContextPreview
	var jsonlData *jsonlPreviewData
	var notebookData *notebookPreviewData
	var patchData *kit.PatchPreviewData
	var configData *configPreviewData
	var envData *envPreviewData
	switch {
	case kit.IsMarkdownFileExt(path):
		kind = fileKindMarkdown
		frontMatter = parseMarkdownFrontMatterFS(pfs, path, text)
		agentContext = parseAgentContextPreviewFS(pfs, path, text)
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
		kind:         kind,
		size:         size,
		modTime:      modTime,
		truncated:    truncated,
		text:         text,
		csv:          csvData,
		frontMatter:  frontMatter,
		agentContext: agentContext,
		jsonl:        jsonlData,
		notebook:     notebookData,
		patch:        patchData,
		config:       configData,
		env:          envData,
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
	fp.loading = false
	fp.kind = res.kind
	fp.errText = res.errText
	fp.fileSize = res.size
	fp.modTime = res.modTime
	fp.mediaView.localMediaPath = res.localMediaPath
	fp.truncated = res.truncated
	fp.frontMatter = res.frontMatter
	fp.agentContext = res.agentContext
	fp.richView.jsonlData = res.jsonl
	fp.richView.notebookData = res.notebook
	fp.richView.patchData = res.patch
	fp.richView.sqliteData = res.sqlite
	fp.richView.configData = res.config
	fp.richView.envData = res.env
	fp.tokenEstimate = res.tokens
	fp.git = res.git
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
	fp.mdView.mdScroll = ui.ScrollState{}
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

	// Deferred: an HTML page may load from fp.textContent, set below.
	defer ex.syncFilePreviewRichMedia(fp)

	if res.kind != fileKindCode && res.kind != fileKindMarkdown && res.kind != fileKindCSV &&
		res.kind != fileKindHTML && res.kind != fileKindJSONL && res.kind != fileKindNotebook &&
		res.kind != fileKindPatch && res.kind != fileKindConfig && res.kind != fileKindEnv {
		fp.textContent = ""
		fp.lineCount = 0
		fp.langName = ""
		fp.edState.Buffer = nil
		fp.pendingJumpSeq = 0
		fp.appliedJumpSeq = 0
		return
	}

	fp.textContent = res.text
	buf := editor.NewBuffer(res.text)
	lang := editor.LanguageForText(filepath.Base(fp.path), res.text)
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
	if fp.openSourceOnLoad {
		fp.setPreviewMode(false)
		fp.openSourceOnLoad = false
	}
	fp.triggerJump()
}

// ============================================================================
// File Type Helpers & Aesthetics
// ============================================================================
