package cli

import (
	"context"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/craft"
	"github.com/dimipaun/fugaro/internal/imagecheck"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/pluginwire"
	"github.com/dimipaun/fugaro/internal/policy"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/recipe"
	"github.com/dimipaun/fugaro/internal/rigor"
	"github.com/dimipaun/fugaro/internal/runner"
	"github.com/dimipaun/fugaro/internal/task"
)

// cloneShipped is true — since 0.9.0, after live Check 38
// (docs/gcp-live-checklist.md) passed on 2026-10-17: the release named by
// cloneSince is tagged, its runner reads FUGARO_CHECKOUT and makes the
// blobless clone, and the check proved a checkout: clone workflow end to end
// on the installation's own release base image. It is what makes the two
// disabled-state behaviors below inert:
//   - checkCloneImageSince's cloneSince-specific branches (the
//     "notShipped" wording) no longer fire: a checkout: clone launch is
//     judged by cloneSince alone, exactly like every other *Since gate —
//     an image older than 0.7.5 is refused with the ordinary "upgrade your
//     base image" line, and a ref with no release tag (a dev build, a
//     hand-pushed image, an --image-source mirror) is only warned about;
//   - refuseClonesNotShipped returns nil, so fugaro update --repo and fugaro
//     image refresh deploy and move a checkout: clone workflow's job the
//     way they do any other.
//
// Both stay in the tree, behind this constant, for the same reason every
// other shipped flag here keeps its gate: the flip is one boolean, and a
// test that pins the shipped behavior fails the moment it is flipped back
// (TestCheckCloneImageSinceAtCloneSince, TestPlanRepoAcceptsCloneWorkflow,
// TestRefreshMovesCloneJob, TestDocsCheckoutSaysWhetherCloneIsShipped).
// Nothing here should ever flip it back: 0.9.0 ships checkout: clone, and a
// later release that had to un-ship it would be a different decision, made
// in its own PR with the check's failure as its evidence.
const cloneShipped = true

// providerServedSubject and providerServedKnows are this gate's two names in
// the family's sentence (checkImageSince): what is refused (a launch whose run
// holds no provider key of its own) and what its job image's runner has to know
// (the credentials service as the source of one). The refusal carries no alt:
// the fact's route is the whole of what a provider call travels on, so there is
// no other way for an older image to be given a key.

// identitySubject and identityKnows are this gate's two names in the family's
// sentence (checkImageSince): what is refused (a launch whose run claims its
// identity from the service) and what its job image's runner has to know (the
// claim the ticket stands for). The refusal carries no alt: the ticket is the
// whole of what a run's identity travels on, so there is no other way for an
// older image to be given one.

// vaultNameSubject and vaultNameKnows are this gate's two names in the
// family's sentence (checkImageSince): what is refused (a launch whose run
// fetches its workflow secrets by name) and what its job image's runner has to
// know (the by-name fetch, version 2 of the route). The refusal carries no alt:
// the name is the whole of what the fetch travels on, so there is no other way
// for an older image to be given one.

// tableServedSubject and tableServedKnows are this gate's two names in the
// family's sentence (checkImageSince): what is refused (a launch whose run
// holds no model credential because the table serves it) and what its job
// image's runner has to know (the table as the source of its model calls). The
// refusal carries no alt: the chain is the whole of what a model call travels
// on, so there is no other way for an older image to be given one.

// policySince is the first fugaro release whose launcher and runner read the
// project's policy (the release phase 1 of the project-centric model ships
// in, R4). Like cloneSince and unlike the policy's own integer `version` or
// the rules marker's RulesVersion, it is a *release*, and it is bumped by the
// release that ships the model and by nothing else: docs/release.md's ("Before
// you tag") checklist verifies it equals that release, the same way it does for
// recipesSince, layeredSince and namedTokensSince.
//
// The launch gate (launchPolicyGates, run_allowlist.go) and doctor's checks
// quote it where the subject is the model: the rules a policy is read under,
// the marker that records them, and the release a node *behind* this binary was
// written by. They never quote it where the subject is a policy version above
// what this binary understands — that answer is the row of
// projectpolicy.VersionSince for that version, which stopped being this
// constant the moment the version was bumped past 1.
const policySince = "0.8.0"

// policyTooNewFix is doctor's fix line for a policy node ahead of this binary:
// the upgrade, naming the release that introduced the version on the node when
// projectpolicy.VersionSince knows it, and the plain upgrade when it does not —
// the same table, and the same rule, as every too-new refusal
// (projectpolicy.SkewSentence). A version no row names came from a
// release newer than any this binary has heard of, and borrowing a row's
// release for it would name one that is already installed, which is the fault
// the table exists to fix.
func policyTooNewFix(version int) string {
	if rel, ok := projectpolicy.VersionRelease(version); ok {
		return fmt.Sprintf("upgrade Fugaro to fugaro %s or later, the release that introduced policy version %d", rel, version)
	}
	return fmt.Sprintf("upgrade Fugaro to a release that understands version %d", version)
}

// catalogShipped is true: the release named by catalogSince exists and reads
// a route's require_zdr and price_policy, so a job whose
// FUGARO_MODEL_PROVIDERS value carries either key can be run by a runner that
// was built from it. It was flipped after 0.7.5 was tagged rather than in that
// release, which is why docs/release.md's checklist line for catalogSince is
// the one that records it had been left false — and why the two things the
// flip makes inert are stated here rather than in that release's notes:
//   - catalogSwitchSkew's unshipped branch (the "no fugaro release reads those
//     route keys yet" refusal) no longer fires. A route that sets either key
//     is judged by the installation's base image the way checkCloneImageSince
//     judges a checkout: an image older than catalogSince is refused, naming
//     the release and `fugaro update --base base`, a ref with no release tag
//     (a dev build, a hand-pushed image, an --image-source mirror) is only
//     warned about, and an installation with no base image at all passes
//     because infra.Repo then builds the job from this release's own image;
//   - the key really is deployable end to end: fugaro update --repo and
//     fugaro setup --repo carry the value into the job's FUGARO_MODEL_PROVIDERS.
//
// Both stay in the tree, behind this constant, for the same reason every other
// shipped flag here keeps its gate: the flip is one boolean, and a test that
// pins the shipped behavior (TestRefuseCatalogSwitches, TestGateCatalogSwitches,
// TestInitRepoDeploysCatalogSwitches) fails the moment it is flipped back.
// Nothing here should ever flip it back: 0.7.5 ships a runner that reads both
// keys, and a later release that had to un-ship them would be a different
// decision, made in its own PR.
const catalogShipped = true

// imageCatalogShipped is true as of 0.18.0, the first release that ships the
// flip. 0.17.0 published and read the node's image_catalog key but was tagged
// with the gate still false, so its readiness held back every job a catalog
// entry gives its image to. infra's imageCatalogShipped (readiness.go) is the
// same fact and moves with this one.
const imageCatalogShipped = true

// imageContextShipped is infra's imageContextShipped (readiness.go) at this
// release, the same fact the pair above keeps for the catalog key itself, and
// it is true as of 0.26.0, the release that first writes — and reads — a
// catalog source's context member. The two gates are one question asked of two
// readers — readiness holds back the job whose image comes from such an entry,
// and policyContextRefusal refuses to publish the node that carries it — and
// they move together, in the commit that bumps this constant to the release
// that reads the member: the member is not optional the way the catalog key
// is, so an older runner refuses the whole image_catalog block rather than
// skipping it (D1403).
const imageContextShipped = true

// managedDeployerShipped is true as of 0.10.0, the release the owner's ruling
// of 2026-10-22 ships the managed deployer in: managed projects ship enabled.
// Until then it was false, because the deployer's scoped half could not be
// created — first as the 0.8.6 shape GCP rejected as written (one role, 17
// logical operators where IAM allows 12, resource.name.contains(), which is
// not a supported function, and resource.name on resource types that do not
// support it), and then because the redesign that replaced it had not been
// measured live. 0.8.6, 0.8.7, 0.9.0 and 0.9.5 shipped with the scoped half
// gated off; the ruling of 2026-10-18 ("Gate it off by default; redesign for
// 0.9.0") is why it was ever closed, and the rulings of 2026-10-19 and
// 2026-10-20 moved the redesign off 0.9.0 and off 0.9.5 (the latter placing it
// in 0.9.6 and then renumbering that release to 0.10.0 — one placement under
// two numbers, not two placements; cascadeSince's comment in this file and
// docs/release.md's bullet for it record the same renumbering, and 0.9.5 is
// the last release tagged, so no 0.9.6 was ever cut).
//
// WHAT THE FLIP DOES NOT SETTLE, and what a reader of this constant must not
// take it as: the fence has not been measured. The deployer's scoped half is
// seven per-service custom roles, each bound exactly once under its own
// condition (deploy/terraform/gcp/modules/installation/deployer.tf,
// docs/managed-deployer-fence/spec.md), and no test can ask Google whether
// IAM accepts those seven bindings or honours resource.name per type — that is
// what Check 68 (docs/gcp-live-checklist.md) measures, and it is owner-run
// AFTER this release, by the same ruling. So 0.10.0 ships a fence it cannot
// yet prove: if IAM rejects a binding, the installation apply that creates it
// fails partway through; if IAM accepts one and does not honour resource.name,
// that role grants nothing (fail-closed, and no fence). The caveat is stated
// in the release note's "Known limits" and in docs/release.md's bullet for
// this constant, and Check 68's pass is what settles it.
//
// The installation module creates those roles and their bindings only with
// managed_deployer_scoped, and an installation that uses managed projects sets
// it: installRoot reads the project's creation fact — the same read init's
// guard refusal makes, and the one that survives a run that did not create the
// project — and writes the module's variable from it
// (infra.InstallOptions.ManagedDeployerScoped). So a run that creates a
// managed project (a creation) writes the scoped half, and
// every later run that reaches installRoot — `fugaro setup` and `fugaro
// update`, the two doors that plan and apply the installation root — writes it
// again from the same fact, so the variable cannot be dropped by a later run
// against the project. An installation that never asked for managed writes the
// same tfvars as before the variable existed.
//
// The owner's `fugaro managed flag` is deliberately not in that list: it
// writes the fact itself (the marker object and the project label) and applies
// no Terraform, so a project flagged after its installation was stood up gets
// the fence at the next `fugaro setup` or `fugaro update` of that
// installation, not in the flagging run.
//
// There is deliberately no managedDeployerOpen, no managedDisabled and no
// refuseManagedNotShipped beside it: an open gate nothing closes and a refusal
// nothing can reach are names a later reader re-opens, which is exactly what
// the pair existed to prevent (batchProvisionShipped below went the same way in
// 0.9.5).
const managedDeployerShipped = true

