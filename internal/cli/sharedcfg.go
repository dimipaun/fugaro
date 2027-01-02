package cli

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"math/rand/v2"
	"net"
	"net/http"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"gocloud.dev/gcerrors"
	"google.golang.org/api/googleapi"
	"gopkg.in/yaml.v3"

	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/mirror"
)

// publishShared writes the installation-wide part of the local config
// (localcfg.MergeShared) to the runs bucket as infra.SharedConfigObject,
// merged with what is published there already, so a machine that lacks
// what another onboarded does not erase it.
func publishShared(ctx context.Context, lc *localcfg.Config) error {
	_, _, err := publishSharedWarn(ctx, lc, func(string) {})
	return err
}

// publishSharedWarn is publishShared that reports through warn what it
// set aside or would not do: a published object that ParseShared refuses
// for this installation (it is replaced, never merged from), and a file
// that teammates would refuse themselves (it is not written at all: a
// non-default runs bucket name, which teammates can't find from
// gcp_project, or content ParseShared refuses). written says whether the
// object was written, and a caller that has this machine's own config file
// at hand rewrites the file's copy of the opt-in fact from publishedOptIn
// (R15) — the value the object in the runs bucket now carries, which is ""
// when it carries none.
func publishSharedWarn(ctx context.Context, lc *localcfg.Config, warn func(string)) (written bool, publishedOptIn string, err error) {
	return publishSharedValue(ctx, lc, "", warn)
}

// publishSharedOptIn is the publish of the two writers that CHANGE an
// installation's opt-in fact (R15): an operator selecting Cloud Batch passes
// localcfg.BatchOptInOn (R2) and the opt-out passes localcfg.BatchOptInWithdrawn
// (R16). It is the only way a new value of the fact reaches the runs bucket,
// and the value is passed explicitly because every other publish keeps the
// published copy's own (localcfg.MergeSharedOptIn): one machine's block is
// never the authority on a fact of the installation, so a stale local `in`
// cannot publish a withdrawal away — nor a stale local withdrawal an opt-in.
//
// Where the published copy is refused or too large and is replaced by this
// machine's view, the value passed here is published with it (O18): the
// replacement IS the machine's own block, which is the case O18 accepts, and
// the warning printed beside it is the one that says the copy was replaced.
func publishSharedOptIn(ctx context.Context, lc *localcfg.Config, optIn string, warn func(string)) (written bool, publishedOptIn string, err error) {
	return publishSharedValue(ctx, lc, optIn, warn)
}

// publishSharedValue is the publish both entry points above are, with optIn the
// opt-in fact this publish is writing ("" for every publish that writes none)
// and publishedOptIn the fact the object it writes carries, read off the merged
// config: the published copy's own value under this publish's merge, this
// publish's value where a writer passed one and where a refused or oversized
// published copy was replaced with this machine's view (O18).
func publishSharedValue(ctx context.Context, lc *localcfg.Config, optIn string, warn func(string)) (written bool, publishedOptIn string, err error) {
	anchor := SharedAnchor{Name: lc.Name, GCPProject: lc.GCPProject, Bucket: "fugaro-runs-" + lc.GCPProject, ImageSource: lc.ImageSource}
	if lc.RunsBucketName() != anchor.Bucket {
		warn(fmt.Sprintf("not publishing the shared config: the runs bucket is %q, and a shared config needs the default runs bucket name %s, which teammates find from gcp_project", lc.RunsBucketName(), anchor.Bucket))
		return false, "", nil
	}
	// An older config has no registry_host; publish the one every command
	// derives (infra.RegistryHost), which ParseShared then checks.
	src := lc
	if lc.RegistryHost == "" {
		if host, err := infra.RegistryHost(lc); err == nil {
			cp := *lc
			cp.RegistryHost = host
			src = &cp
		}
	}
	if fakeEndpointsOnGS(lc, lc.BucketURL()) {
		// The config's endpoints are fakes (tests, emulators): the gs://
		// bucket is not the one they stand for, and opening it would reach
		// the real network with the developer's credentials.
		return false, "", nil
	}
	// The project document goes first and from a coding agent's session never
	// goes at all, nor does the legacy copy beside it (R10, D4103).
	pub, err := publishProjectConfig(ctx, lc, projectPublishOptions{OptIn: optIn})
	if err != nil {
		return false, "", err
	}
	if pub.AgentMarker != "" {
		warn(projectAgentLine(pub.AgentMarker))
		return false, "", nil
	}
	if pub.Moved {
		warn(pinMovedLine)
		return false, "", nil
	}
	// With no document to follow (this machine's own keys failed the project
	// document's checks) the copy is this machine's view, whose own checks
	// below say why it is not written.
	var doc *localcfg.Config
	if !pub.Skipped && pub.Merged != nil {
		if doc, err = parseProjectDoc(pub.Merged, anchor); err != nil {
			return false, "", err
		}
	}
	legacy := func(published *localcfg.Config) *localcfg.Config {
		if doc == nil {
			return localcfg.MergeSharedOptIn(published, src, optIn)
		}
		return localcfg.LegacyShared(published, doc, optIn)
	}
	b, err := sharedBucketOpener(ctx, lc.BucketURL())
	if err != nil {
		return false, "", err
	}
	defer b.Close()
	published, held, refused, err := readSharedHeld(ctx, b, anchor)
	if err != nil {
		return false, "", err
	}
	if refused != "" {
		warn(fmt.Sprintf("the published shared config was refused (%s); replacing it", refused))
	}
	merged := legacy(published)
	data, err := merged.Marshal()
	if err != nil {
		return false, "", err
	}
	if len(data) > localcfg.SharedMaxBytes && published != nil {
		// A writer bloated the published object (model_prices) to just under
		// the cap, so every merge goes over: replace it with the local view, a
		// copy this large being no more usable than an absent one. The opt-in
		// fact in it is the caller's where a writer passed one, and this
		// machine's own block's otherwise — a replaced copy carries none of the
		// installation's for an ordinary publish to keep (R15, O18).
		warn("the published shared config was too large to merge; replacing it with this machine's view")
		merged = localcfg.MergeSharedOptIn(nil, src, optIn)
		if data, err = merged.Marshal(); err != nil {
			return false, "", err
		}
	}
	if len(data) > localcfg.SharedMaxBytes {
		return false, "", fmt.Errorf("the shared config is %d bytes, over the %d byte limit", len(data), localcfg.SharedMaxBytes)
	}
	// The exact bytes are checked as a teammate will check them.
	if _, err := ParseShared(data, anchor); err != nil {
		warn("not publishing the shared config: " + err.Error())
		return false, "", nil
	}
	// A write of the bytes already there is one GCS rate limit for nothing: the
	// object still holds what this publish would leave, so it counts as written.
	if bytes.Equal(held, data) {
		if p, ok := ctx.Value(sharedUnchangedKey{}).(*bool); ok {
			*p = true
		}
	} else if err := putShared(ctx, b, data); err != nil {
		return false, "", operatorWriteErr(lc.BucketURL(), infra.SharedConfigObject, err)
	}
	// Read off the config that was written rather than off the value argument:
	// the object's own fact is what a machine's file is refreshed from, so what
	// is returned is what the write really left in the bucket.
	if merged.Batch != nil {
		publishedOptIn = merged.Batch.OptIn
	}
	return true, publishedOptIn, nil
}

// readShared is the published object as ParseShared accepts it for anchor,
// nil when it is absent. One that is too large or that ParseShared refuses
// is nil too, with refused saying why, so the caller can say it replaces
// it. A read that fails otherwise is an error.
func readShared(ctx context.Context, b *blobx.Bucket, anchor SharedAnchor) (c *localcfg.Config, refused string, err error) {
	c, _, refused, err = readSharedHeld(ctx, b, anchor)
	return c, refused, err
}

// readSharedHeld is readShared with the object's own bytes (nil when absent or unreadable).
func readSharedHeld(ctx context.Context, b *blobx.Bucket, anchor SharedAnchor) (c *localcfg.Config, data []byte, refused string, err error) {
	data, _, err = b.ReadMaxStrict(ctx, infra.SharedConfigObject, localcfg.SharedMaxBytes)
	switch {
	case errors.Is(err, blobx.ErrNotExist):
		return nil, nil, "", nil
	case errors.Is(err, blobx.ErrTooLarge):
		return nil, nil, "it is over the 64 KiB limit", nil
	case err != nil:
		return nil, nil, "", bucketErr("gs://"+anchor.Bucket, "reading "+infra.SharedConfigObject, err)
	}
	if c, err = ParseShared(data, anchor); err != nil {
		return nil, data, err.Error(), nil
	}
	return c, data, "", nil
}

