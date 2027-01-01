package runstore

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"
)

func nextMoveBrief() MoveBrief {
	both := []EngineStep{EngineSame, EngineHigher}
	return MoveBrief{Offered: []MoveOffer{
		{Move: MoveLand}, {Move: MoveRework, Engines: both}, {Move: MoveRestart, Engines: []EngineStep{EngineHigher}},
		{Move: MoveSplit}, {Move: MoveAskPerson},
	}}
}

func TestNextMoveDecodes(t *testing.T) {
	pieces := `[{"title":"a","brief":"do a\n\tand b"},{"title":"b","brief":"do b"}]`
	for name, answer := range map[string]string{
		"land":    `{"version":1,"move":"land","reason":"fine","follow_ups":["tidy the name"]}`,
		"rework":  `{"version":1,"move":"rework","engine":"same","reason":"bug","blocking_issues":["a.go: nil"],"follow_ups":[],"pieces":[]}`,
		"restart": `{"version":1,"move":"restart","engine":"higher","reason":"wrong design"}`,
		"split":   `{"version":1,"move":"split","reason":"two things","pieces":` + pieces + `}`,
		"person":  `{"version":1,"move":"ask_person","reason":"unsure","blocking_issues":["a licence"]}` + "\n",
	} {
		got, err := DecodeMove([]byte(answer), nextMoveBrief())
		if err != nil {
			t.Errorf("%s: %v", name, err)
		} else if got.Move == "" || got.Reason == "" {
			t.Errorf("%s: decoded to %+v", name, got)
		}
	}
}

