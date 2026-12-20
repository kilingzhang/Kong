package chat

import "testing"

func TestParseHiveCommandReadsTheGoal(t *testing.T) {
	cases := []struct {
		prompt, goal string
		ok           bool
	}{
		{"/hive", "", true},
		{"/hive Build the ledger", "Build the ledger", true},
		{"  /HIVE   fix it \n", "fix it", true},
		{"/hive\nline one\nline two", "line one\nline two", true},
		{"/hives go", "", false},
		{"please /hive", "", false},
		{"/hiv", "", false},
	}
	for _, tc := range cases {
		goal, ok := ParseHiveCommand(tc.prompt)
		if goal != tc.goal || ok != tc.ok {
			t.Errorf("ParseHiveCommand(%q) = %q, %v; want %q, %v", tc.prompt, goal, ok, tc.goal, tc.ok)
		}
	}
}
