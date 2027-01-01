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
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// Theme defines ANSI and highlight colors for the mobile VT renderer.
type Theme struct {
	Foreground, Background, Cursor, CursorText style.Color
	Selection, SelectionText                   style.Color
	Search, SearchText                         style.Color
	SearchSelected, SearchSelectedText         style.Color
	Palette                                    [16]style.Color
}

// Font defines font metrics for the mobile VT renderer.
type Font struct {
	Family                      string
	Size, LineHeight, CellWidth float32
}

// SearchStatus summarizes in-terminal search results on mobile.
type SearchStatus struct {
	Total, Selected int
	Searching       bool
}

type appliedStructuralOpts struct{}

// PaneTerminal implements a headless VT100 emulator and scrollback view on mobile.
type PaneTerminal struct {
	conn  *kongrpc.StreamConn
	mu    sync.Mutex
	vt    *vt.Emulator
	vtGen uint64
	done  chan struct{}
	once  sync.Once
	work  chan func()
	out   chan []byte

	ptyInvPending atomic.Bool
	hasPTYBytes   atomic.Bool
	// drawn is the state of the screen that shows, which its rows follow by
	// themselves: output draws again nothing else.
	drawn         ui.Signal[uint64]
	touch         TouchState
	list          *ui.ListElement[int, int]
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
	}, appliedStructuralOpts{}, nil
}

