package session

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"kong/internal/irohp2p"
)

func setupLiveIrohSessionPair(t testing.TB, opts Options) (*Session, *Session, func()) {
	t.Helper()
	srvEP, err := irohp2p.NewEndpoint()
	if err != nil {
		t.Skipf("irohp2p native unavailable: %v", err)
	}
	cliEP, err := irohp2p.NewEndpoint()
	if err != nil {
		_ = srvEP.Close()
		t.Fatalf("NewEndpoint client: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	srvInfo, err := srvEP.Start(ctx, irohp2p.EndpointConfig{
		ALPN:                 ALPN,
		DisableDefaultRelays: true,
		DisableDiscovery:     true,
	})
	if err != nil {
		_ = srvEP.Close()
		_ = cliEP.Close()
		t.Fatalf("srvEP.Start: %v", err)
	}
	if _, err := cliEP.Start(ctx, irohp2p.EndpointConfig{
		ALPN:                 ALPN,
		DisableDefaultRelays: true,
		DisableDiscovery:     true,
	}); err != nil {
		_ = srvEP.Close()
		_ = cliEP.Close()
		t.Fatalf("cliEP.Start: %v", err)
	}

	srvReady := make(chan *Session, 1)
	go func() {
		conn, aErr := srvEP.Accept(ctx)
		if aErr != nil {
			return
		}
		sess := NewSession(NewIrohMux(conn), opts)
		sess.StartServer()
		srvReady <- sess
	}()

	cliConn, err := cliEP.Connect(ctx, irohp2p.PeerAddr{
		EndpointID:  srvInfo.EndpointID,
		DirectAddrs: localLoopbackDirectAddrs(srvInfo.DirectAddrs),
	}, ALPN)
	if err != nil {
		_ = srvEP.Close()
		_ = cliEP.Close()
		t.Fatalf("cliEP.Connect: %v", err)
	}
	cliSess := NewSession(NewIrohMux(cliConn), opts)
	if err := cliSess.StartClient(ctx, "stress-client"); err != nil {
		_ = cliSess.Close()
		_ = srvEP.Close()
		_ = cliEP.Close()
		t.Fatalf("StartClient: %v", err)
	}
	srvSess := <-srvReady

	cleanup := func() {
		_ = cliSess.Close()
		_ = srvSess.Close()
		_ = cliEP.Close()
		_ = srvEP.Close()
	}
	return cliSess, srvSess, cleanup
}

