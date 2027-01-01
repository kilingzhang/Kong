package approvals

import (
	"slices"
	"strconv"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/labelmotion"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// docked is the look of a card over the message box.
func (cd card) docked() s.Attr {
	return s.Of(s.Width(s.Fill), s.MinWidth(0), s.Radius(16), s.Background(cd.surf.PopoverBg),
		s.BorderWidth(0.75), s.BorderColor(cd.tones.CardBorder), s.Shadow(s.BoxShadow{Y: 4, Blur: 18, Color: s.RGBA(0, 0, 0, .07)}))
}

// at is which question shows.
func (cd card) at() int { return max(0, min(cd.draft().questionIdx(), len(cd.req.Questions)-1)) }

// questions is what the agent asks to know, one question at a time.
func (cd card) questions() {
	title := cd.tx.AgentAskingQuestions(len(cd.req.Questions))
	box := ui.Column().Key("questions-"+cd.req.ID).Focusable().Role(ui.RoleRegion).Label(title).
		Style(cd.docked(), s.Gap(2), s.Padding(8, 6, 10, 6))
	at := live.Of(cd.at)
	box.Children(func() {
		cd.questionsHead(title, at)
		cd.st.turned = 0
		live.From(at, func(at int) {
			ui.Column().Key(at).Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(2)).Children(func() { cd.question(at, float32(cd.st.turned)*10) })
		})
		cd.translationFailed()
		cd.questionsFoot(at)
	})
	cd.keys(box, func() { cd.next(false) }, func() { cd.answer(agentproto.RequestDecision{Action: "cancel"}) })
}

// ready tells that the question shown is answered, or need not be.
func (cd card) ready() bool {
	q, d := cd.req.Questions[cd.at()], cd.draft()
	return q.Optional || len(d.answersFor(q.ID)) > 0 || d.otherSelected(q.ID) && strings.TrimSpace(d.otherText(q.ID)) != ""
}

// next goes on to the next question, or sends the answers after the last one.
// skip has the agent go on without any.
func (cd card) next(skip bool) {
	if cd.busy() {
		return
	}
	cd.st.keepQuestion()
	if skip {
		cd.answer(agentproto.RequestDecision{Action: "cancel"})
		return
	}
	if !cd.ready() {
		return
	}
	d, at := cd.draft(), cd.at()
	q := cd.req.Questions[at]
	if !q.IsSecret && d.otherSelected(q.ID) {
		raw := d.otherText(q.ID)
		if cd.host.TrySideChatFromOther(cd.tx, cd.blockID, raw, func() {
			if d.otherText(q.ID) == raw {
				d.deleteOtherText(q.ID)
			}
		}) {
			return
		}
	}
	if at < len(cd.req.Questions)-1 {
		cd.turnTo(1)
		return
	}
	answers := BuildUserInputAnswers(cd.req, d)
	cd.host.RecordAnsweredUserInput(cd.pane(), cd.req, answers, ui.Current().Now())
	cd.allow(agentproto.RequestDecision{Action: "accept", Answers: answers})
}

func (cd card) questionsHead(title string, at func() int) {
	ui.Row().Style(s.Width(s.Fill), s.MinHeight(32), s.Padding(4, 8), s.Gap(6), s.Align(s.Center), s.MinWidth(0)).Children(func() {
		kit.InfoIcon.StandardView(cd.tones.Secondary).Style(s.NoShrink(true))
		ui.Text(title).Style(s.FontSize(kit.FontReading), s.TextColor(cd.p.Text), s.Grow(1), s.Shrink(1), s.MinWidth(0), s.SingleLine(true), s.Ellipsis("…"))
		cd.translationState()
		cd.helper()
		live.Show(func() bool { return len(cd.req.Questions[at()].Options) > 1 }, func() { cd.severalAnswers(at) })
		if n := len(cd.req.Questions); n > 1 {
			cd.turn(cd.tx.AgentReqPrev(), 180, -1, func() bool { return at() == 0 })
			kit.ApplyNumericRollTransition(ui.Text(func() string { return cd.tx.AgentReqQueueBadge(at()+1, n) }).
				Style(s.FontSize(kit.FontLabel), s.TextColor(cd.tones.Secondary), s.FontFeatures("tnum"), s.SingleLine(true), s.NoShrink(true)))
			cd.turn(cd.tx.AgentReqNext(), 0, 1, func() bool { return at() == n-1 })
		}
	})
}

