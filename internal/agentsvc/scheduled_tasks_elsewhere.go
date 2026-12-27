//go:build !ios && !android

package agentsvc

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"kong/internal/agentproto"
)

// A scheduled task keeps its timer and its settings on the computer it was
// made on. Each run is a chat of the computer it runs on, and that one tells
// how the run ended (docs/specs/chat-home.md 8).

// scheduledRunTimeout is how long another computer has to open the project's
// folder and start a run.
const scheduledRunTimeout = 2 * time.Minute

// taskElsewhere is what a computer knows of a scheduled task on another one
// whose runs it has.
type taskElsewhere struct {
	Host  string `json:"host"`
	Title string `json:"title,omitempty"`
	AtMs  int64  `json:"at_ms,omitempty"` // of the last run
}

const maxTasksElsewhere = 200

// noteTaskElsewhere remembers whose task a run here is.
func (s *Service) noteTaskElsewhere(task agentproto.ScheduledTask, host string) {
	m := s.schedTasks
	m.mu.Lock()
	defer m.mu.Unlock()
	m.elsewhere[task.ID] = taskElsewhere{Host: host, Title: task.Title, AtMs: s.currentTime().UnixMilli()}
	if len(m.elsewhere) > maxTasksElsewhere {
		oldest := ""
		for id, t := range m.elsewhere {
			if oldest == "" || t.AtMs < m.elsewhere[oldest].AtMs {
				oldest = id
			}
		}
		delete(m.elsewhere, oldest)
	}
	_ = s.saveScheduledTasksLocked()
}

// scheduledTaskHost names the other computer that has a scheduled task, or
// nothing for one of this computer.
func (s *Service) scheduledTaskHost(taskID string) string {
	m := s.schedTasks
	if m == nil || taskID == "" {
		return ""
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, here := m.tasks[taskID]; here {
		return ""
	}
	return m.elsewhere[taskID].Host
}

// taskOfTurn finds the scheduled task a turn was a run of, or that its chat
// belongs to.
func (s *Service) taskOfTurn(sessionID, turnID string) string {
	m := s.schedTasks
	m.mu.Lock()
	attr := m.turnAttributions[sessionID+"\x00"+turnID]
	m.mu.Unlock()
	if attr.TaskID != "" {
		return attr.TaskID
	}
	sess, _, _ := s.store.FindSessionAny(sessionID)
	return strings.TrimSpace(sess.ScheduledTaskID)
}

// noteScheduledTurnEnded tells the scheduled task that a turn belongs to how
// it ended.
func (s *Service) noteScheduledTurnEnded(sessionID, turnID, status, errMsg string) {
	if s == nil || s.schedTasks == nil || sessionID == "" {
		return
	}
	end := agentproto.TurnEnded{SessionID: sessionID, TaskID: s.taskOfTurn(sessionID, turnID), TurnID: turnID, Status: status, Error: errMsg}
	if host := s.scheduledTaskHost(end.TaskID); host != "" {
		s.noteOwner(host, agentproto.PeerNoteTurnEnded, end)
		return
	}
	s.handleScheduledTaskTurnCompleted(end)
}

// scheduledChatDeleted takes the tasks along that go on in a deleted chat.
func (s *Service) scheduledChatDeleted(sess agentproto.Session) {
	s.DeleteScheduledTasksForSession(sess.ID)
	if host := s.scheduledTaskHost(strings.TrimSpace(sess.ScheduledTaskID)); host != "" {
		s.noteOwner(host, agentproto.PeerNoteChatDeleted, agentproto.ChatDeleted{SessionID: sess.ID})
	}
}

func (s *Service) applyChatDeleted(_ context.Context, _ string, in agentproto.ChatDeleted) error {
	s.DeleteScheduledTasksForSession(in.SessionID)
	return nil
}

// scheduledRunComputer picks where a task runs: a Workflow on the computer of
// the project, a chat with the one it goes on in,
// on the computer the user picked, on one that meets its requirements, or
// here. It is empty for this computer.
func (s *Service) scheduledRunComputer(ctx context.Context, task agentproto.ScheduledTask) (string, error) {
	device := ""
	switch selection, needs := task.UserSelection, task.DeviceRequirements; {
	case task.Flow != nil:
		device = task.ProjectHost
	case continuesChat(task):
		device = task.SessionHost
	case selection != nil && strings.TrimSpace(selection.ServerID) != "":
		device = selection.ServerID
	case needs != nil || selection != nil && selection.DeviceRequirements != nil:
		if needs == nil {
			needs = selection.DeviceRequirements
		}
		if s.elsewhere.selectTaskDevice == nil {
			return "", fmt.Errorf("%w: automatic selection is not configured", ErrTaskDeviceUnavailable)
		}
		var err error
		if device, err = s.elsewhere.selectTaskDevice(ctx, *agentproto.CloneDeviceRequirements(needs), ""); err != nil {
			return "", fmt.Errorf("%w: %w", ErrTaskDeviceUnavailable, err)
		}
		if strings.TrimSpace(device) == "" {
			return "", fmt.Errorf("%w: no matching device", ErrTaskDeviceUnavailable)
		}
	}
	return s.otherDevice(device), nil
}

// continuesChat reports a task whose next run goes to a chat it has.
func continuesChat(task agentproto.ScheduledTask) bool {
	return task.SessionID != "" && agentproto.EffectiveScheduledTaskThreadMode(task.ThreadMode, task.SessionID) != agentproto.ScheduledThreadModeNewThread
}

// dispatchScheduledTaskRun starts a run on the computer it belongs on, and
// names that one unless it is this one.
func (s *Service) dispatchScheduledTaskRun(ctx context.Context, run agentproto.ScheduledRun) (device string, out agentproto.ScheduledRunStarted, err error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if device, err = s.scheduledRunComputer(ctx, run.Task); err != nil {
		return "", out, err
	}
	// The computer is chosen: where the chat lives, its agent runs.
	run.Task = run.Task.Clone()
	run.Task.DeviceRequirements, run.Task.Webhook = nil, nil
	if sel := run.Task.UserSelection; sel != nil {
		sel.ServerID, sel.DeviceRequirements = "", nil
	}
	out, err = s.startRunOn(ctx, device, run)
	return device, out, err
}

func (s *Service) startRunOn(ctx context.Context, device string, run agentproto.ScheduledRun) (out agentproto.ScheduledRunStarted, err error) {
	if device == "" {
		return s.StartScheduledRun(ctx, run)
	}
	run.Host = s.thisComputer()
	run.Task.ProjectHost = firstNonEmptyString(run.Task.ProjectHost, run.Host)
	s.elsewhere.directory.mu.RLock()
	start := s.elsewhere.directory.ScheduledRun
	s.elsewhere.directory.mu.RUnlock()
	err = ErrPeerOffline
	if start != nil {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), scheduledRunTimeout)
		defer cancel()
		out, err = start(ctx, device, run)
	}
	if errors.Is(err, ErrPeerOffline) {
		err = fmt.Errorf("%s, where this task runs, was offline", s.computerName(device))
	}
	return out, err
}

