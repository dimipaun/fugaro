package cli

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	runapi "google.golang.org/api/run/v2"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/identitywire"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/pluginwire"
)

// doctorMaxJobPages is the most pages a check follows while
// listing a location's Cloud Run jobs: at the 100 a page it asks for, room for
// 20,000 jobs, which is far past any installation's job set (one per
// (profile, provider, account) plus one per per-repository workflow). It is a
// bound on a walk that has gone wrong rather than a capacity: the SDK follows
// whatever next-page token the server answers with, and doctor must end
// whatever the server does (internal/managed's inventoryMaxPages is the same
// guard on its own listing).
const doctorMaxJobPages = 200

// doctorJobsParent is the Cloud Run parent every job of this installation lives
// under: both checks that walk the location's jobs (the launcher reach and the
// names a run drops) build it the same way.
func doctorJobsParent(lc *localcfg.Config) string {
	return fmt.Sprintf("projects/%s/locations/%s", lc.GCPProject, lc.Region)
}

// doctorListedJob is one job of a location's listing as jobs.list answers it:
// the resource name every check then reads, and the labels the report of what a
// run drops tells a job a run lands on from the rest of the project's jobs by
// (doctorTaskJob). The listing carries no container, so each job's environment
// is a second read of its own.
type doctorListedJob struct {
	Name   string
	Labels map[string]string
}

// doctorListedJobs lists the Cloud Run jobs of parent as jobs.list answers
// them, for the checks that then read each job: the launcher policies doctor
// compares against its launcher list, and the container env the report of what
// a run drops is made of. One listing per check, each with its own walk, so
// neither check depends on the other having run.
//
// A walk past doctorMaxJobPages, or one the server answers with a token it has
// already given, is an error and never a shorter list: the caller's own failure
// message is what a reader sees, and a listing cut short would read as jobs that
// are not there.
func doctorListedJobs(ctx context.Context, svc *runapi.Service, parent string) ([]doctorListedJob, error) {
	var jobs []doctorListedJob
	seen := map[string]bool{}
	page := ""
	for pages := 1; ; pages++ {
		resp, err := svc.Projects.Locations.Jobs.List(parent).PageSize(100).PageToken(page).Context(ctx).Do()
		if err != nil {
			return nil, err
		}
		for _, j := range resp.Jobs {
			if j.Name == "" {
				continue
			}
			jobs = append(jobs, doctorListedJob{Name: j.Name, Labels: j.Labels})
		}
		next := resp.NextPageToken
		if next == "" {
			return jobs, nil
		}
		// The SDK follows whatever next-page token the server answers with
		// and never notices one it has already followed, so a server that
		// repeats a token would have doctor walk this listing forever -- the
		// same two guards internal/managed's inventory read carries, for the
		// same reason. The repeat guard is what names the real cause and
		// keeps a listing of a few pages from being walked to the bound.
		if seen[next] {
			return nil, fmt.Errorf("the server repeated page token %q after %d pages of the location's jobs", oneLineCLI(next), pages)
		}
		if pages >= doctorMaxJobPages {
			return nil, fmt.Errorf("the listing of %s's jobs runs past %d pages", parent, doctorMaxJobPages)
		}
		seen[next] = true
		page = next
	}
}

// doctorLaunchRoute is the launch-route check: the probe's answer, then what
// the Cloud Run jobs' policies say about who can start them.
func doctorLaunchRoute(ctx context.Context, lc *localcfg.Config) []doctorCheck {
	return append(doctorLaunchRouteProbe(ctx, lc), doctorLaunchReach(ctx, lc)...)
}

