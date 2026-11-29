package fakeagent

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"
)

// BackgroundCommandSpec configures a long-lived background command managed by fakeagent.
type BackgroundCommandSpec struct {
	TaskID        string
	ItemID        string
	Command       string
	Cwd           string
	Actions       []CommandAction
	InitialOutput string
	InitialDeltas []string
	Ticks         []string
	TickFunc      func(tick int, elapsed time.Duration) string
	TickInterval  time.Duration
	MaxTicks      int
	StopOutput    string
}

type backgroundTask struct {
	taskID     string
	itemID     string
	turnID     string
	spec       BackgroundCommandSpec
	startedAt  time.Time
	cancel     context.CancelFunc
	doneCh     chan struct{}
	output     strings.Builder
	mu         sync.Mutex
	settled    bool
	finishOnce sync.Once
}

// RunningBackgroundCount returns the number of currently active background commands on s.
func (s *Session) RunningBackgroundCount() int {
	s.bgMu.Lock()
	defer s.bgMu.Unlock()
	return len(s.bgTasks)
}

// StartBackgroundCommand launches a background command that keeps streaming logs after the turn ends
// until it reaches MaxTicks, StopTask stops it, or the session closes.
func (c *TurnController) StartBackgroundCommand(spec BackgroundCommandSpec) error {
	if !c.sess.client.Capabilities().SupportsBackgroundTasks {
		return ErrUnsupported
	}
	taskID := strings.TrimSpace(spec.TaskID)
	if taskID == "" {
		taskID = fmt.Sprintf("bg-task-%d", c.sess.nextSeq())
	}
	itemID := strings.TrimSpace(spec.ItemID)
	if itemID == "" {
		itemID = fmt.Sprintf("%s-cmd-bg-%d", c.turn.turnID, c.sess.nextSeq())
	}
	cwd := strings.TrimSpace(spec.Cwd)
	if cwd == "" {
		cwd = c.sess.cwd
	}
	tickInterval := spec.TickInterval
	if tickInterval <= 0 {
		tickInterval = 25 * time.Millisecond
	}
	maxTicks := spec.MaxTicks
	if maxTicks <= 0 {
		if len(spec.Ticks) > 0 {
			maxTicks = len(spec.Ticks)
		} else {
			maxTicks = 240
		}
	}
	spec.TaskID = taskID
	spec.ItemID = itemID
	spec.Cwd = cwd
	spec.TickInterval = tickInterval
	spec.MaxTicks = maxTicks

	ctx, cancel := context.WithCancel(context.Background())
	task := &backgroundTask{
		taskID:    taskID,
		itemID:    itemID,
		turnID:    c.turn.turnID,
		spec:      spec,
		startedAt: time.Now(),
		cancel:    cancel,
		doneCh:    make(chan struct{}),
	}
	if spec.InitialOutput != "" {
		task.output.WriteString(spec.InitialOutput)
	}

	c.sess.bgMu.Lock()
	if c.sess.bgTasks == nil {
		c.sess.bgTasks = make(map[string]*backgroundTask)
	}
	c.sess.bgTasks[taskID] = task
	runningCount := len(c.sess.bgTasks)
	c.sess.bgMu.Unlock()

	c.EmitCommand(CommandEvent{
		TurnID:     c.turn.turnID,
		ItemID:     itemID,
		ProcessID:  taskID,
		Command:    spec.Command,
		Cwd:        cwd,
		Output:     spec.InitialOutput,
		Status:     "running",
		Background: true,
		Actions:    slicesClone(spec.Actions),
	})
	for _, delta := range spec.InitialDeltas {
		if delta == "" {
			continue
		}
		task.mu.Lock()
		task.output.WriteString(delta)
		task.mu.Unlock()
		c.sess.EmitCommandOutputDelta(c.turn.turnID, itemID, delta)
	}
	c.sess.emit(BackgroundTasksChangedEvent{
		SessionID:    c.turn.sessionID,
		TurnID:       c.turn.turnID,
		RunningCount: runningCount,
		TaskID:       taskID,
		Action:       "started",
	})

	go c.sess.runBackgroundTask(ctx, task)
	return nil
}

