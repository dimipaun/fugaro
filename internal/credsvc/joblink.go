// joblink.go is BR3 of docs/batch-run-identity: the link from a claiming VM to
// the Batch job a run's record names — C1's identitywire.VMIdentity, and the one
// question the claim route (BR2, claim_attestation.go) cannot answer out of what
// a caller presents.
//
// **What the link rests on, and what it merely reads.** Check 830 measured two
// facts and the owner settled the design on them on 2026-11-29 (U1, U2, O1,
// D3101; R-C1-link-permission):
//
//   - The fact that ties a VM to its job is a field of the instance's own
//     object: Batch writes the job's own uid onto the VM it creates, as the
//     label `batch-job-uid`, and that label is the only place the two sides of
//     the tie meet — `batch.jobs.get` carries no instance of a job, which is
//     what F26 found and why this link is two reads and not one.
//   - A hand-made VM can carry that field. Check 830's `u1-handmade` built a
//     plain Compute Engine VM carrying every field the probe's VM carried (O8),
//     so the label cannot be the ANCHOR. What says which VM is claiming is the
//     identity token's SIGNED claims — `instance_id`, `instance_name`,
//     `project_id` and `zone` — which only the VM that holds the token can
//     present, and the read of the instance is a CROSS-CHECK on them: this link
//     reads the instance the TOKEN names and holds what it reads against the
//     claims, so a field a launcher wrote on another instance decides nothing.
//
// The two failure modes are why both halves are here. A link that read a label
// and nothing else would accept a VM whose only mark of the job is a launcher's
// own write — the red step, a VM carrying only a forged label. A link that read
// the claims and nothing else would accept a VM of a job that has ended, or one
// created long after the record it is claiming.
//
// VMsJob answers in this order, and every step is a read of the platform:
//
//  1. The attestation is verified as a token before anything is asked about it:
//     RS256 against Google's published certificates (C1's KeySource, the check
//     every caller class already runs), Google as the issuer, inside the token's
//     own window, and carrying the four claims. A token that fails any of these
//     is no VM's identity, and the answer is false — a decision about the
//     caller, not a failure of the service.
//  2. The claims must name a VM of THIS installation: the token's project is the
//     installation's project and its zone is in the installation's region.
//  3. `batch.jobs.get` on the job the record names: the job exists, it is the
//     job the name says, it carries the id the launcher registered (D3108: a job
//     created again under the same name is another job with another id), it has
//     not finished, and it was created within the bound of the record's own
//     write (identitywire.ClaimBound and identitywire.ClaimClockTolerance, C1).
//  4. `compute.instances.get` on the instance the CLAIMS name: it exists, its
//     name and its id are the claims', and it carries Batch's own mark of the
//     job (the label of step 3's uid). It is the cross-check of step 2 and the
//     tie of step 3, and it is asked only once the job has answered.
//
// A false from any step is an answer about the caller — another job's VM, a
// finished job, a job created outside the launch's bound, a job whose id is not
// the registered one — and a read that FAILED is the error arm, because a run
// refused for the wrong reason is a run nobody can debug (C1's VMIdentity, D3102
// as amended).
//
// The attestation is a credential of the VM and reaches nothing this file
// writes: no error, no log line, no record, exactly as the ticket is treated
// (R7). Every refusal below names a field or a platform name and never a value
// a caller sent.

package credsvc

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	batch "google.golang.org/api/batch/v1"
	compute "google.golang.org/api/compute/v1"
	"google.golang.org/api/googleapi"

	"github.com/dimipaun/fugaro/internal/identitywire"
)

const (
	// batchJobUIDLabel is Batch's own mark of the job a VM belongs to, as Check
	// 830 read it off the instance's object (u1-link): the label
	// `batch-job-uid`, holding the job's uid. It is the one field of the
	// instance that ties the two sides together, and — because a hand-made VM
	// can write it too (u1-handmade) — it is read only on the instance the
	// token's claims name.
	batchJobUIDLabel = "batch-job-uid"
	// googleIssuer is the issuer of every Google ID token, the VM's identity
	// token included. It is the same pair of spellings launchers.go's caller
	// check holds, and it is spelled here rather than shared because the two
	// checks judge different tokens and this one must not change when a caller
	// class does.
	googleIssuer = "https://accounts.google.com"
)

// errNotAVM is the answer "this attestation is no VM's identity": a token that
// is not Google's, is not signed by the key it names, is outside its own window,
// or does not carry the claims that say which VM it is. It is a refusal of the
// caller and never a failure of the service, so VMsJob answers it as false.
var errNotAVM = errors.New("credsvc: the attestation is not a Google identity token of a VM")

