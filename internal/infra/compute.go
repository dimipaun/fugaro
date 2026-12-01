package infra

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"time"

	scheduler "google.golang.org/api/cloudscheduler/v1"
	"google.golang.org/api/googleapi"
	iam "google.golang.org/api/iam/v1"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/infra/tf"
)

// The Batch backend's installation-level provisioning (design
// docs/compute-backend/spec.md §3.2, §3.7, §8.1 task 6). It is a root of
// its own, in a workdir and a state of its own, because what it changes is
// not what the installation root changes: the installation's tfvars, imports
// and saved plan must not be rewritten by a root that only the compute
// backend's setup uses. The installation root's arm of the log sink already
// routes a Batch job's lines (Task 4, merged), so nothing here touches
// logging.
//
// Nothing in this file is reachable from a run: the stage that applies the
// root is behind its own flag, so provisioning is the owner's step on a real
// terminal and never something an update or a launch triggers.

// StatePrefixCompute is where the compute root's state lives in the state
// bucket: a prefix of its own, so neither root ever reads or writes the
// other's state.
const StatePrefixCompute = "fugaro/compute"

// The compute root's own names, the module's `names` object. They are
// constants rather than derived: a role id and an account id are what the
// reaper's configuration, the launcher's Condition and a later `doctor` check
// have to agree on, and a name that moved between releases would orphan the
// account it names.
const (
	// JobPrefix is the prefix every Batch job's name starts with. The
	// launcher's Batch Job Editor grant is narrowed to exactly it (57a-9's
	// Condition, measured accepted and read back as written on 2026-10-15,
	// §3.7), and the reaper's sweep is defined over the same prefix, so
	// both read this one constant.
	JobPrefix = gcp.BatchJobPrefix
	// ReaperAccountID is the reaper's dedicated service account (§3.7).
	ReaperAccountID = "fugaro-reaper"
	// ReaperRoleID is the reaper's custom role: exactly the five
	// permissions the reaper's code uses (Task 9), never
	// roles/batch.jobsEditor and never roles/compute.instanceAdmin.v1.
	ReaperRoleID = "fugaroReaper"
	// PreloadAccountID is the account the preloaded boot image's build runs
	// as: the Cloud Build step itself, and the Cloud Scheduler call that
	// starts it.
	PreloadAccountID = "fugaro-preload"
	// PreloadRoleID is the preload builder's custom role: boot one COS VM,
	// read its startup script's serial output, stop it, image its disk and
	// delete it — and nothing else. It is longer than the four calls suggest,
	// because a create is checked argument by argument (boot disk, interface,
	// startup script, labels, the account the VM runs as, the image it boots
	// from); it holds no instance or image admin role, and no permission to
	// create a job or a second VM.
	PreloadRoleID = "fugaroPreloadBuilder"
	// LinkJobRoleID and LinkInstanceRoleID are the link's two custom roles
	// (D3102 as amended; BR5): what the credentials service reads to answer
	// whether the VM that presented an identity token is a VM of the Batch
	// job a launcher registered. The job's role holds batch.jobs.get under
	// the launchers' own Fugaro job-name condition, and the instance's holds
	// compute.instances.get, the cross-check on the token's signed claims
	// (Check 830's result, U1/O1: a field of an instance's own object is
	// writable by a launcher and so never anchors the link).
	LinkJobRoleID      = "fugaroBatchLinkJob"
	LinkInstanceRoleID = "fugaroBatchLinkInstance"
	// PreloadImage is the prefix of the preloaded boot image family in the
	// installation's project. The module appends the hash of the pinned base
	// version (PreloadedImage), so one pin is one family; the scheduled build
	// adds a GENERATION to it and the runs boot the family, so a rebuild never
	// leaves the installation without an image and a job's reference never
	// moves. A new pin is a new family and the old families are swept. Google
	// rolling the base family does NOT move it — the pin does not move with it
	// — which is why the release a generation was built from is recorded on
	// the image itself (preload.sh's base-release label) and why the scheduled
	// rebuild replaces one that is stale or past its window.
	PreloadImage = "fugaro-preload"
	// PreloadSchedulerJob is the Cloud Scheduler job that rebuilds it: a
	// Batch custom image's supported lifetime can end 60 days after its
	// start, so the image is rebuilt on a schedule, never built once
	// (§1.2).
	PreloadSchedulerJob = "fugaro-preload-rebuild"
	// SocketGIDLabel is the label every generation of the preloaded family
	// records the boot image's Docker socket gid under (preload.sh's GID_MARKER
	// line writes it, preload.tf's socket_gid_label names it, and the compute
	// root outputs the NAME as well). It is a constant here because the enable
	// task's gate reads the value back: `fugaro doctor` GETs the generation the
	// family serves and compares that label with the gid the installation
	// recorded in batch.socket_gid, so this name and the module's are one name
	// (TestSocketGIDLabelIsTheModules).
	SocketGIDLabel = "socket-gid"
	// ReaperJob and ReaperSchedulerJob are the reaper's invocation by name: the
	// Cloud Run job that runs `fugaro reaper` (as ReaperAccountID) and the Cloud
	// Scheduler job that starts it every ReapMargin (reaper.tf, design §8.1
	// Task 11). They are constants for the reason every name in this block is:
	// the module's own locals are what creates them and `doctor`'s reaper check
	// is what asks Google whether they exist, so a name that moved in one place
	// would have doctor read a job nobody created
	// (TestReaperNamesAreTheModules).
	//
	// The job's name does not start with `fugaro-` on purpose (it is not a
	// workflow's, so `fugaro ls` must not count it) and the Scheduler job's
	// does (nothing counts a schedule's name). Both are reaper.tf's locals and
	// the root outputs them (ComputeOutputs.ReaperJob), so the two spellings
	// exist twice on purpose and this pair is the Go side of that.
	ReaperJob = "fugaroreap"
	// ReaperSchedulerJob is the schedule that starts ReaperJob every fifteen
	// minutes, which is ReapMargin.
	ReaperSchedulerJob = "fugaro-reaper-sweep"
	// ReaperPermissions is the reaper's whole surface, exactly as the module's
	// custom role carries it (modules/compute/iam.tf, held by
	// TestReaperPermissionsAreTheModules): read and end Batch jobs and the VMs
	// of a run whose job is gone, and nothing that can create either. There is
	// no batch.jobs.cancel, and the module's own comment is why -- it is not a
	// permission Google defines.
	// PreloadRefreshDaysDefault is how old the preloaded image may be before
	// the scheduled rebuild replaces it: half the 60 days Batch documents,
	// so a weekly schedule has a spare attempt inside the lifetime. The
	// module and the root default to the same number, and the module, this
	// package and the root all refuse 60 or more
	// (TestPreloadRefreshWindowIsInsideTheSupportedLifetime).
	PreloadRefreshDaysDefault = 30
)

