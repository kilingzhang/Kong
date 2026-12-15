package approvals

import (
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

// browserStep returns the step in a page a request is about.
func browserStep(req agentproto.PendingRequest) (agentproto.BrowserStep, bool) {
	if req.ToolName != agentproto.CtrlMCPToolBrowser || !isConfirmCtrlMCPNamespace(req.ServerName) {
		return agentproto.BrowserStep{}, false
	}
	return agentproto.ParseBrowserStep(req.ToolArguments)
}

// browserStepRows says in words what the bot does in the page, where, and
// what the page gets from it.
func browserStepRows(tx locales.Messages, st agentproto.BrowserStep) []reviewInput {
	name := kit.FirstNonEmptyString(st.Element, agentproto.SiteName(st.Page))
	if i := strings.Index(name, `"`); i > 0 {
		name = name[i:] // without its kind, such as button
	}
	what := ""
	switch do, key, _ := strings.Cut(st.Do, " "); do {
	case "click":
		what = tx.BotsStepClick(name)
	case "type":
		what = tx.BotsStepType(name)
	case "key":
		what = tx.BotsStepKey(key, name)
	case "upload":
		what = tx.BotsStepUpload()
	case "agree":
		what = tx.BotsStepAgree()
	case "open":
		what = tx.BotsStepOpen()
	default:
		what = strings.TrimSpace(st.Do + " " + name)
	}
	sendsTo := st.SendsTo
	if sendsTo == st.Page {
		sendsTo = ""
	}
	around := st.Around
	if st.Form != "" {
		around = "" // the form says it already
	}
	rows := []reviewInput{{tx.BotsStep(), what}}
	for _, r := range []reviewInput{
		{tx.BotsStepPage(), st.Page},
		{tx.BotsStepAsks(), st.Question},
		{tx.BotsStepText(), st.Types},
		{tx.BotsStepForm(), st.Form},
		{tx.BotsStepFiles(), strings.Join(st.Files, "\n")},
		{tx.BotsStepSendsTo(), sendsTo},
		{tx.BotsStepLeadsTo(), st.LeadsTo},
		{tx.BotsStepAround(), around},
	} {
		if strings.TrimSpace(r.value) != "" {
			rows = append(rows, r)
		}
	}
	return rows
}

// renderBrowserStep shows a step in a page under the name of the website.
func (ctrl *Controller) renderBrowserStep(c *ui.Context, rc reqRenderCtx, st agentproto.BrowserStep) {
	ui.Row(c.Key("req-review-site-" + rc.Req.ID)).FillWidth().MinWidth(0).Gap(6).AlignItems(ui.Center).Children(func() {
		kit.GlobeIcon.StandardView(c, rc.Tones.Secondary).Shrink(0)
		ui.Text(c, agentproto.SiteName(st.Page)).FontSize(ctrl.host.ScaledDocFont(12.5)).FontWeight(500).TextColor(rc.Palette.Text).SingleLine().Ellipsis("…").MinWidth(0).Shrink(1)
	})
	ctrl.renderReviewScroll(c, rc, func() {
		ctrl.renderReviewRows(c, rc, browserStepRows(rc.Tx, st), "", ctrl.host.ScaledDocFont(12))
	})
}
