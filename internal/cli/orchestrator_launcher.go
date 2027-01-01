package cli

import (
	"cmp"
	"context"
	crand "crypto/rand"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/gitprov/httpjson"
	"github.com/dimipaun/fugaro/internal/identitywire"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/recipe"
	"github.com/dimipaun/fugaro/internal/redact"
	"github.com/dimipaun/fugaro/internal/rigor"
	"github.com/dimipaun/fugaro/internal/rtdb"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/safetext"
	"github.com/dimipaun/fugaro/internal/task"
)

// The resident orchestrator's launcher (mobile plan task P5.1d): the same
// launch, started from a container that has no checkout and no local config.
//
// WHY IT IS A SECOND TYPE OVER THE SAME STEPS, AND NOT A SECOND LAUNCH PATH.
// The daemon's launcher above builds the launch it starts: resolveAttemptPlan
// and buildAttemptSpec read the item's repository, its ref and its account out
// of a local config and a checkout, and createTask writes the task the run
// reads. The resident service has neither of those — its container is told six
// names and holds no project file (orchestrator_serve.go) — so it cannot build
// a spec, and it does not have to: the only action it is handed is a re-issue,
// an attempt whose run id is already on the node and whose task a launcher
// before it stored. What is left is the half that can be reused, and it is
// reused whole: retrySpec is `fugaro run --retry`'s own reader of a stored task,
// and launchRun is the command's claim, mint and job start — the three steps
// the design names for this function (always-on-orchestrator.md section 4.2,
// "takes the launch claim, mints the budget token, and starts the job
// execution. That is fugaro run's existing path with a service account behind
// it"). Nothing here starts a run the node does not carry, and nothing here
// builds a task: createTask is the command's and the daemon's, and an attempt
// whose task the runs bucket does not hold is refused below rather than
// rebuilt. What it does write is the one job-writable field it must not trust:
// the stored known_failures, cleared as below.
//
// WHAT IT DELIBERATELY DOES NOT RUN IS THE GATE BLOCK, and the trade is worth
// stating because freshLaunchGates is what the other two launch shapes pass.
// Those gates judge two things this launcher has no hand in: the spec they
// would build (the workflow's kind, the account, the levels, the layer, the
// fields a flag asked for) and the task they would write. Here both halves are
// somebody else's and already done: the
// task was gated by the launch that stored it, and this process neither rebuilds
// it nor writes it. What a skip can cost is bounded and is not a widening: a
// task whose deployed image has since moved under it starts and dies at
// bootstrap on a field its runner cannot read — a spent attempt of a run whose
// execution the launch record then reports — and never a run on a job the gates
// would have refused for a reason about this launch, because the job, the
// variant, the marker and the sealed token are decided by launchRun itself,
// which is the same code the command runs. The caps are the plan's:
// ResidentRequests hands this launcher only re-issues, which planNode's own
// reason is that they spend nothing a cap is there to bound (an attempt that
// was committed and counted before this process woke). A release that wants the
// gate block here too is a change of behaviour over this one, and it belongs to
// whoever owns the deployment that asks for it.
//
// A recorded account is no question for a container: a resident container
// holds no project file and sees no `claude_accounts`, and a task that recorded
// a named account still launches, because the routing table picks a run's
// credential and the recorded name chooses nothing (claudeAccountFor;
// TestResidentLauncherRunsATaskRecordedOnANamedAccount pins it).
type residentLauncher struct {
	// open is the environment each launch starts through, and it is opened
	// per launch rather than once: the config it carries is written with the
	// identity the stored task names (below), and one config shared by the
	// passes of a service that Cloud Run may run two of at once would be two
	// launches attributing each other's run. The opener copies the
	// deployment's config for the same reason, so what a launch writes is
	// never the next launch's.
	open func(ctx context.Context) (*cloudEnv, error)
}

// residentPass is the resident launcher of ONE pass: the launcher the service
// was built with, plus the record the pass planned from, which is what its ask
// for a run's identity has to name an attempt out of (D3136).
//
// WHY THE ATTEMPT IS RESOLVED HERE AND NOT IN THE LAUNCHER. The launcher is
// built once, when the service starts, and a pass reads the node afresh every
// tick; the attempt of a re-issue is a fact of the RECORD (orchestrator.State)
// the plan was derived from, and Starter.Launcher is handed only a spec and a
// run id (orchestrator.Launcher). So the pass carries its record beside the
// launcher for the one call the carrying makes, and the resolution is the
// pass's own rather than a second read of the node: what is read here is the
// same value the plan's ActionReissue was derived from, in the same tick.
//
// The attempt travels to the launcher's own ask ON THE CONTEXT
// (withIssuerAttempt), which is how every other per-launch fact of this command
// crosses that interface — the repository's document and the forge read cache
// are both installed the same way (withLaunchDocument, withServiceReadCache) —
// and it is per request rather than per pass because one pass re-issues one
// attempt per item it reads.
type residentPass struct {
	// launch is the service's own launcher, which is the resident one in
	// production (orchestratorServiceConfig) and a test's stand-in where a test
	// drives the carrying itself.
	launch orchestrator.Launcher
	state  orchestrator.State
}

var (
	_ orchestrator.Launcher         = residentPass{}
	_ orchestrator.FollowUpLauncher = residentPass{}
	_ orchestrator.FollowUpLauncher = (*residentLauncher)(nil)
)

// Launch is orchestrator.Launcher over the pass's own record: the attempt is
// read out of it, installed for the ask, and the launch is the launcher's own.
func (p residentPass) Launch(ctx context.Context, spec orchestrator.Spec, runID string) (string, error) {
	attempt, err := residentAttempt(p.state, spec.ItemID, runID)
	if err != nil {
		return "", err
	}
	return p.launch.Launch(withIssuerAttempt(ctx, attempt), spec, runID)
}

// LaunchFollowUp is Launch for an intent that names a pull request. A launch
// stand-in that follows nothing up is refused, never asked to Launch it.
func (p residentPass) LaunchFollowUp(ctx context.Context, req orchestrator.FollowUpRequest) error {
	f, ok := p.launch.(orchestrator.FollowUpLauncher)
	if !ok {
		return errors.New("this resident launcher starts no follow-up")
	}
	attempt, err := residentAttempt(p.state, req.Spec.ItemID, req.RunID)
	if err != nil {
		return err
	}
	return f.LaunchFollowUp(withIssuerAttempt(ctx, attempt), req)
}

// residentAttempt is the attempt a resident pass is re-issuing, read off the
// record the pass planned from: the open intent of the item the item id names,
// held to the run id the plan is starting it under.
//
// It is the record half of what the issuer will hold the ask to
// (orchestrator.ReissuableAttempt, which LM24 asks of the same node), and it is
// deliberately the same two facts: the open intent — the one attempt of the item
// that has not reported, which is the one a plan re-issues (openIntentOf) — and
// the run id that intent recorded. A record that carries no open intent, or one
// under another run id, is refused here rather than asked about, so a launch
// cannot name an attempt the node does not hold: a request the pass derived from
// a record this cannot be read back out of is a bug in the pass, and the issuer
// would refuse it in the same words one round trip later.
//
// WHY NOT "" AND LET THE ISSUER DECIDE. Because "" is a shape the contract does
// NOT admit for this class (an orchestrator's ask that names no attempt is
// refused, D3136): a launch that asked without one would spend its retries and
// fail with a sentence about the ask rather than about this record.
func residentAttempt(s orchestrator.State, itemID, runID string) (identitywire.AttemptID, error) {
	for _, it := range s.Intents {
		if orchestrator.IntentItem(it.ID) != itemID || it.Outcome != "" {
			continue
		}
		if it.RunID != runID {
			return "", userErr("the record of the item %s carries the attempt %s under the run %s, and this launch is starting %s: a resident pass starts the attempt its own node recorded and no other, so nothing was started. A run whose task the bucket holds and whose node records another run id is one the daemon has moved on from — patch the item's attempt so that it names this run, or launch it from a machine of your own (fugaro run --retry %s)", oneLine(itemID), oneLine(it.ID), task.ShortRun(oneLine(it.RunID)), task.ShortRun(oneLine(runID)), runID)
		}
		attempt := identitywire.AttemptID(it.ID)
		if !attempt.Valid() {
			return "", userErr("the record of the item %s carries the attempt %q, which is not a reference the installation's credentials service reads (an item id, a colon and the attempt's number): this launch's ask names it, so nothing was started — patch the item's attempt to a well-formed one", oneLine(itemID), oneLine(it.ID))
		}
		return attempt, nil
	}
	return "", userErr("the record of the item %s carries no open attempt, and a resident pass starts an attempt its own node recorded: nothing was started. The node has moved on from this run id (%s), so wait for the next patch of the item, or launch it from a machine of your own (fugaro run --retry %s)", oneLine(itemID), task.ShortRun(oneLine(runID)), runID)
}

