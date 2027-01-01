package remotedesktop

import (
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// Speaking instead of typing: the words show as they are said, and then go to
// the computer with or without a return.

// rdTalkFinishWithin is how long the last words may take to be written down
// after the user is done.
const rdTalkFinishWithin = 4 * time.Second

type rdTalkSend uint8

const (
	rdTalkKeep rdTalkSend = iota
	rdTalkType
	rdTalkTypeAndReturn
)

type rdTalkState struct {
	listening Dictation
	// turn tells the news of this time from the news of an earlier one.
	turn   uint64
	words  string
	levels [6]float64
	// send is what happens with the words once they are complete.
	send    rdTalkSend
	problem DictationProblem
	// soundWasOn brings the computer's sound back afterwards.
	soundWasOn bool
	// h is how high the panel stands.
	h float32
}

func (t *rdTalkState) end() {
	if t.listening != nil {
		t.listening.Cancel()
	}
	turn, soundWasOn := t.turn+1, t.soundWasOn
	*t = rdTalkState{turn: turn, soundWasOn: soundWasOn}
}

func (r *Controller) startPhoneTalk(st *remoteDesktopState) {
	r.closeMobileSoftKeyboard(st)
	r.openPhonePanel(st, rdPhoneTalk)
	r.askTextField(st, 0)
	r.listenPhoneTalk(st)
}

func (r *Controller) listenPhoneTalk(st *remoteDesktopState) {
	talk := &st.phone.talk
	talk.end()
	turn, gen := talk.turn, st.gen
	if st.avDisplay.audioEnabled && st.svc != nil {
		// The microphone must not hear the computer.
		talk.soundWasOn = true
		_ = st.svc.SetAudioEnabled(false)
	}
	talk.listening = r.host.StartDictation(func(u DictationUpdate) {
		r.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
			if cur.phone.talk.turn == turn {
				r.phoneTalkNews(cur, u)
			}
		})
	})
}

func (r *Controller) phoneTalkNews(st *remoteDesktopState, u DictationUpdate) {
	talk := &st.phone.talk
	if u.Words != "" || u.Done {
		talk.words = strings.TrimSpace(u.Words)
	}
	copy(talk.levels[:], talk.levels[1:])
	talk.levels[len(talk.levels)-1] = u.Level
	if u.Problem != "" {
		talk.problem = u.Problem
		talk.listening = nil
		return
	}
	if u.Done {
		talk.listening = nil
		switch {
		case talk.send != rdTalkKeep:
			r.sendPhoneTalk(st)
		case talk.words == "":
			talk.problem = DictationFailed // it ended before anything was said
		}
	}
}

// finishPhoneTalk ends listening and sends the words when they are complete.
func (r *Controller) finishPhoneTalk(st *remoteDesktopState, send rdTalkSend) {
	talk := &st.phone.talk
	talk.send = send
	if talk.listening == nil {
		r.sendPhoneTalk(st)
		return
	}
	talk.listening.Finish()
	turn, gen := talk.turn, st.gen
	time.AfterFunc(rdTalkFinishWithin, func() {
		r.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
			if cur.phone.talk.turn == turn {
				r.sendPhoneTalk(cur) // what was heard so far
			}
		})
	})
}

func (r *Controller) sendPhoneTalk(st *remoteDesktopState) {
	words, send := st.phone.talk.words, st.phone.talk.send
	r.endPhoneTalk(st)
	if words == "" {
		return
	}
	r.remoteDesktopDispatchVirtualText(words)
	if send == rdTalkTypeAndReturn {
		r.remoteDesktopSendKeyTap("return")
	}
}

// endPhoneTalk closes the panel and gives the sound back.
func (r *Controller) endPhoneTalk(st *remoteDesktopState) {
	r.closePhonePanel(st)
	r.restorePhoneSound(st)
}

func (r *Controller) restorePhoneSound(st *remoteDesktopState) {
	if !st.phone.talk.soundWasOn || st.phone.panel == rdPhoneTalk {
		return
	}
	st.phone.talk.soundWasOn = false
	if st.svc != nil && st.avDisplay.audioEnabled && st.phase == remoteDesktopStreaming {
		_ = st.svc.SetAudioEnabled(true)
	}
}

func (r *Controller) renderPhoneTalk(st *remoteDesktopState, a rdPhoneArgs) {
	talk := &st.phone.talk
	panel := ui.Column().Key("rd-phone-talk").Style(s.Position(s.Absolute), s.Bottom(0), s.Gap(15), s.Align(s.Center), s.PaddingX(16), s.PaddingTop(16),
		s.PaddingBottom(func() float32 { return a.room().home + 14 }), s.Background(a.ch.barBg), s.BorderColor(a.ch.pillBorder), s.BorderWidth(0.5, 0, 0, 0),
		live.Style(func() s.Attr {
			if m := a.room(); m.sideways {
				return s.Of(s.Left(max(rdPhoneEndW, m.left)), s.Right(rdPhoneSideBarW+max(8, m.right)))
			}
			return s.Of(s.Left(0), s.Right(0))
		}))
	panel.Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.MaxWidth(520), s.Gap(15)).Children(func() {
			r.renderPhoneTalkHead(st, a)
			r.renderPhoneTalkWords(st, a)
			r.renderPhoneTalkButtons(st, a)
		})
	})
	ui.Watch(panel.Size().Get, func(at, _ ui.Size) {
		if talk.h != at.Height {
			talk.h = at.Height
			live.Changed()
		}
	})
	ui.Shortcut(0, ui.KeyEscape, func() { r.endPhoneTalk(st) })
}