// doctorLaunchReach is the launch-route-jobs check (plan task 3.5 step 1): the
// grant count doctor sees on the project's Cloud Run jobs, and the jobs a
// launcher can start.
//
// The project-centric model changes no permission a launcher holds — the
// launcher role is `run.jobs.run`, `run.jobs.runWithOverrides` and the
// secret metadata list, exactly as before — and it changes *how many* jobs
// those permissions attach to: one shared job per (profile, provider,
// account) instead of one job per (repository, workflow). A migration
// therefore shows up here as a falling grant count over fewer jobs, and this
// is the surface the owner reads to see it, rather than the count of jobs in
// a plan.
//
// What it counts is per-job bindings only, exactly as the bucket check
// counts the bucket's own policy beside the project-level roles that bypass
// it: a launcher who holds a project-level run role (roles/run.admin,
// roles/owner, roles/editor) can start every job in the project whatever the
// jobs' policies say, and the jobs' policies cannot show that. The launcher
// role's own permissions are a fact of the installation module, not of any
// job, so this check reports grants and does not judge them: it is an info
// line — not a failure under --strict, and still printed, which is what makes
// the surface readable at all (the check carries a Problem and is not OK, with
// Severity "info": printDoctorChecks prints every check that is not OK, and an
// OK one only when it carries a Severity, so an un-ok check is the shape that
// prints either way; and an info one neither fails doctor nor holds back the
// "everything checked is ok" line). Only a read that fails is a warning.
//
// Read-only, and metadata only: job names and their IAM policies, never an
// execution, an override or an env var. A test configuration (no_auth with
// no run endpoint) is skipped, so no real Cloud Run job is read from one.
func doctorLaunchReach(ctx context.Context, lc *localcfg.Config) []doctorCheck {
	if lc.Endpoints.NoAuth && lc.Endpoints.Run == "" {
		return nil
	}
	unchecked := func(err error) []doctorCheck {
		return []doctorCheck{{ID: "launch-route-jobs", Severity: "warning", unread: true,
			Problem: "could not check which Cloud Run jobs a launcher can start: " + oneLineCLI(err.Error()),
			Fix:     "rerun fugaro doctor with access to the project, or as an operator"}}
	}
	svc, err := runapi.NewService(ctx, doctorAPIOpts(lc, lc.Endpoints.Run)...)
	if err != nil {
		return unchecked(err)
	}
	launchers := launcherMembers(lc.Terraform.Operators, lc.Terraform.Admins)
	// Only an installation with the service on binds it to its profile jobs.
	service := ""
	if lc.CredentialsService != nil {
		service = launchServiceMember(lc.GCPProject)
	}
	jobs, err := doctorListedJobs(ctx, svc, doctorJobsParent(lc))
	if err != nil {
		return unchecked(err)
	}
	var (
		grants    int // (job, launcher) bindings
		startable []string
		unread    []string
		public    []string // jobs a public member can start
		withheld  int      // jobs whose policy the caller may not read
		ungranted int      // job-shape jobs whose readable policy lacks the service's start grant
		selfCan   []string // of those, the jobs the caller can start
	)
	for _, lj := range jobs {
		// Every job of the location, whatever it is: a launcher's grant on
		// the reaper is as much a grant as one on a workflow job, and the
		// count this check reports is the reach the migration moves.
		job := lj.Name
		p, err := svc.Projects.Locations.Jobs.GetIamPolicy(job).OptionsRequestedPolicyVersion(3).Context(ctx).Do()
		if err != nil && isAccessDenied(err) {
			// A plain launcher's doctor: the fugaroLauncher role lists
			// jobs and does not read their policies. What the caller
			// can still learn is its own reach, as the bucket check
			// falls back to TestIamPermissions — both of fugaro run's
			// permissions, since a launch carries overrides.
			r, terr := svc.Projects.Locations.Jobs.TestIamPermissions(job,
				&runapi.GoogleIamV1TestIamPermissionsRequest{Permissions: launchPermissions}).Context(ctx).Do()
			if terr != nil {
				unread = append(unread, shortJobName(job))
				continue
			}
			withheld++
			if r != nil && len(r.Permissions) == len(launchPermissions) {
				selfCan = append(selfCan, shortJobName(job))
			}
			continue
		}
		if err != nil {
			// One job's policy unreadable: the job is named in a warning
			// below rather than silently counted as a job no launcher can
			// start, which is what an unreadable policy would look like.
			unread = append(unread, shortJobName(job))
			continue
		}
		if service != "" && lj.Labels[gcp.LabelProfile] != "" && lj.Labels[gcp.LabelEntry] != "" && !serviceCanStart(p, service, lc.GCPProject) {
			ungranted++
		}
		n, can := launcherGrantsOn(p, launchers, lc.GCPProject)
		grants += n
		if can {
			startable = append(startable, shortJobName(job))
		}
		if publicCanStart(p, lc.GCPProject) {
			public = append(public, shortJobName(job))
		}
	}
	slices.Sort(startable)
	slices.Sort(selfCan)
	read := len(jobs) - withheld - len(unread)
	// Every count below is over the policies this doctor could read: a job
	// whose policy the caller may not read (withheld) or whose read failed
	// (unread) is in none of them. What that leaves out is said beside them
	// below, so a count over a partial read never reads as a count over the
	// location — in either direction: a job nobody read is neither one whose
	// grants were counted nor one no launcher can start.
	problem := fmt.Sprintf("launcher grants on Cloud Run jobs: %d grant(s) over %d job(s), and a launcher can start %d of them",
		grants, read, len(startable))
	switch {
	case withheld > 0 && read == 0:
		// Every policy was refused: that is the ordinary launcher's view
		// (fugaroLauncher holds run.jobs.list and not run.jobs.getIamPolicy),
		// not a fault. Nothing was read, so there is no count to give: only
		// the caller's own reach, from testIamPermissions.
		problem = fmt.Sprintf("your credentials may not read the Cloud Run jobs' IAM policies (the launchers' grants are an operator's check); of %d job(s), you can start %d of them", withheld, len(selfCan))
		if len(selfCan) > 0 {
			problem += ": " + strings.Join(selfCan, ", ")
		}
		if len(unread) > 0 {
			problem += fmt.Sprintf(" (%d job(s) could not be asked even that: %s)", len(unread), strings.Join(unread, ", "))
		}
	case len(jobs) > 0 && read == 0:
		// Not one policy was read, and not by refusal either: a read that
		// failed leaves no grant count and no reach of the caller's own, and
		// "no launcher is granted on any job" would be a claim about policies
		// nobody read — beside the launch-route-unread warning that names
		// those jobs and says the answer for them is unknown, not no.
		problem = fmt.Sprintf("could not read the IAM policy of %d of the location's %d Cloud Run job(s): this line has no grant count to give, and launch-route-unread names them", len(unread), len(jobs))
	case len(launchers) == 0:
		// Nothing to compare the policies' members against: a zero here is
		// the local config's, not the jobs'.
		problem += " (the local config lists no launcher)"
	case len(startable) > 0:
		problem += ": " + strings.Join(startable, ", ")
	case grants > 0:
		// A launcher IS named on a job's policy, on a role that cannot start
		// one (roles/run.viewer, say — counted as a grant and never as a job a
		// launcher can start). Saying "no launcher is granted on any job" here
		// would be false about the very lines this one is read beside.
		problem += fmt.Sprintf(" (the %d grant(s) are on roles that cannot start a job)", grants)
	default:
		problem += " (no launcher or operator is named in the policy of any job whose policy could be read)"
	}
	// What the counts above leave out, and — for the jobs the caller was
	// refused a policy for but could still ask about — its own reach over
	// them. A job whose read failed is in neither half: not even its own
	// permissions could be asked.
	if left := withheld + len(unread); left > 0 && read > 0 {
		var which []string
		if withheld > 0 {
			s := fmt.Sprintf("%d whose policy your credentials may not read", withheld)
			if len(selfCan) > 0 {
				s += ", of which you can start " + strings.Join(selfCan, ", ")
			}
			which = append(which, s)
		}
		if len(unread) > 0 {
			which = append(which, fmt.Sprintf("%d whose read failed", len(unread)))
		}
		problem += fmt.Sprintf(" (%d of the location's %d job(s) are not in that count: %s)",
			left, len(jobs), strings.Join(which, " and "))
	}
	// Not OK, and Severity "info": printDoctorChecks prints every check that is
	// not OK (and an OK one only when it carries a Severity), and an "info" one
	// neither fails doctor, with or without --strict (checksFail), nor
	// suppresses the "everything checked is ok" line beside it. Being un-ok is
	// what makes the print independent of the printer's OK rule as well: a line
	// the owner must be able to read is the shape that prints either way.
	//
	// Any withheld policy sets the unread marker, not only a listing where every
	// one was: the counts above are over the policies this doctor read, so a
	// partial read is a partial answer — "2 grants over 1 job" says nothing about
	// the job whose policy was refused, and a measurement nobody hears about is
	// how a grant that was never read passes for a count that is fine.
	out := []doctorCheck{{ID: "launch-route-jobs", Severity: "info", unread: withheld > 0 || len(unread) > 0, Problem: problem,
		Fix: "a launch goes through the credentials service, so these grants matter only to an older CLI"}}
	if ungranted > 0 {
		out = append(out, doctorCheck{ID: "launch-route-grant", Severity: "warning",
			Problem: fmt.Sprintf("the credentials service cannot start %d job-shape %s; run %s update", ungranted, map[bool]string{true: "job", false: "jobs"}[ungranted == 1], selfCommand()),
			Fix:     "run `" + selfCommand() + " update`"})
	}
	if len(public) > 0 {
		slices.Sort(public)
		out = append(out, doctorCheck{ID: "launch-route-public", Severity: "warning",
			Problem: fmt.Sprintf("%d Cloud Run job(s) can be started by allUsers or allAuthenticatedUsers: ", len(public)) + strings.Join(public, ", ") +
				": anyone the member names can launch the job, and with run.jobs.runWithOverrides set its environment",
			Fix: "remove the public member from each job's IAM policy (gcloud run jobs remove-iam-policy-binding JOB --region " + quoteWord(lc.Region) + " --member allUsers --role ROLE); Fugaro grants only the launchers listed in its config"})
	}
	if len(unread) > 0 {
		out = append(out, doctorCheck{ID: "launch-route-unread", Severity: "warning", unread: true,
			Problem: "could not read the IAM policy of " + fmt.Sprintf("%d Cloud Run job(s): ", len(unread)) + strings.Join(unread, ", ") +
				": whether a launcher can start them is unknown, not no",
			Fix: "rerun fugaro doctor with access to the project, or ask an operator who can read each job (gcloud run jobs get-iam-policy JOB --region " + quoteWord(lc.Region) + ")"})
	}
	return out
}

