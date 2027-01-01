package kit

import (
	"kong/internal/agentproto"
	"kong/internal/pathfmt"
	"kong/locales"
	"strings"

	"github.com/egoist/mygo/style"
)

// HookTrustBadgeColors returns localized status label, foreground color, background, and border for a hook trust state.
func HookTrustBadgeSpec(tx locales.Messages, p Palette, status agentproto.HookTrustStatus) (label string, fg, bg, border style.Color) {
	switch status {
	case agentproto.HookTrustTrusted:
		label = tx.AgentHooksStatusTrusted()
		fg = p.Success
		bg = p.Success.Alpha(0.11)
		border = p.Success.Alpha(0.28)
	case agentproto.HookTrustModified:
		label = tx.AgentHooksStatusModified()
		fg = p.Warning
		bg = p.Warning.Alpha(0.13)
		border = p.Warning.Alpha(0.34)
	case agentproto.HookTrustUntrusted:
		label = tx.AgentHooksStatusUntrusted()
		fg = p.Warning
		bg = p.Warning.Alpha(0.13)
		border = p.Warning.Alpha(0.34)
	case agentproto.HookTrustManaged:
		label = tx.AgentHooksStatusManaged()
		fg = p.Muted
		bg = p.SurfaceSubtle
		border = p.Border
	default:
		label = strings.TrimSpace(string(status))
		fg = p.Muted
		bg = p.SurfaceSubtle
		border = p.Border
	}
	return label, fg, bg, border
}

// HookSourceLabel returns a localized label for a hook's configured source.
func HookSourceLabel(tx locales.Messages, h agentproto.HookInfo) string {
	switch strings.ToLower(strings.TrimSpace(h.Source)) {
	case "user":
		return tx.AgentHooksSourceUser()
	case "project":
		return tx.AgentHooksSourceProject()
	case "plugin":
		if pid := strings.TrimSpace(h.PluginID); pid != "" {
			return pid
		}
		return tx.AgentHooksSourcePlugin()
	default:
		if pid := strings.TrimSpace(h.PluginID); pid != "" {
			return pid
		}
		return strings.TrimSpace(h.Source)
	}
}

// ShortenCodexUserHome replaces local home directories and remote "/Users/<user>/.codex/"
// or "/home/<user>/.codex/" (and ".agents/") prefixes inside text or paths with "~/.codex/".
func ShortenCodexUserHome(s string) string {
	out := pathfmt.ShortenHomeInText(strings.TrimSpace(s))
	for _, marker := range []string{"/.codex/", "/.agents/"} {
		for {
			idx := strings.Index(out, marker)
			if idx <= 0 {
				break
			}
			// Walk backwards over optional username segment (/Users/<name> or /home/<name>).
			slashUser := strings.LastIndexByte(out[:idx], '/')
			if slashUser <= 0 {
				break
			}
			parent := out[:slashUser]
			var rootStart int
			switch {
			case strings.HasSuffix(parent, "/Users"):
				rootStart = len(parent) - len("/Users")
			case strings.HasSuffix(parent, "/home"):
				rootStart = len(parent) - len("/home")
			default:
				rootStart = -1
			}
			if rootStart < 0 {
				break
			}
			if rootStart > 0 && (out[rootStart-1] != ' ' && out[rootStart-1] != '"' && out[rootStart-1] != '\'') {
				break
			}
			out = out[:rootStart] + "~" + out[idx:]
		}
	}
	return out
}

// HookShortPath shortens project-relative paths or user home/.codex paths for display.
func HookShortPath(projectRoot, target string) string {
	sp := strings.TrimSpace(target)
	if sp == "" {
		return ""
	}
	if projectRoot != "" {
		if candidate := RelPath(projectRoot, sp); candidate != "" && candidate != sp {
			return pathfmt.ShortenHomeInText(candidate)
		}
	}
	return ShortenCodexUserHome(sp)
}

// HookDetailLine formats a concise single-line summary describing matcher, target command/tool, and source path.
func HookDetailLine(tx locales.Messages, projectRoot string, h agentproto.HookInfo) string {
	parts := make([]string, 0, 4)
	if src := HookSourceLabel(tx, h); src != "" {
		parts = append(parts, src)
	}
	if m := strings.TrimSpace(h.Matcher); m != "" {
		parts = append(parts, m)
	}
	if cmd := strings.TrimSpace(h.Command); cmd != "" {
		parts = append(parts, ShortenCodexUserHome(cmd))
	} else if srv, tool := strings.TrimSpace(h.Server), strings.TrimSpace(h.Tool); srv != "" || tool != "" {
		parts = append(parts, strings.Trim(srv+"/"+tool, "/"))
	}
	if rel := HookShortPath(projectRoot, h.SourcePath); rel != "" {
		parts = append(parts, rel)
	}
	return strings.Join(parts, " · ")
}
