package main

import (
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/markdown"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
	"kong/locales"
	"path/filepath"
	"strconv"
	"strings"
)

func (a *app) renderFilePreviewEmptyCard(c *ui.Context, p kit.Palette, tx locales.Messages, icon kit.IconRef, title, body string, actions func()) {
	ui.Column(c).Fill().Padding(24).Center().Children(func() {
		ui.Column(c).MaxWidth(420).MinWidth(0).Padding(20).Gap(10).Radius(12).
			Background(p.SurfaceSubtle).Border(0.5, p.Border).AlignItems(ui.Center).Selectable().Children(func() {
			ui.Box(c).Size(32, 32).Radius(9).Center().Background(p.SurfaceRaised).Border(0.5, p.Border).
				DrawOver(func(pt *ui.Painter, r ui.Rect) {
					_, _, tertiary := kit.PixelAccents(c.Theme().Dark, p)
					kit.DrawPixelCornerBrackets(pt, ui.Rect{X: r.X - 3, Y: r.Y - 3, W: r.W + 6, H: r.H + 6}, 4, 1.5, tertiary.Alpha(0.55))
				}).Children(func() {
				icon.StandardView(c, p.Muted)
			})
			ui.Text(c, title).FontSize(14).FontWeight(600).TextColor(p.Text).TextAlign(ui.Center)
			if body != "" {
				ui.Text(c, body).FontSize(12).TextColor(p.Muted).TextAlign(ui.Center)
			}
			if actions != nil {
				ui.Row(c).Padding(4, 0, 0, 0).Gap(8).Wrap().Justify(ui.Center).Children(actions)
			}
		})
	})
}

func (a *app) renderPreviewShellButton(c *ui.Context, p kit.Palette, key string, icon kit.IconRef, label string, onClick func()) {
	btn := ui.ButtonBase(c.Key(key)).Height(28).Padding(0, 11).Radius(6).Gap(6).Center().
		Background(p.SurfaceRaised).Border(0.5, p.BorderStrong).Label(label)
	if btn.Pressed() {
		btn.Background(p.Pressed)
	} else if btn.Hovered() {
		btn.Background(p.Hover)
	}
	btn.Children(func() {
		icon.StandardView(c, p.Text)
		ui.Text(c, label).FontSize(12).FontWeight(500).TextColor(p.Text).SingleLine()
	})
	btn.OnClick(onClick)
}

type filePreviewMDOptsKey struct {
	dark           bool
	compact        bool
	withMedia      bool
	shareSelection bool
	remoteFS       bool
	connected      bool
	blockID        string
	path           string
	projectRoot    string
	serverID       string
	font           string
	monoFont       string
	fontSize       float32
	lineHeight     float32
	lang           string
	textColor      ui.Color
	borderColor    ui.Color
	loadGen        uint64
}

