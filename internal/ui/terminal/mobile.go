//go:build ios || android

package terminal

import (
	"image/color"
	"io"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/vt"
	"github.com/egoist/mygo/ui"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
)

// Theme defines ANSI and highlight colors for the mobile VT renderer.
type Theme struct {
	Foreground, Background, Cursor, CursorText ui.Color
	Selection, SelectionText                   ui.Color
	Search, SearchText                         ui.Color
	SearchSelected, SearchSelectedText         ui.Color
	Palette                                    [16]ui.Color
}

// Font defines font metrics for the mobile VT renderer.
type Font struct {
	Family                      string
	Size, LineHeight, CellWidth float32
	Thicken                     bool
}

// SearchStatus summarizes in-terminal search results on mobile.
type SearchStatus struct {
	Total, Selected int
	Searching       bool
}

type appliedStructuralOpts struct{}

// PaneTerminal implements a headless VT100 emulator and scrollback view on mobile.
type PaneTerminal struct {
	conn *kongrpc.StreamConn
	mu   sync.Mutex
	vt   *vt.Emulator
	vtGen uint64
	done chan struct{}
	once sync.Once
	work chan func()
	out  chan []byte

	ptyInvPending atomic.Bool
	hasPTYBytes   atomic.Bool
	input         string
	touch         TouchState
	list          ui.ListState
	lastSize      kongproto.ResizeParams
	searchMatches []int
	selectedMatch int
}

// CurrentText returns empty on mobile where VT cells are rendered per-row.
func CurrentText(_ *PaneTerminal) string { return "" }

func readyForStagedInput(term *PaneTerminal, _, _ string, waited time.Duration) bool {
	if term == nil {
		return false
	}
	return waited >= 120*time.Millisecond
}

// ApplySettingsLive is a no-op on mobile because views read typography/colors each frame.
func (*Controller) ApplySettingsLive() {}

func platformTheme(dark bool) *Theme {
	p := kit.Colors(dark)
	th := &Theme{Foreground: p.Text, Background: p.Canvas}
	for i := range th.Palette {
		th.Palette[i] = terminalUIColor(ansi.BasicColor(i), p.Text)
	}
	return th
}

func (*Controller) newClientTerminal(_ string, conn *kongrpc.StreamConn, _ string, _ bool) (*PaneTerminal, appliedStructuralOpts, error) {
	emulator := vt.NewEmulator(80, 24)
	emulator.SetScrollbackSize(2000)
	return &PaneTerminal{
		conn: conn, vt: emulator, done: make(chan struct{}), work: make(chan func(), 128),
		out:   make(chan []byte, 64),
		touch: NewTouchState(),
		list:  ui.ListState{FollowEnd: true},
	}, appliedStructuralOpts{}, nil
}

func (c *Controller) startPlatform(blockID string, term *PaneTerminal) {
	window := c.host.MainWindow()
	// The emulator's output pipe carries key sequences and VT replies.
	// Drain it independently so a stalled network write cannot hold the
	// emulator lock while the UI is trying to read the grid.
	go func() {
		defer term.Close()
		buffer := make([]byte, 32<<10)
		for {
			n, err := term.vt.Read(buffer)
			if n > 0 {
				select {
				case term.out <- slices.Clone(buffer[:n]):
				case <-term.done:
					return
				default:
					return
				}
			}
			if err != nil {
				return
			}
		}
	}()
	go func() {
		defer term.Close()
		for {
			select {
			case <-term.done:
				return
			case output := <-term.out:
				if _, err := term.conn.Write(output); err != nil {
					return
				}
			}
		}
	}()
	go func() {
		for {
			select {
			case <-term.done:
				return
			case work := <-term.work:
				work()
			}
		}
	}()
	go func() {
		defer term.Close()
		buffer := make([]byte, 32<<10)
		for {
			n, err := term.conn.Read(buffer)
			if n > 0 {
				term.hasPTYBytes.Store(true)
				term.mu.Lock()
				_, _ = term.vt.Write(buffer[:n])
				term.vtGen++
				term.mu.Unlock()
				if window != nil && term.ptyInvPending.CompareAndSwap(false, true) {
					time.AfterFunc(16*time.Millisecond, func() {
						term.ptyInvPending.Store(false)
						select {
						case <-term.done:
						default:
							window.Invalidate()
						}
					})
				}
			}
			if err != nil {
				c.host.RunOnMain(func() {
					if v := c.View(blockID); v != nil && v.Term == term {
						if !v.Info.Exited {
							v.ErrMsg = c.host.Msg().TerminalErrorTitle()
							if err != io.EOF {
								v.ErrMsg = err.Error()
							}
							v.Term = nil
						}
						c.host.InvalidateAllWindows()
					}
				})
				return
			}
		}
	}()
}

