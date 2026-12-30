package cli

//fugaro:labels project

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/agentenv"
	"github.com/dimipaun/fugaro/internal/localcfg"
)

// projectJobShapeComment is the line above the fixture's job_shapes block: a write
// rewrites the keys it changes and keeps every comment and every other byte of
// the file, and this is the one that says so.
const projectJobShapeComment = "# the two job shapes this project deploys"

// projectJobShapeExtra is the fixture's job_shapes block, in the block style every
// list this program writes is spelled in: yamledit refuses to splice into a
// flow sequence, so a fixture written the other way could not be edited at all.
const projectJobShapeExtra = `
` + projectJobShapeComment + `
job_shapes:
  standard:
    provider: github
    cpu: 2
    memory: 4Gi
  svc:
    provider: github
    cpu: 4
    memory: 8Gi
`

// projectJobShapeLocal is the config a write left behind, read back the way the
// publisher reads it: the strict loader, which is the file's own reader.
func projectJobShapeLocal(t *testing.T, path string) *localcfg.Config {
	t.Helper()
	lc, err := localcfg.Parse([]byte(readFileString(t, path)))
	if err != nil {
		t.Fatalf("%s does not read back: %v", path, err)
	}
	return lc
}

// TestProjectJobShapeAddWritesAJobProfile: S9's red step and its first form. A
// job shape that does not exist yet is written from the four flags, and the file
// it lands in reads back as a config whose job shape is the one that was asked
// for.
func TestProjectJobShapeAddWritesAJobProfile(t *testing.T) {
	_, path := modelsWriteHomeWith(t, "")
	out, _, err := execute(t, "project", "job-shape", "add", "standard",
		"--cpu", "2", "--memory", "4Gi")
	if err != nil {
		t.Fatalf("project job-shape add: %v\n%s", err, out)
	}
	pr, ok := projectJobShapeLocal(t, path).JobShapes["standard"]
	if !ok {
		t.Fatalf("the write left no standard profile:\n%s", readFileString(t, path))
	}
	if pr.CPU != 2 || pr.Memory != "4Gi" {
		t.Errorf("profiles.standard = %+v", pr)
	}
	if !strings.Contains(out, "next: fugaro update") {
		t.Errorf("the write does not hand off to the one command:\n%s", out)
	}
}

// TestProjectJobShapeSetChangesOneKey: one key of one job shape is rewritten, the
// other job shape and the comment above the block are left exactly as they were,
// and a retired key is refused (job-model P5).
func TestProjectJobShapeSetChangesOneKey(t *testing.T) {
	_, path := modelsWriteHomeWith(t, projectJobShapeExtra)
	out, _, err := execute(t, "project", "job-shape", "set", "svc", "cpu", "8")
	if err != nil {
		t.Fatalf("project job-shape set: %v\n%s", err, out)
	}
	lc := projectJobShapeLocal(t, path)
	if got := lc.JobShapes["svc"].CPU; got != 8 {
		t.Errorf("profiles.svc.cpu = %d, want 8", got)
	}
	if data := readFileString(t, path); !strings.Contains(data, projectJobShapeComment) {
		t.Errorf("the comment above the block did not survive the edit:\n%s", data)
	}

	if _, _, err := execute(t, "project", "job-shape", "set", "svc", "secrets", "deploy-key"); err == nil {
		t.Error("a retired profile key was written")
	}
}

// TestProjectJobShapeRmRefusesWhileAWorkflowUsesIt: the job_shapes block is what
// the published policy carries, and a workflow whose job shape the policy does
// not define has every run refused at start (projectpolicy.JobShapeFor). The
// removal is refused while a workflow this machine can read selects the
// job shape, and it lands once nothing does.
func TestProjectJobShapeRmRefusesWhileAWorkflowUsesIt(t *testing.T) {
	home, path := modelsWriteHomeWith(t, projectJobShapeExtra)
	enrollRepo(t, "aurora", "owner/repo-a")
	dir := settingsCheckout(t, home, "owner/repo-a", settingsRepoYAML("    job_shape: svc\n"))
	before := readFileString(t, path)

	_, _, err := execute(t, "project", "job-shape", "rm", "svc")
	if err == nil {
		t.Fatal("the removal of a profile a workflow selects was not refused")
	}
	for _, want := range []string{"owner/repo-a", "web", "svc"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not name %q, so nobody can find the workflow to change: %v", want, err)
		}
	}
	if after := readFileString(t, path); after != before {
		t.Errorf("a refused removal changed the file:\n%s", after)
	}

	// The same checkout, with the workflow selecting nothing: the job shape is
	// then nothing any run reads, and it goes.
	repo := settingsRepoYAML("")
	if err := os.WriteFile(filepath.Join(dir, "fugaro.yaml"), []byte(repo), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := execute(t, "project", "job-shape", "rm", "svc"); err != nil {
		t.Fatalf("removing a profile no workflow selects: %v", err)
	}
	if _, still := projectJobShapeLocal(t, path).JobShapes["svc"]; still {
		t.Errorf("the removal left profiles.svc behind:\n%s", readFileString(t, path))
	}
	if _, kept := projectJobShapeLocal(t, path).JobShapes["standard"]; !kept {
		t.Errorf("the removal took another profile with it:\n%s", readFileString(t, path))
	}
}