// TestKongNetStressLiveIrohConcurrentStreamsAndTopics stress-tests a single
// live Rust Iroh 1.5 QUIC connection with mixed Kong production workloads:
//   - 48 concurrent P1 RPCs (4 rounds x 12 workers) measuring P50/P95/P99 latency
//   - 6 concurrent P4 512 KiB raw binary transfers verifying SHA-256 integrity
//   - 4 concurrent high-frequency Topic streams (1000 total ordered events)
func TestKongNetStressLiveIrohConcurrentStreamsAndTopics(t *testing.T) {
	cli, srv, cleanup := setupLiveIrohSessionPair(t, Options{
		MaxActiveStreams: 256,
		MaxP4Concurrent:  8,
	})
	defer cleanup()

	srv.RegisterHandler("rpc.echo", func(_ context.Context, req RequestContext) ResponseResult {
		return ResponseResult{Status: 200, Meta: req.Header.Meta}
	})
	srv.RegisterHandler("fs.upload_sha", func(_ context.Context, req RequestContext) ResponseResult {
		h := sha256.New()
		n, err := io.Copy(h, req.Body)
		if err != nil {
			return ResponseResult{Status: 500, ErrorMessage: err.Error()}
		}
		meta, _ := json.Marshal(map[string]any{"bytes": n, "sha256": hex.EncodeToString(h.Sum(nil))})
		return ResponseResult{Status: 200, Meta: meta}
	})

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	// 1. Open 4 high-frequency topic streams (250 events each = 1000 events).
	const topicCount = 4
	const eventsPerTopic = 250
	var topicSeqErr atomic.Value
	pubs := make([]*TopicPublisher, topicCount)
	for i := 0; i < topicCount; i++ {
		topic := fmt.Sprintf("agent:stress-%d", i)
		var prev uint64
		cli.SubscribeTopic(topic, func(ev TopicEvent) {
			if ev.Seq != prev+1 {
				topicSeqErr.CompareAndSwap(nil, fmt.Errorf("topic %s seq gap: got %d want %d", topic, ev.Seq, prev+1))
			}
			prev = ev.Seq
		})
		prio := PriorityBackground
		if i == 0 {
			prio = PriorityActive
		}
		pub, err := srv.OpenTopic(ctx, topic, prio)
		if err != nil {
			t.Fatalf("OpenTopic %s: %v", topic, err)
		}
		defer pub.Close()
		pubs[i] = pub
	}

	var wg sync.WaitGroup
	// Topic publishers.
	for i := 0; i < topicCount; i++ {
		pub := pubs[i]
		wg.Add(1)
		go func(id int, p *TopicPublisher) {
			defer wg.Done()
			msg := bytes.Repeat([]byte(fmt.Sprintf("evt-%d-", id)), 40)
			for j := 0; j < eventsPerTopic; j++ {
				if _, err := p.Publish(msg); err != nil {
					t.Errorf("Publish topic %d: %v", id, err)
					return
				}
			}
		}(i, pub)
	}

	// 6 concurrent 512 KiB P4 binary uploads (3 MiB total).
	const bulkWorkers = 6
	bulkData := bytes.Repeat([]byte("KONGNET-STRESS-BINARY-DATA-01234"), 16*1024) // 512 KiB
	wantSHA := sha256.Sum256(bulkData)
	wantSHAHex := hex.EncodeToString(wantSHA[:])
	bulkStart := time.Now()
	var bulkBytes atomic.Int64
	for i := 0; i < bulkWorkers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			hdr, _, err := cli.Invoke(ctx, RequestHeader{
				Method:     "fs.upload_sha",
				Priority:   PriorityBulk,
				BodyLength: int64(len(bulkData)),
			}, bytes.NewReader(bulkData))
			if err != nil || hdr.Status != 200 {
				t.Errorf("bulk worker %d failed: hdr=%+v err=%v", idx, hdr, err)
				return
			}
			var m map[string]any
			_ = json.Unmarshal(hdr.Meta, &m)
			if m["sha256"] != wantSHAHex {
				t.Errorf("bulk worker %d sha mismatch: got %v want %s", idx, m["sha256"], wantSHAHex)
				return
			}
			bulkBytes.Add(int64(len(bulkData)))
		}(i)
	}

	// 12 concurrent P1 workers x 8 RPCs = 96 concurrent interactive RPCs.
	const p1Workers = 12
	const p1PerWorker = 8
	var latMu sync.Mutex
	latencies := make([]time.Duration, 0, p1Workers*p1PerWorker)
	for i := 0; i < p1Workers; i++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for j := 0; j < p1PerWorker; j++ {
				t0 := time.Now()
				meta := json.RawMessage(fmt.Sprintf(`{"w":%d,"j":%d}`, w, j))
				hdr, _, err := cli.Invoke(ctx, RequestHeader{
					Method:   "rpc.echo",
					Priority: PriorityInteractive,
					Meta:     meta,
				}, nil)
				lat := time.Since(t0)
				if err != nil || hdr.Status != 200 || !bytes.Equal(hdr.Meta, meta) {
					t.Errorf("P1 RPC (%d,%d) failed: hdr=%+v err=%v", w, j, hdr, err)
					return
				}
				latMu.Lock()
				latencies = append(latencies, lat)
				latMu.Unlock()
			}
		}(i)
	}

	wg.Wait()
	bulkElapsed := time.Since(bulkStart)

	for i := 0; i < topicCount; i++ {
		topic := fmt.Sprintf("agent:stress-%d", i)
		if err := cli.WaitCausalSeq(ctx, topic, eventsPerTopic); err != nil {
			t.Fatalf("WaitCausalSeq(%s): %v", topic, err)
		}
	}
	if errVal := topicSeqErr.Load(); errVal != nil {
		t.Fatalf("topic sequence integrity error: %v", errVal)
	}
	if len(latencies) != p1Workers*p1PerWorker {
		t.Fatalf("completed %d/%d P1 RPCs", len(latencies), p1Workers*p1PerWorker)
	}
	slices.Sort(latencies)
	p50 := latencies[len(latencies)/2]
	p95 := latencies[(len(latencies)*95)/100]
	p99 := latencies[(len(latencies)*99)/100]
	mbps := float64(bulkBytes.Load()) / (1024 * 1024) / bulkElapsed.Seconds()
	t.Logf("Live Iroh QUIC Stress PASS: 96 P1 RPCs (P50=%v P95=%v P99=%v), %.1f MiB/s bulk across %d streams, %d topic events",
		p50, p95, p99, mbps, bulkWorkers, topicCount*eventsPerTopic)
}

