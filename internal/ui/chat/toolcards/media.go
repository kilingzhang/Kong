package toolcards

import (
	"strconv"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"kong/locales"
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

type toolOutputMediaState struct {
	output, baseDir string
	remote          bool
	files           []toolFileMedia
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
	if ctrl == nil || ctrl.host == nil {
		return toolFileMedia{}
	}
	paths := ctrl.host.ResolveMediaCandidates(raw, baseDir, remote, func(path string) bool {
		return toolFileMediaKind(path) != mediaNone
	})
	if len(paths) == 0 {
		return toolFileMedia{}
	}
	return toolFileMedia{kind: toolFileMediaKind(paths[0]), raw: raw, path: paths[0]}
}

func (ctrl *Controller) toolOutputMedia(output, baseDir string, remote bool) []toolFileMedia {
	var files []toolFileMedia
	for line := range strings.Lines(output) {
		path := strings.TrimSpace(line)
		if path == "" || (strings.ContainsAny(path, " \t") && !kit.IsAnyOSAbsPath(path) &&
			!strings.HasPrefix(path, "./") && !strings.HasPrefix(path, "~/") &&
			!strings.HasPrefix(path, `.\`) && !strings.HasPrefix(path, `~\`) &&
			!strings.HasPrefix(strings.ToLower(path), "file:")) {
			continue
		}
		media := ctrl.resolveToolFileMedia(path, baseDir, remote)
		if media.kind == mediaNone {
			continue
		}
		duplicate := false
		for _, file := range files {
			if file.path == media.path {
				duplicate = true
				break
			}
		}
		if !duplicate {
			files = append(files, media)
			if len(files) == 4 {
				break
			}
		}
	}
	return files
}

type toolMediaArgs struct {
	p           kit.Palette
	tones       kit.AgentTones
	tx          locales.Messages
	serverID    string
	blockID     string
	baseDir     string
	projectRoot string
	key         string
	label       string
	item        *Item
	media       toolFileMedia
	// openImage previews this tile's image among the card's.
	openImage func()
}

func (ctrl *Controller) renderToolOutputMedia(c *ui.Context, card ui.Element, args toolMediaArgs) {
	tones, p, tx, blockID, projectRoot, item :=
		args.tones, args.p, args.tx, args.blockID, args.projectRoot, args.item
	output := kit.FirstNonEmptyString(item.Output, item.Text)
	if output == "" {
		return
	}
	baseDir := kit.FirstNonEmptyString(item.Cwd, projectRoot)
	remote := ctrl.host.UsesGatewayFS(ctrl.host.FilesServerID(blockID))
	key := cardItemKey(item)
	state := ui.Local(card, "tool-output-media", func() toolOutputMediaState { return toolOutputMediaState{} })
	if state.output != output || state.baseDir != baseDir || state.remote != remote {
		state.output, state.baseDir, state.remote = output, baseDir, remote
		state.files = ctrl.toolOutputMedia(output, baseDir, remote)
	}
	if len(state.files) == 0 {
		return
	}
	ui.Box(c).Height(0.5).FillWidth().Background(tones.CardBorder)
	ui.Row(c.Key("tool-output-media-"+key)).Padding(8, 10).Gap(6).Wrap().FillWidth().MinWidth(0).
		Children(func() {
			openAt := func(path string) {
				var images []PreviewImage
				index := 0
				for _, file := range state.files {
					if file.kind != mediaImage {
						continue
					}
					if file.path == path {
						index = len(images)
					}
					images = append(images, ctrl.fileImage(ctrl.host.FileServerID(blockID, file.path), baseDir, file, kit.RemotePathBase(file.path)))
				}
				ctrl.host.OpenImagePreviewSet(images, index)
			}
			for i, media := range state.files {
				ctrl.renderToolFileMedia(c, toolMediaArgs{
					p: p, tones: tones, tx: tx, serverID: ctrl.host.FileServerID(blockID, media.path), blockID: blockID, baseDir: baseDir,
					key: key + "-output-" + strconv.Itoa(i), label: kit.RemotePathBase(media.path), media: media,
					openImage: func() { openAt(media.path) },
				})
			}
		})
}

func (ctrl *Controller) fileImage(serverID, baseDir string, media toolFileMedia, label string) PreviewImage {
	return PreviewImage{Label: label, Load: func() *ThumbEntry {
		return ctrl.LoadMarkdownImage(serverID, baseDir, media.raw)
	}}
}

func (ctrl *Controller) renderToolFileMedia(c *ui.Context, args toolMediaArgs) {
	p, tones, tx, serverID, blockID, baseDir, key, label, media :=
		args.p, args.tones, args.tx, args.serverID, args.blockID, args.baseDir, args.key, args.label, args.media
	action := tx.AgentPreviewFileTooltip(label)
	if media.kind == mediaVideo {
		action = tx.FilePreviewVideoPlay() + ": " + label
	} else if media.kind == mediaAudio {
		action = tx.AgentAudioPlay() + ": " + label
	}
	tile := ui.ButtonBase(c.Key("tool-file-media-"+key)).
		Width(176).MaxWidthPercent(100).MinWidth(0).Radius(6).Clip().
		Background(tones.CardBg).Border(0.5, tones.CardBorder).Label(action).Tooltip(label)
	if tile.Hovered() || tile.FocusVisible() {
		tile.Border(1, p.Accent)
	}
	var image *ThumbEntry
	var src ui.ImageSource
	if !c.WindowHidden() {
		switch media.kind {
		case mediaImage:
			image = ctrl.LoadMarkdownImage(serverID, baseDir, media.raw)
			if image != nil && image.OK {
				src = image.Src
			}
		case mediaVideo:
			src = ctrl.toolVideoPoster(c, tile, serverID, media.path)
		}
	}

	tile.OnClick(func() {
		switch {
		case media.kind == mediaImage && src != nil:
			if args.openImage != nil {
				args.openImage()
			} else {
				ctrl.host.OpenImagePreviewFromThumb(label, image)
			}
		case media.kind == mediaVideo && src != nil && ctrl.host.CanOpenInLocalHostShell(serverID):
			ctrl.host.OpenVideoPreview(label, media.path, blockID, baseDir)
		default:
			ctrl.host.OpenFilePreviewFromBlock(blockID, baseDir, kit.FilePreviewTarget{Path: media.path, ServerID: serverID})
		}
	})
	tile.Children(func() {
		ui.Column(c).FillWidth().MinWidth(0).Children(func() {
			if media.kind != mediaAudio {
				ui.Box(c).FillWidth().Height(99).Center().Background(p.SurfaceRaised).IgnoreInput(true).Children(func() {
					if src != nil {
						ui.Image(c, src).Fill().Fit(ui.Contain)
					} else if media.kind != mediaVideo {
						kit.FilePreviewIconForPath(media.path).StandardView(c, tones.Secondary)
					}
					if media.kind == mediaVideo {
						ui.Box(c).Absolute().Fill().Center().Children(func() {
							ui.Box(c).Size(30, 30).Radius(15).Center().Background(ui.RGBA(0, 0, 0, 0.62)).Children(func() {
								kit.PlayIcon.StandardView(c, ui.RGBA(255, 255, 255, 1))
							})
						})
					}
				})
			}
			ui.Row(c).MinHeight(23).Padding(4, 7).Gap(5).FillWidth().AlignItems(ui.Center).Children(func() {
				if media.kind == mediaAudio {
					kit.AudioWaveIcon.StandardView(c, tones.Secondary).Shrink(0)
				}
				ui.Text(c, label).FontSize(kit.FontCaption).TextColor(p.Text).SingleLine().Ellipsis("…").MinWidth(0)
			})
		})
	})
}

type toolVideoPosterState struct {
	started bool
	src     ui.ImageSource
}

var toolVideoPosterSlots = make(chan struct{}, 2)

func (ctrl *Controller) toolVideoPoster(c *ui.Context, tile ui.Element, serverID, path string) ui.ImageSource {
	key := struct{ serverID, path string }{serverID, path}
	state := ui.Local(tile, key, func() toolVideoPosterState { return toolVideoPosterState{} })
	if !state.started {
		source := path
		if ctrl.host.UsesGatewayFS(serverID) && !ctrl.host.CanOpenInLocalHostShell(serverID) {
			if !ctrl.host.RuntimeReady() {
				return nil
			}
			source = ctrl.host.RemoteMediaStreamURL(serverID, path)
			if source == "" {
				return nil
			}
		}
		state.started = true
		if !ctrl.host.RuntimeReady() {
			state.src = kit.LoadVideoPoster(source)
		} else {
			services := c.Services()
			go func() {
				toolVideoPosterSlots <- struct{}{}
				src := kit.LoadVideoPoster(source)
				<-toolVideoPosterSlots
				if src != nil {
					mygo.RunOnMain(func() {
						state.src = src
						services.Invalidate()
					})
				}
			}()
		}
	}
	return state.src
}
