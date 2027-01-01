//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/agentsvc/ctrlmcp"
	"kong/internal/kongproto"
	"kong/internal/pathfmt"
)

// The remote_control tool: an agent sees the screen of one of the user's
// computers, and clicks and types there (docs/specs/remote-desktop-and-permissions.md
// 2.7). It asks the user once for a chat, on the computer the chat is kept on.

const remoteControlMethod = "remotehost.agent.act"

// remoteControlPasswordTries is how often the user may enter a password anew.
const remoteControlPasswordTries = 3

type remoteControlArgs struct {
	Action    string   `json:"action"`
	Host      string   `json:"host"`
	Display   int      `json:"display"`
	X         *float64 `json:"x"`
	Y         *float64 `json:"y"`
	ToX       *float64 `json:"to_x"`
	ToY       *float64 `json:"to_y"`
	Button    string   `json:"button"`
	Times     int      `json:"times"`
	Text      string   `json:"text"`
	Key       string   `json:"key"`
	Direction string   `json:"direction"`
	Enter     bool     `json:"enter"`
	Seconds   int      `json:"seconds"`
	Reason    string   `json:"reason"`
	AskAgain  bool     `json:"ask_again"`
}

// remoteControlView is the picture a chat saw last. Places count in its pixels.
type remoteControlView struct {
	device        string
	display       int
	width, height int
}

type remoteControlTool struct {
	plan  func() remoteExecPlanner
	chat  func(id string) (agentproto.Session, bool)
	allow func(ctx context.Context, sessionID, why string, again bool) error
	ask   func(ctx context.Context, sessionID string, q agentsvc.ComputerPasswordQuestion) (string, error)
	save  func(sessionID string, jpeg []byte) (string, bool)
	// act takes a step on this computer, or on the one that peer leads to.
	act func(ctx context.Context, peer remoteExecDevice, here bool, in kongproto.RemoteHostAgentInput) (kongproto.RemoteHostAgentResult, error)

	mu   sync.Mutex
	seen map[string]remoteControlView
}

func (s *Server) newRemoteControlTool(svc *agentsvc.Service) *remoteControlTool {
	return &remoteControlTool{
		plan: s.remoteExecPlanner,
		chat: func(id string) (agentproto.Session, bool) {
			sess, _, ok := svc.FindSessionAny(id)
			return sess, ok
		},
		allow: svc.AllowRemoteControl,
		ask:   svc.AskComputerPassword,
		save:  svc.SaveRemoteControlPicture,
		act:   s.remoteControlAct,
		seen:  map[string]remoteControlView{},
	}
}

func (s *Server) remoteControlAct(ctx context.Context, device remoteExecDevice, here bool, in kongproto.RemoteHostAgentInput) (kongproto.RemoteHostAgentResult, error) {
	var out kongproto.RemoteHostAgentResult
	if here {
		return s.remoteHost.AgentAct(ctx, remoteHostSubject{kind: remoteHostSubjectAgent, key: "agent:" + in.Chat, label: in.Title}, in)
	}
	cli, ok := s.remoteExecPlanner().peer(device)
	if !ok {
		return out, kongproto.NewAPIError(kongproto.ErrCodeClientUnavailable, 503, fmt.Sprintf("%s is not connected right now", device.name()))
	}
	err := cli.Call(ctx, remoteControlMethod, in, &out)
	var apiErr *kongproto.APIError
	switch {
	case err == nil:
		return out, nil
	case errors.As(err, &apiErr) && apiErr.Code == kongproto.ErrCodeUnsupportedByPeer:
		return out, kongproto.NewAPIError(kongproto.ErrCodeNotSupported, 501, fmt.Sprintf("%s runs an older Kong without this. Update Kong there", device.name()))
	case errors.As(err, &apiErr):
		return out, apiErr
	case errors.Is(err, context.DeadlineExceeded):
		return out, kongproto.NewAPIError(kongproto.ErrCodeTimeout, 408, fmt.Sprintf("%s did not answer in time. Look again before you repeat this", device.name()))
	}
	return out, kongproto.NewAPIError(kongproto.ErrCodeClientUnavailable, 503, fmt.Sprintf("%s: %v", device.name(), err))
}

