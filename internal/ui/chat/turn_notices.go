package chat

import (
	"slices"
	"strconv"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/client/gateway"
	"kong/internal/kongproto"
	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// AgentTurnSegment is a part of a turn as the chat shows it.
type AgentTurnSegment = agentchat.TurnSegment

// divider has what middle makes between two rules, so that it reads as a note
// on the chat rather than as something said in it. The rules are a full DIP
// high, as those of ui.Divider: a thinner one can snap away at 1x scale.
func (l look) divider(middle func()) {
	rule := func() {
		ui.Box().Style(s.Grow(1), s.MinWidth(12), s.Shrink(1), s.Height(1), s.Background(l.Tones.CardBorder))
	}
	ui.Row().Style(s.Gap(10)).Children(func() {
		rule()
		middle()
		rule()
	})
}

// dividerNote is a word of the app itself between two messages.
func (l look) dividerNote(text string) {
	l.divider(func() {
		ui.Text(text).Style(s.FontSize(kit.FontCaption), s.TextColor(l.Tones.Secondary), s.SingleLine(true), s.Shrink(1), s.MinWidth(0)).Selectable()
	})
}

// earlierMessages is the button over the first message that gets those before it.
func (cp chatPane) earlierMessages() {
	busy := live.Of(func() bool {
		pull := &cp.Sv.OlderPull
		return pull.StepsTurnID == "" && (pull.OlderBusy || pull.PendingOlder != nil)
	})
	label := live.Of(func() string {
		if busy() {
			return cp.Tx.AgentHistoryLoadingEarlier()
		}
		return cp.Tx.AgentHistoryLoadEarlier()
	})
	cp.divider(func() {
		btn := ui.ButtonBase().Label(label).Style(s.Height(kit.WorkspaceControlSize(24)), s.PaddingX(10), s.Radius(12), s.NoShrink(true))
		btn.Style(live.Style(func() s.Attr {
			if !busy() && kit.Over(btn)() {
				return s.Of(s.Background(cp.P.Hover), s.TextColor(cp.P.Text))
			}
			return s.TextColor(cp.Tones.Secondary)
		}))
		btn.Children(func() {
			ui.Text(label).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightMedium), s.SingleLine(true))
		}).OnClick(func() {
			switch {
			case busy():
			case cp.AgentOlderUnsupported(cp.sid(), cp.Sv):
				cp.Host.QueueToast("info", cp.Tx.AgentHistoryNeedsServerUpdate(), "")
			default:
				cp.agentLoadOlderSession(cp.sid())
			}
		})
	})
}

// connectionNotice is the one place over the message box that tells how the
// computer of the chat is reached. It cannot be closed, as that would hide why a
// message does not go out. told reports whether another notice says it already.
func (cp chatPane) connectionNotice(told func() bool) {
	cp.notice("connection-"+cp.Blk.ID, func() notice {
		if told != nil && told() {
			return notice{}
		}
		text, hint, refused := cp.connection()
		n := notice{Status: "warning", Text: strings.TrimSpace(text), Hint: hint, OneLine: true, Lasts: true}
		if refused {
			n.Status = "error"
		}
		return n
	})
}

// connection is what keeps the chat from its computer, or the agent there from
// its service.
func (cp chatPane) connection() (text, hint string, refused bool) {
	tx, serverID := cp.Tx, cp.paneChatServerID(cp.Blk)
	if serverID == gateway.LocalServerID {
		if cp.gwMgr.ServerConnectionLost() {
			return tx.AgentReconnectingGeneric(), "", false
		}
		if cp.gwMgr.ServerConnecting() {
			return tx.ChatHostConnectingBannerFmt(kit.FirstDisplayHostLabelOr(tx.DevicesUnnamed(), cp.gwMgr.ConnectServerLabel())), "", false
		}
	} else {
		device := kit.FirstDisplayHostLabelOr(tx.DevicesUnnamed(), cp.gwMgr.ServerLabel(serverID))
		switch conn, ok := cp.gwMgr.RemoteConnSnapshot(serverID); {
		case !ok:
			return tx.RemoteHostNotConnected(device), "", false
		case conn.Refused:
			return tx.DevicesNotYoursFmt(device), "", true
		case conn.Connected: // the agent may still be trying to reach its service
		case conn.Connecting:
			return tx.ChatHostConnectingBannerFmt(device), "", false
		case conn.Record.Disabled:
			return "", "", false
		default:
			return tx.RemoteHostNotConnected(device), "", false
		}
	}
	text, hint = formatAgentReconnectNotice(tx, cp.Sv)
	return text, hint, false
}