// severalAnswers switches between one answer to a question and several.
func (cd card) severalAnswers(at func() int) {
	height := float32(20)
	if kit.UsesTouchControls() {
		height = 34
	}
	multi := live.Of(func() bool { return QuestionMultiSelect(cd.draft(), cd.req.Questions[at()]) })
	pill := ui.ButtonBase().Label(cd.tx.AgentMultiSelect()).Disabled(live.Of(cd.busy)).OnClick(func() {
		kit.PlayTouchHapticSelection()
		d, q, several := cd.draft(), cd.req.Questions[at()], !multi()
		d.setMultiSelect(q.ID, several)
		if now := d.answersFor(q.ID); !several && len(now) > 1 {
			d.setAnswers(q.ID, now[:1])
		}
		cd.st.keepQuestion()
	}).Style(s.Height(height), s.Padding(0, 10), s.Radius(height/2), s.Align(s.Center), s.Justify(s.Center),
		s.When(multi, s.Background(cd.p.Accent.Alpha(0.16)), s.BorderWidth(0.5), s.BorderColor(cd.p.Accent.Alpha(0.42))),
		s.When(func() bool { return !multi() }, kit.Hovered(s.Background(cd.p.Hover)), s.Pressed(s.Background(cd.p.Pressed))))
	kit.ApplyTouchPressScale(pill, 0.95, false)
	pill.Children(func() {
		ui.Text(cd.tx.AgentMultiSelect()).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightMedium), s.SingleLine(true),
			s.TextColor(cd.tones.Secondary), s.When(multi, s.TextColor(cd.p.Accent)))
	})
}

// turn is a button to the question before or after the one shown.
func (cd card) turn(label string, degrees float32, by int, end func() bool) {
	size := float32(20)
	if kit.UsesTouchControls() {
		size = 36
	}
	btn := ui.ButtonBase().Label(label).Disabled(live.Of(func() bool { return cd.busy() || end() })).OnClick(func() {
		kit.PlayTouchHapticSelection()
		cd.turnTo(by)
	}).Style(s.Width(size), s.Height(size), s.Radius(7), s.Align(s.Center), s.Justify(s.Center), cd.quiet())
	kit.ApplyTouchPressScale(btn, 0.92, false)
	btn.Children(func() { kit.RenderDisclosureChevron(12, 1, degrees, cd.tones.Secondary) })
}

// quiet is the look of a button that shows only under the pointer.
func (cd card) quiet() s.Attr {
	return s.Of(kit.Hovered(s.Background(cd.p.Hover)), s.Pressed(s.Background(cd.p.Pressed)))
}

// question is the at-th question with its answers. It comes in from the side
// from, where another one gave way to it.
func (cd card) question(at int, from float32) {
	q := cd.req.Questions[at]
	comes := func(el ui.Element) {
		if from != 0 && !kit.MotionContextDisabled() {
			el.Style(ui.Animate(&ui.Transition{Animation: ui.Animation{Duration: 200 * time.Millisecond, Ease: labelmotion.MorphEase}, Pose: true, Opacity: true}),
				s.Enter(s.X(from), s.Opacity(0)))
		}
	}
	scroll := &ui.ScrollState{}
	ui.Box().Style(s.Width(s.Fill), s.MinWidth(0)).Children(func() {
		ui.ScrollView().TrackScroll(scroll).ScrollbarAxes(false, true).ScrollbarStyle(kit.AgentReqScrollbarStyle(cd.tones)).
			Style(s.Width(s.Fill), s.MinWidth(0), live.Style(func() s.Attr { return s.MaxHeight(cd.optionsRoom()) })).
			Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(3)).Children(func() {
					cd.asked(at, q, comes)
					for i := range q.Options {
						comes(cd.option(at, q, i))
					}
				})
			})
		// More options below the fold fade out at the bottom edge; a touch scroll
		// bar stays hidden until the list moves.
		ui.Show(func() bool { return scroll.MaxY() > 1 && scroll.Y() < scroll.MaxY()-1 }, func() {
			ui.Box().IgnoreInput(true).Style(s.Position(s.Absolute), s.Left(0), s.Right(0), s.Bottom(0), s.Height(28)).Draw(func(pt *ui.Painter, r ui.Rect) {
				pt.FillGradient(r, ui.LinearGradient{Angle: 180, Stops: []ui.GradientStop{{Color: cd.surf.PopoverBg.Alpha(0)}, {Color: cd.surf.PopoverBg, At: 1}}}, 0)
			})
		})
	})
	// Outside the scroll area, so long option lists never hide it.
	if q.AllowsTypedAnswer() {
		comes(cd.ownAnswer(q))
	}
}

