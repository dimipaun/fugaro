package gcpfake

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/backend"
)

// Run is a stateful fake of the Cloud Run Admin v2 calls Fugaro makes:
// jobs.run, jobs get, list, patch, delete and getIamPolicy, operations get
// (of a patch or a delete), and executions get, list (including across
// jobs/-) and cancel.
//
// It stores executions by (job, short name), so it accepts a name in any
// form: full with the project ID, full with ProjectNumber, or short when the
// job is known from the path. Names it returns use ProjectNumber when set,
// else the project in the request path.
//
// Known differences from real Cloud Run: execution names end in a counter
// (<job>-1, <job>-2, …), not a random suffix; states change only through
// SetState and cancel; cancelling a finished execution answers 400
// FAILED_PRECONDITION, which the docs don't specify (the live test confirms);
// and a :run of a job registered as a shared project job (AddProjectJob)
// without FUGARO_RUN is refused, where Cloud Run would start an execution
// nothing can be attributed to.
type Run struct {
	*Server

	// OnRun, when set, is called synchronously for every successful :run.
	// Once the fake may be serving, set it with SetOnRun.
	OnRun func(c RunCall)
	// FailRunWith, when non-zero, makes :run answer that HTTP status
	// without creating anything.
	FailRunWith int
	// FailListWith and FailDeleteWith, when non-zero, make jobs.list and
	// jobs.delete answer that HTTP status, changing nothing. They are what
	// pins the degradation of a refused label read (infra.Orphans) and the
	// delete's own 403.
	FailListWith, FailDeleteWith int
	// FailExecutionsListWith, when non-zero, makes executions.list answer that
	// HTTP status.
	FailExecutionsListWith int
	// FailPolicyOf, when set, makes jobs:getIamPolicy of the jobs it names
	// answer that HTTP status: one job's policy unreadable while the others
	// read, which is what doctor's launch-route-jobs check degrades on. Set it
	// before the fake serves.
	FailPolicyOf map[string]int
	// FailServiceOf makes services get of the services it names answer that status.
	FailServiceOf map[string]int
	// StalledServiceOf makes the newest revision of the services it names one that
	// never became ready, while the revisions before it serve.
	StalledServiceOf map[string]bool
	// FailGetOf makes jobs get of the jobs it names answer that HTTP status.
	// Set it before the fake serves.
	FailGetOf map[string]int
	// ConflictOnSet, by job name, is how many jobs:setIamPolicy calls answer
	// 409 (and move the etag, as a concurrent writer would) before one lands.
	ConflictOnSet map[string]int
	// LoopListToken, when set, makes jobs.list answer with a nextPageToken it
	// repeats on every page: the server bug a walk with no repeated-token
	// guard follows forever, which is what the launch-route-jobs check's own bound
	// is written against.
	LoopListToken bool
	// EndlessListToken, when set, makes jobs.list answer with a
	// nextPageToken that is never empty and never the one it was given: a
	// listing that never ends without ever repeating a token, which only a
	// page cap ends.
	EndlessListToken bool
	// HeldOn is what jobs:testIamPermissions reports the caller holds, by
	// job name (by default nothing): the view of a launcher, who may not
	// read a job's policy but may ask what it can do on the job.
	HeldOn map[string][]string
	// ProjectNumber, when set, replaces the project ID in every name the
	// fake returns, as the real API may.
	ProjectNumber string
	// BadRunMetadata makes a successful :run (the execution is created)
	// answer with operation metadata the client can't read.
	BadRunMetadata bool
	// Project and Region locate the names Start returns, which no request
	// path supplies; they default to "fake-project" and "fake-region".
	Project, Region string

	mu       sync.Mutex
	requests []RunCall
	deletes  []string
	jobs     map[string]*runJob
	execs    map[execKey]*runExec
	seq      int
	ops      int
	patches  []map[string]any
	faults   JobFaults
	pending  map[string]*runOp // a patch's operations by name
	// projectJobs are the jobs registered as shared project jobs, by name
	// (AddProjectJob): one job per (profile, provider, account), shared by
	// every repository admitted to the profile (design §4.1).
	projectJobs map[string]projectJobTriple
	// policies are the jobs' own IAM policies, by job name (SetJobPolicy):
	// who may start each job, which is the grant surface doctor reads
	// (plan task 3.5 step 1). A job with no entry serves an empty policy.
	policies map[string][]Binding
	// policyEtags and policySets back jobs:setIamPolicy: a set carrying any
	// etag but the current one is refused with 409, as IAM does.
	policyEtags map[string]int
	policySets  map[string][]Binding
	// defaultEnv, when set, is the container environment every job this fake
	// creates is given (SetDefaultJobEnv): the environment of the jobs of one
	// installation, whose deploy wrote the budget database into each of them.
	defaultEnv map[string]string
	// serviceURIs are the Cloud Run services this fake knows, by short name:
	// the URI it answers a service get with. A service it was not told about
	// answers the 404 an installation that deployed none answers, which is
	// what every rig that never deployed the credentials service wants.
	serviceURIs map[string]string
	// serviceImages are the images the serving revisions of a service run, by
	// short name (SetServiceImages).
	serviceImages map[string][]string
	serviceEnv    map[string]map[string]string
	// servicePolicies is what services:getIamPolicy answers, by short name
	// (SetServicePolicy); a service with none is a 404.
	servicePolicies map[string][]Binding
}

// projectJobTriple is the (profile, provider, account) a shared project
// job's name was computed from (plan task 3.4 step 4). The fake cannot
// compute the name itself — internal/backend/gcp's own tests import this
// package, so importing it back is an import cycle — and a second copy of
// the naming rule here would be a second rule (R2-5). The name is therefore
// the caller's, and the triple is what this records.
type projectJobTriple struct {
	profile, provider, account string
}

