// Package gateway is the per-run budget gateway: a loopback proxy between
// Claude Code and the model API that holds the real credential, allows
// only the stage's pinned models and the request shapes the price table
// can bound, reserves each call's worst case against the run's cap before
// sending it, and settles the call from the usage the response reports.
//
// It never rewrites a body, never buffers a stream, and never logs a header
// or a body. Money is integer micro-dollars throughout.
//
// It retries one thing, once (forward.go, sendRetryingOnce): a Messages call
// whose upstream failed before any byte of its answer had reached the agent
// -- a transport error, or a 5xx or a 429 status -- is sent once more, after
// a short fixed delay, with the same request, the same upstream, the same
// credential and the same reservation. The rule is the client's own view:
// nothing a client has already seen is ever replayed, so a stream cut after
// its first byte is not retried (that is the runner's retry of a whole stage,
// internal/runner), a 4xx other than 429 is never retried, and a service
// upstream (KindService) is not retried here at all. A first attempt that
// failed after its request had been written and before it answered is
// charged the call's whole reservation whatever the retry answered: the
// upstream may have generated for it, and nothing here read what that cost.
//
// The credentials service has a retry of its own, one layer out: the helpers
// this package exports (export.go) are reused by internal/credsvc, which
// forwards a run's calls to one of several credentials and retries a call on
// the next one when a credential answers a usage limit -- once per
// credential, and only before the first byte of the answer has reached the
// client. Like this gateway's own, it happens inside the one client request
// the gateway reserved for, so the call settles once either way.
//
// A halt's Detail (a Refusal's, or HaltExternal's) is shown to the agent in
// the 403 every later call gets, as one line clipped to 300 bytes. The
// gateway does not redact it: callers must keep it free of secrets.
package gateway

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"log/slog"
	"math"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"time"

	"golang.org/x/oauth2"

	"github.com/dimipaun/fugaro/internal/backend"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/pricing"
)

// Mode is how the gateway treats the run's cap.
type Mode string

const (
	// Observe accounts for every call and logs the ones Enforce would
	// refuse, but refuses nothing for money.
	Observe Mode = "observe"
	// Enforce refuses a call whose worst case doesn't fit under the cap,
	// and halts the run.
	Enforce Mode = "enforce"
)

// Upstream is where calls go and with what credential.
type Upstream struct {
	Kind string // "anthropic", "vertex", KindOAuth (tier A, oauth.go) or KindService (C1.15, service.go)
	// BaseURL overrides the real API's base for tests: "" is
	// https://api.anthropic.com, or the Vertex host of each call's
	// location. KindService requires it: it is the credentials service's own
	// URL, which has no default. It must be https, or http on a loopback
	// address.
	BaseURL string
	APIKey  string             // anthropic: the real key; KindOAuth: the subscription token, sent as its bearer token and only to Anthropic's own endpoint
	Token   oauth2.TokenSource // vertex: called per request (it caches)
	// VertexProject is the only GCP project a Vertex path may name.
	VertexProject string
	// VertexLocations are the locations a Vertex path may name:
	// CLOUD_ML_REGION plus every VERTEX_REGION_* value.
	VertexLocations []string
	// Service, with KindService, is how this job identifies itself to the
	// credentials service (C1.15, service.go). It is required for that kind
	// and must be nil for every other: the credential a service run's calls
	// are made with is the service's own, never one of the job's, and
	// validate refuses a service upstream that carries an in-job credential
	// (D143).
	Service *Service
}

// Workspace is the run's second upstream (D2980, D2981): the workspace's
// credentials service, which serves the kinds of credential the run's own
// repository's project does not serve itself.
//
// **Where the address comes from.** It is the address the run's own
// credential-route record carries — the record the member's `fugaro update`
// published for that one repository and the run read once at its start (C2, R4)
// — and never one from the run's environment (R3, F32): an address a launcher
// supplies is an address a launcher can move, and this gateway mints for
// whatever address it reads an ID token whose audience is that address, so the
// two are read from one place and cannot drift apart.
//
// **What a call to it carries, and what it cannot carry.** The job's Google
// identity and the run's own token, and nothing else of the member's: there is
// no slip field here and no declaration, so no call this gateway builds for it
// can present one (R18). A member's slip claim secret is its own, and the
// workspace's service is outside the member.
//
// **Why the kinds are not named here.** Which kinds are served from the
// workspace is the record's own answer, read once by the runner with
// creds.Route.Holder and handed over as the one fact this package acts on
// (Options.ModelFromWorkspace): a record's holder per kind is one thing, held
// in one package, and this package does not respell it. It could not read the
// record for itself in any case: internal/creds imports internal/budget, which
// imports this package, so the import is a cycle and the record's types cannot
// be named here at all.
type Workspace struct {
	// Address is the workspace's credentials service, exactly as the run's route
	// record carries it: a scheme and a host only, https or http on a loopback
	// address (validate refuses anything else). Every call to it, and the ID
	// token minted for it, is minted for this address and no other.
	Address string
	// IDToken mints the job service account's Google ID token for the
	// audience it is called with — the address above, which is the audience
	// Cloud Run IAM checks on the workspace's service. It is called once per
	// request, with that address rather than with a value this package holds,
	// so a call cannot be made with a token minted for a destination other
	// than the one it is sent to. An error means the call is not sent.
	//
	// It is called from concurrent calls, so it must be safe for that.
	IDToken func(ctx context.Context, audience string) (string, error)
	// RunIDToken is the run's own Firebase ID token, the budget identity the
	// launcher minted (HeaderRunIdentity), which is also the identity the
	// workspace's service verifies the run by (F30, O4). It is read per request
	// — the session's token changes under it — and an empty value means the
	// call is not sent: a call to the workspace's service under this run's
	// other identity is not a call this gateway makes.
	//
	// It is called from concurrent calls, so it must be safe for that.
	RunIDToken func() string
	// Job is the Cloud Run job name the run reports it is in (HeaderRunJob):
	// the claim the service holds to the job-name rule and decides nothing
	// from. validate refuses one that could not be a job name.
	Job string
	// SlipID and SlipClaim are the workspace's own slip (C1's PersonSlipEnv
	// id and the claim secret the workspace's claim answered, WC8): they are
	// presented on every call this run makes to the workspace's service and
	// on none it makes to its own, under C1's two names
	// (WorkspaceSlipHeader, WorkspaceSlipClaimHeader). Both are all or
	// nothing, and a run the workspace granted no slip carries neither: it
	// sends the same call it sent before this field existed (R4).
	//
	// The secret is a credential and nothing here logs it: like Service's own
	// it is a value rather than a function, because the run claims the
	// workspace's slip once at bootstrap and the claim does not change under
	// a running gateway. It is held in the runner's memory and never in the
	// job's environment.
	SlipID    string
	SlipClaim string
}

// upstream is Workspace as this package serves it: the service kind (C1.15's
// paths, headers and refusals), at the address the record carries, with the
// job's identity, the run's own token and the workspace's own slip when the run
// holds one. The Upstream declares no credential or account, which is R18 held
// structurally rather than by a rule a later edit could forget: there is no
// field here to set one from.
//
// The slip this Service carries is the workspace's and never the member's: the
// pair below is Service.WorkspaceSlipID, which travels under C1's own header
// names, so no edit here can make a workspace call present the slip a member's
// own service granted (R4, F13).
func (w *Workspace) upstream() Upstream {
	address := w.Address
	return Upstream{
		Kind:    KindService,
		BaseURL: address,
		Service: &Service{
			Job:                w.Job,
			RunIDToken:         w.RunIDToken,
			IDToken:            func(ctx context.Context) (string, error) { return w.IDToken(ctx, address) },
			WorkspaceSlipID:    w.SlipID,
			WorkspaceSlipClaim: w.SlipClaim,
		},
	}
}

