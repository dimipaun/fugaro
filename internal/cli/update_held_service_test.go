package cli

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/initflow"
)

// heldFixtureStage is a stage that reports the repositories a run held, so a
// test can hand a later stage a held set without the stage that produces one
// (the repository walk, UR2). The loop reads the set off any settled stage
// (initflow.HeldReporter) and hands it to every stage after it (initflow.Held),
// which is the plumbing under test: the fixture sits under the repository
// stage's own name so the loop orders it where the real walk runs.
type heldFixtureStage struct{ held []string }

func (heldFixtureStage) Name() string { return initflow.Repository }
func (heldFixtureStage) Check(context.Context) (initflow.Status, error) {
	return initflow.Status{State: initflow.Done}, nil
}
func (heldFixtureStage) Plan(context.Context, initflow.Env) (initflow.Plan, error) {
	return initflow.Plan{NothingToDo: true}, nil
}
func (heldFixtureStage) Apply(context.Context, initflow.Env) (initflow.Outcome, error) {
	return initflow.Outcome{}, nil
}
func (heldFixtureStage) Verify(context.Context) error { return nil }
func (heldFixtureStage) Left() initflow.Left          { return initflow.Left{} }
func (s heldFixtureStage) Holds() []string            { return s.held }

// TestAHeldRepositoryKeepsItsServiceRecords: a repository the run held is one
// the run is not allowed to touch (D3644), so the credentials-service stage
// leaves the shared project job of the profile that serves it exactly as the
// installation holds it — its credentials_service switch is not re-derived from
// the records this run wrote for that repository — while a repository the run
// did not hold still moves the switch (the control below, without which the
// held case would pass on a fixture that never moved anything).
func TestAHeldRepositoryKeepsItsServiceRecords(t *testing.T) {
	t.Run("held", func(t *testing.T) {
		r, recorded := heldServiceRun(t, []string{"acme/app"})
		if got := heldProfileJob(t, r, recorded); !reflect.DeepEqual(got, recorded.body) {
			t.Errorf("the held repository's job after the run is %v, want it left as the installation held it: %v\n%s",
				got, recorded.body, recorded.out)
		}
	})
	t.Run("control", func(t *testing.T) {
		r, recorded := heldServiceRun(t, nil)
		got := heldProfileJob(t, r, recorded)
		if reflect.DeepEqual(got, recorded.body) {
			t.Errorf("the job of a profile whose repository the run did not hold was left as the installation held it, so the fixture proves nothing\n%s",
				recorded.out)
		}
		if switchOf(got) == nil {
			t.Errorf("the run left the job's credentials_service null, want the switch this run's records derive\n%s", recorded.out)
		}
	})
}

// heldServiceRecorded is the world the two cases share, captured before the
// run: the installation's own record of the profile's job (with the switch the
// release behind left, which the run derives again), the profile's job name,
// and the run's output.
type heldServiceRecorded struct {
	name string
	body infra.ProjectJob
	out  string
}

// heldServiceRun is the fixture: a converged installation whose credentials
// service is a release behind, a local config that serves acme/app from the
// standard github profile and reaches the credentials service, the
// installation's own tfvars holding the profile's job with the switch the
// release behind left — and a run of the credentials-service stage alone,
// handed the repositories held.
func heldServiceRun(t *testing.T, held []string) (*convergeRig, heldServiceRecorded) {
	t.Helper()
	r := newConvergeRig(t, currentNode())
	// This release's credentials image is what the stage resolves and moves
	// onto; the release behind's is what the installation holds, and it is what
	// makes the stage run at all (a converged one answers with the sentence).
	publishCredentialsImage(t, r.imagesRig, convergeRelease)
	// The local config serves the repository from the standard profile, and the
	// installation reaches the credentials service: the two facts the switch is
	// derived from.
	r.appendConfig(t, "credentials_service: { url: "+credentialsServiceURL+" }\n")
	r.appendConfig(t, "profiles:\n  standard:\n    provider: github\n    cpu: 2\n    memory: 8Gi\n    timeout_class: 6h\n    allow_repos:\n      - github/acme/app\n")
	r.save(t)

	e := rigEngine(t, r.initRig, &initOptions{door: updateDoor.name})

	// The installation's own record of the profile's job, as the release behind
	// left it: the switch is what this run would derive again, so it is cleared
	// to the state a run that has not yet re-derived it holds.
	rec := heldServiceRecorded{}
	for name, job := range e.spec.ProjectJobs {
		if job.Profile != "standard" {
			continue
		}
		job.CredentialsService, job.CredentialsServiceGrant = nil, nil
		rec.name, rec.body = name, job
	}
	if rec.name == "" {
		t.Fatalf("the fixture composes no shared job for the standard profile: %v", e.spec.ProjectJobs)
	}
	// The release behind's credentials service, as the installation's own tfvars
	// carry it — the document the stage reads its image from — and then the
	// profile's job seeded into that same document.
	seedCredentialsService(t, r.imagesRig, oldCredentialsRef(convergePrev))
	seedProjectJob(t, r.initRig, rec.name, rec.body)

	stage, ok := stageNamed(initStages(e), initflow.CredentialsService)
	if !ok {
		t.Fatalf("fugaro update registers no %s stage: %v", initflow.CredentialsService, namesOf(initStages(e)))
	}
	stages := []initflow.Stage{heldFixtureStage{held: held}, stage}
	res, err := initflow.Run(t.Context(), stages, e.options())
	if err != nil {
		t.Fatalf("the run failed at %s: %v", res.Failed, err)
	}
	rec.out = e.r.w.(*syncBuf).String()
	return r, rec
}

// heldProfileJob is the profile's job as the installation's tfvars carry it
// after the run.
func heldProfileJob(t *testing.T, r *convergeRig, rec heldServiceRecorded) infra.ProjectJob {
	t.Helper()
	raw, _ := r.tfvars(t)["project_jobs"].(map[string]any)
	entry, ok := raw[rec.name].(map[string]any)
	if !ok {
		t.Fatalf("the installation's tfvars carry no job %q after the run: %v", rec.name, r.tfvars(t))
	}
	b, err := json.Marshal(entry)
	if err != nil {
		t.Fatal(err)
	}
	var job infra.ProjectJob
	if err := json.Unmarshal(b, &job); err != nil {
		t.Fatal(err)
	}
	return job
}

// seedProjectJob writes job into the installation's tfvars under name, adding
// the project_jobs key where the document has none: the record the release
// behind left, which the stage's own record is read against.
func seedProjectJob(t *testing.T, r *initRig, name string, job infra.ProjectJob) {
	t.Helper()
	path := filepath.Join(r.root(), infra.VarsFile)
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	doc := map[string]any{}
	if len(b) > 0 {
		if err := json.Unmarshal(b, &doc); err != nil {
			t.Fatal(err)
		}
	}
	jobs, _ := doc["project_jobs"].(map[string]any)
	if jobs == nil {
		jobs = map[string]any{}
		doc["project_jobs"] = jobs
	}
	body, err := json.Marshal(job)
	if err != nil {
		t.Fatal(err)
	}
	entry := map[string]any{}
	if err := json.Unmarshal(body, &entry); err != nil {
		t.Fatal(err)
	}
	jobs[name] = entry
	out, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(out, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
}

// switchOf is the job's credentials_service switch as the document carries it.
func switchOf(job infra.ProjectJob) *infra.CredentialsService { return job.CredentialsService }
