package infra

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"google.golang.org/api/apikeys/v2"
	artifactregistry "google.golang.org/api/artifactregistry/v1"
	billing "google.golang.org/api/cloudbilling/v1"
	crm "google.golang.org/api/cloudresourcemanager/v1"
	scheduler "google.golang.org/api/cloudscheduler/v1"
	firebasedatabase "google.golang.org/api/firebasedatabase/v1beta"
	"google.golang.org/api/googleapi"
	iam "google.golang.org/api/iam/v1"
	logging "google.golang.org/api/logging/v2"
	"google.golang.org/api/option"
	"google.golang.org/api/option/internaloption"
	run "google.golang.org/api/run/v2"
	secretmanager "google.golang.org/api/secretmanager/v1"
	serviceusage "google.golang.org/api/serviceusage/v1"
	storage "google.golang.org/api/storage/v1"
	htransport "google.golang.org/api/transport/http"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
)

// The roles whose live grants discovery compares with the spec's.
const (
	roleObjectUser     = "roles/storage.objectUser"
	roleSecretAccessor = "roles/secretmanager.secretAccessor"
)

// Clients are the Google API clients discovery and the readiness gates
// read through. They only ever read, except ServiceUsage, which enables
// Cloud Resource Manager when fugaro setup is confirmed to, and Run and
// RunHTTP, which update the check job when fugaro image refresh is
// confirmed to (checkjob.go).
type Clients struct {
	IAM *iam.Service
	AR  *artifactregistry.Service
	Run *run.Service
	// RunHTTP is the authenticated HTTP client Run sends through, to
	// Run.BasePath: the check job's raw read-modify-write (checkjob.go)
	// uses it, so that no field of the job passes through the Go types.
	RunHTTP *http.Client
	Secrets *secretmanager.Service
	Storage *storage.Service
	CRM     *crm.Service
	// Logging and Scheduler read the installation's log bucket and a
	// repository's Scheduler job.
	Logging   *logging.Service
	Scheduler *scheduler.Service
	// ServiceUsage is nil without credentials and without its endpoint.
	ServiceUsage *serviceusage.Service
	// Billing reads whether the Firebase project has billing; nil without
	// credentials and without its endpoint.
	Billing *billing.APIService
	// FirebaseDB lists the Firebase project's databases (fugaro update
	// --firebase-project checks them before anything is granted on the project);
	// nil like Billing.
	FirebaseDB *firebasedatabase.Service
	// APIKeys reads the Firebase project's API keys (fugaro update
	// --firebase-project adoption); nil like Billing.
	APIKeys *apikeys.Service
	// NoAuth is set with fakes: no credentials, so no quota project to ask about.
	NoAuth bool
	// QuotaProject is the project every call here is billed to, named by the
	// caller (the installation's own project), never read from the credentials.
	QuotaProject string
}

// Endpoints override the roots of the APIs gcp.Endpoints has no field for,
// so fakes can stand in. Empty means Google's own endpoint.
type Endpoints struct {
	IAM, ArtifactRegistry, Storage, ResourceManager, Scheduler string
	// ServiceUsage is the Service Usage API's, through which fugaro update
	// enables Cloud Resource Manager. Without credentials and without it,
	// there is no Service Usage client.
	ServiceUsage string
	// Billing is the Cloud Billing API's, which fugaro update --firebase-project
	// reads the Firebase project's billing through. Without credentials and
	// without it, there is no Billing client.
	Billing string
	// FirebaseDatabase is the Firebase Realtime Database management API's.
	FirebaseDatabase string
	// APIKeys is the API Keys API's, which fugaro update --firebase-project reads
	// the project's keys through. Without credentials and without it, there is
	// no API Keys client.
	APIKeys string
}

// discardLogger keeps the clients from logging requests (and their
// bodies) when GOOGLE_SDK_GO_LOGGING_LEVEL is set, as gcp's clients do.
var discardLogger = slog.New(slog.DiscardHandler)

// NewClients connects to every API discovery reads, with o's credentials,
// HTTP client and endpoints (Run and Secret Manager), and e's for the rest.
func NewClients(ctx context.Context, o gcp.Options, e Endpoints) (*Clients, error) {
	if o.Endpoints.NoAuth {
		// No credentials means fakes: an endpoint left empty would send the
		// call to Google itself.
		for name, v := range map[string]string{"run": o.Endpoints.Run, "secret_manager": o.Endpoints.SecretManager, "logging": o.Endpoints.Logging,
			"iam": e.IAM, "artifact_registry": e.ArtifactRegistry, "storage": e.Storage, "resource_manager": e.ResourceManager, "cloud_scheduler": e.Scheduler} {
			if v == "" {
				return nil, fmt.Errorf("endpoints: no_auth is set but the %s endpoint is not", name)
			}
		}
	}
	// withQuota: the target project is the quota project, named explicitly.
	// Nothing here falls back to the credentials' own quota project, which may
	// belong to another product.
	optsFor := func(endpoint string, withQuota bool) []option.ClientOption {
		out := []option.ClientOption{option.WithLogger(discardLogger)}
		if endpoint != "" {
			out = append(out, option.WithEndpoint(endpoint))
		}
		if o.Endpoints.NoAuth {
			out = append(out, option.WithoutAuthentication())
		} else if withQuota && o.GCPProject != "" {
			// User ADC has no project of its own, and some APIs refuse it
			// without a quota project.
			out = append(out, option.WithQuotaProject(o.GCPProject))
		}
		if o.HTTPClient != nil {
			out = append(out, option.WithHTTPClient(o.HTTPClient))
		}
		return out
	}
	opts := func(endpoint string) []option.ClientOption { return optsFor(endpoint, true) }
	var c Clients
	c.NoAuth = o.Endpoints.NoAuth
	c.QuotaProject = o.GCPProject
	var err error
	if c.IAM, err = iam.NewService(ctx, opts(e.IAM)...); err != nil {
		return nil, fmt.Errorf("connecting to IAM: %w", err)
	}
	if c.AR, err = artifactregistry.NewService(ctx, opts(e.ArtifactRegistry)...); err != nil {
		return nil, fmt.Errorf("connecting to Artifact Registry: %w", err)
	}
	if c.Run, c.RunHTTP, err = newRunService(ctx, opts(o.Endpoints.Run)); err != nil {
		return nil, fmt.Errorf("connecting to Cloud Run: %w", err)
	}
	if c.Secrets, err = secretmanager.NewService(ctx, opts(o.Endpoints.SecretManager)...); err != nil {
		return nil, fmt.Errorf("connecting to Secret Manager: %w", err)
	}
	if c.Storage, err = storage.NewService(ctx, opts(e.Storage)...); err != nil {
		return nil, fmt.Errorf("connecting to Cloud Storage: %w", err)
	}
	if c.CRM, err = crm.NewService(ctx, opts(e.ResourceManager)...); err != nil {
		return nil, fmt.Errorf("connecting to Resource Manager: %w", err)
	}
	if c.Logging, err = logging.NewService(ctx, opts(o.Endpoints.Logging)...); err != nil {
		return nil, fmt.Errorf("connecting to Cloud Logging: %w", err)
	}
	if c.Scheduler, err = scheduler.NewService(ctx, opts(e.Scheduler)...); err != nil {
		return nil, fmt.Errorf("connecting to Cloud Scheduler: %w", err)
	}
	// Only an enable calls it, so fakes without it are fine until then.
	if !o.Endpoints.NoAuth || e.ServiceUsage != "" {
		if c.ServiceUsage, err = serviceusage.NewService(ctx, opts(e.ServiceUsage)...); err != nil {
			return nil, fmt.Errorf("connecting to Service Usage: %w", err)
		}
	}
	// Only fugaro update --firebase-project calls it.
	if !o.Endpoints.NoAuth || e.Billing != "" {
		if c.Billing, err = billing.NewService(ctx, opts(e.Billing)...); err != nil {
			return nil, fmt.Errorf("connecting to Cloud Billing: %w", err)
		}
	}
	if !o.Endpoints.NoAuth || e.FirebaseDatabase != "" {
		if c.FirebaseDB, err = firebasedatabase.NewService(ctx, opts(e.FirebaseDatabase)...); err != nil {
			return nil, fmt.Errorf("connecting to Firebase Realtime Database management: %w", err)
		}
	}
	if !o.Endpoints.NoAuth || e.APIKeys != "" {
		if c.APIKeys, err = apikeys.NewService(ctx, opts(e.APIKeys)...); err != nil {
			return nil, fmt.Errorf("connecting to API Keys: %w", err)
		}
	}
	return &c, nil
}

