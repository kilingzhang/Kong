//go:build !ios && !android

package agentsvc

import (
	"context"

	"kong/internal/agentproto"
)

// DuplicateBot copies a bot's label, picture, engine, and routines into a new
// bot under name. Its chat, memory, and files start empty, and the copied
// routines start paused until the user has said what the copy is for.
func (s *Service) DuplicateBot(ctx context.Context, botID, name string) (agentproto.BotView, error) {
	src, ok := s.Bot(botID)
	if !ok {
		return agentproto.BotView{}, agentproto.ErrBotNotFound
	}
	in := agentproto.BotUpsertInput{Name: &name, Label: &src.Label, Avatar: &src.Avatar, Language: &src.Language, Section: &src.Section, Pinned: &src.Pinned}
	if chat, _, found := s.store.FindSession(src.ChatSessionID); found {
		p := chat.EffectiveUserSelection()
		mode := agentproto.NormalizeRuntimeMode(chat.RuntimeMode)
		in.Profile, in.RuntimeMode = &p, &mode
	}
	view, err := s.UpsertBot(ctx, in)
	if err != nil {
		return view, err
	}
	if src.Avatar.Image != "" {
		if data, err := s.bots.files.loadAvatar(src.ID); err == nil {
			_, _ = s.SetBotAvatarImage(view.ID, data)
		}
	}
	for _, r := range s.botRoutines(src.ID) {
		off := false
		if _, err := s.SaveBotRoutine(ctx, agentproto.BotRoutineSaveInput{BotID: view.ID, Name: &r.Name, Instruction: &r.Instruction, Triggers: r.Triggers, Flow: r.Flow, Enabled: &off}); err != nil {
			s.diagEvent("agent", "bots.duplicate_routine_failed", map[string]any{"bot_id": view.ID, "error": err.Error()})
		}
	}
	return s.botView(view.ID)
}
