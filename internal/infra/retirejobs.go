package infra

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	run "google.golang.org/api/run/v2"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/infra/tf"
)

// This file is issue #3686's second half: the shared project jobs an
// installation no longer declares.
//
// A project job is one instance of modules/project per (profile, provider,
// account) — roots/installation/main.tf calls the module once per entry of
// var.project_jobs, and the entry's KEY is the job's Cloud Run name. So a
// job stops existing when the configuration stops naming its triple, and the
// instance's addresses are then the plan of its destruction. Nothing but the
// job itself is protected from deletion, which is why the retirement is two
// halves: the job address out of Terraform's state (nothing can delete it
// while its deletion_protection says true), the API delete for the job
// itself, and the apply for everything the instance owned beside it — its
// service account and its grants.
//
// Nothing here decides whether a job is quiet: JobInFlight does, and retiring a
// job with an execution on it is what it refuses. Deleting the job cancels that
// execution, and the run behind it is a person's work going away with no report
// anywhere (InFlightJobs' own rule, and the reason the question is asked before
// anything leaves the state).

// The module instances of the installation root that hold one instance per
// job: the coding jobs, the review-only variants of CSR7 (the same module over
// the same axis, so a triple's variant goes with its coding job), and the job
// model's own profile_job, one instance per (profile, catalog entry) (J2b).
const (
	ProjectJobAxis       = "project"
	ProjectReviewJobAxis = "project_review"
	ProfileJobAxis       = "profile_job"
)

// ProjectJobRetiredCause is why a project job is retired, in the user's
// words: the configuration stopped naming its (profile, provider, account).
const ProjectJobRetiredCause = "no job shape, provider and account names this job any more: the config no longer declares it"

// ProfileJobRetiredCause is the same for a profile job (J2b), which has no
// provider and no account to lose: the configuration stopped naming the
// (profile, catalog entry) it deploys for.
const ProfileJobRetiredCause = "no job shape and catalog entry names this job any more: the config no longer declares it"

// ProjectJobRetiredKind is the Kind of a retired instance's own Cloud Run
// job. The rows beside it — the service account and the grants — keep the
// kind this file gives them, because what a caller does with them is decided
// by their resource type and never by a word (FillFromState's own rule).
const (
	ProjectJobRetiredKind = "project job"
	ProfileJobRetiredKind = "job-shape job"
)

// WithoutOldProjectJobs returns the installation root's document vars with the
// two keys the old project axes are declared under taken out — the per-account
// coding jobs (module.project) and their review-only twins
// module.project_review, which the job model retires whole (J5a, J5d-a, D3602).
// The job model's own family (ProfileJobAxis) is not touched: a (profile,
// catalog entry) the configuration still names keeps its job under the rule
// this file has always applied.
//
// The keys have to leave the document, not only the state: the retirement
// removes the instances from Terraform's state, and a plan whose document still
// declared them would create what that same run has just removed.
//
// A document that names neither key is answered unchanged, byte for byte.
func WithoutOldProjectJobs(vars []byte) ([]byte, error) {
	doc, err := varsDoc(vars)
	if err != nil {
		return nil, fmt.Errorf("the installation's terraform.tfvars.json is not readable: %w", err)
	}
	changed := false
	for _, key := range []string{ProjectJobsKey, ProjectReviewJobsKey} {
		if _, ok := doc[key]; !ok {
			continue
		}
		delete(doc, key)
		changed = true
	}
	if !changed {
		return vars, nil
	}
	return json.Marshal(doc)
}

// ProjectJobRetirements is every address the installation's state still holds
// under one of the installation root's job module instances whose for_each key
// vars no longer declares: the instance whole, so the job and whatever the
// instance owned beside it — a project job's service account and its grants —
// go together and nothing of it is left managed.
//
// vars is the document the plan of this run reads (the workdir's
// terraform.tfvars.json), never a document this package composes: the carries
// (CarriedProjectJobs and its neighbours) write a job the configuration
// stopped composing back into exactly those bytes, and a job those bytes
// declare is one the plan produces. Asking the config instead would name the
// job of a carry as a retirement and delete what a release is keeping.
//
// The set is the state's, not the config's, for the same reason one step on:
// what the plan DELETES is what the state holds and the document does not
// name, and an address the state does not hold is not Fugaro's to remove.
func ProjectJobRetirements(vars []byte, st *tf.State) ([]Retirement, error) {
	if st == nil {
		return nil, nil
	}
	declared, err := DeclaredProjectJobs(vars)
	if err != nil {
		return nil, err
	}
	var rets []Retirement
	for _, addr := range st.Addresses() {
		instance, key, ok := projectJobKey(addressSegments(addr))
		if !ok || declared[instance][key] {
			continue
		}
		kind, cause := ProjectJobRetiredKind, ProjectJobRetiredCause
		if instance == ProfileJobAxis {
			kind, cause = ProfileJobRetiredKind, ProfileJobRetiredCause
		}
		rets = append(rets, Retirement{Address: addr, Kind: kind, Cause: cause})
	}
	slices.SortFunc(rets, byAddress)
	rets = slices.CompactFunc(rets, func(a, b Retirement) bool { return a.Address == b.Address })
	// The state's own values fill what an address cannot say: a job's name,
	// its region, its labels and whether an ordinary apply can delete it at
	// all. The default is the protective one for a job and only for a job: a
	// service account and a grant stay in the state, because the apply
	// deletes them and an address taken out of the state is an address
	// nothing destroys.
	FillFromState(st, rets)
	return rets, nil
}

