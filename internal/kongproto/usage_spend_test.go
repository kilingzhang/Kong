package kongproto

import (
	"encoding/json"
	"reflect"
	"testing"
	"time"
)

func TestParseSpendAmount(t *testing.T) {
	cases := []struct {
		raw    string
		wantOK bool
	}{
		{raw: "12.3456789", wantOK: true},
		{raw: " 20.00 ", wantOK: true},
		{raw: "0", wantOK: true},
		{raw: ".5", wantOK: true},
		{raw: "25000", wantOK: true},
		{raw: "unlimited"},
		{raw: ""},
		{raw: "-1"},
		{raw: "1e3"},
		{raw: "1/2"},
		{raw: "0x10"},
		{raw: "$12.34"},
		{raw: "12,34"},
		{raw: "1.12345678901234567890123456789012345678901234567890123456789012345"},
	}
	for _, tc := range cases {
		amount, ok := ParseSpendAmount(tc.raw)
		if ok != tc.wantOK {
			t.Fatalf("ParseSpendAmount(%q) ok = %v, want %v", tc.raw, ok, tc.wantOK)
		}
		if ok && amount.Sign() < 0 {
			t.Fatalf("ParseSpendAmount(%q) = %s, want a non-negative amount", tc.raw, amount.RatString())
		}
	}
}

// Amounts are exact decimals from the server, so a sum must not inherit
// binary floating-point error such as 0.1 + 0.2.
func TestSumSpendAmountsIsExact(t *testing.T) {
	cases := []struct {
		amounts []string
		want    string
	}{
		{amounts: []string{"0.1", "0.2"}, want: "0.3"},
		{amounts: []string{"12.3456789", "0.1"}, want: "12.4456789"},
		{amounts: []string{"20.00", "30"}, want: "50"},
		{amounts: []string{"unlimited", "12.50"}, want: "12.50"},
		{amounts: []string{" 12.50 "}, want: "12.50"},
		{amounts: []string{"unlimited"}, want: ""},
		{amounts: nil, want: ""},
	}
	for _, tc := range cases {
		if got := SumSpendAmounts(tc.amounts); got != tc.want {
			t.Fatalf("SumSpendAmounts(%q) = %q, want %q", tc.amounts, got, tc.want)
		}
	}
}

// The upstream fixtures are a $20 cap with $12 used, an uncapped account with
// $12.3456789 used, a $12.35 cap that rounds to 0% left but is not reached,
// and a $0 cap that is reached.
func TestFormatSpendAmount(t *testing.T) {
	cases := []struct {
		unit SpendUnit
		raw  string
		want string
	}{
		{unit: SpendUnitUsd, raw: "12.00", want: "$12.00"},
		{unit: SpendUnitUsd, raw: "20.00", want: "$20.00"},
		{unit: SpendUnitUsd, raw: "20", want: "$20.00"},
		{unit: SpendUnitUsd, raw: "12.3456789", want: "$12.34"},
		{unit: SpendUnitUsd, raw: "12.35", want: "$12.35"},
		{unit: SpendUnitUsd, raw: "0.00", want: "$0.00"},
		{unit: SpendUnitUsd, raw: "1234567.891", want: "$1,234,567.89"},
		{unit: SpendUnitUsd, raw: "not a number", want: "not a number"},
		{unit: SpendUnitCredit, raw: "8000", want: "8,000"},
		{unit: SpendUnitCredit, raw: "1234.5", want: "1,234.50"},
		{unit: "", raw: "8000", want: "8,000"},
		{unit: SpendUnit("eur"), raw: "12.34", want: "12.34 eur"},
	}
	for _, tc := range cases {
		if got := FormatSpendAmount(tc.unit, tc.raw); got != tc.want {
			t.Fatalf("FormatSpendAmount(%q, %q) = %q, want %q", tc.unit, tc.raw, got, tc.want)
		}
	}
}

func spendAccount(key string, cap *SpendCap, usedPercent float64) HostLimitAccount {
	return HostLimitAccount{
		ServerID: "host-" + key,
		Account: ProviderAccountLimits{
			Driver:     ProviderCodex,
			AccountKey: key,
			CheckedAt:  time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC).Format(time.RFC3339),
			Windows: []LimitWindow{{
				ID: "individual", Kind: LimitWindowMonthly, Label: "Monthly spend limit",
				UsedPercent: usedPercent, ResetsAt: "2027-01-01T00:00:00Z", Spend: cap,
			}},
		},
	}
}

func spendBool(value bool) *bool { return &value }

func monthlyPool(t *testing.T, accounts ...HostLimitAccount) *PoolWindow {
	t.Helper()
	pools := CollectLimitPools(accounts, time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC))
	if len(pools) != 1 || len(pools[0].Windows) != 1 {
		t.Fatalf("pools = %+v, want one Codex pool with one window", pools)
	}
	return &pools[0].Windows[0]
}