// batchProvisionShipped is true as of 0.9.5, the release that fixed the
// compute module the stage behind it applies. Until then it was false because
// the module's reaper role named batch.jobs.cancel -- not a permission GCP
// has, so the role could not be created and the apply could not complete --
// and init refused --provision-batch before any cloud call. 0.9.5 is the
// release whose reaper role is the five permissions GCP defines and whose
// queue deadline deletes rather than cancels (internal/backend/batch/reap.go),
// so the role is creatable and the stage completes; the flag's own tests are
// where the stage is exercised.
//
// There is deliberately no batchProvisionOpen, no batchProvisionDisabled and
// no refuseBatchProvisionNotShipped beside it: an open gate nothing closes and
// a refusal nothing can reach are names a later reader re-opens, which is
// exactly what the pair existed to prevent. The managed gate above kept its
// pair until 0.10.0, and 0.10.0 took it the same way: both gates are open now,
// and neither has a refusal left to name.
const batchProvisionShipped = true

// commitReportsSubject and commitReportsKnows are this gate's two names in the
// family's sentence (checkImageSince): what is refused (the launch carrying
// --commit-reports) and what its job image's runner has to know (the stored
// reports a task hands in, which is R9's step reading the member). The refusal
// carries no alt: the member is the whole of what the flag does, so there is
// no other way to hand reports in that an older image could take.

// escalationRecipes are the catalog recipe names whose runner half ships in
// escalationSince's release: `escalate` (one coder pass, one review, the
// verdict recorded) and `rebase`, which that release adds. A recipe of the
// same name from the repository or the project is that layer's own file and is
// judged by the constructs it carries, like any other: this list is the
// catalog's names, not the names. `merge-judge`, the third of the ladder's
// recipes (E6), is deliberately not here: its runner half ships a release
// later, and mergeJudgeRecipeNamed holds it to that one.
var escalationRecipes = []string{"escalate", "rebase"}

// escalationRecipeNamed reports whether the task's recipe is one of the
// catalog's escalation recipes: a name the launcher resolved from the catalog
// itself, never a repository's or the project's own file that happens to
// share it (resolveRecipe reads those first, and they win). It is the floor
// under the construct gates: a recipe whose text carries no hand_over and no
// rebase step this launcher can see — or either of the two whose text a later
// release edits to use fewer constructs — is still held to the release whose
// runner runs the ladder's recipes, so an image that cannot take the launch is
// refused at the terminal rather than at bootstrap.
func escalationRecipeNamed(spec *task.Spec) bool {
	return spec.Recipe != nil && spec.Recipe.Source == string(recipe.SourceCatalog) && slices.Contains(escalationRecipes, spec.Recipe.Name)
}

// mergeJudgeRecipe is the catalog recipe the judge run is launched by, and
// mergeJudgeRecipeNamed reports whether the task's recipe is that catalog
// entry: a name the launcher resolved from the catalog itself, never a
// repository's or the project's own file that happens to share it.
//
// It is the name arm mergeJudgeSince needs beside the construct one: a catalog
// launch carries the recipe's text, which recipe.UsesMergeJudge reads, but a
// task naming the catalog entry and carrying no text (a hand-written task.json,
// or a later release's launcher) has no construct to read, and the name is then
// the only thing that says which run this is.
const mergeJudgeRecipe = "merge-judge"

func mergeJudgeRecipeNamed(spec *task.Spec) bool {
	return spec.Recipe != nil && spec.Recipe.Source == string(recipe.SourceCatalog) && spec.Recipe.Name == mergeJudgeRecipe
}

// providerEntrySince is the first fugaro release whose credentials service
// reads the bundle's provider entry (config.ProviderKeySecret, AK6b of
// docs/api-key-review): the project's provider credential, whose value is the
// mapping of the key, the provider's base URL and how the key is sent
// (credsvc's providerValue). The loader is strict about the document's KEYS —
// an entry it does not know refuses the WHOLE document (ErrBundleUnknownKey),
// which the service answers as a service-wide refusal and not as a refused
// credential — so a bundle written with this entry by a CLI newer than the
// service that reads it halts every caller of that service, coding runs
// included, until `fugaro update` moves the service onto the image that reads
// it.
//
// `fugaro creds set` is the bundle's only writer, so the guard is at that
// write (creds.go, AK10 of the same folder), and it judges the release that
// SERVES the document rather than the installation's pin: a pin ahead of a
// service whose apply was declined or failed is exactly the state the guard
// exists for. Unlike every other gate here, a record it cannot read refuses
// the write instead of warning about it — the alternative is a write that
// halts every caller of the service.
//
// It names 0.22.0, the release AK6b's own commit (`26e72426`, #2172) went out
// in and therefore the first release whose credentials service was built with
// the entry's reader: the constant is the tag that shipped it and not the
// release this guard is written in, and a release that raised it would refuse
// the write on installations whose deployed service already reads the entry —
// which is every installation on that release, and `fugaro update` would be no
// remedy for them. docs/release.md's ("Before you tag") list carries that
// reading.
const providerEntrySince = "0.22.0"

// bitbucketTokenSince is the first fugaro release whose credentials service
// reads the bundle's typed Bitbucket token family (config.BitbucketTokenPrefix,
// D2350, R13 of docs/bitbucket-token-types): the keys
// bitbucket-token--<name>, each holding one access token the service's proxy
// serves. It is the family's own entry of the same kind as providerEntrySince
// above, and it is a constant of its own rather than that one for the reason
// that entry's comment gives: the loader refuses the WHOLE document for a key
// it does not know, so the release a document is readable by is decided by the
// newest entry it holds and not by one release for the document.
//
// `fugaro creds set` is the bundle's only writer, so the guard is at that write
// too (creds.go's refuseAnEntryTheServiceCannotRead, which judges the release
// that SERVES the document rather than the installation's pin).
//
// It names 0.24.0, the release T1's own commit (`6eda5ddf`, #2591) went out in
// and therefore the first release whose credentials service was built with the
// family's reader. The direction is providerEntrySince's: the constant is the
// tag that shipped the key and not the release this guard is written in, and a
// release that raised it would refuse `fugaro creds set bitbucket-token--<name>`
// on installations whose deployed service already reads the family — which is
// every installation on that release — with `fugaro update` no remedy for them.
// docs/release.md's ("Before you tag") list carries that reading.
const bitbucketTokenSince = "0.24.0"

// keyCredentialSince is the first fugaro release whose credentials service
// reads the bundle's key-credential family (config.CredentialSecret,
// config.CredentialBySecret, D1670 of docs/model-crafts, MC23): the entries
// credential-<name>-key, each holding one declared credential's key — the
// service-served key credentials that are NOT a model provider's
// (`<name> --type anthropic`, KS11), offered to a craft's calls at the tier of
// a paid API key exactly as the project's own Anthropic key is. It is the
// family's own entry of the same kind as providerEntrySince above, and a
// constant of its own
// for the reason that entry's comment gives: the loader refuses the WHOLE
// document for a key it does not know, so the release a document is readable by
// is decided by the newest entry it holds and not by one release for the
// document.
//
// `fugaro creds set` is the bundle's only writer, so the guard is at that write
// too (creds.go's refuseAnEntryTheServiceCannotRead, which judges the release
// that SERVES the document rather than the installation's pin). It is the
// guard's third entry and not a second writer: a PROVIDER key type has been
// refused at that write (D1670 reversed by D2975) and its key is written into
// repoCredentialSince's family instead, so the entries of THIS family are the
// credentials that are not a provider's key and no write of one adds an entry.
//
// It names 0.26.0, the release this work ships in, and it is the first constant
// of this file whose reader has never been in a released image: MC22's
// declaration and MC23's halves are both newer than the `v0.25.0` tag, so the
// release before this one serves a bundle without the family and cannot read a
// document that holds it. That is what makes 0.26.0 the answer and not 0.25.0 —
// a constant naming a released version would clear the write that halts that
// version's service. The test that holds providerEntrySince and
// bitbucketTokenSince to a release at or below docs/release-streams.yaml's
// `current` cannot be written in that form here — no release at or below that
// `current` (the 0.25.0 tag) reads the family — so the value is verified against
// the tag actually cut, as slotSince's and modelGradesSince's bullets record;
// TestKeyCredentialSinceIsNotAheadOfTheReleaseThatShipsIt holds the same bound
// one release looser while the family is unreleased (never above the stream's
// own release or the next one), which becomes the siblings' assertion itself
// from 0.26.0 on, and TestKeyCredentialSinceHasAReleaseBullet holds the
// checklist's bullet.
//
// The direction the siblings' tests protect holds from 0.26.0 on, and it is the
// one to watch at the next release: a value ABOVE the tag that shipped the
// family refuses `fugaro creds set credential-<name>-key` on installations whose
// deployed service already reads it, with `fugaro update` no remedy for them.
// docs/release.md's ("Before you tag") list carries that reading.
const keyCredentialSince = "0.26.0"

// repoCredentialSince is the first fugaro release whose credentials service
// reads the bundle's repository-credential family (credsvc.RepoCredentialPrefix,
// credsvc.RepoCredentialKey, C1 of docs/keys-through-service): the entries
// repo-credential--<slug>--<credential>, one per (repository, provider
// credential) pair, each holding the provider key and the two routing facts the
// service attaches when it forwards a call (credsvc's providerFacts). It is a
// fourth entry of the same kind as providerEntrySince above and a constant of
// its own for the reason that entry's comment gives: the loader refuses the
// WHOLE document for a key it does not know, so the release a document is
// readable by is decided by the newest entry it holds.
//
// The guard is no longer one write's: the family has THREE writers (F27) — the
// key credential's own `fugaro creds set credential-<name>-key`, `fugaro
// accounts add --type openrouter`, and `fugaro secrets set` of a model
// provider's own secret, at repository scope and project-wide — and all three
// go through refuseAnEntryTheServiceCannotRead before the value is read
// (creds.go's providerKeyBundleWrite).
//
// It names 0.27.0, the release this work ships in, and it is the second
// constant of this file whose reader has never been in a released image: C1's
// wire and KS1's loader are newer than the `v0.26.1` tag, so the release before
// this one serves a bundle without the family and cannot read a document that
// holds it. The direction the siblings' tests protect holds from 0.27.0 on: a
// value ABOVE the tag that shipped the family refuses every provider-key write
// on installations whose deployed service already reads it, with `fugaro
// update` no remedy for them. docs/release.md's ("Before you tag") list carries
// that reading, and TestRepoCredentialSinceHasAReleaseBullet holds its bullet.
const repoCredentialSince = "0.27.0"

