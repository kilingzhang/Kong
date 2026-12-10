package replay

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"
)

const statusRereadHandshake = `{"type":"transcript_start","provider":"codex","protocol":"codex.app-server","version":"0.174.0","scenario":"status_rereads"}
{"type":"expect_outbound","label":"initialize","frame":{"id":1,"method":"initialize","params":{}}}
{"type":"emit_inbound","label":"initialize","frame":{"id":1,"result":{"userAgent":"replay","codexHome":"/tmp/codex-replay","platformFamily":"unix","platformOs":"linux"}}}
{"type":"expect_outbound","label":"initialized","frame":{"method":"initialized"}}
`

const recordedStatusRereads = `{"type":"emit_inbound","label":"account/updated","frame":{"method":"account/updated","params":{"reason":null,"authMode":"chatgpt","planType":"plus"}}}
{"type":"expect_outbound","label":"account/read","frame":{"id":2,"method":"account/read","params":{}}}
{"type":"emit_inbound","label":"account/read","frame":{"id":2,"result":{"account":{"type":"chatgpt","email":"recorded@example.com","planType":"plus"},"requiresOpenaiAuth":true}}}
{"type":"expect_outbound","label":"model/list","frame":{"id":3,"method":"model/list","params":{}}}
{"type":"emit_inbound","label":"model/list","frame":{"id":3,"result":{"data":[{"id":"recorded-model","model":"recorded-model","displayName":"Recorded","description":"","hidden":false,"isDefault":true,"defaultReasoningEffort":"medium","supportedReasoningEfforts":[],"inputModalities":["text","image"]}],"nextCursor":null}}}
{"type":"expect_outbound","label":"turn/start","frame":{"id":4,"method":"turn/start","params":{"threadId":"thr"}}}
{"type":"emit_inbound","label":"turn/start","frame":{"id":4,"result":{}}}
`

func newStatusRereadPeer(t *testing.T, opts PeerOptions, steps string) (*Peer, context.Context) {
	t.Helper()
	tr, err := ParseTranscript(strings.NewReader(statusRereadHandshake + steps))
	if err != nil {
		t.Fatalf("ParseTranscript: %v", err)
	}
	peer, err := NewSegmentPeer(tr.Segments()[0], opts)
	if err != nil {
		t.Fatalf("NewSegmentPeer: %v", err)
	}
	t.Cleanup(func() { _ = peer.Close() })

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	if _, err := peer.Process().Initialize(ctx); err != nil {
		t.Fatalf("Initialize: %v", err)
	}
	return peer, ctx
}

func TestSegmentPeerAnswersStatusRereadsFromAccountUpdated(t *testing.T) {
	cases := []struct {
		name        string
		params      string
		wantAccount protocol.Account
		wantOpenAI  bool
	}{
		{
			name:        "notification without params",
			wantAccount: nil,
			wantOpenAI:  true,
		},
		{
			name:        "recorded chatgpt shape",
			params:      `{"authMode":"chatgpt","planType":"unknown"}`,
			wantAccount: &protocol.ChatgptAccount{PlanType: protocol.PlanTypeUnknown},
			wantOpenAI:  true,
		},
		{
			name:        "routing ready carries a reason",
			params:      `{"reason":"workspaceRoutingReady","authMode":"chatgpt","planType":"plus"}`,
			wantAccount: &protocol.ChatgptAccount{PlanType: protocol.PlanTypePlus},
			wantOpenAI:  true,
		},
		{
			name:        "signed out",
			params:      `{"reason":null,"authMode":null,"planType":null}`,
			wantAccount: nil,
			wantOpenAI:  true,
		},
		{
			name:        "api key",
			params:      `{"reason":null,"authMode":"apikey","planType":null}`,
			wantAccount: &protocol.ApiKeyAccount{Type: "apiKey"},
			wantOpenAI:  false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			params := ""
			if tc.params != "" {
				params = `,"params":` + tc.params
			}
			steps := `{"type":"emit_inbound","label":"account/updated","frame":{"method":"account/updated"` + params + `}}` + "\n"
			peer, ctx := newStatusRereadPeer(t, PeerOptions{
				AllowSkipAuxiliaryOutbound: true,
				KeepAliveAfterSteps:        true,
			}, steps)
			if err := peer.WaitDone(ctx); err != nil {
				t.Fatalf("WaitDone: %v", err)
			}

			// The reread is sent by a driver goroutine, so it can land after the
			// recorded steps are consumed.
			account, err := peer.Client().Account.Get(ctx, protocol.GetAccountParams{})
			if err != nil {
				t.Fatalf("Account.Get: %v", err)
			}
			if account.RequiresOpenaiAuth != tc.wantOpenAI {
				t.Fatalf("requiresOpenaiAuth = %v, want %v", account.RequiresOpenaiAuth, tc.wantOpenAI)
			}
			switch want := tc.wantAccount.(type) {
			case nil:
				if account.Account != nil && account.Account.Value != nil {
					t.Fatalf("account = %#v, want signed out", account.Account.Value)
				}
			case *protocol.ChatgptAccount:
				got, ok := account.Account.Value.(*protocol.ChatgptAccount)
				if !ok {
					t.Fatalf("account = %T, want ChatgptAccount", account.Account.Value)
				}
				if got.PlanType != want.PlanType || got.Email != nil {
					t.Fatalf("account = %#v, want plan %q without email", got, want.PlanType)
				}
			case *protocol.ApiKeyAccount:
				if _, ok := account.Account.Value.(*protocol.ApiKeyAccount); !ok {
					t.Fatalf("account = %T, want ApiKeyAccount", account.Account.Value)
				}
			}

			models, err := peer.Client().Model.List(ctx, protocol.ModelListParams{})
			if err != nil {
				t.Fatalf("Model.List: %v", err)
			}
			if len(models.Data) != 0 || models.NextCursor != nil {
				t.Fatalf("models = %#v, want an empty catalog", models)
			}
			if errs := peer.ProtocolErrors(); len(errs) > 0 {
				t.Fatalf("protocol errors: %v", errs)
			}
		})
	}
}