// JobFaults inject failures into jobs get and patch and into a patch's
// operation. The zero value injects none.
type JobFaults struct {
	// GetStatus and PatchStatus, when non-zero, make jobs get and jobs
	// patch answer that HTTP status, changing nothing.
	GetStatus, PatchStatus int
	// GetError, when set, is the message jobs get's error carries instead
	// of the default "injected failure". A test that asks whether a caller
	// repeated an error's own text needs text it can recognise: the status
	// alone ("500") is in every name a temp directory can carry, and the
	// default message is every other fault's too.
	GetError string
	// Polls is how many operations get answer not done before the patch's
	// operation is done; when it is non-zero the patch itself answers not
	// done, and the job changes only when the operation is done.
	Polls int
	// OpError, when set, ends the patch's operation with this error, and
	// the job is left unchanged.
	OpError string
	// DeletePolls is how many operations get answer not done before a
	// job delete's operation is done, and DeleteOpError, when set, ends
	// that operation with this error, leaving the job in place. Both are
	// the delete's own, apart from the patch's Polls and OpError.
	DeletePolls   int
	DeleteOpError string
	// OpStatus, when non-zero, makes operations get answer that HTTP
	// status, changing nothing and leaving the operation pending. The read
	// is the same one for a patch's operation and a delete's, so it covers
	// both.
	OpStatus int
}

type runOp struct {
	polls int    // operations get still to answer not done
	err   string // the operation's error when done
	apply func() // the patch's change, made when the operation is done without error
}

// done finishes op: its change is made unless it failed; f.mu is held.
func (op *runOp) done() {
	if op.err == "" && op.apply != nil {
		op.apply()
		op.apply = nil
	}
}

// RunCall is one jobs.run request.
type RunCall struct {
	Execution string // the short name, as Cloud Run hands CLOUD_RUN_EXECUTION to the container
	Job       string
	Env       map[string]string // the override's env
	Args      []string          // the override's container args
	Timeout   string            // the override's task timeout ("2820s"), empty when none
}

// labelMap is the job's labels, from the fields or from a body SetJobJSON
// stored.
func (j *runJob) labelMap() map[string]string {
	if j.labels != nil {
		return j.labels
	}
	raw, _ := j.raw["labels"].(map[string]any)
	out := make(map[string]string, len(raw))
	for k, v := range raw {
		if s, ok := v.(string); ok {
			out[k] = s
		}
	}
	return out
}

type runJob struct {
	cpu, memory string
	timeout     time.Duration // the task template's timeout; zero is unset
	labels      map[string]string
	image       string
	env         map[string]string // the container's env
	// secretRefs are the env entries that mount a secret, by variable: they
	// stand beside env in jobs get's answer, under the same field, and a job
	// carries both (deploy/terraform/gcp/modules/workflow/job.tf).
	secretRefs map[string]string
	n          int
	etag       int
	// account is the template's service account email, when set.
	account string
	// raw, when set, is the whole job as jobs get returns it (etag aside):
	// what SetJobJSON stored or a patch sent. It wins over the fields above
	// for jobs get.
	raw map[string]any
}

type execKey struct{ job, short string }

type runExec struct {
	key                         execKey
	seq                         int
	state                       backend.State
	timeout                     string            // the task timeout override the execution was created with
	env                         map[string]string // the override env the execution was created with
	created, started, completed time.Time
}

// NewRun starts a Cloud Run fake that lives until the test ends.
func NewRun(t *testing.T) *Run {
	t.Helper()
	f := &Run{jobs: map[string]*runJob{}, execs: map[execKey]*runExec{}, pending: map[string]*runOp{}, policies: map[string][]Binding{}, policyEtags: map[string]int{}, policySets: map[string][]Binding{}, serviceURIs: map[string]string{}, serviceImages: map[string][]string{}, servicePolicies: map[string][]Binding{}}
	f.Server = newServer(t, f.handle)
	return f
}

// AddServiceURI makes a Cloud Run service of this project exist, served on uri:
// the answer a services get carries, and the address a caller reads a
// credentials service's own URL out of (internal/cli's address fence). A
// service this fake was not told about is the 404 of an installation that
// deployed none.
func (f *Run) AddServiceURI(name, uri string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.serviceURIs[name] = uri
}

// SetServicePolicy is the policy services:getIamPolicy answers for a service.
// FailPolicyOf fails it by the same name.
func (f *Run) SetServicePolicy(name string, bindings ...Binding) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.servicePolicies[name] = bindings
}

// SetServiceImages makes the service exist and serve one revision per image: a
// single image takes all the traffic through the latest-revision target, several
// split it by revision, which is what a roll-out in progress looks like. A
// revisions get answers each image, and the template carries the first.
func (f *Run) SetServiceImages(name string, images ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.serviceImages[name] = images
}

// SetServiceEnv makes the service exist with env in its template's container.
func (f *Run) SetServiceEnv(name string, env map[string]string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.serviceEnv == nil {
		f.serviceEnv = map[string]map[string]string{}
	}
	f.serviceEnv[name] = env
}

// SetJobPolicy sets job name's IAM policy: who may start it, as
// jobs:getIamPolicy serves it. The role strings are the caller's, because a
// custom role's full name is projects/<p>/roles/<id>.
func (f *Run) SetJobPolicy(name string, bindings ...Binding) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.policies[name] = cloneBindings(bindings)
}

// SetDefaultJobEnv makes every job this fake creates from now on carry env as
// its container's environment. A caller whose jobs all belong to one
// installation says here what that installation's deploy writes into each of
// them (internal/infra's budgetEnv), so that a test about a launch does not
// have to repeat it at every AddJob: a launch reads a deployed job's
// environment back (a job that carries no database address is one that
// predates the database), and a job created without this is exactly that state.
// A job created before this call, and one SetJobJSON replaces, keep what they
// have.
func (f *Run) SetDefaultJobEnv(env map[string]string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.defaultEnv = maps.Clone(env)
}

// ClearJobEnvKey takes key out of the default environment and out of every job
// the fake has created, so a caller that means the installation recomposed its
// jobs without an entry says so once (a root applied with the credentials
// service off is the one a launch fixture means this with). A job's other
// entries keep their values.
func (f *Run) ClearJobEnvKey(key string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.defaultEnv, key)
	for _, j := range f.jobs {
		if j.env == nil {
			continue
		}
		delete(j.env, key)
		j.raw = nil
	}
}

