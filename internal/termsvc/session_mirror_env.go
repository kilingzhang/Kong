//go:build !ios && !android

package termsvc

import (
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"github.com/egoist/mygo/plugins/terminal"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"
)

func (s *session) attach(rwc FrameReadWriteCloser) (*mirrorSub, SessionInfo, error) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil, SessionInfo{}, ErrSessionNotFound
	}
	info := s.infoLocked()
	sub := &mirrorSub{
		sess:        s,
		rwc:         rwc,
		wake:        make(chan struct{}, 1),
		done:        make(chan struct{}),
		pendingMeta: &info,
	}
	s.subs[sub] = struct{}{}
	s.mu.Unlock()
	sub.notify()
	return sub, info, nil
}

func (s *session) detach(sub *mirrorSub) {
	s.mu.Lock()
	delete(s.subs, sub)
	s.mu.Unlock()
}

type mirrorSub struct {
	sess *session
	rwc  FrameReadWriteCloser
	wake chan struct{}
	done chan struct{}

	mu          sync.Mutex
	closed      bool
	pendingMeta *SessionInfo
	mirror      *terminal.Mirror
	mirrorTerm  *terminal.Terminal
	needReset   bool

	closeOnce sync.Once
	writeMu   sync.Mutex
}

func (sub *mirrorSub) notify() {
	select {
	case sub.wake <- struct{}{}:
	default:
	}
}

func (sub *mirrorSub) enqueueMeta(info SessionInfo) {
	cp := info
	sub.mu.Lock()
	if !sub.closed {
		sub.pendingMeta = &cp
	}
	sub.mu.Unlock()
	sub.notify()
}

func (sub *mirrorSub) takeMeta() *SessionInfo {
	sub.mu.Lock()
	defer sub.mu.Unlock()
	m := sub.pendingMeta
	sub.pendingMeta = nil
	return m
}

func (sub *mirrorSub) markReset() {
	sub.mu.Lock()
	sub.needReset = true
	sub.mu.Unlock()
	sub.notify()
}

func (sub *mirrorSub) resetMirror() {
	sub.mu.Lock()
	m := sub.mirror
	sub.mirror = nil
	sub.mirrorTerm = nil
	sub.needReset = false
	sub.mu.Unlock()
	if m != nil {
		m.Close()
	}
}

func (sub *mirrorSub) close() {
	sub.closeOnce.Do(func() {
		sub.mu.Lock()
		sub.closed = true
		m := sub.mirror
		sub.mirror = nil
		sub.mirrorTerm = nil
		sub.mu.Unlock()
		if m != nil {
			m.Close()
		}
		close(sub.done)
		_ = sub.rwc.Close()
		sub.sess.detach(sub)
	})
}

func (sub *mirrorSub) writeFrame(frame []byte) error {
	sub.writeMu.Lock()
	defer sub.writeMu.Unlock()
	return sub.rwc.WriteFrame(frame)
}

func (sub *mirrorSub) sendFrameChunks(cols, rows int, frame []byte) error {
	for len(frame) > 0 {
		chunk := frame
		if len(chunk) > maxFrameChunkBytes {
			chunk = frame[:maxFrameChunkBytes]
		}
		if err := sub.writeFrame(encodeFrameMsg(cols, rows, chunk)); err != nil {
			return err
		}
		frame = frame[len(chunk):]
	}
	return nil
}

