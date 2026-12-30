package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	accesslib "github.com/dimipaun/fugaro/internal/access"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/runner"
	"github.com/dimipaun/fugaro/internal/task"
)

// The launcher's pre-launch read of the project's policy (plan task 1.5
// step 4). Three things are checked here, all before anything is created:
//
//   - the caller may launch the repository at all: the roles come from the
//     grants node and the credential's own address (requireAccess, plan task
//     RS6a), which is not the policy's question and is asked whether or not a
//     policy is published;
//   - the repository is admitted: the slug this launch stores its run under
//     and the repository the task names must agree, and a published policy
//     must have the repository on its allow_repos;
//   - the policy is not newer than this binary (the policySince gate, plan
//     finding 16/B5).
//
// The *job shape* half of the admission is checked beside this file rather than
// here: which job shape a launch is admitted to is known only where the job is
// decided, and a launch on a per-repository job is admitted to no job shape at
// all (jobShapeAdmissionRefusal, called by project_job.go's
// launchProjectJobFor, the same place the account and OAuth refusals of a
// shared-job launch are made).
//
// Both are *advisory* and the docs say so (design §4.2/§4.3): a launcher can
// call jobs.run directly, so the run's own admission check
// (internal/runner's admissionCheck) is the one that counts. What this adds
// is a refusal while the operator is still there to read it, before a job
// exists to fail. For a repository the policy does not admit that refusal is
// the run's own message, from the same policy node, one step earlier
// (projectpolicy.NotAdmitted, which is what both sides word it with); the
// binding and the skew are worded here, because they answer questions only
// this side can see — which slug the launch was about to store the run under,
// and which release this binary is.
//
// The read is the operator's own (policyReadOnce, which this gate shares with
// the launch's mint decision), which is what makes the
// gate the launcher's and not the runner's (R2-8(a)): the runner on a
// credential-less run has no way to read the node at all.

