package chat

import (
	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
)

// textLinkLookup returns where text written in a session's transcript leads,
// in code or outside it, keeping settled answers with the pane. The folder is on
// serverID, and what the agent keeps for itself on chatServerID.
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
