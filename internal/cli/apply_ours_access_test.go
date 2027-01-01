package cli

//fugaro:labels sharedcfg,config

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/apply"
	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/configmerge"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
)

const oursAccessKey = "terraform.budget_admins"

// oursAccessMachines is two machines on one list, which A then shortened while B
// added a person to it and changed another key both sides hold.
func oursAccessMachines(t *testing.T) (a, b *cfgMachine) {
	t.Helper()
	a, b = newCfgMachines(t)
	a.setBlock("terraform", accessYAML(oursAccessKey, "kept", "gone"))
	a.mustPublish()
	if out, err := b.run("config", "pull"); err != nil {
		t.Fatalf("pull: %v\n%s", err, out)
	}
	b.setBlock("terraform", accessYAML(oursAccessKey, "kept", "gone", "new"))
	b.edit("max_parallel: 20", "max_parallel: 25")
	a.setBlock("terraform", accessYAML(oursAccessKey, "kept"))
	a.edit("max_parallel: 20", "max_parallel: 40")
	a.mustPublish()
	return a, b
}

// The lists are settled in the file before the first step runs, so a step that
// reads the config, or fails, never acts on a person the published list dropped.
func TestApplyOursSettlesAccessBeforeTheSteps(t *testing.T) {
	for name, tc := range map[string]struct {
		args []string
		gone bool
	}{
		"bare":    {[]string{"--ours"}, false},
		"named":   {[]string{"--ours", "--ours=" + oursAccessKey}, true},
		"theirs":  {[]string{"--theirs"}, false},
		"no flag": {nil, true},
	} {
		t.Run(name, func(t *testing.T) {
			_, b := oursAccessMachines(t)
			b.use()
			lc := b.r.lc()
			p, err := apply.LoadPending(os.Getenv, lc.Name, lc.GCPProject)
			if err != nil {
				t.Fatal(err)
			}
			p.Add(apply.PendingStep{Step: initflow.Policy, Project: lc.Name, GCPProject: lc.GCPProject,
				Change: apply.Change{Kind: apply.Setting, Key: "max_parallel"}})
			if err := apply.SavePending(os.Getenv, lc.Name, p); err != nil {
				t.Fatal(err)
			}
			out, err := b.run(append([]string{"apply"}, tc.args...)...) // the rig has no budget backend, so the step may fail
			const stop = "nothing was applied: another publisher changed " + oursAccessKey + " too; settle with fugaro apply --ours or --theirs"
			if stopped := err != nil && err.Error() == stop; stopped != (tc.args == nil) {
				t.Errorf("apply = %v\n%s", err, out)
			}
			f := b.fileText()
			if strings.Contains(f, "gone@example.com") != tc.gone || !strings.Contains(f, "max_parallel: 25") {
				t.Errorf("the file after apply:\n%s\n%s", f, out)
			}
			if strings.Contains(out, "took the published "+oursAccessKey) == tc.gone {
				t.Errorf("what apply says of the list:\n%s", out)
			}
		})
	}
}

