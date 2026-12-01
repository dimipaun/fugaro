// Package gcp implements the backend on Google Cloud: Cloud Run jobs,
// Cloud Logging, Secret Manager and Cloud Build (design §3.4, §8).
package gcp

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/secretname"
)

// Name limits and hash widths (checked 2026-09-28):
//   - Cloud Run job: at most 49 characters ("Cloud Run job names must be 49
//     characters or less", cloud.google.com/run/docs/create-jobs). The
//     execute page adds that job name plus an execution token must stay
//     under 63 (cloud.google.com/run/docs/execute/jobs), which 49 leaves
//     room for.
//   - Service account ID: 6 to 30 lowercase letters, digits and dashes
//     (cloud.google.com/iam/docs/service-accounts-create).
//   - Secret Manager ID: at most 255 of [A-Za-z0-9_-]
//     (secret-manager/docs/reference/rest/v1/projects.secrets/create).
//   - Image repository component: 128 is our own choice, well within the
//     Docker distribution's 255 in total; Artifact Registry states none.
//   - Artifact Registry repository ID: at most 63 lowercase letters,
//     digits and dashes, starting with a letter and ending with a letter or
//     digit (cloud.google.com/artifact-registry/docs/repositories/create-repos).
//
// Each name carries the widest hash its limit allows while keeping a
// readable prefix: 12 hex for jobs, 8 for service accounts (only 30
// characters), 16 for secrets and images. A hash stops accidental
// collisions; the control against a chosen one is the ownership check
// fugaro update makes before adopting a job, service account or secret.
const (
	maxJobName  = 49
	maxSAID     = 30
	maxSecretID = 255
	maxImage    = 128
	maxRegistry = 63

	jobHashHex      = 12
	saHashHex       = 8
	secretHashHex   = 16
	imageHashHex    = 16
	registryHashHex = 12
)

// Labels on the resources Fugaro manages (design §3.2): every one carries
// LabelManaged=ManagedValue; jobs and secrets carry LabelRepo (RepoLabel of
// the slug) and LabelWorkflow or LabelSecret. They are the ownership check
// before a reuse or a delete.
const (
	LabelManaged  = "fugaro"
	ManagedValue  = "managed"
	LabelRepo     = "fugaro_repo"
	LabelWorkflow = "fugaro_workflow"
	LabelSecret   = "fugaro_secret"
	// LabelRetired marks a project-wide container whose value has moved into
	// the fugaro_p_<name> grammar (D3325): it carries the logical name in place
	// of LabelSecret, and it carries no LabelSecret at all, which is what takes
	// the container out of discovery's live read of the module's for_each
	// (internal/infra's liveProjectSecrets skips a listed secret with no
	// fugaro_secret). The mark is what keeps a retired copy from being adopted
	// back by the plan that dropped it, and what tells a later run that the
	// container is neither a foreign one nor an orphan of this repository.
	LabelRetired = "fugaro_retired"
	// LabelRole marks a repository's image check job, which carries it
	// (with RoleCheck) in place of LabelWorkflow.
	LabelRole = "fugaro_role"
	// LabelProject names the Fugaro project on the runs bucket (a label
	// value is a valid project name).
	LabelProject = "fugaro_project"
	// LabelProfile marks a shared project job, the one job of a (profile,
	// provider, account) triple (design §4.1): the project module writes it
	// beside the profile's provider and account labels. A job a run lands on
	// wears LabelWorkflow or this one; the installation's own support jobs —
	// the reaper, the coordinator, the history and catalog checks, a
	// repository's image check — wear LabelRole instead.
	LabelProfile = "fugaro_profile"
	// LabelEntry marks a profile job, which carries LabelProfile beside it and
	// this one for the catalog entry it deploys (F13): the job of (profile,
	// entry) is the only job a run lands on under the job model, and the entry
	// is what tells two jobs of one profile apart. It is also what keeps such a
	// job out of the reads that walk the per-account project jobs by
	// LabelProfile alone (internal/infra.LiveProjectJobs): those jobs are the
	// ones a retirement may delete, and a profile job is nobody's to retire.
	LabelEntry = "fugaro_entry"
	RoleCheck  = "check"
)

var unsafeLabelRE = regexp.MustCompile(`[^a-z0-9_-]`)

// RepoLabel is the LabelRepo value of a repository slug: every character
// outside [a-z0-9_-] becomes "_", the rule Secret Manager labels use too.
// GCP label values are at most 63 characters. The label derives from the
// slug and must never be truncated: a long slug ends in its hash suffix,
// and cutting it off would make two repositories' labels equal. So a label
// that would be too long is an error, not a shorter label.
func RepoLabel(slug string) (string, error) {
	v := unsafeLabelRE.ReplaceAllString(slug, "_")
	if len(v) > 63 {
		return "", fmt.Errorf("repository slug %s is too long for a GCP label (%d > 63 characters)", slug, len(v))
	}
	return v, nil
}

var unsafeNameRE = regexp.MustCompile(`[^a-z0-9-]+`)

func sanitize(s string) string {
	s = unsafeNameRE.ReplaceAllString(strings.ToLower(s), "-")
	for strings.Contains(s, "--") {
		s = strings.ReplaceAll(s, "--", "-")
	}
	return strings.Trim(s, "-")
}

// derive is readable, truncated to fit limit, then "-" and hexLen hex of
// sha256(slug NUL second). The readable part is lossy (sanitizing and
// joining with '-' merge distinct inputs); the hash, over the raw pair, is
// what keeps distinct (slug, second) pairs apart. It always ends in a hex
// digit, and starts with readable's first character.
func derive(readable, slug, second string, limit, hexLen int) string {
	sum := sha256.Sum256([]byte(slug + "\x00" + second))
	suffix := "-" + hex.EncodeToString(sum[:])[:hexLen]
	if len(readable) > limit-len(suffix) {
		readable = readable[:limit-len(suffix)]
	}
	readable = strings.TrimRight(readable, "-")
	if readable == "" {
		return suffix[1:]
	}
	return readable + suffix
}

// slugHashRE is task.Slug's 16-hex hash suffix. The readable part of a name
// leaves it out, so it doesn't spend the name's budget; the name's own
// hash, over the full slug, keeps names unique. Stripping a genuine
// 16-hex tail from some other slug only shortens the readable part: it
// never changes the hash, so it can't make two names collide.
var slugHashRE = regexp.MustCompile(`-[0-9a-f]{16}$`)

func readableSlug(slug string) string { return slugHashRE.ReplaceAllString(slug, "") }

func stem(slug, workflow string) string {
	return sanitize("fugaro-" + readableSlug(slug) + "-" + workflow)
}

// JobName is the Cloud Run job of (slug, workflow) (design §3.2):
// fugaro-<slug>-<workflow>, sanitized and truncated, plus a hash of the
// pair.
func JobName(slug, workflow string) string {
	return derive(stem(slug, workflow), slug, workflow, maxJobName, jobHashHex)
}

// ServiceAccountID is the job's dedicated service account ID (design §6.1),
// built like JobName within 30 characters.
func ServiceAccountID(slug, workflow string) string {
	return derive(stem(slug, workflow), slug, workflow, maxSAID, saHashHex)
}

// projectStem is the readable part of a project job's name:
// fugaro-p-<profile>-<provider>-<account>, with the account segment left off
// when there is none (an api-key or Vertex profile runs as no Claude
// account). Sanitized like every other name, so a name outside Cloud Run's
// charset becomes a name it accepts rather than a refused plan.
//
// It is written, never read back: there is no ParseProjectJobName (R2-5).
// derive truncates the readable part, profile names hold hyphens, the account
// segment may be empty and "fugaro-p-" is also the legacy stem of an owner
// named "p" — so the name is a *name*, and the (profile, provider, account)
// set a reader needs comes from the policy, matched by computing these names
// (Task 3.3 step 1).
func projectStem(profile, provider, account string) string {
	s := "fugaro-p-" + profile + "-" + provider
	if account != "" {
		s += "-" + account
	}
	return sanitize(s)
}