// ForeignError refuses a resource that exists under one of our names but
// doesn't carry our marks, or carries another repository's: adopting it,
// granting on it or deleting it would take over something that isn't ours.
type ForeignError struct {
	Resource string // what, and its name
	Found    string // the marks it carries
	Want     string // the marks it should carry
}

func (e *ForeignError) Error() string {
	return fmt.Sprintf("%s exists but is not this installation's: it carries %s, not %s. fugaro refuses to adopt it; rename or remove it, or fix its marks if it is ours",
		e.Resource, e.Found, e.Want)
}

// BindingError refuses a live grant that doesn't match the planned one. A
// planned grant with another condition, or next to more than one, would
// add a second grant rather than adopt the live one.
type BindingError struct {
	Resource, Role, Member string
	Want                   string   // the planned grant
	Found                  []string // the member's live grants of the role
}

func (e *BindingError) Error() string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s: %s holds %d live %s grant(s) that don't match the planned one, so the plan would add a second grant next to them rather than adopt them; remove or fix the live grant:\n", e.Resource, e.Member, len(e.Found), e.Role)
	fmt.Fprintf(&b, "  - want:  %s\n", e.Want)
	for _, f := range e.Found {
		fmt.Fprintf(&b, "  + found: %s\n", f)
	}
	return strings.TrimSuffix(b.String(), "\n")
}

// describeCondition renders a condition byte for byte, quoted, so a
// difference of one space shows.
func describeCondition(c *Condition, description string) string {
	if c == nil {
		return "no condition"
	}
	s := "title=" + strconv.Quote(c.Title) + " expression=" + strconv.Quote(c.Expression)
	if description != "" {
		s += " description=" + strconv.Quote(description)
	}
	return s
}

// newRunService is run.NewService(ctx, opts...) built on an HTTP client of
// its own making, which it returns too: the client and endpoint are the
// ones run.NewService itself would make from opts (the same defaults, in
// the same order), so a raw call through it goes with the same credentials,
// quota project and endpoint override as the typed calls.
func newRunService(ctx context.Context, opts []option.ClientOption) (*run.Service, *http.Client, error) {
	all := append([]option.ClientOption{internaloption.WithDefaultScopes(
		"https://www.googleapis.com/auth/cloud-platform",
		"https://www.googleapis.com/auth/run",
		"https://www.googleapis.com/auth/run.readonly",
	)}, opts...)
	all = append(all,
		internaloption.WithDefaultEndpoint("https://run.googleapis.com/"),
		internaloption.WithDefaultEndpointTemplate("https://run.UNIVERSE_DOMAIN/"),
		internaloption.WithDefaultMTLSEndpoint("https://run.mtls.googleapis.com/"),
		internaloption.EnableNewAuthLibrary())
	hc, endpoint, err := htransport.NewClient(ctx, all...)
	if err != nil {
		return nil, nil, err
	}
	s, err := run.NewService(ctx, option.WithHTTPClient(hc), option.WithEndpoint(endpoint), option.WithLogger(discardLogger))
	if err != nil {
		return nil, nil, err
	}
	return s, hc, nil
}

// notFound reports whether err is the API's 404.
func notFound(err error) bool {
	var ae *googleapi.Error
	return errors.As(err, &ae) && ae.Code == http.StatusNotFound
}

// marks renders the labels of want's keys that have, sorted, with "none"
// for a missing one.
func marks(have, want map[string]string) string {
	var parts []string
	for _, k := range slices.Sorted(maps.Keys(want)) {
		v, ok := have[k]
		if !ok || v == "" {
			v = "none"
		}
		parts = append(parts, k+"="+v)
	}
	return strings.Join(parts, " ")
}

func hasMarks(have, want map[string]string) bool {
	for k, v := range want {
		if have[k] != v {
			return false
		}
	}
	return true
}

// discovery collects one discovery's imports and refusals.
type discovery struct {
	ctx      context.Context
	c        *Clients
	project  string
	number   uint64 // the project's number, once bucket read it
	im       Imports
	refusals []error
}

// absent is absent for the project discovery reads.
func (d *discovery) absent(err error, service string) bool {
	return absent(err, service, target{project: d.project, number: d.number})
}

func (d *discovery) refuse(err error) { d.refusals = append(d.refusals, err) }

func (d *discovery) foreign(resource string, have, want map[string]string) {
	d.refuse(&ForeignError{Resource: resource, Found: marks(have, want), Want: marks(want, want)})
}

// result is the discovery's imports, or every refusal as one user error
// (exit 1) and no imports.
func (d *discovery) result() (Imports, error) {
	if len(d.refusals) > 0 {
		return Imports{}, &UserError{Err: errors.Join(d.refusals...)}
	}
	return d.im, nil
}

func (d *discovery) add(k importKind, region, key, name string) {
	d.im.List = append(d.im.List, newImport(k, d.project, region, key, name))
}

// bucket reads the runs bucket and checks that it is in the project and
// carries fugaro=managed. It is nil when the bucket doesn't exist or is
// refused.
//
// name is the Fugaro project the bucket must belong to: a bucket labelled
// with another project's name is refused, and one without the label (an
// earlier apply made it) is adopted, since the plan adds the label.
func (d *discovery) bucket(name, projectName string) (*storage.Bucket, error) {
	num, err := ProjectNumber(d.ctx, d.c, d.project)
	if err != nil {
		return nil, err
	}
	d.number = num
	b, err := d.c.Storage.Buckets.Get(name).Context(d.ctx).Do()
	switch {
	// A disabled Storage API can't get here in practice (the state bucket
	// check and Terraform's backend need Storage first); if it did, the
	// plan's create would fail on the existing bucket.
	case d.absent(err, serviceStorage):
		return nil, nil
	case err != nil:
		return nil, fmt.Errorf("reading bucket gs://%s: %w", name, err)
	}
	// Bucket names are global: one of ours by name may be in another
	// project, whose owner a grant or an import would reach.
	if b.ProjectNumber != num {
		d.refuse(&ForeignError{Resource: "bucket gs://" + name, Found: "project number " + strconv.FormatUint(b.ProjectNumber, 10),
			Want: "project " + d.project + " (number " + strconv.FormatUint(num, 10) + ")"})
		return nil, nil
	}
	want := map[string]string{gcp.LabelManaged: gcp.ManagedValue}
	if !hasMarks(b.Labels, want) {
		d.foreign("bucket gs://"+name, b.Labels, want)
		return nil, nil
	}
	if have, ok := b.Labels[gcp.LabelProject]; ok && have != projectName {
		d.foreign("bucket gs://"+name, b.Labels, map[string]string{gcp.LabelManaged: gcp.ManagedValue, gcp.LabelProject: projectName})
		return nil, nil
	}
	return b, nil
}

