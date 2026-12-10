package protocol

import (
	"encoding/json"
	"testing"
)

// Monthly spend carries a unit next to its exact amounts. A missing unit means
// credits, as it does on the server. A unit this client does not know yet is
// kept as sent, so a newer server never makes the usage read fail. A unit of
// the wrong type stays a decode error like every other mistyped field.
func TestSpendControlLimitSnapshotDecodesUnit(t *testing.T) {
	cases := []struct {
		name    string
		limit   string
		want    *SpendControlLimitSnapshot
		wantErr bool
	}{
		{
			name:  "unit omitted means credits",
			limit: `{"limit":"25000","used":"8000","remainingPercent":68,"resetsAt":1800000000}`,
			want:  &SpendControlLimitSnapshot{Unit: SpendControlUnitCredit, Limit: "25000", Used: "8000", RemainingPercent: 68, ResetsAt: 1800000000},
		},
		{
			name:  "null unit means credits",
			limit: `{"unit":null,"limit":"25000","used":"8000","remainingPercent":68,"resetsAt":1800000000}`,
			want:  &SpendControlLimitSnapshot{Unit: SpendControlUnitCredit, Limit: "25000", Used: "8000", RemainingPercent: 68, ResetsAt: 1800000000},
		},
		{
			name:  "usd cap",
			limit: `{"unit":"usd","limit":"20.00","used":"12.00","remainingPercent":40,"resetsAt":1796083200}`,
			want:  &SpendControlLimitSnapshot{Unit: SpendControlUnitUsd, Limit: "20.00", Used: "12.00", RemainingPercent: 40, ResetsAt: 1796083200},
		},
		{
			name:  "uncapped usd keeps the sentinel and the compatibility percentage",
			limit: `{"unit":"usd","limit":"unlimited","used":"12.3456789","remainingPercent":100,"resetsAt":1796083200}`,
			want:  &SpendControlLimitSnapshot{Unit: SpendControlUnitUsd, Limit: "unlimited", Used: "12.3456789", RemainingPercent: 100, ResetsAt: 1796083200},
		},
		{
			name:  "unknown unit is kept as sent",
			limit: `{"unit":"eur","limit":"20.00","used":"12.00","remainingPercent":40,"resetsAt":1796083200}`,
			want:  &SpendControlLimitSnapshot{Unit: SpendControlUnit("eur"), Limit: "20.00", Used: "12.00", RemainingPercent: 40, ResetsAt: 1796083200},
		},
		{name: "without a monthly limit", limit: `null`},
		{name: "unit of the wrong type", limit: `{"unit":1,"limit":"20.00","used":"12.00","remainingPercent":40,"resetsAt":1796083200}`, wantErr: true},
	}

	decode := func(t *testing.T, snapshot string) (*SpendControlLimitSnapshot, error) {
		t.Helper()
		var resp GetAccountRateLimitsResponse
		if err := json.Unmarshal([]byte(`{"rateLimits":{"limitId":"codex","individualLimit":`+snapshot+`}}`), &resp); err != nil {
			return nil, err
		}
		return resp.RateLimits.IndividualLimit, nil
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := decode(t, tc.limit)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("decode succeeded with %#v, want an error", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("decode failed: %v", err)
			}
			if tc.want == nil {
				if got != nil {
					t.Fatalf("individualLimit = %#v, want nil", got)
				}
				return
			}
			if got == nil || *got != *tc.want {
				t.Fatalf("individualLimit = %#v, want %#v", got, tc.want)
			}
		})
	}
}

// The account/rateLimits/updated notification carries the same snapshot shape
// as the read response, so the unit must survive both paths.
func TestAccountRateLimitsUpdatedNotificationKeepsSpendUnit(t *testing.T) {
	var notif AccountRateLimitsUpdatedNotification
	payload := `{"rateLimits":{"limitId":"codex","spendControlReached":true,"individualLimit":{"unit":"usd","limit":"0.00","used":"12.3456789","remainingPercent":0,"resetsAt":1796083200}}}`
	if err := json.Unmarshal([]byte(payload), &notif); err != nil {
		t.Fatalf("decode failed: %v", err)
	}
	limit := notif.RateLimits.IndividualLimit
	if limit == nil {
		t.Fatal("individualLimit is missing")
	}
	if limit.Unit != SpendControlUnitUsd || limit.Limit != "0.00" || limit.Used != "12.3456789" || limit.RemainingPercent != 0 {
		t.Fatalf("individualLimit = %#v, want the usd cap as sent", limit)
	}
	if notif.RateLimits.SpendControlReached == nil || !*notif.RateLimits.SpendControlReached {
		t.Fatalf("spendControlReached = %v, want true", notif.RateLimits.SpendControlReached)
	}
}