// projectKey is derive's hash input for a project name. The three parts are
// joined with NUL, which no profile, provider or account name may hold, so
// two different triples can never hash the same: the readable part above is
// lossy on purpose (truncation, sanitizing, and profile/provider/account
// names that hold hyphens merge distinct triples).
func projectKey(profile, provider, account string) (slug, second string) {
	return profile + "\x00" + provider, account
}

// ProjectJobName is the shared job of (profile, provider, account) (design
// §4.1, plan task 3.2 step 1): fugaro-p-<profile>-<provider>-<account>, plus a
// hash of the triple, built with derive exactly as JobName is so the length
// limit and the collision behaviour are the same.
//
// The provider is part of the name and is never an env var: a launcher may
// override any variable through run.jobs.runWithOverrides, so the provider —
// which decides which repository the runner may clone and which git
// credential the job holds — must come from something only Cloud Run sets.
// The account is the Claude OAuth account the job's token belongs to.
func ProjectJobName(profile, provider, account string) string {
	slug, second := projectKey(profile, provider, account)
	return derive(projectStem(profile, provider, account), slug, second, maxJobName, jobHashHex)
}

// ProjectServiceAccountID is a project job's dedicated service account ID
// (design §4.1): one account per (profile, provider, account), because the
// secrets a job mounts are only readable by the runs using that job, built
// like ProjectJobName within 30 characters.
func ProjectServiceAccountID(profile, provider, account string) string {
	slug, second := projectKey(profile, provider, account)
	return derive(projectStem(profile, provider, account), slug, second, maxSAID, saHashHex)
}

// profileJobStem is the readable part of a profile job's name:
// fugaro-p-<profile>-<entry>, sanitized like every other name, so a value
// outside Cloud Run's charset becomes a name it accepts rather than a refused
// plan (J2b, C-JOBNAME).
func profileJobStem(profile, entry string) string {
	return sanitize("fugaro-p-" + profile + "-" + entry)
}

// profileJobKey is derive's hash input for a profile job's name. The domain
// prefix and the NUL (which no profile or entry name may hold) are what keep
// the pair from hashing the same as any other name's input: the readable part
// above is lossy on purpose (sanitizing, truncation, and names that hold
// hyphens merge distinct pairs), so the hash over the raw pair is what keeps
// distinct (profile, entry) pairs apart.
func profileJobKey(profile, entry string) (slug, second string) {
	return "profile\x00" + profile, entry
}

// ProfileJobName is the Cloud Run job of (profile, catalog entry) (spec item 2,
// F1 and F13): the readable fugaro-p-<profile>-<entry> above plus the hash of
// the pair, built with derive exactly as JobName and ProjectJobName are, so the
// length limit and the collision behaviour are the same.
//
// The entry is part of every name, the catalog's default entry included (F13):
// the name before it was fugaro-p-<profile>, which this function refuses rather
// than computes, because a job that carries no entry cannot be told from a job
// whose entry is the default one.
//
// The name is written, never read back, for projectStem's reason: the profile
// and the entry both hold hyphens, derive truncates the readable part, and
// "fugaro-p-" is also the legacy stem of an owner named "p", so a reader that
// must know which (profile, entry) a run landed on computes these names from
// the policy and the project layer's mapping and compares (J1's runner, J3's
// launcher). A parse would be a second, weaker rule.
//
// The hash input is the pair under its own domain — "profile\0"+profile and
// entry — so no other name kind of this package can equal it. ProjectJobName,
// whose triple hashes <profile>\0<provider>\0<account>, stays for the per-account
// jobs until J5 and for the Batch backend (F11); the two are separate namespaces
// even where a caller's bytes could be read either way.
//
// It panics on an empty entry rather than compute fugaro-p-<profile>, which is
// the shape of the name before every job carried an entry (F13) and would read
// as a job of the default entry: the caller passes the catalog's default entry
// — the one `fugaro update` writes on the pinned base image (D2305) and the
// image of every workflow that names none — and a caller that passes nothing is
// a bug, not a name to invent.
func ProfileJobName(profile, entry string) string {
	if entry == "" {
		panic(fmt.Sprintf("gcp.ProfileJobName: empty entry for profile %q: every job name carries a catalog entry (F13), and fugaro-p-%s is the shape of the name before it did — pass the catalog's default entry", profile, profile))
	}
	slug, second := profileJobKey(profile, entry)
	return derive(profileJobStem(profile, entry), slug, second, maxJobName, jobHashHex)
}

// SecretID is the Secret Manager secret holding a repository's logical
// secret (a workflow secret's name, or one of config.ReservedSecrets),
// built like JobName.
func SecretID(slug, logical string) string {
	return derive(sanitize("fugaro-"+readableSlug(slug)+"-"+logical), slug, logical, maxSecretID, secretHashHex)
}

// ProjectSecretID is the Secret Manager secret holding a project-wide
// logical secret (design docs/project-secrets/spec.md §4), built like
// SecretID but keyed by the Fugaro project name instead of a repository
// slug. The hash input is domain-separated with a literal "project\x00"
// prefix so a Fugaro project name that happened to equal some repository's
// own slug could never make this collide with SecretID's hash of the
// identical (name, logical) pair.
func ProjectSecretID(fugaroProject, logical string) string {
	return derive(sanitize("fugaro-project-"+fugaroProject+"-"+logical), "project\x00"+fugaroProject, logical, maxSecretID, secretHashHex)
}

// CredsBundleSecretID is the Secret Manager secret holding the credentials
// service's ONE bundle container (Q6, docs/credentials-service: every model
// credential the service reads lives in one document, and the service holds
// one secretmanager.secretAccessor grant on it and nothing else).
//
// It is ProjectSecretID of the logical name internal/infra spells
// CredentialsBundleName, and that is why the name is written as a literal
// here rather than imported: internal/infra builds the installation's tfvars
// *from* this package (ProjectSecretID is how it derives the same string), so
// this package cannot import it back. Two tests pin the two spellings
// together from the two sides that can see both — internal/infra's
// TestInstallationCredentialsServiceVars compares the tfvars value against
// ProjectSecretID of the literal, and internal/credsvc's
// TestBundleSecretIDIsTheInstallationsContainer compares the loader's own
// derivation against the same literal — so a rename on one side fails a test
// rather than leaving the service reading a container nobody created.
func CredsBundleSecretID(fugaroProject string) string {
	return ProjectSecretID(fugaroProject, "creds-bundle")
}

// VoiceProviderKeysSecret is the Secret Manager secret holding the voice hop's
// provider-key document (P5.3.5, design
// docs/mobile/design/voice-evaluation-switch.md §4.4 point 4): one JSON object
// of register names to keys — `{"deepgram":"…","elevenlabs":"…"}` — created by
// deploy/terraform/gcp/modules/installation/secrets.tf and read by the hop
// (internal/voicesvc's SecretManagerKeys) as its own service account, which is
// the only principal its one accessor grant names.
//
// A LITERAL, unlike CredsBundleSecretID, and the difference is where each name
// is read from. The credentials service derives its container from the Fugaro
// project name in its environment, because `fugaro creds set` — a process that
// never reads the installation module — has to find the same container. The
// hop is the only reader here: it learns the installation's GCP project from
// FUGARO_GCP_PROJECT and the container from this constant, so no secret ID is
// an environment variable of this tree. Terraform could not compute a
// ProjectSecretID anyway (the suffix is a hash), so a derived name would be a
// value pasted into a hand-written tfvars block — the hop's opt-in is written
// by hand — and a wrong paste is a process that starts and then refuses every
// call. One literal in the module and one in this constant is the same fact
// written twice, and deploy/terraform's
// TestVoiceProviderKeysContainerIsTheGoSpelling holds the two spellings
// together.
//
// It cannot collide with a project-wide logical secret: ProjectSecretID names
// those `fugaro-project-<fugaro project>-<logical>`, which this is not.
const VoiceProviderKeysSecret = "fugaro-voice-provider-keys"

// DynamicSecretNamesConditionTitle is the title of the dynamic class's one
// name-prefix condition (D1931, DS2.2), as the installation module writes it
// beside the local that holds the expression. internal/infra/tf reads a plan's
// condition titles, so both spellings are taken from here rather than written
// twice.
const DynamicSecretNamesConditionTitle = "fugaro-intake-secret-names"

