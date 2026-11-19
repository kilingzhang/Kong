//go:build !darwin || ios

package main

import (
	"errors"
	"time"
)

type unsupportedVoiceRecorder struct{}

func agentVoiceSupported() bool { return false }

func newPlatformVoiceRecorder() agentVoiceRecorder {
	return unsupportedVoiceRecorder{}
}

func (unsupportedVoiceRecorder) Start(string) error     { return errors.ErrUnsupported }
func (unsupportedVoiceRecorder) Stop() (int64, error)   { return 0, errors.ErrUnsupported }
func (unsupportedVoiceRecorder) Cancel() error          { return nil }
func (unsupportedVoiceRecorder) Level() float32         { return 0 }
func (unsupportedVoiceRecorder) Elapsed() time.Duration { return 0 }
func (unsupportedVoiceRecorder) Recording() bool        { return false }
