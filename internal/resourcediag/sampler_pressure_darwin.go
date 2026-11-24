//go:build darwin && !ios

package resourcediag

import (
	"errors"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ebitengine/purego"
)

type pressureSymbols struct {
	sourceType uintptr
	create     func(uintptr, uintptr, uintptr, uintptr) uintptr
	setContext func(uintptr, uintptr)
	setHandler func(uintptr, uintptr)
	getData    func(uintptr) uintptr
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
		"dispatch_source_get_data":            &symbols.getData,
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
	pressureEvents    sync.Map // ID -> func()
)

var dispatchPressureCallback = sync.OnceValue(func() uintptr {
	return purego.NewCallback(func(id uintptr) {
		if value, registered := pressureEvents.Load(id); registered {
			value.(func())()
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
	return WatchPressureEvents(func(PressureEvent) { notify() })
}

// WatchPressureEvents reports the native flags copied inside the dispatch
// handler. macOS may combine changes into a single delivery.
func WatchPressureEvents(notify func(PressureEvent)) (stop func(), err error) {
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
	pressureEvents.Store(id, func() {
		flags := PressureFlags(symbols.getData(source) & mask)
		notify(PressureEvent{At: time.Now().UTC(), Flags: flags})
	})
	symbols.setContext(source, id)
	symbols.setHandler(source, dispatchPressureCallback())
	symbols.activate(source)
	return sync.OnceFunc(func() {
		pressureEvents.Delete(id)
		symbols.cancel(source)
		symbols.release(source)
	}), nil
}
