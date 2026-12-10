package gcp

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	artifactregistry "google.golang.org/api/artifactregistry/v1"
	cloudbuild "google.golang.org/api/cloudbuild/v1"
	"google.golang.org/api/googleapi"
	"gopkg.in/yaml.v3"

	"github.com/dimipaun/fugaro/images"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/gitprov"
)

// The two things every request built from the embedded cloudbuild.yaml
// needs it to state, and neither a derived nor a catalog build may do
// without.
var (
	errNoGitTokenSecret = errors.New("the embedded cloudbuild.yaml does not declare exactly the git token secret")
	errNoCredentialStep = errors.New("the embedded cloudbuild.yaml has no build step, or no credential step in its Bitbucket form")
)

// embeddedBuild is images/derived/cloudbuild.yaml as a Cloud Build request,
// before any substitution is set or any step is chosen: the derived build
// (BuildRequest) runs it as it stands, and a catalog build
// (CatalogBuildRequest) reuses its steps.
func embeddedBuild() (*cloudbuild.Build, error) {
	var raw map[string]any
	if err := yaml.Unmarshal(images.CloudBuild, &raw); err != nil {
		return nil, fmt.Errorf("parsing the embedded cloudbuild.yaml: %w", err)
	}
	data, err := json.Marshal(raw)
	if err != nil {
		return nil, fmt.Errorf("converting the embedded cloudbuild.yaml: %w", err)
	}
	var b cloudbuild.Build
	if err := json.Unmarshal(data, &b); err != nil {
		return nil, fmt.Errorf("converting the embedded cloudbuild.yaml: %w", err)
	}
	return &b, nil
}

// BuildSecret is one workflow secret a derived-image build reads: the
// environment variable the build step sees it as, and the Secret Manager
// container to read it from.
//
// The container travels with the entry instead of being derived from
// (slug, name) the way the git credential's is, because the repository's own
// container of that name is not necessarily the one a job mounts: Readiness
// resolves a name the project covers to the project's copy, and under D2313 a
// repository-level name is mounted nowhere at all — its container is kept
// (var.repo.secrets, prevent_destroy) with no version in it, because no store
// may fill one. A request that named that container asks Cloud Build for a
// version that does not exist, which it refuses, so the build is one that can
// only fail.
type BuildSecret struct {
	Name string // the logical name, for the refusals below
	Env  string // the variable the build step reads it as
	ID   string // the mounted container: SecretID or ProjectSecretID built it
}

// BuildSpec is one derived-image build of (repository, workflow).
type BuildSpec struct {
	Slug        string // the repository's storage slug
	GitProvider string // gitprov.KindBitbucket or KindGitHub; RepoURL must be on its host
	RepoURL     string // https clone URL without credentials, on GitProvider's host
	BaseBranch  string
	Workflow    string
	Base        string // the fugaro base image, by tag or digest
	// Image is the untagged image in the repository's own registry:
	// ImageName(<region>-docker.pkg.dev/<project>/RegistryRepoID(Slug), Slug, Workflow).
	Image string
	// GitSecretID is the provider credential's secret ID: SecretID(slug,
	// "bitbucket-token"), or SecretID(slug, "github-app-key") for GitHub.
	GitSecretID string
	GitUser     string // Bitbucket: the token's https username, such as x-token-auth
	GitHubAppID string // GitHub: the App's ID, which is not a secret
	// CredentialsServiceURL is the installation's credentials service, "" for
	// a repository that is not switched to it: the credential step then fetches
	// the build's git credential — and the workflow's build secrets — from that
	// service with the build account's own identity, instead of the step
	// holding the provider credential the request mounts for it (B4.5, D2076,
	// D2077). It reaches the step as the env variable of the substitution
	// below, so a build on a base image whose fugaro predates this release is
	// served the mounted secret exactly as before. The step is the one that
	// judges the address before it sends its identity token to it
	// (internal/cli's checkBuildServiceURL), and a value that is not one fails
	// the build there rather than reaching another host with a token.
	CredentialsServiceURL string
	// ServiceAccount is the email of the repository's build account
	// (BuildServiceAccountID), which the build runs as.
	ServiceAccount string
	MachineType    string
	// WorkflowSecrets become env BuildKit secrets of the build step. Every
	// entry names the container a job of this repository mounts for it:
	// one that names none is not a request this package builds (check).
	WorkflowSecrets []BuildSecret
	// Bucket is the runs bucket as gs://<name>, where the build's record
	// step writes builds/<Slug>/<Workflow>/image.json.
	Bucket string
	// NoSmoke leaves out the candidate's smoke test (fugaro image build
	// --no-smoke). The daily check never sets it.
	NoSmoke bool
	// ProjectLayerSHA256 is the project layer's sha256, "" for none: the
	// render step reads the repository's copy (builds/<Slug>/project-layer.yaml)
	// and refuses one with another sum.
	ProjectLayerSHA256 string
}