// DynamicSecretNamesCondition is the fence around the dynamic secret
// containers: ONE CEL expression admitting the whole of secretname's grammar —
// the per-user prefix and the shared one — carried by both grants of the class,
// the intake's conditioned writes (create, version-add and delete, in a single
// binding) and the credentials service's conditioned accessor on the project.
//
// The condition is what makes a project-wide grant safe. The names are the
// callers' own, so an installation does not know them when it plans, and the
// resource's own name is the only thing left to narrow a binding by: the
// project segment of a Secret Manager resource name is the project NUMBER,
// which the module never learns offline, so the extraction template anchors at
// the collection segment instead. What the condition cannot carry is the list —
// Check 510 (2026-11-12) refused secretmanager.secrets.list under
// exactly this expression — which is why the two services hold an
// unconditioned lister role beside it.
//
// The prefixes are the grammar's own (internal/secretname), so the condition
// and the names it admits cannot drift apart, and the underscore in each is
// what keeps the fence off every other name Fugaro derives: those are
// sanitized to [a-z0-9-] and can hold none.
func DynamicSecretNamesCondition() string {
	const extract = `resource.name.extract("/secrets/{secret}")`
	return extract + `.startsWith("` + secretname.UserPrefix + `") || ` +
		extract + `.startsWith("` + secretname.ProjectPrefix + `")`
}

// WorkspacePersonTokenConditionTitle is the title of the workspace's one
// conditioned accessor (WC2 of docs/workspace-credentials, R6, D2971), as the
// workspace root writes it beside the expression. internal/infra/tf reads a
// plan's condition titles, so both spellings are taken from here rather than
// written twice.
const WorkspacePersonTokenConditionTitle = "fugaro-workspace-person-token"

// WorkspacePersonTokenCondition is the fence around the ONE personal name the
// workspace's own service serves (R6): the per-person prefix AND the name that
// ends in the token's own, so the workspace's account reads a person's Claude
// token and no other personal secret a person keeps in the workspace's project
// — and none of the shared class, which the workspace serves no member through
// (a project-shared secret of a workspace's project is not served; what is
// shared is a shared entry, D2976).
//
// It carries the intake's own extraction template and deliberately not its
// expression. The intake admits the whole grammar because the writes are the
// callers' own names; the workspace READS, and the prefix alone would hand it
// every personal secret a person stores in the workspace's project. The
// container is one per person and named from the verified token's own sub
// (`fugaro_u_<sub>_claude-oauth-token`, secretname.User), which no plan knows,
// so the resource's own name is the only thing left to narrow the grant by.
func WorkspacePersonTokenCondition() string {
	const extract = `resource.name.extract("/secrets/{secret}")`
	return extract + `.startsWith("` + secretname.UserPrefix + `") && ` +
		extract + `.endsWith("_` + config.ClaudeOAuthToken + `")`
}

// IntakeAdminListConditionTitle is the title of the intake's one bucket grant
// (DS2.2): objectViewer on the runs bucket under a condition naming the single
// object the derived admin list is published to (DS2.0's access.PathAdminList).
// The title is here with the class's other one; the expression is built where
// it is checked (internal/infra/tf), because it needs the runs bucket's name
// from the plan AND that object's key, and this package cannot reach the
// package that owns the key (internal/access imports this one).
const IntakeAdminListConditionTitle = "fugaro-intake-admin-list"

// ImageName is the derived image of (slug, workflow) in registry, untagged,
// built like JobName without the fugaro- prefix.
func ImageName(registry, slug, workflow string) string {
	return strings.TrimSuffix(registry, "/") + "/" + derive(sanitize(readableSlug(slug)+"-"+workflow), slug, workflow, maxImage, imageHashHex)
}

// Each of the names below hashes the slug in its own domain (a prefix and a
// NUL before the slug), so none can equal a name of another kind: a build
// account is never a job account, even of a workflow named "build".

// BuildServiceAccountID is the repository's build service account, which
// its image builds and daily checks run as: fugaro-b-<slug>, within 30
// characters.
func BuildServiceAccountID(slug string) string {
	return derive(sanitize("fugaro-b-"+readableSlug(slug)), "build\x00"+slug, "", maxSAID, saHashHex)
}

// RegistryRepoID is the repository's own Artifact Registry repository,
// which holds its derived images: fugaro-<slug>-<12 hex>. It is never the
// legacy fugaro or the base registry, since it always ends in a hash.
func RegistryRepoID(slug string) string {
	return derive(sanitize("fugaro-"+readableSlug(slug)), "registry\x00"+slug, "", maxRegistry, registryHashHex)
}

// SharedRegistryRepoID is the installation's one shared image registry: the
// Artifact Registry repository every repository's shared images live in, so
// that a repository's build account can push one and a sibling repository's
// job account can pull it (design docs/forge-authorship-images/shared-images.md
// §2.6). Its image name is the key's alone, <registry>/<this>/img-<key>, so
// the same dependency set is the same image for every repository that needs it.
//
// It is derived from a fixed purpose word rather than a slug, in the "shared"
// domain of RegistryRepoID's "registry" one: a repository's own registry
// hashes "registry\x00"+slug and this one hashes "shared\x00images", so no
// slug's own registry is this repository — which is what keeps one
// repository's images out of the installation's shared one.
func SharedRegistryRepoID() string {
	return derive("fugaro-shared-images", "shared", "images", maxRegistry, registryHashHex)
}

// SharedImagePrefix is the name every shared image carries inside
// SharedRegistryRepoID, so a name can never be read as one of the catalog's
// own (catalogImagePrefix, internal/infra/checkjob.go).
const SharedImagePrefix = "img-"

// sharedKeyHex is the number of a key's leading hex characters the image's
// name carries (§2.6): enough that two keys of one installation collide never,
// and short enough that the name stays readable.
const sharedKeyHex = 12

// SharedImageName is the image of a normalised dependency-set key, untagged:
// <registry>/<shared registry>/img-<the key's first 12 hex>. The name carries
// no repository and no workflow, because the same name is the same dependency
// set — which is the whole of §2.6's point. key is imagecheck.Key's own
// answer, and a value that is not lower-case hex of the length Key returns is
// refused rather than spelled into a registry path.
func SharedImageName(registry, key string) (string, error) {
	if !validSharedKey(key) {
		return "", fmt.Errorf("a shared image's key must be %d lower-case hex characters, not %d", sharedKeyLen, len(key))
	}
	return strings.TrimSuffix(registry, "/") + "/" + SharedRegistryRepoID() + "/" + SharedImagePrefix + key[:sharedKeyHex], nil
}

// sharedKeyLen is the length of imagecheck.Key's answer: the hex SHA-256 of the
// canonical form.
const sharedKeyLen = 64

// validSharedKey reports whether key is shaped as imagecheck.Key's answer.
// This package cannot import imagecheck (imagecheck imports this one, and a
// name is written where a registry path is built), so the shape is stated here
// once: names_test.go pins what this accepts, and the refresh's own test is
// what holds imagecheck.Key's answer to it.
func validSharedKey(key string) bool {
	if len(key) != sharedKeyLen {
		return false
	}
	for i := 0; i < len(key); i++ {
		switch c := key[i]; {
		case c >= '0' && c <= '9', c >= 'a' && c <= 'f':
		default:
			return false
		}
	}
	return true
}

// DefaultRegistryHost is the registry host, the prefix of every image
// registry, of a new installation in region of project:
// <region>-docker.pkg.dev/<project>.
func DefaultRegistryHost(region, project string) string {
	return region + "-docker.pkg.dev/" + project
}

// CheckJobName is the repository's daily image check job. Its fugarochk-
// prefix keeps it out of the fugaro- job listings (ls, max_parallel).
func CheckJobName(slug string) string {
	return derive(sanitize("fugarochk-"+readableSlug(slug)), "check\x00"+slug, "", maxJobName, jobHashHex)
}

// SchedulerJobName is the Cloud Scheduler job that starts CheckJobName
// daily, built the same way.
func SchedulerJobName(slug string) string {
	return derive(sanitize("fugarochk-"+readableSlug(slug)), "scheduler\x00"+slug, "", maxJobName, jobHashHex)
}

