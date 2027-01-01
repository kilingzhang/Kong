package remotedesktop

import (
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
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
	at         ui.Handle
}

func (t *rdTalkState) end() {
	if t.listening != nil {
		t.listening.Cancel()
	}
	turn, soundWasOn := t.turn+1, t.soundWasOn
	*t = rdTalkState{turn: turn, soundWasOn: soundWasOn}
}

func (r *Controller) startPhoneTalk(c *ui.Context, st *remoteDesktopState) {
	r.closeMobileSoftKeyboard(c, st)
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

func (r *Controller) renderPhoneTalk(c *ui.Context, st *remoteDesktopState, a rdPhoneArgs) {
	talk := &st.phone.talk
	home := st.phone.homeLine
	left, right := float32(0), float32(0)
	if a.sideways {
		left, right = max(rdPhoneEndW, a.left), rdPhoneSideBarW+max(8, a.right)
	}
	ui.Column(c.Key("rd-phone-talk")).Bind(&talk.at).Absolute().Left(left).Right(right).Bottom(0).
		Padding(16, 16, home+14, 16).Gap(15).AlignItems(ui.Center).
		Background(a.ch.barBg).BorderWidth(0.5, 0, 0, 0).BorderColor(a.ch.pillBorder).Children(func() {
		ui.Column(c).FillWidth().MaxWidth(520).Gap(15).Children(func() {
			r.renderPhoneTalkHead(c, st, a)
			r.renderPhoneTalkWords(c, st, a)
			r.renderPhoneTalkButtons(c, st, a)
		})
	})
	c.OnShortcut(0, ui.KeyEscape, func() { r.endPhoneTalk(st) })
}

func (r *Controller) renderPhoneTalkHead(c *ui.Context, st *remoteDesktopState, a rdPhoneArgs) {
	talk := &st.phone.talk
	ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
		if talk.problem == "" {
			ui.Row(c).Height(20).Gap(3).AlignItems(ui.Center).Children(func() {
				shape := [6]float32{0.5, 0.75, 1, 0.7, 0.9, 0.55}
				for i, level := range talk.levels {
					h := 4 + 16*min(1, float32(level))*shape[i]
					ui.Box(c.Key("rd-phone-wave-"+itoa(uint64(i)))).Size(3, h).Radius(1.5).Background(a.ch.accent)
				}
			})
			ui.Text(c, a.tx.RemoteDesktopPhoneListening()).FontSize(kit.FontBody).TextColor(a.ch.fgMuted).SingleLine()
		}
		ui.Box(c).Grow(1)
		x := ui.ButtonBase(c.Key("rd-phone-talk-cancel")).Size(30, 30).Radius(15).Center().Background(a.ch.pillBg).Label(a.tx.RemoteDesktopAppConfirmCancel())
		x.Children(func() { kit.CloseIcon.StandardView(c, a.ch.fgMuted) })
		x.OnClick(func() { r.endPhoneTalk(st) })
	})
}

func (r *Controller) renderPhoneTalkWords(c *ui.Context, st *remoteDesktopState, a rdPhoneArgs) {
	talk := &st.phone.talk
	words, col := talk.words, a.ch.fgPrimary
	switch {
	case talk.problem == DictationNoMicrophone:
		words = a.tx.RemoteDesktopPhoneNoMicrophone()
	case talk.problem == DictationNoSpeech:
		words = a.tx.RemoteDesktopPhoneNoSpeech()
	case talk.problem != "":
		words = a.tx.RemoteDesktopPhoneTalkFailed()
	case words == "":
		words, col = a.tx.RemoteDesktopPhoneSaySomething(), a.ch.fgFaint
	}
	ui.Scroll(c.Key("rd-phone-talk-words")).FillWidth().MaxHeight(190).Children(func() {
		ui.Text(c, words).FontSize(kit.FontDisplay).FontWeight(kit.WeightMedium).LineHeight(1.4).TextColor(col)
	})
}

func (r *Controller) renderPhoneTalkButtons(c *ui.Context, st *remoteDesktopState, a rdPhoneArgs) {
	talk := &st.phone.talk
	btn := func(key, label string, main, disabled bool, onClick func()) {
		b := ui.ButtonBase(c.Key(key)).Grow(1).Basis(0).Height(48).Radius(14).Center().Label(label).Disabled(disabled)
		fg := a.ch.fgPrimary
		if main {
			b.Background(a.ch.accent)
			fg = ui.Hex("#FFFFFF")
		} else {
			b.Background(a.ch.pillHover)
		}
		if disabled {
			b.Opacity(0.45)
		}
		b.Children(func() {
			ui.Text(c, label).FontSize(kit.FontHeading).FontWeight(kit.WeightStrong).TextColor(fg).SingleLine()
		})
		b.OnClick(func() {
			kit.PlayTouchHapticLight(c)
			onClick()
		})
	}
	ui.Row(c).FillWidth().Gap(10).Children(func() {
		if talk.problem != "" {
			btn("rd-phone-talk-again", a.tx.RemoteDesktopRetry(), false, false, func() { r.listenPhoneTalk(st) })
			if talk.problem == DictationNoMicrophone || talk.problem == DictationNoSpeech {
				btn("rd-phone-talk-settings", a.tx.AgentVoiceOpenSettings(), true, false, func() { r.host.OpenDictationSettings(talk.problem) })
			}
			return
		}
		wait := talk.words == "" || talk.send != rdTalkKeep
		btn("rd-phone-talk-type", a.tx.RemoteDesktopPhoneTypeOnly(), false, wait, func() { r.finishPhoneTalk(st, rdTalkType) })
		btn("rd-phone-talk-return", a.tx.RemoteDesktopPhoneTypeAndReturn(), true, wait, func() { r.finishPhoneTalk(st, rdTalkTypeAndReturn) })
	})
}