// DeclaredProjectJobs is the for_each keys vars declares, one set per module
// instance: the coding jobs under project_jobs, the review-only variants under
// project_review_jobs, and the job model's own jobs under profile_jobs (J2b).
// The axes are kept apart because one job name answers in two of them — a
// review variant carries its coding job's name (ImplicitReviewJobName) — and a
// name declared on one axis says nothing about another.
func DeclaredProjectJobs(vars []byte) (map[string]map[string]bool, error) {
	doc, err := varsDoc(vars)
	if err != nil {
		return nil, fmt.Errorf("the installation's terraform.tfvars.json is not readable: %w", err)
	}
	out := map[string]map[string]bool{}
	for _, axis := range []struct{ instance, key string }{
		{ProjectJobAxis, ProjectJobsKey},
		{ProjectReviewJobAxis, ProjectReviewJobsKey},
		{ProfileJobAxis, ProfileJobsKey},
	} {
		set := map[string]bool{}
		if jobs, ok := doc[axis.key].(map[string]any); ok {
			for name := range jobs {
				set[name] = true
			}
		}
		out[axis.instance] = set
	}
	return out, nil
}

// projectJobKey reads the module instance and the for_each key out of an
// address's own segments: module.project["fugaro-x"]... is the coding job of
// that name, module.project_review["fugaro-x"]... its review variant, and
// module.profile_job["fugaro-p-y-base-..."]... a job of the job model (J2b),
// whose for_each key is its name too. The key is the module's own for_each key
// — the job's Cloud Run name — and no name is derived here.
func projectJobKey(segs []string) (instance, key string, ok bool) {
	if len(segs) < 3 || segs[0] != "module" {
		return "", "", false
	}
	for _, inst := range []string{ProjectJobAxis, ProjectReviewJobAxis, ProfileJobAxis} {
		key, found := strings.CutPrefix(segs[1], inst+`["`)
		if !found || !strings.HasSuffix(key, `"]`) {
			continue
		}
		return inst, strings.TrimSuffix(key, `"]`), true
	}
	return "", "", false
}

