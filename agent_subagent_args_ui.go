package main

import (
	"github.com/egoist/mygo/ui"
	"kong/locales"
)

type agentSubagentAvatarOpts struct {
	p       uiPalette
	tones   agentTones
	model   string
	engine  string
	status  string
	size    float32
	showDot bool
}

type agentSubagentRowArgs struct {
	t        *ui.Theme
	p        uiPalette
	tones    agentTones
	tx       locales.Messages
	blockID  string
	it       *agentRenderItem
	indented bool
}

type agentSubagentGroupArgs struct {
	t         *ui.Theme
	p         uiPalette
	tones     agentTones
	tx        locales.Messages
	pv        *agentPaneView
	blockID   string
	sv        *agentSessionView
	traceKey  string
	g         agentTimelineGroup
	forceOpen bool
}
