//go:build !darwin && !windows && !ios && !android

package serverui

import (
	"context"
	"errors"

	"kong/internal/kongproto"
)

func run(ctx context.Context, opts Options) error {
	markReady()
	if opts.OnReady != nil {
		opts.OnReady()
	}
	<-ctx.Done()
	return nil
}

func quit() {}

func showConfirm(context.Context, string, string) (bool, error) {
	return false, errors.New("serverui: dialogs are only available on macOS")
}

func (i *Indicator) show(context.Context, kongproto.RemoteHostIndicatorSummary) error {
	return errors.New("serverui: the sharing indicator is only available on macOS")
}

func (i *Indicator) update(kongproto.RemoteHostIndicatorSummary) {}

func (i *Indicator) hide() {}
