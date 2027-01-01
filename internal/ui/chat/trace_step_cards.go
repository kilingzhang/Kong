package chat

import (
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	toolcards "kong/internal/ui/chat/toolcards"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

func agentTraceStepLabel(tx locales.Messages, projectRoot string, item *AgentRenderItem) (string, bool) {
	running := !item.Completed || item.Status == "running"
	switch item.Kind {
	case "review_entered":
		return tx.AgentStepReviewEntered(), true
	case "review_exited":
		return tx.AgentStepReviewExited(), true
	case "image_gen":
		if running {
			return tx.AgentStepImageGenRunning(), true
		}
		return tx.AgentStepImageGenDone(), true
	case "hook_prompt":
		return tx.AgentStepHookPrompt(), true
	case "hook":
		name := strings.TrimSpace(kit.FirstNonEmptyString(item.ToolName, item.Query))
		if running {
			if name != "" {
				return tx.AgentStepHookRunningFmt(name), true
			}
			return tx.AgentStepHookRunningDefault(), true
		}
		if name != "" {
			return tx.AgentStepHookDoneFmt(name), true
		}
		return tx.AgentStepHookDefault(), true
	case "sleep":
		durMs := item.DurationMs
		if durMs <= 0 && strings.TrimSpace(item.Query) != "" {
			if parsed, err := strconv.ParseInt(strings.TrimSpace(item.Query), 10, 64); err == nil {
				durMs = parsed
			}
		}
		return tx.AgentStepSleepFmt(formatDurationSeconds(durMs) + "s"), true
	case "tool_output":
		name := kit.FirstNonEmptyString(item.ToolName, "tool")
		return tx.AgentStepToolOutputFmt(name), true
	case "unknown_item":
		kind := kit.FirstNonEmptyString(item.ToolName, item.ID, "item")
		return tx.AgentStepUnknownFmt(kind), true
	default:
		return "", false
	}
}

func agentTraceStepHasDetail(item *AgentRenderItem) (bool, bool) {
	switch item.Kind {
	case "image_gen":
		has := strings.TrimSpace(item.Query) != "" || strings.TrimSpace(item.Text) != "" ||
			strings.TrimSpace(item.Output) != "" || len(item.Media) > 0
		return has, true
	case "review_entered", "review_exited", "hook_prompt", "hook":
		return strings.TrimSpace(item.Text) != "" || strings.TrimSpace(item.Output) != "", true
	case "tool_output", "unknown_item":
		return strings.TrimSpace(item.Output) != "", true
	case "sleep":
		return false, true
	default:
		return false, false
	}
}

func agentTraceStepPreviewTarget(projectRoot string, item *AgentRenderItem) (kit.FilePreviewTarget, bool, bool) {
	if item.Kind != "image_gen" {
		return kit.FilePreviewTarget{}, false, false
	}
	rawPath := strings.TrimSpace(item.Query)
	if rawPath == "" && len(item.Media) > 0 {
		rawPath = strings.TrimSpace(item.Media[0].Path)
	}
	if rawPath == "" {
		return kit.FilePreviewTarget{}, false, true
	}
	tgt, ok := kit.ParseFilePreviewTarget(rawPath, projectRoot)
	return tgt, ok, true
}

// PrepareAgentTraceStepCard is the card of a step that the tool cards have none
// for. It reports whether the step has one of its own here.
func (a *Controller) PrepareAgentTraceStepCard(args toolcards.TraceStepCardArgs) (toolcards.CardPrep, bool) {
	sc := stepCard{a.lookHere(), args}
	sc.P, sc.Tones, sc.Tx = args.P, args.Tones, args.Tx
	switch args.Item.Kind {
	case "image_gen":
		return sc.madePicture(), true
	case "review_entered", "review_exited", "hook_prompt":
		return toolcards.ProseCard(args.Tones, args.CardMdOpts, args.Item), true
	case "hook":
		return sc.hook(), true
	case "tool_output":
		return toolcards.GenericCard(args.Tones, args.CardMdOpts, args.Item), true
	case "unknown_item":
		return sc.raw(), true
	}
	return toolcards.CardPrep{}, false
}

// stepCard is such a card.
type stepCard struct {
	look
	args toolcards.TraceStepCardArgs
}

// stepCardLines is how many lines of output a card shows before it is opened.
const stepCardLines = 6

// prose is a text on the card, as its step has it.
func (sc stepCard) prose(text string, tone s.Color) {
	sc.RenderAgentMarkdown(AgentMarkdownRenderOpts{
		BlockID: sc.args.BlockID, ProjectRoot: sc.args.ProjectRoot,
		Source: live.Just(text), MarkdownOpts: sc.args.CardMdOpts, Tone: tone, ToneOverride: true,
	})
}

// output is what the card shows of lines: the first of them until it is opened.
func (sc stepCard) output(lines []string, tone s.Color, look s.Attr, full bool) {
	win := toolcards.ComputeLineWindow(len(lines), stepCardLines, 0, 1)
	if full {
		win = toolcards.ComputeLineWindow(len(lines), toolcards.FullMaxHeadLines, toolcards.FullMaxTailLines, 0)
	}
	toolcards.PlainLines(lines[:win.HeadEnd], tone, look, full)
	if win.HiddenCount > 0 {
		ui.Text("…").Style(s.FontSize(kit.FontCaption), s.TextColor(sc.Tones.Tertiary), s.SingleLine(true))
	}
}

// outputCard is a card with lines, and with body around them.
func outputCard(lines []string, gap float32, body func(full bool)) toolcards.CardPrep {
	hidden := toolcards.ComputeLineWindow(len(lines), stepCardLines, 0, 1).HiddenCount
	return toolcards.CardPrep{HasMore: hidden > 0, HiddenLines: hidden, RenderBody: func(full bool) {
		ui.Column().Style(s.Padding(7, kit.MapBoolFloat(full, 12, 10), 7, 9), s.Gap(gap), s.MinWidth(0)).Children(func() { body(full) })
	}}
}

// raw is what the engine sent for a step that Kong does not know.
func (sc stepCard) raw() toolcards.CardPrep {
	if strings.TrimSpace(sc.args.Item.Output) == "" {
		return toolcards.CardPrep{}
	}
	lines := kit.SplitLines(strings.TrimSpace(sc.args.Item.Output))
	return outputCard(lines, 2, func(full bool) {
		sc.output(lines, sc.Tones.Secondary, s.Of(s.Font(sc.Host.MonoFontFamily()), s.FontSize(sc.Host.ScaledCardMonoFont(kit.FontCaption))), full)
	})
}

// hook is what a hook said, and the way to the page where it can be trusted.
func (sc stepCard) hook() toolcards.CardPrep {
	item := sc.args.Item
	status, out := strings.TrimSpace(item.Text), strings.TrimSpace(item.Output)
	review := hookWantsTrust(item) && sc.agentBlockSupportsHooks(sc.args.BlockID)
	if status == "" && out == "" && !review {
		return toolcards.CardPrep{}
	}
	lines, tone := kit.SplitLines(out), sc.Tones.Secondary
	if item.Status == "failed" {
		tone = sc.P.Danger
	}
	return outputCard(lines, 5, func(full bool) {
		if status != "" && status != out {
			ui.Text(status).Style(s.FontSize(kit.FontLabel), s.TextColor(sc.Tones.Secondary), s.SingleLine(!full))
		}
		if len(lines) > 0 {
			sc.output(lines, tone, s.FontSize(kit.FontLabel), full)
		}
		if review {
			sc.reviewHooks()
		}
	})
}

// hookWantsTrust says that a hook did not run because the user has yet to say
// that it may.
func hookWantsTrust(item toolcards.Item) bool {
	if item.Kind != "hook" || item.Status != "failed" {
		return false
	}
	said := strings.ToLower(item.Output + "\n" + item.Text)
	return strings.Contains(said, "hook approval required") || strings.Contains(said, "untrusted") || strings.Contains(said, "modified")
}

// reviewHooks is the button that opens the hooks of the chat.
func (sc stepCard) reviewHooks() {
	accent, label := sc.P.Accent, sc.Tx.AgentHooksReviewAction()
	btn := ui.ButtonBase().Label(label).Style(
		s.AlignSelf(s.Start), s.Height(24), s.Padding(0, 9), s.MarginTop(2), s.Radius(7), s.Gap(5), s.NoShrink(true),
		s.BorderWidth(0.5), s.BorderColor(accent.Alpha(0.32)),
		s.Background(accent.Alpha(0.11)), kit.Hovered(s.Background(accent.Alpha(0.17))), s.Pressed(s.Background(accent.Alpha(0.22))),
	)
	kit.ApplyHoverColorTransition(btn)
	kit.ApplyTouchPressScale(btn, 0.96, kit.MotionContextDisabled())
	btn.Children(func() {
		kit.AgentShieldFullIcon.StandardView(accent).Style(s.NoShrink(true))
		ui.Text(label).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightMedium), s.TextColor(accent), s.SingleLine(true))
	}).OnClick(func() {
		kit.PlayTouchHapticSelection()
		sc.AgentOpenHooksPopoverForBlock(sc.args.BlockID)
	})
}

