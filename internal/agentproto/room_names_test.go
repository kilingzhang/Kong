package agentproto

import (
	"strings"
	"testing"
)

func TestRoomTitlesFromTheGoalAreShort(t *testing.T) {
	for goal, want := range map[string]string{
		"Build a small ledger CLI: read a CSV of transactions, sum them by category, and print a report.": "Build a small ledger CLI",
		"fix the upload timeouts\nThey started last week.":                                                "Fix the upload timeouts",
		"Make the settings page load faster on old phones without changing how it looks":                  "Make the settings page load…",
		"修复上传超时，然后补上测试":                                                                                   "修复上传超时",
		"Refactor": "Refactor",
		"Say in one sentence what greet.py does. Change no files.": "Say in one sentence what…",
		"Bump Go to 1.27.5, then rebuild":                          "Bump Go to 1.27.5",
		"todo.json or SQLite? Say why":                             "todo.json or SQLite",
		"iPhone layout breaks":                                     "iPhone layout breaks",
		"done 命令删掉的任务要不要放进回收站？各自说说理由。":                             "done 命令删掉的任务要不要放进回收站",
	} {
		if got := RoomTitle(goal); got != want {
			t.Errorf("RoomTitle(%q) = %q, want %q", goal, got, want)
		}
	}
}

func TestRoomNamesComeInOrderAndNeverTwice(t *testing.T) {
	const id = "room-1700000000000-1"
	names := RoomMemberNames(id)
	if len(names) != 10 {
		t.Fatalf("%d names, want ten", len(names))
	}
	if got := NextRoomName(id, nil); got != names[0] {
		t.Fatalf("the first member is %s, want %s", got, names[0])
	}
	if got := NextRoomName(id, []string{"reviewer", names[1], strings.ToUpper(names[0])}); got != names[2] {
		t.Fatalf("beside the first two comes %s, want %s", got, names[2])
	}
	if got := NextRoomName(id, names); got != "" {
		t.Fatalf("with every name given comes %q", got)
	}
}

func TestOnlyKongsRoomIDsAreValid(t *testing.T) {
	for id, want := range map[string]bool{
		NewRoomID(1700000000000, 7):   true,
		"room-1-18446744073709551615": true,
		"":                            false,
		"room-1":                      false,
		"room-1-2/../x":               false,
		"room--1-2":                   false,
		"kong-1-2":                    false,
	} {
		if ValidRoomID(id) != want {
			t.Errorf("ValidRoomID(%q) = %v", id, !want)
		}
	}
}
