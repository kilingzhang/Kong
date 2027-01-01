// Package chat owns the chat conversation runtime, timeline, composer,
// stream event reduction, hydration, drafts, and pane state controllers.
package chat

import (
	"github.com/egoist/mygo/ui/markdown"
	"kong/internal/agentproto"
	"kong/internal/client/gateway"
	"kong/internal/client/prefs"
	"sync"
	"time"
)

// Controller owns all chat UI, pane, session, draft, and stream state.
type Controller struct {
	Host                 Host
	gwMgr                *gateway.Manager
	gw                   *gateway.Runtime
	prefs                *prefs.Preferences
	State                FrontendState
	PanelSelections      map[string]*PanelSelectionState
	SelectionActions     ChatSelectionActionRegistry
	historyPins          map[string]struct{}
	proposalBusy         map[string]string
	proposalPicks        map[string]*proposalPick             // by proposal ID, once the user looks at who runs it
	botDrafts            map[string]*botDraftEdit             // by draft ID, while the user edits them
	botSecrets           map[string]*botSecretEdit            // by request ID, while the user enters them
	botHandoverGone      map[string]bool                      // by card ID: the page is no longer open
	flowsLeft            map[string]FlowDraft                 // by draft key, while no message box shows the chat
	talksLeft            map[agentproto.FlowTalk]*SessionView // what stood in the message box of a chat that has not begun
	lastInterruptAt      map[string]time.Time
	lastResyncAt         map[string]time.Time
	lastLateGitRefreshAt map[string]time.Time
	sessionOverviewOpen  bool
	sessionOverviewPanes map[string]*sessionTranscriptPreviewPane
	workPreviewSession   string
	workPreviewPanes     map[string]*sessionTranscriptPreviewPane
	sessionSearch        sessionSearchRuntime
	ownedArchives        map[agentproto.SessionOwner]*ownedArchive
	cardMu               sync.Mutex
	fullscreenCard       *agentCardFullscreen
	answerUI             answerUIStore
	text                 textPace
	mcpAppApprovedTools  map[string]map[string]bool
	titleThemeMu         sync.Mutex
	titleThemes          map[agentTitleThemeKey]*markdown.Theme

	notices agentNoticeLog
}

// New constructs a chat Controller wired to its platform/shell host and runtime.
func New(host Host, gwMgr *gateway.Manager, gw *gateway.Runtime, prefs *prefs.Preferences) *Controller {
	return &Controller{
		Host:            host,
		gwMgr:           gwMgr,
		gw:              gw,
		prefs:           prefs,
		State:           NewFrontendState(),
		PanelSelections: make(map[string]*PanelSelectionState),
	}
}

// SetGatewayManager attaches the initialized gateway.Manager after bootstrap.
func (a *Controller) SetGatewayManager(mgr *gateway.Manager) {
	if a != nil {
		a.gwMgr = mgr
	}
}