// Close tears down the emulator and stream connection.
func (t *PaneTerminal) Close() error {
	var err error
	t.once.Do(func() {
		close(t.done)
		// InputPipe is the emulator's pipe writer. Closing it wakes Read
		// without changing emulator state from the network goroutine.
		if writer, ok := t.vt.InputPipe().(io.Closer); ok {
			_ = writer.Close()
		}
		err = t.conn.Close()
	})
	return err
}

// Size returns the current terminal columns and rows.
func (t *PaneTerminal) Size() (int, int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.vt.Width(), t.vt.Height()
}

// Resize updates the virtual terminal dimensions.
func (t *PaneTerminal) Resize(cols, rows int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	cols, rows = min(cols, 512), min(rows, 256)
	if t.vt.Width() != cols || t.vt.Height() != rows {
		t.vt.Resize(cols, rows)
		t.vtGen++
	}
}

// Dir reports empty on mobile where VT title/cwd arrive via RPC events.
func (t *PaneTerminal) Dir() string { return "" }

// Title reports empty on mobile where VT title arrives via RPC events.
func (t *PaneTerminal) Title() string { return "" }

func (t *PaneTerminal) queue(work func()) bool {
	select {
	case <-t.done:
		return false
	case t.work <- work:
		return true
	default:
		// Disconnect on backpressure so users do not continue typing into a
		// terminal that can no longer deliver their keystrokes.
		go t.Close()
		return false
	}
}

// Paste injects clipboard text with bracketed-paste framing.
func (t *PaneTerminal) Paste(text string) {
	t.queue(func() {
		t.mu.Lock()
		defer t.mu.Unlock()
		t.vt.Paste(text)
		t.vtGen++
	})
}

// Send writes raw bytes to the remote PTY input pipe.
func (t *PaneTerminal) Send(data []byte) {
	t.sendText(string(data))
}

func (t *PaneTerminal) sendText(text string) {
	if text == "" {
		return
	}
	t.queue(func() { _, _ = io.WriteString(t.vt.InputPipe(), text) })
}

func (t *PaneTerminal) sendKey(code rune, mods vt.KeyMod) {
	t.queue(func() {
		t.mu.Lock()
		defer t.mu.Unlock()
		t.vt.SendKey(vt.KeyPressEvent{Code: code, Mod: mods})
		t.vtGen++
	})
}

func (t *PaneTerminal) sendSize(size kongproto.ResizeParams) {
	if size.Cols <= 0 || size.Rows <= 0 {
		return
	}
	t.Resize(size.Cols, size.Rows)
	if size != t.lastSize && t.queue(func() {
		_ = t.conn.ResizePixels(size.Cols, size.Rows, size.CellWidth, size.CellHeight)
	}) {
		t.lastSize = size
	}
}

