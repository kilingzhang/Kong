package limits

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"pgregory.net/rapid"

	"kong/internal/kongproto"
)

var rolloutPropNow = time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)

func rolloutTime(rt *rapid.T, label string) string {
	if rapid.Bool().Draw(rt, label+"Empty") {
		return ""
	}
	offsetHours := rapid.IntRange(-72, 72).Draw(rt, label+"Hours")
	return rolloutPropNow.Add(time.Duration(offsetHours) * time.Hour).Format(time.RFC3339)
}

func drawCodexAccount(rt *rapid.T, label string) kongproto.ProviderAccountLimits {
	acc := kongproto.ProviderAccountLimits{
		Driver:            rapid.SampledFrom([]kongproto.ProviderKind{kongproto.ProviderCodex, kongproto.ProviderCodex, kongproto.ProviderClaude}).Draw(rt, label+"Driver"),
		Email:             rapid.SampledFrom([]string{"", "a@x.dev", "A@X.dev ", "b@x.dev"}).Draw(rt, label+"Email"),
		WorkspaceID:       rapid.SampledFrom([]string{"", "ws-1", "WS-1", "ws-2"}).Draw(rt, label+"Workspace"),
		UnavailableReason: rapid.SampledFrom([]string{"", "probeFailed", "unavailable", "notSignedIn"}).Draw(rt, label+"Reason"),
		CheckedAt:         rolloutTime(rt, label+"Checked"),
	}
	for range rapid.IntRange(0, 2).Draw(rt, label+"Windows") {
		acc.Windows = append(acc.Windows, kongproto.LimitWindow{ID: "5h", UsedPercent: 40, ResetsAt: rolloutTime(rt, label+"Reset")})
	}
	if rapid.Bool().Draw(rt, label+"HasCredits") {
		acc.Credits = &kongproto.AccountCredits{HasCredits: true, Balance: "12"}
	}
	return acc
}

func sameIdentity(a, b string) bool {
	return a == "" || b == "" || strings.EqualFold(strings.TrimSpace(a), strings.TrimSpace(b))
}

// fallbackFreshness classifies a fallback without restating the code's rule:
// a window that still resets in the future makes it certainly worth showing;
// no future reset and no check within the last day makes it certainly stale.
// Anything in between may go either way.
func fallbackFreshness(fb kongproto.ProviderAccountLimits) (fresh, stale bool) {
	for _, w := range fb.Windows {
		if r, err := time.Parse(time.RFC3339, w.ResetsAt); err == nil && r.After(rolloutPropNow) {
			return true, false
		}
	}
	checked, err := time.Parse(time.RFC3339, fb.CheckedAt)
	recent := err == nil && rolloutPropNow.Sub(checked) <= 24*time.Hour
	return false, !recent
}

// TestProp_CodexRolloutFallbackOnlyFillsMatchingFailedAccounts is the rule
// behind 26a597eb. When the live Codex limits probe fails, the limits read
// from the newest rollout file may stand in, but only:
//   - for a Codex account whose probe failed and that has nothing to show;
//   - when the fallback is not stale (some reset still ahead, or checked
//     within the last day);
//   - when email and workspace do not contradict, so one person's limits are
//     never shown on another person's account.
//
// Every other account comes back exactly as it went in, and a filled account
// shows the fallback's windows and credits.
func TestProp_CodexRolloutFallbackOnlyFillsMatchingFailedAccounts(t *testing.T) {
	rapid.Check(t, func(rt *rapid.T) {
		var accounts []kongproto.ProviderAccountLimits
		for range rapid.IntRange(1, 4).Draw(rt, "accounts") {
			accounts = append(accounts, drawCodexAccount(rt, "acc"))
		}
		fb := drawCodexAccount(rt, "fallback")
		fb.Driver, fb.UnavailableReason = kongproto.ProviderCodex, ""
		before := make([]kongproto.ProviderAccountLimits, len(accounts))
		copy(before, accounts)

		out := applyCodexRolloutFallback(accounts, []kongproto.ProviderAccountLimits{fb}, rolloutPropNow)
		if len(out) != len(before) || !reflect.DeepEqual(accounts, before) {
			rt.Fatalf("fallback changed the account count or mutated its input")
		}
		fresh, stale := fallbackFreshness(fb)
		for i, acc := range before {
			mayTake := acc.Driver == kongproto.ProviderCodex &&
				(acc.UnavailableReason == "probeFailed" || acc.UnavailableReason == "unavailable") &&
				len(acc.Windows) == 0 && !kongproto.HasDisplayableCredits(acc.Credits) &&
				sameIdentity(acc.Email, fb.Email) && sameIdentity(acc.WorkspaceID, fb.WorkspaceID) &&
				(len(fb.Windows) > 0 || kongproto.HasDisplayableCredits(fb.Credits))
			unchanged := reflect.DeepEqual(out[i], acc)
			if (!mayTake || stale) && !unchanged {
				rt.Fatalf("account %d changed although it may not take this fallback (stale=%v):\n in %+v\nout %+v", i, stale, acc, out[i])
			}
			if mayTake && fresh && unchanged {
				rt.Fatalf("account %d kept showing nothing although a fresh matching fallback exists: %+v", i, fb)
			}
			if unchanged {
				continue
			}
			if !reflect.DeepEqual(out[i].Windows, fb.Windows) || !reflect.DeepEqual(out[i].Credits, fb.Credits) || out[i].CheckedAt != fb.CheckedAt {
				rt.Fatalf("account %d should show the fallback limits: got %+v", i, out[i])
			}
			if !sameIdentity(out[i].Email, acc.Email) || !sameIdentity(out[i].WorkspaceID, acc.WorkspaceID) {
				rt.Fatalf("account %d now shows another identity: %+v (was %+v)", i, out[i], acc)
			}
		}
	})
}

// TestProp_RolloutCheckedAtComesFromTheRow: the time a rollout limit was
// checked is the row's own timestamp when it parses, then the file's mtime,
// and only then the current time. Stamping old rows with "now" (the bug in
// 26a597eb) made stale limits look fresh.
func TestProp_RolloutCheckedAtComesFromTheRow(t *testing.T) {
	rapid.Check(t, func(rt *rapid.T) {
		rowTime := rolloutPropNow.Add(-time.Duration(rapid.IntRange(0, 1000).Draw(rt, "rowAgeMin")) * time.Minute)
		mtime := time.Time{}
		if rapid.Bool().Draw(rt, "hasMtime") {
			mtime = rolloutPropNow.Add(-time.Duration(rapid.IntRange(0, 1000).Draw(rt, "mtimeAgeMin")) * time.Minute)
		}
		var raw string
		switch rapid.IntRange(0, 3).Draw(rt, "rowShape") {
		case 0:
			raw = rowTime.Format(time.RFC3339)
		case 1:
			raw = " " + rowTime.Format(time.RFC3339Nano) + "\n"
		case 2:
			raw = "not a time"
		default:
			raw = ""
		}
		got := parseRolloutTimestamp(raw, mtime, rolloutPropNow)
		want := rolloutPropNow
		switch {
		case raw != "" && raw != "not a time":
			want = rowTime
		case !mtime.IsZero():
			want = mtime
		}
		if !got.Equal(want) || got.Location() != time.UTC {
			rt.Fatalf("parseRolloutTimestamp(%q, %v) = %v, want %v in UTC", raw, mtime, got, want)
		}
	})
}