func (fp *filePreviewPane) markdownViewOptionsFor(c *ui.Context, t *ui.Theme, a *app, blockID string, withMedia, shareSelection bool) *markdown.Options {
	services := c.Services()
	if fp.mdView.mdOptsServerID != fp.serverID || fp.mdView.mdOptsPath != fp.path {
		fp.mdOptsLight = nil
		fp.mdOptsDark = nil
		fp.mdView.mdOptsLightPlain = nil
		fp.mdView.mdOptsDarkPlain = nil
		fp.mdView.mdOptsLightKey = filePreviewMDOptsKey{}
		fp.mdView.mdOptsDarkKey = filePreviewMDOptsKey{}
		fp.mdView.mdOptsLightPlainKey = filePreviewMDOptsKey{}
		fp.mdView.mdOptsDarkPlainKey = filePreviewMDOptsKey{}
		fp.mdView.mdOptsServerID = fp.serverID
		fp.mdView.mdOptsPath = fp.path
		clear(fp.mdView.mdCodeLinkCache)
	}
	var slot **markdown.Options
	var keySlot *filePreviewMDOptsKey
	switch {
	case t.Dark && withMedia:
		slot, keySlot = &fp.mdOptsDark, &fp.mdView.mdOptsDarkKey
	case t.Dark:
		slot, keySlot = &fp.mdView.mdOptsDarkPlain, &fp.mdView.mdOptsDarkPlainKey
	case withMedia:
		slot, keySlot = &fp.mdOptsLight, &fp.mdView.mdOptsLightKey
	default:
		slot, keySlot = &fp.mdView.mdOptsLightPlain, &fp.mdView.mdOptsLightPlainKey
	}
	isCompact := a.viewport.IsCompact()
	pal := a.themePalette(t.Dark, kit.Colors(t.Dark))
	tones := a.agentChatTones(t, pal)
	remoteFS := a.usesGatewayFS(fp.serverID)
	connected := a.hasControlBackendFor(fp.serverID)
	key := filePreviewMDOptsKey{
		dark:           t.Dark,
		compact:        isCompact,
		withMedia:      withMedia,
		shareSelection: shareSelection,
		remoteFS:       remoteFS,
		connected:      connected,
		blockID:        blockID,
		path:           fp.path,
		projectRoot:    fp.projectRoot,
		serverID:       fp.serverID,
		font:           a.uiFontFamily(),
		monoFont:       a.monoFontFamily(),
		fontSize:       a.contentFontSize(),
		lineHeight:     a.proseLineHeight(),
		lang:           a.prefs.Interface.Language,
		textColor:      pal.Text,
		borderColor:    tones.CardBorder,
		loadGen:        fp.loadGen,
	}
	if *slot != nil && *keySlot == key {
		opts := *slot
		if shareSelection {
			opts.Anchor = ""
			opts.AnchorVersion = 0
		} else {
			opts.Anchor = fp.mdView.mdAnchor
			opts.AnchorVersion = fp.mdView.mdAnchorVer
		}
		return opts
	}
	if *slot == nil {
		*slot = &markdown.Options{
			ShareSelection: shareSelection,
		}
	}
	*keySlot = key
	opts := *slot
	opts.ShareSelection = shareSelection
	opts.WrapCode = isCompact
	fpTx := a.tx(c)
	a.configureMarkdownRichTokens(opts, func() ui.Services { return services }, func() locales.Messages { return fpTx }, t.Dark, pal)
	mdTheme := &markdown.Theme{
		Font:       key.font,
		CodeFont:   key.monoFont,
		FontSize:   key.fontSize,
		LineHeight: key.lineHeight,
	}
	applyMarkdownTableTheme(mdTheme, t.Dark, pal.Text, tones.CardBorder, isCompact, false)
	if isCompact {
		mdTheme.CodeSize = 0.86
		mdTheme.CodeBlockPadding = 0.70
		mdTheme.TableMaxColumn = 15.5
	}
	opts.Theme = mdTheme
	opts.Code = map[string]func(*ui.Context, *markdown.CodeBlockView){
		"mermaid": func(mc *ui.Context, b *markdown.CodeBlockView) {
			a.renderMermaidBlock(mc, pal, b)
		},
	}
	a.configureMarkdownCodeBlock(opts, blockID)
	baseDir := filepath.Dir(fp.path)
	rootForRel := fp.projectRoot
	if baseDir != "" {
		rootForRel = baseDir
	}
	var localClient *kongrpc.Client
	if connected {
		localClient = a.activeKongdClient()
	}
	opts.LoadImage = a.newMarkdownImageLoader(fp.serverID, localClient, baseDir, remoteFS)
	if withMedia {
		a.configureMarkdownMediaBlock(opts, fp.serverID, blockID, rootForRel, remoteFS)
	} else {
		opts.Block = nil
	}
	if shareSelection {
		opts.Anchor = ""
		opts.AnchorVersion = 0
	} else {
		opts.Anchor = fp.mdView.mdAnchor
		opts.AnchorVersion = fp.mdView.mdAnchorVer
	}
	var existsCheck func(string) bool
	if !remoteFS {
		existsCheck = a.agentCachedFileExists
	}
	if fp.mdView.mdCodeLinkRoot != rootForRel ||
		fp.mdView.mdCodeLinkProjRoot != fp.projectRoot ||
		fp.mdView.mdCodeLinkServerID != fp.serverID ||
		fp.mdView.mdCodeLinkRemoteFS != remoteFS ||
		fp.mdView.mdCodeLinkLoadGen != fp.loadGen {
		clear(fp.mdView.mdCodeLinkCache)
		fp.mdView.mdCodeLinkRoot = rootForRel
		fp.mdView.mdCodeLinkProjRoot = fp.projectRoot
		fp.mdView.mdCodeLinkServerID = fp.serverID
		fp.mdView.mdCodeLinkRemoteFS = remoteFS
		fp.mdView.mdCodeLinkLoadGen = fp.loadGen
	}
	opts.CodeLink = func(code string) (string, bool) {
		if cached, hit := fp.mdView.mdCodeLinkCache[code]; hit {
			return cached.url, cached.ok
		}
		target, ok := resolveInlineCodeFileTarget(code, rootForRel, existsCheck)
		if !ok && fp.projectRoot != "" && fp.projectRoot != rootForRel {
			target, ok = resolveInlineCodeFileTarget(code, fp.projectRoot, existsCheck)
		}
		urlStr := ""
		if ok {
			urlStr = encodeFilePreviewURL(target)
		}
		if fp.mdView.mdCodeLinkCache == nil {
			fp.mdView.mdCodeLinkCache = make(map[string]filePreviewCodeLinkEntry, 64)
		}
		if len(fp.mdView.mdCodeLinkCache) < mdCodeLinkCacheMaxEntries {
			fp.mdView.mdCodeLinkCache[code] = filePreviewCodeLinkEntry{url: urlStr, ok: ok}
		}
		return urlStr, ok
	}
	opts.OnLink = func(dest string) {
		if dest == "" {
			return
		}
		if strings.HasPrefix(dest, "#") {
			fp.mdView.mdAnchor = strings.TrimPrefix(dest, "#")
			fp.mdView.mdAnchorVer++
			services.Invalidate()
			return
		}
		target, ok := parseFilePreviewTarget(dest, rootForRel)
		if ok && !remoteFS && !fileExistsOnDisk(target.Path) && fp.projectRoot != "" && fp.projectRoot != rootForRel {
			if alt, aok := parseFilePreviewTarget(dest, fp.projectRoot); aok && fileExistsOnDisk(alt.Path) {
				target = alt
			}
		}
		if ok {
			a.openPreviewTargetFromPane(blockID, fp, target, fp.projectRoot)
			services.Invalidate()
			return
		}
		if a.winLifecycle.runtimeReady {
			go func() { _ = mygo.Shell.OpenExternal(dest) }()
		}
	}
	return opts
}