// SchedulerRegions are Cloud Scheduler's locations, from
// https://cloud.google.com/scheduler/docs/locations (checked 2026-09-29).
// Scheduler isn't offered in every Cloud Run region.
var SchedulerRegions = []string{
	"asia-east1", "asia-east2", "asia-northeast1", "asia-northeast2", "asia-northeast3",
	"asia-south1", "asia-south2", "asia-southeast1", "asia-southeast2", "asia-southeast3",
	"australia-southeast1", "europe-central2", "europe-west1", "europe-west12", "europe-west2",
	"europe-west3", "europe-west4", "europe-west6", "europe-west8", "europe-west9",
	"me-central1", "me-central2", "me-west1", "northamerica-northeast1", "northamerica-northeast2",
	"southamerica-east1", "us-central1", "us-east1", "us-east4", "us-south1",
	"us-west1", "us-west2", "us-west3", "us-west4",
}

// nearestSchedulerRegion is a fixed nearby Scheduler location for Cloud
// Run regions Scheduler doesn't offer. A Scheduler job can start a job in
// another region, since its URI names the job's location.
//
// Every entry stays on the continent of its key, which is what keeps a
// region's daily check scheduled from its own part of the world.
// europe-west10 and southamerica-west1 are the two entries that were missing
// from the regions internal/place accepts: Berlin has no Scheduler and
// Frankfurt is its nearest, and Santiago's is São Paulo. Without them the
// resolution of a region Fugaro accepts would be refused, and the daily check
// of an installation there would have no schedule at all.
var nearestSchedulerRegion = map[string]string{
	"us-east5":             "us-east4",
	"us-west8":             "us-west4",
	"northamerica-south1":  "us-south1",
	"europe-north1":        "europe-central2",
	"europe-north2":        "europe-central2",
	"europe-southwest1":    "europe-west9",
	"europe-west10":        "europe-west3",
	"australia-southeast2": "australia-southeast1",
	"southamerica-west1":   "southamerica-east1",
}

// SchedulerRegion is where the daily check's Scheduler job lives for jobs in
// region: region itself when Scheduler offers it, else a fixed nearby one.
func SchedulerRegion(region string) (string, error) {
	if slices.Contains(SchedulerRegions, region) {
		return region, nil
	}
	if r, ok := nearestSchedulerRegion[region]; ok {
		return r, nil
	}
	return "", fmt.Errorf("region %s has no Cloud Scheduler location fugaro knows of; pass --scheduler-region with one of %s", region, strings.Join(SchedulerRegions, ", "))
}

// validWorkflowVariantToken reports whether token is a name WorkflowVariant
// accepts for the account half of a variant key: config.ClaudeAccountNameRE
// (the hyphen-adjacency structure) and config.MaxClaudeAccountNameLen (the
// length cap config.ClaudeAccountNameRE's own `{0,30}` quantifier cannot
// express — it counts repetition units, not characters, so the regex alone
// accepts up to 61 characters; see that var's doc comment in
// internal/config/claude_accounts.go) both hold. This package already
// imports internal/config (build.go, limits.go), so there is nothing to
// mirror here: calling config's symbols directly means this check and
// Task 1's own rule can never drift apart.
func validWorkflowVariantToken(token string) bool {
	return len(token) <= config.MaxClaudeAccountNameLen && config.ClaudeAccountNameRE.MatchString(token)
}

// WorkflowVariant is the key JobName, ServiceAccountID and SecretID derive
// a token-scoped workflow's resources from: workflow unchanged for the
// repository's default account ("" or "default", config.DefaultClaudeAccount),
// so an installation with no named accounts configured gets byte-identical
// names (design docs/named-oauth-tokens/spec.md §5); otherwise
// workflow+"_"+token. It is a plain string key, not a secret: never
// log-redacted.
//
// This string is also the map key of the repository's tfvars
// `workflows` object (decision T5: Go-only, zero Terraform diff) — Terraform
// passes it straight through as `each.key` (modules/repo/workflows.tf) into
// modules/workflow's `name` variable, which validates `^[a-z0-9_-]{1,63}$`
// and uses it as the job's `fugaro_workflow` GCP label
// (modules/workflow/variables.tf, modules/workflow/job.tf): GCP label
// values may hold only lowercase letters, digits, '_' and '-', so a
// separator outside that charset (a literal "." was tried first and
// reverted — see git history) would make every named-account `terraform
// apply` fail validation before any resource is even planned.
// TestWorkflowVariantMatchesTerraformWorkflowLabel pins this by reading the
// module's own regex out of variables.tf, so a future change to either
// side is caught here, not at apply time.
//
// The join must also be exactly injective over (workflow, token): this
// string becomes the "second" argument JobName, ServiceAccountID and
// SecretID hash together with the slug (derive, above), so two different
// pairs that WorkflowVariant collapsed into one string would collapse onto
// the same Cloud Run job, the same dedicated service account and the same
// secret, defeating this feature's whole point (one secretAccessor grant
// per named account, design docs/named-oauth-tokens/spec.md §4 option
// B). A plain "--" join is not injective here even though it looks like
// the rest of this file's names: workflow and token both already allow
// hyphens, including consecutive ones, so WorkflowVariant("ab--cd", "ef")
// and WorkflowVariant("ab", "cd--ef") would both read "ab--cd--ef". "_" is
// never a byte either charset allows (config.WorkflowNameRE,
// config.ClaudeAccountNameRE), so workflow+"_"+token has exactly one
// (workflow, token) reading: the standard "separator outside both
// alphabets" argument, not merely a hash that makes collisions improbable.
// The charset check panics rather than silently reproduce that ambiguity
// if some future caller ever passes a workflow or token outside the
// charset this function trusts (fail closed, the same posture
// LauncherBucketCondition takes below for the same reason: a name that
// looks plausible but secretly is not what it claims is worse than a
// crash).
func WorkflowVariant(workflow, token string) string {
	if token == "" || token == config.DefaultClaudeAccount {
		return workflow
	}
	if !config.WorkflowNameRE.MatchString(workflow) || !validWorkflowVariantToken(token) {
		panic(fmt.Sprintf("gcp.WorkflowVariant: workflow %q or token %q is outside its expected charset, so a \"_\" join would not be unambiguous", workflow, token))
	}
	return workflow + "_" + token
}

// jobSADisplayNameMaxLen is IAM's own display-name limit (checked
// 2026-09-28, like the rest of this file's name limits).
const jobSADisplayNameMaxLen = 100

// jobSADisplayNameHashHex is the width of the hash suffix JobSADisplayName
// falls back to once the natural concatenation would be too long: wide
// enough that two distinct (slug, workflow) pairs truncating to the same
// readable text essentially never also share a hash, narrow enough to
// leave most of the 100-character budget for the readable part.
const jobSADisplayNameHashHex = 8

// JobSADisplayName is a job service account's display name, its ownership
// mark (service accounts carry no labels).
//
// For today's one real caller (internal/infra/spec.go), which always
// passes the plain fugaro.yaml workflow name (config.WorkflowNameRE, <= 20
// characters), this is always exactly "Fugaro job "+slug+" "+workflow,
// unchanged: at most 11+63+1+20 = 95 characters, within IAM's 100-character
// limit, so the fallback below never triggers for that caller (confirmed
// by internal/infra's existing golden tfvars tests, byte-identical before
// and after this function changed).
//
// Once a caller starts deriving workflow from gcp.WorkflowVariant (up to
// config.WorkflowNameRE's 20 + "_" + config.MaxClaudeAccountNameLen's 31 =
// 52 characters), the natural concatenation can reach 11+63+1+52 = 127,
// over the limit — with a 63-character slug alone, truncation already
// starts once the variant passes roughly 25 characters. When that happens,
// this function truncates the readable "slug workflow" part and appends a
// short, stable hash of the full (slug, workflow) pair, the same
// derive-style pattern JobName/ServiceAccountID/SecretID already use, so
// the result is always <= 100 characters and deterministic. A display name
// is its ownership mark: internal/infra/discover.go compares it EXACTLY and
// reports any other value as a ForeignError, so the truncated form below
// must stay stable once a named-account service account exists (changing
// the hash width or its input would make discovery treat existing named-
// account service accounts as foreign). TestJobSADisplayNameMaxLengthIsPinned
// pins the exact maximum-length value. Distinct variants still get distinct
// display names in practice through the hash, but uniqueness here is a
// cosmetic guard: each service account's email and ID are its real identity.
func JobSADisplayName(slug, workflow string) string {
	const prefix = "Fugaro job "
	name := prefix + slug + " " + workflow
	if len(name) <= jobSADisplayNameMaxLen {
		return name
	}
	sum := sha256.Sum256([]byte(slug + "\x00" + workflow))
	suffix := " " + hex.EncodeToString(sum[:])[:jobSADisplayNameHashHex]
	readable := slug + " " + workflow
	if budget := jobSADisplayNameMaxLen - len(prefix) - len(suffix); len(readable) > budget {
		readable = readable[:budget]
	}
	readable = strings.TrimRight(readable, " ")
	return prefix + readable + suffix
}

