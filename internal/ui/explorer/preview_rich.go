package explorer

import (
	"bytes"
	"encoding/csv"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/video"
	"golang.org/x/text/encoding/simplifiedchinese"
	unicodeenc "golang.org/x/text/encoding/unicode"
	"golang.org/x/text/transform"
	"io"
	"kong/internal/ui/kit"
	"math"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	filePreviewCSVMaxRows     = 5000
	filePreviewCSVMaxCols     = 128
	filePreviewCSVSniffBytes  = 64 * 1024
	filePreviewCSVWidthMin    = 64
	filePreviewCSVWidthMax    = 320
	filePreviewVideoPollDelay = 120 * time.Millisecond
)

// ============================================================================
// Adaptive File Type Detection
// ============================================================================

// ============================================================================
// CSV Parsing
// ============================================================================

type csvPreviewColumn struct {
	Title   string
	Numeric bool
	Width   float32
}

type csvPreviewData struct {
	Rows             [][]string // Rows[0] is the header when HasHeader is set.
	Columns          []csvPreviewColumn
	HasHeader        bool
	Delimiter        rune
	TruncatedRows    bool
	TruncatedColumns bool
}

func (d *csvPreviewData) dataRowCount() int {
	if d == nil {
		return 0
	}
	if d.HasHeader {
		return max(0, len(d.Rows)-1)
	}
	return len(d.Rows)
}

func (d *csvPreviewData) headerOffset() int {
	if d != nil && d.HasHeader {
		return 1
	}
	return 0
}

// parseCSVPreview decodes text and builds a table model. It sniffs the
// delimiter, keeps a header when the first row looks like one, and caps
// rows and columns so a very large file stays responsive.
func parseCSVPreview(text, path string) *csvPreviewData {
	if strings.ContainsRune(text, '\x00') {
		return nil
	}
	text = strings.TrimPrefix(text, "\uFEFF")
	if strings.TrimSpace(text) == "" {
		return &csvPreviewData{Delimiter: sniffCSVDelimiter(text, path)}
	}

	delim := sniffCSVDelimiter(text, path)
	records, rowsTruncated, colsTruncated := readCSVLimited(text, delim, filePreviewCSVMaxRows+1, filePreviewCSVMaxCols)
	if len(records) == 0 {
		return &csvPreviewData{Delimiter: delim}
	}

	maxRecords := filePreviewCSVMaxRows + 1 // the rows shown, and the header when there is one.
	data := &csvPreviewData{
		Rows:             records,
		HasHeader:        !firstRowLooksNumeric(records[0]),
		Delimiter:        delim,
		TruncatedRows:    rowsTruncated || len(records) > maxRecords,
		TruncatedColumns: colsTruncated,
	}
	if len(data.Rows) > maxRecords {
		data.Rows = data.Rows[:maxRecords]
	}
	data.Columns = buildCSVPreviewColumns(data)
	return data
}

func readCSVLimited(text string, delim rune, maxRows, maxCols int) (rows [][]string, rowsTruncated, colsTruncated bool) {
	r := csv.NewReader(strings.NewReader(text))
	r.Comma = delim
	r.FieldsPerRecord = -1
	r.LazyQuotes = true
	r.TrimLeadingSpace = false

	rows = make([][]string, 0, min(maxRows, 512))
	for len(rows) < maxRows {
		record, err := r.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			if len(rows) == 0 {
				return nil, false, false
			}
			break
		}
		if len(record) > maxCols {
			record = record[:maxCols]
			colsTruncated = true
		}
		rows = append(rows, record)
	}
	if len(rows) >= maxRows {
		if _, err := r.Read(); err == nil {
			rowsTruncated = true
		}
	}
	return rows, rowsTruncated, colsTruncated
}

// sniffCSVDelimiter picks the delimiter that gives the most consistent
// field count across the first lines. It reads outside quotes so values
// that contain delimiters do not skew the sample.
func sniffCSVDelimiter(text, path string) rune {
	switch strings.ToLower(kit.RemotePathExt(path)) {
	case ".tsv", ".tab":
		return '\t'
	}
	sample := text
	if len(sample) > filePreviewCSVSniffBytes {
		sample = sample[:filePreviewCSVSniffBytes]
	}
	lines := strings.Split(sample, "\n")
	if len(lines) > 200 {
		lines = lines[:200]
	}

	candidates := []rune{',', '\t', ';', '|'}
	best := ','
	bestScore := -1.0
	for _, delim := range candidates {
		counts := make([]int, 0, len(lines))
		for _, line := range lines {
			if strings.TrimSpace(line) == "" {
				continue
			}
			n := countDelimiterOutsideQuotes(line, delim)
			if n > 0 {
				counts = append(counts, n)
			}
		}
		if len(counts) == 0 {
			continue
		}
		modeCount, modeFreq := 0, 0
		for _, n := range counts {
			freq := 0
			for _, m := range counts {
				if m == n {
					freq++
				}
			}
			if freq > modeFreq || (freq == modeFreq && n > modeCount) {
				modeCount, modeFreq = n, freq
			}
		}
		score := float64(modeFreq) + float64(modeCount)/100
		if score > bestScore {
			best, bestScore = delim, score
		}
	}
	return best
}

