package kongproto

import (
	"testing"
	"time"
)

// A road whose round trip is not known gets the plain stall time; a slower
// road gets sixteen of its round trips more, up to a cap, so a reply that
// goes silent while a lossy road recovers is not cut off but a dead road is
// still ended by the link.
func TestReplyStallAfterFollowsTheRoundTrip(t *testing.T) {
	cases := []struct {
		rtt, want time.Duration
	}{
		{-time.Second, ReplyStallTimeout},
		{0, ReplyStallTimeout},
		{20 * time.Millisecond, ReplyStallTimeout + 320*time.Millisecond},
		{time.Second, ReplyStallTimeout + 16*time.Second},
		{5 * time.Second, ReplyStallTimeout + 80*time.Second},
		{time.Minute, ReplyStallTimeout + 160*time.Second},
	}
	for _, c := range cases {
		if got := ReplyStallAfter(c.rtt); got != c.want {
			t.Errorf("ReplyStallAfter(%v) = %v, want %v", c.rtt, got, c.want)
		}
	}
}