func TestNextMoveRefuses(t *testing.T) {
	piece := `{"title":"t","brief":"b"}`
	split := func(pieces ...string) string {
		return `{"version":1,"move":"split","reason":"r","pieces":[` + strings.Join(pieces, ",") + `]}`
	}
	ask := func(rest string) string { return `{"version":1,"move":"ask_person",` + rest + `}` }
	long := func(n int) string { return strings.Repeat("x", n+1) }
	rows := []struct{ name, answer, why string }{
		{"empty", "  ", "empty"},
		{"prose", "land it", "not one JSON object"},
		{"null", "null", "version"},
		{"two values", ask(`"reason":"r"`) + ` {}`, "more than one"},
		{"trailing prose", ask(`"reason":"r"`) + ` ok`, "more than one"},
		{"huge", ask(`"reason":"r"`) + strings.Repeat(" ", MaxMoveAnswerBytes), "bytes"},
		{"unknown member", ask(`"reason":"r","merge":true`), "unknown field"},
		{"version", `{"version":2,"move":"land","reason":"r"}`, "version"},
		{"no move", `{"version":1,"reason":"r"}`, "not offered"},
		{"rebase", `{"version":1,"move":"rebase","reason":"r"}`, "not offered"},
		{"engine on land", `{"version":1,"move":"land","engine":"same","reason":"r"}`, "takes no engine"},
		{"no engine on rework", `{"version":1,"move":"rework","reason":"r"}`, "engine"},
		{"engine not offered", `{"version":1,"move":"restart","engine":"same","reason":"r"}`, "engine"},
		{"no reason", ask(`"reason":" "`), "reason"},
		{"two-line reason", ask(`"reason":"a\nb"`), "reason"},
		{"long reason", ask(`"reason":"` + long(MaxTriageLine) + `"`), "reason"},
		{"bidi reason", ask(`"reason":"a\u202eb"`), "reason"},
		{"escape in reason", ask(`"reason":"a\u001bb"`), "reason"},
		{"blocking on land", `{"version":1,"move":"land","reason":"r","blocking_issues":["b"]}`, "blocking"},
		{"long blocking", ask(`"reason":"r","blocking_issues":["` + long(MaxMoveLine) + `"]`), "blocking"},
		{"many blocking", ask(`"reason":"r","blocking_issues":[` + strings.Repeat(`"b",`, MaxMoveLines) + `"b"]`), "blocking"},
		{"follow-ups on ask", ask(`"reason":"r","follow_ups":["f"]`), "follow-up"},
		{"empty follow-up", `{"version":1,"move":"land","reason":"r","follow_ups":[""]}`, "follow-up"},
		{"two-line follow-up", `{"version":1,"move":"land","reason":"r","follow_ups":["a\nb"]}`, "follow-up"},
		{"pieces on ask", ask(`"reason":"r","pieces":[` + piece + `]`), "pieces"},
		{"one piece", split(piece), "pieces"},
		{"six pieces", split(piece, piece, piece, piece, piece, piece), "pieces"},
		{"no title", split(piece, `{"brief":"b"}`), "title"},
		{"no brief", split(piece, `{"title":"t"}`), "brief"},
		{"long title", split(piece, `{"title":"`+long(MaxMoveTitle)+`","brief":"b"}`), "title"},
		{"long brief", split(piece, `{"title":"t","brief":"`+long(MaxMovePieceBrief)+`"}`), "brief"},
		{"control in brief", split(piece, `{"title":"t","brief":"a\u0000"}`), "brief"},
		{"repeated move", `{"version":1,"move":"ask_person","move":"land","reason":"r"}`, "twice"},
		{"cased move", `{"version":1,"move":"ask_person","MOVE":"land","reason":"r"}`, "exactly"},
		{"long s", `{"ver\u017fion":1,"move":"land","reason":"r"}`, "exactly"},
		{"repeated empty list", ask(`"reason":"r","blocking_issues":["b"],"blocking_issues":[]`), "twice"},
		{"repeated piece member", split(piece, `{"title":"t","brief":"b","brief":"c"}`), "twice"},
		{"cased piece member", split(piece, `{"title":"t","Brief":"b"}`), "exactly"},
		{"zero-width reason", ask(`"reason":"\u200b"`), "reason"},
		{"tag characters", ask(`"reason":"ok\udb40\udc41"`), "reason"},
		{"line separator", ask(`"reason":"a\u2028b"`), "reason"},
		{"paragraph separator", split(piece, `{"title":"t","brief":"a\u2029b"}`), "brief"},
		{"unknown piece member", split(piece, `{"title":"t","brief":"b","engine":"x"}`), "unknown field"},
	}
	for _, r := range rows {
		got, err := DecodeMove([]byte(r.answer), nextMoveBrief())
		switch {
		case err == nil:
			t.Errorf("%s: accepted as %+v", r.name, got)
		case !strings.Contains(err.Error(), r.why):
			t.Errorf("%s: refused with %q, which does not name %q", r.name, err, r.why)
		case got.Move != "":
			t.Errorf("%s: a refused answer still names the move %q", r.name, got.Move)
		case len(err.Error()) > 300:
			t.Errorf("%s: the refusal echoes the answer: %d bytes", r.name, len(err.Error()))
		}
	}
	noLand := nextMoveBrief()
	noLand.Offered = noLand.Offered[1:]
	if got, err := DecodeMove([]byte(`{"version":1,"move":"land","reason":"r"}`), noLand); err == nil || !strings.Contains(err.Error(), "not offered") {
		t.Errorf("an unoffered landing: %+v, %v", got, err)
	}
	if _, err := DecodeMove([]byte(`{"version":1,"move":"`+long(5000)+`","reason":"r"}`), nextMoveBrief()); err == nil || len(err.Error()) > 300 {
		t.Errorf("a huge move word: %v", err)
	}
}

// What the daemon offers by mistake is refused all the same.
func TestNextMoveRefusesABadOffer(t *testing.T) {
	for name, r := range map[string]struct {
		offer  MoveOffer
		answer string
	}{
		"rework with no engines":  {MoveOffer{Move: MoveRework}, `"move":"rework"`},
		"restart with no engines": {MoveOffer{Move: MoveRestart}, `"move":"restart"`},
		"an empty engine":         {MoveOffer{Move: MoveRework, Engines: []EngineStep{""}}, `"move":"rework"`},
		"an unknown engine":       {MoveOffer{Move: MoveRework, Engines: []EngineStep{"x"}}, `"move":"rework","engine":"x"`},
		"an empty move":           {MoveOffer{}, `"move":""`},
		"an unknown move":         {MoveOffer{Move: "merge"}, `"move":"merge"`},
		"rebase":                  {MoveOffer{Move: MoveRebase}, `"move":"rebase"`},
		"retry":                   {MoveOffer{Move: MoveRetry, Engines: []EngineStep{EngineSame}}, `"move":"retry","engine":"same"`},
	} {
		if got, err := DecodeMove([]byte(`{"version":1,"reason":"r",`+r.answer+`}`), MoveBrief{Offered: []MoveOffer{r.offer}}); err == nil {
			t.Errorf("%s: accepted as %+v", name, got)
		}
	}
}

