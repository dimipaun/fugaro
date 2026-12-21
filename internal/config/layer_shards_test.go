package config

import (
	"strings"
	"testing"
)

// layer_shards_test.go is T2's tests (docs/test-shards/implementation-plan.md):
// the project layer's own version 2, where a profile's commands.test takes the
// shard form a version-2 fugaro.yaml takes (R1), with the same rules (R2). The
// layer has its own version rule, judged on each file's own tree (F9).

// layerShardsV2 is a version-2 layer whose svc profile's test is a list of
// shards: one always, one gated on a changed path and a launcher variable.
const layerShardsV2 = `version: 2
project: acme
gcp_project: acme-fugaro
profiles:
  svc:
    commands:
      build: [make]
      test:
        - name: unit
          run: [make test]
        - name: e2e
          when:
            changed: ["src/**"]
            env: [RUN_E2E]
          run: [make e2e]
`

// TestLayerProfileShards: a version-2 layer profile's commands.test takes the
// shard form with the same rules (R1, R2) — the shards decode into Shards, the
// joined fallback string is set beside them, and a shard off the rules is
// refused at the profile's own path.
func TestLayerProfileShards(t *testing.T) {
	l := mustLayer(t, layerShardsV2)
	c := l.Profiles["svc"].Commands
	if len(c.Shards) != 2 || c.Shards[0].Name != "unit" || c.Shards[1].Name != "e2e" {
		t.Fatalf("shards = %+v, want the two the profile wrote", c.Shards)
	}
	if c.Test != joinShards(c.Shards) {
		t.Errorf("test = %q, want the shards' fallback join", c.Test)
	}
	if sch := compileABSchema(t, "project-repos.schema.json"); !abSchemaAccepts(t, sch, layerShardsV2) {
		t.Error("project-repos.schema.json refuses the shard form the decoder accepts")
	}
	got := layerProblems(t, `version: 2
project: acme
gcp_project: acme-fugaro
profiles:
  svc:
    commands:
      build: [make]
      test:
        - name: e2e
          when:
            env: [GOFLAGS]
          run: [make e2e]
`)
	for _, want := range []string{"profiles.svc.commands.test[0].when.env[0]", "reserved"} {
		if !strings.Contains(got, want) {
			t.Errorf("problems %q, want one containing %q", got, want)
		}
	}
}

// TestLayerV1RefusesShards: a version-1 layer refuses a profile's shard list,
// naming the version that reads it.
func TestLayerV1RefusesShards(t *testing.T) {
	const text = `version: 1
project: acme
gcp_project: acme-fugaro
profiles:
  svc:
    commands:
      build: make
      test:
        - name: unit
          run: [make test]
`
	got := layerProblems(t, text)
	if !strings.Contains(got, "profiles.svc.commands.test") || !strings.Contains(got, "version: 2") {
		t.Errorf("problems %q, want the shard list refused naming version 2", got)
	}
	if sch := compileABSchema(t, "project-repos.schema.json"); abSchemaAccepts(t, sch, text) {
		t.Error("project-repos.schema.json accepts a shard list at version 1")
	}
}

// TestLayerProfileShardsResolve: a workflow that inherits a sharded profile
// resolves, its test the profile's shards (R1).
func TestLayerProfileShardsResolve(t *testing.T) {
	l := mustLayer(t, layerShardsV2)
	repo := `version: 2
project: acme
gcp_project: acme-fugaro
git: { provider: github }
workflows:
  server:
    profile: svc
`
	cfg, _, ps := Resolve([]byte(repo), l)
	if len(ps) > 0 {
		t.Fatalf("the file does not resolve over the sharded profile: %v", ps)
	}
	if got := cfg.Workflows["server"].Commands.Shards; len(got) != 2 || got[0].Name != "unit" {
		t.Errorf("shards = %+v, want the profile's two", got)
	}
}
