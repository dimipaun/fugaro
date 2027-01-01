package cli

//fugaro:labels update,settings

import (
	"os"
	"path/filepath"
	"regexp"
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
	}{
		"owner":                  {published: oldEscalation},
		"agent session":          {published: oldEscalation, agent: true},
		"never published":        {},
		"changed by a teammate":  {published: oldEscalation, teammate: strings.Replace(oldEscalation, "40", "55", 1)},
		"dropped by a teammate":  {published: oldEscalation, teammate: "none"},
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
			if err := os.WriteFile(p.cfg, []byte(readFileString(t, p.cfg)+oldEscalation), 0o600); err != nil {
				t.Fatal(err)
			}
			if tc.agent {
				t.Setenv("CLAUDECODE", "1")
			}

			said := p.update(t)
			var lines []string
			for _, l := range strings.Split(said, "\n") {
				if strings.Contains(l, "escalation") {
					lines = append(lines, l)
				}
			}
			if len(lines) != 1 || !strings.Contains(lines[0], "landing_policy") || len(lines[0]) > 140 {
				t.Errorf("the update says %q, want one short line naming landing_policy", lines)
			}
			if got := settingsOnly(t, p.cfg); got != clean {
				t.Errorf("the update did not cut exactly the block:\n%s", lineDiff(clean, got))
			}
			if doc := p.published(t); !tc.agent && strings.Contains(doc, "escalation") {
				t.Errorf("the published config keeps the block:\n%s", doc)
			}
			if backups, _ := filepath.Glob(p.cfg + ".bak-*"); len(backups) == 0 {
				t.Error("no backup of the file it changed")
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

// TestEscalationSettingsRetiredCommand: every old spelling reads one line.
func TestEscalationSettingsRetiredCommand(t *testing.T) {
	for _, args := range [][]string{{"escalation"}, {"escalation", "ls", "--json"}, {"escalation", "show", "wi-1", "--name", "night"}} {
		out, errOut, err := execute(t, args...)
		if err == nil || ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "fugaro orchestrator health") || len(err.Error()) > 140 {
			t.Errorf("%v: %v\n%s%s", args, err, out, errOut)
		}
	}
}