// BuildResult is a submitted or finished Cloud Build build.
type BuildResult struct {
	ID     string `json:"id"`
	Status string `json:"status"`
	// Image is the image's latest tag, or, for a superseded build, the
	// image without a tag.
	Image  string `json:"image"`
	Digest string `json:"digest,omitempty"`
	LogURL string `json:"log_url,omitempty"`
	// Superseded means the build found a newer record: it built and
	// smoke-tested Digest but left latest (and the record) as they were.
	Superseded bool `json:"superseded,omitempty"`
	// FailedStep is the step ID Cloud Build marked FAILURE on a build that
	// ended other than SUCCESS, "" when it names none: what a build record
	// keeps so a failed build's log can be read at the step it stopped.
	FailedStep string `json:"failed_step,omitempty"`
	// ScanFailed reports that the build stopped at the leak scan
	// (catalog-scan), the one failure whose reason the build's own step
	// output carries: the caller can then name the findings it refused.
	ScanFailed bool `json:"scan_failed,omitempty"`
	// ScanReport is that step's report when it could be read back
	// (images/scan.sh's SCAN_REPORT: one "<rule>\t<path>\t<severity>" line
	// per finding, and never a finding's value), "" when the build stopped
	// elsewhere or the report was gone.
	ScanReport string `json:"scan_report,omitempty"`
}

// TemplateSaltV2Prefix marks the salt of TemplateSalt: a record that carries it
// was written by a release that keeps the fugaro version out of the digest, so
// the check compares it as it stands. A salt without it was written before
// D3468 and is recomputed instead.
const TemplateSaltV2Prefix = "v2:"

// TemplateSalt is the digest of the embedded cloudbuild.yaml, prefixed v2: a
// build records it and the check compares its own with the record's, so a
// change to how the engine builds an image shows as a changed build.
//
// The fugaro version is deliberately not in it (D3468): every release carries
// another version, so covering it made each release rebuild every image in the
// catalog, which is the nightly's business (D3445). The version parameter is
// kept — a caller states the binary it is — and ignored.
//
// The prefix tells this salt from the one a release before wrote, which covers
// the version as well as the template and carries no prefix: a record with one
// can only be read by recomputing it (TemplateSaltV1).
func TemplateSalt(version string) string {
	sum := sha256.Sum256(images.CloudBuild)
	return TemplateSaltV2Prefix + hex.EncodeToString(sum[:])
}

// TemplateSaltV1 is the salt as every release before D3468 computed it: the
// hex SHA-256 of the embedded cloudbuild.yaml and the fugaro version. A catalog
// record written by one of those carries it, and the check recomputes it from
// the release that record's own base image names to tell a template change from
// the release that moved.
func TemplateSaltV1(version string) string {
	h := sha256.New()
	h.Write(images.CloudBuild)
	h.Write([]byte("\x00" + version))
	return hex.EncodeToString(h.Sum(nil))
}

// ErrBadBuildSpec wraps BuildRequest's (and so Submit's) refusal of an
// incomplete or unsafe BuildSpec, before any call is made.
var ErrBadBuildSpec = errors.New("invalid Cloud Build request")

var (
	// secretEnvRE is what a workflow secret's variable may be; the build
	// step re-checks it before using the name in --secret.
	secretEnvRE = regexp.MustCompile(`^[A-Z_][A-Z0-9_]*$`)
	appIDRE     = regexp.MustCompile(`^[0-9]{1,20}$`)
	// bucketURLRE is a GCS bucket as a gocloud URL, with no path.
	bucketURLRE = regexp.MustCompile(`^gs://[a-z0-9][a-z0-9._-]{1,220}[a-z0-9]$`)
	// digestRE is an image digest.
	digestRE = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
	// imageRefRE is a container image reference: an optional registry host
	// with an optional port, a repository path of lower-case components, an
	// optional tag and an optional sha256 digest — the grammar
	// internal/config's catalogImageRE holds a prebuilt catalog entry's
	// reference to. A base image reaches a build's substitutions, the
	// image's own labels and, for a catalog build, a record the record step
	// composes with printf and no escaping, so the base is checked against
	// this allowlist: a value carrying a quote, a backslash, a newline or
	// any other control character would rewrite one of those instead of
	// naming an image.
	imageRefRE = regexp.MustCompile(`^[a-z0-9]+(?:[._-][a-z0-9]+)*(?::[0-9]{1,5})?(?:/[a-z0-9]+(?:[._-][a-z0-9]+)*)*(?::[A-Za-z0-9_][A-Za-z0-9._-]{0,127})?(?:@sha256:[a-f0-9]{64})?$`)
	// registryHostRE is <region>-docker.pkg.dev/<project>.
	registryHostRE = regexp.MustCompile(`^([a-z]+-[a-z]+[0-9]+)-docker\.pkg\.dev/([a-z][a-z0-9-]{4,28}[a-z0-9])$`)
	// sha256HexRE is a sha256 sum as 64 hex digits.
	sha256HexRE = regexp.MustCompile(`^[0-9a-f]{64}$`)
	// templateSaltRE is a build template's salt: TemplateSalt's v2: digest, or
	// the unprefixed digest a release before D3468 wrote.
	templateSaltRE = regexp.MustCompile(`^(?:v2:)?[0-9a-f]{64}$`)
)

// The credential step's provider secret, as the variable it reads, and the
// env it gets besides: as cloudbuild.yaml writes it (Bitbucket), and as
// BuildRequest rewrites it for GitHub.
const (
	gitTokenEnv     = "GIT_TOKEN"
	githubAppKeyEnv = "GITHUB_APP_KEY"
	credentialStep  = "credential"
)

