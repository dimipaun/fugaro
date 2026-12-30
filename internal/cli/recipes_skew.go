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
	"github.com/dimipaun/fugaro/internal/engine"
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
// on the installation's own release base image. It is what makes
// refuseClonesNotShipped return nil, so fugaro update and fugaro image
// refresh deploy and move a checkout: clone workflow's job the way they do
// any other.
//
// Nothing here should ever flip it back: 0.9.0 ships checkout: clone, and a
// later release that had to un-ship it would be a different decision, made
// in its own PR with the check's failure as its evidence.
const cloneShipped = true

// policySince is the first fugaro release whose launcher and runner read the
// project's policy (the release phase 1 of the project-centric model ships
// in, R4). Like cloneSince and unlike the policy's own integer `version` or
// the rules marker's RulesVersion, it is a *release*, and it is bumped by the
// release that ships the model and by nothing else: docs/release.md's ("Before
// you tag") checklist verifies it equals that release, the same way it does for
// layeredSince.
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

// catalogShipped is true: a released runner reads a route's require_zdr and
// price_policy, so a job whose FUGARO_MODEL_PROVIDERS value carries either
// key can be run by one. It was flipped after 0.7.5 was tagged rather than in
// that release, and the two things the flip makes inert are stated here:
//   - the "no fugaro release reads those route keys yet" refusal no longer
//     fires, and a route that sets either key deploys;
//   - the key really is deployable end to end: fugaro update carries the
//     value into the job's FUGARO_MODEL_PROVIDERS.
//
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
// The guard is no longer one write's: a provider key has three writers (F27) —
// the key credential's own `fugaro creds set credential-<name>-key`, `fugaro
// accounts add --type openrouter`, and `fugaro secrets set` of a model
// provider's own secret — and every one of them goes through
// refuseAnEntryTheServiceCannotRead before the value is read (creds.go's
// providerKeyBundleWrite). This constant is the reader of the ONE door that
// still sets C1's entry, `fugaro secrets set` with `--repo` (D3672), and of any
// document that already holds an entry of the family, whichever credential the
// write is about; the three project-wide writes set the project's ONE entry
// instead and are judged by projectProviderEntrySince below.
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

// projectProviderEntrySince is the first fugaro release whose credentials
// service reads the bundle's PROJECT provider entry family
// (credsvc.ProjectProviderPrefix, credsvc.ProjectProviderKey, D3671): the entry
// provider-key--<provider>, one per provider for the whole project, serving
// every repository the published policy admits (D3670) and overridden by a
// repository's own entry where its value differs (D3672). It is a fifth entry
// of the same kind as providerEntrySince, bitbucketTokenSince, keyCredentialSince
// and repoCredentialSince above, and a constant of its own for the reason their
// comments give: the loader refuses the WHOLE document for a key it does not
// know, so the release a document is readable by is decided by the newest entry
// it holds. PK1 added the family to the loader; an old service refuses a
// document holding it whole.
//
// The guard sits in the ONE write the project-wide writers share
// (providerKeyBundleWrite, F27): `fugaro creds set credential-<name>-key`,
// `fugaro accounts add --type openrouter` and `fugaro secrets set` of a model
// provider's own secret at project scope each refuse when the release that
// SERVES the bundle predates this constant, with nothing written.
//
// It names 0.34.0, the release this work ships in, and that release is not
// tagged yet: verify the constant against the tag actually cut, the way
// keyCredentialSince's and repoCredentialSince's bullets record, and move it if
// the family lands in another release. A release must not raise it: a value
// above the tag that shipped the family refuses the project-wide writes on
// installations whose deployed service already reads it, with `fugaro update` no
// remedy for them.
const projectProviderEntrySince = "0.34.0"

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
// context compression on: what the task's own CompressionOff carries (a
// follow-up and a retry inherit it) and what --no-compression decides against.
// known is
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
func launchReviewLevelsAsk(ctx context.Context, env *cloudEnv, spec *task.Spec, cfg *config.Config, rcp *recipe.Recipe, recipeUnknown bool, warn io.Writer, engineAsked bool) (string, error) {
	res := launchResolve(ctx, env, spec, cfg, rcp, warn, engineAsked)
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
	// lineup is the engine's models, which the run's grant must cover (D4136).
	lineup config.Crafts
	// listed is every model a list of the resolved crafts names, by craft and
	// before the engine: the grant covers the published node's lists (D5335).
	listed map[string][]string
	// roles is every model of the coder and the merge judge this run calls: no
	// review level names one, so the grant reads them here. selector is the test
	// selector's, apart because the run goes on without it. Both are empty where
	// the node publishes no table: the service then reads no grant's sources.
	roles    []string
	selector string
}