// LegacyJobSADisplayName is the display name the M4 bootstrap gave job
// accounts. It is accepted as a mark, and kept on adoption, so an adopted
// account is never renamed.
func LegacyJobSADisplayName(slug, workflow string) string {
	return "Fugaro M4 job " + slug + " " + workflow
}

// ProjectSADisplayName is a project job service account's display name, its
// ownership mark (service accounts carry no labels), in the shape
// JobSADisplayName uses for a per-repository job.
//
// It needs the same fallback for the same reason, and more often: the natural
// "Fugaro project job <profile> <provider> <account>" reaches 19+40+1+9+1+31 =
// 101 characters — one over IAM's limit, with a project name at
// config.ProjectNameRE's 40, the longest provider (bitbucket) and a Claude
// account at config.MaxClaudeAccountNameLen — so a valid local config would
// plan cleanly and fail the apply. Over the limit it truncates the readable
// part and appends a short hash of the triple, like JobSADisplayName. Nothing
// compares this name (internal/infra/discover.go compares job accounts'
// display names, not project jobs'), so the hash is the same cosmetic guard:
// an account's ID and email are its real identity.
func ProjectSADisplayName(profile, provider, account string) string {
	const prefix = "Fugaro project job "
	readable := profile + " " + provider
	if account != "" {
		readable += " " + account
	}
	if name := prefix + readable; len(name) <= jobSADisplayNameMaxLen {
		return name
	}
	sum := sha256.Sum256([]byte(profile + "\x00" + provider + "\x00" + account))
	suffix := " " + hex.EncodeToString(sum[:])[:jobSADisplayNameHashHex]
	if budget := jobSADisplayNameMaxLen - len(prefix) - len(suffix); len(readable) > budget {
		readable = readable[:budget]
	}
	return prefix + strings.TrimRight(readable, " ") + suffix
}

// BuildSADisplayName is a build service account's display name.
func BuildSADisplayName(slug string) string { return "Fugaro build " + slug }

// JobBucketPrefixes are the runs bucket areas a job account may use, and
// BuildBucketPrefixes the build account's (its build records).
var (
	JobBucketPrefixes   = []string{"runs", "cache", "locks"}
	BuildBucketPrefixes = []string{"builds"}
)

// IssuesBucketPrefix is the runs bucket area the shared issue store lives
// under (docs/troubleshoot-issue/reconciliation.md D1727): one prefix for the
// whole installation's issues, a launcher's own write and never a job's. It is
// not one of JobBucketPrefixes and must never be: an account a run's agent
// holds that could write issues/ could forge or bury another team's issue,
// while the launcher who files one writes it with their own credential
// (gcp.LauncherBucketCondition below, and its title names this prefix).
const IssuesBucketPrefix = "issues"

// BucketCondition is the IAM condition that limits an objectUser grant on
// bucket to the slug's objects under each prefix. The trailing slashes keep
// a slug from reaching another slug it is a string prefix of (design
// §6.1). A condition that differs in one byte is another binding, so this
// is its one definition.
//
// slug is a repository's own and must not be empty: this is the
// *per-repository* condition, and an empty slug has nothing to scope the
// grant to — it panics rather than return the widened, project-wide clause
// (ProjectBucketCondition, which a project job's grant uses and which says so
// in its name).
func BucketCondition(bucket string, prefixes []string, slug string) string {
	conds := make([]string, len(prefixes))
	for i, p := range prefixes {
		conds[i] = bucketPrefixClause(bucket, p, slug)
	}
	return strings.Join(conds, " || ")
}

// ProjectBucketCondition is the IAM condition that limits a *project job's*
// objectUser grant on bucket to each prefix, with no slug (plan task 3.2
// step 2). A project job serves every repository admitted to its profile, so
// the object it may write is no longer inside one repository's prefix:
//
//	resource.name.startsWith("projects/_/buckets/<b>/objects/runs/") ||
//	resource.name.startsWith("projects/_/buckets/<b>/objects/cache/") ||
//	resource.name.startsWith("projects/_/buckets/<b>/objects/locks/")
//
// This is a *widening*, and a documented regression of a 0.7.0 property:
// SECURITY.md and docs/bucket-iam/spec.md state it (D4, D13). It is a
// separate builder from BucketCondition rather than that one called with an
// empty slug, so a reader of a per-repository caller cannot mistake this
// condition for it and so the per-repository path keeps its per-slug
// condition, byte for byte, until Task 4.4 drops it.
func ProjectBucketCondition(bucket string, prefixes []string) string {
	conds := make([]string, len(prefixes))
	for i, p := range prefixes {
		conds[i] = projectBucketPrefixClause(bucket, p)
	}
	return strings.Join(conds, " || ")
}

// projectBucketPrefixClause is one clause of the widened condition: the
// bucket's objects directly under prefix, with no slug segment. It is a
// builder of its own rather than bucketPrefixClause with an empty slug, so
// that an empty slug reaching the per-repository builder is refused (below)
// instead of quietly producing this clause — which is what it used to do, and
// which made BucketCondition(b, prefixes, "") byte for byte the widened
// condition of a project job rather than a condition that matches nothing.
func projectBucketPrefixClause(bucket, prefix string) string {
	return fmt.Sprintf(`resource.name.startsWith("projects/_/buckets/%s/objects/%s/")`, bucket, prefix)
}

// bucketPrefixClause is one clause of a per-repository bucket condition: the
// bucket's objects under prefix, inside slug's own prefix. The trailing
// slashes keep a slug from reaching another slug it is a string prefix of
// (design §6.1).
//
// slug must be a repository's own (task.Slug's output): an empty one is a
// caller that has no slug to scope the grant to, and the clause it would
// build is the *project job's* widened one — every repository's objects under
// prefix, which is the opposite of what a per-repository caller asks for.
// This panics rather than widen, as LauncherBucketCondition panics rather
// than return a condition that is not the one every comparison expects byte
// for byte: a grant that is wider than the one asked for is the failure this
// whole function exists to avoid, and it is silent. A caller that wants the
// widened condition calls ProjectBucketCondition, which says so in its name.
func bucketPrefixClause(bucket, prefix, slug string) string {
	if slug == "" {
		panic(fmt.Sprintf("gcp.BucketCondition: empty slug: a per-repository condition with no slug would be the project job's widened one (ProjectBucketCondition builds that), granting every repository's objects under %q", prefix))
	}
	return fmt.Sprintf(`resource.name.startsWith("projects/_/buckets/%s/objects/%s/%s/")`, bucket, prefix, slug)
}

// objectListPrefixAttr is the request attribute a List call carries: the
// prefix the caller asked for, relative to the bucket. A List request names no
// object, so resource.name matches nothing for it and this attribute is the
// only thing in the request that says which listing was asked for
// (docs/bucket-iam/spec.md §4, the H3 veto, and §11 item V7).
const objectListPrefixAttr = "storage.googleapis.com/objectListPrefix"

// projectBucketListClause is the listing half of a prefix-limited condition:
// the prefix a List request must carry, with its trailing slash. Without the
// slash a listing of runs-old/ would match a grant meant for runs/.
//
// The value is the request's OWN prefix — "runs/", never the full
// projects/_/buckets/<b>/objects/runs/ path: no request attribute ever carries
// that string, so a clause naming it lists nothing, and the account holding
// one would be refused every listing it makes (Check 340 of
// docs/gcp-live-checklist.md read both forms live and settled this one).
func projectBucketListClause(prefix string) string {
	return fmt.Sprintf(`api.getAttribute('%s', '').startsWith("%s/")`, objectListPrefixAttr, prefix)
}

