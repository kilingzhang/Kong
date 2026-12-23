//go:build !ios && !android

package kongdb

import (
	"path/filepath"
	"testing"
)

func TestPeerNotesWaitInOrderUntilConfirmed(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), FileName))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	add := func(device, body string) int64 {
		t.Helper()
		seq, err := db.AddPeerNote(PeerNoteRow{Device: device, Kind: "loan_state", BodyJSON: body})
		if err != nil {
			t.Fatal(err)
		}
		return seq
	}
	first, other, second := add("a", "1"), add("b", "x"), add("a", "2")
	if first >= other || other >= second {
		t.Fatalf("numbers do not grow: %d %d %d", first, other, second)
	}
	notes, err := db.ListPeerNotes("a", 10)
	if err != nil || len(notes) != 2 || notes[0].BodyJSON != "1" || notes[1].Seq != second {
		t.Fatalf("notes for a = %+v (%v)", notes, err)
	}
	if err := db.DeletePeerNotes("a", second); err != nil {
		t.Fatal(err)
	}
	if devices, _ := db.PeerNoteDevices(); len(devices) != 1 || devices[0] != "b" {
		t.Fatalf("notes wait for %v, want only b", devices)
	}

	// The other computer remembers the last number it applied, so a number
	// must never be used twice.
	if err := db.DeletePeerNotes("b", other); err != nil {
		t.Fatal(err)
	}
	if next := add("a", "3"); next <= second {
		t.Fatalf("number %d was used again after %d", next, second)
	}

	if err := db.SetPeerNotesApplied("a", 7); err != nil {
		t.Fatal(err)
	}
	if err := db.SetPeerNotesApplied("a", 3); err != nil {
		t.Fatal(err)
	}
	if seq, err := db.PeerNotesApplied("a"); err != nil || seq != 7 {
		t.Fatalf("applied = %d (%v), want 7", seq, err)
	}
}

func TestLentWorkspacesAreReplacedBySession(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), FileName))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.PutLentWorkspace(LentWorkspaceRow{SessionID: "s"}); err == nil {
		t.Fatal("a loan without a computer was stored")
	}
	for _, state := range []string{"in_use", "settled"} {
		if err := db.PutLentWorkspace(LentWorkspaceRow{SessionID: "s", ChatHost: "b", ProjectID: "p", State: state, DataJSON: "{}"}); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := db.ListLentWorkspaces()
	if err != nil || len(rows) != 1 || rows[0].State != "settled" {
		t.Fatalf("loans = %+v (%v)", rows, err)
	}
	if err := db.DeleteLentWorkspace("s"); err != nil {
		t.Fatal(err)
	}
	if rows, _ := db.ListLentWorkspaces(); len(rows) != 0 {
		t.Fatalf("loans after deleting = %+v", rows)
	}
}