// TestProjectJobShapeLsListsTheProfiles: the read. Every job shape of the config
// is listed with the job it maps to, `show` prints one of them, and --json
// carries the same job shapes as the text form.
func TestProjectJobShapeLsListsTheProfiles(t *testing.T) {
	_, _ = modelsWriteHomeWith(t, projectJobShapeExtra)
	out, _, err := execute(t, "project", "job-shape", "ls")
	if err != nil {
		t.Fatalf("project job-shape ls: %v\n%s", err, out)
	}
	for _, want := range []string{
		"job shape standard: cpu 2, memory 4Gi",
		"job shape svc: cpu 4, memory 8Gi",
		"job shape svc jobs: one job per (job shape, catalog entry): (svc, <entry>)",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("the read does not print %q:\n%s", want, out)
		}
	}

	one, _, err := execute(t, "project", "job-shape", "show", "svc")
	if err != nil {
		t.Fatalf("project job-shape show: %v\n%s", err, one)
	}
	if !strings.Contains(one, "job shape svc:") || strings.Contains(one, "job shape standard:") {
		t.Errorf("show svc does not print exactly that profile:\n%s", one)
	}

	raw, _, err := execute(t, "project", "job-shape", "ls", "--json")
	if err != nil {
		t.Fatalf("project job-shape ls --json: %v\n%s", err, raw)
	}
	var doc struct {
		Path      string `json:"path"`
		JobShapes []struct {
			Name     string `json:"name"`
			Provider string `json:"provider"`
			CPU      int    `json:"cpu"`
			Memory   string `json:"memory"`
			Jobs     string `json:"jobs"`
		} `json:"job_shapes"`
	}
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		t.Fatalf("--json is not a document this read defines: %v\n%s", err, raw)
	}
	if len(doc.JobShapes) != 2 || doc.JobShapes[0].Name != "standard" || doc.JobShapes[1].Name != "svc" {
		t.Fatalf("--json carries %+v, want both job shapes in name order", doc.JobShapes)
	}
	if doc.JobShapes[1].CPU != 4 || doc.JobShapes[1].Memory != "8Gi" {
		t.Errorf("--json's svc profile = %+v, want the values the file carries", doc.JobShapes[1])
	}
}

// TestProjectJobShapeRefusesInAnAgentSession: this file is the machine's own
// dotfile, outside every repository, so a coding agent's session writes nothing
// here whatever --yes says (SD9). The read is not refused: a session that may
// not decide may still look.
func TestProjectJobShapeRefusesInAnAgentSession(t *testing.T) {
	for _, marker := range agentenv.Markers {
		t.Run(marker, func(t *testing.T) {
			_, path := modelsWriteHomeWith(t, projectJobShapeExtra)
			before := readFileString(t, path)
			t.Setenv(marker, "1")

			out, _, err := execute(t, "project", "job-shape", "set", "svc", "cpu", "8")
			if err == nil {
				t.Fatal("the command wrote in a coding agent's session")
			}
			if !strings.Contains(err.Error(), marker) {
				t.Errorf("the refusal does not name %s, so nobody knows which variable to unset: %v", marker, err)
			}
			if !strings.Contains(err.Error(), "fugaro project job-shape") {
				t.Errorf("the refusal does not print the command to run at a terminal: %v", err)
			}
			if !strings.Contains(out, path) || !strings.Contains(out, "  + ") {
				t.Errorf("the refusal does not print the diff it refused:\n%s", out)
			}
			if after := readFileString(t, path); after != before {
				t.Errorf("the file changed in a coding agent's session:\n%s", after)
			}
			if _, _, err := execute(t, "project", "job-shape", "ls"); err != nil {
				t.Errorf("the read was refused in a coding agent's session: %v", err)
			}
		})
	}
}

// TestProjectJobShapePrintsOnlyFugaroUpdateNext: every local edit ends with one
// line, and it is `next: fugaro update` — never a list of steps (spec §1).
func TestProjectJobShapePrintsOnlyFugaroUpdateNext(t *testing.T) {
	_, _ = modelsWriteHomeWith(t, projectJobShapeExtra)
	out, _, err := execute(t, "project", "job-shape", "set", "svc", "cpu", "8")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	next := []string{}
	for _, line := range strings.Split(strings.TrimRight(out, "\n"), "\n") {
		if strings.HasPrefix(line, "next:") {
			next = append(next, line)
		}
	}
	if len(next) != 1 || next[0] != "next: fugaro update" {
		t.Errorf("next lines = %q, want exactly one `next: fugaro update`", next)
	}
}