// ReaperPermissions is the reaper's whole surface, exactly as the module's
// custom role carries it (modules/compute/iam.tf, held by
// TestReaperPermissionsAreTheModules): read and end Batch jobs and the VMs of a
// run whose job is gone, and nothing that can create either. There is no
// batch.jobs.cancel, and the module's own comment is why -- it is not a
// permission Google defines, so a role naming it cannot be created at all.
//
// A slice rather than a constant because it is a set, and it is here rather
// than in internal/cli because `doctor`'s reaper check reads the installed role
// back and this is what it compares the read with.
var ReaperPermissions = []string{"batch.jobs.list", "batch.jobs.get", "batch.jobs.delete", "compute.instances.list", "compute.instances.delete"}

// ComputeNames is the module's `names` object.
type ComputeNames struct {
	JobPrefix           string `json:"job_prefix"`
	ReaperAccountID     string `json:"reaper_account_id"`
	ReaperRoleID        string `json:"reaper_role_id"`
	PreloadAccountID    string `json:"preload_account_id"`
	PreloadRoleID       string `json:"preload_role_id"`
	PreloadImage        string `json:"preload_image"`
	PreloadSchedulerJob string `json:"preload_scheduler_job"`
	LinkJobRoleID       string `json:"link_job_role_id"`
	LinkInstanceRoleID  string `json:"link_instance_role_id"`
}

// ComputeNamesFor is an installation's names object: the constants above, and
// nothing a caller may vary.
func ComputeNamesFor() ComputeNames {
	return ComputeNames{
		JobPrefix:           JobPrefix,
		ReaperAccountID:     ReaperAccountID,
		ReaperRoleID:        ReaperRoleID,
		PreloadAccountID:    PreloadAccountID,
		PreloadRoleID:       PreloadRoleID,
		PreloadImage:        PreloadImage,
		PreloadSchedulerJob: PreloadSchedulerJob,
		LinkJobRoleID:       LinkJobRoleID,
		LinkInstanceRoleID:  LinkInstanceRoleID,
	}
}