// ============================================================================
// Reference-Styled Editor Overlay Bars (Find & Go-To-Line)
// ============================================================================

func renderEditorFindBar(c *ui.Context, p kit.Palette, tx locales.Messages, bar ui.Element, f *editor.FindBar) {
	bar.Padding(6, 8).Gap(6).Radius(9).Background(p.SurfaceRaised).Border(1, p.BorderStrong).
		Shadow(0, 6, 18, 0, ui.RGBA(0, 0, 0, .20))
	bar.Children(func() {
		ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
			in := ui.TextInputBase(c.Key("fp-find-query"), f.Query()).
				Width(156).Height(24).Padding(0, 8).
				Background(p.SurfaceSubtle).Border(1, p.Border).Radius(6).
				FontSize(12).TextColor(p.Text).PlaceholderColor(p.Muted).
				Placeholder(tx.FilePreviewFind()).Label(tx.FilePreviewFind())
			f.QueryInput(in)

			toggle := func(key string, on *bool, label, tip string) {
				b := ui.ToggleBase(c.Key(key), on).Height(22).Padding(0, 6).Radius(5).Center().Label(tip).Tooltip(tip).KeepFocus()
				fg := p.Muted
				if *on {
					b.Background(p.AccentContainer).Border(0.5, p.Accent.Alpha(0.35))
					fg = p.AccentOnContainer
				} else if b.Hovered() {
					b.Background(p.Hover)
				}
				b.Children(func() { ui.Text(c, label).FontSize(11).FontWeight(500).TextColor(fg).SingleLine() })
			}
			toggle("fp-find-case", f.CaseSensitive(), "Aa", tx.FilePreviewFindCase())
			toggle("fp-find-word", f.WholeWord(), "ab", tx.FilePreviewFindWord())
			toggle("fp-find-re", f.Regexp(), ".*", tx.FilePreviewFindRegex())

			if status := f.Status(); status != "" {
				ui.Text(c, status).FontSize(11).TextColor(p.Muted).FontFeatures("tnum").MinWidth(44).SingleLine().Role(ui.RoleStatus)
			}

			stepBtn := func(key, glyph, tip string, onClick func()) {
				b := ui.ButtonBase(c.Key(key)).Size(24, 24).Radius(6).Center().Label(tip).Tooltip(tip).KeepFocus()
				if b.Pressed() {
					b.Background(p.Pressed)
				} else if b.Hovered() {
					b.Background(p.Hover)
				}
				b.Children(func() { ui.Text(c, glyph).FontSize(13).TextColor(p.Text).SingleLine() })
				b.OnClick(onClick)
			}
			stepBtn("fp-find-prev", "↑", tx.FilePreviewFindPrev(), f.Previous)
			stepBtn("fp-find-next", "↓", tx.FilePreviewFindNext(), f.Next)

			closeBtn := ui.ButtonBase(c.Key("fp-find-close")).Size(24, 24).Radius(6).Center().Label(tx.LayoutClosePane()).KeepFocus()
			if closeBtn.Hovered() {
				closeBtn.Background(p.Hover)
			}
			closeBtn.Children(func() { kit.CloseIcon.StandardView(c, p.Muted) })
			closeBtn.OnClick(f.Close)
		})
	})
}

func renderEditorGoToLine(c *ui.Context, p kit.Palette, tx locales.Messages, bar ui.Element, g *editor.GoToLineBar) {
	bar.Row().Gap(8).AlignItems(ui.Center).Padding(6, 10).Radius(9).
		Background(p.SurfaceRaised).Border(1, p.BorderStrong).
		Shadow(0, 6, 18, 0, ui.RGBA(0, 0, 0, .20))
	bar.Children(func() {
		total := strconv.Itoa(g.LineCount())
		in := ui.TextInputBase(c.Key("fp-goto-in"), g.Text()).
			Width(180).Height(24).Padding(0, 8).
			Background(p.SurfaceSubtle).Border(1, p.Border).Radius(6).
			FontSize(12).TextColor(p.Text).PlaceholderColor(p.Muted).
			Placeholder("1–" + total).Label(tx.FilePreviewGoToLine())
		g.Input(in)
		cur := g.Cursor()
		ui.Text(c, tx.FilePreviewStatusCursor(strconv.Itoa(cur.Line+1), strconv.Itoa(cur.Col+1))).
			FontSize(11).TextColor(p.Muted).FontFeatures("tnum").SingleLine()
	})
}