// launchPolicyGates reads the project's policy and refuses a launch the run
// it starts would refuse. Called only on the path that creates an execution
// (finishLaunch's prior == nil block), before the task is stored and before
// the launch claim: a refused launch leaves nothing behind at all — no task,
// no token, no claim and no execution.
func launchPolicyGates(ctx context.Context, env *cloudEnv, slug string, spec *task.Spec, baseKind string, clone, shared bool, warn io.Writer) error {
	// A config that names no database has no policy this launcher can see, and
	// the read below answers "not found" without a call. That is not read as a
	// refusal: nothing is blocked until a policy exists (internal/infra's
	// readiness gate says the same at deploy time — a job whose mode is on and
	// whose environment carries no backend is a note there, and becomes a gate
	// the moment the project has published a policy this installation cannot
	// read), and a mode that is on is not a policy. What refuses a launch is a
	// policy the launcher *can* see and cannot honour: an allow-list that does
	// not admit the repository (below), a node that cannot be read, a version it
	// does not understand.
	//
	// The allow-list is still not the pre-check's to skip: the pre-check is the
	// operator's (--no-budget-check) and skips itself when there is no backend,
	// while this gate runs whatever the mode is.
	p, found, err := env.policy.read(ctx, env.lc)
	var ve *projectpolicy.VersionError
	if errors.As(err, &ve) {
		// This is the one read whose version skew is worded here rather than
		// by policyReadErr: the gate is the owner of the release a policy may
		// name (plan task 1.5 step 4). The rules-version marker is
		// deliberately not part of it: a marker absent or below
		// PolicyRulesVersion is the legacy path (found = false, no policy read,
		// no refusal), and an installation without the policy nodes has no
		// policy for this gate to compare (plan task 1.3 step 1, P3) — while a
		// marker at or above it, this binary's generation included, reads the
		// policy and is compared below.
		return policySkewRefusal(ve)
	}
	if err != nil {
		return policyReadErr(err)
	}
	env.policy.warnUnknown(func(line string) { fmt.Fprintln(warn, "warning: "+line) })
	// The provider kind is derived from the pair the run itself trusts — the
	// slug the run is stored under and the repository the task names — never
	// from the local config's own provider, which is what chose the slug.
	//
	// No launch this CLI builds can reach this refusal: repoSlug computes the
	// slug with task.Slug of a provider validated against config.Providers,
	// and that list is the run's own kinds (runner.ProviderKinds reports the
	// same slice; TestProviderKindsAgreeWithTheConfigsList pins it). The
	// refusal is here for the day the two stop agreeing — a kind one side
	// knows and the other does not is a repository whose slug and whose run
	// would be derived differently — and the test beside this file calls it
	// with the pair a launcher's own jobs.run call would have to build by
	// hand.
	kind, ok := runner.ProviderForSlug(slug, spec.Repo)
	if !ok {
		return userErr("the slug this launch stores its run under (%s) is not the slug of %s under any git provider kind (%s): the run this launch would start refuses it for that reason, so the launch is refused before any execution exists",
			slug, spec.Repo, strings.Join(runner.ProviderKinds(), ", "))
	}
	// The role check (plan task RS6a) sits here rather than beside the allow-list
	// below because it is not the policy's: an installation that has published
	// nothing still has roles, and one that publishes a policy admits nobody the
	// roles do not (F27, where access.Effective reads the allow_repos itself).
	// It is before the store and the claim, like every refusal in this gate, so
	// a launch nobody may make leaves no task, no token and no execution behind.
	canonical, err := launchCanonical(kind, spec.Repo)
	if err != nil {
		return err
	}
	env.launchWarn = warn
	if found {
		// Every repository this launch asks about, in one question.
		repos := []string{canonical}
		for _, repo := range contextBareNames(spec.ContextRepos) {
			if c, err := projectpolicy.Canonical(kind, repo); err == nil {
				repos = append(repos, c)
			}
		}
		// Once per list: a plain entry of one admits nothing by the other.
		env.bbProjectsOf().Want(p.AllowRepos, repos...)
		if p.BitbucketToken != nil {
			env.bbProjectsOf().Want(p.BitbucketToken.AllowRepos, repos...)
		}
	}
	if err := requireLaunchAccess(ctx, env, accesslib.ActionLaunch, canonical, "nothing was launched"); err != nil {
		return err
	}
	if !found {
		// A context repository is admitted by the project's published
		// allow_repos (plan task C5a), and this installation has published no
		// policy: there is no list that could admit one. The absent node is
		// read as no policy rather than as an empty allow-list, which is what
		// keeps a launch naming no context repository possible here (the
		// return below) — so what is refused is the launch that names one,
		// and it is refused before the task is written and before the claim
		// that would carry the repository is minted.
		if len(spec.ContextRepos) > 0 {
			return userErr("--context needs a published policy: run '%s project policy publish' and '%s project repos add %s/<owner>/<name>'",
				selfCommand(), selfCommand(), kind)
		}
		// No policy published here (no marker, or a marker and no node): there
		// is no allow-list to check, and reading this as an empty one would
		// refuse every launch of an installation that has published nothing.
		return nil
	}
	if err := allowListRefusal(ctx, env, p, kind, spec.Repo); err != nil {
		return err
	}
	// Every read-only context repository is admitted the way the run's own
	// repository is: by the project's published allow_repos, and by the
	// credential's own roles. allow_repos decides which repositories a run may
	// touch, and a run that may *read* a repository is a wider grant than one
	// that only pushes its own — while the roles are what the claim being
	// minted for that repository rests on: this launcher signs the list into
	// the run's identity, and a reader of that identity (the credentials
	// service, plan task C5b) holds the signature, not a role, so a repository
	// the caller holds no role in must be refused here or a launch grants a
	// read the person was never given. ActionViewRepo rather than ActionLaunch
	// is the role that read takes: nothing of the context repository is
	// launched, written or pushed, only read.
	//
	// The canonical is built with the launch's own kind, which is the kind a
	// context repository is held to: a run reads its context repositories on
	// its own provider.
	// A Bitbucket run reads through the proxy, and the service's rules
	// (gitproxy.Decide) refuse every call when the block is absent, proxy is
	// off or the block's allow_repos does not admit the repository: the same
	// AdmitRepo, asked here so the launch fails instead of the run.
	if kind == gitprov.KindBitbucket && len(spec.ContextRepos) > 0 {
		b := p.BitbucketToken
		if b == nil || !b.Proxy {
			return userErr("--context needs the Bitbucket proxy on: the project's bitbucket_token has none or has proxy off")
		}
		for _, repo := range append([]string{spec.Repo}, contextBareNames(spec.ContextRepos)...) {
			canonical, err := projectpolicy.Canonical(kind, repo)
			ok := err == nil
			if ok {
				var lookup error
				if ok, lookup = projectpolicy.AdmitRepoIn(ctx, env.bbProjectsOf(), b.AllowRepos, p.BitbucketProjectPins, canonical); lookup != nil {
					env.noteProjects(lookup)
					ok = true
				}
			}
			if !ok {
				return userErr("--context needs bitbucket_token.allow_repos to admit %s", repo)
			}
		}
	}
	for _, repo := range contextBareNames(spec.ContextRepos) {
		canonical, err := projectpolicy.Canonical(kind, repo)
		if err != nil {
			return userErr("the context repository %q cannot be named in the project's allow-list: %v", repo, err)
		}
		if err := requireLaunchAccess(ctx, env, accesslib.ActionViewRepo, canonical, "nothing was launched"); err != nil {
			return err
		}
		ok, lookup := projectpolicy.AdmitRepoIn(ctx, env.bbProjectsOf(), p.AllowRepos, p.BitbucketProjectPins, canonical)
		if lookup != nil {
			env.noteProjects(lookup)
		} else if !ok {
			return userErr("--context: allow_repos does not admit it: run '%s project repos add %s'", selfCommand(), canonical)
		}
	}
	return nil
}

