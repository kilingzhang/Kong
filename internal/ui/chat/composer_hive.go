package chat

import (
	"math"
	"strings"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
	"kong/internal/client/voice"
	"kong/internal/ui/kit"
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
	RenderHiveTeam(c *ui.Context, box kit.HiveBox)
	RenderHiveWays(c *ui.Context, box kit.HiveBox)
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
		pv.CompFocus.ComposerHandle.Focus()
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
		pv.CompFocus.ComposerHandle.Focus()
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
	if hiveTakes(pv) && a.Host.HiveStart().OpenHive(a.Host.Msg(), at, prompt) {
		a.noteProjectUsed(at.ProjectID)
		a.clearSentDraft(blk, pv)
	}
	return true
}

// hiveTakes reports whether a hive can start with what the message box holds:
// it takes no attachments.
func hiveTakes(pv *PaneView) bool { return len(pv.Media) == 0 && len(pv.Attachments) == 0 }

// hiveReady reports whether text can start the hive.
func (a *Controller) hiveReady(fc *composerRenderCtx, text string) bool {
	return strings.TrimSpace(text) != "" && hiveTakes(fc.Pv) && a.Host.HiveStart().HiveCanStart(fc.Tx, fc.hive.at)
}

// syncHive turns a /hive the person typed into the row of people at once,
// gives back the message of a hive that could not start, and says whether the
// next message starts one.
func (a *Controller) syncHive(fc *composerRenderCtx) {
	pv := fc.Pv
	at, ok := a.hivePlace(fc.Blk, pv)
	if fc.hive.at = at; !ok {
		return
	}
	start := a.Host.HiveStart()
	_, in := a.Host.Rooms().WorksIn(at.SessionID)
	fc.hive.on = start.HiveStarts(at)
	fc.hive.can = fc.hive.on || !in
	if fc.hive.on {
		if back := start.TakeHiveDraft(at); back != "" {
			end := math.MaxInt
			if strings.TrimSpace(pv.Draft) != "" {
				back, end = back+"\n", 0
			}
			pv.TriggerUI.PendingTextReplace = &AgentPendingReplace{Start: 0, End: end, Text: back}
		}
	}
	if pv.TriggerUI.PendingTextReplace != nil || !strings.HasPrefix(strings.TrimSpace(pv.Draft), "/") {
		return
	}
	goal, keepGoing, command := ParseHiveCommand(pv.Draft)
	if !command && fc.hive.on {
		var name string
		name, goal = cutSlashCommand(pv.Draft)
		command, keepGoing = name == "goal", true
	}
	typed := strings.TrimRight(pv.Draft, " \t\r\n")
	if !command || goal == "" && typed == pv.Draft {
		return // still being typed
	}
	if fc.hive.on = a.startHive(fc.Blk, pv, at, goal, keepGoing); fc.hive.on {
		pv.TriggerUI.PendingTextReplace = &AgentPendingReplace{End: utf8.RuneCountInString(strings.TrimSuffix(typed, goal)), Text: ""}
		if goal == "" {
			pv.TriggerUI.PendingTextReplace.End = math.MaxInt
		}
	}
}

func (fc *composerRenderCtx) hiveBox() kit.HiveBox {
	return kit.HiveBox{Palette: fc.P, Surface: fc.Surf, Tx: fc.Tx, Place: fc.hive.at, Height: fc.barHeight}
}

// renderComposerHiveTeam draws who will work on the message, over its text. The
// message box opens up for them, and closes as it goes back to one agent.
func (a *Controller) renderComposerHiveTeam(c *ui.Context, fc *composerRenderCtx) {
	if !fc.hive.can {
		return
	}
	var team func()
	if fc.hive.on {
		team = func() { a.Host.HiveStart().RenderHiveTeam(c, fc.hiveBox()) }
	}
	kit.Reveal(c, "composer-hive-team-"+fc.Blk.ID, fc.DisableMotion, team)
}

// renderComposerHiveNoFiles keeps the places of the buttons that attach
// something, which a hive does not take yet, so nothing moves under the
// pointer as the message box goes to a hive and back.
func (a *Controller) renderComposerHiveNoFiles(c *ui.Context, fc *composerRenderCtx) {
	if !a.Host.IsDesktopPlatform() {
		return
	}
	rest := func(key string, icon kit.IconRef) {
		ui.Box(c.Key(key)).Size(fc.iconTarget, fc.iconTarget).Center().Shrink(0).Opacity(.38).Tooltip(fc.Tx.RoomStartFilesLater()).
			Children(func() { icon.StandardView(c, fc.Tones.Secondary) })
	}
	rest("composer-hive-no-files", kit.AgentPaperclipIcon)
	if a.composerRecords() {
		rest("composer-hive-no-voice", kit.MicIcon)
	}
}

