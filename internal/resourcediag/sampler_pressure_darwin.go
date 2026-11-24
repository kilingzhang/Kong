//go:build darwin && !ios

package resourcediag

import (
	"errors"
	"sync"
	"sync/atomic"

	"github.com/ebitengine/purego"
)

type pressureSymbols struct {
	sourceType uintptr
	create     func(uintptr, uintptr, uintptr, uintptr) uintptr
	setContext func(uintptr, uintptr)
	setHandler func(uintptr, uintptr)
	getQueue   func(int64, uintptr) uintptr
	activate   func(uintptr)
	cancel     func(uintptr)
	release    func(uintptr)
}

var loadPressureWatcher = sync.OnceValues(func() (pressureSymbols, error) {
	var symbols pressureSymbols
	err := loadDarwinFunctions(map[string]any{
		"dispatch_source_create":              &symbols.create,
		"dispatch_set_context":                &symbols.setContext,
		"dispatch_source_set_event_handler_f": &symbols.setHandler,
		"dispatch_get_global_queue":           &symbols.getQueue,
		"dispatch_activate":                   &symbols.activate,
		"dispatch_source_cancel":              &symbols.cancel,
		"dispatch_release":                    &symbols.release,
	})
	if err != nil {
		return symbols, err
	}
	library, err := libSystem()
	if err != nil {
		return symbols, err
	}
	symbols.sourceType, err = purego.Dlsym(library, "_dispatch_source_type_memorypressure")
	return symbols, err
})

var (
	pressureWatcherID atomic.Uintptr
	pressureEvents    sync.Map // ID -> chan struct{}
)

var dispatchPressureCallback = sync.OnceValue(func() uintptr {
	return purego.NewCallback(func(id uintptr) {
		if value, registered := pressureEvents.Load(id); registered {
			select {
			case value.(chan struct{}) <- struct{}{}:
			default:
			}
		}
	})
})

// WatchPressure delivers native memory pressure events, including recovery.
// Notifications are serialized and may be coalesced. Stop may be called from
// notify and can leave an in-flight notification to finish.
func WatchPressure(notify func()) (stop func(), err error) {
	if notify == nil {
		return nil, errors.New("memory pressure notification callback is required")
	}
	symbols, err := loadPressureWatcher()
	if err != nil {
		return nil, err
	}
	const mask = memoryPressureNormal | memoryPressureWarning | memoryPressureCritical
	source := symbols.create(symbols.sourceType, 0, mask, symbols.getQueue(0, 0))
	if source == 0 {
		return nil, errors.New("create memory pressure dispatch source")
	}
	id := pressureWatcherID.Add(1)
	events := make(chan struct{}, 1)
	done := make(chan struct{})
	pressureEvents.Store(id, events)
	symbols.setContext(source, id)
	symbols.setHandler(source, dispatchPressureCallback())
	symbols.activate(source)
	go func() {
		for {
			select {
			case <-done:
				return
			case <-events:
				select {
				case <-done:
					return
				default:
					notify()
				}
			}
		}
	}()
	return sync.OnceFunc(func() {
		close(done)
		pressureEvents.Delete(id)
		symbols.cancel(source)
		symbols.release(source)
	}), nil
}
