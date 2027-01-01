package cli

// Where a launch's ticket comes from (LM6 of docs/launcher-does-not-mint): the
// installation's credentials service, which issues one run's identity as a
// one-time ticket the launcher puts on the execution and the run claims back
// with its own Google ID token and a nonce (internal/runner's identity_claim.go,
// LM7). Where the service serves the route, the launch signs nothing itself and
// writes no object: the ticket is the whole of what the run's identity travels
// on (R7), and the launcher holds nothing that could mint one for it.
//
// The ask is C1's route (identitywire.TicketPath) and it carries the
// INGREDIENTS of the run's claims and never a claim set: the slug and the run,
// the account the execution will run as, the launcher's own name, the branch
// and the pull requests it works on, the context repositories it may read, the
// runtime it asks the identity to live, the orchestrator's attempt where a
// resident pass is re-issuing one (D3136), and the Batch job where this launch
// is about to create one. The service derives the rest — the uid, the project
// claim, the expiry — and refuses an ask it will not serve (R4).
//
// The bridge is R7's and it is exactly three answers: no service configured,
// the service's own "this revision holds no issuer"
// (identitywire.RefusalNotServed, answered 503), and the answer of a release
// behind, which is the 404/405 slipRouteAbsent already reads. On those three
// the launch signs locally as it did before and its execution carries the old
// seal marker, which a runner of an older release still opens. On every other
// answer it fails with the reason and the fix: a CLI that signed locally on one
// would mint with a role `fugaro update` has taken away and stop with IAM's own
// error in place of the sentence that names the fix.
//
// The first of those three is asked of the RUN and not of the installation: the
// ask is made only where the execution is really handed the service's address
// (executionServesTheService), so a repository the switch holds off — a root
// applied with it off, a project whose mode is off, a `vertex` repository — is
// launched exactly as main launched it, with a sealed identity and the mounts
// its job kept.
//
// The ask is retried where nothing answered it (R1): an unreachable service, a
// 5xx or its rate limit, an answer that could not be read, and an identity this
// launch could not mint are the attempts a retry is for, bounded by ticketWaits
// (thirty seconds in all, slipGrantTimeout's own bound). A refusal is never
// retried — the contract's four codes are decisions, and the runner's rule for
// the same route is the same — and asking again for the same run is safe by the
// service's own rule: before a ticket is claimed, the same caller's ask for the
// same run gets a new ticket and the old one dies (R6).
//
// R5, and the one part of it this launch does not keep. The ask is made before
// the claim this launch takes (a resume's after it, D5187: two launchers share
// its run ID, and the second ticket would kill the first), before the
// declaration it writes and before the launch record another launcher reads (launchRun), which is the whole of what
// THIS launch writes about the run. The task object names the run id and is
// written by the caller before the launch, and the ask cannot precede it
// without preceding the guard that answers a run which already went: a resident
// pass re-issues runs that are still going (orchestrator/resident_launch.go),
// and every one of those must answer with the execution its record names rather
// than with an ask the service refuses. That is the residual R5 itself states —
// a caller that writes first — stated here rather than prevented.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"strings"
	"time"

	"github.com/dimipaun/fugaro/internal/agent"
	"github.com/dimipaun/fugaro/internal/backend"
	"github.com/dimipaun/fugaro/internal/credsvc"
	"github.com/dimipaun/fugaro/internal/gitprov/httpjson"
	"github.com/dimipaun/fugaro/internal/googlecred"
	"github.com/dimipaun/fugaro/internal/identitywire"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/safetext"
	"github.com/dimipaun/fugaro/internal/task"
)

const (
	// maxTicketAnswerBytes bounds what the ticket route may answer, as
	// maxSlipAnswerBytes bounds the grant route's: the service is another
	// writer, and an answer nothing bounds is an answer this command renders
	// into memory.
	maxTicketAnswerBytes = 16 << 10
	// launchTicketMinBytes and launchTicketMaxBytes are the bounds the RUNNER
	// itself holds the value to (internal/runner's minSecretLen and
	// maxIdentityTicketBytes, which is maxSlipSecretBytes): a ticket outside
	// them is one the run halts over at bootstrap, where the launcher is long
	// gone and only a halt is left. The ticket the service draws is a slug, a
	// run id and thirty-two bytes of crypto/rand in hex (credsvc's newTicket),
	// well inside both — this side's floor is the shorter of what a service
	// could draw and not the run's own four bytes, because a value that short
	// is one this command would carry into no execution.
	launchTicketMinBytes = 16
	launchTicketMaxBytes = 512
)

var (
	// errLaunchTicketAbsent is the umbrella of R7's three bridge answers: there
	// is nothing to ask. It is told apart from every refusal by errors.Is, and
	// the two below tell the answers themselves apart, because an operator acts
	// on them differently: an installation with no service has nothing to run,
	// and one whose service holds no issuer or is a release behind is an
	// installation to update.
	errLaunchTicketAbsent = errors.New("this installation's credentials service issues no run ticket")
	// errLaunchTicketNotServed is the service's own answer for a revision whose
	// identity half is not configured (I1, R7's second answer).
	errLaunchTicketNotServed = fmt.Errorf("%w: this revision's identity half is not configured", errLaunchTicketAbsent)
	// errLaunchTicketReleaseBehind is the answer of a service whose release
	// does not serve this route at all (R7's third answer), which is the 404
	// slipRouteAbsent reads.
	errLaunchTicketReleaseBehind = fmt.Errorf("%w: this release does not serve the ticket route", errLaunchTicketAbsent)
	// errLaunchTicketRefused is a refusal: this caller is not one the route
	// admits, or the ask itself was refused. The fix is the installation's own
	// roster or its release, never a local mint.
	errLaunchTicketRefused = errors.New("the installation's credentials service refused the launch's ticket")
	// errLaunchTicketAnswer means the ask was made and the answer cannot be
	// used: the service could not be reached, its answer was not read back, or
	// what it carried is not a ticket this launch will put on an execution.
	// Nothing was signed and nothing was written.
	errLaunchTicketAnswer = errors.New("the installation's credentials service's ticket answer cannot be used")
	// errLocalTicketUnsupported is a service too old to read a local ask: the
	// run goes to the cloud instead (O7).
	errLocalTicketUnsupported = errors.New("it issues no ticket for a local run")
)