// credentialServiceEnv are the credential step's variables of the fetch from
// the installation's credentials service (B4.5): where the service is, the
// workflow whose build secrets this build needs, the variables it needs them
// under and the volume it writes them into. They are the template's own
// spelling, and they travel as the step's env and never in its argv: the step
// runs the base image's fugaro, so an installation whose base predates this
// release hands them to a binary that ignores them and reads the secret it was
// mounted — which is what keeps a build working across the update.
var credentialServiceEnv = []string{
	"FUGARO_CREDENTIALS_SERVICE_URL=${_CREDENTIALS_SERVICE_URL}",
	"WORKFLOW=${_WORKFLOW}",
	"SECRET_ENVS=${_SECRET_ENVS}",
	"SECRET_DIR=/secrets",
}

var credentialEnv = map[string][]string{
	gitprov.KindBitbucket: append([]string{"PROVIDER=" + gitprov.KindBitbucket, "REPO_URL=${_REPO_URL}", "GIT_USER=${_GIT_USER}"}, credentialServiceEnv...),
	gitprov.KindGitHub:    append([]string{"PROVIDER=" + gitprov.KindGitHub, "REPO_URL=${_REPO_URL}", "GITHUB_APP_ID=${_GITHUB_APP_ID}"}, credentialServiceEnv...),
}

var credentialSecretEnv = map[string]string{gitprov.KindBitbucket: gitTokenEnv, gitprov.KindGitHub: githubAppKeyEnv}

// contextDirDefault is the directory a build builds from when nothing names
// another: the copied definition's own directory in the template's
// /workspace, which is where CatalogDockerfileStep leaves the Dockerfile. A
// catalog entry that names a context builds from its checkout instead, which
// reaches the build step as _CONTEXT_DIR.
const contextDirDefault = "/workspace/context"

// served is whether the credentials service serves this build's secrets
// (B4.9, the S4 flip; D2076, D2077): the spec names the service's address and
// the class list carries the build's own classes.
//
// Both halves are needed. The address alone is what B4.5 already puts on the
// rebuild of a check job whose environment names a service — that job's
// request kept every mount until this flip — and the class is a Go fact rather
// than a per-repository one, so it is the address that decides WHICH builds it
// moves: a catalog build carries none (its identity is not one the build route
// admits, internal/cli's gitcred_build), so it is never served and keeps every
// secret it mounted.
func (s BuildSpec) served() bool {
	return ServedByCredentialsService(s.CredentialsServiceURL)
}

// ServedByCredentialsService reports whether a build whose request names
// serviceURL is served by the credentials service (B4.9): served()'s own two
// conditions, exported for a caller that judges a build before composing it —
// internal/cli's base-image gate, which refuses a served build whose base
// image's fugaro does not read the address.
func ServedByCredentialsService(serviceURL string) bool {
	return serviceURL != "" && config.BuildServesClass(config.BuildSecretClassBuild)
}

// servedURL is the address a build's credential step fetches at: the
// service's for a served build, "" for one that reads its mounts.
func servedURL(s BuildSpec) string {
	if !s.served() {
		return ""
	}
	return s.CredentialsServiceURL
}

