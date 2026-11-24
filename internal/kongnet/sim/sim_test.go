package sim

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"kong/internal/kongnet/session"
)

func TestP1RPCLowLatencyUnderP4BulkSaturation(t *testing.T) {
	// Constrained 160 KB/s link with 5ms one-way latency: a 256 KB P4 upload takes ~1.6s,
	// yet a P1 interactive RPC launched mid-transfer must preempt and complete rapidly!
	cMux, sMux, netSim := NewNetwork(LinkProfile{
		Seed:                 7,
		OneWayLatency:        5 * time.Millisecond,
		BandwidthBytesPerSec: 160 * 1024,
	})
	defer netSim.Close()

	srv := session.NewSession(sMux, session.Options{})
	cli := session.NewSession(cMux, session.Options{})
	defer srv.Close()
	defer cli.Close()

	srv.RegisterHandler("fs.upload_raw", func(ctx context.Context, req session.RequestContext) session.ResponseResult {
		h := sha256.New()
		n, err := io.Copy(h, req.Body)
		if err != nil {
			return session.ResponseResult{Status: 500, ErrorMessage: err.Error()}
		}
		meta, _ := json.Marshal(map[string]any{
			"bytes":  n,
			"sha256": hex.EncodeToString(h.Sum(nil)),
		})
		return session.ResponseResult{Status: 200, Meta: meta}
	})
	srv.RegisterHandler("ping.interactive", func(ctx context.Context, req session.RequestContext) session.ResponseResult {
		return session.ResponseResult{Status: 200, Meta: json.RawMessage(`{"pong":true}`)}
	})

	srv.StartServer()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := cli.StartClient(ctx, "sim-client"); err != nil {
		t.Fatalf("StartClient: %v", err)
	}

	bulkPayload := bytes.Repeat([]byte("KONGNET-BINARY-BLOCK-"), 12000) // ~252 KiB raw binary
	expectedSum := sha256.Sum256(bulkPayload)

	var wg sync.WaitGroup
	var bulkErr error
	var bulkMeta map[string]any
	wg.Add(1)
	go func() {
		defer wg.Done()
		hdr, _, err := cli.Invoke(ctx, session.RequestHeader{
			Method:     "fs.upload_raw",
			Priority:   session.PriorityBulk,
			BodyLength: int64(len(bulkPayload)),
		}, bytes.NewReader(bulkPayload))
		if err != nil {
			bulkErr = err
			return
		}
		_ = json.Unmarshal(hdr.Meta, &bulkMeta)
	}()

	// Wait briefly so P4 bulk stream saturates the send queue, then fire P1 RPC.
	time.Sleep(40 * time.Millisecond)
	p1Start := time.Now()
	p1Resp, _, err := cli.Invoke(ctx, session.RequestHeader{
		Method:   "ping.interactive",
		Priority: session.PriorityInteractive,
	}, nil)
	p1Elapsed := time.Since(p1Start)
	if err != nil || p1Resp.Status != 200 {
		t.Fatalf("P1 RPC failed: resp=%+v err=%v", p1Resp, err)
	}
	if p1Elapsed > 400*time.Millisecond {
		t.Fatalf("P1 RPC starved behind P4 bulk upload: elapsed=%v (want < 400ms)", p1Elapsed)
	}

	wg.Wait()
	if bulkErr != nil {
		t.Fatalf("P4 bulk upload failed: %v", bulkErr)
	}
	if bulkMeta["sha256"] != hex.EncodeToString(expectedSum[:]) {
		t.Fatalf("raw binary sha256 mismatch: got %v want %s", bulkMeta["sha256"], hex.EncodeToString(expectedSum[:]))
	}
}