// AddJob creates a job with the given CPU and memory limits.
func (f *Run) AddJob(name string, cpu, memory string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.jobs[name] = &runJob{cpu: cpu, memory: memory, env: maps.Clone(f.defaultEnv)}
}

// AddProjectJob registers the shared project job of (profile, provider,
// account) — name, which the caller computes — with the given CPU and memory
// limits: one Cloud Run job shared by every repository admitted to the
// profile (design §4.1, plan task 3.4 step 4).
//
// A project job is what makes the fake hold a launch to the one rule a
// shared job has: the job's name no longer says which run it is, so an
// execution of it must be launched with FUGARO_RUN. Real Cloud Run accepts
// such a launch and starts a run nothing can be attributed to; the fake
// refuses it, as it does for the other name and shape mistakes Cloud Run
// would accept (the "known differences" above).
func (f *Run) AddProjectJob(name, profile, provider, account, cpu, memory string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.projectJobs == nil {
		f.projectJobs = map[string]projectJobTriple{}
	}
	f.projectJobs[name] = projectJobTriple{profile: profile, provider: provider, account: account}
	f.jobs[name] = &runJob{cpu: cpu, memory: memory, env: maps.Clone(f.defaultEnv)}
}

// ProjectJobOf reports the (profile, provider, account) name was registered
// as a shared project job with, and whether it is one at all. A test asks
// the fake what a launcher selected, rather than comparing against a name it
// computed itself: the triple is what the launcher had to resolve.
func (f *Run) ProjectJobOf(name string) (profile, provider, account string, ok bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	t, ok := f.projectJobs[name]
	return t.profile, t.provider, t.account, ok
}

// SetJob creates job name, or updates it, with labels and its container's
// image, as jobs get reports them.
func (f *Run) SetJob(name string, labels map[string]string, image string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	j := f.jobs[name]
	if j == nil {
		j = &runJob{cpu: "1", memory: "512Mi"}
		f.jobs[name] = j
	}
	j.labels, j.image, j.raw = maps.Clone(labels), image, nil
}

// SetJobAccount sets the service account email job name's template runs as.
func (f *Run) SetJobAccount(name, email string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if j := f.jobs[name]; j != nil {
		j.account = email
	}
}

// SetJobJSON creates job name, or replaces it, with body as the whole job
// jobs get returns (with the fake's etag in place of body's), every field
// and zero value kept, those the Go client doesn't model too. A patch then
// replaces the whole body, as Cloud Run's jobs.patch replaces the job.
// SetJob, SetJobEnv and SetJobTimeout drop the body.
func (f *Run) SetJobJSON(name, body string) {
	raw, err := decodeJSON([]byte(body))
	if err != nil {
		f.t.Fatalf("gcpfake: SetJobJSON(%q): %v", name, err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	j := f.jobs[name]
	if j == nil {
		j = &runJob{cpu: "1", memory: "512Mi"}
		f.jobs[name] = j
	}
	j.raw = raw
}

// JobJSON is job name as jobs get would return it in project and region.
func (f *Run) JobJSON(project, region, name string) map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.jobs[name] == nil {
		f.t.Fatalf("gcpfake: JobJSON(%q): no such job", name)
	}
	return f.jobBody(project, region, name)
}

// SetJobFaults sets the failures jobs get and patch inject.
func (f *Run) SetJobFaults(j JobFaults) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.faults = j
}

// decodeJSON decodes a JSON object without loss: numbers stay json.Number.
func decodeJSON(b []byte) (map[string]any, error) {
	d := json.NewDecoder(strings.NewReader(string(b)))
	d.UseNumber()
	var m map[string]any
	if err := d.Decode(&m); err != nil {
		return nil, err
	}
	if d.More() {
		return nil, fmt.Errorf("trailing data after the object")
	}
	return m, nil
}

// cloneJSON deep-copies a decoded JSON value.
func cloneJSON(v any) any {
	switch v := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(v))
		for k, x := range v {
			out[k] = cloneJSON(x)
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, x := range v {
			out[i] = cloneJSON(x)
		}
		return out
	default:
		return v
	}
}

// SetJobEnv sets the env of job's container, as jobs get reports it.
func (f *Run) SetJobEnv(job string, env map[string]string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	j := f.jobs[job]
	if j == nil {
		f.t.Fatalf("gcpfake: SetJobEnv(%q): no such job", job)
	}
	j.env, j.raw = maps.Clone(env), nil
}

// SetJobSecretRefs sets the secret-backed env of job's container, as jobs get
// reports it: one env entry per variable, each a value_source.secret_key_ref
// naming container and version latest, and no value at all — the shape a real
// job's mounted secret has (deploy/terraform/gcp/modules/workflow/job.tf), and
// the shape doctor's workflow-secret-mount report reads. It stands beside
// SetJobEnv rather than replacing it: a job's container carries both kinds of
// entry in one env list, which is what a real job's does, so a test can set the
// plain variables and the mounts of one job and read them back together.
func (f *Run) SetJobSecretRefs(job string, refs map[string]string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	j := f.jobs[job]
	if j == nil {
		f.t.Fatalf("gcpfake: SetJobSecretRefs(%q): no such job", job)
	}
	j.secretRefs, j.raw = maps.Clone(refs), nil
}

// SetJobTimeout sets the task timeout the fake reports for job in jobs.list.
func (f *Run) SetJobTimeout(job string, d time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	j := f.jobs[job]
	if j == nil {
		f.t.Fatalf("gcpfake: SetJobTimeout(%q): no such job", job)
	}
	j.timeout, j.raw = d, nil
}

// RunRequests returns every :run request the fake has answered, refused ones
// included, oldest first. A refused request has no Execution.
func (f *Run) RunRequests() []RunCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]RunCall(nil), f.requests...)
}

// JobDeletes are the names jobs.delete was called with, in order, refused
// attempts included: a test asserting that no delete was attempted reads
// this, and one asserting a delete happened reads the job's own absence
// (HasJob).
func (f *Run) JobDeletes() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.deletes...)
}

// HasJob reports whether the fake still holds job name.
func (f *Run) HasJob(name string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.jobs[name] != nil
}