// sharedUnchangedKey carries a *bool a publish sets when it skipped the write.
type sharedUnchangedKey struct{}

// sharedPutSleep is a test seam.
var sharedPutSleep = func(ctx context.Context, d time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}

// putShared writes the shared config, waiting out GCS's per-object rate limit:
// the storage client retries no unconditional write itself.
func putShared(ctx context.Context, b *blobx.Bucket, data []byte) error {
	wait := 2 * time.Second
	for try := 0; ; try++ {
		err := b.Put(ctx, infra.SharedConfigObject, data, "application/yaml")
		if try == 4 || gcerrors.Code(err) != gcerrors.ResourceExhausted {
			return err
		}
		if serr := sharedPutSleep(ctx, wait+rand.N(wait/4)); serr != nil {
			return err
		}
		wait *= 2
	}
}

// skipGSOnFakeEndpoints is true in production; this package's tests, which
// reach buckets through seams, turn it off.
var skipGSOnFakeEndpoints = true

// fakeEndpointsOnGS reports whether url is a gs:// URL while lc's endpoints
// are fakes (no_auth or a storage endpoint): there, no real bucket may be
// opened. file:// and mem:// URLs (tests' stand-ins) are never skipped.
func fakeEndpointsOnGS(lc *localcfg.Config, url string) bool {
	return skipGSOnFakeEndpoints && strings.HasPrefix(url, "gs://") && (lc.Endpoints.NoAuth || lc.Endpoints.Storage != "")
}

// sharedBucketOpener is a test seam; production opens the bucket with blobx.
var sharedBucketOpener = func(ctx context.Context, url string) (*blobx.Bucket, error) { return blobx.Open(ctx, url) }

// SharedAnchor is what a fetched shared config must agree with: the
// project name and GCP project from the checkout (the committed, reviewed
// trust anchor), the bucket the file was read from, and — for the published
// owner — the registry/owner prefix the READING machine's own local config
// records ("" when it records none).
type SharedAnchor struct {
	Name, GCPProject, Bucket string
	// ImageSource is the owner the reading machine knows (design
	// registry-remote-repository.md §10.7, DECIDED as option (i)): the
	// trusted owner is published in the same document as the entry it
	// validates, so a published one is accepted only when it is the default
	// or the reader's own record.
	ImageSource string
}

