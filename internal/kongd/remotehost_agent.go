//go:build !ios && !android

package kongd

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"image/jpeg"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"kong/internal/agentproto"
	"kong/internal/kongproto"
)

// An agent at this computer's screen (docs/specs/remote-desktop-and-permissions.md
// 2.7): it takes one step, and sees a picture of what came of it. There is no
// session and no lease. The user allowed the chat before the first step, on the
// computer the chat is kept on.

const (
	remoteHostAgentWidth   = 1440
	remoteHostAgentQuality = 0.7
	// remoteHostAgentSettle is how long the screen may take to show what a
	// step did.
	remoteHostAgentSettle = 800 * time.Millisecond
	// remoteHostAgentOpens is how long a computer that was just unlocked may
	// greet the person before it shows the desktop.
	remoteHostAgentOpens = 1500 * time.Millisecond
	// remoteHostAgentQuiet is how long a person's hands must have rested before
	// an agent clicks, and remoteHostAgentYield how long it waits for that.
	remoteHostAgentQuiet = 1500 * time.Millisecond
	remoteHostAgentYield = 20 * time.Second
	// remoteHostAgentStays is how long after its last step an agent still counts
	// as working here: the computer it unlocked stays open, and the menu bar
	// says so.
	remoteHostAgentStays = 90 * time.Second
	// remoteHostAgentStopped is how long nobody's agent comes back after the
	// person at the computer stopped remote control.
	remoteHostAgentStopped = 2 * time.Minute
	// remoteHostPasswordSettle is how long a password window may take to react,
	// and remoteHostPasswordCheck how long it may check a password.
	remoteHostPasswordSettle = 4 * time.Second
	remoteHostPasswordCheck  = 15 * time.Second
	// remoteHostPasswordKept is how long a password the user just entered waits
	// for its window, when the keyboard was elsewhere.
	remoteHostPasswordKept   = 5 * time.Minute
	remoteHostAgentTextLimit = 4000
	remoteHostAgentTimes     = 20
	remoteHostAgentMaxWait   = 30 * time.Second // a step answers within a minute
)

// remoteHostAgentState says which agent works at this screen.
type remoteHostAgentState struct {
	step  sync.Mutex // one step at a time
	title string
	until time.Time
	// stopped is when the person at the computer last ended remote control.
	stopped time.Time
	// given is a password the user entered that no window took or refused yet.
	// It is never written anywhere.
	given   string
	givenAt time.Time
	reach   remoteHostReachSetup
}

// keep holds a password until its window has the keyboard, or forgets it.
func (a *remoteHostAgentState) keep(password string, now time.Time) {
	a.given, a.givenAt = password, now
}

func (a *remoteHostAgentState) kept(now time.Time) string {
	if now.Sub(a.givenAt) > remoteHostPasswordKept {
		a.given = ""
	}
	return a.given
}

func (a *remoteHostAgentState) works(now time.Time) bool { return now.Before(a.until) }

// remoteHostPasswordPrograms ask for the password of the person's account. Their
// windows belong to the system: no app and no website can put one up as its own.
var remoteHostPasswordPrograms = []string{
	"SecurityAgent", "coreautha", "coreauthd", "LocalAuthenticationRemoteService", "loginwindow", // macOS
	"consent.exe", "CredentialUIBroker.exe", "LogonUI.exe", // Windows
}

// remoteHostPasswordsPassedOn are the windows of Windows that any program can
// bring up. They check nothing and hand what is entered to that program. The
// saved password never goes in there, and what the user enters there is not
// saved. The second one is also the lock screen, which agentUnlock opens.
var remoteHostPasswordsPassedOn = []string{"credentialuibroker.exe", "logonui.exe"}