// StartScheduledRun starts a run of a scheduled task on this computer.
func (s *Service) StartScheduledRun(ctx context.Context, run agentproto.ScheduledRun) (out agentproto.ScheduledRunStarted, err error) {
	if s == nil || s.schedTasks == nil {
		return out, errors.New("scheduled task service unavailable")
	}
	task := run.Task
	if task.ProjectHost == s.thisComputer() {
		task.ProjectHost = ""
	}
	if task.Flow != nil {
		run.Task = task
		return s.startScheduledFlow(ctx, run)
	}
	if run.Host != "" {
		s.noteTaskElsewhere(task, run.Host)
	}
	if continuesChat(task) {
		if run.Repeats {
			if out.Waiting = s.queuedOccurrenceStatus(task.ID, task.SessionID); out.Waiting != "" {
				return out, nil
			}
		}
		if snap, tagged, err := s.store.SetSessionScheduledTaskID(task.SessionID, task.ID); err == nil && tagged {
			s.notifyIndexChanged(snap)
		}
		s.runWorksOnIssue(task)
		sent, err := s.EnqueueTurn(ctx, agentproto.StartTurnOptions{
			SessionID:       task.SessionID,
			Prompt:          run.Prompt,
			ScheduledTaskID: task.ID,
			FreshContext:    task.ThreadMode == agentproto.ScheduledThreadModeFreshSession,
			SkipTranslation: true,
		})
		if err != nil {
			return out, err
		}
		out.SessionID, out.TurnID = task.SessionID, sent.TurnID
		return out, nil
	}

	sess, err := s.createScheduledTaskSession(ctx, task)
	if err != nil {
		return out, err
	}
	out.SessionID = sess.ID
	if _, out.TurnID, err = s.StartTurnWithOptions(ctx, sess.ID, run.Prompt, agentproto.TurnOptions{
		Engine:          task.Engine,
		Model:           task.Model,
		ReasoningEffort: task.ReasoningEffort,
		ServiceTier:     task.ServiceTier,
		RuntimeMode:     task.RuntimeMode,
		TitleSeed:       task.Title,
		ScheduledTaskID: task.ID,
		Translation:     agentproto.TranslationSkip,
	}); err != nil {
		out.Error = err.Error()
	}
	return out, nil
}