// registry reads a Docker registry; it is nil when there is none.
func (d *discovery) registry(region, id string) (*artifactregistry.Repository, error) {
	name := "projects/" + d.project + "/locations/" + region + "/repositories/" + id
	r, err := d.c.AR.Projects.Locations.Repositories.Get(name).Context(d.ctx).Do()
	switch {
	case d.absent(err, serviceArtifactRegistry):
		return nil, nil
	case err != nil:
		return nil, fmt.Errorf("reading Artifact Registry repository %s: %w", name, err)
	}
	return r, nil
}

// The marks of the installation's resources that carry no labels, exactly
// as the installation module sets them: the custom roles' titles and the
// scheduler account's display name.
const (
	launcherRoleTitle       = "Fugaro launcher"
	jobRunnerRoleTitle      = "Fugaro job runner"
	buildSubmitterRoleTitle = "Fugaro build submitter"
	tagMoverRoleTitle       = "Fugaro tag mover"
	schedulerDisplayName    = "Fugaro scheduler"
)

// DiscoverInstallation finds the installation's resources that exist: the
// runs bucket, the legacy registry, the base registry and the shared image
// registry. Each that carries fugaro=managed (and, for the bucket, is in the
// project) is imported; one under our name without our mark is refused. A
// marked legacy registry sets AdoptLegacyRegistry; an unmarked one isn't ours
// and is left alone, since nothing plans it then.
//
// It also finds the singletons an earlier apply made, which a rollback's
// state rm leaves in place and whose create would then fail: the custom
// roles (by title), the scheduler account (by display name) and, with log
// isolation on, the log bucket (by name, since it carries no labels).
func DiscoverInstallation(ctx context.Context, c *Clients, spec InstallationSpec) (Imports, error) {
	d := &discovery{ctx: ctx, c: c, project: spec.Project}
	b, err := d.bucket(spec.RunsBucket, spec.FugaroProject)
	if err != nil {
		return Imports{}, err
	}
	if b != nil {
		d.add(importRunsBucket, spec.Region, "", spec.RunsBucket)
	}
	managed := map[string]string{gcp.LabelManaged: gcp.ManagedValue}
	legacy, err := d.registry(spec.Region, spec.Names.LegacyRegistry)
	if err != nil {
		return Imports{}, err
	}
	switch {
	case legacy != nil && hasMarks(legacy.Labels, managed):
		d.im.AdoptLegacyRegistry = true
		d.add(importLegacyRegistry, spec.Region, "", spec.Names.LegacyRegistry)
	case legacy != nil:
		d.im.Notes = append(d.im.Notes, fmt.Sprintf("registry %s-docker.pkg.dev/%s/%s has no %s label (it carries %s); left alone, not managed by Terraform",
			spec.Region, spec.Project, spec.Names.LegacyRegistry, marks(managed, managed), marks(legacy.Labels, managed)))
	}
	base, err := d.registry(spec.Region, spec.Names.BaseRegistry)
	if err != nil {
		return Imports{}, err
	}
	switch {
	case base != nil && hasMarks(base.Labels, managed):
		d.add(importBaseRegistry, spec.Region, "", spec.Names.BaseRegistry)
	case base != nil:
		d.foreign("Artifact Registry repository "+spec.Names.BaseRegistry, base.Labels, managed)
	}
	// The remote repository over ghcr.io (design §5.3): adopted when it
	// carries our mark — Check 43a creates it by hand before the
	// implementation exists — and refused by name when it does not, rather
	// than a Terraform "already exists" halfway through an apply.
	ghcr, err := d.registry(spec.Region, spec.Names.GhcrRegistry)
	if err != nil {
		return Imports{}, err
	}
	switch {
	case ghcr != nil && hasMarks(ghcr.Labels, managed):
		d.add(importGhcrRegistry, spec.Region, "", spec.Names.GhcrRegistry)
	case ghcr != nil:
		d.foreign("Artifact Registry repository "+spec.Names.GhcrRegistry, ghcr.Labels, managed)
	}
	// The shared image registry, one repository per installation (design
	// docs/forge-authorship-images/shared-images.md §2.6): a lost state, or a
	// rollback's state rm, leaves it live, and it is the config's own create
	// then — so it is adopted by its mark, or refused by name, exactly as the
	// remote repository above is.
	shared, err := d.registry(spec.Region, gcp.SharedRegistryRepoID())
	if err != nil {
		return Imports{}, err
	}
	switch {
	case shared != nil && hasMarks(shared.Labels, managed):
		d.add(importSharedRegistry, spec.Region, "", gcp.SharedRegistryRepoID())
	case shared != nil:
		d.foreign("Artifact Registry repository "+gcp.SharedRegistryRepoID(), shared.Labels, managed)
	}
	if err := d.installationSingletons(spec); err != nil {
		return Imports{}, err
	}
	if err := d.projectSecrets(spec); err != nil {
		return Imports{}, err
	}
	return d.result()
}

// projectSecrets adopts the installation module's project-wide secret
// containers that exist and are ours, and unions every correctly-labelled
// one that exists live into the map the root plans, so a name the current
// config no longer makes eligible is never dropped from for_each --
// prevent_destroy turns that into a hard terraform plan failure, before
// tf.Guard or any Fugaro code runs (N3, P2 extended from the repo module).
//
// The per-name Get is what an S2 pre-apply store needs: a value set with
// --project-wide before the installation root's first apply is adopted, not
// conflicted with. The List is what N3 needs: a second operator whose own
// local config lacks the entry (project_secrets/providers/claude_accounts
// are each operator-local) still plans the container the first operator
// created.
//
// A container wearing the retirement mark (IsRetiredCopy) is adopted the same
// way when the configuration plans its name: D3325 retires the copy of a name
// whose value moved to the grammar, and a configuration that plans that name
// again — an operator's own entry, or the release that dropped the derivation
// not yet applied — is the run that keeps it.
func (d *discovery) projectSecrets(spec InstallationSpec) error {
	out := maps.Clone(spec.ProjectSecrets)
	if out == nil {
		out = map[string]string{}
	}
	for _, logical := range slices.Sorted(maps.Keys(spec.ProjectSecrets)) {
		id := spec.ProjectSecrets[logical]
		s, err := d.c.Secrets.Projects.Secrets.Get("projects/" + d.project + "/secrets/" + id).Context(d.ctx).Do()
		switch {
		case d.absent(err, serviceSecretManager):
			continue
		case err != nil:
			return fmt.Errorf("reading project secret %s: %w", id, err)
		}
		want := map[string]string{gcp.LabelManaged: gcp.ManagedValue, gcp.LabelProject: spec.FugaroProject, gcp.LabelSecret: logical}
		switch {
		case hasMarks(s.Labels, want):
		case IsRetiredCopy(s.Labels, spec.FugaroProject, logical):
			// The copy D3325 retired, for a name this configuration plans
			// again: the module's own labels map writes LabelSecret back on
			// the apply, so the container is adopted rather than refused as a
			// foreign one — a refusal here fails the whole run, and one
			// operator's config may only ever fail its own.
			d.im.Notes = append(d.im.Notes, "project secret "+id+" is marked retired and this configuration plans its name again; the apply restores it")
		default:
			d.foreign("project secret "+id, s.Labels, want)
			continue
		}
		d.add(importProjectSecret, spec.Region, logical, id)
	}
	live, err := d.liveProjectSecrets(spec)
	if err != nil {
		return err
	}
	for _, logical := range slices.Sorted(maps.Keys(live)) {
		if _, known := out[logical]; known {
			continue
		}
		out[logical] = live[logical]
		d.add(importProjectSecret, spec.Region, logical, live[logical])
	}
	d.im.ProjectSecrets = out
	return nil
}