// compressionForTest, for tests only, stands in for the resolved
// agent.compression of the configuration a launch reads. It is the CLI's
// counterpart of the runner's Deps.CompressionForTest: config.Validate
// refuses agent.compression while the key is reserved (the plan's P11), so a
// committed fugaro.yaml cannot carry it and no flag sets it, and a test that
// means to exercise the launch-time gate has to stand the resolution up
// itself. Empty (the default, and every real binary) means no test is
// running. Nothing a repository or a launcher controls reaches it: it is not
// read from any file, environment variable or flag.
var compressionForTest string

// compressionRequested reports whether the run this launch is about turns
// context compression on: one half of what the launch's compressionSince gate
// is judged on (the task's own CompressionOff is the other, since a follow-up
// and a retry inherit it) and what --no-compression decides against. known is
// whether the launcher read the configuration at all: on is false both when
// the file was read and leaves compression off and when there is no file to
// read, and the two are not the same thing to the launch — the first is a
// --no-compression with nothing to turn off, the second one the launch cannot
// honour at all (finishLaunch).
//
// The configuration is read as rigorLaunchSources reads it -- at the ref, out
// of this checkout's object database, so a launch is judged on the file the
// run checks out rather than on the launcher's working tree, which the run
// never reads -- with the checkout's own document standing in when the ref
// cannot be read. A file the launcher cannot read at all is never gated on the
// key: the run's own bootstrap, which reads the file this launcher could not,
// is what refuses the key then. agent.compression is repository-scope and no
// project layer or profile may set it (docs/layered-config/spec.md §5), so
// the resolved value is this file's own.
func compressionRequested(ctx context.Context, env *cloudEnv, spec *task.Spec) (on, known bool) {
	if compressionForTest != "" {
		return true, true
	}
	cfg := launchFileConfig(ctx, env, spec)
	if cfg == nil {
		return false, false
	}
	return cfg.Agent.Compression != "", true
}

// securitySwitchSubject and securitySwitchKnows are that pair for the request's
// other home, the project layer's always_level_3: the layer's own key, which no
// repository writes and only the layer's operator can remove.

// diagnoseSubject and diagnoseKnows are this gate's two names in the family's
// sentence: what is refused (the cloud diagnosis the tier was about to launch)
// and what its job image has to know (the step the recipe it runs holds). The
// refusal carries no alt: the tier has no other way out to offer — the step is
// what a diagnosis is, and the evidence-only path a refused tier leaves is the
// decline's own sentence (troubleshootDeclineCloud), not this gate's.

// releaseOf is ref's release version, through baseRefReleaseRE (a release
// base image of one of config.Bases, <host and path>/fugaro-<kind>:<X.Y.Z>,
// with an optional digest), and whether it matched at all: a dev build, a
// hand-pushed image or one --image-source mirrored without a release tag
// does not, and is never judged, only warned about.
func releaseOf(ref string) (string, bool) {
	m := baseRefReleaseRE.FindStringSubmatch(ref)
	if m == nil {
		return "", false
	}
	return m[2], true
}

// sharedImageOf is the lock's image that repository's job points at, and
// whether the lock holds one: the entry naming both, since a repository may
// be on one shared image per workflow.
func sharedImageOf(lock *imagecheck.Lock, repo, job string) (imagecheck.LockedImage, bool) {
	for _, key := range slices.Sorted(maps.Keys(lock.Images)) {
		img := lock.Images[key]
		if img.Jobs[repo] == job && slices.Contains(img.Repositories, repo) {
			return img, true
		}
	}
	return imagecheck.LockedImage{}, false
}

// reviewLevelsAsk is what a launch asks of its job image's runner about
// review levels, in the terms the refusal names, and "" when it asks nothing
// at all — a launch every release runs identically.
//
// The resolved levels (config.ResolveLevels, L3.1) are the half the flags
// cannot carry: a level 3 the mode's own row or the owner's floor turns on,
// and a first-line step the run has to insert in a recipe that lacks one
// (O7), both reach a run with no task field and no configuration key. A
// runner that predates reviewLevelsSince runs neither, silently, so the task
// field alone would let both through.
//
// The second half is the blocks only a runner that acts on levels reads: the
// task's review_levels (L1.1) and the merged configuration's agent.levels
// (L1.3), each named by the level keys it writes. A block that writes nothing
// says nothing (config.writesLevel), and a level that merely runs as it
// always has is not one of these: the model a level resolves to with no
// per-level key is agent.models' own, which every release reads.
//
// The owner's floor (D722, G1) is the third, and it is read from the
// owner-only policy node by a runner at reviewLevelsSince or later alone.
//
// recipeUnknown is whether the launcher could not read the recipe the task
// names, which leaves the insertion question unanswerable rather than
// answered: config.ResolveLevels carries no recipe then and reports Inserted
// false, and a first-line step the run's real recipe turns out to lack would
// be inserted by a runner at reviewLevelsSince and dropped in silence by one
// before it. The conservative direction is the one every other gate here
// takes for a file it cannot read — ask, and let the refusal name the image
// to refresh — and it costs a refusal only on an image older than the
// release whose runner acts on levels.
func reviewLevelsAsk(levels config.Levels, task *config.ReviewLevels, cfg *config.Config, floor []policy.Level, recipeUnknown bool) string {
	var asks []string
	if len(floor) > 0 {
		asks = append(asks, "the owner's review-level floor")
	}
	if levels.L3.On {
		asks = append(asks, "review level 3 (its adversarial step)")
	}
	switch {
	case levels.L1.Inserted:
		asks = append(asks, "review level 1 (a first-line step the run inserts)")
	case levels.L1.On && recipeUnknown:
		asks = append(asks, "review level 1 (a first-line step the run inserts unless its recipe carries one, and this checkout has not got that file)")
	}
	if s := levelsBlockAsk("the task's review_levels", task); s != "" {
		asks = append(asks, s)
	}
	if cfg != nil {
		if s := levelsBlockAsk("fugaro.yaml's agent.levels", &cfg.Agent.Levels); s != "" {
			asks = append(asks, s)
		}
	}
	return strings.Join(asks, " and ")
}

// levelsBlockAsk names the level keys one block writes ("the task's
// review_levels (l1.none, l2.model)"), and "" for a block that writes none:
// an absent block and one whose levels are all nil say nothing about any
// level, the same reading config.writesLevel gives them. A level's block is
// named by its first key alone, because what the refusal is about is the
// level, not the list.
func levelsBlockAsk(name string, l *config.ReviewLevels) string {
	if l == nil {
		return ""
	}
	var keys []string
	for _, lv := range []struct {
		name string
		s    *config.LevelSetting
	}{{"l1", l.L1}, {"l2", l.L2}, {"l3", l.L3}} {
		switch {
		case lv.s == nil:
		case lv.s.Off:
			keys = append(keys, lv.name+".none")
		case lv.s.Model != "":
			keys = append(keys, lv.name+".model")
		case lv.s.Effort != "":
			keys = append(keys, lv.name+".effort")
		case lv.s.Focus != "":
			keys = append(keys, lv.name+".focus")
		}
	}
	if len(keys) == 0 {
		return ""
	}
	return name + " (" + strings.Join(keys, ", ") + ")"
}

// launchReviewLevelsAsk is reviewLevelsAsk for the launch about to be made:
// the run's levels resolved the way the run resolves them (config.ResolveLevels,
// the call L4.2's bootstrap makes), from the file the run will read, the mode
// it resolves and the owner's floor. The second result is that resolution's
// own refusal: L3.2 refuses the launch on it, before the task is written, so a
// configuration the run's bootstrap would refuse (L1 = L2, a level a layer
// turns off under the owner's floor, an effort a provider route would drop)
// costs no job and leaves nothing in the bucket.
//
// A policy node the launcher cannot read is one the launch's own policy gate
// refuses (launchPolicyGates), and inventing a floor off it would refuse a
// launch that works: that read fails towards asking nothing. The file's own
// absence does not — it is not a file the run's bootstrap refuses, it is a
// launch made from outside the repository's checkout — and the configuration
// this reads is launchLevelsConfig's, which resolves over the project layer the
// task carries when there is no file to read, rather than reading none.
//
// The mode is the launcher's approximation of the run's: the ref's file with
// the flag raised over it, as noteRigorRequest reads it, since the
// authoritative resolution is the runner's at bootstrap. The recipe is the
// one this launcher can read (launchRecipeForLevels), and recipeUnknown says
// the one thing that read could not settle: whether that recipe writes a
// first-line step of its own. This resolution reads CatalogDefault as false,
// which decides level 1's default on a recipe this launcher has in hand alone;
// the crafts read below takes the run's own answer (launchCatalogDefault),
// because the crafts are judged by the run's write and not by this resolution.
//
// The run's own request for the strongest review is part of this resolution
// exactly as it is part of the run's (securityRequestSources, the runner's
// securityForcedLevels, SC10/D1517): it forces review level 3, and the levels'
// own off-switch for that level is cleared rather than allowed to defeat it
// (securityRequestRaiseOnly). Mirroring it is what keeps this gate the run's
// own answer.
//
// A mode: review recipe is the one run the force cannot hold — the level has
// no step to run in — and the launch tolerates it exactly as the run does
// (the runner's securityForcedLevels): the force is dropped, the levels
// resolve as they would without the request, and a warning names the request
// and the reason. Refusing here instead would be the tolerance's opposite:
// `fugaro review` resolves review-only (reviewOnlyRecipe) and every launch of
// it comes through this gate, so a project whose layer sets always_level_3
// would refuse every review of every repository of it — including the project
// owner's own, with no flag that lifts it — and the same would go for
// `run --pr --recipe review-only` and for a recipe picked by --recipe pick.
// A request that costs a launch is worse than one a launch cannot honour.
//
// The resolution itself is launchReviewLevels', beside this one, which a
// planner reads the levels of the same run through (api.go's
// Cloud.ReviewLevels): a reviewer arm outside the core decides which model to
// run by what the run will run, and an answer resolved a second way there
// would be that planner's reading of these rules rather than the run's own.
func launchReviewLevelsAsk(ctx context.Context, env *cloudEnv, spec *task.Spec, cfg *config.Config, rcp *recipe.Recipe, recipeUnknown bool, warn io.Writer) (string, error) {
	res := launchResolve(ctx, env, spec, cfg, rcp, warn)
	levels, floor, raised, err := res.levels, res.floor, res.raised, res.err
	if err != nil {
		// Nothing is asked of the image and no task is written: the launch is
		// the resolution's to refuse, and a refusal carries no levels to read
		// an ask off (config.ResolveLevels answers with the zero Levels).
		// Refusing here rather than leaving it to the run's bootstrap is what
		// G2 means by "never launches", and the alternative is a job paid for
		// a run whose first act is to refuse the task it was given.
		if raised {
			// The refusal is config's own (a level a layer turns off under the
			// floor, a model the allow-list does not name): what this adds is
			// that the request is why the level was resolved at all, so a
			// reader is not left looking for a floor nobody set.
			subject, _ := securityRequestNames(securityRequestSources(spec, cfg))
			return "", userErr("the run's request for the strongest review (%s) turns review level 3 on, and its review levels do not resolve: %v", subject, err)
		}
		return "", userErr("%v", err)
	}
	if res.craftErr != nil {
		return "", res.craftErr
	}
	return reviewLevelsAsk(levels, spec.ReviewLevels, cfg, floor, recipeUnknown), nil
}