// composerRecords reports whether the message box has a microphone.
func (a *Controller) composerRecords() bool {
	return voice.Supported() || a.Host.Voice().DictationSupported()
}

// renderComposerHiveToggle draws the button that has the next message start a
// hive, and go to one agent again. A new chat says what it is; in a chat that
// goes on it is as quiet as the buttons beside it until it is on.
func (a *Controller) renderComposerHiveToggle(c *ui.Context, fc *composerRenderCtx) {
	if !fc.hive.can {
		return
	}
	p, tx, blk := fc.P, fc.Tx, fc.Blk
	word := (fc.isDraft || fc.hive.on) && a.Host.IsDesktopPlatform()
	label, tip := tx.RoomOpenTitle(), tx.RoomOpenTitle()
	switch {
	case fc.hive.on:
		label, tip = tx.RoomStartOff(), tx.RoomStartOff()
	case word:
		tip = tx.RoomOpenDesc()
	}
	btn := ui.ButtonBase(c.Key("composer-hive-" + blk.ID)).Height(fc.iconTarget).MinWidth(fc.iconTarget).Center().Shrink(0).Label(label).Tooltip(tip)
	btn.KeepFocus()
	kit.ApplyTouchPressScale(c, btn, .96, fc.DisableMotion)
	btn.Children(func() {
		// On a phone the button reaches further than it looks.
		side := min(fc.iconTarget, 34)
		tile := ui.Row(c.Key("tile")).Height(side).MinWidth(side).Radius(side / 4).Gap(6).AlignItems(ui.Center).Justify(ui.Center)
		if word {
			tile.Padding(0, 10, 0, 8)
		}
		tone, text := fc.Tones.Secondary, fc.Tones.Secondary
		switch {
		case btn.Pressed():
			tile.Background(p.Pressed)
		case fc.hive.on:
			tile.Background(p.Accent.Alpha(.14))
		case kit.TouchHover(c, btn):
			tile.Background(fc.Surf.RowHover)
		}
		if fc.hive.on {
			tone, text = p.Accent, p.AccentOnContainer
		}
		kit.ApplyHoverColorTransition(c, tile)
		tile.Children(func() {
			kit.AgentCollabIcon.StandardView(c, tone)
			if word {
				kit.FadeIn(c, ui.Text(c.Key("word"), tx.RoomHiveWord()).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(text).SingleLine(), fc.DisableMotion)
			}
		})
	})
	kit.BindTouchClick(c, btn, func() {
		a.Host.TouchHapticSelection(c)
		a.toggleHive(blk, fc.Pv, fc.hive.at)
	})
}

// renderComposerHiveNote says why Send waits when the message box holds
// something a hive does not take.
func (a *Controller) renderComposerHiveNote(c *ui.Context, fc *composerRenderCtx) {
	if !fc.hive.on || hiveTakes(fc.Pv) {
		return
	}
	note := ui.Box(c.Key("composer-hive-note-" + fc.Blk.ID)).FillWidth()
	kit.ApplyCollapseTransition(c, note)
	note.Children(func() {
		ui.Text(c, fc.Tx.RoomStartNoFiles()).FontSize(kit.FontBody).LineHeight(1.4).TextColor(fc.P.Warning).MinWidth(0)
	})
}

// handleComposerHiveKey is what Return and Escape do while the next message
// starts a hive.
func (a *Controller) handleComposerHiveKey(fc *composerRenderCtx, k ui.TextKey) bool {
	start := a.Host.HiveStart()
	switch {
	case k.Key == ui.KeyEscape:
		if k.Mods != 0 {
			return false
		}
		if !start.CloseHiveCard(fc.hive.at) {
			start.LeaveHiveStart(fc.hive.at)
		}
		a.Host.InvalidateAllWindows()
		return true
	case agentComposerSubmitKey(k, fc.vpFlags.touchTargets), AgentComposerAlternateSubmitKey(k, fc.vpFlags.touchTargets):
		if a.hiveReady(fc, k.Text()) {
			fc.fireSend(k.Text())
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