// liveProjectSecrets lists the project-wide containers that already exist
// and are ours (label fugaro=managed AND fugaro_project=<installation>), by
// logical name. A listed secret whose ID is not the one ProjectSecretID
// derives for its logical name cannot be the resource the plan manages, so
// it is left alone with a note rather than unioned in: adopting it is
// impossible and deleting it is not ours to do.
func (d *discovery) liveProjectSecrets(spec InstallationSpec) (map[string]string, error) {
	out := map[string]string{}
	labels := map[string]string{gcp.LabelManaged: gcp.ManagedValue, gcp.LabelProject: spec.FugaroProject}
	var filter []string
	for _, k := range slices.Sorted(maps.Keys(labels)) {
		filter = append(filter, "labels."+k+"="+labels[k])
	}
	err := d.c.Secrets.Projects.Secrets.List("projects/"+d.project).Filter(strings.Join(filter, " AND ")).Pages(d.ctx, func(p *secretmanager.ListSecretsResponse) error {
		for _, sec := range p.Secrets {
			logical := sec.Labels[gcp.LabelSecret]
			if logical == "" {
				continue
			}
			name := sec.Name[strings.LastIndex(sec.Name, "/")+1:]
			if want := gcp.ProjectSecretID(spec.FugaroProject, logical); name != want {
				d.im.Notes = append(d.im.Notes, fmt.Sprintf("project secret %s carries this installation's labels but is not the derived %s, so the plan neither adopts nor deletes it; remove it by hand, or rename it to %s, if it is not in use",
					name, want, want))
				continue
			}
			out[logical] = name
		}
		return nil
	})
	switch {
	// A disabled Secret Manager API means nothing is there to union, the
	// same answer every other read in this file gives it.
	case d.absent(err, serviceSecretManager):
		return out, nil
	case err != nil:
		return nil, fmt.Errorf("listing the project's secrets: %w", err)
	}
	return out, nil
}

// installationSingletons adopts the custom roles, the scheduler account
// and the log bucket that exist and are ours.
func (d *discovery) installationSingletons(spec InstallationSpec) error {
	ids := spec.Names.RoleIDs
	for _, r := range []struct {
		kind      importKind
		id, title string
	}{
		{importLauncherRole, ids.Launcher, launcherRoleTitle},
		{importJobRunnerRole, ids.JobRunner, jobRunnerRoleTitle},
		{importBuildSubmitterRole, ids.BuildSubmitter, buildSubmitterRoleTitle},
		{importTagMoverRole, ids.TagMover, tagMoverRoleTitle},
	} {
		name := "projects/" + d.project + "/roles/" + r.id
		role, err := d.c.IAM.Projects.Roles.Get(name).Context(d.ctx).Do()
		switch {
		case d.absent(err, serviceIAM):
			continue
		case err != nil:
			return fmt.Errorf("reading custom role %s: %w", name, err)
		case role.Title != r.title:
			d.refuse(&ForeignError{Resource: "custom role " + name, Found: "title " + strconv.Quote(role.Title), Want: "title " + strconv.Quote(r.title)})
		case role.Deleted:
			// The plan's create undeletes it; a deleted role can't be
			// imported.
			d.im.Notes = append(d.im.Notes, fmt.Sprintf("custom role %s is deleted; the plan's create restores it", name))
		default:
			d.add(r.kind, spec.Region, "", r.id)
		}
	}

	email := serviceAccountEmail(spec.Names.SchedulerServiceAccountID, d.project)
	switch dn, ok, err := d.accountName(email); {
	case err != nil:
		return err
	case !ok:
	case dn == schedulerDisplayName:
		d.add(importSchedulerSA, spec.Region, "", email)
	default:
		d.refuse(&ForeignError{Resource: "service account " + email, Found: "display name " + strconv.Quote(dn), Want: "display name " + strconv.Quote(schedulerDisplayName)})
	}

	if spec.LogIsolation != nil && !*spec.LogIsolation {
		return nil // nothing plans the log bucket
	}
	// A log bucket's location is permanent and cannot be derived from its ID:
	// a new installation's bucket is where the mapping says, an installation
	// made before this work has it in `global`, and one an operator moved is
	// wherever they moved it. So the project's buckets are listed in EVERY
	// location and ours is the one carrying our bucket ID (R5, F10). A read
	// that named one location would see nothing anywhere else, which is how a
	// later change to the mapping could hide an installation's own bucket and
	// plan a second one beside it.
	b, err := logBucketNamed(d.ctx, d.c, d.project, spec.Names.Log.Bucket)
	var ambiguous *LogBucketAmbiguousError
	switch {
	case d.absent(err, serviceLogging):
		return nil
	case errors.As(err, &ambiguous):
		d.refuse(err)
		return nil
	case err != nil:
		return fmt.Errorf("listing the log buckets of %s: %w", d.project, err)
	case b == nil:
		return nil // none of ours: the plan creates one where the mapping says
	}
	// The bucket's own location, read off the name the listing gave back
	// (projects/<project>/locations/<location>/buckets/<id>): every message
	// below names it and the import adopts the bucket at it, and nothing here
	// assumes one.
	loc, _ := logBucketLocationID(b.Name)
	// A bucket carries no labels, so its description is the mark. One without
	// it is someone else's: the plan would cut its retention, and a rollback
	// would delete it. It is never undeleted on our behalf either.
	if b.Description != spec.LogBucketDescription {
		d.refuse(fmt.Errorf("log bucket %s exists but is not this installation's: its description is %s, not %s. fugaro refuses to adopt it, since the plan would set its retention and a rollback would delete it. If it is Fugaro's, mark it (gcloud logging buckets update %s --location=%s --project %s --description=%s) and rerun fugaro update; if it isn't, a log bucket can't be renamed, so leave it and run fugaro update --no-log-isolation, which keeps Fugaro's job logs in _Default",
			b.Name, strconv.Quote(b.Description), strconv.Quote(spec.LogBucketDescription), spec.Names.Log.Bucket, loc, d.project, shellQuote(spec.LogBucketDescription)))
		return nil
	}
	if b.LifecycleState != logBucketActive {
		// Only a bucket pending deletion can be restored, so the refusal names
		// the undelete command for that state alone: a CREATING, UPDATING or
		// FAILED bucket is named as what it is, because the command would fail
		// on it (logBucketStateAdvice).
		d.refuse(fmt.Errorf("the installation's log bucket %s can be neither imported nor created: %s. Then rerun fugaro update",
			b.Name, logBucketStateAdvice(d.project, LogBucketRef{Name: b.Name, State: b.LifecycleState})))
		return nil
	}
	d.im.LogBucketLocation = loc
	d.add(importLogBucket, d.im.LogBucketLocation, "", spec.Names.Log.Bucket)
	return nil
}