// sharedForbidden are the top-level keys the publisher never writes
// (localcfg.Config.Shared): owner-only, personal, derived or local-only.
// claude_accounts is here for the same reason providers is: decision T1
// (design docs/named-oauth-tokens/spec.md §3) keeps the named-account
// allow-list in the operator-only local config exclusively, so a launcher
// with objectAdmin on the runs bucket (anyone who could write this file)
// must never be able to inject or widen it by publishing one. update_check
// is operator-only the same way: a machine's choice to silence the nag
// must never be flippable by whoever can write the shared file. routing is
// the provider decision seen from the switch's side — the Claude IDs whose
// prompts may leave for a third party — and it resolves through providers,
// which are not published either, so a launcher writing this file must not be
// able to route anyone's Claude calls by adding one.
//
// project_secrets is the operator's own for claude_accounts' reason, which is
// why localcfg.Config.Shared nils it: each entry's allow_data_to is what makes
// a reserved secret mountable project-wide (docs/project-secrets/spec.md §4),
// so a writer of the runs bucket publishing one would widen which repositories
// mount a credential — the grant this field exists to state. It was missing
// here while Shared already dropped it, so a tampered document carrying one
// decoded to a ProjectSecrets map the commands then read (code review of the
// shared-config reader); it is refused by key below and again by value.
//
// workflow_secrets is project_secrets' case for the block D1260 adds
// (docs/project-workflow-secrets): each entry's allow_data_to is what makes a
// repository's own workflow secret mountable project-wide, so a launcher who
// could publish one would be widening which repositories mount a value the
// owner stored once. localcfg.Config.Shared nils it, and it is refused here by
// key and again by value for project_secrets' reason.
//
// commit_name and commit_email are personal for user:'s reason, and
// localcfg.Config.Shared blanks them: a shared config with no local one beside
// it is the config `fugaro run` resolves the launcher's commit author from, so
// a writer of the runs bucket publishing one would be choosing whose name, and
// which forge noreply account, every teammate's commits carry (D649).
//
// bitbucket_api_roots is operator-only for project_secrets' reason, and
// localcfg.Config.Shared nils it for the same one: it says which hosts a run
// may send the project's Bitbucket token to (D474), so a writer of the runs
// bucket publishing one would be choosing where a credential goes.
//
// bitbucket_tokens is the same case one step nearer the token, and
// localcfg.Config.Shared nils it: each record's coverage is what a request is
// matched against (R1, D2351), so a writer of the runs bucket publishing one
// would be stating which of this project's calls its own token carries. It is
// refused here by key and again by value like the keys above it — on a machine
// with no local config for the project, the fetched shared config is the one
// the commands read — and the drop is what keeps an older CLI, whose
// localcfg.Config has no such field, from refusing the whole shared file over
// the key and locking a teammate who has not upgraded yet out of every run.
//
// secret_rotation_days and secret_expires are operator-only for update_check's
// reason (plan B1.9): they are one person's record of when the credentials only
// they can rotate are meant to be rotated and when they expire, and a writer of
// the runs bucket publishing either would be choosing when every other machine
// is told its installation is overdue.
//
// issues is update_check's case for the section the terminal prints (T-IS15,
// docs/troubleshoot-issue/ F14): the two nudge thresholds decide when that line
// firms up on the machine reading it, so a launcher who could write the block
// into the runs bucket's shared file would be choosing when every other machine
// is told its issues have waited too long — the nag's counterpart of the choice
// to silence it that update_check is refused for. localcfg.Config.Shared nils
// the block, and it is refused here by key and again by value like the keys
// above it: on a machine with no local config for the project, the fetched
// shared config is the one the commands read.
//
// review_floor is the sharpest case of the rule, and localcfg.Config.Shared
// nils it for it: the owner's floor is what stops a launcher turning review
// off (D722, G1), and it is published through the policy node — which the
// runner reads and fails closed on — precisely because the shared file is
// writable by any launcher. A floor in this file would be the launcher the
// floor is meant to bind, setting it.
//
// followup is the floor's case for the block this release adds (docs/
// project-wide-repo-keys, R4): it is who may steer a follow-up and whether one
// may run on a public repository, so a launcher who could write it into the
// shared file would be trusting its own account for every teammate's runs. It
// is published through the policy node instead, which the owner writes and the
// runner fails closed on, and localcfg.Config.Shared nils it.
//
// verifier_accounts is that case from the other side (C3.9g3, D1068):
// localcfg.Config.Shared nils it as well, because the list is what the
// credentials service admits to its verify route, and a launcher who could
// write the file could admit its own address there.
//
// image_catalog is the same case again (D1140): localcfg.Config.Shared nils
// it, and it is published through the policy node the runner fails closed on,
// because the catalog is what decides which image a run's job executes in and
// which Dockerfile is fetched to build it — a launcher who could write it into
// the runs bucket's shared file would be choosing the code every teammate's
// runs run, and the Dockerfile a build fetches with the project's credentials.
//
// clone_urls is the API-root case (SD5, D842): Shared nils it, and it is
// published through the policy node the runner reads and fails closed on,
// because the block is where each repository's runs clone from and the shared
// file is writable by any launcher.
//
// orchestrator is the floor's case once more (D1239, D1234): Shared nils it,
// and it is published through the policy node the runner fails closed on,
// because the block is the daemon's own guardrails — the running cap and the
// spawn rates a looping cycle is held to — and a launcher who could write it
// into the shared file would be raising the guardrails that exist to bound it.
//
// triage travels the floor's way, one step down (D1854): the switch is what
// decides whether the findings a review round's table would have blocked are
// judged at all, so a launcher who could write it into the shared file would be
// waving the runs of every repository past the findings the owner meant to hold
// them to. Shared nils it for the floor's reason, and the policy node the
// runner reads is its other home.
//
// rigor_pending is the mode a first run's wizard was answered with before its
// Layer stage wrote it (task W, D900), and it is refused for review_floor's
// reason: the mode is how much review every run of the project gets — the
// floor's own decision read from the other end — so a launcher who could write
// one into the shared file could have a teammate's converge lower the project's
// review behind the owner's back, which is the write `fugaro rigor set` refuses
// (D1026). It is never published besides: it is one machine's hand-off to its
// own Layer stage, and localcfg.Config.Shared nils it for that reason too.
//
// default_claude_account, stages and claude_account_auto are the
// account-choice keys, and they are operator-only for claude_accounts' own
// reason (docs/accounts-add/spec.md §11.1): a key that names the account a
// run's stages use — or that lets Fugaro choose one — is a way around the
// allow-list that field exists to state, so a launcher who could write the
// file could pick the credential a run's reviews go out on. They are published
// through the policy node instead, which the owner writes and the runner fails
// closed on, and localcfg.Config.Shared nils them.
//
// claude_account_aliases, retired, stays refused with them.
//
// credentials, pools and crafts are that same rule one step further out
// (docs/model-crafts/reconciliation.md F12, D1628): a credential is the name of
// a secret, a pool is an ordered list of them, and a craft's access is what
// decides which of them a run's calls go out on — a spending and data-egress
// grant, whose admission per repository is the account it generalises'
// (D1621, F10). A launcher who could write the three into the shared file could
// aim every teammate's runs at a credential the owner never admitted, so they
// are the owner's own, they are published through the policy node, and
// localcfg.Config.Shared nils them. subscription_spread is the switch those
// three wait on (D1622, D1636): it is the owner's own act about the terms his
// subscriptions are held under, so it is operator-only for their reason and
// travels the same way.
//
// backend is the compute backend every reading machine's runs execute on, and
// it is refused here for base_branch's reason with the enable task's behind it
// (plan 2026-10-19-compute-backend.md Task 10 step 4): a launcher who could
// write `backend: cloud-batch` into the runs bucket would move every teammate
// with no local config onto VMs, built from the `batch:` block that same write
// carries — an image, an account and secrets no reader here can hold to the
// installation's own provisioning (the repository's mode and the secret's
// ownership are `fugaro doctor`'s reads, and a launch does not consult it) —
// while the machine that ran `--provision-batch` and the doctor reading never
// reads the file at all. localcfg.Config.Shared blanks it, so the selection is
// the one the machine running the launch wrote, and ParseShared refuses the key
// besides: design compute-backend.md §4.4 and docs/shared-config/spec.md §4.
//
// binaries is a grant of the same kind one step further out (binary-allow-rule,
// plan task AR1; D986, F11): the block names the paths a run may add a binary
// at and the cap it is held to, so a launcher who could write it into the runs
// bucket's shared file would be admitting its own payload to every teammate's
// runs — the rule reading itself out of the way, from the one file a launcher
// can write. It is published through the policy node instead, which the owner
// writes and the runner fails closed on, and localcfg.Config.Shared nils it for
// that reason.
//
// workspace, workspace_pin, workspace_members, workspace_cap and
// workspace_shared are the workspace keys, and workspace_pin is the sharpest of
// them: the pin is the member's own record of which workspace it trusts — the
// project its exchange requires as the token's aud, the issuer, the key it
// verifies a member-bound assertion against, the account its grant binds to and
// the address its runs call — so a launcher who could write it into the runs
// bucket's shared file would be aiming this project's exchange, its database
// grant and its runs' calls at a party of its choosing
// (docs/workspaces/spec.md §2). The membership key and the owner's member table
// are dropped with it, because a shared file that could name a workspace would
// be one that could join this project to a group nobody here chose, and the
// owner's shared list goes with the member table for its reason once more: it
// says what the workspace's credentials service offers, which is the owner's
// act. localcfg.Config.Shared nils all five.
//
// credential_cascade, model_grades and node_removals are the carriers the
// node-only blocks gained (config-ownership, D2607, F23, F22), and each is here
// on the rule the blocks above are here on. credential_cascade is the node's
// `credentials` member — the cascade's paid fallback, its wait-or-switch
// threshold, its backoff and D142's two controls — and `fallback: auto` is what
// lets a run spend the project's money, so a launcher who could publish one
// would be choosing every teammate's spending; the node `credentials` key is
// the cascade and the local `credentials` key is the list of typed credentials,
// which is why the carrier has a name of its own (F23) and why both are refused
// here. model_grades is retired (docs/grade-engines, D4577), and a shared file
// that still writes it is refused by name rather than read. node_removals is the one
// of the three whose publication would be destructive rather than a widened
// grant: it names what the next reconcile takes out of the node, so a launcher
// who could write it would be deleting the project's pools, credentials and
// crafts from the file it can write. All three are published through the policy
// node, which the owner writes and the runner fails closed on, and
// localcfg.Config.Shared nils them.
//
// engines and engine are the catalog's and the pick's own carrier (B1 of
// docs/engines, D4120, D4130): a catalog names the model every craft of a run
// runs, so a launcher who could write one into the runs bucket's shared file
// would be choosing every teammate's models, and the pick decides which of them
// a repository of the project starts from. Both are published through the
// policy node, which the owner writes and the runner fails closed on, and
// localcfg.Config.Shared nils both.
//
// engines_removed is the removed-engines record of the project document
// (D5157): a publish drops the engines it names, so it is refused here beside
// the catalog it edits, and localcfg.Config.Shared nils it.
//
// pause is their carrier one block over (R11 of docs/model-credentials-routing,
// D3184, D3187, D3190): its three settings say how long a run holds a job's time
// waiting for an exhausted credential's reset before it suspends, how short a
// pause may be and how long one chain may stay paused in total, so a launcher
// who could write them into the runs bucket's shared file would be deciding
// every teammate's project for their own run's sake. It is published through the
// policy node, which the credentials service reads, and
// localcfg.Config.Shared nils it.
//
// review_against_task is the triage switch's own case one key over (R7 of
// docs/review-against-task/): it is the local config's carrier of the check
// every review stage makes of a run's own work, published through the policy
// node, so a launcher who could write it into the shared file would be having
// every teammate's pull requests reviewed against nothing. localcfg.Config.Shared
// nils it.
//
// locations is the one key here refused for a reason that is not about who may
// write the runs bucket (LP0 of docs/location-preference/, D3087 as amended):
// it is one machine's record of where the installation's data already is, read
// from the cloud and never an input to anything, so no other machine has a use
// for it — and a published copy of it would stop every teammate whose Fugaro is
// older than the release that wrote the key, whose strict decoder refuses a
// field it does not know. localcfg.Config.Shared nils it.
//
// intake is the sharpest of all, and it is the one whose publication would be
// the trust rule itself rather than a widened grant: the intake's address is
// where a person's token and value are sent (docs/intake-standalone, D3770,
// R9), so a launcher who could write it into the runs bucket's shared file
// could name a host of its own and collect the token, which is replayable at
// the real intake for about an hour (SECURITY.md, F7). It is never published
// from its first release, and localcfg.Config.Shared nils it.
var sharedForbidden = []string{"terraform", "backend", "user", "commit_name", "commit_email", "endpoints", "bucket_url", "registry", "providers", "routing", "claude_accounts", "project_secrets", "workflow_secrets", "bitbucket_api_roots", "bitbucket_tokens", "clone_urls", "update_check", "issues", "escalation", "mobile_allow", "exclude_repos", "exclude_project_uuids", "secret_rotation_days", "secret_expires", "review_floor", "verifier_accounts", "image_catalog", "image_map", "repo_images", "bake_repos", "triage", "review_against_task", "personal_workspace_tokens", "rigor_pending", "budget_pending", "orchestrator", "orchestrator_daemon", "default_claude_account", "stages", "claude_account_auto", "claude_account_aliases", "credentials", "pools", "subscription_spread", "crafts", "engines", "engine", "engines_removed", "followup", "workspace", "workspace_pin", "workspace_members", "workspace_cap", "workspace_shared", "binaries", "reports_commit", "config_mirror", "credential_cascade", "model_grades", "node_removals", "locations", "model_routing", "pause", "intake", "local_runs", "orchestrator_deadlines", "landing_policy", "orchestrator_runs_per_task"}

