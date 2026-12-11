package wireinspector

import (
	"context"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

// BlockRef identifies the host pane block and associated agent session.
type BlockRef struct {
	ID             string
	SessionID      string
	OwnerSessionID string
}

// Host supplies layout, RPC, session, and overlay capabilities required by wireinspector.Controller.
type Host interface {
	Tx(c *ui.Context) locales.Messages
	MonoFontFamily() string
	MotionDisabled(c *ui.Context) bool
	SessionEngine(sessionID string) (string, bool)
	IsWireInspectorOpenForSession(sessionID string) bool
	IsContextPopoverOpenForSession(sessionID string) bool
	IsRuntimeReady() bool
	HasControlBackendForSession(sessionID string) bool
	ServerGenForSession(sessionID string) uint64
	CallWireTrace(ctx context.Context, sessionID string, afterOffset int64, limit int) (agentproto.CodexWireTraceSnapshot, error)
	CallWireTraceTurn(ctx context.Context, sessionID string, turnIndex int) (agentproto.CodexWireTurnDetailResult, error)
	RunAsyncRPC(fn func())
	InvalidateAllWindows()
	QueueToast(kind, title, detail string)
	AttachSelectable(c *ui.Context, blockID string, src kit.TextSelectionSource, el ui.Element)
	IsRightPanelSubBlock(blockID string) bool
	RenderSelectionOverlay(c *ui.Context, root ui.Element, t *ui.Theme, p kit.Palette, tx locales.Messages, blockID, surfaceKey string)
}

// SupportsEngine reports whether the agent engine emits inspectable wire traces.
func SupportsEngine(engine string) bool {
	return engine == agentproto.EngineCodex || engine == agentproto.EngineAntigravity
}

// CacheColor returns the semantic color for a prompt-cache hit rate [0, 1].
func CacheColor(rate float64, p kit.Palette) ui.Color {
	switch {
	case rate >= 0.80:
		return p.Success
	case rate >= 0.40:
		return p.Warning
	default:
		return p.Danger
	}
}
