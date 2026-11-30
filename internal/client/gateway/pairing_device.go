package gateway

import (
	"crypto/ed25519"
	"errors"
	"os"
	"sync"

	"github.com/egoist/mygo"

	"kong/internal/kongproto"
)

var pairingDeviceKeyMu sync.Mutex

// PairingDeviceProof signs with a key local to this Kong installation. The key
// is not synced with iCloud and survives forgetting a host or relaunching.
func PairingDeviceProof(purpose kongproto.PairingProofPurpose, challenge string) (*kongproto.PairingDeviceProof, error) {
	if challenge == "" {
		return nil, nil
	}
	account := "manual-pairing-device"
	if path := os.Getenv("KONG_PREFERENCES_PATH"); path != "" {
		account += "-" + kongproto.Sha256Hex(path)
	}
	key, err := loadPairingDeviceKey(mygo.Secrets, account)
	if err != nil {
		return nil, err
	}
	return kongproto.SignPairingDevice(key, purpose, challenge), nil
}

type pairingKeyStore interface {
	Get(string) ([]byte, error)
	Set(string, []byte) error
}

func loadPairingDeviceKey(store pairingKeyStore, account string) (ed25519.PrivateKey, error) {
	pairingDeviceKeyMu.Lock()
	defer pairingDeviceKeyMu.Unlock()
	seed, err := store.Get(account)
	switch {
	case err == nil:
		if len(seed) != ed25519.SeedSize {
			return nil, errors.New("The saved pairing key is invalid.")
		}
		return ed25519.NewKeyFromSeed(seed), nil
	case errors.Is(err, errors.ErrUnsupported):
		// Headless platforms without an OS credential store can still pair.
		return nil, nil
	case !errors.Is(err, mygo.ErrSecretNotFound):
		return nil, err
	}
	_, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		return nil, err
	}
	if err := store.Set(account, key.Seed()); err != nil {
		return nil, err
	}
	return key, nil
}
