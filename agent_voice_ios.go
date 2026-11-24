//go:build ios

package main

import (
	"errors"
	"sync"
	"time"

	"kong/internal/mobilevoice"
)

func agentVoiceSupported() bool { return true }

func newPlatformVoiceRecorder() agentVoiceRecorder {
	return &iosVoiceRecorder{}
}

type iosVoiceRecorder struct {
	mu        sync.Mutex
	svc       mobilevoice.Service
	recording bool
	startedAt time.Time
}

func (r *iosVoiceRecorder) ensureServiceLocked() (mobilevoice.Service, error) {
	if r.svc != nil {
		return r.svc, nil
	}
	svc, err := mobilevoice.NewService()
	if err != nil {
		return nil, err
	}
	r.svc = svc
	return svc, nil
}

func (r *iosVoiceRecorder) Start(outWAVPath string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.recording {
		return errors.New("voice recorder already active")
	}
	svc, err := r.ensureServiceLocked()
	if err != nil {
		return err
	}
	if err := svc.StartRecording(outWAVPath, 0, false); err != nil {
		return err
	}
	r.recording = true
	r.startedAt = time.Now()
	return nil
}

func (r *iosVoiceRecorder) Stop() (int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.recording || r.svc == nil {
		return 0, nil
	}
	r.recording = false
	durMs, err := r.svc.StopRecording()
	_ = r.svc.Close()
	r.svc = nil
	return durMs, err
}

func (r *iosVoiceRecorder) Cancel() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.recording = false
	if r.svc == nil {
		return nil
	}
	err := r.svc.CancelRecording()
	_ = r.svc.Close()
	r.svc = nil
	return err
}

func (r *iosVoiceRecorder) Level() float32 {
	r.mu.Lock()
	svc := r.svc
	active := r.recording
	r.mu.Unlock()
	if !active || svc == nil {
		return 0
	}
	st, err := svc.Metering()
	if err != nil {
		return 0
	}
	return agentClampUnitFloat32(float32(st.Level))
}

func (r *iosVoiceRecorder) Elapsed() time.Duration {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.recording || r.startedAt.IsZero() {
		return 0
	}
	return max(0, time.Since(r.startedAt))
}

func (r *iosVoiceRecorder) Recording() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.recording
}