// Search highlights matching scrollback/viewport lines for query.
func (t *PaneTerminal) Search(query string) {
	t.EndSearch()
	query = strings.ToLower(strings.TrimSpace(query))
	if query == "" {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	history := t.vt.ScrollbackLen()
	for y := 0; y < history+t.vt.Height(); y++ {
		var line strings.Builder
		for x := 0; x < t.vt.Width(); x++ {
			if cell := t.cell(x, y, history); cell != nil && cell.Width > 0 {
				line.WriteString(cell.Content)
			}
		}
		if strings.Contains(strings.ToLower(line.String()), query) {
			t.searchMatches = append(t.searchMatches, y)
		}
	}
	if len(t.searchMatches) > 0 {
		t.list.ScrollTo(t.searchMatches[0], ui.Center)
	}
}

// EndSearch clears active search matches.
func (t *PaneTerminal) EndSearch() {
	t.selectedMatch = 0
	t.searchMatches = nil
}

// SearchStatus reports active match counts.
func (t *PaneTerminal) SearchStatus() SearchStatus {
	total := len(t.searchMatches)
	if total == 0 {
		return SearchStatus{}
	}
	return SearchStatus{Total: total, Selected: t.selectedMatch + 1}
}

func (t *PaneTerminal) moveMatch(delta int) {
	total := len(t.searchMatches)
	if total > 0 {
		t.selectedMatch = (t.selectedMatch + delta + total) % total
		t.list.ScrollTo(t.searchMatches[t.selectedMatch], ui.Center)
	}
}

// SearchPrevious scrolls to the previous search match.
func (t *PaneTerminal) SearchPrevious() { t.moveMatch(-1) }

// SearchNext scrolls to the next search match.
func (t *PaneTerminal) SearchNext() { t.moveMatch(1) }

func (t *PaneTerminal) cell(x, y, history int) *uv.Cell {
	if y < history {
		return t.vt.ScrollbackCellAt(x, y)
	}
	return t.vt.CellAt(x, y-history)
}

func terminalUIColor(c color.Color, fallback ui.Color) ui.Color {
	if c == nil {
		return fallback
	}
	r, g, b, _ := c.RGBA()
	return ui.RGBA(uint8(r>>8), uint8(g>>8), uint8(b>>8), 1)
}

func (t *PaneTerminal) row(y int, theme *Theme) []ui.Span {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.rowLocked(y, theme)
}

func (t *PaneTerminal) rowLocked(y int, theme *Theme) []ui.Span {
	history := t.vt.ScrollbackLen()
	cursor := t.vt.CursorPosition()
	cursorVisible := !t.vt.CursorHidden()
	w := t.vt.Width()
	lastCol := -1
	for x := w - 1; x >= 0; x-- {
		cell := t.cell(x, y, history)
		if cell == nil {
			continue
		}
		if cell.Width <= 0 {
			continue
		}
		atCursor := cursorVisible && cursor.X == x && cursor.Y+history == y
		isSpace := cell.Content == "" || cell.Content == " "
		hasStyle := cell.Style.Bg != nil || cell.Style.Attrs&(uv.AttrReverse|uv.AttrItalic) != 0 || cell.Style.Underline != 0
		if !isSpace || atCursor || hasStyle {
			lastCol = x
			break
		}
	}
	if lastCol < 0 {
		return nil
	}
	spans := make([]ui.Span, 0, 4)
	var run strings.Builder
	var runFG, runBG ui.Color
	runWeight := 0
	runItalic := false
	runUnderline := false
	haveRun := false
	flush := func() {
		if !haveRun || run.Len() == 0 {
			return
		}
		spans = append(spans, ui.Span{
			Text:       run.String(),
			Color:      runFG,
			Background: runBG,
			Weight:     runWeight,
			Italic:     runItalic,
			Underline:  runUnderline,
		})
		run.Reset()
		haveRun = false
	}
	for x := 0; x <= lastCol; x++ {
		cell := t.cell(x, y, history)
		if cell == nil {
			break
		}
		if cell.Width <= 0 {
			continue
		}
		fg := terminalUIColor(cell.Style.Fg, theme.Foreground)
		bg := terminalUIColor(cell.Style.Bg, ui.Color{})
		if cell.Style.Attrs&uv.AttrReverse != 0 {
			fg, bg = terminalUIColor(cell.Style.Bg, theme.Background), fg
		}
		if cursorVisible && cursor.X == x && cursor.Y+history == y {
			fg, bg = theme.CursorText, theme.Cursor
		}
		weight := 400
		if cell.Style.Attrs&uv.AttrBold != 0 {
			weight = 700
		}
		italic := cell.Style.Attrs&uv.AttrItalic != 0
		underline := cell.Style.Underline != 0
		txt := normalizeMobileTerminalCellText(cell.Content)
		if txt == "" {
			txt = " "
		} else if cell.Width > 1 && needsMobileTerminalWidePad(txt) {
			// Skip of cell(x+1) expects a 2-column glyph; pad narrow fallback symbols by 1 space so neighbors stay separated.
			txt += " "
		}
		if haveRun && runFG == fg && runBG == bg && runWeight == weight && runItalic == italic && runUnderline == underline {
			run.WriteString(txt)
			continue
		}
		flush()
		runFG, runBG, runWeight, runItalic, runUnderline = fg, bg, weight, italic, underline
		run.WriteString(txt)
		haveRun = true
	}
	flush()
	return spans
}

func normalizeMobileTerminalCellText(s string) string {
	asciiOnly := true
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			asciiOnly = false
			break
		}
	}
	if asciiOnly {
		return s
	}
	changed := false
	var b strings.Builder
	for _, r := range s {
		rep := r
		switch r {
		case '\ue0a0', '\uf126', '\uf418': // Powerline/NerdFont git branch (menlo-safe psi)
			rep = 'ψ'
		case '\ue0a1': // Powerline LN
			rep = 'L'
		case '\ue0a2', '\uf023': // Lock (menlo-safe section mark)
			rep = '§'
		case '\ue0b0', '\ue0b4': // Powerline solid right divider
			rep = '▸'
		case '\ue0b1', '\ue0b5': // Powerline thin right divider
			rep = '›'
		case '\ue0b2', '\ue0b6': // Powerline solid left divider
			rep = '◂'
		case '\ue0b3', '\ue0b7': // Powerline thin left divider
			rep = '‹'
		default:
			if (r >= 0xE000 && r <= 0xF8FF) || r >= 0xF0000 {
				rep = '·'
			}
		}
		if rep != r && !changed {
			changed = true
			b.Grow(len(s))
		}
		if changed {
			b.WriteRune(rep)
		}
	}
	if !changed {
		return s
	}
	return b.String()
}