// optionsRoom is how high the options may get. A docked phone composer gives
// them about a third of the usable height, so a typical three or four options
// show without scrolling; the keyboard takes that room back.
func (cd card) optionsRoom() float32 {
	vp := cd.host.Viewport()
	switch {
	case !vp.DockedComposer || !vp.IsCompactOrShort():
		return 240
	case vp.KeyboardOpen:
		return 120
	}
	return max(160, min(300, vp.UsableH*0.34))
}

func (cd card) asked(at int, q agentproto.PendingQuestion, comes func(ui.Element)) {
	what := live.Of(func() said { _, question := cd.view().question(at, q); return question })
	if strings.TrimSpace(q.Question) == "" && !q.Optional {
		return
	}
	box := ui.Column().Style(s.Width(s.Fill), s.Padding(2, 8), s.MinWidth(0))
	comes(box)
	box.Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center), s.Wrap(true), s.MinWidth(0)).Children(func() {
			live.From(func() string { return what().Words }, func(words string) {
				if words == "" {
					return
				}
				if md, ok := cd.renderAgentMarkdown(AgentMarkdownOpts{BlockID: cd.blockID, Source: words, Style: AgentMarkdownChatStyle}); ok {
					md.Style(s.Grow(1), s.Shrink(1), s.MinWidth(0))
				} else {
					ui.Text(words).Style(s.FontSize(kit.FontReading), s.TextColor(cd.p.Text), s.Shrink(1), s.MinWidth(0))
				}
			})
			if q.Optional {
				kit.AgentReqPillBadge(cd.p.SurfaceSubtle, cd.tones.CardBorder, cd.tones.Secondary, cd.tx.AgentReqOptionalBadge(), false)
			}
		})
		cd.rail(textLook{Rail: AgentMarkdownChatStyle, Over: 4}, what)
	})
}

// option is answer i of question q.
func (cd card) option(at int, q agentproto.PendingQuestion, i int) ui.Element {
	opt, p, tones := q.Options[i], cd.p, cd.tones
	multi := live.Of(func() bool { return QuestionMultiSelect(cd.draft(), q) })
	picked := live.Of(func() bool {
		d := cd.draft()
		return slices.Contains(d.answersFor(q.ID), opt.Label) && (QuestionMultiSelect(d, q) || !d.otherSelected(q.ID))
	})
	label := live.Of(func() said { words, _ := cd.view().option(at, q, i); return words })
	about := live.Of(func() said { _, words := cd.view().option(at, q, i); return words })
	height := touchSize(28)
	mods := ui.Modifiers(0)
	row := ui.ButtonBase().Label(func() string { return cleanAgentLabel(label().Words) }).Disabled(live.Of(cd.busy)).
		OnPointer(func(ev ui.PointerEvent) { mods = ev.Mods }).
		OnClick(func() {
			kit.PlayTouchHapticSelection()
			cd.pick(q, at, i, mods&ui.Cmd != 0)
			mods = 0
		}).
		Style(s.Width(s.Fill), s.Padding(6, 10, 6, 8), s.Radius(10), s.Gap(8), s.Align(s.Center), s.Justify(s.Start), s.MinWidth(0),
			s.MinHeight(height), s.When(multi, s.MinHeight(max(height, 32))),
			s.When(picked, s.Background(p.Hover), s.BorderWidth(0.75), s.BorderColor(tones.CardBorder)), cd.quiet())
	kit.ApplyTouchPressScale(row, 0.98, false)
	row.Children(func() {
		live.Show(multi, func() {
			ui.Box().Style(s.Width(16), s.Height(16), s.Radius(3), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
				s.When(picked, s.Background(p.Accent)),
				s.When(func() bool { return !picked() }, s.BorderWidth(1), s.BorderColor(tones.Tertiary.Alpha(0.55)))).Children(func() {
				live.Show(picked, func() { kit.CheckIcon.StandardView(p.AccentOnSolid) })
			})
		}, func() {
			ui.Box().Style(s.Width(18), s.Height(18), s.Radius(4), s.Background(tones.CardBorder), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
				ui.Text(strconv.Itoa(i+1)).Style(s.Font(cd.mono), s.FontSize(kit.FontLabel), s.TextColor(tones.Secondary), s.SingleLine(true))
			})
		})
		ui.Column().Style(s.Grow(1), s.Shrink(1), s.MinWidth(0), s.Gap(2)).Children(func() {
			live.From(picked, func(picked bool) {
				tone := tones.Secondary
				if picked {
					tone = p.Text
				}
				cd.text(textLook{Style: AgentMarkdownChatStyle, Rail: AgentMarkdownCardStyle, Tone: tone, Size: 14, Lines: 3}, label)
			})
			if strings.TrimSpace(opt.Description) != "" {
				cd.text(textLook{Style: AgentMarkdownCardStyle, Rail: AgentMarkdownCardStyle, Tone: tones.Tertiary, Size: 12, Lines: 2}, about)
			}
			if look := strings.TrimSpace(opt.Preview); look != "" {
				ui.Box().Style(s.Width(s.Fill), s.Padding(4, 7), s.Margin(2, 0, 0, 0), s.Radius(6), s.Background(p.SurfaceSubtle),
					s.BorderWidth(0.5), s.BorderColor(tones.CardBorder)).Children(func() {
					ui.Text(look).Style(s.Font(cd.mono), s.FontSize(kit.FontCaption), s.TextColor(tones.Secondary),
						s.Width(s.Fill), s.MinWidth(0), s.MaxLines(4), s.Ellipsis("…"))
				})
			}
		})
	})
	return row
}

