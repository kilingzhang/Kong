package toolcards

import (
	"hash/fnv"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
)

const (
	maxToolMemoEntries     = 256
	toolVirtualChunkSize   = 16
	toolVirtualMinRowCount = 40
)

type cachedReadMeta struct {
	rawPath  string
	rel      string
	langName string
	lang     *editor.Language
}

type cachedReadModel struct {
	parsed      []ReadLine
	useGutter   bool
	copyPayload string
	headSpans   [][]ui.Span
	tailSpans   [][]ui.Span
	headEnd     int
	tailStart   int
}

type cachedFileChangeModel struct {
	parsed     []parsedFileChange
	totalRows  int
	joinedDiff string
}

type toolCardMemo struct {
	mu          sync.Mutex
	countOrder  []uint64
	countMap    map[uint64]int
	metaOrder   []uint64
	metaMap     map[uint64]cachedReadMeta
	readOrder   []uint64
	readMap     map[uint64]cachedReadModel
	listOrder   []uint64
	listMap     map[uint64][]string
	linesOrder  []uint64
	linesMap    map[uint64][]string
	searchOrder []uint64
	searchMap   map[uint64][]searchLine
	diffOrder   []uint64
	diffMap     map[uint64]cachedFileChangeModel
}

func newToolCardMemo() *toolCardMemo {
	return &toolCardMemo{
		countMap:  make(map[uint64]int, 32),
		metaMap:   make(map[uint64]cachedReadMeta, 32),
		readMap:   make(map[uint64]cachedReadModel, 16),
		listMap:   make(map[uint64][]string, 16),
		linesMap:  make(map[uint64][]string, 24),
		searchMap: make(map[uint64][]searchLine, 16),
		diffMap:   make(map[uint64]cachedFileChangeModel, 16),
	}
}

func evictMemoEntry[V any](m map[uint64]V, order *[]uint64, key uint64, val V) {
	if _, exists := m[key]; !exists {
		if len(*order) >= maxToolMemoEntries {
			oldest := (*order)[0]
			*order = (*order)[1:]
			delete(m, oldest)
		}
		*order = append(*order, key)
	}
	m[key] = val
}

func hashStart(tag string) uint64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte(tag))
	return h.Sum64()
}

func hashMixStr(h uint64, s string) uint64 {
	const prime64 = 1099511628211
	h ^= uint64(len(s))
	h *= prime64
	for i := 0; i < len(s); i++ {
		h ^= uint64(s[i])
		h *= prime64
	}
	return h
}

func hashMixUint(h uint64, v uint64) uint64 {
	const prime64 = 1099511628211
	h ^= v
	h *= prime64
	return h
}

func hashMixColor(h uint64, c ui.Color) uint64 {
	packed := uint64(c.R)<<24 | uint64(c.G)<<16 | uint64(c.B)<<8 | uint64(c.A)
	return hashMixUint(h, packed)
}

func countSearchMatchesFast(output string) int {
	n := 0
	rem := output
	for rem != "" {
		var line string
		if idx := strings.IndexByte(rem, '\n'); idx >= 0 {
			line = rem[:idx]
			rem = rem[idx+1:]
		} else {
			line = rem
			rem = ""
		}
		if len(line) > 0 && line[len(line)-1] == '\r' {
			line = line[:len(line)-1]
		}
		if parseSearchOutputLine(line, "").isMatch {
			n++
		}
	}
	return n
}

// CollectListEntriesCount counts non-empty trimmed lines without allocating a slice.
func CollectListEntriesCount(output string) int {
	n := 0
	rem := output
	for rem != "" {
		var line string
		if idx := strings.IndexByte(rem, '\n'); idx >= 0 {
			line = rem[:idx]
			rem = rem[idx+1:]
		} else {
			line = rem
			rem = ""
		}
		if strings.TrimSpace(line) != "" {
			n++
		}
	}
	return n
}

// SearchMatchCount returns a memoized matched-line count for search command output.
func (ctrl *Controller) SearchMatchCount(key, output string) int {
	if ctrl == nil || ctrl.memo == nil {
		return countSearchMatchesFast(output)
	}
	hk := hashMixStr(hashMixStr(hashStart("srchcnt"), key), output)
	ctrl.memo.mu.Lock()
	if n, ok := ctrl.memo.countMap[hk]; ok {
		ctrl.memo.mu.Unlock()
		return n
	}
	ctrl.memo.mu.Unlock()

	n := countSearchMatchesFast(output)
	ctrl.memo.mu.Lock()
	evictMemoEntry(ctrl.memo.countMap, &ctrl.memo.countOrder, hk, n)
	ctrl.memo.mu.Unlock()
	return n
}

