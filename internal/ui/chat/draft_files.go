package chat

import (
	"kong/internal/ui/kit"
)

// draftServerID names the computer of a pane's chat, which gets the files of
// its draft, or "" while Kong is to pick one.
func (a *Controller) draftServerID(blk *kit.UIBlock, pv *PaneView) string {
	owner := blk.SessionID
	if kit.IsDraftSideChatBlock(blk) {
		owner = blk.OwnerSessionID
	}
	if owner == "" {
		if pv.DevicePlacement.Requirements != nil {
			return ""
		}
		if target := a.paneTargetServerID(blk, pv); target != "" {
			return target
		}
		owner = a.agentDraftProjectIDForPane(blk, pv, "")
	}
	serverID, _ := kit.SplitServerEntityID(owner)
	return serverID
}

// sendDraftFilesAhead lets the files of a draft travel to the computer of its
// chat while the person still writes. key names the draft.
func (a *Controller) sendDraftFilesAhead(key string, blk *kit.UIBlock, pv *PaneView) {
	if key == "" {
		key = "pane:" + blk.ID
	}
	media, atts := AgentCombinePromptAndExplicitMedia(pv.Draft, pv.Media, pv.Attachments)
	pv.Citations.filesTo = ""
	if len(media) > 0 || len(atts) > 0 {
		pv.Citations.filesTo = a.draftServerID(blk, pv)
	}
	if pv.Citations.filesTo == "" {
		media, atts = nil, nil
	}
	a.gwMgr.SendFilesAhead(key, pv.Citations.filesTo, atts, media)
}
