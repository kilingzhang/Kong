package toolcards

import (
	"strings"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

type toolMediaKind uint8

const (
	mediaNone toolMediaKind = iota
	mediaImage
	mediaVideo
	mediaAudio
)

type toolFileMedia struct {
	kind toolMediaKind
	raw  string
	path string
}

// PreviewImage is one image of a card's media, which its preview can move to.
type PreviewImage struct {
	Label string
	Load  func() *ThumbEntry
}

func toolFileMediaKind(path string) toolMediaKind {
	switch {
	case kit.IsImageFileExt(path):
		return mediaImage
	case kit.IsVideoPreviewExt(path):
		return mediaVideo
	case kit.IsAudioPreviewExt(path):
		return mediaAudio
	default:
		return mediaNone
	}
}

func (ctrl *Controller) resolveToolFileMedia(raw, baseDir string, remote bool) toolFileMedia {
	paths := ctrl.host.ResolveMediaCandidates(raw, baseDir, remote, func(path string) bool {
		return toolFileMediaKind(path) != mediaNone
	})
	if len(paths) == 0 {
		return toolFileMedia{}
	}
	return toolFileMedia{kind: toolFileMediaKind(paths[0]), raw: raw, path: paths[0]}
}

// toolOutputMedia finds the pictures, videos and sounds that output names on lines
// of their own, up to four of them.
func (ctrl *Controller) toolOutputMedia(output, baseDir string, remote bool) []toolFileMedia {
	var files []toolFileMedia
	seen := map[string]bool{}
	for line := range strings.Lines(output) {
		path := strings.TrimSpace(line)
		if path == "" || (strings.ContainsAny(path, " \t") && !kit.IsAnyOSAbsPath(path) &&
			!strings.HasPrefix(path, "./") && !strings.HasPrefix(path, "~/") &&
			!strings.HasPrefix(path, `.\`) && !strings.HasPrefix(path, `~\`) &&
			!strings.HasPrefix(strings.ToLower(path), "file:")) {
			continue
		}
		media := ctrl.resolveToolFileMedia(path, baseDir, remote)
		if media.kind == mediaNone || seen[media.path] {
			continue
		}
		seen[media.path] = true
		if files = append(files, media); len(files) == 4 {
			break
		}
	}
	return files
}

// outputMedia shows the files a tool names in what it printed.
func (c card) outputMedia() {
	host := c.ctrl.host
	type output struct {
		text, folder string
		remote       bool
	}
	live.From(func() output {
		item := c.Item()
		return output{kit.FirstNonEmptyString(item.Output, item.Text), kit.FirstNonEmptyString(item.Cwd, c.ProjectRoot), host.UsesGatewayFS(host.FilesServerID(c.BlockID))}
	}, func(out output) {
		files := c.ctrl.toolOutputMedia(out.text, out.folder, out.remote)
		if len(files) == 0 {
			return
		}
		rule(c.Tones.CardBorder)
		ui.Row().Style(s.Padding(8, 10), s.Gap(6), s.Wrap(true), s.Width(s.Fill), s.MinWidth(0)).Children(func() {
			for _, media := range files {
				c.mediaTile(mediaTile{media: media, folder: out.folder, label: kit.RemotePathBase(media.path), openImage: func() {
					var images []PreviewImage
					at := 0
					for _, file := range files {
						if file.kind != mediaImage {
							continue
						}
						if file == media {
							at = len(images)
						}
						images = append(images, c.fileImage(out.folder, file, kit.RemotePathBase(file.path)))
					}
					host.OpenImagePreviewSet(images, at)
				}})
			}
		})
	})
}

func (c card) fileImage(folder string, media toolFileMedia, label string) PreviewImage {
	return PreviewImage{Label: label, Load: func() *ThumbEntry {
		return c.ctrl.LoadMarkdownImage(c.ctrl.host.FileServerID(c.BlockID, media.path), folder, media.raw)
	}}
}

// shown is the picture that load brings, which is asked for again and again while
// the window shows, so that a newer version replaces it.
func shown(load func() ui.ImageSource) func() ui.ImageSource {
	hidden := ui.Current().WindowHidden()
	var src ui.ImageSource
	live.Sync(func() {
		if !hidden.Peek() {
			src = load()
		}
	})
	ui.Watch(hidden.Get, func(now, before bool) {
		if before && !now {
			live.Changed()
		}
	})
	return live.Of(func() ui.ImageSource { return src })
}

// source is the picture of a thumbnail once it loaded.
func (e *ThumbEntry) source() ui.ImageSource {
	if e == nil || !e.OK {
		return nil
	}
	return e.Src
}

// fitted fills its place with a picture, as fit says.
func fitted(src ui.ImageSource, fit ui.Fit) {
	ui.Image(func() ui.ImageSource { return src }).Fit(fit).Style(s.Width(s.Fill), s.Height(s.Fill))
}

// mediaTile is a file a tool made, with its picture where it has one.
type mediaTile struct {
	media         toolFileMedia
	folder, label string
	// openImage previews the image among those of the card.
	openImage func()
}

func (c card) mediaTile(m mediaTile) {
	p, tones, host, media := c.P, c.Tones, c.ctrl.host, m.media
	action := c.Tx.AgentPreviewFileTooltip(m.label)
	picture := live.Just[ui.ImageSource](nil)
	switch media.kind {
	case mediaImage:
		picture = shown(func() ui.ImageSource { return c.fileImage(m.folder, media, m.label).Load().source() })
	case mediaVideo:
		action = c.Tx.FilePreviewVideoPlay() + ": " + m.label
		picture = c.videoPoster(media.path)
	case mediaAudio:
		action = c.Tx.AgentAudioPlay() + ": " + m.label
	}
	marked := s.Of(s.BorderWidth(1), s.BorderColor(p.Accent))
	ui.ButtonBase().Label(action).Tooltip(m.label).OnClick(func() {
		server := host.FileServerID(c.BlockID, media.path)
		switch {
		case media.kind == mediaImage && picture() != nil:
			m.openImage()
		case media.kind == mediaVideo && picture() != nil && host.CanOpenInLocalHostShell(server):
			host.OpenVideoPreview(m.label, media.path, c.BlockID, m.folder)
		default:
			host.OpenFilePreviewFromBlock(c.BlockID, m.folder, kit.FilePreviewTarget{Path: media.path, ServerID: server})
		}
	}).Style(s.Direction(s.Vertical), s.Align(s.Stretch), s.Width(176), s.MaxWidth(s.Percent(100)), s.MinWidth(0), s.Radius(6), s.Overflow(s.Clip),
		s.Background(tones.CardBg), s.BorderWidth(.5), s.BorderColor(tones.CardBorder), kit.Hovered(marked), s.FocusVisible(marked)).Children(func() {
		if media.kind != mediaAudio {
			ui.Box().IgnoreInput(true).Style(s.Width(s.Fill), s.Height(99), s.Align(s.Center), s.Justify(s.Center), s.Background(p.SurfaceRaised)).Children(func() {
				live.From(picture, func(src ui.ImageSource) {
					if src != nil {
						fitted(src, ui.Contain)
					} else if media.kind != mediaVideo {
						kit.FilePreviewIconForPath(media.path).StandardView(tones.Secondary)
					}
				})
				if media.kind == mediaVideo {
					playMark()
				}
			})
		}
		ui.Row().Style(s.MinHeight(23), s.Padding(4, 7), s.Gap(5), s.Width(s.Fill)).Children(func() {
			if media.kind == mediaAudio {
				kit.AudioWaveIcon.StandardView(tones.Secondary)
			}
			ui.Text(m.label).Style(s.FontSize(kit.FontCaption), s.TextColor(p.Text), s.SingleLine(true), s.MinWidth(0))
		})
	})
}

// playMark stands over the picture of a video.
func playMark() {
	ui.Box().Style(s.Position(s.Absolute), s.Insets(0), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
		ui.Box().Style(s.Width(30), s.Height(30), s.Radius(15), s.Align(s.Center), s.Justify(s.Center), s.Background(s.RGBA(0, 0, 0, .62))).Children(func() {
			kit.PlayIcon.StandardView(s.RGBA(255, 255, 255, 1))
		})
	})
}

// videoPoster is a picture out of a video, which stays while its card shows.
type videoPoster struct {
	started bool
	src     ui.ImageSource
}

// posterSlots is how many videos are looked into at a time.
var posterSlots = make(chan struct{}, 2)

func (c card) videoPoster(path string) func() ui.ImageSource {
	host := c.ctrl.host
	server := host.FileServerID(c.BlockID, path)
	poster := live.Keep[videoPoster]("video-poster-" + server + "\x00" + path)
	return shown(func() ui.ImageSource {
		if !poster.started {
			source := path
			if host.UsesGatewayFS(server) && !host.CanOpenInLocalHostShell(server) {
				source = ""
				if host.RuntimeReady() {
					source = host.RemoteMediaStreamURL(server, path)
				}
			}
			if source != "" {
				poster.started = true
				poster.load(source, host)
			}
		}
		return poster.src
	})
}

func (v *videoPoster) load(source string, host Host) {
	if !host.RuntimeReady() {
		v.src = kit.LoadVideoPoster(source)
		return
	}
	go func() {
		posterSlots <- struct{}{}
		src := kit.LoadVideoPoster(source)
		<-posterSlots
		if src != nil {
			mygo.RunOnMain(func() {
				v.src = src
				host.InvalidateAllWindows()
			})
		}
	}()
}

// mediaRow shows the pictures and files an MCP server gave back.
func (c card) mediaRow(item Item, full bool) {
	host := c.ctrl.host
	remote := host.UsesGatewayFS(host.FilesServerID(c.BlockID))
	files := make([]toolFileMedia, len(item.Media))
	for i, m := range item.Media {
		files[i] = c.ctrl.resolveToolFileMedia(m.Path, c.ProjectRoot, remote)
	}
	openImage := func(which int) {
		var images []PreviewImage
		at := 0
		for i, m := range item.Media {
			label := host.MediaDisplayName(c.Tx, m)
			image := PreviewImage{Label: label, Load: func() *ThumbEntry { return c.ctrl.LoadImageThumbForBlock(c.BlockID, mediaSource(m)) }}
			if files[i].kind == mediaImage {
				image = c.fileImage(c.ProjectRoot, files[i], label)
			} else if files[i].kind != mediaNone || !mediaIsImage(m) {
				continue
			}
			if i == which {
				at = len(images)
			}
			images = append(images, image)
		}
		host.OpenImagePreviewSet(images, at)
	}
	ui.Row().Style(s.Padding(7, inset(full), 7, 9), s.Wrap(true), s.Gap(6), s.Width(s.Fill), s.MinWidth(0)).Children(func() {
		for i, m := range item.Media {
			label := host.MediaDisplayName(c.Tx, m)
			if files[i].kind != mediaNone {
				c.mediaTile(mediaTile{media: files[i], folder: c.ProjectRoot, label: label, openImage: func() { openImage(i) }})
			} else {
				c.sentTile(m, label, func() { openImage(i) })
			}
		}
	})
}

// sentTile is a picture or file that came with the answer itself, or from the web.
func (c card) sentTile(m agentproto.MediaInput, label string, openImage func()) {
	host, tones := c.ctrl.host, c.Tones
	picture := live.Just[ui.ImageSource](nil)
	if mediaIsImage(m) {
		picture = shown(func() ui.ImageSource { return c.ctrl.LoadImageThumbForBlock(c.BlockID, mediaSource(m)).source() })
	}
	ui.ButtonBase().Label(label).OnClick(func() {
		switch {
		case picture() != nil:
			openImage()
		case m.Path != "" || mediaIsHTTPURL(m.URL):
			host.PreviewMedia(c.BlockID, c.ProjectRoot, m, label)
		default:
			host.ActionBlockedToast(label, c.Tx.AgentMediaPreviewBlocked())
		}
	}).Style(s.Width(120), s.Height(84), s.Radius(6), s.Overflow(s.Clip), s.Align(s.Center), s.Justify(s.Center), s.Background(tones.CardBg), s.BorderWidth(.5), s.BorderColor(c.ct.Sep)).Children(func() {
		live.From(picture, func(src ui.ImageSource) {
			if src != nil {
				fitted(src, ui.Cover)
				return
			}
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.Padding(6), s.Gap(3)).Children(func() {
				kit.AgentVisionIcon.StandardView(tones.Secondary)
				ui.Text(label).Style(s.FontSize(kit.FontMicro), s.TextColor(tones.Secondary), s.MaxWidth(104), s.SingleLine(true))
			})
		})
	})
}

// mediaSource is where the file of m is.
func mediaSource(m agentproto.MediaInput) string {
	return kit.FirstNonEmptyString(strings.TrimSpace(m.Path), strings.TrimSpace(m.URL))
}

func mediaIsImage(m agentproto.MediaInput) bool {
	return m.Kind == agentproto.MediaKindLocalImage || m.Kind == agentproto.MediaKindImage
}

func mediaIsHTTPURL(raw string) bool {
	lower := strings.ToLower(strings.TrimSpace(raw))
	return strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://")
}