// ComputeSpec is the compute root's terraform.tfvars.json (§8.1 task 6).
// Every field is an input of the root's own variables.tf and its key is that
// file's variable name; TestComputeVarsMatchRootVariables holds the two
// together, so a variable added to the root and not fed here fails a test
// rather than a plan.
type ComputeSpec struct {
	Project       string `json:"project"`
	ProjectNumber string `json:"project_number"`
	Region        string `json:"region"`

	// SchedulerRegion is where the module's two Cloud Scheduler jobs live,
	// which is NOT Region whenever Cloud Scheduler does not serve it: us-east5
	// -- the sandbox's region and this spec's own testdata -- is a Cloud Run
	// region Cloud Scheduler does not serve, and a Scheduler job created there
	// fails the apply, so the reaper's sweep and the preload's rebuild would
	// simply not exist on such an installation (the module's
	// scheduler_region, gcp.SchedulerRegions). The caller resolves it the way
	// the history job and the daily image check already do: the
	// installation's own scheduler_region when it names one, and
	// gcp.SchedulerRegion's nearest served location otherwise. The jobs' HTTP
	// targets name the Cloud Run job's own location, so the split costs
	// nothing.
	SchedulerRegion string `json:"scheduler_region"`
	// Network and Subnetwork are required, and both in full: Batch REFUSES
	// noExternalIpAddress unless the job's interface names BOTH (measured
	// 2026-10-15, Check 57a; §1.7, §7.2). The NAT is created on them.
	Network    string `json:"network"`
	Subnetwork string `json:"subnetwork"`

	Names ComputeNames `json:"names"`
	// ManageAPIs is false when the plan is built with
	// tfvars.InstallOptions.SkipAPIs, which says the project's APIs are
	// managed elsewhere: this root then enables neither Compute nor Batch.
	// Nothing sets that field today, so every plan the CLI makes manages
	// them; the Firebase root's own `skip_apis` (FirebaseSpec.SkipAPIs) is a
	// different variable of a different root.
	ManageAPIs bool `json:"manage_apis"`

	Launchers []string `json:"launchers"`
	Operators []string `json:"operators"`
	// RunAccounts are the accounts a run's VM runs as (§3.2), as IAM
	// members (serviceAccount:<email>): the module grants them Batch Agent
	// Reporter, Logs Writer and a reader grant on the registry repository
	// below, and gives the launchers actAs on them. Nothing else, and never
	// the default Compute Engine service account: the design forbids it and
	// the module refuses an empty set.
	RunAccounts []string `json:"run_accounts"`

	// ProjectJobAccounts are the SHARED project job accounts among
	// RunAccounts (D3105), as IAM members. They exist so that `fugaro
	// update` can withdraw Batch from an installation without touching a
	// per-repository account: with SkipBatchGrants set, these are the
	// accounts that lose their Batch role and the launchers' actAs on them,
	// while every per-repository account keeps its own (R16). Empty is the
	// ordinary state of an installation that deploys no project job. The
	// module refuses an entry RunAccounts does not carry, and ComputeVars
	// refuses it here for the same reason.
	ProjectJobAccounts []string `json:"project_job_accounts"`

	// SkipBatchGrants turns every Batch grant this root makes OFF: the
	// link's two bindings (the credentials service's reads) and the shared
	// project job accounts' Batch role and the launchers' actAs on them are
	// not planned, while the custom roles and everything else the root
	// provisions stay exactly as they are (R16: a deleted custom role keeps
	// its id for seven days, so withdrawing one would refuse the next opt-in
	// inside that week, and a role bound to nobody grants nothing). It is the
	// input the withdrawal applies this root with, and nothing sets it on the
	// ordinary path.
	SkipBatchGrants bool `json:"skip_batch_grants"`

	// CredentialsAccountID is the credentials service's own account id in this
	// project, or empty where the installation deploys no service: the link's
	// two reads are bound to that account and to nobody else, and the account
	// exists only where the installation's credentials_service block is set
	// (the installation module's own count), while this root is applied on
	// every update of an opted-in installation. With it empty the two bindings
	// are not planned — the IAM API refuses a member that does not exist —
	// and the custom roles stay planned either way, because a role bound to
	// nobody grants nothing and a deleted one keeps its id for seven days
	// (R16). The module refuses a value that is not a service account id, and
	// ComputeVars refuses it here for the same reason.
	CredentialsAccountID string `json:"credentials_account_id"`

	// RegistryRepository is the Artifact Registry repository the
	// installation's pin names — the remote fugaro-ghcr on 2026-10-15, not
	// the fugaro-base constant (§7.2). It comes from the installation's own
	// outputs, never written out by hand.
	RegistryRepository string `json:"registry_repository"`

	// BaseImage is the image the preload pulls onto the boot image: the
	// installation's pinned base. The preloaded image's own name carries a
	// hash of it (PreloadedImage), so a new pin is a new image and the old
	// one is stale.
	BaseImage string `json:"base_image"`
	// BaseProject and BaseFamily are GOOGLE's, not the installation's: the
	// COS Batch family lives in batch-custom-image (§1.2; §7.2's setup
	// findings — an installation project has no such family).
	BaseProject string `json:"base_project"`
	BaseFamily  string `json:"base_family"`

	PreloadZone     string `json:"preload_zone"`
	PreloadSchedule string `json:"preload_schedule"`
	// PreloadRefreshDays is how old the preloaded image may be before the
	// scheduled rebuild replaces it, in days: the window that keeps the
	// image inside the 60-day lifetime Batch documents for a custom image,
	// and the only thing that refreshes an image whose base family has not
	// rolled (§1.2, C19).
	PreloadRefreshDays int    `json:"preload_refresh_days"`
	BuilderMachineType string `json:"builder_machine_type"`

	// BuildSubmitterRole is the installation's fugaroBuildSubmitter role,
	// which the preload account holds: creating the Cloud Build that builds
	// the image needs it. It is the installation's own role, passed by
	// reference so it cannot drift from the installation that made it.
	BuildSubmitterRole string `json:"build_submitter_role"`

	// ReaperRefuseProjects are GCP project ids the reaper's SCHEDULED sweep
	// must never touch, on top of the ones it refuses whatever it is told
	// (internal/backend/batch's outOfBoundsFloor). They reach the job's
	// environment as FUGARO_REAPER_REFUSE_PROJECTS (the module's reaper.tf),
	// which is the variable internal/cli reads for both of its paths -- so the
	// list an operator declares for `fugaro reaper` is the list the unattended
	// sweep carries, and neither path can be walked around by being started
	// the other way.
	//
	// It can only ADD: the floor is the engine's and no value here removes an
	// id from it (outOfBoundsProjects). Empty is the ordinary case and means
	// the floor alone.
	ReaperRefuseProjects []string `json:"reaper_refuse_projects"`
}

