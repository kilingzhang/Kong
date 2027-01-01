package toolcards

import (
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// picture is the card of a picture the agent looked at.
func (c card) picture(item Item) CardPrep {
	view := c.Image
	if view.Target.Path == "" {
		return CardPrep{}
	}
	path := item.Query
	if item.Kind != "image_view" {
		path = view.Target.Path
	}
	rel := kit.FirstNonEmptyString(kit.RelPath(c.ProjectRoot, path), path)
	type picture struct {
		src  ui.ImageSource
		w, h int
		size int64
	}
	return CardPrep{
		Actions: []CardAction{c.opens(rel, view.Target)},
		RenderBody: func(bool) {
			live.From(func() picture {
				at := view.LastGood
				return picture{at.Src, at.W, at.H, at.Size}
			}, func(pic picture) {
				if pic.src == nil {
					ui.Box().Style(s.Padding(6, 8), s.Width(s.Fill), s.MinWidth(0)).Children(func() {
						c.chip(chip{fileRef: fileRef{view.Target, live.Just(true)}, name: rel, icon: kit.AgentVisionIcon, high: 22, side: 6, gap: 5, arrow: true})
					})
					return
				}
				w, h := ui.ImageSize(pic.src)
				scale := min(1, 288/max(1, w), 160/max(1, h))
				label, marked := c.Tx.AgentPreviewFileTooltip(rel), s.Of(s.BorderWidth(1), s.BorderColor(c.P.Accent))
				ui.Column().Style(s.Padding(8), s.Gap(5), s.Width(s.Fill), s.MinWidth(0), s.Align(s.Start)).Children(func() {
					ui.ButtonBase().Key("picture").Label(label).Tooltip(label).OnClick(func() { c.ctrl.host.OpenImagePreviewFromThumb(rel, &view.LastGood) }).
						Style(s.Width(max(24, w*scale)), s.Height(max(24, h*scale)), s.MaxWidth(s.Percent(100)), s.MinWidth(0), s.Radius(6), s.Overflow(s.Clip),
							s.BorderWidth(.5), s.BorderColor(c.ct.Sep), kit.Hovered(marked), s.FocusVisible(marked)).
						Children(func() { fitted(pic.src, ui.Contain) })
					if pic.w > 0 && pic.h > 0 {
						text := strconv.Itoa(pic.w) + "×" + strconv.Itoa(pic.h)
						if pic.size > 0 {
							text += " · " + kit.FormatByteSize(pic.size)
						}
						ui.Text(text).Style(c.tiny, s.TextColor(c.Tones.Tertiary), s.FontFeatures("tnum"), s.SingleLine(true))
					}
				})
			})
		},
	}
}

// plan is the card of a plan: a list to check off, or a text that is proposed.
func (c card) plan(item Item) CardPrep {
	body := strings.TrimSpace(item.Text)
	if body == "" {
		return CardPrep{}
	}
	prep := CardPrep{Actions: copies(nil, c.Tx.AgentCopyOutput(), body)}
	notes, steps := parsePlanBody(body)
	md := c.markdown()
	if item.Source == "proposed" || len(steps) == 0 {
		if item.Source == "proposed" && ProposedPlanTitle(body) != "" {
			body = kit.FirstNonEmptyString(StripDisplayedPlanMarkdown(body), body)
		}
		text := kit.SplitLines(body)
		if prep.HasMore = len(text) > 10; prep.HasMore {
			prep.HiddenLines = len(text) - 7
		}
		prep.RenderBody = func(full bool) {
			shown := body
			if prep.HasMore && !full {
				shown = strings.Join(text[:7], "\n") + "\n\n…"
			}
			part(full, 0, s.Of(), func() { RenderAgentMarkdownElement(AgentMarkdownElementOpts{Source: live.Just(shown), Opts: md}) })
		}
		return prep
	}
	win := ComputeLineWindow(len(steps), 6, 0, 1)
	prep.HasMore, prep.HiddenLines = win.HiddenCount > 0, win.HiddenCount
	prep.RenderBody = func(full bool) {
		w := window(win, len(steps), full)
		part(full, 4, s.Of(), func() {
			if notes != "" {
				RenderAgentMarkdownElement(AgentMarkdownElementOpts{Source: live.Just(notes), Opts: md})
			}
			for _, step := range steps[:w.HeadEnd] {
				c.planStep(step, md)
			}
			if w.HiddenCount > 0 {
				more(c.Tones, s.Of())
			}
		})
	}
	return prep
}

func (c card) planStep(step planStep, md *markdown.Options) {
	p, tone := c.P, c.P.Text
	if step.state == "done" {
		tone = c.Tones.Secondary
	}
	round := func(size float32, look ...s.Attr) ui.Element {
		return ui.Box().Style(s.Width(size), s.Height(size), s.Radius(size/2), s.Of(look...))
	}
	ui.Row().Style(s.Gap(7), s.Align(s.Start), s.Width(s.Fill), s.MinWidth(0)).Children(func() {
		ui.Box().Style(s.Width(15), s.Height(17), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
			switch step.state {
			case "done":
				kit.AgentSettleCheckIcon.StandardView(p.Success.Mix(c.Tones.Secondary, .15))
			case "doing":
				round(10, s.BorderWidth(1.3), s.BorderColor(p.Accent), s.Align(s.Center), s.Justify(s.Center)).Children(func() { round(4, s.Background(p.Accent)) })
			default:
				round(10, s.BorderWidth(1.1), s.BorderColor(c.Tones.Tertiary.Alpha(.85)))
			}
		})
		RenderAgentMarkdownElement(AgentMarkdownElementOpts{Source: live.Just(step.label), Opts: md, Tone: tone, ToneOverride: true, MaxLines: 1})
	})
}

