package identitywire

// The launch route's contract (C-launch of docs/job-launch-grant): a launcher
// asks the credentials service to start a run's profile job. The reader outside
// this package reads docs/job-launch-grant/contract-launch.md.

// LaunchPath is where a launcher asks the service to start a run (D4605).
const LaunchPath = "/v1/launch"

// LaunchRequest names a run and the bounds it launches under. Every field is a
// name, a bound or a public handle (D4607): none is a command, an env value, an
// `args` or a job name, so a forged field buys no reach.
type LaunchRequest struct {
	// Slug and Run name the run; the service reads that run's task.json.
	Slug string `json:"slug"`
	Run  string `json:"run"`
	// Profile and Entry name the profile job, which the service holds to the
	// repository's mapped jobs. Entry is never empty.
	Profile string `json:"profile"`
	Entry   string `json:"entry"`
	// TimeoutSeconds is positive and at most the installation's maximum.
	TimeoutSeconds int `json:"timeout_seconds"`
	// Services are a subset of the closed set postgres, redis and firebase.
	Services []string `json:"services,omitempty"`
	// Slip and PersonSlip are slip ids, handles and never secrets.
	Slip       string `json:"slip,omitempty"`
	PersonSlip string `json:"person_slip,omitempty"`
	// Resumes is a valid run id the service checks against its own pause record.
	// The orchestrator sends exactly one of Resumes and Attempt, never both, and
	// no other class sends either.
	Resumes string `json:"resumes,omitempty"`
	// Attempt names the orchestrator's recorded, unstarted attempt.
	Attempt AttemptID `json:"attempt,omitempty"`
	// Backend is LaunchBackendBatch for a Cloud Batch run, and empty for Cloud
	// Run: a service behind this release then reads the ask it always did.
	Backend string `json:"backend,omitempty"`
	// Docker asks for the VM's Docker daemon. Only a Batch run may ask.
	Docker bool `json:"docker,omitempty"`
	// Probe asks only whether the caller would be admitted; nothing starts.
	Probe bool `json:"probe,omitempty"`
}

// LaunchBackendBatch repeats backend.CloudBatch, which this package cannot
// import; a test holds them equal.
const LaunchBackendBatch = "cloud-batch"

// LaunchResponse is the answer to a launch that started (or, for a probe,
// would be admitted).
type LaunchResponse struct {
	Execution string `json:"execution,omitempty"`
	Job       string `json:"job,omitempty"`
	LogURL    string `json:"log_url,omitempty"`
	// Admitted is the probe's answer.
	Admitted bool `json:"admitted,omitempty"`
}

// The closed refusal types of the launch route (D4610). A caller branches on
// the type and never on the message.
const (
	LaunchNotAdmitted = "not_admitted"
	LaunchNoScope     = "no_scope"
	LaunchBadAsk      = "bad_ask"
	LaunchNoTitle     = "no_title"
	LaunchLaunched    = "launched"
	LaunchNotDeployed = "not_deployed"
	LaunchRejected    = "rejected"
	// LaunchResumeRefused is sent only to an ask that holds a slip: an older CLI
	// reads a word it does not know as an unknown outcome.
	LaunchResumeRefused = "resume_refused"
	// LaunchHeld is an admin's hold on new runs: a wait, sent as a 503 by every
	// route that starts one. An older CLI reads it as an outage.
	LaunchHeld = "launch_held"
	// LaunchUnknown is an ambiguous outcome, not a refusal: the caller keeps its
	// claim and points at --retry.
	LaunchUnknown = "unknown"
)

// LaunchRejectedForbidden is the reason of a 403 from the platform, which differs
// from the plain rejected reason because a fresh binding can take minutes.
const LaunchRejectedForbidden = "denied; a new job's grant can take minutes"

// LaunchRejectedNotOptedIn is the reason of a Batch launch the published opt-in
// does not allow: no platform refused it.
const LaunchRejectedNotOptedIn = "not opted in to Cloud Batch (an operator runs fugaro backends use cloud-batch)"

// LaunchHeldMessage is a held launch's one line on the routes that have no
// refusal line of their own. Who set the hold and why is never in it.
const LaunchHeldMessage = "new runs are on hold; nothing started"

// launchReasons are the fixed reasons (D4618); no ticket, slip or caller text
// ever goes into one.
var launchReasons = map[string]string{
	LaunchNotAdmitted: "you are not on this installation's roster",
	LaunchNoScope:     "you may not launch this repository",
	LaunchBadAsk:      "the launch request is malformed",
	LaunchNoTitle:     "the task has no title",
	LaunchLaunched:    "this run was already launched",
	LaunchNotDeployed: "its job-shape job is not deployed; run fugaro update",
	LaunchRejected:    "Google Cloud refused it",

	LaunchResumeRefused: "its pause or its context repositories do not allow it",
	LaunchHeld:          "new runs are on hold",
}

// The reasons a run is refused for what its intent says (ST2 of
// docs/orchestrator-reliability): a closed set. They travel in the refusal's
// reason beside a type every release knows, because an older CLI reads a type it
// does not know as an unknown outcome and keeps its claim.
const (
	IntentNone       = "intent-none"
	IntentClosed     = "intent-closed"
	IntentRepository = "intent-repository"
	// IntentAsk is the ticket route's: the ask names another branch, pull
	// request, workflow or context than the stored task.
	IntentAsk    = "intent-ask"
	IntentNoTask = "intent-no-task"
	IntentTask   = "intent-task"
	IntentTitle  = "intent-title"
	IntentKind   = "intent-kind"
	IntentRecipe = "intent-recipe"
	IntentEngine = "intent-engine"
	IntentBase   = "intent-base"
)

var intentReasons = map[string]string{
	IntentNone:       "the orchestrator has no open intent for it",
	IntentClosed:     "its intent is no longer one to start",
	IntentRepository: "its intent is for another repository",
	IntentAsk:        "the request is not for its stored task",
	IntentNoTask:     "its intent names no stored task yet",
	IntentTask:       "its task is not the one its intent names",
	IntentTitle:      "its task has no title",
	IntentKind:       "its task and its intent differ in kind or pull request",
	IntentRecipe:     "its task and its intent differ in recipe",
	IntentEngine:     "its task and its intent differ in engine",
	IntentBase:       "its task and its intent differ in base branch",
}

// IntentReason answers the fixed text of an intent's refusal, and false for a
// word outside the set.
func IntentReason(code string) (string, bool) {
	r, ok := intentReasons[code]
	return r, ok
}

// LaunchReason answers the fixed reason of a refusal type, and false for a type
// that is not a refusal.
func LaunchReason(typ string) (string, bool) {
	r, ok := launchReasons[typ]
	return r, ok
}

// LaunchRefusalMessage is the one line a refusal is shown as (D4618).
func LaunchRefusalMessage(reason string) string {
	return "the credentials service refused the launch: " + reason + "; nothing started"
}

// LaunchServices is the closed set of services a launch may name. It repeats
// config.ServiceNames, which this package cannot import; a test holds them equal.
var LaunchServices = []string{"postgres", "redis", "firebase"}