func formatAgentReconnectNotice(tx locales.Messages, sv *SessionView) (label, tooltip string) {
	if sv == nil || sv.Hydration.RetryNotice == "" {
		return "", ""
	}
	attempt, maxAttempts, detail, isReconnect := agentchat.ParseReconnectProgress(sv.Hydration.RetryNotice)
	if sv.Hydration.RetryAttempt > 0 {
		attempt = sv.Hydration.RetryAttempt
	}
	if sv.Hydration.RetryMax > 0 {
		maxAttempts = sv.Hydration.RetryMax
	}
	counted := attempt > 0 && maxAttempts > 0
	label = tx.AgentReconnectingGeneric()
	if counted {
		label = tx.AgentReconnectingProgressFmt(strconv.Itoa(attempt), strconv.Itoa(maxAttempts))
	}
	if !counted && !isReconnect {
		detail = sv.Hydration.RetryNotice
	}
	if detail != "" {
		tooltip = tx.AgentReconnectingDetailFmt(detail)
	}
	return label, tooltip
}

func isStaleSettledReconnectError(status, errMsg string) bool {
	if strings.TrimSpace(errMsg) == "" {
		return false
	}
	if status != "idle" && status != "completed" {
		return false
	}
	_, _, _, isReconnect := agentchat.ParseReconnectProgress(errMsg)
	return isReconnect
}

// chatLoads stands in for the messages of a chat while they are being read.
func (cp chatPane) chatLoads() {
	kit.ShowLoadingLate(ui.Column().Style(s.Padding(48, 16, 24, 16), s.Gap(10), s.Align(s.Center))).Children(func() {
		kit.RenderSessionLoadingSprite(cp.sid(), 20, cp.T.Dark, cp.P, kit.MotionContextDisabled())
		ui.Text(cp.Tx.AgentSessionLoading()).Style(s.FontSize(kit.FontBody), s.TextColor(cp.Tones.Secondary), s.TextAlign(s.Center))
	})
}

// turnError says why the last turn failed, and offers what can help.
func (cp chatPane) turnError() {
	sv := cp.Sv
	type problem struct {
		summary, link, resetsAt   string
		visible, retries, stacked bool
	}
	live.From(func() problem {
		if !sv.HasVisibleTurnError() {
			return problem{}
		}
		e := problem{visible: true, summary: agentchat.SummarizeTurnError(cp.Tx, sv.TurnError), resetsAt: strings.TrimSpace(sv.TurnErrorResetAt)}
		if sv.Hydration.HydrateError {
			e.summary = cp.Tx.AgentSessionLoadFailed()
			if len(sv.Items) > 0 {
				e.summary = cp.Tx.AgentSessionRefreshFailed()
			}
		}
		e.link, e.retries = kongproto.ValidateAntigravityVerificationURL(sv.TurnErrorActionURL), cp.agentCanRetryTurnError(cp.Blk, cp.sid(), sv)
		e.stacked = (e.link != "" || e.retries) && cp.noticesStack()
		return e
	}, func(e problem) {
		if !e.visible {
			return
		}
		box, colors := cp.noticeBox(kit.NoticeToneDanger, e.stacked)
		box.Style(s.Padding(7, 8, 7, 12), s.Gap(9), s.Radius(16))
		if e.stacked {
			box.Style(s.Gap(6))
		}
		level := func(row ui.Element) {
			if e.summary != "" {
				row.Style(s.Align(s.Start))
			}
		}
		says := func() {
			ui.Box().Style(s.NoShrink(true), s.PaddingTop(kit.MapBoolFloat(e.summary != "", 2, 0))).Children(func() {
				kit.RenderPillStatusGlyph(live.Just(kit.ResolvePillTone("error", cp.P)), cp.P)
			})
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(3)).Children(func() {
				main := s.Of(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightMedium), s.TextColor(colors.Text))
				detail := main
				if e.summary != "" {
					ui.Text(e.summary).Style(main, s.MinWidth(0))
					detail = s.Of(s.FontSize(kit.FontLabel), s.TextColor(cp.Tones.Secondary))
				}
				ui.Text(live.Of(func() string { return pathfmt.ShortenHomeInText(sv.TurnError) })).Style(detail, s.MinWidth(0))
				if at, err := time.Parse(time.RFC3339, e.resetsAt); err == nil {
					left := countdown(live.Just(at))
					live.Show(func() bool { return left() > 0 }, func() {
						ui.Text(live.Of(func() string { return cp.Tx.ClaudeRateLimitResetsInFmt(FormatAgentWorkDuration(left().Milliseconds())) })).
							Style(s.FontSize(kit.FontCaption), s.FontWeight(kit.WeightMedium), s.FontFeatures("tnum"), s.TextColor(cp.P.WarningOnContainer), s.SingleLine(true))
					})
				}
			})
		}
		acts := func() {
			if e.link != "" {
				cp.noticeButton("turn-error", noticeAction{Label: cp.Tx.AgentVerifyGoogleAccount(), Variant: kit.NoticeActionAccentTint, Out: true, Run: func() {
					sid, _ := kit.SplitServerEntityID(cp.sid())
					if sid == gateway.LocalServerID {
						sid = cp.Host.BlockWorkspaceServerIDByID(cp.Blk.ID)
					}
					cp.AgentOpenInternalURL(cp.Blk.ID, sid, e.link)
				}})
			}
			if e.retries {
				cp.noticeButton("turn-error", noticeAction{Label: cp.Tx.AgentRetryAction(), Run: func() { cp.agentRetryTurnError(cp.Blk.ID, cp.sid()) }})
			}
		}
		copied, say := kit.SaysBriefly(turnCopyShown)
		copies := func() {
			cp.copyAction(cp.Tx.AgentCopyError(), cp.Tx.AgentCopiedError(), func() string { return sv.TurnError }, copied, say)
		}
		shut := func() {
			kit.NoticeCloseButton(cp.P, cp.Tx.AgentDismissNotice(), cp.Tones.Secondary, sv.DismissTurnError)
		}
		if !e.stacked {
			level(box)
			box.Children(func() {
				says()
				acts()
				ui.Row().Style(s.Gap(4), s.NoShrink(true)).Children(func() {
					copies()
					shut()
				})
			})
			return
		}
		box.Children(func() {
			head := ui.Row().Style(s.MinWidth(0), s.Gap(8))
			level(head)
			head.Children(func() {
				says()
				shut()
			})
			cp.noticeActs(func() {
				acts()
				copies()
			})
		})
	})
}