// ParseShared validates a published shared config against its anchor and
// returns it (docs/shared-config/spec.md §5). Anyone holding objectAdmin
// on the runs bucket can write the file, so it refuses, and never repairs,
// anything the converge would not have written or that points outside the
// anchor's GCP project: another name, GCP project or bucket, a registry,
// base image or log view elsewhere, a budget block whose Firebase project
// is not the anchor's GCP project or whose database or signer is not its
// Firebase project's, a forbidden section (providers, routing,
// claude_accounts, credentials, project_secrets and workflow_secrets among them), an unknown key, YAML
// anchors, aliases, merge keys, explicit
// tags, repeated keys or documents, and anything over
// localcfg.SharedMaxBytes. Every refusal names the field and says to have
// fugaro update run again.
func ParseShared(data []byte, a SharedAnchor) (*localcfg.Config, error) {
	return parseSharedDoc(data, a, false)
}

// parseSharedDoc is ParseShared, and with project set the read of the project
// document (fugaro/project-config.yaml, R13): every check of the anchor and
// every value binding stays, and only what that document is allowed to carry
// is let through (the keys sharedForbidden names, base_branch and
// repos.*.base_branch), because its writers are operators and the shared
// file's are any launcher (D4101).
func parseSharedDoc(data []byte, a SharedAnchor, project bool) (*localcfg.Config, error) {
	what, tail, limit := "the shared config", "; ask an operator to run fugaro update again", localcfg.SharedMaxBytes
	if project {
		what, tail, limit = "the project config", "", projectConfigMaxBytes
	}
	refuse := func(format string, args ...any) (*localcfg.Config, error) {
		return nil, fmt.Errorf(what+" "+format+tail, args...)
	}
	bad := func(field, why string, args ...any) (*localcfg.Config, error) {
		return refuse("has a bad "+field+": "+why, args...)
	}
	if len(data) > limit {
		return refuse("is %d bytes, over the %d KiB limit", len(data), limit>>10)
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return refuse("is empty")
	}
	top, err := sharedTopLevel(data)
	if err != nil {
		return refuse("%v", err)
	}
	// Forbidden sections are refused by key, before Parse, so a section
	// that decodes to its zero value cannot hide.
	for _, k := range sharedForbidden {
		if _, ok := top[k]; ok && !project {
			return refuse("carries %s:, which is never published; it was not written by the converge", k)
		}
	}
	// The identity first, so a file of another installation is named as
	// such and not by whatever else differs.
	for _, f := range []struct{ key, want string }{{"name", a.Name}, {"gcp_project", a.GCPProject}, {"runs_bucket", a.Bucket}} {
		if got := top[f.key]; got != f.want {
			return bad(f.key, "%q is not %s", got, f.want)
		}
	}
	data, dropped, err := dropLegacyBaseImages(data)
	if err != nil {
		return refuse("is not valid YAML: %v", err)
	}
	c, err := localcfg.Parse(data) // strict: an unknown key is refused here
	if errors.Is(err, localcfg.ErrOldJobShapes) {
		return nil, fmt.Errorf("%s: %w", what, localcfg.ErrOldJobShapes)
	}
	if old := new(config.OldNameError); errors.As(err, &old) {
		return nil, fmt.Errorf("%s: %w", what, old)
	}
	if err != nil {
		// Parse and yaml.v3 echo keys and values as written: quoted, so
		// the writer's text can't carry terminal escapes or newlines.
		return refuse("is not valid: %s", strconv.Quote(strings.ReplaceAll(err.Error(), "local config: ", "")))
	}
	for _, k := range dropped {
		c.AddWarning(fmt.Sprintf("the project's shared config still lists base_images.%q, a base removed in 0.7.0; ignored (the next fugaro update or fugaro image refresh republishes the shared config)", k))
	}
	// Again on the decoded values, which are what the commands use.
	switch {
	case c.Name != a.Name:
		return bad("name", "%q is not %s", c.Name, a.Name)
	case c.GCPProject != a.GCPProject:
		return bad("gcp_project", "%q is not %s", c.GCPProject, a.GCPProject)
	case c.RunsBucket != a.Bucket || c.RunsBucketName() != a.Bucket:
		return bad("runs_bucket", "%q is not the bucket it was read from, %s", c.RunsBucket, a.Bucket)
	case !project && sharedNeverPublished(c):
		return refuse("carries a section that is never published (%s)", strings.Join(sharedForbidden, ", "))
	case c.RegistryHost != c.Region+"-docker.pkg.dev/"+a.GCPProject:
		return bad("registry_host", "%q is not this project's registry, %s-docker.pkg.dev/%s", c.RegistryHost, c.Region, a.GCPProject)
	case c.LogView != "" && !strings.HasPrefix(c.LogView, "projects/"+a.GCPProject+"/"):
		return bad("log_view", "%q is not under projects/%s/", c.LogView, a.GCPProject)
	}
	// The published owner: the pin's shape is checked against it, and it is
	// published beside the entry it validates, so a publisher who can write
	// this document sets both halves at once (design §3.6). The one thing
	// that binds that publisher is this check (design §10.7, DECIDED (i)):
	// a fork's own source is accepted only on a machine that records the
	// same one, so the owner is never the writer's alone to set.
	switch {
	case c.ImageSource == "" || c.ImageSource == mirror.DefaultSources[0] || c.ImageSource == a.ImageSource:
	default:
		return bad("image_source", "%q is not %s, and this machine's local config does not record it: a base pin through the remote repository is checked against the owner recorded there, so record %s first (fugaro update --base base --image-source %s), then publish",
			c.ImageSource, mirror.DefaultSources[0], c.ImageSource, c.ImageSource)
	}
	// The owner every remote-repository entry must name: the published
	// image_source when it is one this machine accepts, else the default.
	// A pin's owner is not a free choice — a reader who took another
	// owner's path as its base image would run that owner's code — so the
	// entries are held to it here, not only to image_source itself.
	owner := cmp.Or(c.ImageSource, mirror.DefaultSources[0])
	_, owner, _ = strings.Cut(owner, "/")
	for _, kind := range slices.Sorted(maps.Keys(c.BaseImages)) {
		ref := c.BaseImages[kind]
		if !baseImageRE(c.RegistryHost, kind, owner).MatchString(ref) {
			return bad("base_images."+kind, "%q is not an image of this project's base registry, %s/%s/<image>[:tag][@sha256:<digest>], nor a pin through the remote repository, %s/%s/%s/fugaro-%s:<version>@sha256:<digest>",
				ref, c.RegistryHost, infra.BaseRegistry, c.RegistryHost, infra.GhcrRegistry, owner, kind)
		}
		if c.ImageSource == "" && strings.HasPrefix(ref, c.RegistryHost+"/"+infra.GhcrRegistry+"/") {
			return bad("base_images."+kind, "%q is a pin through the remote repository, which is checked against the owner image_source records, and this config records none: rerun fugaro update --base %s there to record one, or remove the entry", ref, kind)
		}
	}
	if c.Build.ServiceAccount != "" {
		return bad("build.service_account", "%q is set; it is deprecated and never published", c.Build.ServiceAccount)
	}
	if c.BaseBranch != "" && !project {
		// The project's default base branch is published, but not here: it
		// goes to the policy node (`fugaro project policy publish`), which
		// only the owner writes and the runner fails closed on. The shared
		// file is writable by any launcher, so a base branch in it would let
		// one move every repository of the project at once.
		return bad("base_branch", "%q is set; the shared config never carries a base branch (the project default is published to the policy node by fugaro project policy publish)", c.BaseBranch)
	}
	for _, name := range slices.Sorted(maps.Keys(c.Repos)) {
		if c.Repos[name].BaseBranch != "" && !project {
			return bad("repos."+name+".base_branch", "%q is set; it is never published: the base branch comes from the checkout's reviewed fugaro.yaml", c.Repos[name].BaseBranch)
		}
	}
	// Every value of the published batch block that names a cloud resource is
	// held to the anchor's project, for the reason the fields above are. The
	// block is published because it is the installation's own facts, not one
	// machine's (localcfg.Config.Shared), and that is exactly why a writer with
	// objectAdmin on the runs bucket — anyone who can write this file — must
	// not be able to point another machine's Batch runs at resources of their
	// choosing: an image they built, which would run as the installation's own
	// service account, VMs placed on their network, a job running as their
	// account, or a job reading a secret out of their project. The key fact's
	// version is held here the same way, and its case is the sharpest of them
	// (R13, D3101): it names the Cloud KMS key a launcher wraps the seal key to,
	// so a version of the writer's project is every seal key of this
	// installation wrapped to a key the installation holds no half of. The
	// values are the ones the
	// compute root the Batch stage applies creates in the installation's project
	// (design compute-backend.md §4.4, plan 2026-10-19-compute-backend.md Task 8
	// step 2).
	//
	// What this refuses beyond a foreign image, account and secret: an image
	// served through the project's own fugaro-ghcr repository, which the
	// project check cannot see (it is the anchor's project) and which is a
	// pull-through to ghcr.io, so its contents are a stranger's — see the
	// check itself; batch.boot_image, which is not the review's list and is the
	// one with the
	// most behind it — a VM's boot disk is the machine itself, so a boot image
	// family the writer owns is their kernel and their daemon data root
	// running as the run's account — and a network or a subnetwork in another
	// project, although
	// internal/backend/batch's checkNetwork notes that a shared VPC's network
	// may live elsewhere. The anchor is a name, a GCP project and a bucket, so
	// a host project is not something a reader can establish for itself, and
	// this file is the channel a stranger can write. The compute module creates
	// the network in the installation's own project, so nothing this tree
	// builds is refused; a shared-VPC installation needs a decision about which
	// host project its readers may trust before it can publish one.
	if b := c.Batch; b != nil {
		if m := batchImageProjectRE.FindStringSubmatch(b.Image); b.Image != "" && (m == nil || m[1] != a.GCPProject) {
			return bad("batch.image", "%q is not an image of this project's Artifact Registry, <region>-docker.pkg.dev/%s/<repository>/<image>[:tag][@sha256:<digest>]: a Batch run's job image is this installation's own build, and an image from anywhere else would run as the run's service account", b.Image, a.GCPProject)
		}
		// The path, before the repository is read out of it: a reference
		// whose segments are not name components is one Docker refuses, and
		// one whose empty, "." or ".." segment Docker would resolve is a
		// path to a repository the segment check below never read — a
		// pull-through reached through the anchor's own host and project.
		// localcfg's own grammar for this field is the spelling an operator
		// writes, and it is looser than this one; the value here is the
		// writer's, so it is read strictly (this package's batchImageRE, below).
		if b.Image != "" && !batchImageRE.MatchString(b.Image) {
			return bad("batch.image", "%q is not a path of names in this project's Artifact Registry, <region>-docker.pkg.dev/%s/<repository>/<image>[:tag][@sha256:<digest>]: a path segment is a lowercase name, never empty, %q or %q, so what this names is an image and not a path Docker would resolve to another repository", b.Image, a.GCPProject, ".", "..")
		}
		// The project is not the whole of it: the repository the image sits in
		// is inside that project, so no project check can tell one repository
		// from another. fugaro-ghcr is a pull-through repository to ghcr.io
		// (deploy/terraform/gcp/modules/installation/registry.tf: "nothing
		// writes it, the packages are public so it is unauthenticated"), so
		// what it serves is whatever the upstream package's owner published --
		// anyone with a GitHub account, and no grant in this installation
		// stands between it and the pull. Held to the project alone, this
		// check accepted
		// <host>/<project>/fugaro-ghcr/<their owner>/<their image>:<tag>,
		// which is their code and their entrypoint running as the run's
		// service account: exactly what the comment above says this check is
		// for.
		//
		// The refusal is a flat one, and it costs nothing legitimate: a
		// base_images pin -- the only thing of this installation's that may
		// come out of the remote repository -- always carries a release tag
		// and a digest together (baseImageRE, above), and localcfg's own
		// batch.image grammar refuses that shape (localcfg's own batchImageRE,
		// not the one in this package, takes a tag or a digest, never both), so no value of base_images can be a job
		// image to begin with: batch.image is the installation's own build,
		// one image for its runs. fugaro-base and this installation's
		// per-repository registries are not refused with it: they are
		// repositories only this installation's operators and builds push to,
		// so a writer who can write this file cannot put code of their own in
		// them. The refusal is of this one repository ID only: every other
		// pull-through repository of the project passes, which the Task 10
		// inventory records.
		if r := batchImageRepoRE.FindStringSubmatch(b.Image); r != nil && r[1] == infra.GhcrRegistry {
			return bad("batch.image", "%q is served through the %q remote repository, which is a pull-through to ghcr.io: what it holds is the upstream package's owner's image, not this installation's build, so a run would execute their code as the run's service account. A job image is the repository's own, <region>-docker.pkg.dev/%s/<this repository's registry>/<image>[:tag]", b.Image, infra.GhcrRegistry, a.GCPProject)
		}
		for _, f := range []struct{ field, value, want string }{
			// The boot image above the rest for what it is: a VM boots from
			// it, so an image family of the writer's choosing is the whole
			// machine — its kernel, its daemon, its Docker data root —
			// running as the run's service account.
			{"batch.boot_image", b.BootImage, "projects/" + a.GCPProject + "/global/images/family/<name>"},
			{"batch.network", b.Network, "projects/" + a.GCPProject + "/global/networks/<name>"},
			{"batch.subnetwork", b.Subnetwork, "projects/" + a.GCPProject + "/regions/<region>/subnetworks/<name>"},
		} {
			// Empty is left to the backend, which refuses a launch with no
			// network at all (checkNetwork): there is no resource named here
			// for a writer to move.
			if f.value == "" {
				continue
			}
			if m := batchResourceProjectRE.FindStringSubmatch(f.value); m != nil && m[1] == a.GCPProject {
				continue
			}
			return bad(f.field, "%q is not this project's resource, %s", f.value, f.want)
		}
		if b.ServiceAccount != "" && !strings.HasSuffix(b.ServiceAccount, "@"+a.GCPProject+".iam.gserviceaccount.com") {
			return bad("batch.service_account", "%q is not this project's service account, <name>@%s.iam.gserviceaccount.com", b.ServiceAccount, a.GCPProject)
		}
		for i, name := range slices.Sorted(maps.Keys(b.Secrets)) {
			if m := batchSecretProjectRE.FindStringSubmatch(b.Secrets[name]); m != nil && m[1] == a.GCPProject {
				continue
			}
			// Named by its position and not by its key or its value, the way
			// localcfg's own batch.secrets refusal names an entry: the value
			// slot is where a secret's value is written by mistake, and a
			// refusal is not the place to print it.
			return bad("batch.secrets", "entry %d of %d is not a Secret Manager secret of this project, projects/%s/secrets/<name>", i+1, len(b.Secrets), a.GCPProject)
		}
	}
	if b := c.Budget; b != nil && (b.RTDBURL != "" || b.FirebaseProject != "" || b.TokenSigner != "") {
		// The database and signer must be the anchor's own project's: an
		// internally consistent triple of another project would pass the
		// checks below. An installation with a separate Firebase project
		// can't be anchored by the checkout, so it is never used from here.
		if b.FirebaseProject != a.GCPProject {
			return nil, fmt.Errorf("the shared config's budget.firebase_project %q is not gcp_project %s: this installation uses a separate Firebase project, so the shared config cannot be used automatically; Fugaro now keeps the budget backend in the installation's own project, so rebuild it there with fugaro update --firebase-project %s", b.FirebaseProject, a.GCPProject, a.GCPProject)
		}
		o := infra.FirebaseOutputs{RTDBURL: b.RTDBURL, FirebaseAPIKey: b.FirebaseAPIKey, TokenSigner: b.TokenSigner, FirebaseProject: b.FirebaseProject}
		if err := infra.CheckFirebaseOutputsFor(o, "", false); err != nil {
			return bad("budget block", "%s", strconv.Quote(strings.ReplaceAll(err.Error(), "the Firebase root's ", "budget.")))
		}
	}
	return c, nil
}

