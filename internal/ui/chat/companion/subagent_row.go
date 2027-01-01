package companion

import (
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// subagentRowView is what a helper's row shows now.
type subagentRowView struct {
	subagentCardText
	roleTag      string
	blkSessionID string
	wfSummary    string
	stopHint     string
	active       bool
	isWorkflow   bool
	canStop      bool
}

// subagentRowIDs are what a helper's row goes by, which stays as it works.
type subagentRowIDs struct {
	row, target, stopTask string
}

func (ctrl *Controller) subagentRowIDs(it *RenderItem) subagentRowIDs {
	meta, sess := ctrl.SubagentMetaForItem(it)
	var ids subagentRowIDs
	if sess != nil {
		ids.target = sess.ID
	}
	ids.row = firstNonEmptyString(it.ID, ids.target, "item")
	ids.stopTask = strings.TrimSpace(meta.SubagentID)
	for _, prefix := range []string{"claude:", "claudecode:"} {
		if strings.HasPrefix(strings.ToLower(ids.stopTask), prefix) {
			ids.stopTask = strings.TrimSpace(ids.stopTask[len(prefix):])
			break
		}
	}
	if ids.stopTask == "" {
		ids.stopTask = strings.TrimSpace(it.ID)
	}
	return ids
}

func (ctrl *Controller) resolveSubagentRowView(args SubagentRowArgs, it *RenderItem, ids subagentRowIDs) subagentRowView {
	tx := args.Tx
	meta, sess := ctrl.SubagentMetaForItem(it)
	status := SubagentEffectiveStatus(it, meta, sess)
	v := subagentRowView{
		subagentCardText: subagentCardText{
			status: status, statusLabel: SubagentStatusLabel(tx, status),
			model: meta.Model, effort: meta.ReasoningEffort, branch: meta.Branch, worktree: meta.WorktreePath,
			envLabel: meta.RemoteEnvironmentLabel, prompt: strings.TrimSpace(meta.Message), result: meta.Result,
		},
		active:     agentproto.IsSubagentActiveStatus(status),
		isWorkflow: IsWorkflowSubagent(meta, sess),
		wfSummary:  WorkflowProgressSummary(tx, EffectiveSubagentWorkflow(meta, sess)),
	}
	v.title, v.roleTag = FormatSubagentTimelineTitle(meta, sess, it)
	if !args.TwoColumn && args.GutterMode == 0 {
		v.title = FormatSubagentDisplayTitle(meta, sess)
	}
	if sess != nil {
		selection := sess.EffectiveUserSelection()
		v.model = firstNonEmptyString(v.model, selection.Model)
		v.effort = firstNonEmptyString(v.effort, selection.Effort)
		if provider := sess.ProviderSubagent; provider != nil {
			v.branch = firstNonEmptyString(v.branch, provider.Branch)
			v.worktree = firstNonEmptyString(v.worktree, provider.WorktreePath)
			v.envLabel = firstNonEmptyString(v.envLabel, provider.RemoteEnvironmentLabel)
			if v.prompt == "" {
				v.prompt = strings.TrimSpace(provider.Prompt)
			}
			if v.result == "" {
				v.result = provider.Result
			}
		}
	}
	if v.result == "" {
		v.result = firstNonEmptyString(it.Text, v.prompt)
	}
	v.stopHint, v.seed = tx.AgentSubagentStopHint(), firstNonEmptyString(kit.SubagentSeed(meta), it.ID)
	if sess != nil {
		v.seed = kit.HelperSeed(sess)
	}
	if v.isWorkflow {
		v.stopHint, v.seed = tx.AgentWorkflowStopHint(), ""
	}
	if blk, ok := ctrl.host.BlockByID(args.BlockID); ok {
		v.blkSessionID = blk.SessionID
	}
	if v.active && ids.stopTask != "" {
		v.canStop = ctrl.host.SupportsStopTask(ctrl.subagentServerID(args.BlockID, sess), ctrl.subagentRowEngine(meta, sess, v.blkSessionID))
	}
	return v
}

// subagentServerID is the computer a helper works on.
func (ctrl *Controller) subagentServerID(blockID string, sess *agentproto.Session) string {
	id := ctrl.host.BlockWorkspaceServerID(blockID)
	if id == ctrl.host.LocalServerID() && sess != nil && sess.ProjectID != "" && sess.ProjectHost == "" {
		id, _ = ctrl.host.SplitServerEntityID(sess.ProjectID)
	}
	return id
}

// subagentRowEngine is the engine a helper runs on: one without a session of its
// own, whose id names none either, runs on that of the chat it belongs to.
func (ctrl *Controller) subagentRowEngine(meta agentproto.SubagentStateMeta, sess *agentproto.Session, parentID string) string {
	engine := SubagentEffectiveEngine(meta, sess)
	if sess != nil || parentID == "" {
		return engine
	}
	id := strings.ToLower(strings.TrimSpace(meta.SubagentID))
	for _, prefix := range []string{"antigravity:", "agy:", "claude:", "claudecode:"} {
		if strings.HasPrefix(id, prefix) {
			return engine
		}
	}
	if parent, ok := ctrl.host.FindSession(parentID); ok && strings.TrimSpace(parent.EffectiveEngine()) != "" {
		return parent.EffectiveEngine()
	}
	return engine
}

// elapsedLabel tells how long the helper of it has worked, by a clock that runs
// only while it does.
func (ctrl *Controller) elapsedLabel(it func() *RenderItem, active func() bool) func() string {
	hidden := ui.Current().WindowHidden()
	now := live.Every(time.Second, func() bool { return active() && !hidden.Get() })
	return live.Of(func() string {
		it := it()
		meta, sess := ctrl.SubagentMetaForItem(it)
		_, _, ms, _ := SubagentTiming(now().UnixMilli(), it, meta, sess, SubagentEffectiveStatus(it, meta, sess))
		return ctrl.host.FormatWorkDuration(ms)
	})
}

// renderSubagentRowGutter draws what a row starts with: the helper's character,
// or how a workflow of an engine stands.
func (ctrl *Controller) renderSubagentRowGutter(args SubagentRowArgs, v func() subagentRowView, rowFont func() float32, disableMotion bool) {
	live.From(func() string { return v().seed }, func(seed string) {
		if seed == "" {
			ctrl.renderWorkflowRowGutter(args, v, rowFont, disableMotion)
			return
		}
		kit.RenderHelperFace(seed, func() string { return v().status }, 16).Style(s.Margin(0, 4, 0, 0))
	})
}

func (ctrl *Controller) renderWorkflowRowGutter(args SubagentRowArgs, v func() subagentRowView, rowFont func() float32, disableMotion bool) {
	p, tones := args.Palette, args.Tones
	dark := args.Theme.Dark
	_, secondary, tertiary := kit.PixelAccents(dark, p)
	white := s.RGB(255, 255, 255)
	failed, waiting := agentproto.SubagentStatusFailed, agentproto.SubagentStatusWaiting
	// dot is the mark of a status there is something to say about.
	dot := func(status string) bool {
		switch status {
		case agentproto.SubagentStatusSpawning, agentproto.SubagentStatusRunning:
			kit.RenderPixelStateDot(6, secondary.Mix(tertiary, 0.45), tertiary.Mix(white, 0.30), true, disableMotion)
		case waiting:
			kit.RenderPixelStateDot(6, p.Warning, p.Warning.Mix(white, 0.30), true, disableMotion)
		case failed:
			kit.RenderPixelStateDot(6, p.Danger, p.Danger.Mix(p.Warning, 0.25), false, disableMotion)
		default:
			return false
		}
		return true
	}
	center := s.Of(s.Align(s.Center), s.Justify(s.Center))
	aside := func(left, width float32) ui.Element {
		return ui.Box().Key("trace-status").Style(s.Position(s.Absolute), s.Left(left), s.Top(0), s.Bottom(0), s.Width(width), center).IgnoreInput(true).AccessHidden(true)
	}
	live.View(func() {
		status := live.Read(func() string { return v().status })
		switch {
		case args.GutterMode == 1:
			ui.Box().Style(s.Width(20), s.Height(18), s.NoShrink(true), center).Children(func() {
				if !dot(status) {
					ui.Box().Style(s.Width(3), s.Height(3), s.Background(tones.Tertiary.Alpha(0.45)))
				}
			})
		case args.GutterMode == 2:
			aside(-14, 12).Children(func() {
				ui.Box().Style(s.Width(10), s.Height(10), s.Radius(5), s.Background(p.Canvas), center).Children(func() {
					if !dot(status) {
						ui.Box().Style(s.Width(4), s.Height(4), s.Background(tones.Tertiary.Alpha(0.55)))
					}
				})
			})
		case agentproto.IsSubagentActiveStatus(status):
			ctrl.host.RenderTimelineLoader(live.Read(func() string { return v().blkSessionID }), live.Read(rowFont), dark, p, disableMotion)
		case args.GutterMode == 3:
			col := tones.Tertiary.Alpha(0.45)
			if status == failed || status == waiting {
				col = SubagentStatusTone(p, tones, status)
			}
			ui.Box().Style(s.Width(16), s.Height(16), s.Margin(0, 3, 0, 0), s.NoShrink(true), center).Children(func() {
				ui.Box().Style(s.Width(4), s.Height(4), s.Background(col))
			})
		case status == failed || status == waiting:
			var gutter ui.Element
			if args.TwoColumn {
				gutter = aside(-16, 10)
			} else {
				gutter = ctrl.host.TraceStatusGutter()
			}
			col := SubagentStatusTone(p, tones, status)
			gutter.Children(func() {
				kit.RenderPixelStateDot(6, col, col.Mix(white, 0.25), status == waiting, disableMotion)
			})
		}
	})
}

// RenderSubagentRow draws a single subagent timeline row with click-to-open companion navigation.
func (ctrl *Controller) RenderSubagentRow(args SubagentRowArgs) {
	live.View(func() {
		if live.Read(func() bool { return args.Item() == nil }) {
			return
		}
		ids := live.Read(func() subagentRowIDs { return ctrl.subagentRowIDs(args.Item()) })
		p, blockID := args.Palette, args.BlockID
		v := live.Memo(func() subagentRowView {
			it := args.Item()
			if it == nil {
				return subagentRowView{}
			}
			return ctrl.resolveSubagentRowView(args, it, ids)
		})
		elapsed := ctrl.elapsedLabel(args.Item, func() bool { return v().active })
		size, base := float32(26), kit.FontReading
		if args.TwoColumn {
			base = kit.FontBody
			if args.GutterMode != 1 {
				size = 23
			}
		}
		rowFont := live.Of(func() float32 { return ctrl.host.ScaledDocFont(base) })
		dark, disableMotion := args.Theme.Dark, kit.MotionContextDisabled()
		ui.Column().Key("subagent-row-wrap-"+ids.row).Style(s.Width(s.Fill), s.MinWidth(0)).Children(func() {
			bar := ui.Row().Key("subagent-row-bar-"+ids.row).Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(4), s.Align(s.Center))
			barOver := kit.Over(bar)
			confirmKey := blockID + ":subagent:" + ids.stopTask
			showStop := live.Of(func() bool {
				return v().canStop && (!args.HoverStop || barOver() || kit.UsesTouchControls() || ctrl.host.IsStopTaskConfirming(confirmKey))
			})
			bar.Children(func() {
				row := ctrl.buildSubagentRowElement(subagentRowElemArgs{
					p: p, tx: args.Tx, rowKey: "subagent-row-" + ids.row, blockID: blockID, targetID: ids.target,
					title:      func() string { return cleanAgentLabel(v().title) },
					statusText: func() string { return v().statusLabel },
					isWorkflow: func() bool { return v().isWorkflow },
					minHeight:  kit.WorkspaceControlSize(size), twoColumn: args.TwoColumn, gutterMode: args.GutterMode,
					flushRight: func() bool { return !showStop() },
				})
				over, down := kit.Over(row), kit.Down(row)
				active := live.Of(func() bool { return ids.target != "" && (over() || down()) })
				labelCol := live.Of(func() s.Color {
					switch {
					case !args.TwoColumn || args.GutterMode != 1:
						return ctrl.host.TraceLabelColor(dark, p, active())
					case active():
						return p.Text.Alpha(0.84)
					}
					return p.Text.Alpha(0.60)
				})
				metaCol := live.Of(func() s.Color { return ctrl.host.TraceMetaColor(dark, p, active()) })
				row.Children(func() {
					ctrl.renderSubagentRowGutter(args, v, rowFont, disableMotion)
					ctrl.renderSubagentRowFields(args, v, elapsed, rowFont, labelCol, metaCol, ids.target != "")
				})
				ctrl.renderSubagentCard(row, subagentCardArgs{
					t: args.Theme, p: p, tones: args.Tones, tx: args.Tx, rowKey: ids.row, blockID: blockID,
					now: func() subagentCardText { return v().subagentCardText }, elapsed: elapsed,
				})
				live.Show(showStop, func() {
					ctrl.host.RenderStopTaskButton(StopTaskButtonOpts{
						Palette: p, Tones: args.Tones, Tx: args.Tx,
						KeyPrefix: "subagent-row-stop-" + ids.row, ConfirmKey: confirmKey,
						Hint: func() string { return v().stopHint }, PadX: 8, DisableMotion: disableMotion,
						OnConfirm: func() { ctrl.host.StopClaudeTaskForSession(blockID, ids.stopTask) },
					})
				})
			})
		})
	})
}