// ownAnswer is the field for an answer in the user's own words.
func (cd card) ownAnswer(q agentproto.PendingQuestion) ui.Element {
	p, tones := cd.p, cd.tones
	multi := live.Of(func() bool { return QuestionMultiSelect(cd.draft(), q) })
	picked := live.Of(func() bool { return cd.draft().otherSelected(q.ID) })
	text := live.Copy(func() string { return cd.draft().otherText(q.ID) })
	// write keeps what is in the field, which makes it the answer.
	write := func() {
		d, words := cd.draft(), text.Peek()
		d.setOtherText(q.ID, words)
		if strings.TrimSpace(words) != "" {
			d.setOtherSelected(q.ID, true)
			if !QuestionMultiSelect(d, q) {
				d.setAnswers(q.ID, nil)
			}
		}
	}
	icon, hint := kit.AgentSquarePenIcon, cd.tx.AgentOtherAnswer()
	if q.IsSecret {
		hint = cd.tx.AgentReqSecretPlaceholder()
		if len(q.Options) == 0 {
			icon = kit.AgentShieldReadIcon
		}
	}
	return ui.Row().Style(s.Width(s.Fill), s.MinHeight(28), s.Padding(4, 10, 4, 8), s.Radius(10), s.Gap(8), s.Align(s.Center), s.MinWidth(0),
		s.When(multi, s.MinHeight(32)),
		s.When(picked, s.Background(p.Hover), s.BorderWidth(0.75), s.BorderColor(tones.CardBorder)), s.Hover(s.Background(p.Hover))).
		Children(func() {
			// Same width as the checkbox or number badge it sits under.
			ui.Box().Style(s.Width(18), s.Height(18), s.When(multi, s.Width(16), s.Height(16)), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).
				Children(func() { icon.StandardView(tones.Secondary) })
			in := ui.TextInputBase(text).Placeholder(hint).OnSubmit(func() {
				write()
				cd.next(false)
			})
			if q.IsSecret {
				in.Password(true)
			}
			in.OnChange(func() {
				write()
				cd.draft().clearTranslationError(cd.req.ID)
			}).Label(hint).Style(s.Grow(1), s.MinWidth(0), s.FontSize(kit.FontReading), s.TextColor(p.Text), s.PlaceholderColor(tones.Tertiary))
			cd.st.other = in
		})
}

