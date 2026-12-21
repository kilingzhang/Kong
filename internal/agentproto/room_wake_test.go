package agentproto

import "testing"

func TestRoomWakeDetailReadsBack(t *testing.T) {
	for _, n := range []RoomWakeNote{
		{From: RoomAuthorPerson, Text: "use the CSV module"},
		{From: "Jade", Text: "the parser is in: sums are yours"},
		KongWake(RoomWakeTaskGiven, "Parse: the CSV"),
		KongWake(RoomWakeReview, ""),
	} {
		got, ok := ParseRoomWakeDetail(n.Detail())
		if !ok || got != n {
			t.Errorf("%+v reads back as %+v (ok=%v) from %q", n, got, ok, n.Detail())
		}
	}
	for _, detail := range []string{"", "no sender here", "The person asked you something: read the room"} {
		if n, ok := ParseRoomWakeDetail(detail); ok {
			t.Errorf("free-form detail %q reads as %+v", detail, n)
		}
	}
}