// ComputeVars is the compute root's terraform.tfvars.json. It refuses what
// the module refuses and for the same reasons, so a spec that could only
// produce a failing apply fails here instead: a run account set that is empty
// (no job could report its state), a project job account that is not one of
// them, and a network or subnetwork that is not named (Batch refuses
// noExternalIpAddress without both).
func ComputeVars(spec ComputeSpec) ([]byte, error) {
	switch {
	case spec.Project == "" || spec.Region == "":
		return nil, fmt.Errorf("the compute root needs a project and a region")
	case spec.SchedulerRegion == "":
		return nil, fmt.Errorf("the compute root needs the scheduler region: Cloud Scheduler is not offered in every Cloud Run region, so the module's Scheduler jobs live where it is and a job created in the installation's region fails the apply (the module's scheduler_region, resolved by the caller through gcp.SchedulerRegion)")
	case !computeRegion.MatchString(spec.SchedulerRegion):
		return nil, fmt.Errorf("the compute root's scheduler region %q is not a region such as us-east4: it is the location the module's Cloud Scheduler jobs are created in, and a value Cloud Scheduler does not serve fails the apply (the module's scheduler_region validation)", spec.SchedulerRegion)
	case spec.Network == "" || spec.Subnetwork == "":
		return nil, fmt.Errorf("the compute root needs the network and the subnetwork: Batch refuses noExternalIpAddress unless both are named (design compute-backend §1.7)")
	case len(spec.RunAccounts) == 0:
		return nil, fmt.Errorf("the compute root needs at least one run account: the design forbids the default Compute Engine service account, and no job could report its state")
	case spec.RegistryRepository == "":
		return nil, fmt.Errorf("the compute root needs the registry repository the installation's pin names (design compute-backend §7.2)")
	case spec.BaseImage == "":
		return nil, fmt.Errorf("the compute root needs the installation's pinned base image: the preloaded boot image is that image pulled onto a COS boot disk, so an empty one would build an image with nothing in it")
	case spec.PreloadRefreshDays <= 0 || spec.PreloadRefreshDays >= 60:
		return nil, fmt.Errorf("the compute root's preload refresh window must be 1-59 days, not %d: a Batch custom image's supported lifetime can end 60 days after its starting date, so a longer window would leave the image unsupported before anything replaced it (design compute-backend §1.2)", spec.PreloadRefreshDays)
	case spec.BuildSubmitterRole == "":
		return nil, fmt.Errorf("the compute root needs the installation's build-submitter role: the preload build is started with it")
	case spec.CredentialsAccountID != "" && !computeAccountID.MatchString(spec.CredentialsAccountID):
		return nil, fmt.Errorf("the compute root's credentials account id %q is not a service account id: it is the account the link's two reads are bound to, so a value that is not one names a member no binding could have (the module's credentials_account_id validation)", spec.CredentialsAccountID)
	}
	for _, m := range spec.Operators {
		if !computeOperator.MatchString(m) {
			return nil, fmt.Errorf("the compute root's operator %q is not a user:, group: or serviceAccount: member: every operator gets actAs on the preload account, which can act as the run accounts and create instances, so a whole domain or a wildcard is refused (the module's operators validation)", m)
		}
	}
	runAccounts := make(map[string]bool, len(spec.RunAccounts))
	for _, a := range spec.RunAccounts {
		runAccounts[a] = true
	}
	for _, a := range spec.ProjectJobAccounts {
		if !runAccounts[a] {
			return nil, fmt.Errorf("the compute root's project job account %q is not one of its run accounts: the list marks which run accounts are the SHARED project job accounts (D3105), and they are what the withdrawal R16 takes Batch back from, so an entry outside run_accounts names an account this root does not provision (the module's project_job_accounts validation)", a)
		}
	}
	for _, p := range spec.ReaperRefuseProjects {
		if !config.GCPProjectRE.MatchString(p) {
			return nil, fmt.Errorf("the compute root's reaper never-touch list names %q, which is not a GCP project ID: the list is the projects the scheduled sweep must never touch, and an entry it cannot read is one it cannot refuse, so the project the entry was meant to name would be swept as usual (the module's reaper_refuse_projects validation, and the same refusal internal/cli's reaperRefuseProjects makes of the variable the job reads)", p)
		}
	}
	// A nil slice marshals to JSON null, and this variable is a list(string):
	// the root's own default is the empty list, and the tfvars says so rather
	// than leaving the value to terraform's null-means-default rule.
	if spec.ReaperRefuseProjects == nil {
		spec.ReaperRefuseProjects = []string{}
	}
	if spec.ProjectJobAccounts == nil {
		spec.ProjectJobAccounts = []string{}
	}
	return sortedJSON(spec)
}

