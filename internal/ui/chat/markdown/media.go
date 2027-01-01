package markdown

import (
	"math"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	md "github.com/egoist/mygo/ui/markdown"
	"github.com/egoist/mygo/ui/markdown/parser"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

const (
	inlineMediaStatTTL = 2 * time.Second

	// Inline Markdown image preview bounds. Keeps tall mobile screenshots and
	// high-DPI captures scannable inside the reading flow; clicking opens the
	// full-resolution zoomable lightbox.
	InlineMarkdownImageMaxWidth         float32 = 480
	InlineMarkdownImageMaxHeight        float32 = 340
	InlineMarkdownImageCompactMaxWidth  float32 = 320
	InlineMarkdownImageCompactMaxHeight float32 = 260

	// Inline Markdown video preview bounds. Balanced with inline image height
	// while keeping the active playback control bar uncrushed.
	InlineMarkdownVideoMaxWidth         float32 = 480
	InlineMarkdownVideoIdleMaxWidth     float32 = 440
	InlineMarkdownVideoMinActiveWidth   float32 = 320
	InlineMarkdownVideoMaxStageHeight   float32 = 300
	InlineMarkdownVideoMinStageHeight   float32 = 160
	InlineMarkdownVideoIdleStageHeight  float32 = 156
	InlineMarkdownVideoCompactMaxWidth  float32 = 320
	InlineMarkdownVideoCompactMaxHeight float32 = 220
)

func (ctl *Controller) inlineImageBounds() (maxW, maxH float32) {
	c := ui.Current()
	winH := c.Size().Get().Height
	vp := ctl.host.Viewport()
	if vp.WindowH > 0 {
		winH = vp.WindowH
	}
	if vp.IsCompact() {
		maxW = InlineMarkdownImageCompactMaxWidth
		maxH = InlineMarkdownImageCompactMaxHeight
		if winH > 0 {
			maxH = min(maxH, max(float32(160), float32(math.Floor(float64(winH*0.34)))))
		}
		return maxW, maxH
	}
	maxW = InlineMarkdownImageMaxWidth
	maxH = InlineMarkdownImageMaxHeight
	if winH > 0 {
		maxH = min(maxH, max(float32(180), float32(math.Floor(float64(winH*0.44)))))
	}
	return maxW, maxH
}

func (ctl *Controller) inlineVideoBounds() (maxW, maxStageH float32) {
	c := ui.Current()
	winH := c.Size().Get().Height
	vp := ctl.host.Viewport()
	if vp.WindowH > 0 {
		winH = vp.WindowH
	}
	if vp.IsCompact() {
		maxW = InlineMarkdownVideoCompactMaxWidth
		maxStageH = InlineMarkdownVideoCompactMaxHeight
		if winH > 0 {
			maxStageH = min(maxStageH, max(float32(140), float32(math.Floor(float64(winH*0.30)))))
		}
		return maxW, maxStageH
	}
	maxW = InlineMarkdownVideoMaxWidth
	maxStageH = InlineMarkdownVideoMaxStageHeight
	if winH > 0 {
		maxStageH = min(maxStageH, max(InlineMarkdownVideoMinStageHeight, float32(math.Floor(float64(winH*0.38)))))
	}
	return maxW, maxStageH
}

// SizeInlineVideoCard fits a decoded video stream into bounded inline card dimensions.
func SizeInlineVideoCard(vw, vh int, maxW, maxStageH float32) (cardW, stageH float32) {
	if maxW <= 0 {
		maxW = InlineMarkdownVideoMaxWidth
	}
	if maxStageH <= 0 {
		maxStageH = InlineMarkdownVideoMaxStageHeight
	}
	minCardW := min(maxW, InlineMarkdownVideoMinActiveWidth)
	minStageH := min(maxStageH, InlineMarkdownVideoMinStageHeight)
	if vw <= 0 || vh <= 0 {
		cardW = min(maxW, InlineMarkdownVideoIdleMaxWidth)
		stageH = min(maxStageH, max(minStageH, float32(math.Round(float64(cardW*9/16)))))
		return cardW, stageH
	}
	w, h := float32(vw), float32(vh)
	scale := min(maxW/w, maxStageH/h)
	fitW := float32(math.Round(float64(w * scale)))
	fitH := float32(math.Round(float64(h * scale)))
	cardW = min(maxW, max(minCardW, fitW))
	stageH = min(maxStageH, max(minStageH, fitH))
	return cardW, stageH
}

type inlineMediaStat struct {
	exists    bool
	size      int64
	modTime   time.Time
	checkedAt time.Time
}

type mediaItem struct {
	kind MediaKind
	// web says that the item is at an https address, in a text that may load
	// those.
	web      bool
	alt      string
	title    string
	rawDest  string
	resolved string
	exists   bool
	size     int64
	modTime  time.Time
}

// ResolveMediaCandidates resolves a Markdown image/media destination
// (raw path with spaces, percent-encoded path, file:// URL, ~/path, or
// project-relative path) into clean local filesystem candidates filtered by
// matchExt.
func ResolveMediaCandidates(rawURL, baseDir string, remoteFS bool, matchExt func(string) bool) []string {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return nil
	}
	resolveOne := func(rawPath string) string {
		p := strings.TrimSpace(rawPath)
		if p == "" {
			return ""
		}
		if strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
			if remoteFS {
				suffix := strings.TrimLeft(p[2:], `/\`)
				if suffix == "" {
					return ""
				}
				return "~/" + path.Clean(strings.ReplaceAll(suffix, "\\", "/"))
			}
			p = kit.ExpandHomePath(p)
		} else if !remoteFS {
			p = kit.ExpandHomePath(p)
		}
		if p == "" {
			return ""
		}
		return kit.JoinRemoteOrLocalPath(baseDir, p)
	}

	var rawCandidates []string
	if len(trimmed) >= 5 && strings.EqualFold(trimmed[:5], "file:") {
		if tgt, ok := kit.ParseFilePreviewTargetWithExists(trimmed, baseDir, nil); ok {
			rawCandidates = append(rawCandidates, tgt.Path)
		} else {
			return nil
		}
	} else {
		if kit.HasNonFileURLScheme(trimmed) || strings.HasPrefix(trimmed, "//") {
			return nil
		}
		rawCandidates = append(rawCandidates, trimmed)
		if strings.Contains(trimmed, "%") {
			if unescaped, err := url.PathUnescape(trimmed); err == nil && unescaped != trimmed {
				rawCandidates = append(rawCandidates, unescaped)
			}
		}
	}

	out := make([]string, 0, len(rawCandidates))
	for _, rc := range rawCandidates {
		resolved := resolveOne(rc)
		if resolved == "" || (matchExt != nil && !matchExt(resolved)) {
			continue
		}
		dup := false
		for _, prev := range out {
			if prev == resolved {
				dup = true
				break
			}
		}
		if !dup {
			out = append(out, resolved)
		}
	}
	return out
}

func (ctl *Controller) statInlineMedia(path string) inlineMediaStat {
	if path == "" || !filepath.IsAbs(path) || strings.HasPrefix(path, "/Volumes/") {
		return inlineMediaStat{}
	}
	now := time.Now()
	if ctl != nil && ctl.inlineStats != nil {
		if entry, ok := ctl.inlineStats[path]; ok && now.Sub(entry.checkedAt) < inlineMediaStatTTL {
			return entry
		}
	}
	var entry inlineMediaStat
	entry.checkedAt = now
	if info, err := os.Stat(path); err == nil && !info.IsDir() {
		entry.exists = true
		entry.size = info.Size()
		entry.modTime = info.ModTime()
	}
	if ctl != nil {
		if ctl.inlineStats == nil {
			ctl.inlineStats = make(map[string]inlineMediaStat, 16)
		} else if len(ctl.inlineStats) >= 256 {
			clear(ctl.inlineStats)
		}
		ctl.inlineStats[path] = entry
	}
	return entry
}

func (ctl *Controller) classifyMediaDest(rawDest, baseDir string, remoteFS bool) (mediaItem, bool) {
	trimmed := strings.TrimSpace(rawDest)
	if trimmed == "" {
		return mediaItem{}, false
	}
	if len(trimmed) >= 11 && strings.EqualFold(trimmed[:11], "data:audio/") {
		return mediaItem{
			kind:     MediaAudio,
			rawDest:  trimmed,
			resolved: trimmed,
			exists:   true,
		}, true
	}
	if candidates := ResolveMediaCandidates(trimmed, baseDir, remoteFS, kit.IsVideoPreviewExt); len(candidates) > 0 {
		chosen := candidates[0]
		var st inlineMediaStat
		if !remoteFS {
			for _, cand := range candidates {
				if cur := ctl.statInlineMedia(cand); cur.exists {
					chosen = cand
					st = cur
					break
				}
			}
		}
		return mediaItem{
			kind:     MediaVideo,
			rawDest:  trimmed,
			resolved: chosen,
			exists:   st.exists,
			size:     st.size,
			modTime:  st.modTime,
		}, true
	}
	if candidates := ResolveMediaCandidates(trimmed, baseDir, remoteFS, kit.IsAudioPreviewExt); len(candidates) > 0 {
		chosen := candidates[0]
		var st inlineMediaStat
		if !remoteFS {
			for _, cand := range candidates {
				if cur := ctl.statInlineMedia(cand); cur.exists {
					chosen = cand
					st = cur
					break
				}
			}
		}
		return mediaItem{
			kind:     MediaAudio,
			rawDest:  trimmed,
			resolved: chosen,
			exists:   st.exists,
			size:     st.size,
			modTime:  st.modTime,
		}, true
	}
	return mediaItem{
		kind:    MediaImage,
		rawDest: trimmed,
	}, false
}

// webMediaItem is the picture or video at the https address rawDest. Audio is
// not among them: Kong's player takes files only.
func webMediaItem(rawDest string) (mediaItem, bool) {
	address := strings.TrimSpace(rawDest)
	if !kit.IsWebAddress(address) {
		return mediaItem{}, false
	}
	item := mediaItem{kind: MediaImage, web: true, rawDest: address, resolved: address, exists: true}
	switch name := kit.WebAddressFile(address); {
	case kit.IsAudioPreviewExt(name):
		return mediaItem{}, false
	case kit.IsVideoPreviewExt(name):
		item.kind = MediaVideo
	}
	return item, true
}

func (ctl *Controller) extractMediaParagraph(d *parser.Document, blockIdx int, baseDir string, remoteFS, web bool) ([]mediaItem, bool) {
	if d == nil || d.Block(blockIdx).Kind != parser.Paragraph {
		return nil, false
	}
	in := d.Inlines(blockIdx)
	if len(in) == 0 {
		return nil, false
	}
	var items []mediaItem
	for k := 0; k < len(in); k = in[k].Next {
		n := &in[k]
		switch n.Kind {
		case parser.Image:
			if n.Pending {
				return nil, false
			}
			alt := strings.TrimSpace(parser.PlainText(in[k+1 : n.Next]))
			item, isWeb := mediaItem{}, false
			if web {
				item, isWeb = webMediaItem(n.Dest)
			}
			if !isWeb {
				item, _ = ctl.classifyMediaDest(n.Dest, baseDir, remoteFS)
			}
			item.alt = alt
			item.title = n.Title
			items = append(items, item)
		case parser.SoftBreak, parser.LineBreak:
		case parser.Text:
			if strings.TrimSpace(n.Text) != "" {
				return nil, false
			}
		default:
			return nil, false
		}
	}
	if len(items) == 0 {
		return nil, false
	}
	return items, true
}

// CloseInlineVideo releases any open inline Markdown video player.
func (ctl *Controller) CloseInlineVideo() {
	if ctl == nil {
		return
	}
	iv := &ctl.InlineVideo
	ctl.host.DetachInlineVideoIfBorrowed(iv.Player)
	if iv.Player != nil {
		iv.Player.Close()
		iv.Player = nil
	}
	iv.Key = ""
	iv.Path = ""
	iv.ModTime = time.Time{}
	iv.ErrMsg = ""
}

// PauseInlineVideo pauses active inline Markdown video playback if playing.
func (ctl *Controller) PauseInlineVideo() {
	if ctl == nil {
		return
	}
	if ctl.InlineVideo.Player != nil && ctl.InlineVideo.Player.Playing() {
		ctl.InlineVideo.Player.Pause()
	}
}

func (ctl *Controller) toggleInlineVideo(cardKey, path string, modTime time.Time) {
	if ctl == nil || path == "" {
		return
	}
	iv := &ctl.InlineVideo
	if iv.Key == cardKey && iv.Path == path && iv.Player != nil && iv.ModTime.Equal(modTime) {
		if iv.Player.Playing() {
			iv.Player.Pause()
		} else {
			ctl.host.StopAudioPlayback()
			ctl.host.PauseExplorerVideoPreviews()
			iv.Player.Play()
		}
		ctl.host.InvalidateAllWindows()
		return
	}

	ctl.host.StopAudioPlayback()
	ctl.host.PauseExplorerVideoPreviews()
	ctl.CloseInlineVideo()

	iv.Key = cardKey
	iv.Path = path
	iv.ModTime = modTime
	if !ctl.host.RuntimeReady() {
		iv.ErrMsg = ""
		return
	}
	player, err := kit.OpenVideo(path)
	if err != nil {
		iv.ErrMsg = err.Error()
		ctl.host.InvalidateAllWindows()
		return
	}
	player.SetMuted(iv.Muted)
	player.SetLoop(iv.Loop)
	iv.Player = player
	iv.ErrMsg = ""
	player.Play()
	ctl.host.InvalidateAllWindows()
}

// mediaServer returns the computer that has the file of item, which is in a
// document on serverID. pending says that a computer has yet to answer.
func mediaServer(item mediaItem, serverID, baseDir string, serverOf func(path string) (string, bool)) (server string, pending bool) {
	if serverOf == nil || item.web {
		return serverID, false
	}
	paths := []string{item.resolved}
	if item.kind == MediaImage {
		paths = ResolveMediaCandidates(item.rawDest, baseDir, true, kit.IsImageFileExt)
	}
	for _, path := range paths {
		if path == "" {
			continue
		}
		other, wait := serverOf(path)
		if other != serverID {
			return other, false
		}
		pending = pending || wait
	}
	return serverID, pending
}

// MediaBlockArgs say where the document of a media block is and what it may
// load.
type MediaBlockArgs struct {
	// ServerID is the computer the document is on.
	ServerID string
	// ServerOf, when set, tells which computer has one of its files, and
	// whether it is still finding out.
	ServerOf func(path string) (serverID string, pending bool)
	BlockID  string
	BaseDir  string
	RemoteFS func() bool
	// Web lets the document show pictures and videos at https addresses. It
	// is for what the user's own agents write: a document of someone else
	// would have this device call on whatever address it names.
	Web bool
	// Whole, for a view that shows part of a document, returns all of it, so
	// that the preview of one image moves through every image of it.
	Whole func() string
}

// ConfigureMediaBlock installs an inline media paragraph renderer (bounded image
// previews, video cards, and audio player cards) onto opts, whose OnLink opens
// what a card has on the web: set it before.
func (ctl *Controller) ConfigureMediaBlock(opts *md.Options, a MediaBlockArgs) {
	if opts == nil {
		return
	}
	a.ServerID = ctl.host.NormalizeServerID(a.ServerID)
	opts.Block = func(d *parser.Document, i int) bool {
		// What the paragraph names never changes while it shows, unlike where
		// the files are.
		items, ok := ctl.extractMediaParagraph(d, i, a.BaseDir, true, a.Web)
		if !ok {
			return false
		}
		t := kit.Theme()
		p := ctl.host.ThemePalette(t.Dark, kit.Colors(t.Dark))
		v := mediaView{
			Controller: ctl, MediaBlockArgs: a,
			p: p, tones: ctl.host.ChatTones(t, p), tx: ctl.host.Tx(), mono: s.Font(ctl.host.MonoFontFamily()),
			key: a.BlockID + "|" + strconv.Itoa(i), doc: d, openLink: opts.OnLink,
		}
		var box ui.Element
		if slices.ContainsFunc(items, func(item mediaItem) bool { return item.kind != MediaImage }) {
			box = ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(8), s.Align(s.Center))
		} else {
			box = ui.Row().Style(s.Wrap(true), s.Gap(8), s.AlignSelf(s.Stretch), s.Align(s.Center), s.Justify(s.Center))
		}
		box.Children(func() {
			for n, item := range items {
				live.From(func() mediaCard { return v.card(n, item) }, v.render)
			}
		})
		return true
	}
}

// mediaView is a paragraph of media in a document, as it shows.
type mediaView struct {
	*Controller
	MediaBlockArgs
	p     kit.Palette
	tones Tones
	tx    locales.Messages
	mono  s.Attr
	// key names the paragraph, and doc is the document it is in.
	key      string
	doc      *parser.Document
	openLink func(url string) bool
}

// mediaCard is one item of the paragraph, and where its file is now.
type mediaCard struct {
	key  string
	item mediaItem
	// serverID is the computer with the file. searching says that it may
	// still turn out to be another one.
	serverID  string
	searching bool
	// remote says that the file is not where this device plays it from.
	remote bool
}

// afar reports whether a file on serverID is reached through that computer.
func (v mediaView) afar(serverID string) bool {
	return v.RemoteFS() && !v.host.CanOpenInLocalHostShell(serverID)
}

// card finds the n-th item of the paragraph.
func (v mediaView) card(n int, item mediaItem) mediaCard {
	place := func(afar bool) {
		if item.kind != MediaImage && !item.web {
			found, _ := v.classifyMediaDest(item.rawDest, v.BaseDir, afar)
			found.alt, found.title = item.alt, item.title
			item = found
		}
	}
	documentAfar := v.afar(v.ServerID)
	place(documentAfar)
	c := mediaCard{}
	c.serverID, c.searching = v.serverOf(item)
	c.remote = !item.web && v.afar(c.serverID)
	if documentAfar && !c.remote {
		place(false) // its file is here, though the document is elsewhere
	}
	c.item = item
	dest := item.resolved
	if dest == "" {
		dest = item.rawDest
	}
	c.key = v.key + "|" + strconv.Itoa(n) + "|" + dest
	return c
}

func (v mediaView) serverOf(item mediaItem) (serverID string, pending bool) {
	return mediaServer(item, v.ServerID, v.BaseDir, v.ServerOf)
}

// document is the whole document the paragraph is in.
func (v mediaView) document() *parser.Document {
	if v.Whole != nil {
		if src := v.Whole(); src != "" {
			full := parser.New(parser.Default)
			full.Set(src)
			return full
		}
	}
	return v.doc
}

func (v mediaView) render(c mediaCard) {
	switch c.item.kind {
	case MediaVideo:
		v.video(c)
	case MediaAudio:
		v.audio(c)
	case MediaImage:
		v.image(c)
	}
}