// residentService is the installation's published record of its credentials
// service — the URL this launch asks for its run's identity at, and the
// repositories' records of the roots applied with it on, which is the rest of
// the switch the launch judges that ask by (cloudEnv.serviceConfig). It is read
// from the SHARED CONFIG — the published record of the installation, in the runs
// bucket the launch already holds open — because the container is told six
// names and the service's URL is not one of them (orchestrator_serve.go's
// header counts them; orchestrator.tf sets them), while a person's launch reads
// the same facts out of the config their own machine holds
// (configuredCredentialsServiceURL, and the repository's own entry).
//
// A READ THAT GIVES NOTHING IS R7'S FIRST ANSWER AND NOT A FAULT, and that is
// what the three silent branches below are: no object published, a document
// this release cannot validate (ParseShared's anchor — another installation's
// name, project or bucket, or a shape it refuses), or a bucket that did not
// answer. All three leave the launch with no service it can reach, which is the
// installation the bridge is FOR: the launch signs the run's identity locally as
// it did before the service existed, and an installation that really has one
// answers that mint with IAM's own refusal, which the launch rewraps into the
// fix (launchMinterRefusal, LM14's row being gone). The alternative — refusing
// the re-issue — would take a resident pass down for a bucket hiccup on
// installations that carry no service at all, which is every installation this
// release can still serve.
//
// A document that IS refused is read as that same absence rather than as an
// error to act on, and the reader a person has for it is the CLI's own: a
// `fugaro` command refuses a shared config it cannot validate, by name, at the
// moment it reads one. What must not happen is the opposite direction — a fact
// taken out of a document that names another installation — and ParseShared's
// anchor is what prevents it: the bucket, the project and the name are the
// three fields it holds to the reading machine's own, so a document from
// elsewhere arrives here as `refused` and contributes nothing.
func residentService(ctx context.Context, env *cloudEnv) *localcfg.Config {
	lc := env.lc
	shared, _, err := readShared(ctx, env.bucket, SharedAnchor{
		Name: lc.Name, GCPProject: lc.GCPProject, Bucket: lc.RunsBucketName(), ImageSource: lc.ImageSource,
	})
	if err != nil {
		return nil
	}
	return shared
}

// Launch starts the run the node recorded, over the command's own launch.
//
// The request it reads is the run's stored record and not the spec it is
// handed: the spec is the item's declaration (orchestrator.SpecOf), and what
// launchRun starts is the task the earlier launcher stored — which is what
// makes this a re-issue of one attempt rather than a launch of an item. The
// two are held to each other all the same — the item's repository and every
// other field of its declaration the task stores (residentRunIsTheItems) — so
// the run this returns is the run the node's own record asks for and not merely
// the one whose id it happens to name, over a task the run's own job account
// could have rewritten since.
func (l *residentLauncher) Launch(ctx context.Context, spec orchestrator.Spec, runID string) (string, error) {
	return l.start(ctx, spec, runID, false)
}

// LaunchFollowUp starts the stored follow-up of the pull request spec.PR. A
// refusal is a plain error, not ErrFollowUpRefused: this pass writes nothing,
// so it cannot abandon the intent, and the reason has to reach the log.
func (l *residentLauncher) LaunchFollowUp(ctx context.Context, req orchestrator.FollowUpRequest) error {
	if req.Spec.PR <= 0 {
		return userErr("the follow-up of item %s names no pull request", oneLine(req.Spec.ItemID))
	}
	_, err := l.start(ctx, req.Spec, req.RunID, true)
	return err
}

func (l *residentLauncher) start(ctx context.Context, spec orchestrator.Spec, runID string, followUp bool) (string, error) {
	// A container has no checkout, and this launch must not read one if a
	// deployment ever gives it one: every reader below that could reach a
	// working tree — the document, the account, the job decision — is a
	// reader of the repository's own bytes, and the resident service reads
	// them from the bucket or not at all (the daemon's Launch installs the
	// same switch for the same reason).
	ctx = withoutCheckout(ctx)
	// One read of the repository's document at the forge for this whole
	// launch, installed before any reader of it: the same cache finishLaunch
	// and the daemon's launch install, and for the same reason.
	ctx = withServiceReadCache(ctx)
	env, err := l.open(ctx)
	if err != nil {
		return "", err
	}
	// And closed on every way out of this launch, which is the half the
	// daemon's launcher does not need: that one opens its environment once, at
	// start-up, and holds it for the daemon's life, while this opener builds
	// one PER LAUNCH (cloudEnv's own Close releases the bucket and the records
	// client the opener opened). A resident instance may serve passes for
	// hours and start a run per re-issue it reads, so an environment per
	// launch that nothing released is a bucket per launch held open until the
	// instance dies — which is what every production caller that opens one
	// does with it (run.go's own launch, watch.go's loop, imagecheck.go).
	defer env.Close()
	// THE THREE FACTS OF THE ASK THIS CONTAINER HAS TO BE TOLD (LM6 of
	// docs/launcher-does-not-mint), and they are three because a container is
	// not a person: who the launch is (its own account's token, not a person's
	// gcloud), WHERE the issuer is and which repositories it serves (the record
	// the installation published, which its own config carries neither half of —
	// the six names it is told are not one), and WHICH attempt it re-issues
	// (D3136, set by residentPass on the copy it calls this on).
	//
	// They are set before anything of the launch is read or written below, and
	// before launchRun — which is where the ask is made and where the launch's
	// own claim, declaration and record come after it (R5). The registry the
	// launch has already written nothing to is the point: a service unreachable
	// or refusing leaves no claim to release and no record to clean, because
	// nothing of the run exists yet.
	env.identity = residentIdentity
	env.launchService = residentService(ctx, env)
	env.issuerAttempt = issuerAttemptOf(ctx)
	// retrySpec is the command's --retry reader: the run is located in the
	// runs bucket by the id the node recorded (a bare id, which is the
	// whole-bucket listing the launcher's own binding exists for, so a
	// repository this deployment cannot name is still reachable), its task is
	// read, and the refusals a stored task meets — an A/B arm, a report run,
	// an account the repository may no longer use — are the command's own,
	// in the command's words.
	slug, ts, digest, err := retrySpecDigest(ctx, env, runID)
	if err != nil {
		return "", err
	}
	var chain *prChain
	if followUp {
		// Asked before resolvePR, which would refuse a started run for the
		// branch lock it holds itself.
		s := runstore.Open(env.bucket.Bucket, slug, runID)
		if started, err := followUpStarted(ctx, env, s, slug, &task.Spec{RunID: runID, PlanTask: spec.PlanTask}, ts); err != nil {
			return "", err
		} else if started {
			return runID, nil
		}
		if chain, err = resolvePR(ctx, env, spec.Repo, slug, spec.PR, runID, false, nil); err != nil {
			return "", err
		}
	}
	if err := residentRunIsTheItems(spec, slug, ts, digest, chain); err != nil {
		return "", err
	}
	// The repository's document is deliberately NOT installed here, and the
	// call the command and the daemon make is absent because it would be a
	// no-op that reads as an effect: withLaunchDocument answers a launch
	// whose working tree cannot give a fugaro.yaml out of the checkout's own
	// OBJECTS, and a container has no checkout — with withoutCheckout above,
	// checkoutRoot is "" for every repository, and that function's own rule
	// leaves such a launch alone (its doc says the same for the daemon, whose
	// launches are this shape). What reads a document below is therefore the
	// job decision, and it reads the repository's at the ref over the
	// installation's credentials service (launchProjectJobFor ->
	// launchConfigWhereTheTreeGivesNone -> repoConfigAtTheRef, spec.md's
	// source 3, D902) — a service this account never calls (Q13, section
	// 4.3). A project that published no profile decides the per-repository
	// job from that same function's (nil, nil) without a document at all,
	// which is the case a launch of this deployment can serve; a repository
	// whose document has to be read at the ref is refused, every tick, with
	// the command's own refusal (orchestrator_serve.go's header is where the
	// gap is named).
	// The identity this launch mints the run's budget token under, and the
	// one name a container cannot answer for itself. `Me` would reach for git
	// config in a container that has neither a person nor a checkout, and a
	// resident launch is not nobody's: the task says who asked for the run
	// (requested_by, written by the launch that stored it), the launch record
	// this launch writes carries that same name, and the token's RB claim says
	// it too rather than a service account's. So the config this launch's env
	// carries is given that name here, on a config the opener made for this
	// launch alone.
	//
	// The claim is not decoration and not only attribution: every budget entry a
	// run writes is tied to it by the database's own rules, whose RBOK requires
	// the entry's requestedBy to equal the token's rb claim, so the name decides
	// whose spend the registry records and what the cost views show. It grants
	// nothing — the token's reach is its own grant, and the name is compared
	// rather than consulted — and it is not a name this launcher can check: the
	// task it reads is the bucket's, written by the run's own account as much as
	// by the launch, so a rewritten task chooses the attribution. What the item
	// could bind it to does not exist (a work item carries no requester, and the
	// approver on the node is not handed to a launcher), which is why this is
	// named in the pull request's open design question beside the evidence a
	// re-issue would have to wait for, and not fixed with a gate here.
	if ts.RequestedBy == "" {
		return "", userErr("run %s/%s names nobody who asked for it, and a resident launch gives the run the budget identity of the person its own record carries: the task's requested_by is the name the run's own launch record is written with, and this service will not mint a run's identity under a name it invented. Launch it from a machine of your own (fugaro run --retry %s/%s), or patch the item's attempt so that it names a run whose task does", slug, runID, slug, runID)
	}
	env.lc.User = ts.RequestedBy
	// The launch that already went, asked before the restamp below and for the
	// same reason the daemon's launcher and `fugaro run` ask it (prepare,
	// finishLaunch): a resident pass re-issues on every tick, so a tick that
	// finds the run already started starts nothing and must touch nothing —
	// its task.json is the live run's own job account's while it goes, and the
	// restamp writes that object. What is left of such a tick is the report
	// that the launch went, which launchRun makes.
	s := runstore.Open(env.bucket.Bucket, slug, runID)
	prior, err := existingLaunch(ctx, env, s, ts)
	if err != nil {
		return "", err
	}
	if prior == nil {
		if err := env.holdGateOf(ctx, slug, ts.Repo); err != nil {
			return "", err
		}
		ctx = withHoldClear(ctx, slug)
	}
	// A stored list is never trusted, and known_failures is one of the fields
	// the item carries no counterpart for (residentRunIsTheItems): a run's job
	// account can write it, so a planted list would otherwise reach the runner,
	// which reads the field whatever the recipe. This launcher runs no gate that
	// read CI, so it carries no list of its own — only the fix_ci mark is
	// inherited, as any launcher inherits it (D5407, D5413) — and it is written
	// back, not merely cleared from the in-memory spec: the runner reads the
	// stored task. One the intent names by its digest is the daemon's own writing,
	// and rewriting it would make it another task.
	if prior == nil && ts.KnownFailures != nil && spec.TaskDigest == "" {
		fix := ts.KnownFailures.FixCI
		ts.KnownFailures = nil
		if fix {
			ts.KnownFailures = &task.KnownFailures{FixCI: true}
		}
		if err := restampKnownFailures(ctx, env, s, ts, launchWarn); err != nil {
			return "", err
		}
	}
	res, err := launchRun(ctx, env, slug, ts, time.Now())
	if err != nil {
		return "", err
	}
	return res.RunID, nil
}