// launchResolution is launchReviewLevels' answer plus the verdict of the model
// half's checks on the crafts the run reads, which only the launch gate acts
// on: a planner asking what the run will run is not a launch to refuse.
type launchResolution struct {
	levels   config.Levels
	floor    []policy.Level
	raised   bool
	err      error
	craftErr error
}

func launchReviewLevels(ctx context.Context, env *cloudEnv, spec *task.Spec, cfg *config.Config, rcp *recipe.Recipe, warn io.Writer) (config.Levels, []policy.Level, bool, error) {
	r := launchResolve(ctx, env, spec, cfg, rcp, warn)
	return r.levels, r.floor, r.raised, r.err
}

// launchResolve is that resolution alone, so the gate and a planner that
// has to know what the run it is planning will run ask one call the same
// question: the levels themselves, the floor they resolved under (the
// published policy's, before any force below), whether the run's request for
// the strongest review is what raised review level 3, and the resolution's own
// refusal. The last of the three is what the gate words its refusal with: only
// a level the request raised may be reported as refused because of it.
//
// A cloud with no project config (CloudOverBucket) has no database to read a
// policy node from and no provider table: it resolves with no floor and no
// providers rather than reaching for the config it does not have.
func launchResolve(ctx context.Context, env *cloudEnv, spec *task.Spec, cfg *config.Config, rcp *recipe.Recipe, warn io.Writer) launchResolution {
	rigorCfg := cfg.RigorConfig()
	req := spec.RigorRequest(spec.Paths)
	mode := rigor.Resolve(rigorCfg, req).Level
	var floor []policy.Level
	// The node is read once for both halves of the model's own gates: its
	// floor, and the crafts it carries, which are the project layer's answer to
	// the model half (internal/runner's craftLayers reads the same node for the
	// run, so the two cannot disagree about which model a craft runs).
	var node *projectpolicy.Policy
	var foundNode bool
	var providers map[string]config.ModelProvider
	if lc := env.lc; lc != nil {
		providers = lc.Providers
		if p, found, err := env.policy.read(ctx, lc); err == nil && found && p != nil {
			node, foundNode = p, true
			// The same two rows the run's own resolution reads: a request that
			// takes the run off the axis leaves the floor of the mode the layers
			// resolved in force beside hotfix's (D8, LF5), and a note resolved
			// against one row would say the launch's levels differ from the run's.
			floor = policy.FloorFor(p.ReviewFloor, mode, rigor.LayersRigor(rigorCfg, req, ""))
		}
	}
	fromTask, fromSwitch := securityRequestSources(spec, cfg)
	if (fromTask || fromSwitch) && rcp != nil && rcp.Mode == recipe.ModeReview {
		subject, _ := securityRequestNames(fromTask, fromSwitch)
		fmt.Fprintf(warn, "warning: the run asks for the strongest review (%s) and its recipe %s is mode: review, which allows exactly one review step and nothing else: review level 3 has no step to run in, so the launch resolves the levels the run would have resolved without it\n", subject, rcp.Name)
		fromTask, fromSwitch = false, false
	}
	// The crafts the run will resolve (MC12's write, MC13's rung): the same two
	// layers internal/runner's craftLayers hands the run — the agent block this
	// launch resolved, where the file at the ref and the project layer file's
	// defaults both arrive, and the published node — so a craft model the run
	// would be refused for is refused here, before a task is written.
	cr := craftsOf(launchCraftLayers(cfg, node, foundNode))
	claimed := providers
	if _, c, _ := layerRoutes(env.lc, cfg.Layer, spec.Repo); c != nil {
		claimed = c
	}
	in := config.LevelInputs{
		Config: cfg, Mode: mode, Floor: floor, Task: spec.ReviewLevels, Recipe: rcp, Providers: providers,
		CraftModels: cr.models,
	}
	// The crafts the run reads, asked before the levels are resolved because the
	// run's own write happens before it resolves them (MC12's write, applyCrafts)
	// and because this is the run's answer, not the one the resolution below
	// gives: the resolution reads the crafts' models (CraftModels) so that its
	// refusals name the craft key that wrote a model, and what the run reads is
	// the set of slots its own write fills.
	read := launchCraftsRead(cr, launchCraftWrites(cfg, cr, in, launchCatalogDefault(spec)))
	if fromTask || fromSwitch {
		// Cloned: ReviewFloor hands out the policy's own slice, and appending
		// to it would write the forced level into the merged policy.
		in.Floor = append(slices.Clone(floor), policy.LevelL3)
		in.Config, in.Task = securityRequestRaiseOnly(cfg, spec.ReviewLevels)
	}
	levels, _, err := config.ResolveLevels(in)
	var craftErr error
	if err == nil {
		// The model half's own checks (MC14, D1665): the allow-list, the route, the
		// price and the access, each at the key of the document that wrote the
		// craft's model. It is the verdict `fugaro validate` prints, from the same
		// function, and the one the run's bootstrap reaches through the slots MC12
		// writes — so a configuration that cannot be served stops the launch here,
		// where the task is not yet written and no job is paid for.
		//
		// The crafts judged are the ones this run reads (launchCraftsRead), not
		// every craft the layers resolve: the sentence below says the run refuses
		// the same configuration, and a craft whose level the run's own layers left
		// off reaches no slot at all, so the run neither runs it nor refuses it.
		//
		// The documents the access half is judged against are the installation's own
		// (env.lc's credentials, pools and accounts) and not the node's, which is
		// where the crafts were resolved from: they are the owner's writes (F12,
		// D1628) and the node is that config published, so a name the node carries
		// is a name this config holds — and this is the read slipCredentialNames
		// makes for the same half, for the same reason.
		if ps := craftModelProblems(cfg, env.lc, spec.Repo, claimed, launchFileSubject, read); len(ps) > 0 {
			lines := make([]string, 0, len(ps))
			for _, p := range ps {
				lines = append(lines, p.String())
			}
			craftErr = userErr("the crafts this run would resolve cannot be served: %s; the run this launch would start refuses the same configuration at bootstrap, so the launch is refused before any execution exists",
				strings.Join(lines, "; "))
		}
	}
	return launchResolution{levels: levels, floor: floor, raised: fromTask || fromSwitch, err: err, craftErr: craftErr}
}

// launchCraftsRead is the crafts whose model the run this launch resolved
// really reads, out of every craft the layers resolve, and the answer is the
// run's own write (MC12, internal/runner/craftmodel.go's applyCrafts): written
// is the set of crafts launchCraftWrites performed below.
//
// The coder's model goes into agent.models.coder and the senior review's into
// agent.models.reviewer whatever the levels are, and the first-line review's
// and the security review's go into their own level's slot alone: applyCrafts
// writes those two only where the level runs and wrote no model of its own
// (F14 — a craft decides a level's model, never whether it runs), and a craft
// written nowhere the run looks is a craft the run charges nothing for and
// refuses nothing for. Judging one at a launch would refuse a launch the run
// serves, with a sentence saying the run refuses the same configuration, and
// the way out would be editing a key the refused run never reads.
//
// The set is the write's own answer rather than a second copy of the rule: the
// level 1 switch is read off the coder's model
// (config.Agent.FirstLineOn, agent.first_line_review: auto), so a craft can turn
// a level on, and a launch resolving the levels off the models the file's own
// slots name answers that switch differently from the run whose slots the
// crafts' models were written into before it resolved them
// (TestLaunchTakesTheCraftsTheRunsBootstrapResolves).
func launchCraftsRead(cr craftResolution, written map[string]bool) []config.CraftModel {
	out := make([]config.CraftModel, 0, len(cr.crafts))
	for _, c := range cr.crafts {
		if written[c.Craft] {
			out = append(out, c)
		}
	}
	return out
}

// launchCraftWrites is the crafts the run this launch resolved writes into a
// slot: MC12's write, performed on a copy of the launch's own merged
// configuration through the functions the run's bootstrap performs it with
// (runner.WriteCraftRoles and runner.WriteCraftLevels), over the same inputs its
// own resolution is given.
//
// It is a copy for two reasons: the launch's own configuration is what every
// gate below judges, and the write allocates a level's block and writes a model
// into one a layer left empty — through the shared block pointers, either would
// land in the launch's.
//
// The role write goes first because level 1's answer is read off the roles
// (WriteCraftRoles), and the levels are asked whether they run on the
// configuration as it stands then, exactly as the run asks them
// (CraftLevelsRunning, which is applyCrafts' own call).
//
// in is the resolution's own inputs with the crafts' models in it: the role and
// level writes do not read CraftModels, and the level answer this needs is the
// one the run takes before it resolves the levels — the resolution below is the
// launch's, with the task's forced levels in it, and the run's write precedes
// every forcing (internal/runner's resolveLevels).
func launchCraftWrites(cfg *config.Config, cr craftResolution, in config.LevelInputs, derived bool) map[string]bool {
	run := *cfg
	run.Agent.Levels = launchLevelsCopy(cfg.Agent.Levels)
	written := runner.WriteCraftRoles(&run, cr.eff, in.Recipe)
	in.Config, in.CatalogDefault = &run, derived
	for name := range runner.WriteCraftLevels(&run, cr.eff, runner.CraftLevelsRunning(in)) {
		written[name] = true
	}
	return written
}

// launchLevelsCopy clones the three level blocks, nil for a level no layer
// wrote: a craft's write is a write into a block, and the blocks of the
// configuration a launch holds are shared with the copy launchCraftWrites hands
// the run's own functions.
func launchLevelsCopy(lv config.ReviewLevels) config.ReviewLevels {
	return config.ReviewLevels{
		L1: launchLevelCopy(lv.L1),
		L2: launchLevelCopy(lv.L2),
		L3: launchLevelCopy(lv.L3),
	}
}

func launchLevelCopy(b *config.LevelSetting) *config.LevelSetting {
	if b == nil {
		return nil
	}
	c := *b
	return &c
}