// ListEntriesCount returns a memoized non-empty item count for list_files command output.
func (ctrl *Controller) ListEntriesCount(key, output string) int {
	if ctrl == nil || ctrl.memo == nil {
		return CollectListEntriesCount(output)
	}
	hk := hashMixStr(hashMixStr(hashStart("lscnt"), key), output)
	ctrl.memo.mu.Lock()
	if n, ok := ctrl.memo.countMap[hk]; ok {
		ctrl.memo.mu.Unlock()
		return n
	}
	ctrl.memo.mu.Unlock()

	n := CollectListEntriesCount(output)
	ctrl.memo.mu.Lock()
	evictMemoEntry(ctrl.memo.countMap, &ctrl.memo.countOrder, hk, n)
	ctrl.memo.mu.Unlock()
	return n
}

// ReadActionMetaMemo returns memoized ReadActionMeta results for an item.
func (ctrl *Controller) ReadActionMetaMemo(projectRoot string, item *Item, act *agentproto.CommandActionMeta) (rawPath, rel, langName string, lang *editor.Language) {
	if ctrl == nil || ctrl.memo == nil {
		return ReadActionMeta(projectRoot, item, act)
	}
	hk := hashMixStr(hashStart("readmeta"), projectRoot)
	if item != nil {
		hk = hashMixStr(hk, item.Command)
	}
	if act != nil {
		hk = hashMixStr(hashMixStr(hashMixStr(hk, act.Kind), act.Path), act.Name)
	}
	ctrl.memo.mu.Lock()
	if cached, ok := ctrl.memo.metaMap[hk]; ok {
		ctrl.memo.mu.Unlock()
		return cached.rawPath, cached.rel, cached.langName, cached.lang
	}
	ctrl.memo.mu.Unlock()

	rawPath, rel, langName, lang = ReadActionMeta(projectRoot, item, act)
	ctrl.memo.mu.Lock()
	evictMemoEntry(ctrl.memo.metaMap, &ctrl.memo.metaOrder, hk, cachedReadMeta{
		rawPath:  rawPath,
		rel:      rel,
		langName: langName,
		lang:     lang,
	})
	ctrl.memo.mu.Unlock()
	return rawPath, rel, langName, lang
}

func (ctrl *Controller) collectListEntriesMemo(key, output string) []string {
	if ctrl == nil || ctrl.memo == nil {
		return CollectListEntries(output)
	}
	hk := hashMixStr(hashMixStr(hashStart("ls"), key), output)
	ctrl.memo.mu.Lock()
	if cached, ok := ctrl.memo.listMap[hk]; ok {
		ctrl.memo.mu.Unlock()
		return cached
	}
	ctrl.memo.mu.Unlock()

	entries := CollectListEntries(output)
	ctrl.memo.mu.Lock()
	evictMemoEntry(ctrl.memo.listMap, &ctrl.memo.listOrder, hk, entries)
	ctrl.memo.mu.Unlock()
	return entries
}

func (ctrl *Controller) splitLinesMemo(kind, key, raw string) []string {
	if raw == "" {
		return nil
	}
	if ctrl == nil || ctrl.memo == nil {
		return kit.SplitLines(raw)
	}
	hk := hashMixStr(hashMixStr(hashStart(kind), key), raw)
	ctrl.memo.mu.Lock()
	if cached, ok := ctrl.memo.linesMap[hk]; ok {
		ctrl.memo.mu.Unlock()
		return cached
	}
	ctrl.memo.mu.Unlock()

	lines := kit.SplitLines(raw)
	ctrl.memo.mu.Lock()
	evictMemoEntry(ctrl.memo.linesMap, &ctrl.memo.linesOrder, hk, lines)
	ctrl.memo.mu.Unlock()
	return lines
}