// SetOnRun sets OnRun under the fake's lock. Use it instead of assigning
// OnRun when the fake is already serving, as when the requests come from a
// child process: the race detector can't see that such an assignment
// happened before them.
func (f *Run) SetOnRun(fn func(RunCall)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.OnRun = fn
}

// Start creates a pending execution of job directly, as another tool would,
// and returns its full name, in Project (or ProjectNumber) and Region.
func (f *Run) Start(job string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	x := f.create(job)
	if x == nil {
		f.t.Fatalf("gcpfake: Start(%q): no such job", job)
	}
	project, region := f.Project, f.Region
	if project == "" {
		project = "fake-project"
	}
	if region == "" {
		region = "fake-region"
	}
	return f.name(project, region, x.key)
}

// StartWithEnv is Start with the override env a launch would have set
// (FUGARO_RUN, say), which the execution then reports in its template.
func (f *Run) StartWithEnv(job string, env map[string]string) string {
	name := f.Start(job)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lookup(name, "").env = env
	return name
}

// create adds an execution of job; f.mu is held. It is nil for an unknown job.
func (f *Run) create(job string) *runExec {
	j := f.jobs[job]
	if j == nil {
		return nil
	}
	j.n++
	f.seq++
	x := &runExec{key: execKey{job, fmt.Sprintf("%s-%d", job, j.n)}, seq: f.seq, state: backend.StatePending, created: time.Now()}
	f.execs[x.key] = x
	return x
}

// SetState moves an execution (named in any form) to s, setting its start
// and completion times as Cloud Run would.
func (f *Run) SetState(exec string, s backend.State) {
	f.mu.Lock()
	defer f.mu.Unlock()
	x := f.lookup(exec, "")
	if x == nil {
		f.t.Fatalf("gcpfake: SetState(%q): no such execution", exec)
	}
	x.set(s)
}

// SetCreated back-dates (or post-dates) an execution's create time. The
// listing still orders by creation sequence, so a test can build a
// wildcard listing that isn't sorted by create time across jobs.
func (f *Run) SetCreated(exec string, t time.Time) {
	f.mu.Lock()
	defer f.mu.Unlock()
	x := f.lookup(exec, "")
	if x == nil {
		f.t.Fatalf("gcpfake: SetCreated(%q): no such execution", exec)
	}
	x.created = t
}

// State reports an execution's state.
func (f *Run) State(exec string) backend.State {
	f.mu.Lock()
	defer f.mu.Unlock()
	x := f.lookup(exec, "")
	if x == nil {
		f.t.Fatalf("gcpfake: State(%q): no such execution", exec)
	}
	return x.state
}

// Executions returns the short names of every execution, oldest first.
func (f *Run) Executions() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	all := f.sorted("")
	out := make([]string, len(all))
	for i, x := range all {
		out[len(all)-1-i] = x.key.short
	}
	return out
}

func (x *runExec) set(s backend.State) {
	now := time.Now()
	x.state = s
	if s != backend.StatePending && x.started.IsZero() {
		x.started = now
	}
	if s.Terminal() && x.completed.IsZero() {
		x.completed = now
	}
	if !s.Terminal() {
		x.completed = time.Time{}
	}
	if s == backend.StatePending {
		x.started = time.Time{}
	}
}

// lookup finds an execution by full name, or by short name within job (any
// job when job is empty); f.mu is held.
//
// A full name is parsed with CloudRunCodec, never with backend.ParseExecution:
// this fake speaks Cloud Run only, and the build knows a second backend whose
// names are six fields (a Batch job) against Cloud Run's eight. Parsing with
// every codec made a six-field name -- a Batch job, or a Cloud Run request
// missing its /executions/<e> -- read as an execution of the empty name,
// which answered 404 where the fake must fail the test instead.
func (f *Run) lookup(name, job string) *runExec {
	if id, ok := backend.CloudRunCodec().Parse(name); ok {
		return f.execs[execKey{id.Job, id.Name}]
	}
	if strings.Contains(name, "/") {
		return nil
	}
	if job != "" {
		return f.execs[execKey{job, name}]
	}
	var found *runExec
	for k, x := range f.execs {
		if k.short == name {
			if found != nil {
				f.t.Fatalf("gcpfake: short execution name %q is ambiguous", name)
			}
			found = x
		}
	}
	return found
}

// sorted returns job's executions (every job's when job is "-" or ""),
// newest first; f.mu is held.
func (f *Run) sorted(job string) []*runExec {
	var out []*runExec
	for _, x := range f.execs {
		if job == "" || job == "-" || x.key.job == job {
			out = append(out, x)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].seq > out[j].seq })
	return out
}

func (f *Run) project(p string) string {
	if f.ProjectNumber != "" {
		return f.ProjectNumber
	}
	return p
}

func (f *Run) name(project, region string, k execKey) string {
	return backend.ExecID{GCPProject: f.project(project), Region: region, Job: k.job, Name: k.short}.String()
}

func stamp(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339Nano)
}

// render is the execution's REST form; f.mu is held.
func (f *Run) render(project, region string, x *runExec) map[string]any {
	j := f.jobs[x.key.job]
	container := map[string]any{
		"image":     "fake/" + x.key.job,
		"resources": map[string]any{"limits": map[string]string{"cpu": j.cpu, "memory": j.memory}},
	}
	// The execution's environment is the job's own with the run's overrides
	// merged over it, name by name, which is what the API does with
	// overrides.containerOverrides (the fake used to report the override
	// alone, which read as "the job sets nothing" to anything that looked at
	// an execution's env).
	env := make(map[string]string, len(j.env)+len(x.env))
	for k, v := range j.env {
		env[k] = v
	}
	for k, v := range x.env {
		env[k] = v
	}
	if len(env) > 0 {
		var out []map[string]string
		for _, name := range slices.Sorted(maps.Keys(env)) {
			out = append(out, map[string]string{"name": name, "value": env[name]})
		}
		container["env"] = out
	}
	e := map[string]any{
		"name":       f.name(project, region, x.key),
		"job":        x.key.job,
		"createTime": stamp(x.created),
		"taskCount":  1,
		"logUri": "https://console.cloud.google.com/run/jobs/executions/details/" + region + "/" + x.key.short +
			"/tasks?project=" + url.QueryEscape(f.project(project)),
		"template": map[string]any{"containers": []any{container}},
	}
	if s := stamp(x.started); s != "" {
		e["startTime"] = s
	}
	if s := stamp(x.completed); s != "" {
		e["completionTime"] = s
	}
	switch x.state {
	case backend.StateRunning:
		e["runningCount"] = 1
	case backend.StateSucceeded:
		e["succeededCount"] = 1
	case backend.StateFailed:
		e["failedCount"] = 1
	case backend.StateCancelled:
		e["cancelledCount"] = 1
	}
	return e
}

