package fakeagent

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"
)

// SubagentSpec describes one child subagent session spawned during a parent turn.
type SubagentSpec struct {
	SubagentID string
	ItemID     string
	AgentPath  string
	Title      string
	TaskType   string
	Role       string
	Prompt     string
	Model      string
	Effort     string
	Script     TurnScript
}

// SubagentResult reports the outcome of one spawned child subagent session.
type SubagentResult struct {
	Spec           SubagentSpec
	ChildSessionID string
	ChildThreadID  string
	Status         string // "completed", "failed", "interrupted"
	Output         string
}

func (t *activeTurn) addChild(child *Session) {
	if child == nil {
		return
	}
	t.childMu.Lock()
	t.children = append(t.children, child)
	t.childMu.Unlock()
}

func (c *TurnController) interruptChildSubagents() {
	c.turn.childMu.Lock()
	children := append([]*Session(nil), c.turn.children...)
	c.turn.children = nil
	c.turn.childMu.Unlock()

	for _, child := range children {
		_ = child.InterruptTurn("")
	}
}

// RunSubagents spawns real child fakeagent sessions in parallel, delivers child events
// to Client.OnChildSessionEvent, settles parent SubagentEvent cards, and cancels child turns
// automatically on parent steer/interrupt.
func (c *TurnController) RunSubagents(ctx context.Context, specs []SubagentSpec) []SubagentResult {
	if len(specs) == 0 {
		return nil
	}
	if ctx == nil {
		ctx = c.turn.ctx
	}
	childCtx, cancelChildren := context.WithCancel(ctx)
	defer cancelChildren()

	results := make([]SubagentResult, len(specs))
	var wg sync.WaitGroup

	for idx, spec := range specs {
		i := idx
		sp := spec
		if strings.TrimSpace(sp.SubagentID) == "" {
			sp.SubagentID = fmt.Sprintf("%s-sub-%d", c.turn.turnID, i+1)
		}
		if strings.TrimSpace(sp.ItemID) == "" {
			sp.ItemID = fmt.Sprintf("%s-sub-item-%d", c.turn.turnID, i+1)
		}
		meta := ParentSubagentMeta{
			ParentSessionID: c.turn.sessionID,
			ParentTurnID:    c.turn.turnID,
			SubagentID:      sp.SubagentID,
			AgentPath:       sp.AgentPath,
			Role:            sp.Role,
			TaskType:        sp.TaskType,
			Title:           sp.Title,
		}

		var (
			resMu     sync.Mutex
			lastReply string
			lastErr   string
		)
		childSess := c.sess.OpenChildSession(meta, SessionConfig{
			Cwd:    c.sess.cwd,
			Model:  sp.Model,
			Effort: sp.Effort,
			OnEvent: func(ev Event) {
				switch e := ev.(type) {
				case TextCompletedEvent:
					if e.Phase == "" && strings.TrimSpace(e.Text) != "" {
						resMu.Lock()
						lastReply = e.Text
						resMu.Unlock()
					}
				case TurnCompletedEvent:
					if e.ErrorMessage != "" {
						resMu.Lock()
						lastErr = e.ErrorMessage
						resMu.Unlock()
					}
				}
			},
			OnInteraction: c.sess.onInteraction,
			DefaultTurn:   sp.Script,
		})
		c.turn.addChild(childSess)

		startedAt := time.Now().UnixMilli()
		baseEv := SubagentEvent{
			SessionID:      c.turn.sessionID,
			TurnID:         c.turn.turnID,
			ItemID:         sp.ItemID,
			SubagentID:     sp.SubagentID,
			ChildSessionID: childSess.SessionID(),
			ChildThreadID:  childSess.ThreadID(),
			AgentPath:      sp.AgentPath,
			Title:          sp.Title,
			TaskType:       sp.TaskType,
			Role:           sp.Role,
			Prompt:         sp.Prompt,
			Model:          childSess.Model(),
			Effort:         childSess.Effort(),
			StartedAtMs:    startedAt,
		}
		baseEv.Status = "spawning"
		c.EmitSubagent(baseEv)
		baseEv.Status = "running"
		c.EmitSubagent(baseEv)

		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := childSess.StartTurn(childCtx, TurnInput{
				Prompt: sp.Prompt,
				Model:  childSess.Model(),
				Effort: childSess.Effort(),
			})
			if err == nil {
				_ = childSess.WaitIdle(childCtx)
			}
			if childCtx.Err() != nil {
				_ = childSess.InterruptTurn("")
			}

			resMu.Lock()
			outText := strings.TrimSpace(lastReply)
			errText := strings.TrimSpace(lastErr)
			resMu.Unlock()

			finalStatus := "completed"
			if childCtx.Err() != nil {
				finalStatus = "interrupted"
			} else if err != nil || errText != "" {
				finalStatus = "failed"
				if outText == "" {
					outText = errText
					if outText == "" && err != nil {
						outText = err.Error()
					}
				}
			}

			doneEv := baseEv
			doneEv.Status = finalStatus
			doneEv.Result = outText
			doneEv.CompletedAtMs = time.Now().UnixMilli()
			c.EmitSubagent(doneEv)

			results[i] = SubagentResult{
				Spec:           sp,
				ChildSessionID: childSess.SessionID(),
				ChildThreadID:  childSess.ThreadID(),
				Status:         finalStatus,
				Output:         outText,
			}
		}()
	}

	waitDone := make(chan struct{})
	go func() {
		wg.Wait()
		close(waitDone)
	}()

	select {
	case <-waitDone:
	case in := <-c.turn.steerCh:
		cancelChildren()
		<-waitDone
		c.acceptSteer(in)
		c.turn.mu.Lock()
		c.turn.deferredSteer = &in
		c.turn.mu.Unlock()
	case <-ctx.Done():
		cancelChildren()
		<-waitDone
	}
	return results
}
