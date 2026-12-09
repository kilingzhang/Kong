package kongproto

import (
	"encoding/json"
	"reflect"
	"slices"
	"testing"
)

// A card from a device before 0.2.61 names one relay in relay_url; a newer
// card lists every relay it holds and also names its home relay there, so a
// device before 0.2.61 can still dial it through that relay.
func TestCardRelaysStayReadableAcrossVersions(t *testing.T) {
	var oldCard NodeCard
	if err := json.Unmarshal([]byte(`{"channels":{"p2p":{"relay_url":" https://relay-a.example "}}}`), &oldCard); err != nil {
		t.Fatal(err)
	}
	got := oldCard.Normalized().Channels.P2P
	if !slices.Equal(got.RelayURLs, []string{"https://relay-a.example"}) || got.RelayURL != "https://relay-a.example" {
		t.Fatalf("a card from an older device read as %+v", got)
	}

	card := NodeCard{Channels: NodeChannelManifest{P2P: P2PChannelInfo{
		RelayURLs: []string{"https://relay-b.example", "https://relay-a.example", "https://relay-c.example"},
	}}}.Normalized()
	raw, err := json.Marshal(card)
	if err != nil {
		t.Fatal(err)
	}
	var seenByOldDevice struct {
		Channels struct {
			P2P struct {
				RelayURL string `json:"relay_url"`
			} `json:"p2p"`
		} `json:"channels"`
	}
	if err := json.Unmarshal(raw, &seenByOldDevice); err != nil {
		t.Fatal(err)
	}
	if seenByOldDevice.Channels.P2P.RelayURL != "https://relay-b.example" {
		t.Fatalf("an older device would dial %q, want the home relay", seenByOldDevice.Channels.P2P.RelayURL)
	}
	if !reflect.DeepEqual(card.Normalized(), card) {
		t.Fatal("a normalized card changed when normalized again")
	}
}
