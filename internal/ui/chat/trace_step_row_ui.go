package chat

import (
	"strconv"
	"strings"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	companionui "kong/internal/ui/chat/companion"
	toolcards "kong/internal/ui/chat/toolcards"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

func agentToolStepHasDetail(item *AgentRenderItem) bool {
	if item == nil {
		return false
	}
	if item.DetailMeta.HasDetail || item.DetailMeta.DetailTruncated {
		return true
	}
	if strings.TrimSpace(item.ApprovalOutcome) != "" {
		return true
	}
	switch item.Kind {
	case "command":
		if strings.TrimSpace(item.Output) != "" {
			return true
		}
		return strings.TrimSpace(agentproto.UnwrapShellCommand(item.Command)) != ""
	case "file_change":
		if len(item.Changes) > 1 {
			return true
		}
		for _, ch := range item.Changes {
			if strings.TrimSpace(ch.Diff) != "" {
				return true
			}
		}
		return false
	case "mcp_tool":
		return strings.TrimSpace(item.Query) != "" || strings.TrimSpace(item.Output) != "" || strings.TrimSpace(item.Text) != "" || len(item.Media) > 0
	case "plan":
		return strings.TrimSpace(item.Text) != ""
	case "collab":
		return strings.TrimSpace(item.Text) != "" || strings.TrimSpace(item.Output) != "" || len(item.Subagents) > 0
	case "web_search":
		return strings.TrimSpace(item.Output) != "" || toolcards.CommandClamped(item.Query)
	case "image_view":
		return strings.TrimSpace(item.Query) != ""
	default:
		if has, matched := agentTraceStepHasDetail(item); matched {
			return has
		}
		return false
	}
}

func agentStepPreviewTarget(projectRoot string, item *AgentRenderItem) (kit.FilePreviewTarget, bool) {
	switch item.Kind {
	case "file_change":
		for _, ch := range item.Changes {
			if tgt, ok := kit.MakeFileChangePreviewTarget(ch, projectRoot); ok {
				return tgt, true
			}
		}
	case "image_view":
		if raw := strings.TrimSpace(item.Query); raw != "" {
			return kit.ParseFilePreviewTarget(raw, projectRoot)
		}
	case "command":
		for _, act := range item.Actions {
			if act.Kind == "read" && strings.TrimSpace(act.Path) != "" {
				if tgt, ok := kit.ParseFilePreviewTarget(act.Path, projectRoot); ok {
					return tgt, true
				}
			}
		}
	default:
		if tgt, ok, matched := agentTraceStepPreviewTarget(projectRoot, item); matched {
			return tgt, ok
		}
	}
	return kit.FilePreviewTarget{}, false
}

func agentJoinedStepDiff(item *AgentRenderItem) string {
	var parts []string
	for _, ch := range item.Changes {
		rows, _, _, _ := kit.ParseFileChangeDiffRows(ch)
		if len(rows) > 0 {
			lines := make([]string, 0, len(rows))
			for _, r := range rows {
				lines = append(lines, r.Raw)
			}
			parts = append(parts, strings.Join(lines, "\n"))
		} else if d := strings.TrimSpace(ch.Diff); d != "" {
			parts = append(parts, d)
		}
	}
	return strings.Join(parts, "\n")
}

// step draws one thing the agent did.
func (cp chatPane) step(item *AgentRenderItem, set traceSet) {
	switch {
	case item == nil:
	case item.Kind == "subagent":
		cp.helperStep(item, set)
	case item.Kind == "compaction":
		cp.compactionStep(item, set)
	default:
		type shape struct{ app, card, picture bool }
		live.From(func() shape {
			_, app := cp.appCard(item)
			_, card := cp.toolCard(item)
			return shape{app, card, stepIsPicture(item)}
		}, func(now shape) {
			if app, ok := cp.appCard(item); ok {
				app.render()
			} else if card, ok := cp.toolCard(item); ok {
				card.render()
			} else {
				traceStep{chatPane: cp, Item: item, Set: set}.render(now.picture)
			}
		})
	}
}

// helperStep is the line of a helper the agent started.
func (cp chatPane) helperStep(item *AgentRenderItem, set traceSet) {
	rail := set == traceRail
	args := companionui.SubagentRowArgs{
		Theme: cp.T, Palette: cp.P, Tones: cp.Tones, Tx: cp.Tx, BlockID: cp.Blk.ID,
		Item:      live.Of(func() *companionui.RenderItem { return ToCompanionRenderItem(item) }),
		TwoColumn: rail, HoverStop: rail, ShowRoleTag: rail,
	}
	if rail {
		args.GutterMode = 2
	}
	cp.Host.Companion().RenderSubagentRow(args)
}

// traceStep is a tool the agent used: a line that says what it did, and its card
// beneath once that is opened.
type traceStep struct {
	chatPane
	Item *AgentRenderItem
	Set  traceSet
}

// stepNow is what the line of a step shows.
type stepNow struct {
	Label     string
	Add, Del  int
	Running   bool
	Apart     bool // running beside what the agent does now
	Failed    bool
	Declined  bool // or interrupted
	HasDetail bool
}

func (t traceStep) now() stepNow {
	it := t.Item
	now := stepNow{
		Label:     AgentToolStepLabel(t.Tx, t.Root, it),
		Running:   (!it.Completed || it.Status == "running") && !(it.Kind == "plan" && it.Source != "proposed"),
		Failed:    it.Status != "interrupted" && (it.Status == "failed" || (it.ExitCode != nil && *it.ExitCode != 0)),
		Declined:  it.Status == "declined" || it.Status == "interrupted",
		HasDetail: agentToolStepHasDetail(it),
	}
	now.Apart = now.Running && it.Kind == "command" && it.Background
	for _, change := range it.Changes {
		add, del := kit.EffectiveFileChangeCounts(change)
		now.Add, now.Del = now.Add+add, now.Del+del
	}
	return now
}

// touched says that the user opened or closed the step.
func (t traceStep) touched() bool {
	tools := t.Sv.Disclosures.ExpandedTools
	_, byKey := tools[agentchat.ItemKey(t.Item)]
	_, byID := tools[t.Item.ID]
	return byKey || byID
}

func (t traceStep) render(picture bool) {
	it, sv := t.Item, t.Sv
	now := live.Memo(t.now)
	detail := live.Of(func() bool { return now().HasDetail })
	opened := live.Of(func() bool { return sv.isToolExpanded(it) })
	col := ui.Column().Style(s.MinWidth(0))
	t.marked(it, col)
	t.offerStepMenu(col)
	t.Pv.showsSteps(col, func() []*AgentRenderItem {
		if !agentToolStepHasDetail(it) {
			return nil
		}
		return []*AgentRenderItem{it}
	})
	var image *toolcards.ImageView
	open := opened
	if picture {
		hidden := ui.Current().WindowHidden()
		image = t.Host.ToolCards().LoadImageView(t.Blk.ID, t.Root, toolcards.ImagePath(ToToolCardItem(it)), func() bool {
			return !hidden.Get() && detail() && (!t.touched() || opened())
		})
		// A picture shows by itself once it is there.
		open = live.Of(func() bool { return opened() || (!t.touched() && image.HasThumbnail()) })
	}
	shows := live.Of(func() bool { return open() && detail() })
	live.Sync(func() {
		if meta := &it.DetailMeta; open() && meta.DetailTruncated && !meta.DetailLoading && !meta.DetailError && t.sid() != "" {
			t.agentPullItemDetailDeferred(t.sid(), it.TurnID, it.ID)
		}
	})
	col.Children(func() {
		t.line(now, detail, open)
		kit.Reveal("card", kit.MotionContextDisabled(), shows, func() {
			ui.Column().Style(s.Padding(4, 0, 6, 0), s.MinWidth(0)).Children(func() {
				t.Host.ToolCards().RenderToolCard(toolcards.CardArgs{
					P: t.P, Tones: t.Tones, Tx: t.Tx, BlockID: t.Blk.ID, ProjectRoot: t.Root,
					Session: t.cardsOf(it), Item: live.Of(func() toolcards.Item { return ToToolCardItem(it) }), Image: image,
				})
			})
		})
	})
}

// line is the line of the step: a button that opens its card, and the buttons
// of what it did.
func (t traceStep) line(now func() stepNow, detail, open func() bool) {
	it := t.Item
	confirm := t.Blk.ID + ":cmd:" + it.ID
	row := ui.Row().Style(s.MinWidth(0), s.Gap(4))
	over := kit.Over(row)
	stops := live.Of(func() bool {
		return now().Apart && it.ID != "" && t.agentCanStopBackgroundTask(t.Blk.ID) &&
			(t.Set != traceLive || over() || kit.UsesTouchControls() || t.IsStopTaskConfirming(confirm))
	})
	row.Children(func() {
		btn := t.traceLine(t.Set, live.Of(func() string { return now().Label }))
		if t.Set == tracePlain {
			btn.Style(s.MaxWidth(s.Percent(100)), s.Shrink(1))
		} else {
			btn.Style(s.Grow(1), s.When(stops, s.MarginRight(0)))
		}
		btn.Expanded(open)
		words, beside := t.traceTones(t.Set, t.lit(btn, detail))
		kit.ApplyTouchPressScale(btn, 0.985, kit.MotionContextDisabled())
		btn.Children(func() { t.says(now, words, beside, open) })
		btn.OnClick(func() {
			if detail() {
				kit.PlayTouchHapticSelection()
				t.Pv.holdPlace()
				t.turn(!open())
			}
		})
		live.Show(stops, func() {
			ui.Box().Style(s.MarginLeft(4), s.NoShrink(true)).Children(func() {
				t.RenderStopTaskButton(companionui.StopTaskButtonOpts{
					Palette: t.P, Tones: t.Tones, Tx: t.Tx, KeyPrefix: "trace-step-stop-" + agentchat.ItemKey(it), ConfirmKey: confirm,
					Hint: live.Just(t.Tx.AgentStopCommandHint()), PadX: 7, DisableMotion: kit.MotionContextDisabled(),
					OnConfirm: func() { t.StopClaudeTaskForSession(t.Blk.ID, it.ID) },
				})
			})
		})
		if it.Kind == "mcp_tool" {
			t.controlActs(it)
		}
	})
}

// turn opens or closes the step.
func (t traceStep) turn(open bool) {
	it := t.Item
	t.Sv.setToolExpanded(it, open)
	if !open {
		return
	}
	t.Sv.setToolFullExpanded(it, false)
	t.cardsOf(it).ToolCard(agentchat.ItemKey(it)).Rest()
	if it.DetailMeta.DetailTruncated && t.sid() != "" {
		it.DetailMeta.DetailError = false
		t.AgentPullItemDetail(t.sid(), it.TurnID, it.ID)
	}
}

// says is what stands on the line.
func (t traceStep) says(now func() stepNow, words, beside func() s.Color, open func() bool) {
	it, p := t.Item, t.P
	type mark struct{ apart, failed, declined, runs bool }
	live.From(func() mark {
		at := now()
		return mark{at.Apart, !at.Running && at.Failed, !at.Running && at.Declined, at.Running && !at.Apart}
	}, func(at mark) {
		switch {
		case at.apart:
			t.busyDot(t.Set)
		case at.failed:
			t.failedDot(t.Set)
		case at.declined:
			t.traceDot(t.Set, p.Warning, p.Warning.Mix(s.RGB(255, 255, 255), 0.30), false)
		}
		if at.runs {
			t.traceLoader(t.Set)
		} else if it.Kind == "plan" {
			kit.AgentPlanIcon.DrawView(13.5, beside, 0, false).Style(s.NoShrink(true))
		}
	})
	t.traceWords("step-label-"+agentchat.ItemKey(it), t.Set, live.Of(func() string { return now().Label }), words, live.Of(func() bool { return now().Running }))

	time := ticks(live.Of(func() bool { return now().Running }))
	t.traceTime(t.Set, live.Of(func() int64 {
		if !now().Running {
			return 0
		}
		key := agentchat.ItemKey(it)
		return t.chatPane.group("step-clock:"+key).worksFor(time(), key, []*AgentRenderItem{it})
	}), beside)

	counts := func(of func(stepNow) int, sign string, tone s.Color) {
		live.From(func() int { return of(now()) }, func(n int) {
			if n > 0 {
				ui.Text(sign+strconv.Itoa(n)).Style(s.FontSize(kit.FontLabel), s.TextColor(tone), s.FontFeatures("tnum"), s.SingleLine(true), s.NoShrink(true))
			}
		})
	}
	counts(func(at stepNow) int { return at.Add }, "+", p.Success)
	counts(func(at stepNow) int { return at.Del }, "-", p.Danger)
	t.found(it)
	t.outcome(it)
	t.approval(it)
	live.From(func() stepNow {
		at := now()
		return stepNow{HasDetail: at.HasDetail, Failed: at.Failed, Declined: at.Declined}
	}, func(at stepNow) {
		if !at.HasDetail {
			return
		}
		tone := beside
		if at.Failed {
			tone = live.Just(p.Danger)
		} else if at.Declined {
			tone = live.Just(p.Warning)
		}
		traceChevron(t.Set, open, tone)
	})
}

// outcome says how a step ended that did not go through.
func (l look) outcome(item *AgentRenderItem) {
	type end struct {
		status string
		code   int32
	}
	live.From(func() end {
		if item.ExitCode != nil {
			return end{item.Status, *item.ExitCode}
		}
		return end{item.Status, 0}
	}, func(now end) {
		switch {
		case now.status == "interrupted":
			traceBadge(l.Tx.AgentToolInterrupted(), l.P.WarningContainer, l.P.WarningOnContainer)
		case now.code != 0:
			traceBadge(l.Tx.AgentToolExitCode(strconv.Itoa(int(now.code))), l.P.DangerContainer, l.P.DangerOnContainer)
		case now.status == "failed":
			traceBadge(l.Tx.AgentToolFailed(), l.P.DangerContainer, l.P.DangerOnContainer)
		case now.status == "declined":
			traceBadge(l.Tx.AgentToolDeclined(), l.P.WarningContainer, l.P.WarningOnContainer)
		}
	})
}

// approval says how the approval of a step went, and who gave it, so that it can
// be read while the card is closed.
func (l look) approval(item *AgentRenderItem) {
	type given struct{ outcome, by string }
	p, tones, tx := l.P, l.Tones, l.Tx
	badge := func(text string, back, edge, tone s.Color) {
		traceBadge(text, back, tone).Style(s.BorderWidth(0.5), s.BorderColor(edge))
	}
	live.From(func() given { return given{strings.TrimSpace(item.ApprovalOutcome), item.HandlerAttribution} }, func(now given) {
		if toolcards.RanByItself(now.outcome, now.by) {
			return
		}
		switch now.outcome {
		case "accepted":
			badge(tx.AgentReqOutcomeAccepted(), p.SuccessContainer, p.Success.Alpha(0.28), p.SuccessOnContainer)
		case "acceptedForSession":
			badge(tx.AgentReqOutcomeAcceptedSession(), p.SuccessContainer, p.Success.Alpha(0.28), p.SuccessOnContainer)
		case "acceptedWithRule":
			badge(tx.AgentReqOutcomeAcceptedRule(), p.SuccessContainer, p.Success.Alpha(0.28), p.SuccessOnContainer)
		case "declined":
			badge(tx.AgentReqOutcomeDeclined(), p.WarningContainer, p.Warning.Alpha(0.30), p.WarningOnContainer)
		case "cancelled":
			badge(tx.AgentReqOutcomeCancelled(), tones.CardBg, tones.CardBorder, tones.Secondary)
		case "answered":
			badge(tx.AgentReqOutcomeAnswered(), p.AccentContainer, p.Accent.Alpha(0.28), p.AccentOnContainer)
		default:
			return
		}
		switch now.by {
		case "user":
			badge(tx.AgentReqAttrByUser(), tones.CardBg, tones.CardBorder, tones.Secondary)
		case "dispatcher":
			badge(tx.AgentReqAttrByDispatcher(), p.InfoContainer, p.Info.Alpha(0.26), p.InfoOnContainer)
		}
	})
}

// found is what a step has to say beside its words: how much a search found, in
// which language a file is, or with which model an agent works.
func (cp chatPane) found(item *AgentRenderItem) {
	type shown struct {
		count string
		badge string
		high  bool // in the stronger tone
	}
	live.From(func() shown {
		switch item.Kind {
		case "command":
			card := ToToolCardItem(item)
			cards := cp.Host.ToolCards()
			kind, act := toolcards.ClassifyCommandCard(card)
			switch kind {
			case "search":
				if n := cards.FoundCount(card); n > 0 {
					return shown{count: cp.Tx.AgentToolMatchCount(n)}
				}
			case "list_files":
				if n := cards.FoundCount(card); n > 0 {
					return shown{count: cp.Tx.AgentToolItemCount(n)}
				}
			case "read":
				_, _, language, _ := toolcards.ReadActionMeta(cp.Root, card, act)
				return shown{badge: language}
			}
		case "plan":
			if item.Source == "proposed" && toolcards.ProposedPlanTitle(item.Text) != "" {
				return shown{badge: cp.Tx.AgentToolPlanBadge(), high: true}
			}
		case "collab":
			return shown{badge: strings.TrimSpace(item.Query)}
		}
		return shown{}
	}, func(now shown) {
		if now.count != "" {
			ui.Text(now.count).Style(s.FontSize(kit.FontCaption), s.TextColor(cp.Tones.Tertiary), s.FontFeatures("tnum"), s.SingleLine(true), s.NoShrink(true))
		}
		if now.badge != "" {
			ct, tone := cp.cards(), cp.Tones.Tertiary
			if now.high {
				tone = cp.Tones.Secondary
			}
			kit.RenderToolCardBadge(ct.BadgeBg, ct.BadgeBorder, tone, now.badge, false)
		}
	})
}

// offerStepMenu is the menu of a step under a right click. A finger that rests on
// a step selects text instead.
func (t traceStep) offerStepMenu(el ui.Element) {
	if kit.UsesTouchControls() {
		return
	}
	item, tx, root := t.Item, t.Tx, t.Root
	el.ContextMenu(func(menu *ui.Menu) {
		window, sid := ui.Current(), t.sid()
		copies := func(label string, text func(*AgentRenderItem) string) {
			menu.Item(label).OnClick(func() {
				t.withWholeStep(sid, item, func(step *AgentRenderItem) {
					if said := strings.TrimSpace(text(step)); said != "" {
						window.WriteClipboard(said)
					}
				})
			})
		}
		if target, ok := agentStepPreviewTarget(root, item); ok {
			menu.Item(tx.FilePreviewOpenSplit()).OnClick(func() {
				t.withWholeStep(sid, item, func(step *AgentRenderItem) {
					if whole, ok := agentStepPreviewTarget(root, step); ok {
						t.Host.OpenFilePreviewFromBlock(t.Blk.ID, root, whole)
					}
				})
			})
			if t.gwMgr.CanOpenInLocalHostShell(t.FileServerID(t.Blk.ID, target.Path)) {
				menu.Item(tx.FilePreviewRevealInFinder()).OnClick(func() {
					if t.Host.RuntimeReady() {
						go mygo.Shell.ShowItemInFolder(target.Path)
					}
				})
			}
			menu.Item(tx.AgentCopyPath()).OnClick(func() { window.WriteClipboard(target.Path) })
		}
		// A closed step may hold what its line does not say.
		closed := item.DetailMeta.DetailTruncated
		if item.Kind == "file_change" && len(item.Changes) > 0 && (closed || agentJoinedStepDiff(item) != "") {
			copies(tx.AgentCopyDiff(), agentJoinedStepDiff)
		}
		if item.Kind == "command" && strings.TrimSpace(item.Command) != "" {
			copies(tx.AgentCopyCommand(), func(step *AgentRenderItem) string { return agentproto.UnwrapShellCommand(step.Command) })
		}
		if item.Kind == "command" && (closed || strings.TrimSpace(item.Output) != "") {
			copies(tx.AgentCopyOutput(), func(step *AgentRenderItem) string { return step.Output })
		}
	})
}
