//go:build !ios && !android

package agentsvc

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"kong/internal/agentproto"
	"kong/locales"
)

// A bot uses the apps of the user's own devices, such as Calendar on their
// Mac or Health on their iPhone, through personal_apps. The Kong app open there does it, under that
// device's permissions; this computer only picks the device and passes the
// call on. A phone takes part whenever Kong is open on it, in routines and
// while Kong is in the background there; a Mac whenever Kong is open.

const (
	botDeviceCallWait = 40 * time.Second
	maxBotDeviceAsks  = 20
	// maxBotDeviceResult caps what a device's answer adds to the bot's context.
	maxBotDeviceResult = 48 << 10
)

// botDeviceAsk is a card that asks the user to allow an app on a device.
type botDeviceAsk struct {
	agentproto.BotDeviceAsk
	BotID string `json:"bot_id"`
}

type personalAppsArgs struct {
	App    string          `json:"app"`
	Action string          `json:"action"`
	Args   json.RawMessage `json:"args"`
	Device string          `json:"device"`
}

// pickBotDevice chooses the open app that answers for one of the user's
// devices: where the app is allowed already, then where the user is in the
// bot's chat, then the one used last. why says what is wrong when there is none.
func pickBotDevice(open []botPresence, botID, app, name string) (p botPresence, why string) {
	var list []botPresence
	for _, p := range open {
		if p.Apps.Access(app) == "" || name != "" && !strings.Contains(strings.ToLower(p.Device), strings.ToLower(name)) {
			continue
		}
		list = append(list, p)
	}
	switch {
	case len(list) > 0:
	case name != "":
		return p, fmt.Sprintf("No open Kong app on a device named %q has %s. Ask the user to open Kong there, or leave device out.", name, app)
	case app == agentproto.DeviceHealth:
		return p, "None of the user's devices with Kong open has health. It needs Kong running on their iPhone or iPad; ask them to open Kong there once, and it also answers from the background."
	case app == agentproto.DeviceCalendar || app == agentproto.DeviceContacts || app == agentproto.DeviceReminders:
		return p, "None of the user's devices with Kong open has " + app + ". Ask them to open Kong on their Mac and then try again."
	default:
		return p, "None of the user's devices with Kong open has " + app + ". It needs Kong running on their iPhone or iPad; ask them to open Kong there once, and it also answers from the background."
	}
	rank := func(p botPresence) int {
		n := map[string]int{agentproto.DeviceAllowed: 4, agentproto.DeviceAsk: 2}[p.Apps.Access(app)]
		if p.Focused && p.BotID == botID {
			n++
		}
		return n
	}
	return slices.MaxFunc(list, func(a, b botPresence) int {
		return cmp.Or(cmp.Compare(rank(a), rank(b)), a.lastInput.Compare(b.lastInput), cmp.Compare(a.ClientID, b.ClientID))
	}), ""
}