// residentRunIsTheItems refuses a run whose stored task is not the item's own
// declaration: the node records the attempt's run id, and this service locates
// that run in the bucket by the id alone (retrySpec, a bare run id), so a node
// whose item names one repository and whose run id belongs to another would
// otherwise start the other repository's run. It is the same fence the starter
// keeps on the id: what is started is the attempt the record names, and the
// record here is the item beside the run id as well as the id itself.
//
// AND THE REPOSITORY IS NOT THE WHOLE OF THE DECLARATION, WHICH IS THE POINT.
// The task in the runs bucket is the run's own job account's to write — that
// account may rewrite a task.json, and forge a launch.json, and SECURITY.md's
// "Runs of one repository can see each other" is where the reach is stated —
// and a resident pass starts what it reads there without the gate block the
// header above argues away. An approved run id therefore says nothing about the
// task that answers to it at this tick, so a fence that read the repository
// alone would leave the rest of the declaration — the brief a person approved,
// its title, its plan task, its tier, its ticket, its recipe — open to whatever
// that object says. Every field the item carries and the stored task also
// stores is therefore compared, and a difference refuses the re-issue: what a
// resident pass starts is the attempt the item was approved as, or nothing. A
// field the item does not carry is compared all the same, "" against "", so a
// task that added one of those is refused too.
//
// AND THE FIELDS NO LAUNCH OF THE ITEM CAN WRITE ARE REFUSED BY THEIR PRESENCE.
// The comparison above covers what the two records both carry; the rest of a
// stored task is the task's alone, and the launch this attempt comes from — the
// daemon's, which builds it from the item's fields and the installation's
// configuration and passes no flag at all (orchestratorLauncher, buildAttemptSpec)
// — writes none of them. Every one of them is a field a launch writes only when
// it was asked to with a flag or by the command that made it (--owner-ruled,
// --pr, --change-set, --attach, --review-levels, --security, --path,
// --mode, --engine, --max-*, and the follow-up and review marks beside them), so a stored
// task carrying one is a task that launch did not write whatever the compared
// fields say, and the fence refuses it rather than start it unexamined. What such
// a field would buy is what makes the rule worth having: an owner's ruling is
// text the runner appends to the brief and to the review prompt,
// attached inputs and reports are files the run reads, and the marks and the
// limits decide the job variant, the model and the clock the launch had chosen.
// It is a refusal and not a comparison because the item carries no counterpart to
// compare with, and a field no item can express is a field no approval covers.
//
// WHAT THIS CANNOT SEE, AND WHY. The item's declaration carries the recipe by
// NAME and no text: the body is resolved at the launch, so a task carrying a
// different recipe body under the same name is not a difference here — and one
// that carries a project or catalog recipe's body carries text no comparison
// here reads, while a repository recipe's body is read by the run's own job at
// the run's own ref. The item's id is compared by nothing at all: task.json
// carries no item id, and the join between the two records is the run id the
// item itself holds.
//
// The other fields this fence cannot reach are the ones the launch itself
// RESOLVES from the installation rather than reading off the item: the ref and
// the base branch the repository's configuration names, the workflow that
// decides the job, the project layer and skill set the launch embeds, the mode the resolved
// recipe carries, the account a named token mounts, the author the launch
// records, the release the launch stamps (cli_version), the failing tests it
// read from CI (known_failures), and an override of the run's wall clock. An honest task carries them
// and no item does, so they are neither compared nor refused — refusing them
// would refuse every honest re-issue — and what a rewritten one could do with
// them (a run on another ref, on the job of another workflow, under a layer or a
// mode of another's choosing) is named in the pull request's open design
// question beside the evidence a re-issue would have to wait for. Identity is
// the last of them and the sharpest: requested_by is the name the task names,
// and this launcher mints the run's budget token under it and writes the launch
// record with it, so a rewritten task chooses the attribution the rules then
// tie every budget entry to (RBOK: an entry's requestedBy must equal the token's
// rb claim) without gaining an access the token's grant does not already carry.
//
// A FOLLOW-UP IS ADMITTED ONLY BOUND TO ITS INTENT (R9): chain is what
// resolvePR says of the intent's pull request, nil for an item's own launch,
// and the task's pr, branch, previous_run, ref and base_branch must be exactly
// those (resolvePR never answers an empty ref).
//
// AN INTENT THAT NAMES ITS TASK'S DIGEST settles all of it at once
// (residentRunIsTheIntents): the bytes are the daemon's own.
func residentRunIsTheItems(spec orchestrator.Spec, slug string, ts *task.Spec, digest string, chain *prChain) error {
	want, err := task.CanonicalRepo(spec.Repo)
	if err != nil {
		return userErr("the item of run %s/%s names no repository this release can read (%v), and a resident launch starts what the item and the run's own task agree on", slug, ts.RunID, err)
	}
	got, err := task.CanonicalRepo(ts.Repo)
	if err != nil {
		return userErr("run %s/%s holds the task of %s, whose repository this release cannot read (%v)", slug, ts.RunID, oneLine(ts.Repo), err)
	}
	if got != want {
		return userErr("the item of run %s/%s is %s's, and the run's stored task is %s's: a resident launch starts the attempt the node recorded, and the record it acts on is the item and the run id together — nothing was started", slug, ts.RunID, oneLine(spec.Repo), oneLine(ts.Repo))
	}
	if spec.Kind != "" || spec.TaskDigest != "" {
		return residentRunIsTheIntents(spec, slug, ts, digest, chain)
	}
	// The recipe is one of the two fields whose sides are not the same shape (the
	// ticket below is the other): an item NAMES a recipe, and a task carries what
	// the launch resolved it to — nil for the catalog default, which
	// taskRecipeEmbedding stores as no recipe at all so that a default run needs
	// no newer runner (recipes_resolve.go) — so the default is the name both
	// sides stand for when neither says one.
	wantRecipe, gotRecipe := cmp.Or(spec.Recipe, recipe.DefaultName), orchestrator.StoredRecipe(ts)
	// The external ticket is the other such pair, with a THIRD state, and it is
	// not a bug in the launch that writes it: the daemon's launch copies the
	// item's id into the task, and a launch that could not carry it drops it
	// rather than refusing the attempt. So a stored
	// task carrying no ticket where the item names one is a task a launch really
	// wrote, and refusing it would strand an approved attempt on every tick. An
	// empty task field is read as the item's own; a task naming a DIFFERENT
	// ticket is refused like any other field, and so is one naming a ticket the
	// item does not. What that admits is an attacker clearing the ticket, and
	// the ticket is a link in the pull request's body and nothing else (the
	// runner's only reader of the field is prflow's Fixes line): the fields
	// around it are the attempt itself.
	storedTicket := ts.External
	if storedTicket == "" {
		storedTicket = spec.External
	}
	// The rest of the declaration, field by field, over exactly the pairs
	// buildAttemptSpec makes: the item's brief, title, plan task and rigor tier
	// are written into the task straight through, the external ticket is set on
	// the way out, and the recipe is stored by name.
	itemText, storedText := spec.Brief, ts.Task
	if spec.BriefSHA256 != "" {
		// A long brief's item holds the text's hash.
		itemText, storedText = spec.BriefSHA256, briefSHA256(ts.Task)
	}
	for _, f := range []struct {
		item, stored, what string
	}{
		{itemText, storedText, "task text"},
		{launchTitle(spec.Title), ts.Title, "title"},
		{spec.PlanTask, ts.PlanTask, "plan task"},
		{spec.RigorTier, string(ts.Tier), "rigor tier"},
		{spec.External, storedTicket, "external ticket"},
		{wantRecipe, gotRecipe, "recipe"},
	} {
		// Neither side is quoted: the task is the untrusted half, and a person
		// reading the line needs the FIELD that moved, not two long briefs.
		if f.stored != f.item {
			return userErr("the item of run %s/%s and the task the runs bucket holds for it disagree about the %s: a resident pass starts the attempt the item was approved as, and that task is the run's own to write, so a task that no longer says what the item says is one no launch gated — nothing was started", slug, ts.RunID, f.what)
		}
	}
	var inputs []task.PublicationInput
	for _, in := range spec.PublicationInputs {
		inputs = append(inputs, task.PublicationInput{Name: in.Name, Version: in.Version, Run: in.Run, Repo: in.Repo, PR: in.PR})
	}
	if !slices.Equal(inputs, ts.PublicationInputs) {
		return userErr("run %s/%s: the stored task and its item disagree about the publication inputs; nothing was started", slug, ts.RunID)
	}
	var bumps []task.ReleaseBump
	for _, b := range spec.ReleaseBump {
		bumps = append(bumps, task.ReleaseBump{Name: b.Name})
	}
	if !slices.Equal(bumps, ts.ReleaseBump) {
		return userErr("run %s/%s: the stored task and its item disagree about a release bump; nothing was started", slug, ts.RunID)
	}
	for _, f := range []struct {
		item, stored []string
		what         string
	}{
		{spec.Context, ts.ContextRepos, "context repositories"},
		{spec.Publish, ts.Publish, "publish request"},
	} {
		if !slices.Equal(f.item, f.stored) {
			return userErr("the item of run %s/%s and the task the runs bucket holds for it disagree about the %s: a resident pass starts the attempt the item was approved as, and that task is the run's own to write, so a task that no longer says what the item says is one no launch gated — nothing was started", slug, ts.RunID, f.what)
		}
	}
	// And the fields no launch of an item writes, refused by their presence
	// (the paragraph above the function is why): the item cannot express one, so
	// there is nothing to hold it to, and the only launch whose task this pass
	// may start writes none of them.
	for _, f := range []struct {
		set  bool
		what string
	}{
		{ts.OwnerRuled != "", "an owner ruling"},
		// Before the follow-up entry below, which such a task always also
		// trips: a resumed run's task is a follow-up's too (task.Spec.Resumes
		// holds branch, pr and previous_run beside it), so the entry that
		// fires first is the one that names what the task really is. The
		// resume launch is not an item-driven one — what re-issues a paused
		// run is the resident orchestrator's own path, which reads the pause
		// the credentials service wrote and not this item's declaration
		// (PR4, D3189) — so a task carrying `resumes` is a task no launch of
		// THIS item wrote, exactly as the follow-up fields above it are.
		{ts.Resumes != "", "a resumed run's pause"},
		{spec.PR == 0 && (ts.Branch != "" || ts.PR != 0 || ts.PreviousRun != "" || ts.PreviousRunNewest), "the pull request of a follow-up"},
		{len(ts.ReviewPRs) > 0, "review pull requests"},
		{ts.ChangeSet != nil, "a change set"},
		{len(ts.Inputs) > 0, "attached inputs"},
		{len(ts.Reports) > 0, "stored reports"},
		{ts.AB != nil, "an A/B arm"},
		{ts.Mutate != nil, "a mutation list"},
		{ts.Paths != nil, "declared paths"},
		{ts.Rigor != "" && !(ts.Rigor == rigor.Critical && chain != nil && chain.Rigor == ts.Rigor), "a requested rigor mode"},
		{ts.Promote != nil, "a promote pass"},
		{ts.Batch != "", "a batch label"},
		{ts.ReviewLevels != nil, "review levels"},
		{ts.VerifyRun != "" || ts.VerifyPackages != "", "a verify scope"},
		{len(ts.ShardEnv) > 0, "test shard variables"},
		{ts.WriteReadonly, "a read-only paths exemption"},
		{ts.ExpectedScope != nil, "an expected scope"},
		{ts.FollowUpOf != nil, "a follow-up link"},
		{ts.ModelGrade != "", "a model grade"},
		{ts.Engine != "", "an engine name"},
		{ts.ReviewClass, "the review class"},
		{ts.CompressionOff, "a compression override"},
		{ts.Debt, "the debt mark"},
		{ts.Security, "the security mark"},
		{ts.Draft, "a draft request"},
		{ts.ReviewSpec != nil, "a review spec"},
		{ts.FromFindings || ts.OwnText != "", "a findings follow-up"},
		{ts.Overrides.ReviewRounds != nil || ts.Overrides.MaxBudgetUSD != nil || ts.Overrides.Model != "" ||
			ts.Overrides.MaxUSD != nil || ts.Overrides.MaxTokens != nil || ts.Overrides.MaxTime != "" ||
			ts.Overrides.MaxReviewRounds != nil, "a run limit"},
	} {
		if f.set {
			return userErr("run %s/%s holds a task carrying %s, and no launch of the item writes that: a resident pass starts the attempt the item was approved as, and the task the runs bucket holds for it is the run's own to write, so a task carrying a field the item cannot declare is one no launch of the item made — nothing was started", slug, ts.RunID, f.what)
		}
	}
	if spec.PR != 0 && !followsChain(ts, spec.PR, chain) {
		return errNotItsChain(slug, ts.RunID, spec.PR)
	}
	return nil
}

