//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"strings"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/agentsvc/botlife"
	"kong/internal/agentsvc/ctrlmcp"
)

func schemaBotLife() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"action":{"type":"string","enum":["look","mood","base_mood","sleep","wake","rest","go","event","home"],"description":"look: how you feel and how awake you are. mood: what they write changed how you feel in this talk. base_mood: something moved your whole day. sleep: you go to sleep now. wake: you get up. rest: you had a good rest and are wide awake. go: you leave on a trip, to destination. event: something happened to you on your trip. home: you come home from it."},` +
		`"mood":{"type":"string","enum":["` + strings.Join(botlife.Moods, `","`) + `"],"description":"mood and base_mood: the word for it."},` +
		`"energy":{"type":"integer","minimum":0,"maximum":10,"description":"base_mood: 0 is worn out, 10 is bursting."},` +
		`"valence":{"type":"integer","minimum":0,"maximum":10,"description":"mood and base_mood: 0 is miserable, 5 is even, 10 is delighted."},` +
		`"why":{"type":"string","maxLength":200,"description":"mood and base_mood: what brought it on, in a few words. go: why there."},` +
		`"destination":{"type":"string","maxLength":60,"description":"go: one real place, the town and the country."},` +
		`"event":{"type":"string","maxLength":300,"description":"event: what happened, a full sentence with the real name of the place."},` +
		`"spent":{"type":"integer","minimum":0,"description":"event: what it cost of your made-up 1000."}},"required":["action"],"additionalProperties":false}`)
}

// registerBotLifeTool offers bot_life in the chat of a companion. Any other bot
// has no moods and never hears of them.
func registerBotLifeTool(gw *ctrlmcp.Gateway, svc *agentsvc.Service) {
	_ = gw.RegisterTool(ctrlmcp.ToolDecl{
		Name:           ctrlmcp.ToolBotLife,
		Domain:         "bot",
		Action:         "life",
		Description:    "Your own life: change your mood when something moves you, go to sleep, wake up, rest, or travel. Nobody sees the call; they see it in how you write.",
		Risk:           agentproto.CapabilityRiskWrite,
		CLIExposed:     false,
		InputSchema:    schemaBotLife(),
		ExposeToModel:  svc.BotHasLife,
		TargetCheck:    ctrlmcp.TargetCallerSelf,
		NoEnginePrompt: true,
		NoBotCheck:     true,
	}, func(_ context.Context, caller ctrlmcp.CallerIdentity, args json.RawMessage) (json.RawMessage, error) {
		return svc.HandleBotLife(caller.SessionID, args)
	})
}

func schemaBotVoice() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"action":{"type":"string","enum":["say","when"],"description":"say: say text aloud; the chat shows it as a voice message with the words under it. when: change when your replies are read out, because they asked for it."},` +
		`"text":{"type":"string","maxLength":1000,"description":"say: what you say, as people talk. No code, no list, no address."},` +
		`"when":{"type":"string","enum":["` + strings.Join(agentproto.BotVoiceSettings, `","`) + `"],"description":"when: off, never. inbound: when they send a voice message. smart: then, and when it fits. always: every reply that can be read aloud."}},"required":["action"],"additionalProperties":false}`)
}

// registerBotVoiceTool offers bot_voice in the chat of a bot whose computer can
// read aloud.
func registerBotVoiceTool(gw *ctrlmcp.Gateway, svc *agentsvc.Service) {
	_ = gw.RegisterTool(ctrlmcp.ToolDecl{
		Name:           ctrlmcp.ToolBotVoice,
		Domain:         "bot",
		Action:         "voice",
		Description:    "Your voice: say something aloud as a voice message, or change when your replies are read out.",
		Risk:           agentproto.CapabilityRiskWrite,
		CLIExposed:     false,
		InputSchema:    schemaBotVoice(),
		ExposeToModel:  svc.BotSpeaks,
		TargetCheck:    ctrlmcp.TargetCallerSelf,
		NoEnginePrompt: true,
		NoBotCheck:     true,
	}, func(ctx context.Context, caller ctrlmcp.CallerIdentity, args json.RawMessage) (json.RawMessage, error) {
		return svc.HandleBotVoice(ctx, caller.SessionID, args)
	})
}

func schemaBotPhoto() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"action":{"type":"string","enum":["take","show","keep","drop","list"],"description":"take: take a photo now; the chat shows it. show: show one there is already. keep: put one they like into your album. drop: take one out of it. list: your album and your last photos."},` +
		`"scene":{"type":"string","maxLength":1200,"description":"take: the place, the light, the clothes, the pose, and the exaggerated face that shows your mood."},` +
		`"me":{"type":"boolean","description":"take: false for a photo you are not in. True when left out."},` +
		`"file":{"type":"string","description":"show, keep, and drop: which one, as take and list name it."}},"required":["action"],"additionalProperties":false}`)
}

// registerBotPhotoTool offers bot_photo in the chat of a companion, as long as
// something here can draw.
func registerBotPhotoTool(gw *ctrlmcp.Gateway, svc *agentsvc.Service) {
	_ = gw.RegisterTool(ctrlmcp.ToolDecl{
		Name:           ctrlmcp.ToolBotPhoto,
		Domain:         "bot",
		Action:         "photo",
		Description:    "Your camera and your album: take a selfie or a photo of what is around you, and show it to them. This is the only way to make a picture of yourself.",
		Risk:           agentproto.CapabilityRiskWrite,
		CLIExposed:     false,
		InputSchema:    schemaBotPhoto(),
		ExposeToModel:  svc.BotTakesPhotos,
		TargetCheck:    ctrlmcp.TargetCallerSelf,
		NoEnginePrompt: true,
		NoBotCheck:     true,
	}, func(_ context.Context, caller ctrlmcp.CallerIdentity, args json.RawMessage) (json.RawMessage, error) {
		return svc.HandleBotPhoto(caller.SessionID, args)
	})
}