// What is settled publishes: the list as published, every other key this machine's.
func TestApplyOursPublishesTheSettledConfig(t *testing.T) {
	_, b := oursAccessMachines(t)
	b.use()
	ours := configmergeOurs()
	lc, err := settlePublishedAccess(context.Background(), b.r.lc(), b.cfg, ours, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(lc.Terraform.BudgetAdmins, " "); got != "user:kept@example.com" {
		t.Errorf("the steps run over budget_admins %q", got)
	}
	if res, err := publishProjectConfig(context.Background(), lc, projectPublishOptions{Resolve: ours}); err != nil || !res.Written {
		t.Fatalf("publish = %+v, %v", res, err)
	}
	if got, _ := b.r.object(); strings.Contains(string(got), "gone@") || docKeys(t, got)["max_parallel"] != 25 {
		t.Errorf("published:\n%s", got)
	}
}

// A publisher that drops a person after the lists were settled still wins: the
// publish itself keeps the rule, on its retry too.
func TestPublishOursKeepsThePublishedAccessList(t *testing.T) {
	a, b := newCfgMachines(t)
	a.setBlock("terraform", accessYAML(oursAccessKey, "kept", "gone"))
	a.mustPublish()
	if out, err := b.run("config", "pull"); err != nil {
		t.Fatalf("pull: %v\n%s", err, out)
	}
	b.setBlock("terraform", accessYAML(oursAccessKey, "kept", "gone", "new"))
	b.use()
	raced := false
	projectPublishRace = func(context.Context, *blobx.Bucket) {
		if !raced {
			raced = true
			data, _ := b.r.object()
			b.r.put(strings.Replace(string(data), ", 'user:gone@example.com'", "", 1))
		}
	}
	t.Cleanup(func() { projectPublishRace = func(context.Context, *blobx.Bucket) {} })
	var out strings.Builder
	if _, err := b.r.publish(projectPublishOptions{Resolve: configmergeOurs(), Out: &out}); err != nil {
		t.Fatal(err)
	}
	if got, _ := b.r.object(); !raced || strings.Contains(string(got), "gone@") {
		t.Errorf("raced %v, published:\n%s", raced, got)
	}
	if !strings.Contains(out.String(), "took the published "+oursAccessKey) {
		t.Errorf("the publish says:\n%s", out.String())
	}
}

// apply takes the lists before its publish, where a list copied back from the
// backup needs --ours=KEY to stay.
func TestApplySaysHowToKeepAList(t *testing.T) {
	doc := func(people ...string) []byte { return []byte(accessYAML(oursAccessKey, people...)) }
	var out strings.Builder
	if _, err := withPublishedAccess(doc("kept", "gone"), doc("kept", "gone", "new"), doc("kept"), configmergeOurs(), true, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(out.String(), "copy it from the backup and run fugaro apply --ours="+oursAccessKey+"\n") || len(out.String()) > 141 {
		t.Errorf("apply says %q", out.String())
	}
}

// A list only the bucket changed has no conflict to settle, and the steps read
// this machine's copy of it all the same.
func TestApplyTakesAListOnlyTheBucketChanged(t *testing.T) {
	a, b := newCfgMachines(t)
	a.setBlock("terraform", accessYAML(oursAccessKey, "kept", "gone"))
	a.mustPublish()
	if out, err := b.run("config", "pull"); err != nil {
		t.Fatalf("pull: %v\n%s", err, out)
	}
	a.setBlock("terraform", accessYAML(oursAccessKey, "kept"))
	a.mustPublish()
	b.use()
	before := b.r.lc()
	file := b.fileText()
	for name, resolve := range map[string]configmerge.Resolution{"no flag": {}, "--ours": configmergeOurs(), "--theirs": {All: configmerge.SideTheirs}} {
		if err := localcfg.WriteConfigFile(b.cfg, []byte(file)); err != nil {
			t.Fatal(err)
		}
		var out strings.Builder
		lc, err := settlePublishedAccess(context.Background(), before, b.cfg, resolve, &out)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got := strings.Join(lc.Terraform.BudgetAdmins, " "); got != "user:kept@example.com" || !strings.Contains(out.String(), "took the published "+oursAccessKey) {
			t.Errorf("%s: the steps run over budget_admins %q, said %q", name, got, out.String())
		}
	}
}

// A run over another file cannot take the lists, so it stops before any step
// and says nothing was taken.
func TestApplyOursRefusesAnotherConfigFile(t *testing.T) {
	_, b := oursAccessMachines(t)
	b.use()
	lc, before := b.r.lc(), b.fileText()
	other := filepath.Join(t.TempDir(), "other.yaml")
	if err := os.WriteFile(other, []byte(before), 0o600); err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	_, err := settlePublishedAccess(context.Background(), lc, other, configmergeOurs(), &out)
	if err == nil || !strings.Contains(err.Error(), "run it without --config") || out.String() != "" {
		t.Errorf("apply over another file = %v, said %q", err, out.String())
	}
	if b.fileText() != before {
		t.Errorf("the refusal wrote the project's file:\n%s", b.fileText())
	}
}

// An agent's run holds the published view, which is never written over the
// owner's unpublished changes.
func TestApplyOursWritesNoConfigInAnAgentSession(t *testing.T) {
	_, b := oursAccessMachines(t)
	b.use()
	agentSession(t)
	lc, before := b.r.lc(), b.fileText()
	got, err := settlePublishedAccess(context.Background(), lc, b.cfg, configmergeOurs(), io.Discard)
	if err != nil || got != lc || b.fileText() != before {
		t.Errorf("an agent's apply = %v, the file:\n%s", err, b.fileText())
	}
}

// A file with an anchor is not rewritten, so a run over its old lists stops; one
// whose lists are as published runs as before.
func TestApplyStopsOnAnAnchoredFileWithAnOldList(t *testing.T) {
	a, b := newCfgMachines(t)
	a.setBlock("terraform", accessYAML(oursAccessKey, "kept", "gone"))
	a.mustPublish()
	if out, err := b.run("config", "pull"); err != nil {
		t.Fatalf("pull: %v\n%s", err, out)
	}
	b.edit("max_parallel: 20", "max_parallel: &n 20")
	settle := func() error {
		b.use()
		_, err := settlePublishedAccess(context.Background(), b.r.lc(), b.cfg, configmerge.Resolution{}, io.Discard)
		return err
	}
	if err := settle(); err != nil {
		t.Fatalf("the lists are as published: %v", err)
	}
	a.setBlock("terraform", accessYAML(oursAccessKey, "kept"))
	a.mustPublish()
	if err := settle(); err == nil || !strings.Contains(err.Error(), "uses YAML anchors or tags; write the values out") {
		t.Errorf("apply over the old list = %v", err)
	}
}

// With no recorded generation the published lists win, as at a first publish.
func TestApplyWithNoRecordedGenerationTakesThePublishedLists(t *testing.T) {
	_, b := oursAccessMachines(t)
	b.use()
	lc := b.r.lc()
	lc.ProjectConfigGeneration = ""
	got, err := settlePublishedAccess(context.Background(), lc, b.cfg, configmerge.Resolution{}, io.Discard)
	if err != nil || strings.Join(got.Terraform.BudgetAdmins, " ") != "user:kept@example.com" {
		t.Errorf("settled = %+v, %v", got, err)
	}
}