func errNotItsChain(slug, runID string, pr int) error {
	return userErr("run %s/%s: the stored task does not follow up PR #%d as its runs stand; nothing was started", slug, runID, pr)
}

// followsChain reports whether the task follows pr up as its runs stand.
func followsChain(ts *task.Spec, pr int, chain *prChain) bool {
	return chain != nil && ts.PR == pr && ts.Branch == chain.Branch && ts.PreviousRun == chain.Previous.RunID &&
		(!ts.PreviousRunNewest || chain.PreviousNewest) &&
		ts.Ref == chain.Ref && ts.BaseBranch == specBaseBranch(chain.Ref)
}

// residentRunIsTheIntents refuses a stored task that is not the one its intent
// names (orchestrator.Spec.Mismatch), and a follow-up that is not of its chain.
func residentRunIsTheIntents(spec orchestrator.Spec, slug string, ts *task.Spec, digest string, chain *prChain) error {
	what := ""
	switch mismatch := spec.Mismatch(ts, digest); mismatch {
	case "":
		if spec.PR != 0 && !(orchestrator.Intent{Kind: spec.Kind}).Judges() && !followsChain(ts, spec.PR, chain) {
			return errNotItsChain(slug, ts.RunID, spec.PR)
		}
		return nil
	case orchestrator.MismatchNoTask:
		return userErr("run %s/%s: its intent names no stored task, so its own daemon starts it; nothing was started", slug, ts.RunID)
	case orchestrator.MismatchTask:
		return userErr("run %s/%s: the stored task is not the one its intent names; nothing was started", slug, ts.RunID)
	case orchestrator.MismatchTitle:
		return userErr("run %s/%s: the stored task has no title; nothing was started", slug, ts.RunID)
	case orchestrator.MismatchKind:
		what = "kind and pull request"
	case orchestrator.MismatchBase:
		what = "base branch"
	default:
		what = string(mismatch)
	}
	return userErr("run %s/%s: the stored task and its intent disagree about the %s; nothing was started", slug, ts.RunID, what)
}

