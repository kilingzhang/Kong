package chat

import (
	"math"
	"slices"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	voiceui "kong/internal/ui/chat/voice"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// What is added to a message: its files, pictures and sounds, the recording of
// a sound, and what there is to say about them.

// attachment is the chip of a file that goes with the message.
type attachment struct {
	composer
	media      agentproto.MediaInput
	key, label string
}

// attachedMedia are the files that the text does not name itself.
func (b composer) attachedMedia() []agentproto.MediaInput {
	media, _ := AgentFilterMediaNotInPrompt(b.Pv.Draft, b.Pv.Media, b.Pv.Attachments)
	return media
}

func mediaKey(m agentproto.MediaInput) string {
	key, _ := AgentMediaDedupKey(m)
	return key
}

// attached are the chips of the files over the text.
func (b composer) attached() {
	media := live.Memo(b.attachedMedia)
	live.Show(func() bool { return len(media()) > 0 }, func() {
		ui.Row().Key("composer-attachments-"+b.Blk.ID).Style(s.Width(s.Fill), s.Wrap(true), s.Gap(6)).Children(func() {
			live.Each(media, mediaKey, func(key string, now func() agentproto.MediaInput) {
				live.From(now, func(m agentproto.MediaInput) {
					one := attachment{b, m, key, AgentMediaDisplayName(b.Tx, m)}
					switch m.Kind {
					case agentproto.MediaKindLocalImage, agentproto.MediaKindImage:
						one.picture()
					case agentproto.MediaKindLocalAudio, agentproto.MediaKindAudio:
						one.sound()
					default:
						one.file()
					}
				})
			})
		})
	})
}

// chip is the frame around what an attachment shows, with the button that takes
// it away at its end.
func (at attachment) chip(high, padLeft, gap float32, inside func()) {
	ui.Row().Key("composer-att").Style(s.Height(high), s.Padding(0, 5, 0, padLeft), s.Radius(8), s.Gap(gap),
		s.Background(at.surf().SegmentTrackBg), s.BorderWidth(.5), s.BorderColor(at.surf().PopoverBorder)).Children(func() {
		inside()
		at.button(18, 4, at.Tx.AgentRemoveAttachment(), kit.CloseIcon, at.Tones.Tertiary).OnClick(func() { at.agentRemoveMediaByKey(at.Blk.ID, at.key) })
	})
}

func (at attachment) button(size, radius float32, label string, icon kit.IconRef, ink s.Color) ui.Element {
	btn := ui.ButtonBase().Label(label+" "+at.label).Tooltip(label).Style(s.Width(size), s.Height(size), s.Radius(radius), s.NoShrink(true), at.lights())
	btn.Children(func() { icon.StandardView(ink) })
	return btn
}

func (at attachment) lights() s.Attr {
	return s.Of(kit.Hovered(s.Background(at.surf().RowHover)), s.Pressed(s.Background(at.P.Pressed)))
}

// name is the part of a chip that opens the file.
func (at attachment) name(high, radius float32, can func() bool, open func()) ui.Element {
	return ui.ButtonBase().Label(at.label).Disabled(func() bool { return !can() }).Tooltip(func() string {
		if can() {
			return at.Tx.AgentPreviewFileTooltip(at.label)
		}
		return ""
	}).OnClick(open).Style(s.Height(high), s.Radius(radius), s.Grow(1), s.MinWidth(0), s.Justify(s.Start), at.lights())
}

func (at attachment) words(most float32) {
	ui.Text(at.label).Style(s.FontSize(kit.FontLabel), s.TextColor(at.P.Text), s.MaxWidth(most), s.SingleLine(true))
}

func (at attachment) picture() {
	id, m, tones := at.Blk.ID, at.media, at.Tones
	now := live.Memo(func() pictureNow {
		return pictureOf(at.Host.ToolCards().LoadImageThumbForBlock(id, AgentMediaItemSource(m)))
	})
	opens := func() bool { return m.Path != "" || AgentMediaIsHTTPURL(m.URL) || now().OK && now().Src != nil }
	place := func() (int, []agentproto.MediaInput) {
		all := at.attachedMedia()
		return slices.IndexFunc(all, func(one agentproto.MediaInput) bool { return mediaKey(one) == at.key }), all
	}
	high, thumb, edit := float32(34), float32(24), float32(20)
	if kit.UsesTouchControls() {
		high, thumb, edit = 42, 28, 30
	}
	at.chip(high, 4, 6, func() {
		at.name(high-8, 6, opens, func() {
			i, all := place()
			at.Host.PreviewComposerMedia(id, at.Root, i, m, at.label, all)
		}).Style(s.PaddingRight(4), s.Gap(6)).Children(func() {
			live.Show(func() bool { return now().Src != nil }, func() {
				ui.Image(func() ui.ImageSource { return now().Src }).Fit(ui.Cover).Style(s.Width(thumb), s.Height(thumb), s.Radius(5), s.NoShrink(true))
			}, func() {
				ui.Row().Style(s.Width(thumb), s.Height(thumb), s.Radius(5), s.Justify(s.Center), s.NoShrink(true), s.Background(tones.CardBg), s.BorderWidth(.5), s.BorderColor(tones.CardBorder)).
					Children(func() { kit.AgentVisionIcon.StandardView(tones.Secondary) })
			})
			at.words(150)
		})
		live.Show(opens, func() {
			at.button(edit, 6, at.Tx.AgentImageEdit(), kit.WSEditIcon, tones.Secondary).OnClick(func() {
				i, _ := place()
				at.Host.Media().OpenEditorForComposer(id, i, m, at.label)
			})
		})
	})
}

func (at attachment) sound() {
	m, voice, tx, accent := at.media, at.Host.Voice(), at.Tx, at.P.Accent
	source, server := AgentMediaItemSource(m), at.Host.BlockWorkspaceServerIDByID(at.Blk.ID)
	now := live.Memo(func() soundNow { return at.soundOf(server, m) })
	tick := live.Every(75*time.Millisecond, func() bool { return now().playing && !ui.Current().WindowHidden().Get() })
	high, side := float32(30), float32(20)
	if kit.UsesTouchControls() {
		high, side = 40, 28
	}
	at.chip(high, 5, 6, func() {
		say := live.Of(func() string {
			switch {
			case now().loading:
				return tx.FilePreviewLoading()
			case now().playing:
				return tx.AgentAudioStop()
			}
			return tx.AgentAudioPlay()
		})
		play := ui.ButtonBase().Label(say).Tooltip(say).Disabled(func() bool { return source == "" || now().loading }).
			OnClick(func() { voice.ToggleAudioPlaybackForServer(server, source) }).
			Style(s.Width(side), s.Height(side), s.Radius(side/2), s.NoShrink(true), s.Background(accent.Alpha(.14)),
				kit.Hovered(s.Background(accent.Alpha(.22))), s.Pressed(s.Background(accent.Alpha(.28))))
		play.Children(func() {
			live.From(func() kit.IconRef {
				switch {
				case now().loading:
					return kit.StatusWorkingIcon
				case now().playing:
					return kit.PauseIcon
				}
				return kit.PlayIcon
			}, func(icon kit.IconRef) { icon.StandardView(accent) })
		})
		kit.AudioWaveIcon.StandardView(at.Tones.Secondary).Style(s.NoShrink(true))
		opens := m.Path != "" || AgentMediaIsHTTPURL(m.URL) || strings.HasPrefix(strings.ToLower(strings.TrimSpace(m.URL)), "data:audio/")
		at.name(22, 4, live.Just(opens), func() { at.Host.PreviewMedia(at.Blk.ID, at.Root, m, at.label) }).Style(s.PaddingX(3)).Children(func() { at.words(150) })
		live.Show(func() bool { return now().length > 0 || now().active }, func() {
			ui.Text(func() string {
				length := kit.FormatAudioClock(now().length)
				if !now().active || now().length <= 0 {
					return length
				}
				tick()
				_, _, pos, _, _ := voice.AudioPlaybackState(now().source)
				return kit.FormatAudioClock(pos) + "/" + length
			}).Style(s.FontSize(kit.FontCaption), s.FontFeatures("tnum"), s.TextColor(at.Tones.Tertiary), s.SingleLine(true), s.NoShrink(true))
		})
	})
}

func (at attachment) file() {
	m := at.media
	at.chip(28, 6, 5, func() {
		at.name(22, 5, live.Just(m.Path != "" || AgentMediaIsHTTPURL(m.URL)), func() { at.Host.PreviewMedia(at.Blk.ID, at.Root, m, at.label) }).
			Style(s.PaddingX(3), s.Gap(5)).Children(func() {
			kit.AgentPaperclipIcon.StandardView(at.Tones.Secondary).Style(s.NoShrink(true))
			at.words(160)
		})
	})
}

// ---- What there is to say about a sound and a picture ----

func (b composer) boxNotices() {
	b.Host.Voice().RenderComposerDictationError(voiceui.DictationErrorArgs{Palette: b.P, Surf: b.surf(), Tx: b.Tx, BlockID: b.Blk.ID})
	mic, sound, sight := kit.MicIcon, kit.AudioWaveIcon, kit.AgentVisionIcon
	b.notice("voice-denied-"+b.Blk.ID, func() notice {
		tx, st := b.Tx, &b.Pv.TriggerUI
		text := st.MicDeniedMsg
		if st.MicDenied {
			if text = tx.AgentVoiceMicDenied(); st.MicDeniedMsg != "" {
				text += " — " + st.MicDeniedMsg
			}
		}
		return notice{
			Status: "warning", Text: text, Sign: signIcon, Icon: &mic, Inside: true, Stacked: b.noticesStack(),
			Actions: []noticeAction{{Label: tx.AgentVoiceOpenSettings(), Variant: kit.NoticeActionWarningTint, Run: b.Host.Voice().OpenMicSettings}},
			Forget:  func() { st.MicDenied, st.MicDeniedMsg = false, "" },
		}
	})
	b.notice("modality-"+b.Blk.ID, func() notice {
		n, tx, pv := b.now, b.Tx, b.Pv
		lacks := b.AgentDraftUnsupportedModalityForEngine(n.Server, n.Agent, pv, n.Model)
		if lacks == "" {
			return notice{}
		}
		word, icon := tx.AgentModalityImageWord(), &sight
		if lacks == "audio" {
			word, icon = tx.AgentModalityAudioWord(), &sound
		}
		says := notice{
			Status: "warning", Text: tx.AgentModalityMismatch(b.Host.ModelDisplayLabelForEngine(tx, n.Server, n.Agent, n.Model), word),
			About: strings.Join([]string{n.Server, n.Agent, n.Model, lacks}, " "), Sign: signIcon, Icon: icon, Inside: true,
		}
		if best, ok := b.agentFindBestModelWithModalityForEngine(n.Server, n.Agent, n.Model, lacks); ok {
			says.Stacked = b.noticesStack()
			says.Actions = []noticeAction{{Label: tx.AgentModalitySwitchModel(), Variant: kit.NoticeActionWarningTint, Run: func() {
				b.agentApplyModelOverrideForEngine(tx, n.Server, n.Agent, pv, best.Model)
				b.AgentRememberComposerSelection(b.Blk, pv)
				b.agentSyncSessionSelectionIfEligible(b.Blk, pv)
			}}}
		}
		return says
	})
}

// ---- A recording ----

// stillWave is the shape of a voice where nothing may move.
var stillWave = [18]float32{.28, .45, .36, .62, .50, .72, .40, .58, .48, .68, .38, .55, .44, .64, .42, .52, .34, .26}

// recordingBar is what the buttons under the text make way for while a sound is
// recorded: how long it is, how loud, and what ends it.
func (b composer) recordingBar(high func() float32) {
	p, tones, tx, voice, id, still := b.P, b.Tones, b.Tx, b.Host.Voice(), b.Blk.ID, kit.MotionContextDisabled()
	kit.RenderPixelStateDot(8, p.Danger, p.Danger.Mix(s.Hex("#ffffff"), .35), true, still).Style(s.NoShrink(true))
	now := live.Every(250*time.Millisecond, func() bool { return !ui.Current().WindowHidden().Get() })
	ui.Text(func() string { return kit.FormatAudioClock(voice.VoiceElapsed(id, now())) }).
		Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightMedium), s.FontFeatures("tnum"), s.TextColor(p.Text), s.SingleLine(true), s.NoShrink(true))
	ui.Box().Key("voice-wave").Label(tx.AgentVoiceRecording()).Tooltip(tx.AgentVoiceRecording()).Style(s.Grow(1), s.Basis(0), s.MinWidth(24), s.Height(20)).
		Draw(func(pt *ui.Painter, r ui.Rect) {
			levels := stillWave[:]
			if !still {
				all := voice.VoiceLevelsAt(id, pt.Now())
				levels = all[max(0, len(all)-len(stillWave)):]
				pt.RepaintAfter(voiceui.SampleInterval)
			}
			b.wave(pt, r, levels, !still)
		})
	act := func(key, label string, fill, ink s.Color) ui.Element {
		size := live.Of(func() float32 {
			if !kit.UsesTouchControls() {
				return 26
			}
			return max(26, min(high()-4, 32))
		})
		btn := ui.ButtonBase().Key(key+id).KeepFocus().Label(label).Tooltip(label).Style(s.Height(size), s.NoShrink(true), s.Background(fill))
		if kit.UsesTouchControls() {
			btn.Style(s.PaddingX(12), s.Radius(func() float32 { return size() / 2 }))
		} else {
			btn.Style(s.PaddingX(10), s.Radius(7))
		}
		kit.ApplyTouchPressScale(btn, .95, still)
		btn.Children(func() {
			ui.Text(label).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightMedium), s.TextColor(ink), s.SingleLine(true))
		})
		return btn
	}
	cancel := act("voice-cancel-", tx.AgentVoiceCancel(), p.SurfaceRaised, tones.Secondary).
		Style(s.BorderWidth(.5), s.BorderColor(tones.CardBorder), kit.Hovered(s.Background(b.surf().RowHover)), s.Pressed(s.Background(p.Pressed)))
	kit.BindTouchClick(cancel, func() {
		kit.PlayTouchHapticLight()
		voice.CancelVoiceRecord(id)
	})
	done := act("voice-done-", tx.AgentVoiceDone(), p.Accent, p.AccentOnSolid).
		Style(kit.Hovered(s.Background(p.Accent.Alpha(.92))), s.Pressed(s.Background(p.Accent.Alpha(.85))))
	kit.BindTouchClick(done, func() {
		kit.PlayTouchHapticMedium()
		voice.FinishVoiceRecord(id)
	})
}

