package chat

import (
	"strings"

	"github.com/egoist/mygo/ui"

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
	accessOff    bool
	settingUp    bool
	setUpProblem string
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

func (a *Controller) renderSendFailure(c *ui.Context, p kit.Palette, tx locales.Messages, blk *kit.UIBlock, pv *PaneView, sv *SessionView) {
	if blk == nil || pv == nil {
		return
	}
	f, forget := a.sendFailureShown(tx, blk, pv, sv)
	if f == nil {
		return
	}
	text, canSetUp := a.sendFailureText(tx, f)
	notice := agentPillNotice{key: "send-failure-" + blk.ID, status: "error", message: text, dismiss: forget}
	if !canSetUp {
		a.renderAgentPillNotice(c, p, notice, nil)
		return
	}
	notice.status = "warning"
	if f.settingUp {
		notice.message = tx.DevicePlacementSetupWaitingFmt(kit.FirstDisplayHostLabelOr(tx.DevicesUnnamed(), a.gwMgr.ServerLabelOrEmpty(f.accessServerID)))
	} else if f.setUpProblem != "" {
		notice.message = f.setUpProblem
	}
	a.renderAgentPillNotice(c, p, notice, func() {
		kit.NoticeActionButton(c, kit.NoticeActionButtonOpts{
			Palette:       p,
			Key:           "send-failure-set-up-" + blk.ID,
			Label:         tx.RunElsewhereSetUp(),
			Variant:       kit.NoticeActionAccentTint,
			Disabled:      f.settingUp,
			DisableMotion: a.Host.AgentMotionDisabled(c),
			OnClick: func() {
				f.settingUp, f.setUpProblem = true, ""
				a.SetUpFileAccess(tx, f.accessServerID, func(problem string) {
					f.settingUp, f.setUpProblem = false, problem
				})
			},
		})
	})
}
