package chat

import (
	"regexp"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// sessionWarningCopy is an engine warning rewritten for reading.
type sessionWarningCopy struct {
	title  string
	detail string
	// snippet is config text the user can paste to fix the warning.
	snippet string
}

var mcpStartupWarning = regexp.MustCompile("(?s)^MCP client for `([^`]+)` (?:timed out after (\\d+) seconds?\\.|failed to start:?)\\s*(.*)$")

// describeSessionWarning turns raw engine text (markdown ticks, hard line
// breaks, config placeholders) into a short title and explanation.
func describeSessionWarning(tx locales.Messages, raw string) sessionWarningCopy {
	raw = strings.TrimSpace(raw)
	if m := mcpStartupWarning.FindStringSubmatch(raw); m != nil {
		name, seconds, rest := m[1], m[2], strings.TrimSpace(m[3])
		out := sessionWarningCopy{title: tx.AgentMcpNotStartedFmt(name)}
		if seconds != "" {
			out.detail = tx.AgentMcpTimedOutFmt(seconds)
			out.snippet = "[mcp_servers." + name + "]\nstartup_timeout_sec = 120"
			return out
		}
		out.detail = tx.AgentMcpToolsUnavailable()
		if rest != "" {
			out.detail = pathfmt.ShortenHomeInText(strings.ReplaceAll(rest, "`", ""))
		}
		return out
	}
	title, detail, _ := strings.Cut(strings.ReplaceAll(raw, "`", ""), "\n")
	return sessionWarningCopy{
		title:  pathfmt.ShortenHomeInText(strings.TrimSpace(title)),
		detail: pathfmt.ShortenHomeInText(strings.TrimSpace(detail)),
	}
}

// sessionNotices is what the engine has to say about the session as a whole: that
// another model answers, and its warnings.
func (cp chatPane) sessionNotices() {
	reroute := live.Of(func() string { return strings.TrimSpace(cp.Sv.ModelReroute) })
	warnings := live.Of(func() []string {
		// Warnings about an engine's setup, as an MCP server that did not start,
		// are about the user's engine and not about a Bot. Other chats show them.
		if cp.Bot || cp.prefs.Interface.HideModelServiceTierWarnings {
			return nil
		}
		var out []string
		for _, one := range cp.Sv.Warnings {
			if one = strings.TrimSpace(one); one != "" && !slices.Contains(out, one) {
				out = append(out, one)
			}
		}
		return out
	})
	live.Show(func() bool { return reroute() != "" || len(warnings()) > 0 }, func() {
		ui.Column().Style(s.Gap(6), s.MinWidth(0)).Children(func() {
			live.Show(func() bool { return reroute() != "" }, func() { cp.modelNotice(reroute) })
			live.Each(warnings, func(one string) string { return one }, func(one string, _ func() string) { cp.sessionWarning(one) })
		})
	})
}

// modelNotice says that another model answers than the one that was asked.
func (cp chatPane) modelNotice(text func() string) {
	high := kit.NoticeRowHeight()
	bar := ui.Row().Style(s.MinHeight(high), s.Padding(4, kit.MapBoolFloat(kit.UsesTouchControls(), 4, 5), 4, 12), s.Gap(7), s.MinWidth(0))
	look := kit.ApplyNoticeSurface(bar, kit.NoticeSurfaceOpts{Palette: cp.P, CardBorder: cp.Tones.CardBorder, BaseBg: cp.surf().PopoverBg, Tone: kit.NoticeToneNeutral, Radius: high / 2})
	bar.Children(func() {
		kit.InfoIcon.StandardView(cp.P.Accent).Style(s.NoShrink(true))
		ui.Text(live.Of(func() string { return cp.Tx.AgentModelReroutedFmt(text()) })).Style(
			s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightMedium), s.TextColor(look.Text), s.Grow(1), s.MinWidth(0))
		kit.NoticeCloseButton(cp.P, cp.Tx.AgentDismissNotice(), cp.Tones.Secondary, func() { cp.Sv.ModelReroute = "" })
	})
}

// sessionWarning is one warning, with what the user can paste to mend it.
func (cp chatPane) sessionWarning(raw string) {
	msg := describeSessionWarning(cp.Tx, raw)
	stacked := cp.Host.Viewport().IsCompactOrShort() || kit.UsesTouchControls()
	copied, copyText := kit.CopySays()
	snippet := func() {
		live.From(live.Of(copied), func(did bool) {
			label := cp.Tx.AgentMcpCopySetting()
			if did {
				label = cp.Tx.AgentCopiedMessage()
			}
			kit.NoticeActionButton(kit.NoticeActionButtonOpts{Palette: cp.P, Key: "copy-snippet", Label: label, Tooltip: msg.snippet, OnClick: func() { copyText(msg.snippet) }})
		})
	}
	card := ui.Row().Style(s.MinWidth(0), s.Gap(9), s.Align(s.Start), s.Padding(8, 6, 8, 12))
	kit.ApplyNoticeSurface(card, kit.NoticeSurfaceOpts{Palette: cp.P, CardBorder: cp.Tones.CardBorder, BaseBg: cp.surf().PopoverBg, Tone: kit.NoticeToneNeutral, Radius: 14})
	card.Children(func() {
		// The icon stands in a box as high as the title's line, so that they are level.
		ui.Row().Style(s.Width(14), s.Height(22), s.Justify(s.Center), s.NoShrink(true)).Children(func() { kit.StatusErrorIcon.StandardView(cp.P.Warning) })
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1), s.PaddingY(2)).Children(func() {
			title := ui.Text(msg.title).Style(s.FontSize(kit.FontBody), s.TextColor(cp.P.Text)).Selectable()
			if msg.detail == "" {
				title.Style(s.FontWeight(kit.WeightMedium))
				return
			}
			title.Style(s.FontWeight(kit.WeightStrong))
			ui.Text(msg.detail).Style(s.FontSize(kit.FontLabel), s.TextColor(cp.Tones.Secondary)).Selectable()
			if stacked && msg.snippet != "" {
				ui.Row().Style(s.PaddingTop(6)).Children(snippet)
			}
		})
		if !stacked && msg.snippet != "" {
			ui.Box().Style(s.AlignSelf(s.Center), s.NoShrink(true)).Children(snippet)
		}
		kit.NoticeCloseButton(cp.P, cp.Tx.AgentDismissNotice(), cp.Tones.Secondary, func() { cp.agentDismissAgentWarning(cp.sid(), raw) })
	})
}
