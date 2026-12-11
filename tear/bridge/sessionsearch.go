// Session search outline target for the Tear model tests.
//
// It drives the real rollout parser through the exported Index: a Codex
// rollout is ingested in two appended chunks, exactly as the daemon sees it
// across refreshes, and the resulting outline is compared with a single-pass
// ingest of the same bytes.
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"kong/internal/sessionsearch"
)

const ssThreadID = "11111111-2222-3333-4444-555555555555"

type ssAction struct {
	Op      string `json:"op"`
	Variant string `json:"variant"`
}

type ssTurn struct {
	TurnID string `json:"turnID"`
	User   string `json:"user"`
	Reply  string `json:"reply"`
}

type ssReply struct {
	Incremental     []ssTurn `json:"incremental"`
	Control         []ssTurn `json:"control"`
	IncrementalHits []string `json:"incrementalHits"`
	ControlHits     []string `json:"controlHits"`
}

func handleSessionSearch(req request) response {
	var a ssAction
	if len(req.Action) > 0 {
		if err := json.Unmarshal(req.Action, &a); err != nil {
			return response{ID: req.ID, OK: false, Error: "bad action: " + err.Error()}
		}
	}
	if req.Op != "resume" {
		return response{ID: req.ID, OK: false, Error: "unknown op " + req.Op}
	}
	variant := a.Variant
	if variant != "turn" {
		variant = "local"
	}
	incremental, incrementalHits, err := runSessionSearchScenario(variant, true)
	if err != nil {
		return response{ID: req.ID, OK: false, Error: "incremental: " + err.Error()}
	}
	control, controlHits, err := runSessionSearchScenario(variant, false)
	if err != nil {
		return response{ID: req.ID, OK: false, Error: "control: " + err.Error()}
	}
	return response{ID: req.ID, OK: true, Result: ssReply{
		Incremental:     incremental,
		Control:         control,
		IncrementalHits: incrementalHits,
		ControlHits:     controlHits,
	}}
}

// runSessionSearchScenario writes a rollout in a fresh Codex home, ingests it
// in one pass or in two appended chunks, and returns the outline turns plus
// the sessions found by searching for the second prompt.
func runSessionSearchScenario(variant string, incremental bool) ([]ssTurn, []string, error) {
	dir, err := os.MkdirTemp("", "kong-tear-ss-")
	if err != nil {
		return nil, nil, err
	}
	defer os.RemoveAll(dir)

	home := filepath.Join(dir, "codex")
	path := filepath.Join(home, "sessions", "2026", "12", "11",
		"rollout-2026-12-11T12-00-00-"+ssThreadID+".jsonl")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, nil, err
	}
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		return nil, nil, err
	}
	first, second := ssChunks(variant)
	meta := sessionsearch.Meta{ID: "s1", Title: "scenario", NativeThreadID: ssThreadID, UpdatedAt: 1}
	idx := sessionsearch.New(sessionsearch.Options{CodexHome: home})
	defer idx.Close()

	if incremental {
		if err := ssAppend(path, first); err != nil {
			return nil, nil, err
		}
		if !idx.IngestSession(meta) {
			return nil, nil, errors.New("first ingest produced no outline")
		}
		if err := ssAppend(path, second); err != nil {
			return nil, nil, err
		}
		if !idx.IngestSession(meta) {
			return nil, nil, errors.New("second ingest produced no change")
		}
	} else {
		if err := ssAppend(path, append(append([]string{}, first...), second...)); err != nil {
			return nil, nil, err
		}
		if !idx.IngestSession(meta) {
			return nil, nil, errors.New("single ingest produced no outline")
		}
	}

	outline, ok := idx.Outline(meta.ID)
	if !ok {
		return nil, nil, errors.New("outline missing after ingest")
	}
	turns := make([]ssTurn, 0, len(outline.Turns))
	for _, t := range outline.Turns {
		turns = append(turns, ssTurn{TurnID: t.TurnID, User: t.User, Reply: t.Reply})
	}
	hits, _ := idx.Search("beta", []sessionsearch.Meta{meta}, 10)
	ids := make([]string, 0, len(hits))
	for _, h := range hits {
		ids = append(ids, h.SessionID)
	}
	return turns, ids, nil
}

func ssChunks(variant string) ([]string, []string) {
	const reply = `{"type":"response_item","payload":{"type":"message","role":"assistant","phase":"final_answer","content":[{"type":"output_text","text":"reply"}]}}`
	user := func(text string) string {
		return fmt.Sprintf(`{"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":%q}]}}`, text)
	}
	if variant == "turn" {
		return []string{
				`{"type":"turn_context","payload":{"turn_id":"t1"}}`,
				user("alpha"),
			}, []string{
				reply,
				user("beta"),
			}
	}
	return []string{user("alpha")}, []string{reply, user("beta")}
}

func ssAppend(path string, lines []string) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	for _, line := range lines {
		if _, err := f.WriteString(line + "\n"); err != nil {
			_ = f.Close()
			return err
		}
	}
	return f.Close()
}
