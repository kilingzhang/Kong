package chat

import (
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"kong/internal/agentproto"
	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
	"kong/locales"
)

// textLinkLookup returns where text written in a session's transcript leads,
// in code or outside it, keeping settled answers with the pane. The folder is on
// serverID, and what the agent keeps for itself on chatServerID. An address of a
// task leads there when the task does, which is how a link to one that is not
// there becomes plain text (workbench.LiveLinks).
func (a *Controller) textLinkLookup(pv *PaneView, serverID, chatServerID, projectRoot string, remoteFS bool) func(string) (string, bool) {
	resolver := kit.TextLinkResolver{
		Roots:  []string{projectRoot},
		Remote: remoteFS,
		Probe: func(path string) (pathfmt.PathStat, bool) {
			_, stat, pending := a.pathServer(serverID, chatServerID, projectRoot, path)
			return stat, pending
		},
	}
	return func(text string) (string, bool) {
		if address, ok := a.Host.TaskNamed(text); ok {
			return address, true
		}
		if _, ok := agentproto.ParseIssueURI(text); ok {
			_, there := a.Host.TaskAt(text)
			return text, there
		}
		if pv != nil {
			if pv.MdLayout.codeLinkCacheRoot != projectRoot || pv.MdLayout.codeLinkCacheRemoteFS != remoteFS || pv.MdLayout.CodeLinkCacheServerID != serverID {
				clear(pv.MdLayout.CodeLinkCache)
				pv.MdLayout.codeLinkCacheRoot = projectRoot
				pv.MdLayout.codeLinkCacheRemoteFS = remoteFS
				pv.MdLayout.CodeLinkCacheServerID = serverID
			}
			if cached, ok := pv.MdLayout.CodeLinkCache[text]; ok {
				return cached.Url, cached.Ok
			}
		}
		dest, ok, pending := resolver.Resolve(text)
		if pv != nil && !pending {
			a.cacheAgentCodeLink(pv, text, dest, ok)
		}
		return dest, ok
	}
}

// scanTextLinks finds what may be a link in prose: a path, or a task's name.
func scanTextLinks(text string) [][]markdown.TextSpan {
	return append(kit.ScanTextTasks(text), kit.ScanTextPaths(text)...)
}

// taskLinkMenu is the menu of a link to a task.
func (a *Controller) taskLinkMenu(m *ui.Menu, blockID, address string, task TaskOffer, tx locales.Messages, services ui.Services) {
	if m.Item(tx.IssueOpen()).Chosen() {
		a.Host.OpenTask(blockID, address)
	}
	if m.Item(tx.IssueCopyName()).Chosen() {
		services.WriteClipboard(task.Name)
	}
}

// linkTip is what shows while the pointer rests on a link to a task, whose
// address says nothing to a person: its title, its name and its stage. Other
// links have none, and show their address.
func (a *Controller) linkTip(c *ui.Context, dest string) func(tip ui.Element) {
	task, ok := a.Host.TaskAt(dest)
	if !ok {
		return nil
	}
	return func(tip ui.Element) {
		tone := kit.TooltipLook(c, tip)
		tip.Column().Gap(1).Children(func() {
			ui.Text(c, task.Title).MaxLines(2)
			name := task.Name
			if task.Standing != "" {
				name += " · " + task.Standing
			}
			ui.Text(c, name).TextColor(tone.Alpha(0.7)).SingleLine()
		})
	}
}

// recheckTextLinks looks again for what a session's computer did not have,
// once a turn that may have made it ends.
func (a *Controller) recheckTextLinks(sessionID string) {
	chatServerID, _ := kit.SplitServerEntityID(sessionID)
	serverID := chatServerID
	if sess, ok := a.AgentFindSession(sessionID); ok && sess.ProjectHost != "" {
		serverID = kit.SessionFilesServerID(sess)
		a.gwMgr.ForgetMissingPaths(chatServerID)
	}
	a.gwMgr.ForgetMissingPaths(serverID)
	a.InvalidateCodeLinkCachesForServer(serverID)
}
