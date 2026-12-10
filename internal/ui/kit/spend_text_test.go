package kit

import (
	"testing"

	"kong/internal/kongproto"
	"kong/locales"
)

func TestSpendSummaryTextNamesUnitOnce(t *testing.T) {
	en, zh := locales.In("en"), locales.In("zh-Hans")
	reached := true
	for _, tc := range []struct {
		name   string
		spend  kongproto.SpendCap
		en, zh string
	}{
		{
			name:  "dollars against a cap",
			spend: kongproto.SpendCap{Unit: kongproto.SpendUnitUsd, Limit: "20.00", Used: "12.00"},
			en:    "$12.00 of $20.00", zh: "$12.00 / 上限 $20.00",
		},
		{
			name:  "dollars without a cap",
			spend: kongproto.SpendCap{Unit: kongproto.SpendUnitUsd, Limit: "unlimited", Used: "12.3456789", Unlimited: true},
			en:    "$12.34 spent", zh: "已用 $12.34",
		},
		{
			name:  "credits against a cap",
			spend: kongproto.SpendCap{Limit: "25000", Used: "8000", Reached: &reached},
			en:    "8,000 credits of 25,000", zh: "8,000 积分 / 上限 25,000",
		},
		{
			name:  "an unknown unit is written after its amount",
			spend: kongproto.SpendCap{Unit: "token", Limit: "5", Used: "1.5"},
			en:    "1.5 token of 5 token", zh: "1.5 token / 上限 5 token",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spend := tc.spend
			if got := SpendSummaryText(en, &spend); got != tc.en {
				t.Fatalf("en = %q, want %q", got, tc.en)
			}
			if got := SpendSummaryText(zh, &spend); got != tc.zh {
				t.Fatalf("zh-Hans = %q, want %q", got, tc.zh)
			}
		})
	}
	if got := SpendSummaryText(en, nil); got != "" {
		t.Fatalf("nil cap = %q, want empty", got)
	}
}
