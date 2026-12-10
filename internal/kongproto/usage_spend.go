package kongproto

import (
	"math/big"
	"regexp"
	"strings"
)

// SpendUnit names the unit of a spend-cap amount.
type SpendUnit string

const (
	SpendUnitCredit SpendUnit = "credit"
	SpendUnitUsd    SpendUnit = "usd"
)

// SpendCap reports a monthly spend cap with the exact decimal strings the
// server sent. Used and Limit are empty when the server sent no readable
// amount. Reached is the server's own verdict on whether the cap is hit: the
// rounded percentage can read zero before that, so it must not be inferred.
// It is nil when the server did not report one.
//
// On a pooled window the amounts are sums over its accounts: Unlimited is set
// only when every account is unlimited, and Limit stays empty when at least
// one account is.
type SpendCap struct {
	Unit      SpendUnit `json:"unit"`
	Used      string    `json:"used,omitempty"`
	Limit     string    `json:"limit,omitempty"`
	Unlimited bool      `json:"unlimited,omitempty"`
	Reached   *bool     `json:"reached,omitempty"`
}

// SpendCapReached reports whether the server says the cap is hit. The second
// result is false when the server did not report it.
func (s *SpendCap) SpendCapReached() (bool, bool) {
	if s == nil || s.Reached == nil {
		return false, false
	}
	return *s.Reached, true
}

// HasCap reports whether the account has a limit to measure the spend
// against. An uncapped account still carries "unlimited" as its limit.
func (s *SpendCap) HasCap() bool {
	return s != nil && s.Limit != "" && !s.Unlimited && !IsUnlimitedSpendLimit(s.Limit)
}

const maxSpendAmountLength = 64

var spendAmountPattern = regexp.MustCompile(`^(?:\d+(?:\.\d*)?|\.\d+)$`)

// IsUnlimitedSpendLimit reports whether a server limit names an uncapped account.
func IsUnlimitedSpendLimit(limit string) bool {
	return strings.EqualFold(strings.TrimSpace(limit), "unlimited")
}

// ParseSpendAmount parses a non-negative plain decimal such as "12.3456789".
// It rejects anything longer than maxSpendAmountLength so a hostile amount
// cannot make a sum expensive to write.
func ParseSpendAmount(raw string) (*big.Rat, bool) {
	trimmed := strings.TrimSpace(raw)
	if len(trimmed) > maxSpendAmountLength || !spendAmountPattern.MatchString(trimmed) {
		return nil, false
	}
	amount, ok := new(big.Rat).SetString(trimmed)
	if !ok || amount.Sign() < 0 {
		return nil, false
	}
	return amount, true
}

// spendDecimalPlaces returns the fewest decimal places that write an exact
// decimal amount, and whether the amount is a decimal at all.
func spendDecimalPlaces(amount *big.Rat) (int, bool) {
	denominator := new(big.Int).Set(amount.Denom())
	twos, fives := 0, 0
	for new(big.Int).Mod(denominator, big.NewInt(2)).Sign() == 0 {
		denominator.Div(denominator, big.NewInt(2))
		twos++
	}
	for new(big.Int).Mod(denominator, big.NewInt(5)).Sign() == 0 {
		denominator.Div(denominator, big.NewInt(5))
		fives++
	}
	if denominator.Cmp(big.NewInt(1)) != 0 {
		return 0, false
	}
	return max(twos, fives), true
}

// SumSpendAmounts adds exact decimal amounts and writes the sum exactly.
// Amounts that are not readable decimals are skipped; the result is empty when
// none is readable.
func SumSpendAmounts(amounts []string) string {
	total := new(big.Rat)
	readable := 0
	var exact string
	for _, raw := range amounts {
		amount, ok := ParseSpendAmount(raw)
		if !ok {
			continue
		}
		total.Add(total, amount)
		readable++
		exact = strings.TrimSpace(raw)
	}
	if readable == 0 {
		return ""
	}
	if readable == 1 {
		// A single amount is already the exact string the server sent.
		return exact
	}
	scale, ok := spendDecimalPlaces(total)
	if !ok {
		return ""
	}
	return total.FloatString(scale)
}

// FormatSpendAmount formats an amount for display in its unit. Dollars are cut
// to cents rather than rounded, so the shown spend never reaches the cap
// before the server reports it. An unreadable amount is shown as sent.
func FormatSpendAmount(unit SpendUnit, raw string) string {
	trimmed := strings.TrimSpace(raw)
	if unit == "" || unit == SpendUnitCredit {
		return FormatCreditsBalance(trimmed)
	}
	amount, ok := ParseSpendAmount(trimmed)
	if !ok {
		return trimmed
	}
	if unit != SpendUnitUsd {
		return trimmed + " " + string(unit)
	}
	cents := new(big.Int).Mul(amount.Num(), big.NewInt(100))
	cents.Quo(cents, amount.Denom())
	dollars, remainder := cents.QuoRem(cents, big.NewInt(100), new(big.Int))
	return "$" + addThousandsCommas(dollars.String()) + "." + twoDigits(remainder.Int64())
}

func twoDigits(value int64) string {
	return string([]byte{byte('0' + value/10), byte('0' + value%10)})
}

// poolSpendCap sums the spend caps of the accounts pooled into one window.
// It returns nil when no account reports a readable amount or when the
// accounts use different units, because those amounts cannot be added.
func poolSpendCap(segments []PoolSegment) *SpendCap {
	var caps []*SpendCap
	for i := range segments {
		if segments[i].Spend != nil {
			caps = append(caps, segments[i].Spend)
		}
	}
	if len(caps) == 0 {
		return nil
	}
	pool := &SpendCap{Unit: caps[0].Unit, Unlimited: true}
	var used, limits []string
	var anyUnlimited, anyReached, everyReachedKnown bool
	everyReachedKnown = true
	for _, cap := range caps {
		if cap.Unit != pool.Unit {
			return nil
		}
		anyUnlimited = anyUnlimited || cap.Unlimited
		pool.Unlimited = pool.Unlimited && cap.Unlimited
		if reached, known := cap.SpendCapReached(); known {
			anyReached = anyReached || reached
		} else {
			everyReachedKnown = false
		}
		used = append(used, cap.Used)
		limits = append(limits, cap.Limit)
	}
	pool.Used = SumSpendAmounts(used)
	if pool.Used == "" {
		return nil
	}
	if !anyUnlimited {
		pool.Limit = SumSpendAmounts(limits)
	}
	if anyReached || everyReachedKnown {
		reached := anyReached
		pool.Reached = &reached
	}
	return pool
}
