package kit

import "testing"

func TestAWebhookAddressIsPublicOnlyBeyondTheUsersNetwork(t *testing.T) {
	for address, public := range map[string]bool{
		"":                                  false,
		"http://localhost:3425/api/hooks/a": false,
		"http://127.0.0.1:3425/api/hooks/a": false,
		"http://192.168.1.8:3425/api/hooks": false,
		"http://100.90.1.2:3425/api/hooks":  false,
		"http://[fd00::1]:3425/api/hooks":   false,
		"http://8.8.8.8/api/hooks/a":        true,
		"https://studio.example/api/hooks":  true,
	} {
		if got := PublicAddress(address); got != public {
			t.Errorf("PublicAddress(%q) = %v, want %v", address, got, public)
		}
	}
}