// The daemon's launcher: one launch path, shared with `fugaro run` (F11, D931,
// T2).
//
// The daemon starts runs of its own, and the one thing it must never do is
// grow a second launch path: a launch that skips the budget pre-check, or that
// can start the same run id twice, is a hole `fugaro run` does not have. So
// this implements orchestrator.Launcher over the same steps the command takes
// — the spec is built by the command's own resolveAttemptPlan and
// buildAttemptSpec, the task is stored once by createTask, and the run is
// started by launchRun, whose claim is what makes it at most once — and over
// the command's own gate block, which the daemon's launch shape passes whole
// (freshLaunchGates). What it deliberately does not reach is the flags no work
// item carries: `--attach` above all, whose upload is the command's and whose
// spec fields are empty here, so the daemon starts the plain launch these steps
// make and nothing else.
//
// The run id is the state's: the starter mints it, commits the intent that
// records it and only then calls Launch, so the id here is one the node
// already carries, and it is never re-minted (D1231).

// orchestratorLauncher starts the runs of one daemon. The environment is
// opened once, at start-up, and every launch reuses its clients: a daemon that
// opened its backend per attempt would pay for the connection on every tick. The
// config and the policy are read again at each launch (forLaunch).
type orchestratorLauncher struct {
	env    *cloudEnv
	stderr io.Writer
	// started is the daemon's answer to "is a launch in progress", which is
	// the one moment the binary check is skipped: a daemon that handed over
	// mid-launch would abandon a start whose intent is already on the node.
	started *launchInFlight
	// judgePR is set on a judge's own copy: the pull request its task names, and
	// judgeRef, where the daemon's next-move judge launches it, that one's base.
	judgePR  int
	judgeRef string
	// issues is the route an item's ticket is read back through, or nil where
	// this installation can reach no such route (issueReadSeam): an item whose
	// ticket cannot be read is started on its own brief, which is the launch
	// every item had before the route existed.
	issues *orchestratorIssueReads
	// nodes are the nodes this daemon works. They are read for the runs an
	// escalate's item records, and for the write that puts an item whose issue
	// was edited back to queued and unapproved (requeueBodyChanged, D2720),
	// which refuses rather than guesses for an item in none of them.
	nodes []orchestrator.Store
	// now is the database server's clock (D1230), which is what that write is
	// stamped with: it is a write under the subtree like any other, and a
	// laptop's clock is exactly what no stamp there may come from.
	now orchestrator.ServerNow
	// chain is set on the copy a follow-up launches with
	// (orchestratorFollowUpLauncher), and nil for an item's own launch.
	chain *prChain
	// pullRequest reads a pull request from its host. With none, a follow-up waits.
	pullRequest func(ctx context.Context, repo string, pr int) (gitprov.PRInfo, error)
	// ladderRuns is every rebase and escalate the old ladder's log names for an item,
	// its other runs being reviews and evaluations: its state holds
	// the last one alone. With none, an earlier one reads as somebody else's.
	ladderRuns func(ctx context.Context, item string) ([]string, error)
	// approved is set on one launch's copy where a picked move's findings follow
	// the approved brief: the brief alone (attemptBrief).
	approved *string
	// deferred is set while a task is prepared, and takes the write of the item a
	// refusal needs (writeItem): no intent is committed yet.
	deferred *func(context.Context) error
	// ciReads and ciLeft are one cycle's (newCycle), shared by its follow-ups.
	ciReads map[string]ciRead
	ciLeft  *time.Duration
	// checkEnv is the environment one cycle's checks share, and configErr why the
	// config could not be used in it, so it is read once (newCycle).
	checkEnv  *cloudEnv
	configErr error
	// ownPools is the operator's, read once a cycle too.
	ownPools *ownPools
}

// forLaunch is a copy of l for one launch, over the config as it stands now. A
// config that cannot be used holds the launch: it is no item's fault.
func (l *orchestratorLauncher) forLaunch(ctx context.Context) (*orchestratorLauncher, error) {
	if l.configErr != nil {
		return nil, l.configErr
	}
	env, err := l.env.forLaunch(ctx)
	if err != nil {
		l.configErr = &orchestrator.LaunchHeld{By: "the project's config, which cannot be used", Err: fmt.Errorf("the project's config cannot be used: %w", err), CycleGoesOn: true}
		return nil, l.configErr
	}
	c := *l
	c.env = env
	return &c, nil
}

var _ orchestrator.LaunchChecker = (*orchestratorLauncher)(nil)

// CheckLaunch is orchestrator.LaunchChecker: a hold on new runs is read before
// the intent and before any host, then CI (D5416), the routing table and the
// operator's pools: a held item takes no room. Only those, holds that cannot be
// read and an unusable config stop it; Launch meets and reports the rest.
func (l *orchestratorLauncher) CheckLaunch(ctx context.Context, spec orchestrator.Spec) error {
	ctx = withServiceReadCache(withoutCheckout(ctx))
	runID, err := task.NewRunID(time.Now(), crand.Reader)
	if err != nil {
		return err
	}
	if err := l.readCheckEnv(ctx); err != nil {
		return err
	}
	if slug, err := l.checkEnv.repoSlug(ctx, spec.Repo, checkoutOf(ctx, spec.Repo)); err == nil {
		if err := l.checkEnv.holdGateOf(ctx, slug, spec.Repo); err != nil {
			return err
		}
	}
	// Its task is no item's, and it is judged as it is stored.
	if (orchestrator.Intent{Kind: spec.Kind}).Judges() {
		return nil
	}
	quiet := *l
	quiet.env, quiet.stderr = l.checkEnv, io.Discard
	if spec.PR != 0 {
		slug, err := quiet.env.repoSlug(ctx, spec.Repo, checkoutOf(ctx, spec.Repo))
		if err != nil {
			return nil
		}
		if quiet.chain, err = resolvePR(ctx, quiet.env, spec.Repo, slug, spec.PR, runID, false, io.Discard); err != nil {
			return nil
		}
	}
	o, slug, ts, err := quiet.attemptTask(ctx, spec, cmp.Or(spec.Brief, "-"), runID)
	if err != nil {
		return nil
	}
	if quiet.chain != nil && followUpFields(ts, spec, quiet.chain) != nil {
		return nil
	}
	// The layer may name the models the table is judged on.
	if _, err := embedProjectLayer(ctx, quiet.env, ts, io.Discard); err != nil {
		return nil
	}
	if err := quiet.env.chainRoutingGate(ctx, ts); err != nil {
		return holdForPool(err)
	}
	if err := quiet.env.heldPoolGate(ctx, ts, func() ownPools {
		if l.ownPools == nil {
			own := quiet.env.ownPools(ctx)
			l.ownPools = &own
		}
		return *l.ownPools
	}); err != nil {
		return holdForPool(err)
	}
	l.shareCI(o)
	err = knownFailuresGate(ctx, quiet.env, o, slug, ts, io.Discard)
	var over *knownFailuresOver
	if errors.As(err, &over) {
		return holdForCI(err)
	}
	return nil
}

// ciCycleBudget is all the time one cycle's CI reads may take together: well
// inside the lease the cycle holds.
const ciCycleBudget = 20 * time.Second

// newCycle drops the last cycle's reads of the config, the pools and CI, so each
// repository's CI is read once a cycle, a failed read included.
func (l *orchestratorLauncher) newCycle() {
	left := ciCycleBudget
	l.ciReads, l.ciLeft, l.checkEnv, l.configErr, l.ownPools = map[string]ciRead{}, &left, nil, nil, nil
}

// readCheckEnv reads the config of this cycle's checks, once.
func (l *orchestratorLauncher) readCheckEnv(ctx context.Context) error {
	if l.ciReads == nil {
		l.newCycle()
	}
	if l.checkEnv != nil {
		return nil
	}
	fresh, err := l.forLaunch(ctx)
	if err != nil {
		return err
	}
	l.checkEnv = fresh.env
	return nil
}