// madePicture is a picture the agent made, with what it was asked for.
func (sc stepCard) madePicture() toolcards.CardPrep {
	item, root := sc.args.Item, sc.args.ProjectRoot
	path := strings.TrimSpace(item.Query)
	if path == "" && len(item.Media) > 0 {
		path = strings.TrimSpace(item.Media[0].Path)
	}
	if path != "" && !kit.IsAnyOSAbsPath(path) && root != "" {
		path = kit.JoinRemoteOrLocalPath(root, path)
	}
	target, opens := kit.ParseFilePreviewTarget(path, root)
	prompt, out := strings.TrimSpace(item.Text), strings.TrimSpace(item.Output)
	if !opens && prompt == "" && out == "" {
		return toolcards.CardPrep{}
	}
	name := kit.FirstNonEmptyString(kit.RelPath(root, path), path)
	open := func() { sc.Host.OpenFilePreviewFromBlock(sc.args.BlockID, root, target) }
	var actions []toolcards.CardAction
	if opens {
		actions = []toolcards.CardAction{{Label: name, Tooltip: sc.Tx.FilePreviewOpenSplit(), Open: open}}
	}
	return toolcards.CardPrep{Actions: actions, RenderBody: func(full bool) {
		ui.Column().Style(s.Padding(8, kit.MapBoolFloat(full, 12, 10), 8, 9), s.Gap(6), s.MinWidth(0), s.Align(s.Start)).Children(func() {
			if opens {
				live.From(live.Memo(func() ui.ImageSource {
					thumb := sc.Host.ToolCards().LoadImageThumbForServer(sc.FileServerID(sc.args.BlockID, target.Path), target.Path)
					if thumb == nil || !thumb.OK {
						return nil
					}
					return thumb.Src
				}), func(src ui.ImageSource) { sc.picture(src, name, open) })
			}
			if prompt != "" {
				sc.prose(prompt, sc.Tones.Secondary)
			}
			if out != "" {
				tone := sc.Tones.Secondary
				if item.Status == "failed" {
					tone = sc.P.Danger
				}
				sc.prose(out, tone)
			}
		})
	}}
}

