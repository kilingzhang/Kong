package chat

import (
	"strings"
	"unicode/utf8"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	voiceui "kong/internal/ui/chat/voice"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// The buttons under the text of the message box: what can be added on the left,
// and what sends the message on the right.

// toolbar is the row of them. While the user speaks it is what the recording
// needs.
func (b composer) toolbar() {
	high := live.Of(func() float32 { return b.now.Bar })
	row := ui.Row().Key("composer-bar-"+b.Blk.ID).Style(s.Width(s.Fill), s.MinWidth(0), s.NoShrink(true), s.Overflow(s.Clip), s.Gap(composerRowGap()),
		s.Height(func() float32 { return max(1, high()*b.unfolded()) }))
	if b.docks {
		row.Style(s.Opacity(func() float32 { return opensUp(b.unfolded()) }))
	}
	row.Children(func() {
		room := kit.Space()
		b.row = b.composerFits(func() float32 { return room().Width }, b.toolbarIcons)
		b.orSpoken(high, func() { b.toolbarButtons(high) })
	})
}

// orSpoken draws buttons, or while the user speaks what the recording needs.
func (b composer) orSpoken(high func() float32, buttons func()) {
	live.From(b.spoken, func(how spoken) {
		switch how {
		case dictates:
			b.Host.Voice().RenderMobileDictationToolbar(voiceui.ToolbarArgs{
				Palette: b.P, Surf: b.surf(), Tones: b.Tones, Tx: b.Tx, BlockID: b.Blk.ID, BarHeight: high,
			})
		case records:
			b.recordingBar(high)
		default:
			buttons()
		}
	})
}

// spoken is how the user speaks to the box.
type spoken uint8

const (
	writes spoken = iota
	dictates
	records
)

func (b composer) spoken() spoken {
	switch voice := b.Host.Voice(); {
	case voice.IsDictating(b.Blk.ID):
		return dictates
	case voice.VoiceIsRecording(b.Blk.ID):
		return records
	}
	return writes
}

// offersVoice reports whether the row has a microphone. On a computer that
// records a file to attach, which a hive does not take.
func (b composer) offersVoice() bool {
	return b.composerRecords() && (!b.now.Hive.on || !b.Host.IsDesktopPlatform())
}

// offersHeight reports whether the row has the button that opens the box of a
// phone wide. The menu of the chat has its room before something is written.
func (b composer) offersHeight() bool {
	draft := b.Pv.Draft
	return b.docks && (b.Pv.CompFocus.ComposerExpanded ||
		!b.hasChatMenu() && (strings.Count(draft, "\n") >= 2 || utf8.RuneCountInString(draft) >= 72))
}

// toolbarIcons is how many buttons the row holds besides those that fitRow
// counts.
func (b composer) toolbarIcons() int {
	icons := 2
	if b.now.Hive.on {
		icons = 0
	}
	for _, more := range []bool{b.offersHeight(), b.offersVoice(), b.now.Short} {
		if more {
			icons++
		}
	}
	return icons
}

func (b composer) toolbarButtons(high func() float32) {
	size := live.Of(func() float32 { return b.now.Icon })
	live.Show(func() bool { return b.now.Hive.on }, b.hiveNoFiles, func() {
		if kit.UsesTouchControls() {
			b.plusButton(size)
		}
		live.Show(func() bool { return !b.row().attachAway }, func() { b.attachButton(size, false) })
	})
	live.Show(b.offersHeight, func() { b.heightButton(size) })
	live.Show(func() bool { return b.offersVoice() && !b.row().voiceAway }, func() { b.voiceButton(size, false) })
	roomy := b.composerRoomy()
	if roomy {
		b.hiveToggle()
		b.flowToggle()
	}
	live.Show(func() bool { return b.now.Hive.on }, func() { b.hiveBox(b.Host.HiveStart().RenderHiveWays) })
	ui.Box().Style(s.Grow(1), s.MinWidth(0))
	if !roomy {
		// A phone has no room for the buttons a hive does not use, so what
		// is on the left moves. Here the toggle stays under the finger.
		// A Workflow that is on has the room of the hive's button, or its
		// name would be cut away.
		live.Show(func() bool { return !b.row().startersAway }, func() {
			b.flowToggle()
			live.Show(func() bool { return !b.now.Flow.on }, b.hiveToggle)
		})
	}
	live.Show(func() bool { return b.now.Short }, func() {
		hide := b.toolButton("composer-dismiss-kb-", b.Tx.AgentHideKeyboard, size, 8).Style(s.Background(b.P.SurfaceSubtle))
		hide.Children(func() { kit.RenderDisclosureChevron(12, 1, 90, b.Tones.Secondary) })
		kit.BindTouchClick(hide, func() {
			kit.PlayTouchHapticLight()
			ui.Current().Blur()
		})
	})
	b.primaryAction(high, true)
}

// toolButton is a button of the box that is as quiet as what it stands on. Its
// corner is radius, or for 0 that of a circle.
func (b composer) toolButton(key string, label func() string, size func() float32, radius float32) ui.Element {
	btn := ui.ButtonBase().Key(key+b.Blk.ID).Label(live.Of(label)).Tooltip(live.Of(label)).Style(
		s.Width(size), s.Height(size), s.Radius(radius), s.NoShrink(true),
		kit.Hovered(s.Background(b.surf().RowHover)), s.Pressed(s.Background(b.P.Pressed)))
	if radius == 0 {
		btn.Style(s.Radius(func() float32 { return size() / 2 }))
	}
	kit.ApplyHoverColorTransition(btn)
	kit.ApplyTouchPressScale(btn, .94, kit.MotionContextDisabled())
	return btn
}

// attachButton picks files for the message.
func (b composer) attachButton(size func() float32, round bool) {
	radius, icon := float32(7), kit.AgentPaperclipIcon
	if round {
		radius = 0
	}
	if b.Bot {
		icon = kit.NewTabIcon
	}
	btn := b.toolButton("attach-btn-", b.Tx.AgentAttachFiles, size, radius)
	btn.Children(func() {
		icon.StandardView(live.Of(func() s.Color {
			if len(b.Pv.Media)+len(b.Pv.Attachments) > 0 {
				return b.P.Accent
			}
			return b.Tones.Secondary
		}))
	})
	b.Host.BindPlatformAttachmentPicker(b.P, btn, b.Blk.ID)
}

// voiceButton records what the user says, or on a phone writes it.
func (b composer) voiceButton(size func() float32, round bool) {
	radius, phone := float32(7), !b.Host.IsDesktopPlatform()
	if round {
		radius = 0
	}
	voice := b.Host.Voice()
	btn := b.toolButton("voice-btn-", func() string {
		if phone {
			return voice.MobileVoiceLabel(b.Tx)
		}
		return b.Tx.AgentVoiceRecord()
	}, size, radius)
	btn.Children(func() { kit.MicIcon.StandardView(b.Tones.Secondary) })
	kit.BindTouchClick(btn, func() {
		if !phone {
			voice.ToggleVoiceRecord(b.Blk.ID)
			return
		}
		kit.PlayTouchHapticSelection()
		voice.ToggleMobileVoice(b.Blk.ID)
	})
}

// heightButton opens the box of a phone wide, and closes it again.
func (b composer) heightButton(size func() float32) {
	focus := &b.Pv.CompFocus
	wide := live.Of(func() bool { return focus.ComposerExpanded })
	btn := b.toolButton("composer-expand-", func() string {
		if wide() {
			return b.Tx.AgentComposerCollapseInput()
		}
		return b.Tx.AgentComposerExpandInput()
	}, size, 7).KeepFocus().Style(kit.Holds(wide, s.Background(b.P.Accent.Alpha(.14))), s.Pressed(s.Background(b.P.Pressed)))
	btn.Children(func() {
		live.Show(wide, func() { kit.UnzoomIcon.StandardView(b.P.Accent) }, func() { kit.ZoomIcon.StandardView(b.Tones.Secondary) })
	})
	kit.BindTouchClick(btn, func() {
		kit.PlayTouchHapticSelection()
		focus.ComposerExpanded = !focus.ComposerExpanded
		if focus.ComposerExpanded {
			b.Pv.queue.folded = true
		}
	})
}

// plusAction is something that the button of a finger adds to the message, or
// has it start. What a sign does has the sign as its picture.
type plusAction struct {
	key, sign, label string
	icon             kit.IconRef
	run              func()
}

// signActions begin a mention, a task, a skill or a command.
func (b composer) signActions() []plusAction {
	tx := b.Tx
	act := func(key, sign, label string) plusAction {
		return plusAction{key: key, sign: sign, label: label, run: func() { b.beginWith(sign) }}
	}
	return []plusAction{
		act("mention", "@", tx.AgentComposerMentionFile()), act("task", "#", tx.AgentComposerMentionTask()),
		act("skill", "$", tx.AgentComposerUseSkill()), act("slash", "/", tx.AgentComposerSlashCommand()),
	}
}

// beginWith writes sign at the end of the text, as if the user had typed it.
func (b composer) beginWith(sign string) {
	draft := b.Pv.Draft
	if draft != "" && !strings.HasSuffix(draft, " ") && !strings.HasSuffix(draft, "\n") {
		sign = " " + sign
	}
	end := utf8.RuneCountInString(draft)
	b.Pv.TriggerUI.PendingTextReplace = &AgentPendingReplace{Start: end, End: end, Text: sign}
	b.Pv.FocusComposer()
}

// plusButton holds what has no button of its own under a finger.
func (b composer) plusButton(size func() float32) {
	btn := b.toolButton("composer-plus-", b.Tx.AgentComposerActionsLabel, size, 7)
	btn.Children(func() { kit.NewTabIcon.StandardView(b.Tones.Secondary) })
	if !kit.IsPhoneWorkspace() {
		btn.Menu(b.plusMenu)
		return
	}
	key := "composer-plus-sheet-" + b.Blk.ID
	open := kit.SheetOpen(key)
	kit.BindTouchClick(btn, func() {
		kit.PlayTouchHapticSelection()
		open.Set(!open.Peek())
	})
	surf := b.surf()
	kit.PhonePopoverOrSheet(btn, kit.PhonePopoverSheetOpts{
		Key: key, Open: open, Title: b.Tx.AgentComposerActionsLabel(), SheetBg: surf.PopoverBg, BorderCol: surf.PopoverBorder,
	}, func(ui.Element, bool) {
		ui.Column().Style(s.Width(s.Fill), s.Gap(4), s.Padding(4, 0, 8, 0)).Children(func() {
			for _, act := range b.signActions() {
				b.plusRow(act, open)
			}
			live.Show(func() bool { return b.row().attachAway }, func() {
				for _, it := range b.attachItems(b.Blk.ID) {
					b.plusRow(plusAction{key: "attach-" + it.Label, icon: *it.Icon, label: it.Label, run: it.Run}, open)
				}
			})
			live.Show(func() bool { return b.row().startersAway }, func() {
				live.Each(b.composerStarters, func(start composerStarter) string { return start.key }, func(_ string, now func() composerStarter) {
					start := ui.Untrack(now)
					b.plusRow(plusAction{key: start.key, icon: start.icon, label: start.label, run: start.run}, open)
				})
			})
		})
	})
}

func (b composer) plusRow(act plusAction, open *ui.Signal[bool]) {
	p := b.P
	row := ui.ButtonBase().Key("composer-plus-act-"+act.key).Label(act.label).Style(
		s.Width(s.Fill), s.Height(48), s.PaddingX(14), s.Radius(12), s.Gap(12), s.Justify(s.Start),
		s.Background(p.SurfaceSubtle), s.BorderWidth(.5), s.BorderColor(p.Border), s.Pressed(s.Background(p.Pressed)))
	kit.ApplyTouchPressScale(row, .97, kit.MotionContextDisabled())
	row.Children(func() {
		ui.Row().Style(s.Width(28), s.Height(28), s.Radius(8), s.Justify(s.Center), s.NoShrink(true), s.Background(p.Accent.Alpha(.12))).Children(func() {
			if act.sign == "" {
				act.icon.StandardView(p.Accent)
				return
			}
			ui.Text(act.sign).Style(s.Font(b.Host.MonoFontFamily()), s.FontSize(kit.FontBody), s.FontWeight(kit.WeightStrong), s.TextColor(p.Accent), s.SingleLine(true))
		})
		ui.Text(act.label).Style(s.FontSize(kit.FontReading), s.FontWeight(kit.WeightMedium), s.TextColor(p.Text), s.SingleLine(true), s.Grow(1), s.MinWidth(0))
	})
	row.OnClick(func() {
		kit.PlayTouchHapticSelection()
		open.Set(false)
		act.run()
	})
}

// plusMenu is the same as a menu, in a wide window.
func (b composer) plusMenu(m *ui.Menu) {
	tx, id := b.Tx, b.Blk.ID
	if !b.Host.IsDesktopPlatform() {
		m.Item(tx.AgentAttachPhotos()).OnClick(func() { b.Host.AgentPickImages(id, false) })
		m.Item(tx.AgentAttachTakePhoto()).OnClick(func() { b.Host.AgentPickImages(id, true) })
	}
	m.Item(tx.AgentAttachFiles()).OnClick(func() { b.AgentOpenAttachmentPicker(id) })
	m.Separator()
	for _, act := range b.signActions() {
		m.Item(act.sign + "  " + act.label).OnClick(act.run)
	}
	if !b.row().startersAway {
		return
	}
	m.Separator()
	for _, start := range b.composerStarters() {
		m.Item(start.label).OnClick(start.run)
	}
}