// jobPath parses projects/<p>/locations/<r>/jobs/<j>.
func jobPath(p string) (project, region, job string, ok bool) {
	f := strings.Split(p, "/")
	if len(f) != 6 || f[0] != "projects" || f[2] != "locations" || f[4] != "jobs" || f[1] == "" || f[3] == "" || f[5] == "" {
		return "", "", "", false
	}
	return f[1], f[3], f[5], true
}

func (f *Run) handle(w http.ResponseWriter, r *http.Request, body []byte) {
	p, ok := strings.CutPrefix(r.URL.Path, "/v2/")
	if !ok {
		f.unhandled(w, r)
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	switch {
	case r.Method == http.MethodGet && strings.Contains(p, "/services/") && !strings.Contains(p, ":"):
		// A service this rig deployed (AddServiceURI, SetServiceImages) answers
		// its own record; any other answer is the 404 of an installation that
		// deployed none.
		rest := p[strings.LastIndex(p, "/services/")+len("/services/"):]
		name, rev, isRev := strings.Cut(rest, "/revisions/")
		if code := f.FailServiceOf[name]; code != 0 {
			writeError(w, code, http.StatusText(code), "injected failure")
			return
		}
		images := f.serviceImages[name]
		if isRev {
			i, err := strconv.Atoi(strings.TrimPrefix(rev, "rev-"))
			if err != nil || i < 0 || i >= len(images) {
				writeError(w, http.StatusNotFound, "NOT_FOUND", "Revision not found.")
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"name": p, "containers": []any{map[string]any{"image": images[i]}}})
			return
		}
		uri, hasURI := f.serviceURIs[name]
		env, hasEnv := f.serviceEnv[name]
		if !hasURI && !hasEnv && len(images) == 0 {
			writeError(w, http.StatusNotFound, "NOT_FOUND", "Service not found.")
			return
		}
		body := map[string]any{"name": p, "uri": uri}
		if len(images) > 0 {
			base := p[:strings.LastIndex(p, "/services/")+len("/services/")] + name + "/revisions/rev-"
			traffic := []any{map[string]any{"type": "TRAFFIC_TARGET_ALLOCATION_TYPE_LATEST", "percent": 100}}
			if len(images) > 1 {
				traffic = nil
				for i := range images {
					traffic = append(traffic, map[string]any{"type": "TRAFFIC_TARGET_ALLOCATION_TYPE_REVISION", "percent": 100 / len(images), "revision": base + strconv.Itoa(i)})
				}
			}
			body["latestReadyRevision"], body["latestCreatedRevision"] = base+"0", base+"0"
			if f.StalledServiceOf[name] {
				body["latestCreatedRevision"] = base + "stalled"
			}
			body["template"] = map[string]any{"containers": []any{map[string]any{"image": images[0]}}}
			body["traffic"] = traffic
		}
		if hasEnv {
			c := map[string]any{"env": []any{}}
			if len(images) > 0 {
				c["image"] = images[0]
			}
			for k, v := range env {
				c["env"] = append(c["env"].([]any), map[string]any{"name": k, "value": v})
			}
			body["template"] = map[string]any{"containers": []any{c}}
		}
		writeJSON(w, http.StatusOK, body)
	case r.Method == http.MethodPost && strings.HasSuffix(p, ":testIamPermissions"):
		f.testJobPermissions(w, r, strings.TrimSuffix(p, ":testIamPermissions"), body)
	case r.Method == http.MethodPost && strings.HasSuffix(p, ":run"):
		f.run(w, r, strings.TrimSuffix(p, ":run"), body)
	case r.Method == http.MethodPost && strings.HasSuffix(p, ":cancel"):
		id, ok := backend.CloudRunCodec().Parse(strings.TrimSuffix(p, ":cancel"))
		if !ok {
			f.unhandled(w, r)
			return
		}
		x := f.execs[execKey{id.Job, id.Name}]
		if x == nil {
			writeError(w, http.StatusNotFound, "NOT_FOUND", "execution not found")
			return
		}
		if x.state.Terminal() {
			// The docs don't say; FAILED_PRECONDITION is the API's usual
			// answer for a finished resource. The live test confirms it.
			writeError(w, http.StatusBadRequest, "FAILED_PRECONDITION", "execution "+id.Name+" has already completed")
			return
		}
		x.set(backend.StateCancelled)
		f.ops++
		writeJSON(w, http.StatusOK, map[string]any{
			"name":     fmt.Sprintf("projects/%s/locations/%s/operations/%d", f.project(id.GCPProject), id.Region, f.ops),
			"metadata": f.withType(f.render(id.GCPProject, id.Region, x)),
		})
	case r.Method == http.MethodGet && strings.HasSuffix(p, "/jobs"):
		f.listJobs(w, r, strings.TrimSuffix(p, "/jobs"))
	case r.Method == http.MethodGet && strings.HasSuffix(p, "/executions"):
		if f.FailExecutionsListWith != 0 {
			writeError(w, f.FailExecutionsListWith, http.StatusText(f.FailExecutionsListWith), "injected failure")
			return
		}
		f.list(w, r, strings.TrimSuffix(p, "/executions"))
	case r.Method == http.MethodPatch && isJobPath(p):
		f.patchJob(w, r, p, body)
	case r.Method == http.MethodDelete && isJobPath(p):
		f.deleteJob(w, p)
	case r.Method == http.MethodPost && strings.HasSuffix(p, ":setIamPolicy"):
		f.setJobIamPolicy(w, strings.TrimSuffix(p, ":setIamPolicy"), body)
	case r.Method == http.MethodGet && strings.Contains(p, "/services/") && strings.HasSuffix(p, ":getIamPolicy"):
		name := strings.TrimSuffix(p[strings.LastIndex(p, "/services/")+len("/services/"):], ":getIamPolicy")
		bindings, ok := f.servicePolicies[name]
		if code := f.FailPolicyOf[name]; code != 0 {
			writeError(w, code, http.StatusText(code), "injected failure")
		} else if !ok {
			writeError(w, http.StatusNotFound, "NOT_FOUND", "service not found")
		} else {
			servePolicyEtag(w, r.URL.Query(), bindings, "BwX1")
		}
	case r.Method == http.MethodGet && strings.HasSuffix(p, ":getIamPolicy"):
		f.getJobIamPolicy(w, r, strings.TrimSuffix(p, ":getIamPolicy"))
	case r.Method == http.MethodGet && isJobPath(p):
		f.getJob(w, p)
	case r.Method == http.MethodGet && strings.Contains(p, "/operations/"):
		f.getOp(w, p)
	case r.Method == http.MethodGet:
		id, ok := backend.CloudRunCodec().Parse(p)
		if !ok {
			f.unhandled(w, r)
			return
		}
		x := f.execs[execKey{id.Job, id.Name}]
		if x == nil {
			writeError(w, http.StatusNotFound, "NOT_FOUND", "execution not found")
			return
		}
		writeJSON(w, http.StatusOK, f.render(id.GCPProject, id.Region, x))
	default:
		f.unhandled(w, r)
	}
}

