package translation

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// ComposerErrorBarOpts configures RenderComposerErrorBar.
type ComposerErrorBarOpts struct {
	Palette    kit.Palette
	Secondary  s.Color
	CardBorder s.Color
	Tx         locales.Messages
	BlockID    string
	SessionID  func() string
	// Draft is what the message box holds.
	Draft func() string
	Pane  *PaneState
}

// RenderComposerErrorBar renders the fail-closed inline banner above the composer when send translation fails.
func (c *Controller) RenderComposerErrorBar(o ComposerErrorBarOpts) {
	if c == nil || c.host == nil || o.Pane == nil {
		return
	}
	live.Show(func() bool {
		sid := o.SessionID()
		return o.Pane.Err != "" && c.PrefsForSession(sid).Enabled && (sid == "" || !c.host.IsSubagentSession(sid))
	}, func() { c.composerErrorBar(o) })
}

func (c *Controller) composerErrorBar(o ComposerErrorBarOpts) {
	stacked := kit.NoticeCompactStack(0)
	banner := ui.Box().Style(s.Width(s.Fill))
	if stacked {
		banner.Style(s.Padding(6, 8, 7, 12), s.Gap(6))
	} else {
		banner.Style(s.Direction(s.Horizontal), s.Align(s.Center), s.MinHeight(kit.NoticeRowHeight()), s.Padding(6, 8, 6, 12), s.Gap(8))
	}
	look := kit.ApplyNoticeSurface(banner, kit.NoticeSurfaceOpts{Palette: o.Palette, CardBorder: o.CardBorder, BaseBg: o.Palette.SurfaceRaised, Tone: kit.NoticeToneDanger, Radius: 16})
	send := func(skip bool) {
		draft := o.Draft()
		if strings.TrimSpace(draft) == "" {
			draft = o.Pane.FailedDraft
		}
		if skip {
			o.Pane.Err, o.Pane.FailedDraft = "", ""
		}
		c.host.SubmitOrSteer(o.BlockID, draft, o.Pane.FailedSteer, skip)
	}
	action := func(key, label string, variant kit.NoticeActionVariant, skip bool) {
		kit.NoticeActionButton(kit.NoticeActionButtonOpts{Palette: o.Palette, CardBorder: o.CardBorder, Key: key, Label: label, Variant: variant, OnClick: func() { send(skip) }})
	}
	why := func() {
		kit.StatusErrorIcon.StandardView(o.Palette.Danger).Style(s.NoShrink(true))
		ui.Text(live.Of(func() string { return o.Tx.ChatTransInputFailedFmt(o.Pane.Err) })).Selectable().Style(s.FontSize(kit.FontLabel), s.TextColor(look.Text), s.Grow(1), s.MinWidth(0))
	}
	actions := func() {
		action("trans-input-retry", o.Tx.ChatTransRetry(), kit.NoticeActionDangerTint, false)
		action("trans-input-skip", o.Tx.ChatTransSkipAndSend(), kit.NoticeActionNeutral, true)
	}
	closing := func() {
		kit.NoticeCloseButton(o.Palette, o.Tx.AgentDismissNotice(), o.Secondary, func() { o.Pane.Err = "" })
	}
	banner.Children(func() {
		if !stacked {
			why()
			actions()
			closing()
			return
		}
		ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(7)).Children(func() {
			why()
			closing()
		})
		ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(6), s.Justify(s.End), s.Wrap(true)).Children(actions)
	})
}
