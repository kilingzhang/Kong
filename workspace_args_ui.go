package main

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

type runtimeUninstallDialogArgs struct {
	keyPrefix        string
	open             *bool
	title            string
	detail           string
	command          string
	confirmLabel     string
	confirmAriaLabel string
	onConfirm        func()
}

type creationHeaderStatusPillArgs struct {
	t         *ui.Theme
	p         kit.Palette
	m         kit.UIMetrics
	tx        locales.Messages
	blk       *UIBlock
	pv        *agentPaneView
	hdrLayout creationHeaderLayout
}

type extensionArtifactCardArgs struct {
	t           *ui.Theme
	p           kit.Palette
	tones       agentTones
	tx          locales.Messages
	blockID     string
	item        *agentRenderItem
	autoOpen    bool
	statusLabel string
}

type adaptiveSheetGestureArgs struct {
	key         string
	sheet       bool
	open        *bool
	onDismiss   func()
	baseAlpha   float32
	borderColor ui.Color
}

type splitTreeLeafOpts struct {
	targetBlockID string
	newBlockID    string
	direction     string
	newFirst      bool
	splitID       string
	firstLeafID   string
	secondLeafID  string
	percent       float32
}

type floatingLayerRenderArgs struct {
	t   *ui.Theme
	p   kit.Palette
	m   kit.UIMetrics
	wl  *workspaceLayout
	win *WorkspaceWindow
	fl  *WindowLayer
	z   int
}

type orchestratorTopStripArgs struct {
	p     kit.Palette
	tones agentTones
	tx    locales.Messages
	blk   *UIBlock
	sv    *agentSessionView
	sess  agentproto.Session
	orc   *agentproto.OrchestratorState
}

type phoneRootNavArgs struct {
	t       *ui.Theme
	p       kit.Palette
	m       kit.UIMetrics
	vp      kit.ViewportProfile
	windowW float32
	h       float32
}

type adaptiveDialogPanelOpts struct {
	sheet         bool
	borderColor   ui.Color
	desktopRadius float32
	topPad        float32
	horizPad      float32
	bottomPad     float32
}

type rightPanelBlockOpts struct {
	t                  *ui.Theme
	p                  kit.Palette
	m                  kit.UIMetrics
	fadeContent        bool
	contentPaneW       float32
	reserveTitleBarRgt bool
}

type scheduledPromptCardArgs struct {
	tones       agentTones
	p           kit.Palette
	tx          locales.Messages
	sv          *agentSessionView
	blockID     string
	sessionID   string
	projectRoot string
	item        *agentRenderItem
	paneW       float32
}

type settingsHistoryBtnOpts struct {
	key           string
	label         string
	icon          kit.IconRef
	disabled      bool
	action        func()
	p             kit.Palette
	disableMotion bool
}

type profileModelEffortPopoverArgs struct {
	t     *ui.Theme
	p     kit.Palette
	tones agentTones
	tx    locales.Messages
	keyID string
	prof  agentproto.ExecutionProfile
}

type workspaceHeaderActionsArgs struct {
	t                *ui.Theme
	p                kit.Palette
	tx               locales.Messages
	wl               *workspaceLayout
	win              *WorkspaceWindow
	blk              *UIBlock
	headerActionTone ui.Color
	actionGap        float32
	canClosePane     bool
	leafW            float32
}

type desktopWorkspaceArgs struct {
	t       *ui.Theme
	p       kit.Palette
	m       kit.UIMetrics
	windowW float32
	h       float32
}

type agentHeaderContextMenuArgs struct {
	p               kit.Palette
	tx              locales.Messages
	wl              *workspaceLayout
	win             *WorkspaceWindow
	layer           *WindowLayer
	blk             *UIBlock
	isTiled         bool
	isSingleInLayer bool
}