func isJobPath(p string) bool {
	_, _, job, ok := jobPath(p)
	return ok && job != "-"
}

// getJobIamPolicy answers jobs:getIamPolicy for the job the path names: the
// policy SetJobPolicy stored, empty when none is stored. A job the fake does
// not have is 404, as the path's own job get is.
func (f *Run) getJobIamPolicy(w http.ResponseWriter, r *http.Request, p string) {
	_, _, name, ok := jobPath(p)
	if !ok || f.jobs[name] == nil {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "job not found")
		return
	}
	if code := f.FailPolicyOf[name]; code != 0 {
		writeError(w, code, http.StatusText(code), "injected failure")
		return
	}
	servePolicyEtag(w, r.URL.Query(), f.policies[name], fmt.Sprintf("BwX%d", f.policyEtags[name]))
}

// setJobIamPolicy answers jobs:setIamPolicy: the body's policy replaces the
// job's whole policy when its etag is the current one.
func (f *Run) setJobIamPolicy(w http.ResponseWriter, p string, body []byte) {
	_, _, name, ok := jobPath(p)
	if !ok || f.jobs[name] == nil {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "job not found")
		return
	}
	var req struct {
		Policy struct {
			Etag     string    `json:"etag"`
			Bindings []Binding `json:"bindings"`
		} `json:"policy"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error())
		return
	}
	if f.ConflictOnSet[name] > 0 {
		f.ConflictOnSet[name]--
		f.policyEtags[name]++
	}
	if req.Policy.Etag != fmt.Sprintf("BwX%d", f.policyEtags[name]) {
		writeError(w, http.StatusConflict, "ABORTED", "the policy changed since it was read")
		return
	}
	f.policies[name] = req.Policy.Bindings
	f.policyEtags[name]++
	f.policySets[name] = cloneBindings(req.Policy.Bindings)
	writeJSON(w, http.StatusOK, map[string]any{"etag": fmt.Sprintf("BwX%d", f.policyEtags[name])})
}

// PolicySetOf is the policy the last jobs:setIamPolicy of job name carried,
// nil when none was made.
func (f *Run) PolicySetOf(name string) []Binding {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.policySets[name]
}

// testJobPermissions answers jobs:testIamPermissions: the asked permissions
// HeldOn grants on the job. A job the fake does not have is 404.
func (f *Run) testJobPermissions(w http.ResponseWriter, r *http.Request, p string, body []byte) {
	_, _, name, ok := jobPath(p)
	if !ok || f.jobs[name] == nil {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "job not found")
		return
	}
	var req struct {
		Permissions []string `json:"permissions"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error())
		return
	}
	got := []string{}
	for _, perm := range req.Permissions {
		if slices.Contains(f.HeldOn[name], perm) {
			got = append(got, perm)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"permissions": got})
}

// getJob answers jobs get: the stored body when there is one, else the
// job's labels and its template (the container's image and limits, and the
// task timeout when set).
func (f *Run) getJob(w http.ResponseWriter, p string) {
	project, region, name, _ := jobPath(p)
	if code := f.FailGetOf[name]; code != 0 {
		writeError(w, code, http.StatusText(code), "injected failure")
		return
	}
	if f.faults.GetStatus != 0 {
		msg := f.faults.GetError
		if msg == "" {
			msg = "injected failure"
		}
		writeError(w, f.faults.GetStatus, http.StatusText(f.faults.GetStatus), msg)
		return
	}
	if f.jobs[name] == nil {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "Resource '"+name+"' of kind 'JOB' in region '"+region+"' in project '"+project+"' does not exist.")
		return
	}
	writeJSON(w, http.StatusOK, f.jobBody(project, region, name))
}

