package outbox

import (
	"fmt"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/translate"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// RenderItem renders a message of a session that waits to be sent, or was not,
// at the end of its timeline. It is made anew as its entry changes.
func (ctrl *Controller) RenderItem(t *ui.Theme, opts RenderOpts, id string) {
	if ctrl == nil || ctrl.host == nil {
		return
	}
	live.From(func() Entry {
		entries := ctrl.EntriesForSession(opts.SessionID)
		if i := slices.IndexFunc(entries, func(one Entry) bool { return one.ID == id }); i >= 0 {
			return entries[i]
		}
		return Entry{}
	}, func(item Entry) {
		if item.ID == "" {
			return
		}
		message := func() {
			ui.Column().Key("outbox-item-"+item.ID).Style(s.Width(s.Fill), s.Align(s.End), s.Gap(5)).Children(func() {
				ctrl.renderBubble(t, opts, item)
				ctrl.renderMeta(t, opts, item)
			})
		}
		if opts.RenderSpeaker == nil {
			message()
			return
		}
		ui.Box().Key("outbox-speaker-" + item.ID).Style(s.Width(s.Fill)).Children(func() { opts.RenderSpeaker(message) })
	})
}

func (ctrl *Controller) renderBubble(t *ui.Theme, opts RenderOpts, item Entry) {
	p := opts.Palette
	bubbleBg := p.AccentContainer.Alpha(0.72)
	if t.Dark {
		bubbleBg = p.SurfaceRaised.Mix(p.Accent, 0.14)
	}
	bubble := ui.Column().Key("outbox-bubble-"+item.ID).Style(s.MaxWidth(s.Percent(86)), s.Padding(10, 13), s.Radius(16), s.Gap(6),
		s.Background(bubbleBg), s.BorderWidth(0.75), s.BorderColor(p.Border.Alpha(0.6)), s.Opacity(0.88))
	if opts.RenderBody != nil && opts.RenderBody(bubble, item) {
		return
	}
	bubble.Children(func() {
		if len(item.Media) > 0 || len(item.Attachments) > 0 {
			ctrl.renderAttachmentChips(t, opts, item)
		}
		body := strings.TrimSpace(item.Prompt)
		if body == "" && len(item.Media) == 0 && len(item.Attachments) == 0 {
			body = ctrl.host.OptimisticMediaLabel("", item.Media, item.Attachments)
		}
		switch {
		case body == "":
		case opts.RenderMarkdown != nil:
			opts.RenderMarkdown(body, p.Text)
		default:
			ui.Text(body).Style(s.FontSize(live.Of(ctrl.host.ContentFontSize)), s.LineHeight(live.Of(ctrl.host.ProseLineHeight)),
				s.TextColor(p.Text), s.MinWidth(0))
		}
	})
}

func (ctrl *Controller) renderAttachmentChips(t *ui.Theme, opts RenderOpts, item Entry) {
	p := opts.Palette
	chipBg := p.SurfaceSubtle.Alpha(0.85)
	if t.Dark {
		chipBg = p.SurfaceRaised.Alpha(0.72)
	}
	chip := func(key string, icon kit.IconRef, label string) {
		ui.Row().Key(key).Style(s.Padding(2, 7), s.Radius(999), s.Gap(4), s.Align(s.Center),
			s.Background(chipBg), s.BorderWidth(0.5), s.BorderColor(p.Border.Alpha(0.55))).Children(func() {
			icon.StandardView(opts.SecondaryColor).Style(s.NoShrink(true))
			ui.Text(label).Style(s.FontSize(kit.FontCaption), s.FontWeight(kit.WeightMedium), s.TextColor(p.Text),
				s.MaxWidth(150), s.SingleLine(true), s.Ellipsis("…"))
		})
	}
	ui.Row().Key("outbox-atts-"+item.ID).Style(s.Wrap(true), s.Gap(4), s.Align(s.Center)).Children(func() {
		seenPaths := make(map[string]struct{}, len(item.Media))
		for idx, m := range item.Media {
			if clean := strings.TrimSpace(m.Path); clean != "" {
				seenPaths[clean] = struct{}{}
			}
			label := strings.TrimSpace(m.Name)
			if label == "" {
				label = kit.RemotePathBase(m.Path)
			}
			if label == "" {
				label = "media"
			}
			chip(fmt.Sprintf("outbox-media-%s-%d", item.ID, idx), ctrl.mediaIcon(m), label)
		}
		for idx, att := range item.Attachments {
			clean := strings.TrimSpace(att)
			if clean == "" {
				continue
			}
			if _, covered := seenPaths[clean]; covered {
				continue
			}
			label := kit.RemotePathBase(clean)
			if label == "" || label == "." {
				label = clean
			}
			chip(fmt.Sprintf("outbox-att-%s-%d", item.ID, idx), ctrl.host.FileIcon(att), label)
		}
	})
}

func (ctrl *Controller) mediaIcon(m agentproto.MediaInput) kit.IconRef {
	mime := strings.ToLower(m.MimeType)
	switch {
	case m.Kind == agentproto.MediaKindLocalAudio || m.Kind == agentproto.MediaKindAudio ||
		strings.HasPrefix(mime, "audio/") || ctrl.host.IsAudioPath(m.Path):
		return kit.AudioWaveIcon
	case m.Kind == agentproto.MediaKindLocalVideo || m.Kind == agentproto.MediaKindVideo ||
		strings.HasPrefix(mime, "video/") || agentproto.IsVideoAttachmentExt(m.Path):
		return kit.FileVideoIcon
	case m.Kind == agentproto.MediaKindFile:
		return ctrl.host.FileIcon(m.Path)
	}
	return kit.FileImageIcon
}

func (ctrl *Controller) renderMeta(t *ui.Theme, opts RenderOpts, item Entry) {
	p := opts.Palette
	tx := opts.Tx
	says := func(text string) {
		ui.Text(text).Style(s.FontSize(kit.FontLabel), s.TextColor(opts.SecondaryColor), s.SingleLine(true))
	}
	ui.Row().Key("outbox-meta-"+item.ID).Style(s.Align(s.Center), s.Gap(8)).Children(func() {
		switch item.State {
		case StateSending:
			kit.RenderPixelOrbitSpinner(10, t.Dark, p, kit.MotionContextDisabled())
			says(tx.MobileOutboxSending())
			return
		case StateFailed:
			ctrl.renderFailedMeta(opts, item)
		default:
			kit.RenderStatusDot(6, p.Warning)
			says(tx.MobileOutboxWaiting())
		}
		ctrl.metaButton("outbox-edit-"+item.ID, tx.MobileOutboxEdit(), opts.SecondaryColor, kit.WeightMedium, func() {
			kit.PlayTouchHapticSelection()
			ctrl.EditEntry(item.ID, opts.BlockID)
		})
		ctrl.metaButton("outbox-cancel-"+item.ID, tx.MobileOutboxCancel(), p.Danger, kit.WeightMedium, func() {
			kit.PlayTouchHapticLight()
			ctrl.RemoveEntry(item.ID)
		})
	})
}

// metaButton is a button of words alone under a message.
func (ctrl *Controller) metaButton(key, label string, color s.Color, weight int, onClick func()) {
	btn := ui.ButtonBase().Key(key).Style(s.MinHeight(kit.WorkspaceControlSize(24)), s.Padding(0, 8), s.Radius(6),
		s.Align(s.Center), s.Justify(s.Center)).Label(label).OnClick(onClick)
	kit.ApplyTouchPressScale(btn, 0.94, kit.MotionContextDisabled())
	btn.Children(func() {
		ui.Text(label).Style(s.FontSize(kit.FontLabel), s.FontWeight(s.Weight(weight)), s.TextColor(color), s.SingleLine(true))
	})
}

func (ctrl *Controller) renderFailedMeta(opts RenderOpts, item Entry) {
	p := opts.Palette
	tx := opts.Tx
	kit.RenderStatusDot(6, p.Danger)
	errLbl := tx.MobileOutboxFailed()
	if item.LastError != "" {
		errLbl = item.LastError
	}
	ui.Text(errLbl).Style(s.FontSize(kit.FontLabel), s.TextColor(p.Danger), s.MaxWidth(180), s.SingleLine(true), s.Ellipsis("…")).Selectable()
	ctrl.metaButton("outbox-retry-"+item.ID, tx.RemoteRetry(), p.Accent, kit.WeightStrong, func() {
		kit.PlayTouchHapticLight()
		ctrl.RetryEntry(item.ID)
	})
	live.Show(func() bool {
		return !item.SkipTranslation && ctrl.host.TranslationEnabledFor(item.SessionID, item.Engine) && translate.ShouldTranslateInput(item.Prompt)
	}, func() {
		ctrl.metaButton("outbox-skip-tr-"+item.ID, tx.ChatTransSkipAndSend(), opts.SecondaryColor, kit.WeightMedium, func() {
			kit.PlayTouchHapticLight()
			ctrl.markSkipTranslation(item.ID)
			ctrl.RetryEntry(item.ID)
		})
	})
}