func (s *Session) runBackgroundTask(ctx context.Context, task *backgroundTask) {
	defer close(task.doneCh)
	ticker := time.NewTicker(task.spec.TickInterval)
	defer ticker.Stop()

	for tick := 0; tick < task.spec.MaxTicks; tick++ {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if !s.Alive() {
				return
			}
			var line string
			switch {
			case task.spec.TickFunc != nil:
				line = task.spec.TickFunc(tick, time.Since(task.startedAt))
			case len(task.spec.Ticks) > 0:
				line = task.spec.Ticks[tick%len(task.spec.Ticks)]
			}
			if line == "" {
				continue
			}
			task.mu.Lock()
			settled := task.settled
			if !settled {
				if task.output.Len() > 0 && !strings.HasSuffix(task.output.String(), "\n") {
					task.output.WriteByte('\n')
				}
				task.output.WriteString(line)
				if !strings.HasSuffix(line, "\n") {
					task.output.WriteByte('\n')
				}
			}
			task.mu.Unlock()
			if settled {
				return
			}
			delta := line
			if !strings.HasSuffix(delta, "\n") {
				delta += "\n"
			}
			s.EmitCommandOutputDelta(task.turnID, task.itemID, delta)
		}
	}

	s.settleBackgroundTask(task, false, "")
}

func (s *Session) settleBackgroundTask(task *backgroundTask, stopped bool, extraOutput string) bool {
	var settledHere bool
	task.finishOnce.Do(func() {
		settledHere = true
		task.cancel()

		s.bgMu.Lock()
		delete(s.bgTasks, task.taskID)
		runningCount := len(s.bgTasks)
		s.bgMu.Unlock()

		task.mu.Lock()
		task.settled = true
		if extraOutput != "" {
			if task.output.Len() > 0 && !strings.HasSuffix(task.output.String(), "\n") {
				task.output.WriteByte('\n')
			}
			task.output.WriteString(extraOutput)
			if !strings.HasSuffix(extraOutput, "\n") {
				task.output.WriteByte('\n')
			}
		}
		fullOutput := task.output.String()
		task.mu.Unlock()

		status := "completed"
		exitCode := int32(0)
		action := "completed"
		if stopped {
			status = "interrupted"
			exitCode = 130
			action = "stopped"
		}
		s.emit(CommandEvent{
			SessionID:  s.sessionID,
			TurnID:     task.turnID,
			ItemID:     task.itemID,
			ProcessID:  task.taskID,
			Command:    task.spec.Command,
			Cwd:        task.spec.Cwd,
			Output:     fullOutput,
			Status:     status,
			ExitCode:   &exitCode,
			DurationMs: time.Since(task.startedAt).Milliseconds(),
			Background: true,
			Actions:    slicesClone(task.spec.Actions),
		})
		s.emit(BackgroundTasksChangedEvent{
			SessionID:    s.sessionID,
			TurnID:       task.turnID,
			RunningCount: runningCount,
			TaskID:       task.taskID,
			Action:       action,
		})
	})
	return settledHere
}

// StopBackgroundTask cancels matching background tasks (by taskID or itemID; empty stops all)
// and returns the stopped task IDs.
func (s *Session) StopBackgroundTask(taskID, reason string) []string {
	want := strings.TrimSpace(taskID)
	s.bgMu.Lock()
	var targets []*backgroundTask
	for id, task := range s.bgTasks {
		if want == "" || want == id || want == task.itemID {
			targets = append(targets, task)
		}
	}
	s.bgMu.Unlock()

	var stopped []string
	for _, task := range targets {
		extra := strings.TrimSpace(reason)
		if extra == "" {
			extra = strings.TrimSpace(task.spec.StopOutput)
		}
		if extra == "" {
			extra = "Stopped from UI."
		}
		if s.settleBackgroundTask(task, true, extra) {
			stopped = append(stopped, task.taskID)
		}
		<-task.doneCh
	}
	return stopped
}

func slicesClone[T any](in []T) []T {
	if len(in) == 0 {
		return nil
	}
	out := make([]T, len(in))
	copy(out, in)
	return out
}