// sharedNeverPublished reports whether a decoded config carries one of the
// sections the shared file never holds. It is the decoded-values half of the
// key-by-key refusal above: that one reads the file's own keys before Parse, so
// a section that decodes to its zero value cannot hide, and this one says the
// same about the config the commands would use — a second net for a value that
// arrived some other way (a merge, a decoder that mapped a key onto a field of
// its own), and the check a test can hold each field of without a file.
func sharedNeverPublished(c *localcfg.Config) bool {
	return c.Locations != nil || c.BackendName != "" || c.User != "" || c.CommitName != "" || c.CommitEmail != "" || c.Bucket != "" || c.Registry != "" || c.Endpoints != (localcfg.Endpoints{}) || !reflect.ValueOf(c.Terraform).IsZero() || c.Providers != nil || c.Routing != nil || c.ClaudeAccounts != nil || c.ProjectSecrets != nil || c.WorkflowSecrets != nil || c.BitbucketAPIRoots != nil || c.BitbucketTokens != nil || c.CloneURLs != nil || c.UpdateCheck != nil || c.Issues != nil || c.SecretRotationDays != 0 || c.SecretExpires != nil || c.ReviewFloor != nil || c.Followup != nil || c.ImageCatalog != nil || c.ImageMap != nil || c.RepoImages != nil || c.BakeRepos != nil || c.Triage != nil || c.ReviewAgainstTask != nil || c.PersonalWorkspaceTokens != nil || c.RigorPending != "" || c.BudgetPending != nil || c.OrchestratorDaemon || c.DefaultClaudeAccount != "" || c.ClaudeAccountStages != nil || c.ClaudeAccountAuto || c.ClaudeAccountAliases != nil || c.Credentials != nil || c.Pools != nil || c.SubscriptionSpread != nil || !reflect.ValueOf(c.Crafts).IsZero() || c.Engines != nil || !reflect.ValueOf(c.Engine).IsZero() || c.EnginesRemoved != nil || c.Workspace != "" || !reflect.ValueOf(c.WorkspacePin).IsZero() || c.WorkspaceMembers != nil || c.WorkspaceCap != nil || c.WorkspaceShared != nil || c.Binaries != nil || c.ReportsCommit != nil || c.ConfigMirror != nil || c.CredentialCascade != nil || c.NodeRemovals != nil || c.ModelRouting != nil || c.Pause != nil || c.OrchestratorDeadlines != nil || c.LandingPolicy != "" || c.RunsPerTask != 0 || c.Intake != nil || !reflect.ValueOf(c.LocalRuns).IsZero()
}

