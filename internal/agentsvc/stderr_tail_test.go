package agentsvc

import "testing"

func TestStderrTailKeepsOnlyTheNewestBytes(t *testing.T) {
	tail := newStderrTail(8)
	if _, err := tail.Write([]byte("abcdef")); err != nil {
		t.Fatal(err)
	}
	if got := tail.Tail(); got != "abcdef" {
		t.Fatalf("tail = %q, want abcdef", got)
	}
	if _, err := tail.Write([]byte("ghij")); err != nil {
		t.Fatal(err)
	}
	if got := tail.Tail(); got != "cdefghij" {
		t.Fatalf("tail = %q, want cdefghij", got)
	}
	// A single oversized write keeps only its own newest bytes.
	if _, err := tail.Write([]byte("0123456789abc")); err != nil {
		t.Fatal(err)
	}
	if got := tail.Tail(); got != "56789abc" {
		t.Fatalf("tail = %q, want 56789abc", got)
	}
}

func TestStderrTailNilIsSafe(t *testing.T) {
	var tail *stderrTail
	if _, err := tail.Write([]byte("x")); err != nil {
		t.Fatal(err)
	}
	if got := tail.Tail(); got != "" {
		t.Fatalf("tail = %q, want empty", got)
	}
}
