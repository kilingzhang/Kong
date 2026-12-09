package appleshare

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/md5"
	"crypto/rand"
	"encoding/binary"
	"io"
	"math/big"
	"net"
	"testing"
	"time"
)

const testPrimeHex = "FFFFFFFFFFFFFFFFC90FDAA22168C234C4C6628B80DC1CD1" +
	"29024E088A67CC74020BBEA63B139B22514A08798E3404DD" +
	"EF9519B3CD3A431B302B0A6DF25F14374FE1356D6D51C245" +
	"E485B576625E7EC6F44C42E9A637ED6B0BFF5CB6F406B7ED" +
	"EE386BFB5A899FA5AE9F24117C4B1FE649286651ECE65381" +
	"FFFFFFFFFFFFFFFF"

func TestDialAgainstFakeAppleServer(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	serverErr := make(chan error, 1)
	go func() { serverErr <- runFakeAppleServer(ln) }()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	s, err := Dial(ctx, Options{
		Addr:       ln.Addr().String(),
		Username:   "tester",
		Password:   "secret",
		ViewWidth:  1600,
		ViewHeight: 1052,
		Scale:      2,
	})
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer s.Close()
	if s.info.Width != 100 || s.info.Height != 50 {
		t.Fatalf("ServerInit = %dx%d", s.info.Width, s.info.Height)
	}
	if err := <-serverErr; err != nil {
		t.Fatalf("server: %v", err)
	}
}

func runFakeAppleServer(ln net.Listener) error {
	conn, err := ln.Accept()
	if err != nil {
		return err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))

	if _, err := conn.Write([]byte(protocolVersion889)); err != nil {
		return err
	}
	var version [12]byte
	if _, err := io.ReadFull(conn, version[:]); err != nil {
		return err
	}
	if _, err := conn.Write([]byte{1, byte(SecurityAppleDH)}); err != nil {
		return err
	}
	var selection [1]byte
	if _, err := io.ReadFull(conn, selection[:]); err != nil {
		return err
	}

	prime, _ := new(big.Int).SetString(testPrimeHex, 16)
	keyLen := 128
	serverPrivate, _ := rand.Int(rand.Reader, new(big.Int).Sub(prime, big.NewInt(3)))
	serverPrivate.Add(serverPrivate, big.NewInt(2))
	serverPublic := new(big.Int).Exp(big.NewInt(2), serverPrivate, prime)
	header := make([]byte, 4)
	binary.BigEndian.PutUint16(header[0:2], 2)
	binary.BigEndian.PutUint16(header[2:4], uint16(keyLen))
	if _, err := conn.Write(header); err != nil {
		return err
	}
	if _, err := conn.Write(leftPad(prime, keyLen)); err != nil {
		return err
	}
	if _, err := conn.Write(leftPad(serverPublic, keyLen)); err != nil {
		return err
	}

	reply := make([]byte, 128+keyLen)
	if _, err := io.ReadFull(conn, reply); err != nil {
		return err
	}
	clientPublic := new(big.Int).SetBytes(reply[128:])
	shared := new(big.Int).Exp(clientPublic, serverPrivate, prime)
	wrapKey := md5.Sum(leftPad(shared, keyLen))

	var result [4]byte
	if _, err := conn.Write(result[:]); err != nil {
		return err
	}
	var clientInit [1]byte
	if _, err := io.ReadFull(conn, clientInit[:]); err != nil {
		return err
	}

	serverInit := make([]byte, 4+16+4+4)
	binary.BigEndian.PutUint16(serverInit[0:2], 100)
	binary.BigEndian.PutUint16(serverInit[2:4], 50)
	copy(serverInit[4:20], rgbaPixelFormat.Marshal())
	binary.BigEndian.PutUint32(serverInit[20:24], 4)
	copy(serverInit[24:], "test")
	if _, err := conn.Write(serverInit); err != nil {
		return err
	}

	prelude := make([]byte, 66+12)
	if _, err := io.ReadFull(conn, prelude); err != nil {
		return err
	}
	if prelude[0] != 0x21 || prelude[66] != 18 {
		return errUnexpectedPrelude
	}

	newKey := make([]byte, 16)
	newIV := make([]byte, 16)
	if _, err := rand.Read(newKey); err != nil {
		return err
	}
	if _, err := rand.Read(newIV); err != nil {
		return err
	}
	block, err := aes.NewCipher(wrapKey[:])
	if err != nil {
		return err
	}
	rekey := make([]byte, 36)
	binary.BigEndian.PutUint32(rekey[0:4], 1)
	block.Encrypt(rekey[4:20], newKey)
	block.Encrypt(rekey[20:36], newIV)

	update := make([]byte, 16+36)
	binary.BigEndian.PutUint16(update[2:4], 1)
	binary.BigEndian.PutUint32(update[12:16], uint32(EncodingAppleRekey))
	copy(update[16:], rekey)
	// macOS 27 sends a status notice ahead of the rekey.
	if _, err := conn.Write([]byte{serverMsgAppleStatus, 0, 0, 4, 0, 1, 0, 4}); err != nil {
		return err
	}
	if _, err := conn.Write(update); err != nil {
		return err
	}

	var stop [8]byte
	if _, err := io.ReadFull(conn, stop[:]); err != nil {
		return err
	}
	if stop[0] != 18 || stop[3] != 2 {
		return errUnexpectedPrelude
	}

	dec, _ := aes.NewCipher(newKey)
	cbc := cipher.NewCBCDecrypter(dec, newIV)
	for i := 0; i < 4; i++ {
		var recLen [2]byte
		if _, err := io.ReadFull(conn, recLen[:]); err != nil {
			return err
		}
		size := int(binary.BigEndian.Uint16(recLen[:]))
		ciphertext := make([]byte, size)
		if _, err := io.ReadFull(conn, ciphertext); err != nil {
			return err
		}
		plain := make([]byte, size)
		cbc.CryptBlocks(plain, ciphertext)
		if i == 0 && plain[2] != msgSetPixelFormat {
			return errUnexpectedPrelude
		}
	}
	return nil
}

type constError string

func (e constError) Error() string { return string(e) }

const errUnexpectedPrelude = constError("unexpected prelude bytes")