// HandlePersonalApps runs an action of an app on one of the user's devices.
func (s *Service) HandlePersonalApps(ctx context.Context, sessionID string, raw json.RawMessage) (json.RawMessage, error) {
	b, err := s.botOfSession(ctx, sessionID, "personal_apps")
	if err != nil {
		return nil, err
	}
	var in personalAppsArgs
	if err := json.Unmarshal(raw, &in); err != nil {
		return nil, &agentproto.BotInvalidError{Field: "args", Reason: err.Error()}
	}
	if !slices.Contains(agentproto.DeviceAppNames, in.App) || strings.TrimSpace(in.Action) == "" {
		return nil, &agentproto.BotInvalidError{Field: "app", Reason: "give an app, one of " + strings.Join(agentproto.DeviceAppNames, ", ") + ", and an action"}
	}
	m := s.bots
	m.mu.Lock()
	open := m.presentLocked(s.currentTime())
	m.mu.Unlock()
	action := strings.TrimSpace(in.Action)
	// A read that does not name a device, and does not come in a turn the
	// user started with the phone in front, comes from the phone's last
	// report on this computer. It says so in the answer.
	if phoneCacheAction(in.App, action) && !s.phoneReadIsLive(sessionID, open, in) {
		return s.answerPhoneFromCache(sessionID, open, in)
	}
	userTurn := s.TurnUserDirected(sessionID)
	p, why := pickBotDevice(open, b.ID, in.App, strings.TrimSpace(in.Device))
	if why != "" {
		if _, ok := agentproto.PhoneReportKindOf(in.App); ok {
			// An action that changes something is never done from a report.
			return nil, &agentproto.BotInvalidError{Field: "device", Reason: fmt.Sprintf("No Kong app on the user's phone is open, and %s %s needs the phone itself: it is never done from a report. Ask the user to open Kong on their iPhone, then try again. What the phone last reported is what a list or a reading gives.", in.App, action)}
		}
		return nil, &agentproto.BotInvalidError{Field: "device", Reason: why}
	}
	if p.Apps.Access(in.App) != agentproto.DeviceAllowed {
		// A routine has nobody to answer a card, so it reports what is missing.
		if !userTurn && p.IsPhone() {
			return nil, &agentproto.BotInvalidError{Field: "device", Reason: fmt.Sprintf("The user has not allowed %s on %s. Ask them to open Kong there and allow it; then it also works from a routine.", in.App, firstNonEmptyString(p.Device, "their phone"))}
		}
		return s.askForDeviceApp(b, p, in.App)
	}
	answer, err := s.callBotDevice(ctx, agentproto.BotDeviceCall{ID: newBotRandomID("call_", 10), ClientID: p.ClientID, App: in.App, Action: action, Args: in.Args})
	if err != nil {
		return nil, err
	}
	if answer.Problem != "" {
		return nil, &agentproto.BotInvalidError{Field: in.App, Reason: agentproto.TruncateRunes(answer.Problem, 1000)}
	}
	if len(answer.Result) > maxBotDeviceResult {
		return nil, &agentproto.BotInvalidError{Field: in.App, Reason: "the answer is too long; ask for less, with a smaller limit or a narrower query"}
	}
	return json.Marshal(map[string]any{"device": p.Device, "result": answer.Result})
}

func (s *Service) callBotDevice(ctx context.Context, call agentproto.BotDeviceCall) (agentproto.BotDeviceAnswerInput, error) {
	m := s.bots
	ch := make(chan agentproto.BotDeviceAnswerInput, 1)
	m.mu.Lock()
	if m.deviceCalls == nil {
		m.deviceCalls = map[string]chan agentproto.BotDeviceAnswerInput{}
	}
	m.deviceCalls[call.ID] = ch
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		delete(m.deviceCalls, call.ID)
		m.mu.Unlock()
	}()
	if send := s.callbacks.onBotDeviceCall; send != nil {
		send(call)
	}
	ctx, cancel := context.WithTimeout(ctx, botDeviceCallWait)
	defer cancel()
	select {
	case a := <-ch:
		return a, nil
	case <-ctx.Done():
		what := "A change may have been made, so look before you try it again"
		if agentproto.DeviceActionLooks(call.Action) {
			what = "Nothing was read"
		}
		return agentproto.BotDeviceAnswerInput{}, &agentproto.BotInvalidError{Field: "device", Reason: "the device did not answer in time. " + what + ". Ask the user to keep Kong open there"}
	}
}

// AnswerDeviceCall takes what a device says about a call.
func (s *Service) AnswerDeviceCall(in agentproto.BotDeviceAnswerInput) {
	m := s.bots
	m.mu.Lock()
	ch := m.deviceCalls[in.ID]
	delete(m.deviceCalls, in.ID)
	m.mu.Unlock()
	if ch != nil {
		ch <- in
	}
}