// Options configure a gateway.
type Options struct {
	Upstream Upstream
	// Routes send the models they claim to a provider, each with its own
	// credential; every other model goes to Upstream. Only with the
	// anthropic upstream, or with a service upstream — of which a route that
	// declares api-key is a switched run's, whose provider keys stay on the
	// runner path (B2.2, R6/D1634), and one that is Served is the
	// credentials service's own (KS5, R1/R12).
	Routes []Route
	// Workspace, when set, is the run's second upstream: the workspace's
	// credentials service (D2981), which the run reaches for the kinds its own
	// project does not serve. It is built whenever the run's route moves any
	// kind there — a run may call it at all only for a kind the record moved —
	// and the model upstream this gateway serves is Upstream or Workspace
	// depending on ModelFromWorkspace below. nil is a run with no record and a
	// record that moves nothing, which is a run with no second service at all.
	Workspace *Workspace
	// ModelFromWorkspace is the run's own route record's answer for the model
	// kind: the run read the record once at its start and
	// creds.Route.Holder(creds.KindModel) answered creds.HolderWorkspace
	// (C2, D2982). The record's types cannot be named in this package (see
	// Workspace), so the runner reads it there and hands over this one fact.
	//
	// It is what makes the routing decision final: with it true the model
	// upstream IS Workspace, for the whole run, so a model call goes to the
	// service the route names and never to the other one — when that service
	// has no credential the run waits for it rather than falling through to
	// the service the project serves (D2989). With it false, and with a
	// Workspace set for some other kind, the model calls go to Upstream
	// exactly as they do in a run that never read a record.
	ModelFromWorkspace bool
	Prices             *pricing.Table
	Mode               Mode
	Cap                pricing.Micros // enforce: > 0; observe: 0 accounts only
	Log                *slog.Logger   // the runner's, which redacts; nil discards
	Client             *http.Client   // nil: a default with no overall timeout (streams are long)
	// Lease, when set, is where the gateway's budget comes from: it holds
	// only what the lease granted, asks for more when a call doesn't fit,
	// and releases what is unused at Close. Cap is then ignored (the lease
	// owns every cap), and Mode only decides whether a cap refusal may
	// halt the run (enforce) or never does (observe). nil is M9a's static
	// Cap, unchanged.
	Lease Lease
	// Socket, when set, is a unix socket path the gateway also listens on:
	// the way in for an agent that runs in a fence of its own, which has a
	// loopback of its own and cannot reach the one below (RS0's A3,
	// internal/fence). It is a second listener, never a replacement — the
	// loopback address stays what URL answers, and Claude Code still reads
	// the request's URL and Host from it. "" listens on the loopback alone,
	// which is the whole of the way in for a run that is not isolated.
	Socket string
	// EndStageWait bounds how long EndStage waits for a stage's calls in
	// flight; 0 is 30 s. Tests shorten it.
	EndStageWait time.Duration
	// StageLimit, when set, is the per-stage governor this run enforces: what
	// a stage may spend before the gateway stops it, above the run's own cap
	// (plan T7.2, D331, D332). It is nil in the core — a gateway with none
	// enforces the run's spend cap, the lease's sub-cap and the stage's pinned
	// models, exactly as it did before the hook existed — and the limits
	// behind it are ee/governance's (D527, D530). It is set once, before
	// Start, and never replaced.
	StageLimit StageLimit
	// OnServiceAnswer, when set, is called once for every answer the
	// credentials service gives (KindService, C1.15): the tier a Messages
	// call settles by (C1.16's ledger hook), the credential's name a run
	// records (C1.19) and the switch it logs, and the typed exhausted answer
	// the runner waits on (C1.17).
	//
	// It is called from concurrent calls, with no lock of this package's
	// held, so it must be safe for that; it is never called for an answer
	// from another upstream kind. A call it is not told about is the
	// answer's own fault (an answer this gateway could not read halts the
	// run instead) — never the hook's.
	OnServiceAnswer func(ServiceAnswer)
	// ChainServed says the credentials service serves this run's model calls
	// (R2, chain_names.go): the gateway holds no key and no table, sends the
	// run's current stage on every call it makes to the service (HeaderStage,
	// dropped from the caller's own headers first) and no header naming a
	// model, and reads the answer's source, fallback and served-model members
	// into OnChainAnswer below. It is false in the core and for a run whose
	// repository has not migrated, and a gateway with it false behaves exactly
	// as it did before this contract — which is what lets the migration land
	// one repository at a time (R25).
	//
	// It is set once, before Start, and never replaced: the run's route to the
	// service is decided at its start (D2982).
	ChainServed ChainServed
	// OnChainAnswer, when set, is called once for every served call of a
	// chain-serving gateway whose answer named the source that served it
	// (ChainAnswerFunc, chain_names.go). It is the step's record: it folds the
	// fallback flag over the stage's calls and takes the last call's source
	// (CS8). It is called from concurrent calls, with no lock of this package
	// held, and a nil hook is not an error.
	OnChainAnswer ChainAnswerFunc
}

// DefaultGeos are the usage.inference_geo values a default request is
// served with (absent counts as ""). Any other is priced as a surprise.
var DefaultGeos = []string{"", "global"}

// MaxRequestBytes is the largest request body the gateway reads (the
// API's own limit); a larger one is refused with 413.
const MaxRequestBytes = 32 << 20

// endStageWait bounds how long EndStage waits for the stage's calls.
var endStageWait = 30 * time.Second

// Stage is what the gateway allows while a stage runs.
type Stage struct {
	Name            string // implement, review, fix
	Model           string // the role's model (main agent and subagents)
	Background      string // the background model; "" when unset
	Vision          string // the run's agent.models.vision, which the image refusal names; not a pin, and "" when unset
	MaxOutputTokens int64  // bounds max_tokens on Model's requests only; 0: none
}