// renderSubagentRowFields draws what a helper's row says: its name, and how it
// goes and for how long.
func (ctrl *Controller) renderSubagentRowFields(
	args SubagentRowArgs, v func() subagentRowView, elapsed func() string, rowFont func() float32, labelCol, metaCol func() s.Color, canOpen bool,
) {
	p, tones := args.Palette, args.Tones
	small := live.Of(func() float32 { return kit.Smaller(rowFont()) })
	tnum := s.FontFeatures("tnum")
	// say draws words the row does not cut short, while there are any.
	say := func(words func() string, size func() float32, col func() s.Color, more ...s.Attr) {
		words = live.Of(words)
		live.Show(func() bool { return words() != "" }, func() {
			ui.Text(words).Style(s.FontSize(size), s.TextColor(col), s.SingleLine(true), s.NoShrink(true)).Style(more...)
		})
	}
	statusLabel := func() string { return v().statusLabel }
	// loud has a status that needs the user in its own colour.
	statusCol := func(loud func(now subagentRowView) bool) func() s.Color {
		return live.Of(func() s.Color {
			if now := v(); loud(now) {
				return SubagentStatusTone(p, tones, now.status)
			}
			return metaCol()
		})
	}
	stuck := func(now subagentRowView) bool {
		return now.status == agentproto.SubagentStatusFailed || now.status == agentproto.SubagentStatusWaiting
	}
	name := func() {
		ctrl.agentName(args.BlockID, func() string { return v().title }, labelCol, rowFont)
	}
	env := func() {
		label := live.Of(func() string { return v().envLabel })
		live.Show(func() bool { return label() != "" }, func() {
			ui.Box().Style(s.Padding(1, 5), s.Radius(99), s.Background(p.Accent.Alpha(0.10)), s.BorderWidth(0.5), s.BorderColor(p.Accent.Alpha(0.24)), s.NoShrink(true)).Children(func() {
				ui.Text(label).Style(s.FontSize(kit.FontMicro), s.FontWeight(kit.WeightMedium), s.TextColor(p.Accent), s.SingleLine(true))
			})
		})
	}
	// dotted draws words after a dot that sets them off from what is before.
	dotted := func(words func() string, col func() s.Color) {
		words = live.Of(words)
		live.Show(func() bool { return words() != "" }, func() {
			ui.RichText(func() {
				ui.Text("· ").Style(s.FontSize(rowFont), s.TextColor(metaCol))
				ui.Text(words).Style(s.FontSize(rowFont), s.TextColor(col), tnum)
			}).Style(s.SingleLine(true), s.NoShrink(true))
		})
	}
	wfSummary := func() string { return v().wfSummary }
	if !args.TwoColumn {
		name()
		env()
		dotted(wfSummary, metaCol)
		dotted(statusLabel, statusCol(func(now subagentRowView) bool { return now.active || stuck(now) }))
		say(func() string {
			if v().active {
				return elapsed()
			}
			return ""
		}, rowFont, metaCol, tnum)
		if canOpen {
			ctrl.host.RenderTraceExternalArrow(metaCol)
		}
		return
	}
	title := ui.Row().Style(s.MinWidth(0), s.Gap(6), s.Align(s.Center))
	if args.MetaInline {
		title.Style(s.Shrink(1))
	} else {
		title.Style(s.Grow(1))
	}
	title.Children(func() {
		name()
		role := live.Of(func() string { return v().roleTag })
		live.Show(func() bool { return args.ShowRoleTag && role() != "" }, func() {
			bg, border, fg := float32(0.045), float32(0.08), float32(0.50)
			if args.Theme.Dark {
				bg, border, fg = 0.065, 0.10, 0.54
			}
			ui.Box().Style(s.Padding(1.5, 6), s.Radius(99), s.Background(p.Text.Alpha(bg)), s.BorderWidth(0.5), s.BorderColor(p.Text.Alpha(border)), s.NoShrink(true)).Children(func() {
				ui.Text(role).Style(s.FontSize(kit.FontCaption), s.FontWeight(kit.WeightMedium), s.TextColor(p.Text.Alpha(fg)), s.SingleLine(true))
			})
		})
		env()
		say(wfSummary, rowFont, metaCol, tnum)
	})
	meta := ui.Row().Style(s.NoShrink(true), s.Gap(4), s.Align(s.Center))
	if args.MetaInline {
		meta.Style(s.Margin(0, 0, 0, 8))
	}
	meta.Children(func() {
		told := live.Of(func() bool { return stuck(v()) || v().status == agentproto.SubagentStatusInterrupted })
		live.Show(told, func() {
			say(statusLabel, small, statusCol(stuck))
			say(func() string {
				if elapsed() != "" {
					return "·"
				}
				return ""
			}, small, metaCol)
		})
		live.Show(func() bool { return elapsed() != "" || canOpen }, func() {
			ui.Row().Style(s.Gap(3), s.Align(s.Center), s.NoShrink(true)).Children(func() {
				say(elapsed, small, metaCol, tnum)
				if canOpen {
					ctrl.host.RenderTraceExternalArrow(metaCol)
				}
			})
		})
	})
	if args.MetaInline {
		// Fill the rest of the row so the whole line stays clickable.
		ui.Box().Style(s.Grow(1), s.MinWidth(0))
	}
}