func countDelimiterOutsideQuotes(line string, delim rune) int {
	inQuotes := false
	count := 0
	for _, r := range line {
		switch {
		case r == '"':
			inQuotes = !inQuotes
		case r == delim && !inQuotes:
			count++
		}
	}
	return count
}

func firstRowLooksNumeric(header []string) bool {
	nonEmpty := 0
	numeric := 0
	for _, cell := range header {
		v := strings.TrimSpace(cell)
		if v == "" {
			continue
		}
		nonEmpty++
		if csvCellNumber(v) != nil {
			numeric++
		}
	}
	return nonEmpty > 0 && numeric == nonEmpty
}

func buildCSVPreviewColumns(data *csvPreviewData) []csvPreviewColumn {
	colCount := 0
	for _, row := range data.Rows {
		colCount = max(colCount, len(row))
	}
	if colCount == 0 {
		return nil
	}
	header := data.Rows[0]
	columns := make([]csvPreviewColumn, colCount)
	for i := range columns {
		title := ""
		if data.HasHeader && i < len(header) {
			title = strings.TrimSpace(header[i])
		}
		columns[i].Title = title
		num, total := 0, 0
		for r := data.headerOffset(); r < len(data.Rows); r++ {
			if i >= len(data.Rows[r]) {
				continue
			}
			v := strings.TrimSpace(data.Rows[r][i])
			if v == "" {
				continue
			}
			total++
			if csvCellNumber(v) != nil {
				num++
			}
		}
		columns[i].Numeric = total > 0 && num*10 >= total*9
		columns[i].Width = estimateCSVColumnWidth(columns[i].Title, data, i)
	}
	return columns
}

func estimateCSVColumnWidth(title string, data *csvPreviewData, col int) float32 {
	units := displayTextUnits(title)
	sampleEnd := min(len(data.Rows), data.headerOffset()+200)
	for r := data.headerOffset(); r < sampleEnd; r++ {
		if col < len(data.Rows[r]) {
			units = max(units, displayTextUnits(data.Rows[r][col]))
		}
	}
	w := float32(22) + float32(min(units, 48))*6.4
	return max(filePreviewCSVWidthMin, min(filePreviewCSVWidthMax, w))
}

func displayTextUnits(s string) int {
	units := 0
	for _, r := range s {
		if unicode.Is(unicode.Han, r) || unicode.Is(unicode.Hangul, r) || unicode.Is(unicode.Hiragana, r) || unicode.Is(unicode.Katakana, r) {
			units += 2
		} else {
			units++
		}
	}
	return units
}

func csvCellNumber(v string) *float64 {
	s := strings.TrimSpace(v)
	if s == "" {
		return nil
	}
	s = strings.ReplaceAll(s, ",", "")
	s = strings.TrimSuffix(s, "%")
	s = strings.TrimPrefix(s, "$")
	s = strings.TrimPrefix(s, "¥")
	s = strings.TrimPrefix(s, "€")
	s = strings.TrimPrefix(s, "£")
	if s == "" {
		return nil
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return nil
	}
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return nil
	}
	return &f
}

// decodeCSVText turns UTF-8, UTF-16 with a BOM, or GB18030 bytes into
// valid UTF-8, as exported spreadsheets use all three.
func decodeCSVText(raw []byte) string {
	switch {
	case bytes.HasPrefix(raw, []byte{0xef, 0xbb, 0xbf}):
		raw = raw[3:]
	case bytes.HasPrefix(raw, []byte{0xff, 0xfe}):
		dec := unicodeenc.UTF16(unicodeenc.LittleEndian, unicodeenc.IgnoreBOM).NewDecoder()
		if out, _, err := transform.Bytes(dec, raw[2:]); err == nil {
			return string(out)
		}
	case bytes.HasPrefix(raw, []byte{0xfe, 0xff}):
		dec := unicodeenc.UTF16(unicodeenc.BigEndian, unicodeenc.IgnoreBOM).NewDecoder()
		if out, _, err := transform.Bytes(dec, raw[2:]); err == nil {
			return string(out)
		}
	}
	if utf8.Valid(raw) {
		return string(raw)
	}
	if out, _, err := transform.Bytes(simplifiedchinese.GB18030.NewDecoder(), raw); err == nil && utf8.Valid(out) {
		return string(out)
	}
	return strings.ToValidUTF8(string(raw), "�")
}