// StageReport is what a stage's calls cost and what they tried that the
// gateway refused.
type StageReport struct {
	Calls int // calls sent upstream
	// Agents is the stage's distinct sub-agents: the agent IDs its calls
	// carried into settle, each counted once. Claude Code sends an agent ID
	// only for a sub-agent's calls, so an empty one is the main session,
	// which is no sub-agent and is not counted. The ID is Claude Code's own
	// claim and nothing here verifies it. A call refused before it reserves
	// -- a parse error, a pin violation, a halt, a 429 -- carries its agent
	// ID in its log line but never settles, so it is in no count here: this
	// is the sub-agents whose calls the stage admitted, not every one the
	// stage spawned.
	Agents int
	// Used is the money this stage's calls settled: tiers B and C, and
	// every call of a run with no cascade, which has no tier at all.
	Used pricing.Micros
	// Notional is what tier-A calls settled this stage: the run's
	// subscription usage, which is reported for visibility and counted
	// against no cap (C1.16, D140). It is disjoint from Used, and the
	// stage's whole model figure is their sum.
	Notional pricing.Micros
	// NotionalBy is Notional by serving model (F23): the tier-A spend reads
	// per model as the billed part does through ByModel, so one model's
	// notional dollars can be told from its billed ones.
	NotionalBy map[string]pricing.Micros
	// ByTier is the settled money by credential tier (C1.16, D140): the
	// per-call split the by-tier counters are written from. Its keys are the
	// tiers as the service spells them -- TierB and TierC, "B" and "C", what
	// charge.tier carries off the answer -- and not the database rules' own
	// spelling, which is lower case (`b`, `c`): internal/budget maps the one
	// to the other as it writes the leaves, so a reader of this report sees
	// the spelling the service sent. A tier-A call is Notional and is in no
	// key here, and a call that did not go through the service is in none
	// either: it is real money but no tier.
	ByTier       map[string]pricing.Micros
	ByModel      map[string]pricing.Micros // by serving model
	ByRoute      map[string]pricing.Micros // by provider route (Claude calls have none)
	Reported     pricing.Micros            // what providers said their calls cost: a complete call settles on it (D2640), and it floors the charge for a service tier no one prices
	Unreconciled pricing.Micros            // charged from reservations, not from reported usage
	Overrun      pricing.Micros            // charged above the calls' reservations
	// ReportedBy is what providers said this stage's calls cost, by serving
	// model (F7): Reported split the way ByModel splits the charge, so a
	// reader with no stage logs can put a model's charge beside its report.
	// No route fee is in it, a call with no report adds nothing, and
	// Reported is its sum.
	ReportedBy map[string]pricing.Micros
	// TableLoBy and TableHiBy are what the price table would have charged
	// the calls an upstream reported a cost for, at the selected tier's
	// cheapest and dearest ends, by serving model, with no route fee
	// (D2650, SA1.6). They are the band a report is read against, which is
	// why a call with no report is in neither: the table settled it, so its
	// charge would only make the band agree with itself.
	TableLoBy map[string]pricing.Micros
	TableHiBy map[string]pricing.Micros
	// UnreportedCalls counts this stage's settled calls whose response
	// carried no provider cost: how much of ReportedBy and of the band the
	// report is actually over.
	UnreportedCalls int
	WouldHalt       int // observe: calls enforce would have refused
	UsageUnparsed   int // 2xx calls settled at their reservation
	// StreamsCut is how many of this stage's streamed calls the upstream's
	// own end ended before their terminal event: the model was answering, the
	// agent read a stream that closed before completion, and neither this
	// gateway nor the agent stopped it (every cut is logged, with its side).
	// It is disjoint from UsageUnparsed: a cut stream may still have said
	// enough usage to settle the call, and a call that settled unparsed may
	// have had a whole stream. A runner reads it to tell a stage whose
	// stream the route dropped from one that failed for a reason about the
	// work (internal/runner's one transient retry).
	StreamsCut int
	Tokens     int64 // reported tokens: input, cache writes, cache reads and output
	// TokensBy is Tokens by serving model (F25), keyed as ByModel's dollars
	// are so that one model's dollars and its tokens share a row in what a
	// reader draws from the stage. The run record's model_tokens keeps its
	// own keys -- the model the gateway priced each call under -- and its
	// meaning.
	TokensBy   map[string]pricing.Usage
	Violations []string // what the stage asked for that isn't allowed, first first
	// ServiceTiers are the usage.service_tier values this stage's responses
	// reported that the table has no multiplier for ("priority" among them),
	// each recorded once, first first. Such a call is charged the
	// conservative multiple of the rates the call is otherwise priced at
	// rather than refused, so the tier is a fact the run reports and not a
	// violation (internal/pricing, ConservativeTierMultiplier). The names are
	// the provider's own, clipped; nothing here treats one as a claim about
	// the price, which is the table's. What the report prints is bounded
	// (ServiceTierSet.List): a provider answering a different tier on every
	// call grows the count, never the report.
	ServiceTiers ServiceTierSet
	Waited       int // calls told to retry (429) because in-flight calls held the budget
}

// StageLimit is the per-stage governor a gateway consults: the stage budget,
// the token ceiling, the review ratio and the fan-out stop behind it are
// governance's, and they are ee/governance's (plan T7.2, D331, D332; D527,
// D530). The gateway knows the hook and nothing of the policy behind it, and
// Options.StageLimit is nil in the core: an untagged build bounds no stage and
// enforces exactly what it enforced before the hook existed (D522).
//
// Both methods are called with this package's lock held, from the goroutine of
// the call they are about, so an implementation must not block, take a lock or
// call back into the gateway. Neither may keep what it is handed: a
// StageLimitView carries the running stage's live counters.
type StageLimit interface {
	// Begin is called for every stage the gateway begins, with the stages it
	// has already ended: the review ratio is a rule about one stage relative
	// to another, and the stage it reads — implement — is in Ended.
	Begin(v StageLimitView)
	// Stop is the decision before a call that reserves up to Needed. A Reason
	// stops the stage: in enforce mode the call is refused with 403 and every
	// later call of that stage is refused with it, and in observe mode the call
	// is admitted and the stop is counted in the stage's report and logged, as
	// the cap's own would-halt is (observe never refuses). The run's own cap is
	// unaffected, and the next stage the run opens is admitted as any stage is —
	// a governance stop is scoped to the stage it stopped, because the runner
	// opens one more stage after it (T7.2's checkpoint call). An empty Reason
	// admits the call, and the cap decides as it always did.
	Stop(v StageLimitView) StageStop
}

// StageLimitView is what a StageLimit is handed: the gateway's own stage and
// its report so far, the reports of the stages already ended, the run's ledger
// and the call's worst case.
type StageLimitView struct {
	Stage  Stage
	Report StageReport
	// Ended are the reports of the stages this gateway has ended, by the name
	// each ran under. The gateway owns the map: a limit reads it and never
	// writes it.
	Ended map[string]StageReport
	// Ledger is the run's money so far, for a limit whose bound is about the
	// run rather than the stage (T8.2's expectation threshold).
	Ledger Ledger
	// Needed is the worst case of the call about to reserve, and 0 for Begin.
	Needed pricing.Micros
}

// StageStop is a limit's refusal of the call it was asked about: the reason
// the run record's own vocabulary carries (a governance halt reason), and the
// detail the halt and the run log show. A stop is not a run-wide halt: the
// stage is what it stops.
type StageStop struct {
	Reason string
	Detail string
}

// Halt says why the gateway stopped forwarding calls.
type Halt struct {
	Reason string // "run_cap"; with a lease also repo_daily_cap, global_daily_cap, no_cap, kill_switch
	Scope  string // "run", "repo" or "global"; "" is "run"
	Detail string // "run cap $20.00 reached ($19.84 spent, $1.30 needed)"; with nothing spent, "cannot hold a call that needs up to"
	// WorkspaceRefusal, when set, says the workspace's own credentials
	// service refused this call, and which of the workspace's refusals it
	// was: one of the three gateway.WorkspaceRefusals (workspace_refusal.go).
	// It is read off the refusal the service answered and from nowhere else,
	// so it is set only where the service said so — never inferred from a
	// reason, a scope or a detail, which a member's own service writes the
	// same way. Empty for every other halt, which is every halt this gateway
	// wrote before the marker existed.
	WorkspaceRefusal string
	// ServiceReason is the credentials service's own sentence for a
	// request_refused answer, bounded and made safe. It is for the job log and
	// the run record only: the agent's answer and Detail never carry it.
	ServiceReason string
	At            time.Time
}