// The log bucket lifecycle states this read tells apart. A bucket is adoptable
// only while it is ACTIVE, and only one that is DELETE_REQUESTED can be
// restored — undelete is what puts one back inside its seven-day window — so
// those two are the ones every message here branches on. CREATING, UPDATING and
// FAILED are not restorable at all, and naming the undelete command for one
// would be a command that fails.
const (
	logBucketActive          = "ACTIVE"
	logBucketDeleteRequested = "DELETE_REQUESTED"
)

// LogBucketRef is one bucket the listing found by ID: the name it gave back and
// the lifecycle state it is in. Both are the refusal's own facts — the name says
// which bucket a person has to act on, and the state says what can be done about
// it, which is why the message is worded from the state rather than assumed.
type LogBucketRef struct {
	Name  string
	State string
}

// LogBucketAmbiguousError refuses a project that holds the installation's log
// bucket ID in more than one location with nothing to choose between them: a
// bucket's ID is unique per location, so a project can hold ours twice — a
// location change replaces the bucket, and the old one stays until its
// deletion completes — and adopting the wrong one would set its retention and
// delete it on a rollback. The names of the buckets are the message's whole
// point: naming them is what lets a person say which is the installation's.
//
// Live is how many of them are ACTIVE. It is 0 when no bucket carrying the ID is
// ACTIVE: there is nothing to choose between because there is nothing to adopt,
// and the message says so rather than telling a person to delete a bucket that
// is already deleting. It is worded by each bucket's OWN state, and it names the
// undelete command only for the buckets that are DELETE_REQUESTED: restoring one
// is the way out — it is immediate, it keeps the logs the bucket holds, and it
// leaves exactly one ACTIVE, which this read then adopts — while a bucket that
// is CREATING, UPDATING or FAILED cannot be restored at all, and an undelete
// command printed for it would be a command that fails.
//
// Project is the project the buckets are in, which the zero-ACTIVE message
// names each undelete command with.
type LogBucketAmbiguousError struct {
	Buckets []LogBucketRef
	Live    int
	Project string
}

func (e *LogBucketAmbiguousError) Error() string {
	names := make([]string, 0, len(e.Buckets))
	for _, b := range e.Buckets {
		names = append(names, b.Name)
	}
	if e.Live == 0 {
		advice := make([]string, 0, len(e.Buckets))
		for _, b := range e.Buckets {
			advice = append(advice, logBucketStateAdvice(e.Project, b))
		}
		return fmt.Sprintf("the project holds %d log buckets with the installation's ID and none of them is ACTIVE: %s. A bucket that is not ACTIVE is not the installation's to adopt, and fugaro will not adopt one by chance, since the plan would set that bucket's retention and a rollback would delete it: %s. Then rerun fugaro update",
			len(e.Buckets), strings.Join(names, ", "), strings.Join(advice, "; "))
	}
	return fmt.Sprintf("the project holds %d log buckets with the installation's ID: %s. fugaro cannot tell which one is the installation's, and it will not adopt one by chance, since the plan would set that bucket's retention and a rollback would delete it: remove all but one of them (gcloud logging buckets delete <id> --location=<location> --project <project>), then rerun fugaro update",
		len(e.Buckets), strings.Join(names, ", "))
}

// logBucketStateAdvice is what a refusal says about one bucket that is not
// ACTIVE: the state it is in and what can be done about it. Only a bucket
// pending deletion can be restored, so only DELETE_REQUESTED names the undelete
// command; a bucket in any other state is named as what it is, because the
// command would fail on it and the bucket is not one this installation may
// adopt either way.
func logBucketStateAdvice(project string, b LogBucketRef) string {
	if b.State == logBucketDeleteRequested {
		loc, _ := logBucketLocationID(b.Name)
		return fmt.Sprintf("%s is DELETE_REQUESTED (it is gone in 7 days, logs and all) and can be restored with %s", b.Name, LogBucketUndelete(project, loc))
	}
	return fmt.Sprintf("%s is %s, and nothing restores a bucket in that state", b.Name, b.State)
}

// logBucketNamed is the project's log bucket of ID id, found by listing the
// project's log buckets in EVERY location: a bucket's location is permanent
// and its ID carries none, so this is the only read that finds one wherever
// it is (R5, F10).
//
// The ID can be in two locations at once, and only one of them is this
// installation's: a bucket the mapping moved away from sits in
// DELETE_REQUESTED until its deletion completes, while the one the mapping
// made in its place is ACTIVE, so the ACTIVE one answers for the ID. Two
// ACTIVE ones answer for nothing and the read refuses through
// LogBucketAmbiguousError, naming both, rather than import whichever the
// listing happened to return last; so does a project whose no bucket carrying
// the ID is ACTIVE, with the message worded by each bucket's own state and
// naming the undelete command only for the buckets pending deletion.
//
// It is nil, with no error, when the project holds no such bucket. A 404 (the
// project is gone) and a disabled Logging API are the errors they are, and
// the caller reads them through d.absent, as every other read here does.
func logBucketNamed(ctx context.Context, c *Clients, project, id string) (*logging.LogBucket, error) {
	var found []*logging.LogBucket
	err := c.Logging.Projects.Locations.Buckets.List("projects/"+project+"/locations/-").Context(ctx).
		Pages(ctx, func(p *logging.ListBucketsResponse) error {
			for _, b := range p.Buckets {
				if _, name := logBucketLocationID(b.Name); name == id {
					found = append(found, b)
				}
			}
			return nil
		})
	if err != nil {
		return nil, err
	}
	switch len(found) {
	case 0:
		return nil, nil
	case 1:
		return found[0], nil
	}
	var live []*logging.LogBucket
	buckets := make([]LogBucketRef, 0, len(found))
	for _, b := range found {
		buckets = append(buckets, LogBucketRef{Name: b.Name, State: b.LifecycleState})
		if b.LifecycleState == logBucketActive {
			live = append(live, b)
		}
	}
	if len(live) == 1 {
		return live[0], nil
	}
	return nil, &LogBucketAmbiguousError{Buckets: buckets, Live: len(live), Project: project}
}

