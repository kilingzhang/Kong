package main

import (
	"path/filepath"
	"strconv"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	markdownui "kong/internal/ui/chat/markdown"
	mediaui "kong/internal/ui/chat/media"
	"kong/internal/ui/kit"
	"kong/locales"
)

type agentToolFileMedia struct {
	kind markdownui.MediaKind
	raw  string
	path string
}

type agentToolOutputMediaState struct {
	output, baseDir string
	remote          bool
	files           []agentToolFileMedia
}

func agentToolFileMediaKind(path string) markdownui.MediaKind {
	switch {
	case kit.IsImageFileExt(path):
		return markdownui.MediaImage
	case kit.IsVideoPreviewExt(path):
		return markdownui.MediaVideo
	case kit.IsAudioPreviewExt(path):
		return markdownui.MediaAudio
	default:
		return markdownui.MediaNone
	}
}

func resolveAgentToolFileMedia(raw, baseDir string, remote bool) agentToolFileMedia {
	paths := markdownui.ResolveMediaCandidates(raw, baseDir, remote, func(path string) bool {
		return agentToolFileMediaKind(path) != markdownui.MediaNone
	})
	if len(paths) == 0 {
		return agentToolFileMedia{}
	}
	return agentToolFileMedia{kind: agentToolFileMediaKind(paths[0]), raw: raw, path: paths[0]}
}

