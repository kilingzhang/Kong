package outbox

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/translate"
	"kong/internal/ui/kit"
)

// RenderItems renders queued/failed offline outbox entries at the tail of the session timeline.
func (ctrl *Controller) RenderItems(c *ui.Context, t *ui.Theme, opts RenderOpts) {
	if ctrl == nil || ctrl.host == nil {
		return
	}
	entries := ctrl.EntriesForSession(opts.SessionID)
	if len(entries) == 0 {
		return
	}
	disableMotion := ctrl.host.MotionDisabled(c)
	for _, entry := range entries {
		item := entry
		message := func() {
			ui.Column(c.Key("outbox-item-" + item.ID)).FillWidth().AlignItems(ui.End).Gap(5).Children(func() {
				ctrl.renderBubble(c, t, opts, item)
				ctrl.renderMeta(c, t, opts, item, disableMotion)
			})
		}
		if opts.RenderSpeaker == nil {
			message()
			continue
		}
		ui.Box(c.Key("outbox-speaker-" + item.ID)).FillWidth().Children(func() { opts.RenderSpeaker(c, message) })
	}
}

func (ctrl *Controller) renderBubble(c *ui.Context, t *ui.Theme, opts RenderOpts, item Entry) {
	p := opts.Palette
	bubbleBg := p.AccentContainer.Alpha(0.72)
	if t.Dark {
		bubbleBg = p.SurfaceRaised.Mix(p.Accent, 0.14)
	}
	bubble := ui.Column(c.Key("outbox-bubble-"+item.ID)).MaxWidthPercent(86).Padding(10, 13).Radius(16).Gap(6).
		Background(bubbleBg).Border(0.75, p.Border.Alpha(0.6)).Opacity(0.88)
	if opts.RenderBody != nil && opts.RenderBody(c, bubble, item) {
		return
	}
	bubble.Children(func() {
		if len(item.Media) > 0 || len(item.Attachments) > 0 {
			ctrl.renderAttachmentChips(c, t, opts, item)
		}
		body := strings.TrimSpace(item.Prompt)
		if body == "" && len(item.Media) == 0 && len(item.Attachments) == 0 {
			body = ctrl.host.OptimisticMediaLabel("", item.Media, item.Attachments)
		}
		if body != "" {
			if opts.RenderMarkdown != nil {
				opts.RenderMarkdown(c, body, p.Text)
			} else {
				ui.Text(c, body).FontSize(ctrl.host.ContentFontSize()).LineHeight(ctrl.host.ProseLineHeight()).
					TextColor(p.Text).MinWidth(0)
			}
		}
	})
}

func (ctrl *Controller) renderAttachmentChips(c *ui.Context, t *ui.Theme, opts RenderOpts, item Entry) {
	p := opts.Palette
	chipBg := p.SurfaceSubtle.Alpha(0.85)
	if t.Dark {
		chipBg = p.SurfaceRaised.Alpha(0.72)
	}
	ui.Row(c.Key("outbox-atts-" + item.ID)).Wrap().Gap(4).AlignItems(ui.Center).Children(func() {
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
			icon := kit.FileImageIcon
			switch {
			case m.Kind == agentproto.MediaKindLocalAudio || m.Kind == agentproto.MediaKindAudio ||
				strings.HasPrefix(strings.ToLower(m.MimeType), "audio/") || ctrl.host.IsAudioPath(m.Path):
				icon = kit.AudioWaveIcon
			case m.Kind == agentproto.MediaKindLocalVideo || m.Kind == agentproto.MediaKindVideo ||
				strings.HasPrefix(strings.ToLower(m.MimeType), "video/") || agentproto.IsVideoAttachmentExt(m.Path):
				icon = kit.FileVideoIcon
			case m.Kind == agentproto.MediaKindFile:
				icon = ctrl.host.FileIcon(m.Path)
			}
			ui.Row(c.Key(fmt.Sprintf("outbox-media-%s-%d", item.ID, idx))).
				Padding(2, 7).Radius(999).Gap(4).AlignItems(ui.Center).
				Background(chipBg).Border(0.5, p.Border.Alpha(0.55)).Children(func() {
				icon.StandardView(c, opts.SecondaryColor).Shrink(0)
				ui.Text(c, label).FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).TextColor(p.Text).MaxWidth(150).SingleLine().Ellipsis("…")
			})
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
			ui.Row(c.Key(fmt.Sprintf("outbox-att-%s-%d", item.ID, idx))).
				Padding(2, 7).Radius(999).Gap(4).AlignItems(ui.Center).
				Background(chipBg).Border(0.5, p.Border.Alpha(0.55)).Children(func() {
				ctrl.host.FileIcon(att).StandardView(c, opts.SecondaryColor).Shrink(0)
				ui.Text(c, label).FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).TextColor(p.Text).MaxWidth(150).SingleLine().Ellipsis("…")
			})
		}
	})
}