func launchReviewLevels(ctx context.Context, env *cloudEnv, spec *task.Spec, cfg *config.Config, rcp *recipe.Recipe, warn io.Writer, engineAsked bool) (config.Levels, []policy.Level, bool, error) {
	r := launchResolve(ctx, env, spec, cfg, rcp, warn, engineAsked)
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
func launchResolve(ctx context.Context, env *cloudEnv, spec *task.Spec, cfg *config.Config, rcp *recipe.Recipe, warn io.Writer, engineAsked bool) launchResolution {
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
	var readErr error
	if lc := env.lc; lc != nil {
		providers = lc.Providers
		p, found, err := env.policy.read(ctx, lc)
		readErr = err
		if err == nil && found && p != nil {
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
	// The engine (docs/engines/spec.md, D4124): the name this task carries —
	// --engine, or the one a --pr follow-up kept — resolved against the
	// published node's catalog with the same engine.Resolve the run reaches
	// (T3, T5), and its lineup written over the crafts before the checks below
	// read them, so a launch judges the models the run will use (D4136). A name
	// the catalog does not hold is refused here, before anything is written.
	name, lineup, engineErr := launchEngine(node, foundNode, spec, engineAsked)
	// An unread node holds no catalog: the engine is not unpublished, the read failed.
	if spec.Engine != "" && readErr != nil {
		engineErr = policyReadErr(readErr)
	}
	if engineErr != nil {
		return launchResolution{craftErr: engineErr, raised: fromTask || fromSwitch, floor: floor}
	}
	listed := map[string][]string{}
	for _, cn := range config.CraftNames {
		listed[cn] = cr.eff[cn].Models.IDs()
	}
	launchEngineCrafts(&cr, name, lineup, engineNodeCatalog(node, foundNode))
	claimed := providers
	if _, c, _ := layerRoutes(env.lc, cfg.Layer, spec.Repo); c != nil {
		claimed = c
	}
	in := config.LevelInputs{
		Config: cfg, Mode: mode, Floor: floor, Task: spec.ReviewLevels, Recipe: rcp, Providers: providers,
		CraftModels: cr.models,
	}
	// The senior review runs a listed model the first-line review does not, as
	// the run chooses it. cr.models is the map in already holds. No later rewrite
	// is asked about: the run leaves out what one moves level 1 onto, and a list
	// has another model to run.
	split := in
	split.CatalogDefault = launchCatalogDefault(spec)
	again, left := runner.SeniorReviewLeft(split, cr.eff, lineup, nil)
	for _, cn := range again {
		e := cr.eff[cn]
		e.Model, cr.models[cn] = left[0], left[0]
		cr.eff[cn] = e
	}
	// The crafts the run reads, asked before the levels are resolved because the
	// run's own write happens before it resolves them (MC12's write, applyCrafts)
	// and because this is the run's answer, not the one the resolution below
	// gives: the resolution reads the crafts' models (CraftModels) so that its
	// refusals name the craft key that wrote a model, and what the run reads is
	// the set of slots its own write fills.
	written := launchCraftWrites(cfg, cr, in, launchCatalogDefault(spec), lineup)
	// The selector's own model, which the run holds in a field as it does the judge's.
	if _, w, err := cfg.SelectWorkflow(spec.Workflow); err == nil && w.TestSelection != nil && runner.CraftSelectorModel(cr.eff) != "" {
		written[config.CraftTestSelector] = true
	}
	read := launchCraftsRead(cr, written)
	var roles []string
	var selector string
	if foundNode && node.ModelRouting != nil {
		roles = launchRoleModels(cfg, rcp, providers, read)
		if written[config.CraftTestSelector] && (rcp == nil || rcp.Mode == recipe.ModeImplement) {
			selector = cr.eff[config.CraftTestSelector].Model
		}
	}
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
		// function, and in its allow-list, route and price halves the one the run's
		// bootstrap reaches through the slots MC12 writes — so a configuration that
		// cannot be served stops the launch here, where the task is not yet written
		// and no job is paid for.
		//
		// The crafts judged are the ones this run reads (launchCraftsRead), not
		// every craft the layers resolve: the launch refuses only what the run
		// reads, and a craft whose level the run's own layers left off reaches no slot at all, so
		// the run neither runs it nor refuses it.
		//
		// The documents the access half is judged against are the installation's own
		// (env.lc's credentials, pools and accounts) and not the node's, which is
		// where the crafts were resolved from: they are the owner's writes (F12,
		// D1628) and the node is that config published, so a name the node carries
		// is a name this config holds — and this is the read slipCredentialNames
		// makes for the same half, for the same reason.
		ps := craftModelProblems(cfg, env.lc, spec.Repo, claimed, launchFileSubject, read)
		// F23's rule at the launch (D1637): a craft the run reads whose access
		// names a pool is admitted only if every member serves the model the
		// craft runs, the check the run's own bootstrap makes
		// (internal/runner's checkPoolModels). It is judged here, and not only
		// at the run, because an engine's model — or a craft's — that no member
		// of the pool can serve is a run that would spend its first stages and
		// then stop, after the job was paid for.
		ps = append(ps, launchPoolModelProblems(cfg, env.lc, claimed, read)...)
		if len(ps) > 0 {
			lines := make([]string, 0, len(ps))
			for _, p := range ps {
				lines = append(lines, p.String())
			}
			craftErr = userErr("the crafts this run would resolve cannot be served: %s; the launch is refused before any execution exists",
				strings.Join(lines, "; "))
		}
	}
	return launchResolution{levels: levels, floor: floor, raised: fromTask || fromSwitch, err: err, craftErr: craftErr, lineup: lineup, listed: listed, roles: roles, selector: selector}
}

// launchRoleModels is the coder's and the judge's models of read that the run
// calls. A review, a diagnosis and a judge with a model of its own have no coder
// stage: the coder's model is then called only as a provider coder's background
// model.
func launchRoleModels(cfg *config.Config, rcp *recipe.Recipe, providers map[string]config.ModelProvider, read []config.CraftModel) []string {
	noCoder := rcp != nil && (rcp.Mode == recipe.ModeReview || recipe.UsesDiagnose(rcp)) ||
		slices.ContainsFunc(read, func(c config.CraftModel) bool { return c.Craft == config.CraftMergeJudge })
	var models []string
	for _, c := range read {
		switch c.Craft {
		case config.CraftMergeJudge:
		case config.CraftCoder:
			agent := cfg.Agent
			agent.Models.Coder = c.Model
			if noCoder && config.EffectiveBackground(agent, providers) != c.Model {
				continue
			}
		default:
			continue
		}
		models = append(models, c.Model)
	}
	return models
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
// serves, with a sentence claiming the run refuses it too, and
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
func launchCraftWrites(cfg *config.Config, cr craftResolution, in config.LevelInputs, derived bool, lineup config.Crafts) map[string]bool {
	run := *cfg
	run.Agent.Levels = launchLevelsCopy(cfg.Agent.Levels)
	written := runner.WriteCraftRoles(&run, cr.eff, in.Recipe)
	in.Config, in.CatalogDefault = &run, derived
	// The judge's model has no config slot: the run holds it in a field of its
	// own, so the launch marks the craft read by the run's own answer.
	if runner.CraftJudgeModel(cr.eff, in.Recipe) != "" {
		written[config.CraftMergeJudge] = true
	}
	running := runner.CraftLevelsRunning(in)
	for name := range runner.WriteCraftLevels(&run, cr.eff, running) {
		written[name] = true
	}
	// The engine's own level write (D4136): a lineup's level crafts go into the
	// running levels only, and they overwrite a level's own model rather than
	// giving way to it. WriteCraftLevels cannot be that write — it skips a
	// level a layer already gave a model — so the engine's crafts are placed
	// here, and the set the run reads carries them: the check below judges the
	// engine's models exactly where the run will use them.
	for cn, level := range launchEngineLevels {
		if lineup.Of(cn).Model == "" || !running[level] {
			continue
		}
		if m := cr.eff[cn].Model; m != "" {
			launchSetLevelModel(&run, level, m)
			written[cn] = true
		}
	}
	return written
}

// launchEngineLevels maps an engine's level crafts to the review level whose
// slot the engine's own write reaches (D4136). It mirrors the runner's own
// mapping (internal/runner's WriteCraftLevels over stageLevel), kept in step by
// hand as launchCraftLayers is: the first-line review is level 1's, the senior
// review level 2's and the security review level 3's. The coder and the merge
// judge are the role slots' and are written by WriteCraftRoles above.
var launchEngineLevels = map[string]policy.Level{
	config.CraftReview:         policy.LevelL1,
	config.CraftSeniorReview:   policy.LevelL2,
	config.CraftSecurityReview: policy.LevelL3,
}

// launchSetLevelModel writes a model into one level's block of a configuration
// a launch holds, allocating the block: the write the engine's own step makes
// (D4136), overwriting a level's model where WriteCraftLevels would skip it.
func launchSetLevelModel(cfg *config.Config, level policy.Level, model string) {
	b := &cfg.Agent.Levels.L1
	switch level {
	case policy.LevelL2:
		b = &cfg.Agent.Levels.L2
	case policy.LevelL3:
		b = &cfg.Agent.Levels.L3
	}
	if *b == nil {
		*b = &config.LevelSetting{}
	}
	(*b).Model = model
}

// launchEngine resolves the engine this launch's task settles on and its
// lineup (docs/engines/spec.md, D4124): the name the task carries — --engine,
// or the one a --pr follow-up kept — resolved against the published node's
// catalog with the same engine.Resolve the run reaches, so the launch's checks
// judge the models the run will use.
//
// A task that carries a name the catalog does not hold is refused here, before
// anything is written: a request's name is the caller's, so the resolver
// reports it whether or not the catalog holds it (D4130), and a carried name
// the catalog has since dropped is refused the same way (D4137). engineAsked
// tells the two apart, so the refusal names the cause it has: a name this
// launcher was told on the command line, or one the run this launch continues
// recorded and the project has published no longer. "" resolves the project's
// own engine — the answer the run will reach — and is no engine at all for a
// project whose catalog or picks name none.
func launchEngine(node *projectpolicy.Policy, found bool, spec *task.Spec, engineAsked bool) (string, config.Crafts, error) {
	cfg := engine.Config{Catalog: engineNodeCatalog(node, found)}
	if found && node != nil && node.Engine != nil {
		cfg.Project, cfg.ProjectRepos, cfg.ProjectAreas = node.Engine.Default, node.Engine.Repos, node.Engine.Areas
	}
	res, lineup := engine.Resolve(cfg, engine.Request{Engine: spec.Engine, Repo: spec.Repo, Paths: spec.Paths})
	if spec.Engine != "" {
		if _, ok := cfg.Catalog[spec.Engine]; !ok {
			return "", config.Crafts{}, unknownEngineErr(spec.Engine, cfg.Catalog, engineAsked)
		}
	}
	if res.Name == "" {
		return "", config.Crafts{}, nil
	}
	return res.Name, lineup, nil
}

// engineNodeCatalog is the project's engines as the published node carries
// them, nil for a node the launch could not read — which is no catalog, the
// fail-closed reading every other node-backed answer takes.
func engineNodeCatalog(node *projectpolicy.Policy, found bool) config.Engines {
	if !found || node == nil {
		return nil
	}
	return node.Engines
}

// unknownEngineErr is the refusal a task's engine name gets when the published
// catalog does not hold it: one line naming the catalog's engines, which is what
// a caller fixes the name from. It says which name it is judging — the one
// --engine was given, or one a --pr follow-up carried from the run before it —
// because the fix differs: a flag a launcher typed can be dropped, a name the
// pull request's runs recorded cannot be dropped by anyone, and a refusal that
// told its reader to drop nothing would be naming a cause that is not there.
//
// The catalog is cut to the names that fit the line (withheldLine), so twelve
// engines do not push the fix off its end; `fugaro engines list` has them all.
func unknownEngineErr(name string, cat config.Engines, asked bool) error {
	names := slices.Sorted(maps.Keys(cat))
	switch {
	case asked && len(names) == 0:
		return userErr("--engine %s: none is published; add it with `fugaro engines set`, then `fugaro update`, or drop --engine", name)
	case asked:
		return userErr("%s", withheldLine(fmt.Sprintf("--engine %s is not published: pass one of ", name), names, ", or drop --engine"))
	case len(names) == 0:
		return userErr("the pull request's engine %q is not published: add it with `fugaro engines set`, then `fugaro update`", name)
	default:
		return userErr("%s", withheldLine(fmt.Sprintf("the pull request's engine %q is gone: pass --engine as one of ", name), names, ""))
	}
}

// launchEngineCrafts writes the engine's lineup over the crafts a launch
// resolved, keeping each craft's access — an engine names models and never a
// credential (D4131), so the credential or pool a craft's calls go out on stays
// the project's and the engine's model is judged against it. A craft the
// lineup gives no model is left as the layers resolved it.
//
// A model is reported at the engine key that wrote it: the craft's own entry,
// or, where the engine leaves it out and it comes from the craft this one
// follows (D4120), that craft's entry — the same rule craftModelWrittenAt
// applies to the layers, and for the same reason: a reader sent to a key the
// engine does not write is being sent to the wrong line.
func launchEngineCrafts(cr *craftResolution, name string, lineup config.Crafts, cat config.Engines) {
	if name == "" {
		return
	}
	raw := engineRawCrafts(cat, name)
	for _, cn := range config.CraftNames {
		c := lineup.Of(cn)
		if c.Model == "" {
			continue
		}
		cr.models[cn] = c.Model
		e := cr.eff[cn]
		e.Model, e.Models, e.ModelFrom = c.Model, c.Models, craft.SourceProject
		cr.eff[cn] = e
		at := slices.IndexFunc(cr.crafts, func(m config.CraftModel) bool { return m.Craft == cn })
		cr.crafts = slices.DeleteFunc(cr.crafts, func(m config.CraftModel) bool { return m.Craft == cn })
		cr.crafts = slices.Insert(cr.crafts, at, craftEntries(cn, e, "engines."+name+".crafts."+engineModelOwner(raw, cn)+".model")...)
	}
}

// engineRawCrafts is an engine's crafts with `extends` applied once, craft by
// craft, and nothing inherited between crafts: what launchEngineCrafts reads to
// name the key that wrote a craft's model. A name the catalog does not hold
// yields nothing.
func engineRawCrafts(cat config.Engines, name string) map[string]string {
	e, ok := cat[name]
	if !ok {
		return nil
	}
	out := map[string]string{}
	if parent, ok := cat[e.Extends]; ok && e.Extends != "" {
		for c, cc := range parent.Crafts {
			out[c] = cc.Model
		}
	}
	for c, cc := range e.Crafts {
		out[c] = cc.Model
	}
	return out
}

// engineModelOwner is the craft whose own entry in raw holds cn's model: cn
// itself, or the craft it follows (config.CraftParent) where the engine left it
// out — the chain Lineup's inheritance fills. It returns cn when the chain
// holds nothing, which a non-empty lineup model rules out.
func engineModelOwner(raw map[string]string, cn string) string {
	for owner := cn; owner != ""; owner = config.CraftParent(owner) {
		if raw[owner] != "" {
			return owner
		}
	}
	return cn
}

// launchPoolModelProblems is F23's rule at the launch (D1637): a craft the run
// reads whose access names a pool is admitted only if every member serves the
// model the craft runs, and each member that does not is refused by name, at the
// craft's own access key — the same check and the same key the run's own
// bootstrap reaches (internal/runner's checkPoolModels). providers are the
// run's own route set (the claimed half), because a member that would serve the
// model through a provider the repository is not admitted to is a member this
// repository has no route for.
//
// A configuration that is not this installation's own project judges nothing,
// the guard craftModelProblems carries for the same reason: another project's
// credentials and pools are not this file's to be refused by.
func launchPoolModelProblems(cfg *config.Config, lc *localcfg.Config, providers map[string]config.ModelProvider, crafts []config.CraftModel) []config.Problem {
	if cfg == nil || lc == nil || lc.Name != cfg.Project {
		return nil
	}
	var ps []config.Problem
	for _, c := range crafts {
		if c.Access == "" || c.Model == "" {
			continue
		}
		for _, p := range lc.Pools {
			if p.Name == c.Access {
				ps = append(ps, config.PoolModelProblems(p, lc.Credentials, c.Model, providers, policy.CraftAccessKey(c.Craft))...)
				break
			}
		}
	}
	return ps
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
	layers := []craft.Layer{{Name: craft.SourceRepo, Crafts: craftNoEffort(cfg.Agent.Crafts)}}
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
	l, ps := config.ParseProjectRepos([]byte(spec.ProjectLayer.YAML), config.ReposAnchor{})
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
// recipeForLaunch makes).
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

// launchFileConfig is the configuration a launch reads the file the run will
// check out for — compressionRequested and launchLevelsConfig,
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
// name is not resolved here either. A repository recipe is read from the
// launcher's own copy of its file (repoRecipeForGate); whether it uses a
// construct this release knows is for the run itself to find out.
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
// launcher's own approximation of the ref the runner checks out. nil for a
// launch that names none, and for one whose file cannot be read here; the
// runner's own read at the ref is the backstop there, exactly as it is for a
// name this launcher cannot resolve at all.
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
// is a verified fact. It is read by refuseClonesNotShipped's message and the
// docs that pin whether the flip has shipped, not by a launch gate.
const cloneSince = "0.7.5"

// refuseClonesNotShipped refuses, before any cloud effect, deploying or
// moving a checkout: clone workflow's job while cloneShipped is false (0.7.0
// safety fix round 2): a launch-time image refusal alone
// leaves a gap it cannot close — a plain `fugaro run --repo X --workflow W`
// launched from outside the checkout, or from a stale checkout whose local
// fugaro.yaml no longer says clone, decides only from the DEPLOYED job
// (run.go's checkoutConfig reads the checkout, not the job), so it never
// reaches that gate at all; if the deployed job happens to be a clone job,
// the run fails at bootstrap instead. Making it impossible for a clone job
// to exist while cloneShipped is false closes that gap at the source:
// fugaro update's planRepo calls this before its Apply, and fugaro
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
// fugaro renders with --repos-bucket; an older one refuses all of them.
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
// at bootstrap over a repository it cannot even clone.
//
// It names 0.22.0, the CLI minor after the 0.21.0 tag. docs/release.md's
// Before-you-tag list verifies it against the release actually cut, as it does
// for the other *Since constants.
const proxySince = "0.22.0"