// launchPermissions are what fugaro run needs on a job: it always launches
// with overrides (the run's FUGARO_RUN), so run.jobs.run alone does not start
// a Fugaro run.
var launchPermissions = []string{"run.jobs.run", "run.jobs.runWithOverrides"}

// launcherMembers is the members a job's policies are compared against: the
// local config's launchers AND its operators, each once. The installation
// grants the job runner role to both — internal/infra's launchersWithOperators
// is what the roots render, "operators get everything launchers get" (they
// run, watch and cancel runs too) — so a binding naming an operator is a grant
// the installation made, and a job only an operator can start is still a job
// Fugaro can start. Comparing against lc.Terraform.Operators alone read every
// operator-only binding as no grant at all.
func launcherMembers(launchers, operators []string) []string {
	out := slices.Concat(launchers, operators)
	slices.Sort(out)
	return slices.Compact(out)
}

// launcherGrantsOn is the (job, launcher) grants job's own policy carries and
// whether a launcher can start it. Members are compared as IAM spells them
// (the local config's launcher list is already `user:…`/`group:…`), groups
// are not expanded, and only a role that can actually start the job makes it
// one a launcher can start: a launcher who can read a job but not run it is
// a grant doctor sees and does not misreport.
func launcherGrantsOn(p *runapi.GoogleIamV1Policy, launchers []string, project string) (n int, startable bool) {
	if p == nil {
		return 0, false
	}
	for _, b := range p.Bindings {
		if b == nil {
			continue
		}
		for _, m := range b.Members {
			if !slices.Contains(launchers, m) {
				continue
			}
			n++
			if launcherRoleStartsJobs(b.Role, project) {
				startable = true
			}
		}
	}
	return n, startable
}

