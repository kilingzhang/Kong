package gateway

import (
	"testing"

	"github.com/egoist/mygo"

	"kong/internal/kongproto"
)

type pairingSeedStore map[string][]byte

func (s pairingSeedStore) Get(account string) ([]byte, error) {
	if seed, ok := s[account]; ok {
		return seed, nil
	}
	return nil, mygo.ErrSecretNotFound
}

func (s pairingSeedStore) Set(account string, seed []byte) error {
	s[account] = seed
	return nil
}

func TestPairingDeviceKeyPersistsAndIsDistinctPerInstallation(t *testing.T) {
	const invitation = "test-invitation"
	store := pairingSeedStore{}
	getProof := func(account string) *kongproto.PairingDeviceProof {
		t.Helper()
		key, err := loadPairingDeviceKey(store, account)
		if err != nil {
			t.Fatal(err)
		}
		return kongproto.SignPairingDevice(key, kongproto.PairingProofExchange, invitation)
	}
	proof := getProof("phone")
	key := proof.VerifiedKey(kongproto.PairingProofExchange, invitation)
	if again := getProof("phone").VerifiedKey(kongproto.PairingProofExchange, invitation); key == "" || again != key {
		t.Fatal("the same installation must retain its key")
	}
	if other := getProof("tablet").VerifiedKey(kongproto.PairingProofExchange, invitation); other == "" || other == key {
		t.Fatal("different installations must have distinct keys")
	}
	if proof.VerifiedKey(kongproto.PairingProofConnection, invitation) != "" {
		t.Fatal("an exchange signature cannot bind a previously issued credential")
	}
}