// Ledger is the run's money: what the cap grants, what settled calls
// used, and what calls in flight hold in reserve.
//
// Used is the money a mixed run paid — tiers B and C — and Notional is the
// tier-A part of what its model calls cost, which is what the run's
// subscription spent rather than the run (C1.16, D140). They are disjoint:
// a reader that wants the run's whole model figure adds them, and one that
// wants what it owes reads Used. A run with no cascade has no tiers, so its
// Notional is zero and Used is exactly what it always was.
type Ledger struct {
	Granted, Used, Notional, Reserved pricing.Micros
	// FallbackUSD is the real money the run's fallback calls spent (C1, CS8,
	// D140): the calls the credentials service served from a source that is
	// not the chain's first and a metered source paid for. It is a part of
	// Used and not a figure beside it -- those calls are charged, held to the
	// caps and settled exactly like the calls they fell back from -- and a
	// fallback a subscription served is in Notional and in no part of this,
	// because no dollar of it was paid (P12). Zero for every run the service
	// does not serve, and for one whose chain never fell back.
	FallbackUSD pricing.Micros
	// CacheReadTokens and CacheWriteTokens are the run's prompt-cache read
	// and write token totals: plain sums of the calls' reported usage, not a
	// dollar split, which the price table's one blended figure per call
	// cannot give (P12). A run whose calls read nothing from cache and wrote
	// nothing to it has zero of both, which is the truth and not a missing
	// figure.
	CacheReadTokens  int64
	CacheWriteTokens int64
	// ModelTokens is the same calls' token counts by the model the gateway
	// priced each of them under: the model the request named, which the
	// gateway admitted as a pin and charged the table's rates for (G1.2,
	// F8). It is deliberately not keyed by the serving model a response
	// named, which is what ByModel's dollars follow: that name is the
	// upstream's claim -- a snapshot suffix, or another model entirely --
	// and the counts a repricing of the run reads back have to be the run's
	// own. A call whose usage the gateway could not read is in no key, as it
	// is in no total above. Empty for a run that read no usage at all.
	ModelTokens map[string]pricing.Usage
	// ReportedBy, TableLoBy and TableHiBy are the run's report and table
	// band by serving model, and UnreportedCalls the calls that carried no
	// report (F24, D2650); the meanings are the stage report's own fields'.
	// They are the run-level figures a reader takes rather than a sum of the
	// stages' reports: a call that settles after its stage's report was
	// taken is in them, and it is in no stage report at all. No route fee is
	// in the report or in either end of the band.
	ReportedBy      map[string]pricing.Micros
	TableLoBy       map[string]pricing.Micros
	TableHiBy       map[string]pricing.Micros
	UnreportedCalls int
}

// Server is a running gateway.
type Server struct {
	o Options
	// wsModel is the route's answer for the model kind (Options.ModelFromWorkspace),
	// kept here because two things ask it after the start: which upstream the
	// model calls went to, and which service's refusal a halt is worded for.
	wsModel bool

	log    *slog.Logger
	token  string
	url    string
	client *http.Client
	srv    *http.Server
	ln     net.Listener
	// uln is the unix listener Options.Socket asked for, nil without one:
	// its file is removed at Close, so a path a later run reuses is never a
	// socket of this one's.
	uln    net.Listener
	socket string

	base       context.Context // ends every upstream request when cancelled
	cancelBase context.CancelFunc
	handlers   sync.WaitGroup // every request being handled
	closeOnce  sync.Once
	closeErr   error

	haltCh chan Halt

	// hctx ends when HaltExternal runs: it cancels the upstream calls in
	// flight. A halt the gateway decides itself never does: calls already
	// holding a reservation finish.
	hctx  context.Context
	hstop context.CancelFunc
	// gctx is the lease's context: it ends only when Close's own wait
	// runs out, so a grant already in flight isn't cut off and lost.
	gctx  context.Context
	gstop context.CancelFunc

	grants sync.WaitGroup // the top-up goroutine, so Close sees its grant land

	countSlots chan struct{} // bounds the token counts in flight

	// mu guards everything below: one mutex, one ledger.
	mu       sync.Mutex
	used     pricing.Micros
	reserved pricing.Micros
	overrun  pricing.Micros // all calls', for the invariant check
	// notional is what tier-A calls settled this run: the subscription's
	// own usage, kept apart from used because it is not money and no cap
	// counts it (C1.16, D140).
	notional pricing.Micros
	// fallbackUSD is the part of used that bought a fallback: the calls the
	// credentials service served from a source that is not the chain's first
	// and a metered source paid for (C1, CS8, D140). It reaches the run's
	// record through the Ledger, and it is kept here rather than summed from
	// the stages' reports for the reason used and notional are: a call that
	// settles after its stage's report was taken is in the run's figure and
	// in no stage's.
	fallbackUSD pricing.Micros
	// lastCacheRead, lastCacheKnown and lastModel are the last settled
	// call's cache-read tokens, whether its usage was read at all, and its
	// serving model: what the next answer's switch is estimated from
	// (F24). A call whose usage could not be read leaves lastCacheKnown
	// false, so the estimate that follows says "unmeasured" rather than
	// zero.
	lastCacheRead  int64
	lastModel      string
	lastCacheKnown bool
	// cacheRead and cacheWrite are the run's prompt-cache read and write
	// token totals, summed over every call whose usage was read -- notional
	// ones included, since a cascade run's cache behaviour is as much its
	// own as its money is. They reach the run's record through the Ledger
	// (P12).
	cacheRead  int64
	cacheWrite int64
	// modelTokens is the run's token counts by the model the gateway priced
	// each call under (G1.2, F8): the run's own counts, which reach its
	// record through the Ledger the way the cache totals beside them do.
	// They are summed here rather than in a stage's report for the same
	// reason the totals are -- a call that settles after its stage's report
	// was taken is in the run's figures and in no stage's -- and the gate is
	// the same `usageRead`, so the per-model sums and the cache totals are
	// the same tokens counted two ways, exactly.
	modelTokens map[string]pricing.Usage
	// reportedBy, tableLoBy, tableHiBy and unreportedCalls are the run's
	// per-model report and table band and the calls that carried no report
	// (F24, D2650), with the stage report's own fields' meanings. They are
	// kept beside used and notional for the reason modelTokens is: a call
	// that settles after its stage's report was taken is in the run's
	// figures, and summing the stages' reports would drop it.
	reportedBy      map[string]pricing.Micros
	tableLoBy       map[string]pricing.Micros
	tableHiBy       map[string]pricing.Micros
	unreportedCalls int
	halt            *Halt
	haltMsg         string
	// haltDelivered records that the halt was sent on haltCh (which is then
	// closed): the gateway delivers one halt per server, and a stage limit's
	// stop is delivered before any run-wide halt can be.
	haltDelivered bool
	wouldHalted   bool           // observe: enforce would have halted by now
	granted       pricing.Micros // lease: the sum of what the lease granted, less what was released
	flight        *topUp         // lease: the top-up in flight, if any
	stage         *stageState
	// side is the side call's stage, if one is open (BeginSide). It lives
	// beside stage and never replaces it.
	side *stageState
	// sideTokens is every side token issued: one that is no longer open is
	// refused, never served as the live stage.
	sideTokens map[string]bool
	// sideReserved is the part of reserved that side calls hold under a lease.
	sideReserved pricing.Micros
	// unreachableSince is when the outage the run is in began, for the service
	// its calls go to (D2983): the first call that could not reach it. An
	// answer of the service's own clears it (noteServiceReached, service.go) —
	// unless it is the workspace's roster refusal, which puts the clock back
	// where the answer found it (keepUnreachable, R3). The wait an unreachable
	// call is answered with is measured from here, so a stage that meets the
	// same outage again waits for that outage to be over rather than for a
	// bound of its own (noteUnreachable).
	unreachableSince time.Time
	// ended are the reports of the stages this gateway has ended, by the name
	// each ran under: what a stage limit reads to compare one stage with
	// another (the review ratio's implement stage). A gateway with no limit
	// keeps them all the same, and a run has one report per stage name.
	ended map[string]StageReport
	// stoppedStage is the stage a limit stopped, and stageStopMsg the sentence
	// its later calls are refused with. It is not s.halt: a run-wide halt
	// refuses every stage, while a governance stop refuses the stage it
	// stopped and leaves the stage the runner opens after it — the checkpoint
	// — admissible (T7.2).
	stoppedStage string
	stageStopMsg string
	// wsHeadroom and wsHeadroomSet are the room the workspace's own service
	// last delivered on an answer (WorkspaceHeadroomHeader), and whether it
	// ever delivered one. It is ADVISORY: the run's own cap is Options.Cap
	// and the workspace's cap is the service's, which refuses the call
	// itself. A gateway told nothing holds no workspace figure at all, so it
	// stops no run on the workspace's account.
	wsHeadroom    pricing.Micros
	wsHeadroomSet bool
	onLedger      func(Ledger, pricing.Micros) // tests: called after every ledger change
}