// dropLegacyBaseImages removes a base_images entry of exactly a kind
// removed in 0.7.0 (config.LegacyBaseKinds; never any other unrecognized
// key, which strict localcfg.Parse must still refuse) from a published
// shared config, and only when its value is a scalar (never a mapping,
// which could smuggle a key or anchor past the key-by-key check here and
// decode differently once localcfg.Parse's own alias/merge-key rules run
// on it). Its writer may be an older fugaro: one stale publish of a known
// legacy key must not lock every teammate out (design base-image.md
// section 10), but anything else is left in place for Parse to refuse. It
// returns the data unchanged when nothing was dropped.
func dropLegacyBaseImages(data []byte) ([]byte, []string, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, nil, err
	}
	if len(doc.Content) == 0 || doc.Content[0].Kind != yaml.MappingNode {
		return data, nil, nil
	}
	top := doc.Content[0]
	var dropped []string
	for i := 0; i+1 < len(top.Content); i += 2 {
		if top.Content[i].Value != "base_images" || top.Content[i+1].Kind != yaml.MappingNode {
			continue
		}
		m := top.Content[i+1]
		var kept []*yaml.Node
		for j := 0; j+1 < len(m.Content); j += 2 {
			k, v := m.Content[j], m.Content[j+1]
			if v.Kind == yaml.ScalarNode && slices.Contains(config.LegacyBaseKinds, k.Value) {
				dropped = append(dropped, k.Value)
				continue
			}
			kept = append(kept, k, v)
		}
		m.Content = kept
	}
	if len(dropped) == 0 {
		return data, nil, nil
	}
	out, err := yaml.Marshal(&doc)
	return out, dropped, err
}

// An image reference's own pieces, spelled once and read by baseImageRE and
// batchImageRE below: a path component is a lowercase name component, so it
// can be neither empty nor "." nor ".." — the segments Docker itself refuses.
// They matter here because a segment this reader accepted and Docker
// resolved is a repository of the writer's choosing reached through a
// segment the checks below never read (see batchImageRE).
const (
	imageComponent = `[a-z0-9]+(?:(?:[._]|__|-+)[a-z0-9]+)*`
	imageTag       = `[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}`
	imageDigest    = `sha256:[0-9a-f]{64}`
)

// batchResourceProjectRE pulls the project out of a full resource name,
// projects/<project>/..., and batchImageProjectRE pulls it out of an Artifact
// Registry image reference, <region>-docker.pkg.dev/<project>/...:
// batchImageRepoRE pulls the repository out of the same reference, one segment
// further along. These are the shapes ParseShared holds the published batch
// block's network, subnetwork and image to. All are applied after
// localcfg.Parse, whose own grammar for these fields is looser (for the image
// it accepts empty, "." and ".." path segments, which batchImageRE below
// refuses) — so the questions left here are whose project a value names, and,
// for the image, which of that project's repositories it comes out of.
var (
	batchResourceProjectRE = regexp.MustCompile(`^projects/([a-z][a-z0-9-]{4,28}[a-z0-9])/`)
	batchImageProjectRE    = regexp.MustCompile(`^[a-z][a-z0-9-]*-docker\.pkg\.dev/([a-z][a-z0-9-]{4,28}[a-z0-9])/`)
	// batchImageRepoRE is the segment after the project, which an Artifact
	// Registry reference always has (nothing in the registry is served under
	// the project itself); it is matched separately so the project check above
	// keeps answering exactly what it answered before this one existed.
	batchImageRepoRE = regexp.MustCompile(`^[a-z][a-z0-9-]*-docker\.pkg\.dev/[a-z][a-z0-9-]{4,28}[a-z0-9]/([^/:@]+)/`)
	// batchSecretProjectRE is the same for a Secret Manager secret's resource
	// name, projects/<project>/secrets/<name>.
	batchSecretProjectRE = regexp.MustCompile(`^projects/([a-z][a-z0-9-]{4,28}[a-z0-9])/secrets/`)
)

// batchImageRE is the whole shape of a published batch.image: the Artifact
// Registry host, the anchor's project, and then a path of name components —
// <repository>/<image>, at least those two, the form the refusals name —
// with an optional tag or digest. The components are baseImageRE's, and they
// are here for the reason the repository check exists at all: the project in
// the reference is the anchor's own either way, and the segment
// batchImageRepoRE reads is only a segment. Docker resolves empty, "." and
// ".." segments before it pulls, so
//
//	<host>/<project>//<repository>/<owner>/<image>:<tag>
//	<host>/<project>/./<repository>/<owner>/<image>:<tag>
//	<host>/<project>/<segment>/../<repository>/<owner>/<image>:<tag>
//
// all pass a project check, read a repository that is not the one the image
// comes from — the pull-through among them — and fail to pull, because
// Docker rejects the reference the reader accepted. A reference the tool
// cannot pull is never this installation's job image, so it is refused here,
// before the repository is read: the value is one the writer wrote, and the
// shapes above are not what the converge writes.
var batchImageRE = regexp.MustCompile(`^[a-z][a-z0-9-]*-docker\.pkg\.dev/[a-z][a-z0-9-]{4,28}[a-z0-9]/` +
	imageComponent + `(?:/` + imageComponent + `)+` + `(?::` + imageTag + `)?(?:@` + imageDigest + `)?$`)

// baseImageRE matches what this installation's base_images may name under
// host, in either shape: the copy an earlier release made,
// <host>/fugaro-base/<path> with an optional tag and digest, or this
// installation's pin through the remote repository,
//
//	<host>/fugaro-ghcr/<owner>/fugaro-<kind>:<version>@sha256:<64 hex>
//
// whose digest is required — a bare tag through the proxy would be a shared
// config naming whatever that tag points at, which is exactly what this
// gate exists to stop — and whose owner and tag are the pin's own: exactly
// the owner the config records (its image_source, else the default) and a
// RELEASE version, the marker every reader of a pin works from. The remote
// repository serves all of ghcr.io, so an entry under its ID that is not
// this shape is not "some other base image" a reader may pull as its own —
// it is a path whose owner the publisher chose, and managedVersion would
// call it a custom base and use it. The path's components can't be "." or
// ".." (this value reaches a Dockerfile FROM line), and there is no other
// "@". The ID is taken from the entry's own key rather than spelled out.
func baseImageRE(host, kind, owner string) *regexp.Regexp {
	return regexp.MustCompile(`^` + regexp.QuoteMeta(host+"/"+infra.BaseRegistry+"/") +
		imageComponent + `(?:/` + imageComponent + `)*` + `(?::` + imageTag + `)?(?:@` + imageDigest + `)?$` +
		`|^` + regexp.QuoteMeta(host+"/"+infra.GhcrRegistry+"/"+owner+"/fugaro-"+kind) +
		`:` + releaseVersionRE + `@` + imageDigest + `$`)
}