// remoteHostAsksPassword reports a program of the system that asks for the
// password of the account, by its path.
func remoteHostAsksPassword(program string) bool {
	path := strings.ReplaceAll(strings.TrimSpace(program), `\`, "/")
	at := strings.LastIndex(path, "/")
	if at < 0 {
		return false
	}
	dir, name := strings.ToLower(path[:at+1]), path[at+1:]
	if !strings.HasPrefix(dir, "/system/library/") && !strings.HasSuffix(dir, ":/windows/system32/") {
		return false
	}
	return slices.ContainsFunc(remoteHostPasswordPrograms, func(known string) bool { return strings.EqualFold(known, name) })
}

// passwordForProgram reports whether the window that asks passes the password on.
func (m *RemoteHostManager) passwordForProgram() bool {
	program, _ := m.env.PasswordFor()
	program = strings.ToLower(program)
	return slices.Contains(remoteHostPasswordsPassedOn, program[strings.LastIndex(program, `\`)+1:])
}

// passwordWindow reports whether a password window of the system has the
// keyboard, and whether the last one still shows.
func (m *RemoteHostManager) passwordWindow() (asks, open bool) {
	if m.env.PasswordFor == nil {
		return false, false
	}
	program, open := m.env.PasswordFor()
	return remoteHostAsksPassword(program), open
}

func remoteHostAgentRefusal(format string, args ...any) *kongproto.APIError {
	return kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, fmt.Sprintf(format, args...))
}

// AgentAct takes one step and returns the screen after it.
func (m *RemoteHostManager) AgentAct(ctx context.Context, subj remoteHostSubject, in kongproto.RemoteHostAgentInput) (kongproto.RemoteHostAgentResult, error) {
	var none kongproto.RemoteHostAgentResult
	if err := m.authz.Authorize(subj, remoteHostActionControl); err != nil {
		return none, err
	}
	if err := m.requireTrustedHelper(); err != nil {
		return none, err
	}
	m.agent.step.Lock()
	defer m.agent.step.Unlock()
	if err := m.agentBegins(in); err != nil {
		return none, err
	}
	out, err := m.agentStep(ctx, subj, in)
	rec := kongproto.RemoteHostAuditRecord{
		Event: "agent." + in.Action, PrincipalKind: subj.kind, DeviceKey: subj.deviceKey, SessionID: in.Chat, Result: "ok", Detail: in.Title,
	}
	switch {
	case err != nil:
		rec.Result, rec.Detail = "error", err.Error()
	case out.Needs != "":
		rec.Result = "needs_password"
	}
	m.audit.Write(rec)
	m.agentRests(in)
	return out, err
}

// agentBegins marks the agent as working here, for the menu bar and the cover.
func (m *RemoteHostManager) agentBegins(in kongproto.RemoteHostAgentInput) error {
	now := m.now()
	m.mu.Lock()
	closed := m.closed
	stopped := !m.agent.stopped.IsZero() && now.Sub(m.agent.stopped) < remoteHostAgentStopped
	if !closed && !stopped {
		m.agent.title, m.agent.until = in.Title, now.Add(remoteHostAgentStays)
	}
	m.mu.Unlock()
	switch {
	case closed:
		return errRemoteHostClosed
	case stopped:
		return kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "The person at that computer just stopped remote control. Ask the user before you go on.")
	}
	m.updateIndicator()
	return nil
}

func (m *RemoteHostManager) agentRests(in kongproto.RemoteHostAgentInput) {
	m.mu.Lock()
	if !m.agent.until.IsZero() {
		m.agent.title, m.agent.until = in.Title, m.now().Add(remoteHostAgentStays)
	}
	m.mu.Unlock()
	time.AfterFunc(remoteHostAgentStays+time.Second, m.updateIndicator)
}

func (m *RemoteHostManager) agentWorks() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.agent.works(m.now())
}

func (m *RemoteHostManager) agentStep(ctx context.Context, subj remoteHostSubject, in kongproto.RemoteHostAgentInput) (kongproto.RemoteHostAgentResult, error) {
	var none kongproto.RemoteHostAgentResult
	m.wakeScreen(ctx)
	if _, err := m.agentReaches(ctx); err != nil {
		return none, err
	}
	unlocked := m.env.IsScreenLocked()
	if unlocked {
		needs, refused, err := m.agentUnlock(ctx, subj, in.Password)
		if err != nil {
			return none, err
		}
		if needs {
			return kongproto.RemoteHostAgentResult{Needs: kongproto.RemoteHostNeedsUnlockPassword, Refused: refused}, nil
		}
		// What it wanted to press was chosen before the screen opened.
		in = kongproto.RemoteHostAgentInput{Action: agentproto.RemoteControlLook, Display: in.Display}
	}
	display, number, count, err := m.agentDisplay(ctx, in.Display)
	if err != nil {
		return none, err
	}
	out := kongproto.RemoteHostAgentResult{Display: number, Displays: count, Unlocked: unlocked}
	wait := remoteHostAgentSettle
	switch in.Action {
	case agentproto.RemoteControlLook:
		wait = 0
		if unlocked {
			wait = remoteHostAgentOpens
		}
	case agentproto.RemoteControlWait:
		wait = min(time.Duration(max(1, in.Seconds))*time.Second, remoteHostAgentMaxWait)
	case agentproto.RemoteControlPassword:
		needs, refused, err := m.agentPassword(ctx, display.ID, in.Password)
		if err != nil {
			return none, err
		}
		if needs != "" {
			out.Needs, out.Refused = needs, refused
			return out, nil
		}
	default:
		batches, err := remoteHostAgentEvents(display.ID, in)
		if err != nil {
			return none, err
		}
		if err := m.agentSends(ctx, batches); err != nil {
			return none, err
		}
	}
	if !sleepCtx(ctx, wait) {
		return none, ctx.Err()
	}
	frame, err := m.snapshot(ctx, kongproto.RemoteHostTarget{Kind: "display", DisplayID: display.ID}, remoteHostAgentWidth, remoteHostAgentQuality)
	if err != nil && in.Action == agentproto.RemoteControlLook {
		// A screen that sleeps has no picture. Moving the pointer wakes it.
		if m.agentSends(ctx, [][]kongproto.RemoteHostInputEvent{{{Kind: "mouse_move", DisplayID: display.ID, X: 0.5, Y: 0.5}}}) == nil && sleepCtx(ctx, 2*time.Second) {
			frame, err = m.snapshot(ctx, kongproto.RemoteHostTarget{Kind: "display", DisplayID: display.ID}, remoteHostAgentWidth, remoteHostAgentQuality)
		}
	}
	if err != nil {
		return none, err
	}
	out.JPEG, out.Width, out.Height = frame.Data, frame.Width, frame.Height
	if size, err := jpeg.DecodeConfig(bytes.NewReader(frame.Data)); err == nil {
		out.Width, out.Height = size.Width, size.Height
	}
	return out, nil
}

// agentDisplay finds a screen by its number: the main one first, then from left
// to right.
func (m *RemoteHostManager) agentDisplay(ctx context.Context, number int) (kongproto.RemoteHostDisplay, int, int, error) {
	m.mu.Lock()
	backend := m.env.Backend
	m.mu.Unlock()
	all, err := backend.Displays(ctx)
	if err != nil {
		return kongproto.RemoteHostDisplay{}, 0, 0, err
	}
	if len(all) == 0 {
		return kongproto.RemoteHostDisplay{}, 0, 0, kongproto.RemoteHostAPIError(kongproto.ErrCodeTargetNotFound, "This computer has no screen that Kong can see.")
	}
	all = slices.Clone(all)
	slices.SortStableFunc(all, func(a, b kongproto.RemoteHostDisplay) int {
		switch {
		case a.IsMain == b.IsMain:
			return cmp.Or(cmp.Compare(a.X, b.X), cmp.Compare(a.Y, b.Y))
		case a.IsMain:
			return -1
		}
		return 1
	})
	if number == 0 {
		number = 1
	}
	if number < 1 || number > len(all) {
		return kongproto.RemoteHostDisplay{}, 0, 0, remoteHostAgentRefusal("That computer has %d screen(s), so display is 1 to %d.", len(all), len(all))
	}
	return all[number-1], number, len(all), nil
}

// agentSends brings input to the screen, and does it once more when Kong got
// its helper for a window that took nothing before.
func (m *RemoteHostManager) agentSends(ctx context.Context, batches [][]kongproto.RemoteHostInputEvent) error {
	refused, err := m.agentSendsOnce(ctx, batches)
	if refused {
		came, setupErr := m.agentReaches(ctx)
		if setupErr != nil {
			return setupErr
		}
		if came {
			_, err = m.agentSendsOnce(ctx, batches)
		}
	}
	return err
}

// agentSendsOnce waits until nobody else uses the screen. Batches come with a
// short pause between them, as a hand needs it. refused is true when the
// computer itself did not take them.
func (m *RemoteHostManager) agentSendsOnce(ctx context.Context, batches [][]kongproto.RemoteHostInputEvent) (refused bool, err error) {
	if err := m.waitForHands(ctx); err != nil {
		return false, err
	}
	m.mu.Lock()
	backend := m.env.Backend
	m.mu.Unlock()
	m.inputMu.Lock()
	defer m.inputMu.Unlock()
	// A button that went down comes up again, also when the turn ends.
	ctx = context.WithoutCancel(ctx)
	before, _ := refusedInput(ctx, backend)
	for i, events := range batches {
		if i > 0 {
			time.Sleep(40 * time.Millisecond)
		}
		if err := backend.SendInput(ctx, events); err != nil {
			if releaser, ok := backend.(interface{ ReleaseInput() error }); ok {
				_ = releaser.ReleaseInput()
			}
			return false, err
		}
	}
	if after, why := refusedInput(ctx, backend); after > before {
		return true, kongproto.NewAPIError(kongproto.ErrCodeRefused, 409, "That computer did not take the input, so nothing was pressed there ("+cmp.Or(why, "no reason given")+"). It never takes any for Kong's own menu and questions.")
	}
	return false, nil
}

// refusedInput counts what the computer has not taken so far. It says nothing
// about the input that it refused itself.
func refusedInput(ctx context.Context, backend kongproto.RemoteHostBackend) (int64, string) {
	known, ok := backend.(kongproto.RemoteHostDiagnosticsBackend)
	if !ok {
		return 0, ""
	}
	diag, err := known.Diagnostics(ctx, "")
	if err != nil {
		return 0, ""
	}
	return diag.Input.Rejected, diag.Input.LastRejectReason
}

// waitForHands waits until neither a person at the computer nor somebody with
// remote control has touched it for a moment, so that two never pull at one
// pointer.
func (m *RemoteHostManager) waitForHands(ctx context.Context) error {
	m.mu.Lock()
	presence, _ := m.env.Backend.(remoteHostPresenceBackend)
	m.mu.Unlock()
	busy := func() bool {
		if presence != nil {
			if unused, err := presence.UnusedFor(ctx); err == nil && unused < remoteHostAgentQuiet {
				return true
			}
		}
		now := m.now()
		m.mu.Lock()
		defer m.mu.Unlock()
		for _, l := range m.leases {
			if !l.idleAt.IsZero() && now.Sub(l.idleAt) < remoteHostAgentQuiet {
				return true
			}
		}
		return false
	}
	for end := time.Now().Add(remoteHostAgentYield); busy(); {
		if time.Now().After(end) {
			return kongproto.NewAPIError(kongproto.ErrCodeConflict, 409, "Somebody is using that computer right now, so nothing was pressed. Try again in a minute, or ask them to press it.")
		}
		if !sleepCtx(ctx, 250*time.Millisecond) {
			return ctx.Err()
		}
	}
	return nil
}

// remoteHostAgentEvents turns a step into what a mouse and a keyboard send.
func remoteHostAgentEvents(display uint32, in kongproto.RemoteHostAgentInput) ([][]kongproto.RemoteHostInputEvent, error) {
	type event = kongproto.RemoteHostInputEvent
	for _, v := range []float64{in.X, in.Y, in.ToX, in.ToY} {
		if !(v >= 0 && v <= 1) {
			return nil, remoteHostAgentRefusal("That place is outside the picture.")
		}
	}
	times := min(max(1, in.Times), remoteHostAgentTimes)
	button := cmp.Or(in.Button, "left")
	at := func(kind string, x, y float64) event {
		return event{Kind: kind, DisplayID: display, X: x, Y: y}
	}
	press := func(kind string, x, y float64, clicks int) event {
		e := at(kind, x, y)
		e.Button, e.Clicks = button, clicks
		return e
	}
	move := []event{at("mouse_move", in.X, in.Y)}
	switch in.Action {
	case agentproto.RemoteControlMove:
		return [][]event{move}, nil
	case agentproto.RemoteControlClick:
		out := [][]event{move}
		for n := 1; n <= min(times, 3); n++ {
			out = append(out, []event{press("mouse_down", in.X, in.Y, n)}, []event{press("mouse_up", in.X, in.Y, n)})
		}
		return out, nil
	case agentproto.RemoteControlDrag:
		const steps = 12
		out := [][]event{move, {press("mouse_down", in.X, in.Y, 1)}}
		for i := 1; i <= steps; i++ {
			part := float64(i) / steps
			out = append(out, []event{at("mouse_move", in.X+(in.ToX-in.X)*part, in.Y+(in.ToY-in.Y)*part)})
		}
		return append(out, []event{press("mouse_up", in.ToX, in.ToY, 1)}), nil
	case agentproto.RemoteControlScroll:
		e := at("scroll", in.X, in.Y)
		const notch = 10
		switch in.Direction {
		case "up":
			e.DeltaY = notch
		case "down", "":
			e.DeltaY = -notch
		case "left":
			e.DeltaX = notch
		case "right":
			e.DeltaX = -notch
		default:
			return nil, remoteHostAgentRefusal("direction is up, down, left or right.")
		}
		out := [][]event{move}
		for range times {
			out = append(out, []event{e})
		}
		return out, nil
	case agentproto.RemoteControlType:
		if in.Text == "" && !in.Enter {
			return nil, remoteHostAgentRefusal("text is what to type.")
		}
		if len([]rune(in.Text)) > remoteHostAgentTextLimit {
			return nil, remoteHostAgentRefusal("That is too much text to type at once.")
		}
		return remoteHostTyping(display, in.Text, in.Enter), nil
	case agentproto.RemoteControlKey:
		key, modifiers, ok := remoteHostKeyChord(in.Key)
		if !ok {
			return nil, remoteHostAgentRefusal("Kong does not know the key %q. Use names such as Enter, Escape, Tab, Space, Up, F5, or Cmd+A.", in.Key)
		}
		var out [][]event
		for range times {
			out = append(out,
				[]event{{Kind: "key_down", DisplayID: display, Key: key, Modifiers: modifiers}},
				[]event{{Kind: "key_up", DisplayID: display, Key: key, Modifiers: modifiers}})
		}
		return out, nil
	}
	return nil, remoteHostAgentRefusal("Kong does not know the action %q.", in.Action)
}

// remoteHostTyping types text in small pieces. A password field loses letters
// of a longer one.
func remoteHostTyping(display uint32, text string, enter bool) [][]kongproto.RemoteHostInputEvent {
	var out [][]kongproto.RemoteHostInputEvent
	for piece := range slices.Chunk([]rune(text), 8) {
		var events []kongproto.RemoteHostInputEvent
		for _, letter := range piece {
			events = append(events, kongproto.RemoteHostInputEvent{Kind: "text", DisplayID: display, Text: string(letter)})
		}
		out = append(out, events)
	}
	if enter {
		out = append(out,
			[]kongproto.RemoteHostInputEvent{{Kind: "key_down", DisplayID: display, Key: "enter"}},
			[]kongproto.RemoteHostInputEvent{{Kind: "key_up", DisplayID: display, Key: "enter"}})
	}
	return out
}

var remoteHostKeyModifiers = map[string]string{
	"cmd": "cmd", "command": "cmd", "meta": "cmd", "win": "cmd", "windows": "cmd", "super": "cmd",
	"ctrl": "ctrl", "control": "ctrl", "alt": "alt", "option": "alt", "opt": "alt", "shift": "shift",
}

var remoteHostNamedKeys = map[string]string{
	"enter": "enter", "return": "enter", "tab": "tab", "space": "space", "backspace": "backspace", "delete": "delete", "del": "delete",
	"escape": "escape", "esc": "escape", "up": "up", "down": "down", "left": "left", "right": "right",
	"arrowup": "up", "arrowdown": "down", "arrowleft": "left", "arrowright": "right",
	"home": "home", "end": "end", "pageup": "pageup", "pagedown": "pagedown",
}

// remoteHostKeyChord reads a key as people write it, such as Cmd+Shift+4.
func remoteHostKeyChord(text string) (key string, modifiers []string, ok bool) {
	parts := strings.Split(strings.ToLower(strings.TrimSpace(text)), "+")
	for i, part := range parts {
		part = strings.TrimSpace(part)
		if i < len(parts)-1 {
			mod, known := remoteHostKeyModifiers[part]
			if !known {
				return "", nil, false
			}
			modifiers = append(modifiers, mod)
			continue
		}
		if named, known := remoteHostNamedKeys[part]; known {
			return named, modifiers, true
		}
		if n, err := strconv.Atoi(strings.TrimPrefix(part, "f")); err == nil && strings.HasPrefix(part, "f") && n >= 1 && n <= 12 {
			return part, modifiers, true
		}
		if len(part) == 1 && part[0] > ' ' && part[0] < 0x7f {
			return part, modifiers, true
		}
	}
	return "", nil, false
}

// agentPassword types the password of this computer's account into the window
// of the system that asks for it. needs says which one the user has to enter,
// when Kong has none or the computer turned it down.
func (m *RemoteHostManager) agentPassword(ctx context.Context, display uint32, given string) (needs string, refused bool, err error) {
	if given != "" {
		m.agent.keep(given, m.now())
	}
	if asks, _ := m.passwordWindow(); !asks {
		if given != "" {
			// Somebody who enters it at this computer takes the keyboard away.
			return "", false, remoteHostAgentRefusal("The user entered the password, but its window lost the keyboard. Click into its password field and use password again; they are not asked twice.")
		}
		return "", false, remoteHostAgentRefusal("No password window of the system has the keyboard on that computer. Click into its password field first. Kong never types this password anywhere else, such as a website or another app.")
	}
	given = m.agent.kept(m.now())
	password, asksFor := given, kongproto.RemoteHostNeedsProgramPassword
	if !m.passwordForProgram() {
		password, asksFor = cmp.Or(given, m.loadUnlockPasswordCached(ctx)), kongproto.RemoteHostNeedsPassword
	}
	if password == "" {
		return asksFor, false, nil
	}
	if err := m.waitForHands(ctx); err != nil {
		return "", false, err
	}
	if asks, _ := m.passwordWindow(); !asks {
		return "", false, remoteHostAgentRefusal("The password window went away before Kong could type.")
	}
	// What the field may hold already goes first.
	selectAll := []string{m.shortcutModifier(ctx)}
	keys := [][]kongproto.RemoteHostInputEvent{
		{{Kind: "key_down", DisplayID: display, Key: "a", Modifiers: selectAll}},
		{{Kind: "key_up", DisplayID: display, Key: "a", Modifiers: selectAll}},
	}
	if err := m.agentSends(ctx, append(keys, remoteHostTyping(display, password, true)...)); err != nil {
		return "", false, err
	}
	m.agent.keep("", m.now())
	if !m.passwordTaken(ctx) {
		return asksFor, true, nil
	}
	if given != "" && asksFor == kongproto.RemoteHostNeedsPassword {
		m.keepAgentPassword(ctx, given)
	}
	return "", false, nil
}

// shortcutModifier is the key that this computer's shortcuts are made with.
func (m *RemoteHostManager) shortcutModifier(ctx context.Context) string {
	m.mu.Lock()
	backend := m.env.Backend
	m.mu.Unlock()
	if info, err := backend.Info(ctx); err == nil && info.Platform != "darwin" {
		return "ctrl"
	}
	return "cmd"
}

// passwordTaken waits for the password window to close, which it does only for
// the right one. While it checks a password it stays and lets go of the
// keyboard, and takes it back to ask again.
func (m *RemoteHostManager) passwordTaken(ctx context.Context) bool {
	checking := false
	for start := time.Now(); ; {
		if !sleepCtx(ctx, 200*time.Millisecond) {
			return false
		}
		asks, open := m.passwordWindow()
		switch {
		case !asks && !open:
			return true
		case !asks:
			checking = true
		case checking || time.Since(start) > remoteHostPasswordSettle:
			return false
		}
		if time.Since(start) > remoteHostPasswordCheck {
			return false
		}
	}
}

// keepAgentPassword saves a password that was just taken, so that the user
// enters it once.
func (m *RemoteHostManager) keepAgentPassword(ctx context.Context, password string) {
	m.mu.Lock()
	keychain, ok := m.env.Backend.(remoteHostUnlockKeychainBackend)
	m.mu.Unlock()
	if ok {
		_ = keychain.SaveUnlockPassword(ctx, currentHostUsername(), password)
	}
	m.mu.Lock()
	m.unlockState.unlockPassword, m.unlockState.unlockPasswordCached = password, true
	m.unlockState.unlockLastFailAt = time.Time{}
	m.mu.Unlock()
}

// agentUnlock opens a locked screen under its cover, so that nobody who walks
// by sees the desktop. It locks again after the agent has left.
func (m *RemoteHostManager) agentUnlock(ctx context.Context, subj remoteHostSubject, given string) (needs, refused bool, err error) {
	password := cmp.Or(given, m.loadUnlockPasswordCached(ctx))
	if password == "" {
		return true, false, nil
	}
	res, err := m.TryAutoUnlockWithRequest(ctx, subj, kongproto.RemoteHostUnlockRequest{Cover: true, Password: password})
	switch {
	case err != nil:
		return false, false, err
	case res.Unlocked:
		if given != "" {
			m.keepAgentPassword(ctx, given)
		}
		return false, false, nil
	case res.Detail == kongproto.RemoteHostUnlockRejected:
		return true, true, nil
	}
	return false, false, kongproto.NewAPIError(kongproto.ErrCodeRefused, 409, "That computer is locked and did not open. Ask the user to unlock it.")
}

func (s *Server) remoteHostAgentAct(ctx context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
	var in kongproto.RemoteHostAgentInput
	if err := json.Unmarshal(payload, &in); err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
	}
	out, err := s.remoteHost.AgentAct(ctx, s.remoteHostSubjectOf(p), in)
	if err != nil {
		return nil, asAPIError(err)
	}
	return out, nil
}