// collab is the card of other agents that were given work: who they are, what they
// were asked, and what they answered.
func (c card) collab(item Item) CardPrep {
	asked, answered, agents := kit.SplitLines(item.Text), kit.SplitLines(item.Output), item.Subagents
	askedWin, answeredWin, agentsWin := ComputeLineWindow(len(asked), 4, 0, 1), ComputeLineWindow(len(answered), 4, 0, 1), ComputeLineWindow(len(agents), 5, 0, 1)
	hidden := askedWin.HiddenCount + answeredWin.HiddenCount + agentsWin.HiddenCount
	prep := CardPrep{HasMore: hidden > 0, HiddenLines: hidden,
		Actions: copies(nil, c.Tx.AgentCopyOutput(), kit.FirstNonEmptyString(strings.TrimRight(item.Output, "\r\n"), strings.TrimRight(item.Text, "\r\n")))}
	if len(asked) == 0 && len(answered) == 0 && len(agents) == 0 {
		return prep
	}
	md := c.markdown()
	prep.RenderBody = func(full bool) {
		text := func(title string, lines []string, w LineWindow, tone s.Color) {
			part(full, 3, s.Of(), func() {
				c.title(title)
				RenderAgentMarkdownElement(AgentMarkdownElementOpts{Source: live.Just(MarkdownPreviewSlice(lines, w.HeadEnd)), Opts: md, Tone: tone, ToneOverride: true})
				if w.HiddenCount > 0 {
					more(c.Tones, s.Of())
				}
			})
		}
		ui.Column().Style(s.Width(s.Fill), s.MinWidth(0)).Children(func() {
			if len(agents) > 0 {
				w := window(agentsWin, len(agents), full)
				part(full, 4, s.Of(), func() {
					c.title(c.Tx.AgentToolSectionSubagents())
					for _, agent := range agents[:w.HeadEnd] {
						c.subagent(agent, len(answered) == 0, full, md)
					}
					if w.HiddenCount > 0 {
						more(c.Tones, s.Of())
					}
				})
				if len(asked) > 0 || len(answered) > 0 {
					c.rule()
				}
			}
			if len(asked) > 0 {
				text(c.Tx.AgentToolSectionPrompt(), asked, window(askedWin, len(asked), full), c.Tones.Secondary)
			}
			if len(asked) > 0 && len(answered) > 0 {
				c.rule()
			}
			if len(answered) > 0 {
				text(c.Tx.AgentToolSectionResult(), answered, window(answeredWin, len(answered), full), c.P.Text)
			}
		})
	}
	return prep
}

