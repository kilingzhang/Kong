//go:build !ios && !android

package codex

import (
	"context"
	"errors"
	"strings"

	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"
)

// ConfiguredDefaultModel returns the model Codex resolves from its effective
// configuration when a thread or turn does not pin one. This can differ from
// the model catalog's recommended default, which may be a display alias that
// the configured provider route cannot serve.
func (d *Driver) ConfiguredDefaultModel(ctx context.Context, _, _ string) (string, error) {
	if d == nil {
		return "", errors.New("codex driver is nil")
	}
	proc, _, _, err := d.ensureProcess(ctx)
	if err != nil {
		return "", err
	}
	if proc == nil || proc.Client == nil || proc.Client.Config == nil {
		return "", errors.New("codex config service unavailable")
	}
	resp, err := withAppServerDeadline(d, ctx, proc, "config/read", func(rpcCtx context.Context) (protocol.ConfigReadResponse, error) {
		return proc.Client.Config.Read(rpcCtx, protocol.ConfigReadParams{})
	})
	if err != nil {
		return "", err
	}
	if resp.Config == nil || resp.Config.Model == nil {
		return "", errors.New("codex config has no default model")
	}
	model := strings.TrimSpace(*resp.Config.Model)
	if model == "" {
		return "", errors.New("codex config default model is empty")
	}
	return model, nil
}
