package chat

import (
	"strconv"

	"github.com/egoist/mygo/ui"

	"kong/internal/citation"
	"kong/internal/ui/kit"
)

type agentComposerCitationButtonsArgs struct {
	Args                              AgentComposerDeckArgs
	Matches                           []AgentPromptReference
	Chips                             []agentComposerCitation
	IconSize, EditBtnW, Gap, FontSize float32
}

// renderAgentComposerCitationButtons draws the link and trailing actions for
// each inline citation on top of its measured text range.
func (a *Controller) renderAgentComposerCitationButtons(
	c *ui.Context, body, in ui.Element, req agentComposerCitationButtonsArgs,
) {
	args, matches, chips := req.Args, req.Matches, req.Chips
	iconSize, editBtnW, gap, fontSize := req.IconSize, req.EditBtnW, req.Gap, req.FontSize
	p, tx, blk, pv := args.P, args.Tx, args.Blk, args.Pv
	ink := p.AccentOnContainer
	bounds := body.LayoutBounds()
	inputBounds := in.LayoutBounds()
	for i, match := range matches {
		if i >= len(pv.Citations.ComposerCitationRects) {
			break
		}
		rect := pv.Citations.ComposerCitationRects[i]
		chip := chips[i]
		if rect.W < chip.chromeWidth || rect.H <= 0 {
			continue
		}
		label := chip.Label
		key := blk.ID + "-" + strconv.Itoa(i)
		ui.Row(c.Key("composer-inline-citation-"+key)).
			Absolute().Left(inputBounds.X-bounds.X+rect.X).Top(inputBounds.Y-bounds.Y+rect.Y).Size(rect.W, rect.H).
			AlignItems(ui.Center).Gap(gap).ZIndex(1).Children(func() {
			link := ui.ButtonBase(c.Key("composer-citation-open-" + key)).
				FillHeight().MinWidth(0).Grow(1).Gap(gap).AlignItems(ui.Center).Radius(3).
				Cursor(ui.CursorPointer).Role(ui.RoleLink).Label(label)
			link.Children(func() {
				switch {
				case match.Session != nil:
					kit.EngineBrandIcon(match.Session.AgentType).DrawView(c, iconSize, ink, 0, false).Shrink(0)
				case match.Citation.IsFile():
					fileCitationIcon(match.Citation).View(c, iconSize, ink).Shrink(0)
				default:
					ui.Image(c, kit.CitationQuoteSVG).Size(iconSize, iconSize).Shrink(0).TextColor(ink)
				}
				text := ui.Text(c, chip.Text).FontSize(fontSize).FontWeight(kit.WeightMedium).TextColor(ink).
					SingleLine().Ellipsis("…").MinWidth(0).Shrink(1)
				if link.Hovered() || link.FocusVisible() {
					text.Underline().UnderlineOffset(2)
				}
			})
			if match.Session != nil {
				a.configureAgentSessionReferenceLink(link, match.Session, label)
				return
			}
			if match.Citation.IsFile() {
				if m, isMedia := AgentCitationToMedia(match.Citation); isMedia {
					tip := fileCitationTooltip(match.Citation)
					if agentMediaHasRichPreview(m) {
						tip = tx.AgentPreviewFileTooltip(AgentMediaDisplayName(tx, m))
					}
					link.Tooltip(tip).OnClick(func() {
						a.Host.PreviewComposerMedia(blk.ID, args.ProjectRoot, -1, m, label, nil)
					})
					if composerImageCitationEditable(m) {
						editLabel := tx.AgentImageEdit()
						edit := ui.ButtonBase(c.Key("composer-citation-image-edit-" + key)).
							Width(editBtnW).FillHeight().Shrink(0).Center().Radius(3).
							Cursor(ui.CursorPointer).Label(editLabel).Tooltip(editLabel)
						if edit.Hovered() || edit.FocusVisible() {
							edit.Background(p.Accent.Alpha(0.12))
						}
						edit.Children(func() {
							kit.WSEditIcon.View(c, iconSize-1, ink)
						})
						edit.OnClick(func() {
							a.Host.TouchHapticSelection(c)
							if mediaCtrl := a.Host.Media(); mediaCtrl != nil {
								mediaCtrl.OpenEditorForComposer(blk.ID, -1, m, label)
							}
						})
					} else if voiceCtrl := a.Host.Voice(); voiceCtrl != nil && composerAudioCitationPlayable(m) {
						src := AgentMediaItemSource(m)
						sid := a.Host.BlockWorkspaceServerIDByID(blk.ID)
						resolvedSrc := voiceCtrl.ResolvedAudioSource(sid, src)
						loadingRemote := voiceCtrl.RemoteAudioLoading(sid, src)
						active, playing, _, _, _ := voiceCtrl.AudioPlaybackState(resolvedSrc)
						playIcon, playLbl := kit.PlayIcon, tx.AgentAudioPlay()
						if loadingRemote {
							playIcon, playLbl = kit.StatusWorkingIcon, tx.FilePreviewLoading()
						} else if active && playing {
							playIcon, playLbl = kit.PauseIcon, tx.AgentAudioStop()
						}
						playBtn := ui.ButtonBase(c.Key("composer-citation-audio-play-" + key)).
							Width(editBtnW).FillHeight().Shrink(0).Center().Radius(3).
							Cursor(ui.CursorPointer).Label(playLbl).Tooltip(playLbl)
						if playBtn.Hovered() || playBtn.FocusVisible() || (active && playing) {
							playBtn.Background(p.Accent.Alpha(0.12))
						}
						playBtn.Children(func() {
							playIcon.View(c, iconSize-1, ink)
						})
						playBtn.OnClick(func() {
							a.Host.TouchHapticSelection(c)
							voiceCtrl.ToggleAudioPlaybackForServer(sid, src)
						})
					}
				} else {
					link.Tooltip(fileCitationTooltip(match.Citation)).OnClick(func() { a.openFileCitation(blk.ID, match.Citation) })
				}
			} else {
				link.Tooltip(label).OnClick(func() { a.agentRevealCitation(c, blk, pv, match.Citation, nil) })
			}

			editLabel := tx.AgentCitationAddComment()
			if citation.Comment(match.Citation) != "" {
				editLabel = tx.AgentCitationEditComment()
			}
			edit := ui.ButtonBase(c.Key("composer-citation-comment-" + key)).
				Width(editBtnW).FillHeight().Shrink(0).Center().Radius(3).
				Cursor(ui.CursorPointer).Label(editLabel).Tooltip(editLabel)
			if edit.Hovered() || edit.FocusVisible() {
				edit.Background(p.Accent.Alpha(0.12))
			}
			edit.Children(func() {
				if match.Citation.IsFile() {
					kit.CitationCommentIcon.View(c, iconSize-1, ink)
				} else {
					ui.Image(c, kit.CitationEditSVG).Size(iconSize-1, iconSize-1).TextColor(ink)
				}
			})
			anchor := rect
			anchor.X, anchor.Y = in.LocalToWindow(rect.X, rect.Y)
			edit.OnClick(func() {
				pv.openAgentCitationComment(match.Citation, chip.Start, anchor)
				c.Invalidate()
			})
		})
	}
}
