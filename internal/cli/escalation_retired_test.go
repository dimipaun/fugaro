package cli

//fugaro:labels update,settings

import (
	"cmp"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/localcfg"
)

// oldEscalation is every key of the block v0.54.0 writes, and the two retired
// before it.
const oldEscalation = `escalation:
  enabled: true # the owner's note
  merge_rules:
    - A change to docs/ only may merge.
  r2_after_hours: 6
  r2_after_attempts: 4
  r3_after_hours: 18
  critical_path_factor: 0.4
  cost_ceiling: 40
  ready_drafts: false
  r2_coder: strong
  merge_judge: strongest
  modes:
    pro:
      r2_after_hours: 8
      r2_after_attempts: 2
      r3_after_hours: 20
      r2_coder: strong
`

const aroundEscalation = "# a note of the owner's\nissues: { nudge_after_days: 9 }   # kept\n"

// TestEscalationSettingsRetiredByUpdate: one `fugaro update` takes the block
// out of the file and the published copy, says so in one line that names
// landing_policy, and keeps every other byte; the next says nothing. A block a
// teammate's older CLI changed meanwhile is no conflict.
func TestEscalationSettingsRetiredByUpdate(t *testing.T) {
	for name, tc := range map[string]struct {
		agent     bool
		published string // the bucket's block, "" for none
		teammate  string // what an older CLI published since; none is no block
		lostBase  bool
		block     string // the file's block, oldEscalation when empty
		ended     []string
	}{
		"owner":                  {published: oldEscalation},
		"agent session":          {published: oldEscalation, agent: true},
		"never published":        {},
		"changed by a teammate":  {published: oldEscalation, teammate: strings.Replace(oldEscalation, "40", "55", 1)},
		"dropped by a teammate":  {published: oldEscalation, teammate: "none"},
		"no limit set":           {published: oldEscalation, block: "escalation:\n  enabled: true\n  ready_drafts: true\n  cost_ceiling:\n", ended: []string{}},
		"a cost ceiling":         {published: oldEscalation, block: "escalation:\n  cost_ceiling: 40\n", ended: []string{costCeilingLine}},
		"no readied drafts":      {published: oldEscalation, block: "escalation: {ready_drafts: false}\n", ended: []string{readyDraftsLine}},
		"the merge base is gone": {published: oldEscalation, lostBase: true},
	} {
		t.Run(name, func(t *testing.T) {
			p := newPinRig(t)
			p.appendConfig(t, aroundEscalation)
			p.update(t)
			clean, doc := settingsOnly(t, p.cfg), p.published(t)
			put := func(block string) string {
				gen, err := p.bucket.ReplaceIfType(t.Context(), infra.ProjectConfigObject, []byte(doc+block), "application/yaml", p.generation(t), nil)
				if err != nil {
					t.Fatal(err)
				}
				return strconv.FormatInt(gen, 10)
			}
			gen := ""
			if tc.published != "" {
				gen = put(tc.published)
			}
			if tc.teammate != "" {
				put(strings.TrimPrefix(tc.teammate, "none"))
			}
			if tc.lostBase {
				gen = "1"
			}
			if gen != "" {
				setProjectGen(t, p.cfg, gen)
			}
			if err := os.WriteFile(p.cfg, []byte(readFileString(t, p.cfg)+cmp.Or(tc.block, oldEscalation)), 0o600); err != nil {
				t.Fatal(err)
			}
			before := readFileString(t, p.cfg)
			if tc.agent {
				t.Setenv("CLAUDECODE", "1")
			}

			// executeStdin adds the log: what the owner sees is the screen alone.
			out, errOut, err := executeScreen(t, "", "update")
			if err != nil {
				t.Fatalf("fugaro update: %v\n%s%s", err, out, errOut)
			}
			said := out + errOut
			var lines []string
			for _, l := range strings.Split(said, "\n") {
				if strings.Contains(l, "escalation") {
					lines = append(lines, l)
				}
			}
			ended := tc.ended
			if ended == nil {
				ended = []string{costCeilingLine, readyDraftsLine}
			}
			if len(lines) == 0 || !strings.Contains(lines[0], "landing_policy") || !slices.Equal(lines[1:], ended) {
				t.Fatalf("the update says %q, want one line naming landing_policy, then %q", lines, ended)
			}
			for _, l := range lines {
				if len(l) > 140 {
					t.Errorf("%d characters: %s", len(l), l)
				}
			}
			if got := settingsOnly(t, p.cfg); got != clean {
				t.Errorf("the update did not cut exactly the block:\n%s", lineDiff(clean, got))
			}
			if doc := p.published(t); !tc.agent && strings.Contains(doc, "escalation") {
				t.Errorf("the published config keeps the block:\n%s", doc)
			}
			_, name, _ := strings.Cut(strings.TrimSuffix(lines[0], ")"), "(backup ")
			if got := readFileString(t, filepath.Join(filepath.Dir(p.cfg), name)); strings.Join(strings.Fields(got), " ") != strings.Join(strings.Fields(before), " ") {
				// An earlier step may re-indent the block, so the words are compared.
				t.Errorf("the backup it names is not the file before the cut:\n%s", lineDiff(before, got))
			}

			if again := p.update(t); strings.Contains(again, "escalation") {
				t.Errorf("the second update speaks of the block again:\n%s", again)
			}
			if got := settingsOnly(t, p.cfg); got != clean {
				t.Errorf("the second update changed the file:\n%s", lineDiff(clean, got))
			}
		})
	}
}

