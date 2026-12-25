package botmemory

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

var now = time.Date(2026, 12, 25, 15, 0, 0, 0, time.UTC)

func mem(id, content string) Memory { return Memory{ID: id, Content: content, SaidAt: now} }

func ids(ms []Memory) []string {
	var out []string
	for _, m := range ms {
		out = append(out, m.ID)
	}
	return out
}

func TestExtractPrompt(t *testing.T) {
	talk := []Line{{"User", "我下周二去大阪看妹妹", now}, {"Rex", "好好玩", now}}
	p := ExtractPrompt(talk, "User", []Memory{{ID: "x", Content: "User lives in Shanghai", SaidAt: now}, {ID: "y", Content: "Packing", Temporary: true, SaidAt: now}}, now)
	for _, want := range []string{"1. User lives in Shanghai [said 2026-12-25]", "2. Packing (temporary)", "in Chinese", "User (2026-12-25 15:00): 我下周二去大阪看妹妹", "Friday 2026-12-25 15:00", "NO_MEMORY"} {
		if !strings.Contains(p, want) {
			t.Errorf("the question misses %q", want)
		}
	}
}

func TestParseChanges(t *testing.T) {
	c, ok := ParseChanges("```json\n"+`[{"operation":"add","content":"User's  name is Alex","durability":"permanent"},
		{"operation":"add","content":"User moves on 2027-01-05","durability":"temporary"},
		{"operation":"add","content":"PERSON:Mei: the user's sister, a nurse"},
		{"operation":"add","content":"User's wifi password is hunter2"},
		{"operation":"delete","number":2},{"operation":"delete","number":9},{"operation":"delete","number":0},"NO_MEMORY"]`+"\n```", 3)
	if !ok || len(c.Add) != 2 || c.Add[0].Content != "User's name is Alex" || c.Add[0].Temporary || !c.Add[1].Temporary {
		t.Fatalf("add = %+v, %v", c.Add, ok)
	}
	if !slices.Equal(c.Delete, []int{1}) || !slices.Equal(c.People, []Fact{{"Mei", "the user's sister, a nurse"}}) {
		t.Fatalf("delete = %v, people = %v", c.Delete, c.People)
	}
	for out, want := range map[string]bool{`["NO_MEMORY"]`: true, "NO_MEMORY": true, "[]": true, "I found nothing": false, "": false, `[{"operation":`: false} {
		if c, ok := ParseChanges(out, 3); ok != want || len(c.Add)+len(c.Delete) != 0 {
			t.Errorf("ParseChanges(%q) = %+v, %v", out, c, ok)
		}
	}
}

func TestIsSecret(t *testing.T) {
	for _, text := range []string{
		"The password is hunter2", "User's router passcode: 4711", "密码是 abc123", "User's PIN is 1234", "OpenAI key sk-proj-abcdefghijkl1234",
		"ghp_abcdefghijklmnop1234", "Card 4242 4242 4242 4242", "Uses aB3dE5fG7hI9jK1lM3nO5pQ7rS9t for the API", "验证码：889921",
	} {
		if !IsSecret(text) {
			t.Errorf("%q passes", text)
		}
	}
	for _, text := range []string{
		"User's name is Alex", "User prefers a password manager", "User was born on 1990-04-12", "User's phone is a Pixel 9", "User keeps tokens of appreciation from clients",
		"User works in ~/Code/SomeVeryLongProjectName/src", "Flight LH 714 leaves on 2027-01-05 at 13:40", "User's order number is 88213",
	} {
		if IsSecret(text) {
			t.Errorf("%q is dropped", text)
		}
	}
}

func TestSaysSomethingAndNames(t *testing.T) {
	for text, want := range map[string]bool{"haha": false, "ok thanks!": false, "好的": false, "I moved to Osaka last week": true, "我妹妹搬到大阪了": true} {
		if SaysSomething(text) != want {
			t.Errorf("SaysSomething(%q) = %v", text, !want)
		}
	}
	for _, c := range []struct {
		text, name string
		want       bool
	}{
		{"call Mei tomorrow", "Mei", true}, {"what about mei?", "Mei", true}, {"in the meizu shop", "Mei", false}, {"meiz, no: mei", "Mei", true},
		{"问问小美吧", "小美", true}, {"anything", "", false}, {"Mei", "Mei", true},
	} {
		if Names(c.text, c.name) != c.want {
			t.Errorf("Names(%q, %q) = %v", c.text, c.name, !c.want)
		}
	}
}

