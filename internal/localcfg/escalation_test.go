package localcfg

import (
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/escalation"
	"github.com/dimipaun/fugaro/internal/rigor"
)

// problemText is a problem list as one string, so a test can ask whether a
// refusal names the field rather than merely counting the problems.
func problemText(ps []config.Problem) string {
	parts := make([]string, 0, len(ps))
	for _, p := range ps {
		parts = append(parts, p.String())
	}
	return strings.Join(parts, "; ")
}

// escalationBlock is the ladder's block written out whole: every key the local
// file may hold, one scalar and one mode's own member among them.
const escalationBlock = `escalation:
  r2_after_hours: 6
  r2_after_attempts: 4
  r3_after_hours: 18
  critical_path_factor: 0.4
  cost_ceiling: 40
  modes:
    pro:
      r2_after_hours: 8
`

// TestEscalationKeysDefaultsPerMode: the file states thresholds per rigor mode,
// and the table a run gets is the shipped one (escalation.DefaultThresholds)
// with this file's keys laid over it — a scalar over every mode, a mode's own
// member over that mode alone. The two directions are what the keys are for: a
// person raises or lowers the ladder for the whole project, or for the one
// rigor mode whose work is the one stalling.
func TestEscalationKeysDefaultsPerMode(t *testing.T) {
	c, err := Parse([]byte(sample))
	if err != nil {
		t.Fatal(err)
	}
	want := escalation.DefaultThresholds()
	got := c.EscalationThresholds()
	if got.CriticalPathFactor != DefaultEscalationCriticalPathFactor || got.CriticalPathFactor != want.CriticalPathFactor {
		t.Errorf("critical_path_factor = %v for a file that sets none, want the default %v", got.CriticalPathFactor, DefaultEscalationCriticalPathFactor)
	}
	if got.CostCeiling != 0 || want.CostCeiling != 0 {
		t.Errorf("cost_ceiling = %v for a file that sets none, want the 0 that means no ceiling", got.CostCeiling)
	}
	for _, mode := range rigor.Rigors {
		if got.Rows[mode] != want.Rows[mode] {
			t.Errorf("%s: row = %+v, want the shipped %+v", mode, got.Rows[mode], want.Rows[mode])
		}
	}
	// The builder hands out a fresh table, so a config that overrides a row
	// cannot reach the next caller's copy of the shipped one.
	if escalation.DefaultThresholds().Rows[rigor.POC].R2Hours != 3 {
		t.Error("the shipped table moved: EscalationThresholds edited the package's own rows")
	}

	lc, err := Parse([]byte(sample + escalationBlock))
	if err != nil {
		t.Fatal(err)
	}
	th := lc.EscalationThresholds()
	if th.CriticalPathFactor != 0.4 {
		t.Errorf("critical_path_factor = %v, want the written 0.4", th.CriticalPathFactor)
	}
	if th.CostCeiling != 40 {
		t.Errorf("cost_ceiling = %v, want the written 40", th.CostCeiling)
	}
	for _, mode := range rigor.Rigors {
		row := th.Rows[mode]
		// Pro is the mode whose own members the block overrides; every other
		// mode reads the block's scalars.
		wantHours := 6.0
		if mode == rigor.Pro {
			wantHours = 8
		}
		if row.RunsBeforeR2 != 4 || row.R2Hours != wantHours || row.CeilingHours != 18 {
			t.Errorf("%s: %+v, want the block's scalars over every mode, and pro's own member over them (4 runs, %v h before rung 2, 18 h ceiling)", mode, row, wantHours)
		}
	}
	pro := th.Rows[rigor.Pro]
	// What a mode does at its ceiling is not a threshold a file states: it is
	// who is told and who must approve, and the shipped row keeps it.
	if pro.AtCeiling != escalation.CeilingAutoMergeNotify {
		t.Errorf("pro: AtCeiling = %q, and the block states no such key", pro.AtCeiling)
	}
}