// ticketWaits are the waits before each retry of an ask nothing answered: about
// thirty seconds in all, which is the bound R1 names (slipGrantTimeout). A
// variable so a test's waits are instant (propagationWaits' own reason: the
// durations are what a person reads, and a test cannot afford to wait for
// them), and ticketSleep is the wait itself.
var ticketWaits = []time.Duration{5 * time.Second, 10 * time.Second, 15 * time.Second}

var ticketSleep = sleepFor

// launchAskTicket is the ticket ask itself, from the request's parts to the
// answer R7's bridge reads, and a package variable for the reason slipGrant is
// one (run.go): the ask is made on every launch whose installation has a
// service, and no other test may reach a service or mint an identity token.
// TestMain answers it for every test that is not about the ticket
// (main_test.go), with the answer that needs no fixture to change — a service
// that does not serve the route, which is the version skew and leaves the
// launch reading exactly the environment it read before the ticket existed. A
// test about the ticket itself replaces it.
var launchAskTicket = func(ctx context.Context, i *launchIssuer, req identitywire.TicketRequest) (identitywire.TicketResponse, error) {
	return i.askRetry(ctx, req)
}

// launchIdentity is the ID token a launch presents to the installation's
// credentials service: the launcher's own Google ID token for the service's
// URL, which is the identity the service's person class verifies (C1, LM3). It
// is the person's own mint (personIdentity) — the ADC login, and the gcloud
// token when the service refuses it (personMint) — and a package variable for
// the same reason slipIdentity is one: no test may run gcloud. A resident
// service presents the token of the account it runs as instead, read from the
// metadata server (residentIdentity), and reaches this one never.
var launchIdentity = func(ctx context.Context, serviceURL string) (personMint, error) {
	return personIdentity(ctx, serviceURL, "a run's identity ticket is asked for")
}

// residentIdentity is the ID token a resident service presents instead: the
// token of the account the service runs AS, read from the metadata server for
// the credentials service's own URL. A container holds no gcloud and no person,
// so the mint a launcher's own identity is obtained with is not one it could
// make — and the class the service verifies is the address the token carries,
// which for this caller is its own service account (credsvc's
// VerifyOrchestrator, D3125 as amended by D3136).
//
// The audience is the same URL the ask goes to, which is the whole of what
// Cloud Run's front end checks and what the service reads a non-person token's
// audience for (checkCallerAudience): a token minted for another URL is refused
// there, so the URL this launch asks at and the URL it presents a token for are
// one value (ticketServiceURL) and never two.
func residentIdentity(ctx context.Context, serviceURL string) (string, error) {
	return buildIdentityToken(ctx, serviceURL)
}

// issuerAttemptKey is the context key the attempt a resident pass re-issues
// travels under, and issuerAttempt is what it carries.
type issuerAttemptKey struct{}

// withIssuerAttempt installs the attempt this launch re-issues (D3136), which
// the ask for the run's identity names and no other launch does.
//
// It is a value of the CONTEXT because that is the only thing a launcher of a
// resident pass can carry to the launch through orchestrator.Launcher: the
// interface hands a spec and a run id, the record the attempt is read out of
// belongs to the pass (orchestrator.State) and not to the launcher, and the
// launcher is shared by every pass of the process — so a field on it, or on the
// environment it opens, would be one tick of a service Cloud Run may run two of
// at once writing another's. Every other per-launch fact of this command
// crosses the same way (withLaunchDocument, withServiceReadCache), and this one
// is scoped to the single Launch call the carrying makes.
func withIssuerAttempt(ctx context.Context, attempt identitywire.AttemptID) context.Context {
	return context.WithValue(ctx, issuerAttemptKey{}, attempt)
}

// issuerAttemptOf is the attempt this launch's ask names: the one a resident
// pass installed, and "" everywhere else — which is what the contract wants of
// every other class (an ask that is not an orchestrator's names no attempt at
// all, and an orchestrator's ask that names none is refused by the issuer).
func issuerAttemptOf(ctx context.Context) identitywire.AttemptID {
	attempt, _ := ctx.Value(issuerAttemptKey{}).(identitywire.AttemptID)
	return attempt
}

// localPlacementKey is the context key of a launch placed on this machine. It
// travels as the resident's attempt does: a fact of one launch, not of the
// environment.
type localPlacementKey struct{}

// withLocalPlacement makes this launch's ticket ask a local one (D4520).
func withLocalPlacement(ctx context.Context) context.Context {
	return context.WithValue(ctx, localPlacementKey{}, true)
}

// placementOf is the placement this launch's ask names: absent is the cloud.
func placementOf(ctx context.Context) identitywire.Placement {
	if local, _ := ctx.Value(localPlacementKey{}).(bool); local {
		return identitywire.PlacementLocal
	}
	return ""
}

// launchTicket is the ticket one launch holds for its run's identity: the
// value the execution carries in identitywire.TicketEnv and the run presents at
// its claim, and when the service stops serving it.
type launchTicket struct {
	value     string
	expiresAt time.Time
}