func (t *remoteControlTool) handle(ctx context.Context, caller ctrlmcp.CallerIdentity, raw json.RawMessage) (json.RawMessage, error) {
	var args remoteControlArgs
	if err := json.Unmarshal(raw, &args); err != nil {
		return nil, err
	}
	args.Reason = strings.TrimSpace(args.Reason)
	if args.Reason == "" {
		return nil, errors.New("reason is needed: which popup this is, what caused it, and what you will press")
	}
	sess, ok := t.chat(caller.SessionID)
	if !ok {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "caller session not found")
	}
	// The stdio bridge calls tools without the gateway's own check.
	if err := ctrlmcp.CheckSessionCapabilityAccess(ctrlmcp.ToolRemoteControl, agentproto.CapabilityRiskWrite, &sess, raw); err != nil {
		return nil, err
	}
	plan := t.plan()
	device, here, err := plan.resolve(args.Host)
	if err != nil {
		return nil, remoteExecDeviceError(err, args.Host)
	}
	name := "this computer"
	if !here {
		name = firstNonEmptyTrimmed(pathfmt.DisplayHostLabel(device.Label), device.ID)
		if device.Removed {
			return nil, removedDeviceError(name)
		}
	}
	view, known := t.view(sess.ID, device.HostID)
	in, err := args.step(view, known)
	if err != nil {
		return nil, err
	}
	in.Chat, in.Title = sess.ID, strings.TrimSpace(sess.Title)
	if err := t.allow(ctx, sess.ID, args.Reason, args.AskAgain); err != nil {
		return nil, mapSessionCapErr(ctrlmcp.ToolRemoteControl, err)
	}
	out, err := t.act(ctx, device, here, in)
	for try := 0; err == nil && out.Needs != ""; try++ {
		if try == remoteControlPasswordTries {
			return nil, fmt.Errorf("%s did not take the password %d times. Leave this popup to the user", name, try)
		}
		in.Password, err = t.ask(ctx, sess.ID, agentsvc.ComputerPasswordQuestion{
			Computer: device.Label, Refused: out.Refused,
			Unlock:     out.Needs == kongproto.RemoteHostNeedsUnlockPassword,
			ForProgram: out.Needs == kongproto.RemoteHostNeedsProgramPassword,
		})
		if err == nil {
			out, err = t.act(ctx, device, here, in)
		}
	}
	if err != nil {
		return nil, err
	}
	t.saw(sess.ID, remoteControlView{device: device.HostID, display: out.Display, width: out.Width, height: out.Height})
	return t.answer(sess.ID, name, args.Action, out)
}

func (t *remoteControlTool) view(chat, device string) (remoteControlView, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	v, ok := t.seen[chat]
	return v, ok && v.device == device
}

func (t *remoteControlTool) saw(chat string, v remoteControlView) {
	t.mu.Lock()
	t.seen[chat] = v
	t.mu.Unlock()
}

// step turns the tool's input into a step on the screen the chat saw last.
func (a remoteControlArgs) step(view remoteControlView, known bool) (kongproto.RemoteHostAgentInput, error) {
	in := kongproto.RemoteHostAgentInput{
		Action: a.Action, Display: a.Display, Button: a.Button, Times: a.Times, Text: a.Text,
		Key: a.Key, Direction: a.Direction, Enter: a.Enter, Seconds: a.Seconds,
	}
	if a.Action == agentproto.RemoteControlLook {
		return in, nil
	}
	if !known {
		return in, errors.New("look at that computer first, so that you know what you press")
	}
	if a.Display != 0 && a.Display != view.display {
		return in, fmt.Errorf("your last picture shows screen %d. Look at screen %d first", view.display, a.Display)
	}
	in.Display = view.display
	place := func(x, y *float64, what string) (float64, float64, error) {
		if x == nil || y == nil {
			return 0, 0, fmt.Errorf("%s needs %s, in pixels of the last picture", a.Action, what)
		}
		if *x < 0 || *y < 0 || *x > float64(view.width) || *y > float64(view.height) {
			return 0, 0, fmt.Errorf("%s is outside the last picture, which is %d by %d pixels", what, view.width, view.height)
		}
		return *x / float64(max(1, view.width)), *y / float64(max(1, view.height)), nil
	}
	var err error
	if slices.Contains([]string{agentproto.RemoteControlClick, agentproto.RemoteControlMove, agentproto.RemoteControlDrag, agentproto.RemoteControlScroll}, a.Action) {
		if in.X, in.Y, err = place(a.X, a.Y, "x and y"); err != nil {
			return in, err
		}
	}
	if a.Action == agentproto.RemoteControlDrag {
		if in.ToX, in.ToY, err = place(a.ToX, a.ToY, "to_x and to_y"); err != nil {
			return in, err
		}
	}
	return in, nil
}

// answer tells the agent what the screen shows now, with the picture.
func (t *remoteControlTool) answer(chat, name, action string, out kongproto.RemoteHostAgentResult) (json.RawMessage, error) {
	var b strings.Builder
	switch {
	case out.Unlocked && action != agentproto.RemoteControlLook:
		b.WriteString("The screen was locked, so Kong unlocked it and did not do this step. Choose it again from this picture.\n")
	case out.Unlocked:
		b.WriteString("The screen was locked, and Kong unlocked it. It locks again by itself after you are done.\n")
	case action == agentproto.RemoteControlPassword:
		b.WriteString("The computer took the password.\n")
	case action != agentproto.RemoteControlLook && action != agentproto.RemoteControlWait:
		b.WriteString("Done. The picture shows whether it worked. A window that was behind another may only have come to the front: then press again.\n")
	}
	fmt.Fprintf(&b, "The screen of %s, %d by %d pixels.", name, out.Width, out.Height)
	if out.Displays > 1 {
		fmt.Fprintf(&b, " It has %d screens, and this is screen %d.", out.Displays, out.Display)
	}
	if path, ok := t.save(chat, out.JPEG); ok {
		b.WriteString("\n" + agentproto.RemoteControlPictureLine + path)
	}
	return json.Marshal(map[string]string{"text": b.String(), "picture": base64.StdEncoding.EncodeToString(out.JPEG)})
}