// BucketConditionTitlePrefix is the fixed part of BucketConditionTitle: a
// caller that must recognise the title rather than build it (internal/infra/tf
// reads a plan's condition titles) takes it from here, so the two spellings
// cannot drift apart.
const BucketConditionTitlePrefix = "fugaro-"

// BucketConditionTitle is the title of the bucket condition of the account
// saID, as the bootstrap set it.
func BucketConditionTitle(saID string) string { return BucketConditionTitlePrefix + saID }

// CatalogBucketPrefix is the runs bucket area the project image catalog's
// copied Dockerfiles live under (PIC3's config.CatalogDockerfileKey puts one
// at builds/catalog/<entry>/Dockerfile), and the one area of the bucket a
// build reads that its own repository's prefix does not cover.
const CatalogBucketPrefix = "builds/catalog"

// CatalogReadCondition is the condition of the read-only (objectViewer)
// grant every repository's build account holds on the runs bucket: the
// copied catalog definitions, builds/catalog/, and nothing else.
//
// It has no slug because a catalog entry is the project's, not a
// repository's: every repository's build and daily check read the same copy,
// whichever repository the entry's definition came from. That the grant is
// objectViewer and not objectUser is the property that matters: the copies
// are written by the operator alone, and a build account that could write
// one could make every other repository's jobs run an image built from a
// definition of its choosing (docs/bucket-iam/spec.md, PIC4).
func CatalogReadCondition(bucket string) string {
	return projectBucketPrefixClause(bucket, CatalogBucketPrefix)
}

// CatalogReadConditionTitlePrefix is the fixed part of
// CatalogReadConditionTitle: a caller that must recognise the title rather
// than build it (internal/infra/tf reads a plan's condition titles) takes it
// from here, so the two spellings cannot drift apart.
const CatalogReadConditionTitlePrefix = "fugaro-catalog-read-"

// CatalogReadConditionTitle is the title of the catalog read condition of
// the build account saID, as the repository module sets it.
func CatalogReadConditionTitle(saID string) string { return CatalogReadConditionTitlePrefix + saID }

// ReportsReadPrefix is the runs bucket area the reports job reads: every
// repository's run records, which is what its reports are built from. It is
// the first of JobBucketPrefixes because that is where the records are, and a
// prefix of its own here because the job's read is scoped to it and not to the
// other two.
const ReportsReadPrefix = "runs"

// ReportsBucketPrefix is the runs bucket area the reports job writes: one
// report per repository and period, and the project's aggregate beside them.
// The job is its one writer (E4, ruling 3), which is why no launcher's write
// condition carries it.
const ReportsBucketPrefix = "reports"

// reportsCondition is the one definition of the reports job's two conditions,
// and the only place its clause kinds are put together: the objects under
// prefix, from resource.name, joined to the listing of that same prefix from
// the request attribute, with " || ".
//
// Both halves are needed and neither is enough. A condition on resource.name
// grants no listing at all — a List request names no object, so no object
// clause matches it (docs/bucket-iam/spec.md §2.3, live check 7's 403 on
// listing runs/) — and the listing half cannot read an object, because a get
// carries no objectListPrefix. The join is an OR and never an AND: a
// conjunction is the shape a reader reaches for first and it matches nothing,
// since no single request carries both, and the job would be refused
// everything it does. Each half's scope is the whole prefix and not one
// repository's runs/<slug>/: the job summarises every repository, so it lists
// each slug's records under the one prefix, and what the owner asked for is
// the listing prefixes and nothing else.
func reportsCondition(bucket, prefix string) string {
	return strings.Join([]string{
		projectBucketPrefixClause(bucket, prefix),
		projectBucketListClause(prefix),
	}, " || ")
}

// ReportsReadCondition is the condition of the read-only (objectViewer) grant
// the reports job holds on the runs bucket: reads under runs/ — the run
// records its reports summarise — and the listing of runs/, which is how it
// finds a repository's records (runs/<slug>/).
//
// It has no slug because the job is the project's: it reports every repository
// admitted to the profile, so the records it may read are no longer inside one
// repository's prefix (gcp.ProjectBucketCondition's reason).
func ReportsReadCondition(bucket string) string {
	return reportsCondition(bucket, ReportsReadPrefix)
}

// ReportsWriteCondition is the condition of the read-write (objectUser) grant
// the reports job holds on the runs bucket: reads, writes, overwrites and
// deletes under reports/ — the stored report of each repository and period
// and the project's aggregate, each overwritten with the same content on a
// rerun — and the listing of reports/, which is what a later period's report
// and the year's roll-up read.
//
// objectUser and not objectViewer is the whole of E4's ruling 3: the job is
// the prefix's one writer. A launcher reads a stored report through the
// unconditioned bucket-wide objectViewer they already hold, so reports/ is
// deliberately NOT added to gcp.LauncherBucketCondition.
func ReportsWriteCondition(bucket string) string {
	return reportsCondition(bucket, ReportsBucketPrefix)
}

// ReportsReadConditionTitlePrefix is the fixed part of
// ReportsReadConditionTitle: a caller that must recognise the title rather
// than build it (internal/infra/tf reads a plan's condition titles) takes it
// from here, so the two spellings cannot drift apart.
const ReportsReadConditionTitlePrefix = "fugaro-reports-read-"

// ReportsReadConditionTitle is the title of the reports job's runs/ read
// condition, as the installation module sets it.
func ReportsReadConditionTitle(saID string) string { return ReportsReadConditionTitlePrefix + saID }

// ReportsWriteConditionTitlePrefix is ReportsReadConditionTitlePrefix for the
// other binding, and distinct from it on purpose: a condition that differs in
// one byte is another binding, and a plan that swapped the two grants' titles
// is one internal/infra/tf refuses rather than reads as the module's own.
const ReportsWriteConditionTitlePrefix = "fugaro-reports-write-"

// ReportsWriteConditionTitle is the title of the reports job's reports/ write
// condition, as the installation module sets it.
func ReportsWriteConditionTitle(saID string) string { return ReportsWriteConditionTitlePrefix + saID }

// The licence renewal job's three objects (plan K4.2 of docs/licence-key-v2),
// and the whole of what its account reads by name. The three are literals here
// rather than read from the packages that write them — internal/infra owns the
// marker's and the published config's names, ee/licence/project the key
// object's, and this package may import neither — and each pair is pinned by a
// test where both sides are importable (internal/infra's
// TestLicenceObjectsAreTheWritersNames, ee/register's
// TestTheLicenceObjectIsTheStores), so a rename on one side cannot leave the
// grant naming an object nobody writes.
const (
	// LicenceMarkerObject is the project marker every cloud command checks
	// before it acts: internal/infra.ProjectMarkerObject.
	LicenceMarkerObject = "fugaro/project.json"
	// LicenceConfigObject is the config the project publishes to its runs
	// bucket: internal/infra.SharedConfigObject.
	LicenceConfigObject = "fugaro/config.yaml"
	// LicenceKeyObject is the project's licence object: the whole of a
	// project's licence, and the one object the renewal job writes
	// (ee/licence/project's Object, internal/infra.LicenceObject).
	LicenceKeyObject = "fugaro/licence.json"
)

// licenceReadObjects are the objects the renewal job reads, and the whole of
// its read of the runs bucket. The key object is one of them; the other two
// are how the job knows WHICH installation it is renewing for. It runs in a
// Cloud Run container with no project config on disk and no checkout, so it
// resolves its project the way a person's machine without a config does: from
// the marker and the config published beside it, read out of the bucket its
// FUGARO_GCP_PROJECT names (internal/cli's selectWith, the shared-config
// fetch). A grant that named the key object alone would let the job read the
// object it exists for and fail every night before it got there.
//
// The order is the read's own and is part of the bytes: the condition the plan
// carries is compared with these, so reordering them is another condition.
var licenceReadObjects = []string{LicenceMarkerObject, LicenceConfigObject, LicenceKeyObject}

