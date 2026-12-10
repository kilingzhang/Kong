package kit

import (
	"kong/internal/kongproto"
	"kong/locales"
)

// SpendFigureText is the figure of a spend-cap amount: a number with the sign
// of its currency and nothing else. SpendUnitWord names what it counts.
func SpendFigureText(unit kongproto.SpendUnit, raw string) string {
	return kongproto.FormatSpendAmount(unit, raw)
}

// SpendUnitWord names the unit that follows a spend figure. Credits are named
// in the user's language; a dollar amount carries its sign; an unknown unit is
// already written after its amount.
func SpendUnitWord(tx locales.Messages, unit kongproto.SpendUnit) string {
	if unit == "" || unit == kongproto.SpendUnitCredit {
		return tx.UsageLimitsSpendCreditUnit()
	}
	return ""
}

// SpendAmountText is a spend-cap amount with its unit, for a sentence or a row.
func SpendAmountText(tx locales.Messages, unit kongproto.SpendUnit, raw string) string {
	amount := SpendFigureText(unit, raw)
	if word := SpendUnitWord(tx, unit); word != "" {
		return amount + " " + word
	}
	return amount
}

// SpendSummaryText is a spend cap on one line: the amount spent against the
// cap, or the amount spent for an account without one. The cap is a bare
// figure, because the spent amount before it already names the unit.
func SpendSummaryText(tx locales.Messages, spend *kongproto.SpendCap) string {
	if spend == nil {
		return ""
	}
	used := SpendAmountText(tx, spend.Unit, spend.Used)
	if spend.HasCap() {
		return tx.UsageLimitsSpendOfCap(used, SpendFigureText(spend.Unit, spend.Limit))
	}
	return tx.UsageLimitsSpendSpent(used)
}
