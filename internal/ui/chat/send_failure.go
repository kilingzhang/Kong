package chat

import (
	"strings"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/kongproto"
	translationui "kong/internal/ui/chat/translation"
	"kong/internal/ui/kit"
	"kong/locales"
)

// SendFailure is why the last message of a chat did not go out. The server
// never took the message, so this is no error of the chat, which every update
// of the chat sets anew. It stays above the message box, which has the message
// back, until the next send or until the person closes it.
type SendFailure struct {
	reason string
	// cause is the server's own wording, by which the chat's error is known
	// to say the same.
	cause string
	// place is the project and the device a new chat was meant for.
	place string
	// accessServerID is the computer that could not open the project's files.
	accessServerID string
	// accessOff is set once that computer said that it needs setting up. Its
	// answer to the message can be newer than what it last said of itself.
	accessOff bool
	setUp     fileAccessSetUp
}

// fileAccessSetUp is how far Set Up got on a computer that has to let Kong
// open the files of other computers.
type fileAccessSetUp struct {
	running bool
	problem string
}

func (a *Controller) newSendFailure(serverID string, err error) *SendFailure {
	f := &SendFailure{reason: a.gwMgr.FormatAppError(err), cause: err.Error()}
	if apiErr, ok := kongproto.AsAPIError(err); ok {
		f.cause = apiErr.Text()
		if apiErr.Code == kongproto.ErrCodeMountUnavailable {
			f.accessServerID = serverID
			a.checkFileAccess(serverID)
		}
	}
	return f
}

// recordSendFailure says why a message to a chat that exists did not go out.
func (a *Controller) recordSendFailure(sv *SessionView, sessionID, blockID, prompt string, steerNow bool, err error) {
	if sv == nil || err == nil {
		return
	}
	sv.ContentSeq++
	if msg, ok := translationui.SendErrorMessage(err); ok {
		sv.ClearTurnError()
		a.Host.RecordComposerTranslationSendFailure(blockID, prompt, steerNow, msg)
		return
	}
	serverID, _ := kit.SplitServerEntityID(sessionID)
	sv.SendFailure = a.newSendFailure(serverID, err)
	if !a.agentSessionVisible(sessionID) {
		title := ""
		if sess, ok := a.AgentFindSession(sessionID); ok {
			title = strings.TrimSpace(sess.Title)
		}
		a.toastSendFailure(title, sv.SendFailure)
	}
}

// recordCreateFailure says why a new chat did not start.
func (a *Controller) recordCreateFailure(blockID, place, serverID string, err error) {
	f := a.newSendFailure(serverID, err)
	f.place = place
	blk, pv := a.Host.EnsureLayout().Blocks[blockID], a.State.Panes[blockID]
	if blk == nil || pv == nil || blk.SessionID != "" || a.draftPlace(blk, pv) != place {
		a.toastSendFailure("", f)
		return
	}
	pv.Creating.Failure = f
}

// ShowDraftSendFailure is recordCreateFailure for a side chat that did not
// start.
func (a *Controller) ShowDraftSendFailure(blk *kit.UIBlock, serverID string, err error) {
	if blk == nil || err == nil {
		return
	}
	pv := a.State.EnsurePaneView(blk.ID)
	pv.Creating.Failure = a.newSendFailure(serverID, err)
	pv.Creating.Failure.place = a.draftPlace(blk, pv)
}

// draftPlace is the project and the device a new chat in blk is for. A failure
// to start it says nothing about another place.
func (a *Controller) draftPlace(blk *kit.UIBlock, pv *PaneView) string {
	device := a.paneTargetHostID(blk, pv)
	if pv.DevicePlacement.Requirements != nil {
		device = "*"
	}
	proj, _ := a.AgentPaneProject(blk)
	return proj.ID + "\n" + device
}

func (a *Controller) toastSendFailure(title string, f *SendFailure) {
	tx := a.Host.Msg()
	if title == "" {
		title = tx.NotifStatusError()
	}
	text, _ := a.sendFailureText(tx, f)
	a.Host.QueueToast("error", title, text)
}

// sendFailureText is what the person reads, and whether Set Up can help.
func (a *Controller) sendFailureText(tx locales.Messages, f *SendFailure) (text string, canSetUp bool) {
	if f.accessServerID == "" {
		return tx.ChatSendFailedFmt(f.reason), false
	}
	device := kit.FirstDisplayHostLabelOr(tx.DevicesUnnamed(), a.gwMgr.ServerLabelOrEmpty(f.accessServerID))
	switch why, canSetUp := kit.FileAccessNeed(tx, a.nodeCard(f.accessServerID)); {
	case canSetUp:
		return tx.ChatSendNeedsFileAccessFmt(device), true
	case why != "":
		return tx.ChatSendCannotOpenFilesFmt(device, why), false
	default:
		return tx.ChatSendFilesDidNotOpenFmt(device), false
	}
}

func (a *Controller) nodeCard(serverID string) *kongproto.NodeCard {
	device := a.gwMgr.DeviceForServer(serverID)
	cards := a.gwMgr.DeviceNodeCards()
	for i := range cards {
		if device != "" && strings.EqualFold(strings.TrimSpace(cards[i].HostID), device) {
			return &cards[i]
		}
	}
	return nil
}