// launchServiceMember is the member TF1 binds to each profile job: the account
// the credentials service's root is rendered with.
func launchServiceMember(project string) string {
	return "serviceAccount:" + infra.CredentialsAccountID + "@" + project + ".iam.gserviceaccount.com"
}

// serviceCanStart reports whether p binds member, the credentials service's
// account, to a role that starts a job: the grant every profile job carries
// when the service is on.
func serviceCanStart(p *runapi.GoogleIamV1Policy, member, project string) bool {
	n, can := launcherGrantsOn(p, []string{member}, project)
	return n > 0 && can
}

// launcherRoleStartsJobs reports whether role starts a Cloud Run job in
// project: the installation's job runner role or a built-in role that carries
// run.jobs.run and run.jobs.runWithOverrides. A custom role of another id is
// not recognized, since nothing here may expand a role's permissions.
func launcherRoleStartsJobs(role, project string) bool {
	switch role {
	case "roles/owner", "roles/editor", "roles/run.admin", "roles/run.developer", "roles/run.jobsExecutorWithOverrides":
		return true
	}
	return role == "projects/"+project+"/roles/"+infra.RoleJobRunner
}

// publicCanStart reports whether p lets allUsers or allAuthenticatedUsers
// start the job: a binding of a start role (launcherRoleStartsJobs) whose
// members include either. A conditional binding is still reported, since
// nothing here evaluates a condition and a public member under any condition
// is not one Fugaro ever grants.
func publicCanStart(p *runapi.GoogleIamV1Policy, project string) bool {
	if p == nil {
		return false
	}
	for _, b := range p.Bindings {
		if b == nil || !launcherRoleStartsJobs(b.Role, project) {
			continue
		}
		if slices.Contains(b.Members, "allUsers") || slices.Contains(b.Members, "allAuthenticatedUsers") {
			return true
		}
	}
	return false
}