// Existing is what discovery found of a repository's live jobs and
// accounts, for Readiness.
type Existing struct {
	// Jobs are the workflows whose job exists, with the job's current
	// image.
	Jobs map[string]string
	// DisplayNames are the job accounts whose display name is the
	// bootstrap's, by workflow. The spec keeps it, so the plan doesn't
	// rename the account.
	DisplayNames map[string]string
	// CheckJob says the repository's check job exists (and is ours).
	CheckJob bool
	// ExtraSecrets are the correctly-labelled repo secrets that exist live
	// but that the current config no longer computes (logical name → ID),
	// e.g. a provider that was eligible everywhere under §3a's no-list rule
	// and is now excluded by a newly added list. Readiness unions them into
	// the tfvars-reaching Secrets map, so a config edit can never shrink
	// rs.Secrets's for_each and trip prevent_destroy (P2 extended, N4).
	ExtraSecrets map[string]string
	// ProjectSecretsOK are the project-wide candidates whose live secret at
	// gcp.ProjectSecretID carries this installation's own labels, by logical
	// name. A candidate whose secret does not exist yet is simply absent;
	// one that exists with the wrong labels is refused outright (an
	// accident/drift guard, not a squatting defense -- SF7).
	ProjectSecretsOK map[string]bool
	// ProjectNumber is the project's number, which the readiness gates
	// match a SERVICE_DISABLED answer's consumer against (0: unknown).
	ProjectNumber uint64
	// PolicyExists says the project has published a project policy
	// (projectpolicy.PathShared, under rules new enough for it to be
	// readable). Discovery cannot see it: the database is read through the
	// *operator's* credentials, which only the CLI holds, so the caller that
	// has them fills this in (internal/cli's policyReadOnce). It is the
	// fact that turns the Firebase requirement into a gate (D11, plan task
	// 1.4 step 2).
	PolicyExists bool
	// JobsFirebase are the workflows whose existing job carries the
	// Firebase backend in its container environment (RTDBURLEnv and
	// FirebaseAPIKeyEnv, both). It is what Readiness compares against the
	// job it is about to write: a local config that names no
	// budget.rtdb_url deploys a job without the backend, and an update that
	// removes these two from a job that has them takes the project's policy
	// away from every run of the repository — silently, because a run with
	// no backend cannot tell "no policy" from "no way to read one".
	JobsFirebase map[string]bool
}

// uniqueSecrets are the logical secrets ws mounts, sorted.
func uniqueSecrets(ws WorkflowSpec) []string {
	return slices.Compact(slices.Sorted(maps.Values(ws.SecretEnv)))
}

// extraSecrets lists the repository's own secrets (label fugaro_repo) and
// reports, in out, every logical name that is not already a key of
// spec.Secrets: one the current config no longer computes, but that exists
// and is ours. The caller unions these into the plan's Secrets map so a
// config edit can never shrink it (N4). Listing by label is the same
// metadata-only call the repository's own secrets loop already makes -- and
// the same one Orphans makes, which is why a refusal degrades here too
// rather than stopping the run: it is a note naming the call, the permission
// and the gcloud command, and the union is what is lost, not the run.
func (d *discovery) extraSecrets(spec RepoSpec, out map[string]string) error {
	err := d.c.Secrets.Projects.Secrets.List("projects/"+d.project).Filter(labelFilter(OrphanLabels(spec))).Pages(d.ctx, func(p *secretmanager.ListSecretsResponse) error {
		for _, sec := range p.Secrets {
			logical := sec.Labels[gcp.LabelSecret]
			if logical == "" {
				continue
			}
			if _, known := spec.Secrets[logical]; known {
				continue
			}
			// A model credential this run releases (CopiedModelSecrets,
			// KS15/D3005) is not one the labels may adopt back. The release
			// took the name out of spec.Secrets, so the container is live and
			// labelled for exactly as long as the run that deletes it takes:
			// adopting it here would put the name back into the plan's
			// for_each, write it an import the module no longer declares, and
			// leave the run planning to keep the container it means to delete.
			if slices.Contains(spec.CopiedModelSecrets, logical) {
				continue
			}
			out[logical] = sec.Name[strings.LastIndex(sec.Name, "/")+1:]
		}
		return nil
	})
	switch {
	// A disabled Secret Manager API means nothing is there to union, the
	// same answer every other read in this file gives it.
	case d.absent(err, serviceSecretManager):
		return nil
	case err != nil:
		// A refused list narrows what discovery can adopt; it does not end
		// the run. This is the same rule design §3.1a gives the retirement's
		// own label calls -- a read whose failure narrows what the run can
		// see, reported loudly rather than silently -- and the same
		// permission answers both, since they are the same call. What is
		// narrower here is the union: a container the configuration no
		// longer computes is left out of the plan's for_each instead of
		// being adopted back into it, so the plan meets the module's
		// prevent_destroy rather than this run's silence. An abandoned
		// context is not a degradation: that is the run giving up.
		if d.ctx.Err() != nil {
			return fmt.Errorf("listing the repository's secrets: %w", err)
		}
		d.im.Notes = append(d.im.Notes, fmt.Sprintf("could not list the repository's secrets (secretmanager.secrets.list): %v; a container the configuration no longer computes cannot be adopted back into the plan, so the plan may refuse on lifecycle.prevent_destroy instead of keeping it. Check by hand with: gcloud secrets list --project %s --filter='%s'",
			err, d.project, labelFilter(OrphanLabels(spec))))
		return nil
	}
	return nil
}