// R7's three answers that there is nothing to ask on — no service configured,
// the service's own "this revision holds no issuer", and the answer of a
// release behind. LM18 removed the local signing they used to fall back to, so
// each one is now the refusal of the launch (noTicketRefusal).
const (
	bridgeNoService     = "no_service"
	bridgeNotServed     = "not_served"
	bridgeReleaseBehind = "release_behind"
)

// launchIssuer asks one installation's credentials service for one run's
// ticket. It is one value per launch and it holds no state across launches: the
// identity it presents, the URL it presents it to, and the clock the answer's
// expiry is judged against.
type launchIssuer struct {
	service  string
	now      time.Time
	identity func(ctx context.Context, serviceURL string) (personMint, error)
}

// ticketUnanswered is an attempt the service did not answer, which is the one
// thing a retry is for. It carries the sentence the launch fails with once the
// waits are spent, so the reason a person reads is the same after one attempt
// and after four.
type ticketUnanswered struct {
	err error
	// mint is an attempt that never left: no identity token, so no outage of
	// the service.
	mint bool
}

func (u *ticketUnanswered) Error() string { return u.err.Error() }
func (u *ticketUnanswered) Unwrap() error { return u.err }

// launchTicketFor asks the installation's credentials service for this run's
// ticket, before the launch writes anything of the run, and answers R7's bridge
// where there is nothing to ask — including where this run is handed no address for the service at all
// (executionServesTheService).
//
// It is called by launchRun and by nothing else, so every way in — a person's
// launch, a challenger, a cloud diagnosis, the daemon's and the resident
// service's — asks the same question of the same route with the parts it has.
// account is the account the execution will run as (runAccount), derived by the
// caller because the launch's own slip names the same string and the two must
// not be able to disagree; job is the job the execution will really run on, and
// variant is the workflow it is created with — run.go's repoJobVariant of the
// spec's workflow, the same string the backend is handed
// as backend.LaunchSpec.Workflow, derived by the caller for the same reason
// account is: a Batch job's name must be the one this launch really creates.
func (e *cloudEnv) launchTicketFor(ctx context.Context, slug string, spec *task.Spec, account, variant string, job *launchProjectJob, reviewJob bool, now time.Time) (*launchTicket, error) {
	// A Batch launch names its job in the ask, and has to have one to name
	// (BR1, R1): the name is the launcher's own derivation (batchJobName), over
	// the variant the create is made with, it is what the service writes on the
	// run's issuance record with the ticket, and the VM that claims the run is
	// held to a job spelled that way (BR17, BR2). R18's rule that a Cloud Run
	// launch names none is the empty value here.
	var batchJob identitywire.JobName
	// A local run is on no Batch job, whatever backend the installation names.
	if launchBackend(e.be) == backend.CloudBatch && placementOf(ctx) == "" {
		full, err := batchJobName(e.lc, slug, variant, spec)
		if err != nil {
			return nil, err
		}
		batchJob = full
	}
	// LM18 removed the bridge: there is nothing this launcher can sign a run's
	// identity with any more, so each of R7's three answers is now a refusal of
	// the launch, in the words the two backends word it (Batch cannot carry any
	// identity but a ticket; a Cloud Run launch can carry none this run could
	// claim). reason is the service's own answer where there was one — C1's
	// code, never its free text — because a person sent to the service's log by
	// nothing is a person who cannot tell an installation to update from one to
	// opt in (O15).
	refused := func(bridge, reason string) error {
		if launchBackend(e.be) == backend.CloudBatch {
			return batchTicketRefusal(bridge, reason, spec)
		}
		return noTicketRefusal(bridge, reason, spec)
	}
	service := e.ticketServiceURL()
	if service == "" {
		// R7's first answer. Nothing here is judged beyond it: an installation
		// with no service has no ticket route to be a release behind.
		return nil, refused(bridgeNoService, "")
	}
	served, err := e.executionServesTheService(ctx, slug, spec, job, reviewJob)
	if err != nil {
		return nil, err
	}
	if !served {
		// R7's first answer in the other shape an installation gives it: it
		// carries the service and does not serve THIS run — the switch holds
		// this repository off (a root applied with it off, a project whose mode
		// is off, a `vertex` repository), so the job kept every mount it had and
		// a ticket would be an identity the run cannot claim (it reads the
		// address to claim at). The switch is the fix, not a local mint.
		return nil, refused(bridgeNoService, "")
	}
	if err := checkSlipServiceURL(service); err != nil {
		// The rule is asked again because what is presented to this URL is a
		// bearer credential: over plain http to another host it would travel in
		// cleartext.
		return nil, err
	}
	req, err := e.launchTicketRequest(ctx, slug, spec, account, job, batchJob)
	if err != nil {
		return nil, err
	}
	i := &launchIssuer{service: service, now: now, identity: e.presentedIdentity()}
	ans, err := launchAskTicket(ctx, i, req)
	switch {
	case errors.Is(err, errLaunchTicketNotServed):
		return nil, refused(bridgeNotServed, identitywire.RefusalNotServed)
	case errors.Is(err, errLaunchTicketReleaseBehind):
		return nil, refused(bridgeReleaseBehind, bridgeReleaseBehind)
	case spec.Resumes != "" && errors.As(err, new(*ticketTaken)):
		return nil, resumeTicketTaken(err, spec)
	case err != nil:
		return nil, err
	}
	if !launchTicketUsable(ans.Ticket) {
		return nil, remote(fmt.Errorf("%w: the service's answer carries a ticket that is not one this launch will put on an execution (it must be one printable value of at least %d and at most %d bytes, and the run reads it back at bootstrap), so nothing was launched; run '%s update' — the CLI and the service its installation runs are two halves of one release", errLaunchTicketAnswer, launchTicketMinBytes, launchTicketMaxBytes, selfCommand()))
	}
	if !ans.ExpiresAt.After(now) {
		// A ticket that has already died cannot be claimed: the run would stop
		// at bootstrap with no identity at all, on a launch already paid for.
		// The service's clock and this machine's are the two clocks in it.
		return nil, remote(fmt.Errorf("%w: the service issued run %s a ticket that had already expired (%s), so it could never be claimed; check this machine's clock against the installation's, and launch again", errLaunchTicketAnswer, task.ShortRun(oneLine(spec.RunID)), ans.ExpiresAt.UTC().Format(time.RFC3339)))
	}
	return &launchTicket{value: ans.Ticket, expiresAt: ans.ExpiresAt}, nil
}