// BuildRequest is the Cloud Build request for s in project: images.CloudBuild
// with its substitutions set, the credential step's secret and env chosen
// by provider, the provider credential's version in availableSecrets, and
// each workflow secret added to availableSecrets and to the build step's
// secretEnv (and nowhere else).
//
// A repository the credentials service serves names no secret at all (B4.9,
// D2076, D2077): s.CredentialsServiceURL is set and the class list carries the
// build's own classes, so the request carries no availableSecrets — neither
// the provider credential nor a workflow's build secrets — and no step holds a
// secret in its secretEnv. Its credential step fetches the git credential from
// the service with the build account's own identity, and the workflow's build
// secrets with it (B4.5), which is where they come from instead; the account
// keeps no accessor on any of them. What stays is the
// address and the list of variables to fetch: _SECRET_ENVS is the same list of
// names either way, and a name is not a value.
//
// It always names the repository's build
// account: a request without one would run as the project's default build
// identity. It makes no calls.
func BuildRequest(project string, s BuildSpec) (*cloudbuild.Build, error) {
	b, err := embeddedBuild()
	if err != nil {
		return nil, err
	}
	if b.AvailableSecrets == nil || len(b.AvailableSecrets.SecretManager) != 1 || b.AvailableSecrets.SecretManager[0].Env != gitTokenEnv {
		return nil, errNoGitTokenSecret
	}
	var build, cred *cloudbuild.BuildStep
	for _, st := range b.Steps {
		switch st.Id {
		case "build":
			build = st
		case credentialStep:
			cred = st
		}
	}
	if build == nil || cred == nil || !slices.Equal(cred.SecretEnv, []string{gitTokenEnv}) || !slices.Equal(cred.Env, credentialEnv[gitprov.KindBitbucket]) {
		return nil, errNoCredentialStep
	}
	if err := s.check(project, reservedEnv(build)); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrBadBuildSpec, err)
	}
	if s.NoSmoke {
		b.Steps = slices.DeleteFunc(b.Steps, func(st *cloudbuild.BuildStep) bool { return st.Id == "smoke" })
	}

	// Every workflow secret's variable name, whether or not its value is
	// mounted below: _SECRET_ENVS is how the build step is told which name to
	// read a file secret under, and the credential step which ones to fetch,
	// so it is the same list for a repository the service serves and one it
	// does not.
	envs := make([]string, 0, len(s.WorkflowSecrets))
	for _, ws := range s.WorkflowSecrets {
		envs = append(envs, ws.Env)
	}
	// A repository the service serves names no secret here (B4.9, D2076,
	// D2077): the values come from the service at the credential step, which
	// is what the address below is for. Everything a mount would have carried
	// goes — the provider credential's availableSecrets entry, the build
	// step's own secretEnv and the workflow secrets' entries with it — because
	// the build account holds no accessor on any of them once the class list
	// carries the build's classes (config.BuildServedSecretClasses), and Cloud
	// Build fails a build that names a secret its account cannot read.
	if s.served() {
		b.AvailableSecrets = nil
		cred.SecretEnv = nil
	} else {
		version := func(id string) string { return "projects/" + project + "/secrets/" + id + "/versions/latest" }
		b.AvailableSecrets.SecretManager[0].Env = credentialSecretEnv[s.GitProvider]
		b.AvailableSecrets.SecretManager[0].VersionName = version(s.GitSecretID)
		cred.SecretEnv = []string{credentialSecretEnv[s.GitProvider]}
		for _, ws := range s.WorkflowSecrets {
			b.AvailableSecrets.SecretManager = append(b.AvailableSecrets.SecretManager,
				&cloudbuild.SecretManagerSecret{Env: ws.Env, VersionName: version(ws.ID)})
			build.SecretEnv = append(build.SecretEnv, ws.Env)
		}
	}
	cred.Env = slices.Clone(credentialEnv[s.GitProvider])
	// Cloud Build refuses a substitution the request doesn't reference, so
	// each provider sends only its own.
	b.Substitutions = map[string]string{
		"_REPO_URL":             s.RepoURL,
		"_BASE_BRANCH":          s.BaseBranch,
		"_WORKFLOW":             s.Workflow,
		"_FUGARO_BASE":          s.Base,
		"_IMAGE":                s.Image,
		"_SECRET_ENVS":          strings.Join(envs, " "),
		"_BUCKET":               s.Bucket,
		"_SLUG":                 s.Slug,
		"_PROJECT_LAYER_SHA256": s.ProjectLayerSHA256,
		// The installation's credentials service, "" for a build it does not
		// serve: the credential step fetches there whenever it is set (B4.5),
		// so a request that mounts its secrets must not name it.
		"_CREDENTIALS_SERVICE_URL": servedURL(s),
		// The directory the build step builds from. A repository's own image
		// renders its Dockerfile beside the checkout the source step made, so
		// this is the template's default; a catalog entry that names a
		// context sends its own directory instead.
		"_CONTEXT_DIR": contextDirDefault,
	}
	switch s.GitProvider {
	case gitprov.KindBitbucket:
		b.Substitutions["_GIT_USER"] = s.GitUser
	case gitprov.KindGitHub:
		b.Substitutions["_GITHUB_APP_ID"] = s.GitHubAppID
	}
	b.ServiceAccount = "projects/" + project + "/serviceAccounts/" + s.ServiceAccount
	if b.Options == nil {
		b.Options = &cloudbuild.BuildOptions{}
	}
	b.Options.MachineType = s.MachineType
	b.Options.Logging = "CLOUD_LOGGING_ONLY"
	// The timeout is what the estimator prices the build at, and it counts
	// from the moment the build starts; the queue TTL is how long the build
	// may wait for a worker before that, and the lease's deadline covers both
	// (internal/budget's MaxBuildSeconds and MaxBuildQueueSeconds, each pinned
	// equal to these two by a test). Both are set rather than left to Cloud
	// Build's defaults, which the deadline's arithmetic would depend on.
	b.Timeout = "3600s"
	b.QueueTtl = "3600s"
	return b, nil
}

// reservedEnv is every variable a workflow secret may not reuse: the build
// step's own env: and secretEnv:, and the credential step's in either
// provider's form, whose secret shares availableSecrets with the workflow
// secrets. The variables bash, the docker CLI and the step image read are
// in config.ReservedEnv, which check applies too.
func reservedEnv(build *cloudbuild.BuildStep) map[string]bool {
	used := map[string]bool{}
	for _, envs := range append([][]string{build.Env, build.SecretEnv}, slices.Collect(maps.Values(credentialEnv))...) {
		for _, e := range envs {
			name, _, _ := strings.Cut(e, "=")
			used[name] = true
		}
	}
	for _, e := range credentialSecretEnv {
		used[e] = true
	}
	return used
}

// catalogDockerfileStepID is the id of the step below, in the build a
// catalog entry's image is built by (PIC4).
const catalogDockerfileStepID = "dockerfile"

