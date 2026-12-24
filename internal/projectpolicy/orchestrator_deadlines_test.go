package projectpolicy

import (
	"encoding/json"
	"math"
	"slices"
	"testing"
	"time"
)

func deadlinesNode(block string) []byte {
	return []byte(`{"version": ` + itoa(Version) + `,"budget": {"mode": "observe"},"orchestrator_deadlines": ` + block + `}`)
}

func TestOrchestratorDeadlinesDefaultsAndWritten(t *testing.T) {
	var none *OrchestratorDeadlines
	if none.ReadyDeadline() != 15*time.Minute || none.RunningDeadline(time.Hour) != 75*time.Minute ||
		none.ReviewDeadline() != 30*time.Minute || none.LandingDeadline() != 15*time.Minute {
		t.Error("an absent block is not the four defaults")
	}
	p, _, err := Decode(deadlinesNode(`{"ready":"1m","running":"2m","review":"3m","landing":"4m"}`))
	if err != nil {
		t.Fatal(err)
	}
	d := p.OrchestratorDeadlines
	if d.ReadyDeadline() != time.Minute || d.RunningDeadline(time.Hour) != time.Hour+2*time.Minute ||
		d.ReviewDeadline() != 3*time.Minute || d.LandingDeadline() != 4*time.Minute {
		t.Errorf("written members were not read: %+v", d)
	}
	if p, _, err := Decode(deadlinesNode(`{}`)); err != nil || p.OrchestratorDeadlines != nil {
		t.Errorf("an empty block is not the absent one: %v %v", p, err)
	}
}

func TestOrchestratorDeadlinesDaysAndOverflow(t *testing.T) {
	p, _, err := Decode(deadlinesNode(`{"review":"1d"}`))
	if err != nil {
		t.Fatal(err)
	}
	if got := p.OrchestratorDeadlines.ReviewDeadline(); got != 24*time.Hour {
		t.Errorf("1d read as %v", got)
	}
	var none *OrchestratorDeadlines
	if got := none.RunningDeadline(math.MaxInt64); got != math.MaxInt64 {
		t.Errorf("the sum overflowed: %v", got)
	}
}

func TestOrchestratorDeadlinesRefusesBadValues(t *testing.T) {
	for _, block := range []string{`{"ready":"soon"}`, `{"review":"0s"}`, `{"landing":"-1m"}`, `{"Ready":"1m"}`, `[]`} {
		if _, _, err := Decode(deadlinesNode(block)); err == nil {
			t.Errorf("%s was read", block)
		}
	}
	later := deadlinesNode(`{"waiting":"1h"}`)
	if _, _, err := Decode(later); err != nil {
		t.Errorf("a later release's member refused the node: %v", err)
	}
	if _, _, err := DecodeStrict(later); err == nil {
		t.Error("a writer accepted a member it does not know")
	}
}

// TestOlderReaderKeepsThePolicyWithDeadlines: a reader without the key lists
// it and reads the rest, so a run in flight at 0.47.0 keeps its policy.
func TestOlderReaderKeepsThePolicyWithDeadlines(t *testing.T) {
	older := map[string]bool{}
	for k := range KnownTopLevelKeys {
		older[k] = k != "orchestrator_deadlines"
	}
	p, ok, err := decodeWithKeys(deadlinesNode(`{"ready":"1m"}`), older)
	if err != nil || !ok {
		t.Fatal(err)
	}
	if !slices.Equal(p.UnknownKeys, []string{"orchestrator_deadlines"}) || p.Budget.Mode != "observe" {
		t.Errorf("unknown keys %v, budget %+v", p.UnknownKeys, p.Budget)
	}
	raw, err := json.Marshal(Policy{Version: Version, OrchestratorDeadlines: &OrchestratorDeadlines{Ready: "1m"}})
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(raw, &doc); err != nil || doc["orchestrator_deadlines"] == nil {
		t.Errorf("the key is not top-level: %s", raw)
	}
}
