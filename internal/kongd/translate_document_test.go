package kongd

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/translate"
)

func TestTranslateDocumentAsksOnlyForPiecesItDoesNotHave(t *testing.T) {
	var mu sync.Mutex
	var asked [][]string
	var refuse string
	var busy, busiest atomic.Int32
	var hold atomic.Bool
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/models", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"data": []map[string]any{{"id": "m"}}})
	})
	mux.HandleFunc("/v1/chat/completions", func(w http.ResponseWriter, r *http.Request) {
		now := busy.Add(1)
		defer busy.Add(-1)
		for most := busiest.Load(); now > most && !busiest.CompareAndSwap(most, now); most = busiest.Load() {
		}
		if hold.Load() {
			time.Sleep(60 * time.Millisecond)
		}
		var req struct {
			Messages []struct {
				Content string `json:"content"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		user := req.Messages[len(req.Messages)-1].Content
		var pieces []string
		_ = json.Unmarshal([]byte(user[strings.IndexByte(user, '\n')+1:strings.LastIndexByte(user, '\n')]), &pieces)
		mu.Lock()
		asked = append(asked, pieces)
		out := make([]string, len(pieces))
		for i, piece := range pieces {
			if out[i] = "译 " + piece; piece == refuse {
				out[i] = ""
			}
		}
		mu.Unlock()
		content, _ := json.Marshal(map[string]any{"translations": out})
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []map[string]any{{"message": map[string]any{"content": string(content)}}}})
	})
	gw := httptest.NewServer(mux)
	t.Cleanup(gw.Close)

	srv, stop, dir := startPhase1TestServer(t, daemonctl.Config{})
	t.Cleanup(stop)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	cli, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{Config: daemonctl.Config{
		StateDir: dir, SocketPath: filepath.Join(dir, "s.sock"), Endpoint: "unix://" + filepath.Join(dir, "s.sock"),
	}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cli.Close(context.Background()) })
	nc := srv.RedactedNodeConfig()
	nc.Translation.Enabled = true
	nc.Translation.BaseURL = gw.URL + "/v1"
	if err := cli.Call(ctx, "config.node.set", kongproto.NodeConfigSetInput{Config: nc}, nil); err != nil {
		t.Fatal(err)
	}

	translateDoc := func(force bool, texts ...string) kongrpc.MeshTranslateInvokeOutput {
		t.Helper()
		in := kongrpc.MeshTranslateInvokeInput{Op: "analyze_chinese", Document: true, ContextHint: "Guide", Force: force}
		for _, text := range texts {
			in.Batch = append(in.Batch, translate.BatchSegment{Text: text})
		}
		var out kongrpc.MeshTranslateInvokeOutput
		if err := cli.Call(ctx, "plugin.translation.translate", in, &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	takeAsked := func() [][]string {
		mu.Lock()
		defer mu.Unlock()
		got := asked
		asked = nil
		return got
	}

	first := translateDoc(false, "The first paragraph.", "The second paragraph.")
	if want := []string{"译 The first paragraph.", "译 The second paragraph."}; !slices.Equal(first.BatchTranslated, want) || first.Cached {
		t.Fatalf("first translation = %+v, want %q", first, want)
	}
	takeAsked()

	edited := translateDoc(false, "The first paragraph.", "A new paragraph between.", "The second paragraph.")
	if want := []string{"译 The first paragraph.", "译 A new paragraph between.", "译 The second paragraph."}; !slices.Equal(edited.BatchTranslated, want) {
		t.Fatalf("after an edit = %q, want %q", edited.BatchTranslated, want)
	}
	if got := takeAsked(); len(got) != 1 || !slices.Equal(got[0], []string{"A new paragraph between."}) {
		t.Fatalf("an edit asked for %q, want only the new paragraph", got)
	}
	if again := translateDoc(false, "The second paragraph.", "The first paragraph."); !again.Cached || len(takeAsked()) != 0 {
		t.Fatalf("a translated document asked again: %+v", again)
	}
	if translateDoc(true, "The first paragraph."); len(takeAsked()) != 1 {
		t.Fatal("translating again reused the saved translation")
	}

	mu.Lock()
	refuse = "The refused paragraph."
	mu.Unlock()
	if part := translateDoc(false, "The refused paragraph.", "The third paragraph."); !slices.Equal(part.BatchTranslated, []string{"", "译 The third paragraph."}) {
		t.Fatalf("with a refused paragraph = %q", part.BatchTranslated)
	}
	takeAsked()
	mu.Lock()
	refuse = ""
	mu.Unlock()
	if part := translateDoc(false, "The refused paragraph.", "The third paragraph."); part.BatchTranslated[0] == "" {
		t.Fatal("a paragraph that failed once is remembered as failed")
	}
	if got := takeAsked(); len(got) != 1 || !slices.Equal(got[0], []string{"The refused paragraph."}) {
		t.Fatalf("a retry asked for %q, want only the refused paragraph", got)
	}
	takeAsked()

	// Several windows and devices reading at the same time share the limit.
	hold.Store(true)
	busiest.Store(0)
	var readers sync.WaitGroup
	for i := range 6 {
		readers.Go(func() {
			in := kongrpc.MeshTranslateInvokeInput{Op: "analyze_chinese", Document: true, Batch: []translate.BatchSegment{
				{Text: "What reader number " + string(rune('A'+i)) + " has in view."},
			}}
			var out kongrpc.MeshTranslateInvokeOutput
			if err := cli.Call(ctx, "plugin.translation.translate", in, &out); err != nil || len(out.BatchTranslated) != 1 || out.BatchTranslated[0] == "" {
				t.Errorf("reader %d got %+v, %v", i, out, err)
			}
		})
	}
	readers.Wait()
	if got := busiest.Load(); got != serverDocumentRequests || len(takeAsked()) != 6 {
		t.Errorf("the model got %d requests at a time, want %d", got, serverDocumentRequests)
	}
}