// askForDeviceApp shows the card that lets the user allow an app on a device.
func (s *Service) askForDeviceApp(b agentproto.Bot, p botPresence, app string) (json.RawMessage, error) {
	now := s.currentTime().UnixMilli()
	ask := botDeviceAsk{BotID: b.ID, BotDeviceAsk: agentproto.BotDeviceAsk{
		ID: newBotRandomID(agentproto.BotDeviceIDPrefix, 10), App: app, ClientID: p.ClientID, Device: p.Device, Platform: p.Platform, CreatedAtMs: now,
	}}
	m := s.bots
	m.mu.Lock()
	shown := false
	list := slices.DeleteFunc(slices.Clone(m.meta.DeviceAsks), func(a botDeviceAsk) bool {
		if now-a.CreatedAtMs > botWaitKeep.Milliseconds() {
			return true
		}
		shown = shown || a.BotID == b.ID && a.App == app && a.ClientID == p.ClientID
		return false
	})
	if !shown {
		list = append(list, ask)
		m.meta.DeviceAsks = list[max(0, len(list)-maxBotDeviceAsks):]
		s.saveBotsNoteLocked("device_ask")
	}
	m.mu.Unlock()
	if !shown {
		s.emitDeviceAsk(b, ask.BotDeviceAsk)
	}
	return json.Marshal(map[string]any{"state": "waiting", "device": p.Device, "note": "The user has not allowed this yet. They see a card below your message, to allow it on that device. " + workOnWithout})
}

func (s *Service) emitDeviceAsk(b agentproto.Bot, ask agentproto.BotDeviceAsk) {
	s.EmitSchedulerEvent(b.ChatSessionID, agentproto.SchedulerEventMeta{
		Module:      agentproto.SchedulerModuleBot,
		EventKind:   agentproto.BotEventDevice,
		Title:       ask.Device,
		CreatedAtMs: s.currentTime().UnixMilli(),
		Bot:         &agentproto.BotEventDetail{BotID: b.ID, Device: &ask},
	})
	s.notifyBotsChangedSoon()
}

// deviceAppsAllowed lets the bots go on that wait for an app this device's
// Kong may use now. The app starts under a new ID after a restart, so the
// device's name counts as well.
func (s *Service) deviceAppsAllowed(p agentproto.BotPresenceInput) {
	m := s.bots
	m.mu.Lock()
	var ready []botDeviceAsk
	if len(m.meta.DeviceAsks) > 0 {
		m.meta.DeviceAsks = slices.DeleteFunc(slices.Clone(m.meta.DeviceAsks), func(a botDeviceAsk) bool {
			same := a.ClientID == p.ClientID || a.Device != "" && a.Device == p.Device && a.Platform == p.Platform
			if !same || p.Apps.Access(a.App) != agentproto.DeviceAllowed {
				return false
			}
			ready = append(ready, a)
			return true
		})
	}
	if len(ready) > 0 {
		s.saveBotsNoteLocked("device_ask")
	}
	ctx := m.ctx
	m.mu.Unlock()
	for _, a := range ready {
		b, ok := s.Bot(a.BotID)
		if !ok {
			continue
		}
		a.Allowed = true
		s.emitDeviceAsk(b, a.BotDeviceAsk)
		tx := locales.In(b.Language)
		s.botGoesOn(ctx, b, a.ID, a.CreatedAtMs, tx.BotsDeviceAllowedMessage(tx.DeviceApp(a.App), a.Device))
	}
}

// botDevicesNote lists the devices whose own apps a bot can use now, one line each.
func botDevicesNote(open []botPresence) []string {
	var out []string
	slices.SortFunc(open, func(a, b botPresence) int {
		return cmp.Or(cmp.Compare(a.Device, b.Device), cmp.Compare(a.ClientID, b.ClientID))
	})
	for _, p := range open {
		var apps []string
		for _, app := range agentproto.DeviceAppNames {
			switch p.Apps.Access(app) {
			case agentproto.DeviceAllowed:
				apps = append(apps, app)
			case agentproto.DeviceAsk:
				apps = append(apps, app+" (the user is asked first)")
			case agentproto.DeviceDenied:
				apps = append(apps, app+" (turned off)")
			}
		}
		if len(apps) > 0 {
			out = append(out, "- "+firstNonEmptyString(p.Device, p.Platform)+": "+strings.Join(apps, ", "))
		}
	}
	return out
}