func TestCollectLimitPoolsSumsSpendCaps(t *testing.T) {
	capped := func(used, limit string, reached *bool) *SpendCap {
		return &SpendCap{Unit: SpendUnitUsd, Used: used, Limit: limit, Reached: reached}
	}
	t.Run("capped usd account", func(t *testing.T) {
		win := monthlyPool(t, spendAccount("a", capped("12.00", "20.00", spendBool(false)), 60))
		want := &SpendCap{Unit: SpendUnitUsd, Used: "12.00", Limit: "20.00", Reached: spendBool(false)}
		if win.Spend == nil || !reflect.DeepEqual(win.Spend, want) {
			t.Fatalf("window spend = %+v, want %+v", win.Spend, want)
		}
		if len(win.Segments) != 1 || win.Segments[0].Spend == nil {
			t.Fatalf("segment spend = %+v, want the account cap", win.Segments)
		}
	})
	t.Run("uncapped account", func(t *testing.T) {
		win := monthlyPool(t, spendAccount("a", &SpendCap{Unit: SpendUnitUsd, Used: "12.3456789", Limit: "unlimited", Unlimited: true, Reached: spendBool(false)}, 0))
		want := &SpendCap{Unit: SpendUnitUsd, Used: "12.3456789", Unlimited: true, Reached: spendBool(false)}
		if win.Spend == nil || !reflect.DeepEqual(win.Spend, want) {
			t.Fatalf("window spend = %+v, want %+v", win.Spend, want)
		}
	})
	t.Run("two capped accounts are added", func(t *testing.T) {
		win := monthlyPool(t,
			spendAccount("a", capped("12.00", "20.00", spendBool(false)), 60),
			spendAccount("b", capped("0.10", "5.00", spendBool(true)), 98))
		want := &SpendCap{Unit: SpendUnitUsd, Used: "12.1", Limit: "25", Reached: spendBool(true)}
		if win.Spend == nil || !reflect.DeepEqual(win.Spend, want) {
			t.Fatalf("window spend = %+v, want %+v", win.Spend, want)
		}
	})
	t.Run("capped next to uncapped has no total cap", func(t *testing.T) {
		win := monthlyPool(t,
			spendAccount("a", capped("12.00", "20.00", spendBool(false)), 60),
			spendAccount("b", &SpendCap{Unit: SpendUnitUsd, Used: "1.00", Unlimited: true, Limit: "unlimited", Reached: spendBool(false)}, 0))
		want := &SpendCap{Unit: SpendUnitUsd, Used: "13", Reached: spendBool(false)}
		if win.Spend == nil || !reflect.DeepEqual(win.Spend, want) {
			t.Fatalf("window spend = %+v, want %+v", win.Spend, want)
		}
	})
	t.Run("different units cannot be added", func(t *testing.T) {
		win := monthlyPool(t,
			spendAccount("a", capped("12.00", "20.00", spendBool(false)), 60),
			spendAccount("b", &SpendCap{Unit: SpendUnitCredit, Used: "8000", Limit: "25000"}, 32))
		if win.Spend != nil {
			t.Fatalf("window spend = %+v, want nil for mixed units", win.Spend)
		}
	})
	t.Run("cap verdict stays unknown when an account did not report one", func(t *testing.T) {
		win := monthlyPool(t,
			spendAccount("a", capped("12.00", "20.00", spendBool(false)), 60),
			spendAccount("b", &SpendCap{Unit: SpendUnitUsd, Used: "1.00", Limit: "5.00"}, 80))
		if win.Spend == nil || win.Spend.Reached != nil {
			t.Fatalf("window spend = %+v, want an unknown cap verdict", win.Spend)
		}
	})
}

// A host that predates spend amounts sends windows without the field, and a
// newer host's extra field must not break an older reader's other fields.
func TestLimitWindowSpendJSON(t *testing.T) {
	var older LimitWindow
	if err := json.Unmarshal([]byte(`{"id":"individual","kind":"monthly","label":"Monthly credit limit","usedPercent":32}`), &older); err != nil {
		t.Fatalf("decode older window: %v", err)
	}
	if older.Spend != nil {
		t.Fatalf("older window spend = %+v, want nil", older.Spend)
	}

	raw, err := json.Marshal(LimitWindow{ID: "individual", Kind: LimitWindowMonthly, UsedPercent: 100, Spend: &SpendCap{
		Unit: SpendUnitUsd, Used: "12.3456789", Limit: "unlimited", Unlimited: true, Reached: spendBool(false),
	}})
	if err != nil {
		t.Fatalf("encode window: %v", err)
	}
	var decoded LimitWindow
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("decode window: %v", err)
	}
	want := &SpendCap{Unit: SpendUnitUsd, Used: "12.3456789", Limit: "unlimited", Unlimited: true, Reached: spendBool(false)}
	if decoded.Spend == nil || !reflect.DeepEqual(decoded.Spend, want) {
		t.Fatalf("decoded spend = %+v, want %+v", decoded.Spend, want)
	}

	var unknownVerdict LimitWindow
	if err := json.Unmarshal([]byte(`{"id":"individual","kind":"monthly","usedPercent":0,"spend":{"unit":"usd","used":"12.34"}}`), &unknownVerdict); err != nil {
		t.Fatalf("decode window without a verdict: %v", err)
	}
	if unknownVerdict.Spend == nil || unknownVerdict.Spend.Reached != nil {
		t.Fatalf("decoded spend = %+v, want an unknown cap verdict", unknownVerdict.Spend)
	}
}