// allowListRefusal is the launcher's twin of the run's allow-list refusal: the
// same refusal, from the same policy, worded by projectpolicy.NotAdmitted.
// provider must be the kind derived from the slug (launchPolicyGates'), never
// a value this launcher chose. A failed project lookup refuses nothing here:
// it is noted and the service decides.
func allowListRefusal(ctx context.Context, env *cloudEnv, p *projectpolicy.Policy, provider, repo string) error {
	canonical, err := launchCanonical(provider, repo)
	if err != nil {
		return err
	}
	ok, err := projectpolicy.AdmitRepoIn(ctx, env.bbProjectsOf(), p.AllowRepos, p.BitbucketProjectPins, canonical)
	if err != nil {
		env.noteProjects(err)
		return nil
	}
	if ok {
		return nil
	}
	return userErr("%s. The launch stops before any execution exists", projectpolicy.NotAdmitted(p.AllowRepos, canonical))
}

// jobShapeAdmissionRefusal is the launcher's twin of the *job shape* half of the
// run's admission check: the repository must be admitted to the job shape whose
// job this launch runs on, and not only to the project's allow_repos that
// allowListRefusal checks (design §4.1, plan task 3.3 step 4). A job shape may
// carry a list narrower than the project's — a secret that must stay away from
// some repositories lives on a job shape they are not allowed on, which is what
// a job shape's own allow_repos means — and the repository's own fugaro.yaml is
// what selects the job shape, so without this half a repository could widen its
// own access by selecting a job shape whose list is wider.
//
// It is called where the job is decided (internal/cli's launchProjectJobFor),
// which is the only place the launcher knows the job shape: a launch that runs
// on a per-repository job carries none, and is held to the project's
// allow_repos alone, exactly as the run in such a job is. The refusal and the
// fail-closed error are the runner's, worded once by
// projectpolicy.AdmissionRefusal and JobShapeFor and shared with
// internal/runner's admissionCheck, so the two sides cannot refuse the same
// repository for different reasons — or admit it on one and not the other.
//
// provider and repo must be the pair this launch is for: the kind derived from
// the repository (the caller's own comparison of it with the job shape's), never
// a value chosen to make the check pass.
func jobShapeAdmissionRefusal(ctx context.Context, projects projectpolicy.ProjectResolver, note func(error), p *projectpolicy.Policy, profile, provider, repo string) error {
	canonical, err := launchCanonical(provider, repo)
	if err != nil {
		return err
	}
	if _, err := p.JobShapeFor(profile); err != nil {
		// JobShapeFor's fail-closed error for a job shape the policy does not
		// define, which is not a refusal: the caller has already resolved the
		// job shape, so this cannot happen here, and it is reported as the halt
		// it is rather than as an unenrolled repository.
		return userErr("this launch would run on the job shape %q, which the published policy cannot be read for: %v", profile, err)
	}
	refusal, err := p.AdmissionRefusalIn(ctx, projects, profile, canonical)
	if err != nil {
		note(err) // only a resolver fails here, and a nil one never does
		return nil
	}
	if refusal == "" {
		return nil
	}
	return userErr("%s. The launch stops before any execution exists", refusal)
}

