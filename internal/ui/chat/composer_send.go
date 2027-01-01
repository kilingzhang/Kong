package chat

import (
	"math"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	companionui "kong/internal/ui/chat/companion"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// What sends the message: Send, Continue, Start, Stop, and the buttons for a
// message that Kong suggests.

// written reports whether there is something to send.
func (b composer) written() bool { return agentHasSendableContent(b.Pv) }

// hasChatMenu reports whether the box has the menu of the chat, as on a phone
// while the user does not type.
func (b composer) hasChatMenu() bool {
	return !b.takesOver() && !b.Bot && !b.now.View.KeyboardOpen && b.Host.PhoneChatMenu(b.Blk) != nil
}

// chatMenuButton is the button for what can be done with the chat. It has the
// place of Send while there is nothing to send, and stands beside it otherwise.
func (b composer) chatMenuButton(place string, size func() float32) {
	label := b.Tx.LayoutPaneActions()
	btn := ui.ButtonBase().Key("composer-chat-menu-"+place+b.Blk.ID).Label(label).Tooltip(label).Group().
		Style(s.Width(size), s.Height(size), s.Radius(func() float32 { return size() / 2 }), s.NoShrink(true))
	btn.Children(func() {
		side := func() float32 { return min(size(), 36) }
		circle := ui.Row().Style(s.Width(side), s.Height(side), s.Radius(func() float32 { return side() / 2 }), s.Justify(s.Center))
		if !kit.HasTouchPointer() {
			circle.Style(s.GroupHover(s.Background(b.surf().RowHover)))
		}
		circle.Style(s.GroupPressed(s.Background(b.P.Pressed)))
		kit.ApplyTouchPressScaleTarget(btn, circle, .9, kit.MotionContextDisabled())
		circle.Children(func() { (kit.IconRef{Symbol: "ellipsis"}).StandardView(b.Tones.Secondary) })
	})
	if attach := b.Host.PhoneChatMenu(b.Blk); attach != nil {
		attach(b.P, btn)
	}
}

// sendState is what the button that sends does now.
type sendState struct {
	// resumes has it go on with a turn that stopped, or with what waits.
	resumes, ready bool
	label, tip     string
}

func (b composer) sendState() sendState {
	n, pv, sv, tx := b.now, b.Pv, b.Sv, b.Tx
	hint := agentComposerSubmitHint()
	_, aside := companionui.ParseSideChatCommand(pv.Draft)
	blocked := n.Blocked != "" && !aside
	to := sendState{label: tx.AgentSend(), tip: tx.AgentSend() + hint}
	if n.Hive.on {
		to.ready = b.hiveReady(pv.Draft)
		return to
	}
	if n.Flow.on {
		to.ready, to.label, to.tip = b.flowReady(pv.Draft) && !blocked, tx.FlowStart(), tx.FlowStart()+hint
		if blocked {
			to.tip = n.Blocked
		}
		return to
	}
	resumes, turn := false, false
	if !b.Draft {
		resumes, turn, _ = b.AgentSessionResumeState(b.Blk, sv)
	}
	if !resumes || b.written() && !n.Paused {
		to.ready = b.written() && !pv.Creating.CreatingSession && !blocked && !n.Paused
		if blocked {
			to.tip = n.Blocked
		}
		return to
	}
	to.resumes, to.label = true, tx.AgentContinue()
	to.ready = (n.Paused || !blocked) && !pv.Creating.CreatingSession &&
		(sv == nil || !sv.Hydration.Hydrating && sv.RewindInFlight == 0 && len(sv.Sched.QueueOpInFlight) == 0)
	switch {
	case n.Paused:
		to.tip = tx.ResourceLimitResume()
	case blocked:
		to.tip = n.Blocked
	case turn:
		to.tip = tx.AgentContinueTooltip()
	default:
		to.tip = tx.AgentResumeQueueTooltip()
	}
	return to
}

// primaryAction draws what sends the message, as high as size. Beside it are
// the menu of the chat, and where the row has room the suggestion's buttons.
func (b composer) primaryAction(size func() float32, suggests bool) {
	live.Show(func() bool { return b.hasChatMenu() && (b.written() || b.now.Running) }, func() { b.chatMenuButton("beside-", size) })
	live.Show(func() bool { return b.now.Running && !b.takesOver() }, func() { b.whileRunning(size) }, func() {
		if suggests {
			live.Show(b.suggests, func() { b.suggestionChips(size) })
		}
		state := live.Of(b.sendState)
		live.Show(func() bool { return b.hasChatMenu() && !b.written() && !state().resumes }, func() { b.chatMenuButton("", size) }, func() {
			b.sendButton(size, state)
		})
	})
}

func (b composer) whileRunning(size func() float32) {
	live.From(size, func(high float32) {
		runningActions{
			look: b.look, Blk: b.Blk, Pv: b.Pv, Size: live.Just(high),
			Written: b.written, Wordless: func() bool { return b.row().wordless }, Fire: b.sendAs,
		}.render()
	})
}

func (b composer) sendButton(size func() float32, state func() sendState) {
	p, surf, still := b.P, b.surf(), kit.MotionContextDisabled()
	ready := live.Of(func() bool { return state().ready })
	btn := ui.ButtonBase().Key("composer-send-"+b.Blk.ID).Group().
		Label(live.Of(func() string { return state().label })).Tooltip(live.Of(func() string { return state().tip })).
		Disabled(func() bool { return !ready() }).
		Style(s.Width(size), s.Height(size), s.Radius(func() float32 { return size() / 2 }), s.NoShrink(true))
	shown := func() float32 {
		if kit.UsesTouchControls() {
			return min(size(), 36)
		}
		return size()
	}
	glass := b.Host.Material() == 0
	btn.Children(func() {
		lands := ui.Box().PassThrough(true)
		lands.Children(func() {
			circle := ui.Row().Style(s.Width(shown), s.Height(shown), s.Radius(func() float32 { return shown() / 2 }), s.Justify(s.Center),
				live.Style(func() s.Attr {
					if ready() {
						return s.Of(s.Background(p.Accent), s.Shadow(s.BoxShadow{Y: 1, Color: s.RGBA(255, 255, 255, .28), Inset: true}))
					}
					if glass {
						return s.Of(s.Background(surf.SendDisabledBg), s.BorderWidth(.5), s.BorderColor(b.Tones.CardBorder))
					}
					return s.Background(surf.SendDisabledBg)
				}),
				s.When(ready, s.GroupHover(s.Background(p.Accent.Alpha(.92))), s.GroupPressed(s.Background(p.Accent.Alpha(.85)))))
			kit.ApplyInteractivePressScaleTarget(btn, circle, .94, .92, still)
			if !still {
				circle.Style(ui.Animate(&ui.Transition{Animation: ui.Animation{Duration: 150 * time.Millisecond, Ease: kit.MotionEaseOut}, Colors: true}))
			}
			ink := live.Of(func() s.Color {
				if ready() {
					return p.AccentOnSolid
				}
				return surf.SendDisabledFg
			})
			circle.Children(func() {
				kit.SwappingIcon(func() bool { return state().resumes },
					func() { kit.AgentSendIcon.StandardView(ink) }, func() { kit.PlayIcon.StandardView(ink).Style(s.X(.5)) })
			})
		})
		if !still {
			at := b.justSent(210*time.Millisecond, kit.MotionEaseBackOut)
			lands.Style(s.Scale(func() float32 { return .93 + .07*at.Get() }))
		}
	})
	kit.BindTouchClick(btn, func() {
		to := b.sendState()
		if !to.ready {
			return
		}
		kit.PlayTouchHapticMedium()
		switch {
		case to.resumes:
			b.noteSend()
			b.agentResumeSession(b.Blk.ID, b.Tx.AgentContinuePrompt())
		case !b.Pv.TransUI.Busy || b.takesOver():
			b.send(b.Pv.Draft)
		}
	})
}

// ---- The pill of a chat with a Bot ----

// pillAction is the one button at the end of the pill: the microphone until
// there is something to send, and Stop while the Bot works.
func (b composer) pillAction(size func() float32) {
	sends := func() bool { return b.written() && !b.Pv.Creating.CreatingSession }
	live.Show(func() bool { return b.now.Running }, func() {
		live.Show(sends, func() {
			b.pillCircle(pillCircle{key: "composer-send-", label: b.Tx.AgentSend(), icon: kit.AgentSendIcon, fill: b.P.Accent, tone: b.P.AccentOnSolid}, size, func() {
				if !b.Pv.TransUI.Busy {
					b.sendAs(b.Pv.Draft, true)
				}
			})
		}, func() {
			b.pillCircle(pillCircle{key: "composer-stop-", label: b.Tx.AgentStop(), icon: kit.AgentStopIcon, fill: b.P.Text.Alpha(.09), tone: b.P.Text}, size, func() {
				b.AgentRequestStopTurn(b.sid())
			})
		})
	}, func() {
		// Writing anything else replaces the suggestion, so it needs no button
		// to put it away.
		live.Show(b.suggests, func() { b.acceptButton(size, func() float32 { return suggestionChipHeight(size()) }) })
		// A turn that failed has its own Retry in the chat.
		live.Show(func() bool { return b.composerRecords() && !sends() }, func() { b.voiceButton(size, true) }, func() { b.primaryAction(size, false) })
	})
}

// pillCircle is a round button at the end of the pill.
type pillCircle struct {
	key, label string
	icon       kit.IconRef
	fill, tone s.Color
}

func (b composer) pillCircle(o pillCircle, size func() float32, run func()) {
	still := kit.MotionContextDisabled()
	btn := ui.ButtonBase().Key(o.key+b.Blk.ID).Label(o.label).Tooltip(o.label).KeepFocus().Group().
		Style(s.Width(size), s.Height(size), s.Radius(func() float32 { return size() / 2 }), s.NoShrink(true))
	kit.FadeIn(btn, still)
	kit.ApplyTouchPressScale(btn, .94, still)
	btn.Children(func() {
		side := func() float32 { return min(size(), 36) }
		circle := ui.Row().Style(s.Width(side), s.Height(side), s.Radius(func() float32 { return side() / 2 }), s.Justify(s.Center), s.Background(o.fill))
		if !kit.HasTouchPointer() {
			circle.Style(s.GroupHover(s.Background(o.fill.Mix(b.P.Text, .08))))
		}
		circle.Style(s.GroupPressed(s.Background(o.fill.Mix(b.P.Text, .16))))
		circle.Children(func() { o.icon.StandardView(o.tone) })
	})
	kit.BindTouchClick(btn, func() {
		kit.PlayTouchHapticMedium()
		run()
	})
}

// ---- The message that Kong suggests ----

// suggests reports whether the box offers a message that can be taken now.
func (b composer) suggests() bool { return b.now.Suggestion != "" && !b.pops() }

func (b composer) suggestionChips(size func() float32) {
	chip := func() float32 { return suggestionChipHeight(size()) }
	b.acceptButton(chip, chip)
	if !kit.UsesTouchControls() {
		return
	}
	offered := func() bool { return b.Sv != nil && b.Sv.PromptSuggestion != nil && b.sid() != "" }
	live.Show(offered, func() {
		btn := b.toolButton("composer-dismiss-suggestion-", b.Tx.NotifDismiss, live.Of(chip), 0).
			Style(s.Background(b.P.SurfaceSubtle), s.BorderWidth(.5), s.BorderColor(b.Tones.CardBorder))
		btn.Children(func() { kit.CloseIcon.StandardView(b.Tones.Secondary) })
		kit.BindTouchClick(btn, func() {
			kit.PlayTouchHapticLight()
			if offered() {
				b.agentDismissPromptSuggestion(b.sid(), b.Sv.PromptSuggestion.TurnID)
			}
		})
	})
}

// acceptButton takes the suggestion into the field. It is reach tall for a
// finger, and looks as tall as chip.
func (b composer) acceptButton(reach, chip func() float32) {
	p, surf, tx, still := b.P, b.surf(), b.Tx, kit.MotionContextDisabled()
	type pill struct {
		padX, size       float32
		bg, border, text s.Color
		label            string
	}
	look := pill{7, kit.FontCaption, surf.SegmentTrackBg, b.Tones.CardBorder, b.Tones.Secondary, tx.AgentPromptSuggestionTabPill()}
	radius := func() float32 { return 6 }
	if kit.UsesTouchControls() {
		look = pill{composerSuggestionPadX, kit.FontLabel, p.Accent.Alpha(.11), p.Accent.Alpha(.24), p.Accent, tx.AgentPromptSuggestionTouchPill()}
		radius = func() float32 { return chip() / 2 }
	}
	btn := ui.ButtonBase().Key("composer-accept-suggestion-"+b.Blk.ID).Group().Label(tx.AgentPromptSuggestionAcceptAction()).
		Style(s.Height(live.Of(func() float32 { return max(chip(), reach()) })), s.Radius(live.Of(radius)), s.NoShrink(true))
	if !kit.UsesTouchControls() {
		btn.Tooltip(tx.AgentPromptSuggestionAcceptHint())
	}
	kit.ApplyTouchPressScale(btn, .96, still)
	wordless := live.Of(func() bool { return b.row().wordless })
	btn.Children(func() {
		box := ui.Row().Style(s.Height(live.Of(chip)), s.MinWidth(live.Of(chip)), s.PaddingX(look.padX), s.When(wordless, s.PaddingX(0)), s.Radius(live.Of(radius)), s.Justify(s.Center), s.NoShrink(true),
			s.BorderWidth(.75), s.BorderColor(look.border), s.Background(look.bg))
		if !kit.HasTouchPointer() {
			box.Style(s.GroupHover(s.Background(surf.RowHover)))
		}
		box.Style(s.GroupPressed(s.Background(p.Pressed)))
		kit.ApplyHoverColorTransition(box)
		box.Children(func() {
			live.Show(wordless, func() { kit.CheckIcon.StandardView(look.text) }, func() {
				ui.Text(look.label).Style(s.FontSize(look.size), s.FontWeight(kit.WeightMedium), s.TextColor(look.text), s.SingleLine(true))
			})
		})
	})
	kit.BindTouchClick(btn, func() {
		kit.PlayTouchHapticSelection()
		b.Pv.TriggerUI.PendingTextReplace = &AgentPendingReplace{Start: 0, End: math.MaxInt, Text: b.now.Suggestion}
		b.Pv.FocusComposer()
	})
}