func needsMobileTerminalWidePad(s string) bool {
	if utf8.RuneCountInString(s) != 1 {
		return false
	}
	r, _ := utf8.DecodeRuneInString(s)
	return (r >= 0x2000 && r <= 0x2BFF) || r == 'ψ' || r == 'L' || r == '§' || r == '·'
}

func (ctrl *Controller) renderSurface(c *ui.Context, p kit.Palette, v *BlockView) ui.Element {
	term := v.Term
	term.touch.ensureDefaults()
	tx := ctrl.host.Tx(c)
	th := ctrl.appTheme(ctrl.ResolvedShellDark(c.Theme().Dark))
	font := ctrl.fontFromPrefs()
	if font.Family == "" {
		font.Family = "monospace"
	}
	type termCellWCacheKey struct{}
	type termCellWCache struct {
		family string
		size   float32
		cellW  float32
	}
	cw := ui.Local(c.Root(), termCellWCacheKey{}, func() termCellWCache { return termCellWCache{} })
	if cw.family != font.Family || cw.size != font.Size || cw.cellW <= 0 {
		measured, _ := c.MeasureText(0, ui.Span{Text: "M", Font: font.Family, Size: font.Size})
		cw.family = font.Family
		cw.size = font.Size
		cw.cellW = measured
	}
	cellW := max(cw.cellW*font.CellWidth, 1)
	effLineH, rowH := mobileRowMetrics(c, font.Family, font.Size, font.LineHeight)
	surface := ui.Column(c).Fill().MinHeight(0).Background(th.Background)
	touch := ctrl.host.UseTouchUI(c)
	const padX = float32(10)
	const padY = float32(6)
	surface.Children(func() {
		gridWrap := ui.Box(c.Key("term-grid-wrap")).Grow(1).FillWidth().MinHeight(0)
		bounds := gridWrap.LayoutBounds()
		didPostLayout := ui.Local(gridWrap, "term-post-layout", func() bool { return false })
		if bounds.W <= 2*padX || bounds.H <= 2*padY {
			if !*didPostLayout {
				*didPostLayout = true
				c.After(16 * time.Millisecond)
			}
		} else {
			*didPostLayout = false
		}
		cols := mobileCols(bounds.W-2*padX, cellW, term.touch.FitScreenCols)
		rows := max(1, int((bounds.H-2*padY)/rowH))
		if bounds.W > 2*padX && bounds.H > 2*padY && !kit.WorkspaceResizeMoving(c) {
			term.sendSize(kongproto.ResizeParams{
				Cols: cols, Rows: rows,
				CellWidth: max(1, int(cellW)), CellHeight: max(1, int(rowH)),
			})
		}
		term.mu.Lock()
		n := term.vt.ScrollbackLen() + term.vt.Height()
		vtGen := term.vtGen
		term.mu.Unlock()
		type termRowCacheKey struct{ term *PaneTerminal }
		type termRowCache struct {
			gen   uint64
			dark  bool
			bg    ui.Color
			fg    ui.Color
			spans map[int][]ui.Span
		}
		darkMode := c.Theme().Dark
		rcache := ui.Local(c.Root(), termRowCacheKey{term: term}, func() termRowCache { return termRowCache{} })
		if rcache.gen != vtGen || rcache.dark != darkMode || rcache.bg != th.Background || rcache.fg != th.Foreground || rcache.spans == nil {
			rcache.gen = vtGen
			rcache.dark = darkMode
			rcache.bg = th.Background
			rcache.fg = th.Foreground
			if rcache.spans == nil {
				rcache.spans = make(map[int][]ui.Span, 64)
			} else {
				clear(rcache.spans)
			}
		}
		tappedGrid := false
		renderGridList := func(list ui.Element) {
			list.Rows(func(row ui.ListRow) {
				rc := row.Context
				line := ui.Row(rc).FillWidth().MinHeight(rowH).AlignItems(ui.Center)
				if len(term.searchMatches) != 0 && term.searchMatches[term.selectedMatch] == row.Index {
					line.Background(th.SearchSelected.Alpha(.25))
				}
				spans, cached := rcache.spans[row.Index]
				if !cached {
					spans = term.row(row.Index, th)
					rcache.spans[row.Index] = spans
				}
				var rowTxt ui.Element
				line.Children(func() {
					rowTxt = ui.RichText(rc, spans...).Font(font.Family).FontSize(font.Size).
						LineHeight(effLineH).SingleLine().Selectable()
				})
				if rowTxt.Valid() && rowTxt.Clicked() && !rowTxt.DoubleClicked() {
					tappedGrid = true
				}
				if line.Clicked() && !line.DoubleClicked() {
					tappedGrid = true
				}
			})
		}
		gridWrap.Children(func() {
			listW := float32(cols)*cellW + 2*padX
			var list ui.Element
			if !term.touch.FitScreenCols && bounds.W > 2*padX && listW > bounds.W {
				ui.ScrollHorizontal(c.Key("term-grid-x")).Fill().MinWidth(0).Children(func() {
					list = ui.List(c.Key("term-grid"), &term.list, n).Width(listW).FillHeight().Padding(padY, padX).Clip()
					renderGridList(list)
				})
			} else {
				list = ui.List(c.Key("term-grid"), &term.list, n).Fill().Padding(padY, padX).Clip()
				renderGridList(list)
			}
			if list.Valid() && list.Clicked() && !list.DoubleClicked() {
				tappedGrid = true
			}
			if term.conn != nil && !term.hasPTYBytes.Load() && v.ErrMsg == "" {
				ui.Row(c.Key("term-connecting-overlay")).Absolute().Fill().Center().Gap(8).IgnoreInput(true).Children(func() {
					kit.RenderPixelOrbitSpinner(c, 16, darkMode, p, ctrl.host.MotionDisabled(c))
					ui.Text(c, tx.ExplorerLoading()).FontSize(13).TextColor(th.Foreground.Alpha(0.65)).SingleLine()
				})
			}
		})
		if gridWrap.Clicked() && !gridWrap.DoubleClicked() {
			tappedGrid = true
		}
		if tappedGrid {
			ctrl.host.TouchHapticSelection(c)
			v.RequestKeyboardFocus(c)
		}

		_, _, safeBottom, _ := c.SafeArea()
		termFocused := v.viewHandle.Focused(c)
		kbElsewhere := safeBottom >= kit.KeyboardIMEThreshold && !termFocused && bounds.H > 0
		if touch && !(bounds.H > 0 && bounds.H < 115 && !termFocused) && !kbElsewhere {
			ctrl.renderTouchKeys(c, p, term, &v.viewHandle, v)
		}
		ui.TextInputBase(c.Key("term-input"), &term.input).Bind(&v.viewHandle).FocusBind(&v.Staging.focusBind, true).FillWidth().
			Height(1).Padding(0).Opacity(0.01).Font(font.Family).FontSize(font.Size).
			Label(tx.TerminalInput()).TextColor(th.Foreground).
			ReturnKey(ui.ReturnGo).OnPaste(func(text string) bool {
			term.Paste(text)
			return true
		}).OnTextKey(term.textKey).OnChange(func() {
			text := term.input
			term.input = ""
			term.touch.dispatchTextInput(text, term.sendKey, term.sendText)
		}).OnSubmit(func() { term.sendKey(vt.KeyEnter, 0) })
	})
	return surface
}

