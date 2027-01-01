package schemas_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/dimipaun/fugaro/internal/runner"
	"github.com/dimipaun/fugaro/internal/runstore"
)

// The published shape and DecodeMove agree on what is an answer, and the brief
// the daemon builds is a document of the schema.
func TestNextMoveSchemaMatchesTheReader(t *testing.T) {
	sch := compile(t, "next-move.schema.json")
	valid := func(data []byte) bool {
		inst, err := jsonschema.UnmarshalJSON(bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		return sch.Validate(inst) == nil
	}

	var offered []runstore.MoveOffer
	for _, m := range runstore.MoveNames {
		o := runstore.MoveOffer{Move: m}
		if m == runstore.MoveRework {
			o.Engines = []runstore.EngineStep{runstore.EngineSame, runstore.EngineHigher}
		}
		offered = append(offered, o)
	}
	brief := runstore.NewMoveBrief(runstore.MoveBrief{Offered: offered, Untrusted: runstore.MoveUntrusted{
		Findings:    []runstore.MoveFinding{{Key: "k", Summary: strings.Repeat("s", 600), File: "a.go"}},
		LastFailure: runstore.MoveText{Text: strings.Repeat("f", runstore.MaxMoveFailure+1)},
		Diff:        runstore.MoveText{Text: strings.Repeat("d", runstore.MaxMoveDiffBytes+1)},
	}})
	data, err := json.Marshal(brief)
	if err != nil {
		t.Fatal(err)
	}
	if !valid(data) {
		t.Errorf("the schema refuses the brief: %.300s", data)
	}

	answer := func(move, rest string) string {
		return fmt.Sprintf(`{"version":1,"move":%q,"reason":"r"%s}`, move, rest)
	}
	line := func(field string, n, count int) string {
		return `,"` + field + `":[` + strings.Repeat(`"`+strings.Repeat("x", n)+`",`, count-1) + `"x"]`
	}
	pieces := func(n, title, brief int) string {
		p := `{"title":"` + strings.Repeat("t", title) + `","brief":"` + strings.Repeat("b", brief) + `"}`
		return `,"pieces":[` + strings.Repeat(p+",", n-1) + p + `]`
	}
	rows := []struct {
		name, doc string
		ok        bool
	}{
		{"split at the limits", answer("split", pieces(runstore.MaxMovePieces, runstore.MaxMoveTitle, runstore.MaxMovePieceBrief)), true},
		{"follow-ups at the limits", answer("land", line("follow_ups", runstore.MaxMoveLine, runstore.MaxMoveLines)), true},
		{"rework", answer("rework", `,"engine":"higher","blocking_issues":["b"]`), true},
		{"a long follow-up", answer("land", line("follow_ups", runstore.MaxMoveLine+1, 2)), false},
		{"too many follow-ups", answer("land", line("follow_ups", 1, runstore.MaxMoveLines+1)), false},
		{"too many pieces", answer("split", pieces(runstore.MaxMovePieces+1, 1, 1)), false},
		{"too few pieces", answer("split", pieces(runstore.MinMovePieces-1, 1, 1)), false},
		{"a split with none", answer("split", ""), false},
		{"a long title", answer("split", pieces(2, runstore.MaxMoveTitle+1, 1)), false},
		{"a long brief", answer("split", pieces(2, 1, runstore.MaxMovePieceBrief+1)), false},
		{"a long reason", `{"version":1,"move":"land","reason":"` + strings.Repeat("r", runstore.MaxTriageLine+1) + `"}`, false},
		{"an unknown move", answer("merge", ""), false},
		{"an unknown member", answer("land", `,"merge":true`), false},
	}
	for _, r := range rows {
		if got := valid([]byte(r.doc)); got != r.ok {
			t.Errorf("%s: the schema says %v, want %v", r.name, got, r.ok)
		}
		if _, err := runstore.DecodeMove([]byte(r.doc), brief); (err == nil) != r.ok {
			t.Errorf("%s: the reader says %v", r.name, err)
		}
	}
}

// The schema the judge's call carries is the published answer, without the
// if/then that structured output does not take.
func TestNextMoveSchemaIsTheCallsOwn(t *testing.T) {
	raw, err := os.ReadFile("next-move.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Defs map[string]any `json:"$defs"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	var inline func(any) any
	inline = func(v any) any {
		switch x := v.(type) {
		case map[string]any:
			if ref, ok := x["$ref"].(string); ok {
				return inline(doc.Defs[strings.TrimPrefix(ref, "#/$defs/")])
			}
			for k := range x {
				x[k] = inline(x[k])
			}
		case []any:
			for i := range x {
				x[i] = inline(x[i])
			}
		}
		return v
	}
	answer := doc.Defs["answer"].(map[string]any)
	delete(answer, "if")
	delete(answer, "then")
	// stripProse drops every key named title, which is a member of a piece.
	published := inline(answer)
	title := func(v any) any {
		return v.(map[string]any)["properties"].(map[string]any)["pieces"].(map[string]any)["items"].(map[string]any)["properties"].(map[string]any)["title"]
	}
	var call any
	if err := json.Unmarshal([]byte(runner.NextMoveSchema), &call); err != nil {
		t.Fatal(err)
	}
	if got, want := stripProse(call), stripProse(published); !reflect.DeepEqual(got, want) || !reflect.DeepEqual(title(call), title(published)) {
		t.Errorf("the call carries\n%v\nand the document says\n%v", got, want)
	}
}