// ============================================================================
// Preview Pane Rich Media Lifecycle
// ============================================================================

func (ex *Controller) destroyFilePreviewPane(blockID string) {
	if fp := ex.previews[blockID]; fp != nil {
		fp.stopLoading()
		fp.releasePicture()
		fp.translation.forget()
		fp.closeVideoPlayer(ex)
		fp.closeDocView()
	}
	delete(ex.previews, blockID)
}

func (fp *filePreviewPane) closeVideoPlayer(ex *Controller) {
	if fp.mediaView.videoPlayer != nil {
		if ex != nil {
			ex.host.ReleaseBorrowedVideoPlayer(fp.mediaView.videoPlayer)
		}
		fp.mediaView.videoPlayer.Close()
		fp.mediaView.videoPlayer = nil
	}
	fp.closePlatformVideoPlayer()
	fp.mediaView.videoPath = ""
	fp.mediaView.videoModTime = time.Time{}
	fp.mediaView.videoErr = ""
}

func (ex *Controller) pauseAllVideoPreviews() {
	for _, fp := range ex.previews {
		if fp == nil {
			continue
		}
		if fp.mediaView.videoPlayer != nil && fp.mediaView.videoPlayer.Playing() {
			fp.mediaView.videoPlayer.Pause()
		}
		fp.pausePlatformVideoPlayer()
	}
	ex.host.PauseInlineMarkdownVideo()
}

func (fp *filePreviewPane) closeDocView() {
	if fp.richView.docView != nil {
		fp.richView.docView.Destroy()
		fp.richView.docView = nil
	}
	fp.closeDocMount()
	fp.releaseDocRoute()
	fp.richView.docRouteID = ""
	fp.richView.docErr = ""
	fp.richView.asset.loaded = ""
}

func (fp *filePreviewPane) closeDocMount() {
	if fp.richView.docMount != nil {
		fp.richView.docMount.Close()
		fp.richView.docMount = nil
	}
}

func (fp *filePreviewPane) releaseDocRoute() {
	if fp.richView.docRoute != nil {
		fp.richView.docRoute.Release()
	}
	fp.richView.docRoute, fp.richView.docRoutePage = nil, nil
}

// docRouteTarget is the other computer the pane's HTML belongs to, whose
// traffic must leave from there, "" for anything else.
func (ex *Controller) docRouteTarget(fp *filePreviewPane) string {
	if fp.kind != fileKindHTML || ex.host.CanOpenInLocalHostShell(fp.serverID) {
		return ""
	}
	return fp.serverID
}

// awaitDocRoute reports whether the view of another computer's HTML must wait
// for the route to it; the view is made once that is ready.
func (ex *Controller) awaitDocRoute(fp *filePreviewPane) bool {
	if fp.richView.docRoutePage != nil {
		return false
	}
	if fp.richView.docRoute != nil {
		return true
	}
	route, ok := ex.host.OpenWebRoute(fp.richView.docRouteID)
	if !ok {
		return false
	}
	fp.richView.docRoute, fp.richView.docErr = route, ""
	route.WhenReady(func(page mygo.PageOptions, err error) {
		if fp.richView.docRoute != route {
			return
		}
		if err != nil {
			fp.releaseDocRoute()
			fp.richView.docErr = err.Error()
		} else {
			fp.richView.docRoutePage = &page
			fp.ensureDocView(ex)
		}
		ex.host.InvalidateAllWindows()
	})
	return true
}

func (fp *filePreviewPane) ensureVideoPlayer(ex *Controller) {
	source := fp.videoSourcePath()
	if !ex.host.RuntimeReady() || fp.mediaView.videoPlayer != nil || fp.hasPlatformVideoPlayer() || source == "" {
		return
	}
	if fp.ensurePlatformVideoPlayer(ex) {
		return
	}
	var (
		player *ui.VideoPlayer
		err    error
	)
	if strings.HasPrefix(source, "http://") || strings.HasPrefix(source, "https://") {
		player, err = video.OpenURL(source)
	} else {
		player, err = video.Open(source)
	}
	if err != nil {
		fp.mediaView.videoErr = err.Error()
		fp.mediaView.videoPath = source
		fp.mediaView.videoModTime = fp.modTime
		return
	}
	player.SetMuted(fp.mediaView.videoMuted)
	player.SetLoop(fp.mediaView.videoLoop)
	player.Pause()
	fp.mediaView.videoPlayer = player
	fp.mediaView.videoPath = source
	fp.mediaView.videoModTime = fp.modTime
	fp.mediaView.videoErr = ""
}