// computeOperator is the shape the module's operators validation accepts: one
// principal with an address, never a domain: member, allUsers or
// allAuthenticatedUsers.
var computeOperator = regexp.MustCompile(`^(user|group|serviceAccount):[^@\s]+@[^@\s]+$`)

// computeRegion is a region name's shape, which is a Cloud Scheduler
// location's too: the module's own validation for both (its variables.tf),
// and the same expression internal/localcfg's regionRE and the installation
// module's history.scheduler_region use.
var computeRegion = regexp.MustCompile(`^[a-z]+-[a-z]+[0-9]+$`)

// computeAccountID is a service account id's shape, the module's own
// credentials_account_id validation (its variables.tf): the account ids the
// project creates, six to thirty characters.
var computeAccountID = regexp.MustCompile(`^[a-z][a-z0-9-]{4,28}[a-z0-9]$`)

// ComputeServiceAgents are the project's Cloud Build and Cloud Scheduler
// service agents, in that order, as modules/compute/iam.tf derives them from
// the project number: the two Google principals the module gives actAs on the
// preload account.
func ComputeServiceAgents(projectNumber string) []string {
	return []string{
		"serviceAccount:service-" + projectNumber + "@gcp-sa-cloudbuild.iam.gserviceaccount.com",
		"serviceAccount:service-" + projectNumber + "@gcp-sa-cloudscheduler.iam.gserviceaccount.com",
	}
}

