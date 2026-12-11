package wireinspector

import (
	"context"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

type fakeHost struct {
	engines         map[string]string
	openSessions    map[string]bool
	popoverSessions map[string]bool
	hasBackend      bool
	serverGen       uint64
	traceCalls      int
	turnCalls       int
	lastAfterOffset int64
	traceFn         func(ctx context.Context, sessionID string, afterOffset int64, limit int) (agentproto.CodexWireTraceSnapshot, error)
	turnFn          func(ctx context.Context, sessionID string, turnIndex int) (agentproto.CodexWireTurnDetailResult, error)
	invalidations   int
	toasts          []string
	locale          string
}

func newFakeHost() *fakeHost {
	return &fakeHost{
		engines:         make(map[string]string),
		openSessions:    make(map[string]bool),
		popoverSessions: make(map[string]bool),
		hasBackend:      true,
		serverGen:       1,
		locale:          "en",
	}
}

func (f *fakeHost) Tx(_ *ui.Context) locales.Messages {
	return locales.In(f.locale)
}

func (f *fakeHost) MonoFontFamily() string {
	return "Menlo"
}

func (f *fakeHost) MotionDisabled(_ *ui.Context) bool {
	return true
}

func (f *fakeHost) SessionEngine(sessionID string) (string, bool) {
	eng, ok := f.engines[sessionID]
	return eng, ok
}

func (f *fakeHost) IsWireInspectorOpenForSession(sessionID string) bool {
	return f.openSessions[sessionID]
}

func (f *fakeHost) IsContextPopoverOpenForSession(sessionID string) bool {
	return f.popoverSessions[sessionID]
}

func (f *fakeHost) IsRuntimeReady() bool {
	return false
}

func (f *fakeHost) HasControlBackendForSession(_ string) bool {
	return f.hasBackend
}

func (f *fakeHost) ServerGenForSession(_ string) uint64 {
	return f.serverGen
}

func (f *fakeHost) CallWireTrace(ctx context.Context, sessionID string, afterOffset int64, limit int) (agentproto.CodexWireTraceSnapshot, error) {
	f.traceCalls++
	f.lastAfterOffset = afterOffset
	if f.traceFn != nil {
		return f.traceFn(ctx, sessionID, afterOffset, limit)
	}
	return agentproto.CodexWireTraceSnapshot{}, nil
}

func (f *fakeHost) CallWireTraceTurn(ctx context.Context, sessionID string, turnIndex int) (agentproto.CodexWireTurnDetailResult, error) {
	f.turnCalls++
	if f.turnFn != nil {
		return f.turnFn(ctx, sessionID, turnIndex)
	}
	return agentproto.CodexWireTurnDetailResult{}, nil
}

func (f *fakeHost) RunAsyncRPC(fn func()) {
	fn()
}

func (f *fakeHost) InvalidateAllWindows() {
	f.invalidations++
}

func (f *fakeHost) QueueToast(kind, title, detail string) {
	f.toasts = append(f.toasts, kind+":"+title+":"+detail)
}

func (f *fakeHost) AttachSelectable(_ *ui.Context, _ string, _ kit.TextSelectionSource, _ ui.Element) {
}

func (f *fakeHost) IsRightPanelSubBlock(_ string) bool {
	return false
}

func (f *fakeHost) RenderSelectionOverlay(_ *ui.Context, _ ui.Element, _ *ui.Theme, _ kit.Palette, _ locales.Messages, _, _ string) {
}