// ticketTaken is a record_taken refusal, with the service's own reason.
type ticketTaken struct {
	err    error
	reason string
}

func (t *ticketTaken) Error() string { return t.err.Error() }
func (t *ticketTaken) Unwrap() error { return t.err }

// resumeTicketTaken says why a resume cannot have its run's ticket. A resumed
// run's ID is the pause's own, so "launch a new run" is no way out, and one
// taken by the daemon stays closed to the person and the other way round.
func resumeTicketTaken(err error, spec *task.Spec) error {
	var taken *ticketTaken
	errors.As(err, &taken)
	if taken.reason == credsvc.TicketClaimed {
		return redactedError{err, fmt.Sprintf("%s was already resumed as %s; `fugaro cancel %s` ends that run",
			task.ShortRun(oneLine(spec.Resumes)), task.ShortRun(oneLine(spec.RunID)), safetext.Field(spec.RunID))}
	}
	return redactedError{err, fmt.Sprintf("%s was not resumed: %s; `fugaro cancel %s` ends its pause",
		task.ShortRun(oneLine(spec.Resumes)), taken.reason, safetext.Field(spec.Resumes))}
}

// noTicketRefusal is a Cloud Run launch that holds no ticket: R7's three
// answers, each with the fix that clears it.
//
// It is the refusal the removal of the bridge leaves (LM18): the launcher signs
// no identity itself, so a launch with no ticket is a run that would start with
// no identity at all — it would stop at bootstrap, on a launch already paid for
// — and it is named here, before the claim and before anything of the run is
// written. reason is the service's own answer where it gave one and never its
// free text (launchTicketRefusal's rule).
func noTicketRefusal(bridge, reason string, spec *task.Spec) error {
	said := ""
	if reason != "" {
		said = " The service answered " + safetext.Field(reason) + "."
	}
	switch bridge {
	case bridgeNoService:
		return userErr("a run of %s is handed no credentials service address, and only the service issues its identity: run '%s update'", spec.Repo, selfCommand())
	case bridgeNotServed:
		return userErr("a run of %s cannot be launched: the credentials service holds no issuer.%s Run '%s update' ('%s doctor' reads it)", spec.Repo, said, selfCommand(), selfCommand())
	default:
		return userErr("a run of %s cannot be launched: the credentials service is a release behind and does not serve the ticket route.%s Run '%s update'", spec.Repo, said, selfCommand())
	}
}

// executionServesTheService reports whether the run this launch starts will
// read a credentials service address out of its own environment, which is the
// address it claims its ticket at: what this launch writes
// (credentialsServiceLaunchEnv), or what the job it lands on carries from its
// own deployment (internal/infra's projectjobs gives a shared job the address
// where its provider needs it, and a review variant always carries it).
//
// A resident service's launch judges that switch on the same config with the
// facts the installation PUBLISHED filled in (serviceConfig): the one it
// composes carries neither the block nor a repository's record, and a
// container holds no gcloud, so a repository the switch holds off must be
// judged off here rather than handed a ticket its run could never claim.
//
// A launch whose execution carries none signs locally (R7's first answer): the
// job kept its mounts, and a ticket is an identity the run could not claim.
//
// A job this launch cannot read — a backend with no job to read (Cloud Batch,
// whose launches this gate never decides: batchLaunchRefusal refuses an
// unserved one first), a workflow that is no job name (the launch's own steps
// refuse that) — is answered by the launch's own write alone. A read that
// FAILS is remote and refuses the launch: whether the run it starts has an
// identity at all is exactly what cannot be answered then, and the same read
// refuses a minting launch the same way (budgetJobBackend).
func (e *cloudEnv) executionServesTheService(ctx context.Context, slug string, spec *task.Spec, job *launchProjectJob, reviewJob bool) (bool, error) {
	jobProfile := ""
	if job != nil {
		jobProfile = job.Profile
	}
	if len(credentialsServiceLaunchEnv(e.serviceConfig(), jobProfile, spec.Repo, e.policyMode(ctx), reviewJob)) > 0 {
		return true, nil
	}
	be, ok := e.be.(jobBackendEnvReader)
	if !ok {
		return false, nil
	}
	name := launchJobName(slug, spec, job)
	if name == "" {
		return false, nil
	}
	env, exists, err := be.JobFullEnv(ctx, name)
	if err != nil {
		return false, remote(fmt.Errorf("whether the job %s this launch would start carries a credentials service could not be read, so the launch is refused: %w", name, err))
	}
	return exists && env[envCredentialsServiceURL] != "", nil
}

// ticketServiceURL is the installation's credentials service as THIS launch
// reaches it: the block the config it judges the switch on publishes
// (configuredCredentialsServiceURL, the one place the block is read). "" where
// there is none, which is R7's first answer.
func (e *cloudEnv) ticketServiceURL() string {
	return configuredCredentialsServiceURL(e.serviceConfig())
}