// ComputeCover is the grant rules the compute stage holds its root's plan to
// (tf.Cover.GrantsNotCovered): the compute root's OWN project and region --
// the region the module renders the launchers' Batch Job Editor condition
// for, not the local config's -- the launchers and operators as the only
// people, and the run accounts and the two service agents as accounts beside
// the fixed and derived Fugaro ones. The root's plan is never covered by the
// run's one confirmation; this is what checks its grants, and the
// jobsEditor condition among them.
func ComputeCover(spec ComputeSpec) tf.Cover {
	return tf.Cover{
		Projects: []string{spec.Project},
		Region:   spec.Region,
		Listed:   slices.Concat(spec.Launchers, spec.Operators),
		Accounts: slices.Concat(spec.RunAccounts, ComputeServiceAgents(spec.ProjectNumber)),
	}
}

// DefaultNetwork is the network the job's VMs are placed on when the caller
// names none: the project's default network. Fugaro does not create a network
// — provisioning one is the owner's decision, and an installation that has
// none gets the default, which enabling Compute creates.
func DefaultNetwork(project string) string {
	return "projects/" + project + "/global/networks/default"
}

// DefaultSubnetwork is the default network's subnetwork of region.
func DefaultSubnetwork(project, region string) string {
	return "projects/" + project + "/regions/" + region + "/subnetworks/default"
}

// ComputeWorkdir is where the compute root is planned and applied:
// $XDG_STATE_HOME/fugaro/terraform/<project>/compute, beside the
// installation's workdir. It is a workdir of its own, so the installation's
// tfvars, imports and saved plan are never rewritten by this root's.
func ComputeWorkdir(getenv func(string) string, project string) (string, error) {
	dir, err := InstallationWorkdir(getenv, project)
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(dir), "compute"), nil
}

// ComputeOutputs are what the compute root reads back: the names the stage
// reports and a later `doctor` check reads (§8.1 tasks 6 and 8). Nothing here
// is a secret, and nothing here is a permission.
type ComputeOutputs struct {
	// PreloadImage is the image FAMILY a job's VM boots, as the module's
	// output: projects/<project>/global/images/family/<PreloadImage>.
	PreloadImage string `json:"preload_image"`
	// PreloadSocketGIDLabel is the label every generation in that family
	// records its socket gid under (preload.sh, preload.tf): the name, not the
	// value. The value is a fact about an image the build makes out of band,
	// so it is not an output of any resource here and terraform's refresh
	// covers none of it -- a `data` source reading the family would fail the
	// apply this module exists to complete, since the family has no image
	// until the scheduled build has run once. It travels beside the family
	// because reading the gid back takes both, and the read is Check 57b's and
	// a later `doctor` check's (this package's Clients carries no Compute
	// client, which is what init_compute.go's Verify already says).
	PreloadSocketGIDLabel string `json:"preload_socket_gid_label"`
	ReaperAccount         string `json:"reaper_account"`
	ReaperRole            string `json:"reaper_role"`
	PreloadAccount        string `json:"preload_account"`
	PreloadScheduler      string `json:"preload_scheduler_job"`
	// ReaperJob and ReaperScheduler are the reaper's invocation by name: the
	// Cloud Run job that runs `fugaro reaper` (as the reaper account above)
	// and the Scheduler job that starts it every ReapMargin (reaper.tf, design
	// §8.1 Task 11). The job's name does not start with `fugaro-`, so it is
	// not a workflow's and `fugaro ls` never counts it; the Scheduler job's
	// does, as the preload rebuild's does, because nothing counts a schedule's
	// name. A check that wants to ask Google whether the invocation exists --
	// `fugaro doctor`'s reaper check is the one that will -- would otherwise
	// have to re-derive them from the module.
	ReaperJob       string `json:"reaper_job"`
	ReaperScheduler string `json:"reaper_scheduler_job"`
	Router          string `json:"router"`
	NAT             string `json:"nat"`
	Network         string `json:"network"`
	Subnetwork      string `json:"subnetwork"`
}