func (cd card) questionsFoot(at func() int) {
	height := touchSize(28)
	off := live.Of(func() bool { return cd.busy() || !cd.ready() })
	last := live.Of(func() bool { return at() == len(cd.req.Questions)-1 })
	go_ := func() string {
		if last() {
			return cd.tx.AgentSubmit()
		}
		return cd.tx.AgentContinue()
	}
	ui.Row().Style(s.Width(s.Fill), s.Padding(4, 8, 0, 8), s.Gap(6), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Wrap(true), s.MinWidth(0)).Children(func() {
		skip := ui.ButtonBase().Label(cd.tx.AgentSkip()).Disabled(live.Of(cd.busy)).OnClick(func() {
			kit.PlayTouchHapticLight()
			cd.next(true)
		}).Style(s.MinHeight(height), s.Padding(0, 12), s.Radius(8), s.Align(s.Center), s.Justify(s.Center), cd.quiet(), s.Disabled(s.Opacity(0.25)))
		kit.ApplyTouchPressScale(skip, 0.95, false)
		skip.Children(func() {
			ui.Text(cd.tx.AgentSkip()).Style(s.FontSize(kit.FontReading), s.TextColor(cd.tones.Secondary), s.SingleLine(true))
		})

		primary := ui.ButtonBase().Label(go_).Disabled(off).OnClick(func() {
			kit.PlayTouchHapticSuccess()
			cd.next(false)
		}).Style(s.MinHeight(height), s.Padding(0, 14), s.Radius(8), s.Gap(5), s.Align(s.Center), s.Justify(s.Center),
			s.Background(cd.p.Accent), s.Pressed(s.Background(cd.p.Accent.Alpha(0.84))), s.Disabled(s.Opacity(0.25)))
		kit.ApplyTouchPressScale(primary, 0.95, false)
		cd.isPrimary(primary)
		primary.Children(func() {
			ui.Text(go_).Style(s.FontSize(kit.FontReading), s.FontWeight(kit.WeightStrong), s.TextColor(cd.p.AccentOnSolid), s.SingleLine(true))
			cd.returnKey()
		})
	})
}

// translationFailed tells that the user's words could not be translated for the
// agent, and has them sent again or as they are.
func (cd card) translationFailed() {
	live.From(func() string {
		if !cd.open() {
			return ""
		}
		return cd.draft().translationErrorFor(cd.req.ID)
	}, func(why string) {
		if why == "" {
			return
		}
		p, tones, tx := cd.p, cd.tones, cd.tx
		button := func(label string, col s.Color, weight int, do func(), look ...s.Attr) ui.Element {
			return ui.ButtonBase().Label(label).OnClick(do).
				Style(s.Height(24), s.Padding(0, 9), s.Radius(6), s.Align(s.Center), s.Justify(s.Center)).Style(look...).Children(func() {
				ui.Text(label).Style(s.FontSize(kit.FontLabel), s.FontWeight(s.Weight(weight)), s.TextColor(col), s.SingleLine(true))
			})
		}
		ui.Row().Style(s.Width(s.Fill), s.Padding(6, 10), s.Margin(2, 8), s.Radius(8), s.Gap(8), s.Align(s.Center), s.Wrap(true), s.MinWidth(0),
			s.Background(p.Danger.Alpha(0.10)), s.BorderWidth(0.5), s.BorderColor(p.Danger.Alpha(0.32))).Children(func() {
			ui.Text(tx.ChatTransInputFailedFmt(why)).Style(s.FontSize(kit.FontLabel), s.TextColor(p.Danger),
				s.Grow(1), s.Shrink(1), s.MinWidth(140), s.MaxLines(2), s.Ellipsis("…"))
			ui.Row().Style(s.Gap(6), s.Align(s.Center), s.NoShrink(true)).Children(func() {
				button(tx.ChatTransRetry(), p.AccentOnSolid, kit.WeightMedium, func() { cd.sendAgain(false) }, s.Background(p.Accent)).Disabled(live.Of(cd.busy))
				button(tx.ChatTransSkipAndSend(), p.Text, kit.WeightMedium, func() { cd.sendAgain(true) },
					s.Background(p.SurfaceSubtle), s.BorderWidth(0.5), s.BorderColor(tones.CardBorder), s.Hover(s.Background(p.Hover))).Disabled(live.Of(cd.busy))
				button(tx.AgentDismissNotice(), tones.Secondary, 400, func() { cd.draft().clearTranslationError(cd.req.ID) },
					s.Padding(0, 8), s.Hover(s.Background(p.Hover)))
			})
		})
	})
}