// TestEscalationReadyDraftsDefaultsOn: the owner ruled the key on by default
// (D2046), so a file that says nothing readies drafts and a written false is
// the only way it is off.
func TestEscalationReadyDraftsDefaultsOn(t *testing.T) {
	if !DefaultEscalationReadyDrafts {
		t.Error("the default is off, and the owner ruled the readiness authority on by default")
	}
	c, err := Parse([]byte(sample))
	if err != nil {
		t.Fatal(err)
	}
	if !c.EscalationReadyDrafts() {
		t.Error("ready_drafts is off for a file that sets the block nowhere")
	}
	for _, tc := range []struct {
		doc  string
		want bool
	}{
		{sample + "escalation:\n  ready_drafts: true\n", true},
		{sample + "escalation:\n  ready_drafts: false\n", false},
	} {
		lc, err := Parse([]byte(tc.doc))
		if err != nil {
			t.Fatalf("%q is refused: %v", tc.doc, err)
		}
		if got := lc.EscalationReadyDrafts(); got != tc.want {
			t.Errorf("ready_drafts = %v, want %v", got, tc.want)
		}
	}
}

// TestEscalationKeysRefuseUnreadableValues: every key is held to the range the
// decision reads (G5). A threshold nothing can compare and a scale of zero
// are refused where the file is loaded, so the
// daemon never meets a figure it has to guess at.
func TestEscalationKeysRefuseUnreadableValues(t *testing.T) {
	for _, tc := range []struct{ key, value, want string }{
		{"r2_after_hours", "-1", "r2_after_hours"},
		{"r2_after_attempts", "-1", "r2_after_attempts"},
		{"r3_after_hours", "0", "r3_after_hours"},
		{"critical_path_factor", "0", "critical_path_factor"},
		{"critical_path_factor", "1.5", "critical_path_factor"},
		{"cost_ceiling", "0", "cost_ceiling"},
		{"cost_ceiling", "-5", "cost_ceiling"},
	} {
		doc := sample + "escalation:\n  " + tc.key + ": " + tc.value + "\n"
		_, err := Parse([]byte(doc))
		if err == nil {
			t.Errorf("escalation.%s: %s is accepted", tc.key, tc.value)
			continue
		}
		if !strings.Contains(err.Error(), tc.want) {
			t.Errorf("escalation.%s: %s is refused with %q, which does not name the key", tc.key, tc.value, err)
		}
	}
	// A mode's own member is held to the same ranges, and the mode itself to
	// the vocabulary rigor.Parse owns.
	for _, tc := range []struct{ key, value, want string }{
		{"modes.poc.r2_after_hours", "-2", "modes.poc.r2_after_hours"},
		{"modes.fast.r2_after_hours", "1", "fast"},
	} {
		doc := sample + "escalation:\n  " + tc.key + ": " + tc.value + "\n"
		_, err := Parse([]byte(doc))
		if err == nil {
			t.Errorf("escalation.%s: %s is accepted", tc.key, tc.value)
			continue
		}
		if !strings.Contains(err.Error(), tc.want) {
			t.Errorf("escalation.%s: %s is refused with %q, which does not name %s", tc.key, tc.value, err, tc.want)
		}
	}
}

// TestEscalationKeysRefusedInRepo: a repository's `fugaro.yaml` is a reviewed
// file a run pushes, so the ladder's thresholds — who may merge, and at what
// cost — are refused there (G3, D2032): the strict decoder refuses the block
// by name, no config.Scopes key spells it, and the local file is the only
// store the same lines are read from.
func TestEscalationKeysRefusedInRepo(t *testing.T) {
	// escalationRepoHead is the smallest `fugaro.yaml` config.Parse accepts, so
	// the only problem the documents below can carry is the block itself: a
	// head with a problem of its own would make this test pass whatever the
	// decoder does with the key.
	const escalationRepoHead = "version: 1\nproject: acme\ngit: { provider: github }\n" +
		"workflows:\n  web:\n    commands: { test: go test ./..., build: go build ./... }\n"
	if _, ps := config.Parse([]byte(escalationRepoHead)); len(ps) > 0 {
		t.Fatalf("the head this test is built on is refused: %v", ps)
	}
	for _, doc := range []string{
		escalationRepoHead + "escalation:\n  r2_after_hours: 6\n",
		escalationRepoHead + "escalation:\n  ready_drafts: true\n",
		escalationRepoHead + "escalation:\n  merge_judge: strongest\n",
	} {
		_, ps := config.Parse([]byte(doc))
		if !strings.Contains(problemText(ps), "escalation") {
			t.Errorf("a repository's fugaro.yaml does not refuse the block by name (%v):\n%s", ps, doc)
		}
	}
	for _, s := range config.Scopes {
		if s.Key == "escalation" || strings.HasPrefix(s.Key, "escalation.") {
			t.Errorf("%s: config.Scopes carries the key, so a repository could state it in its own file", s.Key)
		}
	}
	if _, err := Parse([]byte(sample + "escalation:\n  r2_after_hours: 6\n")); err != nil {
		t.Errorf("the local config refuses the keys it is the only store of: %v", err)
	}
}