// DecodeComputeOutputs reads the compute root's outputs.
func DecodeComputeOutputs(raw map[string]json.RawMessage) (ComputeOutputs, error) {
	var o ComputeOutputs
	if len(raw) == 0 {
		return o, ErrNoOutputs
	}
	typ := reflect.TypeFor[ComputeOutputs]()
	v := reflect.ValueOf(&o).Elem()
	for i := range typ.NumField() {
		name, _, _ := strings.Cut(typ.Field(i).Tag.Get("json"), ",")
		val, ok := raw[name]
		if !ok || bytes.Equal(bytes.TrimSpace(val), []byte("null")) {
			continue
		}
		if err := json.Unmarshal(val, v.Field(i).Addr().Interface()); err != nil {
			return ComputeOutputs{}, fmt.Errorf("the compute root's output %s: %w", name, err)
		}
	}
	return o, nil
}

// jobMarkers are the display names a PER-REPOSITORY Fugaro job account
// carries: the current one and the M4 bootstrap's. A display name is a service
// account's ownership mark (gcp.JobSADisplayName; discovery compares it exactly
// and reports any other value as foreign), so a listing can tell the
// installation's run-class accounts from every other account in the project
// without reading a state.
//
// A shared project job's accounts are NOT among them: their mark is
// gcp.ProjectSADisplayName's, they are listed by their own function
// (ProjectJobRunAccounts), and the two are kept apart because the block's
// single account is picked from the per-repository ones alone
// (internal/cli's batchBlockAccount).
var jobMarkers = []string{"Fugaro job ", "Fugaro M4 job "}

// projectJobMarker is the display name a shared project job's account carries
// (gcp.ProjectSADisplayName's prefix), which no per-repository job account
// names.
var projectJobMarker = "Fugaro project job "

// JobRunAccounts lists the project's per-repository Fugaro job accounts, as IAM
// members (serviceAccount:<email>): the run-class identities a Batch job's VM
// runs as (§3.2). They are the accounts the repository roots created for the
// installation's workflows, which is why they are listed rather than derived:
// the local config records workflow names, not the token variants' accounts,
// and an account left out here is a run whose VM cannot report its state.
//
// An empty answer is not an error here but is refused by ComputeVars: with no
// run account the provisioning could only produce jobs that never report.
func JobRunAccounts(ctx context.Context, c *Clients, project string) ([]string, error) {
	return accountsMarked(ctx, c, project, jobMarkers, "the project's job accounts")
}

// ProjectJobRunAccounts lists the project's SHARED project job accounts, as IAM
// members: the accounts a project job's workflow runs as on Batch
// (internal/backend/batch's jobAccount, D3103). They are listed rather than
// derived for JobRunAccounts' reason -- a project job's name is written, never
// parsed, so no reader can recover the (profile, provider, account) triple it
// hashes -- and they are listed HERE, apart from the per-repository ones,
// because what they are for is what the compute root must be fed rather than
// what the block carries: RunAccounts puts them beside the per-repository
// accounts (D3105).
//
// An empty answer is ordinary: an installation whose policy shares no project
// job has none.
func ProjectJobRunAccounts(ctx context.Context, c *Clients, project string) ([]string, error) {
	return accountsMarked(ctx, c, project, []string{projectJobMarker}, "the project's shared project job accounts")
}

// RunAccounts is what the compute root is fed as its run_accounts: the
// per-repository job accounts the repository roots created, and beside them the
// shared project job accounts a project job's workflow runs as (D3105).
//
// The second half is not a nicety. A launcher may create a Batch job naming an
// account only where the root gave it actAs on that account, and it gives it on
// every member of var.run_accounts (modules/compute/iam.tf) -- so a root fed the
// per-repository accounts alone refuses every launch of a project job's
// workflow, which is the identity its Cloud Run run has (D3103). The accounts
// are also what a job's VM holds the Batch and logging roles as, and what the
// network's target accounts name.
func RunAccounts(perRepository, projectJobs []string) []string {
	out := slices.Concat(perRepository, projectJobs)
	slices.Sort(out)
	return slices.Compact(out)
}