// stageState is a running stage; its calls hold it until they settle.
type stageState struct {
	st    Stage
	calls sync.WaitGroup
	rep   StageReport // guarded by Server.mu
	// agents is the agent IDs the stage's calls carried so far, so the
	// report can count them distinctly; the report's Agents is its size.
	agents map[string]struct{} // guarded by Server.mu
	// side marks BeginSide's stage, and token is the credential its calls
	// carry. No budget or service refusal of such a call halts the run or
	// stops a stage.
	side  bool
	token string
}

// Start listens on 127.0.0.1 on a free port and serves until Close. The
// context bounds the start only.
func Start(ctx context.Context, o Options) (*Server, error) {
	if err := o.validate(); err != nil {
		return nil, err
	}
	// The route the run read at its start is applied here, once, before
	// anything downstream is built from the upstream: with the model kind
	// served from the workspace, the workspace's upstream replaces the one the
	// run built for itself, for the whole run and with nothing to fall back to.
	// A model call is answered by the service the route names, or the run waits
	// for it (D2982, D2989).
	wsModel := o.ModelFromWorkspace
	if wsModel {
		o.Upstream = o.Workspace.upstream()
	}
	o.Routes = copyRoutes(o.Routes)
	tok, err := newToken()
	if err != nil {
		return nil, err
	}
	var lc net.ListenConfig
	ln, err := lc.Listen(ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("gateway: listen: %w", err)
	}
	s := &Server{
		o:       o,
		wsModel: wsModel,
		log:     o.Log,
		token:   tok,
		url:     "http://" + ln.Addr().String(),
		client:  upstreamClient(o.Client),
		ln:      ln,
		haltCh:  make(chan Halt, 1),

		modelTokens: map[string]pricing.Usage{},
		reportedBy:  map[string]pricing.Micros{},
		tableLoBy:   map[string]pricing.Micros{},
		tableHiBy:   map[string]pricing.Micros{},
		ended:       map[string]StageReport{},
		countSlots:  make(chan struct{}, maxCountsInFlight),
	}
	if s.log == nil {
		s.log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	if o.Upstream.Kind == KindOAuth {
		// Tier A (oauth.go): the read timeout a subscription call is held to.
		s.client = oauthUpstreamClient(s.client)
	}
	if o.Upstream.Kind == KindService {
		// C1.15 (service.go): the wait for the service's response headers is
		// bounded, and nothing else is. The client's own timeout stays as it
		// is -- none: the call is cancelled by the client that asked for it,
		// by the stage's deadline and by Close, and the service may stream a
		// model answer for minutes -- and a service that is not reachable at
		// all fails the connection instead (D143's halt). What is left
		// unbounded without this is a connection that never answers and
		// never fails either, which would hang the call until the stage's
		// deadline instead of halting the run.
		s.client = serviceUpstreamClient(s.client)
	}
	s.base, s.cancelBase = context.WithCancel(context.WithoutCancel(ctx))
	s.hctx, s.hstop = context.WithCancel(s.base)
	s.gctx, s.gstop = context.WithCancel(context.WithoutCancel(ctx))
	s.srv = &http.Server{
		Handler:           s,
		ReadHeaderTimeout: 30 * time.Second,
		ErrorLog:          log.New(io.Discard, "", 0), // a client's broken connection isn't the run's news
	}
	go func() { _ = s.srv.Serve(ln) }()
	if o.Socket != "" {
		// A file an earlier run left at this path would make Listen fail
		// rather than bind: the path is this run's own (the runner names it
		// under the run's state directory), so what is there is a leftover.
		if err := os.Remove(o.Socket); err != nil && !errors.Is(err, fs.ErrNotExist) {
			_ = s.srv.Close()
			return nil, fmt.Errorf("gateway: unix socket: %w", err)
		}
		uln, err := lc.Listen(ctx, "unix", o.Socket)
		if err != nil {
			_ = s.srv.Close()
			return nil, fmt.Errorf("gateway: unix socket: %w", err)
		}
		// Owner-only, whatever the umask: the socket carries the run's model
		// calls, and the run's own processes are the only ones meant to reach
		// it (they are all the same user).
		if err := os.Chmod(o.Socket, 0o600); err != nil {
			uln.Close()
			_ = s.srv.Close()
			return nil, fmt.Errorf("gateway: unix socket: %w", err)
		}
		s.uln, s.socket = uln, o.Socket
		go func() { _ = s.srv.Serve(uln) }()
	}
	return s, nil
}

func (o Options) validate() error {
	if o.Prices == nil {
		return errors.New("gateway: no price table")
	}
	if o.Socket != "" && !filepath.IsAbs(o.Socket) {
		return fmt.Errorf("gateway: unix socket %q is not an absolute path", o.Socket)
	}
	switch o.Mode {
	case Observe:
		if o.Cap < 0 {
			return fmt.Errorf("gateway: cap %d µ$ is negative", o.Cap)
		}
	case Enforce:
		if o.Cap <= 0 && o.Lease == nil {
			return errors.New("gateway: enforce needs a cap above 0")
		}
	default:
		return fmt.Errorf("gateway: unknown mode %q", o.Mode)
	}
	// The run's own upstream, before the route is applied to it: it is what the
	// routes a run pins are held to (B2.2, R6/D1634), and a run whose model
	// kind is served from the workspace still pins them with its own key.
	u := o.Upstream
	if err := checkBaseURL(u.BaseURL); err != nil {
		return err
	}
	if err := validateRoutes(u, o.Routes); err != nil {
		return err
	}
	// The second upstream (C2, D2981), and the one combination of the two that
	// is not a run at all: a route that serves the model from the workspace with
	// no upstream for it is a gateway that would send the model calls to the
	// service the route says is not theirs.
	if o.ModelFromWorkspace && o.Workspace == nil {
		return errors.New("gateway: the run's route serves the model from the workspace and no workspace upstream was built for it")
	}
	if o.Workspace != nil {
		if err := o.Workspace.validate(); err != nil {
			return err
		}
	}
	switch u.Kind {
	case "anthropic":
		// The key is optional: a run whose models all route through
		// providers has none, and a call that needs this upstream without
		// a key is refused by name (missingAnthropicKey) rather than at
		// startup. A stored key is mounted whenever the secret has a
		// version, so this is a fact about data, not about routing.
	case KindOAuth:
		// Tier A (oauth.go). The credential is not optional here, as the
		// Anthropic key is: this kind exists only to attach one, so a
		// gateway without it is a mistake, refused at start rather than at
		// every call. The base must be Anthropic's own endpoint (D133).
		if err := checkOAuthBaseURL(u.BaseURL); err != nil {
			return err
		}
		if u.APIKey == "" {
			return errors.New("gateway: the OAuth upstream has no credential")
		}
	case KindService:
		// C1.15 (service.go). The destination is required and has no
		// default: it is the installation's own credentials service.
		if u.BaseURL == "" {
			return errors.New("gateway: the service upstream has no base URL")
		}
		// D143, structurally: a service run's calls are made with the
		// credential the service attaches, and an in-job credential beside
		// it is a fallback waiting to happen -- the one thing the ruling
		// refuses. There is nothing to fall back with here, so a gateway
		// built with one is a mistake, refused at start rather than the
		// first time the service is unreachable.
		if u.APIKey != "" || u.Token != nil {
			return errors.New("gateway: the service upstream carries a credential of the job's own: a cascade run's calls are made with the credential the service attaches, and never with one the job holds (D143)")
		}
		if u.Service == nil {
			return errors.New("gateway: the service upstream has no identity")
		}
		if u.Service.IDToken == nil {
			return errors.New("gateway: the service upstream has no job identity (the ID token Cloud Run IAM admits)")
		}
		if u.Service.RunIDToken == nil {
			return errors.New("gateway: the service upstream has no run identity")
		}
		if !validJobName(u.Service.Job) {
			return errors.New("gateway: the service upstream reports no Cloud Run job name")
		}
		// The claim is all or nothing: the service reads a call that
		// presents a slip's id and no claim secret as a request it does not
		// read (credsvc.verifyCallSlip), so a run holding half of one would
		// be refused on every call for a shape this gateway let through. A
		// run holding neither is the one of an installation whose service
		// serves no slip route, and is admitted as it always was.
		if (u.Service.SlipID == "") != (u.Service.SlipClaim == "") {
			return errors.New("gateway: the service upstream carries half a slip: the slip's id and the claim secret are presented together or not at all")
		}
		// The workspace's own slip is held to the same rule, and the two
		// pairs are never carried together: which pair a call travels under
		// is which service it is made to, and a call under one slip of each
		// would be a call the two services could not be told apart by (R4).
		if (u.Service.WorkspaceSlipID == "") != (u.Service.WorkspaceSlipClaim == "") {
			return errors.New("gateway: the service upstream carries half the workspace's slip: the slip's id and the claim secret are presented together or not at all")
		}
		if u.Service.SlipID != "" && u.Service.WorkspaceSlipID != "" {
			return errors.New("gateway: the service upstream carries a member's slip and the workspace's: a call to one credentials service is made under one slip, and the pair it travels in is what says which service granted it (R4)")
		}
	case "vertex":
		if u.Token == nil {
			return errors.New("gateway: the vertex upstream has no token source")
		}
		if u.VertexProject == "" {
			return errors.New("gateway: the vertex upstream has no GCP project")
		}
		if len(u.VertexLocations) == 0 {
			return errors.New("gateway: the vertex upstream has no locations")
		}
		for _, l := range u.VertexLocations {
			if !locationRE.MatchString(l) {
				return fmt.Errorf("gateway: vertex location %q isn't a location name", l)
			}
		}
	default:
		return fmt.Errorf("gateway: unknown upstream %q", u.Kind)
	}
	return nil
}

// validate holds the workspace's second upstream to what Options.validate's
// service arm requires of an upstream, minus the one thing this one cannot
// carry: there is no credential of the job's to refuse beside it. The slip it
// carries is the workspace's own, and it is held to the all-or-nothing rule
// here as the project's slip is there (R4): upstream() is the one place the pair
// is set, so a Workspace carrying half of one is a mistake in code rather than a
// state a run can reach.
//
// The address is required and is held to checkBaseURL, the same rule the run's
// own upstream is: a routed call carries the run's own token to whatever is
// here, so an address that is not a scheme and a host, or that travels in the
// clear off loopback, is a credential sent somewhere nobody chose.
func (w *Workspace) validate() error {
	if w.Address == "" {
		return errors.New("gateway: the workspace upstream has no address: the run's route record carries one for every record, and an empty one is a route this gateway will not call")
	}
	if err := checkBaseURL(w.Address); err != nil {
		return err
	}
	if w.IDToken == nil {
		return errors.New("gateway: the workspace upstream has no job identity (the ID token Cloud Run IAM admits)")
	}
	if w.RunIDToken == nil {
		return errors.New("gateway: the workspace upstream has no run identity")
	}
	if !validJobName(w.Job) {
		return errors.New("gateway: the workspace upstream reports no Cloud Run job name")
	}
	if (w.SlipID == "") != (w.SlipClaim == "") {
		return errors.New("gateway: the workspace upstream carries half its slip: the slip's id and the claim secret are presented together or not at all")
	}
	return nil
}

// checkBaseURL allows "", https on any host, or http on a loopback host,
// with no path, so the real credential never travels in the clear.
func checkBaseURL(s string) error {
	if s == "" {
		return nil
	}
	u, err := url.Parse(s)
	if err != nil || u.Host == "" || u.User != nil || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" {
		return fmt.Errorf("gateway: upstream base %q must be a scheme and a host only", config.RedactURL(s))
	}
	switch u.Scheme {
	case "https":
		return nil
	case "http":
		if ip := net.ParseIP(u.Hostname()); (ip != nil && ip.IsLoopback()) || u.Hostname() == "localhost" || backend.RelayHost(u.Hostname()) {
			return nil
		}
	}
	return fmt.Errorf("gateway: upstream base %q must be https, or http on a loopback address", config.RedactURL(s))
}