// picture is a button that opens the picture: a small one of it, or its name
// until there is one.
func (sc stepCard) picture(src ui.ImageSource, name string, open func()) {
	if src == nil {
		btn := ui.ButtonBase().Label(name).Style(s.Height(22), s.Padding(0, 6), s.Radius(5), s.Gap(5), s.Justify(s.Start), s.MinWidth(0), s.MaxWidth(s.Percent(100)), s.Hover(s.Background(sc.P.Hover)))
		btn.Children(func() {
			kit.AgentVisionIcon.StandardView(sc.Tones.Secondary).Style(s.NoShrink(true))
			ui.Text(name).Style(s.Font(sc.Host.MonoFontFamily()), s.FontSize(sc.Host.ScaledCardMonoFont(kit.FontCaption)), s.TextColor(sc.P.Text), s.SingleLine(true), s.MinWidth(0), s.Shrink(1))
		}).OnClick(open)
		return
	}
	tip := sc.Tx.FilePreviewOpenSplit()
	w, h := ui.ImageSize(src)
	wide, high := kit.FitMediaBoxSize(w, h, 288, 160)
	ui.ButtonBase().Label(tip).Tooltip(tip).Style(s.Radius(6), s.MinWidth(0), s.MaxWidth(s.Percent(100)),
		s.BorderWidth(0.5), s.BorderColor(sc.args.CardPalette.Sep), s.Hover(s.BorderWidth(1), s.BorderColor(sc.P.Accent))).Children(func() {
		img := ui.Image(live.Just(src)).Fit(ui.Contain).Style(s.Radius(5), s.MaxWidth(s.Percent(100)))
		if wide > 0 && high > 0 {
			img.Style(s.Width(wide), s.Height(s.Auto), s.MaxHeight(high), s.AspectRatio(w/h))
		} else {
			img.Style(s.MaxHeight(160))
		}
	}).OnClick(open)
}