// jobBody is job name's jobs get answer; f.mu is held.
func (f *Run) jobBody(project, region, name string) map[string]any {
	j := f.jobs[name]
	if j.raw != nil {
		out := cloneJSON(j.raw).(map[string]any)
		out["etag"] = fmt.Sprintf("e%d", j.etag)
		return out
	}
	container := map[string]any{
		"image":     j.image,
		"resources": map[string]any{"limits": map[string]any{"cpu": j.cpu, "memory": j.memory}},
	}
	if len(j.env) > 0 || len(j.secretRefs) > 0 {
		names := make([]string, 0, len(j.env)+len(j.secretRefs))
		for k := range j.env {
			names = append(names, k)
		}
		for k := range j.secretRefs {
			names = append(names, k)
		}
		slices.Sort(names)
		var env []any
		for _, k := range slices.Compact(names) {
			// A name both maps carry is one entry, and a mount is what a job
			// that names a secret container for a variable has.
			if secret, ok := j.secretRefs[k]; ok {
				env = append(env, map[string]any{"name": k, "valueSource": map[string]any{
					"secretKeyRef": map[string]any{"secret": secret, "version": "latest"}}})
				continue
			}
			env = append(env, map[string]any{"name": k, "value": j.env[k]})
		}
		container["env"] = env
	}
	task := map[string]any{"containers": []any{container}, "maxRetries": 0}
	if j.account != "" {
		task["serviceAccount"] = j.account
	}
	if j.timeout > 0 {
		task["timeout"] = fmt.Sprintf("%ds", int(j.timeout/time.Second))
	}
	out := map[string]any{"name": "projects/" + f.project(project) + "/locations/" + region + "/jobs/" + name,
		"template": map[string]any{"taskCount": 1, "template": task}}
	if len(j.labels) > 0 {
		out["labels"] = maps.Clone(j.labels)
	}
	out["etag"] = fmt.Sprintf("e%d", j.etag)
	return out
}

// deleteJob is jobs.delete: the job goes away when the operation it returns
// is done, so a test can hold the operation open (JobFaults.DeletePolls) and
// watch the client wait for it. A job that is not there is 404, as the real
// API answers a second delete of the same job.
func (f *Run) deleteJob(w http.ResponseWriter, p string) {
	project, region, name, _ := jobPath(p)
	f.deletes = append(f.deletes, name)
	if f.FailDeleteWith != 0 {
		writeError(w, f.FailDeleteWith, http.StatusText(f.FailDeleteWith), "injected failure")
		return
	}
	if f.jobs[name] == nil {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "job "+name+" not found")
		return
	}
	f.ops++
	opName := fmt.Sprintf("projects/%s/locations/%s/operations/%d", f.project(project), region, f.ops)
	op := &runOp{polls: f.faults.DeletePolls, err: f.faults.DeleteOpError, apply: func() { delete(f.jobs, name) }}
	f.pending[opName] = op
	if op.polls > 0 {
		writeJSON(w, http.StatusOK, map[string]any{"name": opName})
		return
	}
	op.done()
	writeJSON(w, http.StatusOK, opBody(opName, op))
}

// Patches are the bodies of the jobs patch requests the fake accepted.
func (f *Run) Patches() []map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.patches)
}

// patchJob is jobs.patch: the whole job comes back, carrying the etag jobs
// get gave; a stale one is refused (409 ABORTED), as the real API refuses a
// conflicting update. The body replaces the whole stored job, as the real
// API replaces the job (it has no update mask), so a field the body leaves
// out is gone from the next jobs get. A body whose name is another job's
// and any updateMask are refused (400): the client sends the whole job under
// its own name and never a mask.
func (f *Run) patchJob(w http.ResponseWriter, r *http.Request, p string, body []byte) {
	project, region, name, _ := jobPath(p)
	if f.faults.PatchStatus != 0 {
		writeError(w, f.faults.PatchStatus, http.StatusText(f.faults.PatchStatus), "injected failure")
		return
	}
	if r.URL.Query().Has("updateMask") {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "updateMask is not accepted: jobs.patch takes the whole job")
		return
	}
	j := f.jobs[name]
	if j == nil {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "job "+name+" not found")
		return
	}
	var in struct {
		Name     string `json:"name"`
		Etag     string `json:"etag"`
		Template struct {
			Template struct {
				Containers []struct {
					Image string `json:"image"`
					Env   []struct {
						Name  string `json:"name"`
						Value string `json:"value"`
					} `json:"env"`
				} `json:"containers"`
			} `json:"template"`
		} `json:"template"`
	}
	raw, err := decodeJSON(body)
	if err != nil || json.Unmarshal(body, &in) != nil || len(in.Template.Template.Containers) == 0 {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "not a job")
		return
	}
	// A name in the body is the URL's job (by project id or number).
	if in.Name != "" && in.Name != "projects/"+project+"/locations/"+region+"/jobs/"+name &&
		in.Name != "projects/"+f.project(project)+"/locations/"+region+"/jobs/"+name {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "the body names "+in.Name+", not the job in the URL")
		return
	}
	if in.Etag != fmt.Sprintf("e%d", j.etag) {
		writeError(w, http.StatusConflict, "ABORTED", "the job was modified since it was read (etag mismatch)")
		return
	}
	f.patches = append(f.patches, cloneJSON(raw).(map[string]any))
	f.ops++
	opName := fmt.Sprintf("projects/%s/locations/%s/operations/%d", f.project(project), region, f.ops)
	op := &runOp{polls: f.faults.Polls, err: f.faults.OpError, apply: func() {
		c := in.Template.Template.Containers[0]
		j.image = c.Image
		j.env = map[string]string{}
		for _, e := range c.Env {
			j.env[e.Name] = e.Value
		}
		delete(raw, "etag")
		j.raw = raw
		j.etag++
	}}
	f.pending[opName] = op
	if op.polls > 0 {
		writeJSON(w, http.StatusOK, map[string]any{"name": opName})
		return
	}
	op.done()
	writeJSON(w, http.StatusOK, opBody(opName, op))
}

// getOp is operations get of a patch's or a delete's operation: not done for
// its polls, then done, with its error if any. JobFaults.OpStatus fails the
// read itself, leaving the operation pending.
func (f *Run) getOp(w http.ResponseWriter, p string) {
	if f.faults.OpStatus != 0 {
		writeError(w, f.faults.OpStatus, http.StatusText(f.faults.OpStatus), "injected failure")
		return
	}
	op := f.pending[p]
	if op == nil {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "operation not found")
		return
	}
	if op.polls > 0 {
		op.polls--
		writeJSON(w, http.StatusOK, map[string]any{"name": p})
		return
	}
	op.done()
	writeJSON(w, http.StatusOK, opBody(p, op))
}

