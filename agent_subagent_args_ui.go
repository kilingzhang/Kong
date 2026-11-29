package main

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"kong/locales"
)

type agentSubagentAvatarOpts struct {
	p       kit.Palette
	tones   agentTones
	model   string
	engine  string
	status  string
	size    float32
	showDot bool
}

type agentSubagentRowArgs struct {
	t        *ui.Theme
	p        kit.Palette
	tones    agentTones
	tx       locales.Messages
	blockID  string
	it       *agentRenderItem
	indented bool
}

type agentSubagentGroupArgs struct {
	t         *ui.Theme
	p         kit.Palette
	tones     agentTones
	tx        locales.Messages
	pv        *agentPaneView
	blockID   string
	sv        *agentSessionView
	traceKey  string
	g         agentTimelineGroup
	forceOpen bool
}