var terminalTextKeys = map[ui.Key]rune{
	ui.KeyEnter: vt.KeyEnter, ui.KeyTab: vt.KeyTab, ui.KeyEscape: vt.KeyEscape,
	ui.KeyUp: vt.KeyUp, ui.KeyDown: vt.KeyDown, ui.KeyLeft: vt.KeyLeft, ui.KeyRight: vt.KeyRight,
	ui.KeyBackspace: vt.KeyBackspace, ui.KeyDelete: vt.KeyDelete,
	ui.KeyHome: vt.KeyHome, ui.KeyEnd: vt.KeyEnd, ui.KeyPageUp: vt.KeyPgUp, ui.KeyPageDown: vt.KeyPgDown,
}

func (t *PaneTerminal) textKey(key ui.TextKey) bool {
	code, special := terminalTextKeys[key.Key]
	var mods vt.KeyMod
	if key.Mods&ui.Ctrl != 0 || t.touch.Control {
		mods |= vt.ModCtrl
		if key.Key >= ui.KeyA && key.Key <= ui.KeyZ {
			code = rune('a' + key.Key - ui.KeyA)
			special = true
		}
	}
	if key.Mods&ui.Alt != 0 || t.touch.Alt {
		mods |= vt.ModAlt
	}
	if !special {
		return false
	}
	if key.Mods&ui.Shift != 0 {
		mods |= vt.ModShift
	}
	t.touch.Control = false
	t.touch.Alt = false
	t.sendKey(code, mods)
	return true
}

func (ctrl *Controller) renderTouchKeys(c *ui.Context, p kit.Palette, term *PaneTerminal, input *ui.Handle, v *BlockView) {
	focused := input != nil && input.Focused(c)
	ctrl.renderTouchAccessoryBar(c, p, &term.touch, touchBarActions{
		Focused:  focused,
		SendKey:  term.sendKey,
		SendText: term.sendText,
		Paste:    term.Paste,
		Focus: func() {
			if v != nil {
				v.RequestKeyboardFocus(c)
				return
			}
			input.Focus(c)
		},
		Dismiss: func() { ctrl.host.BlurFocusedInputs(c) },
	})
}
