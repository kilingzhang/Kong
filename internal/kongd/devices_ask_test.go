//go:build !ios && !android

package kongd

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"kong/internal/daemonctl"
	"kong/internal/kongproto"
)

// askStep posts one step of an ask to s as the device with key, over a link
// that took road.
func askStep(t *testing.T, s *Server, road, key string, req kongproto.DevicesAskRequest) (int, kongproto.DevicesAskReply, kongproto.APIError) {
	t.Helper()
	h := s.remoteServeHandler(func(*http.Request) (kongproto.Principal, error) {
		return s.linkPrincipal(kongproto.Principal{Transport: "link", Path: road, RemoteAddr: "p2p://" + key}, key), nil
	})
	body, _ := json.Marshal(req)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodPost, kongproto.DevicesAskPath, bytes.NewReader(body)))
	var reply kongproto.DevicesAskReply
	var apiErr kongproto.APIError
	if w.Code == http.StatusOK {
		_ = json.Unmarshal(w.Body.Bytes(), &reply)
	} else {
		_ = json.Unmarshal(w.Body.Bytes(), &apiErr)
	}
	return w.Code, reply, apiErr
}

// askAndReveal runs the first two steps of an ask from key and returns the
// question's ID and the number the asking device computes.
func askAndReveal(t *testing.T, s *Server, key, name string) (string, string) {
	t.Helper()
	nonce, _ := kongproto.NewAskNonce()
	code, first, apiErr := askStep(t, s, "lan", key, kongproto.DevicesAskRequest{
		Step: kongproto.AskStepAsk, Commit: kongproto.AskCommit(nonce), Name: name, Kind: "macos",
	})
	if code != http.StatusOK || first.State != kongproto.AskWaiting {
		t.Fatalf("ask from %s: %d %+v %+v", name, code, first, apiErr)
	}
	code, _, apiErr = askStep(t, s, "lan", key, kongproto.DevicesAskRequest{Step: kongproto.AskStepReveal, ID: first.ID, Nonce: nonce})
	if code != http.StatusOK {
		t.Fatalf("reveal from %s: %d %+v", name, code, apiErr)
	}
	return first.ID, kongproto.AskNumber(key, s.devicesList().snapshot().Self, nonce, first.Nonce)
}

// An ask over a relay or the public internet is refused: across the internet
// a device cannot tell who is next to the user.
func TestAskOnlyOnTheSameNetwork(t *testing.T) {
	s := managementServer(t)
	stranger := testDeviceKey(0x77)
	nonce, _ := kongproto.NewAskNonce()
	for _, tc := range []struct {
		road string
		want int
	}{
		{"relay", http.StatusForbidden},
		{"direct", http.StatusForbidden},
		{"lan", http.StatusOK},
		{"tailnet", http.StatusOK},
	} {
		code, reply, apiErr := askStep(t, s, tc.road, stranger, kongproto.DevicesAskRequest{Step: kongproto.AskStepAsk, Commit: kongproto.AskCommit(nonce)})
		if code != tc.want {
			t.Fatalf("ask over %s: %d, want %d", tc.road, code, tc.want)
		}
		if code != http.StatusOK && apiErr.Code != kongproto.ErrCodeNotNearby {
			t.Fatalf("ask over %s refused with %+v, want not_nearby", tc.road, apiErr)
		}
		if code == http.StatusOK && (reply.State != kongproto.AskWaiting || !kongproto.ValidAskNonce(reply.Nonce)) {
			t.Fatalf("ask over %s: %+v", tc.road, reply)
		}
	}
	if asks := s.asksSnapshot(); len(asks.Questions) != 0 {
		t.Fatalf("a question shows before the asking device revealed its nonce: %+v", asks)
	}
}