func agentToolOutputMedia(output, baseDir string, remote bool) []agentToolFileMedia {
	var files []agentToolFileMedia
	for line := range strings.Lines(output) {
		path := strings.TrimSpace(line)
		if path == "" || (strings.ContainsAny(path, " \t") && !filepath.IsAbs(path) &&
			!strings.HasPrefix(path, "./") && !strings.HasPrefix(path, "~/") &&
			!strings.HasPrefix(strings.ToLower(path), "file:")) {
			continue
		}
		media := resolveAgentToolFileMedia(path, baseDir, remote)
		if media.kind == markdownui.MediaNone {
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

type agentToolMediaArgs struct {
	p           kit.Palette
	tones       agentTones
	tx          locales.Messages
	serverID    string
	blockID     string
	baseDir     string
	projectRoot string
	key         string
	label       string
	item        *agentRenderItem
	media       agentToolFileMedia
}

func (a *app) renderAgentToolOutputMedia(c *ui.Context, card ui.Element, args agentToolMediaArgs) {
	tones, p, tx, blockID, projectRoot, item :=
		args.tones, args.p, args.tx, args.blockID, args.projectRoot, args.item
	output := kit.FirstNonEmptyString(item.Output, item.Text)
	if output == "" {
		return
	}
	sid := a.blockWorkspaceServerIDByID(blockID)
	baseDir := kit.FirstNonEmptyString(item.Cwd, projectRoot)
	remote := a.usesGatewayFS(sid)
	key := agentItemKey(item)
	state := ui.Local(card, "tool-output-media", func() agentToolOutputMediaState { return agentToolOutputMediaState{} })
	if state.output != output || state.baseDir != baseDir || state.remote != remote {
		state.output, state.baseDir, state.remote = output, baseDir, remote
		state.files = agentToolOutputMedia(output, baseDir, remote)
	}
	if len(state.files) == 0 {
		return
	}
	ui.Box(c).Height(0.5).FillWidth().Background(tones.CardBorder)
	ui.Row(c.Key("tool-output-media-"+key)).Padding(8, 10).Gap(6).Wrap().FillWidth().MinWidth(0).
		Children(func() {
			for i, media := range state.files {
				a.renderAgentToolFileMedia(c, agentToolMediaArgs{
					p: p, tones: tones, tx: tx, serverID: sid, blockID: blockID, baseDir: baseDir,
					key: key + "-output-" + strconv.Itoa(i), label: filepath.Base(media.path), media: media,
				})
			}
		})
}

func (a *app) renderAgentToolFileMedia(c *ui.Context, args agentToolMediaArgs) {
	p, tones, tx, serverID, blockID, baseDir, key, label, media :=
		args.p, args.tones, args.tx, args.serverID, args.blockID, args.baseDir, args.key, args.label, args.media
	action := tx.AgentPreviewFileTooltip(label)
	if media.kind == markdownui.MediaVideo {
		action = tx.FilePreviewVideoPlay() + ": " + label
	} else if media.kind == markdownui.MediaAudio {
		action = tx.AgentAudioPlay() + ": " + label
	}
	tile := ui.ButtonBase(c.Key("tool-file-media-"+key)).
		Width(176).MaxWidthPercent(100).MinWidth(0).Radius(6).Clip().
		Background(tones.CardBg).Border(0.5, tones.CardBorder).Label(action).Tooltip(label)
	if tile.Hovered() || tile.FocusVisible() {
		tile.Border(1, p.Accent)
	}
	var image *agentThumbEntry
	var src ui.ImageSource
	if !c.WindowHidden() {
		switch media.kind {
		case markdownui.MediaImage:
			image = a.agentLoadMarkdownImage(serverID, baseDir, media.raw)
			if image != nil && image.ok {
				src = image.src
			}
		case markdownui.MediaVideo:
			src = a.agentToolVideoPoster(c, tile, serverID, media.path)
		}
	}

	tile.OnClick(func() {
		switch {
		case media.kind == markdownui.MediaImage && src != nil:
			a.openImagePreviewFromThumb(label, image, nil)
		case media.kind == markdownui.MediaVideo && src != nil && a.canOpenInLocalHostShell(serverID):
			a.media().OpenVideoPreview(mediaui.VideoPreviewOpenOpts{
				Title: label, Path: media.path, BlockID: blockID, BaseDir: baseDir,
			})
		default:
			a.explorer().OpenFilePreviewFromBlock(blockID, baseDir, kit.FilePreviewTarget{Path: media.path, ServerID: serverID})
		}
	})
	tile.Children(func() {
		ui.Column(c).FillWidth().MinWidth(0).Children(func() {
			if media.kind != markdownui.MediaAudio {
				ui.Box(c).FillWidth().Height(99).Center().Background(p.SurfaceRaised).IgnoreInput(true).Children(func() {
					if src != nil {
						ui.Image(c, src).Fill().Fit(ui.Contain)
					} else if media.kind != markdownui.MediaVideo {
						kit.FilePreviewIconForPath(media.path).StandardView(c, tones.Secondary)
					}
					if media.kind == markdownui.MediaVideo {
						ui.Box(c).Absolute().Fill().Center().Children(func() {
							ui.Box(c).Size(30, 30).Radius(15).Center().Background(ui.RGBA(0, 0, 0, 0.62)).Children(func() {
								agentPlayIcon.StandardView(c, ui.RGBA(255, 255, 255, 1))
							})
						})
					}
				})
			}
			ui.Row(c).MinHeight(23).Padding(4, 7).Gap(5).FillWidth().AlignItems(ui.Center).Children(func() {
				if media.kind == markdownui.MediaAudio {
					kit.AudioWaveIcon.StandardView(c, tones.Secondary).Shrink(0)
				}
				ui.Text(c, label).FontSize(11).TextColor(p.Text).SingleLine().Ellipsis("…").MinWidth(0)
			})
		})
	})
}

type agentToolVideoPosterState struct {
	started bool
	src     ui.ImageSource
}

var agentToolVideoPosterSlots = make(chan struct{}, 2)

func (a *app) agentToolVideoPoster(c *ui.Context, tile ui.Element, serverID, path string) ui.ImageSource {
	key := struct{ serverID, path string }{serverID, path}
	state := ui.Local(tile, key, func() agentToolVideoPosterState { return agentToolVideoPosterState{} })
	if !state.started {
		source := path
		if a.usesGatewayFS(serverID) && !a.canOpenInLocalHostShell(serverID) {
			if !a.winLifecycle.runtimeReady {
				return nil
			}
			source = a.remoteMediaStreamURL(serverID, path)
			if source == "" {
				return nil
			}
		}
		state.started = true
		if !a.winLifecycle.runtimeReady {
			state.src = kit.LoadVideoPoster(source)
		} else {
			services := c.Services()
			go func() {
				agentToolVideoPosterSlots <- struct{}{}
				src := kit.LoadVideoPoster(source)
				<-agentToolVideoPosterSlots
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