// serviceConfig is the config this launch judges the credentials service's
// switch on: its own, or — for the one launcher that holds no record of the
// installation's (a resident service, whose composed config is the
// deployment's own facts: orchestrator_serve.go's base) — that config with the
// facts the switch reads filled in from the record the installation publishes
// (launchService): the service's block where its own config has none, and the
// repositories' records of the roots that were applied with the service on,
// where an entry of its own carries none. Nothing else is taken from the
// published copy, and a record the launch's own entry holds wins whatever it
// says — a `false` is an apply that ran with the switch off, and it has to
// travel — which is the rule the publish keeps (localcfg's mergeRepoRecords).
//
// That record is what makes a resident launch's answer the same one a person's
// launch reaches: a repository whose root was applied with the service off is
// held off for both, so neither hands it an address and neither asks for a
// ticket it could not claim.
func (e *cloudEnv) serviceConfig() *localcfg.Config {
	if e.launchService == nil || e.lc == nil {
		return e.lc
	}
	lc := *e.lc
	if lc.CredentialsService == nil {
		lc.CredentialsService = e.launchService.CredentialsService
	}
	repos := make(map[string]localcfg.Repo, len(e.launchService.Repos)+len(lc.Repos))
	for name, r := range e.launchService.Repos {
		repos[name] = r
	}
	for name, r := range lc.Repos {
		repos[name] = r
	}
	lc.Repos = repos
	return &lc
}

// presentedIdentity is the identity this launch presents to the service: the
// seam a resident service sets, and the launcher's own everywhere else. The
// resident's own token carries no second mint (personMint.Gcloud): it is minted
// for this service's URL, which is the audience the service admits whatever
// release it is.
func (e *cloudEnv) presentedIdentity() func(ctx context.Context, serviceURL string) (personMint, error) {
	if e.identity != nil {
		return func(ctx context.Context, serviceURL string) (personMint, error) {
			tok, err := e.identity(ctx, serviceURL)
			if err != nil {
				return personMint{}, err
			}
			return personMint{Token: tok}, nil
		}
	}
	return launchIdentity
}

// launchTicketRequest is the ask itself, built from the run's own parts: the
// same derivations the sealed token's claims were built from (budgetBranch,
// budgetPRs, launchIdentityWindow), so the ticket a run holds and the claims it
// would have held name one branch, one set of pull requests and one runtime.
func (e *cloudEnv) launchTicketRequest(ctx context.Context, slug string, spec *task.Spec, account string, job *launchProjectJob, jobName identitywire.JobName) (identitywire.TicketRequest, error) {
	me, err := e.lc.Me(ctx)
	if err != nil {
		return identitywire.TicketRequest{}, userErr("%v", err)
	}
	branch, err := budgetBranch(spec)
	if err != nil {
		return identitywire.TicketRequest{}, err
	}
	// The purpose follows the branch the launch names (the ask's own fields,
	// above): this is the one place the two are decided, so a launch cannot ask
	// for the write set of a branch it does not push.
	purpose := identitywire.PurposeReview
	if branch != "" {
		purpose = identitywire.PurposeCode
	}
	window, err := e.launchIdentityWindow(ctx, slug, spec, job)
	if err != nil {
		return identitywire.TicketRequest{}, err
	}
	// T7/D3740: the canonical repository the run's slug is the storage key of,
	// so a service whose table has no answer for the slug still signs the
	// repository claim. accessRunRepo is the CLI's own derivation of the pair
	// (runner.ProviderForSlug and projectpolicy.Canonical), the same one the
	// access gate resolves a run's repository by; a run nothing names a
	// repository for leaves it empty, and the table answers as before (R1
	// phase 1).
	repoClaim, _ := accessRunRepo(slug, spec.Repo)
	req := identitywire.TicketRequest{
		Slug: slug, Run: spec.RunID, Repo: repoClaim, Account: account, Launcher: me,
		Branch: branch, PullRequests: budgetPRs(spec), ContextRepos: contextBareNames(spec.ContextRepos),
		MaxRuntimeSeconds: int(window / time.Second), Attempt: e.issuerAttempt,
		// RS7: the workflow the run implements, and whether it codes or
		// reviews. The purpose is decided by the branch this ask names and by
		// nothing else — a launch that names none pushes nothing, which a
		// review, an artifact and an evaluate launch alike do — because the
		// purpose is what the git token's permission set is chosen by (F5, F6):
		// the service refuses the code purpose to an ask that names no branch
		// (token.Claims.ValidateAt), so the ask and the claim set it becomes
		// cannot disagree.
		Workflow: spec.Workflow, Purpose: purpose,
	}
	// Without fpj a run on a profile job is refused at its storage token
	// (credsvc RunScope); a per-account job names none.
	if job != nil && job.ProfileJob {
		req.ProfileJob = job.Name
	}
	if e.issuerAttempt != "" {
		// A run the resident re-issues reads no context repository (D3136): the
		// reference its ask carries is what makes it the orchestrator's, and
		// LM24's check refuses such an ask that names one.
		req.ContextRepos = nil
	}
	// The pause this launch continues (D3189). The orchestrator always names
	// it. A person names it only where their run keeps context repositories,
	// which the service signs from the paused run's own record (D5181): their
	// other resumes take the grant after the ticket, and it checks the pause.
	if !e.personResume || len(spec.ContextRepos) > 0 {
		req.Resumes = spec.Resumes
	}
	// Job is the full resource name of the Cloud Batch job this launch is about
	// to create, and the empty value for a Cloud Run launch — every launch of
	// that backend names none (R18): the service writes it on the run's record,
	// and the VM that claims the run is held to it (BR1, BR17).
	req.Job = jobName
	req.Placement = placementOf(ctx)
	if req.Placement == identitywire.PlacementLocal {
		// A local run is on no account, and the service refuses an ask naming one.
		req.Account = ""
	}
	return req, nil
}