// ProfileJobsInState is the name of every profile job the state holds a row of,
// declared or not.
func ProfileJobsInState(addrs []string) []string {
	var out []string
	for _, a := range addrs {
		if instance, key, ok := projectJobKey(addressSegments(a)); ok && instance == ProfileJobAxis {
			out = append(out, key)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// ProfileJobAddress is whether addr is an address under the job model's own
// module instance (module.profile_job["…"], J2b) rather than under one of the
// two project axes: the one question a reader asks of an address's family, and
// the CLI tells the two families' removals apart in what it reports with it. No
// name is derived here.
func ProfileJobAddress(addr string) bool {
	instance, _, ok := projectJobKey(addressSegments(addr))
	return ok && instance == ProfileJobAxis
}

// ProjectJobRetireStops is the rows of rets no update retires by itself, each
// with its reason: the same allowlist RetireStops reads for a repository
// root, asked of the project module's own tree. A row that is not in this
// list is derived — the job, its service account, its grants — and one row
// here stops ALL of them, because the retirement is one state removal, one
// delete and one apply: taking the derived addresses down and leaving a
// container behind would destroy half of an instance and leave the rest.
func ProjectJobRetireStops(rets []Retirement) []RetireStop {
	var out []RetireStop
	for _, r := range rets {
		segs := addressSegments(r.Address)
		if _, _, ok := projectJobKey(segs); !ok {
			out = append(out, RetireStop{Address: r.Address, Why: "it is not an address of a project module instance: the retirement takes the instance a job name keys and nothing else"})
			continue
		}
		typ, _, _ := resourceOf(segs)
		if retirable, why := tf.RetirableType(typ); !retirable {
			out = append(out, RetireStop{Address: r.Address, Why: typ + ": " + why})
		}
	}
	return out
}

// The labels modules/project/job.tf writes on a shared job: the mark every
// Fugaro job carries, and the (profile, provider, account) triple that
// identifies it. They are the cloud's own record of what a job is — a
// project job carries no repository's name, and nothing else on the job says
// which triple deployed it — so both readers here ask for them and never
// derive a name.
const (
	labelProvider = "fugaro_provider"
	labelAccount  = "fugaro_account"
)

// LiveProjectJob is one job of an installation as the cloud holds it: the
// name Cloud Run knows it by, its region, its own labels, the triple those
// labels name, and — for a job of the job model (J2b), which has no triple —
// the catalog entry they name instead.
type LiveProjectJob struct {
	Name     string
	Region   string
	Labels   map[string]string
	Profile  string
	Provider string
	Account  string
	Entry    string
	// Image is the image the job's container runs, and ImageEntry the catalog
	// entry the deploy stamped it with.
	Image      string
	ImageEntry string
	// Ready is whether Cloud Run reports the job deployed: its terminal
	// condition is Ready and succeeded.
	Ready bool
	// Failed is whether Cloud Run reports the job's creation failed: the only
	// state a leftover of a failed create is told by.
	Failed bool
}

// LiveProjectJobs is every job of the installation's region wearing the
// project module's own labels — the shared jobs, which carry the (profile,
// provider, account) triple and no catalog entry — and answered=false for a
// listing that could not be read at all.
//
// It is the second half of the retirement and the whole of the switch's own
// check: what a config stops declaring is a fact of the config, and what the
// installation still RUNS is a fact of the cloud. A job whose name the
// document no longer carries is an orphan of the installation whether or not
// the state still manages it, so a later update finds it again by these
// labels alone — which is what makes a job this run could not destroy (a run
// in flight, a call this operator may not make) a job the NEXT run retires.
//
// A profile job (gcp.LabelEntry, J2b) is not one of these: it wears
// LabelProfile too — every job a run lands on does — but it carries no triple,
// and a reader here that took it for a project job would read its account and
// its provider as the empty ones. LiveProfileJobs is its own listing, and the
// same retirement walks both.
func LiveProjectJobs(ctx context.Context, c *Clients, gcpProject, region string) (jobs []LiveProjectJob, answered bool, warning string) {
	return liveJobs(ctx, c, gcpProject, region, "shared", func(labels map[string]string) bool {
		return labels[gcp.LabelEntry] == ""
	})
}

// LiveProfileJobs is every job of the installation's region wearing the job
// model's own entry label: one job per (profile, catalog entry) the last
// `fugaro update` deployed (J2b), whatever the config declares now. It is
// LiveProjectJobs over the other family — the same listing, the same
// fail-closed answer, the same labels read as the record of what a job is —
// and the retirement that finds a job of a dropped (profile, entry) pair here
// finds it the same way a later update finds a job of a dropped triple.
func LiveProfileJobs(ctx context.Context, c *Clients, gcpProject, region string) (jobs []LiveProjectJob, answered bool, warning string) {
	return liveJobs(ctx, c, gcpProject, region, "job-shape", func(labels map[string]string) bool {
		return labels[gcp.LabelEntry] != ""
	})
}

// ProfileJobsListing is LiveProfileJobs with the two answers it folds into
// "not answered" told apart: disabled is a Cloud Run API that is off, which
// holds no job, and err is any other listing that could not be read.
func ProfileJobsListing(ctx context.Context, c *Clients, gcpProject, region string) (jobs []LiveProjectJob, disabled bool, err error) {
	jobs, disabled, err = listJobs(ctx, c, gcpProject, region, func(labels map[string]string) bool {
		return labels[gcp.LabelEntry] != ""
	})
	if disabled {
		return nil, true, nil
	}
	return jobs, false, err
}

// liveJobs is the listing both families share, family naming it in the words
// a warning uses ("shared" or "job-shape") and keep the one thing that tells
// them apart.
func liveJobs(ctx context.Context, c *Clients, gcpProject, region, family string, keep func(map[string]string) bool) (jobs []LiveProjectJob, answered bool, warning string) {
	jobs, _, err := listJobs(ctx, c, gcpProject, region, keep)
	switch {
	case errors.Is(err, errNoRunClient):
		return nil, false, fmt.Sprintf("the installation's %s jobs could not be read (%v)", family, err)
	case err != nil:
		return nil, false, fmt.Sprintf("the installation's %s Cloud Run jobs could not be listed: %v. List them by hand with `gcloud run jobs list --project %s --region %s`", family, err, gcpProject, region)
	}
	return jobs, true, ""
}

// jobImageAndEntry is the image a deployed job runs and its entry stamp.
func jobImageAndEntry(j *run.GoogleCloudRunV2Job) (image, entry string) {
	if j.Template == nil || j.Template.Template == nil || len(j.Template.Template.Containers) == 0 {
		return "", ""
	}
	c := j.Template.Template.Containers[0]
	for _, e := range c.Env {
		if e != nil && (e.Name == ImageNameEnv || e.Name == LegacyImageEntryEnv) {
			entry = e.Value
		}
	}
	return c.Image, entry
}

// listJobs is the one listing: disabled marks a Cloud Run API that is off, and
// err still carries that failure for the callers that read it as unanswered.
func listJobs(ctx context.Context, c *Clients, gcpProject, region string, keep func(map[string]string) bool) (jobs []LiveProjectJob, disabled bool, err error) {
	if c == nil || c.Run == nil {
		return nil, false, errNoRunClient
	}
	parent := "projects/" + gcpProject + "/locations/" + region
	err = c.Run.Projects.Locations.Jobs.List(parent).Pages(ctx, func(p *run.GoogleCloudRunV2ListJobsResponse) error {
		for _, j := range p.Jobs {
			if j == nil || j.Labels[gcp.LabelManaged] != gcp.ManagedValue || j.Labels[gcp.LabelProfile] == "" || !keep(j.Labels) {
				continue
			}
			image, entry := jobImageAndEntry(j)
			jobs = append(jobs, LiveProjectJob{
				Image: image, ImageEntry: entry,
				// The listing names a job by its full resource path; the API
				// delete and the executions read both want the short one.
				Name: lastSegment(j.Name), Region: region, Labels: maps.Clone(j.Labels),
				Profile: j.Labels[gcp.LabelProfile], Provider: j.Labels[labelProvider], Account: j.Labels[labelAccount],
				Entry:  j.Labels[gcp.LabelEntry],
				Ready:  j.TerminalCondition != nil && j.TerminalCondition.Type == "Ready" && j.TerminalCondition.State == "CONDITION_SUCCEEDED",
				Failed: j.TerminalCondition != nil && j.TerminalCondition.Type == "Ready" && j.TerminalCondition.State == "CONDITION_FAILED",
			})
		}
		return nil
	})
	if err != nil {
		return nil, serviceDisabled(err, serviceRun, target{project: gcpProject}), err
	}
	slices.SortFunc(jobs, func(a, b LiveProjectJob) int { return strings.Compare(a.Name, b.Name) })
	return jobs, false, nil
}

// ProjectJobInstanceNames is the job name of every instance rets holds, once
// each and sorted — the ones of the named axes alone when any are named. The
// instance's for_each key IS the job's Cloud Run name, and one name answers for
// the two project axes — a review-only variant carries its coding job's name
// (ImplicitReviewJobName) — so the two instances of one name are one entry of
// this list and one job in the cloud.
func ProjectJobInstanceNames(rets []Retirement, axes ...string) []string {
	want := make(map[string]bool, len(axes))
	for _, a := range axes {
		want[a] = true
	}
	var out []string
	for _, r := range rets {
		instance, key, ok := projectJobKey(addressSegments(r.Address))
		if !ok || (len(axes) > 0 && !want[instance]) {
			continue
		}
		out = append(out, key)
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// ProjectJobRetiredRows is the rows of the instances this run retires: rets
// without the rows of the named instances, which this run leaves exactly as
// they are. Every row of a kept instance stays, never only the job's own: a
// state removal is what makes the plan below stop producing the address, and an
// instance whose job row left while its service account and its grants stayed
// is an apply that destroys what a run in flight reads and writes through.
func ProjectJobRetiredRows(rets []Retirement, kept []string) []Retirement {
	if len(kept) == 0 {
		return rets
	}
	leave := make(map[string]bool, len(kept))
	for _, n := range kept {
		leave[n] = true
	}
	out := make([]Retirement, 0, len(rets))
	for _, r := range rets {
		if _, key, ok := projectJobKey(addressSegments(r.Address)); ok && leave[key] {
			continue
		}
		out = append(out, r)
	}
	return out
}

// ProjectJobKeptRows is every row of the named instances, marked for removal
// from Terraform's state and for nothing else: a job a run is on is left
// running, unmanaged, and a later update deletes it through the API. Every row
// leaves, never only the job's own, because a row left behind with no
// declaration is a plan that destroys the service account and the grants the
// run in flight reaches the runs bucket through.
func ProjectJobKeptRows(rets []Retirement, kept []string) []Retirement {
	var out []Retirement
	for _, r := range rets {
		if _, key, ok := projectJobKey(addressSegments(r.Address)); ok && slices.Contains(kept, key) {
			r.Protected = true
			out = append(out, r)
		}
	}
	// The installation root's own grant of the orchestrator over the job
	// (main.tf's orchestrator_runner, keyed by the job name) is outside the
	// module, so it would stay in state undeclared and the plan would destroy
	// it: it leaves too, and Removals drops it when the state holds none.
	for _, n := range kept {
		out = append(out, Retirement{Address: `google_cloud_run_v2_job_iam_member.orchestrator_runner["` + n + `"]`, Protected: true})
	}
	return out
}

// ProjectJobStateLabels is the label set the state's own row for the shared job
// named name carries, and nil when the state holds no such row or its row
// carries none.
//
// It is what the Cloud Run API delete of that job checks the live job against
// (Retirement.Labels). The listing that found the job matched those very labels,
// so a delete judged by the labels it was found by is judged by nothing, while
// a job whose labels have moved off the ones the state recorded is not the job
// this run is finishing — and the API delete is the one call here that nothing
// takes back.
//
// nil is a state that holds no row for the job (an earlier run removed the
// address and its own delete did not land) or one written before the module
// labelled its jobs, and the caller then has the marks the listing matched by
// as the whole of what the delete can check.
func ProjectJobStateLabels(rets []Retirement, name string) map[string]string {
	for _, r := range rets {
		segs := addressSegments(r.Address)
		if _, key, ok := projectJobKey(segs); !ok || key != name {
			continue
		}
		if typ, _, _ := resourceOf(segs); typ != "google_cloud_run_v2_job" {
			continue
		}
		if len(r.Labels) == 0 {
			return nil
		}
		return r.Labels
	}
	return nil
}

// JobInFlight is whether job has an execution that has not finished, and
// answered=false for a question that could not be read: the one read both
// retirement flows rest on, so that "could not look" and "nothing is running"
// are never the same answer for a call that deletes a job.
//
// An execution is in flight unless it has a completion time, which is the
// same rule stateOf reads for a run's own status: pending is as much a run as
// running is, and deleting the job under it cancels it. A job that is not
// there at all is 404 and answers "nothing is running on it", never a
// failure: the state may outlive a job somebody deleted by hand.
func JobInFlight(ctx context.Context, c *Clients, gcpProject, region, job string) (busy, answered bool, warning string) {
	if c == nil || c.Run == nil {
		return false, false, fmt.Sprintf("whether an execution is running on job %s could not be read (%v)", job, errNoRunClient)
	}
	parent := "projects/" + gcpProject + "/locations/" + region + "/jobs/" + job
	err := c.Run.Projects.Locations.Jobs.Executions.List(parent).Pages(ctx, func(p *run.GoogleCloudRunV2ListExecutionsResponse) error {
		for _, e := range p.Executions {
			if e != nil && e.CompletionTime == "" {
				return errExecutionRunning
			}
		}
		return nil
	})
	switch {
	case errors.Is(err, errExecutionRunning):
		return true, true, ""
	case err != nil && !notFound(err):
		return false, false, fmt.Sprintf("%v. Ask it by hand with `gcloud run jobs executions list --project %s --region %s --job %s`", err, gcpProject, region, job)
	}
	return false, true, ""
}

// JobHasExecutions is whether job has any execution at all, finished or not,
// and answered=false for a question that could not be read. A job a create
// failed on has never been run; one with a past execution is not that job.
func JobHasExecutions(ctx context.Context, c *Clients, gcpProject, region, job string) (has, answered bool, warning string) {
	if c == nil || c.Run == nil {
		return false, false, fmt.Sprintf("whether job %s has executions could not be read (%v)", job, errNoRunClient)
	}
	parent := "projects/" + gcpProject + "/locations/" + region + "/jobs/" + job
	err := c.Run.Projects.Locations.Jobs.Executions.List(parent).Pages(ctx, func(p *run.GoogleCloudRunV2ListExecutionsResponse) error {
		for _, e := range p.Executions {
			if e != nil {
				return errExecutionRunning
			}
		}
		return nil
	})
	switch {
	case errors.Is(err, errExecutionRunning):
		return true, true, ""
	case err != nil && !notFound(err):
		return false, false, err.Error()
	}
	return false, true, ""
}