// TestEscalationKeysRefusedInProjectLayer: the project layer is the file
// `fugaro config publish` carries and every run of the project reads, so a
// block that decides when a run may merge itself is refused there too (G3):
// the layer's own strict parsers refuse it by name, the published shared file
// never holds it, and the receiver that published it keeps its own copy.
func TestEscalationKeysRefusedInProjectLayer(t *testing.T) {
	// The same guard as the repository's: a head the layer parser accepts, so
	// the block is the only problem the documents below can carry.
	const escalationLayerHead = "version: 1\nproject: acme\ngcp_project: acme-1\n"
	if _, ps := config.ParseProjectRepos([]byte(escalationLayerHead), config.ReposAnchor{}); len(ps) > 0 {
		t.Fatalf("the head this test is built on is refused: %v", ps)
	}
	for _, doc := range []string{
		escalationLayerHead + "escalation:\n  r2_after_hours: 6\n",
		escalationLayerHead + "defaults:\n  escalation:\n    ready_drafts: true\n",
		escalationLayerHead + "templates:\n  web:\n    escalation:\n      r2_coder: strongest\n",
	} {
		_, ps := config.ParseProjectRepos([]byte(doc), config.ReposAnchor{})
		if !strings.Contains(problemText(ps), "escalation") {
			t.Errorf("the project layer does not refuse the block by name (%v):\n%s", ps, doc)
		}
	}
	lc, err := Parse([]byte(sample + escalationBlock))
	if err != nil {
		t.Fatal(err)
	}
	if lc.Escalation == nil {
		t.Fatal("the fixture records no block to drop")
	}
	out, err := lc.Shared().Marshal()
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"escalation", "r2_after_hours", "ready_drafts", "merge_judge"} {
		if strings.Contains(string(out), forbidden) {
			t.Errorf("the published shared file carries %q:\n%s", forbidden, out)
		}
	}
	if _, err := Parse(out); err != nil {
		t.Errorf("the published file does not read back: %v", err)
	}
	if got := lc.EscalationThresholds().CostCeiling; got != 40 {
		t.Errorf("Shared cleared the receiver's own block: cost_ceiling = %v, want the written 40", got)
	}
}

func TestEscalationEnabledDefaultsOff(t *testing.T) {
	for _, tc := range []struct {
		doc  string
		want bool
	}{
		{sample, false},
		{sample + "escalation:\n  r2_after_hours: 6\n", false},
		{sample + "escalation:\n  enabled: true\n", true},
		{sample + "escalation:\n  enabled: false\n", false},
	} {
		c, err := Parse([]byte(tc.doc))
		if err != nil {
			t.Fatal(err)
		}
		if got := c.EscalationEnabled(); got != tc.want {
			t.Errorf("enabled = %v, want %v:\n%s", got, tc.want, tc.doc)
		}
	}
}

func TestEscalationMergeRulesAreHeldToTheRepositoryBounds(t *testing.T) {
	c, err := Parse([]byte(sample + "escalation:\n  merge_rules:\n    - Docs may merge.\n"))
	if err != nil || len(c.EscalationMergeRules()) != 1 {
		t.Fatalf("%v, %v", err, c)
	}
	for _, bad := range []string{`[]`, `[" "]`, `["a\nb"]`} {
		if _, err := Parse([]byte(sample + "escalation:\n  merge_rules: " + bad + "\n")); err == nil || !strings.Contains(err.Error(), "escalation.merge_rules") {
			t.Errorf("%s: err = %v", bad, err)
		}
	}
}
