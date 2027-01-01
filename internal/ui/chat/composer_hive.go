package chat

import (
	"math"
	"strings"
	"unicode/utf8"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/client/voice"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// HiveStart is the hive being put together in a chat's message box
// (docs/specs/hive.md 7.1).
type HiveStart interface {
	// HiveStarts reports whether the next message of a chat starts a hive.
	HiveStarts(at kit.HivePlace) bool
	// StartHive has the next message start one, and reports whether it does:
	// a chat that is a hive already goes back to it with draft.
	StartHive(at kit.HivePlace, draft string, keepGoing bool) bool
	LeaveHiveStart(at kit.HivePlace)
	// HiveCanStart reports whether everybody in it can start.
	HiveCanStart(tx locales.Messages, at kit.HivePlace) bool
	// OpenHive sends goal to a new hive, and reports whether it is on its way.
	// TakeHiveDraft gives goal back once when it could not start.
	OpenHive(tx locales.Messages, at kit.HivePlace, goal string) bool
	TakeHiveDraft(at kit.HivePlace) string
	HivePlaceholder(tx locales.Messages, at kit.HivePlace) string
	// CloseHiveCard closes the card open over the message box, and reports
	// whether there was one.
	CloseHiveCard(at kit.HivePlace) bool
	RenderHiveTeam(box kit.HiveBox)
	RenderHiveWays(box kit.HiveBox)
}

// composerHive says whether the next message of a message box starts a hive,
// whether the box offers to, and where. A chat in a hive offers none: the line
// over it leads there, and so does a /hive.
type composerHive struct {
	on, can bool
	at      kit.HivePlace
}

// hivePlace is where a hive would start from the message box of blk. A Bot's
// chat, a side chat, a member's own work, and a chat with no project have none.
func (a *Controller) hivePlace(blk *kit.UIBlock, pv *PaneView) (kit.HivePlace, bool) {
	if blk == nil || pv == nil || a.Host.HiveStart() == nil || !a.isRootChatPane(blk) || a.isBotChatBlock(blk) {
		return kit.HivePlace{}, false
	}
	proj, ok := a.AgentPaneProject(blk)
	if talk, _ := a.TalkOf(blk); !ok || proj.IsCreation() || talk.About != "" {
		return kit.HivePlace{}, false
	}
	at := kit.HivePlace{BlockID: blk.ID, ProjectID: proj.ID, SessionID: blk.SessionID}
	if blk.SessionID == "" {
		model, effort, sandbox, tier := a.AgentResolvePaneTurnOptions(blk, pv)
		at.First = kit.HiveAgent{
			Engine: a.effectivePaneEngine(blk, pv), Model: model, Effort: effort, Tier: tier, Computer: a.paneTargetServerID(blk, pv),
		}
		at.RuntimeMode, at.Issue = sandbox, pv.Issue
	}
	return at, true
}

// startHive has the next message of blk start a hive, and reports whether it
// does. A chat that works in one goes there instead, with draft when the hive
// is its own.
func (a *Controller) startHive(blk *kit.UIBlock, pv *PaneView, at kit.HivePlace, draft string, keepGoing bool) bool {
	if e, in := a.Host.Rooms().WorksIn(blk.SessionID); in && e.Home != blk.SessionID {
		a.Host.OpenRoom(e.Key)
		return false
	}
	if a.Host.HiveStart().StartHive(at, draft, keepGoing) {
		pv.FocusComposer()
		a.Host.InvalidateAllWindows()
		return true
	}
	if strings.TrimSpace(draft) != "" {
		a.clearSentDraft(blk, pv)
	}
	return false
}

// toggleHive has the next message of blk start a hive, or go to the chat's one
// agent again.
func (a *Controller) toggleHive(blk *kit.UIBlock, pv *PaneView, at kit.HivePlace) {
	if a.Host.HiveStart().HiveStarts(at) {
		a.Host.HiveStart().LeaveHiveStart(at)
		pv.FocusComposer()
		a.Host.InvalidateAllWindows()
		return
	}
	a.startHive(blk, pv, at, pv.Draft, false)
}

// clearSentDraft empties the message box, whose message went to a hive.
func (a *Controller) clearSentDraft(blk *kit.UIBlock, pv *PaneView) {
	pv.Draft, pv.SelectedSkills, pv.Mentions = "", nil, nil
	pv.ResetComposerTransientState()
	pv.TriggerUI.PendingTextReplace = &AgentPendingReplace{Start: 0, End: math.MaxInt, Text: ""}
	a.ClearPersistedComposerDraftForPane(blk, pv)
}

// submitHive takes a message that starts a hive, and reports whether prompt is
// one: the message box is set up for it, or prompt is a /hive.
func (a *Controller) submitHive(blk *kit.UIBlock, prompt string) bool {
	pv := a.State.EnsurePaneView(blk.ID)
	at, ok := a.hivePlace(blk, pv)
	if !ok {
		return false
	}
	if goal, keepGoing, command := ParseHiveCommand(prompt); command {
		// The person sees who will work on it before it goes.
		if a.startHive(blk, pv, at, goal, keepGoing) {
			pv.TriggerUI.PendingTextReplace = &AgentPendingReplace{Start: 0, End: math.MaxInt, Text: goal}
		}
		return true
	}
	if !a.Host.HiveStart().HiveStarts(at) {
		return false
	}
	if hiveTakes(pv) && a.Host.HiveStart().OpenHive(a.Host.Tx(), at, prompt) {
		a.noteProjectUsed(at.ProjectID)
		a.clearSentDraft(blk, pv)
	}
	return true
}

// hiveTakes reports whether a hive can start with what the message box holds:
// it takes no attachments.
func hiveTakes(pv *PaneView) bool { return len(pv.Media) == 0 && len(pv.Attachments) == 0 }

// hiveReady reports whether text can start the hive.
func (b composer) hiveReady(text string) bool {
	return strings.TrimSpace(text) != "" && hiveTakes(b.Pv) && b.Host.HiveStart().HiveCanStart(b.Tx, b.now.Hive.at)
}

// syncHive turns a /hive the person typed into the row of people at once,
// gives back the message of a hive that could not start, and says whether the
// next message starts one.
func (b composer) syncHive() {
	pv, hive := b.Pv, &b.now.Hive
	at, ok := b.hivePlace(b.Blk, pv)
	if hive.at = at; !ok {
		return
	}
	start := b.Host.HiveStart()
	_, in := b.Host.Rooms().WorksIn(at.SessionID)
	hive.on = start.HiveStarts(at)
	hive.can = hive.on || !in
	if hive.on {
		if back := start.TakeHiveDraft(at); back != "" {
			end := math.MaxInt
			if strings.TrimSpace(pv.Draft) != "" {
				back, end = back+"\n", 0
			}
			pv.TriggerUI.PendingTextReplace = &AgentPendingReplace{Start: 0, End: end, Text: back}
			if !kit.HasTouchPointer() {
				pv.FocusComposer()
			}
		}
	}
	if pv.TriggerUI.PendingTextReplace != nil || !strings.HasPrefix(strings.TrimSpace(pv.Draft), "/") {
		return
	}
	goal, keepGoing, command := ParseHiveCommand(pv.Draft)
	if !command && hive.on {
		var name string
		name, goal = cutSlashCommand(pv.Draft)
		command, keepGoing = name == "goal", true
	}
	typed := strings.TrimRight(pv.Draft, " \t\r\n")
	if !command || goal == "" && typed == pv.Draft {
		return // still being typed
	}
	if hive.on = b.startHive(b.Blk, pv, at, goal, keepGoing); hive.on {
		pv.TriggerUI.PendingTextReplace = &AgentPendingReplace{End: utf8.RuneCountInString(strings.TrimSuffix(typed, goal)), Text: ""}
		if goal == "" {
			pv.TriggerUI.PendingTextReplace.End = math.MaxInt
		}
	}
}

// hiveBox is the message box for the parts of it that the hive draws, made anew
// where its buttons take another size.
func (b composer) hiveBox(draw func(box kit.HiveBox)) {
	live.From(func() float32 { return b.now.Bar }, func(high float32) {
		draw(kit.HiveBox{Palette: b.P, Surface: b.surf(), Tx: b.Tx, BlockID: b.Blk.ID, Place: func() kit.HivePlace { return b.now.Hive.at }, Height: high})
	})
}

// hiveTeam draws who will work on the message, over its text. The message box
// opens up for them, and closes as it goes back to one agent.
func (b composer) hiveTeam() {
	kit.Reveal("composer-hive-team-"+b.Blk.ID, kit.MotionContextDisabled(), func() bool { return b.now.Hive.on }, func() {
		b.hiveBox(b.Host.HiveStart().RenderHiveTeam)
	})
}

// hiveNoFiles keeps the places of the buttons that attach something, which a
// hive does not take yet, so nothing moves under the pointer as the message box
// goes to a hive and back.
func (b composer) hiveNoFiles() {
	if !b.composerRoomy() {
		return
	}
	rest := func(key string, icon kit.IconRef) {
		size := live.Of(func() float32 { return b.now.Icon })
		ui.Box().Key(key).Style(s.Width(size), s.Height(size), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true), s.Opacity(.38)).Tooltip(b.Tx.RoomStartFilesLater()).
			Children(func() { icon.StandardView(b.Tones.Secondary) })
	}
	rest("composer-hive-no-files", kit.AgentPaperclipIcon)
	if b.composerRecords() {
		rest("composer-hive-no-voice", kit.MicIcon)
	}
}

