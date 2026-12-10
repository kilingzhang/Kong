//go:build !ios && !android

package codex

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"
	"github.com/dominicnunez/codex-sdk-go/appserver/replay"

	"kong/internal/agentproto"
)

// TestCodexDriverReplayWithAnExtraApproval runs the on-request scenario with
// one more approval in front of the command approval. Whether a recorded
// model asks to write the file itself before it runs the command is not
// fixed, so the replay tests must pass either way and a re-recording must
// not have to be picked by hand.
func TestCodexDriverReplayWithAnExtraApproval(t *testing.T) {
	const scenario = "tool_call_read_only_on_request"
	want := []agentproto.PendingRequestKind{
		agentproto.PendingRequestFileChange,
		agentproto.PendingRequestCommandExecution,
	}

	t.Run("driver", func(t *testing.T) {
		rec := runStandaloneTranscript(t, scenario, withApprovalFirst(t, loadReplayTranscript(t, scenario)))
		_, _, approvals := rec.snapshot()
		var kinds []agentproto.PendingRequestKind
		for _, approval := range approvals {
			kinds = append(kinds, approval.Kind)
		}
		if !slices.Equal(kinds, want) {
			t.Fatalf("approval requests = %v, want %v", kinds, want)
		}
	})

	t.Run("service", func(t *testing.T) {
		answered := runUnifiedLifecycle(t, scenario, withApprovalFirst(t, loadReplayTranscript(t, scenario)))
		if answered != len(want) {
			t.Fatalf("the service answered %d approvals, want %d", answered, len(want))
		}
	})
}

// threadRef names the thread, the turn, and the workspace a recorded frame
// belongs to.
type threadRef struct {
	threadID  string
	turnID    string
	workspace string
}

func (r threadRef) complete() bool {
	return r.threadID != "" && r.turnID != "" && r.workspace != ""
}

// withApprovalFirst returns tr with the approved file change that
// tool_call_restricted_granular recorded in front of the command approval,
// so the turn asks for one more approval first. The command approval then
// follows another request, so it takes the next request id.
func withApprovalFirst(t *testing.T, tr *replay.Transcript) *replay.Transcript {
	t.Helper()
	block, from := fileChangeBlock(t)

	const commandApproval = "item/commandExecution/requestApproval"
	command := inboundIndex(tr, commandApproval)
	if command < 0 {
		t.Fatalf("the transcript has no command approval")
	}
	commandItem := itemOf(t, tr.Steps[command].FrameParams()).id
	started := command
	for started >= 0 && !isItemFrame(t, tr.Steps[started], protocol.NotifyItemStarted, commandItem) {
		started--
	}
	if started < 0 || command+2 >= len(tr.Steps) ||
		!tr.Steps[command+1].IsClientResponse() ||
		tr.Steps[command+2].FrameMethod() != protocol.NotifyServerRequestResolved {
		t.Fatalf("the command approval is not recorded as an item, a request, its answer, and its resolution")
	}
	to := approvalTarget(t, tr.Steps[command].FrameParams())
	if !from.complete() || !to.complete() {
		t.Fatalf("the recordings do not name a thread, a turn, and a workspace: %v and %v", from, to)
	}

	_, firstID, _ := tr.Steps[command].FrameIDKey()
	number, err := strconv.ParseInt(string(firstID), 10, 64)
	if err != nil {
		t.Fatalf("the command approval id %s is not a number: %v", firstID, err)
	}
	secondID := json.RawMessage(strconv.FormatInt(number+1, 10))
	if slices.ContainsFunc(tr.Steps, func(st replay.StepEntry) bool {
		_, id, ok := st.FrameIDKey()
		return ok && st.Type == replay.StepEmitInbound && st.FrameMethod() != "" && string(id) == string(secondID)
	}) {
		t.Fatalf("the transcript already uses the server request id %s", secondID)
	}

	out := &replay.Transcript{Start: tr.Start}
	out.Steps = append(out.Steps, tr.Steps[:started]...)
	for _, st := range block {
		st.Frame = moveFrame(st.Frame, from, to)
		// Only the request, its answer, and its resolution carry the id.
		if _, _, hasID := st.FrameIDKey(); hasID || st.FrameMethod() == protocol.NotifyServerRequestResolved {
			st.Frame = setRequestID(t, st.Frame, firstID)
		}
		out.Steps = append(out.Steps, st)
	}
	out.Steps = append(out.Steps, tr.Steps[started:command]...)
	for _, st := range tr.Steps[command : command+3] {
		st.Frame = setRequestID(t, st.Frame, secondID)
		out.Steps = append(out.Steps, st)
	}
	out.Steps = append(out.Steps, tr.Steps[command+3:]...)
	return out
}