func (c *Controller) startPlatform(blockID string, term *PaneTerminal) {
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
				if term.ptyInvPending.CompareAndSwap(false, true) {
					time.AfterFunc(16*time.Millisecond, func() {
						term.ptyInvPending.Store(false)
						c.host.RunOnMain(term.show)
					})
				}
			}
			if err != nil {
				c.host.RunOnMain(func() {
					if v := c.View(blockID); v != nil && v.Term == term {
						if !v.Info.Exited {
							v.ErrMsg = c.host.Tx().TerminalErrorTitle()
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

// show has the rows look at the screen as it is now.
func (t *PaneTerminal) show() {
	t.mu.Lock()
	gen := t.vtGen
	t.mu.Unlock()
	t.drawn.Set(gen)
}

// lines is how many lines the scrollback and the screen have.
func (t *PaneTerminal) lines() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.vt.ScrollbackLen() + t.vt.Height()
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
	defer t.show()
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
	t.showMatch()
}

func (t *PaneTerminal) showMatch() {
	if len(t.searchMatches) > 0 && t.list != nil {
		t.list.ScrollTo(t.searchMatches[t.selectedMatch], style.Center)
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
		t.showMatch()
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

func terminalUIColor(c color.Color, fallback style.Color) style.Color {
	if c == nil {
		return fallback
	}
	r, g, b, _ := c.RGBA()
	return style.RGBA(uint8(r>>8), uint8(g>>8), uint8(b>>8), 1)
}

// run is a piece of a row in one look.
type run struct {
	text              string
	fg, bg            style.Color
	bold              bool
	italic, underline bool
}

func (r run) span() ui.Span {
	weight := kit.WeightRegular
	if r.bold {
		weight = kit.WeightStrong
	}
	return ui.Span{Text: r.text, Style: style.Of(style.TextColor(r.fg), style.Background(r.bg), style.FontWeight(style.Weight(weight)),
		style.Italic(r.italic), style.Underline(r.underline))}
}

func (t *PaneTerminal) row(y int, theme *Theme) []run {
	t.mu.Lock()
	defer t.mu.Unlock()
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
		hasStyle := cell.Style.Bg != nil || cell.Style.Attrs&(uv.AttrReverse|uv.AttrItalic) != 0 || cell.Style.Underline != uv.UnderlineNone
		if !isSpace || atCursor || hasStyle {
			lastCol = x
			break
		}
	}
	if lastCol < 0 {
		return nil
	}
	runs := make([]run, 0, 4)
	var look run // of the run that goes on, without its text
	var text strings.Builder
	flush := func() {
		if text.Len() > 0 {
			look.text = text.String()
			runs = append(runs, look)
			text.Reset()
		}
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
		bg := terminalUIColor(cell.Style.Bg, style.Color{})
		if cell.Style.Attrs&uv.AttrReverse != 0 {
			fg, bg = terminalUIColor(cell.Style.Bg, theme.Background), fg
		}
		if cursorVisible && cursor.X == x && cursor.Y+history == y {
			fg, bg = theme.CursorText, theme.Cursor
		}
		cellLook := run{
			fg: fg, bg: bg,
			bold:      cell.Style.Attrs&uv.AttrBold != 0,
			italic:    cell.Style.Attrs&uv.AttrItalic != 0,
			underline: cell.Style.Underline != uv.UnderlineNone,
		}
		txt := normalizeMobileTerminalCellText(cell.Content)
		if txt == "" {
			txt = " "
		}
		if txt == " " && bg.A > 0 {
			// The color of a plain space at the end of a line is not drawn, which
			// is where the cursor mostly stands.
			txt = "\u00a0"
		} else if cell.Width > 1 && needsMobileTerminalWidePad(txt) {
			// Skip of cell(x+1) expects a 2-column glyph; pad narrow fallback symbols by 1 space so neighbors stay separated.
			txt += " "
		}
		look.text = ""
		if cellLook != look {
			flush()
			look = cellLook
		}
		text.WriteString(txt)
	}
	flush()
	return runs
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

func (ctrl *Controller) renderSurface(p kit.Palette, v *BlockView) ui.Element {
	c, tx := ui.Current(), ctrl.host.Tx()
	term := v.Term
	term.touch.ensureDefaults()
	th := ctrl.appTheme(kit.IsDark())
	font := live.Read(ctrl.fontFromPrefs)
	face := style.Of(style.Font(font.Family), style.FontSize(font.Size))
	cellW := max(ui.ShapeText("M", face, 0).Width*font.CellWidth, 1)
	lineH, rowH := mobileRowMetrics(font.Family, font.Size, font.LineHeight)

	surface := ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill), style.MinHeight(0), style.Background(th.Background))
	surface.Children(func() {
		grid := ui.Box().Key("term-grid-wrap").Style(style.Grow(1), style.Width(style.Fill), style.MinHeight(0))
		width := func() float32 { return grid.Size().Get().Width - 2*gridPadX }
		cols := live.Of(func() int { return mobileCols(width(), cellW, term.touch.FitScreenCols) })
		ui.Watch(func() kongproto.ResizeParams {
			w, h := width(), grid.Size().Get().Height-2*gridPadY
			if w <= 0 || h <= 0 || kit.WorkspaceResizeMoving() {
				return kongproto.ResizeParams{}
			}
			return kongproto.ResizeParams{Cols: cols(), Rows: max(1, int(h/rowH)), CellWidth: max(1, int(cellW)), CellHeight: max(1, int(rowH))}
		}, func(size, _ kongproto.ResizeParams) { term.sendSize(size) })

		grid.Children(func() {
			drawRow := func(y int, _ ui.ListRow) {
				ui.Row().Style(style.Width(style.Fill), style.Height(rowH), style.Align(style.Center), live.Style(func() style.Attr {
					if m := term.searchMatches; len(m) > 0 && m[term.selectedMatch] == y {
						return style.Background(th.SearchSelected.Alpha(.25))
					}
					return style.Attr{}
				})).Children(func() {
					runs := ui.NewMemoFunc(func() []run {
						term.drawn.Get()
						return term.row(y, th)
					}, slices.Equal)
					ui.Spans(func() []ui.Span {
						spans := make([]ui.Span, 0, 4)
						for _, r := range runs.Get() {
							spans = append(spans, r.span())
						}
						return spans
					}).Style(face, style.LineHeight(lineH), style.SingleLine(true)).Selectable()
				})
			}
			lines := ui.NewMemo(func() int {
				term.drawn.Get()
				return term.lines()
			})
			drawGrid := func(width style.Attr) {
				term.list = ui.List(func() []int {
					ys := make([]int, lines.Get())
					for y := range ys {
						ys[y] = y
					}
					return ys
				}, func(y int) int { return y }, drawRow).RowHeight(rowH).FollowEnd()
				term.list.Key("term-grid").Style(width, style.Height(style.Fill), style.Padding(gridPadY, gridPadX))
			}
			gridW := func() float32 { return float32(cols())*cellW + 2*gridPadX }
			live.Show(func() bool { return !term.touch.FitScreenCols && width() > 0 && gridW() > width()+2*gridPadX }, func() {
				ui.ScrollView().Style(style.Direction(style.Horizontal), style.Overflow(style.ScrollX), style.Width(style.Fill), style.Height(style.Fill), style.MinWidth(0)).Key("term-grid-x").Children(func() {
					drawGrid(style.Width(gridW))
				})
				kit.BackSwipeStrip(nil)
			}, func() { drawGrid(style.Width(style.Fill)) })

			live.Show(func() bool {
				term.drawn.Get()
				return term.conn != nil && !term.hasPTYBytes.Load() && v.ErrMsg == ""
			}, func() {
				ui.Row().Key("term-connecting-overlay").Style(style.Position(style.Absolute), style.Width(style.Fill), style.Height(style.Fill), style.Align(style.Center), style.Justify(style.Center), style.Gap(8)).IgnoreInput(true).Children(func() {
					kit.RenderPixelOrbitSpinner(16, kit.IsDark(), p, kit.MotionContextDisabled())
					ui.Text(tx.ExplorerLoading()).Style(style.FontSize(kit.FontBody), style.TextColor(th.Foreground.Alpha(0.65)), style.SingleLine(true))
				})
			})
		})
		// A tap gives the terminal the keyboard; a double tap chooses a word.
		clicks := 0
		grid.OnPointer(func(ev ui.PointerEvent) {
			if ev.Kind == ui.PointerPress {
				clicks = ev.Clicks
			}
		})
		grid.OnClick(func() {
			if clicks < 2 {
				kit.PlayTouchHapticSelection()
				v.RequestKeyboardFocus()
			}
		})

		live.Show(func() bool {
			if h := surface.Size().Get().Height; h <= 0 || v.view.Focused() {
				return kit.UsesTouchControls()
			} else if h < gridLeastHeight+touchKeysHeight || c.SafeArea().Get().Bottom >= kit.KeyboardIMEThreshold {
				return false // No room for them, or the keyboard is another's.
			}
			return kit.UsesTouchControls()
		}, func() {
			ctrl.renderTouchAccessoryBar(p, &term.touch, touchBarActions{
				Focused:  func() bool { return v.view.Focused() },
				SendKey:  term.sendKey,
				SendText: term.sendText,
				Paste:    term.Paste,
				Focus:    v.RequestKeyboardFocus,
				Dismiss:  ctrl.host.BlurFocusedInputs,
			})
		})

		typed := ui.NewSignal("")
		kit.AsTyped(ui.TextInputBase(typed)).
			ReturnKey(ui.ReturnGo).
			OnPaste(func(text string) bool {
				term.Paste(text)
				return true
			}).
			OnTextKey(term.textKey).
			OnChange(func() {
				text := typed.Peek()
				typed.Set("")
				term.touch.dispatchTextInput(text, term.sendKey, term.sendText)
			}).
			OnSubmit(func() { term.sendKey(vt.KeyEnter, 0) }).
			Key("term-input").Ref(&v.view).
			Style(style.Width(style.Fill), style.Height(1), style.Padding(0), style.Opacity(0.01), face, style.TextColor(th.Foreground)).
			Label(tx.TerminalInput())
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
