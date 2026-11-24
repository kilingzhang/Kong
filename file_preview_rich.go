package main

import (
	"bytes"
	"encoding/csv"
	"fmt"
	"io"
	"math"
	"net/url"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/video"
	"golang.org/x/text/encoding/simplifiedchinese"
	unicodeenc "golang.org/x/text/encoding/unicode"
	"golang.org/x/text/transform"

	"kong/internal/agentsvc"
	"kong/locales"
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

func isVideoPreviewExt(path string) bool {
	switch strings.ToLower(filepath.Ext(strings.TrimSpace(path))) {
	case ".mp4", ".m4v", ".mov", ".webm", ".mkv", ".avi", ".mpg", ".mpeg", ".3gp", ".ogv", ".m2ts":
		return true
	default:
		return false
	}
}

func isAudioPreviewExt(path string) bool {
	if isVideoPreviewExt(path) {
		return false
	}
	switch strings.ToLower(filepath.Ext(strings.TrimSpace(path))) {
	case ".mp3", ".wav", ".m4a", ".aac", ".ogg", ".oga", ".flac", ".opus", ".aiff", ".aif", ".wma", ".mpga":
		return true
	}
	return agentsvc.IsAudioAttachmentExt(path)
}

func isCSVPreviewExt(path string) bool {
	switch strings.ToLower(filepath.Ext(strings.TrimSpace(path))) {
	case ".csv", ".tsv", ".tab":
		return true
	default:
		return false
	}
}

func isHTMLPreviewExt(path string) bool {
	switch strings.ToLower(filepath.Ext(strings.TrimSpace(path))) {
	case ".html", ".htm", ".xhtml":
		return true
	default:
		return false
	}
}

func isPDFPreviewExt(path string) bool {
	return strings.EqualFold(filepath.Ext(strings.TrimSpace(path)), ".pdf")
}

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
	switch strings.ToLower(filepath.Ext(strings.TrimSpace(path))) {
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

func (a *app) destroyFilePreviewPane(blockID string) {
	if fp := a.filePreviews[blockID]; fp != nil {
		fp.cancelPendingLoad()
		if a.agent.videoPreview.open && a.agent.videoPreview.borrowedFP == fp {
			a.agent.videoPreview.borrowedFP = nil
			a.agent.videoPreview.player = nil
			a.closeVideoPreview()
		}
		fp.closeVideoPlayer()
		fp.closeDocView()
	}
	delete(a.filePreviews, blockID)
}

func (fp *filePreviewPane) closeVideoPlayer() {
	if fp.videoPlayer != nil {
		fp.videoPlayer.Close()
		fp.videoPlayer = nil
	}
	fp.closePlatformVideoPlayer()
	fp.videoPath = ""
	fp.videoModTime = time.Time{}
	fp.videoErr = ""
}

func (a *app) pauseAllVideoPreviews() {
	for _, fp := range a.filePreviews {
		if fp == nil {
			continue
		}
		if fp.videoPlayer != nil && fp.videoPlayer.Playing() {
			fp.videoPlayer.Pause()
		}
		fp.pausePlatformVideoPlayer()
	}
	a.pauseInlineMarkdownVideo()
}

func (fp *filePreviewPane) closeDocView() {
	if fp.docView != nil {
		fp.docView.Destroy()
		fp.docView = nil
	}
	fp.docErr = ""
}

func (fp *filePreviewPane) ensureVideoPlayer(a *app) {
	source := fp.videoSourcePath()
	if !a.runtimeReady || fp.videoPlayer != nil || fp.hasPlatformVideoPlayer() || source == "" {
		return
	}
	if fp.ensurePlatformVideoPlayer(a) {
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
		fp.videoErr = err.Error()
		fp.videoPath = source
		fp.videoModTime = fp.modTime
		return
	}
	player.SetMuted(fp.videoMuted)
	player.SetLoop(fp.videoLoop)
	player.Pause()
	fp.videoPlayer = player
	fp.videoPath = source
	fp.videoModTime = fp.modTime
	fp.videoErr = ""
}

func (fp *filePreviewPane) ensureDocView(a *app) {
	if !a.runtimeReady || a.win == nil || a.win.IsDestroyed() {
		return
	}
	if fp.docView == nil || fp.docView.IsDestroyed() {
		wv, err := a.win.NewWebView(mygo.WebViewOptions{BackgroundColor: "#ffffff", Page: mygo.PageOptions{Untrusted: true}})
		if err != nil {
			fp.docErr = err.Error()
			return
		}
		fp.docView = wv
		fp.docErr = ""
		wv.Page().OnWillNavigate(func(e *mygo.NavigateEvent) {
			u, err := url.Parse(e.URL)
			if err != nil || u.Scheme == "" || u.Scheme == "file" || u.Scheme == "about" {
				return
			}
			e.PreventDefault()
			if e.UserInitiated {
				dest := e.URL
				go func() { _ = mygo.Shell.OpenExternal(dest) }()
			}
		})
	}
	source := fp.mediaSourcePath()
	if fp.kind == fileKindHTML && (a.shouldUseRemoteFS(fp.serverID) || (!fileExistsOnDisk(source) && fp.textContent != "")) {
		fp.docView.Page().LoadHTML(fp.textContent, "")
		fp.docErr = ""
		return
	}
	if err := fp.docView.Page().LoadFile(source); err != nil {
		fp.docErr = err.Error()
	} else {
		fp.docErr = ""
	}
}

// syncFilePreviewRichMedia keeps the native video player and web view in
// step with the file the pane shows now.
func (a *app) syncFilePreviewRichMedia(fp *filePreviewPane) {
	videoSource := fp.videoSourcePath()
	if (fp.videoPlayer != nil || fp.hasPlatformVideoPlayer()) &&
		(fp.kind != fileKindVideo || fp.videoPath != videoSource || !fp.videoModTime.Equal(fp.modTime)) {
		fp.closeVideoPlayer()
	}
	if fp.docView != nil && fp.kind != fileKindHTML && fp.kind != fileKindPDF {
		fp.closeDocView()
	}

	switch fp.kind {
	case fileKindVideo:
		if fp.videoPlayer == nil && !fp.hasPlatformVideoPlayer() && fp.videoPath == "" && videoSource != "" {
			fp.ensureVideoPlayer(a)
		}
	case fileKindHTML, fileKindPDF:
		fp.ensureDocView(a)
	}
}

// ============================================================================
// CSV Table View
// ============================================================================

func (fp *filePreviewPane) resetCSVState(data *csvPreviewData) {
	fp.csvData = data
	fp.csvSort = ui.SortOrder{}
	fp.csvSortApplied = ui.SortOrder{}
	fp.csvSortAppliedOK = false
	fp.csvSelected = -1
	fp.csvSelection.Clear()
	fp.csvList = ui.ListState{
		CellSelect: true,
		Selection:  &fp.csvSelection,
		Selected:   &fp.csvSelected,
		Sort:       &fp.csvSort,
	}
}

func (fp *filePreviewPane) csvTableColumns(tx locales.Messages, paneW float32) []ui.TableColumn {
	if fp.csvData == nil {
		return nil
	}
	cols := make([]ui.TableColumn, 0, len(fp.csvData.Columns)+1)
	cols = append(cols, ui.TableColumn{
		ID:        "row",
		Title:     "",
		Width:     38,
		Fixed:     true,
		RowHeader: true,
		Align:     ui.End,
	})
	for i, col := range fp.csvData.Columns {
		title := col.Title
		if title == "" {
			title = tx.FilePreviewCSVColumnName(strconv.Itoa(i + 1))
		}
		align := ui.Start
		if col.Numeric {
			align = ui.End
		}
		cols = append(cols, ui.TableColumn{
			ID:       "c" + strconv.Itoa(i),
			Title:    title,
			Width:    col.Width,
			MinWidth: 52,
			Align:    align,
			Sortable: true,
		})
	}
	// Shrink content-sized columns to the room the pane leaves, so a
	// narrow preview shows every column instead of hiding the last ones.
	if paneW > 0 && len(cols) > 1 {
		available := paneW - 16 - cols[0].Width
		sum := float32(0)
		for i := 1; i < len(cols); i++ {
			sum += cols[i].Width
		}
		if available > 0 && sum > available {
			scale := available / sum
			for i := 1; i < len(cols); i++ {
				cols[i].Width = max(cols[i].MinWidth, cols[i].Width*scale)
			}
		}
	}
	return cols
}

func (fp *filePreviewPane) csvCell(row, col int) string {
	if fp.csvData == nil {
		return ""
	}
	dataRow := row + fp.csvData.headerOffset()
	if dataRow < 0 || dataRow >= len(fp.csvData.Rows) {
		return ""
	}
	r := fp.csvData.Rows[dataRow]
	if col < 0 || col >= len(r) {
		return ""
	}
	return r[col]
}

func (fp *filePreviewPane) csvRowText(row int) string {
	if fp.csvData == nil {
		return ""
	}
	dataRow := row + fp.csvData.headerOffset()
	if dataRow < 0 || dataRow >= len(fp.csvData.Rows) {
		return ""
	}
	return strings.Join(fp.csvData.Rows[dataRow], "\t")
}

func (fp *filePreviewPane) applyCSVSort() {
	if fp.csvData == nil || len(fp.csvData.Columns) == 0 {
		return
	}
	sortOrder := fp.csvSort
	if fp.csvSortAppliedOK && sortOrder == fp.csvSortApplied {
		return
	}
	col := -1
	if strings.HasPrefix(sortOrder.Column, "c") {
		if n, err := strconv.Atoi(strings.TrimPrefix(sortOrder.Column, "c")); err == nil && n >= 0 && n < len(fp.csvData.Columns) {
			col = n
		}
	}
	if col >= 0 {
		rows := fp.csvData.Rows[fp.csvData.headerOffset():]
		sort.SliceStable(rows, func(i, j int) bool {
			a, b := "", ""
			if col < len(rows[i]) {
				a = rows[i][col]
			}
			if col < len(rows[j]) {
				b = rows[j][col]
			}
			if sortOrder.Descending {
				return csvCellLess(b, a)
			}
			return csvCellLess(a, b)
		})
		fp.csvSelected = -1
		fp.csvSelection.Clear()
	}
	fp.csvSortApplied = sortOrder
	fp.csvSortAppliedOK = true
}

func csvCellLess(a, b string) bool {
	na, nb := csvCellNumber(a), csvCellNumber(b)
	switch {
	case na != nil && nb != nil:
		return *na < *nb
	case na != nil:
		return true
	case nb != nil:
		return false
	default:
		return strings.ToLower(strings.TrimSpace(a)) < strings.ToLower(strings.TrimSpace(b))
	}
}

func (a *app) renderFilePreviewCSVView(c *ui.Context, t *ui.Theme, p uiPalette, tx locales.Messages, services ui.Services, blockID string, fp *filePreviewPane, paneW float32) {
	if fp.csvData == nil || len(fp.csvData.Rows) == 0 {
		var csvActions func()
		if !a.shouldUseRemoteFS(fp.serverID) && a.isDesktopPlatform() {
			csvActions = func() {
				a.renderPreviewShellButton(c, p, "fp-open-csv-"+blockID, externalOpenIcon, tx.FilePreviewOpenExternal(), func() {
					if a.runtimeReady {
						go func(pth string) { _ = mygo.Shell.OpenPath(pth) }(fp.path)
					}
				})
			}
		}
		a.renderFilePreviewEmptyCard(c, p, tx, fileTableIcon, tx.FilePreviewCSVEmpty(), "", csvActions)
		return
	}

	fp.applyCSVSort()
	stripeAlpha := float32(0.45)
	if t.Dark {
		stripeAlpha = 0.28
	}
	fp.csvList.CellsStyle = ui.CellsStyle{
		Cell:     p.Accent.Alpha(0.18),
		CellText: p.Text,
		Row:      p.Accent.Alpha(0.08),
		Stripe:   p.SurfaceSubtle.Alpha(stripeAlpha),
	}
	fp.csvList.Label = func(row int) string {
		for col := 1; col < len(fp.csvData.Columns)+1; col++ {
			if v := strings.TrimSpace(fp.csvCell(row, col-1)); v != "" {
				return v
			}
		}
		return ""
	}
	columns := fp.csvTableColumns(tx, paneW)
	if len(columns) <= 1 {
		a.renderFilePreviewEmptyCard(c, p, tx, fileTableIcon, tx.FilePreviewCSVEmpty(), "", nil)
		return
	}

	rowCount := fp.csvData.dataRowCount()
	fp.csvList.CellMenu = func(menu *ui.Menu, row, col int) {
		if col > 0 {
			value := fp.csvCell(row, col-1)
			if menu.Item(tx.FilePreviewCopyCell()).Chosen() {
				services.WriteClipboard(value)
			}
		}
		if menu.Item(tx.FilePreviewCopyRow()).Chosen() {
			services.WriteClipboard(fp.csvRowText(row))
		}
	}

	monoFont := a.monoFontFamily()
	cellFont := a.scaledCardMonoFont(11.5)
	numFont := a.scaledCardMonoFont(10.5)
	headerOffset := fp.csvData.headerOffset()

	wrap := ui.Column(c.Key("fp-csv-wrap-"+blockID)).Fill().MinHeight(0).MinWidth(0).Padding(0, 8)
	wrap.Children(func() {
		table := ui.Table(c, &fp.csvList, columns, rowCount, func(row, col int) {
			if col == 0 {
				ui.Text(c, strconv.Itoa(row+1+headerOffset)).Font(monoFont).FontSize(numFont).
					TextColor(p.Tertiary).FontFeatures("tnum").SingleLine()
				return
			}
			value := fp.csvCell(row, col-1)
			txt := ui.Text(c, value).Font(monoFont).FontSize(cellFont).TextColor(p.Text).SingleLine()
			if fp.csvData.Columns[col-1].Numeric {
				txt.FontFeatures("tnum")
			}
		})
		table.Grow(1).MinHeight(0).MinWidth(0)
	})
}

// ============================================================================
// Video View
// ============================================================================

func formatMediaClock(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	total := int(d.Seconds())
	h, m, s := total/3600, (total%3600)/60, total%60
	if h > 0 {
		return fmt.Sprintf("%d:%02d:%02d", h, m, s)
	}
	return fmt.Sprintf("%02d:%02d", m, s)
}

func (a *app) renderFilePreviewVideoView(c *ui.Context, t *ui.Theme, p uiPalette, tx locales.Messages, blockID string, fp *filePreviewPane) {
	if fp.renderPlatformVideoView(a, c, t, p, tx, blockID) {
		return
	}
	player := fp.videoPlayer
	displayName := filepath.Base(fp.path)

	if player == nil {
		desc := fmt.Sprintf("%s (%s)", displayName, formatByteSize(fp.fileSize))
		title, icon := tx.FilePreviewVideoTitle(), fileVideoIcon
		if fp.videoErr != "" {
			title, icon = tx.FilePreviewVideoError(), statusErrorIcon
			desc = fp.videoErr
		}
		var videoActions func()
		if !a.shouldUseRemoteFS(fp.serverID) && a.isDesktopPlatform() {
			videoActions = func() {
				a.renderPreviewShellButton(c, p, "fp-open-video-"+blockID, externalOpenIcon, tx.FilePreviewOpenExternal(), func() {
					if a.runtimeReady {
						go func(pth string) { _ = mygo.Shell.OpenPath(pth) }(fp.videoSourcePath())
					}
				})
				a.renderPreviewShellButton(c, p, "fp-reveal-video-"+blockID, folderIcon, tx.FilePreviewRevealInFinder(), func() {
					if a.runtimeReady {
						go func(pth string) { mygo.Shell.ShowItemInFolder(pth) }(fp.path)
					}
				})
			}
		}
		a.renderFilePreviewEmptyCard(c, p, tx, icon, title, desc, videoActions)
		return
	}

	playErr := player.Err()
	if playErr != nil {
		var errActions func()
		if !a.shouldUseRemoteFS(fp.serverID) && a.isDesktopPlatform() {
			errActions = func() {
				a.renderPreviewShellButton(c, p, "fp-open-video-"+blockID, externalOpenIcon, tx.FilePreviewOpenExternal(), func() {
					if a.runtimeReady {
						go func(pth string) { _ = mygo.Shell.OpenPath(pth) }(fp.videoSourcePath())
					}
				})
			}
		}
		a.renderFilePreviewEmptyCard(c, p, tx, statusErrorIcon, tx.FilePreviewVideoTitle(), tx.FilePreviewVideoError()+"\n\n"+displayHomeText(playErr.Error()), errActions)
		return
	}

	disableMotion := a.agentMotionDisabled(c)
	ready := player.Ready()
	buffering := player.Buffering()
	playing := player.Playing()
	pos := player.Position()
	dur := player.Duration()
	muted := player.Muted()
	loop := player.Loop()
	if !ready || buffering {
		c.After(filePreviewVideoPollDelay)
	}

	backdrop := ui.RGBA(8, 9, 12, 1)
	if !t.Dark {
		backdrop = ui.RGBA(14, 16, 22, 1)
	}
	wrap := ui.Column(c.Key("fp-video-wrap-"+blockID)).Fill().MinHeight(0).MinWidth(0).Padding(14, 16, 12, 16).Gap(10)
	wrap.Children(func() {
		openLightbox := func() {
			a.openVideoPreview(displayName, fp.videoSourcePath(), time.Time{}, fp.fileSize, blockID, fp.projectRoot, player, false, fp)
		}
		inLightbox := a.agent.videoPreview.open && a.agent.videoPreview.player == player
		mediaBox := ui.Box(c.Key("fp-video-media-"+blockID)).Grow(1).MinHeight(120).MinWidth(0).
			Radius(10).Clip().Border(0.5, ui.RGBA(255, 255, 255, .08)).Background(backdrop)
		if mediaBox.DoubleClicked() && !inLightbox {
			openLightbox()
		}
		mediaBox.Children(func() {
			if !inLightbox {
				ui.Video(c, player).Fill().Fit(ui.Contain)
			}
			if inLightbox {
				ui.Column(c).Fill().Center().Gap(8).Children(func() {
					rdFullScreenIcon.standardView(c, ui.RGBA(255, 255, 255, .72))
					ui.Text(c, tx.MdVideoPreviewTitle()).FontSize(11.5).TextColor(ui.RGBA(255, 255, 255, .72)).SingleLine()
				})
			} else if !ready || buffering {
				ui.Column(c).Fill().Center().Gap(8).Children(func() {
					statusWorkingIcon.standardView(c, ui.RGBA(255, 255, 255, .82))
					label := tx.FilePreviewVideoLoading()
					if buffering {
						label = tx.FilePreviewVideoBuffering()
					}
					ui.Text(c, label).FontSize(11.5).TextColor(ui.RGBA(255, 255, 255, .72)).SingleLine()
				})
			}
		})

		controls := ui.Row(c.Key("fp-video-controls-" + blockID)).FillWidth().Height(34).Shrink(0).Gap(10).AlignItems(ui.Center)
		controls.Children(func() {
			playLabel := tx.FilePreviewVideoPlay()
			playIcon := agentPlayIcon
			if playing {
				playLabel = tx.FilePreviewVideoPause()
				playIcon = agentPauseIcon
			}
			playBg := p.Accent
			playFg := p.AccentOnSolid
			if !ready {
				playBg = p.SurfaceRaised
				playFg = p.Muted
			}
			playBtn := ui.ButtonBase(c.Key("fp-video-play-"+blockID)).Size(32, 32).Radius(16).Center().Shrink(0).
				Background(playBg).Label(playLabel).Tooltip(playLabel).Disabled(!ready)
			if ready {
				if playBtn.Pressed() {
					playBtn.Background(p.Accent.Alpha(0.84))
					if !disableMotion {
						playBtn.Scale(0.96, 0.96)
					}
				} else if playBtn.Hovered() {
					playBtn.Background(p.Accent.Alpha(0.92))
				}
			}
			playBtn.Children(func() {
				playIcon.standardView(c, playFg)
			})
			playBtn.OnClick(func() {
				if !ready {
					return
				}
				if player.Playing() {
					player.Pause()
				} else {
					a.agentStopAudioPlayback()
					a.pauseInlineMarkdownVideo()
					player.Play()
				}
			})

			ui.Text(c, formatMediaClock(pos)).Font(a.monoFontFamily()).FontSize(a.scaledCardMonoFont(10.5)).
				TextColor(p.Muted).FontFeatures("tnum").SingleLine().Shrink(0)

			scrub := ui.ButtonBase(c.Key("fp-video-scrub-" + blockID)).
				Grow(1).MinWidth(40).Height(22).Radius(6).
				Label(tx.FilePreviewVideoSeek()).Disabled(!ready || dur <= 0)
			scrub.Draw(func(pt *ui.Painter, r ui.Rect) {
				trackH := float32(4)
				ty := r.Y + (r.H-trackH)*0.5
				pt.Fill(ui.Rect{X: r.X, Y: ty, W: r.W, H: trackH}, p.BorderStrong.Alpha(0.9), 2)
				var frac float32
				if dur > 0 {
					frac = float32(max(0.0, min(1.0, pos.Seconds()/dur.Seconds())))
				}
				if frac > 0 {
					pt.Fill(ui.Rect{X: r.X, Y: ty, W: r.W * frac, H: trackH}, p.Accent, 2)
				}
				if scrub.Hovered() || playing {
					kx := r.X + r.W*frac - 5
					ky := r.Y + r.H*0.5 - 5
					pt.Fill(ui.Rect{X: kx, Y: ky, W: 10, H: 10}, p.Accent, 5)
				}
			})
			seekAtPointer := func() {
				if !ready || dur <= 0 {
					return
				}
				b := scrub.LayoutBounds()
				px, _, ok := scrub.PointerPosition()
				if !ok || b.W <= 0 {
					return
				}
				frac := max(0.0, min(1.0, float64(px)/float64(b.W)))
				player.Seek(time.Duration(float64(dur) * frac))
			}
			if _, _, held := scrub.Dragged(); held {
				seekAtPointer()
			}
			scrub.OnClick(seekAtPointer)

			ui.Text(c, formatMediaClock(dur)).Font(a.monoFontFamily()).FontSize(a.scaledCardMonoFont(10.5)).
				TextColor(p.Muted).FontFeatures("tnum").SingleLine().Shrink(0)

			muteLabel := tx.FilePreviewVideoMute()
			if muted {
				muteLabel = tx.FilePreviewVideoUnmute()
			}
			muteBtn := ui.ButtonBase(c.Key("fp-video-mute-"+blockID)).Size(28, 28).Radius(6).Center().Shrink(0).
				Label(muteLabel).Tooltip(muteLabel)
			styleMediaToggle(p, muteBtn, muted)
			muteBtn.Children(func() {
				icon := speakerLoudIcon
				if muted {
					icon = speakerMutedIcon
				}
				icon.standardView(c, p.Muted)
			})
			muteBtn.OnClick(func() {
				fp.videoMuted = !player.Muted()
				player.SetMuted(fp.videoMuted)
			})

			loopBtn := ui.ButtonBase(c.Key("fp-video-loop-"+blockID)).Size(28, 28).Radius(6).Center().Shrink(0).
				Label(tx.FilePreviewVideoLoop()).Tooltip(tx.FilePreviewVideoLoop())
			styleMediaToggle(p, loopBtn, loop)
			loopBtn.Children(func() {
				loopIcon.standardView(c, p.Muted)
			})
			loopBtn.OnClick(func() {
				fp.videoLoop = !player.Loop()
				player.SetLoop(fp.videoLoop)
			})

			fsBtn := ui.ButtonBase(c.Key("fp-video-lightbox-"+blockID)).Size(28, 28).Radius(6).Center().Shrink(0).
				Label(tx.MdVideoPreviewOpen()).Tooltip(tx.MdVideoPreviewOpen())
			if fsBtn.Pressed() {
				fsBtn.Background(p.Pressed)
			} else if fsBtn.Hovered() {
				fsBtn.Background(p.Hover)
			}
			fsBtn.Children(func() {
				rdFullScreenIcon.standardView(c, p.Muted)
			})
			fsBtn.OnClick(openLightbox)
		})
	})
}

func styleMediaToggle(p uiPalette, btn ui.Element, active bool) {
	if active {
		btn.Background(p.AccentContainer).Border(0.5, p.Accent.Alpha(0.28))
	} else if btn.Pressed() {
		btn.Background(p.Pressed)
	} else if btn.Hovered() {
		btn.Background(p.Hover)
	}
}

// ============================================================================
// HTML / PDF Document View
// ============================================================================

func (a *app) renderFilePreviewDocView(c *ui.Context, t *ui.Theme, p uiPalette, tx locales.Messages, blockID string, fp *filePreviewPane) {
	if fp.docView == nil || fp.docView.IsDestroyed() {
		if fp.kind == fileKindPDF || fp.docErr != "" {
			desc := fmt.Sprintf("%s (%s)", filepath.Base(fp.path), formatByteSize(fp.fileSize))
			if fp.docErr != "" {
				desc = fmt.Sprintf("%s (%s)\n\n%s", filepath.Base(fp.path), formatByteSize(fp.fileSize), displayHomeText(fp.docErr))
			}
			icon := fileHTMLIcon
			if fp.kind == fileKindPDF {
				icon = filePDFIcon
			}
			var docActions func()
			if !a.shouldUseRemoteFS(fp.serverID) && a.isDesktopPlatform() {
				docActions = func() {
					a.renderPreviewShellButton(c, p, "fp-open-doc-"+blockID, externalOpenIcon, tx.FilePreviewOpenExternal(), func() {
						if a.runtimeReady {
							go func(pth string) { _ = mygo.Shell.OpenPath(pth) }(fp.mediaSourcePath())
						}
					})
					a.renderPreviewShellButton(c, p, "fp-reveal-doc-"+blockID, folderIcon, tx.FilePreviewRevealInFinder(), func() {
						if a.runtimeReady {
							go func(pth string) { mygo.Shell.ShowItemInFolder(pth) }(fp.path)
						}
					})
				}
			}
			a.renderFilePreviewEmptyCard(c, p, tx, icon, tx.FilePreviewRenderUnavailable(), desc, docActions)
			return
		}
		// No native web view in this environment: the HTML source is
		// still useful, so fall back to the code view.
		a.renderFilePreviewCodeView(c, t, p, tx, c.Services(), blockID, fp)
		return
	}

	wrap := ui.Column(c.Key("fp-doc-wrap-" + blockID)).Fill().MinHeight(0).MinWidth(0).Padding(10).Gap(8)
	wrap.Children(func() {
		if fp.docErr != "" {
			ui.Row(c.Key("fp-doc-err-"+blockID)).FillWidth().Height(26).Shrink(0).Padding(0, 10).Gap(8).
				Radius(6).Background(p.DangerContainer).Children(func() {
				statusErrorIcon.standardView(c, p.DangerOnContainer)
				ui.Text(c, displayHomeText(fp.docErr)).FontSize(11).TextColor(p.DangerOnContainer).SingleLine().Ellipsis("…").MinWidth(0).Grow(1).Selectable()
			})
		}
		ui.WebView(c, fp.docView).Grow(1).MinHeight(0).Radius(8).Clip()
	})
}