// fileChangeBlock returns the recorded life of the approved file change in
// tool_call_restricted_granular, from item/started to item/completed, and
// the thread it was recorded on. The approval request, the client's answer,
// and the resolution are part of it.
func fileChangeBlock(t *testing.T) ([]replay.StepEntry, threadRef) {
	t.Helper()
	tr := loadReplayTranscript(t, "tool_call_restricted_granular")
	const fileChangeApproval = "item/fileChange/requestApproval"
	request := inboundIndex(tr, fileChangeApproval)
	if request < 0 {
		t.Fatalf("tool_call_restricted_granular has no file change approval")
	}
	from := approvalTarget(t, tr.Steps[request].FrameParams())
	item := itemOf(t, tr.Steps[request].FrameParams())

	start := request
	for start >= 0 && !isItemFrame(t, tr.Steps[start], protocol.NotifyItemStarted, item.id) {
		start--
	}
	end := request
	for end < len(tr.Steps) && !isItemFrame(t, tr.Steps[end], protocol.NotifyItemCompleted, item.id) {
		end++
	}
	if start < 0 || end >= len(tr.Steps) {
		t.Fatalf("the file change approval is not recorded between item/started and item/completed")
	}
	if from.workspace == "" {
		path := itemOf(t, tr.Steps[start].FrameParams()).path
		if path == "" {
			t.Fatalf("the file change item names no path, so its workspace is unknown")
		}
		from.workspace = filepath.Dir(path)
	}
	return slices.Clone(tr.Steps[start : end+1]), from
}

// recordedItem is the item an approval request or an item notification
// names.
type recordedItem struct {
	id   string
	path string
}

// itemOf reads the item a frame's params carry: the id of the item it is
// about, and the path of the first file it changes.
func itemOf(t *testing.T, params json.RawMessage) recordedItem {
	t.Helper()
	var p struct {
		ItemID string `json:"itemId"`
		Item   *struct {
			ID      string `json:"id"`
			Changes []struct {
				Path string `json:"path"`
			} `json:"changes"`
		} `json:"item"`
	}
	if err := json.Unmarshal(params, &p); err != nil {
		t.Fatalf("decode frame params: %v", err)
	}
	item := recordedItem{id: p.ItemID}
	if p.Item != nil {
		item.id = p.Item.ID
		if len(p.Item.Changes) > 0 {
			item.path = p.Item.Changes[0].Path
		}
	}
	if item.id == "" {
		t.Fatalf("the frame names no item: %s", params)
	}
	return item
}

// isItemFrame reports whether a frame with method carries the item itemID.
func isItemFrame(t *testing.T, st replay.StepEntry, method, itemID string) bool {
	t.Helper()
	return st.FrameMethod() == method && itemOf(t, st.FrameParams()).id == itemID
}

// approvalTarget reads the thread, the turn, and the workspace an approval
// request names. A file change request names no workspace, so it is empty.
func approvalTarget(t *testing.T, params json.RawMessage) threadRef {
	t.Helper()
	var p struct {
		ThreadID  string `json:"threadId"`
		TurnID    string `json:"turnId"`
		Workspace string `json:"cwd"`
	}
	if err := json.Unmarshal(params, &p); err != nil {
		t.Fatalf("decode approval request: %v", err)
	}
	return threadRef{threadID: p.ThreadID, turnID: p.TurnID, workspace: p.Workspace}
}

// inboundIndex returns the index of the first inbound frame with method, or
// -1 when the transcript has none.
func inboundIndex(tr *replay.Transcript, method string) int {
	return slices.IndexFunc(tr.Steps, func(st replay.StepEntry) bool {
		return st.Type == replay.StepEmitInbound && st.FrameMethod() == method
	})
}

// moveFrame rewrites a recorded frame from the thread it was recorded on to
// another thread, turn, and workspace.
func moveFrame(raw json.RawMessage, from, to threadRef) json.RawMessage {
	text := string(raw)
	for _, pair := range [][2]string{
		{from.threadID, to.threadID},
		{from.turnID, to.turnID},
		{from.workspace, to.workspace},
	} {
		text = strings.ReplaceAll(text, pair[0], pair[1])
	}
	return json.RawMessage(text)
}

// setRequestID gives a server request, the client's answer to it, or the
// notification that reports it resolved a new id.
func setRequestID(t *testing.T, raw json.RawMessage, id json.RawMessage) json.RawMessage {
	t.Helper()
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var frame map[string]any
	if err := dec.Decode(&frame); err != nil {
		t.Fatalf("decode frame: %v", err)
	}
	params, _ := frame["params"].(map[string]any)
	if _, hasID := frame["id"]; hasID {
		frame["id"] = id
	} else if _, hasRequestID := params["requestId"]; hasRequestID {
		params["requestId"] = id
	} else {
		t.Fatalf("the frame carries no request id: %s", raw)
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(frame); err != nil {
		t.Fatalf("encode frame: %v", err)
	}
	return json.RawMessage(bytes.TrimSuffix(buf.Bytes(), []byte("\n")))
}
