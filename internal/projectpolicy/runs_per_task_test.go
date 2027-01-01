package projectpolicy

import (
	"encoding/json"
	"maps"
	"strconv"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func runsNode(raw string) []byte {
	return []byte(`{"version":` + strconv.Itoa(Version) + `,"budget":{"mode":"observe"},"orchestrator_runs_per_task":` + raw + `}`)
}

// A value this release cannot use is the default, never no limit, and never
// refuses the node.
func TestRunsPerTaskDecode(t *testing.T) {
	for raw, want := range map[string]RunsPerTask{
		`1`: 1, `50`: 50, `51`: 5, `0`: 5, `-1`: 5, `2.5`: 5, `"3"`: 5, `"unlimited"`: 5, `null`: 5, `{"a":1}`: 5, `99999999999999999999`: 5,
	} {
		for name, decode := range map[string]func([]byte) (*Policy, bool, error){"reader": Decode, "writer": DecodeStrict} {
			p, _, err := decode(runsNode(raw))
			if err != nil {
				t.Fatalf("%s %s: %v", name, raw, err)
			}
			if len(p.UnknownKeys) != 0 || p.RunsPerTask.Effective() != want {
				t.Errorf("%s %s: %v %d, want %d", name, raw, p.UnknownKeys, p.RunsPerTask.Effective(), want)
			}
		}
	}
	p, _, err := Decode(runsNode(`60`))
	if err != nil {
		t.Fatal(err)
	}
	if b, err := json.Marshal(p); err != nil || !strings.Contains(string(b), `"orchestrator_runs_per_task":60`) {
		t.Errorf("a newer release's value is not written back: %v\n%s", err, b)
	}
}

// The reader of the release before the key ignores it.
func TestRunsPerTaskOldReaderIgnores(t *testing.T) {
	keys := maps.Clone(KnownTopLevelKeys)
	delete(keys, "orchestrator_runs_per_task")
	p, _, err := decodeWithKeys(runsNode(`7`), keys)
	if err != nil || len(p.UnknownKeys) != 1 || p.RunsPerTask != 0 {
		t.Fatalf("p=%+v err=%v", p, err)
	}
}

func TestRunsPerTaskWritten(t *testing.T) {
	for raw, ok := range map[string]bool{"1": true, "50": true, "0": false, "-2": false, "51": false, "2.5": false, "3.0": false, `"3"`: false, "many": false, "99999999999999999999": false} {
		var n RunsPerTask
		if err := yaml.Unmarshal([]byte(raw), &n); (err == nil) != ok {
			t.Errorf("%s: %v", raw, err)
		}
	}
}

func TestUnsetIsTheDefaultWhenRaisingRuns(t *testing.T) {
	for _, tc := range []struct {
		n, o RunsPerTask
		want bool
	}{{0, 5, false}, {5, 0, false}, {6, 0, true}, {0, 4, true}, {4, 0, false}, {-1, 5, false}, {3, 2, true}} {
		if got := tc.n.Looser(tc.o); got != tc.want {
			t.Errorf("%d looser than %d = %v", tc.n, tc.o, got)
		}
	}
}
