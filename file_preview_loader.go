package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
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
	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
)

var filePreviewGitCache = previewfs.NewGitCache()

func (a *app) previewNodeCaller(serverID string) previewfs.CallFunc {
	return func(ctx context.Context, method string, in any, out any) error {
		_, err := a.callServerNode(ctx, serverID, method, in, out)
		return err
	}
}

func (a *app) loadGitFileInfoForServer(serverID, targetPath string, modTime time.Time) previewfs.GitFileInfo {
	if targetPath == "" {
		return previewfs.GitFileInfo{}
	}
	key := qualifyServerEntityID(serverID, filepath.Clean(targetPath))
	return previewfs.LoadGitFileInfo(filePreviewGitCache, a.previewNodeCaller(serverID), key, targetPath, modTime)
}

func (a *app) filePreviewGitDiffForServer(serverID string, info previewfs.GitFileInfo, targetPath string) (string, string, error) {
	return previewfs.LoadGitDiff(a.previewNodeCaller(serverID), info, targetPath)
}

func (a *app) attachRemoteFilePreviewGit(serverID, path string, modTime time.Time, res fileLoadResult) fileLoadResult {
	if !modTime.IsZero() {
		res.git = a.loadGitFileInfoForServer(serverID, path, modTime)
	}
	return res
}

func (a *app) loadRemoteMediaPreviewData(parentCtx context.Context, serverID, path string, st kongrpc.FSStatOutput, modTime time.Time) (fileLoadResult, bool) {
	if isVideoPreviewExt(path) {
		if a.winLifecycle.runtimeReady {
			if streamURL := a.remoteMediaStreamURL(serverID, path); streamURL != "" {
				return a.attachRemoteFilePreviewGit(serverID, path, modTime, fileLoadResult{
					kind: fileKindVideo, size: st.Size, modTime: modTime, localMediaPath: streamURL,
				}), true
			}
		}
		if st.Size > filePreviewMaxRemoteVideoSize {
			return a.attachRemoteFilePreviewGit(serverID, path, modTime, fileLoadResult{kind: fileKindBinary, size: st.Size, modTime: modTime}), true
		}
		localPath, dlErr := a.fetchNodeMediaToCache(parentCtx, serverID, path, st.Size, modTime, filePreviewMaxRemoteVideoSize, ".mp4")
		if dlErr != nil {
			return fileLoadResult{kind: fileKindError, errText: dlErr.Error()}, true
		}
		return a.attachRemoteFilePreviewGit(serverID, path, modTime, fileLoadResult{
			kind: fileKindVideo, size: st.Size, modTime: modTime, localMediaPath: localPath,
		}), true
	}

	if isAudioPreviewExt(path) {
		if a.canOpenInLocalHostShell(serverID) && fileExistsOnDisk(path) {
			return a.attachRemoteFilePreviewGit(serverID, path, modTime, fileLoadResult{
				kind: fileKindAudio, size: st.Size, modTime: modTime,
			}), true
		}
		if st.Size > filePreviewMaxRemoteAudioSize {
			return a.attachRemoteFilePreviewGit(serverID, path, modTime, fileLoadResult{kind: fileKindBinary, size: st.Size, modTime: modTime}), true
		}
		localPath, dlErr := a.fetchNodeMediaToCache(parentCtx, serverID, path, st.Size, modTime, filePreviewMaxRemoteAudioSize, ".wav")
		if dlErr != nil {
			return fileLoadResult{kind: fileKindError, errText: dlErr.Error()}, true
		}
		key := qualifyServerEntityID(normalizeServerID(serverID), path)
		a.agent.statCaches.remoteAudioMu.Lock()
		if a.agent.statCaches.remoteAudioCache == nil {
			a.agent.statCaches.remoteAudioCache = make(map[string]string)
		}
		a.agent.statCaches.remoteAudioCache[key] = localPath
		a.agent.statCaches.remoteAudioMu.Unlock()
		return a.attachRemoteFilePreviewGit(serverID, path, modTime, fileLoadResult{
			kind: fileKindAudio, size: st.Size, modTime: modTime, localMediaPath: localPath,
		}), true
	}

	if isPDFPreviewExt(path) || st.Kind == "pdf" {
		if st.Size > filePreviewMaxRemotePDFSize {
			return a.attachRemoteFilePreviewGit(serverID, path, modTime, fileLoadResult{kind: fileKindBinary, size: st.Size, modTime: modTime}), true
		}
		localPath, dlErr := a.fetchNodeMediaToCache(parentCtx, serverID, path, st.Size, modTime, filePreviewMaxRemotePDFSize, ".pdf")
		if dlErr != nil {
			return fileLoadResult{kind: fileKindError, errText: dlErr.Error()}, true
		}
		return a.attachRemoteFilePreviewGit(serverID, path, modTime, fileLoadResult{
			kind: fileKindPDF, size: st.Size, modTime: modTime, localMediaPath: localPath,
		}), true
	}

	if previewfmt.IsSQLitePath(path) || st.Kind == "sqlite" {
		if kit.PlatformDesktop && st.Size <= filePreviewMaxRemoteSQLiteSize {
			localPath, dlErr := a.fetchNodeMediaToCache(parentCtx, serverID, path, st.Size, modTime, filePreviewMaxRemoteSQLiteSize, ".sqlite")
			if dlErr != nil {
				return fileLoadResult{kind: fileKindError, errText: dlErr.Error()}, true
			}
			return a.attachRemoteFilePreviewGit(serverID, path, modTime, fileLoadResult{
				kind: fileKindSQLite, size: st.Size, modTime: modTime,
				localMediaPath: localPath, sqlite: loadSQLitePreview(parentCtx, localPath),
			}), true
		}
		return a.attachRemoteFilePreviewGit(serverID, path, modTime, fileLoadResult{kind: fileKindBinary, size: st.Size, modTime: modTime}), true
	}

	if isImageFileExt(path) || st.Kind == "image" {
		if st.Size > filePreviewMaxImageSize {
			return a.attachRemoteFilePreviewGit(serverID, path, modTime, fileLoadResult{kind: fileKindBinary, size: st.Size, modTime: modTime}), true
		}
		data, rErr := a.readNodeFileBytesFast(parentCtx, serverID, path, st.Size, filePreviewMaxImageSize)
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
			return a.attachRemoteFilePreviewGit(serverID, path, modTime, fileLoadResult{kind: fileKindBinary, size: st.Size, modTime: modTime}), true
		}
		w, h := ui.ImageSize(src)
		return a.attachRemoteFilePreviewGit(serverID, path, modTime, fileLoadResult{
			kind: fileKindImage, size: st.Size, modTime: modTime, imgSrc: src,
			imgGIF: imagePreviewGIFData(data), imgW: int(w + 0.5), imgH: int(h + 0.5),
			imgHash: sha256.Sum256(data), hasImgHash: true,
		}), true
	}
	return fileLoadResult{}, false
}

