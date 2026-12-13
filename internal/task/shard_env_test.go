package task

// shard_env_test.go is T14 (docs/test-shards/spec.md §2, reconciliation R6):
// the launch's variables for a sharded workflow's test (fugaro run --env) are
// a task field, a name→value map. It is additive — a task that names no
// variable writes no key — and a name no shard could name is refused where it
// is written rather than at bootstrap.

import (
	"encoding/json"
	"strings"
	"testing"
)

// TestTaskShardEnvRoundTrip: the map survives the wire, and a task that names
// no variable is byte-identical to what the release before this field wrote.
func TestTaskShardEnvRoundTrip(t *testing.T) {
	s := &Spec{Version: 1, RunID: "20261213-120000-abcd", Repo: "acme/app", Ref: "main",
		Task: "x", ShardEnv: map[string]string{"RUN_E2E": "1", "LIVE": "yes"}}
	if err := s.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	data, err := s.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	env, ok := doc["shard_env"].(map[string]any)
	if !ok {
		t.Fatalf("wire carries no shard_env map: %s", data)
	}
	if env["RUN_E2E"] != "1" || env["LIVE"] != "yes" {
		t.Fatalf("wire shard_env = %v", env)
	}
	got, err := Parse(data)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if len(got.ShardEnv) != 2 || got.ShardEnv["RUN_E2E"] != "1" || got.ShardEnv["LIVE"] != "yes" {
		t.Fatalf("round trip = %v", got.ShardEnv)
	}

	plain := &Spec{Version: 1, RunID: "20261213-120000-abcd", Repo: "acme/app", Ref: "main", Task: "x"}
	b, err := plain.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "shard_env") {
		t.Fatalf("a task naming no variable carries a key:\n%s", b)
	}
}

// TestTaskShardEnvValidate: each name is an upper-case variable name outside
// the reserved set (config.ShardEnvReserved, D3973 as amended), and a review
// job carries none, since it runs no verify of its own.
func TestTaskShardEnvValidate(t *testing.T) {
	for _, tc := range []struct {
		name string
		mut  func(*Spec)
		want string
	}{
		{"a valid name", func(s *Spec) { s.ShardEnv = map[string]string{"RUN_E2E": "1"} }, ""},
		{"a lower-case name", func(s *Spec) { s.ShardEnv = map[string]string{"run_e2e": "1"} }, "upper-case"},
		{"a name starting with a digit", func(s *Spec) { s.ShardEnv = map[string]string{"1RUN": "1"} }, "upper-case"},
		{"a name with a dash", func(s *Spec) { s.ShardEnv = map[string]string{"RUN-E2E": "1"} }, "upper-case"},
		{"an empty name", func(s *Spec) { s.ShardEnv = map[string]string{"": "1"} }, "upper-case"},
		{"a reserved name", func(s *Spec) { s.ShardEnv = map[string]string{"PATH": "/x"} }, "reserved"},
		{"a reserved family", func(s *Spec) { s.ShardEnv = map[string]string{"FUGARO_DEBUG": "1"} }, "reserved"},
		{"another reserved name", func(s *Spec) { s.ShardEnv = map[string]string{"GOFLAGS": "-run=^$"} }, "reserved"},
		{"on a review job", func(s *Spec) {
			s.ReviewPRs, s.ShardEnv = []int{7}, map[string]string{"RUN_E2E": "1"}
		}, "review"},
		{"an empty map on a review job", func(s *Spec) {
			s.ReviewPRs, s.ShardEnv = []int{7}, map[string]string{}
		}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := &Spec{Version: 1, RunID: "20261213-120000-abcd", Repo: "acme/app", Ref: "main", Task: "x"}
			tc.mut(s)
			err := s.Validate()
			switch {
			case tc.want == "" && err != nil:
				t.Fatalf("Validate = %v, want ok", err)
			case tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)):
				t.Fatalf("Validate = %v, want %q", err, tc.want)
			}
		})
	}
}