// launchCatalogDefault is whether the recipe the run will follow is the
// catalog's own `default`, the one whose first_line step runs only when
// agent.first_line_review turns it on (config.LevelInputs.CatalogDefault): the
// run's own r.derived read off the task, since the launcher carries every recipe
// it resolved (recipes_resolve.go's taskRecipeEmbedding) and a task that carries
// none names nothing else — launchRecipeOf's own answer for the recipe of a
// launch, which reads absent-and-not-chosen as this default.
func launchCatalogDefault(spec *task.Spec) bool {
	if spec.Recipe == nil {
		return true
	}
	return spec.Recipe.Name == recipe.DefaultName && spec.Recipe.Source == string(recipe.SourceCatalog)
}

// launchCraftLayers are the layers a launch resolves the crafts' models over:
// internal/runner's craftLayers, which is the answer the run itself resolves —
// the agent block this launch read, where the file at the ref and the project
// layer file's defaults both arrive, and the published node, which carries the
// project's own crafts, credentials and pools (craftNodeKeyPrefix). That
// function is unexported, since it answers a run's own configuration, so the two
// are kept in step by hand, as craft ls's own three layers are.
//
// A node the launcher could not read is no project layer: the launch then
// resolves what the file and the installation's config alone say, and a craft
// model the node would have named is left to the run's own bootstrap — which
// reads the node and refuses there — rather than invented here. The
// installation's own config is not among these layers because a run has none:
// the job carries what the owner published.
func launchCraftLayers(cfg *config.Config, node *projectpolicy.Policy, found bool) []craft.Layer {
	layers := []craft.Layer{{Name: craft.SourceRepo, Crafts: cfg.Agent.Crafts}}
	if !found || node == nil {
		return layers
	}
	l := craft.Layer{Name: craft.SourceProject, KeyPrefix: craftNodeKeyPrefix,
		Credentials: node.CraftCredentials, Pools: node.CraftPools}
	if node.Crafts != nil {
		l.Crafts = *node.Crafts
	}
	return append(layers, l)
}

// launchLevelsConfig is the configuration the launch's review-level gates read:
// the file the run will check out, resolved over the layer that applies to it
// (launchFileConfig), and — where no file can be read at all, because the
// launcher stands outside the repository's checkout and this run's ref is not
// in one either — the project layer the task carries itself (launchLayerConfig).
//
// One function for both readers is the point: the levels ask
// (launchReviewLevelsAsk) and the gate on a level whose model is the literal
// none (checkNoneModelImage, checkCloneNoneModelImage) judge the same text, and
// in this state the task's layer is all of it — the layer's own agent.levels
// block, and a level in it a runner older than noneModelSince resolves as a
// model ID rather than skipping. A gate reading launchFileConfig alone sees
// nothing there and runs the level the layer switched off.
func launchLevelsConfig(ctx context.Context, env *cloudEnv, spec *task.Spec) *config.Config {
	if cfg := launchFileConfig(ctx, env, spec); cfg != nil {
		return cfg
	}
	return launchLayerConfig(spec)
}

// launchLayerConfig is the configuration a launch from outside the
// repository's checkout resolves: the project layer the task carries
// (spec.ProjectLayer, embedProjectLayer), resolved over a fugaro.yaml that
// is nothing but the anchoring that layer applies to — its own project and
// gcp_project, which is the whole of what the file the launcher could not
// read contributes here. Nothing settles whether that layer really applies
// to the run (the file that would say so is the one that could not be read),
// and the reading taken is the conservative one: a layer the run turns out
// not to use can only make this gate ask for an image that acts on levels,
// where a layer the run does use and this gate ignored is a level the run
// drops in silence.
//
// A layer that does not parse leaves the empty configuration: embedProjectLayer
// parsed the layer before storing it, so that does not happen for a task this
// launcher wrote, and a layer that will not read back is a run's own problem to
// refuse, not a skew this gate names.
//
// A layer that parses but does not resolve over the anchor is kept all the same,
// as a configuration carrying the layer alone. The anchor is what fails there,
// not the layer: it is a stand-in for a file this launcher could not read, it
// carries no workflow and no profile:, and a layer that names no
// default_profile of its own has nothing to resolve over it ("workflows: must
// define at least one workflow, or name a profile with profile:"). The layer is
// still text the run reads — the file at the ref resolves it once the run has
// one — so the gates that read it off the text see it (SetsLevelsNoneModel),
// where an empty configuration reads as a layer that says nothing and runs the
// level the layer switched off in silence.
func launchLayerConfig(spec *task.Spec) *config.Config {
	if spec.ProjectLayer == nil {
		return &config.Config{}
	}
	l, ps := config.ParseProjectLayer([]byte(spec.ProjectLayer.YAML), config.LayerAnchor{})
	if len(ps) > 0 {
		return &config.Config{}
	}
	anchor := []byte(fmt.Sprintf("version: 1\nproject: %s\ngcp_project: %s\n", l.Project, l.GCPProject))
	if c, _, ps := config.Resolve(anchor, l); len(ps) == 0 {
		return c
	}
	return &config.Config{Layer: l}
}

// launchRecipeForLevels is the recipe launchReviewLevelsAsk judges the levels
// on, and whether that read could not settle it.
//
// A project or catalog recipe is not a gap here: the launcher embeds its text
// in the task when it resolves the name (taskRecipeEmbedding), so the task's
// own bytes are the recipe the run will get — the same bytes the runner reads
// out of task.json. The task's text comes first for that reason; a repository
// recipe carries its name alone (the runner reads the file at the ref), so
// this checkout's copy is the second read (repoRecipeForGate, the same one
// recipeForLaunch and the recipe gates make).
//
// Unknown — the second result — is a repository recipe whose file this
// checkout has not got (a directory that is not the repository's, a file
// that lives only at the ref, an unreadable one), and a task whose embedded
// text does not parse, which is a launch the runner's bootstrap refuses. The
// steps of a recipe nobody read are unknown, not absent, and the L1 ask says
// so rather than reading Inserted false as "no first-line step".
func launchRecipeForLevels(ctx context.Context, spec *task.Spec) (*recipe.Recipe, bool) {
	if spec.Recipe == nil {
		// The runner chooses, and only the catalog's own default can come
		// out of that with no text in the task — the recipe this launcher
		// would have embedded had it resolved a name itself. Its file is
		// known here, and it writes a first_line step.
		return nil, false
	}
	if r := embeddedRecipeOf(spec); r != nil {
		return r, false
	}
	if r := repoRecipeForGate(ctx, spec); r != nil {
		return r, false
	}
	return nil, true
}

// noneModelSources reports, for the launch's noneModelSince gate, whether the
// configuration the run will read names a level's model none: the repository's
// fugaro.yaml (fromRepo) or the project layer it resolves over (fromLayer).
// The configuration is launchLevelsConfig's, so a launch from outside the
// repository's checkout — no file read at all — is asked of the layer the task
// carries, which is the same layer that stands in for the levels ask above it.
// Both are read off the text rather than off the resolved agent.levels, which
// the fold leaves without the literal (Config.RepoLevelsNoneModelSet,
// ProjectLayer.SetsLevelsNoneModel).
//
// The task's own review_levels is not one of the sources: the launcher writes
// it, and it writes the level folded into `none: true` (LevelSetting.validate),
// so no runner ever reads the spelling there.
func noneModelSources(cfg *config.Config) (fromRepo, fromLayer bool) {
	if cfg == nil {
		return false, false
	}
	return cfg.RepoLevelsNoneModelSet, cfg.Layer.SetsLevelsNoneModel()
}

// stopFractionSources reports, for the launch's stopFractionSince gate, whether
// the configuration the run will read writes the key: the repository's
// fugaro.yaml (fromRepo) or the project layer it resolves over (fromLayer,
// which the task's own layer stands in for when the launcher can read no file:
// launchLevelsConfig).
//
// The layer's half is SetsStopFraction and not SetsDefault, which answers false
// for a key written as null: an older runner's KnownFields decoder refuses the
// key whatever it holds, so a layer writing it null is a layer every repository
// of the project dies at bootstrap on, and a gate reading the resolved value
// would deploy it.
func stopFractionSources(cfg *config.Config) (fromRepo, fromLayer bool) {
	if cfg == nil {
		return false, false
	}
	return cfg.RepoStopFractionSet, cfg.Layer.SetsStopFraction()
}

