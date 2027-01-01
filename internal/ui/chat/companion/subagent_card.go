package companion

import (
	"strings"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/citation"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// subagentCardArgs is what the hover card of a helper's row shows, and where it
// is drawn.
type subagentCardArgs struct {
	t       *ui.Theme
	p       kit.Palette
	tones   kit.AgentTones
	tx      locales.Messages
	rowKey  string
	blockID string
	now     func() subagentCardText
	// elapsed is how long the helper has worked.
	elapsed func() string
}

type subagentCardText struct {
	seed                                             string // of its character, empty for a workflow of an engine
	title, model, effort, branch, worktree, envLabel string
	status, statusLabel                              string
	prompt, result                                   string
}

const (
	subagentCardDelay       = 600 * time.Millisecond
	subagentCardCloseGrace  = 180 * time.Millisecond
	subagentCardCompactW    = float32(320)
	subagentCardExpandedW   = float32(480)
	subagentCardCompactH    = float32(360)
	subagentCardPromptLines = 5
	subagentCardResultLines = 4
)

// subagentCardState is the hover card of one row: whether it shows, and whether
// it shows the whole text, which has it stay while that is read.
type subagentCardState struct {
	open, whole ui.Signal[bool]
	scroll      ui.ScrollState
}

// renderSubagentCard shows a compact preview card beside a helper's row.
// The preview stays small; "show full text" has the same card grow in place into
// a reader that scrolls, instead of leading away.
func (ctrl *Controller) renderSubagentCard(row ui.Element, args subagentCardArgs) {
	type cardKey struct{ block, row string }
	st := live.Keep[subagentCardState](cardKey{args.blockID, args.rowKey})
	card := &subagentCard{ctrl: ctrl, args: args, st: st}
	card.text = live.Of(func() subagentCardText {
		now := args.now()
		now.prompt, now.result = strings.TrimSpace(now.prompt), strings.TrimSpace(now.result)
		if now.prompt == now.result {
			now.prompt = ""
		}
		return now
	})
	card.grows = live.Of(func() bool {
		now := card.text()
		return ctrl.subagentCardPreviewTruncated(now.prompt, subagentCardPromptLines) ||
			ctrl.subagentCardPreviewTruncated(now.result, subagentCardResultLines)
	})
	card.whole = live.Of(func() bool { return st.whole.Get() && card.grows() })
	card.surf = ctrl.host.AgentSurfaces(args.t, args.p)
	card.surf.PopoverBg.A = 255

	was := st.open.Peek()
	ui.Watch(st.open.Get, func(open, _ bool) {
		if open && !was {
			st.whole.Set(false)
			st.scroll.ScrollTo(0, 0)
		}
		was = open
	})
	ui.PreviewCardBase(row, card.draw, ui.PreviewCardOptions{
		Placement: ui.Placement{Side: ui.SideRight, Align: style.Start, Offset: 8, EdgeMargin: 8},
		Delay:     subagentCardDelay, CloseDelay: subagentCardCloseGrace,
		Open: &st.open, Stay: card.whole,
	})
}

type subagentCard struct {
	ctrl *Controller
	args subagentCardArgs
	st   *subagentCardState
	surf kit.AgentSurfaceSpec

	text func() subagentCardText
	// grows tells whether there is more to read than the small card shows, and
	// whole whether it shows all of it.
	grows, whole func() bool
}

func (o *subagentCard) draw(panel ui.Element) {
	winH := ui.Current().Size()
	most := func() float32 { return max(260, min(620, winH.Get().Height-24)) }
	panel.AccessHidden(false).Role(ui.RolePopup).Label(live.Of(func() string { return cleanAgentLabel(o.text().title) }))
	panel.Style(style.MinWidth(260), style.Padding(10, 12), style.Gap(6), style.Radius(10), style.Origin(0, 0.2),
		style.Background(o.surf.PopoverBg), style.BorderWidth(1), style.BorderColor(o.surf.PopoverBorder),
		style.Shadow(style.BoxShadow{Y: 12, Blur: 32, Color: style.RGBA(0, 0, 0, 0.22)}),
		live.Style(func() style.Attr {
			if o.whole() {
				return style.Of(style.MaxWidth(subagentCardExpandedW), style.MaxHeight(most()))
			}
			return style.Of(style.MaxWidth(subagentCardCompactW), style.MaxHeight(subagentCardCompactH))
		}))
	if !kit.MotionContextDisabled() {
		panel.Style(ui.Animate(&ui.Transition{
			Position: true, Size: true, Opacity: true, Pose: true, Flip: true,
			Animation:    ui.Animation{Spring: ui.SpringOptions{Duration: 170 * time.Millisecond, Bounce: 0.04, Precision: 0.25}},
			ExitDuration: 90 * time.Millisecond,
			ExitEase:     kit.MotionEaseOut,
		}),
			style.Enter(style.X(-5), style.Scale(0.97), style.Opacity(0)),
			style.Exit(style.X(-3), style.Scale(0.98), style.Opacity(0)))
	}
	o.head()
	live.Show(o.whole, func() {
		ui.ScrollView().Key("subagent-card-scroll").TrackScroll(&o.st.scroll).ScrollbarAxes(false, true).
			Style(style.Width(style.Fill), live.Style(func() style.Attr { return style.MaxHeight(max(120, min(440, most()-180))) })).
			Children(o.body)
	}, o.body)
	live.Show(o.grows, o.foot)
}

// head says who the helper is, how it goes and where it works.
func (o *subagentCard) head() {
	p, tones, tx := o.args.p, o.args.tones, o.args.tx
	ui.Row().Style(style.Width(style.Fill), style.Gap(6), style.Align(style.Center)).Children(func() {
		renderHelperMark(p, tones, func() string { return o.text().seed }, func() string { return o.text().status }, 18)
		o.ctrl.agentLine(o.args.blockID, live.Of(func() string { return o.text().title }), live.Just(p.Text))
		live.Show(func() bool { return o.args.elapsed() != "" }, func() {
			ui.Text(o.args.elapsed).Style(style.FontSize(kit.FontCaption), style.TextColor(tones.Tertiary), style.FontFeatures("tnum"), style.SingleLine(true), style.NoShrink(true))
		})
	})
	line := func(tone style.Color, parts func(now subagentCardText) []string) {
		words := live.Of(func() string { return strings.Join(parts(o.text()), " · ") })
		live.Show(func() bool { return words() != "" }, func() {
			ui.Text(words).Style(style.FontSize(kit.FontCaption), style.TextColor(tone), style.SingleLine(true), style.Ellipsis("…"), style.MinWidth(0))
		})
	}
	line(tones.Secondary, func(now subagentCardText) []string {
		parts := []string{now.statusLabel}
		if model := strings.TrimSpace(now.model); model != "" {
			parts = append(parts, model)
			if now.effort != "" {
				parts = append(parts, now.effort)
			}
		}
		if now.envLabel != "" {
			parts = append(parts, now.envLabel)
		}
		return parts
	})
	line(tones.Tertiary, func(now subagentCardText) (parts []string) {
		if now.branch != "" {
			parts = append(parts, tx.AgentSubagentBranchLabel()+": "+now.branch)
		}
		if now.worktree != "" {
			parts = append(parts, tx.AgentSubagentWorktreeLabel()+": "+SubagentMiddleTruncate(now.worktree, 40))
		}
		return parts
	})
}

// body is what the helper was asked, and under it what it answered.
func (o *subagentCard) body() {
	p, tones := o.args.p, o.args.tones
	ui.Column().Style(style.Width(style.Fill), style.MinWidth(0), style.Gap(8)).Children(func() {
		prompt := live.Of(func() string { return o.text().prompt })
		result := live.Of(func() string { return o.text().result })
		o.preview(prompt, tones.Tertiary, subagentCardPromptLines, p.Accent.Alpha(0.35))
		live.Show(func() bool { return prompt() != "" && result() != "" }, func() {
			ui.Box().Style(style.Width(style.Fill), style.Height(1), style.Background(p.Border.Alpha(0.7)))
		})
		o.preview(result, tones.Secondary, subagentCardResultLines, style.Color{})
	})
}

// foot is the button that shows the whole text, and the small card again.
func (o *subagentCard) foot() {
	p, tx := o.args.p, o.args.tx
	label := live.Of(func() string {
		if o.whole() {
			return tx.AgentSubagentCardCollapse()
		}
		return tx.AgentSubagentCardExpand()
	})
	ui.Row().Style(style.Width(style.Fill)).Children(func() {
		ui.ButtonBase().Key("subagent-card-toggle").Label(label).
			Style(style.Padding(2, 7), style.Radius(6), style.Background(p.Accent.Alpha(0.08)), style.NoShrink(true)).
			OnClick(func() {
				o.st.whole.Set(!o.whole())
				o.st.scroll.ScrollTo(0, 0)
			}).
			Children(func() {
				ui.Text(label).Style(style.FontSize(kit.FontCaption), style.FontWeight(kit.WeightMedium), style.TextColor(p.Accent), style.SingleLine(true))
			})
	})
}

// preview draws the beginning of a Markdown text, or all of it in the whole
// card. One with more to it fades out at its last line instead of stopping there
// with no sign that more follows. A bar in accent, where that is one, marks it
// as what somebody said.
func (o *subagentCard) preview(source func() string, tone style.Color, lines int, accent style.Color) {
	host := o.ctrl.host
	live.Show(func() bool { return source() != "" }, func() {
		ui.Box().Style(style.Width(style.Fill), style.MinWidth(0)).Children(func() {
			box := ui.Box().Style(style.Width(style.Fill), style.MinWidth(0))
			indent := float32(0)
			if accent.A != 0 {
				box.Style(style.Padding(0, 0, 0, 8), style.BorderColor(accent), style.BorderWidth(0, 0, 0, 2))
				indent = 10
			}
			box.Children(func() {
				live.View(func() {
					host.RenderAgentMarkdown(AgentMarkdownOpts{
						BlockID: o.args.blockID, Source: live.Of(func() string { return citation.PromptDisplayText(source()) }),
						Tone: tone, ToneOverride: true, Preview: true,
						MaxLines: live.Of(func() int {
							if o.whole() {
								return 0
							}
							return lines
						}),
					})
				})
			})
			live.Show(func() bool { return !o.whole() && o.ctrl.subagentCardPreviewTruncated(source(), lines) }, func() {
				bg := o.surf.PopoverBg
				ui.Box().Style(style.Position(style.Absolute), style.Left(indent), style.Right(0), style.Bottom(0),
					live.Style(func() style.Attr { return style.Height(host.ScaledDocFont(kit.FontCaption) * 1.5) }),
					ui.GradientFill(ui.LinearGradient{Angle: 90, Stops: []ui.GradientStop{{Color: bg.Alpha(0), At: 0}, {Color: bg, At: 0.85}}})).
					IgnoreInput(true).AccessHidden(true)
			})
		})
	})
}

func (ctrl *Controller) subagentCardPreviewTruncated(source string, maxLines int) bool {
	clean := agentproto.CleanSubagentResultPreview(source, 0)
	if clean == "" {
		return false
	}
	if strings.Count(source, "\n\n") >= maxLines {
		return true
	}
	fontSize := ctrl.host.ScaledDocFont(kit.FontCaption)
	lineH := fontSize * 1.5
	width := subagentCardCompactW - 24 - 10
	h := ui.ShapeText(clean, style.FontSize(fontSize), width).Height
	return h > float32(maxLines)*lineH-lineH*0.5
}
