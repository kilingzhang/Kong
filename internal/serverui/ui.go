//go:build !ios && !android

// Package serverui runs the hidden macOS event loop of Kong Server: it owns the
// menu-bar sharing indicator, the local stop entry and the local confirmation
// dialogs. It never shows a Dock icon or a main window.
package serverui

import (
	"context"
	"sync"
	"time"

	"kong/internal/kongd"
)

// Options configures the server UI.
type Options struct {
	// OnStopAll is the local emergency stop for every stream and lease.
	OnStopAll func()
	// OnQuit ends the server process from the local menu.
	OnQuit func()
	// OnReady runs once the native event loop can create the sharing
	// indicator. It is how the server learns that the local stop entry is
	// usable even while nothing is being shared.
	OnReady func()
}

var (
	readyOnce sync.Once
	readyCh   = make(chan struct{})
)

func markReady() {
	readyOnce.Do(func() { close(readyCh) })
}

// WaitReady blocks until App.Run has started the native event loop.
func WaitReady(ctx context.Context) error {
	select {
	case <-readyCh:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Ready reports whether the event loop is up.
func Ready() bool {
	select {
	case <-readyCh:
		return true
	default:
		return false
	}
}

// Confirmer shows a local modal dialog. Remote input cannot satisfy it: the
// dialog belongs to the Kong Server process and the input guard rejects
// synthetic events aimed at it.
type Confirmer struct{}

// ConfirmLocalAction asks the logged-in Mac user.
func (Confirmer) ConfirmLocalAction(ctx context.Context, title, message string) (bool, error) {
	if err := WaitReady(ctx); err != nil {
		return false, err
	}
	return showConfirm(ctx, title, message)
}

// Indicator implements kongd.RemoteHostIndicator with a menu-bar item.
type Indicator struct {
	mu      sync.Mutex
	opts    Options
	shown   bool
	summary kongd.RemoteHostIndicatorSummary
}

// NewIndicator builds the on-demand sharing indicator.
func NewIndicator(opts Options) *Indicator {
	return &Indicator{opts: opts}
}

func (i *Indicator) Show(ctx context.Context, summary kongd.RemoteHostIndicatorSummary) error {
	if err := WaitReady(ctx); err != nil {
		return kongd.RemoteHostAPIError(kongd.ErrCodeIndicatorUnavailable, "The sharing indicator is not available.")
	}
	return i.show(ctx, summary)
}

func (i *Indicator) Update(summary kongd.RemoteHostIndicatorSummary) {
	i.mu.Lock()
	i.summary = summary
	shown := i.shown
	i.mu.Unlock()
	if shown {
		i.update(summary)
	}
}

func (i *Indicator) Hide() {
	i.mu.Lock()
	shown := i.shown
	i.shown = false
	i.summary = kongd.RemoteHostIndicatorSummary{}
	i.mu.Unlock()
	if shown {
		i.hide()
	}
}

// Quit ends the event loop.
func Quit() {
	quit()
}

// Run starts the hidden event loop. It must run on the main goroutine.
func Run(ctx context.Context, opts Options) error {
	return run(ctx, opts)
}

// sleepCtx is a small helper for platform files.
func sleepCtx(ctx context.Context, d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-t.C:
	}
}
