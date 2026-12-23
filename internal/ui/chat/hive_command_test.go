package chat

import "testing"

func TestParseHiveCommandReadsTheGoal(t *testing.T) {
	cases := []struct {
		prompt, goal  string
		keepGoing, ok bool
	}{
		{"/hive", "", false, true},
		{"/hive Build the ledger", "Build the ledger", false, true},
		{"  /HIVE   fix it \n", "fix it", false, true},
		{"/hive\nline one\nline two", "line one\nline two", false, true},
		{"/goal /hive fix it", "fix it", true, true},
		{"/hive /goal fix it", "fix it", true, true},
		{"/Goal\n/Hive", "", true, true},
		{"/goal fix it /hive", "", false, false},
		{"/goal /hives go", "", false, false},
		{"/hives go", "", false, false},
		{"please /hive", "", false, false},
		{"/hiv", "", false, false},
	}
	for _, tc := range cases {
		goal, keepGoing, ok := ParseHiveCommand(tc.prompt)
		if goal != tc.goal || keepGoing != tc.keepGoing || ok != tc.ok {
			t.Errorf("ParseHiveCommand(%q) = %q, %v, %v; want %q, %v, %v", tc.prompt, goal, keepGoing, ok, tc.goal, tc.keepGoing, tc.ok)
		}
	}
}