func (r *Controller) renderPhoneTalkHead(st *remoteDesktopState, a rdPhoneArgs) {
	talk := &st.phone.talk
	ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
		live.Show(func() bool { return talk.problem == "" }, func() {
			ui.Row().Style(s.Height(20), s.Gap(3), s.Align(s.Center)).Children(func() {
				for i, shape := range [6]float32{0.5, 0.75, 1, 0.7, 0.9, 0.55} {
					ui.Box().Style(s.Width(3), s.Radius(1.5), s.Background(a.ch.accent), s.Height(live.Of(func() float32 {
						return 4 + 16*min(1, float32(talk.levels[i]))*shape
					})))
				}
			})
			ui.Text(a.tx.RemoteDesktopPhoneListening()).Style(s.FontSize(kit.FontBody), s.TextColor(a.ch.fgMuted), s.SingleLine(true))
		})
		ui.Box().Style(s.Grow(1))
		ui.ButtonBase().Key("rd-phone-talk-cancel").Label(a.tx.RemoteDesktopAppConfirmCancel()).Style(rdSize(30, 30), s.Radius(15), rdCenter(), s.Background(a.ch.pillBg)).
			OnClick(func() { r.endPhoneTalk(st) }).Children(func() { kit.CloseIcon.StandardView(a.ch.fgMuted) })
	})
}

func (r *Controller) renderPhoneTalkWords(st *remoteDesktopState, a rdPhoneArgs) {
	talk := &st.phone.talk
	ui.ScrollView().Key("rd-phone-talk-words").Style(s.Width(s.Fill), s.MaxHeight(190)).Children(func() {
		ui.Text(live.Of(func() string {
			switch {
			case talk.problem == DictationNoMicrophone:
				return a.tx.RemoteDesktopPhoneNoMicrophone()
			case talk.problem == DictationNoSpeech:
				return a.tx.RemoteDesktopPhoneNoSpeech()
			case talk.problem != "":
				return a.tx.RemoteDesktopPhoneTalkFailed()
			case talk.words == "":
				return a.tx.RemoteDesktopPhoneSaySomething()
			}
			return talk.words
		})).Style(s.FontSize(kit.FontDisplay), s.FontWeight(kit.WeightMedium), s.LineHeight(1.4), s.TextColor(a.ch.fgPrimary),
			s.When(live.Of(func() bool { return talk.problem == "" && talk.words == "" }), s.TextColor(a.ch.fgFaint)))
	})
}

func (r *Controller) renderPhoneTalkButtons(st *remoteDesktopState, a rdPhoneArgs) {
	talk := &st.phone.talk
	btn := func(key, label string, main bool, disabled func() bool, press func()) {
		look := s.Of(s.Background(a.ch.pillHover), rdInk(kit.FontHeading, kit.WeightStrong, a.ch.fgPrimary))
		if main {
			look = s.Of(s.Background(a.ch.accent), rdInk(kit.FontHeading, kit.WeightStrong, rdWhite))
		}
		ui.ButtonBase().Key(key).Label(label).Disabled(live.Of(disabled)).Style(s.Grow(1), s.Basis(0), s.Height(48), s.Radius(14), rdCenter(), look, s.Disabled(s.Opacity(0.225))).
			OnClick(func() {
				kit.PlayTouchHapticLight()
				press()
			}).Children(func() { rdLabel(label) })
	}
	ui.Row().Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
		live.From(func() DictationProblem { return talk.problem }, func(problem DictationProblem) {
			if problem != "" {
				btn("rd-phone-talk-again", a.tx.RemoteDesktopRetry(), false, live.Just(false), func() { r.listenPhoneTalk(st) })
				if problem == DictationNoMicrophone || problem == DictationNoSpeech {
					btn("rd-phone-talk-settings", a.tx.AgentVoiceOpenSettings(), true, live.Just(false), func() { r.host.OpenDictationSettings(problem) })
				}
				return
			}
			wait := func() bool { return talk.words == "" || talk.send != rdTalkKeep }
			btn("rd-phone-talk-type", a.tx.RemoteDesktopPhoneTypeOnly(), false, wait, func() { r.finishPhoneTalk(st, rdTalkType) })
			btn("rd-phone-talk-return", a.tx.RemoteDesktopPhoneTypeAndReturn(), true, wait, func() { r.finishPhoneTalk(st, rdTalkTypeAndReturn) })
		})
	})
}
