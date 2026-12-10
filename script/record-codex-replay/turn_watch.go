//go:build !ios && !android

package main

import (
	"context"
	"errors"
	"slices"
	"sync"
)

// turnWatch signals the lifecycle of one turn so a step can wait for the
// moment its steer or interrupt must be sent.
type turnWatch struct {
	started   chan struct{}
	completed chan struct{}
	command   chan struct{}

	startedOnce   sync.Once
	completedOnce sync.Once
	commandOnce   sync.Once

	mu      sync.Mutex
	running map[string]string // command item id -> process id
}

func newTurnWatch() *turnWatch {
	return &turnWatch{
		started:   make(chan struct{}),
		completed: make(chan struct{}),
		command:   make(chan struct{}),
		running:   make(map[string]string),
	}
}

func (w *turnWatch) markStarted()   { w.startedOnce.Do(func() { close(w.started) }) }
func (w *turnWatch) markCompleted() { w.completedOnce.Do(func() { close(w.completed) }) }
func (w *turnWatch) markCommand()   { w.commandOnce.Do(func() { close(w.command) }) }

func (w *turnWatch) isCompleted() bool {
	select {
	case <-w.completed:
		return true
	default:
		return false
	}
}

// awaitStarted returns once the turn is running, or at once if it already ended.
func (w *turnWatch) awaitStarted(ctx context.Context) error {
	select {
	case <-w.started:
		return nil
	case <-w.completed:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (w *turnWatch) awaitCompleted(ctx context.Context) error {
	select {
	case <-w.completed:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (w *turnWatch) awaitCommand(ctx context.Context) error {
	select {
	case <-w.command:
		return nil
	case <-w.completed:
		return errors.New("the turn completed without running a command")
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (w *turnWatch) setRunning(itemID, processID string) {
	w.mu.Lock()
	w.running[itemID] = processID
	w.mu.Unlock()
}

func (w *turnWatch) clearRunning(itemID string) {
	w.mu.Lock()
	delete(w.running, itemID)
	w.mu.Unlock()
}

func (w *turnWatch) runningProcesses() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	ids := make([]string, 0, len(w.running))
	for _, processID := range w.running {
		ids = append(ids, processID)
	}
	slices.Sort(ids)
	return ids
}