func (ctrl *Controller) parseSearchLinesMemo(key, output, cmd string, defaultFiles []string) []searchLine {
	if ctrl == nil || ctrl.memo == nil {
		return parseSearchOutputLines(kit.SplitLines(output), defaultFiles)
	}
	hk := hashMixStr(hashMixStr(hashMixStr(hashStart("srch"), key), cmd), output)
	for _, f := range defaultFiles {
		hk = hashMixStr(hk, f)
	}
	ctrl.memo.mu.Lock()
	if cached, ok := ctrl.memo.searchMap[hk]; ok {
		ctrl.memo.mu.Unlock()
		return cached
	}
	ctrl.memo.mu.Unlock()

	parsed := parseSearchOutputLines(kit.SplitLines(output), defaultFiles)
	ctrl.memo.mu.Lock()
	evictMemoEntry(ctrl.memo.searchMap, &ctrl.memo.searchOrder, hk, parsed)
	ctrl.memo.mu.Unlock()
	return parsed
}

func buildReadModel(item *Item, cmd string, lang *editor.Language, edTheme *editor.Theme, textCol ui.Color) cachedReadModel {
	rawLines := kit.SplitLines(item.Output)
	parsed, useGutter := ParseReadLines(rawLines)

	var plainBuf strings.Builder
	for i, pl := range parsed {
		if i > 0 {
			plainBuf.WriteByte('\n')
		}
		plainBuf.WriteString(pl.Code)
	}
	copyPayload := kit.FirstNonEmptyString(plainBuf.String(), cmd)
	fullW := ComputeLineWindow(len(parsed), FullMaxHeadLines, FullMaxTailLines, 0)
	var headSpans, tailSpans [][]ui.Span
	if lang != nil {
		headSpans = make([][]ui.Span, fullW.HeadEnd)
		var state uint64
		for i := 0; i < fullW.HeadEnd; i++ {
			headSpans[i], state = kit.TokenizeLine(lang, edTheme, state, parsed[i].Code, textCol)
		}
		if fullW.TailStart > fullW.HeadEnd && fullW.TailStart < len(parsed) {
			tailSpans = make([][]ui.Span, len(parsed)-fullW.TailStart)
			state = 0
			for i := fullW.TailStart; i < len(parsed); i++ {
				tailSpans[i-fullW.TailStart], state = kit.TokenizeLine(lang, edTheme, state, parsed[i].Code, textCol)
			}
		}
	}
	return cachedReadModel{
		parsed:      parsed,
		useGutter:   useGutter,
		copyPayload: copyPayload,
		headSpans:   headSpans,
		tailSpans:   tailSpans,
		headEnd:     fullW.HeadEnd,
		tailStart:   fullW.TailStart,
	}
}

func (ctrl *Controller) prepareReadModelMemo(
	key string, item *Item, cmd string, lang *editor.Language, edTheme *editor.Theme, textCol ui.Color,
) cachedReadModel {
	if ctrl == nil || ctrl.memo == nil {
		return buildReadModel(item, cmd, lang, edTheme, textCol)
	}
	langName := ""
	if lang != nil {
		langName = lang.Name
	}
	hk := hashMixStr(hashMixStr(hashMixStr(hashStart("readm"), key), cmd), item.Output)
	hk = hashMixStr(hk, langName)
	hk = hashMixColor(hk, textCol)
	if edTheme != nil {
		hk = hashMixColor(hashMixColor(hashMixColor(hk, edTheme.Text), edTheme.Background), edTheme.Selection)
	}
	ctrl.memo.mu.Lock()
	if cached, ok := ctrl.memo.readMap[hk]; ok {
		ctrl.memo.mu.Unlock()
		return cached
	}
	ctrl.memo.mu.Unlock()

	model := buildReadModel(item, cmd, lang, edTheme, textCol)
	ctrl.memo.mu.Lock()
	evictMemoEntry(ctrl.memo.readMap, &ctrl.memo.readOrder, hk, model)
	ctrl.memo.mu.Unlock()
	return model
}

func parseFileChangesSinglePass(item *Item, projectRoot string) cachedFileChangeModel {
	if item == nil {
		return cachedFileChangeModel{}
	}
	parsed := make([]parsedFileChange, len(item.Changes))
	totalRows := 0
	var parts []string
	for i, ch := range item.Changes {
		rawPath := kit.FirstNonEmptyString(ch.Path, ch.MovePath)
		rel := kit.FirstNonEmptyString(kit.RelPath(projectRoot, rawPath), rawPath)
		rows, hasHunks, adds, dels := kit.ParseFileChangeDiffRows(ch)
		if ch.Additions == 0 && ch.Deletions == 0 {
			ch.Additions = adds
			ch.Deletions = dels
		}
		if len(rows) > 0 {
			lines := make([]string, len(rows))
			for j, r := range rows {
				lines[j] = r.Raw
			}
			parts = append(parts, strings.Join(lines, "\n"))
		} else if d := strings.TrimSpace(ch.Diff); d != "" {
			parts = append(parts, d)
		}
		tgt, canOpen := kit.MakeFileChangePreviewTarget(ch, projectRoot)
		parsed[i] = parsedFileChange{
			ch:       ch,
			rawPath:  rawPath,
			rel:      rel,
			rows:     rows,
			hasHunks: hasHunks,
			target:   tgt,
			canOpen:  canOpen,
			lang:     editor.LanguageFor(filepath.Base(rawPath)),
		}
		totalRows += len(rows)
	}
	return cachedFileChangeModel{
		parsed:     parsed,
		totalRows:  totalRows,
		joinedDiff: strings.Join(parts, "\n"),
	}
}