// shareCI hands o this cycle's reads and what is left of their budget.
func (l *orchestratorLauncher) shareCI(o *runOptions) {
	if l.ciReads == nil {
		l.newCycle()
	}
	o.ciReads, o.ciLeft = l.ciReads, l.ciLeft
}

// holdForCI marks the CI gate's refusal as a hold: it lifts when CI is fixed.
func holdForCI(err error) error {
	var over *knownFailuresOver
	if !errors.As(err, &over) {
		return err
	}
	return &orchestrator.LaunchHeld{By: over.by, Err: err, CycleGoesOn: true}
}

var _ orchestrator.TaskPreparer = (*orchestratorLauncher)(nil)

// PrepareTask is orchestrator.TaskPreparer: every step of Launch but the start.
func (l *orchestratorLauncher) PrepareTask(ctx context.Context, spec orchestrator.Spec, runID string) (orchestrator.StoredTask, error) {
	if (orchestrator.Intent{Kind: spec.Kind}).Judges() {
		return l.attempt(ctx, spec, runID, false)
	}
	if spec.PR != 0 && l.chain == nil {
		return orchestrator.StoredTask{}, userErr("item %s follows up PR #%d; the item launcher starts no follow-up", oneLine(spec.ItemID), spec.PR)
	}
	var write func(context.Context) error
	l.deferred = &write
	defer func() { l.deferred = nil }()
	stored, err := l.attempt(ctx, spec, runID, false)
	if err != nil && write != nil {
		return stored, &orchestrator.DeferredRefusal{Err: err, Settle: func(ctx context.Context) error {
			if werr := write(ctx); werr != nil {
				return fmt.Errorf("%w: writing the item did not land: %w", werr, err)
			}
			return err
		}}
	}
	return stored, err
}

// Launch starts the run recorded as runID for one attempt, over the path
// `fugaro run` takes. A spec that names a stored task starts that very task
// (startStored).
//
// It returns the run id it started, which is the one it was handed: the task
// it stores is named by that id, and launchRun's answer for a run that already
// went is that same id, so a re-issued intent after a crash reports the run
// that exists rather than starting a second one.
func (l *orchestratorLauncher) Launch(ctx context.Context, spec orchestrator.Spec, runID string) (string, error) {
	if spec.PR != 0 && l.chain == nil && !(orchestrator.Intent{Kind: spec.Kind}).Judges() {
		return "", userErr("item %s follows up PR #%d; the item launcher starts no follow-up", oneLine(spec.ItemID), spec.PR)
	}
	_, err := l.attempt(ctx, spec, runID, true)
	if (orchestrator.Intent{Kind: spec.Kind}).Judges() {
		err = followUpAttemptErr(err)
	}
	if err != nil {
		return "", err
	}
	return runID, nil
}

// attempt stores the task of one attempt and, where start is set, starts it.
func (l *orchestratorLauncher) attempt(ctx context.Context, spec orchestrator.Spec, runID string, start bool) (stored orchestrator.StoredTask, err error) {
	l.started.begin()
	defer l.started.done()
	// The launch reads no checkout, and never the one the daemon happens to run
	// in: a daemon's working directory is whatever its unit was started from,
	// and a checkout of the item's repository there would decide the launch.
	//
	// Two of its reads are why. The ref (newRunRef): the branch a person left
	// checked out is not the one the approval's digest covers, it moves under
	// the daemon, and switching it between a crash and the re-issue rebuilds a
	// spec whose task.json differs from the stored one — createTask then
	// refuses the attempt every tick. And the workflow's own kind, which decides
	// the job: from a checkout with a `checkout: clone` workflow this launch
	// would take the shared project job of the workflow's profile while the gates
	// over it judged a repository with no checkout — the clone-side gates among
	// them (the base image a clone workflow runs on, the per-field gates, the
	// seal, the proxy pair) decided against a kind the launch itself ignored.
	//
	// The switch therefore covers the whole launch: the plan and every gate
	// (prepare) and the start itself (launchRun), whose job resolution, docker
	// tag rule and credentials-service pair are reads of the working directory
	// too. What that costs is the reads a checkout is needed for: they cannot be
	// answered at all, and the launch refuses rather than guesses (project_job.go:
	// a project that published profiles cannot tell a clone workflow's shared job
	// from a baked workflow's own).
	ctx = withoutCheckout(ctx)
	// The one read this launch makes of the repository's document at the forge
	// (project_job.go) is shared by its two readers — the gates (prepare,
	// freshLaunchGates) and the job decision (launchRun) — so it is installed
	// over the whole launch, before either: the two would otherwise cost two
	// mints where spec.md §6 allows one (D904). `fugaro run` installs one in
	// the same place and for the same reason (finishLaunch).
	ctx = withServiceReadCache(ctx)
	if l, err = l.forLaunch(ctx); err != nil {
		return stored, err
	}
	defer func() {
		if held := l.refusedOverCutLaunch(ctx, spec.Repo, runID, err); held != nil {
			err = held
		}
	}()
	ctx, err = l.clearHold(ctx, spec.Repo, spec.PlanTask, runID)
	if err != nil {
		return stored, repoLaunchRefusal(spec, tagLaunchError(err))
	}
	if start && spec.TaskDigest != "" {
		if err := l.startStored(ctx, spec, runID); err != nil {
			return stored, holdForPool(repoLaunchRefusal(spec, tagLaunchError(err)))
		}
		return stored, nil
	}
	if (orchestrator.Intent{Kind: spec.Kind}).Judges() {
		if start {
			return stored, userErr("item %s: a %s starts from its stored task only", oneLine(spec.ItemID), spec.Kind)
		}
		if spec.Kind == orchestrator.IntentJudge {
			stored, err = l.storeJudge(ctx, spec, runID)
		} else {
			stored, err = l.storeReview(ctx, spec, runID)
		}
		return stored, repoLaunchRefusal(spec, tagLaunchError(err))
	}
	// The brief is built before anything else of the launch, and for an item
	// that came from a GitHub issue that means the ticket is read back and
	// checked against the body the item was approved with (briefFor, B9,
	// D2720): an issue edited since the approval refuses the launch, and the
	// item goes back to queued and unapproved rather than being briefed with
	// text nobody read. It is here and not inside prepare because a refusal
	// must cost nothing of the launch — no plan resolution, no gate, no task.
	//
	// A run that already went is told apart by briefForAttempt.
	brief, err := l.briefForAttempt(ctx, spec, runID)
	if errors.Is(err, errRunLaunched) {
		return stored, nil
	}
	if err != nil {
		return stored, repoLaunchRefusal(spec, tagLaunchError(err))
	}
	slug, ts, err := l.prepare(ctx, spec, brief, runID)
	if err != nil {
		return stored, holdForPool(repoLaunchRefusal(spec, tagLaunchError(err)))
	}
	if !start {
		stored, err = taskStored(ctx, runstore.Open(l.env.bucket.Bucket, slug, runID), ts)
		return stored, tagLaunchError(err)
	}
	if _, err := launchRun(ctx, l.env, slug, ts, time.Now()); err != nil {
		return stored, holdForPool(repoLaunchRefusal(spec, tagLaunchError(err)))
	}
	return stored, nil
}

// taskStored names the task createTask just stored. The digest is of the bytes
// this daemon wrote, and the bucket has to hold those: a run of the repository
// could have written others there, or an earlier launch of it may be starting.
func taskStored(ctx context.Context, s *runstore.Store, ts *task.Spec) (orchestrator.StoredTask, error) {
	raw, err := ts.Marshal()
	if err != nil {
		return orchestrator.StoredTask{}, err
	}
	digest := task.Digest(raw)
	_, got, err := s.ReadTaskDigest(ctx)
	if err != nil && !errors.Is(err, runstore.ErrCorrupt) {
		return orchestrator.StoredTask{}, remote(err)
	}
	if got != digest {
		return orchestrator.StoredTask{}, &orchestrator.LaunchHeld{By: "its stored task", CycleGoesOn: true,
			Err: fmt.Errorf("run %s: its stored task is not the one just written: the next cycle looks again", task.ShortRun(ts.RunID))}
	}
	return orchestrator.StoredTask{Base: orchestrator.TaskBase(ts), Digest: orchestrator.Digest(digest)}, nil
}