// DiscoverRepo finds the repository's resources that exist and checks
// each one's marks: its secrets, image registry, build account and check
// job, and each workflow's job account and job. What passes is imported,
// what fails is refused (a *ForeignError), and what doesn't exist is left
// for the plan to create.
//
// It also reads the live grants of each existing job account on the runs
// bucket and on its secrets. Grants aren't imported (see BindingCount), so
// a live grant that differs from the planned one is refused with a
// *BindingError: the plan would add a second grant next to it.
func DiscoverRepo(ctx context.Context, c *Clients, spec RepoSpec) (Imports, Existing, error) {
	d := &discovery{ctx: ctx, c: c, project: spec.GCPProject}
	ex := Existing{Jobs: map[string]string{}, DisplayNames: map[string]string{}, ExtraSecrets: map[string]string{}, ProjectSecretsOK: map[string]bool{}}
	b, err := d.bucket(spec.Installation.RunsBucket, spec.Installation.ProjectName)
	if err != nil {
		return Imports{}, Existing{}, err
	}

	// Secrets, and their live policies for the accessor check.
	secretPolicies := map[string]*secretmanager.Policy{}
	for _, logical := range slices.Sorted(maps.Keys(spec.Secrets)) {
		id := spec.Secrets[logical]
		name := "projects/" + spec.GCPProject + "/secrets/" + id
		s, err := c.Secrets.Projects.Secrets.Get(name).Context(ctx).Do()
		switch {
		case d.absent(err, serviceSecretManager):
			continue
		case err != nil:
			return Imports{}, Existing{}, fmt.Errorf("reading secret %s: %w", id, err)
		}
		want := map[string]string{gcp.LabelManaged: gcp.ManagedValue, gcp.LabelRepo: spec.Label, gcp.LabelSecret: logical}
		if !hasMarks(s.Labels, want) {
			d.foreign("secret "+id, s.Labels, want)
			continue
		}
		d.add(importSecret, spec.Region, logical, id)
		p, err := secretPolicy(ctx, c.Secrets, spec.GCPProject, id)
		if err != nil {
			return Imports{}, Existing{}, err
		}
		secretPolicies[logical] = p
	}

	// Secrets the current config no longer computes but that still exist and
	// are ours (N4): a List under this repository's own label, so a name a
	// narrowed config dropped is unioned back into the plan rather than
	// deleted. Only the label set is trusted here; the ID is whatever the
	// live secret carries, so a name that was ours stays ours.
	if err := d.extraSecrets(spec, ex.ExtraSecrets); err != nil {
		return Imports{}, Existing{}, err
	}
	// Readiness unions these into the plan's Secrets too (N4), so each one
	// is a container Terraform plans just as the loop above plans the ones
	// the config still computes -- and gets the same two things that loop
	// gives them (plan follow-up 3): the import, without which the next
	// apply tries to create a container that already exists (a 409), and the
	// live policy, without which the grant checks and the extra-accessors
	// note below see nothing at all for that name.
	for _, logical := range slices.Sorted(maps.Keys(ex.ExtraSecrets)) {
		id := ex.ExtraSecrets[logical]
		d.add(importSecret, spec.Region, logical, id)
		p, err := secretPolicy(ctx, c.Secrets, spec.GCPProject, id)
		if err != nil {
			return Imports{}, Existing{}, err
		}
		secretPolicies[logical] = p
	}

	// The project-wide candidates: does a secret already exist at the
	// computed ID, and is it ours? A mismatch is refused (d.foreign), the
	// same path an unmarked repo secret already takes; an absent one is
	// simply not in the map yet.
	for _, logical := range slices.Sorted(maps.Keys(spec.ProjectSecretCandidates)) {
		id := spec.ProjectSecretCandidates[logical]
		name := "projects/" + spec.GCPProject + "/secrets/" + id
		s, err := c.Secrets.Projects.Secrets.Get(name).Context(ctx).Do()
		switch {
		case d.absent(err, serviceSecretManager):
			continue
		case err != nil:
			return Imports{}, Existing{}, fmt.Errorf("reading project secret %s: %w", id, err)
		}
		want := map[string]string{gcp.LabelManaged: gcp.ManagedValue, gcp.LabelProject: spec.Installation.ProjectName, gcp.LabelSecret: logical}
		if !hasMarks(s.Labels, want) {
			d.foreign("project secret "+id, s.Labels, want)
			continue
		}
		ex.ProjectSecretsOK[logical] = true
	}

	// The repository's image registry, and the build account: a repository the
	// catalog covers has neither (RepoSpec.DerivedImage), so there is nothing
	// to import and nothing to judge foreign.
	if spec.DerivedImage {
		repoMarks := map[string]string{gcp.LabelManaged: gcp.ManagedValue, gcp.LabelRepo: spec.Label}
		r, err := d.registry(spec.Region, spec.Registry.RepositoryID)
		if err != nil {
			return Imports{}, Existing{}, err
		}
		switch {
		case r != nil && hasMarks(r.Labels, repoMarks):
			d.add(importRepoRegistry, spec.Region, "", spec.Registry.RepositoryID)
		case r != nil:
			d.foreign("Artifact Registry repository "+spec.Registry.RepositoryID, r.Labels, repoMarks)
		}

		if dn, ok, err := d.accountName(spec.BuildServiceAccountEmail); err != nil {
			return Imports{}, Existing{}, err
		} else if ok {
			if dn == spec.BuildServiceAccount.DisplayName {
				d.add(importBuildSA, spec.Region, "", spec.BuildServiceAccountEmail)
			} else {
				d.refuse(&ForeignError{Resource: "service account " + spec.BuildServiceAccountEmail,
					Found: "display name " + strconv.Quote(dn), Want: "display name " + strconv.Quote(spec.BuildServiceAccount.DisplayName)})
			}
		}
	}

	// The check job.
	if spec.Check != nil {
		want := map[string]string{gcp.LabelManaged: gcp.ManagedValue, gcp.LabelRepo: spec.Label, gcp.LabelRole: gcp.RoleCheck}
		if j, err := d.job(spec.Region, spec.Check.Job); err != nil {
			return Imports{}, Existing{}, err
		} else if j != nil {
			if hasMarks(j.Labels, want) {
				d.add(importCheckJob, spec.Region, "", spec.Check.Job)
				ex.CheckJob = true
			} else {
				d.foreign("Cloud Run job "+spec.Check.Job, j.Labels, want)
			}
		}
	}

	// The check's Scheduler job, in the scheduler region: it carries no
	// labels, so it is ours when it starts this repository's check job as
	// the scheduler account.
	if spec.Check != nil {
		if err := d.schedulerJob(spec); err != nil {
			return Imports{}, Existing{}, err
		}
	}

	// Each workflow's job account and job, and the account's live grants.
	for _, name := range slices.Sorted(maps.Keys(spec.Workflows)) {
		ws := spec.Workflows[name]
		dn, exists, err := d.accountName(ws.ServiceAccountEmail)
		if err != nil {
			return Imports{}, Existing{}, err
		}
		if exists {
			legacy := gcp.LegacyJobSADisplayName(ws.Slug, name)
			switch dn {
			case ws.ServiceAccount.DisplayName:
				d.add(importJobSA, spec.Region, name, ws.ServiceAccountEmail)
			case legacy:
				d.add(importJobSA, spec.Region, name, ws.ServiceAccountEmail)
				ex.DisplayNames[name] = legacy
			default:
				d.refuse(&ForeignError{Resource: "service account " + ws.ServiceAccountEmail, Found: "display name " + strconv.Quote(dn),
					Want: "display name " + strconv.Quote(ws.ServiceAccount.DisplayName) + " or " + strconv.Quote(legacy)})
				exists = false
			}
		}
		if exists {
			if err := d.checkGrants(spec, ws, b, secretPolicies); err != nil {
				return Imports{}, Existing{}, err
			}
		} else {
			d.im.Bindings.New += 1 + len(uniqueSecrets(ws))
		}

		j, err := d.job(spec.Region, ws.Job)
		if err != nil {
			return Imports{}, Existing{}, err
		}
		if j != nil {
			if hasMarks(j.Labels, ws.Labels) {
				d.add(importJob, spec.Region, name, ws.Job)
				ex.Jobs[name] = jobImage(j)
				if jobCarriesFirebase(j) {
					if ex.JobsFirebase == nil {
						ex.JobsFirebase = map[string]bool{}
					}
					ex.JobsFirebase[name] = true
				}
			} else {
				d.foreign("Cloud Run job "+ws.Job, j.Labels, ws.Labels)
			}
		}
	}
	d.noteExtraAccessors(spec, ex.ExtraSecrets, secretPolicies)

	im, err := d.result()
	if err != nil {
		return Imports{}, Existing{}, err
	}
	ex.ProjectNumber = d.number
	return im, ex, nil
}

// checkRunURI is the URL the check's Scheduler job posts to: the check
// job's run, in the repository's region.
func checkRunURI(spec RepoSpec) string {
	return "https://run.googleapis.com/v2/projects/" + spec.GCPProject + "/locations/" + spec.Region + "/jobs/" + spec.Check.Job + ":run"
}

// schedulerJob adopts the check's Scheduler job when it exists and is
// ours.
func (d *discovery) schedulerJob(spec RepoSpec) error {
	name := "projects/" + d.project + "/locations/" + spec.Check.SchedulerRegion + "/jobs/" + spec.Check.SchedulerJob
	j, err := d.c.Scheduler.Projects.Locations.Jobs.Get(name).Context(d.ctx).Do()
	switch {
	case d.absent(err, serviceScheduler):
		return nil
	case err != nil:
		return fmt.Errorf("reading Cloud Scheduler job %s: %w", name, err)
	}
	var uri, email string
	if j.HttpTarget != nil {
		uri = j.HttpTarget.Uri
		if j.HttpTarget.OauthToken != nil {
			email = j.HttpTarget.OauthToken.ServiceAccountEmail
		}
	}
	wantURI, wantEmail := checkRunURI(spec), spec.Installation.SchedulerServiceAccount
	if uri != wantURI || email != wantEmail {
		d.refuse(&ForeignError{Resource: "Cloud Scheduler job " + spec.Check.SchedulerJob,
			Found: "target " + strconv.Quote(uri) + " as " + strconv.Quote(email),
			Want:  "target " + strconv.Quote(wantURI) + " as " + strconv.Quote(wantEmail)})
		return nil
	}
	d.add(importSchedulerJob, spec.Check.SchedulerRegion, "", spec.Check.SchedulerJob)
	return nil
}

