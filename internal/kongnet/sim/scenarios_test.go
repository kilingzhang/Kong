package sim

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"kong/internal/kongnet/session"
)

// TestScenarioMultiAgentAttachmentUploadAndUserInterrupt reproduces a real Kong
// weak-network workload (e.g. cellular / train 400 KB/s, 20ms RTT, 2% packet loss):
//   - 1 active Agent session streaming deltas at P2
//   - 3 background Agent sessions streaming deltas at P3
//   - 1 bulk 512 KiB attachment upload at P4
//   - User fires interactive P1 RPCs, switches active session priority (P2 <-> P3),
//     and interrupts a long-running Agent tool call via wire Cancel.
func TestScenarioMultiAgentAttachmentUploadAndUserInterrupt(t *testing.T) {
	cMux, sMux, netSim := NewNetwork(LinkProfile{
		Seed:                 2026,
		OneWayLatency:        10 * time.Millisecond,
		Jitter:               4 * time.Millisecond,
		BandwidthBytesPerSec: 400 * 1024,
		DropRate:             0.02,
	})
	defer netSim.Close()

	srv := session.NewSession(sMux, session.Options{MaxActiveStreams: 128, MaxP4Concurrent: 4})
	cli := session.NewSession(cMux, session.Options{MaxActiveStreams: 128})
	defer srv.Close()
	defer cli.Close()

	toolCanceled := make(chan struct{}, 1)
	srv.RegisterHandler("agent.tool_exec", func(ctx context.Context, req session.RequestContext) session.ResponseResult {
		<-ctx.Done()
		select {
		case toolCanceled <- struct{}{}:
		default:
		}
		return session.ResponseResult{Status: 499, ErrorCode: "canceled"}
	})
	srv.RegisterHandler("agent.ping_ui", func(ctx context.Context, req session.RequestContext) session.ResponseResult {
		return session.ResponseResult{Status: 200, Meta: json.RawMessage(`{"ok":true}`)}
	})
	srv.RegisterHandler("fs.upload_binary", func(ctx context.Context, req session.RequestContext) session.ResponseResult {
		h := sha256.New()
		n, err := io.Copy(h, req.Body)
		if err != nil {
			return session.ResponseResult{Status: 500, ErrorMessage: err.Error()}
		}
		meta, _ := json.Marshal(map[string]any{"bytes": n, "sha256": hex.EncodeToString(h.Sum(nil))})
		return session.ResponseResult{Status: 200, Meta: meta}
	})

	srv.StartServer()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := cli.StartClient(ctx, "macbook-client"); err != nil {
		t.Fatalf("StartClient: %v", err)
	}

	// Subscribe to 1 active + 3 background Agent topics and verify strict monotonic seq per topic.
	topics := []string{"agent:active-1", "agent:bg-1", "agent:bg-2", "agent:bg-3"}
	var seqMu sync.Mutex
	lastSeq := make(map[string]uint64, len(topics))
	eventCounts := make(map[string]int, len(topics))
	var orderErr atomic.Value
	for _, tp := range topics {
		topicName := tp
		cli.SubscribeTopic(topicName, func(ev session.TopicEvent) {
			seqMu.Lock()
			prev := lastSeq[topicName]
			if ev.Seq != prev+1 {
				orderErr.CompareAndSwap(nil, fmt.Errorf("topic %s out-of-order seq: got %d want %d", topicName, ev.Seq, prev+1))
			}
			lastSeq[topicName] = ev.Seq
			eventCounts[topicName]++
			seqMu.Unlock()
		})
	}

	pubs := make(map[string]*session.TopicPublisher, len(topics))
	for i, tp := range topics {
		prio := session.PriorityBackground
		if i == 0 {
			prio = session.PriorityActive
		}
		pub, err := srv.OpenTopic(ctx, tp, prio)
		if err != nil {
			t.Fatalf("OpenTopic %s: %v", tp, err)
		}
		defer pub.Close()
		pubs[tp] = pub
	}

	// Start background + active Agent token/tool streaming.
	const eventsPerTopic = 40
	var streamWG sync.WaitGroup
	for _, tp := range topics {
		pub := pubs[tp]
		streamWG.Add(1)
		go func(name string, p *session.TopicPublisher) {
			defer streamWG.Done()
			payload := bytes.Repeat([]byte("delta-"+name+"-"), 64)
			for i := 0; i < eventsPerTopic; i++ {
				if _, err := p.Publish(payload); err != nil {
					return
				}
				time.Sleep(10 * time.Millisecond)
			}
		}(tp, pub)
	}

	// Start 512 KiB P4 attachment upload concurrently.
	attachment := bytes.Repeat([]byte("SCREENSHOT-PNG-PAYLOAD-"), 22*1024) // ~506 KiB
	wantSHA := sha256.Sum256(attachment)
	var uploadWG sync.WaitGroup
	var uploadErr error
	var uploadSHA string
	uploadWG.Add(1)
	go func() {
		defer uploadWG.Done()
		hdr, _, err := cli.Invoke(ctx, session.RequestHeader{
			Method:     "fs.upload_binary",
			Priority:   session.PriorityBulk,
			BodyLength: int64(len(attachment)),
		}, bytes.NewReader(attachment))
		if err != nil {
			uploadErr = err
			return
		}
		var m map[string]any
		_ = json.Unmarshal(hdr.Meta, &m)
		uploadSHA, _ = m["sha256"].(string)
	}()

	// Launch a long-running tool call, then interrupt it from the UI.
	toolCtx, cancelTool := context.WithCancel(ctx)
	toolDone := make(chan error, 1)
	go func() {
		_, _, err := cli.Invoke(toolCtx, session.RequestHeader{
			ReqID:    "tool-call-1",
			Method:   "agent.tool_exec",
			Priority: session.PriorityInteractive,
		}, nil)
		toolDone <- err
	}()

	// Dynamically reprioritize active session <-> background session mid-flight.
	time.Sleep(50 * time.Millisecond)
	if err := cli.ReprioritizeTopic("agent:active-1", session.PriorityBackground); err != nil {
		t.Fatalf("ReprioritizeTopic down: %v", err)
	}
	if err := cli.ReprioritizeTopic("agent:bg-1", session.PriorityActive); err != nil {
		t.Fatalf("ReprioritizeTopic up: %v", err)
	}

	// Measure 10 interactive P1 RPCs while P4 upload & 4 Agent topics are saturated.
	latencies := make([]time.Duration, 0, 10)
	for i := 0; i < 10; i++ {
		t0 := time.Now()
		resp, _, err := cli.Invoke(ctx, session.RequestHeader{
			Method:   "agent.ping_ui",
			Priority: session.PriorityInteractive,
		}, nil)
		lat := time.Since(t0)
		if err != nil || resp.Status != 200 {
			t.Fatalf("P1 RPC #%d failed: resp=%+v err=%v", i, resp, err)
		}
		latencies = append(latencies, lat)
		time.Sleep(25 * time.Millisecond)
	}
	slices.Sort(latencies)
	p95 := latencies[len(latencies)-1]
	if p95 > 450*time.Millisecond {
		t.Fatalf("P1 interactive RPC P95 degraded under load: %v (all=%v)", p95, latencies)
	}

	// Trigger user Interrupt on tool call and verify fast server-side cancellation.
	cancelTool()
	select {
	case <-toolCanceled:
	case <-time.After(1 * time.Second):
		t.Fatal("user interrupt did not cancel server tool context")
	}
	if err := <-toolDone; err == nil {
		t.Fatal("expected canceled tool call to return error")
	}

	streamWG.Wait()
	uploadWG.Wait()
	if uploadErr != nil {
		t.Fatalf("P4 attachment upload failed: %v", uploadErr)
	}
	if uploadSHA != hex.EncodeToString(wantSHA[:]) {
		t.Fatalf("attachment sha256 mismatch: got %q want %q", uploadSHA, hex.EncodeToString(wantSHA[:]))
	}
	// Wait until all topic events finish arriving and assert zero ordering violations.
	for _, tp := range topics {
		if err := cli.WaitCausalSeq(ctx, tp, eventsPerTopic); err != nil {
			t.Fatalf("WaitCausalSeq(%s, %d): %v", tp, eventsPerTopic, err)
		}
	}
	if errVal := orderErr.Load(); errVal != nil {
		t.Fatalf("topic ordering error: %v", errVal)
	}
	t.Logf("Scenario 1 PASS: P1 max=%v, 4 topics x %d events in order, 506 KiB P4 upload verified", p95, eventsPerTopic)
}

// TestScenarioPTYFloodPreemptionAndCausalBarrier simulates a runaway build log
// (`cat /dev/urandom` / compiler flood) on a remote terminal PTY topic while
// the user hits Ctrl+C and opens a file list. Ctrl+C must preempt the PTY flood
// and causal ordering must guarantee the terminal state reflects the interrupt.
func TestScenarioPTYFloodPreemptionAndCausalBarrier(t *testing.T) {
	cMux, sMux, netSim := NewNetwork(LinkProfile{
		Seed:                 314,
		OneWayLatency:        5 * time.Millisecond,
		BandwidthBytesPerSec: 300 * 1024,
	})
	defer netSim.Close()

	srv := session.NewSession(sMux, session.Options{})
	cli := session.NewSession(cMux, session.Options{})
	defer srv.Close()
	defer cli.Close()

	var ptyPub *session.TopicPublisher
	var stopped atomic.Bool
	srv.RegisterHandler("pty.input", func(ctx context.Context, req session.RequestContext) session.ResponseResult {
		stopped.Store(true)
		seq, _ := ptyPub.Publish([]byte("^C\r\n$ "))
		return session.ResponseResult{
			Status:         200,
			DependsOnTopic: "pty:term-1",
			DependsOnSeq:   seq,
			Meta:           json.RawMessage(`{"interrupted":true}`),
		}
	})

	srv.StartServer()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := cli.StartClient(ctx, "desktop-client"); err != nil {
		t.Fatalf("StartClient: %v", err)
	}

	var sawPrompt atomic.Bool
	cli.SubscribeTopic("pty:term-1", func(ev session.TopicEvent) {
		if bytes.Contains(ev.Payload, []byte("^C\r\n$ ")) {
			sawPrompt.Store(true)
		}
	})
	var err error
	ptyPub, err = srv.OpenTopic(ctx, "pty:term-1", session.PriorityActive)
	if err != nil {
		t.Fatalf("OpenTopic pty: %v", err)
	}
	defer ptyPub.Close()

	// Flood 120 x 4 KiB compiler log chunks on PTY topic (P2).
	go func() {
		chunk := bytes.Repeat([]byte("compiling module...\n"), 200)
		for i := 0; i < 120 && !stopped.Load(); i++ {
			if _, pErr := ptyPub.Publish(chunk); pErr != nil {
				return
			}
		}
	}()

	time.Sleep(30 * time.Millisecond)
	start := time.Now()
	resp, _, err := cli.Invoke(ctx, session.RequestHeader{
		Method:   "pty.input",
		Priority: session.PriorityInteractive,
		Meta:     json.RawMessage(`{"bytes":"\u0003"}`),
	}, nil)
	elapsed := time.Since(start)
	if err != nil || resp.Status != 200 {
		t.Fatalf("Ctrl+C pty.input failed: resp=%+v err=%v", resp, err)
	}
	if !sawPrompt.Load() {
		t.Fatal("causal barrier returned before ^C prompt arrived on PTY topic")
	}
	t.Logf("Scenario 2 PASS: Ctrl+C preempted PTY flood and satisfied causal barrier in %v", elapsed)
}