// startStored starts the stored task the attempt's intent names, as it stands:
// building one anew could differ from it. A re-issue passes the gates again, over
// a copy, and answers ErrStaleTask when CI's failing tests are no longer the
// stored ones: the run would excuse a test that was fixed since.
func (l *orchestratorLauncher) startStored(ctx context.Context, spec orchestrator.Spec, runID string) error {
	beside := (orchestrator.Intent{Kind: spec.Kind}).Judges() || spec.Kind == orchestrator.IntentRebase
	if !spec.JustStored && !beside {
		// For an issue edited since the approval, which stops the attempt.
		if _, err := l.briefForAttempt(ctx, spec, runID); errors.Is(err, errRunLaunched) {
			return nil
		} else if err != nil {
			return err
		}
	}
	slug, err := l.env.repoSlug(ctx, spec.Repo, checkoutOf(ctx, spec.Repo))
	if err != nil {
		return err
	}
	s := runstore.Open(l.env.bucket.Bucket, slug, runID)
	ts, digest, err := s.ReadTaskDigest(ctx)
	if err != nil && !errors.Is(err, runstore.ErrNotFound) && !errors.Is(err, runstore.ErrCorrupt) {
		return remote(err)
	}
	named := err == nil && digest == string(spec.TaskDigest)
	run := &task.Spec{RunID: runID, PlanTask: spec.PlanTask}
	if named {
		run.PlanTask = ts.PlanTask
	}
	prior, err := existingLaunch(ctx, l.env, s, run)
	if err != nil || prior != nil {
		return err
	}
	if !named {
		return &orchestrator.ItemRefused{Err: userErr("run %s: its stored task is not the one its intent names", task.ShortRun(runID))}
	}
	if ts.TitleLine() == "" {
		return &orchestrator.ItemRefused{Err: userErr("run %s: its stored task has no title", task.ShortRun(runID))}
	}
	if !spec.JustStored {
		if err := refuseMarked(ctx, s, runID); err != nil {
			return err
		}
		if beside && spec.Kind != orchestrator.IntentRebase {
			if err := l.pausedOn(ctx, slug, spec, runID); err != nil {
				return err
			}
		}
		if spec.Kind == orchestrator.IntentReview {
			if err := checkReviewLaunch(ctx, l.env, spec.Repo, slug, spec.PR, ts, l.stderr); err != nil {
				return err
			}
		}
		gate := *ts
		o := &runOptions{repo: ts.Repo, recipe: spec.Recipe, tier: string(ts.Tier), runID: runID, title: ts.Title, planTask: ts.PlanTask, engine: ts.Engine}
		compression, _ := compressionRequested(ctx, l.env, &gate)
		if _, err := freshLaunchGates(ctx, l.env, o, slug, s, &gate, compression || ts.CompressionOff, l.stderr, false); err != nil {
			return err
		}
		l.shareCI(o)
		if err := knownFailuresGate(ctx, l.env, o, slug, &gate, l.stderr); err != nil {
			return holdForCI(err)
		}
		if !o.ciUnread && !sameKnownFailures(ts.KnownFailures, gate.KnownFailures) {
			return staleTask(runID, "CI's failing tests changed")
		}
	}
	_, err = launchRun(ctx, l.env, slug, ts, time.Now())
	return err
}

// holdForPool marks a pool, slip or routing refusal as one that holds the launch
// until it lifts (D5047): it is about the daemon's operator or the project's
// routing, never the item.
func holdForPool(err error) error {
	var none *noPoolError
	var several *multiplePoolsError
	var gone *gonePoolError
	var slip *noSlipError
	var route *noRouteError
	var by string
	switch {
	case errors.As(err, &none):
		by = "a pool of the operator's: fugaro accounts add"
	case errors.As(err, &several):
		by = "the operator's choice of pool: fugaro accounts pool designate NAME"
	case errors.As(err, &gone):
		by = "the routing, which names an unpublished pool: fugaro routing set"
	case errors.As(err, &slip):
		by = "a slip: " + slip.cause
	case errors.As(err, &route):
		by = "a route for " + oneLineCLI(route.model) + ": fugaro routing set"
	default:
		return err
	}
	return &orchestrator.LaunchHeld{By: by, Err: err, CycleGoesOn: true}
}

// PinRef is orchestrator.RefPinner: `run --context`'s own resolution.
func (l *orchestratorLauncher) PinRef(ctx context.Context, itemRepo, repo, ref string) (string, error) {
	ctx = withoutCheckout(ctx)
	if p := contextRefProblem(ctx, ref); p != "" {
		return "", userErr("the ref %q of %s %s", ref, repo, p)
	}
	slug, err := l.env.repoSlug(ctx, itemRepo, checkoutOf(ctx, itemRepo))
	if err != nil {
		return "", err
	}
	return contextRefResolve(ctx, contextKind(slug, itemRepo), repo, ref, contextReadOf(l.env.lc))
}

// repoLaunchRefusal is a launch failure a daemon's cycle skips rather than
// fails on: one repository's own fugaro.yaml at the ref could not be read
// (repoReadRefused, project_job.go), so the job this item's run would land on
// cannot be decided. The repository's items are that repository's turn and
// nothing else — the items beside them, in this repository and in every other
// the node names, are other work — so the cycle records the line
// (orchestrator.RepoUnavailable) and carries on, instead of failing the whole
// cycle every tick over a repository nobody can read (the trip of 2026-12-08).
//
// Every other failure is returned as it is: the whole installation's (an
// identity that cannot be minted, a service that mints a token no read admits)
// fails the cycle as it always did, and so does a launch path's own fault.
func repoLaunchRefusal(spec orchestrator.Spec, err error) error {
	repo, why, ok := repoReadCause(err)
	if !ok {
		return err
	}
	if repo == "" {
		repo = spec.Repo
	}
	return &orchestrator.RepoUnavailable{Repo: repo, Why: why, Refusal: err}
}

// tagLaunchError tags the failures a launch can tell apart by type; the rest
// were tagged where the call was made, or are no dependency's.
func tagLaunchError(err error) error {
	var db *rtdb.Error
	var unanswered *ticketUnanswered
	switch {
	case errors.As(err, &db):
		return orchestrator.TagDep(orchestrator.DepDatabase, err)
	case errors.As(err, &unanswered) && !unanswered.mint:
		return orchestrator.TagCall(orchestrator.DepCredentialsService, httpjson.ErrServiceUnreachable, err)
	}
	return err
}

// clearHold is the launch's context once no hold refuses it. It comes before any
// read through the credentials service, whose outage would hide the hold.
func (l *orchestratorLauncher) clearHold(ctx context.Context, repo, planTask, runID string) (context.Context, error) {
	slug, err := l.env.repoSlug(ctx, repo, checkoutOf(ctx, repo))
	if err != nil {
		return ctx, err
	}
	if err := l.env.holdGateNewRun(ctx, slug, &task.Spec{RunID: runID, PlanTask: planTask, Repo: repo}); err != nil {
		return ctx, err
	}
	return withHoldClear(ctx, slug), nil
}

// errRunLaunched is a run that already went: there is nothing to start.
var errRunLaunched = errors.New("the run already launched")

// briefForAttempt is the brief this launch uses, always built from the approved
// item (briefFor).
//
// A crash between storing the task and starting the run leaves a stored task,
// and the next tick launches again under the same run id (D1231). The runs
// bucket is not the approver's, so its text is only ever compared: a run that
// has not started starts on what the item was approved with, or not at all.
//
// Whether the run already went is asked first. An issue edited since would
// otherwise be requeued under a live run (requeueBodyChanged), and refusing the
// item would abandon the attempt under it.
func (l *orchestratorLauncher) briefForAttempt(ctx context.Context, spec orchestrator.Spec, runID string) (string, error) {
	slug, err := l.env.repoSlug(ctx, spec.Repo, checkoutOf(ctx, spec.Repo))
	if err != nil {
		return "", err
	}
	s := runstore.Open(l.env.bucket.Bucket, slug, runID)
	ts, taskErr := s.ReadTask(ctx)
	if errors.Is(taskErr, runstore.ErrNotFound) {
		return l.attemptBrief(ctx, spec, s)
	}
	if taskErr != nil && !errors.Is(taskErr, runstore.ErrCorrupt) {
		return "", remote(taskErr)
	}
	prior, err := existingLaunch(ctx, l.env, s, &task.Spec{RunID: runID, PlanTask: spec.PlanTask})
	if err != nil {
		return "", err
	}
	if prior != nil {
		return "", errRunLaunched
	}
	if taskErr != nil {
		return "", &orchestrator.ItemRefused{Err: userErr("%v", taskErr)}
	}
	// Building either brief can requeue or block the item by itself, so a launch
	// that may still be going is asked about first, launch record or not.
	if spec.External != "" || spec.BriefSHA256 != "" {
		if starting, err := startedOrStarting(ctx, l.env, s); err != nil {
			return "", err
		} else if starting {
			return "", &orchestrator.LaunchHeld{By: "an earlier launch of it", Err: fmt.Errorf("run %s is still being started: the next cycle looks again", runID), CycleGoesOn: true}
		}
		if err := heldByClaimedLaunch(ctx, l.env, s, runID); err != nil {
			return "", err
		}
	}
	brief, err := l.attemptBrief(ctx, spec, s)
	if err != nil {
		return "", err
	}
	// A task the intent names by its digest is held to that, not to this text.
	if spec.TaskDigest == "" && ts.Task != brief {
		return "", &orchestrator.ItemRefused{Err: userErr("run %s: its stored task is not the text the item was approved with", runID)}
	}
	return brief, nil
}