// shortJobName is a job's resource name as the last segment: what a person
// types, and what a message should carry.
func shortJobName(name string) string {
	return pluginwire.Printable(name[strings.LastIndex(name, "/")+1:])
}

// doctorLaunchRouteProbe asks the credentials service's launch probe whether it can
// start a run for this installation. The probe starts nothing, reads no task
// and writes one audit line; the identity is the one a launch presents, and no
// token or answer byte reaches a line. A service that is behind or not serving
// yet is a note, never a failure: only a refusal or silence is a warning.
func doctorLaunchRouteProbe(ctx context.Context, lc *localcfg.Config) []doctorCheck {
	const id = "launch-route"
	service := configuredCredentialsServiceURL(lc)
	if service == "" {
		return nil
	}
	warn := func(problem, fix string) []doctorCheck {
		return []doctorCheck{{ID: id, Severity: "warning", Problem: problem, Fix: fix}}
	}
	if err := checkSlipServiceURL(service); err != nil {
		return warn("the credentials service's address is not usable: "+oneLineCLI(err.Error()), "run `"+selfCommand()+" update`")
	}
	if err := checkSharedAddress(ctx, service); err != nil && ctx.Err() == nil {
		return []doctorCheck{{ID: id, Problem: oneLineCLI(err.Error()), Fix: "ask the project owner to run `" + selfCommand() + " update`"}}
	}
	i := &launchIssuer{service: service, now: time.Now(), identity: launchIdentity}
	status, body, err := launchRouteCall(ctx, i, identitywire.LaunchRequest{Probe: true}, slipGrantTimeout)
	if err != nil {
		cs := warn("could not ask the credentials service about launches: "+oneLineCLI(err.Error()), "rerun `"+selfCommand()+" doctor` with your login and network")
		cs[0].unread = true
		return cs
	}
	ans, kind, typ := readRouteAnswer(status, body)
	switch {
	case kind == lrOK && ans.Admitted:
		return []doctorCheck{{ID: id, OK: true, Severity: "info", Problem: "the credentials service can start runs for you"}}
	case kind == lrAbsent:
		return []doctorCheck{{ID: id, Severity: "info", Problem: "the credentials service does not take launches yet", Fix: "run `" + selfCommand() + " update`",
			blocksRuns: "the credentials service does not take launches yet, so launches are refused."}}
	case kind == lrRefused && typ == identitywire.LaunchHeld:
		return []doctorCheck{{ID: id, Severity: "info", Problem: "new runs are on hold", blocksRuns: "new runs are on hold."}}
	case kind == lrRefused:
		reason := typ
		if r, ok := identitywire.LaunchReason(typ); ok {
			reason = r
		}
		return warn("the credentials service refuses your launches: "+reason, "run `"+selfCommand()+" update`, or ask the project owner")
	}
	return warn(fmt.Sprintf("the credentials service's launch answer is unusable (HTTP %d)", status), "run `"+selfCommand()+" update`")
}
