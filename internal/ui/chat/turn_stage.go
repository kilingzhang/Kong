package chat

import (
	"context"

	"kong/internal/agentproto"
	"kong/internal/pathfmt"
)

// stagedTurn is a message that is ready to be sent, with its files on the
// computer of its chat.
type stagedTurn struct {
	ServerID    string
	Gen         uint64
	Prompt      string
	Attachments []string
	Media       []agentproto.MediaInput
}

// stageTurn brings the files of a message to the computer of its chat.
func (a *Controller) stageTurn(sessionID, prompt string, atts []string, media []agentproto.MediaInput) (stagedTurn, error) {
	var turn stagedTurn
	turn.ServerID, _ = pathfmt.SplitServerEntityID(sessionID)
	turn.Gen = a.gwMgr.ServerGenFor(turn.ServerID)
	ctx, cancel := context.WithTimeout(context.Background(), a.gwMgr.RemoteAttachmentStageTimeout(turn.ServerID, atts, media))
	defer cancel()
	var err error
	turn.Prompt, turn.Attachments, turn.Media, err = a.gwMgr.StageRemoteTurnAttachments(ctx, turn.ServerID, prompt, atts, media)
	return turn, err
}