// CatalogDockerfileStep is the step a catalog build starts with: it copies
// the Dockerfile the catalog copy left in the runs bucket — at
// config.CatalogDockerfileKey, builds/catalog/<name>/Dockerfile (PIC3) — into
// the build's context, so a catalog build reads one object instead of a
// checkout and the record of what was built names exactly that object
// (D1140, spec.md §Where Dockerfiles live).
//
// bucket is the runs bucket as gs://<name>, the form BuildSpec.Bucket
// carries, and name the entry's own name. The key is derived here through
// the helper the copy used and never taken from a request: a request cannot
// point the step at another object, and the name's grammar keeps the key
// inside builds/catalog/. The step runs as the build's own service account,
// like every step of the build, so it reads the bucket with that account's
// grants and nothing wider. It makes no calls.
func CatalogDockerfileStep(bucket, name string) (*cloudbuild.BuildStep, error) {
	if !bucketURLRE.MatchString(bucket) {
		return nil, fmt.Errorf("the runs bucket %q is not gs://<bucket>; a catalog build reads its Dockerfile there", bucket)
	}
	key, err := config.CatalogDockerfileKey(name)
	if err != nil {
		return nil, err
	}
	// The bucket and the key reach the script through env: and are read as
	// quoted "$$VAR" (the rule images/derived/cloudbuild.yaml states:
	// substitution is textual, so no ${_…} ever appears in a shell script).
	// /workspace/context is created here because a catalog build has no
	// source step to create it: 0755, not the 0777 the source step uses,
	// because nothing here writes into the directory as another user — this
	// step writes the Dockerfile as itself and every later step reads it —
	// so the directory needs no write bit beyond its owner's. A catalog step
	// that does write there as the image's user needs the source step's mode
	// and not this one.
	return &cloudbuild.BuildStep{
		Id:         catalogDockerfileStepID,
		Name:       "gcr.io/google.com/cloudsdktool/cloud-sdk:slim",
		Entrypoint: "bash",
		Env:        []string{"BUCKET=" + bucket, "KEY=" + key},
		Args: []string{"-c", `set -eu
case "$$BUCKET" in gs://*) ;; *) echo "the runs bucket must be a gs:// URL" >&2; exit 1 ;; esac
install -d -m 0755 /workspace/context
gcloud storage cp --quiet "$$BUCKET/$$KEY" /workspace/context/Dockerfile
echo "read $$KEY"`},
	}, nil
}

// CheckRepoURL refuses a clone URL the provider's credential must not be
// sent to: anything but an https URL without credentials or a port on the
// provider's own host. The build's clone and the credential step both
// apply it.
func CheckRepoURL(provider, repoURL string) error {
	u, err := url.Parse(repoURL)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil {
		return fmt.Errorf("the repository URL %s is not an https URL without credentials", RedactURL(repoURL))
	}
	// The clone sends the provider credential to the URL's host, and the
	// credential is scoped to the provider's: any other host (or port) is
	// refused. The host must be the provider's canonical https host, not merely
	// one gitprov.KindForURL reads as that provider: Bitbucket's SSH-only host
	// (ssh.bitbucket.org) is read as bitbucket for an origin, but a clone URL is
	// https and stays on bitbucket.org, the host the credential step serves.
	if provider == "" || u.Port() != "" || !strings.EqualFold(u.Host, gitprov.HostForKind(provider)) {
		return fmt.Errorf("the repository URL %s is not on %s's host; the build would send its credential there", RedactURL(repoURL), cmp.Or(provider, "the git provider"))
	}
	return nil
}

