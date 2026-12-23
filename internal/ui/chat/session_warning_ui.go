package chat

import (
	"regexp"
	"strings"

	"github.com/egoist/mygo/ui"

	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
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

func (a *Controller) renderAgentSessionWarning(
	c *ui.Context, p kit.Palette, tx locales.Messages, key, raw string, dismiss func(),
) {
	msg := describeSessionWarning(tx, raw)
	tones := a.Host.AgentChatTones(c.Theme(), p)
	surf := a.Host.AgentSurfaces(c.Theme(), p)
	stacked := a.Host.Viewport().IsCompactOrShort() || kit.UsesTouchControls(c)
	card := ui.Row(c.Key(key)).FillWidth().MinWidth(0).Gap(9).AlignItems(ui.Start).Padding(8, 6, 8, 12)
	kit.ApplyNoticeSurface(card, c, kit.NoticeSurfaceOpts{
		Palette:    p,
		CardBorder: tones.CardBorder,
		BaseBg:     surf.PopoverBg,
		Tone:       kit.NoticeToneNeutral,
		Radius:     14,
	})
	copied := ui.Local(card, "snippet-copied", func() bool { return false })
	copyButton := func() {
		if msg.snippet == "" {
			return
		}
		label := tx.AgentMcpCopySetting()
		if *copied {
			label = tx.AgentCopiedMessage()
		}
		kit.NoticeActionButton(c, kit.NoticeActionButtonOpts{
			Palette:       p,
			Key:           "copy-snippet",
			Label:         label,
			Tooltip:       msg.snippet,
			DisableMotion: a.Host.AgentMotionDisabled(c),
			OnClick: func() {
				c.Services().WriteClipboard(msg.snippet)
				*copied = true
			},
		})
	}
	card.Children(func() {
		// The icon sits in a box as tall as the title line so they stay level.
		ui.Box(c).Size(14, 22).Center().Shrink(0).Children(func() {
			kit.StatusErrorIcon.StandardView(c, p.Warning)
		})
		ui.Column(c).Grow(1).MinWidth(0).Gap(1).Padding(2, 0, 2, 0).Children(func() {
			title := ui.Text(c, msg.title).FontSize(kit.FontBody).TextColor(p.Text).Selectable()
			if msg.detail == "" {
				title.FontWeight(kit.WeightMedium)
				return
			}
			title.FontWeight(kit.WeightStrong)
			ui.Text(c, msg.detail).FontSize(kit.FontLabel).TextColor(tones.Secondary).Selectable()
			if stacked && msg.snippet != "" {
				ui.Row(c).Padding(6, 0, 0, 0).Children(copyButton)
			}
		})
		if !stacked && msg.snippet != "" {
			ui.Box(c).AlignSelf(ui.Center).Shrink(0).Children(copyButton)
		}
		kit.NoticeCloseButton(c, p, tx.AgentDismissNotice(), tones.Secondary, dismiss)
	})
}