// The question shows only after the reveal, with the number the asking
// device computes; Add adds the device and the asking device's wait learns
// it with the list.
func TestAskShowsTheNumberAndAddAddsTheDevice(t *testing.T) {
	s := managementServer(t)
	asker := testDeviceKey(0x41)
	id, number := askAndReveal(t, s, asker, "MacBook Air")
	asks := s.asksSnapshot()
	if len(asks.Questions) != 1 {
		t.Fatalf("questions = %+v", asks.Questions)
	}
	q := asks.Questions[0]
	if q.Number != number || q.Name != "MacBook Air" || !q.Joining || q.Device != asker {
		t.Fatalf("question = %+v, want number %s from MacBook Air, joining", q, number)
	}
	if _, err := s.answerAsk(kongproto.DevicesAskAnswerInput{ID: id, Number: "000000x", Accept: true}); err == nil {
		t.Fatal("answered with the wrong number")
	}
	if _, apiErr := s.answerAsk(kongproto.DevicesAskAnswerInput{Number: kongproto.FormatAskNumber(number), Accept: true}); apiErr != nil {
		t.Fatalf("accept: %+v", apiErr)
	}
	e, member := s.devicesList().member(asker)
	if !member || e.AddedVia != kongproto.DeviceAddedNearby || e.Name != "MacBook Air" {
		t.Fatalf("entry = %+v member=%v", e, member)
	}
	code, reply, _ := askStep(t, s, "lan", asker, kongproto.DevicesAskRequest{Step: kongproto.AskStepWait, ID: id})
	if code != http.StatusOK || reply.State != kongproto.AskAdded || len(reply.List.Devices) == 0 {
		t.Fatalf("wait after Add: %d %+v", code, reply)
	}
	if asks := s.asksSnapshot(); len(asks.Questions) != 0 {
		t.Fatalf("the question stays after Add: %+v", asks)
	}
	// Now one of the user's devices: asking again answers at once.
	nonce, _ := kongproto.NewAskNonce()
	_, again, _ := askStep(t, s, "lan", asker, kongproto.DevicesAskRequest{Step: kongproto.AskStepAsk, Commit: kongproto.AskCommit(nonce)})
	if again.State != kongproto.AskAdded {
		t.Fatalf("a device already added asked again: %+v", again)
	}
}

// A reveal that does not match the commitment closes the question; nobody
// sees it.
func TestAskWithAWrongRevealIsDropped(t *testing.T) {
	s := managementServer(t)
	asker := testDeviceKey(0x42)
	nonce, _ := kongproto.NewAskNonce()
	_, first, _ := askStep(t, s, "lan", asker, kongproto.DevicesAskRequest{Step: kongproto.AskStepAsk, Commit: kongproto.AskCommit(nonce)})
	other, _ := kongproto.NewAskNonce()
	code, _, _ := askStep(t, s, "lan", asker, kongproto.DevicesAskRequest{Step: kongproto.AskStepReveal, ID: first.ID, Nonce: other})
	if code != http.StatusForbidden {
		t.Fatalf("wrong reveal: %d", code)
	}
	if asks := s.asksSnapshot(); len(asks.Questions) != 0 {
		t.Fatalf("a wrong reveal showed a question: %+v", asks)
	}
	if code, _, _ := askStep(t, s, "lan", asker, kongproto.DevicesAskRequest{Step: kongproto.AskStepReveal, ID: first.ID, Nonce: nonce}); code == http.StatusOK {
		t.Fatal("the right nonce worked after a wrong one")
	}
}

