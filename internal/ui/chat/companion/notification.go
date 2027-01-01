package companion

import (
	"strconv"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/citation"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

func firstPositiveInt64(vals ...int64) int64 {
	for _, v := range vals {
		if v > 0 {
			return v
		}
	}
	return 0
}

// WorktreeHandoffNotificationLabel returns the localized display text for a worktree handoff notification.
func WorktreeHandoffNotificationLabel(tx locales.Messages, it *RenderItem) string {
	branch := ""
	if it != nil {
		branch = strings.TrimSpace(it.Text)
	}
	if branch != "" {
		return tx.WtHandoffContinuedBranchFmt(branch)
	}
	return tx.WtHandoffContinued()
}

// SystemEventNotificationLabel returns the localized display headline and tooltip for a system notification item.
func SystemEventNotificationLabel(tx locales.Messages, it *RenderItem) (label, badge, tooltip string) {
	if it == nil {
		return "", "", ""
	}
	// A wake or relay event carries a stored session title or a goal status
	// line. Both can embed prompt references, so they must read as display
	// text wherever the label is shown.
	title := strings.TrimSpace(citation.PromptDisplayText(it.Text))
	detail := strings.TrimSpace(citation.PromptDisplayText(it.Cwd))
	status := strings.ToLower(strings.TrimSpace(it.Status))
	switch it.Source {
	case agentproto.TurnItemSourceWorktreeHandoff:
		return WorktreeHandoffNotificationLabel(tx, it), "", detail
	case agentproto.TurnItemSourceAnswerHidden:
		return tx.SysNotifAnswerHidden(), "", ""
	case agentproto.TurnItemSourceAnswerBlocked:
		return tx.SysNotifAnswerBlocked(), "", ""
	case agentproto.TurnItemSourceAnswerWellbeing:
		return tx.SysNotifAnswerWellbeing(), "", ""
	case agentproto.TurnItemSourceSessionWake:
		subject := firstNonEmptyString(title, strings.TrimSpace(it.Query))
		switch status {
		case agentproto.SubagentStatusFailed:
			return tx.SysNotifSessionWakeFailedFmt(subject), "", detail
		case agentproto.SubagentStatusWaiting:
			return tx.SysNotifSessionWaitsFmt(subject), "", detail
		}
		return tx.SysNotifSessionWakeDoneFmt(subject), "", detail
	case agentproto.TurnItemSourceScriptEnded:
		if status == agentproto.SubagentStatusFailed {
			return tx.SysNotifScriptFailedFmt(title), "", ""
		}
		return tx.SysNotifScriptDoneFmt(title), "", ""
	case agentproto.TurnItemSourceSessionHandoff:
		subject := firstNonEmptyString(detail, title, strings.TrimSpace(it.Query))
		return tx.SysNotifSessionHandoffFmt(subject), "", title
	case agentproto.TurnItemSourceSessionMessage:
		subject := firstNonEmptyString(title, detail, strings.TrimSpace(it.Query))
		return tx.SysNotifSessionMessageFmt(subject), "", ""
	case agentproto.TurnItemSourceExtensionEvent:
		src := firstNonEmptyString(detail, "Extension")
		if title != "" {
			return tx.SysNotifExtensionEventFmt(src) + " · " + title, "", detail
		}
		return tx.SysNotifExtensionEventFmt(src), "", detail
	case agentproto.TurnItemSourceBotRoutine:
		return tx.SysNotifBotRoutineFmt(title), "", ""
	case agentproto.TurnItemSourceFlowWake:
		// The run by its name, and where it stands: the node it is at, or the
		// end it reached. Names that come with Kong show in the app's language.
		var at []string
		for _, name := range strings.Split(detail, ", ") {
			if name = strings.TrimSpace(name); name != "" {
				at = append(at, kit.FlowWord(tx, name))
			}
		}
		return tx.SysNotifFlowFmt(kit.FlowWord(tx, title)), strings.Join(at, ", "), ""
	case agentproto.TurnItemSourceRoomWake:
		// Who woke the member and what they said, or for Kong why, in the
		// person's words (docs/specs/hive.md 7.4). The room's rules and news
		// the turn got stay out of sight.
		_, who, text := kit.RoomWakeWords(tx, it.Cwd)
		return tx.RoomWakeLabelFmt(who, text), "", ""
	case agentproto.TurnItemSourceSchedulerRelay:
		if strings.EqualFold(detail, "goal") {
			return tx.SysNotifSchedulerGoal(), "", title
		}
	}
	if title == "" {
		return SubagentStatusLabel(tx, firstNonEmptyString(status, agentproto.SubagentStatusCompleted)), "", detail
	}
	return title, detail, detail
}

// SentTimeLabel is the time a notification shows for ms.
func (ctrl *Controller) SentTimeLabel(ms int64, now time.Time) string {
	if ctrl == nil || ms <= 0 {
		return ""
	}
	return ctrl.host.FormatSentTime(ms, now)
}

// RenderNotificationRow draws a system-initiated wake or event notification in the timeline.
func (ctrl *Controller) RenderNotificationRow(args NotificationRowArgs) {
	c := ui.Current()
	live.Show(func() bool { return ctrl != nil && args.Item() != nil }, func() {
		it := live.Of(args.Item)
		tones := args.Tones
		if live.Read(func() bool { return it().Source == agentproto.TurnItemSourceSubagentWake || len(it().Subagents) > 0 }) {
			ctrl.renderSubagentNotificationRow(args)
			return
		}
		tsMs := live.Of(func() int64 { return firstPositiveInt64(it().CompletedAtMs, it().StartedAtMs, it().SentAtMs) })
		timeLabel := live.Of(func() string {
			return ctrl.host.FormatSentTime(tsMs(), c.Now())
		})
		key := live.Of(func() string { return firstNonEmptyString(it().ItemKey, "notif") })
		if live.Read(func() bool { return len(it().SystemEvents) > 1 }) {
			ui.Column().Key("generic-notif-batch-"+key()).Style(s.Width(s.Fill), s.MinWidth(0), s.Radius(8), s.Padding(6, 10), s.Gap(5), s.Background(tones.CardBg.Alpha(0.45)), s.BorderWidth(0.5), s.BorderColor(tones.CardBorder)).Children(func() {
				for idx, ev := range live.Read(func() []agentproto.PendingSystemEvent { return it().SystemEvents }) {
					entryKey := live.Of(func() string { return key() + "-" + strconv.Itoa(idx) })
					entryItem := live.Of(func() *RenderItem {
						return &RenderItem{
							ItemKey: entryKey(),
							Source:  ev.Kind,
							Status:  firstNonEmptyString(ev.Status, agentproto.SubagentStatusCompleted),
							Text:    ev.Title,
							Query:   ev.SourceSessionID,
							Cwd:     ev.Detail,
							Output:  ev.Body,
						}
					})
					rowTime := live.Of(func() string {
						if idx == 0 {
							return timeLabel()
						}
						return ""
					})
					ctrl.renderSystemNotificationEntry(args, live.Read(entryKey), entryItem, rowTime, true)
				}
			})
			return
		}
		ctrl.renderSystemNotificationEntry(args, live.Read(key), it, timeLabel, false)
	})
}

func (ctrl *Controller) renderSystemNotificationEntry(

	args NotificationRowArgs,
	key string,
	it func() *RenderItem,
	timeLabel func() string,
	nested bool,
) {
	live.View(func() {
		p, tones, tx := args.Palette, args.Tones, args.Tx
		status := live.Of(func() string { return firstNonEmptyString(it().Status, agentproto.SubagentStatusCompleted) })
		label, badge, tooltip := live.Three(func() (string, string, string) { return SystemEventNotificationLabel(tx, it()) })
		bodyText := live.Of(func() string { return strings.TrimSpace(citation.PromptDisplayText(it().Output)) })
		linkedSessionID := live.Of(func() string { return strings.TrimSpace(it().Query) })
		canOpenSession := live.Of(func() bool { return linkedSessionID() != "" && args.OnOpenSession != nil })
		hasBody := live.Of(func() bool { return bodyText() != "" })

		docFont12 := live.Of(func() float32 {
			return ctrl.host.ScaledDocFont(kit.FontLabel)
		})
		docFont11 := live.Of(func() float32 {
			return ctrl.host.ScaledDocFont(kit.FontCaption)
		})
		expanded := live.Of(func() bool { return hasBody() && ctrl.notifExpanded != nil && ctrl.notifExpanded[key] })

		bgAlpha := float32(0.45)
		padY, padX, gap, radius := float32(6), float32(10), float32(6), float32(8)
		if nested {
			bgAlpha = 0.62
			padY, padX, gap, radius = 5, 8, 5, 7
		}
		col := ui.Column().Key("generic-notif-"+key).Style(s.Width(s.Fill), s.MinWidth(0), s.Radius(radius), s.Padding(padY, padX), s.Gap(gap), s.Background(tones.CardBg.Alpha(bgAlpha)), s.BorderWidth(0.5), s.BorderColor(tones.CardBorder))
		if live.Read(func() bool { return tooltip() != "" }) {
			col.Tooltip(live.Of(func() string { return cleanAgentLabel(tooltip()) }))
		}
		col.Children(func() {
			// A helpline note must read in full, so it wraps instead of truncating and
			// the status dot stays centered on its first line.
			wrapsLabel := live.Of(func() bool { return it().Source == agentproto.TurnItemSourceAnswerWellbeing })
			ui.Row().Key("generic-notif-hdr-"+key).Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(8), live.Style(func() s.Attr {
				if wrapsLabel() {
					return s.Align(s.Start)
				}
				return s.Align(s.Center)
			})).Children(func() {
				dot := kit.RenderStatusDot(6, live.Of(func() s.Color { return SubagentStatusTone(p, tones, status()) }))
				maxLines := live.Of(func() int {
					if wrapsLabel() {
						return 3
					}
					return 1
				})
				dot.Style(live.Style(func() s.Attr {
					if wrapsLabel() {
						return s.Margin(docFont12()*0.68-3, 0, 0, 0)
					}
					return s.Of()
				}))
				live.Show(func() bool { return strings.TrimSpace(label()) != "" }, func() {
					ctrl.host.RenderAgentMarkdown(AgentMarkdownOpts{
						BlockID: args.BlockID, Source: label, Tone: tones.Secondary, ToneOverride: true, MaxLines: maxLines,
					}).Style(s.Grow(1), s.Shrink(1), s.MinWidth(0))
				}, func() {
					ui.Box().Style(s.Grow(1), s.Shrink(1), s.MinWidth(0))
				})
				live.Show(func() bool { return badge() != "" }, func() {
					ui.Box().Style(s.Padding(1, 6), s.Radius(99), s.Background(p.Hover), s.NoShrink(true)).Children(func() {
						ui.Text(badge).Style(s.FontSize(docFont11), s.TextColor(tones.Tertiary), s.SingleLine(true))
					})
				})
				live.Show(canOpenSession, func() {
					openBtn := ui.ButtonBase().Key("notif-open-"+key).Style(s.Padding(2, 7), s.Radius(6), s.Background(p.Accent.Alpha(0.12)), s.NoShrink(true)).Label(tx.SysNotifOpenSession())
					openBtn.Children(func() {
						ui.Text(tx.SysNotifOpenSession()).Style(s.FontSize(docFont11), s.FontWeight(kit.WeightMedium), s.TextColor(p.Accent), s.SingleLine(true))
					})
					target := linkedSessionID
					onOpen := args.OnOpenSession
					openBtn.OnClick(func() {
						onOpen(target())
					})
				})
				live.Show(hasBody, func() {
					toggleLabel := live.Of(func() string {
						if expanded() {
							return tx.SysNotifHideDetails()
						}
						return tx.SysNotifShowDetails()
					})
					detBtn := ui.ButtonBase().Key("notif-det-"+key).Style(s.Padding(2, 6), s.Radius(6), s.Background(p.Hover), s.NoShrink(true)).Label(toggleLabel)
					detBtn.Children(func() {
						ui.Text(toggleLabel).Style(s.FontSize(docFont11), s.TextColor(tones.Secondary), s.SingleLine(true))
					})
					k := key
					detBtn.OnClick(func() {
						if ctrl.notifExpanded == nil {
							ctrl.notifExpanded = make(map[string]bool)
						}
						ctrl.notifExpanded[k] = !ctrl.notifExpanded[k]
					})
				})
				live.Show(func() bool { return timeLabel() != "" }, func() {
					ui.Text(timeLabel).Style(s.FontSize(docFont11), s.FontFeatures("tnum"), s.TextColor(tones.Tertiary), s.SingleLine(true), s.NoShrink(true))
				})
			})
			live.Show(expanded, func() {
				ui.Box().Key("notif-body-"+key).Style(s.Width(s.Fill), s.MinWidth(0), s.Padding(6, 8), s.Radius(6), s.Background(p.Canvas.Alpha(0.6)), s.BorderWidth(0.5), s.BorderColor(tones.CardBorder)).Children(func() {
					ctrl.host.RenderAgentMarkdown(AgentMarkdownOpts{
						MaxLines: live.Just(0), BlockID: args.BlockID, Source: bodyText, Tone: tones.Secondary, ToneOverride: true,
					})
				})
			})
		})
	})
}