// launchCanonical is the canonical name of the repository this launch is for:
// projectpolicy.Canonical in the project's own spelling, which is what the
// allow-lists and the job shape's admission are matched against. A repository
// that cannot be named at all is refused by the run too, so the launch is
// refused before any execution exists rather than launched at a run that
// stops on it.
func launchCanonical(provider, repo string) (string, error) {
	canonical, err := projectpolicy.Canonical(provider, repo)
	if err != nil {
		return "", userErr("the repository this launch is for cannot be named in the project's allow-list: %v; the run refuses it too, so the launch is refused before any execution exists", err)
	}
	return canonical, nil
}

// policySkewRefusal is the policySince gate's message (plan task 1.5 step 4):
// the sentence the CLI prints for a policy written in a version this Fugaro
// does not read, the release the skew is about, and the remedy for *this state*
// of the skew — the direction, and for a node behind this binary whichever move
// its version allows — which the gate takes from projectpolicy.SkewRemedy, the
// one place both this package's readers and the runner's word a version skew
// from, so neither side can tell an operator to upgrade a binary that is
// already ahead of the node (the review finding on this change) or to delete a
// node the migration chain would have carried forward.
// launchPolicyGates refuses a launch with it before the execution is created.
//
// The release it names is the one that introduced the version on the node when
// the node is ahead of this binary, from projectpolicy.VersionSince (through
// SkewSentence, the sentence every too-new reader prints) — the release the
// operator has to reach — and never policySince: that constant names the
// release the policy *model* ships in, and quoting it beside a version-2 node
// told the operator of an 0.8.1 binary to upgrade to >= 0.8.0, which they
// already run (the table's own comment has the whole argument). A version no
// row of the table names came from a release newer than any this binary has
// heard of, and it is answered with the remedy alone rather than with a
// release that is already installed. The other direction, a node *behind* this
// binary, keeps the model's release, which is what wrote a node of a version
// below projectpolicy.Version.
func policySkewRefusal(ve *projectpolicy.VersionError) error {
	if ve.Found > ve.Understood {
		return userErr("%s", projectpolicy.SkewSentence(ve, projectpolicy.ReaderCLI))
	}
	return userErr("%s (the policy model is fugaro %s's): %s",
		fmt.Sprintf(projectpolicy.Skew, ve.Found, ve.Understood), policySince,
		projectpolicy.SkewRemedy(ve, projectpolicy.ReaderCLI))
}