// runAccount is the service account THIS EXECUTION will run as, which is the
// account the ask names and the one the service holds to this repository's job
// (R4), and the same string the run's slip names: one derivation for both, so a
// launch cannot ask as one account and write a slip its execution can never
// claim (slipIsThisRuns, D1937).
//
// Every launch runs on a profile job (J5d-a), whose runs all claim the one
// shared account (identitywire's ProfileJobAccount, spec item 5, J2a). A named
// account is never a job axis, so no per-account account is derived for it, and
// a review is a run on the ordinary profile job rather than a job of its own
// (spec item 7) — which is why reviewJob decides the class a run may act as and
// never the account it runs as.
func (e *cloudEnv) runAccount(ctx context.Context, slug string, spec *task.Spec, codingJob, job *launchProjectJob, reviewJob bool, variant string) (string, error) {
	if job == nil || !job.ProfileJob {
		// A launch that resolved no profile job is refused before this
		// (launchProjectJobFor, J5d-a), so this is a caller that never launched
		// anything: the one account a run can claim is a profile job's.
		return "", userErr("%s has no job-shape job to claim an account on: run `fugaro update` in its checkout, then launch again", spec.Repo)
	}
	return identitywire.ProfileJobAccountID + "@" + e.lc.GCPProject + ".iam.gserviceaccount.com", nil
}

// askRetry makes the ask, and makes it again while nothing answered it (R1).
// A refusal is never retried — the contract's four codes are decisions (a
// ticket already claimed is claimed for good, a caller the route does not admit
// is not admitted by asking again), and the runner's rule for the same route is
// the same — and a retry that lands asks for the SAME run, which the service
// answers with a new ticket and the death of the old one (R6), so a retry after
// an answer that was lost is not a second identity.
func (i *launchIssuer) askRetry(ctx context.Context, req identitywire.TicketRequest) (identitywire.TicketResponse, error) {
	for attempt := 0; ; attempt++ {
		out, err := i.ask(ctx, req)
		if err == nil {
			return out, nil
		}
		var unanswered *ticketUnanswered
		if !errors.As(err, &unanswered) {
			return identitywire.TicketResponse{}, err
		}
		if attempt >= len(ticketWaits) {
			// Still a *ticketUnanswered, which the daemon reads as the service
			// being away, unless the caller itself gave up.
			if errors.Is(ctx.Err(), context.Canceled) {
				return identitywire.TicketResponse{}, orchestrator.TagCall(orchestrator.DepCredentialsService, context.Canceled, unanswered)
			}
			return identitywire.TicketResponse{}, unanswered
		}
		if werr := ticketSleep(ctx, ticketWaits[attempt]); werr != nil {
			return identitywire.TicketResponse{}, werr
		}
	}
}

// ask makes one attempt: the identity this launch presents, the contract's ask,
// and the answer read back strictly. Every failure it answers with a
// ticketUnanswered is one a retry is for; everything else is final.
//
// Nothing here can put a value a caller sent into an error: the identity token
// is never formatted into one, and the answer is read for its status, its size
// and its shape alone.
func (i *launchIssuer) ask(ctx context.Context, req identitywire.TicketRequest) (identitywire.TicketResponse, error) {
	var out identitywire.TicketResponse
	// Final, unlike a mint that failed: a retry cannot answer it.
	if err := checkTokenTrust(ctx, i.service); err != nil {
		return out, err
	}
	actx, cancel := context.WithTimeout(ctx, slipGrantTimeout)
	defer cancel()
	identity, err := i.identity(actx, i.service)
	if err != nil {
		// The mint is this launch's own credential and it is read per attempt,
		// as the slip's is read per call: a metadata server that was not there
		// yet is an attempt nothing answered (the runner's own reading of its
		// claim's mint).
		return out, &ticketUnanswered{mint: true, err: remote(fmt.Errorf("%w: this launch could not mint the identity it presents to the installation's credentials service, so no ticket was asked for: %s. '%s doctor' reads the installation's service, and '%s update' re-applies it; then launch again", errLaunchTicketAnswer, oneLine(err.Error()), selfCommand(), selfCommand()))}
	}
	body, err := json.Marshal(req)
	if err != nil {
		// The ask is strings, counts and ids, so this cannot fire: refused
		// rather than sent half-built, and the reason names no value.
		return out, errors.New("the ticket ask could not be built")
	}
	// The slip's own client, and not a second one: no redirect (the request
	// carries this launcher's ID token, and a followed 307 would carry it to
	// whatever host a Location named), no cookie jar, one bound.
	resp, err := personMintDo(actx, identity, func(ctx context.Context, token string) (*http.Response, error) {
		hreq, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimSuffix(i.service, "/")+identitywire.TicketPath, bytes.NewReader(body))
		if err != nil {
			return nil, errors.New("the ticket ask could not be built")
		}
		hreq.Header.Set("Content-Type", "application/json")
		hreq.Header.Set("Accept", "application/json")
		if err := googlecred.Authorize(hreq, token); err != nil {
			return nil, err
		}
		return slipClient().Do(hreq)
	})
	if err != nil {
		return out, i.unanswered(remote(fmt.Errorf("%w: the installation's credentials service could not be reached, and a launch on an installation that has one takes its run's identity there: no ticket was issued and nothing started; check that the service is deployed and answering — '%s doctor' reads the installation's service and '%s update' re-applies it — and launch again", errLaunchTicketAnswer, selfCommand(), selfCommand())))
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxTicketAnswerBytes+1))
	if err != nil {
		return out, i.unanswered(remote(fmt.Errorf("%w: the service's answer could not be read, so this launch holds no ticket and nothing started: launch again, and '%s doctor' reads the installation if it happens twice", errLaunchTicketAnswer, selfCommand())))
	}
	// Read before the status is judged, and bounded: a refusal's body is where
	// the code the operator acts on lives, and nothing reads an unbounded body
	// to find it.
	if slipRouteAbsent(resp.StatusCode) {
		return out, fmt.Errorf("%w: the service answered %d, which is the answer of a service whose release does not serve this route", errLaunchTicketReleaseBehind, resp.StatusCode)
	}
	if resp.StatusCode != http.StatusOK {
		refused := launchTicketRefusal(req, resp.StatusCode, data)
		if errors.As(refused, new(*orchestrator.LaunchHeld)) {
			return out, refused
		}
		if resp.StatusCode >= http.StatusInternalServerError && !errors.Is(refused, errLaunchTicketAbsent) {
			refused = orchestrator.TagCall(orchestrator.DepCredentialsService, httpjson.NewServiceAnswer(resp.StatusCode, resp.Header, data), refused)
		}
		return out, refused
	}
	if len(data) > maxTicketAnswerBytes {
		return out, i.unanswered(remote(fmt.Errorf("%w: the service's answer is larger than a ticket's, so nothing was started", errLaunchTicketAnswer)))
	}
	if err := identitywire.DecodeStrict(data, &out); err != nil {
		// Strictly, and generously for nothing: a field this release does not
		// know is a ticket read out of a document it does not understand.
		return out, i.unanswered(remote(fmt.Errorf("%w: the service's answer is not one of this contract's (it is read strictly: one JSON object, and no field this release does not know), so nothing was started; run '%s update' — the CLI and the service its installation runs are two halves of one release", errLaunchTicketAnswer, selfCommand())))
	}
	return out, nil
}