func opBody(name string, op *runOp) map[string]any {
	out := map[string]any{"name": name, "done": true}
	if op.err != "" {
		out["error"] = map[string]any{"code": 3, "message": op.err}
	}
	return out
}

func (f *Run) withType(e map[string]any) map[string]any {
	e["@type"] = "type.googleapis.com/google.cloud.run.v2.Execution"
	return e
}

func (f *Run) run(w http.ResponseWriter, r *http.Request, jp string, body []byte) {
	project, region, job, ok := jobPath(jp)
	if !ok {
		f.unhandled(w, r)
		return
	}
	var req struct {
		Overrides struct {
			ContainerOverrides []struct {
				Env  []struct{ Name, Value string } `json:"env"`
				Args []string                       `json:"args"`
			} `json:"containerOverrides"`
			Timeout string `json:"timeout"`
		} `json:"overrides"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "bad body: "+err.Error())
		return
	}
	env := map[string]string{}
	var args []string
	for _, c := range req.Overrides.ContainerOverrides {
		for _, e := range c.Env {
			env[e.Name] = e.Value
		}
		args = append(args, c.Args...)
	}
	call := RunCall{Job: job, Env: env, Args: args, Timeout: req.Overrides.Timeout}
	// A project job is shared by every repository admitted to its profile
	// (design §4.1), so its name no longer says which run an execution is:
	// the launcher must set FUGARO_RUN as an override, and nothing else can
	// (the job's own environment is written by whoever deployed it, and a
	// launcher can override any of it). An execution started without one is
	// one no run, and no operator command, can be tied to.
	if _, project := f.projectJobs[job]; project && env["FUGARO_RUN"] == "" {
		f.requests = append(f.requests, call)
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT",
			"job "+job+" is a shared project job: it must be run with FUGARO_RUN set to the run the execution is for (<repo slug>/<run id>), or nothing can say which run it is")
		return
	}
	if f.FailRunWith != 0 {
		f.requests = append(f.requests, call)
		writeError(w, f.FailRunWith, http.StatusText(f.FailRunWith), "injected failure")
		return
	}
	x := f.create(job)
	if x == nil {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "Resource '"+job+"' of kind 'JOB' in region '"+region+"' in project '"+project+"' does not exist.")
		return
	}
	x.timeout = req.Overrides.Timeout
	x.env = env
	call.Execution = x.key.short
	f.requests = append(f.requests, call)
	if on := f.OnRun; on != nil {
		// Unlocked, so OnRun may call SetState and the other accessors.
		f.mu.Unlock()
		on(call)
		f.mu.Lock()
	}
	f.ops++
	var meta any = f.withType(f.render(project, region, x))
	if f.BadRunMetadata {
		meta = "unreadable"
	}
	writeJSON(w, http.StatusOK, map[string]any{"name": fmt.Sprintf("%s/operations/%d", jp, f.ops), "metadata": meta})
}

// listJobs answers jobs.list of a location, sorted by name, paged like
// executions.list. Each entry is the job as jobs get answers it — the real
// API's listing carries the same resource, template, containers and env
// included, which is what internal/infra's deployed-mount read and this
// repository's own timeout lookup are both built on.
func (f *Run) listJobs(w http.ResponseWriter, r *http.Request, parent string) {
	if f.FailListWith != 0 {
		writeError(w, f.FailListWith, http.StatusText(f.FailListWith), "injected failure")
		return
	}
	f0 := strings.Split(parent, "/")
	if len(f0) != 4 || f0[0] != "projects" || f0[2] != "locations" {
		f.unhandled(w, r)
		return
	}
	project, region := f0[1], f0[3]
	names := make([]string, 0, len(f.jobs))
	for n := range f.jobs {
		names = append(names, n)
	}
	sort.Strings(names)
	q := r.URL.Query()
	size, _ := strconv.Atoi(q.Get("pageSize"))
	if size <= 0 {
		size = 100
	}
	start, _ := strconv.Atoi(q.Get("pageToken"))
	start = min(max(start, 0), len(names))
	end := min(start+size, len(names))
	var out []any
	for _, n := range names[start:end] {
		out = append(out, f.jobBody(project, region, n))
	}
	resp := map[string]any{"jobs": out}
	switch {
	case f.LoopListToken:
		// The same token on every page, whatever was asked for.
		resp["nextPageToken"] = "loop"
	case f.EndlessListToken:
		// A token that is neither empty nor a repeat: one character longer
		// than the one it was given, so no walk ends and no guard that only
		// remembers tokens ends it either.
		resp["nextPageToken"] = q.Get("pageToken") + "x"
	case end < len(names):
		resp["nextPageToken"] = strconv.Itoa(end)
	}
	writeJSON(w, http.StatusOK, resp)
}

func (f *Run) list(w http.ResponseWriter, r *http.Request, parent string) {
	project, region, job, ok := jobPath(parent)
	if !ok {
		f.unhandled(w, r)
		return
	}
	if job != "-" && f.jobs[job] == nil {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "job not found")
		return
	}
	all := f.sorted(job)
	q := r.URL.Query()
	size, _ := strconv.Atoi(q.Get("pageSize"))
	if size <= 0 {
		size = 100
	}
	start, _ := strconv.Atoi(q.Get("pageToken"))
	start = min(max(start, 0), len(all))
	end := min(start+size, len(all))
	var out []any
	for _, x := range all[start:end] {
		out = append(out, f.render(project, region, x))
	}
	resp := map[string]any{"executions": out}
	if end < len(all) {
		resp["nextPageToken"] = strconv.Itoa(end)
	}
	writeJSON(w, http.StatusOK, resp)
}

// AddJobEnv adds kv to job's environment and keeps the rest of it.
func (f *Run) AddJobEnv(job string, kv map[string]string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	j := f.jobs[job]
	if j == nil {
		f.t.Fatalf("gcpfake: AddJobEnv(%q): no such job", job)
	}
	if j.env == nil {
		j.env = map[string]string{}
	}
	maps.Copy(j.env, kv)
	j.raw = nil
}

// RemoveJob deletes job: the state after an update retired it.
func (f *Run) RemoveJob(job string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.jobs, job)
}
