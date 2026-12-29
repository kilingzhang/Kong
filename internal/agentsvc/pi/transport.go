//go:build !ios && !android

package pi

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/resourcediag"
	"kong/internal/transport/netproxy"
)

const (
	maxRPCLineBytes   = 16 * 1024 * 1024
	defaultRPCTimeout = 30 * time.Second
)

// SpawnSpec describes launching a `pi --mode rpc` subprocess.
type SpawnSpec struct {
	ExecutablePath string
	Args           []string
	Dir            string
	Env            []string
}

// StdioPipes abstracts a Pi child process or an in-memory test transport.
type StdioPipes = agentsvc.StdioPipes

// TransportFactory overrides subprocess spawning for deterministic tests.
type TransportFactory func(ctx context.Context, spec SpawnSpec) (StdioPipes, error)

type rpcResponse struct {
	ID      string          `json:"id,omitempty"`
	Type    string          `json:"type"`
	Command string          `json:"command,omitempty"`
	Success bool            `json:"success"`
	Error   string          `json:"error,omitempty"`
	Data    json.RawMessage `json:"data,omitempty"`
}

type rpcClientOptions struct {
	Spec           SpawnSpec
	SessionID      string
	ResourceEvent  func(resourcediag.Event)
	Factory        TransportFactory
	OnEvent        func(raw json.RawMessage)
	OnDisconnected func(err error)
}

type rpcClient struct {
	pipes            StdioPipes
	waitOnDisconnect bool
	onEvent          func(raw json.RawMessage)
	onDisconnected   func(err error)
	stderrTail       *agentsvc.StderrTail
	writeMu          sync.Mutex
	nextID           atomic.Int64
	pendMu           sync.Mutex
	pending          map[string]chan rpcResponse
	lifecycle        piClientCloseState
	eventCh          chan json.RawMessage
	eventDone        chan struct{}
}

type piClientCloseState struct {
	closedMu sync.Mutex
	closed   bool
	doneCh   chan struct{}
}

func spawnProcessPipes(spec SpawnSpec) (StdioPipes, error) {
	exe := strings.TrimSpace(spec.ExecutablePath)
	if exe == "" {
		exe = "pi"
	}
	cmd := exec.Command(exe, spec.Args...)
	if strings.TrimSpace(spec.Dir) != "" {
		cmd.Dir = spec.Dir
	}
	cmd.Env = netproxy.ApplySubprocessEnv(os.Environ())
	for _, kv := range spec.Env {
		if k, v, ok := strings.Cut(kv, "="); ok && strings.TrimSpace(k) != "" {
			cmd.Env = agentsvc.ReplaceOrSetEnv(cmd.Env, k, v)
		}
	}
	agentsvc.SetProcessGroup(cmd)

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return StdioPipes{}, fmt.Errorf("pi stdin pipe: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return StdioPipes{}, fmt.Errorf("pi stdout pipe: %w", err)
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		return StdioPipes{}, fmt.Errorf("pi stderr pipe: %w", err)
	}
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		_ = stderr.Close()
		return StdioPipes{}, fmt.Errorf("start pi (%s): %w", exe, err)
	}

	var waitOnce sync.Once
	var waitErr error
	waitFn := func() error {
		waitOnce.Do(func() {
			waitErr = cmd.Wait()
		})
		return waitErr
	}
	killFn := func() error {
		if cmd.Process == nil {
			return nil
		}
		return agentsvc.KillProcessGroup(cmd.Process.Pid, 150*time.Millisecond)
	}

	return StdioPipes{
		PID:    cmd.Process.Pid,
		Stdin:  stdin,
		Stdout: stdout,
		Stderr: stderr,
		Wait:   waitFn,
		Kill:   killFn,
	}, nil
}

func startRPCClient(ctx context.Context, opts rpcClientOptions) (*rpcClient, error) {
	// Every program below the agent inherits this, which tells whose it is.
	if opts.SessionID != "" {
		if len(opts.Spec.Env) == 0 {
			opts.Spec.Env = os.Environ()
		}
		opts.Spec.Env = agentsvc.ReplaceOrSetEnv(slices.Clone(opts.Spec.Env), "KONG_SESSION_ID", opts.SessionID)
	}
	var pipes StdioPipes
	var err error
	if opts.Factory != nil {
		pipes, err = opts.Factory(ctx, opts.Spec)
	} else {
		pipes, err = spawnProcessPipes(opts.Spec)
	}
	if err != nil {
		return nil, err
	}
	pipes.Wait = agentsvc.TrackResourceProcess(opts.ResourceEvent, agentproto.EnginePi, opts.SessionID, pipes.PID, pipes.Wait)

	c := &rpcClient{
		pipes:            pipes,
		waitOnDisconnect: opts.ResourceEvent != nil && pipes.PID > 0 && pipes.Wait != nil,
		onEvent:          opts.OnEvent,
		onDisconnected:   opts.OnDisconnected,
		stderrTail:       agentsvc.NewStderrTail(8192),
		pending:          make(map[string]chan rpcResponse),
		eventCh:          make(chan json.RawMessage, 256),
		eventDone:        make(chan struct{}),
		lifecycle: piClientCloseState{
			doneCh: make(chan struct{}),
		},
	}

	if pipes.Stderr != nil {
		go func() {
			_, _ = io.Copy(c.stderrTail, pipes.Stderr)
		}()
	}
	go c.dispatchLoop()
	go c.readLoop()
	return c, nil
}

func (c *rpcClient) dispatchLoop() {
	defer close(c.eventDone)
	for raw := range c.eventCh {
		if c.onEvent != nil {
			c.onEvent(raw)
		}
	}
}

