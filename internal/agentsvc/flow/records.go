//go:build !ios && !android

package flow

import (
	"kong/internal/agentproto"
)

// checkBody accepts a record whose one body matches its kind.
func checkBody(rec agentproto.FlowRecord) error {
	all := bodies(&rec)
	own, known := all[rec.Kind]
	if !known {
		return refuse("unknown kind of record %q", rec.Kind)
	}
	n := 0
	for _, b := range all {
		if b.set {
			n++
		}
	}
	if !own.set || n != 1 {
		return refuse("a %s record carries its own body and no other", rec.Kind)
	}
	return nil
}

// body is one of the bodies a record can have.
type body struct {
	set   bool
	value any
	// make puts an empty body in the record and returns it.
	make func() any
}

func bodyOf[T any](field **T) body {
	return body{set: *field != nil, value: *field, make: func() any {
		*field = new(T)
		return *field
	}}
}

// bodies lists the bodies of a record by the kind they belong to.
func bodies(rec *agentproto.FlowRecord) map[string]body {
	return map[string]body{
		agentproto.FlowRecordStart:    bodyOf(&rec.Start),
		agentproto.FlowRecordNodes:    bodyOf(&rec.Nodes),
		agentproto.FlowRecordEnter:    bodyOf(&rec.Enter),
		agentproto.FlowRecordWork:     bodyOf(&rec.Work),
		agentproto.FlowRecordFact:     bodyOf(&rec.Fact),
		agentproto.FlowRecordStep:     bodyOf(&rec.Step),
		agentproto.FlowRecordVerdict:  bodyOf(&rec.Verdict),
		agentproto.FlowRecordAnswer:   bodyOf(&rec.Answer),
		agentproto.FlowRecordMove:     bodyOf(&rec.Move),
		agentproto.FlowRecordOverrule: bodyOf(&rec.Overrule),
		agentproto.FlowRecordCall:     bodyOf(&rec.Call),
		agentproto.FlowRecordSpent:    bodyOf(&rec.Spent),
		agentproto.FlowRecordLimit:    bodyOf(&rec.Limit),
		agentproto.FlowRecordSnapshot: bodyOf(&rec.Snapshot),
		agentproto.FlowRecordCopy:     bodyOf(&rec.Copy),
		agentproto.FlowRecordWait:     bodyOf(&rec.Wait),
		agentproto.FlowRecordPause:    bodyOf(&rec.Pause),
		agentproto.FlowRecordResume:   bodyOf(&rec.Resume),
		agentproto.FlowRecordEnd:      bodyOf(&rec.End),
		agentproto.FlowRecordTask:     bodyOf(&rec.Task),
		agentproto.FlowRecordFiled:    bodyOf(&rec.Filed),
	}
}