// check refuses a spec that is incomplete or would put an unsafe value in
// the build of project. reserved are the variables a workflow secret may
// not reuse.
func (s BuildSpec) check(project string, reserved map[string]bool) error {
	fields := []struct{ name, v string }{
		{"repository slug", s.Slug}, {"repository URL", s.RepoURL}, {"base branch", s.BaseBranch},
		{"workflow", s.Workflow}, {"base image", s.Base}, {"image", s.Image},
		{"build service account", s.ServiceAccount}, {"runs bucket", s.Bucket},
	}
	// A build the service serves names no git credential secret (B4.9, D2076):
	// its credential step fetches the credential there, so the ID a mounted
	// request needs is one this request has nothing to do with — and the
	// account holds no accessor on any container it could name.
	if !s.served() {
		fields = append(fields, struct{ name, v string }{"git credential secret", s.GitSecretID})
	}
	for _, f := range fields {
		if f.v == "" {
			return fmt.Errorf("the Cloud Build request has no %s", f.name)
		}
	}
	if !imageRefRE.MatchString(s.Base) {
		return fmt.Errorf("the base image %q is not a container image reference such as ghcr.io/owner/image:1.2", s.Base)
	}
	switch s.GitProvider {
	case gitprov.KindBitbucket:
		if s.GitUser == "" {
			return errors.New("the Cloud Build request has no git user")
		}
	case gitprov.KindGitHub:
		if !appIDRE.MatchString(s.GitHubAppID) {
			return fmt.Errorf("the GitHub App ID %q is not 1 to 20 digits", s.GitHubAppID)
		}
	default:
		return fmt.Errorf("the git provider %q is not %s or %s", s.GitProvider, gitprov.KindBitbucket, gitprov.KindGitHub)
	}
	if err := CheckRepoURL(s.GitProvider, s.RepoURL); err != nil {
		return err
	}
	if !bucketURLRE.MatchString(s.Bucket) {
		return fmt.Errorf("the runs bucket %q is not gs://<bucket>; the build records its image there", s.Bucket)
	}
	if s.ProjectLayerSHA256 != "" && !sha256HexRE.MatchString(s.ProjectLayerSHA256) {
		return fmt.Errorf("the project layer sum %q is not 64 hex digits", s.ProjectLayerSHA256)
	}
	// The build account holds the repository's secrets and writes its
	// registry; any other account (the retired shared one, another
	// repository's, a job's) is refused.
	if want := BuildServiceAccountID(s.Slug) + "@" + project + ".iam.gserviceaccount.com"; s.ServiceAccount != want {
		return fmt.Errorf("the build service account %s is not the repository's build account %s", s.ServiceAccount, want)
	}
	// Only the repository's own registry, in this project, which only its
	// build account writes.
	regID := "/" + RegistryRepoID(s.Slug) + "/"
	host, _, ok := strings.Cut(s.Image, regID)
	if m := registryHostRE.FindStringSubmatch(host); !ok || m == nil || m[2] != project ||
		s.Image != ImageName(host+strings.TrimSuffix(regID, "/"), s.Slug, s.Workflow) {
		return fmt.Errorf("the image %s is not the workflow's image in the repository's own registry of project %s", s.Image, project)
	}
	seen := map[string]bool{}
	for _, ws := range s.WorkflowSecrets {
		// A build reads a secret through the version this request names, so
		// an entry with no container would be a request for
		// projects/<p>/secrets//versions/latest: a malformed one Cloud Build
		// answers with nothing a reader can act on, instead of the spec's own
		// answer. The caller drops such an entry (internal/cli's buildSecrets);
		// reaching here with one is a bug in the caller, and the request is
		// the last place it can be caught.
		if ws.ID == "" {
			return fmt.Errorf("workflow secret %s: no container to read it from", ws.Name)
		}
		if !secretEnvRE.MatchString(ws.Env) {
			return fmt.Errorf("workflow secret %s: variable %q is not [A-Z_][A-Z0-9_]*", ws.Name, ws.Env)
		}
		if reserved[ws.Env] || config.ReservedEnv(ws.Env) {
			return fmt.Errorf("workflow secret %s: variable %s is one the image build sets or uses itself; rename it", ws.Name, ws.Env)
		}
		if seen[ws.Env] {
			return fmt.Errorf("workflow secret %s: variable %s is already used in the build", ws.Name, ws.Env)
		}
		seen[ws.Env] = true
	}
	return nil
}

// Builder submits derived-image builds to Cloud Build in one region, and
// checks the registries they push to.
type Builder struct {
	svc             *cloudbuild.Service
	registries      *artifactregistry.Service
	project, region string
}

// NewBuilder connects to Cloud Build for builds in region, and to Artifact
// Registry (see registryEndpoint).
func NewBuilder(ctx context.Context, o Options, region string) (*Builder, error) {
	svc, err := cloudbuild.NewService(ctx, o.client(o.Endpoints.CloudBuild)...)
	if err != nil {
		return nil, fmt.Errorf("connecting to Cloud Build: %w", err)
	}
	ar, err := artifactregistry.NewService(ctx, o.client(registryEndpoint(o.Endpoints))...)
	if err != nil {
		return nil, fmt.Errorf("connecting to Artifact Registry: %w", err)
	}
	return &Builder{svc: svc, registries: ar, project: o.GCPProject, region: region}, nil
}

func (b *Builder) parent() string { return "projects/" + b.project + "/locations/" + b.region }

// registryEndpoint is where Artifact Registry lookups go: Google's own
// endpoint, except with a fake (NoAuth), whose Cloud Build endpoint serves
// Artifact Registry's repositories get too (the paths don't overlap). A
// real Cloud Build override, such as a regional one, serves no Artifact
// Registry, and a lookup there would wrongly report every registry missing.
func registryEndpoint(e Endpoints) string {
	if e.NoAuth {
		return e.CloudBuild
	}
	return ""
}

// ErrRegistryUnchecked means the caller may not read the registry (a 403):
// it may still hold what a build needs, so this is no answer either way.
var ErrRegistryUnchecked = errors.New("not allowed to read the registry")

// RegistryExists reports whether the Docker registry registry
// (<region>-docker.pkg.dev/<project>/<repository ID>, of the builder's
// project) exists, with one repositories get. A build pushing to a missing
// one would only fail at its end. A 403 is ErrRegistryUnchecked.
func (b *Builder) RegistryExists(ctx context.Context, registry string) (bool, error) {
	host, id, _ := strings.Cut(registry, "/"+b.project+"/")
	m := registryHostRE.FindStringSubmatch(host + "/" + b.project)
	if m == nil || id == "" || strings.Contains(id, "/") {
		return false, fmt.Errorf("the registry %s is not <region>-docker.pkg.dev/%s/<repository>", registry, b.project)
	}
	name := "projects/" + b.project + "/locations/" + m[1] + "/repositories/" + id
	_, err := b.registries.Projects.Locations.Repositories.Get(name).Context(ctx).Do()
	var ae *googleapi.Error
	switch {
	case errors.As(err, &ae) && ae.Code == http.StatusNotFound:
		return false, nil
	case errors.As(err, &ae) && ae.Code == http.StatusForbidden:
		return false, fmt.Errorf("reading the Artifact Registry repository %s: %w: %w", name, ErrRegistryUnchecked, err)
	case err != nil:
		return false, fmt.Errorf("reading the Artifact Registry repository %s: %w", name, err)
	}
	return true, nil
}