// unanswered wraps an attempt nothing answered, which is the one thing a retry
// is for.
func (i *launchIssuer) unanswered(err error) error { return &ticketUnanswered{err: err} }

// launchTicketRefusal reads a refusal body and turns it into the sentence a
// person is owed: what the service refused, and the fix. It is pairServiceRefusal's
// shape for this route: the code is what this CLI acts on, and it and any of
// the service's own text are printed through safetext's rule for another
// writer's text. Only identity_refused prints the service's message (one line,
// safetext.Field), because that code covers causes only the message tells apart.
//
// The four codes branch exactly as C1's own note says this CLI may: not_served
// is one of R7's three bridge answers and is answered as absence; every other
// code is a refusal with the fix, and none of them may be read as a bridge.
//
// It is handed the whole ask and not its two names, because identity_refused is
// ONE code for causes a person acts on differently and one of them is the
// installation's own state: an ask that names a job met the service's Batch
// opt-in (BR22, R17), and a launch that named none never did. That is the one
// thing this CLI knows about the refusal that the code does not carry, and the
// sentence for it is the only place the opt-in cause can reach a person.
func launchTicketRefusal(req identitywire.TicketRequest, status int, body []byte) error {
	slug, run := req.Slug, req.Run
	e, err := credsvc.ReadWireError(status, body)
	if err != nil {
		// A refusal whose body is not one of the contract's: damage to the
		// answer rather than a decision, so it is an attempt nothing answered
		// and a retry is made — the sentence below is what a person reads once
		// the waits are spent.
		return (&launchIssuer{}).unanswered(remote(fmt.Errorf("%w: the service refused the ask (%d) and the refusal is not one of this contract's bodies (one JSON object naming a code): run '%s doctor' — it reads the installation's service and what it was deployed with — and '%s update', which re-applies it; the service's own log has the answer it wrote", errLaunchTicketAnswer, status, selfCommand(), selfCommand())))
	}
	code := safetext.Field(e.Error)
	if e.Error == credsvc.ErrorStateUnavailable && req.Resumes != "" {
		return fmt.Errorf("%w: the resume could not be judged just now; run `fugaro resume %s` again", errLaunchTicketRefused, task.ShortRun(oneLine(req.Resumes)))
	}
	switch e.Error {
	case identitywire.LaunchHeld:
		return heldByService()
	case identitywire.RefusalNotServed:
		// The service's own answer for a revision whose identity half is not
		// configured (I1): R7's second bridge answer, and the sentence below is
		// never printed — the launch signs locally instead.
		return fmt.Errorf("%w: the service answered %s", errLaunchTicketNotServed, code)
	case identitywire.RefusalCallerNotAdmitted:
		return fmt.Errorf("%w: %s — a run's ticket is asked for by the people this installation's roster names, and this machine's credential is not one of them; '%s update' is what renders that roster into the service, and '%s doctor' prints the service's own answer if the refusal stays", errLaunchTicketRefused, code, selfCommand(), selfCommand())
	case identitywire.RefusalNoLaunchScope:
		return fmt.Errorf("%w: %s — this machine's credential is admitted, and the repository %s is not one it may launch; the roster the service verifies against names the repositories each caller may launch, and '%s update' is what renders it", errLaunchTicketRefused, code, oneLine(slug), selfCommand())
	case identitywire.RefusalRepoRequired:
		// The service of the phase-2 release resolves no repository from a
		// slug (T8): the launcher's own name is the only source of one, and an
		// ask that carries none is a CLI older than the service or a launch
		// whose repository this machine could not name.
		return fmt.Errorf("%w: %s — the service resolves no repository from a slug and this ask names none: run '%s update' to converge them", errLaunchTicketRefused, code, selfCommand())
	case identitywire.RefusalRecordTaken:
		// The reason alone: what follows it tells the caller to take a new run
		// ID, which a resume cannot.
		reason := strings.TrimPrefix(e.Message, credsvc.RequestRefusedPrefix)
		if i := strings.IndexAny(reason, ",;"); i >= 0 {
			reason = reason[:i]
		}
		if reason = safetext.Field(reason); reason == "" {
			reason = "its ticket is taken"
		}
		return &ticketTaken{reason: reason,
			err: fmt.Errorf("%w: %s — run %s is taken (another caller's, claimed or registered). Launch a new run", errLaunchTicketRefused, code, task.ShortRun(oneLine(run)))}
	case identitywire.RefusalIdentityRefused:
		// A service of the release behind refuses this ask for what the ASK
		// carries and not for anything about the run: its route decodes the
		// body strictly, and every field this release added to the ask is one
		// it does not know. That is the release skew R7 exists for, on the one
		// route that cannot be bridged — this launcher signs nothing locally on
		// a refusal — and it is stated here rather than answered as the record
		// refusal below: a person sent to launch another run id would launch
		// again and be refused again, because no run id is what is wrong.
		if field, unknown := unknownTicketField(e.Message); unknown {
			if field == "placement" {
				return fmt.Errorf("%w: %w: run '%s update'", errLaunchTicketRefused, errLocalTicketUnsupported, selfCommand())
			}
			return fmt.Errorf("%w: %s — the service knows no %s field of this ask, so this CLI is newer than the service its installation runs: '%s update' converges them", errLaunchTicketRefused, code, field, selfCommand())
		}
		// An ask that NAMES a job has one cause more, and it is the
		// installation's own rather than the run's (BR22, R17, D3112): the
		// service refuses an ask that names a job where its deploy input says
		// the installation has not opted in to Batch, and the fix for that is
		// the operator's — the fact, and the update that renders it into the
		// service — so it is named FIRST, because a person sent to launch
		// another run id by an installation that has not opted in would launch
		// again and be refused again. A resume has causes of its own, and a
		// refusal by the run's intent states its reason's word, so each prints
		// the service's reason.
		if req.Job != "" && req.Resumes == "" && e.Reason == "" {
			return fmt.Errorf("%w: %s — %s's ticket was refused: no Batch opt-in (an operator runs '%s backends use cloud-batch' then '%s update'), or the record is taken", errLaunchTicketRefused, code, task.ShortRun(oneLine(run)), selfCommand(), selfCommand())
		}
		// The service's own reason is what a person acts on: a fixed list of
		// guesses sends them to launch new run ids when the cause is the
		// account.
		reason := safetext.Field(strings.TrimPrefix(e.Message, credsvc.RequestRefusedPrefix))
		if reason == "" {
			return fmt.Errorf("%w: %s — run %s was refused with no reason given: '%s doctor' reads the service", errLaunchTicketRefused, code, task.ShortRun(oneLine(run)), selfCommand())
		}
		return fmt.Errorf("%w: %s — run %s: %s", errLaunchTicketRefused, code, task.ShortRun(oneLine(run)), reason)
	default:
		return fmt.Errorf("%w: %s, which this release knows no ticket refusal by: run '%s update', which converges a CLI and the service its installation runs — they are two halves of one release — and the service's own log has the refusal it wrote", errLaunchTicketRefused, code, selfCommand())
	}
}