// sendFailureShown returns the failure to show above the message box of blk,
// and forgets one that no longer holds.
func (a *Controller) sendFailureShown(tx locales.Messages, blk *kit.UIBlock, pv *PaneView, sv *SessionView) (f *SendFailure, forget func()) {
	if sv != nil {
		f, forget = sv.SendFailure, func() { sv.SendFailure = nil }
	} else {
		f, forget = pv.Creating.Failure, func() { pv.Creating.Failure = nil }
	}
	if f == nil {
		return nil, nil
	}
	if sv == nil && f.place != a.draftPlace(blk, pv) {
		forget()
		return nil, nil
	}
	if sv != nil && sv.TurnError != "" && sv.TurnError == f.cause {
		return nil, nil // the server recorded it as the chat's error, which shows
	}
	if f.accessServerID != "" {
		why, _ := kit.FileAccessNeed(tx, a.nodeCard(f.accessServerID))
		if why != "" {
			f.accessOff = true
		} else if f.accessOff {
			forget()
			return nil, nil
		}
	}
	return f, forget
}

// renderSendFailure shows why the last message did not go out, and reports
// whether it showed anything.
func (a *Controller) renderSendFailure(c *ui.Context, p kit.Palette, tx locales.Messages, blk *kit.UIBlock, pv *PaneView, sv *SessionView) bool {
	if blk == nil || pv == nil {
		return false
	}
	f, forget := a.sendFailureShown(tx, blk, pv, sv)
	if f == nil {
		return false
	}
	text, canSetUp := a.sendFailureText(tx, f)
	notice := agentPillNotice{key: "send-failure-" + blk.ID, status: "error", message: text, dismiss: forget}
	if !canSetUp {
		a.renderAgentPillNotice(c, p, notice, nil)
		return true
	}
	a.renderFileAccessNotice(c, p, tx, notice, f.accessServerID, &f.setUp)
	return true
}

// renderFileAccessNotice shows notice with Set Up, which asks serverID to let
// Kong open the files of other computers.
func (a *Controller) renderFileAccessNotice(c *ui.Context, p kit.Palette, tx locales.Messages, notice agentPillNotice, serverID string, setUp *fileAccessSetUp) {
	notice.status = "warning"
	if setUp.running {
		notice.message = tx.DevicePlacementSetupWaitingFmt(kit.FirstDisplayHostLabelOr(tx.DevicesUnnamed(), a.gwMgr.ServerLabelOrEmpty(serverID)))
	} else if setUp.problem != "" {
		notice.message = setUp.problem
	}
	a.renderAgentPillNotice(c, p, notice, func() {
		kit.NoticeActionButton(c, kit.NoticeActionButtonOpts{
			Palette:       p,
			Key:           notice.key + "-set-up",
			Label:         tx.RunElsewhereSetUp(),
			Variant:       kit.NoticeActionAccentTint,
			Disabled:      setUp.running,
			DisableMotion: a.Host.AgentMotionDisabled(c),
			OnClick: func() {
				*setUp = fileAccessSetUp{running: true}
				a.SetUpFileAccess(tx, serverID, func(problem string) {
					*setUp = fileAccessSetUp{problem: problem}
				})
			},
		})
	})
}

// renderFilesOffNotice says that the computer of a chat cannot open the
// project's files, which another computer has, and offers Set Up. It shows
// while the agent works and before the next message, not only once a message
// was refused: macOS can turn Kong's file access off when Kong.app is replaced
// (docs/incidents/2026-12-26-an-update-emptied-the-project-folders.md), and the
// agent then finds nothing in the folder until someone turns it on again.
func (a *Controller) renderFilesOffNotice(c *ui.Context, p kit.Palette, tx locales.Messages, blk *kit.UIBlock, sess agentproto.Session, sv *SessionView) {
	if blk == nil || sv == nil || !sess.BorrowsProject() {
		return
	}
	serverID := chatOwnerServerID(blk, sess)
	if _, canSetUp := kit.FileAccessNeed(tx, a.nodeCard(serverID)); !canSetUp {
		sv.filesOffSetUp = fileAccessSetUp{}
		return
	}
	device := kit.FirstDisplayHostLabelOr(tx.DevicesUnnamed(), a.gwMgr.ServerLabelOrEmpty(serverID))
	notice := agentPillNotice{key: "files-off-" + blk.ID, message: tx.ChatFilesOffFmt(device)}
	a.renderFileAccessNotice(c, p, tx, notice, serverID, &sv.filesOffSetUp)
}

// renderOpenFilesNotice says that Kong on a computer the chat needs, the one it
// lives on or the one with its files, has nearly used up the files it may have
// open: soon no command starts there. It says so while there is still time to
// do something about it.
func (a *Controller) renderOpenFilesNotice(c *ui.Context, p kit.Palette, tx locales.Messages, blk *kit.UIBlock, sess agentproto.Session) {
	if blk == nil || sess.ID == "" {
		return
	}
	for _, serverID := range []string{chatOwnerServerID(blk, sess), kit.SessionFilesServerID(sess)} {
		card := a.nodeCard(serverID)
		if card == nil || !card.Capabilities.OpenFilesLow {
			continue
		}
		device := kit.FirstDisplayHostLabelOr(tx.DevicesUnnamed(), a.gwMgr.ServerLabelOrEmpty(serverID))
		notice := agentPillNotice{key: "open-files-low-" + blk.ID, status: "warning", message: tx.ChatOpenFilesLowFmt(device)}
		a.renderAgentPillNotice(c, p, notice, func() {
			kit.NoticeActionButton(c, kit.NoticeActionButtonOpts{
				Palette:       p,
				Key:           notice.key + "-device-page",
				Label:         tx.ChatDevicePage(),
				Variant:       kit.NoticeActionNeutral,
				DisableMotion: a.Host.AgentMotionDisabled(c),
				OnClick:       func() { a.Host.OpenDevicePage(serverID) },
			})
		})
		return
	}
}