func (a *app) loadRemotePlistPreviewData(parentCtx context.Context, serverID, path string, st kongrpc.FSStatOutput, modTime time.Time) (fileLoadResult, bool) {
	if !(previewfmt.IsPlistPath(path) && st.Size <= filePreviewMaxBytes && kit.PlatformDesktop) {
		return fileLoadResult{}, false
	}
	localPath, dlErr := a.fetchNodeMediaToCache(parentCtx, serverID, path, st.Size, modTime, filePreviewMaxBytes, ".plist")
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
	return a.attachRemoteFilePreviewGit(serverID, path, modTime, res), true
}

func (a *app) loadFilePreviewDataRemote(parentCtx context.Context, serverID, path string, targetLine int) fileLoadResult {
	if parentCtx == nil {
		parentCtx = context.Background()
	}
	if !a.hasControlBackendFor(serverID) {
		return fileLoadResult{kind: fileKindError, errText: "host disconnected"}
	}
	ctx, cancel := context.WithTimeout(parentCtx, 10*time.Second)
	defer cancel()

	var st kongrpc.FSStatOutput
	_, err := a.callServerNode(ctx, serverID, "fs.stat", kongrpc.FSStatInput{Path: path}, &st)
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
	if res, ok := a.loadRemoteMediaPreviewData(parentCtx, serverID, path, st, modTime); ok {
		return res
	}
	if res, ok := a.loadRemotePlistPreviewData(parentCtx, serverID, path, st, modTime); ok {
		return res
	}

	limit := int64(filePreviewMaxBytes)
	if targetLine > 0 && st.Size > limit {
		limit = int64(filePreviewMaxLineBytes)
	}
	raw, totalSize, truncated, rErr := a.readNodeFileBytes(ctx, serverID, path, limit)
	if rErr != nil {
		return fileLoadResult{kind: fileKindError, errText: rErr.Error()}
	}
	if totalSize == 0 {
		totalSize = st.Size
	}
	res := classifyLoadedTextBytesFS(previewfs.NodeFS{Ctx: ctx, Gateway: a.gateway(), NodeID: a.targetNodeID(serverID)}, path, totalSize, modTime, raw, truncated)
	if res.text != "" {
		res.tokens = estimateTextTokens(res.text)
	}
	return a.attachRemoteFilePreviewGit(serverID, path, modTime, res)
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

	if isVideoPreviewExt(path) {
		return fileLoadResult{kind: fileKindVideo, size: info.Size(), modTime: info.ModTime()}
	}

	if isAudioPreviewExt(path) {
		return fileLoadResult{kind: fileKindAudio, size: info.Size(), modTime: info.ModTime()}
	}

	if isPDFPreviewExt(path) {
		return fileLoadResult{kind: fileKindPDF, size: info.Size(), modTime: info.ModTime()}
	}

	if isImageFileExt(path) {
		if info.Size() > filePreviewMaxImageSize {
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
			imgGIF:     imagePreviewGIFData(data),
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

	limit := int64(filePreviewMaxBytes)
	if targetLine > 0 && info.Size() > limit {
		limit = int64(filePreviewMaxLineBytes)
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
	csvFile := isCSVPreviewExt(path)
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
	var patchData *patchPreviewData
	var configData *configPreviewData
	var envData *envPreviewData
	switch {
	case isMarkdownFileExt(path):
		kind = fileKindMarkdown
		frontMatter = parseMarkdownFrontMatterFS(pfs, path, text)
		agentContext = parseAgentContextPreviewFS(pfs, path, text)
	case csvFile:
		kind = fileKindCSV
		csvData = parseCSVPreview(text, path)
	case isHTMLPreviewExt(path):
		kind = fileKindHTML
	case previewfmt.IsJSONLExt(path):
		kind = fileKindJSONL
		jsonlData = parseJSONLPreview(text)
	case previewfmt.IsNotebookExt(path):
		kind = fileKindNotebook
		notebookData = parseNotebookPreview(text)
	case previewfmt.IsPatchExt(path):
		kind = fileKindPatch
		patchData = parsePatchPreview(text)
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

func (fp *filePreviewPane) applyLoadResult(a *app, res fileLoadResult) {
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

	a.syncFilePreviewRichMedia(fp)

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

func isImageFileExt(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".bmp", ".tif", ".tiff", ".svg":
		return true
	}
	return false
}

func isMarkdownFileExt(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".md", ".markdown", ".mdx":
		return true
	}
	return false
}

func filePreviewIconForPath(path string) kit.IconRef {
	if path == "" {
		return kit.FileDocIcon
	}
	if strings.EqualFold(filepath.Base(path), "SKILL.md") {
		return kit.SkillIcon
	}
	switch {
	case isVideoPreviewExt(path):
		return kit.FileVideoIcon
	case isAudioPreviewExt(path):
		return agentAudioWaveIcon
	case isImageFileExt(path):
		return kit.FileImageIcon
	case isCSVPreviewExt(path):
		return kit.FileTableIcon
	case isHTMLPreviewExt(path):
		return kit.FileHTMLIcon
	case isPDFPreviewExt(path):
		return kit.FilePDFIcon
	case previewfmt.IsJSONLExt(path):
		return kit.JsonlIcon
	case previewfmt.IsNotebookExt(path):
		return kit.NotebookIcon
	case previewfmt.IsPatchExt(path):
		return kit.PatchIcon
	case previewfmt.IsSQLitePath(path):
		return kit.SqliteIcon
	case previewfmt.IsEnvPath(path):
		return kit.EnvIcon
	case previewfmt.IsConfigExt(path), previewfmt.IsPlistPath(path):
		return kit.ConfigIcon
	case !isMarkdownFileExt(path) && editor.LanguageFor(filepath.Base(path)) != nil:
		return kit.FileCodeIcon
	}
	return kit.FileDocIcon
}

func formatByteSize(n int64) string {
	switch {
	case n < 1024:
		return fmt.Sprintf("%d B", n)
	case n < 1024*1024:
		return fmt.Sprintf("%.1f KB", float64(n)/1024)
	default:
		return fmt.Sprintf("%.1f MB", float64(n)/(1024*1024))
	}
}

func relPathWithinBase(baseDir, targetPath string) (string, bool) {
	if baseDir == "" || targetPath == "" {
		return "", false
	}
	relWithin := func(root, target string) (string, bool) {
		rel, err := filepath.Rel(filepath.Clean(root), filepath.Clean(target))
		if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return "", false
		}
		return filepath.ToSlash(rel), true
	}
	if rel, ok := relWithin(baseDir, targetPath); ok {
		return rel, true
	}
	resolvedBase, errBase := filepath.EvalSymlinks(baseDir)
	resolvedTarget, errTarget := filepath.EvalSymlinks(targetPath)
	if errBase == nil && errTarget == nil {
		return relWithin(resolvedBase, resolvedTarget)
	}
	return "", false
}

// filePreviewCrumbSegments splits the folder of a previewed file into
// breadcrumb labels and the directory each one opens. A file inside the
// project shows project-relative folders; any other path shows home-shortened
// folders with "~" as its first crumb.
func filePreviewCrumbSegments(path, projectRoot string) (labels, dirs []string) {
	if path == "" {
		return nil, nil
	}
	dirAbs := filepath.Clean(filepath.Dir(path))
	if rel, ok := relPathWithinBase(projectRoot, path); ok {
		relDir := filepath.ToSlash(filepath.Dir(rel))
		if relDir == "." || relDir == "/" || relDir == "" {
			return nil, nil
		}
		var parts []string
		for _, part := range strings.Split(relDir, "/") {
			if part != "" {
				parts = append(parts, part)
			}
		}
		if len(parts) == 0 {
			return nil, nil
		}
		// Walk back from the file's folder so labels and targets stay in step
		// even when the project path resolves through a symlink.
		dirs = make([]string, len(parts))
		cur := dirAbs
		for i := len(parts) - 1; i >= 0; i-- {
			dirs[i] = cur
			cur = filepath.Dir(cur)
		}
		return parts, dirs
	}
	display := filepath.ToSlash(pathfmt.ShortenHome(dirAbs))
	if display == "" || display == "." || display == "/" {
		return nil, nil
	}
	rooted := strings.HasPrefix(display, "/")
	cur := ""
	for _, part := range strings.Split(strings.Trim(display, "/"), "/") {
		if part == "" {
			continue
		}
		if cur == "" {
			cur = part
		} else {
			cur += "/" + part
		}
		abs := cur
		if rooted {
			abs = "/" + cur
		}
		labels = append(labels, part)
		dirs = append(dirs, filepath.FromSlash(expandHomePath(abs)))
	}
	return labels, dirs
}

func splitDisplayPath(absPath, projectRoot string) (dirPart, basePart string) {
	if absPath == "" {
		return "", ""
	}
	basePart = filepath.Base(absPath)
	display := absPath
	if rel, ok := relPathWithinBase(projectRoot, absPath); ok {
		display = rel
	}
	if display == absPath {
		display = pathfmt.ShortenHome(absPath)
	}
	dir := filepath.ToSlash(filepath.Dir(display))
	if dir == "." || dir == "/" {
		dir = ""
	}
	return dir, basePart
}

func appEditorTheme(t *ui.Theme, p kit.Palette) *editor.Theme {
	def := editor.DefaultTheme(t)
	ct := *def
	// Non-zero RGB with alpha 0 keeps editor.Theme.resolve() from filling
	// an opaque Background while paint() skips background fills when A == 0,
	// letting reference glass & Classic active/inactive pane surfaces show through.
	ct.Background = ui.Color{R: 1, G: 1, B: 1, A: 0}
	ct.Text = p.Text
	ct.LineNumber = p.Tertiary
	ct.ActiveLineNumber = p.Text
	ct.ActiveLine = p.Text.Alpha(0.035)
	ct.Selection = p.Selection.Alpha(0.28)
	ct.InactiveSelection = p.Selection.Alpha(0.14)
	ct.Cursor = p.Accent
	ct.IndentGuide = p.Border.Alpha(0.65)
	ct.ActiveIndentGuide = p.Muted.Alpha(0.55)
	ct.WrapGuide = p.BorderStrong.Alpha(0.5)
	ct.Match = p.Warning.Alpha(0.28)
	ct.CurrentMatch = p.Accent.Alpha(0.36)
	ct.Error = p.Danger
	ct.Warning = p.Warning
	ct.Info = p.Info
	return &ct
}
