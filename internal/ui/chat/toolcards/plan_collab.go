package toolcards

import (
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

func (ctrl *Controller) prepareImageViewCard(c *ui.Context, args cardPrepArgs) CardPrep {
	p, tones, ct, tx, blockID, projectRoot, item, view :=
		args.p, args.tones, args.ct, args.tx, args.blockID, args.projectRoot, args.item, args.image
	if view == nil || view.Target.Path == "" {
		return CardPrep{}
	}
	target := view.Target
	path := item.Query
	if item.Kind != "image_view" {
		path = target.Path
	}
	rel := kit.FirstNonEmptyString(kit.RelPath(projectRoot, path), path)
	services := c.Services()
	openSplit := func() {
		ctrl.host.OpenFilePreviewFromBlock(blockID, projectRoot, target)
		services.Invalidate()
	}
	itemKey := cardItemKey(item)
	thumb := &view.LastGood
	hasThumb := view.HasThumbnail()

	renderBody := func(fullView bool) {
		rPad := float32(8)
		if fullView {
			rPad = 12
		}
		if !hasThumb {
			ui.Box(c).Padding(6, rPad, 6, 8).FillWidth().MinWidth(0).Children(func() {
				btn := ui.ButtonBase(c.Key("img-open-"+itemKey)).Height(22).Padding(0, 6).Radius(5).
					Gap(5).AlignItems(ui.Center).Justify(ui.Start).MinWidth(0).Shrink(1).MaxWidthPercent(100).
					Label(rel).Tooltip(tx.FilePreviewOpenSplit())
				if btn.Pressed() {
					btn.Background(p.Pressed)
				} else if btn.Hovered() {
					btn.Background(p.Hover)
				}
				btn.Children(func() {
					kit.AgentVisionIcon.StandardView(c, tones.Secondary).Shrink(0)
					ui.Text(c, rel).Font(ctrl.host.MonoFontFamily()).FontSize(ctrl.host.ScaledCardMonoFont(kit.FontCaption)).FontWeight(kit.WeightMedium).TextColor(p.Text).
						SingleLine().Ellipsis("…").MinWidth(0).Shrink(1)
					kit.ExternalOpenIcon.StandardView(c, tones.Tertiary).Shrink(0)
				})
				btn.OnClick(openSplit)
			})
			return
		}
		ui.Column(c).Padding(8, rPad, 8, 8).Gap(5).FillWidth().MinWidth(0).Children(func() {
			w, h := ui.ImageSize(thumb.Src)
			scale := min(1, 288/max(1, w), 160/max(1, h))
			label := tx.AgentPreviewFileTooltip(rel)
			picBtn := ui.ButtonBase(c.Key("img-thumb-"+itemKey)).Size(max(24, w*scale), max(24, h*scale)).
				MaxWidthPercent(100).MinWidth(0).AlignSelf(ui.Start).Radius(6).Clip().Center().
				Label(label).Tooltip(label)
			if picBtn.Hovered() || picBtn.FocusVisible() {
				picBtn.Border(1, p.Accent)
			} else {
				picBtn.Border(0.5, ct.Sep)
			}
			picBtn.Children(func() {
				ui.Image(c, thumb.Src).Fill().Fit(ui.Contain)
			})
			picBtn.OnClick(func() {
				ctrl.host.OpenImagePreviewFromThumb(rel, thumb)
			})
			if thumb.W > 0 && thumb.H > 0 {
				meta := strconv.Itoa(thumb.W) + "×" + strconv.Itoa(thumb.H)
				if thumb.Size > 0 {
					meta += " · " + kit.FormatByteSize(thumb.Size)
				}
				ui.Text(c, meta).Font(ctrl.host.MonoFontFamily()).FontSize(ctrl.host.ScaledCardMonoFont(kit.FontMicro)).TextColor(tones.Tertiary).FontFeatures("tnum").SingleLine()
			}
		})
	}
	return CardPrep{
		Actions: []CardAction{{
			Kind:    "open",
			Key:     "img-" + itemKey,
			Label:   rel,
			Tooltip: tx.FilePreviewOpenSplit(),
			OnOpen:  openSplit,
		}},
		RenderBody: renderBody,
	}
}

type planStep struct {
	state string // "done", "doing", "todo"
	label string
}

func stripPlanStepListPrefix(s string) string {
	if len(s) >= 2 && (s[0] == '-' || s[0] == '*' || s[0] == '+') && (s[1] == ' ' || s[1] == '\t') {
		return strings.TrimSpace(s[2:])
	}
	digits := 0
	for digits < len(s) && s[digits] >= '0' && s[digits] <= '9' {
		digits++
	}
	if digits > 0 && digits+1 < len(s) && (s[digits] == '.' || s[digits] == ')') && (s[digits+1] == ' ' || s[digits+1] == '\t') {
		return strings.TrimSpace(s[digits+2:])
	}
	return s
}

func parsePlanBody(body string) (notes string, steps []planStep) {
	var noteLines []string
	markers := []struct {
		prefix string
		state  string
	}{
		{"[x] ", "done"},
		{"[X] ", "done"},
		{"[-] ", "doing"},
		{"[›] ", "doing"},
		{"[>] ", "doing"},
		{"[~] ", "doing"},
		{"[ ] ", "todo"},
	}
	for _, raw := range kit.SplitLines(body) {
		cleaned := stripPlanStepListPrefix(strings.TrimSpace(raw))
		matched := false
		for _, m := range markers {
			if rest, ok := strings.CutPrefix(cleaned, m.prefix); ok {
				steps = append(steps, planStep{state: m.state, label: strings.TrimSpace(rest)})
				matched = true
				break
			}
		}
		if !matched {
			noteLines = append(noteLines, raw)
		}
	}
	return strings.TrimSpace(strings.Join(noteLines, "\n")), steps
}

// ChecklistSummary counts done/total checklist items and returns the first active or pending label.
func ChecklistSummary(body string) (done, total int, current string) {
	if strings.TrimSpace(body) == "" {
		return 0, 0, ""
	}
	_, steps := parsePlanBody(body)
	total = len(steps)
	firstTodo := ""
	for _, st := range steps {
		switch st.state {
		case "done":
			done++
		case "doing":
			if current == "" {
				current = firstSingleLine(agentproto.CleanSubagentResultPreview(st.label, 120))
			}
		case "todo":
			if firstTodo == "" {
				firstTodo = firstSingleLine(agentproto.CleanSubagentResultPreview(st.label, 120))
			}
		}
	}
	if current == "" {
		current = firstTodo
	}
	return done, total, current
}

func matchMarkdownFenceLine(line string) (marker, info string, ok bool) {
	i := 0
	for i < len(line) && i < 3 && line[i] == ' ' {
		i++
	}
	if i >= len(line) || (line[i] != '`' && line[i] != '~') {
		return "", "", false
	}
	ch := line[i]
	start := i
	for i < len(line) && line[i] == ch {
		i++
	}
	if i-start < 3 {
		return "", "", false
	}
	return line[start:i], line[i:], true
}

func parseMarkdownHeadingLine(line string) (text string, empty bool, ok bool) {
	i := 0
	for i < len(line) && i < 3 && line[i] == ' ' {
		i++
	}
	hashes := 0
	for i+hashes < len(line) && hashes < 7 && line[i+hashes] == '#' {
		hashes++
	}
	if hashes < 1 || hashes > 6 {
		return "", false, false
	}
	pos := i + hashes
	if pos == len(line) {
		return "", true, true
	}
	if line[pos] != ' ' && line[pos] != '\t' {
		return "", false, false
	}
	rest := strings.TrimSpace(line[pos:])
	return rest, rest == "", true
}

// ProposedPlanTitle extracts the first markdown heading outside code fences.
func ProposedPlanTitle(planMarkdown string) string {
	fence := ""
	for _, raw := range kit.SplitLines(planMarkdown) {
		marker, info, isFence := matchMarkdownFenceLine(raw)
		if fence != "" {
			if isFence && marker[0] == fence[0] && len(marker) >= len(fence) && strings.TrimSpace(info) == "" {
				fence = ""
			}
			continue
		}
		if isFence && (marker[0] != '`' || !strings.ContainsRune(info, '`')) {
			fence = marker
			continue
		}
		if heading, empty, ok := parseMarkdownHeadingLine(raw); ok && !empty {
			return heading
		}
	}
	return ""
}

// StripDisplayedPlanMarkdown strips the leading title heading and optional Summary heading from proposed plan markdown.
func StripDisplayedPlanMarkdown(planMarkdown string) string {
	trimmed := strings.TrimRight(planMarkdown, " \t\r\n")
	if trimmed == "" {
		return ""
	}
	lines := strings.Split(trimmed, "\n")
	for i := range lines {
		lines[i] = strings.TrimRight(lines[i], "\r")
	}
	start := 0
	for start < len(lines) {
		if strings.TrimSpace(lines[start]) == "" {
			start++
			continue
		}
		if _, empty, ok := parseMarkdownHeadingLine(lines[start]); ok && empty {
			start++
			continue
		}
		break
	}
	if start < len(lines) {
		if _, empty, ok := parseMarkdownHeadingLine(lines[start]); ok && !empty {
			start++
		}
	}
	for start < len(lines) && strings.TrimSpace(lines[start]) == "" {
		start++
	}
	if start < len(lines) {
		if heading, empty, ok := parseMarkdownHeadingLine(lines[start]); ok && !empty && strings.EqualFold(heading, "summary") {
			start++
			for start < len(lines) && strings.TrimSpace(lines[start]) == "" {
				start++
			}
		}
	}
	return strings.TrimSpace(strings.Join(lines[start:], "\n"))
}

// PlanStepLabel returns the localized timeline label for a plan item.
func PlanStepLabel(tx locales.Messages, item *Item) string {
	if item == nil {
		return tx.AgentToolPlan()
	}
	if item.Source == "proposed" {
		if title := ProposedPlanTitle(item.Text); title != "" {
			return title
		}
		if !item.Completed || item.Status == "running" {
			return tx.AgentToolRunningProposedPlan()
		}
		return tx.AgentToolProposedPlan()
	}
	done, total, current := ChecklistSummary(item.Text)
	if total > 0 && current != "" {
		return tx.AgentToolTasksCurrent(strconv.Itoa(done), strconv.Itoa(total), current)
	}
	if total > 0 {
		return tx.AgentToolTasksDone(strconv.Itoa(done), strconv.Itoa(total))
	}
	return tx.AgentToolPlan()
}

func (ctrl *Controller) preparePlanCard(
	c *ui.Context, p kit.Palette, tones kit.AgentTones, tx locales.Messages,
	cardMdOpts *markdown.Options, item *Item,
) CardPrep {
	itemKey := cardItemKey(item)
	body := strings.TrimSpace(item.Text)
	if body == "" {
		return CardPrep{}
	}
	var actions []CardAction
	if copyAct, ok := ToolCopyAction("plan-"+itemKey, tx.AgentCopyOutput(), body); ok {
		actions = append(actions, copyAct)
	}
	notes, steps := parsePlanBody(body)
	if item.Source == "proposed" || len(steps) == 0 {
		displayed := body
		if item.Source == "proposed" && ProposedPlanTitle(body) != "" {
			if stripped := StripDisplayedPlanMarkdown(body); stripped != "" {
				displayed = stripped
			}
		}
		rawLines := kit.SplitLines(displayed)
		hasMore := len(rawLines) > 10
		hidden := 0
		if hasMore {
			hidden = len(rawLines) - 7
		}
		renderBody := func(fullView bool) {
			shown := displayed
			if hasMore && !fullView {
				shown = strings.Join(rawLines[:7], "\n") + "\n\n…"
			}
			rPad := float32(10)
			if fullView {
				rPad = 12
			}
			ui.Box(c.Key("trace-plan-md-"+itemKey)).Padding(7, rPad, 7, 9).MinWidth(0).FillWidth().Children(func() {
				RenderAgentMarkdownElement(c, AgentMarkdownElementOpts{
					Source: shown,
					Opts:   cardMdOpts,
				})
			})
		}
		return CardPrep{
			HasMore:     hasMore,
			HiddenLines: hidden,
			Actions:     actions,
			RenderBody:  renderBody,
		}
	}

	win := ComputeLineWindow(len(steps), 6, 0, 1)
	hasMore := win.HiddenCount > 0

	renderBody := func(fullView bool) {
		w := win
		if fullView {
			w = ComputeLineWindow(len(steps), FullMaxHeadLines, FullMaxTailLines, 0)
		}
		rPad := float32(10)
		if fullView {
			rPad = 12
		}
		ui.Column(c).Padding(7, rPad, 7, 9).Gap(4).FillWidth().MinWidth(0).Children(func() {
			if notes != "" {
				ui.Box(c.Key("trace-plan-notes-" + itemKey)).MinWidth(0).FillWidth().Children(func() {
					RenderAgentMarkdownElement(c, AgentMarkdownElementOpts{
						Source: notes,
						Opts:   cardMdOpts,
					})
				})
			}
			for i := 0; i < w.HeadEnd; i++ {
				st := steps[i]
				ui.Row(c).Gap(7).AlignItems(ui.Start).FillWidth().MinWidth(0).Children(func() {
					ui.Box(c).Size(15, 17).Center().Shrink(0).Children(func() {
						switch st.state {
						case "done":
							kit.AgentSettleCheckIcon.StandardView(c, p.Success.Mix(tones.Secondary, 0.15))
						case "doing":
							ui.Box(c).Size(10, 10).Radius(5).Border(1.3, p.Accent).Center().Children(func() {
								ui.Box(c).Size(4, 4).Radius(2).Background(p.Accent)
							})
						default:
							ui.Box(c).Size(10, 10).Radius(5).Border(1.1, tones.Tertiary.Alpha(0.85))
						}
					})
					textCol := p.Text
					if st.state == "done" {
						textCol = tones.Secondary
					}
					RenderAgentMarkdownElement(c, AgentMarkdownElementOpts{
						Source:       st.label,
						Opts:         cardMdOpts,
						Tone:         textCol,
						ToneOverride: true,
						MaxLines:     1,
					})
				})
			}
			if w.HiddenCount > 0 {
				ui.Text(c, "…").FontSize(kit.FontCaption).TextColor(tones.Tertiary).SingleLine()
			}
		})
	}
	return CardPrep{
		HasMore:     hasMore,
		HiddenLines: win.HiddenCount,
		Actions:     actions,
		RenderBody:  renderBody,
	}
}

func (ctrl *Controller) prepareCollabCard(
	c *ui.Context, p kit.Palette, tones kit.AgentTones, ct kit.CardPalette, tx locales.Messages,
	cardMdOpts *markdown.Options, item *Item,
) CardPrep {
	itemKey := cardItemKey(item)
	promptLines := kit.SplitLines(item.Text)
	outLines := kit.SplitLines(item.Output)
	subagents := item.Subagents
	pWin := ComputeLineWindow(len(promptLines), 4, 0, 1)
	oWin := ComputeLineWindow(len(outLines), 4, 0, 1)
	sWin := ComputeLineWindow(len(subagents), 5, 0, 1)
	hidden := pWin.HiddenCount + oWin.HiddenCount + sWin.HiddenCount
	hasMore := hidden > 0

	copyPayload := kit.FirstNonEmptyString(strings.TrimRight(item.Output, "\r\n"), strings.TrimRight(item.Text, "\r\n"))
	var actions []CardAction
	if copyAct, ok := ToolCopyAction("collab-"+itemKey, tx.AgentCopyOutput(), copyPayload); ok {
		actions = append(actions, copyAct)
	}

	if len(promptLines) == 0 && len(outLines) == 0 && len(subagents) == 0 {
		return CardPrep{Actions: actions}
	}

	renderBody := func(fullView bool) {
		pw, ow, sw := pWin, oWin, sWin
		if fullView {
			pw = ComputeLineWindow(len(promptLines), FullMaxHeadLines, FullMaxTailLines, 0)
			ow = ComputeLineWindow(len(outLines), FullMaxHeadLines, FullMaxTailLines, 0)
			sw = ComputeLineWindow(len(subagents), FullMaxHeadLines, FullMaxTailLines, 0)
		}
		rPad := float32(10)
		if fullView {
			rPad = 12
		}
		renderSec := func(keySuffix, title string, lines []string, w LineWindow, col ui.Color, asMarkdown bool) {
			ui.Column(c.Key("collab-"+keySuffix+"-"+itemKey)).Padding(7, rPad, 7, 9).Gap(3).FillWidth().MinWidth(0).Children(func() {
				renderToolCardSectionTitle(c, tones, title)
				if asMarkdown {
					RenderAgentMarkdownElement(c, AgentMarkdownElementOpts{
						Source:       MarkdownPreviewSlice(lines, w.HeadEnd),
						Opts:         cardMdOpts,
						Tone:         col,
						ToneOverride: true,
					})
				} else {
					for i := 0; i < w.HeadEnd; i++ {
						txt := ui.Text(c, lines[i]).FontSize(kit.FontLabel).TextColor(col).FillWidth().MinWidth(0)
						if !fullView {
							txt.SingleLine().Ellipsis("…")
						}
					}
				}
				if w.HiddenCount > 0 {
					ui.Text(c, "…").FontSize(kit.FontCaption).TextColor(tones.Tertiary).SingleLine()
				}
			})
		}
		ui.Column(c).FillWidth().Gap(0).MinWidth(0).Children(func() {
			if len(subagents) > 0 {
				ui.Column(c.Key("collab-subagents-"+itemKey)).Padding(7, rPad, 7, 9).Gap(4).FillWidth().MinWidth(0).Children(func() {
					renderToolCardSectionTitle(c, tones, tx.AgentToolSectionSubagents())
					for i := 0; i < sw.HeadEnd; i++ {
						sa := subagents[i]
						name := kit.FirstNonEmptyString(sa.Role, sa.AgentPath, sa.ThreadID, "agent")
						status := strings.TrimSpace(sa.Status)
						if status == "" {
							status = "running"
						}
						badgeBg, badgeBorder, badgeFg := ct.BadgeBg, ct.BadgeBorder, tones.Secondary
						switch status {
						case "completed":
							badgeBg, badgeBorder, badgeFg = p.SuccessContainer, p.Success.Alpha(0.28), p.SuccessOnContainer
						case "errored", "failed", "notFound":
							badgeBg, badgeBorder, badgeFg = p.DangerContainer, p.Danger.Alpha(0.28), p.DangerOnContainer
						case "running", "pendingInit":
							badgeBg, badgeBorder, badgeFg = p.AccentContainer, p.Accent.Alpha(0.28), p.AccentOnContainer
						}
						ui.Column(c.Key("collab-sa-" + itemKey + "-" + strconv.Itoa(i))).Gap(2).FillWidth().MinWidth(0).Children(func() {
							ui.Row(c).Gap(6).AlignItems(ui.Center).FillWidth().MinWidth(0).Children(func() {
								ui.Text(c, name).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine().Ellipsis("…").MinWidth(0).Shrink(1)
								if sa.Model != "" {
									meta := sa.Model
									if sa.ReasoningEffort != "" {
										meta += " · " + sa.ReasoningEffort
									}
									ui.Text(c, meta).Font(ctrl.host.MonoFontFamily()).FontSize(kit.FontMicro).TextColor(tones.Tertiary).SingleLine().Shrink(0)
								}
								ui.Box(c).Grow(1).MinWidth(2)
								kit.RenderToolCardBadge(c, badgeBg, badgeBorder, badgeFg, status, false)
							})
							if msg := strings.TrimSpace(sa.Message); msg != "" && len(outLines) == 0 {
								maxLines := 2
								if fullView {
									maxLines = 0
								}
								RenderAgentMarkdownElement(c, AgentMarkdownElementOpts{
									Source:       msg,
									Opts:         cardMdOpts,
									Tone:         tones.Secondary,
									ToneOverride: true,
									MaxLines:     maxLines,
								})
							}
						})
					}
					if sw.HiddenCount > 0 {
						ui.Text(c, "…").FontSize(kit.FontCaption).TextColor(tones.Tertiary).SingleLine()
					}
				})
				if len(promptLines) > 0 || len(outLines) > 0 {
					ui.Box(c).Height(0.5).FillWidth().Background(ct.Sep)
				}
			}
			if len(promptLines) > 0 {
				renderSec("prompt", tx.AgentToolSectionPrompt(), promptLines, pw, tones.Secondary, true)
			}
			if len(promptLines) > 0 && len(outLines) > 0 {
				ui.Box(c).Height(0.5).FillWidth().Background(ct.Sep)
			}
			if len(outLines) > 0 {
				renderSec("out", tx.AgentToolSectionResult(), outLines, ow, p.Text, true)
			}
		})
	}
	return CardPrep{
		HasMore:     hasMore,
		HiddenLines: hidden,
		Actions:     actions,
		RenderBody:  renderBody,
	}
}

// PrepareGenericCard prepares a fallback markdown or text body for miscellaneous trace items.
func (ctrl *Controller) PrepareGenericCard(
	c *ui.Context, tones kit.AgentTones, cardMdOpts *markdown.Options, item *Item,
) CardPrep {
	return ctrl.prepareGenericCard(c, tones, cardMdOpts, item, false)
}

// PrepareAgentProseCard prepares a fallback body for agent-authored prose that
// must always use the shared Markdown renderer, even when it has no block
// structure for the heuristic to detect.
func (ctrl *Controller) PrepareAgentProseCard(
	c *ui.Context, tones kit.AgentTones, cardMdOpts *markdown.Options, item *Item,
) CardPrep {
	return ctrl.prepareGenericCard(c, tones, cardMdOpts, item, true)
}

func (ctrl *Controller) prepareGenericCard(
	c *ui.Context, tones kit.AgentTones, cardMdOpts *markdown.Options, item *Item, forceMarkdown bool,
) CardPrep {
	itemKey := cardItemKey(item)
	body := kit.FirstNonEmptyString(item.Output, item.Text)
	lines := kit.SplitLines(body)
	if len(lines) == 0 {
		return CardPrep{}
	}
	win := ComputeLineWindow(len(lines), 6, 0, 1)
	hasMore := win.HiddenCount > 0
	isMarkdown := forceMarkdown || LooksLikeMarkdown(body)

	renderBody := func(fullView bool) {
		w := win
		if fullView {
			w = ComputeLineWindow(len(lines), FullMaxHeadLines, FullMaxTailLines, 0)
		}
		rPad := float32(10)
		if fullView {
			rPad = 12
		}
		ui.Column(c.Key("generic-md-"+itemKey)).Padding(7, rPad, 7, 9).Gap(2).FillWidth().MinWidth(0).Children(func() {
			if isMarkdown {
				RenderAgentMarkdownElement(c, AgentMarkdownElementOpts{
					Source:       MarkdownPreviewSlice(lines, w.HeadEnd),
					Opts:         cardMdOpts,
					Tone:         tones.Secondary,
					ToneOverride: true,
				})
			} else {
				for i := 0; i < w.HeadEnd; i++ {
					txt := ui.Text(c, lines[i]).FontSize(kit.FontLabel).TextColor(tones.Secondary).FillWidth().MinWidth(0)
					if !fullView {
						txt.SingleLine().Ellipsis("…")
					}
				}
			}
			if w.HiddenCount > 0 {
				ui.Text(c, "…").FontSize(kit.FontCaption).TextColor(tones.Tertiary).SingleLine()
			}
		})
	}
	return CardPrep{
		HasMore:     hasMore,
		HiddenLines: win.HiddenCount,
		RenderBody:  renderBody,
	}
}