// upstreamClient never follows a redirect (it would carry the credential
// elsewhere) and never asks for compression on its own.
func upstreamClient(c *http.Client) *http.Client {
	var out http.Client
	if c != nil {
		out = *c
	} else {
		t := http.DefaultTransport.(*http.Transport).Clone()
		t.DisableCompression = true
		out.Transport = t
	}
	out.Jar = nil
	out.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &out
}

// URL is the gateway's base URL, "http://127.0.0.1:<port>".
func (s *Server) URL() string { return s.url }

// Socket is the unix socket the gateway also listens on, "" when Options
// asked for none. It is what a fenced agent is pointed at: the loopback URL
// above is on the runner's side of the namespace.
func (s *Server) Socket() string { return s.socket }

// Token is the run's gateway token (64 hex characters): the x-api-key an
// anthropic-upstream client must send.
func (s *Server) Token() string { return s.token }

// Halted delivers the halt once, then is closed.
func (s *Server) Halted() <-chan Halt { return s.haltCh }

// Ledger is a snapshot of the run's money. With a lease Granted is what
// the lease granted (less what Close released); with a static cap in
// observe mode it is unbounded (the largest Micros).
func (s *Server) Ledger() Ledger {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ledgerLocked()
}

func (s *Server) ledgerLocked() Ledger {
	l := Ledger{Granted: pricing.Micros(math.MaxInt64), Used: s.used, Notional: s.notional, Reserved: s.reserved,
		FallbackUSD:     s.fallbackUSD,
		CacheReadTokens: s.cacheRead, CacheWriteTokens: s.cacheWrite, ModelTokens: copyUsage(s.modelTokens),
		ReportedBy: copyMicros(s.reportedBy), TableLoBy: copyMicros(s.tableLoBy), TableHiBy: copyMicros(s.tableHiBy),
		UnreportedCalls: s.unreportedCalls}
	if s.o.Lease != nil {
		l.Granted = s.granted
	} else if s.o.Mode == Enforce {
		l.Granted = s.o.Cap
	}
	return l
}