// ErrBuildNotFound means Cloud Build has no such build (in the builder's
// region).
var ErrBuildNotFound = errors.New("no such Cloud Build build")

// Status reads build id's status (QUEUED, WORKING, SUCCESS, FAILURE, …)
// with one builds get, without waiting. A missing build is
// ErrBuildNotFound.
func (b *Builder) Status(ctx context.Context, id string) (string, error) {
	if !buildIDRE.MatchString(id) {
		return "", fmt.Errorf("%q is not a Cloud Build build ID", id)
	}
	bd, err := b.svc.Projects.Locations.Builds.Get(b.parent() + "/builds/" + id).Context(ctx).Do()
	var ae *googleapi.Error
	switch {
	case errors.As(err, &ae) && ae.Code == http.StatusNotFound:
		return "", fmt.Errorf("Cloud Build build %s: %w", id, ErrBuildNotFound)
	case err != nil:
		return "", fmt.Errorf("reading the status of Cloud Build build %s: %w", id, err)
	}
	return bd.Status, nil
}

// buildIDRE is what a Cloud Build build ID may be: it goes into a path.
var buildIDRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,127}$`)

// IsDigest reports whether s is an image digest (sha256:<64 hex>).
func IsDigest(s string) bool { return digestRE.MatchString(s) }

// Submit starts the build of s and returns it as queued.
func (b *Builder) Submit(ctx context.Context, s BuildSpec) (BuildResult, error) {
	req, err := BuildRequest(b.project, s)
	if err != nil {
		return BuildResult{}, err
	}
	return b.create(ctx, s.Image, req)
}

// create posts req to Cloud Build and returns the started build as queued.
// image is the untagged image the request builds, which names the build in
// the messages here and in the result: a catalog build's request comes from
// CatalogBuildRequest (catalog.go) and is submitted with it, so a
// submission, its errors and its result cannot drift between the two paths.
//
// The result's Image is image with ":latest", which is what a build that
// promotes leaves behind — except for a smoke-only request (noPush), where the
// image is a reference somebody else published: appending a tag to it would
// spell a reference the entry never named (ghcr.io/owner/image:1.2:latest), and
// that string is what the caller prints before the wait (--no-wait) and when a
// SUCCESS reports no digest.
func (b *Builder) create(ctx context.Context, image string, req *cloudbuild.Build) (BuildResult, error) {
	op, err := b.svc.Projects.Locations.Builds.Create(b.parent(), req).Context(ctx).Do()
	if err != nil {
		return BuildResult{}, fmt.Errorf("submitting the Cloud Build build of %s: %w", image, err)
	}
	var md cloudbuild.BuildOperationMetadata
	if err := json.Unmarshal(op.Metadata, &md); err != nil || md.Build == nil || md.Build.Id == "" {
		return BuildResult{}, fmt.Errorf("Cloud Build accepted the build of %s but returned no build ID (operation %s)", image, op.Name)
	}
	res := BuildResult{ID: md.Build.Id, Status: md.Build.Status, Image: image + ":latest", LogURL: md.Build.LogUrl}
	if noPush(req) {
		res.Image = image
	}
	return res, nil
}

// waitRetries and waitRetryBase bound Wait's retries of a failed status
// read: up to waitRetries in a row, backing off from waitRetryBase and
// doubling to at most 30s (about a minute in all). Tests shrink the base.
var (
	waitRetries   = 6
	waitRetryBase = time.Second
)

// retryable reports whether a failed status read is worth repeating: a
// 5xx, 429 or 408 from the API, or a transport error (anything that is not
// an API answer), but not the caller's own cancellation.
func retryable(ctx context.Context, err error) bool {
	if ctx.Err() != nil {
		return false
	}
	var ae *googleapi.Error
	if errors.As(err, &ae) {
		return ae.Code >= 500 || ae.Code == http.StatusTooManyRequests || ae.Code == http.StatusRequestTimeout
	}
	return true
}

// terminal are the build statuses Wait stops at.
var terminal = []string{"SUCCESS", "FAILURE", "INTERNAL_ERROR", "TIMEOUT", "CANCELLED", "EXPIRED"}

// TerminalStatus reports whether status is one of those: the build is over,
// whatever its outcome. Wait's two kinds of error are not one fact and a caller
// that measures what a build spent has to tell them apart — a build that ended
// FAILURE (or TIMEOUT, or CANCELLED) is finished, and its status says so, while
// a status read that failed or a cancelled wait is a build that may still be
// running, which is what Wait's own sentence says when it gives up. The status
// of a result Wait returned with the first kind of error is the terminal one;
// with the second it is the last one it read (or the empty status of a read
// that never succeeded).
func TerminalStatus(status string) bool { return slices.Contains(terminal, status) }

// stepOutputs reads a finished build's step outputs: the build step's is
// the candidate's pushed digest — for a catalog entry whose source is a
// prebuilt image (config.SourceImage) the smoke step is the one that
// reports, since that run has no build step — and promote's says
// "superseded" when the gate found a newer record, so latest stayed. ok is
// false without a digest.
func stepOutputs(bd *cloudbuild.Build) (digest string, superseded, ok bool) {
	if bd.Results == nil {
		return "", false, false
	}
	outs := bd.Results.BuildStepOutputs
	for i, st := range bd.Steps {
		if i >= len(outs) || st == nil {
			break
		}
		data, err := base64.StdEncoding.DecodeString(outs[i])
		if err != nil {
			continue
		}
		switch v := strings.TrimSpace(string(data)); st.Id {
		case "build", catalogSmokeStepID:
			if digestRE.MatchString(v) {
				digest = v
			}
		case "promote":
			superseded = v == "superseded"
		}
	}
	return digest, superseded, digest != ""
}

// failedStep is the step ID Cloud Build marked FAILURE in bd, "" when it
// names none: a build that ended FAILURE stopped at that step, which is what
// a caller reading the log wants first. A build that ended TIMEOUT or
// CANCELLED has no FAILURE step, and one whose steps the API did not return
// has none either.
func failedStep(bd *cloudbuild.Build) string {
	for _, st := range bd.Steps {
		if st != nil && st.Status == "FAILURE" {
			return st.Id
		}
	}
	return ""
}

// failedStepOutput is the builder output of the step Cloud Build marked
// FAILURE, "" when the API returned none or the value is not base64: a step
// writes its report to $BUILDER_OUTPUT/output, which Cloud Build reads back
// per step whether or not the step succeeded, so a build that stopped at its
// leak scan carries the findings it refused while the build's log still
// exists. Every other read error is the same fact — the report cannot be read
// back — and is not distinguished here.
func failedStepOutput(bd *cloudbuild.Build) string {
	if bd.Results == nil {
		return ""
	}
	outs := bd.Results.BuildStepOutputs
	for i, st := range bd.Steps {
		if st == nil || st.Status != "FAILURE" || i >= len(outs) {
			continue
		}
		data, err := base64.StdEncoding.DecodeString(outs[i])
		if err != nil {
			return ""
		}
		return string(data)
	}
	return ""
}

// noPush reports whether bd is a prebuilt entry's run: the smoke-only request
// is the only one without a step that pushes an image, and promote is that
// step. Such a run smokes a reference somebody else published — it moves no
// tag and has no latest of its own — so the reference it names is the image
// and appending ":latest" to it would name a different one.
func noPush(bd *cloudbuild.Build) bool {
	return !slices.ContainsFunc(bd.Steps, func(st *cloudbuild.BuildStep) bool {
		return st != nil && st.Id == "promote"
	})
}

// Wait polls build id every poll (zero means 10s) until it finishes. A
// build that finishes other than SUCCESS comes back with an error naming
// its status and log URL. Image and Digest are set only on SUCCESS, from
// the build step's output (the pushed candidate's digest), or else from
// the build's pushed-image results (a SUCCESS without either leaves Digest
// empty). A transient failure to read the status is retried (see
// waitRetries); when Wait gives up, the build may still be running, and
// the error says so — the returned result's Status is terminal exactly when
// the build really ended (TerminalStatus), which is how a caller tells the
// two failures apart.
func (b *Builder) Wait(ctx context.Context, id string, poll time.Duration) (BuildResult, error) {
	if poll == 0 {
		poll = 10 * time.Second
	}
	name := b.parent() + "/builds/" + id
	last := BuildResult{ID: id}
	failures := 0
	for {
		bd, err := b.svc.Projects.Locations.Builds.Get(name).Context(ctx).Do()
		if err != nil {
			failures++
			if !retryable(ctx, err) || failures > waitRetries {
				where := ""
				if last.LogURL != "" {
					where = "; its log is at " + last.LogURL
				}
				return last, fmt.Errorf("reading the status of Cloud Build build %s failed (%d attempts); the build may still be running%s: %w", id, failures, where, err)
			}
			wait := min(waitRetryBase<<(failures-1), 30*time.Second)
			select {
			case <-ctx.Done():
				return last, fmt.Errorf("waiting for Cloud Build build %s, which may still be running: %w", id, ctx.Err())
			case <-time.After(wait):
			}
			continue
		}
		failures = 0
		res := BuildResult{ID: id, Status: bd.Status, LogURL: bd.LogUrl}
		last = res
		if slices.Contains(terminal, bd.Status) {
			if bd.Status != "SUCCESS" {
				res.FailedStep = failedStep(bd)
				if res.FailedStep == catalogScanStepID {
					res.ScanFailed = true
					res.ScanReport = failedStepOutput(bd)
				}
				at := ""
				if res.FailedStep != "" {
					at = " at step " + res.FailedStep
				}
				return res, fmt.Errorf("Cloud Build build %s ended %s%s; its log is at %s", id, bd.Status, at, bd.LogUrl)
			}
			if digest, superseded, ok := stepOutputs(bd); ok {
				res.Digest, res.Superseded = digest, superseded
				res.Image = bd.Substitutions["_IMAGE"]
				if !superseded && !noPush(bd) {
					res.Image += ":latest"
				}
			} else if bd.Results != nil && len(bd.Results.Images) > 0 {
				res.Image, res.Digest = bd.Results.Images[0].Name, bd.Results.Images[0].Digest
			}
			return res, nil
		}
		select {
		case <-ctx.Done():
			return res, fmt.Errorf("waiting for Cloud Build build %s, which may still be running: %w", id, ctx.Err())
		case <-time.After(poll):
		}
	}
}