// VMJobLink is C1's identitywire.VMIdentity over the platform's own two reads:
// the Batch job the record names, and the Compute Engine instance the
// attestation's claims name. It holds no state and makes no decision of its own
// beyond the checks in VMsJob.
type VMJobLink struct {
	// Project is the installation's GCP project: the project every job and VM of
	// this installation is in, and the only project this link reads.
	Project string
	// Region is the installation's region: a job's location, and the region the
	// claiming VM's zone must be in. A VM outside it is no VM of this
	// installation's runs.
	Region string
	// Keys verifies the attestation's signature: Google's published ID-token
	// certificates (GoogleOAuthCertsURL, the source the caller classes use).
	// Required.
	Keys KeySource
	// Jobs reads one Batch job (batch.jobs.get). Required.
	Jobs JobReader
	// Instances reads one Compute Engine instance (compute.instances.get).
	// Required.
	Instances InstanceReader
	// Now is the clock the attestation's own window is held to. nil is
	// time.Now. The launch bound is measured from the record's own time and
	// never from here: the record's stamp is this service's clock and the job's
	// creation time is the platform's, which is what identitywire.ClaimClockTolerance is for.
	Now func() time.Time
}

var _ identitywire.VMIdentity = (*VMJobLink)(nil)

// VMsJob reports whether the VM that presented attestation is a VM of job, that
// job carries jobID, and that the job is live and was created within the bound
// of recordedAt (C1). See the file's comment for what is read and in what order.
func (l *VMJobLink) VMsJob(ctx context.Context, attestation identitywire.Attestation, job identitywire.JobName, jobID string, recordedAt time.Time) (bool, error) {
	if l.Project == "" || l.Region == "" || l.Keys == nil || l.Jobs == nil || l.Instances == nil {
		// A link built without the facts it reads is a wiring fault and not an
		// answer. It is the error arm and never a false: refusing the run as
		// "not this VM's job" would halt it on a sentence nobody can act on,
		// and a link that judged nothing must not serve one (the same rule as
		// IdentityConfig's nil link, C1).
		return false, errors.New("credsvc: the VM-to-job link is not wired to a project, a region, a key set and the two readers")
	}
	now := time.Now()
	if l.Now != nil {
		now = l.Now()
	}
	vm, err := l.vmClaims(ctx, attestation, now)
	switch {
	case errors.Is(err, errNotAVM):
		return false, nil
	case err != nil:
		return false, err
	}
	// The token must be a token of THIS installation's VM before any of the
	// platform is read for it.
	if vm.project != l.Project || !inRegion(vm.zone, l.Region) {
		return false, nil
	}
	project, location, jobName, ok := splitJobName(job)
	if !ok || project != l.Project || location != l.Region {
		// The record names a job of another shape, another project or another
		// location. The ticket ask and the registration hold a name to that
		// shape, and this reader does not trust that they ran (the register
		// route's own rule, R19): a record naming a job outside this
		// installation is a record no VM of this installation can be a VM of,
		// and this service reads no job outside its own project.
		return false, nil
	}
	batchJob, found, err := l.Jobs.Job(ctx, job)
	switch {
	case err != nil:
		return false, labelRead("batch_job", fmt.Errorf("reading the Batch job the record names: %w", err))
	case !found:
		return false, nil
	case batchJob.Job != jobName:
		// The reader answered a job other than the one it was asked for, which
		// the API cannot do by name and which a wrong wiring can: nothing below
		// may decide from another job's facts.
		return false, nil
	case batchJob.UID == "" || batchJob.UID != jobID:
		// The job's own id is what a re-created job cannot reproduce (D3108).
		// The record's own id is never empty — the claim route refuses a record
		// that names a job and carries none (BR2) — so the empty check is
		// defence for a caller this route does not have: without it a job the
		// platform answers no uid for would match an instance carrying no mark
		// at all.
		return false, nil
	case finished(batchJob.State):
		return false, nil
	case !withinBound(batchJob.CreateTime, recordedAt):
		return false, nil
	}
	inst, found, err := l.Instances.Instance(ctx, l.Project, vm.zone, vm.name)
	switch {
	case err != nil:
		return false, labelRead("vm_instance", fmt.Errorf("reading the VM the attestation names: %w", err))
	case !found:
		return false, nil
	case inst.Name != vm.name || inst.ID != vm.id:
		// The cross-check: what the platform says the instance is must be what
		// the SIGNED claims said it was. A mismatch means the claims name a VM
		// the platform does not have under that name and id, which no honest
		// token of this installation can do.
		return false, nil
	case inst.Labels[batchJobUIDLabel] != batchJob.UID:
		// The tie: the instance the TOKEN names must carry Batch's own mark of
		// the job the record names. This is the field u1-handmade showed a
		// launcher can write on a machine of their own — which is why it is read
		// here, on the VM whose own token is being judged, and never on an
		// instance the token does not name.
		return false, nil
	}
	return true, nil
}