// renderSubagentNotificationRow says that a helper is done, or waits, and what
// it said.
func (ctrl *Controller) renderSubagentNotificationRow(args NotificationRowArgs) {
	c := ui.Current()
	t, p, tones, tx, blockID := args.Theme, args.Palette, args.Tones, args.Tx, args.BlockID
	type note struct {
		subagentCardText
		target, key, card string
		face              string // the seed of its character
		at                int64
	}
	now := live.Memo(func() note {
		it := args.Item()
		meta, sess := ctrl.SubagentMetaForItem(it)
		v := ctrl.resolveSubagentRowView(SubagentRowArgs{Tx: tx, BlockID: blockID}, it, subagentRowIDs{})
		n := note{
			subagentCardText: v.subagentCardText,
			card:             firstNonEmptyString(it.ItemKey, it.ID),
			face:             firstNonEmptyString(kit.SubagentSeed(meta), it.ItemKey),
			at:               firstPositiveInt64(it.CompletedAtMs, it.StartedAtMs, meta.CompletedAtMs, it.SentAtMs),
		}
		if sess != nil {
			n.target, n.face = sess.ID, kit.HelperSeed(sess)
		}
		n.seed = ""
		n.key = "subagent-notif-" + firstNonEmptyString(it.ItemKey, n.target, "item")
		// The note says how the helper went as it was written.
		n.status = firstNonEmptyString(it.Status, meta.Status, agentproto.SubagentStatusCompleted)
		n.statusLabel = SubagentStatusLabel(tx, n.status)
		result := meta.Result
		if sess != nil && sess.ProviderSubagent != nil {
			result = firstNonEmptyString(result, sess.ProviderSubagent.Result)
		}
		n.prompt = citation.PromptDisplayText(n.prompt)
		n.result = citation.PromptDisplayText(firstNonEmptyString(it.Text, result))
		return n
	})
	failed := func() bool { return now().status == agentproto.SubagentStatusFailed }
	live.From(func() (ids struct{ target, key, card string }) {
		ids.target, ids.key, ids.card = now().target, now().key, now().card
		return ids
	}, func(ids struct{ target, key, card string }) {
		look := s.Of(s.Width(s.Fill), s.MinWidth(0), s.Radius(9), s.Padding(7, 10, 7, 9), s.Gap(9), s.Align(s.Center),
			s.Background(tones.CardBg.Alpha(0.55)), s.BorderWidth(0.5), s.BorderColor(live.Of(func() s.Color {
				if failed() {
					return p.Danger.Alpha(0.28)
				}
				return tones.CardBorder
			})))
		var row ui.Element
		if ids.target == "" {
			row = ui.Row().Key(ids.key).Style(look)
		} else {
			row = ui.ButtonBase().Key(ids.key).
				Style(look, s.Justify(s.Start), s.Hover(s.Background(p.Hover)), s.Pressed(s.Background(p.Pressed))).
				Label(live.Of(func() string { return cleanAgentLabel(now().title) + " · " + now().statusLabel })).
				Description(tx.AgentSubagentOpenHint()).
				OnClick(func() { ctrl.OpenSubagentPane(ids.target, blockID) })
		}
		over, down := kit.Over(row), kit.Down(row)
		small := live.Of(func() float32 { return ctrl.host.ScaledDocFont(kit.FontLabel) })
		row.Children(func() {
			live.From(func() string { return now().face }, func(seed string) {
				kit.RenderHelperFace(seed, func() string { return now().status }, 26)
			})
			ui.Column().Style(s.Grow(1), s.Shrink(1), s.MinWidth(0), s.Gap(1)).Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(6), s.Align(s.Center)).Children(func() {
					ctrl.agentLine(blockID, func() string { return now().title }, live.Just(p.Text))
					env := live.Of(func() string { return now().envLabel })
					live.Show(func() bool { return env() != "" }, func() {
						ui.Box().Style(s.Padding(1, 5), s.Radius(99), s.Background(p.Accent.Alpha(0.10)), s.BorderWidth(0.5), s.BorderColor(p.Accent.Alpha(0.24)), s.NoShrink(true)).
							Children(func() {
								ui.Text(env).Style(s.FontSize(kit.FontMicro), s.FontWeight(kit.WeightMedium), s.TextColor(p.Accent), s.SingleLine(true))
							})
					})
				})
				tone := live.Of(func() s.Color {
					if failed() {
						return p.Danger
					}
					return tones.Secondary
				})
				live.Show(func() bool { return strings.TrimSpace(now().result) != "" }, func() {
					ctrl.host.RenderAgentMarkdown(AgentMarkdownOpts{
						BlockID: blockID, Source: live.Of(func() string { return now().result }), Tone: live.Read(tone),
						ToneOverride: true, Preview: true, MaxLines: live.Just(1),
					})
				}, func() {
					ui.Text(live.Of(func() string { return now().statusLabel })).Style(s.FontSize(small), s.TextColor(tone), s.SingleLine(true), s.Ellipsis("…"), s.Width(s.Fill), s.MinWidth(0))
				})
			})
			ui.Row().Style(s.NoShrink(true), s.Gap(6), s.Align(s.Center)).Children(func() {
				live.Show(func() bool { return strings.TrimSpace(now().result) != "" }, func() {
					ui.Text(live.Of(func() string { return now().statusLabel })).Style(s.FontSize(small), s.SingleLine(true), s.NoShrink(true), s.TextColor(live.Of(func() s.Color {
						if failed() {
							return p.Danger
						}
						return tones.Tertiary
					})))
				})
				at := live.Of(func() string { return ctrl.host.FormatSentTime(now().at, c.Now()) })
				live.Show(func() bool { return at() != "" }, func() {
					ui.Text(at).Style(s.FontSize(small), s.FontFeatures("tnum"), s.TextColor(tones.Tertiary), s.SingleLine(true), s.NoShrink(true))
				})
				if ids.target != "" {
					ctrl.host.RenderTraceChevron(nil, live.Of(func() s.Color { return ctrl.host.TraceMetaColor(t.Dark, p, over() || down()) }))
				}
			})
		})
		ctrl.renderSubagentCard(row, subagentCardArgs{
			t: t, p: p, tones: tones, tx: tx, rowKey: ids.card, blockID: blockID,
			now:     func() subagentCardText { return now().subagentCardText },
			elapsed: ctrl.elapsedLabel(args.Item, live.Just(false)),
		})
	})
}