// copyUsage is the run's per-model counts as a reader takes them: a copy, so
// that a Ledger is a snapshot and a call settling after it cannot change what
// its holder read.
func copyUsage(by map[string]pricing.Usage) map[string]pricing.Usage {
	if len(by) == 0 {
		return nil
	}
	out := make(map[string]pricing.Usage, len(by))
	for m, u := range by {
		out[m] = u
	}
	return out
}

// copyMicros is copyUsage for a per-model dollar figure, and a copy for the
// same reason: the ledger's report and band are what a reader holds, and the
// next call's settle must not change them under it.
func copyMicros(by map[string]pricing.Micros) map[string]pricing.Micros {
	if len(by) == 0 {
		return nil
	}
	out := make(map[string]pricing.Micros, len(by))
	for m, v := range by {
		out[m] = v
	}
	return out
}

// BeginStage starts allowing st's models. A stage still running is ended
// without waiting.
func (s *Server) BeginStage(st Stage) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stage = newStageState(st)
	// The stage is begun before a limit sees it: a limit that keeps per-stage
	// state of its own is told which stage it is now about, and the reports
	// of the stages before it are handed over as the gateway holds them.
	if l := s.o.StageLimit; l != nil {
		l.Begin(StageLimitView{Stage: st, Ended: s.ended, Ledger: s.ledgerLocked()})
	}
}

func newStageState(st Stage) *stageState {
	return &stageState{st: st, agents: map[string]struct{}{}, rep: StageReport{
		ByTier:     map[string]pricing.Micros{},
		ByModel:    map[string]pricing.Micros{},
		ByRoute:    map[string]pricing.Micros{},
		NotionalBy: map[string]pricing.Micros{},
		ReportedBy: map[string]pricing.Micros{},
		TableLoBy:  map[string]pricing.Micros{},
		TableHiBy:  map[string]pricing.Micros{},
		TokensBy:   map[string]pricing.Usage{},
	}}
}

func newToken() (string, error) {
	var tok [32]byte
	if _, err := rand.Read(tok[:]); err != nil {
		return "", fmt.Errorf("gateway: token: %w", err)
	}
	return hex.EncodeToString(tok[:]), nil
}

// BeginSide opens a stage for one side call beside the running stage, which
// keeps its models, cap and report. Calls carrying the returned token, and no
// others, belong to it. It spends from the same cap as every stage, and a
// refusal refuses the call alone: it never halts the run (a kill switch still
// does) and never stops a stage. end waits for its calls, reports it to the
// lease and returns its report. One side stage is open at a time.
func (s *Server) BeginSide(st Stage) (token string, end func() StageReport, err error) {
	token, err = newToken()
	if err != nil {
		return "", nil, err
	}
	state := newStageState(st)
	state.side, state.token = true, token
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.side != nil {
		return "", nil, errors.New("gateway: a side call is already open")
	}
	s.side = state
	if s.sideTokens == nil {
		s.sideTokens = map[string]bool{}
	}
	s.sideTokens[token] = true
	return token, sync.OnceValue(func() StageReport {
		s.mu.Lock()
		s.side = nil
		s.mu.Unlock()
		rep := s.finishStage(state)
		s.reportStage(rep)
		return rep
	}), nil
}

// EndStage stops allowing calls, waits (at most 30 s) for the stage's
// calls in flight to settle, and reports the stage. A call that settles
// later still counts in the Ledger, not in this report.
func (s *Server) EndStage() StageReport {
	s.mu.Lock()
	st := s.stage
	s.stage = nil
	s.mu.Unlock()
	if st == nil {
		return StageReport{
			ByTier: map[string]pricing.Micros{}, ByModel: map[string]pricing.Micros{}, ByRoute: map[string]pricing.Micros{},
			NotionalBy: map[string]pricing.Micros{}, ReportedBy: map[string]pricing.Micros{},
			TableLoBy: map[string]pricing.Micros{}, TableHiBy: map[string]pricing.Micros{},
			TokensBy: map[string]pricing.Usage{},
		}
	}
	rep := s.finishStage(st)
	s.mu.Lock()
	s.ended[st.st.Name] = rep
	s.mu.Unlock()
	s.reportStage(rep)
	return rep
}

// finishStage waits for a closed stage's calls and returns its report.
func (s *Server) finishStage(st *stageState) StageReport {
	done := make(chan struct{})
	go func() { st.calls.Wait(); close(done) }()
	wait := endStageWait
	if s.o.EndStageWait > 0 {
		wait = s.o.EndStageWait
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-done:
	case <-timer.C:
		s.log.Warn("budget: stage ended with calls still in flight", "stage", st.st.Name)
	}
	return s.stageReport(st)
}

func (s *Server) stageReport(st *stageState) StageReport {
	s.mu.Lock()
	defer s.mu.Unlock()
	rep := st.rep
	rep.ByTier = make(map[string]pricing.Micros, len(st.rep.ByTier))
	for k, v := range st.rep.ByTier {
		rep.ByTier[k] = v
	}
	rep.ByModel = make(map[string]pricing.Micros, len(st.rep.ByModel))
	for k, v := range st.rep.ByModel {
		rep.ByModel[k] = v
	}
	rep.ByRoute = make(map[string]pricing.Micros, len(st.rep.ByRoute))
	for k, v := range st.rep.ByRoute {
		rep.ByRoute[k] = v
	}
	rep.NotionalBy = copyMicros(st.rep.NotionalBy)
	rep.ReportedBy = copyMicros(st.rep.ReportedBy)
	rep.TableLoBy = copyMicros(st.rep.TableLoBy)
	rep.TableHiBy = copyMicros(st.rep.TableHiBy)
	rep.TokensBy = copyUsage(st.rep.TokensBy)
	rep.Violations = append([]string(nil), st.rep.Violations...)
	rep.ServiceTiers = st.rep.ServiceTiers.clone()
	return rep
}