func (p *pinRig) generation(t *testing.T) int64 {
	t.Helper()
	_, gen, err := p.bucket.Read(t.Context(), infra.ProjectConfigObject)
	if err != nil {
		t.Fatal(err)
	}
	return gen
}

func (p *pinRig) published(t *testing.T) string {
	t.Helper()
	data, _, err := p.bucket.Read(t.Context(), infra.ProjectConfigObject)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

var projectGenLine = regexp.MustCompile(`(?m)^project_config_generation: .*\n`)

// setProjectGen records gen as the generation this machine last published, in
// whichever file of the config holds the record.
func setProjectGen(t *testing.T, cfg, gen string) {
	t.Helper()
	for _, path := range []string{cfg, localcfg.LocalHalfPath(cfg)} {
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		out := projectGenLine.ReplaceAllString(string(data), "project_config_generation: \""+gen+"\"\n")
		if err := os.WriteFile(path, []byte(out), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// settingsOnly is the config file without the record of what was published.
func settingsOnly(t *testing.T, cfg string) string {
	t.Helper()
	return projectGenLine.ReplaceAllString(readFileString(t, cfg), "")
}

// TestEscalationSettingsRetiredStillLoad: before update has run, a command
// reads a file with the block, an edit of another key passes the strict reread
// and keeps the block for update, and the retired keys are no setting.
func TestEscalationSettingsRetiredStillLoad(t *testing.T) {
	_, path := settingsWriteHomeWith(t, oldEscalation)
	if out, errOut, err := execute(t, "settings"); err != nil {
		t.Fatalf("settings: %v\n%s%s", err, out, errOut)
	}
	if out, errOut, err := execute(t, "settings", "set", "issues.nudge_after_days", "9", "--layer", "local"); err != nil {
		t.Fatalf("settings set: %v\n%s%s", err, out, errOut)
	}
	if got := readFileString(t, path); !strings.Contains(got, oldEscalation) || !strings.Contains(got, "nudge_after_days: 9") {
		t.Errorf("the edit lost the block or did not land:\n%s", got)
	}
	if _, _, err := execute(t, "settings", "set", "escalation.enabled", "true", "--layer", "local"); err == nil {
		t.Error("escalation.enabled is still written")
	}
}

// TestEscalationSettingsRetiredPlanOnly: a plan writes nothing and says why.
func TestEscalationSettingsRetiredPlanOnly(t *testing.T) {
	p := newPinRig(t)
	p.update(t)
	p.appendConfig(t, oldEscalation)
	before := readFileString(t, p.cfg)
	backups, _ := filepath.Glob(p.cfg + ".bak-*")

	out, errOut, err := executeStdin(t, "", "update", "--plan-only")
	if err != nil {
		t.Fatalf("update --plan-only: %v\n%s%s", err, out, errOut)
	}
	if !strings.Contains(out+errOut, fmt.Sprintf(escalationWarn, "--plan-only writes nothing")) {
		t.Errorf("the plan does not say the block stays:\n%s%s", out, errOut)
	}
	if got := readFileString(t, p.cfg); got != before {
		t.Errorf("--plan-only changed the file:\n%s", lineDiff(before, got))
	}
	if now, _ := filepath.Glob(p.cfg + ".bak-*"); !slices.Equal(now, backups) {
		t.Errorf("--plan-only wrote a backup: %q", now)
	}
}

// TestEscalationSettingsRetiredPublishKeepsTheFile: a publish before update
// sends the block nowhere and leaves it in this machine's file.
func TestEscalationSettingsRetiredPublishKeepsTheFile(t *testing.T) {
	r := bytesRig(t, projProjectKeys+oldEscalation)
	r.mustPublish()
	if obj, _ := r.object(); strings.Contains(string(obj), "escalation") {
		t.Errorf("the publish sent the block:\n%s", obj)
	}
	block := projectKeyNodes(r.projectBytes())[localcfg.RetiredEscalationKey]
	if len(endedEscalationLimits(block)) != 2 {
		t.Errorf("the publish took the block out of the file:\n%s", r.projectBytes())
	}
}

// TestEscalationSettingsRetiredAliasReason: a block another key aliases stays,
// with the reason in one plain line.
func TestEscalationSettingsRetiredAliasReason(t *testing.T) {
	p := newPinRig(t)
	p.update(t)
	p.appendConfig(t, "escalation: {r3_after_hours: &n 9}\nissues: {nudge_after_days: *n}\n")
	said := p.update(t)
	want := fmt.Sprintf(escalationWarn, "another key uses a YAML alias into it")
	if !strings.Contains(said, want) || len(want) > 140 {
		t.Errorf("the update does not say %q:\n%s", want, said)
	}
}

// TestEscalationSettingsRetiredCommand: every old spelling reads one line.
func TestEscalationSettingsRetiredCommand(t *testing.T) {
	for _, args := range [][]string{{"escalation"}, {"escalation", "ls", "--json"}, {"escalation", "show", "wi-1", "--name", "night"}} {
		out, errOut, err := execute(t, args...)
		if err == nil || ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "fugaro orchestrator health") || len(err.Error()) > 140 {
			t.Errorf("%v: %v\n%s%s", args, err, out, errOut)
		}
	}
}