// wave draws how loud the voice was, lit where it was loud.
func (b composer) wave(pt *ui.Painter, r ui.Rect, levels []float32, lit bool) {
	if r.W <= 2 || r.H <= 2 {
		return
	}
	const gap = float32(2)
	whole := func(v float32) float32 { return float32(math.Round(float64(v))) }
	primary, _, tertiary := kit.PixelAccents(b.T.Dark, b.P)
	bars := float32(len(levels))
	w := max(1.5, min(3.5, (r.W-(bars-1)*gap)/bars))
	left, mid := r.X+max(0, (r.W-bars*w-(bars-1)*gap)/2), r.Y+r.H/2
	for i, level := range levels {
		loud := max(.08, min(1, level))
		high := 2 * max(1, whole((3+loud*(r.H-4))/2))
		x, y := whole(left+float32(i)*(w+gap)), whole(mid-high/2)
		if x+w > r.X+r.W {
			return
		}
		if lit && loud > .45 {
			kit.DrawHD2DGlow(pt, x+w/2, mid, max(8, high*.72), primary.Mix(b.P.Danger, .55), kit.MapBoolFloat(b.T.Dark, .28, .16))
		}
		pt.Fill(ui.Rect{X: x, Y: y, W: w, H: high}, b.P.Danger.Mix(primary, .32).Alpha(.84), 0)
		if loud > .35 && high >= 6 {
			end := tertiary.Mix(s.Hex("#ffffff"), .32)
			pt.Fill(ui.Rect{X: x, Y: y, W: w, H: 2}, end, 0)
			pt.Fill(ui.Rect{X: x, Y: y + high - 2, W: w, H: 2}, end, 0)
		}
	}
}