func (sub *mirrorSub) nextFrame() (frame []byte, cols, rows int, due, ok bool) {
	sess := sub.sess
	sess.mirrorMu.Lock()
	defer sess.mirrorMu.Unlock()

	sess.mu.Lock()
	closed := sess.closed
	term := sess.term
	sess.mu.Unlock()
	if closed {
		return nil, 0, 0, false, false
	}
	if term == nil {
		// Wait across PTY/terminal replacement in restart without closing the
		// viewer stream; startProcess and enqueueMeta wake the pump once ready.
		return nil, 0, 0, false, true
	}

	sub.mu.Lock()
	if sub.closed {
		sub.mu.Unlock()
		return nil, 0, 0, false, false
	}
	if sub.mirrorTerm != term || sub.mirror == nil {
		if sub.mirror != nil {
			sub.mirror.Close()
			sub.mirror = nil
		}
		m, err := term.NewMirror()
		if err != nil {
			sub.mu.Unlock()
			return nil, 0, 0, false, false
		}
		sub.mirror = m
		sub.mirrorTerm = term
		sub.needReset = false
	} else if sub.needReset {
		sub.mirror.Reset()
		sub.needReset = false
	}
	m := sub.mirror
	sub.mu.Unlock()

	frame, due = m.Frame()
	cols, rows = term.Size()
	return frame, cols, rows, due, true
}

func (sub *mirrorSub) serve() {
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		sub.pump()
	}()
	sub.readLoop()
	sub.close()
	wg.Wait()
}

func (sub *mirrorSub) readLoop() {
	for {
		msg, err := sub.rwc.ReadFrame()
		if err != nil {
			return
		}
		if len(msg) == 0 {
			continue
		}
		switch msg[0] {
		case OpInput:
			if len(msg) > 1 {
				sub.sess.sendInput(msg[1:])
			}
		case OpResize:
			if len(msg) >= 9 {
				cols := int(binary.BigEndian.Uint16(msg[1:3]))
				rows := int(binary.BigEndian.Uint16(msg[3:5]))
				cellW := int(binary.BigEndian.Uint16(msg[5:7]))
				cellH := int(binary.BigEndian.Uint16(msg[7:9]))
				if cols > 0 && rows > 0 {
					_, _ = sub.sess.svc.Resize(ResizeParams{
						TerminalID: sub.sess.id,
						Cols:       cols,
						Rows:       rows,
						CellWidth:  cellW,
						CellHeight: cellH,
					})
				}
			}
		case OpClear:
			sub.sess.clearScreen()
		case OpTheme:
			if len(msg) > 1 {
				var wt wireTheme
				if json.Unmarshal(msg[1:], &wt) == nil {
					sub.sess.useTheme(wireToTheme(wt))
				}
			}
		case OpReset:
			sub.markReset()
		}
	}
}

func (sub *mirrorSub) pump() {
	defer sub.close()

	var (
		lastFrameAt time.Time
		holdSince   time.Time
		timer       *time.Timer
		timerCh     <-chan time.Time
		dirty       bool
	)
	stopTimer := func() {
		if timer != nil {
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			timer = nil
			timerCh = nil
		}
	}
	armTimer := func(d time.Duration) {
		if d < time.Millisecond {
			d = time.Millisecond
		}
		if timer == nil {
			timer = time.NewTimer(d)
			timerCh = timer.C
			return
		}
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
		timer.Reset(d)
		timerCh = timer.C
	}
	defer stopTimer()

	for {
		if meta := sub.takeMeta(); meta != nil {
			if err := sub.writeFrame(encodeMetaMsg(*meta)); err != nil {
				return
			}
		}

		if dirty {
			if !lastFrameAt.IsZero() {
				if wait := mirrorCoalesceRate - time.Since(lastFrameAt); wait > 0 {
					if timerCh == nil {
						armTimer(wait)
					}
					goto waitNext
				}
			}
			frame, cols, rows, due, ok := sub.nextFrame()
			if !ok {
				return
			}
			if due {
				if holdSince.IsZero() {
					holdSince = time.Now()
				}
				rem := 1010*time.Millisecond - time.Since(holdSince)
				if rem <= 0 {
					rem = 16 * time.Millisecond
				}
				if timerCh == nil {
					armTimer(min(rem, 100*time.Millisecond))
				}
				goto waitNext
			}
			holdSince = time.Time{}
			dirty = false
			stopTimer()
			if len(frame) > 0 {
				if err := sub.sendFrameChunks(cols, rows, frame); err != nil {
					return
				}
				lastFrameAt = time.Now()
			}
		}

	waitNext:
		select {
		case <-sub.done:
			return
		case <-sub.wake:
			dirty = true
		case <-timerCh:
			timerCh = nil
			dirty = true
		}
	}
}