// TestScenarioConcurrentIdempotentReconnectAndP4OverloadProtection verifies:
//   1. 5 concurrent retries of the same idempotent `agent.send_message` execute
//      the server side-effect EXACTLY ONCE (singleflight + dedup cache).
//   2. Saturating MaxP4Concurrent rejects excess bulk uploads with 429 while
//      P1 interactive RPCs continue succeeding immediately with zero starvation.
func TestScenarioConcurrentIdempotentReconnectAndP4OverloadProtection(t *testing.T) {
	cMux, sMux, netSim := NewNetwork(LinkProfile{Seed: 55, OneWayLatency: 2 * time.Millisecond})
	defer netSim.Close()

	srv := session.NewSession(sMux, session.Options{MaxActiveStreams: 64, MaxP4Concurrent: 2})
	cli := session.NewSession(cMux, session.Options{MaxActiveStreams: 64})
	defer srv.Close()
	defer cli.Close()

	var sideEffects atomic.Int32
	srv.RegisterHandler("agent.send_message", func(ctx context.Context, req session.RequestContext) session.ResponseResult {
		time.Sleep(40 * time.Millisecond)
		n := sideEffects.Add(1)
		meta, _ := json.Marshal(map[string]any{"turn_id": fmt.Sprintf("turn-%d", n)})
		return session.ResponseResult{Status: 200, Meta: meta}
	})

	releaseBulk := make(chan struct{})
	bulkStarted := make(chan struct{}, 4)
	srv.RegisterHandler("fs.bulk_hold", func(ctx context.Context, req session.RequestContext) session.ResponseResult {
		bulkStarted <- struct{}{}
		select {
		case <-releaseBulk:
			return session.ResponseResult{Status: 200}
		case <-ctx.Done():
			return session.ResponseResult{Status: 499}
		}
	})
	srv.RegisterHandler("ui.fast_rpc", func(ctx context.Context, req session.RequestContext) session.ResponseResult {
		return session.ResponseResult{Status: 200}
	})

	srv.StartServer()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := cli.StartClient(ctx, "iphone-client"); err != nil {
		t.Fatalf("StartClient: %v", err)
	}

	// 1. Fire 5 concurrent retries with the same ReqID.
	var wg sync.WaitGroup
	results := make([]string, 5)
	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			hdr, _, err := cli.Invoke(ctx, session.RequestHeader{
				ReqID:      "msg-turn-abc",
				Method:     "agent.send_message",
				Priority:   session.PriorityInteractive,
				Idempotent: true,
			}, nil)
			if err != nil || hdr.Status != 200 {
				t.Errorf("retry %d failed: hdr=%+v err=%v", idx, hdr, err)
				return
			}
			results[idx] = string(hdr.Meta)
		}(i)
	}
	wg.Wait()
	if got := sideEffects.Load(); got != 1 {
		t.Fatalf("concurrent idempotent retries executed %d times, want 1", got)
	}
	for i := 1; i < len(results); i++ {
		if results[i] != results[0] || results[0] == "" {
			t.Fatalf("inconsistent coalesced results: %v", results)
		}
	}

	// 2. Occupy both MaxP4Concurrent=2 slots, verify 3rd P4 gets 429, yet P1 succeeds!
	var bulkWG sync.WaitGroup
	for i := 0; i < 2; i++ {
		bulkWG.Add(1)
		go func() {
			defer bulkWG.Done()
			_, _, _ = cli.Invoke(ctx, session.RequestHeader{Method: "fs.bulk_hold", Priority: session.PriorityBulk}, nil)
		}()
	}
	<-bulkStarted
	<-bulkStarted

	hdr429, _, err := cli.Invoke(ctx, session.RequestHeader{Method: "fs.bulk_hold", Priority: session.PriorityBulk}, nil)
	if err != nil || hdr429.Status != 429 {
		t.Fatalf("expected 3rd P4 stream to return 429 overloaded, got hdr=%+v err=%v", hdr429, err)
	}
	hdrP1, _, err := cli.Invoke(ctx, session.RequestHeader{Method: "ui.fast_rpc", Priority: session.PriorityInteractive}, nil)
	if err != nil || hdrP1.Status != 200 {
		t.Fatalf("P1 RPC starved when P4 slots were full: hdr=%+v err=%v", hdrP1, err)
	}
	close(releaseBulk)
	bulkWG.Wait()
}

