package chat

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// statusNotice tells of work that goes on behind a finished turn, of a turn that
// says nothing, or of the last rollback. width is how wide the message box is.
func (cp chatPane) statusNotice(width func() float32) {
	c := ui.Current()
	minute := live.Every(time.Minute, func() bool {
		sess := cp.Sess()
		return !c.WindowHidden().Get() && (sess.BackgroundTaskStalledSinceMs > 0 || kit.SessionHasActiveTurnStall(sess))
	})
	cp.notice("status-"+cp.Blk.ID, func() notice {
		minute()
		narrow := cp.Host.Viewport().IsCompactOrShort() || kit.NoticeCompactStack(width())
		switch sess := cp.Sess(); {
		case sess.BackgroundTaskCount > 0 && cp.Sv.ActiveTurnID == "":
			return cp.backgroundWork(sess, c.Now(), narrow)
		case kit.SessionHasActiveTurnStall(sess):
			return notice{
				Status: "warning", Sign: signDot, Stacked: narrow,
				Text:    FormatAgentTurnStallText(cp.Tx, c.Now(), sess.TurnStall),
				About:   fmt.Sprintf("stall %d %d", sess.TurnStall.SinceMs, sess.TurnStall.WarnedAtMs),
				Actions: []noticeAction{cp.keepsWaiting(), cp.stops()},
			}
		case sess.Rollback != nil && !sess.Rollback.Unfinished:
			return cp.rolledBack(*sess.Rollback, narrow)
		}
		return notice{}
	})
}

func (cp chatPane) stops() noticeAction {
	return noticeAction{Label: cp.Tx.AgentStop(), Run: func() { cp.AgentInterruptTurn(cp.sid()) }}
}

// backgroundWork tells of the commands that go on after a turn.
func (cp chatPane) backgroundWork(sess agentproto.Session, now time.Time, narrow bool) notice {
	n := notice{
		Sign: signBusy, Text: cp.Tx.AgentBackgroundTasksRunning(sess.BackgroundTaskCount), OneLine: true,
		About:   fmt.Sprintf("background %d %d", sess.BackgroundTaskCount, sess.BackgroundTaskStalledSinceMs),
		Actions: []noticeAction{cp.stops()},
	}
	if since := sess.BackgroundTaskStalledSinceMs; since > 0 {
		silent := max(time.Minute, now.Sub(time.UnixMilli(since)))
		n.Status, n.Sign, n.OneLine, n.Stacked = "warning", signDot, false, narrow
		n.Text = cp.Tx.AgentBackgroundTasksNoOutput(sess.BackgroundTaskCount, kit.FormatSidebarDuration(cp.Tx, silent))
		n.Actions = []noticeAction{cp.keepsWaiting(), cp.stops()}
	}
	if agentchat.BackgroundTaskRevealItem(cp.Sv.core(), sess.BackgroundTaskItemID) != nil {
		n.JumpHint = cp.Tx.AgentJumpToBackgroundTask()
		n.Jump = func() {
			if item := agentchat.BackgroundTaskRevealItem(cp.Sv.core(), cp.Sess().BackgroundTaskItemID); item != nil {
				cp.agentRevealTimelineItem(cp.Pv, cp.Sv, item)
			}
		}
	}
	return n
}

// rolledBack tells about the last rollback, and offers to undo it where that is
// possible, until the next message is sent.
func (cp chatPane) rolledBack(rb agentproto.SessionRollback, narrow bool) notice {
	long := rb.Summary || rb.Files > 0
	n := notice{Sign: signIcon, Icon: &agentRollbackIcon, Text: cp.Tx.AgentRolledBack(rb.Messages), About: "rollback " + rb.ID, OneLine: !(long && narrow), Stacked: long && narrow}
	if rb.Summary {
		n.Text = cp.Tx.AgentRolledBackSummary(rb.Messages)
	}
	if rb.Files > 0 {
		if strings.HasSuffix(n.Text, ".") { // Chinese puts no space between sentences
			n.Text += " "
		}
		n.Text += cp.Tx.AgentRolledBackFiles(rb.Files)
	}
	undo := cp.Tx.AgentRollbackUndo()
	if rb.Final { // the messages stay removed
		undo = cp.Tx.AgentRollbackUndoFiles()
	}
	if !rb.Final || rb.FilesID != "" {
		n.Actions = []noticeAction{{Label: undo, Run: func() { cp.agentUndoRollback(cp.sid()) }}}
	}
	return n
}

func FormatAgentTurnStallText(tx locales.Messages, now time.Time, st *agentproto.SessionStallState) string {
	if st == nil || st.SinceMs <= 0 {
		return ""
	}
	dur := kit.FormatSidebarDuration(tx, max(time.Minute, now.Sub(time.UnixMilli(st.SinceMs))))
	switch st.Kind {
	case agentproto.StallKindSingleCoreSpin:
		if st.ProcessName != "" && st.ProcessPID > 0 {
			return tx.AgentTurnStallSingleCoreSpin(st.ProcessName, strconv.Itoa(st.ProcessPID), int(math.Round(st.CPUPercent)), dur)
		}
	case agentproto.StallKindIdleProcess:
		if st.ProcessName != "" && st.ProcessPID > 0 {
			return tx.AgentTurnStallIdleProcess(st.ProcessName, strconv.Itoa(st.ProcessPID), dur)
		}
	case agentproto.StallKindChannelSilent:
		return tx.AgentTurnStallChannelSilent(dur)
	}
	if cmd := strings.TrimSpace(st.Command); cmd != "" {
		return tx.AgentTurnStallSilentOutputCmd(dur, cmd)
	}
	return tx.AgentTurnStallSilentOutput(dur)
}