// Not Now and running out keep the same device from asking for 30 s; one
// question is open at a time; a device answers at most 6 asks a minute.
func TestAskLimits(t *testing.T) {
	s := managementServer(t)
	clock := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	s.devicesList().now = func() time.Time { return clock }
	a, b := testDeviceKey(0x51), testDeviceKey(0x52)

	_, _ = askAndReveal(t, s, a, "A")
	nonce, _ := kongproto.NewAskNonce()
	code, _, apiErr := askStep(t, s, "lan", b, kongproto.DevicesAskRequest{Step: kongproto.AskStepAsk, Commit: kongproto.AskCommit(nonce)})
	if code != http.StatusConflict || apiErr.Code != kongproto.ErrCodeAskBusy {
		t.Fatalf("a second device asked while a question was open: %d %+v", code, apiErr)
	}
	if _, apiErr := s.answerAsk(kongproto.DevicesAskAnswerInput{Accept: false}); apiErr != nil {
		t.Fatalf("Not Now: %+v", apiErr)
	}
	if _, member := s.devicesList().member(a); member {
		t.Fatal("Not Now added the device")
	}
	code, _, apiErr = askStep(t, s, "lan", a, kongproto.DevicesAskRequest{Step: kongproto.AskStepAsk, Commit: kongproto.AskCommit(nonce)})
	if code != http.StatusTooManyRequests || apiErr.Code != kongproto.ErrCodeAskBusy {
		t.Fatalf("asked again right after Not Now: %d %+v", code, apiErr)
	}
	clock = clock.Add(askCooldown + time.Second)

	// B's question runs out unanswered: B waits 30 s too.
	_, _ = askAndReveal(t, s, b, "B")
	clock = clock.Add(kongproto.AskTTL + time.Second)
	if asks := s.asksSnapshot(); len(asks.Questions) != 0 {
		t.Fatalf("a question outlived its 2 minutes: %+v", asks)
	}
	code, _, _ = askStep(t, s, "lan", b, kongproto.DevicesAskRequest{Step: kongproto.AskStepAsk, Commit: kongproto.AskCommit(nonce)})
	if code != http.StatusTooManyRequests {
		t.Fatalf("asked again right after running out: %d", code)
	}

	// Six asks a minute, from any devices.
	clock = clock.Add(2 * time.Minute)
	for i := 0; i < askRateMax; i++ {
		key := testDeviceKey(byte(0x60 + i))
		code, first, _ := askStep(t, s, "lan", key, kongproto.DevicesAskRequest{Step: kongproto.AskStepAsk, Commit: kongproto.AskCommit(nonce)})
		if code != http.StatusOK {
			t.Fatalf("ask %d: %d", i+1, code)
		}
		askStep(t, s, "lan", key, kongproto.DevicesAskRequest{Step: kongproto.AskStepCancel, ID: first.ID})
	}
	code, _, _ = askStep(t, s, "lan", testDeviceKey(0x70), kongproto.DevicesAskRequest{Step: kongproto.AskStepAsk, Commit: kongproto.AskCommit(nonce)})
	if code != http.StatusTooManyRequests {
		t.Fatalf("a seventh ask within a minute: %d", code)
	}
	clock = clock.Add(askRateWindow)
	if code, _, _ := askStep(t, s, "lan", testDeviceKey(0x70), kongproto.DevicesAskRequest{Step: kongproto.AskStepAsk, Commit: kongproto.AskCommit(nonce)}); code != http.StatusOK {
		t.Fatalf("ask a minute later: %d", code)
	}
}