// composerRecords reports whether the message box has a microphone.
func (a *Controller) composerRecords() bool {
	return voice.Supported() || a.Host.Voice().DictationSupported()
}

// starterButton is a button that has the next message start something else than
// a turn of one agent. In a chat that goes on it is as quiet as the buttons
// beside it until it is on.
type starterButton struct {
	key        string
	label, tip func() string
	// on says that the next message starts it, and open that what it can start
	// is being picked.
	on, open func() bool
	shrink   float32
	// roomy has its word stand with some room around it.
	roomy func() bool
}

// starter draws one, and returns it with what the pointer sees of it, which
// holds tile.
func (b composer) starter(o starterButton, tile func()) ui.Element {
	p := b.P
	size := live.Of(func() float32 { return b.now.Icon })
	btn := ui.ButtonBase().Key(o.key + b.Blk.ID).KeepFocus().Label(live.Of(o.label)).Tooltip(live.Of(o.tip))
	btn.Style(s.Height(size), s.MinWidth(size), s.Shrink(o.shrink))
	kit.ApplyTouchPressScale(btn, .96, kit.MotionContextDisabled())
	over, down := kit.Over(btn), kit.Down(btn)
	btn.Children(func() {
		// On a phone the button reaches further than it looks.
		side := func() float32 { return min(size(), 34) }
		el := ui.Row().Style(s.Height(side), s.MinWidth(side), s.Radius(func() float32 { return side() / 4 }), s.Gap(6), s.Justify(s.Center),
			s.When(live.Of(o.roomy), s.Padding(0, 10, 0, 8)),
			live.Style(func() s.Attr {
				switch {
				case down():
					return s.Background(p.Pressed)
				case o.on() && o.open():
					return s.Background(p.Accent.Alpha(.22))
				case o.on():
					return s.Background(p.Accent.Alpha(.14))
				case over():
					return s.Background(b.surf().RowHover)
				}
				return s.Of()
			}))
		kit.ApplyHoverColorTransition(el)
		el.Children(tile)
	})
	return btn
}