func (ctrl *Controller) parseFileChangesMemo(item *Item, projectRoot string) cachedFileChangeModel {
	if ctrl == nil || ctrl.memo == nil || item == nil {
		return parseFileChangesSinglePass(item, projectRoot)
	}
	hk := hashMixStr(hashMixStr(hashStart("diffm"), item.ID), projectRoot)
	hk = hashMixUint(hk, uint64(len(item.Changes)))
	for _, ch := range item.Changes {
		hk = hashMixStr(hashMixStr(hashMixStr(hashMixStr(hk, ch.Kind), ch.Path), ch.MovePath), ch.Diff)
		hk = hashMixUint(hashMixUint(hk, uint64(ch.Additions)), uint64(ch.Deletions))
	}
	ctrl.memo.mu.Lock()
	if cached, ok := ctrl.memo.diffMap[hk]; ok {
		ctrl.memo.mu.Unlock()
		return cached
	}
	ctrl.memo.mu.Unlock()

	model := parseFileChangesSinglePass(item, projectRoot)
	ctrl.memo.mu.Lock()
	evictMemoEntry(ctrl.memo.diffMap, &ctrl.memo.diffOrder, hk, model)
	ctrl.memo.mu.Unlock()
	return model
}

type toolChunkCacheKey struct {
	key string
}

type toolChunkHeights struct {
	total   int
	heights []float32
}

type toolChunkOpts struct {
	sv      SessionView
	scroll  string
	chunk   string
	viewH   float32
	gap     float32
	total   int
	estRowH func(int) float32
	render  func(int)
}

func renderVirtualToolRows(c *ui.Context, o toolChunkOpts) {
	if o.total <= toolVirtualMinRowCount || o.sv == nil || o.viewH <= 0 {
		for i := 0; i < o.total; i++ {
			o.render(i)
		}
		return
	}
	numBlocks := (o.total + toolVirtualChunkSize - 1) / toolVirtualChunkSize
	ch := ui.Local(c.Root(), toolChunkCacheKey{key: o.chunk}, func() toolChunkHeights {
		return toolChunkHeights{}
	})
	if ch.total != o.total || len(ch.heights) != numBlocks {
		ch.total = o.total
		ch.heights = make([]float32, numBlocks)
	}
	scrollY := float32(0)
	if st := o.sv.PeekToolScrollState(o.scroll); st != nil {
		scrollY = st.Y
	}
	overscan := max(float32(280), o.viewH*1.25)
	topBand := scrollY - overscan
	botBand := scrollY + o.viewH + overscan
	var curY float32
	for b := 0; b < numBlocks; b++ {
		start := b * toolVirtualChunkSize
		end := min(o.total, start+toolVirtualChunkSize)
		h := ch.heights[b]
		if h <= 0 {
			var est float32
			for i := start; i < end; i++ {
				est += o.estRowH(i)
				if i > start {
					est += o.gap
				}
			}
			h = est
		}
		visible := (b == 0 && ch.heights[0] <= 0) || !(curY+h < topBand || curY > botBand)
		if visible {
			blk := ui.Column(c.Key(o.chunk + "-blk-" + strconv.Itoa(b))).FillWidth().MinWidth(0).Gap(o.gap)
			blk.Children(func() {
				for i := start; i < end; i++ {
					o.render(i)
				}
			})
			if lb := blk.LayoutBounds(); lb.H > 0 {
				ch.heights[b] = lb.H
				h = lb.H
			}
		} else {
			ui.Box(c.Key(o.chunk + "-ph-" + strconv.Itoa(b))).FillWidth().Height(h).Shrink(0)
		}
		curY += h + o.gap
	}
}