// Two computers: B asks A, both show the same number, the person at A
// clicks Add, and each is in the other's list; a third device A already had
// becomes reachable from B through the cards the answer brought.
func TestAskBetweenTwoComputers(t *testing.T) {
	srvA, dirA, cardA := startLinkedTestServer(t, daemonctl.Config{})
	srvB, dirB, cardB := startLinkedTestServer(t, daemonctl.Config{})
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cliA, _ := waitConnectLocal(t, ctx, dirA, srvA.cfg.Endpoint)
	defer cliA.Close(ctx)
	cliB, _ := waitConnectLocal(t, ctx, dirB, srvB.cfg.Endpoint)
	defer cliB.Close(ctx)

	ask, err := cliB.DevicesAskStart(ctx, cardA)
	if err != nil || ask.Number == "" || ask.State != kongproto.AskWaiting {
		t.Fatalf("B asks A: %+v, %v", ask, err)
	}
	var q kongproto.DevicesAskQuestion
	waitFor(t, 10*time.Second, "A shows the question", func() bool {
		asks, err := cliA.DevicesAsks(ctx)
		if err != nil || len(asks.Questions) != 1 {
			return false
		}
		q = asks.Questions[0]
		return true
	})
	if q.Number != ask.Number {
		t.Fatalf("A shows %s, B shows %s", q.Number, ask.Number)
	}
	if q.Device != cardB.DeviceKey() || !q.Joining {
		t.Fatalf("question = %+v", q)
	}
	if _, err := cliA.DevicesAskAnswer(ctx, kongproto.DevicesAskAnswerInput{ID: q.ID, Number: q.Number, Accept: true}); err != nil {
		t.Fatalf("A clicks Add: %v", err)
	}
	for !ask.Done() {
		if ask, err = cliB.DevicesAskWait(ctx, ask.ID); err != nil {
			t.Fatal(err)
		}
	}
	if ask.State != kongproto.AskAdded {
		t.Fatalf("B's ask ended %+v", ask)
	}
	if e, member := srvB.devicesList().member(cardA.DeviceKey()); !member || e.AddedVia != kongproto.DeviceAddedNearby {
		t.Fatalf("B's entry for A: %+v %v", e, member)
	}
	if e, member := srvA.devicesList().member(cardB.DeviceKey()); !member || e.AddedVia != kongproto.DeviceAddedNearby {
		t.Fatalf("A's entry for B: %+v %v", e, member)
	}
	recA := hostRecordFor(srvB, cardA.HostID)
	waitFor(t, 15*time.Second, "B reaches A", func() bool {
		_, ok := srvB.transports.peerHub.PeerClient(recA)
		return ok
	})
	recB := hostRecordFor(srvA, cardB.HostID)
	if recB == "" {
		t.Fatal("A kept no record of B's card")
	}
}

// Not Now on one device tells the asking device, which adds nothing.
func TestAskNotNowBetweenTwoComputers(t *testing.T) {
	srvA, dirA, cardA := startLinkedTestServer(t, daemonctl.Config{})
	srvB, dirB, _ := startLinkedTestServer(t, daemonctl.Config{})
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cliA, _ := waitConnectLocal(t, ctx, dirA, srvA.cfg.Endpoint)
	defer cliA.Close(ctx)
	cliB, _ := waitConnectLocal(t, ctx, dirB, srvB.cfg.Endpoint)
	defer cliB.Close(ctx)

	ask, err := cliB.DevicesAskStart(ctx, cardA)
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, 10*time.Second, "A shows the question", func() bool {
		asks, err := cliA.DevicesAsks(ctx)
		return err == nil && len(asks.Questions) == 1
	})
	if _, err := cliA.DevicesAskAnswer(ctx, kongproto.DevicesAskAnswerInput{Accept: false}); err != nil {
		t.Fatal(err)
	}
	for !ask.Done() {
		if ask, err = cliB.DevicesAskWait(ctx, ask.ID); err != nil {
			t.Fatal(err)
		}
	}
	if ask.State != kongproto.AskDeclined {
		t.Fatalf("B's ask ended %+v", ask)
	}
	if _, member := srvB.devicesList().member(cardA.DeviceKey()); member {
		t.Fatal("B holds A after Not Now")
	}
	// Asking again at once is turned away without a question.
	again, err := cliB.DevicesAskStart(ctx, cardA)
	if err != nil || again.State != kongproto.AskFailed || again.Reason != kongproto.AskReasonBusy {
		t.Fatalf("asked again at once: %+v, %v", again, err)
	}

	// Cancelling on the asking device closes the question on the other.
	srvA.devicesList().asks.mu.Lock()
	srvA.devicesList().asks.cooldown = nil
	srvA.devicesList().asks.mu.Unlock()
	third, err := cliB.DevicesAskStart(ctx, cardA)
	if err != nil || third.Number == "" {
		t.Fatalf("third ask: %+v, %v", third, err)
	}
	if err := cliB.DevicesAskCancel(ctx, third.ID); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 10*time.Second, "A's question closes", func() bool {
		asks, err := cliA.DevicesAsks(ctx)
		return err == nil && len(asks.Questions) == 0
	})
}