func TestNextMoveBriefSaysWhatItCut(t *testing.T) {
	findings := make([]MoveFinding, MaxMoveFindings+1)
	findings[1] = MoveFinding{Key: strings.Repeat("k", MaxMoveLine+1)}
	findings[0] = MoveFinding{Summary: strings.Repeat("s", MaxMoveLine+1), File: "a.go"}
	in := MoveBrief{Task: MoveTask{Title: "t", Brief: strings.Repeat("é", MaxMoveTask+1)}, Untrusted: MoveUntrusted{
		Findings:    findings,
		LastFailure: MoveText{Text: strings.Repeat("é", MaxMoveFailure+1)},
		Diff:        MoveText{Text: strings.Repeat("é", MaxMoveDiffBytes)},
	}}
	got := NewMoveBrief(in)
	u := got.Untrusted
	if got.Version != MoveVersion || got.Kind != MoveBriefKind {
		t.Errorf("version %d, kind %q", got.Version, got.Kind)
	}
	if !u.FindingsTruncated || len(u.Findings) != MaxMoveFindings || !u.Findings[0].Truncated || utf8.RuneCountInString(u.Findings[0].Summary) != MaxMoveLine {
		t.Errorf("findings: %d, cut %v, first %+v", len(u.Findings), u.FindingsTruncated, u.Findings[0].Truncated)
	}
	if f := u.Findings[1]; !f.Truncated || len(f.Key) != MaxMoveLine {
		t.Error("a finding's key was not cut, or does not say so")
	}
	if !got.Task.Truncated || got.Task.Title != "t" || utf8.RuneCountInString(got.Task.Brief) != MaxMoveTask {
		t.Error("the task was not cut, or does not say so")
	}
	if long := NewMoveBrief(MoveBrief{Task: MoveTask{Title: strings.Repeat("t", MaxMoveTitle+1)}}).Task; !long.Truncated || len(long.Title) != MaxMoveTitle {
		t.Error("the task's title was not cut, or does not say so")
	}
	if !u.LastFailure.Truncated || utf8.RuneCountInString(u.LastFailure.Text) != MaxMoveFailure {
		t.Error("the last failure was not cut, or does not say so")
	}
	if !u.Diff.Truncated || len(u.Diff.Text) > MaxMoveDiffBytes || !utf8.ValidString(u.Diff.Text) {
		t.Error("the diff was not cut on a rune boundary, or does not say so")
	}
	if in.Untrusted.Findings[0].Truncated || len(in.Untrusted.Findings[0].Summary) != MaxMoveLine+1 {
		t.Error("the caller's findings were rewritten")
	}
	whole := NewMoveBrief(MoveBrief{Untrusted: MoveUntrusted{Diff: MoveText{Text: "+x", Truncated: true}}})
	if !whole.Untrusted.Diff.Truncated || whole.Untrusted.LastFailure.Truncated {
		t.Error("a cut the writer reported was lost, or one was invented")
	}
	data, err := json.Marshal(NewMoveBrief(MoveBrief{}))
	if err != nil || strings.Contains(string(data), "null") {
		t.Errorf("an empty brief is %s, %v", data, err)
	}
}

func TestNextMoveNamesAreClosed(t *testing.T) {
	for _, m := range []MoveName{MoveLand, MoveRework, MoveRestart, MoveSplit, MoveAskPerson, MoveRebase, MoveRetry} {
		if !m.Valid() || !slices.Contains(MoveNames, m) {
			t.Errorf("%q is not a move", m)
		}
	}
	if len(MoveNames) != 7 || MoveName("merge").Valid() {
		t.Errorf("the set is %v", MoveNames)
	}
}