// accountName is the display name of the service account email, and
// whether it exists.
func (d *discovery) accountName(email string) (string, bool, error) {
	a, err := d.c.IAM.Projects.ServiceAccounts.Get("projects/" + d.project + "/serviceAccounts/" + email).Context(d.ctx).Do()
	switch {
	case d.absent(err, serviceIAM):
		return "", false, nil
	case err != nil:
		return "", false, fmt.Errorf("reading service account %s: %w", email, err)
	}
	return a.DisplayName, true, nil
}

// job reads a Cloud Run job; it is nil when there is none.
func (d *discovery) job(region, name string) (*run.GoogleCloudRunV2Job, error) {
	full := "projects/" + d.project + "/locations/" + region + "/jobs/" + name
	j, err := d.c.Run.Projects.Locations.Jobs.Get(full).Context(d.ctx).Do()
	switch {
	case d.absent(err, serviceRun):
		return nil, nil
	case err != nil:
		return nil, fmt.Errorf("reading Cloud Run job %s: %w", name, err)
	}
	return j, nil
}

// jobImage is the image of a job's first container, as the job holds it.
func jobImage(j *run.GoogleCloudRunV2Job) string {
	if j.Template == nil || j.Template.Template == nil || len(j.Template.Template.Containers) == 0 {
		return ""
	}
	return j.Template.Template.Containers[0].Image
}

// jobCarriesFirebase reports whether a job's container environment holds what
// a run needs to read the project's policy: the database's address and the
// Firebase web key. It is jobImage's sibling, reading the same Jobs.Get
// answer, and it never reads a secret (both are plain values, the key being
// public by design).
func jobCarriesFirebase(j *run.GoogleCloudRunV2Job) bool {
	if j.Template == nil || j.Template.Template == nil {
		return false
	}
	var url, key bool
	for _, c := range j.Template.Template.Containers {
		for _, e := range c.Env {
			switch e.Name {
			case RTDBURLEnv:
				url = e.Value != ""
			case FirebaseAPIKeyEnv:
				key = e.Value != ""
			}
		}
	}
	return url && key
}

// checkGrants compares the existing job account's live grants with the
// planned ones: its conditional objectUser on the runs bucket (b, nil when
// the bucket doesn't exist) and its accessor on each secret it mounts.
func (d *discovery) checkGrants(spec RepoSpec, ws WorkflowSpec, b *storage.Bucket, secretPolicies map[string]*secretmanager.Policy) error {
	member := "serviceAccount:" + ws.ServiceAccountEmail
	if b == nil {
		d.im.Bindings.New++
	} else {
		p, err := d.c.Storage.Buckets.GetIamPolicy(b.Name).OptionsRequestedPolicyVersion(3).Context(d.ctx).Do()
		if err != nil {
			return fmt.Errorf("reading the IAM policy of gs://%s: %w", b.Name, err)
		}
		var found []string
		match := false
		for _, g := range p.Bindings {
			if g.Role != roleObjectUser || !slices.Contains(g.Members, member) {
				continue
			}
			var c *Condition
			desc := ""
			if g.Condition != nil {
				c, desc = &Condition{Title: g.Condition.Title, Expression: g.Condition.Expression}, g.Condition.Description
			}
			found = append(found, describeCondition(c, desc))
			match = c != nil && *c == ws.BucketCondition && desc == ""
		}
		switch {
		case len(found) == 0:
			d.im.Bindings.New++
		case len(found) == 1 && match:
			d.im.Bindings.Adopted++
		default:
			d.refuse(&BindingError{Resource: "bucket gs://" + b.Name, Role: roleObjectUser, Member: member,
				Want: describeCondition(&ws.BucketCondition, ""), Found: found})
		}
	}
	for _, logical := range uniqueSecrets(ws) {
		p := secretPolicies[logical]
		if p == nil { // the secret doesn't exist yet, or was refused
			d.im.Bindings.New++
			continue
		}
		var conditional []string
		plain := false
		for _, g := range p.Bindings {
			if g.Role != roleSecretAccessor || !slices.Contains(g.Members, member) {
				continue
			}
			if g.Condition == nil {
				plain = true
				continue
			}
			conditional = append(conditional, describeCondition(&Condition{Title: g.Condition.Title, Expression: g.Condition.Expression}, g.Condition.Description))
		}
		switch {
		case plain:
			d.im.Bindings.Adopted++
		case len(conditional) == 0:
			d.im.Bindings.New++
		default:
			d.refuse(&BindingError{Resource: "secret " + spec.Secrets[logical], Role: roleSecretAccessor, Member: member,
				Want: describeCondition(nil, ""), Found: conditional})
		}
	}
	return nil
}

// noteExtraAccessors records the accessors of each existing secret that the
// spec doesn't plan: the plan leaves them, since it grants only members.
// extras carries the live IDs of the secrets the current config no longer
// computes (Existing.ExtraSecrets) -- their names are in this map's keys
// but not in spec.Secrets, which Readiness's own union fills in later.
//
// The fact goes to Imports.Details and not to Notes: the update neither makes
// nor withdraws such a grant, so there is no step for the operator and nothing
// to say at the terminal. It is deliberately also not removed -- the container
// and its grant may be one a run of the release behind still holds (an
// in-flight run mounts the token of a mix stage account, and the credentials
// service reads it), and an update never rewrites what a run holds
// (docs/design/update-in-flight.md). Whether one may be withdrawn is the
// delete-classes question the ground rules leave open.
func (d *discovery) noteExtraAccessors(spec RepoSpec, extras map[string]string, secretPolicies map[string]*secretmanager.Policy) {
	planned := map[string]map[string]bool{}
	plan := func(logical, email string) {
		if planned[logical] == nil {
			planned[logical] = map[string]bool{}
		}
		planned[logical]["serviceAccount:"+email] = true
	}
	for _, ws := range spec.Workflows {
		for _, logical := range uniqueSecrets(ws) {
			plan(logical, ws.ServiceAccountEmail)
		}
	}
	if spec.DerivedImage {
		for _, logical := range spec.BuildSecrets {
			plan(logical, spec.BuildServiceAccountEmail)
		}
	}
	for _, logical := range slices.Sorted(maps.Keys(secretPolicies)) {
		var extra []string
		for _, g := range secretPolicies[logical].Bindings {
			if g.Role != roleSecretAccessor {
				continue
			}
			for _, m := range g.Members {
				if !planned[logical][m] && !slices.Contains(extra, m) {
					extra = append(extra, m)
				}
			}
		}
		if len(extra) > 0 {
			slices.Sort(extra)
			id := spec.Secrets[logical]
			if id == "" {
				id = extras[logical]
			}
			d.im.Details = append(d.im.Details, fmt.Sprintf("secret %s can also be read by %s, which the plan neither grants nor removes",
				id, strings.Join(extra, ", ")))
		}
	}
}

// shellQuote quotes s for a POSIX shell, for a command a message prints.
func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }
