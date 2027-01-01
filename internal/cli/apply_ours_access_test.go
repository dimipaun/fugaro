package cli

//fugaro:labels sharedcfg,config

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"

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
	if err == nil || !strings.Contains(err.Error(), "run fugaro apply without --config") || out.String() != "" {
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

// accessDoors is every door that runs steps over this machine's config by itself,
// on a change it has saved.
var accessDoors = map[string]func(t *testing.T, b *cfgMachine) (string, error){
	"settings set": func(t *testing.T, b *cfgMachine) (string, error) {
		return b.run("settings", "set", "max_parallel", "30")
	},
	"a chain (image add, models add, workspace)": func(t *testing.T, b *cfgMachine) (string, error) {
		b.use()
		cmd, out := accessDoorCmd()
		err := chainApply(t.Context(), cmd, b.r.lc(), localcfg.Selection{Path: b.cfg}, modelsAddDoor, []apply.Change{{Kind: apply.Resource, Key: apply.ResourceModel}}, nil, nil, false)
		return out.String(), err
	},
	"accounts add, rm, switch": func(t *testing.T, b *cfgMachine) (string, error) {
		b.use()
		cmd, out := accessDoorCmd()
		run := stepRunFor(cmd, "accounts-add", out)
		defer run.close()
		_, _, err := accountsAddRunStages(t.Context(), cmd, run, b.r.lc(), b.cfg, []byte(b.fileText()), nil, accountsAddDoor)
		return out.String(), err
	},
	"project repos add": func(t *testing.T, b *cfgMachine) (string, error) {
		b.use()
		cmd, out := accessDoorCmd()
		run := stepRunFor(cmd, "project-repos-add", out)
		defer run.close()
		_, err := reposEnrolmentRunStages(t.Context(), cmd, run, b.r.lc(), b.cfg, []byte(b.fileText()), nil, true)
		return out.String(), err
	},
}

func accessDoorCmd() (*cobra.Command, *strings.Builder) {
	var out strings.Builder
	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetIn(strings.NewReader(""))
	return cmd, &out
}

// Each door takes a list only the bucket changed, and stops before its first step
// on one changed on both sides, with the steps still owed.
func TestDoorsSettleTheAccessListsBeforeTheirSteps(t *testing.T) {
	for name, door := range accessDoors {
		t.Run(name+", only the bucket changed", func(t *testing.T) {
			_, b := oursAccessMachines(t)
			b.setBlock("terraform", accessYAML(oursAccessKey, "kept", "gone"))
			b.edit("max_parallel: 25", "max_parallel: 20")
			out, err := door(t, b) // the rig has no budget backend, so a step may fail
			if f := b.fileText(); strings.Contains(f, "gone@") || !strings.Contains(out, "took the published "+oursAccessKey) {
				t.Errorf("%v\n%s\nthe file:\n%s", err, out, f)
			}
		})
		t.Run(name+", both changed", func(t *testing.T) {
			_, b := oursAccessMachines(t)
			out, err := door(t, b)
			const want = "saved, not live yet: another publisher changed " + oursAccessKey + " too; settle with fugaro apply --ours or --theirs"
			if err == nil || err.Error() != want {
				t.Errorf("the door = %v, want %q\n%s", err, want, out)
			}
			if !strings.Contains(b.fileText(), "new@") {
				t.Errorf("the stop changed the list:\n%s", b.fileText())
			}
			p, err := apply.LoadPending(os.Getenv, b.r.lc().Name, b.r.lc().GCPProject)
			if err != nil {
				t.Fatal(err)
			}
			if name != "project repos add" && !slices.Contains(p.Names(), initflow.Policy) { // its caller records them
				t.Errorf("owed after the stop: %v", p.Names())
			}
		})
	}
}

// The list the command itself changed is this machine's own: it stays where the
// bucket's is as it was, and a change there too is never settled for it.
func TestADoorKeepsTheListItsCommandChanged(t *testing.T) {
	trusted := []string{"settings", "set", "followup.trusted", "--layer", "local", "--add", "8883"}
	start := func(t *testing.T) (a, b *cfgMachine) {
		a, b = newCfgMachines(t)
		a.setBlock("followup", "followup:\n  trusted:\n    - \"8881\"\n    - \"8882\"\n")
		a.mustPublish()
		if out, err := b.run("config", "pull"); err != nil {
			t.Fatalf("pull: %v\n%s", err, out)
		}
		return a, b
	}
	t.Run("the bucket as it was", func(t *testing.T) {
		_, b := start(t)
		out, err := b.run(trusted...)
		if f := b.fileText(); !strings.Contains(f, "8883") || strings.Contains(out, "took the published") || err != nil && strings.Contains(err.Error(), "another publisher") {
			t.Errorf("%v\n%s\n%s", err, out, f)
		}
	})
	for name, tc := range map[string]struct {
		pulled bool
		want   string
	}{
		"the bucket changed too": {true, "published followup.trusted changed too; to keep yours: fugaro apply --ours=followup.trusted"},
		"never pulled":           {false, "published followup.trusted differs; to keep yours: fugaro config pull --ours=followup.trusted, then fugaro apply"},
	} {
		t.Run(name, func(t *testing.T) {
			a, b := start(t)
			a.setBlock("followup", accessYAML("followup.trusted", "kept"))
			a.mustPublish()
			if !tc.pulled {
				b.edit(generationLine.FindString(b.fileText()), "")
			}
			out, err := b.run(trusted...)
			if err == nil || err.Error() != "saved, not live yet: "+tc.want {
				t.Errorf("the door = %v\n%s", err, out)
			}
			if !strings.Contains(b.fileText(), "8883") {
				t.Errorf("the command's own change is gone:\n%s", b.fileText())
			}
		})
	}
}

var generationLine = regexp.MustCompile(`(?m)^project_config_generation: .*\n`)

// A bucket nobody can read stops the steps and says what to do; --no-apply runs
// none, so it reads nothing.
func TestAnUnreadableBucketSaysWhatToDo(t *testing.T) {
	for name, tc := range map[string]struct {
		err  error
		want string
	}{
		"no access": {fs.ErrPermission, "cannot read the published access lists (no access to the runs bucket): run fugaro doctor, then fugaro apply"},
		"no route":  {errors.New("dial tcp: no route to host"), "cannot read the published access lists (dial tcp: no route to host): run fugaro doctor, then fugaro apply"},
	} {
		t.Run(name, func(t *testing.T) {
			_, b := newCfgMachines(t)
			b.use()
			old := sharedBucketOpener
			sharedBucketOpener = func(context.Context, string) (*blobx.Bucket, error) { return nil, tc.err }
			t.Cleanup(func() { sharedBucketOpener = old })
			if out, err := b.run("settings", "set", "max_parallel", "30", "--no-apply"); err != nil {
				t.Fatalf("--no-apply read the bucket: %v\n%s", err, out)
			}
			for door, prefix := range map[string]string{"apply": "nothing was applied: ", "settings set max_parallel 31": "saved, not live yet: "} {
				out, err := b.run(strings.Fields(door)...)
				if err == nil || err.Error() != prefix+tc.want || len(err.Error()) > 140 {
					t.Errorf("%s = %v\n%s", door, err, out)
				}
			}
		})
	}
}

// A leftover the publish refuses names the command that clears it, and that
// command does.
func TestALeftoverBuildAccountNamesThePull(t *testing.T) {
	_, b := oursAccessMachines(t)
	b.setBlock("terraform", accessYAML(oursAccessKey, "kept", "gone"))
	b.edit("max_parallel: 25", "max_parallel: 20")
	b.setBlock("build", "build: {service_account: old@fugaro-belong.iam.gserviceaccount.com}\n")
	b.use()
	settle := func() error {
		_, err := settlePublishedAccess(context.Background(), b.r.lc(), b.cfg, configmerge.Resolution{}, io.Discard)
		return err
	}
	const want = "build.service_account is retired; run fugaro config pull to clear it, then fugaro apply"
	if err := settle(); err == nil || err.Error() != want {
		t.Errorf("the stop says %v", err)
	}
	if out, err := b.run("config", "pull"); err != nil {
		t.Fatalf("pull: %v\n%s", err, out)
	}
	b.use()
	if err := settle(); err != nil {
		t.Errorf("after the pull: %v", err)
	}
}

// A run of the repo settings alone reads no access list, and an agent's writes none.
func TestSettleAccessLeavesTheseRunsAlone(t *testing.T) {
	_, b := oursAccessMachines(t)
	b.use()
	cmd, _ := accessDoorCmd()
	r := newInitRun(cmd, &initOptions{door: modelsAddDoor})
	if _, err := r.settleAccess(t.Context(), b.r.lc(), b.cfg, nil, []string{initflow.Layer}); err != nil {
		t.Errorf("the layer's step was stopped: %v", err)
	}
	agentSession(t)
	before := b.fileText()
	if _, err := r.settleAccess(t.Context(), b.r.lc(), b.cfg, nil, []string{initflow.Policy}); err != nil || b.fileText() != before {
		t.Errorf("an agent's run = %v, the file:\n%s", err, b.fileText())
	}
}

// A publish that could not read the roster sends none of this run's lists and
// takes them out of the file, and the run goes on with its own.
func TestAPublishWithAnUnreadRosterKeepsTheRunsLists(t *testing.T) {
	a, b := newCfgMachines(t)
	a.setBlock("terraform", accessYAML("terraform.operators", "kept"))
	a.mustPublish()
	if out, err := b.run("config", "pull"); err != nil {
		t.Fatalf("pull: %v\n%s", err, out)
	}
	b.use()
	lc := b.r.lc()
	mine := people("gone", "installed")
	lc.Terraform.Operators = mine
	if _, err := publishProjectConfig(t.Context(), lc, projectPublishOptions{RosterUnread: true}); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(lc.Terraform.Operators, mine) {
		t.Errorf("the run goes on with %v, want %v", lc.Terraform.Operators, mine)
	}
	if got := b.r.lc().Terraform.Operators; !slices.Equal(got, people("kept")) {
		t.Errorf("the file holds %v, want the published list", got)
	}
}
