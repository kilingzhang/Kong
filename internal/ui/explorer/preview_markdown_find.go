package explorer

import (
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/markdown"
	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
	"kong/locales"
	"net/url"
	"strconv"
	"strings"
)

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
}

func (fp *filePreviewPane) markdownViewOptionsFor(c *ui.Context, t *ui.Theme, ex *Controller, blockID string, withMedia, shareSelection bool) *markdown.Options {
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
	isCompact := ex.host.IsCompactViewport()
	pal := ex.host.ThemePalette(t.Dark, kit.Colors(t.Dark))
	tones := ex.host.ChatTones(t, pal)
	remoteFS := ex.host.UsesGatewayFS(fp.serverID)
	connected := ex.host.HasControlBackendFor(fp.serverID)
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
		font:           ex.host.UIFontFamily(),
		monoFont:       ex.host.MonoFontFamily(),
		fontSize:       ex.host.ContentFontSize(),
		lineHeight:     ex.host.ProseLineHeight(),
		lang:           ex.host.Language(),
		textColor:      pal.Text,
		borderColor:    tones.CardBorder,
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
	fpTx := ex.host.Tx(c)
	ex.host.ConfigureMarkdownRichTokens(opts, func() ui.Services { return services }, func() locales.Messages { return fpTx }, t.Dark, pal)
	mdTheme := &markdown.Theme{
		Font:       key.font,
		CodeFont:   key.monoFont,
		FontSize:   key.fontSize,
		LineHeight: key.lineHeight,
	}
	kit.ApplyMarkdownReadingTheme(mdTheme, kit.MarkdownDocument, t.Dark, isCompact, pal.Text, tones.CardBorder)
	if isCompact {
		mdTheme.CodeSize = 0.86
	}
	opts.Theme = mdTheme
	opts.Code = map[string]func(*ui.Context, *markdown.CodeBlockView){
		"mermaid": func(mc *ui.Context, b *markdown.CodeBlockView) {
			ex.renderMermaidBlock(mc, pal, b)
		},
	}
	ex.host.ConfigureMarkdownCodeBlock(opts, blockID)
	baseDir := kit.RemotePathDir(fp.path)
	rootForRel := fp.projectRoot
	if baseDir != "" {
		rootForRel = baseDir
	}
	opts.LoadImage = ex.host.NewMarkdownImageLoader(fp.serverID, baseDir, remoteFS)
	if withMedia {
		// A virtualized preview shows the document in parts.
		ex.host.ConfigureMarkdownMediaBlock(opts, fp.serverID, blockID, rootForRel, remoteFS, func() string {
			if !fp.mdView.mdVirtual.virtualize {
				return ""
			}
			return fp.mdView.mdVirtual.normalized
		})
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
	fp.configureMarkdownPreviewLinks(ex, blockID, rootForRel, remoteFS, services, opts)
	return opts
}

func (fp *filePreviewPane) configureMarkdownPreviewLinks(
	ex *Controller, blockID, rootForRel string, remoteFS bool, services ui.Services, opts *markdown.Options,
) {
	if fp.mdView.mdCodeLinkRoot != rootForRel ||
		fp.mdView.mdCodeLinkProjRoot != fp.projectRoot ||
		fp.mdView.mdCodeLinkServerID != fp.serverID ||
		fp.mdView.mdCodeLinkRemoteFS != remoteFS {
		clear(fp.mdView.mdCodeLinkCache)
		fp.mdView.mdCodeLinkRoot = rootForRel
		fp.mdView.mdCodeLinkProjRoot = fp.projectRoot
		fp.mdView.mdCodeLinkServerID = fp.serverID
		fp.mdView.mdCodeLinkRemoteFS = remoteFS
	}
	probe := func(path string) (pathfmt.PathStat, bool) {
		server := fp.serverID
		if !remoteFS {
			server = kit.LocalServerID
		}
		return ex.host.CachedPathForServer(server, path)
	}
	resolver := kit.TextLinkResolver{Roots: []string{rootForRel, fp.projectRoot}, Remote: remoteFS, Probe: probe}
	opts.CodeLink = func(code string) (string, bool) {
		if cached, hit := fp.mdView.mdCodeLinkCache[code]; hit {
			return cached.url, cached.ok
		}
		urlStr, ok, pending := resolver.Resolve(code)
		if fp.mdView.mdCodeLinkCache == nil {
			fp.mdView.mdCodeLinkCache = make(map[string]filePreviewCodeLinkEntry, 64)
		}
		if len(fp.mdView.mdCodeLinkCache) < mdCodeLinkCacheMaxEntries && !pending {
			fp.mdView.mdCodeLinkCache[code] = filePreviewCodeLinkEntry{url: urlStr, ok: ok}
		}
		return urlStr, ok
	}
	resolve := func(dest string) (kit.FilePreviewTarget, bool) {
		target, ok := kit.ParseHostFilePreviewTarget(dest, rootForRel, remoteFS)
		if ok && fp.projectRoot != "" && fp.projectRoot != rootForRel {
			stat, pending := probe(target.Path)
			if !pending && stat.Kind == pathfmt.PathMissing {
				if alt, aok := kit.ParseHostFilePreviewTarget(dest, fp.projectRoot, remoteFS); aok {
					if altStat, altPending := probe(alt.Path); altStat.Kind != pathfmt.PathMissing || (remoteFS && altPending) {
						target = alt
					}
				}
			}
		}
		return target, ok
	}
	// outside opens a link in this computer's own browser or app, and reports
	// false for what only Kong can show.
	outside := func(dest string) bool {
		if target, ok := resolve(dest); ok {
			if !ex.host.CanOpenInLocalHostShell(fp.serverID) || !ex.host.RuntimeReady() {
				return false
			}
			go func() { _ = mygo.Shell.OpenPath(target.Path) }()
			return true
		}
		if !ex.host.WebLinkWorksOutside(fp.serverID, dest) {
			return false
		}
		services.OpenURL(strings.TrimSpace(dest))
		return true
	}
	opts.LinkMenu = func(m *ui.Menu, dest string) {
		if kit.ControlClick(ex.host.HeldKeys()) && outside(dest) {
			return // a menu without items does not show
		}
		m.EditItems()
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
		if kit.OpensOutside(ex.host.HeldKeys()) && outside(dest) {
			return
		}
		if target, ok := resolve(dest); ok {
			ex.followPreviewLink(blockID, fp, target)
			services.Invalidate()
			return
		}
		if ex.host.OpenInternalBrowserURL(previewHostBlockID(blockID), fp.serverID, dest) {
			services.Invalidate()
			return
		}
		if u, err := url.Parse(strings.TrimSpace(dest)); err == nil && strings.EqualFold(u.Scheme, "mailto") && ex.host.RuntimeReady() {
			target := u.String()
			go func() { _ = mygo.Shell.OpenExternal(target) }()
		}
	}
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
				FontSize(kit.FontLabel).TextColor(p.Text).PlaceholderColor(p.Muted).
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
				b.Children(func() {
					ui.Text(c, label).FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).TextColor(fg).SingleLine()
				})
			}
			toggle("fp-find-case", f.CaseSensitive(), "Aa", tx.FilePreviewFindCase())
			toggle("fp-find-word", f.WholeWord(), "ab", tx.FilePreviewFindWord())
			toggle("fp-find-re", f.Regexp(), ".*", tx.FilePreviewFindRegex())

			if status := f.Status(); status != "" {
				ui.Text(c, status).FontSize(kit.FontCaption).TextColor(p.Muted).FontFeatures("tnum").MinWidth(44).SingleLine().Role(ui.RoleStatus)
			}

			stepBtn := func(key, glyph, tip string, onClick func()) {
				b := ui.ButtonBase(c.Key(key)).Size(24, 24).Radius(6).Center().Label(tip).Tooltip(tip).KeepFocus()
				if b.Pressed() {
					b.Background(p.Pressed)
				} else if b.Hovered() {
					b.Background(p.Hover)
				}
				b.Children(func() { ui.Text(c, glyph).FontSize(kit.FontBody).TextColor(p.Text).SingleLine() })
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
			FontSize(kit.FontLabel).TextColor(p.Text).PlaceholderColor(p.Muted).
			Placeholder("1–" + total).Label(tx.FilePreviewGoToLine())
		g.Input(in)
		cur := g.Cursor()
		ui.Text(c, tx.FilePreviewStatusCursor(strconv.Itoa(cur.Line+1), strconv.Itoa(cur.Col+1))).
			FontSize(kit.FontCaption).TextColor(p.Muted).FontFeatures("tnum").SingleLine()
	})
}