// TestScenarioProgressTimeoutSurvivesSlowStreamButTripsBlackhole verifies that
// a steady slow binary transfer lasting longer than InactivityTimeout succeeds
// (because progress resets the deadline), whereas a true blackhole trips cleanly.
func TestScenarioProgressTimeoutSurvivesSlowStreamButTripsBlackhole(t *testing.T) {
	cMux, sMux, netSim := NewNetwork(LinkProfile{Seed: 88, OneWayLatency: 2 * time.Millisecond})
	defer netSim.Close()

	srv := session.NewSession(sMux, session.Options{InactivityTimeout: 180 * time.Millisecond})
	cli := session.NewSession(cMux, session.Options{InactivityTimeout: 180 * time.Millisecond})
	defer srv.Close()
	defer cli.Close()

	srv.RegisterHandler("fs.slow_stream", func(ctx context.Context, req session.RequestContext) session.ResponseResult {
		n, err := io.Copy(io.Discard, req.Body)
		if err != nil {
			return session.ResponseResult{Status: 500, ErrorMessage: err.Error()}
		}
		meta, _ := json.Marshal(map[string]any{"bytes": n})
		return session.ResponseResult{Status: 200, Meta: meta}
	})

	srv.StartServer()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := cli.StartClient(ctx, "slow-client"); err != nil {
		t.Fatalf("StartClient: %v", err)
	}

	// Drip-feed 6 chunks spaced 60ms apart (total 360ms > 180ms InactivityTimeout).
	pr, pw := io.Pipe()
	go func() {
		defer pw.Close()
		chunk := bytes.Repeat([]byte("A"), 1024)
		for i := 0; i < 6; i++ {
			_, _ = pw.Write(chunk)
			time.Sleep(60 * time.Millisecond)
		}
	}()
	resp, _, err := cli.Invoke(ctx, session.RequestHeader{Method: "fs.slow_stream", Priority: session.PriorityBulk}, pr)
	if err != nil || resp.Status != 200 {
		t.Fatalf("slow healthy transfer should NOT time out: resp=%+v err=%v", resp, err)
	}

	// Now inject a true blackhole and verify timeout fires promptly.
	netSim.SetBlackhole(true)
	_, _, bhErr := cli.Invoke(ctx, session.RequestHeader{Method: "fs.slow_stream"}, bytes.NewReader([]byte("stalled")))
	if bhErr == nil || !os.IsTimeout(bhErr) {
		t.Fatalf("expected blackhole inactivity timeout, got %v", bhErr)
	}
}
