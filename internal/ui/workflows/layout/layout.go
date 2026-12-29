// Package layout gives the nodes of a Workflow their places on the canvas. It
// runs the dagre library (MIT, see LICENSE.dagre; @dagrejs/dagre 3.1.5) in
// moejs: layers from left to right, with as few crossings as it finds.
package layout

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"sync"

	"github.com/MoeForge/moejs"
)

//go:embed dagre.js
var dagre string

// The gaps between nodes that stand over each other, between layers, and
// beside the word on a wire.
const (
	nodeGap  = 40
	layerGap = 58
	wordGap  = 14
)

const glue = `function kongLayout(input) {
  const g = new dagre.graphlib.Graph();
  g.setGraph({ rankdir: "LR", nodesep: input.gap, ranksep: input.layers });
  g.setDefaultEdgeLabel(() => ({}));
  for (const n of input.nodes) g.setNode(n.id, { width: n.w, height: n.h });
  for (const e of input.wires) g.setEdge(e.from, e.to, e.word ? { width: e.word, height: 1, labelpos: "c" } : {});
  dagre.layout(g);
  const out = {};
  for (const v of g.nodes()) { const n = g.node(v); out[v] = [n.x, n.y]; }
  return JSON.stringify(out);
}`

// Node is a node as the library sees it.
type Node struct {
	ID   string  `json:"id"`
	W, H float32 `json:"-"`
}

// MarshalJSON writes the sizes under the short names the glue reads.
func (n Node) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		ID string  `json:"id"`
		W  float32 `json:"w"`
		H  float32 `json:"h"`
	}{n.ID, n.W, n.H})
}

// Wire is a way forward from one node to another. Word is how wide the word in
// its middle is, zero for none: the nodes it joins stand far enough apart for
// all of it to show.
type Wire struct {
	From string  `json:"from"`
	To   string  `json:"to"`
	Word float32 `json:"word"`
}

// engine is one runtime with the library loaded. It is made once, and one
// layout runs in it at a time.
var engine struct {
	sync.Mutex
	rt  *moejs.Runtime
	err error
}

func load() (*moejs.Runtime, error) {
	if engine.rt != nil || engine.err != nil {
		return engine.rt, engine.err
	}
	rt := moejs.NewRuntime(moejs.Options{MemoryLimit: 64 << 20})
	for _, part := range [][2]string{
		{"prelude.js", `var global = globalThis, self = globalThis, console = { log(){}, warn(){}, error(){}, info(){}, debug(){} };`},
		{"dagre.js", dagre},
		{"layout.js", glue},
	} {
		script, err := moejs.CompileScript(part[0], part[1])
		if err == nil {
			_, err = rt.RunScript(script)
		}
		if err != nil {
			engine.err = fmt.Errorf("layout: %s: %w", part[0], err)
			return nil, engine.err
		}
	}
	engine.rt = rt
	return rt, nil
}

// Warm loads the library, so that the first layout does not wait for it.
func Warm() {
	engine.Lock()
	defer engine.Unlock()
	_, _ = load()
}

// Places returns the centre of every node. wires are the ways forward; ways
// back are left out, so that the layers follow the way the work takes.
func Places(nodes []Node, wires []Wire) (map[string][2]float32, error) {
	engine.Lock()
	defer engine.Unlock()
	rt, err := load()
	if err != nil {
		return nil, err
	}
	if len(nodes) == 0 {
		return map[string][2]float32{}, nil
	}
	ways := make([]Wire, len(wires))
	for i, w := range wires {
		// The library keeps the gap between layers free beside a word too.
		w.Word = max(0, w.Word+2*wordGap-layerGap)
		ways[i] = w
	}
	raw, err := json.Marshal(struct {
		Nodes  []Node `json:"nodes"`
		Wires  []Wire `json:"wires"`
		Gap    int    `json:"gap"`
		Layers int    `json:"layers"`
	}{nodes, ways, nodeGap, layerGap})
	if err != nil {
		return nil, err
	}
	call, err := moejs.CompileScript("call.js", "kongLayout("+string(raw)+")")
	if err != nil {
		return nil, err
	}
	res, err := rt.RunScript(call)
	if err != nil {
		return nil, fmt.Errorf("layout: %w", err)
	}
	out := map[string][2]float32{}
	if err := json.Unmarshal([]byte(res.String()), &out); err != nil {
		return nil, fmt.Errorf("layout: %w", err)
	}
	return out, nil
}