func (c *rpcClient) stderrExcerpt() string {
	if c == nil || c.stderrTail == nil {
		return ""
	}
	return agentsvc.FormatStderrExcerpt(c.stderrTail.Tail(), 240)
}

func (c *rpcClient) readLoop() {
	var readErr error
	defer func() {
		close(c.eventCh)
		<-c.eventDone
		c.failAllPending(readErr)
		close(c.lifecycle.doneCh)
		if c.onDisconnected != nil {
			discErr := readErr
			if excerpt := c.stderrExcerpt(); excerpt != "" {
				if discErr != nil {
					discErr = fmt.Errorf("%w (%s)", discErr, excerpt)
				} else {
					discErr = errors.New(excerpt)
				}
			}
			c.onDisconnected(discErr)
		}
		if c.waitOnDisconnect {
			go c.pipes.Wait()
		}
	}()

	reader := bufio.NewReaderSize(c.pipes.Stdout, 64*1024)
	for {
		line, err := readBoundedLine(reader, maxRPCLineBytes)
		if len(line) > 0 {
			c.handleLine(line)
		}
		if err != nil {
			if !errors.Is(err, io.EOF) {
				readErr = err
			}
			return
		}
	}
}

func readBoundedLine(r *bufio.Reader, limit int) ([]byte, error) {
	raw, err := agentsvc.ReadBoundedLine(r, limit, "pi rpc line")
	return bytes.TrimSpace(raw), err
}

func (c *rpcClient) handleLine(line []byte) {
	if len(line) == 0 || line[0] != '{' {
		return
	}
	var head struct {
		ID      string `json:"id"`
		Type    string `json:"type"`
		Command string `json:"command"`
	}
	if json.Unmarshal(line, &head) != nil {
		return
	}
	if head.Type == "response" && head.ID != "" {
		var resp rpcResponse
		if json.Unmarshal(line, &resp) == nil {
			c.pendMu.Lock()
			ch, ok := c.pending[resp.ID]
			if ok {
				delete(c.pending, resp.ID)
			}
			c.pendMu.Unlock()
			if ok {
				ch <- resp
				return
			}
		}
	}
	cp := make(json.RawMessage, len(line))
	copy(cp, line)
	c.eventCh <- cp
}

func (c *rpcClient) failAllPending(err error) {
	msg := "pi rpc connection closed"
	if err != nil {
		msg = err.Error()
	}
	c.pendMu.Lock()
	defer c.pendMu.Unlock()
	for id, ch := range c.pending {
		delete(c.pending, id)
		ch <- rpcResponse{ID: id, Type: "response", Success: false, Error: msg}
	}
}

func (c *rpcClient) Call(ctx context.Context, cmdType string, fields map[string]any) (rpcResponse, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	id := fmt.Sprintf("kong-pi-%d", c.nextID.Add(1))
	payload := make(map[string]any, len(fields)+2)
	for k, v := range fields {
		payload[k] = v
	}
	payload["id"] = id
	payload["type"] = cmdType

	raw, err := json.Marshal(payload)
	if err != nil {
		return rpcResponse{}, err
	}
	raw = append(raw, '\n')

	respCh := make(chan rpcResponse, 1)
	c.pendMu.Lock()
	c.pending[id] = respCh
	c.pendMu.Unlock()

	c.writeMu.Lock()
	_, wErr := c.pipes.Stdin.Write(raw)
	c.writeMu.Unlock()
	if wErr != nil {
		c.pendMu.Lock()
		delete(c.pending, id)
		c.pendMu.Unlock()
		return rpcResponse{}, wErr
	}

	select {
	case resp := <-respCh:
		return rpcResponseResult(cmdType, resp)
	case <-ctx.Done():
		c.pendMu.Lock()
		delete(c.pending, id)
		c.pendMu.Unlock()
		return rpcResponse{}, ctx.Err()
	case <-c.lifecycle.doneCh:
		// The process can close right after queueing its reply. Prefer a
		// reply that already arrived over the close notification.
		select {
		case resp := <-respCh:
			return rpcResponseResult(cmdType, resp)
		default:
		}
		if excerpt := c.stderrExcerpt(); excerpt != "" {
			return rpcResponse{}, fmt.Errorf("pi rpc closed while awaiting response (%s)", excerpt)
		}
		return rpcResponse{}, errors.New("pi rpc closed while awaiting response")
	}
}

func rpcResponseResult(cmdType string, resp rpcResponse) (rpcResponse, error) {
	if !resp.Success {
		errMsg := strings.TrimSpace(resp.Error)
		if errMsg == "" {
			errMsg = fmt.Sprintf("pi rpc %s failed", cmdType)
		}
		return resp, errors.New(errMsg)
	}
	return resp, nil
}

func (c *rpcClient) SendRaw(payload map[string]any) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if c.pipes.Stdin == nil {
		return io.ErrClosedPipe
	}
	_, err = c.pipes.Stdin.Write(raw)
	return err
}

func (c *rpcClient) Close() error {
	c.lifecycle.closedMu.Lock()
	if c.lifecycle.closed {
		c.lifecycle.closedMu.Unlock()
		return nil
	}
	c.lifecycle.closed = true
	c.lifecycle.closedMu.Unlock()

	if c.pipes.Stdin != nil {
		_ = c.pipes.Stdin.Close()
	}
	if c.pipes.Kill != nil {
		_ = c.pipes.Kill()
	}
	if c.pipes.Wait != nil {
		_ = c.pipes.Wait()
	}
	return nil
}

// PID returns the spawned Pi child process ID, or 0 for in-memory transports.
func (c *rpcClient) PID() int {
	if c == nil {
		return 0
	}
	return c.pipes.PID
}