// licenceObjectCondition is the one definition of the renewal job's two
// conditions: the bucket's objects whose NAME is one of objects, joined with
// " || ", from resource.name.
//
// resource.name and never resource.name.startsWith, which is what every other
// bucket condition of this tree uses: a prefix clause grants a whole area, and
// these are three names. A name is also what makes the grant readable in the
// plan — `fugaro/licence.json` is the object ee/licence/project writes, and no
// reordering of the runs bucket's layout can move what it names.
//
// There is no listing clause here and none is wanted: a List request names no
// object, so no clause of this condition matches one (docs/bucket-iam/spec.md
// §2.3, live check 7's 403 on listing runs/), which is exactly right for a job
// that reads its three objects by name and never lists the bucket. A name
// condition cannot be widened into the listing half of the reports job's
// conditions (reportsCondition), because that half names a PREFIX.
func licenceObjectCondition(bucket string, objects []string) string {
	clauses := make([]string, len(objects))
	for i, o := range objects {
		clauses[i] = fmt.Sprintf(`resource.name == "projects/_/buckets/%s/objects/%s"`, bucket, o)
	}
	return strings.Join(clauses, " || ")
}

// LicenceReadCondition is the condition of the read-only (objectViewer) grant
// the installation's licence renewal job holds on the runs bucket: the three
// objects above, by name, and nothing else in the bucket.
func LicenceReadCondition(bucket string) string {
	return licenceObjectCondition(bucket, licenceReadObjects)
}

// LicenceWriteCondition is the condition of the read-write (objectUser) grant
// the same account holds: ONE object, the licence itself. The job writes
// nothing else anywhere (K4.1) — it writes the next key beside the old one in
// that one object, and the renewal secret in Secret Manager is its other write
// — so the object the read names three times is the only one the write names.
//
// objectUser and not objectCreator: the write is a compare-and-set that
// REPLACES the object the job read (ee/licence/project's mutate), and the
// bucket's own lifecycle keeps an archive of the replaced bytes, so the writer
// needs the overwrite the tree's other one-object prefixes are given
// (reports.tf's objectUser). The condition is what keeps that to one name:
// objectUser without it reaches every run record, prompt and transcript the
// installation keeps.
func LicenceWriteCondition(bucket string) string {
	return licenceObjectCondition(bucket, []string{LicenceKeyObject})
}

// LicenceReadConditionTitlePrefix is the fixed part of
// LicenceReadConditionTitle: a caller that must recognise the title rather
// than build it (internal/infra/tf reads a plan's condition titles) takes it
// from here, so the two spellings cannot drift apart.
const LicenceReadConditionTitlePrefix = "fugaro-licence-read-"

// LicenceReadConditionTitle is the title of the renewal job's read condition,
// as the installation module sets it.
func LicenceReadConditionTitle(saID string) string { return LicenceReadConditionTitlePrefix + saID }

// LicenceWriteConditionTitlePrefix is LicenceReadConditionTitlePrefix for the
// other binding, and distinct from it on purpose: a condition that differs in
// one byte is another binding, and a plan that swapped the two grants' titles
// is one internal/infra/tf refuses rather than reads as the module's own.
const LicenceWriteConditionTitlePrefix = "fugaro-licence-write-"

// LicenceWriteConditionTitle is the title of the renewal job's write
// condition, as the installation module sets it.
func LicenceWriteConditionTitle(saID string) string { return LicenceWriteConditionTitlePrefix + saID }

// CatalogRecordsCondition is the condition of the read-write (objectUser)
// grant the project's catalog check job holds on ONE repository's area of the
// runs bucket: builds/<slug>/catalog/, where a catalog entry's build record
// (CatalogRecordKey) and the check's own state (imagecheck.CatalogCheckKey)
// live. It is not the repository's whole prefix: builds/<slug>/<workflow>/ is
// the repository's daily check's, and a job that decides every entry of the
// project's catalog has no business in it.
//
// The grant is per repository because the scope is: one repository's build
// account can reach one repository's records, and an entry's build is
// submitted as the account of the repository the entry belongs to. That is
// what makes the entry's repository a fact rather than a label (D1148).
func CatalogRecordsCondition(bucket, slug string) string {
	if slug == "" {
		panic(fmt.Sprintf("gcp.CatalogRecordsCondition: empty slug: without one the condition would name builds//catalog/, which is no repository's records"))
	}
	return projectBucketPrefixClause(bucket, "builds/"+slug+"/catalog")
}

// CatalogRecordsConditionTitlePrefix is the fixed part of
// CatalogRecordsConditionTitle, for the reason CatalogReadConditionTitlePrefix
// gives: a caller that must recognise the title rather than build it
// (internal/infra/tf reads a plan's condition titles) takes it from here, so
// the two spellings cannot drift apart.
const CatalogRecordsConditionTitlePrefix = "fugaro-catalog-records-"

// CatalogRecordsConditionTitle is the title of the catalog check job's records
// grant on the repository slug, as internal/infra writes it (D1148).
func CatalogRecordsConditionTitle(slug string) string {
	return CatalogRecordsConditionTitlePrefix + slug
}

// TokenBucketPrefix is the runs bucket prefix the budget token objects live
// under (internal/budget/token's ObjectPrefix, pinned equal by a test): out of
// runs/, so that a job account, which may write runs/, may only read it
// (docs/budget-token-channel/spec.md §7.2, D16). It is not one of
// JobBucketPrefixes, and must never be: those are objectUser.
const TokenBucketPrefix = "tokens"

// TokenBucketCondition is the condition of a job account's read-only
// (objectViewer) grant on the runs bucket: the repository's own token
// objects, tokens/<slug>/, and nothing else. The per-run object cannot be
// named by a condition without a binding per run (the design's rejected C3),
// so the repository is the narrowest scope; what keeps one run from using
// another's token is the seal (§7.1). Same shape and trailing slash as
// BucketCondition, so a slug cannot reach another it is a prefix of.
func TokenBucketCondition(bucket, slug string) string {
	return BucketCondition(bucket, []string{TokenBucketPrefix}, slug)
}

// TokenBucketConditionTitlePrefix is the fixed part of
// TokenBucketConditionTitle, for a caller that must recognise the title rather
// than build it (internal/infra/tf, as for the project job's): the expression
// a grant carries does not say whose grant it is, the title does.
//
// It is not a prefix of ProjectTokenBucketConditionTitlePrefix ("fugaro-project-tokens-"),
// and the two must stay apart: a project job's whole-tokens/ binding must
// never read as the per-repository job's own.
const TokenBucketConditionTitlePrefix = "fugaro-tokens-"

// TokenBucketConditionTitle is the title of that grant's condition for the
// account saID: distinct from BucketConditionTitle, so the two bindings are
// told apart by title as well as by role.
func TokenBucketConditionTitle(saID string) string { return TokenBucketConditionTitlePrefix + saID }

// ProjectTokenBucketCondition is the condition of a *project job's* read-only
// (objectViewer) grant on the runs bucket: the whole of tokens/, with no slug,
// the same widening ProjectBucketCondition makes on runs/, cache/ and locks/,
// and for the same reason — a project job serves every repository admitted to
// its profile, so the token object it must read is no longer inside one
// repository's prefix (plan task 3.2 step 2; budget-token-channel.md §7.2,
// where the sentence about Task 3.2's shared job names this grant).
//
//	resource.name.startsWith("projects/_/buckets/<b>/objects/tokens/")
//
// Read-only is what keeps it from being a widening of the same kind as the
// objectUser one: objectViewer carries no create, no delete and no update, so
// a project job can read a queued run's sealed token and can neither replace
// nor remove it. What it reads is ciphertext, because the object is sealed
// under a key only the execution the launch minted it for receives (§7.1), so
// the reach is a capability over bytes and not over tokens. It is a separate
// builder from TokenBucketCondition, which names one slug: the two must not be
// confused, and neither may be built from the other by passing an empty slug.
func ProjectTokenBucketCondition(bucket string) string {
	return projectBucketPrefixClause(bucket, TokenBucketPrefix)
}

// ProjectTokenBucketConditionTitlePrefix is the fixed part of
// ProjectTokenBucketConditionTitle, for a caller that must recognise the title
// rather than build it (internal/infra/tf).
const ProjectTokenBucketConditionTitlePrefix = "fugaro-project-tokens-"