func (fp *filePreviewPane) ensureDocView(ex *Controller) {
	if !ex.host.RuntimeReady() || ex.host.MainWindow() == nil || ex.host.MainWindow().IsDestroyed() {
		return
	}
	if fp.richView.docView == nil || fp.richView.docView.IsDestroyed() {
		options := mygo.PageOptions{Untrusted: true}
		fp.richView.docRouteID = ex.docRouteTarget(fp)
		if fp.richView.docRouteID != "" {
			if ex.awaitDocRoute(fp) {
				return
			}
			if fp.richView.docRoutePage != nil {
				options = *fp.richView.docRoutePage
			}
		}
		background := "#ffffff"
		if fp.kind == fileKindAsset {
			if fp.richView.asset.query == "" {
				return // the first render says how the viewer looks
			}
			background = fp.richView.asset.background
		}
		wv, err := ex.host.MainWindow().NewWebView(mygo.WebViewOptions{BackgroundColor: background, Page: options})
		if err != nil {
			fp.richView.docErr = err.Error()
			return
		}
		fp.richView.docView = wv
		fp.richView.docKind = fp.kind
		fp.richView.docErr = ""
		if fp.richView.docRoute != nil {
			fp.richView.docRoute.Attach(wv)
		}
		wv.Page().OnWillNavigate(func(e *mygo.NavigateEvent) {
			u, err := url.Parse(e.URL)
			if err != nil || u.Scheme == "" || u.Scheme == "file" || u.Scheme == "about" {
				return
			}
			if strings.EqualFold(u.Scheme, htmlPreviewScheme) {
				if !ex.handleHTMLPreviewNavigate(fp, u, e.UserInitiated) {
					e.PreventDefault()
				}
				return
			}
			e.PreventDefault()
			if e.UserInitiated {
				ex.host.OpenInternalBrowserURL(previewHostBlockID(fp.blockID), fp.serverID, e.URL)
			}
		})
		wv.Page().SetWindowOpenHandler(func(req mygo.WindowOpenRequest) *mygo.WindowOptions {
			if req.UserInitiated || !ex.host.IsDesktopPlatform() {
				if u, err := url.Parse(req.URL); err == nil && strings.EqualFold(u.Scheme, htmlPreviewScheme) {
					ex.openHTMLPreviewRelativeFile(fp, u)
					return nil
				}
				ex.host.OpenInternalBrowserURL(previewHostBlockID(fp.blockID), fp.serverID, req.URL)
			}
			return nil
		})
	}
	if fp.kind == fileKindHTML {
		if proxy, isLocal := ex.htmlPreviewFileProxy(fp); proxy != nil {
			if rootDir, entryRel, ok := resolveHTMLPreviewMount(fp.projectRoot, fp.path); ok {
				page := fp.richView.docView.Page()
				reusedMount := fp.richView.docMount.Matches(fp.serverID, isLocal, rootDir, entryRel, page)
				if !reusedMount {
					fp.closeDocMount()
					fp.richView.docMount = defaultHTMLPreviewRegistry.Mount(fp.serverID, isLocal, rootDir, entryRel, page, proxy)
				}
				if fp.richView.docMount != nil {
					targetURL := fp.richView.docMount.URL()
					if reusedMount && sameBaseURL(page.URL(), targetURL) {
						page.ReloadIgnoringCache()
						fp.richView.docErr = ""
						return
					}
					if err := page.LoadURL(targetURL); err != nil {
						fp.richView.docErr = err.Error()
					} else {
						fp.richView.docErr = ""
					}
					return
				}
			}
		}
		fp.closeDocMount()
		fp.richView.docView.Page().LoadHTML(fp.textContent, "")
		fp.richView.docErr = ""
		return
	}
	if fp.kind == fileKindAsset {
		ex.loadAssetViewer(fp)
		return
	}
	source := fp.mediaSourcePath()
	fp.closeDocMount()
	if err := fp.richView.docView.Page().LoadFile(source); err != nil {
		fp.richView.docErr = err.Error()
	} else {
		fp.richView.docErr = ""
	}
}