// vmClaimSet is what the attestation says about the VM that presented it (U2):
// the four signed claims and nothing else. The instance's id is a string
// because the claim is one — the Compute API answers a number, and the two are
// compared as text.
type vmClaimSet struct {
	id      string
	name    string
	project string
	zone    string
}

// vmClaims verifies the attestation and answers the VM it names. A token that
// is not Google's, is not signed by the key it names, is outside its own window
// or does not carry the four claims is errNotAVM; a key set that could not be
// read is the error arm and not a refusal (C1's VMIdentity, KeySource).
func (l *VMJobLink) vmClaims(ctx context.Context, attestation identitywire.Attestation, now time.Time) (vmClaimSet, error) {
	tok := string(attestation)
	head, claims, err := decodeJWT(tok)
	if err != nil {
		return vmClaimSet{}, fmt.Errorf("%w: %w", errNotAVM, err)
	}
	if alg := claimString(head, "alg"); alg != "RS256" {
		return vmClaimSet{}, fmt.Errorf("%w: it is not signed with RS256", errNotAVM)
	}
	key, err := l.Keys.Key(ctx, claimString(head, "kid"))
	if err != nil {
		if errors.Is(err, ErrUnknownKeyID) {
			return vmClaimSet{}, fmt.Errorf("%w: %w", errNotAVM, err)
		}
		return vmClaimSet{}, err
	}
	if err := verifySignature(tok, key); err != nil {
		return vmClaimSet{}, fmt.Errorf("%w: its signature does not verify", errNotAVM)
	}
	if iss := claimString(claims, "iss"); iss != googleIssuer && iss != "accounts.google.com" {
		return vmClaimSet{}, fmt.Errorf("%w: it was not issued by Google", errNotAVM)
	}
	if err := checkAttestationWindow(claims, now); err != nil {
		return vmClaimSet{}, err
	}
	ce := computeEngineClaims(claims)
	vm := vmClaimSet{
		id:      claimString(ce, "instance_id"),
		name:    claimString(ce, "instance_name"),
		project: claimString(ce, "project_id"),
		zone:    zoneName(claimString(ce, "zone")),
	}
	if vm.id == "" || vm.name == "" || vm.project == "" || vm.zone == "" {
		return vmClaimSet{}, fmt.Errorf("%w: it does not carry the instance's id, name, project and zone", errNotAVM)
	}
	return vm, nil
}

// checkAttestationWindow holds a VM's identity token to its own window: it must
// not have expired, and it must not have been issued in the future (clockSkew
// of slack, the same allowance every caller token gets). The metadata server
// mints one with an hour of life, so an expired token is an old one and not a
// clock's argument.
func checkAttestationWindow(claims map[string]any, now time.Time) error {
	if exp, ok := claimInt(claims, "exp"); !ok || !now.Before(time.Unix(exp, 0)) {
		return fmt.Errorf("%w: it has expired", errNotAVM)
	}
	if iat, ok := claimInt(claims, "iat"); ok && time.Unix(iat, 0).After(now.Add(clockSkew)) {
		return fmt.Errorf("%w: it is issued in the future", errNotAVM)
	}
	if nbf, ok := claimInt(claims, "nbf"); ok && time.Unix(nbf, 0).After(now.Add(clockSkew)) {
		return fmt.Errorf("%w: it is not valid yet", errNotAVM)
	}
	return nil
}

// computeEngineClaims returns the instance's own claim object out of the token.
// The metadata server writes it as the claim `google.compute_engine`, which is
// the name Check 830's decoder reads it by; Google's own ID tokens carry the
// same object nested under `google`, and both spellings are read because which
// one a token uses is Google's business and the signature covers either. A
// token carrying neither answers four empty claims, which vmClaims refuses.
func computeEngineClaims(claims map[string]any) map[string]any {
	if ce, ok := claims["google.compute_engine"].(map[string]any); ok {
		return ce
	}
	if g, ok := claims["google"].(map[string]any); ok {
		if ce, ok := g["compute_engine"].(map[string]any); ok {
			return ce
		}
	}
	return nil
}