// ProjectTokenBucketConditionTitle is the title of that grant's condition for
// the project job account saID, as ProjectBucketCondition's is for its own
// grant: distinct from TokenBucketConditionTitle, so a project job's tokens/
// binding is told apart from a per-repository job's by title as well as by
// expression.
func ProjectTokenBucketConditionTitle(saID string) string {
	return ProjectTokenBucketConditionTitlePrefix + saID
}

// LauncherBucketConditionTitle is the title of the launchers' objectUser
// grant on the runs bucket (docs/bucket-iam/spec.md H5). It names all three
// prefixes now that the shared issue store lives under issues/ (D1727): a new
// title, because the expression widened, so an installation still carrying
// the runs/ and tokens/ binding reads as a different one rather than as this
// one — which is what lets doctor recognise it as this grant's own older form
// instead of as a stranger's condition.
const LauncherBucketConditionTitle = "fugaro-launchers-runs-tokens-issues"

// LegacyLauncherBucketConditionTitle and LegacyLauncherBucketCondition are
// the launchers' objectUser grant as every release before this one wrote it:
// the runs/ and tokens/ expression under the title above's predecessor (H5,
// before the issues prefix was added). No release writes them any more — the
// installation module's precondition refuses them, so an apply replaces the
// binding — but a reader that must judge an *installed* policy meets them for
// as long as an installation has not been re-applied, and must read them as
// this grant's old form rather than as a stranger's condition
// (internal/infra's RunsBucketFindings and LauncherGrantUpgrade; a removal
// suggested for it would take away the runs/ write a launcher is supposed to
// hold). They are defined here, beside their replacement, so the two
// spellings cannot drift apart.
const LegacyLauncherBucketConditionTitle = "fugaro-launchers-runs-tokens"

// LegacyLauncherBucketCondition is the expression LauncherBucketCondition
// built before the issues prefix was added, and the title above is its title.
// It embeds bucket unescaped exactly as LauncherBucketCondition does, and
// panics for the same reason on a name outside [a-z0-9._-].
func LegacyLauncherBucketCondition(bucket string) string {
	if !bucketNameRE.MatchString(bucket) {
		panic(fmt.Sprintf("gcp.LegacyLauncherBucketCondition: bucket name %q has a byte outside [a-z0-9._-]", bucket))
	}
	return fmt.Sprintf(`resource.name.startsWith("projects/_/buckets/%s/objects/runs/") || resource.name.startsWith("projects/_/buckets/%s/objects/%s/")`, bucket, bucket, TokenBucketPrefix)
}

// RunsOnlyLauncherBucketConditionTitle and RunsOnlyLauncherBucketCondition
// are the launchers' grant in its oldest installed form, the pre-0.9.0 one
// (H5): the runs/-only expression under the title fugaro-launchers-runs. They
// are read for the same reason the pair above is — an installation that has
// not been re-applied since before 0.9.0 still carries this binding, and
// doctor must read it as this grant's own rather than suggest removing it —
// and its name says what it is rather than how old, because there are two
// historical forms now and "legacy" can only mean the newest of them.
const RunsOnlyLauncherBucketConditionTitle = "fugaro-launchers-runs"

// RunsOnlyLauncherBucketCondition is the expression of that oldest form.
func RunsOnlyLauncherBucketCondition(bucket string) string {
	if !bucketNameRE.MatchString(bucket) {
		panic(fmt.Sprintf("gcp.RunsOnlyLauncherBucketCondition: bucket name %q has a byte outside [a-z0-9._-]", bucket))
	}
	return fmt.Sprintf(`resource.name.startsWith("projects/_/buckets/%s/objects/runs/")`, bucket)
}

// bucketNameRE is the charset LauncherBucketCondition accepts: narrower than
// GCS's own bucket name rules, but every bucket Fugaro creates or accepts
// already fits it (tfvars.go's "fugaro-runs-" prefix check does not enforce
// the rest, so this is the one place that does).
var bucketNameRE = regexp.MustCompile(`^[a-z0-9._-]+$`)

// ValidBucketName reports whether bucket is the charset
// LauncherBucketCondition accepts. A caller that did not itself validate a
// configured bucket name (a local config's bucket_url, for instance, which
// localcfg only charset-checks when runs_bucket, not bucket_url, is set)
// should check this before calling LauncherBucketCondition with it, since
// that function panics rather than widen on a bad one.
func ValidBucketName(bucket string) bool { return bucketNameRE.MatchString(bucket) }

// LauncherBucketCondition limits the launchers' objectUser grant on bucket
// to runs/, tokens/ and issues/, every repository's (H2): runs/ for the task,
// the claim, the launch record and the cancel marker, tokens/ for the sealed
// budget token the launcher writes, replaces on a retry and deletes after a
// launch that did not start (budget-token-channel.md §7.2: the deliberate
// widening D16 names), and issues/ for the shared issue store, which the
// launcher who files an issue uploads to with their own credential (D1727) —
// still one condition on three prefixes and not a role on the bucket. Every
// launcher carries this exact
// string and LauncherBucketConditionTitle, with no description, so IAM keeps
// them in one conditional binding. The installation module, the install
// guard and doctor all compare against it: this is its one definition.
//
// bucket is embedded in the CEL expression unescaped, so it must already be
// a plain bucket name: a byte outside [a-z0-9._-] (a quote, in particular)
// could otherwise break out of the string literal and widen the condition.
// LauncherBucketCondition panics rather than return a condition that looks
// plausible but is not the one every comparison expects byte for byte.
func LauncherBucketCondition(bucket string) string {
	if !bucketNameRE.MatchString(bucket) {
		panic(fmt.Sprintf("gcp.LauncherBucketCondition: bucket name %q has a byte outside [a-z0-9._-]", bucket))
	}
	return fmt.Sprintf(`resource.name.startsWith("projects/_/buckets/%s/objects/runs/") || resource.name.startsWith("projects/_/buckets/%s/objects/%s/") || resource.name.startsWith("projects/_/buckets/%s/objects/%s/")`, bucket, bucket, TokenBucketPrefix, bucket, IssuesBucketPrefix)
}

// BatchJobPrefix is the prefix every Fugaro Batch job's name starts with
// (infra.JobPrefix reads it): the launchers' Batch Job Editor grant is
// narrowed to it, and the reaper's sweep is defined over it.
const BatchJobPrefix = "fugaro-"

// LauncherJobsConditionTitle and LauncherJobsConditionDescription are the
// title and description of the launchers' roles/batch.jobsEditor grant, as
// the compute module (modules/compute/iam.tf) sets them.
const (
	LauncherJobsConditionTitle       = "fugaro-jobs-only"
	LauncherJobsConditionDescription = "Batch jobs whose name starts with the Fugaro job prefix, in this region."
)

var (
	jobsProjectRE = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)
	jobsRegionRE  = regexp.MustCompile(`^[a-z]+-[a-z]+[0-9]+$`)
)

// LauncherJobsCondition narrows the launchers' roles/batch.jobsEditor grant
// to Fugaro-shaped job names in project and region (design compute-backend
// §3.7, Check 57a step 9). The compute module renders it, and the compute
// stage's grant check (tf.Cover.GrantsNotCovered over the compute root's plan,
// with that root's project and region) compares against it byte for byte:
// this is its one definition. project and region are embedded in a CEL string literal
// unescaped, so it panics on one outside their charsets rather than return
// a condition that could break out of the literal.
func LauncherJobsCondition(project, region string) string {
	if !jobsProjectRE.MatchString(project) || !jobsRegionRE.MatchString(region) {
		panic(fmt.Sprintf("gcp.LauncherJobsCondition: project %q or region %q is outside its charset", project, region))
	}
	return fmt.Sprintf(`resource.name.startsWith("projects/%s/locations/%s/jobs/%s")`, project, region, BatchJobPrefix)
}

// ValidJobsConditionScope reports whether LauncherJobsCondition accepts
// project and region.
func ValidJobsConditionScope(project, region string) bool {
	return jobsProjectRE.MatchString(project) && jobsRegionRE.MatchString(region)
}