// launchTitle is an item's title cut to what a task holds: an item keeps more
// (orchestrator.MaxTitleRunes), and an uncut one is a launch refused for ever.
func launchTitle(title string) string {
	if utf8.RuneCountInString(title) <= task.MaxTitleRunes {
		return title
	}
	return strings.TrimSpace(safetext.Clip(title, task.MaxTitleRunes))
}

// prepare is everything a launch does before it starts anything, and it is a
// step of its own because that is where a daemon can die: the task is the
// stored record of the attempt, and a crash between storing it and starting
// the run is the one the next tick has to finish rather than start over. What
// it returns is what launchRun needs and nothing else.
//
// It resolves under the context Launch marked as checkoutless, and it does not
// mark one itself: the launch is one resolution, and a part of it that installed
// the switch on its own is how the launch ends up judging the repository with no
// checkout and starting it on the one the daemon's directory holds.
//
// brief is the run's brief as Launch built it and not spec.Brief: an item that
// came from an issue is briefed with the ticket's own text, read at this launch
// and fenced (briefFor).
func (l *orchestratorLauncher) prepare(ctx context.Context, spec orchestrator.Spec, brief, runID string) (string, *task.Spec, error) {
	// Everything here resolves under the launch's checkoutless context, which
	// Launch installs over the whole launch: the plan, the project layer the
	// task carries and every gate are one resolution, and the start that
	// follows them is judged by the same one.
	//
	o, slug, ts, err := l.attemptTask(ctx, spec, brief, runID)
	if err != nil {
		return "", nil, err
	}
	// The item's external id, which no flag carries and only this launch
	// writes: it is the ticket the item came from, and the pull request of a
	// run for it names that ticket so a merge closes it (B5, D2727). It is set
	// here, before every gate that judges the task and before createTask writes
	// it, and the task the runner reads is the one this launch decided on.
	//
	// The plan task above lands in task.json and in launch.json — the two
	// records `plan status` joins a daemon's run to its node by, and the ones
	// the --plan-task duplicate refusal reads (F38, B7).
	ts.External = spec.External
	if l.approved != nil {
		ts.FromFindings, ts.OwnText = true, clipReviewSpecText(redact.Text(*l.approved, nil))
	}
	// The judge's identity signs for this pull request (credsvc.ReviewOf). A
	// recipe of that name in another mode would be a run that pushes.
	if l.judgePR != 0 {
		if ts.Mode != recipe.ModeEvaluate {
			return "", nil, &orchestrator.ItemRefused{Err: userErr("the recipe %s is shadowed by one that is not mode: evaluate; rename that one", spec.Recipe)}
		}
		ts.ReviewPRs = []int{l.judgePR}
	}
	// Set before the gates, which judge a task's context repositories.
	ts.ContextRepos, ts.Publish = spec.Context, spec.Publish
	for _, in := range spec.PublicationInputs {
		ts.PublicationInputs = append(ts.PublicationInputs, task.PublicationInput{Name: in.Name, Version: in.Version, Run: in.Run, Repo: in.Repo, PR: in.PR})
	}
	if l.chain != nil {
		if err := followUpFields(ts, spec, l.chain); err != nil {
			return "", nil, err
		}
	}
	if _, err := l.gateAndStore(ctx, o, slug, ts); err != nil {
		return "", nil, err
	}
	return slug, ts, nil
}

// gateAndStore is what a launch does between its finished task and its start:
// the project layer, every gate, and the task in the bucket.
func (l *orchestratorLauncher) gateAndStore(ctx context.Context, o *runOptions, slug string, ts *task.Spec) (*runstore.Store, error) {
	// The project layer goes into the task's own copy, the way `fugaro run`
	// puts it there: the runner resolves the run's configuration from the
	// task and nowhere else, so a launch that skipped this would start a run
	// without the project's shared defaults — the daemon's own project
	// selection is not something a run can read back.
	if _, err := embedProjectLayer(ctx, l.env, ts, l.stderr); err != nil {
		return nil, err
	}
	// The daemon has no checkout, so a base that only the repository's own
	// fugaro.yaml names is read at its host, before the run that could change it.
	if ts.PR == 0 && len(ts.ReviewPRs) == 0 {
		if cfg := forgeRefConfig(ctx, l.env, ts); cfg != nil && cfg.Git.BaseBranch != orchestrator.TaskBase(ts) {
			ts.BaseBranch = cfg.Git.BaseBranch
		}
	}
	if ts.Mode == recipe.ModeReview {
		// A review counts in its pull request's chain.
		if err := chainInherit(ctx, l.env, o, slug, ts, false, l.stderr); err != nil {
			return nil, err
		}
	}
	// The gates `fugaro run` passes before it writes anything of a launch, in
	// its own order and from its own code (freshLaunchGates): the budget
	// pre-check, the workflow's image and per-field gates, the author, the
	// seal, the proxy, the parallel cap, the artifact caps and the policy.
	// The daemon's launch is that same shape, so it is that same block — a
	// launch path that ran only the pre-check and the policy started runs the
	// command refuses, onto a runner that cannot read the sealed token or a
	// field the task carries, and the run then died at bootstrap with the
	// approved attempt spent. Before the task is stored and before the claim,
	// like every gate there: a refusal leaves no task, no token, no claim and
	// no execution behind.
	compression, _ := compressionRequested(ctx, l.env, ts)
	s := runstore.Open(l.env.bucket.Bucket, slug, ts.RunID)
	// The launch that already went, asked before the gates rather than only
	// where launchRun asks it, because a gate judging a re-issue judges it as
	// a first launch. The parallel cap is the one that bites: a crash between
	// jobs.run and launch.json — the execution started, the process died
	// before the record of it was written — leaves the run's own execution in
	// flight under a node whose launch is exactly what the gates then read as
	// a fresh run, so under a full max_parallel the run is refused by itself
	// ("1 runs active; max_parallel is 1") and keeps being refused every tick
	// for the rest of its life, the attempt failing on a run that is going
	// fine. `fugaro run` passes the same block
	// in the same place and for the same reason (finishLaunch): a run id that
	// already started is not judged again, and what is left of its launch is
	// the report that it went, which launchRun makes below.
	prior, err := existingLaunch(ctx, l.env, s, ts)
	if err != nil {
		return nil, err
	}
	if prior == nil {
		if _, err := freshLaunchGates(ctx, l.env, o, slug, s, ts, compression || ts.CompressionOff, l.stderr, false); err != nil {
			return nil, err
		}
		l.shareCI(o)
		if err := knownFailuresGate(ctx, l.env, o, slug, ts, l.stderr); err != nil {
			return nil, holdForCI(err)
		}
	}
	if err := createTask(ctx, l.env, s, ts, l.stderr); err != nil {
		return nil, err
	}
	return s, nil
}

// attemptTask is the task of one attempt, built as `fugaro run` builds it.
func (l *orchestratorLauncher) attemptTask(ctx context.Context, spec orchestrator.Spec, brief, runID string) (*runOptions, string, *task.Spec, error) {
	// The item's rigor_tier is the expectation tier (trivial to large) and not
	// the rigor mode: a daemon declares no paths and asks for no mode.
	o := &runOptions{repo: spec.Repo, recipe: spec.Recipe, tier: spec.RigorTier, runID: runID, title: launchTitle(spec.Title), planTask: spec.PlanTask, engine: spec.Engine}
	// A follow-up keeps its chain's base branch and workflow.
	if l.chain != nil {
		o.ref, o.workflow = l.chain.Ref, l.chain.Workflow
	}
	if l.judgeRef != "" {
		o.ref = l.judgeRef
	}
	plan, err := resolveAttemptPlan(ctx, l.env, o, 0, l.stderr, false)
	if err != nil {
		return nil, "", nil, err
	}
	// The run id is given, so all this can refuse is what the task says.
	slug, ts, err := buildAttemptSpec(plan, o, brief)
	if err != nil {
		return nil, "", nil, &orchestrator.ItemRefused{Err: err}
	}
	ts.Engine = spec.Engine
	return o, slug, ts, nil
}