// subagent is one of the agents, with what it said last if says is true.
func (c card) subagent(agent agentproto.SubagentStateMeta, says, full bool, md *markdown.Options) {
	p, tones := c.P, c.Tones
	status := kit.FirstNonEmptyString(strings.TrimSpace(agent.Status), "running")
	ground, edge, letter := c.ct.BadgeBg, c.ct.BadgeBorder, tones.Secondary
	switch status {
	case "completed":
		ground, edge, letter = p.SuccessContainer, p.Success.Alpha(.28), p.SuccessOnContainer
	case "errored", "failed", "notFound":
		ground, edge, letter = p.DangerContainer, p.Danger.Alpha(.28), p.DangerOnContainer
	case "running", "pendingInit":
		ground, edge, letter = p.AccentContainer, p.Accent.Alpha(.28), p.AccentOnContainer
	}
	ui.Column().Style(s.Gap(2), s.Width(s.Fill), s.MinWidth(0)).Children(func() {
		ui.Row().Style(s.Gap(6), s.Width(s.Fill), s.MinWidth(0)).Children(func() {
			ui.Text(kit.FirstNonEmptyString(agent.Role, agent.AgentPath, agent.ThreadID, "agent")).
				Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightMedium), s.TextColor(p.Text), s.SingleLine(true), s.MinWidth(0))
			if agent.Model != "" {
				model := agent.Model
				if agent.ReasoningEffort != "" {
					model += " · " + agent.ReasoningEffort
				}
				ui.Text(model).Style(s.Font(c.ctrl.host.MonoFontFamily()), s.FontSize(kit.FontMicro), s.TextColor(tones.Tertiary), s.SingleLine(true), s.NoShrink(true))
			}
			ui.Box().Style(s.Grow(1), s.MinWidth(2))
			kit.RenderToolCardBadge(ground, edge, letter, status, false)
		})
		if text := strings.TrimSpace(agent.Message); says && text != "" {
			most := 2
			if full {
				most = 0
			}
			RenderAgentMarkdownElement(AgentMarkdownElementOpts{Source: live.Just(text), Opts: md, Tone: tones.Secondary, ToneOverride: true, MaxLines: most})
		}
	})
}

// GenericCard is a card with nothing but what a step printed, which is read as
// Markdown if it looks like it.
func GenericCard(tones kit.AgentTones, md *markdown.Options, item Item) CardPrep {
	return textCard(tones, md, item, false)
}

// ProseCard is a card with what an agent wrote, which always is Markdown.
func ProseCard(tones kit.AgentTones, md *markdown.Options, item Item) CardPrep {
	return textCard(tones, md, item, true)
}

func textCard(tones kit.AgentTones, md *markdown.Options, item Item, prose bool) CardPrep {
	body := kit.FirstNonEmptyString(item.Output, item.Text)
	text := kit.SplitLines(body)
	if len(text) == 0 {
		return CardPrep{}
	}
	win := ComputeLineWindow(len(text), 6, 0, 1)
	prose = prose || LooksLikeMarkdown(body)
	return CardPrep{HasMore: win.HiddenCount > 0, HiddenLines: win.HiddenCount, RenderBody: func(full bool) {
		w := window(win, len(text), full)
		part(full, 2, s.Of(), func() {
			if prose {
				RenderAgentMarkdownElement(AgentMarkdownElementOpts{Source: live.Just(MarkdownPreviewSlice(text, w.HeadEnd)), Opts: md, Tone: tones.Secondary, ToneOverride: true})
			} else {
				PlainLines(text[:w.HeadEnd], tones.Secondary, s.FontSize(kit.FontLabel), full)
			}
			if w.HiddenCount > 0 {
				more(tones, s.Of())
			}
		})
	}}
}

// PlainLines draws text as it is, in the look of a card's body: a line each until
// the card is opened.
func PlainLines(text []string, tone s.Color, look s.Attr, full bool) {
	rows := LineWindow{HeadEnd: len(text), TailStart: len(text)}.rows(len(text))
	drawRows(rows, 16, 2, func(i int) {
		ui.Text(text[i]).Style(look, s.TextColor(tone), s.Width(s.Fill), s.MinWidth(0), s.SingleLine(!full))
	})
}