// accountsMarked lists the project's service accounts whose display name starts
// with one of markers, as IAM members, sorted.
func accountsMarked(ctx context.Context, c *Clients, project string, markers []string, what string) ([]string, error) {
	if c.IAM == nil {
		return nil, errors.New("no IAM client")
	}
	var out []string
	err := c.IAM.Projects.ServiceAccounts.List("projects/"+project).PageSize(100).Pages(ctx, func(r *iam.ListServiceAccountsResponse) error {
		for _, sa := range r.Accounts {
			if sa.Email == "" || !slices.ContainsFunc(markers, func(m string) bool { return strings.HasPrefix(sa.DisplayName, m) }) {
				continue
			}
			out = append(out, "serviceAccount:"+sa.Email)
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("listing %s: %w", what, err)
	}
	slices.Sort(out)
	return slices.Compact(out), nil
}

// SchedulerJobName is the full name of one of an installation's Cloud
// Scheduler jobs, as the API takes it.
func SchedulerJobName(project, region, job string) string {
	return "projects/" + project + "/locations/" + region + "/jobs/" + job
}

// RunSchedulerJob starts job now, as its own schedule would. The compute
// stage uses it for the preload rebuild: the module creates the job, and a
// fresh installation must not wait a week for its first preloaded image.
//
// The call is retried while it comes back "forbidden": a binding created
// moments before — the scheduler's own agent's actAs on the account the job's
// OAuth token is minted from — is not readable everywhere at once, which is
// the propagation wait 57a measured (§7.2, §8.1 task 6). A refusal that
// outlasts runJobRetries is returned as it is: the caller reports the one
// command that starts the job by hand.
func RunSchedulerJob(ctx context.Context, c *Clients, project, region, job string) error {
	if c.Scheduler == nil {
		return errors.New("no Cloud Scheduler client")
	}
	name := SchedulerJobName(project, region, job)
	var err error
	for attempt := 0; ; attempt++ {
		if _, err = c.Scheduler.Projects.Locations.Jobs.Run(name, &scheduler.RunJobRequest{}).Context(ctx).Do(); err == nil {
			return nil
		}
		if !propagating(err) || attempt >= len(runJobRetries) {
			return fmt.Errorf("starting the scheduled job %s: %w", name, err)
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("starting the scheduled job %s: %w", name, err)
		case <-time.After(runJobRetries[attempt]):
		}
	}
}

// runJobRetries are the waits between attempts at starting a scheduled job
// whose identity's bindings may not have propagated yet. Tests replace them.
var runJobRetries = []time.Duration{2 * time.Second, 5 * time.Second, 10 * time.Second, 20 * time.Second, 30 * time.Second}

// propagating reports whether err is worth another attempt: any 403. The
// refusal a binding that is seconds old gets and a permanent one -- the
// operator does not hold cloudscheduler.jobs.run, or the caller may not act as
// the account the job's OAuth token is minted from -- arrive as the same
// status, and nothing in the answer tells the two apart reliably, so this
// does NOT try: retrying a permanent refusal costs the whole ladder (67 s)
// once, on a call the stage makes once per installation, and then the error
// is returned exactly as the API worded it. Not retrying a real propagation
// gap would fail a fresh installation's first rebuild instead, which is the
// case the retry exists for (design §8.1 Task 6, "a 403 is retried for about
// a minute"). Only a 403 counts — a 404 (the job is not there) and an
// unreadable answer must fail at once, not be retried into a delay.
func propagating(err error) bool {
	var ae *googleapi.Error
	return errors.As(err, &ae) && ae.Code == http.StatusForbidden
}

// PreloadedImage is the preloaded boot image FAMILY's name for one pinned
// base image: the module's own derivation (preload.tf), restated here so the
// Go side and the module cannot disagree about what the runs boot and with
// TestPreloadedImageMatchesTheModule holding the two together. What a job's
// VM boots is projects/<project>/global/images/family/<this>. The eight hex
// digits are the first of sha256(base), which is what the module's
// substr(sha256(var.base_image), 0, 8) computes. The name says nothing about
// Google's side of the image: the family's release is recorded on each
// generation (its base-release label) and how old a generation is is its
// creation date, which is what the scheduled rebuild reads (preload.sh).
func PreloadedImage(base string) string {
	sum := sha256.Sum256([]byte(base))
	return PreloadImage + "-" + hex.EncodeToString(sum[:])[:8]
}