func TestRecall(t *testing.T) {
	few := []Memory{mem("a", "User likes tea"), mem("b", "User lives in Osaka")}
	if got := Recall("hello", few); len(got) != 2 {
		t.Fatalf("few memories all go along: %v", ids(got))
	}
	many := slices.Clone(few)
	for i := range 120 {
		many = append(many, mem(fmt.Sprint("m", i), fmt.Sprintf("Note %d on the quarterly planning of department %d", i, i)))
	}
	many = append(many, mem("zh", "用户的妹妹在大阪当护士"), mem("pg", "User prefers Postgres over MySQL"))
	for query, want := range map[string]string{"which database, postgres?": "pg", "我妹妹最近怎么样": "zh", "how is the weather in Osaka": "b"} {
		if got := Recall(query, many); len(got) == 0 || got[0].ID != want || len(got) > maxRecalled {
			t.Errorf("Recall(%q) = %v, want %s first", query, ids(got), want)
		}
	}
	if got := Recall("haha", many); len(got) != 0 {
		t.Errorf("nothing fits, got %v", ids(got))
	}
	if !strings.Contains(Context(few, false), "memory tool") || strings.Contains(Context(few, true), "memory tool") || strings.Contains(Context(few, true), "\n\n") {
		t.Error("the text around the memories is wrong")
	}
}

func TestCopiesAndExpired(t *testing.T) {
	old := now.Add(-40 * 24 * time.Hour)
	ms := []Memory{
		{ID: "a", Content: "User likes tea", SaidAt: old}, {ID: "b", Content: " user  LIKES tea", SaidAt: now}, {ID: "c", Content: "User likes tea", SaidAt: old, Uses: 3},
		{ID: "d", Content: "Dentist at 5", Temporary: true, SaidAt: old}, {ID: "e", Content: "Dentist at 5", Temporary: true, SaidAt: now},
	}
	if got := Copies(ms); len(got) != 2 || got["a"] != "c" || got["b"] != "c" {
		t.Fatalf("copies = %v", got)
	}
	for i, want := range []bool{false, false, false, true, false} {
		if IsExpired(ms[i], now) != want {
			t.Errorf("%s expired = %v", ms[i].ID, !want)
		}
	}
	if IsExpired(Memory{Temporary: true, SaidAt: old, Uses: 1}, now) {
		t.Error("one that was used stays")
	}
}

func TestClustersAndMerge(t *testing.T) {
	ms := []Memory{
		mem("1", "User's name is Alex"), mem("2", "User's GitHub username is alex-dev"), mem("3", "User's Discord username is alexdev99"),
		mem("4", "User likes coffee"), mem("5", "User prefers black coffee in the morning"), mem("6", "用户的妹妹在大阪当护士"), mem("7", "用户的妹妹叫小美，住在大阪"),
		mem("8", "User's car is a blue Volvo"), mem("9", "User studied physics in Leiden"),
	}
	in := map[string]int{}
	for i, c := range Clusters(ms) {
		for _, m := range c {
			in[m.ID] = i + 1
		}
	}
	if in["2"] == 0 || in["2"] != in["3"] || in["4"] == 0 || in["4"] != in["5"] || in["6"] == 0 || in["6"] != in["7"] || in["8"] != 0 || in["9"] != 0 || in["2"] == in["4"] {
		t.Fatalf("clusters = %v", in)
	}
	var same []Memory
	for i := range 90 {
		same = append(same, mem(fmt.Sprint(i), fmt.Sprintf("User's favorite tea shop number %d", i)))
	}
	total := 0
	for _, c := range Clusters(same) {
		if total += len(c); len(c) > maxCluster {
			t.Fatalf("a cluster of %d", len(c))
		}
	}
	if total < 80 {
		t.Fatalf("%d of 90 are in a cluster", total)
	}

	cluster := ms[:3]
	good := `{"delete":["1","2","3","99"],"synthesize":[{"content":"User's name is Alex. GitHub: alex-dev. Discord: alexdev99.","durability":"permanent"}]}`
	if m, ok := ParseMerge(good, cluster); !ok || len(m.Delete) != 3 || len(m.Add) != 1 || !m.Add[0].SaidAt.Equal(now) {
		t.Fatalf("merge = %+v, %v", m, ok)
	}
	for name, out := range map[string]string{
		"loses a name":    `{"delete":["1","2","3"],"synthesize":[{"content":"User's name is Alex. GitHub: alex-dev."}]}`,
		"empties it":      `{"delete":["1","2","3"],"synthesize":[]}`,
		"cannot be read":  `done!`,
		"loses a single":  `{"delete":["3"],"synthesize":[]}`,
		"deletes a brand": `{"delete":["3"],"synthesize":[{"content":"User is alexdev99 online"}]}`,
	} {
		if m, ok := ParseMerge(out, cluster); ok {
			t.Errorf("%s: %+v goes through", name, m)
		}
	}
	if m, ok := ParseMerge(`{"delete":[],"synthesize":[{"content":"All of it again"}]}`, cluster); !ok || len(m.Add) != 0 {
		t.Errorf("a synthesis beside its originals: %+v", m)
	}
	if m, ok := ParseMerge(`{"delete":["4"],"synthesize":[]}`, ms[3:5]); !ok || !slices.Equal(m.Delete, []string{"4"}) {
		t.Errorf("the broader one goes: %+v, %v", m, ok)
	}
}
