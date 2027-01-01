package voice

import (
	"context"
	"sync"

	"github.com/egoist/mygo/plugins/permissionflow"

	"kong/internal/mobilevoice"
)

// LiveUpdate is what has been heard so far.
type LiveUpdate struct {
	Words string
	// Level is how loud it is, from 0 to 1.
	Level float64
	// Done is set once Words is complete. Nothing follows it, nor an Error.
	Done  bool
	Error ErrorCode
}

// Live is one time of listening whose words show while they are said.
type Live struct {
	cancel context.CancelFunc
	mu     sync.Mutex
	svc    mobilevoice.Service
	// ended is set after the last news, and finishing when the user is done
	// before the microphone is even on.
	ended     bool
	finishing bool
	on        func(LiveUpdate)
}

// Listen writes down what the user says until Finish or Cancel. on may run on
// any goroutine.
func (c *Controller) Listen(on func(LiveUpdate)) *Live {
	ctx, cancel := context.WithCancel(context.Background())
	l := &Live{cancel: cancel, on: on}
	c.StopAudioPlayback()
	builtInMic := c.host.PreferBuiltInMic()
	factory := c.DictationServiceFactory
	askMicrophone := factory == nil
	if factory == nil {
		factory = mobilevoice.NewService
	}
	go func() {
		if askMicrophone && !microphoneAllowed(ctx) {
			l.tell(LiveUpdate{Error: ErrMicDenied})
			return
		}
		svc, err := factory()
		if err != nil {
			l.tell(LiveUpdate{Error: ErrUnavailable})
			return
		}
		if info, err := svc.SpeechAvailable(); err != nil || !info.Available {
			_ = svc.Close()
			l.tell(LiveUpdate{Error: ErrUnavailable})
			return
		}
		allowed, err := svc.SpeechAuthorized()
		if err == nil && !allowed {
			allowed, err = svc.RequestSpeechPermission(ctx)
		}
		if err != nil || !allowed {
			_ = svc.Close()
			l.tell(LiveUpdate{Error: ErrSpeechDenied})
			return
		}
		l.start(svc, builtInMic)
	}()
	return l
}

func microphoneAllowed(ctx context.Context) bool {
	st, err := permissionflow.Check(permissionflow.Microphone)
	if err == nil && st != permissionflow.Granted && st != permissionflow.Denied {
		st, err = permissionflow.Request(ctx, permissionflow.Microphone)
	}
	return err == nil && st == permissionflow.Granted
}

func (l *Live) start(svc mobilevoice.Service, builtInMic bool) {
	l.mu.Lock()
	if l.ended || l.finishing {
		done := l.finishing && !l.ended
		l.mu.Unlock()
		_ = svc.Close()
		if done {
			l.tell(LiveUpdate{Done: true})
		}
		return
	}
	l.svc = svc
	l.mu.Unlock()
	if err := svc.Listen("", nil, builtInMic, func(h mobilevoice.Heard) {
		up := LiveUpdate{Words: h.Words, Level: h.Level, Done: h.Done}
		if h.Error != "" {
			up.Error = ErrTranscriptionFailed
		}
		l.tell(up)
	}); err != nil {
		l.tell(LiveUpdate{Error: ErrStartFailed})
	}
}

func (l *Live) tell(up LiveUpdate) {
	l.mu.Lock()
	if l.ended {
		l.mu.Unlock()
		return
	}
	var svc mobilevoice.Service
	if up.Done || up.Error != "" {
		l.ended = true
		svc, l.svc = l.svc, nil
	}
	l.mu.Unlock()
	l.on(up)
	if svc != nil {
		// Not from inside its own callback.
		go func() { _ = svc.Close() }()
	}
}

// Finish ends listening. The complete words follow.
func (l *Live) Finish() {
	l.mu.Lock()
	svc := l.svc
	l.finishing = true
	l.mu.Unlock()
	if svc != nil {
		_ = svc.FinishListening()
	}
}

// Cancel ends listening without another word.
func (l *Live) Cancel() {
	l.mu.Lock()
	svc := l.svc
	l.svc, l.ended = nil, true
	l.mu.Unlock()
	l.cancel()
	if svc != nil {
		go func() { _ = svc.Close() }()
	}
}