// zoneName is a zone's own name out of the claim's spelling. The metadata
// server reports the zone as a resource name — projects/<number>/zones/<zone> —
// and a token that names it bare is read as it stands. Anything else is no zone
// this build knows, and the region check refuses it.
func zoneName(s string) string {
	if i := strings.LastIndex(s, "/zones/"); i >= 0 {
		return s[i+len("/zones/"):]
	}
	if strings.Contains(s, "/") {
		return ""
	}
	return s
}

// inRegion reports whether zone is a zone of region: a zone is spelled
// "<region>-<letter>", and nothing else is one. It is the check that keeps a
// claim from another region out of this installation's runs.
func inRegion(zone, region string) bool {
	return strings.HasPrefix(zone, region+"-")
}

// splitJobName takes a Batch job's full resource name apart:
// projects/<project>/locations/<location>/jobs/<job>. A name of another shape
// is no job's name — JobName.Valid is the same rule at the writer's end, and
// this reader holds the record to it rather than trusting that the ask and the
// registration did.
func splitJobName(name identitywire.JobName) (project, location, job string, ok bool) {
	f := strings.Split(string(name), "/")
	if len(f) != 6 || f[0] != "projects" || f[2] != "locations" || f[4] != "jobs" {
		return "", "", "", false
	}
	if f[1] == "" || f[3] == "" || f[5] == "" {
		return "", "", "", false
	}
	return f[1], f[3], f[5], true
}

// finished reports whether a raw Batch state has ended, which is the same set
// internal/backend/batch's own mapping calls terminal (design §2.3) — the job
// cannot serve a claim once its run is over. It is spelled here rather than
// imported because this package holds no compute platform.
//
// A state this build does not know counts as NOT finished. The platform may add
// one, and the launch bound is the backstop that keeps a long-finished job's
// ticket from being claimed (identitywire.ClaimBound, C1); refusing a live run for a state
// nobody can name is the failure this side exists to avoid.
func finished(state string) bool {
	switch state {
	case "SUCCEEDED", "FAILED", "CANCELLED", "CANCELLATION_IN_PROGRESS", "DELETION_IN_PROGRESS":
		return true
	}
	return false
}

// withinBound reports whether a job created at created was created in the window
// a launch's own record allows:
//
//	[recordedAt − ClaimClockTolerance, recordedAt + ClaimBound + ClaimClockTolerance]
//
// (C1). The bound is what keeps a leaked ticket from being claimed by a job
// created long after the record was written, and the tolerance is the slack
// between this service's clock and the platform's.
//
// A record carrying no write time puts every job outside the window, which is
// the safe side: the ticket route is a record's only writer (R3) and it stamps
// one, so a record with no stamp is not one this service wrote.
func withinBound(created, recordedAt time.Time) bool {
	if created.IsZero() {
		// A job with no creation time cannot be placed in the window, and the
		// reader refuses one rather than answering a zero time — this is the
		// belt to that brace, because a zero time would otherwise read as
		// "before the window" and refuse a live run for a reason nobody can see.
		return false
	}
	return !created.Before(recordedAt.Add(-identitywire.ClaimClockTolerance)) &&
		!created.After(recordedAt.Add(identitywire.ClaimBound+identitywire.ClaimClockTolerance))
}

// JobReader reads one Cloud Batch job (batch.jobs.get). found=false with no
// error is the answer "the platform holds no such job", which is a decision
// about the caller and not a failure; a read that failed is the error arm.
type JobReader interface {
	Job(ctx context.Context, job identitywire.JobName) (BatchJob, bool, error)
}

// InstanceReader reads one Compute Engine instance (compute.instances.get) in
// the project and zone it is named by. found=false with no error is "the
// platform holds no such instance", which is the same kind of answer as the
// job reader's.
type InstanceReader interface {
	Instance(ctx context.Context, project, zone, name string) (VMInstance, bool, error)
}

// BatchJob is one Cloud Batch job as batch.jobs.get answers it: what the link
// reads of the job and nothing else. The API carries no instance of a job
// (F26), which is why the VM's own read is a second call (D3102 as amended).
type BatchJob struct {
	// Job is the job's own id, the last element of the name the API answered.
	// It is compared with the id in the record's name, and never with the whole
	// name: Batch answers a job's name with the project NUMBER in it, so a
	// verbatim comparison would refuse every real job (the backend's own
	// normalization, internal/backend/batch's ExecutionRef).
	Job string
	// UID is the platform's unique id for the job — what a job created again
	// under the same name cannot reproduce (D3108), and what the record's
	// registered JobID is held to.
	UID string
	// State is the raw Batch state ("QUEUED", "RUNNING", "SUCCEEDED", ...).
	State string
	// CreateTime is when the platform created the job, which the launch bound
	// is measured from.
	CreateTime time.Time
}

// VMInstance is one Compute Engine instance as compute.instances.get answers
// it: what it is called, its numeric id and its labels. The labels are where
// Batch writes the job a VM belongs to (batchJobUIDLabel), and they are also
// the field a hand-made VM can carry (O8) — which is why they are read only on
// the instance the token's claims name.
type VMInstance struct {
	Name string
	// ID is the instance's numeric id, as the API renders it (a decimal
	// string), which the token's instance_id claim is held to.
	ID     string
	Labels map[string]string
}

// BatchJobs is the JobReader over the Cloud Batch API. The service's account is
// granted batch.jobs.get conditioned on the Fugaro job-name prefix, only where
// Batch is provisioned (the plan's global constraint, BR5).
type BatchJobs struct {
	// Service is the Batch client. nil is a reader that refuses rather than
	// answering "no such job": a service built without one must not read an
	// absent job as a decision about a caller.
	Service *batch.Service
}

// Job reads one job by its full resource name.
func (b BatchJobs) Job(ctx context.Context, job identitywire.JobName) (BatchJob, bool, error) {
	if b.Service == nil {
		return BatchJob{}, false, errors.New("credsvc: the Batch job reader has no client")
	}
	j, err := b.Service.Projects.Locations.Jobs.Get(string(job)).Context(ctx).Do()
	if err != nil {
		if apiNotFound(err) {
			return BatchJob{}, false, nil
		}
		return BatchJob{}, false, fmt.Errorf("reading the Batch job %s: %w", job, err)
	}
	created, err := parseAPITime(j.CreateTime)
	if err != nil {
		// A job whose creation time this build cannot read is one the bound
		// cannot be checked against, and that is an unreadable state rather
		// than an answer about the caller (C1's VMIdentity).
		return BatchJob{}, false, fmt.Errorf("reading the Batch job %s: %w", job, err)
	}
	if created.IsZero() {
		return BatchJob{}, false, fmt.Errorf("reading the Batch job %s: the API answered no creation time for it, and the launch bound is measured from one", job)
	}
	id, ok := lastJobNameElement(j.Name)
	if !ok {
		return BatchJob{}, false, fmt.Errorf("reading the Batch job %s: the API answered a name that is not a Batch job's full resource name", job)
	}
	out := BatchJob{Job: id, UID: j.Uid, CreateTime: created}
	if j.Status != nil {
		out.State = j.Status.State
	}
	return out, true, nil
}

// ComputeInstances is the InstanceReader over the Compute Engine API. The
// service's account is granted compute.instances.get where Batch is
// provisioned; the read cannot be scoped to Fugaro's VMs (Check 830's u1-link),
// which is why the token's claims and not the instance decide which VM is read.
type ComputeInstances struct {
	// Service is the Compute client. nil refuses, as BatchJobs' nil does.
	Service *compute.Service
}

// Instance reads one instance by project, zone and name.
func (c ComputeInstances) Instance(ctx context.Context, project, zone, name string) (VMInstance, bool, error) {
	if c.Service == nil {
		return VMInstance{}, false, errors.New("credsvc: the instance reader has no client")
	}
	in, err := c.Service.Instances.Get(project, zone, name).Context(ctx).Do()
	if err != nil {
		if apiNotFound(err) {
			return VMInstance{}, false, nil
		}
		return VMInstance{}, false, fmt.Errorf("reading the VM %s in %s: %w", name, zone, err)
	}
	return VMInstance{Name: in.Name, ID: strconv.FormatUint(in.Id, 10), Labels: in.Labels}, true, nil
}

// apiNotFound reports whether an API error is the platform's own "there is no
// such resource" (404/NOT_FOUND), which the readers answer as found=false.
func apiNotFound(err error) bool {
	var ge *googleapi.Error
	return errors.As(err, &ge) && ge.Code == http.StatusNotFound
}

// parseAPITime parses an API timestamp; empty is the zero time, which the
// caller refuses. It is internal/backend/batch's own reading of the same field,
// spelled here because this package holds no backend.
func parseAPITime(s string) (time.Time, error) {
	if s == "" {
		return time.Time{}, nil
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return time.Time{}, fmt.Errorf("the creation time is not a timestamp")
	}
	return t, nil
}

// lastJobNameElement is the job id out of a full resource name the API
// answered, which may spell the project as its number.
func lastJobNameElement(name string) (string, bool) {
	i := strings.LastIndex(name, "/jobs/")
	if i < 0 {
		return "", false
	}
	id := name[i+len("/jobs/"):]
	if id == "" || strings.Contains(id, "/") {
		return "", false
	}
	return id, true
}
