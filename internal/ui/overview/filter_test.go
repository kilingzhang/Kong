package overview

import (
	"testing"
	"time"

	"kong/locales"
)

func overviewStateKinds() []StatusKind {
	return []StatusKind{
		StatusWaiting,
		StatusStalled,
		StatusFailed,
		StatusInterrupted,
		StatusRunning,
		StatusBackground,
		StatusIdle,
	}
}

func TestStatusFilterMatchesItsOwnState(t *testing.T) {
	t.Parallel()
	cases := []struct {
		filter StatusFilter
		want   StatusKind
	}{
		{FilterNeedsYou, StatusWaiting},
		{FilterStalled, StatusStalled},
		{FilterFailed, StatusFailed},
		{FilterInterrupted, StatusInterrupted},
		{FilterWorking, StatusRunning},
		{FilterBackground, StatusBackground},
		{FilterIdle, StatusIdle},
	}
	for _, tc := range cases {
		for _, kind := range overviewStateKinds() {
			for _, unread := range []bool{false, true} {
				card := SessionCard{ID: string(kind), StatusKind: kind, HasUnread: unread}
				if got := tc.filter.Matches(card); got != (kind == tc.want) {
					t.Fatalf("%v.Matches(%q, unread=%v) = %v", tc.filter, kind, unread, got)
				}
			}
		}
	}
}

// Unread is a property of a session, not a state of its own: an unread
// session matches the Unread filter whatever state it is in.
func TestUnreadFilterMatchesEveryState(t *testing.T) {
	t.Parallel()
	for _, kind := range overviewStateKinds() {
		if !FilterUnread.Matches(SessionCard{StatusKind: kind, HasUnread: true}) {
			t.Fatalf("FilterUnread did not match an unread %q session", kind)
		}
		if FilterUnread.Matches(SessionCard{StatusKind: kind}) {
			t.Fatalf("FilterUnread matched a read %q session", kind)
		}
	}
}

func TestFilterAllMatchesEveryCard(t *testing.T) {
	t.Parallel()
	for _, kind := range overviewStateKinds() {
		card := SessionCard{StatusKind: kind, HasUnread: true}
		if !FilterAll.Matches(card) {
			t.Fatalf("FilterAll.Matches(%q) = false", kind)
		}
	}
}

func TestFilterSessionCardsKeepsOrder(t *testing.T) {
	t.Parallel()
	cards := []SessionCard{
		{ID: "first", StatusKind: StatusRunning},
		{ID: "second", StatusKind: StatusIdle, HasUnread: true},
		{ID: "third", StatusKind: StatusFailed, HasUnread: true},
		{ID: "fourth", StatusKind: StatusRunning},
	}
	shown := matching(cards, FilterWorking)
	if len(shown) != 2 || shown[0].ID != "first" || shown[1].ID != "fourth" {
		t.Fatalf("matching(FilterWorking) = %+v", shown)
	}
	shown = matching(cards, FilterUnread)
	if len(shown) != 2 || shown[0].ID != "second" || shown[1].ID != "third" {
		t.Fatalf("matching(FilterUnread) = %+v", shown)
	}
	if got := matching(cards, FilterAll); len(got) != len(cards) {
		t.Fatalf("matching(FilterAll) = %+v", got)
	}
}

// A state filter counts its own state only. Unread counts across the states,
// so its total is not a slice of the others and a session can be counted by
// both a state filter and the Unread filter.
func TestFilterCountsSpanStatesForUnread(t *testing.T) {
	t.Parallel()
	cards := []SessionCard{
		{ID: "waiting", StatusKind: StatusWaiting, HasUnread: true},
		{ID: "failed", StatusKind: StatusFailed, HasUnread: true},
		{ID: "running", StatusKind: StatusRunning},
		{ID: "idle", StatusKind: StatusIdle},
	}
	counts := filterCounts(cards)
	want := map[StatusFilter]int{
		FilterAll:         4,
		FilterNeedsYou:    1,
		FilterStalled:     0,
		FilterFailed:      1,
		FilterInterrupted: 0,
		FilterUnread:      2,
		FilterWorking:     1,
		FilterBackground:  0,
		FilterIdle:        1,
	}
	for filter, count := range want {
		if counts[filter] != count {
			t.Fatalf("filterCounts[%v] = %d, want %d", filter, counts[filter], count)
		}
	}
}

func TestSortSessionsPutsAttentionFirst(t *testing.T) {
	t.Parallel()
	cards := []SessionCard{
		{ID: "idle-b", Title: "B idle", StatusKind: StatusIdle},
		{ID: "running-b", Title: "B running", StatusKind: StatusRunning},
		{ID: "idle-a", Title: "A idle", StatusKind: StatusIdle},
		{ID: "active-idle", Title: "Z idle", StatusKind: StatusIdle, Active: true},
		{ID: "unread-idle", Title: "Y idle", StatusKind: StatusIdle, HasUnread: true},
		{ID: "background", Title: "Background", StatusKind: StatusBackground},
		{ID: "running-a", Title: "A running", StatusKind: StatusRunning},
		{ID: "interrupted", Title: "Interrupted", StatusKind: StatusInterrupted},
		{ID: "failed", Title: "Failed", StatusKind: StatusFailed},
		{ID: "stalled", Title: "Stalled", StatusKind: StatusStalled},
		{ID: "waiting", Title: "Waiting", StatusKind: StatusWaiting},
	}
	SortSessions(cards)
	want := []string{
		"waiting", "stalled", "failed", "interrupted",
		"running-a", "running-b", "background",
		"active-idle", "unread-idle", "idle-a", "idle-b",
	}
	got := make([]string, 0, len(cards))
	for _, card := range cards {
		got = append(got, card.ID)
	}
	if len(got) != len(want) {
		t.Fatalf("SortSessions changed the card count: %v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("SortSessions order = %v, want %v", got, want)
		}
	}
}

func TestStatusFilterLabelsAreDistinct(t *testing.T) {
	t.Parallel()
	filters := []StatusFilter{
		FilterAll,
		FilterNeedsYou,
		FilterStalled,
		FilterFailed,
		FilterInterrupted,
		FilterUnread,
		FilterWorking,
		FilterBackground,
		FilterIdle,
	}
	for _, locale := range []string{"en", "zh-Hans"} {
		tx := locales.In(locale)
		seen := make(map[string]bool, len(filters))
		for _, filter := range filters {
			label := filter.Label(tx)
			if label == "" || seen[label] {
				t.Fatalf("filter %v label %q is empty or repeats another filter in %q", filter, label, locale)
			}
			seen[label] = true
		}
	}
}

func TestNextRefreshTakesSoonestChange(t *testing.T) {
	t.Parallel()
	if got := nextRefresh(nil); got != 0 {
		t.Fatalf("nextRefresh(nil) = %v, want 0", got)
	}
	if got := nextRefresh([]SessionCard{{ID: "a"}, {ID: "b"}}); got != 0 {
		t.Fatalf("nextRefresh without timed cards = %v, want 0", got)
	}
	cards := []SessionCard{
		{ID: "a"},
		{ID: "b", RefreshAfter: 40 * time.Second},
		{ID: "c", RefreshAfter: 15 * time.Second},
		{ID: "d", RefreshAfter: 90 * time.Second},
	}
	if got := nextRefresh(cards); got != 15*time.Second {
		t.Fatalf("nextRefresh = %v, want 15s", got)
	}
}

func matching(cards []SessionCard, filter StatusFilter) []SessionCard {
	var out []SessionCard
	for _, card := range cards {
		if filter.Matches(card) {
			out = append(out, card)
		}
	}
	return out
}