func (ctrl *Controller) renderMeta(c *ui.Context, t *ui.Theme, opts RenderOpts, item Entry, disableMotion bool) {
	p := opts.Palette
	tx := opts.Tx
	ui.Row(c.Key("outbox-meta-" + item.ID)).AlignItems(ui.Center).Gap(8).Children(func() {
		switch item.State {
		case StateSending:
			kit.RenderPixelOrbitSpinner(c, 10, t.Dark, p, disableMotion)
			ui.Text(c, tx.MobileOutboxSending()).FontSize(kit.FontLabel).TextColor(opts.SecondaryColor).SingleLine()
		case StateFailed:
			ctrl.renderFailedMeta(c, opts, item, disableMotion)
		default:
			ui.Box(c).Size(6, 6).Radius(3).Background(p.Warning).Shrink(0)
			ui.Text(c, tx.MobileOutboxWaiting()).FontSize(kit.FontLabel).TextColor(opts.SecondaryColor).SingleLine()
		}

		if item.State != StateSending {
			editBtn := ui.ButtonBase(c.Key("outbox-edit-"+item.ID)).MinHeight(ctrl.host.TouchControlSize(c, 24)).
				Padding(0, 8).Radius(6).Center().Label(tx.MobileOutboxEdit())
			kit.ApplyTouchPressScale(c, editBtn, 0.94, disableMotion)
			editBtn.Children(func() {
				ui.Text(c, tx.MobileOutboxEdit()).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(opts.SecondaryColor).SingleLine()
			})
			editBtn.OnClick(func() {
				ctrl.host.TouchHapticSelection(c)
				ctrl.EditEntry(item.ID, opts.BlockID)
			})

			cancelBtn := ui.ButtonBase(c.Key("outbox-cancel-"+item.ID)).MinHeight(ctrl.host.TouchControlSize(c, 24)).
				Padding(0, 8).Radius(6).Center().Label(tx.MobileOutboxCancel())
			kit.ApplyTouchPressScale(c, cancelBtn, 0.94, disableMotion)
			cancelBtn.Children(func() {
				ui.Text(c, tx.MobileOutboxCancel()).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(p.Danger).SingleLine()
			})
			cancelBtn.OnClick(func() {
				ctrl.host.TouchHapticLight(c)
				ctrl.RemoveEntry(item.ID)
			})
		}
	})
}

func (ctrl *Controller) renderFailedMeta(c *ui.Context, opts RenderOpts, item Entry, disableMotion bool) {
	p := opts.Palette
	tx := opts.Tx
	ui.Box(c).Size(6, 6).Radius(3).Background(p.Danger).Shrink(0)
	errLbl := tx.MobileOutboxFailed()
	if item.LastError != "" {
		errLbl = item.LastError
	}
	ui.Text(c, errLbl).FontSize(kit.FontLabel).TextColor(p.Danger).MaxWidth(180).SingleLine().Ellipsis("…").Selectable()
	retryBtn := ui.ButtonBase(c.Key("outbox-retry-"+item.ID)).MinHeight(ctrl.host.TouchControlSize(c, 24)).
		Padding(0, 8).Radius(6).Center().Label(tx.RemoteRetry())
	kit.ApplyTouchPressScale(c, retryBtn, 0.94, disableMotion)
	retryBtn.Children(func() {
		ui.Text(c, tx.RemoteRetry()).FontSize(kit.FontLabel).FontWeight(kit.WeightStrong).TextColor(p.Accent).SingleLine()
	})
	retryBtn.OnClick(func() {
		ctrl.host.TouchHapticLight(c)
		ctrl.RetryEntry(item.ID)
	})
	if !item.SkipTranslation && ctrl.host.TranslationEnabledFor(item.SessionID, item.Engine) && translate.ShouldTranslateInput(item.Prompt) {
		skipBtn := ui.ButtonBase(c.Key("outbox-skip-tr-"+item.ID)).MinHeight(ctrl.host.TouchControlSize(c, 24)).
			Padding(0, 8).Radius(6).Center().Label(tx.ChatTransSkipAndSend())
		kit.ApplyTouchPressScale(c, skipBtn, 0.94, disableMotion)
		skipBtn.Children(func() {
			ui.Text(c, tx.ChatTransSkipAndSend()).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(opts.SecondaryColor).SingleLine()
		})
		skipBtn.OnClick(func() {
			ctrl.host.TouchHapticLight(c)
			ctrl.markSkipTranslation(item.ID)
			ctrl.RetryEntry(item.ID)
		})
	}
}