func TestWireCancelIdempotencyCausalBarrierAndBlackholeTimeout(t *testing.T) {
	cMux, sMux, netSim := NewNetwork(LinkProfile{
		Seed:          99,
		OneWayLatency: 2 * time.Millisecond,
	})
	defer netSim.Close()

	srv := session.NewSession(sMux, session.Options{InactivityTimeout: 200 * time.Millisecond})
	cli := session.NewSession(cMux, session.Options{InactivityTimeout: 200 * time.Millisecond})
	defer srv.Close()
	defer cli.Close()

	serverCanceled := make(chan struct{}, 1)
	srv.RegisterHandler("slow.op", func(ctx context.Context, req session.RequestContext) session.ResponseResult {
		<-ctx.Done()
		select {
		case serverCanceled <- struct{}{}:
		default:
		}
		return session.ResponseResult{Status: 499, ErrorCode: "canceled"}
	})

	var execCount atomic.Int32
	srv.RegisterHandler("mutate.once", func(ctx context.Context, req session.RequestContext) session.ResponseResult {
		n := execCount.Add(1)
		meta, _ := json.Marshal(map[string]any{"count": n})
		return session.ResponseResult{Status: 200, Meta: meta}
	})

	var pub *session.TopicPublisher
	srv.RegisterHandler("agent.send", func(ctx context.Context, req session.RequestContext) session.ResponseResult {
		// Delay topic publication slightly so the RPC response arrives first on the wire;
		// the causal barrier MUST hold the client until topic seq=3 is applied!
		go func() {
			time.Sleep(30 * time.Millisecond)
			_, _ = pub.Publish([]byte("ev1"))
			_, _ = pub.Publish([]byte("ev2"))
			_, _ = pub.Publish([]byte("ev3"))
		}()
		return session.ResponseResult{
			Status:         200,
			DependsOnTopic: "agent:s1",
			DependsOnSeq:   3,
		}
	})

	srv.StartServer()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := cli.StartClient(ctx, "sim-client"); err != nil {
		t.Fatalf("StartClient: %v", err)
	}

	// 1. Wire-level cancellation propagates to server handler ctx.
	cancelCtx, cancelCall := context.WithCancel(ctx)
	go func() {
		time.Sleep(25 * time.Millisecond)
		cancelCall()
	}()
	_, _, err := cli.Invoke(cancelCtx, session.RequestHeader{Method: "slow.op", ReqID: "cancel-1"}, nil)
	if err == nil {
		t.Fatal("expected canceled RPC to return error")
	}
	select {
	case <-serverCanceled:
	case <-time.After(1 * time.Second):
		t.Fatal("server handler context was not canceled by wire Cancel")
	}

	// 2. Idempotent req_id executes server handler exactly once.
	for i := 0; i < 2; i++ {
		hdr, _, err := cli.Invoke(ctx, session.RequestHeader{
			ReqID:      "idem-42",
			Method:     "mutate.once",
			Idempotent: true,
		}, nil)
		if err != nil || hdr.Status != 200 {
			t.Fatalf("idempotent call %d failed: hdr=%+v err=%v", i, hdr, err)
		}
	}
	if got := execCount.Load(); got != 1 {
		t.Fatalf("idempotent handler executed %d times, want 1", got)
	}

	// 3. Causal barrier holds RPC response until topic seq=3 is applied locally.
	var received []string
	var recvMu sync.Mutex
	cli.SubscribeTopic("agent:s1", func(ev session.TopicEvent) {
		recvMu.Lock()
		received = append(received, string(ev.Payload))
		recvMu.Unlock()
	})
	pub, err = srv.OpenTopic(ctx, "agent:s1", session.PriorityActive)
	if err != nil {
		t.Fatalf("OpenTopic: %v", err)
	}
	defer pub.Close()

	resp, _, err := cli.Invoke(ctx, session.RequestHeader{Method: "agent.send"}, nil)
	if err != nil || resp.Status != 200 {
		t.Fatalf("agent.send failed: resp=%+v err=%v", resp, err)
	}
	recvMu.Lock()
	gotEvents := len(received)
	recvMu.Unlock()
	if gotEvents < 3 {
		t.Fatalf("causal barrier returned before topic seq=3 arrived: got %d events", gotEvents)
	}

	// 4. Blackhole triggers progress-based inactivity timeout cleanly.
	netSim.SetBlackhole(true)
	_, _, bhErr := cli.Invoke(ctx, session.RequestHeader{Method: "mutate.once", ReqID: "bh-1"}, nil)
	if !os.IsTimeout(bhErr) && bhErr == nil {
		t.Fatalf("expected blackhole inactivity timeout, got %v", bhErr)
	}
}