// unknownTicketField is the field of this ask a service's refusal does not
// know, when that is what the refusal is: a service of the release behind
// decodes the ask strictly (identitywire.DecodeStrict) and refuses the whole
// body by the name of the first field it does not have. The service's message
// is READ here and never printed — what the refusal above names is a field of
// this release's own ask, matched out of its own tags, so a value another
// writer wrote reaches nothing a person reads.
//
// It is read off the type and not off a list, because the question is exactly
// "a field of this ask" and a list would be a second spelling of the ask that
// drifts the first time one of them is renamed.
func unknownTicketField(refusal string) (string, bool) {
	t := reflect.TypeOf(identitywire.TicketRequest{})
	for i := range t.NumField() {
		name, _, _ := strings.Cut(t.Field(i).Tag.Get("json"), ",")
		if name != "" && name != "-" && strings.Contains(refusal, `unknown field "`+name+`"`) {
			return name, true
		}
	}
	return "", false
}

// ticketRedact returns err with the ticket removed from its text: a backend
// error may quote the request it was given, and the ticket is in that request.
// Unwrap still reaches err, so errors.Is finds backend.ErrRejected and the
// launcher drops its claim exactly as before. A nil ticket, or a nil err, is
// returned as is.
func ticketRedact(err error, t *launchTicket) error {
	if err == nil || t == nil || t.value == "" {
		return err
	}
	return redactedError{err: err, text: agent.Redact(err.Error(), []string{t.value})}
}

// redactedError is an error whose text has had a secret removed; Unwrap is
// the original, so its kinds are still found.
type redactedError struct {
	err  error
	text string
}

func (e redactedError) Error() string { return e.text }
func (e redactedError) Unwrap() error { return e.err }

// launchTicketUsable reports whether a ticket is one this launch will put on an
// execution: one printable value, within the bounds internal/runner's
// BackendFromEnv holds it to. The journey of a value that fails this is one way
// — the launcher is long gone when the run reads it, and all that is left there
// is a halt at bootstrap — so the shape is asked before the ticket is carried
// anywhere. A ticket's own spelling names the slug and the run it is for, which
// is the service's business and its claim's to judge; this side asks only what
// the run will ask.
func launchTicketUsable(v string) bool {
	if len(v) < launchTicketMinBytes || len(v) > launchTicketMaxBytes {
		return false
	}
	for i := 0; i < len(v); i++ {
		if v[i] < 0x21 || v[i] > 0x7e {
			return false
		}
	}
	return true
}
