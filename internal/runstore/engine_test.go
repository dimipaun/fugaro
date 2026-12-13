package runstore

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// TestRecordEngineRoundTrips pins the record's engine block by exact string:
// the engine a run ran under, the rank that chose it and the area it came from
// (docs/engines/implementation-plan.md B3, D4126). The exact string is what
// pins the wire format every reader written against it takes -- runview.Row's
// engine, `fugaro report --by engine`, the pull request's status line and the
// console.
func TestRecordEngineRoundTrips(t *testing.T) {
	rec := Record{Version: 1, Engine: &EngineRecord{Name: "V8", From: "repo"}}
	data, err := json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"engine":`) {
		t.Fatalf("the record does not carry the block under %q: %s", "engine", data)
	}
	block, err := json.Marshal(rec.Engine)
	if err != nil {
		t.Fatal(err)
	}
	const want = `{"name":"V8","from":"repo"}`
	if string(block) != want {
		t.Errorf("the engine block marshals as\n%s\nwant\n%s", block, want)
	}
	// The area rides only when an area rule decided the engine, so the block an
	// ordinary resolution writes is the two members every reader always has.
	area, err := json.Marshal(EngineRecord{Name: "V8", From: "area", Area: "payments"})
	if err != nil {
		t.Fatal(err)
	}
	const wantArea = `{"name":"V8","from":"area","area":"payments"}`
	if string(area) != wantArea {
		t.Errorf("an area-resolved engine marshals as\n%s\nwant\n%s", area, wantArea)
	}
	var back Record
	if err := json.Unmarshal(data, &back); err != nil {
		t.Fatal(err)
	}
	if back.Engine == nil || *back.Engine != *rec.Engine {
		t.Errorf("the engine block reads back as %+v, want %+v", back.Engine, rec.Engine)
	}
	// A run that resolved no engine records no block at all -- never one with
	// an empty name -- so a record from before this field existed is the record
	// an old reader saw, and a reader can tell "no engine" from "an engine
	// nobody named".
	bare, err := json.Marshal(Record{Version: 1})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(bare), "engine") {
		t.Errorf("a record of a run that resolved no engine carries a block anyway: %s", bare)
	}
}

// TestSummaryCarriesEngine: the summary is the record's projection and a row
// shows the engine's name alone (docs/engines B3, D4126), so the summary
// carries the name -- never the record's block, whose rank and area no row
// reads -- and reading it back (Summary.AsRecord) gives the record the row is
// built from, which is what keeps a row read from the summary equal to the row
// read from the run's three objects.
func TestSummaryCarriesEngine(t *testing.T) {
	ctx := context.Background()
	s, rec, _, _ := summaryStore(t)
	if rec.Engine == nil {
		t.Fatal("the fixture carries no engine to project")
	}
	sum, err := s.ReadSummary(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if sum.Engine != rec.Engine.Name {
		t.Errorf("the summary's engine = %q, want the name %q a row shows", sum.Engine, rec.Engine.Name)
	}
	if back := sum.AsRecord().Engine; back == nil || back.Name != rec.Engine.Name {
		t.Errorf("AsRecord's engine = %+v, want the name %q the row is built from", back, rec.Engine.Name)
	}
	// A summary of a run that resolved no engine carries no member at all,
	// which is what the row's own absence is built from.
	at := time.Date(2026, 11, 19, 13, 0, 0, 0, time.UTC)
	bare := NewSummary(&Record{Version: 1, RunID: summaryTestID}, nil, at)
	if bare.Engine != "" || bare.AsRecord().Engine != nil {
		t.Errorf("a summary of a run that resolved no engine carries %q", bare.Engine)
	}
}
