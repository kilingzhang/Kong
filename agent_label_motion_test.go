package main

import "testing"

func TestAgentLabelPartsKeepSharedText(t *testing.T) {
	tests := []struct {
		name   string
		prev   string
		cur    string
		wantOK bool
		prefix string
		suffix string
		oldMid string
		newMid string
	}{
		{
			name:   "one second",
			prev:   "Thinking for 3s",
			cur:    "Thinking for 4s",
			wantOK: true,
			prefix: "Thinking for ",
			suffix: "s",
			oldMid: "3",
			newMid: "4",
		},
		{
			name:   "two digits",
			prev:   "Worked for 59s",
			cur:    "Worked for 60s",
			wantOK: true,
			prefix: "Worked for ",
			suffix: "s",
			oldMid: "59",
			newMid: "60",
		},
		{
			name:   "word change keeps the tail",
			prev:   "Thinking for 3s",
			cur:    "Thought for 3s",
			wantOK: true,
			prefix: "Th",
			suffix: " for 3s",
			oldMid: "inking",
			newMid: "ought",
		},
		{
			name:   "length change",
			prev:   "Thinking for 59s",
			cur:    "Thinking for 1m 0s",
			wantOK: true,
			prefix: "Thinking for ",
			suffix: "s",
			oldMid: "59",
			newMid: "1m 0",
		},
		{
			name:   "unchanged",
			prev:   "Thinking for 3s",
			cur:    "Thinking for 3s",
			wantOK: false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			prefix, suffix, oldMid, newMid, ok := agentLabelParts(tt.prev, tt.cur)
			if ok != tt.wantOK {
				t.Fatalf("ok = %v, want %v", ok, tt.wantOK)
			}
			if !ok {
				return
			}
			if prefix != tt.prefix || suffix != tt.suffix || oldMid != tt.oldMid || newMid != tt.newMid {
				t.Fatalf("got %q | %q -> %q | %q, want %q | %q -> %q | %q",
					prefix, oldMid, newMid, suffix, tt.prefix, tt.oldMid, tt.newMid, tt.suffix)
			}
		})
	}
}

func TestSplitAgentLabelTokens(t *testing.T) {
	tests := []struct {
		in   string
		want []agentLabelToken
	}{
		{"1 command", []agentLabelToken{{"1", true}, {" command", false}}},
		{"2 commands", []agentLabelToken{{"2", true}, {" commands", false}}},
		{"for 3s", []agentLabelToken{{"for ", false}, {"3", true}, {"s", false}}},
		{"59", []agentLabelToken{{"59", true}}},
	}
	for _, tt := range tests {
		got := splitAgentLabelTokens(tt.in)
		if len(got) != len(tt.want) {
			t.Fatalf("%q tokens = %+v, want %+v", tt.in, got, tt.want)
		}
		for i := range got {
			if got[i] != tt.want[i] {
				t.Fatalf("%q token %d = %+v, want %+v", tt.in, i, got[i], tt.want[i])
			}
		}
	}
}

func TestAgentSnapLabelWordBounds(t *testing.T) {
	p, s, o, n, ok := agentLabelParts("Thinking for 3s", "Thought for 3s")
	if !ok {
		t.Fatal("expected parts")
	}
	p, s, o, n = agentSnapLabelWordBounds(p, s, o, n)
	if p != "" || o != "Thinking" || n != "Thought" || s != " for 3s" {
		t.Fatalf("expected full word snap for Thinking->Thought, got %q | %q -> %q | %q", p, o, n, s)
	}

	// Digit ticks must keep the trailing unit ("s") stationary so only the digit rolls.
	p, s, o, n, ok = agentLabelParts("Thinking for 3s", "Thinking for 4s")
	if !ok {
		t.Fatal("expected parts")
	}
	p, s, o, n = agentSnapLabelWordBounds(p, s, o, n)
	if p != "Thinking for " || o != "3" || n != "4" || s != "s" {
		t.Fatalf("expected digit tick to preserve 's' suffix, got %q | %q -> %q | %q", p, o, n, s)
	}
}
