package replay

import (
	"context"
	"strings"
	"testing"
	"time"
)

const deliveryHandshake = `{"type":"transcript_start","provider":"codex","protocol":"codex.app-server","version":"0.174.0","scenario":"delivery_check"}
{"type":"expect_outbound","label":"initialize","frame":{"id":1,"method":"initialize","params":{"capabilities":{"experimentalApi":true},"clientInfo":{"name":"kong","title":"Kong","version":"test"}}}}
{"type":"emit_inbound","label":"initialize","frame":{"id":1,"result":{"userAgent":"replay","codexHome":"/tmp/codex-replay","platformFamily":"unix","platformOs":"linux"}}}
{"type":"expect_outbound","label":"initialized","frame":{"method":"initialized"}}
`

// replayNotifications replays the handshake followed by notifications.
func replayNotifications(t *testing.T, notifications string) error {
	t.Helper()
	tr, err := ParseTranscript(strings.NewReader(deliveryHandshake + notifications))
	if err != nil {
		t.Fatalf("ParseTranscript: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, err = ReplayTranscript(ctx, tr)
	return err
}

func TestReplayTranscriptChecksThatRecordedNotificationsReachTheClient(t *testing.T) {
	const delivered = `{"type":"emit_inbound","label":"account/updated","frame":{"method":"account/updated","params":{"reason":null,"authMode":"chatgpt","planType":"plus"}}}` + "\n"
	if err := replayNotifications(t, delivered); err != nil {
		t.Fatalf("a delivered notification should replay, got %v", err)
	}

	// The server omits jsonrpc. A frame that carries any version but "2.0" has
	// no id to answer, so the transport drops it without an error of its own.
	const dropped = `{"type":"emit_inbound","label":"model/rerouted","frame":{"jsonrpc":"","method":"model/rerouted","params":{"threadId":"thr","turnId":"turn","fromModel":"a","toModel":"b","reason":"highRiskCyberActivity"}}}` + "\n"
	err := replayNotifications(t, delivered+dropped)
	if err == nil || !strings.Contains(err.Error(), "never reached the client") {
		t.Fatalf("expected the dropped notification to fail the replay, got %v", err)
	}
	if !strings.Contains(err.Error(), "model/rerouted (0 of 1)") || strings.Contains(err.Error(), "account/updated") {
		t.Fatalf("expected the error to name only the dropped notification, got %v", err)
	}
}