// sharedTopLevel checks the YAML's shape, which the converge's Marshal
// fixes: one document holding a mapping, with no anchor, alias, merge key,
// explicit tag or repeated key anywhere (an alias or merge key could carry
// a value past the key checks; a tag could make a key read differently
// here and in Parse). It returns the top-level scalars by key.
func sharedTopLevel(data []byte) (map[string]string, error) {
	dec := yaml.NewDecoder(bytes.NewReader(data))
	var doc yaml.Node
	if err := dec.Decode(&doc); err != nil {
		return nil, fmt.Errorf("is not valid YAML: %q", err.Error())
	}
	var more yaml.Node
	if err := dec.Decode(&more); !errors.Is(err, io.EOF) {
		return nil, errors.New("holds more than one YAML document")
	}
	if doc.Kind != yaml.DocumentNode || len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode {
		return nil, errors.New("is not a YAML mapping")
	}
	if err := checkSharedNode(&doc); err != nil {
		return nil, err
	}
	root := doc.Content[0]
	top := map[string]string{}
	for i := 0; i+1 < len(root.Content); i += 2 {
		if v := root.Content[i+1]; v.Kind == yaml.ScalarNode {
			top[root.Content[i].Value] = v.Value
		} else {
			top[root.Content[i].Value] = ""
		}
	}
	return top, nil
}

func checkSharedNode(n *yaml.Node) error {
	if n.Kind == yaml.AliasNode || n.Anchor != "" {
		return fmt.Errorf("uses a YAML anchor or alias (line %d), which the converge never writes", n.Line)
	}
	if n.Style&yaml.TaggedStyle != 0 {
		return fmt.Errorf("uses an explicit YAML tag %q (line %d), which the converge never writes", n.Tag, n.Line)
	}
	if n.Kind == yaml.MappingNode {
		seen := map[string]bool{}
		for i := 0; i+1 < len(n.Content); i += 2 {
			k := n.Content[i]
			switch {
			case k.Kind != yaml.ScalarNode:
				return fmt.Errorf("has a key that is not a plain value (line %d)", k.Line)
			case k.Value == "<<" || k.Tag == "!!merge":
				return fmt.Errorf("uses a YAML merge key << (line %d), which the converge never writes", k.Line)
			case seen[k.Value]:
				return fmt.Errorf("repeats the key %q (line %d)", k.Value, k.Line)
			}
			seen[k.Value] = true
		}
	}
	for _, c := range n.Content {
		if err := checkSharedNode(c); err != nil {
			return err
		}
	}
	return nil
}

// fetchSharedConfig is project name's shared config, read from the runs
// bucket of GCP project gcp (fugaro-runs-<gcp>) and validated
// (ParseShared), through the cache (docs/shared-config/spec.md §6): a
// cache entry of this very bucket is used as is for SharedFreshFor, except by a
// launch (withoutFreshCache); otherwise the bucket is read again, and only when it can't be reached at all
// does an entry up to SharedOfflineFor old stand in, with note saying so.
// Every other failure (no access, no marker, a marker of another project,
// no object, an invalid one) drops the cache and is returned.
func fetchSharedConfig(ctx context.Context, getenv func(string) string, now time.Time, name, gcp string) (*localcfg.Config, string, error) {
	// Both go into a bucket name and a file path: checked before either
	// is built.
	if !config.GCPProjectRE.MatchString(gcp) {
		return nil, "", userErr("%q is not a GCP project ID", gcp)
	}
	if !config.ProjectNameRE.MatchString(name) {
		return nil, "", userErr("%q is not a project name", name)
	}
	bucket := "fugaro-runs-" + gcp
	anchor := SharedAnchor{Name: name, GCPProject: gcp, Bucket: bucket}
	// What THIS machine records is the other half of the owner check
	// (design §10.7, DECIDED (i)); best effort, because a machine with no
	// local config for this project is exactly the reader the shared config
	// exists for.
	if lc, _, err := localcfg.LoadProject(getenv, name); err == nil && lc != nil && lc.GCPProject == gcp {
		anchor.ImageSource = lc.ImageSource
	}
	cached, ok := localcfg.LoadSharedCache(getenv, name)
	ours := ok && cached.GCPProject == gcp && cached.Bucket == bucket
	if ours {
		c, err := parseFetched([]byte(cached.YAML), anchor, cached.Project)
		switch {
		case err != nil:
			// A cache that fails validation is never used again.
			_ = localcfg.DropSharedCache(getenv, name)
			ours = false
		case cached.Fresh(now) && !skipsFreshCache(ctx):
			return c, "", nil
		}
	}
	c, gen, data, fromDoc, err := readBootstrap(ctx, anchor, true)
	if err == nil {
		// Best effort: the next command reads the bucket again.
		_ = localcfg.SaveSharedCache(getenv, name, localcfg.SharedCacheEntry{GCPProject: gcp, Bucket: bucket, Generation: gen, CheckedAt: now, YAML: string(data), Project: fromDoc})
		return c, "", nil
	}
	if isUnreachable(err) && ours && cached.UsableOffline(now) {
		if c, perr := parseFetched([]byte(cached.YAML), anchor, cached.Project); perr == nil {
			return c, fmt.Sprintf("using the cached shared config of project %s, %s old: gs://%s is unreachable", name, ageDays(now.Sub(cached.CheckedAt)), bucket), nil
		}
	}
	// Content that was refused, or a marker or object that is gone, must
	// not leave a usable cache. A cancel, a server error, a refused access
	// or an unreachable bucket past the allowance says nothing against the
	// entry: it is kept (and not used).
	var gone sharedGone
	if errors.As(err, &gone) {
		_ = localcfg.DropSharedCache(getenv, name)
	}
	return nil, "", err
}

type skipFreshCacheKey struct{}

// withoutFreshCache makes fetchSharedConfig read the bucket whatever the cache's
// age; an unreachable bucket still falls back to the cache.
func withoutFreshCache(ctx context.Context) context.Context {
	return context.WithValue(ctx, skipFreshCacheKey{}, true)
}

func skipsFreshCache(ctx context.Context) bool {
	v, _ := ctx.Value(skipFreshCacheKey{}).(bool)
	return v
}

// parseFetched reads a cached object as the object it was read from.
func parseFetched(data []byte, a SharedAnchor, project bool) (*localcfg.Config, error) {
	if project {
		return parseProjectDoc(data, a)
	}
	return ParseShared(data, a)
}

// sharedGone marks a fetch failure that invalidates the cached shared
// config: the marker or object refused or no longer there.
type sharedGone struct{ error }

func (g sharedGone) Unwrap() error { return g.error }

// gone marks err as a sharedGone.
func gone(err error) error { return sharedGone{err} }

// ageDays is d in whole days, for a note.
func ageDays(d time.Duration) string {
	switch days := int(d / (24 * time.Hour)); days {
	case 0:
		return "less than a day"
	case 1:
		return "1 day"
	default:
		return fmt.Sprintf("%d days", days)
	}
}

// readSharedFromBucket reads and checks the project marker the way
// checkCloudName does (at most markerMaxBytes, version 1, a project name,
// and name and GCP project equal to the anchor's), then reads the shared
// config object (at most localcfg.SharedMaxBytes) and validates it with
// ParseShared. It returns the config, the object's generation and its
// bytes.
func readSharedFromBucket(ctx context.Context, a SharedAnchor) (*localcfg.Config, int64, []byte, error) {
	c, gen, data, _, err := readBootstrap(ctx, a, false)
	return c, gen, data, err
}