func TestSegmentPeerKeepsStatusRereadsStrictWithoutAuxiliarySkip(t *testing.T) {
	steps := `{"type":"emit_inbound","label":"account/updated","frame":{"method":"account/updated","params":{"authMode":"chatgpt","planType":"unknown"}}}` + "\n"
	peer, _ := newStatusRereadPeer(t, PeerOptions{KeepAliveAfterSteps: true}, steps)

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if _, err := peer.Client().Account.Get(ctx, protocol.GetAccountParams{}); err == nil {
		t.Fatal("Account.Get succeeded without AllowSkipAuxiliaryOutbound")
	}
	errs := peer.ProtocolErrors()
	if len(errs) != 1 || !strings.Contains(errs[0].Error(), "account/read") {
		t.Fatalf("protocol errors = %v, want one account/read error", errs)
	}
}

func TestSegmentPeerRejectsAccountReadBeforeAccountUpdated(t *testing.T) {
	peer, _ := newStatusRereadPeer(t, PeerOptions{
		AllowSkipAuxiliaryOutbound: true,
		KeepAliveAfterSteps:        true,
	}, "")

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if _, err := peer.Client().Account.Get(ctx, protocol.GetAccountParams{}); err == nil {
		t.Fatal("Account.Get succeeded before any account/updated")
	}
	errs := peer.ProtocolErrors()
	if len(errs) != 1 || !strings.Contains(errs[0].Error(), "before account/updated") {
		t.Fatalf("protocol errors = %v, want one explicit account/updated error", errs)
	}
}

func TestSegmentPeerMatchesRecordedStatusRereadsAndSkipsOmittedOnes(t *testing.T) {
	t.Run("sent on time", func(t *testing.T) {
		peer, ctx := newStatusRereadPeer(t, PeerOptions{
			AllowSkipAuxiliaryOutbound: true,
			KeepAliveAfterSteps:        true,
		}, recordedStatusRereads)

		account, err := peer.Client().Account.Get(ctx, protocol.GetAccountParams{})
		if err != nil {
			t.Fatalf("Account.Get: %v", err)
		}
		got, ok := account.Account.Value.(*protocol.ChatgptAccount)
		if !ok || got.Email == nil || *got.Email != "recorded@example.com" {
			t.Fatalf("account = %#v, want the recorded response", account.Account.Value)
		}
		models, err := peer.Client().Model.List(ctx, protocol.ModelListParams{})
		if err != nil {
			t.Fatalf("Model.List: %v", err)
		}
		if len(models.Data) != 1 || models.Data[0].ID != "recorded-model" {
			t.Fatalf("models = %#v, want the recorded response", models)
		}
		sendStatusRereadProbeTurn(t, peer, ctx)
		if err := peer.WaitDone(ctx); err != nil {
			t.Fatalf("WaitDone: %v", err)
		}
	})

	t.Run("omitted by the driver", func(t *testing.T) {
		peer, ctx := newStatusRereadPeer(t, PeerOptions{
			AllowSkipAuxiliaryOutbound: true,
			KeepAliveAfterSteps:        true,
		}, recordedStatusRereads)

		sendStatusRereadProbeTurn(t, peer, ctx)
		if err := peer.WaitDone(ctx); err != nil {
			t.Fatalf("WaitDone: %v", err)
		}
		if errs := peer.ProtocolErrors(); len(errs) > 0 {
			t.Fatalf("protocol errors: %v", errs)
		}

		// A late reread is still answered, from the notification snapshot rather
		// than the recorded response.
		account, err := peer.Client().Account.Get(ctx, protocol.GetAccountParams{})
		if err != nil {
			t.Fatalf("late Account.Get: %v", err)
		}
		got, ok := account.Account.Value.(*protocol.ChatgptAccount)
		if !ok || got.Email != nil || got.PlanType != protocol.PlanTypePlus {
			t.Fatalf("late account = %#v, want the synthesized snapshot", account.Account.Value)
		}
		if errs := peer.ProtocolErrors(); len(errs) > 0 {
			t.Fatalf("protocol errors after late reread: %v", errs)
		}
	})
}

// sendStatusRereadProbeTurn sends the recorded request that follows the status
// rereads, so the peer can consume the rest of the transcript.
func sendStatusRereadProbeTurn(t *testing.T, peer *Peer, ctx context.Context) {
	t.Helper()
	if _, err := peer.Client().Send(ctx, protocol.Request{
		ID:     protocol.RequestID{Value: int64(4)},
		Method: "turn/start",
		Params: json.RawMessage(`{"threadId":"thr"}`),
	}); err != nil {
		t.Fatalf("turn/start: %v", err)
	}
}
