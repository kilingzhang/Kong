package translate

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// newDocumentGateway answers each request's pieces with answer's.
func newDocumentGateway(t *testing.T, answer func(call int, system string, pieces []string) []string) *Client {
	t.Helper()
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []struct {
				Content string `json:"content"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		user := req.Messages[1].Content
		var pieces []string
		if err := json.Unmarshal([]byte(user[strings.IndexByte(user, '\n')+1:strings.LastIndexByte(user, '\n')]), &pieces); err != nil {
			t.Errorf("source is not a JSON array: %v", err)
		}
		calls++
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []map[string]any{
			{"message": map[string]any{"content": mustJSON(map[string]any{"translations": answer(calls, req.Messages[0].Content, pieces)})}},
		}})
	}))
	t.Cleanup(srv.Close)
	return NewClient(Config{BaseURL: srv.URL + "/v1", Model: "m"}, srv.Client())
}

func TestTranslateDocumentKeepsPiecesApartAndRetriesOnlyTheBrokenOne(t *testing.T) {
	var asked [][]string
	cl := newDocumentGateway(t, func(call int, system string, pieces []string) []string {
		asked = append(asked, pieces)
		if !strings.Contains(system, "Simplified Chinese") || !strings.Contains(system, "Guide > Setup") {
			t.Errorf("instructions lack the language or the outline:\n%s", system)
		}
		out := make([]string, len(pieces))
		for i, piece := range pieces {
			out[i] = "译 " + piece
			if call == 1 && strings.HasPrefix(piece, "Edit") {
				out[i] = "漏掉了标记"
			}
		}
		return out
	})
	got, err := cl.TranslateDocument(context.Background(), []string{
		"**Status**: built <br> today", "Edit `kong.json` in /etc/kong first", "See [the guide](docs/guide.md)",
	}, DocumentToChinese, "Guide > Setup")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"译 **Status**: built <br> today", "译 Edit `kong.json` in /etc/kong first", "译 See [the guide](docs/guide.md)"}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("piece %d = %q, want %q", i, got[i], want[i])
		}
	}
	if len(asked) != 2 || len(asked[1]) != 1 {
		t.Fatalf("want one full request and one for the broken piece, got %d: %q", len(asked), asked)
	}
	if strings.Contains(asked[0][1], "kong.json") || strings.Contains(asked[0][1], "/etc/kong") {
		t.Errorf("code and paths went out unprotected: %q", asked[0][1])
	}
	if !strings.Contains(asked[0][0], "<br>") {
		t.Errorf("inline tags went out escaped: %q", asked[0][0])
	}
}

func TestTranslateDocumentSplitsAnAnswerThatMiscounts(t *testing.T) {
	cl := newDocumentGateway(t, func(_ int, _ string, pieces []string) []string {
		if len(pieces) > documentRetryPieces/2 {
			return []string{"只有一句"}
		}
		out := make([]string, len(pieces))
		for i, piece := range pieces {
			out[i] = "译" + piece
		}
		return out
	})
	pieces := []string{"One", "Two", "Three", "Four"}
	got, err := cl.TranslateDocument(context.Background(), pieces, DocumentToChinese, "")
	if err != nil {
		t.Fatal(err)
	}
	for i, piece := range pieces {
		if got[i] != "译"+piece {
			t.Errorf("piece %d = %q, want it translated after the split", i, got[i])
		}
	}
}

func TestTranslateDocumentLeavesOutWhatStaysBroken(t *testing.T) {
	cl := newDocumentGateway(t, func(_ int, _ string, pieces []string) []string {
		out := make([]string, len(pieces))
		for i := range pieces {
			out[i] = "没有标记"
		}
		return out
	})
	got, err := cl.TranslateDocument(context.Background(), []string{"Plain words", "Run `make`"}, DocumentToChinese, "")
	if err != nil {
		t.Fatal(err)
	}
	if got[0] != "没有标记" || got[1] != "" {
		t.Fatalf("got %q, want the piece that lost its code left out", got)
	}
}

func TestDocumentTarget(t *testing.T) {
	for _, tc := range []struct {
		name, doc string
		want      DocumentTarget
	}{
		{"english", "# Guide\n\nRead this first.", DocumentToChinese},
		{"chinese", "# 指南\n\n先读这里，然后运行 Kong。", DocumentToEnglish},
		{"code only", "```go\nfunc main() {}\n```", DocumentAsIs},
		{"english with a chinese name", "The 用户 table holds every person who signed in.", DocumentToChinese},
	} {
		if got := DocumentTargetOf(tc.doc); got != tc.want {
			t.Errorf("%s: target = %d, want %d", tc.name, got, tc.want)
		}
	}
	if DocumentToChinese.Wants("`go test ./...`") || !DocumentToChinese.Wants("Run `go test`") {
		t.Error("a cell of code needs no translation, a sentence around code does")
	}
	if DocumentToChinese.Shows("Kong", "Kong") || DocumentToChinese.Shows("Kong 2", "Kong v2") || !DocumentToChinese.Shows("Files", "文件") {
		t.Error("only a translation that says something new is shown beside its source")
	}
}

func TestDocumentTargetWantsWordsOnly(t *testing.T) {
	for piece, want := range map[string]bool{
		"No": true, "Files": true, "Edit `kong.json` first": true, "Version 2 of the plan": true,
		"72 ms": false, "4.5 GB": false, "`agent.session.check`": false, "https://example.com/docs": false, "42": false, "已经翻译": false,
	} {
		if got := DocumentToChinese.Wants(piece); got != want {
			t.Errorf("Wants(%q) = %v, want %v", piece, got, want)
		}
	}
}