// readBootstrap is readSharedFromBucket that, with project set, reads the
// project document first (R13) and falls back to the legacy copy only when
// there is none: a document that is there and refused is refused, never
// papered over by an older copy. fromDoc says which object the config is.
func readBootstrap(ctx context.Context, a SharedAnchor, project bool) (c *localcfg.Config, gen int64, data []byte, fromDoc bool, err error) {
	url := "gs://" + a.Bucket
	b, err := sharedBucketOpener(ctx, url)
	if err != nil {
		return nil, 0, nil, false, bucketErr(url, "opening the bucket", err)
	}
	defer b.Close()
	if err := checkMarker(ctx, b, url, a); err != nil {
		return nil, 0, nil, false, err
	}
	if project {
		data, gen, err := b.ReadMaxStrict(ctx, infra.ProjectConfigObject, projectConfigMaxBytes)
		switch {
		case errors.Is(err, blobx.ErrNotExist):
		case errors.Is(err, blobx.ErrTooLarge):
			return nil, 0, nil, false, gone(userErr("%s in %s is over %d KiB; ask an operator to run fugaro config rollback", infra.ProjectConfigObject, url, projectConfigMaxBytes>>10))
		case errors.Is(err, blobx.ErrForbidden) && jobBootstrap(ctx):
			// A job's read grant names its objects, so one it was given before
			// its installation's update answers 403 for this name, present or not.
		case err != nil:
			return nil, 0, nil, false, bucketErr(url, "reading "+infra.ProjectConfigObject, err)
		default:
			c, err := parseProjectDoc(data, a)
			if err != nil {
				return nil, 0, nil, false, gone(userErr("%s in %s: %w", infra.ProjectConfigObject, url, err))
			}
			return c, gen, data, true, nil
		}
	}
	data, gen, err = b.ReadMaxStrict(ctx, infra.SharedConfigObject, localcfg.SharedMaxBytes)
	switch {
	case errors.Is(err, blobx.ErrNotExist):
		return nil, 0, nil, false, gone(userErr("project %s has not published a shared config; ask an operator to run fugaro update (it writes %s to %s)", a.Name, infra.SharedConfigObject, url))
	case errors.Is(err, blobx.ErrTooLarge):
		return nil, 0, nil, false, gone(userErr("%s in %s is over the 64 KiB limit; ask an operator to run fugaro update again", infra.SharedConfigObject, url))
	case err != nil:
		return nil, 0, nil, false, bucketErr(url, "reading "+infra.SharedConfigObject, err)
	}
	c, err = ParseShared(data, a)
	if err != nil {
		return nil, 0, nil, false, gone(userErr("%s in %s: %w", infra.SharedConfigObject, url, err))
	}
	return c, gen, data, false, nil
}

type jobBootstrapKey struct{}

// withJobBootstrap marks a bootstrap read made by a job: a container with no
// checkout and no flag, whose project is $FUGARO_GCP_PROJECT alone.
func withJobBootstrap(ctx context.Context) context.Context {
	return context.WithValue(ctx, jobBootstrapKey{}, true)
}

// jobBootstrap is whether the read is a job's. Only a job reads the legacy copy
// past a 403 on the project document, until `fugaro update` widens its grant; every
// other reader refuses, because a 403 there is a real refusal of access.
func jobBootstrap(ctx context.Context) bool { v, _ := ctx.Value(jobBootstrapKey{}).(bool); return v }

// parseProjectDoc is the read of a project document a teammate bootstraps from.
func parseProjectDoc(data []byte, a SharedAnchor) (*localcfg.Config, error) {
	// Defense in depth: fugaro/ is operator-only (docs/bucket-iam/spec.md §3), but
	// a local key (endpoints, user, bucket_url) must never reach a teammate's or
	// a job's config from a document (R3).
	data, err := withoutDocumentLocalKeys(data, func(m string) { fmt.Fprintln(os.Stderr, m) })
	if err != nil {
		return nil, err
	}
	if err := checkProjectDocument(data, a); err != nil {
		return nil, err
	}
	c, err := parseSharedDoc(withoutUnknownKeys(data), a, true)
	if err != nil {
		return nil, err
	}
	fillFromLayer(c)
	return c, nil
}

// fillFromLayer fills c's entries the way Load does, from this machine's layer.
// The published copy states no provider the layer already says, so a reader of
// it must fill to see what a reader of the local file sees.
func fillFromLayer(c *localcfg.Config) {
	c.FillRepoDefaults(localcfg.LayerProvider(os.Getenv, c.Name, c.GCPProject))
}

// checkMarker reads the project marker the way checkCloudName does (at most
// markerMaxBytes, version 1, a project name, and name and GCP project equal
// to the anchor's).
func checkMarker(ctx context.Context, b *blobx.Bucket, url string, a SharedAnchor) error {
	m, err := readMarker(ctx, b, url)
	switch {
	case errors.Is(err, blobx.ErrNotExist):
		return gone(userErr("no Fugaro installation at %s (it has no %s): check gcp_project in the checkout's fugaro.yaml", url, infra.ProjectMarkerObject))
	case err != nil:
		return err
	case m.Name != a.Name:
		return gone(userErr("the installation at %s is project %s, not %s (%s says so): check project and gcp_project in the checkout's fugaro.yaml", url, m.Name, a.Name, infra.ProjectMarkerObject))
	case m.GCPProject != a.GCPProject:
		return gone(userErr("%s in %s says gcp_project %q, not %s; ask an operator to run fugaro update", infra.ProjectMarkerObject, url, m.GCPProject, a.GCPProject))
	}
	return nil
}

// readMarker is the project marker in b, whose URL is url; a missing one is
// blobx.ErrNotExist, for the caller to say where the project was named.
func readMarker(ctx context.Context, b *blobx.Bucket, url string) (infra.ProjectMarker, error) {
	var m infra.ProjectMarker
	data, _, err := b.ReadMaxStrict(ctx, infra.ProjectMarkerObject, markerMaxBytes)
	switch {
	case errors.Is(err, blobx.ErrNotExist):
		return m, err
	case errors.Is(err, blobx.ErrTooLarge):
		data = nil // not a marker
	case err != nil:
		return m, bucketErr(url, "reading "+infra.ProjectMarkerObject, err)
	}
	if data == nil || json.Unmarshal(data, &m) != nil || m.Version != 1 || !config.ProjectNameRE.MatchString(m.Name) {
		return m, gone(userErr("%s in %s is not a version 1 project marker; ask an operator to run fugaro update", infra.ProjectMarkerObject, url))
	}
	return m, nil
}

// readMarkerName is the name of the Fugaro project installed in gcp, a GCP
// project the person named.
func readMarkerName(ctx context.Context, gcp string) (string, error) {
	url := "gs://fugaro-runs-" + gcp
	b, err := sharedBucketOpener(ctx, url)
	if err != nil {
		return "", bucketErr(url, "opening the bucket", err)
	}
	defer b.Close()
	m, err := readMarker(ctx, b, url)
	if errors.Is(err, blobx.ErrNotExist) {
		return "", userErr("no Fugaro installation in GCP project %s: check the ID", gcp)
	}
	return m.Name, err
}

// bucketErr is a failed read of the runs bucket: a refusal names access
// (a user error), anything else is a remote failure. The cause stays
// wrapped for isUnreachable.
func bucketErr(url, what string, err error) error {
	return bucketErrFor(url, what, "the shared config", err)
}

// bucketErrFor is bucketErr for a read of subject (what the refusal says
// the reader needs a launcher or operator role for).
func bucketErrFor(url, what, subject string, err error) error {
	if isAccessDenied(err) {
		return userErr("no access to %s (%s: %w): reading %s needs a launcher or operator role in the GCP project", url, what, err, subject)
	}
	return remote(fmt.Errorf("%s of %s: %w", what, url, err))
}

// isAccessDenied reports a refusal for lack of access or credentials.
func isAccessDenied(err error) bool {
	if errors.Is(err, blobx.ErrForbidden) {
		return true
	}
	if gcerrors.Code(err) == gcerrors.PermissionDenied {
		return true
	}
	var gerr *googleapi.Error
	if errors.As(err, &gerr) && (gerr.Code == http.StatusForbidden || gerr.Code == http.StatusUnauthorized) {
		return true
	}
	return errors.Is(err, fs.ErrPermission)
}

// isUnreachable reports whether err means the bucket could not be reached
// at all (no route, refused connection, failed name lookup, timeout), the
// one case where a cached shared config may stand in. Any answer from the
// server (a refusal of access above all, but also a not-found or an
// error status) and any validation failure is not: falling back then
// would let a revoked or tampered installation keep working.
func isUnreachable(err error) bool {
	if err == nil || isAccessDenied(err) || errors.Is(err, context.Canceled) {
		return false
	}
	var gerr *googleapi.Error
	if errors.As(err, &gerr) {
		return false // the server answered
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var op *net.OpError
	var dns *net.DNSError
	if errors.As(err, &op) || errors.As(err, &dns) {
		return true
	}
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}
