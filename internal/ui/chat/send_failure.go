package chat

import (
	"strings"

	"kong/internal/kongproto"
	translationui "kong/internal/ui/chat/translation"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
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
	tx := a.Host.Tx()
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

// sendNotices say why the last message did not go out, or what will keep the
// next one from working.
func (cp chatPane) sendNotices() {
	live.Sync(cp.settleSendFailure)
	cp.notices("send-"+cp.Blk.ID, func() []notice {
		failed := cp.sendFailed()
		if failed.Text == "" {
			failed = cp.filesOff()
		}
		return some(failed, cp.openFilesLow())
	})
}

// sendFailure is where the last message that did not go out is told of. A chat
// that has no session yet keeps that with its pane.
func (cp chatPane) sendFailure() **SendFailure {
	if cp.isNew() {
		return &cp.Pv.Creating.Failure
	}
	return &cp.Sv.SendFailure
}

// isNew reports whether the chat has no session yet.
func (cp chatPane) isNew() bool { return cp.Sv == nil || cp.sid() == "" }

// settleSendFailure forgets a failure that no longer holds.
func (cp chatPane) settleSendFailure() {
	if cp.Sv != nil && cp.filesOff().Text == "" {
		cp.Sv.filesOffSetUp = fileAccessSetUp{}
	}
	at := cp.sendFailure()
	f := *at
	switch {
	case f == nil:
	case cp.isNew() && f.place != cp.draftPlace(cp.Blk, cp.Pv):
		*at = nil
	case f.accessServerID != "":
		if why, _ := kit.FileAccessNeed(cp.Tx, cp.nodeCard(f.accessServerID)); why != "" {
			f.accessOff = true
		} else if f.accessOff {
			*at = nil
		}
	}
}

func (cp chatPane) sendFailed() notice {
	f := *cp.sendFailure()
	if f == nil || cp.Sv != nil && cp.Sv.TurnError != "" && cp.Sv.TurnError == f.cause {
		return notice{} // the server recorded it as the chat's error, which shows
	}
	text, canSetUp := cp.sendFailureText(cp.Tx, f)
	n := notice{Key: "failed", Status: "error", Text: text, Forget: func() { *cp.sendFailure() = nil }}
	if !canSetUp {
		return n
	}
	return cp.offersFileAccess(n, f.accessServerID, func() *fileAccessSetUp {
		if f := *cp.sendFailure(); f != nil {
			return &f.setUp
		}
		return new(fileAccessSetUp)
	})
}

// offersFileAccess adds Set Up to n, which asks serverID to let Kong open the
// files of other computers. It goes on in what at points to.
func (cp chatPane) offersFileAccess(n notice, serverID string, at func() *fileAccessSetUp) notice {
	now := *at()
	n.Status, n.Stacked = "warning", cp.noticesStack()
	if now.running {
		n.Text = cp.Tx.DevicePlacementSetupWaitingFmt(cp.deviceName(serverID))
	} else if now.problem != "" {
		n.Text = now.problem
	}
	n.Actions = []noticeAction{{Label: cp.Tx.RunElsewhereSetUp(), Variant: kit.NoticeActionAccentTint, Off: now.running, Run: func() {
		setUp := at()
		*setUp = fileAccessSetUp{running: true}
		cp.SetUpFileAccess(cp.Tx, serverID, func(problem string) { *setUp = fileAccessSetUp{problem: problem} })
	}}}
	return n
}

// deviceName is what the user calls the computer serverID.
func (l look) deviceName(serverID string) string {
	return kit.FirstDisplayHostLabelOr(l.Tx.DevicesUnnamed(), l.gwMgr.ServerLabelOrEmpty(serverID))
}

// filesOff says that the computer of a chat cannot open the project's files,
// which another computer has, and offers Set Up. It shows while the agent works
// and before the next message, not only once a message was refused: macOS can
// turn Kong's file access off when Kong.app is replaced
// (docs/incidents/2026-12-26-an-update-emptied-the-project-folders.md), and the
// agent then finds nothing in the folder until someone turns it on again.
func (cp chatPane) filesOff() notice {
	if cp.Sv == nil {
		return notice{}
	}
	sess := cp.Sess()
	if !sess.BorrowsProject() {
		return notice{}
	}
	serverID := chatOwnerServerID(cp.Blk, sess)
	if _, canSetUp := kit.FileAccessNeed(cp.Tx, cp.nodeCard(serverID)); !canSetUp {
		return notice{}
	}
	return cp.offersFileAccess(notice{Key: "files-off", Text: cp.Tx.ChatFilesOffFmt(cp.deviceName(serverID))}, serverID, func() *fileAccessSetUp { return &cp.Sv.filesOffSetUp })
}

// openFilesLow says that Kong on a computer the chat needs, the one it lives on
// or the one with its files, has nearly used up the files it may have open: soon
// no command starts there. It says so while there is still time to do something
// about it.
func (cp chatPane) openFilesLow() notice {
	sess := cp.Sess()
	if sess.ID == "" {
		return notice{}
	}
	for _, serverID := range []string{chatOwnerServerID(cp.Blk, sess), kit.SessionFilesServerID(sess)} {
		if card := cp.nodeCard(serverID); card != nil && card.Capabilities.OpenFilesLow {
			return notice{Key: "open-files-low", Status: "warning", Text: cp.Tx.ChatOpenFilesLowFmt(cp.deviceName(serverID)), Stacked: cp.noticesStack(),
				Actions: []noticeAction{{Label: cp.Tx.ChatDevicePage(), Run: func() { cp.Host.OpenDevicePage(serverID) }}}}
		}
	}
	return notice{}
}