// countdown tells how long it is until the time at tells: by the second in the
// last hour, and more rarely before.
func countdown(at func() time.Time) func() time.Duration {
	c := ui.Current()
	left := func() time.Duration { return at().Sub(c.Now()) }
	seen := func() bool { return !c.WindowHidden().Get() }
	near := live.Every(time.Second, func() bool { return seen() && left() > 0 && left() <= time.Hour })
	far := live.Every(15*time.Second, func() bool { return seen() && left() > time.Hour })
	return func() time.Duration {
		near()
		far()
		return left()
	}
}

func isClaudeRateLimitTurnError(msg string) bool {
	lower := strings.ToLower(strings.TrimSpace(msg))
	if lower == "" {
		return false
	}
	for _, needle := range []string{
		"rate limit",
		"rate_limit",
		"too many requests",
		"429",
		"cooling down",
		"hit your 5-hour limit",
		"hit your weekly limit",
		"usage limit",
	} {
		if strings.Contains(lower, needle) {
			return true
		}
	}
	return false
}

// claudePoolCooldownResetAt is when one of the accounts that the pane's model
// can use is free again, if all of them are used up now.
func (a *Controller) claudePoolCooldownResetAt(blk *kit.UIBlock, pv *PaneView, now time.Time) (time.Time, bool) {
	if a.effectivePaneEngine(blk, pv) != agentproto.EngineClaude {
		return time.Time{}, false
	}
	sid := a.paneExecutionServerID(blk, pv)
	snap, has := a.Host.UsageLimitSnapshot(sid)
	if !has || len(snap.Accounts) == 0 {
		return time.Time{}, false
	}
	effModel, _, _, _ := a.AgentResolvePaneTurnOptions(blk, pv)
	_, _, _, instID := a.agentResolvePaneClaudeExtras(blk, pv)
	st, _ := a.Host.ClaudeStatusForServer(sid)
	pool := claudeLoginAccounts(slices.DeleteFunc(snap.OwnAccounts(), func(acct kongproto.ProviderAccountLimits) bool {
		return acct.Driver != kongproto.ProviderClaude
	}), instID, st)
	if len(pool) == 0 {
		return time.Time{}, false
	}
	resetAt, err := time.Parse(time.RFC3339, kongproto.HubPoolResetAt(pool, effModel, now))
	return resetAt, err == nil && resetAt.After(now)
}

// claudeCoolsDown says how long Claude's accounts stay used up, unless the error
// of the turn counts that down.
func (cp chatPane) claudeCoolsDown() {
	c := ui.Current()
	until := live.Memo(func() time.Time {
		if cp.Sv != nil && cp.Sv.TurnError != "" && strings.TrimSpace(cp.Sv.TurnErrorResetAt) != "" {
			return time.Time{}
		}
		at, ok := cp.claudePoolCooldownResetAt(cp.Blk, cp.Pv, c.Now())
		if !ok {
			return time.Time{}
		}
		return at
	})
	live.Sync(func() {
		if until().IsZero() && cp.engine() == agentproto.EngineClaude && cp.Sv != nil && cp.Sv.HasVisibleTurnError() && isClaudeRateLimitTurnError(cp.Sv.TurnError) {
			cp.Host.EnsureUsageLimitsForServer(cp.paneExecutionServerID(cp.Blk, cp.Pv))
		}
	})
	left := countdown(until)
	cp.notice("claude-cooldown-"+cp.Blk.ID, func() notice {
		rem := left()
		if until().IsZero() || rem <= 0 {
			return notice{}
		}
		return notice{Status: "warning", Text: cp.Tx.ClaudePoolCooldownFmt(FormatAgentWorkDuration(rem.Milliseconds())), About: strconv.FormatInt(until().UnixMilli(), 10)}
	})
}