type inMemoryFrameEndpoint struct {
	in      <-chan []byte
	out     chan<- []byte
	closed  <-chan struct{}
	closeFn func()
}

func newInMemoryFramePipe() (FrameReadWriteCloser, FrameReadWriteCloser) {
	s2c := make(chan []byte, 256)
	c2s := make(chan []byte, 256)
	closed := make(chan struct{})
	var closeOnce sync.Once
	closeFn := func() {
		closeOnce.Do(func() {
			close(closed)
		})
	}
	serverEnd := &inMemoryFrameEndpoint{in: c2s, out: s2c, closed: closed, closeFn: closeFn}
	clientEnd := &inMemoryFrameEndpoint{in: s2c, out: c2s, closed: closed, closeFn: closeFn}
	return serverEnd, clientEnd
}

func (e *inMemoryFrameEndpoint) ReadFrame() ([]byte, error) {
	select {
	case <-e.closed:
		return nil, io.EOF
	case b := <-e.in:
		return b, nil
	}
}

func (e *inMemoryFrameEndpoint) WriteFrame(b []byte) error {
	cp := append([]byte(nil), b...)
	select {
	case <-e.closed:
		return io.ErrClosedPipe
	case e.out <- cp:
		return nil
	}
}

func (e *inMemoryFrameEndpoint) Close() error {
	e.closeFn()
	return nil
}

func resolveCwd(dir string) (string, error) {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil || home == "" {
			return "/", nil
		}
		return home, nil
	}
	if dir == "~" || strings.HasPrefix(dir, "~/") {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			if dir == "~" {
				dir = home
			} else {
				dir = filepath.Join(home, dir[2:])
			}
		}
	}
	dir = filepath.Clean(dir)
	info, err := os.Stat(dir)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", fmt.Errorf("not a directory: %s", dir)
	}
	return dir, nil
}

func resolveCommand(cmd []string) (string, []string, error) {
	if len(cmd) > 0 {
		path, err := exec.LookPath(cmd[0])
		if err != nil {
			return "", nil, err
		}
		return path, slices.Clone(cmd), nil
	}
	if runtime.GOOS == "windows" {
		for _, candidate := range []string{"pwsh.exe", "powershell.exe", strings.TrimSpace(os.Getenv("COMSPEC")), "cmd.exe"} {
			if candidate == "" {
				continue
			}
			if path, err := exec.LookPath(candidate); err == nil {
				return path, []string{filepath.Base(path)}, nil
			}
		}
		return "cmd.exe", []string{"cmd.exe"}, nil
	}
	shell := strings.TrimSpace(os.Getenv("SHELL"))
	if shell == "" {
		if runtime.GOOS == "darwin" {
			shell = "/bin/zsh"
		} else {
			shell = "/bin/sh"
		}
	}
	path, err := exec.LookPath(shell)
	if err != nil {
		if runtime.GOOS == "darwin" {
			path = "/bin/zsh"
		} else {
			path = "/bin/sh"
		}
	}
	return path, []string{"-" + filepath.Base(path)}, nil
}

func buildEnvironment(extra []string) []string {
	env := os.Environ()
	set := func(kv string) {
		k, _, ok := strings.Cut(kv, "=")
		if !ok || k == "" {
			return
		}
		for i, e := range env {
			ek, _, hasEq := strings.Cut(e, "=")
			if !hasEq {
				continue
			}
			if (runtime.GOOS == "windows" && strings.EqualFold(ek, k)) || ek == k {
				env[i] = kv
				return
			}
		}
		env = append(env, kv)
	}
	set("TERM=xterm-256color")
	set("COLORTERM=truecolor")
	if os.Getenv("LANG") == "" && os.Getenv("LC_ALL") == "" && os.Getenv("LC_CTYPE") == "" {
		set("LANG=en_US.UTF-8")
	}
	for _, kv := range extra {
		set(kv)
	}
	return env
}