func BenchmarkKongNetLiveIrohP1RPC(b *testing.B) {
	cli, srv, cleanup := setupLiveIrohSessionPair(b, Options{})
	defer cleanup()

	srv.RegisterHandler("bench.ping", func(_ context.Context, _ RequestContext) ResponseResult {
		return ResponseResult{Status: 200, Meta: json.RawMessage(`{"ok":true}`)}
	})

	ctx := context.Background()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		hdr, _, err := cli.Invoke(ctx, RequestHeader{Method: "bench.ping", Priority: PriorityInteractive}, nil)
		if err != nil || hdr.Status != 200 {
			b.Fatalf("Invoke failed: hdr=%+v err=%v", hdr, err)
		}
	}
}

func BenchmarkKongNetLiveIrohBulkBinaryThroughput(b *testing.B) {
	cli, srv, cleanup := setupLiveIrohSessionPair(b, Options{})
	defer cleanup()

	srv.RegisterHandler("bench.sink", func(_ context.Context, req RequestContext) ResponseResult {
		_, _ = io.Copy(io.Discard, req.Body)
		return ResponseResult{Status: 200}
	})

	payload := bytes.Repeat([]byte("B"), 1<<20) // 1 MiB
	ctx := context.Background()
	b.SetBytes(int64(len(payload)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		hdr, _, err := cli.Invoke(ctx, RequestHeader{
			Method:     "bench.sink",
			Priority:   PriorityBulk,
			BodyLength: int64(len(payload)),
		}, bytes.NewReader(payload))
		if err != nil || hdr.Status != 200 {
			b.Fatalf("bulk invoke failed: hdr=%+v err=%v", hdr, err)
		}
	}
}

func BenchmarkKongNetTopicPublishThroughput(b *testing.B) {
	cli, srv, cleanup := setupLiveIrohSessionPair(b, Options{})
	defer cleanup()

	ctx := context.Background()
	var recvCount atomic.Uint64
	cli.SubscribeTopic("bench:topic", func(ev TopicEvent) {
		recvCount.Store(ev.Seq)
	})
	pub, err := srv.OpenTopic(ctx, "bench:topic", PriorityActive)
	if err != nil {
		b.Fatalf("OpenTopic: %v", err)
	}
	defer pub.Close()

	payload := bytes.Repeat([]byte("token-delta-"), 32) // 384 B
	b.SetBytes(int64(len(payload)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := pub.Publish(payload); err != nil {
			b.Fatalf("Publish: %v", err)
		}
	}
	if b.N > 0 {
		if err := cli.WaitCausalSeq(ctx, "bench:topic", uint64(b.N)); err != nil {
			b.Fatalf("WaitCausalSeq: %v", err)
		}
	}
}
