//go:build !unix

package usagesvc

import (
	"context"
	"time"
)

type grokAuthLock struct{}

func acquireGrokAuthLock(ctx context.Context, _ string, _ time.Time, _ time.Duration) (*grokAuthLock, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return &grokAuthLock{}, nil
}

func (l *grokAuthLock) Close() error {
	return nil
}