// loadAssetViewer mounts the pane's asset and opens the viewer page on it.
func (ex *Controller) loadAssetViewer(fp *filePreviewPane) {
	proxy, isLocal := ex.htmlPreviewFileProxy(fp)
	rootDir, entryRel, ok := resolveHTMLPreviewMount(fp.projectRoot, fp.path)
	if proxy == nil || !ok {
		fp.richView.docErr = os.ErrNotExist.Error()
		return
	}
	page := fp.richView.docView.Page()
	if !fp.richView.docMount.Matches(fp.serverID, isLocal, rootDir, entryRel, page) {
		fp.closeDocMount()
		fp.richView.docMount = defaultHTMLPreviewRegistry.Mount(fp.serverID, isLocal, rootDir, entryRel, page, proxy)
	}
	if fp.richView.docMount == nil {
		return
	}
	fp.richView.docErr = ""
	if err := page.LoadURL(fp.richView.docMount.assetViewerURL(fp.richView.asset.kind, fp.fileSize, fp.richView.asset.query)); err != nil {
		fp.richView.docErr = err.Error()
	}
}

// htmlPreviewFileProxy picks the kong-file:// backing reader for fp:
// local files on this machine read directly from disk, remote host files proxy
// through the owning node, and virtual buffers without a disk file fall back
// to inline LoadHTML.
func (ex *Controller) htmlPreviewFileProxy(fp *filePreviewPane) (proxy htmlPreviewFileProxy, local bool) {
	if fp == nil || strings.TrimSpace(fp.path) == "" {
		return nil, false
	}
	if ex.host.CanOpenInLocalHostShell(fp.serverID) {
		if kit.FileExistsOnDisk(fp.path) {
			return serveLocalHTMLFile, true
		}
		return nil, false
	}
	return ex.host.ProxyNodeFile, false
}

func sameBaseURL(cur, target string) bool {
	if cur == target {
		return true
	}
	base, _, found := strings.Cut(cur, "#")
	return found && base == target
}

func (ex *Controller) handleHTMLPreviewNavigate(fp *filePreviewPane, u *url.URL, userInitiated bool) bool {
	m := fp.richView.docMount
	if m == nil || !m.OwnsURL(u) {
		return false
	}
	targetPath, ok := m.ResolveURLPath(u.Path)
	if !ok {
		return false
	}
	if userInitiated && !kit.IsHTMLPreviewExt(targetPath) {
		ex.openHTMLPreviewFileInRightPanel(fp, targetPath)
		return false
	}
	return true
}

func (ex *Controller) openHTMLPreviewRelativeFile(fp *filePreviewPane, u *url.URL) {
	m := fp.richView.docMount
	if m == nil || !m.OwnsURL(u) {
		return
	}
	targetPath, ok := m.ResolveURLPath(u.Path)
	if !ok {
		return
	}
	ex.openHTMLPreviewFileInRightPanel(fp, targetPath)
}

func (ex *Controller) openHTMLPreviewFileInRightPanel(fp *filePreviewPane, targetPath string) {
	blockID := previewHostBlockID(fp.blockID)
	projRoot := fp.projectRoot
	serverID := fp.serverID
	ex.host.PostUIUpdate(func() {
		ex.openFilePreviewFromBlock(blockID, projRoot, kit.FilePreviewTarget{
			Path:     targetPath,
			ServerID: serverID,
		})
	})
}

// syncFilePreviewRichMedia keeps the native video player and web view in
// step with the file the pane shows now.
func (ex *Controller) syncFilePreviewRichMedia(fp *filePreviewPane) {
	videoSource := fp.videoSourcePath()
	if (fp.mediaView.videoPlayer != nil || fp.hasPlatformVideoPlayer()) &&
		(fp.kind != fileKindVideo || fp.mediaView.videoPath != videoSource || !fp.mediaView.videoModTime.Equal(fp.modTime)) {
		fp.closeVideoPlayer(ex)
	}
	// A view made for one computer's traffic never shows another's file.
	if fp.richView.docView != nil || fp.richView.docRoute != nil || fp.richView.docMount != nil {
		if fp.kind != fp.richView.docKind || fp.richView.docRouteID != ex.docRouteTarget(fp) {
			fp.closeDocView()
		}
	}

	switch fp.kind {
	case fileKindVideo:
		if fp.mediaView.videoPlayer == nil && !fp.hasPlatformVideoPlayer() && fp.mediaView.videoPath == "" && videoSource != "" {
			fp.ensureVideoPlayer(ex)
		}
	case fileKindHTML, fileKindPDF:
		fp.ensureDocView(ex)
	}
}