// hiveToggle draws the button that has the next message start a hive, and go to
// one agent again. A new chat says what it is.
func (b composer) hiveToggle() {
	live.Show(func() bool { return b.now.Hive.can }, func() {
		p, tx := b.P, b.Tx
		on := live.Of(func() bool { return b.now.Hive.on })
		word := live.Of(func() bool { return (b.Draft || on()) && b.composerRoomy() })
		btn := b.starter(starterButton{
			key: "composer-hive-", on: on, open: live.Just(false), roomy: word,
			label: func() string {
				if on() {
					return tx.RoomStartOff()
				}
				return tx.RoomOpenTitle()
			},
			tip: func() string {
				switch {
				case on():
					return tx.RoomStartOff()
				case word():
					return tx.RoomOpenDesc()
				}
				return tx.RoomOpenTitle()
			},
		}, func() {
			kit.AgentCollabIcon.StandardView(live.Of(func() s.Color {
				if on() {
					return p.Accent
				}
				return b.Tones.Secondary
			}))
			live.Show(word, func() {
				text := ui.Text(tx.RoomHiveWord()).Style(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightMedium), s.SingleLine(true),
					s.TextColor(b.Tones.Secondary), s.When(on, s.TextColor(p.AccentOnContainer)))
				kit.FadeIn(text, kit.MotionContextDisabled())
			})
		})
		kit.BindTouchClick(btn, func() {
			kit.PlayTouchHapticSelection()
			b.toggleHive(b.Blk, b.Pv, b.now.Hive.at)
		})
	})
}

// hiveNote says why Send waits when the message box holds something a hive does
// not take.
func (b composer) hiveNote() {
	live.Show(func() bool { return b.now.Hive.on && !hiveTakes(b.Pv) }, func() {
		note := ui.Box().Key("composer-hive-note-" + b.Blk.ID).Style(s.Width(s.Fill))
		kit.ApplyCollapseTransition(note)
		note.Children(func() {
			ui.Text(b.Tx.RoomStartNoFiles()).Style(s.FontSize(kit.FontBody), s.LineHeight(1.4), s.TextColor(b.P.Warning), s.MinWidth(0))
		})
	})
}

// hiveKey is what Return and Escape do while the next message starts a hive.
func (b composer) hiveKey(k ui.TextKey) bool {
	start, at := b.Host.HiveStart(), b.now.Hive.at
	switch {
	case k.Key == ui.KeyEscape:
		if k.Mods != 0 {
			return false
		}
		if !start.CloseHiveCard(at) {
			start.LeaveHiveStart(at)
		}
		return true
	case composerSends(k):
		if b.hiveReady(k.Text()) {
			b.send(k.Text())
		}
		return true
	}
	return false
}

// showRoomHome puts blk on the chat a room lives in, as soon as this device
// knows that chat: a hive started from a new chat makes it.
func (a *Controller) showRoomHome(blk *kit.UIBlock) {
	if blk.RoomID == "" || blk.SessionID != "" {
		return
	}
	e, ok := a.Host.Rooms().Room(blk.RoomID)
	if !ok || e.Starting || e.Home == "" || e.Bot != "" {
		return
	}
	if _, found := a.AgentFindSession(e.Home); !found {
		return
	}
	key, home := e.Key, e.Home
	a.Host.PostHubUIUpdate(func() {
		if blk.RoomID != key || blk.SessionID != "" {
			return
		}
		a.Host.PromoteDraftPanesToSession(blk, home)
		a.SwitchBlockSession(blk, home)
		a.RecordWorkspaceNav()
		a.Host.InvalidateAllWindows()
	})
}