func parseCursorStyle(s string) terminal.CursorStyle {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "bar":
		return terminal.CursorBar
	case "underline":
		return terminal.CursorUnderline
	default:
		return terminal.CursorBlock
	}
}

func zshEnvironment(env []string) ([]string, string, error) {
	dir, err := os.MkdirTemp("", "kong-zsh-")
	if err != nil {
		return nil, "", err
	}
	if err := os.WriteFile(filepath.Join(dir, ".zshenv"), []byte(zshIntegration), 0o600); err != nil {
		_ = os.RemoveAll(dir)
		return nil, "", err
	}
	clean := make([]string, 0, len(env)+2)
	var original string
	var hadOriginal bool
	for _, entry := range env {
		if value, ok := strings.CutPrefix(entry, "ZDOTDIR="); ok {
			original, hadOriginal = value, true
		} else if !strings.HasPrefix(entry, "KONG_TERMINAL_ZDOTDIR=") {
			clean = append(clean, entry)
		}
	}
	if hadOriginal {
		clean = append(clean, "KONG_TERMINAL_ZDOTDIR="+original)
	}
	return append(clean, "ZDOTDIR="+dir), dir, nil
}

const zshIntegration = `if (( ${+KONG_TERMINAL_ZDOTDIR} )); then
  export ZDOTDIR=$KONG_TERMINAL_ZDOTDIR
  unset KONG_TERMINAL_ZDOTDIR
else
  unset ZDOTDIR
fi
[[ ! -r ${ZDOTDIR-$HOME}/.zshenv ]] || source -- "${ZDOTDIR-$HOME}/.zshenv"
[[ -o interactive ]] || return

typeset -gi __p9k_force_term_shell_integration=1

_kong_report_pwd() {
  emulate -L zsh
  setopt localoptions nomultibyte
  local p=$PWD out="" i c hex
  for (( i = 1; i <= ${#p}; i++ )); do
    c=${p[i]}
    case $c in
      [A-Za-z0-9._~/-]) out+=$c ;;
      *)
        printf -v hex '%%%02X' "'$c" 2>/dev/null || hex=$c
        out+=$hex
        ;;
    esac
  done
  printf '\e]7;file://%s%s\a' "${HOST:-localhost}" "$out"
}

_kong_mark_prompt() {
  local code=$?
  emulate -L zsh
  if ! zle; then
    printf '\e]133;D;%d\a' $code
  fi
  _kong_report_pwd
  [[ -o promptpercent ]] || return
  local start=$'%{\e]133;A;cl=line;redraw=1\a%}' input=$'%{\e]133;B\a%}'
  local continuation=$'%{\e]133;P;k=s\a%}'
  if [[ $PS1 != *$'\e]133;'* ]]; then
    PS1=$start${PS1//$'\n'/$'\n'$continuation}$input
  fi
  [[ $PS2 == *$'\e]133;'* ]] || PS2=$continuation$PS2$input
}
_kong_command_start() {
  printf '\e]133;C\a'
}
_kong_install_marks() {
  emulate -L zsh
  autoload -Uz add-zsh-hook
  add-zsh-hook -d precmd _kong_install_marks
  add-zsh-hook precmd _kong_mark_prompt
  add-zsh-hook preexec _kong_command_start
  _kong_mark_prompt
}
typeset -ga precmd_functions
precmd_functions+=(_kong_install_marks)
`

func randomHex(nBytes int) string {
	buf := make([]byte, nBytes)
	_, _ = rand.Read(buf)
	return hex.EncodeToString(buf)
}