// enterStage returns the running stage, or the open side stage, with one more
// call held, or nil.
func (s *Server) enterStage(side string) *stageState {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.stage
	if side != "" {
		st = s.side
		if st != nil && st.token != side {
			st = nil
		}
	}
	if st != nil {
		st.calls.Add(1)
	}
	return st
}

// sideToken reads r's credential once against the side tokens: token is the
// open side stage's when r carries it, and ended says r carries one that is
// no longer open.
func (s *Server) sideToken(r *http.Request) (token string, ended bool) {
	got := r.Header.Values("x-api-key")
	if len(got) != 1 {
		return "", false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.side != nil && subtle.ConstantTimeCompare([]byte(got[0]), []byte(s.side.token)) == 1 {
		return got[0], false
	}
	return "", s.sideTokens[got[0]]
}

// violationNow records what a stage asked for that isn't allowed, on the
// running stage: for a path that has no stage handle of its own (the token
// count, which takes none). No stage is running: nothing to record.
func (s *Server) violationNow(v string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stage != nil {
		s.violationLocked(s.stage, v)
	}
}

// violationLocked is the append violationNow and violation share; the caller
// holds s.mu.
func (s *Server) violationLocked(st *stageState, v string) {
	if !contains(st.rep.Violations, v) {
		st.rep.Violations = append(st.rep.Violations, v)
	}
}

// violation records what a stage asked for that isn't allowed.
func (s *Server) violation(st *stageState, v string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.violationLocked(st, v)
}

// Close cancels every upstream request in flight (each settles as its
// state says), then stops listening and waits for the handlers. With a
// lease it then releases what the run granted and didn't use, once.
func (s *Server) Close(ctx context.Context) error {
	s.closeOnce.Do(func() {
		s.cancelBase()
		if err := s.srv.Shutdown(ctx); err != nil {
			_ = s.srv.Close()
			s.closeErr = fmt.Errorf("gateway: close: %w", err)
		}
		done := make(chan struct{})
		go func() { s.handlers.Wait(); s.grants.Wait(); close(done) }()
		select {
		case <-done:
		case <-ctx.Done():
			s.gstop() // give up on a grant still in flight
			if s.closeErr == nil {
				s.closeErr = fmt.Errorf("gateway: close: %w", ctx.Err())
			}
		}
		defer s.gstop()
		if s.socket != "" {
			// After Shutdown, which closed the listener: what is left is the
			// file, and a run that ends with it on disk leaves a path its
			// next execution has to clear.
			_ = os.Remove(s.socket)
		}
		if err := s.releaseUnused(ctx); err != nil && s.closeErr == nil {
			s.closeErr = err
		}
	})
	return s.closeErr
}

// route is where a request goes.
type route struct {
	count     bool   // a token count: free, forwarded without a reservation
	upstream  string // the upstream URL, query included
	pathModel string // vertex: the model the path names
	// anthropic upstream: the request's path and query, so a pinned
	// provider model can be sent to its own base instead (see withRoute).
	path, query string
	provider    *Route // the provider the model is routed to; nil: Options.Upstream
	side        string // the side stage's token the call carries (BeginSide); "": a stage call
}

// ServeHTTP routes on URL.Path only; the raw query is forwarded as is.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.handlers.Add(1)
	defer s.handlers.Done()
	if r.URL.Path == "/api/hello" && r.Method == http.MethodHead {
		w.WriteHeader(http.StatusOK)
		return
	}
	side, ended := s.sideToken(r)
	if ended {
		writeError(w, http.StatusUnauthorized, "authentication_error", "fugaro: the side call is over")
		return
	}
	var rt route
	switch s.o.Upstream.Kind {
	case "anthropic", KindOAuth, KindService:
		// Tier A (oauth.go) and the credentials service (C1.15, service.go)
		// serve the same paths, with the same gateway token, as the
		// Anthropic upstream: only the destination and the credential
		// differ. A service upstream's base URL is required and is the
		// service's own, so anthropicBase is the service's base for it --
		// the function is "the base this upstream sends to" and nothing
		// about Anthropic's host is assumed below.
		p := r.URL.Path
		if r.Method != http.MethodPost || (p != "/v1/messages" && p != "/v1/messages/count_tokens") {
			writeError(w, http.StatusNotFound, "not_found_error", "fugaro: the budget gateway doesn't serve "+r.Method+" "+logValue(p))
			return
		}
		if !s.authorized(r) && side == "" {
			writeError(w, http.StatusUnauthorized, "authentication_error", "fugaro: the gateway token is missing or wrong")
			return
		}
		rt = route{count: p == "/v1/messages/count_tokens", upstream: anthropicBase(s.o.Upstream) + p + s.upstreamQuery(r), path: p, query: s.upstreamQuery(r)}
	case "vertex":
		var ok bool
		var why string
		if rt, ok, why = s.vertexRoute(r); !ok {
			writeError(w, http.StatusNotFound, "not_found_error", "fugaro: "+why)
			return
		}
	}
	rt.side = side
	if side != "" && rt.count {
		writeError(w, http.StatusNotFound, "not_found_error", "fugaro: a side call has no token count")
		return
	}
	if msg, halted := s.refusalNow(); halted {
		writeHalt(w, msg)
		if !rt.count {
			s.logCall(callLog{stage: s.stageName(), model: rt.pathModel, status: http.StatusForbidden, pricedAs: pricedTable, settled: settledZero,
				sessionID: r.Header.Get("x-claude-code-session-id"), agentID: r.Header.Get("x-claude-code-agent-id")})
		}
		return
	}
	if rt.count {
		s.forwardFree(w, r, rt)
		return
	}
	s.handleMessages(w, r, rt)
}

func (s *Server) authorized(r *http.Request) bool {
	got := r.Header.Values("x-api-key")
	return len(got) == 1 && subtle.ConstantTimeCompare([]byte(got[0]), []byte(s.token)) == 1
}

func (s *Server) stageName() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stage == nil {
		return ""
	}
	return s.stage.st.Name
}

func anthropicBase(u Upstream) string {
	if u.BaseURL != "" {
		return trimSlash(u.BaseURL)
	}
	return "https://api.anthropic.com"
}

func query(r *http.Request) string {
	if r.URL.RawQuery == "" {
		return ""
	}
	return "?" + r.URL.RawQuery
}

func trimSlash(s string) string {
	for len(s) > 0 && s[len(s)-1] == '/' {
		s = s[:len(s)-1]
	}
	return s
}

// writeError answers with an API error body the gateway made itself.
// Only a gateway-made error the client may retry (an upstream failure,
// a busy budget, an unreachable budget backend)
// leaves out x-should-retry: false.
func writeError(w http.ResponseWriter, status int, typ, message string) {
	h := w.Header()
	h.Set("Content-Type", "application/json")
	if status != http.StatusBadGateway && status != http.StatusTooManyRequests && status != http.StatusServiceUnavailable {
		h.Set("x-should-retry", "false")
	}
	w.WriteHeader(status)
	_, _ = fmt.Fprintf(w, `{"type":"error","error":{"type":%s,"message":%s}}`, jsonString(typ), jsonString(message))
}

func writeHalt(w http.ResponseWriter, msg string) {
	writeError(w, http.StatusForbidden, "permission_error", msg)
}
