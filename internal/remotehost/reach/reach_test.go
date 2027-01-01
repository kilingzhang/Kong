package reach

import (
	"bytes"
	"encoding/binary"
	"errors"
	"os"
	"strings"
	"testing"
)

func ask(kind uint32, body []byte) *bytes.Buffer {
	var b bytes.Buffer
	_ = binary.Write(&b, binary.LittleEndian, []uint32{kind, uint32(len(body))})
	b.Write(body)
	return &b
}

func TestReadAskRefusesMoreThanAnyText(t *testing.T) {
	kind, body, err := ReadAsk(ask(AskInput, []byte("abc")))
	if err != nil || kind != AskInput || string(body) != "abc" {
		t.Fatalf("got %d %q %v", kind, body, err)
	}
	var b bytes.Buffer
	_ = binary.Write(&b, binary.LittleEndian, []uint32{AskInput, 1 << 31})
	if _, _, err := ReadAsk(&b); err == nil {
		t.Fatal("a question of two gigabytes was read")
	}
}

func TestOnlyMouseAndKeyboardPass(t *testing.T) {
	input := func(kinds ...uint32) []byte {
		b := make([]byte, InputSize*len(kinds))
		for i, kind := range kinds {
			binary.LittleEndian.PutUint32(b[i*InputSize:], kind)
		}
		return b
	}
	if err := CheckInput(input(0, 1, 1)); err != nil {
		t.Fatal(err)
	}
	for name, b := range map[string][]byte{"nothing": nil, "a part": input(0)[:39], "hardware": input(0, 2)} {
		if CheckInput(b) == nil {
			t.Errorf("%s passed as input", name)
		}
	}
}

func TestAreaHasASize(t *testing.T) {
	area := func(numbers ...int32) []byte {
		var b bytes.Buffer
		_ = binary.Write(&b, binary.LittleEndian, numbers)
		return b.Bytes()
	}
	a, err := ReadArea(area(-1920, 0, 1920, 1080))
	if err != nil || a != (Area{-1920, 0, 1920, 1080}) {
		t.Fatalf("got %+v %v", a, err)
	}
	for _, bad := range [][]byte{area(0, 0, 0, 10), area(0, 0, 10, -1), area(0, 0, 1<<20, 10), area(0, 0)} {
		if _, err := ReadArea(bad); err == nil {
			t.Errorf("%v passed as an area", bad)
		}
	}
}

func TestAnswerCarriesTheReason(t *testing.T) {
	var b bytes.Buffer
	if err := WriteAnswer(&b, []byte("lost"), errors.New("no desktop")); err != nil {
		t.Fatal(err)
	}
	if got := b.String(); binary.LittleEndian.Uint32(b.Bytes()) != 1 || !strings.HasSuffix(got, "no desktop") || strings.Contains(got, "lost") {
		t.Fatalf("got %q", got)
	}
}

func TestStateIsOneLine(t *testing.T) {
	got := string(State{Secure: true, Program: `C:\Windows\System32\consent.exe`}.Line())
	if want := `1 false true C:\Windows\System32\consent.exe`; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

// The other side is written in Rust, so nothing but this compares the names.
func TestBothSidesUseOneName(t *testing.T) {
	src, err := os.ReadFile("../winhost/rust/src/win_reach.rs")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{PipeName, "VERSION: i64 = 1;", "ASK_STATE: u32 = 1;", "ASK_INPUT: u32 = 2;", "ASK_PICTURE: u32 = 3;", "ASK_ATTENTION: u32 = 4;"} {
		if !strings.Contains(string(src), want) {
			t.Errorf("win_reach.rs does not name %q", want)
		}
	}
}