// workflowABNames is the workflows of the configuration the run will read that
// write an ab: block, sorted, and the whole of what the three gates below judge.
//
// Every one of them is named and not only the workflow the task selects:
// fugaro.yaml is decoded whole, so a sibling workflow's ab: block is exactly as
// fatal to an older runner as the selected one's — the file that fails to decode
// is the whole file, and the job dies before it reads which workflow it runs.
//
// It reads the key being written and not the block it holds: the text's own
// answer (Config.RepoWorkflowABSet, setsWorkflowAB) is what a runner older than
// workflowABSince refuses, and an explicit null (`ab:`, which decodes to no
// block at all) is one line to that decoder — the reason setsSecurity is a
// presence read for security:. The decoded block is the second half of the
// union, and not a second question: a configuration this process built in
// memory rather than parsed (launchLayerConfig's empty one, a caller's own) has
// no text to read, and the block it carries is the only answer there is.
func workflowABNames(cfg *config.Config) []string {
	if cfg == nil {
		return nil
	}
	wrote := map[string]bool{}
	for _, name := range cfg.RepoWorkflowABSet {
		wrote[name] = true
	}
	for name, wf := range cfg.Workflows {
		if wf.AB != nil {
			wrote[name] = true
		}
	}
	if len(wrote) == 0 {
		return nil
	}
	names := make([]string, 0, len(wrote))
	for name := range wrote {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

// triageSources reports, for the launch's triageSince gate, whether the
// configuration the run will read writes the key: the repository's own
// fugaro.yaml and nothing else (Config.RepoTriageSet). There is no layer to
// ask, unlike stopFractionSources' second half — config.Scopes gives
// agent.triage InRepo alone, so a project layer writing it never reaches a
// resolution at all.
func triageSources(cfg *config.Config) bool {
	return cfg != nil && cfg.RepoTriageSet
}

// reviewAgainstTaskSources reports, for the launch's reviewSpecSince gate,
// whether the configuration the run will read writes the key: the repository's
// own fugaro.yaml and nothing else (Config.RepoReviewAgainstTaskSet). There is
// no layer to ask, for triageSources' reason — config.Scopes gives
// agent.review_against_task InRepo alone, so a project layer writing it never
// reaches a resolution at all. The owner's published policy node is the other
// home of the answer (policy.Layer.ReviewAgainstTask) and is not judged here:
// it is not a key any file of this repository's decodes, so an older runner
// does not refuse it at bootstrap.
func reviewAgainstTaskSources(cfg *config.Config) bool {
	return cfg != nil && cfg.RepoReviewAgainstTaskSet
}

// workspaceBeatSources reports, for the launch's workspaceBeatSince gate,
// whether the configuration the run will read writes the key: the
// repository's fugaro.yaml (fromRepo) or the project layer it resolves over
// (fromLayer, which the task's own layer stands in for when the launcher can
// read no file: launchLevelsConfig).
//
// The layer's half is SetsWorkspaceBeat and not SetsDefault, which answers
// false for a key written as null: an older runner's KnownFields decoder
// refuses the key whatever it holds, so a layer writing it null is a layer
// every repository of the project dies at bootstrap on, and a gate reading the
// resolved value would deploy it.
func workspaceBeatSources(cfg *config.Config) (fromRepo, fromLayer bool) {
	if cfg == nil {
		return false, false
	}
	return cfg.RepoWorkspaceBeatSet, cfg.Layer.SetsWorkspaceBeat()
}

// followUpAsk reports whether spec carries the fields followUpSince gates: a
// task filed for a run's deferrals. Either field is enough — the older runner
// refuses the spec on the first key it does not know — and the two are written
// together, so the check reads as the one intention it is.
func followUpAsk(spec *task.Spec) bool {
	return spec.FollowUpOf != nil || spec.Debt
}

// checkReviewAdmission is the review launch's other half, and the half no job
// image can show: a review container mounts no credential of its own, so its
// account comes from the installation's credentials service, and the service
// admits the review job's own caller only where its own release carries the
// class (reviewAdmissionSince). The two halves of a review launch are then
// judged from two different places — the job's build record for the variant,
// the installation for the service — and this is the one the flip of
// reviewJobAdmitted made load-bearing: while the constant was false no launch
// reached the service, and a launch that reaches one too old for the class
// starts, bills and dies on its 401.
//
// The judge is the installation's own record of its service rather than any
// image of the job's: installationServiceRelease, whose comment says why that
// record and no other one — the launcher cannot ask the service anything (D143,
// reviewJobAdmitted's comment), the local config carries the service's URL and
// no release, and the installation's tfvars are what `fugaro update` writes on
// every installation, whatever kind of images that run happened to handle. An
// installation that states no release for its service — no workdir for this
// project, no tfvars, no credentials_service block, or a reference an operator
// wrote by hand — is warned about and admitted: what cannot be read is not a
// refusal, the rule every gate here takes for an image it cannot judge.
//
// This gate is reached by `fugaro review` and not by every spelling of a
// review: `fugaro run --pr N --recipe review-only` builds the same task with no
// mode on it (reviewSpec writes none, and only runReviewLaunch sets one), so it
// enters no `mode: review` block and launches the repository's ordinary coding
// job, whose container carries an account of its own and asks the service for
// no review class. That spelling is the refusal's way out, and it needs no gate
// of this one's.
func checkReviewAdmission(lc *localcfg.Config, warn io.Writer) error {
	if lc == nil {
		return nil
	}
	rel, image, ok := installationServiceRelease(lc)
	if !ok {
		fmt.Fprintf(warn, "warning: %s, so the release the installation's credentials service was deployed from is not known; whether that service admits the review job's own caller is not checked\n", installationServiceUnknown)
		return nil
	}
	if !imagePredates(rel, reviewAdmissionSince) {
		return nil
	}
	return userErr("a review runs on the review-only job, which mounts no credential of its own: its account comes from the installation's credentials service, and a service admits the review job's own caller only from fugaro %s on, the release whose service reads the review class out of FUGARO_REVIEW_JOB_ACCOUNTS. This installation's service is %s — image %s, the pin this installation's own fugaro update wrote — so the run would fetch its account from a service that refuses it and die inside the job it had already paid for. Run fugaro update: that is the whole upgrade, and the command that resolves this release's service image and applies it, beside the review-only job variant. This launch is refused rather than started until that update has run; until then, review the pull request in the run's own job with fugaro run --pr N --recipe %s, which starts the repository's ordinary coding job — that container carries its own account, so its review asks the service for no class at all",
		reviewAdmissionSince, rel, pluginwire.Printable(image), reviewOnlyRecipe)
}

// installationServiceUnknown is what the warning above names when the
// installation states nothing this gate can read as a release: it is one
// sentence per outcome, and this one is shared by every reason, because the
// reason is a fact about a file on this machine rather than something the
// reader can act on differently.
const installationServiceUnknown = "this installation's terraform.tfvars.json names no credentials service image, or names one whose reference carries no release version"

// installationServiceRelease is the release the installation's credentials
// service image names, read from the installation root's terraform.tfvars.json,
// with the image itself for the refusal to print. ok is false when the
// installation states no release there, which is "not known" rather than "old":
// no workdir for this project on this machine, no tfvars in it, no
// credentials_service block, no image, or a reference an operator wrote by hand
// (a digest with no release in it, or one resolved from another registry).
//
// It is the update's DESIRED state and not the applied one: the document is
// written as the stage plans, and the apply that carries it out comes after, so
// a run whose apply the owner declined or which failed at the apply leaves the
// pin ahead of the deployed service and this gate admits a launch the service
// still refuses. That is the direction it can be wrong in, and the other one is
// worse: refusing an installation whose record this machine does not hold — a
// second machine, a config copied to someone else's — is a refusal on a launch
// that works, with a remedy the reader cannot carry out.
func installationServiceRelease(lc *localcfg.Config) (rel, image string, ok bool) {
	image, ok = installationServiceImageOf(lc)
	if !ok {
		return "", "", false
	}
	rel = infra.CredentialsServiceImageRelease(image)
	return rel, image, rel != ""
}

// installationServiceImageOf is the record itself: the credentials service
// image the installation's terraform.tfvars.json names, whether or not the
// reference carries a release. It is what tells "no pin at all" — an
// installation whose workdir this machine does not hold, or one that names no
// service — from a pin this reader cannot read, which are two different
// answers for a caller deciding whether anything is coming: the review gate
// warns about both (installationServiceRelease), while the bundle write
// refuses the second (creds.go's bundleReaderRelease), because an image whose
// release cannot be shown is a service that may not be able to read the
// document.
func installationServiceImageOf(lc *localcfg.Config) (image string, ok bool) {
	dir, err := infra.InstallationWorkdir(os.Getenv, lc.GCPProject)
	if err != nil {
		return "", false
	}
	vars, err := infra.ReadWorkdirVars(dir, "installation")
	if err != nil {
		return "", false
	}
	image, ok, err = infra.CredentialsServiceImageOf(vars)
	if err != nil {
		return "", false
	}
	return image, ok
}

// rigorLaunchSources reports, for the launch's rigorSince gate, whether the
// configuration the run will read writes the key: the repository's fugaro.yaml
// (fromRepo) or the project layer it resolves over (fromLayer).
//
// The file is read as cascadeLaunchRefusal reads it — at the ref, out of this
// checkout's object database, so a launch is judged on the file the run checks
// out rather than on the launcher's working tree, which the run never reads —
// with the checkout's own document standing in when the ref cannot be read (no
// checkout here, or a ref that does not resolve), the fallback the auth read
// has always had. The layer is the one that file resolves over: ResolveConfig
// applies a layer only to a file that names its project and GCP project, so a
// file that cannot be read is a run that reads no defaults.rigor either, and
// such a launch is not gated — its bootstrap, which reads the file this
// launcher could not, is what refuses the key then.
func rigorLaunchSources(ctx context.Context, env *cloudEnv, spec *task.Spec) (fromRepo, fromLayer bool) {
	cfg := launchFileConfig(ctx, env, spec)
	if cfg == nil {
		return false, false
	}
	return cfg.RepoRigorSet, cfg.Layer.SetsRigor()
}

// launchFileConfig is the configuration a launch reads the file the run will
// check out for — the config-key image gates (rigorLaunchSources,
// governanceLaunchSources), compressionRequested, and launchLevelsConfig,
// which resolves the task's own layer over it when this answers nil: from
// cascadeRefConfig, with the launcher's own checkout standing in when the ref
// cannot be read.
func launchFileConfig(ctx context.Context, env *cloudEnv, spec *task.Spec) *config.Config {
	cfg := cascadeRefConfig(ctx, env, spec)
	if cfg == nil {
		cfg = checkoutConfig(ctx, spec.Repo)
	}
	return cfg
}

// rigorSpellingLaunchSources reports, for the launch's rigorSpellingSince gate,
// whether the configuration the run will read writes either spelling: the
// repository's own file (fromRepoLevel, fromRepoScalar) or the project layer it
// resolves over (fromLayer). The file is read as rigorLaunchSources reads it —
// at the ref, out of this checkout's object database, with the checkout's own
// document standing in when the ref cannot be read — and the layer is the one
// that file resolves over, so a file that cannot be read here is a launch whose
// bootstrap, which reads the file this launcher could not, refuses the spelling
// then.
func rigorSpellingLaunchSources(ctx context.Context, env *cloudEnv, spec *task.Spec) (fromRepoLevel, fromRepoScalar, fromLayer bool) {
	cfg := launchFileConfig(ctx, env, spec)
	if cfg == nil {
		return false, false, false
	}
	return cfg.RepoRigorLevelSet, cfg.RepoRigorScalarSet, cfg.Layer.SetsRigorLevel()
}

// rigorMembersLayerSet reports whether the project layer the configuration
// resolves over writes either key, at any value: SetsRigorMembers' question,
// and its reason — `members:` with nothing under it and `repos: {}` are lines
// an older runner's decoder refuses just as a populated one is, and the parsed
// rule cannot tell the two apart. The configuration is launchFileConfig's, so
// the launch gates fire where the sibling gates' do: from a checkout of the
// repository, where the layer the run will read can be read here at all
// (checkoutConfig, or the ref's file resolved over the layer the task carries,
// cascadeRefConfig). Outside one it is nil and nothing is gated, which is the
// shape rigorSpellingSince and jobsSince have: there only fugaro update --repo
// checks.
func rigorMembersLayerSet(cfg *config.Config) bool {
	return cfg != nil && cfg.Layer.SetsRigorMembers()
}

// planningLaunchSources reports, for the launch's planningSince gate, whether
// the configuration the run will read writes the key: the repository's
// fugaro.yaml (fromRepo) or the project layer it resolves over (fromLayer),
// read the way rigorLaunchSources reads them.
func planningLaunchSources(ctx context.Context, env *cloudEnv, spec *task.Spec) (fromRepo, fromLayer bool) {
	cfg := launchFileConfig(ctx, env, spec)
	if cfg == nil {
		return false, false
	}
	return cfg.RepoPlanningSet, cfg.Layer.SetsPlanning()
}

// jobsLayerSet reports whether the project layer the configuration resolves
// over writes jobs:, at any value: SetsJobs' question, and its reason — an
// empty block (`jobs:`) is a line an older runner's decoder refuses just as a
// populated one is, and Jobs' zero value cannot tell the two apart. The
// configuration is launchFileConfig's, so the launch gates fire where the
// sibling gates' do: from a checkout of the repository, where the layer the run
// will read can be read here at all (checkoutConfig, or the ref's file resolved
// over the layer the task carries, cascadeRefConfig). Outside one it is nil and
// nothing is gated, which is the shape governanceSince and rigorSince have:
// there only fugaro update --repo checks.
func jobsLayerSet(cfg *config.Config) bool {
	return cfg != nil && cfg.Layer.SetsJobs()
}

// modelGradesLaunchSources reports, for the launch's modelGradesSince gate,
// whether the configuration the run will read writes the key: the project layer
// it resolves over (fromLayer, SetsModelGrades), read the way
// planningLaunchSources reads it. It is the key being written and not the value
// it holds: an older runner's decoder refuses defaults.model_grades whatever it
// says — an empty mapping and two full grades are one line to it — so judging
// the grades would launch the first to die at bootstrap on a run already paid
// for.
func modelGradesLaunchSources(ctx context.Context, env *cloudEnv, spec *task.Spec) (fromLayer bool) {
	cfg := launchFileConfig(ctx, env, spec)
	if cfg == nil {
		return false
	}
	return cfg.Layer.SetsModelGrades()
}

// taskGradeAsk reports, for the gates' messages, which of the two fields the
// task carries: the subject ("" for a task that carries neither, which no gate
// ever refuses) and what the job image's runner has to know. The two travel
// apart — a grade rides any task, while an importance rides the follow-up block
// alone — so a refusal names the field the person wrote rather than both.
func taskGradeAsk(spec *task.Spec) (subject, knows string) {
	grade := spec.ModelGrade != ""
	importance := spec.FollowUpOf != nil && spec.FollowUpOf.Importance != ""
	switch {
	case grade && importance:
		return "a task carrying a model grade and a follow-up importance", "a task's model_grade and follow_up_of.importance"
	case importance:
		return "a task carrying a follow-up importance", "a task's follow_up_of.importance"
	case grade:
		return "a task carrying a model grade", "a task's model_grade"
	}
	return "", ""
}

// visionLaunchSources reports, for the launch's visionSince gate, whether the
// configuration the run will read writes the key: the repository's fugaro.yaml
// (fromRepo, RepoVisionSet) or the project layer it resolves over (fromLayer,
// SetsVision), the two homes config.Scopes gives the key, read the way
// stopFractionSources reads agent.review_stop_fraction's. Both are the key
// being written and not the model it names: an older runner's decoder refuses
// the key whatever it says — a null leaf, a blank string and a model ID are one
// line to it.
//
// The layer's half is SetsVision and not SetsDefault, which answers false for a
// key written as null: an older runner's KnownFields decoder refuses the key
// whatever it holds, so a layer writing `models: { vision: }` is a layer every
// repository of the project dies at bootstrap on, and a gate reading the
// resolved value would launch those runs.
func visionLaunchSources(cfg *config.Config) (fromRepo, fromLayer bool) {
	if cfg == nil {
		return false, false
	}
	return cfg.RepoVisionSet, cfg.Layer.SetsVision()
}

// mergeJudgeCraftLaunchSources reports, for the launch's mergeJudgeSince gate
// on the judge's craft, whether the configuration the run will read writes
// agent.crafts.merge-judge: the repository's fugaro.yaml
// (RepoMergeJudgeCraftSet) or the project layer it resolves over
// (SetsMergeJudgeCraft), the two homes config.Scopes gives agent.crafts, read
// the way visionLaunchSources reads the vision slot's.
//
// It is the merge judge's craft key and not the crafts block: the other four
// crafts are 0.24.0's, so a runner older than mergeJudgeSince decodes them, and
// it is this one field that its KnownFields decoder refuses ("field merge-judge
// not found in type config.Crafts"). Both files are read for the reason
// visionLaunchSources reads both: an older runner refuses the key in either,
// and the layer's is the one that reaches every repository of the project.
func mergeJudgeCraftLaunchSources(cfg *config.Config) (fromRepo, fromLayer bool) {
	if cfg == nil {
		return false, false
	}
	return cfg.RepoMergeJudgeCraftSet, cfg.Layer.SetsMergeJudgeCraft()
}

// securityLaunchSources reports, for the launch's securitySince gate, whether
// the configuration the run will read writes the key: the repository's
// fugaro.yaml (fromRepo, RepoSecuritySet) or the project layer it resolves over
// (fromLayer, the layer's top-level security: block), read the way
// rigorLaunchSources reads them.
//
// The key is the question and not the rows it holds: a runner older than
// securitySince decodes the file with KnownFields and refuses the key whatever
// it holds, so an empty block (`security: {}`) and a full list are the same line
// to it, and judging the rows would launch the first to die at bootstrap on a
// run already paid for.
//
// The configuration is launchFileConfig's, so the launch gates fire where the
// sibling gates' do: from a checkout of the repository, where the file the run
// will read can be read here at all (checkoutConfig, or the ref's file resolved
// over the layer the task carries, cascadeRefConfig). Outside one it is nil and
// nothing is gated, which is the shape rigorSince's gates have: there only
// fugaro update --repo checks, and the run's own bootstrap is what meets the
// key then.
func securityLaunchSources(ctx context.Context, env *cloudEnv, spec *task.Spec) (fromRepo, fromLayer bool) {
	cfg := launchFileConfig(ctx, env, spec)
	if cfg == nil {
		return false, false
	}
	return cfg.RepoSecuritySet, cfg.Layer.SetsSecurity()
}

// governanceLaunchSources reports, for the launch's governanceSince gate,
// whether the configuration the run will read writes the key: the
// repository's fugaro.yaml (fromRepo) or the project layer it resolves over
// (fromLayer), read the way rigorLaunchSources reads them.
func governanceLaunchSources(ctx context.Context, env *cloudEnv, spec *task.Spec) (fromRepo, fromLayer bool) {
	cfg := launchFileConfig(ctx, env, spec)
	if cfg == nil {
		return false, false
	}
	return cfg.RepoGovernanceSet, cfg.Layer.SetsGovernance()
}

// liftRefusalKnows and emptyRigorKnows are this gate's two names in the
// family's sentence (checkImageSince): what the job image's runner has to know
// for each of the two triggers. Both refusals are the reader's and carry no
// alt: the fix is the image, which fugaro update rebuilds, and the file's own
// sentence is the release-A note the launch has already printed.

// emptyRigorBlock reports whether the default branch's file writes a rigor: key
// that leaves the repository nothing of its own: the empty block (`rigor: {}`),
// the explicit null (`rigor:`), and a block whose every member is a lifted key
// (`rigor: {default: hotfix}`, whose level the drop takes and leaves `rigor: {}`
// standing where the block was) are one file after the drop — the key standing
// with nothing under it. That is the file release B refuses (XB1, XB3): an empty
// block stops being the repository's opt-in (rigor.Config.Configured, which
// release B stops reading RepoBlock for), and the key's standing presence is
// what both the refusal and the migration read (RepoRigorSet, setsRigor). An
// older image goes on: it takes `rigor: {}` and the all-lifted block as the
// repository's own opt-in, and runs the file of a null, which decodes to no
// block at all.
//
// It is the one trigger here that writes no lifted key, which is why
// LiftedKeyNotes cannot see it: it is a block and not a key, and the block is
// read from the configuration a run would carry (RepoRigorSet, RepoRigor, the
// pair the resolver sets from the file the drop left) rather than from the
// bytes, so the answer is the one the two readers of the block give.
func emptyRigorBlock(cfg *config.Config) bool {
	if cfg == nil || !cfg.RepoRigorSet {
		return false
	}
	return cfg.RepoRigor == nil || (cfg.RepoRigor.Default == "" && len(cfg.RepoRigor.Areas) == 0)
}

// deadGradeModelPath is one of L13's two dead keys (DK2, R11): a repository's
// own model_grades.<grade>.model, which the project owns — the ladder's grades
// are a model choice of the project's (G3, D2039), and a file's entry is
// dropped and named where it is written. The two are lifted keys
// (config.LiftedKeys) and the only model_grades entries on that list: a grade's
// `.access` is model-credentials-routing's, retired and still honoured until
// that plan's own release 2 (R11), so the model is named here and the subtree
// is not: a `.access` row added to the lift one day would be that plan's to
// refuse, not this one's.
func deadGradeModelPath(path string) bool {
	return strings.HasPrefix(path, "model_grades.") && strings.HasSuffix(path, ".model")
}

// defaultBranchRecipes is what the checkout's default branch holds under
// .fugaro/recipes/, as repository paths, and whether that could be read at all:
// known is false for a checkout with no default branch and for a git read that
// failed, which is not the same answer as a folder that is not there.
//
// It is the default branch's read and not the task's ref's (R16): the
// release-A launcher resolves a repository's recipe as the project's copy
// (PR1, PR2, D3303) whatever the ref it launches, and the migration that
// publishes those copies is the default branch's own (`fugaro update`), so a
// repository whose default branch still holds a folder is a repository whose
// next run resolves another recipe — or none.
//
// A symbolic link at the directory itself is listed as .fugaro/recipes, which is
// a folder this repository holds as much as a tree is.
func defaultBranchRecipes(ctx context.Context, root string) (paths []string, known bool) {
	if root == "" {
		return nil, false
	}
	ref := defaultBranchRef(ctx, root)
	if ref == "" {
		return nil, false
	}
	out, err := gitCmd(ctx, root, "ls-tree", "-r", "-z", "--name-only", ref, "--", recipe.RepoDir).Output()
	if err != nil {
		return nil, false
	}
	for _, p := range strings.Split(string(out), "\x00") {
		if p == recipe.RepoDir || strings.HasPrefix(p, recipe.RepoDir+"/") {
			paths = append(paths, p)
		}
	}
	return paths, true
}

// launchFileSubject is what a launch's own model messages call the file the
// policy merge reads (policy.SourceDefaultBranch): the fugaro.yaml at the ref
// the run checks out, which is the document a run of it resolves and not the
// launcher's working tree — the distinction cascadeRefConfig exists for. A
// message saying "this file" would name the checkout the person typed the
// command in, which is a document the run never reads.
const launchFileSubject = "the fugaro.yaml at the ref"

// embeddedRecipeOf is the recipe spec.Recipe's exact YAML parses to, or nil
// when there is none to parse: a repository-sourced recipe carries only its
// name (the runner re-reads the file at the ref), and a bare agent.recipe
// name is not resolved here either. A repository recipe is judged from the
// launcher's own read of its file (repoRecipeForGate); a bare agent.recipe
// name still gets the plain recipesSince gate, unless the task carries a
// report run's manifest, which is a gate of its own whatever the recipe's
// source (recipeSinceFor); whether that one uses a 0.7.0 construct is for the
// run itself to find out, the same way an older runner already refuses an
// unknown key.
func embeddedRecipeOf(spec *task.Spec) *recipe.Recipe {
	if spec.Recipe == nil || spec.Recipe.YAML == "" {
		return nil
	}
	r, ps := recipe.Parse([]byte(spec.Recipe.YAML))
	if len(ps) > 0 {
		return nil
	}
	return r
}

// repoRecipeForGate is a repository-sourced task's recipe, read from this
// checkout the way recipeForLaunch reads it — the working tree, the
// launcher's own approximation of the ref the runner checks out. Only
// recipeSinceFor's adversarial and level-roles arms read it: those are the
// constructs whose gates the task's own fields cannot carry (see
// recipeSinceFor). nil for
// every other launch, and for one whose file cannot be read here, which keeps
// the plain recipesSince it always had; the runner's own parse refusal is the
// backstop there, exactly as it is for a name this launcher cannot resolve at
// all.
func repoRecipeForGate(ctx context.Context, spec *task.Spec) *recipe.Recipe {
	if spec.Recipe == nil || spec.Recipe.YAML != "" {
		return nil
	}
	return repoRecipeFrom(spec, checkoutRoot(ctx, spec.Repo))
}

// reviewAdmissionSince is the first fugaro release whose credentials service
// admits the review job's own caller, which is E7's second half and the half
// an INSTALLATION carries rather than a binary: reviewJobAdmitted says this
// launcher has the class compiled in, and this says which release's service
// answers it. The service reads its review class out of
// FUGARO_REVIEW_JOB_ACCOUNTS (CSRW1, PR #1932) and the installation module
// renders that variable (CSRW2, PR #1934), so an installation whose service
// predates this release refuses the review job's account — the launch starts,
// pays for the container and dies on the service's answer, which is the one
// failure a launch refusal exists to keep in front of the spend.
//
// The judge is the installation's own record of that service: the installation
// root's terraform.tfvars.json, whose credentials_service.image is the image
// `fugaro update` pinned (installationServiceRelease). It is the one record of
// it there is — the launcher can ask the service nothing (no admin route to its
// configuration, D143, and its admission decision is invisible without a call
// that mints a credential, reviewJobAdmitted's comment), and localcfg's
// CredentialsService holds the service's URL and no version. It is also a
// record every update writes: the pin is resolved and applied on every
// installation, whether the service is being deployed or one already deployed
// is moved onto this release's image (init_stages.go's moveCredentialsImage),
// where `base_images.base` moves only in an update that handles that base kind
// at all — outside a checkout with no --base and no catalog build,
// imagesStage.kinds names none, and a gate on the base image would then refuse
// an installation an update has already converged. docs/release.md's ("Before
// you tag") list verifies the number against the release whose service admits
// the class.
const reviewAdmissionSince = "0.21.0"

// securityRequestSubject is what the securityRequestSince gate calls the task
// field it judges: the task's own, not the flag's, as the title's and the plan
// task's are — a --retry carries no --security (taskFlags) and still carries
// the field whoever launched that run wrote.
const securityRequestSubject = "the task's security request (--security, kept by --retry)"

// securityRequestKnows names what the job image's runner has to know for that
// gate's message.
const securityRequestKnows = "the security field of the task it runs"

// securityRequestSources reports which homes of the run's request for the
// strongest review this launch carries: the task's own security field
// (securityRequestSubject), and the project layer's always_level_3
// (securitySwitchSubject), which the run resolves at bootstrap too (the
// runner's securityRequested). Both are judged from the configuration the run
// will read — launchLevelsConfig, the same text the levels gate resolves — so a
// launch and the run it starts agree on whether the request is on.
func securityRequestSources(spec *task.Spec, cfg *config.Config) (fromTask, fromSwitch bool) {
	return spec.Security, cfg != nil && cfg.Layer != nil && cfg.Layer.Security != nil && cfg.Layer.Security.AlwaysLevel3
}

// securityRequestNames is the subject and the "knows" of the gate's message for
// the homes the launch carries, joined as securitySubject joins the two halves
// of the security: block.
func securityRequestNames(fromTask, fromSwitch bool) (subject, knows string) {
	switch {
	case fromTask && fromSwitch:
		return securityRequestSubject + " and " + securitySwitchSubject,
			securityRequestKnows + " and " + securitySwitchKnows
	case fromSwitch:
		return securitySwitchSubject, securitySwitchKnows
	}
	return securityRequestSubject, securityRequestKnows
}

// securityRequestRaiseOnly is the configuration and the task block with review
// level 3's own off-switch cleared: the launcher's half of the rule the runner
// applies to the same request (internal/runner/plan.go's
// forcedLevelsAreRaiseOnly). The request only turns the level on (D1517), so a
// layer that wrote `l3: none` does not defeat it, and a launcher that resolved
// the switch as written would refuse a launch the run it starts runs anyway —
// D722's refusal of a floored level a layer turned off, raised where the run
// honours the request instead.
func securityRequestRaiseOnly(cfg *config.Config, task *config.ReviewLevels) (*config.Config, *config.ReviewLevels) {
	clear := func(l *config.LevelSetting) *config.LevelSetting {
		if l == nil || (!l.Off && l.Model != config.NoneModel) {
			return l
		}
		out := *l
		out.Off = false
		if out.Model == config.NoneModel {
			out.Model = ""
		}
		return &out
	}
	cfgOut := *cfg
	cfgOut.Agent.Levels.L3 = clear(cfgOut.Agent.Levels.L3)
	if task == nil {
		return &cfgOut, nil
	}
	block := *task
	block.L3 = clear(block.L3)
	return &cfgOut, &block
}

// securitySwitchSubject and securitySwitchKnows are that pair for the request's
// other home, the project layer's always_level_3: the layer's own key, which no
// repository writes and only the layer's operator can remove.
const (
	securitySwitchSubject = "the project layer's security.always_level_3"
	securitySwitchKnows   = "the project layer's security.always_level_3 switch"
)

// gitAuthorLauncher reports whether the file opted this launch into
// git.author: the value that makes a run record the launcher's own identity.
func gitAuthorLauncher(cfg *config.Config) bool {
	return cfg != nil && cfg.Git.Author == config.GitAuthorLauncher
}

// cloneSince names the release whose runner reads FUGARO_CHECKOUT and makes
// a blobless clone at start (plan Task 17): 0.7.5, built and tagged, so it
// is a verified fact the way recipesSince/layeredSince/namedTokensSince above
// are. checkCloneImageSince below gates it unconditionally, whether or not
// the workflow also uses a recipe or a project layer: nothing else here
// checks that base_images.base is actually this recent (fugaro-base could
// first be published from an older release, or --image-source could mirror
// one).
const cloneSince = "0.7.5"

// refuseClonesNotShipped refuses, before any cloud effect, deploying or
// moving a checkout: clone workflow's job while cloneShipped is false (0.7.0
// safety fix round 2): checkCloneImageSince's launch-time refusal alone
// leaves a gap it cannot close — a plain `fugaro run --repo X --workflow W`
// launched from outside the checkout, or from a stale checkout whose local
// fugaro.yaml no longer says clone, decides only from the DEPLOYED job
// (run.go's checkoutConfig reads the checkout, not the job), so it never
// reaches that gate at all; if the deployed job happens to be a clone job,
// the run fails at bootstrap instead. Making it impossible for a clone job
// to exist while cloneShipped is false closes that gap at the source:
// fugaro update --repo's planRepo calls this before its Apply, and fugaro
// image refresh's refreshCloneJobs calls it before moving any job, each
// naming only the clone workflow(s) it was about to act on — a baked
// sibling in the same repository is unaffected and unmentioned. cmd names
// the command refusing (for the message alone); verb is what it was about
// to do ("deploy", "move"). A nil names, or cloneShipped true, is a no-op —
// and cloneShipped has been true since 0.9.0 shipped the flip, so every
// call is one today: the two call sites, the refusal and its wording stay
// for the flip-back the constant's comment describes, and this is the
// function that PR would make live again.
func refuseClonesNotShipped(repo, cmd, verb string, names []string) error {
	if cloneShipped || len(names) == 0 {
		return nil
	}
	return userErr("%s refuses to %s %s workflow %s: checkout: clone's own runner side is not released yet "+
		"(generic-tool plan Task 17 has not shipped), so no release can run its job yet. Use checkout: baked "+
		"instead to run it today; checkout: clone starts working at fugaro %s.",
		cmd, verb, repo, strings.Join(names, ", "), cloneSince)
}

// layeredSince is the first fugaro release whose runner reads a task's
// project layer and fugaro.yaml's profile keys, and whose base image's
// fugaro renders with --layer-bucket; an older one refuses all of them.
// docs/release.md ("Before you tag") has the checklist verify it.
const layeredSince = "0.6.0"

// launchCatalogEntry is the project image catalog entry the job this launch
// starts runs, and whether it runs one at all. A launched job on a project that
// serves the repository with a catalog entry runs the entry's image, not the
// repository's own derived one, so the entry's build record is the one that
// says which base image the job runs FROM (jobImageBaseRef).
func launchCatalogEntry(ctx context.Context, env *cloudEnv, slug string, spec *task.Spec) (config.Entry, bool) {
	entry, ok, _, err := deployedCatalogEntry(ctx, env, slug, spec)
	if err != nil || !ok {
		return config.Entry{}, false
	}
	return entry, true
}

// proxySince is the first fugaro release whose runner serves a repository's
// Bitbucket access through the run's own loopback forwarder and the
// installation's credentials service (B1.7, the plan's S1; D495): such a run's
// job holds no Bitbucket token at all (G1 — the flip takes the mount off it),
// so its git environment is rewritten to the forwarder and the credential it
// pushes with is the service's. A runner older than this release knows none of
// that, so it would start on a job that has no token and no forwarder and die
// at bootstrap over a repository it cannot even clone. `fugaro update` reads
// it before it flips the proxy on (bitbucketProxyFlip), so a binary older than
// the release that carries the forwarder turns nothing on.
//
// It names 0.22.0, the CLI minor after the 0.21.0 tag. docs/release.md's
// Before-you-tag list verifies it against the release actually cut, as it does
// for the other *Since constants.
const proxySince = "0.22.0"
