package cli

import (
	"fmt"
	"io"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/dimipaun/fugaro/internal/report"
	"github.com/dimipaun/fugaro/internal/updatecheck"
	"github.com/dimipaun/fugaro/internal/versionstamp"
)

// The default view's budget. doctor prints a verdict and then only what the
// reader has to do — one line per finding and the command under it, a check's
// repeated findings collapsed to one counted line — because the owner
// pasted a full run (seven warnings, about fifteen informational lines, several
// sentences of six hundred characters) and asked who was meant to read it. The
// measurements and the audit findings are still there, behind --all; the
// security ones behind --security as well. An installation with nothing wrong
// prints one line and no count (the owner's rule of 2026-10-31): what doctor
// measured is not a finding to announce, so the classes below keep the two
// apart and the unclassified default is the finding.
//
// doctorDefaultMaxLines is what the tests hold the default view to on the state
// the owner pasted, and doctorLineLimit is the width one line may take: a
// terminal wraps at 80 to 120 columns, and a line that has to be scrolled
// sideways is the same failure as a line nobody reads.
const (
	doctorDefaultMaxLines = 25
	doctorLineLimit       = 160
	// doctorTitleLimit is what one finding's title may take on the default
	// screen: the owner's "a title of at most 100 characters". The whole
	// sentence is not lost — --all and --json print it whole.
	doctorTitleLimit = 100
	// doctorHeadLimit is what one finding's whole head may take: the icon, the
	// id, that title and the topic tag together, so a long per-instance id
	// cannot push the line past 140 characters.
	doctorHeadLimit = 140
)

// The classes a check falls in. Only the last four reach the default view.
const (
	// doctorClassActionable is something is wrong and the reader fixes it: one
	// sentence, one command or one action.
	doctorClassActionable = "actionable"
	// doctorClassUpdate is something `fugaro update` puts right, so the fix is
	// that one command and never a step of its own.
	doctorClassUpdate = "update"
	// doctorClassDecision is the owner's to choose: the state is valid, and the
	// line names the command for each choice.
	doctorClassDecision = "decision"
	// doctorClassMeasure is what doctor measured or could not measure, with
	// nothing the reader has to do about it: the price catalog's age, the
	// launcher grant count, who can sign a budget token, whether a policy is
	// published. The default view counts none of them and prints none of them —
	// an installation with nothing wrong is one line (the owner's rule of
	// 2026-10-31), and a measurement is not a finding to announce. --all prints
	// them, and --security prints the security half of them.
	doctorClassMeasure = "measure"
	// doctorClassAudit is a finding the default view counts in its summary
	// rather than printing: the IAM and security sweep's own (an unverified
	// provider privacy setting, a bucket grant whose shape is not the one this
	// Fugaro writes), and every info check doctor has not classified at all,
	// which is the safe default — so a short output is never read as a clean
	// one, and a check added later is never hidden by omission.
	doctorClassAudit = "audit"
	// doctorClassSecurity is the one class the default view both prints and
	// counts: an item with its fix, and a count in the "N security findings"
	// count the summary ends with. It is for a security finding the reader
	// acts on now rather than reviews later (the owner's ruling of 2026-11-01),
	// and no check is in it today: its one member was the model key in the
	// agent's reach, which RT7 removed with the credential rule it was about. Every
	// other check lands in exactly one bucket; a check of this class is
	// deliberately in two.
	doctorClassSecurity = "security"
)

// doctorShownSecurityIDs are the security sweep's checks the default view
// prints as items and counts (doctorClassSecurity). It is a list rather than
// the whole sweep because what the class asks is whether the reader acts on
// the line now: the sweep's other findings — a grant doctor could not derive,
// a provider setting nobody can read from here — are the ones the summary's count
// exists for.
//
// It holds no ID today: its one member was "model-key-in-agent", a model
// credential in a workflow's agent, and RT7 removed that check with the auth
// mode it reported — which model a call is served by is the routing table's
// answer now, and the bundle's own line (routing-bundle-source) is what says
// whether a source's secret is there.
var doctorShownSecurityIDs = map[string]bool{}

// doctorUpdatePrefixes are the checks whose remedy is `fugaro update` itself
// (CLAUDE.md's hard rule: the one documented command brings the installation,
// the policy, the rules, the images and the plugin pin to the new version).
// Matching is by prefix because one of them is a per-instance ID
// (image-config-<workflow>).
//
// The list is what `fugaro update` does today, because the default view may
// not name a command that will not do the work: the converge's own stages are
// preflight, installation, Firebase, images, installation again, secrets,
// plugin and the checkout's repository, rules and policy (init_stages.go), and
// a check whose remedy is none of them is not an update item.
//
// plugin-install joined the class with D942 (U3 of
// docs/plugin-user-scope/implementation-plan.md): the plugin stage *is* the
// install's now, since the merge that wrote the checkout's pin was deleted
// (D949) and the plugin is this machine's, installed at user scope — so the
// class's one command is exactly what repairs "no plugin on this machine" or
// an older one. It sat in doctorMeasureIDs until then, under the note this
// comment used to carry: the class's line named `fugaro upgrade --local` and
// the installation was Claude Code's own move. The check's own sentence keeps
// Claude Code's by-hand form beside the command (doctorUpdateFixes), because
// the marketplace commands are what a machine with no claude on PATH has left.
//
// policy-older-than-binary is here since the policy stage carries the
// migration: a node in a version the chain reaches is what that stage rewrites
// in place (init_policy_migrate.go), and it took `repository` — the stage in
// front of it — admitting the checkout for the run to get there, which is what
// policyReadOnce.exists now does. The line named `fugaro project policy
// publish --delete` and a publish until then, because projectpolicy.Migrate
// had no production caller. One state keeps that line (ownFix): a node below
// the chain's first step, 1 or 2, which no step reaches and the update refuses
// — the ID is in the class for the state the update does repair, and the line
// is the state's.
//
// policy-rules-skew is here, and its line is the plain `fugaro update` in the
// states that command repairs: the rules stage (init_rules_stage.go, the
// owner's rule of 2026-10-30) deploys this release's document over a marker
// that is absent or below this generation, and over a document that is not the
// one this Fugaro generates — what the warning sent the reader here for. The
// line named --firebase-project until that stage existed, and a bare
// --firebase-project is not a command at all: it is a string flag, so `fugaro
// update --firebase-project` fails on the missing value. Two of its states are
// not the update's work and carry their own line (ownFix): the hand-edited
// marker, which the stage reports rather than deploys over, and a marker above
// this binary's generation, whose fix is the newer binary. And cli-version's
// line names the upgrade first: the newer release is not installed yet, so
// `fugaro update` alone would run the old binary.
//
// cli-below-required is cli-version's pair, and its line is the same two
// commands for the same reason: the project's stamp names a release this binary
// is below, so the upgrade comes first and `fugaro update` behind it is what
// brings the installation and the checkout to the version. One of its states
// keeps its own line (ownFix): a stamp this binary cannot read at all, which no
// `fugaro update` repairs — the node has to be corrected in the console (T7) or
// a newer binary has to read it.
var doctorUpdatePrefixes = []string{
	"cli-version",
	"cli-below-required",
	"plugin-install",
	"orchestrator-unit",
	"base-image",
	"image-config-",
	"policy-rules-skew",
	"policy-vs-jobs",
	"policy-older-than-binary",
}

// doctorSecurityPrefixes are the IAM and security sweep's checks: who may read
// a stored credential, who may sign a budget token, what a launcher may start,
// who deploys the credentials service, which job still holds a grant its
// repository's own config no longer gives it. They are audit lines — doctor
// measures them and the owner reviews them — and they move behind --security.
//
// The exception is the rule that binds them: a security finding that is a
// warning is never hidden. One of these IDs reports both a measurement (info)
// and a finding (warning), and a warning one is an item of the default view
// like any other. The other exception is the class, not the severity: a check
// in doctorShownSecurityIDs is printed by the default view whatever its
// severity, and counted in the same summary line.
var doctorSecurityPrefixes = []string{
	"token-signers",
	"secret-readers-unexpected",
	"runs-bucket-iam",
	"launch-route",
	"job-token-grant",
	"credentials-service-deployers",
	"project-secret-extra-accessors",
	// The Batch launchers' roles/batch.jobsEditor grant: an IAM widening check
	// like the rest of the sweep. It is a warning or nothing, never an info
	// line, so today it reaches the default view either way; naming it here is
	// what keeps it in the sweep if it ever gains a measurement.
	"batch-launcher-iam",
	// security-list is D1513's line: the security list in force for a
	// checkout — the floor, the project layer's rows and the repository's own —
	// which is only measured: the default view does not print it and --security
	// does. Its sibling ID, security-list-unused, is the finding the same check
	// makes when a row this repository wrote matches nothing in the base: that
	// one is a warning, so the class is doctorClassActionable and the default
	// view prints it whatever this list says.
	"security-list",
}

// doctorDecisionIDs are the checks whose state is the owner's to choose: doctor
// must not pick one, and the default view names the command for each choice
// rather than a single fix.
var doctorDecisionIDs = map[string]bool{
	// reviews-due-old is the cadence the user keeps (D965): the newest report
	// is more than one period old, which is a state that is valid and is the
	// reader's to choose between writing the period that closed and keeping
	// the cadence they have. Its sibling, reviews-due, is the state that is
	// not: a closed period with no report at all is work, and the class is
	// decided by the ID, which is why the two states carry two IDs.
	"reviews-due-old":         true,
	"secret-scope-shadowed":   true,
	"project-secret-optional": true,
	"provider-secret-name":    true,
}

// doctorMeasureIDs are the checks whose info-severity line is a measurement
// doctor made, and never something the reader has to do: the price catalog's
// age, the launcher grant count, who can sign a budget token, the repositories
// a project's account token reaches, whether a policy is published, where the
// config lives, what the wiring in .claude/settings.json carries, the tool
// lookups that did not answer.
//
// A read that FAILED is not one of them: "could not be read" says the fact is
// unknown, not that it is fine, and an unknown that is filed as a measurement
// is a silent pass — so a check whose info line is an unread state carries
// doctorCheck.unread, and doctorClassOf counts it instead (creds-broken,
// creds-rules, the policy-rules-skew generation read, job-token-grant's
// unchecked summary, policy-published's three unread variants, and the rest).
//
// The list is explicit, and it is a list rather than a rule (an "info severity
// and not ok" test would swallow them all) because the default of
// doctorClassOf is the safe one: an info check doctor has not classified is a
// finding the summary's count counts, never a measurement nobody hears about.
//
// Measured once, at an info severity: every one of these IDs also has a
// warning-or-worse line that is a finding — a stale catalog, a drift, a
// signer that is not the installation's own account, a bucket grant whose
// shape is not the one this Fugaro writes — and the severity guard in
// doctorClassOf is what keeps those in the default view.
var doctorMeasureIDs = map[string]bool{
	// This binary's tag and commit, and the secrets stored for the repository:
	// what doctor read, never something to do.
	"release": true,
	"secrets": true,
	// The update lookup did not answer. Nothing about this installation is
	// wrong, and the newer-release case is the warning variant of the same ID.
	"cli-version": true,
	// pluginwire's one remaining "never a failure" state: cannot compare, which
	// a development build or an unreadable install record leaves. "not
	// installed" and "installed differs" are warnings since D942 (U3 of
	// docs/plugin-user-scope/implementation-plan.md), and the class of both is
	// update — the plugin on this machine is what `fugaro update` installs.
	"plugin-install": true,
	// The standing note the wiring always prints beside its per-notice lines:
	// a fixed sentence about what wiring the plugin blesses, not a finding of
	// this checkout's.
	"plugin-settings-caveat": true,
	// The verifier a base pin needs. The check's own comment is the reason it
	// is here: an absent binary "is not a wrong state", and the pin's own
	// refusal names it when a person needs it.
	"cosign":                 true,
	"provider-price-catalog": true,
	"routing-resolution":     true,
	"routing-cache-markers":  true,
	"project-layer":          true,
	"project-layer-drift":    true,
	"shared-config":          true,
	"shared-config-differs":  true,
	"xdg-temp-dir":           true,
	"policy-published":       true,
	// secret-scope is a listing and nothing else: the secrets a checkout's
	// jobs mount, by the copy Fugaro resolves for each. It is emitted for
	// every checkout whose jobs mount any secret, offers no choice (its one
	// line names the command that lists them again), and the "to decide" block
	// is for checks the owner chooses between.
	"secret-scope":                  true,
	"launch-route-jobs":             true,
	"launch-route":                  true,
	"token-signers":                 true,
	"token-signers-owners":          true,
	"token-signers-google-agents":   true,
	"secret-readers-unexpected":     true,
	"credentials-service-deployers": true,
	"batch-artifact-boundary":       true,
	// The standing note about require_zdr: what the flag prices, and that
	// whether an account's calls are held under zero data retention is a
	// privacy setting Fugaro reads nowhere. It is emitted on every
	// installation whose route the catalog prices (require_zdr is on by
	// default), so a class that counted it would put a count on a screen
	// with nothing wrong in it — and nothing is: the note names no fact about
	// this installation that a reader could act on. --all and --json carry it
	// whole. The check sets no unread marker for the same reason: the fact it
	// cannot read is the provider's account setting, not a read of this
	// installation that did not answer.
	"provider-zdr-unverified": true,
	// The Batch sweep's "not checked: this is a test configuration" line, one
	// per API it does not read there. The warning variant of the same ID is a
	// read that failed.
	"batch-apis":           true,
	"batch-job-definition": true,
	"batch-image-family":   true,
	"batch-log-sink":       true,
	"batch-network":        true,
	"batch-subnetwork":     true,
}

// doctorMeasurePrefixes are the measurements doctor emits once per instance.
// It is empty, and that is the point: every per-instance ID doctor today
// emits is a finding — the sweep's own (runs-bucket-iam-1, job-token-grant-1,
// token-signers-2), and plugin-settings-<n>, one line per notice of what the
// wiring carries, which printed in the default view before doctor had classes
// and is counted by the summary's count since. The one fixed plugin-settings
// line, plugin-settings-caveat, is an exact ID in the list above; the
// per-notice IDs are deliberately not a prefix here, since a prefix is what
// would hide them.
var doctorMeasurePrefixes []string

// doctorActionableInfoIDs are the informational checks that are an action all
// the same: the fix is one thing the reader runs, and hiding it would hide work.
var doctorActionableInfoIDs = map[string]bool{
	"gcp-project-line": true,
	// The issues this machine saved and has not filed: nothing about the
	// installation is wrong, so it is an info line and never a failure, but
	// filing one is a command the reader runs and the summary's count alone
	// would hide it (T-IS13 of docs/troubleshoot-issue).
	"issues-pending": true,
	// The repositories still on their per-repository jobs, each named with the
	// shared project job that replaces it (M3, R3): the jobs are being retired
	// and one `fugaro update` moves them, so the reader has to see the line —
	// but nothing is broken, which is why it is info and never a failure.
	"repo-bound-jobs": true,
	// The run index not keeping up (RI6, F9): an index still building or one
	// whose fold stopped is the ordinary state of a young installation and never
	// a failure, but the one thing to do about it is `fugaro runs reindex`, and
	// the summary's count alone would hide a command the reader has to run before a
	// listing means anything.
	"run-index-incomplete": true,
	// The orchestrator state node close to its size cap: the daemon compacts by
	// itself and the compaction is what clears the ordinary case, so nothing is
	// broken — but a node whose live work fills it is one every write is refused
	// on, and the one command that says where the room has to come from is
	// `fugaro orchestrator state --sizes`.
	"orchestrator-state-size": true,
	// A pause past its resume time with nothing resuming it: a chain that is
	// held for good, whose one fix is `fugaro resume` — a launch, not a repair,
	// so no part of the installation is wrong and this is never a failure.
	"pause-overdue": true,
	// A hold on new runs, which whoever set it lifts by a command.
	holdCheckID: true,
	// A pause that could not be read may be one of those.
	"pause-unread": true,
	// An unanswered breaker question holding the orchestrator, under an hour
	// old. Its severity is info until the question is older than an hour
	// (doctorOrchestratorBreaker), but the one thing to do about it is a
	// command, so it is an item and never a measurement the summary's count hides.
	"orchestrator-breaker": true,
}

// doctorClassOf is the classification, and it is the only place a class is
// decided: doctorCheck carries no class in the code that builds the checks, so
// a check's meaning stays where its sentence is, and --json and the human view
// cannot disagree about what is hidden.
func doctorClassOf(c doctorCheck) string {
	// doctorFinding is the one question every hidden class has to answer no
	// to: does this check fail doctor? checksFail fails on any check that is
	// not ok and whose severity is not "info" — "" fails always, "warning"
	// fails --strict. A check that fails may never be hidden, or the view
	// prints "everything checked is ok" beside an exit code 1.
	finding := !c.OK && c.Severity != "info"
	switch {
	case c.Skipped:
		// A check `--offline` did not run (D946). It is never an item: nothing
		// is wrong, and the class's own command is not the answer to a question
		// nobody asked — which is why this arm sits above the update one, where
		// policy-rules-skew and cli-version would otherwise land. It is never
		// counted either, so it is the measure class in the one sense the views
		// need: --all prints it (in its own words, doctorCheckLine) and no
		// view's total counts it, because a skip is not a finding. Its severity
		// is "info", so it fails nothing, with or without --strict; the
		// `skipped` member is what tells a reader it was not checked, and the
		// default view's summary says how many there were.
		return doctorClassMeasure
	case c.OK && c.Severity == "" && !c.unread:
		// doctor's own bookkeeping: nothing prints it, in any view. A check that
		// is ok AND carries the unread marker is not bookkeeping: its own line
		// says a fact could not be read, and "ok" beside "could not be read" is
		// the silent pass the class rules exist to keep out of the view (the
		// marker is set by a read that did not answer, and the two fields are
		// written by different branches of a check). It falls through to the
		// unread arm below and is counted, never dropped.
		return ""
	case finding && doctorHasPrefix(c.ID, doctorUpdatePrefixes):
		return doctorClassUpdate
	case doctorDecisionIDs[c.ID]:
		// A decision is the owner's whatever its severity, and the default
		// view names the command for each choice: it is never a measurement.
		return doctorClassDecision
	case doctorShownSecurityIDs[c.ID]:
		// A security finding the one screen prints and counts: the item first
		// (the check's own fix is what the reader runs), the count after it, so
		// a reader who skims the summary still learns the sweep has something
		// and a reader who reads the item is not sent to --security to find
		// what the screen in front of them already says.
		return doctorClassSecurity
	case c.unread && !finding:
		// A check whose own line says a fact could not be read, or is unknown.
		// It is never a measurement whatever its ID: an unknown filed as a
		// measurement prints beside "everything checked is ok" as if it had
		// been read — the silent pass, in the shape that matters most, since
		// the state it hides is the one that looks cleanest. A warning-severity
		// unread state keeps its own class above (finding): it already fails
		// doctor and prints in the default view.
		return doctorClassAudit
	case c.OK:
		// A check that passes and still carries a severity is a measurement,
		// not a finding: a check like that names the repositories a
		// project's token reaches when nothing is wrong with it.
		return doctorClassMeasure
	case c.Severity == "info" && doctorIsMeasurement(c.ID):
		// A measurement: doctor read a fact, or could not read one, and the
		// reader has nothing to do about it. It is never counted as a finding,
		// so an installation with nothing wrong ends at its one ok line.
		return doctorClassMeasure
	case doctorHasPrefix(c.ID, doctorSecurityPrefixes):
		if finding {
			// A warning-severity security finding is never hidden.
			return doctorClassActionable
		}
		// The sweep's own finding at an info severity: a grant it could not
		// derive, a provider setting nobody can read from here. Counted in the
		// summary, printed under --security and --all.
		return doctorClassAudit
	case finding:
		// A finding is an item whatever its ID: taking a list of measured IDs
		// as a class on its own hid a stale price catalog and a run that
		// applied no project layer — both warnings, both of which fail
		// --strict while the view says there is nothing to do.
		return doctorClassActionable
	case doctorActionableInfoIDs[c.ID]:
		// An info check whose one fix is a command: gcp-project-line is not a
		// measurement, it is work.
		return doctorClassActionable
	case c.Severity == "info":
		// An info check doctor has not classified: a finding the summary
		// counts, never a measurement nobody hears about (the ruling's default,
		// so a check added later is never hidden).
		return doctorClassAudit
	}
	return doctorClassActionable
}

// doctorIsMeasurement reports whether a check is one of the measurements
// doctorClassOf's allow-list names: an exact ID, or — for a list that is not
// empty — one of the per-instance prefixes beside it.
func doctorIsMeasurement(id string) bool {
	return doctorMeasureIDs[id] || doctorHasPrefix(id, doctorMeasurePrefixes)
}

// doctorHasPrefix reports whether id is one of prefixes or carries one as its
// own prefix (the per-instance IDs: image-config-web, token-signers-3).
func doctorHasPrefix(id string, prefixes []string) bool {
	for _, p := range prefixes {
		if id == p || strings.HasPrefix(id, p) {
			return true
		}
	}
	return false
}

// classifyDoctorChecks returns the checks with Class attached, for `--json`
// and for every view. The input is not modified: a caller's slice is its own.
func classifyDoctorChecks(checks []doctorCheck) []doctorCheck {
	out := make([]doctorCheck, len(checks))
	copy(out, checks)
	for i := range out {
		out[i].Class = doctorClassOf(out[i])
	}
	return out
}

// doctorView is what the reader asked for: the default view, everything
// (--all), or the default view plus the security sweep (--security).
type doctorView struct {
	all      bool
	security bool
	explain  string
	// role is set only for a caller who cannot converge: the screen then asks
	// for their own work alone.
	role string
}

// doctorByRole splits off what such a caller is not asked to do: ask (an
// admin's fix their runs need), admin housekeeping, and what could not be read
// of either. Measurements and skips stay in mine.
func doctorByRole(checks []doctorCheck) (mine, ask, admin, unread []doctorCheck) {
	for _, c := range checks {
		a, class := doctorAudienceOf(c.ID), doctorClassOf(c)
		switch {
		case c.blocksRuns != "":
			ask = append(ask, c)
		case a == doctorAudienceEveryone || c.Skipped || class == "" || class == doctorClassMeasure:
			mine = append(mine, c)
		case c.unread:
			unread = append(unread, c)
		case a == doctorAudienceAdmin:
			admin = append(admin, c)
		case class == doctorClassAudit:
			// A note that fails nothing: counted like anyone's.
			mine = append(mine, c)
		default:
			ask = append(ask, c)
		}
	}
	return mine, ask, admin, unread
}

// doctorAuditHeld are the audit findings a view left out of its lines: the
// security sweep's, and the rest of the audit class. Only a finding
// (doctorIsFinding) is counted: the measurements are what doctor read and found
// nothing in, and a count of them on every clean run is how a reader learns
// to skip the line (the owner's rule of 2026-10-31: an installation with
// nothing wrong prints one line and no count).
type doctorAuditHeld struct {
	security int
	other    int
}

// doctorIsFinding is the one question every hidden class has to answer no to:
// is this something the reader has to know about? A check that fails doctor is
// one (checksFail: not ok, severity not "info"), and so is a check carrying the
// unread marker — a read that did not answer leaves a fact unknown whether the
// check's own result field says ok or not. The marker is what a check that
// could not read something sets, and a hidden check that carries it may not be
// dropped: the alternative is an unknown counted as a measurement, which is the
// silent pass in the one shape nobody can see.
func doctorIsFinding(c doctorCheck) bool {
	return !c.OK || c.unread
}

// doctorVisible are the checks a view prints, in the order doctor ran them: the
// items, the audit half of the security sweep when --security asked for it, and
// the audit findings the view left out, counted by kind. An audit line is never
// dropped in silence: the summary at the end of the default
// screen counts them. A doctorClassSecurity check is the one that is
// both an item and a count, so it appears in shown and in held.security.
func doctorVisible(checks []doctorCheck, v doctorView) (shown, auditSecurity []doctorCheck, held doctorAuditHeld) {
	for _, c := range checks {
		class := doctorClassOf(c)
		if class == "" {
			continue
		}
		security := doctorHasPrefix(c.ID, doctorSecurityPrefixes)
		switch {
		case class == doctorClassMeasure:
			// A measurement: --all carries it, and --security carries the
			// security half of it (a reader who asks for the sweep gets the
			// sweep's own answers). The default view never prints one and never
			// counts one as a finding.
			if v.all || security && v.security {
				auditSecurity = append(auditSecurity, c)
			}
		case class != doctorClassAudit:
			shown = append(shown, c)
			if class == doctorClassSecurity && !v.security {
				// The one class in two buckets: the item above, and the count
				// the summary's count is made of. Under --security the reader has
				// already asked for the sweep, so the count would point at the
				// flag they just passed; the item is on the screen either way.
				held.security++
			}
		case v.all, security && v.security:
			auditSecurity = append(auditSecurity, c)
		case doctorIsFinding(c) && security:
			held.security++
		case doctorIsFinding(c):
			held.other++
		}
	}
	return shown, auditSecurity, held
}

// printDoctorReport prints the human view: one screen for every view; --security
// and --all add the infos they ask for under it.
//
// The default screen is the owner's of 2026-12-08 (the second time, after
// 2026-10-30): one verdict line, then the findings under `==>` headers by who
// acts on them — the one command that fixes a class of them, the ones that need
// a person, the ones that are the reader's to decide. A series of one check's
// instances is one line with a count, and the detail rows stay in --all and
// --json.
func printDoctorReport(w io.Writer, checks []doctorCheck, v doctorView, stamp versionstamp.Result) {
	checks = doctorMarkUpdateUnfixed(checks, stamp)
	var ask, admin, unread []doctorCheck
	if v.role != "" {
		checks, ask, admin, unread = doctorByRole(checks)
	}
	shown, auditSecurity, held := doctorVisible(checks, v)
	// --all prints what was split off (ask has its own block), and --security
	// the sweep whole, whoever asks.
	uncounted := len(unread)
	for i, c := range slices.Concat(ask, admin, unread) {
		if v.all && i >= len(ask) || v.security && doctorIsSecurity(c) {
			auditSecurity = append(auditSecurity, c)
			if c.unread {
				uncounted--
			}
		}
	}
	if v.all {
		uncounted = 0
	}
	todo, decisions := doctorSplit(shown)
	style := doctorStyle(w)
	switch {
	case len(shown) == 0 && held.security+held.other == 0 && !slices.ContainsFunc(auditSecurity, doctorInfoIsFinding) && len(ask)+len(unread) == 0:
		// Nothing to do, nothing left out, and nothing the sweep is about to
		// print that is a finding: the one line the owner asked for. Every
		// measurement doctor made is still in --all and --json, and a
		// measurement printed under --security is not a finding (nothing is
		// wrong in it), so the ok line stands beside it. The green tick is
		// drawn only where colour is on, so a pipe keeps the exact sentence.
		line := "fugaro doctor: ok — everything checked is ok"
		if style.HasColour() {
			line = style.Mark(report.KindDone) + " " + line
		}
		fmt.Fprintln(w, line)
	case len(shown) == 0:
		// Nothing to do, and audit findings this view does not print — held
		// out, or printed below the verdict as the sweep --security asked for:
		// not the ok line, because a finding under it would contradict it
		// ("all fine" above "2 security findings" is the reading the owner
		// ruled out).
		fmt.Fprintln(w, "fugaro doctor: nothing to do")
	default:
		fmt.Fprintln(w, doctorVerdictLine(style, todo, decisions))
		update, needs := doctorSplitUpdate(todo)
		if len(update) > 0 {
			printDoctorUpdate(w, style, update)
		}
		if len(needs) > 0 {
			printDoctorNeedsYou(w, style, needs)
		}
		if len(decisions) > 0 {
			printDoctorDecisions(w, style, decisions)
		}
	}
	if len(ask) > 0 {
		printDoctorAsk(w, style, ask)
	}
	// A reader who asked for the security sweep gets it whole: the sweep's
	// answers are long by nature (who may read which container), and a clipped
	// one answers nothing. The default view's budget is for the default view.
	printDoctorInfos(w, style, auditSecurity)
	// And what this view did not ask: a skipped check is not a finding and no
	// total counts it (D946), but a screen that says "everything checked is ok"
	// over four checks it never ran leaves the reader unable to tell a check
	// that passed from one that was never made — the silent pass the classes
	// exist to prevent. The pointer names the count and sends the reader to
	// --all, which prints each one in its own words.
	if n := doctorSkippedCount(checks); n > 0 && !v.all {
		printDoctorSkippedNotice(w, n, v.role == "")
	}
	if uncounted > 0 {
		fmt.Fprintf(w, "%s could not be read: `fugaro doctor --all`\n", doctorCount(uncounted, "check"))
	}
	if v.role != "" && !v.all {
		fmt.Fprintf(w, "Shaped for your role (%s): `fugaro doctor --all` shows everything\n", v.role)
	}
	// The summary also counts what this view did not print: an audit finding
	// the reader never hears about is one nobody acts on.
	if len(shown) > 0 || held.security+held.other > 0 {
		b := doctorSummary(slices.DeleteFunc(slices.Clone(checks), func(c doctorCheck) bool {
			return slices.ContainsFunc(auditSecurity, func(i doctorCheck) bool { return i.ID == c.ID })
		}), shown)
		if n := held.security + held.other; n > 0 {
			b.OtherNote = doctorCount(n, "finding") + " in --all"
		}
		b.Render(w, style)
	}
}

// printDoctorAsk states what an admin has to fix for the reader's runs: one
// line each and no command, since the reader could not run it.
func printDoctorAsk(w io.Writer, s report.Style, items []doctorCheck) {
	fmt.Fprintln(w, s.Header("Ask an admin"))
	for _, g := range doctorCollapse(doctorNeedsYouOrder(items)) {
		if len(g.items) > 1 {
			fmt.Fprintln(w, doctorGroupHead(s, g))
			continue
		}
		c := g.items[0]
		title, mark := doctorShortProblem(c), doctorKind(c)
		// These three's short titles say "could not be read" of a problem that
		// was read: an unread one never gets here, so the check's own words do.
		if doctorHasPrefix(c.ID, []string{budgetModeCheckID, "job-token-grant", doctorRoutingBundleID}) {
			title = c.Problem
		}
		if c.blocksRuns != "" {
			title, mark = c.blocksRuns, report.KindLeft
		}
		if c.ID == holdCheckID {
			fmt.Fprintln(w, doctorItemHead(s, c))
			continue
		}
		fmt.Fprintln(w, s.Mark(mark)+" "+s.Dim(c.ID)+"  "+doctorTitle(title, doctorTitleRoom(c.ID))+doctorTag(s, c.ID))
	}
}

// printDoctorInfos lists what the view asked to read beyond the findings: the
// measurements and the audit lines, folded like the findings, one line each.
// A line that is a finding keeps its command; a read that found nothing has
// none to give.
func printDoctorInfos(w io.Writer, s report.Style, infos []doctorCheck) {
	if len(infos) == 0 {
		return
	}
	fmt.Fprintln(w, s.Header("Also read"))
	for _, g := range doctorFoldTitled(doctorCollapse(infos)) {
		kind := doctorInfoKind(g.items)
		if len(g.items) == 1 {
			c := g.items[0]
			finding := doctorInfoIsFinding(c)
			title := firstSentence(c.Problem)
			if finding {
				title = doctorShortProblem(c)
			}
			fmt.Fprintln(w, s.Mark(kind)+" "+s.Dim(c.ID)+"  "+doctorTitle(title, doctorTitleRoom(c.ID))+doctorTag(s, c.ID))
			if finding {
				printDoctorFix(w, doctorCommandLine(c))
			}
			continue
		}
		fmt.Fprintln(w, s.Mark(kind)+" "+s.Dim(g.key)+"  "+doctorTitle(doctorSeriesTitle(g.key, len(g.items)), doctorTitleRoom(g.key))+doctorTag(s, g.key))
	}
	fmt.Fprintln(w, s.Dim("details: fugaro doctor --explain <id>"))
}

// doctorFoldTitled keeps a series folded only where its count has a sentence
// of its own; the instances of any other are separate reads, listed one each.
func doctorFoldTitled(groups []doctorGroup) []doctorGroup {
	var out []doctorGroup
	for _, g := range groups {
		if _, ok := doctorSeriesTitles[g.key]; ok || len(g.items) == 1 {
			out = append(out, g)
			continue
		}
		for _, c := range g.items {
			out = append(out, doctorGroup{key: c.ID, items: []doctorCheck{c}})
		}
	}
	return out
}

// doctorInfoIsFinding is an audit line that is a finding. A measurement says
// what it read in its own Problem and is never one, even when it is not ok.
func doctorInfoIsFinding(c doctorCheck) bool {
	class := doctorClassOf(c)
	return doctorIsFinding(c) && class != doctorClassMeasure && class != ""
}

// doctorInfoKind is the mark of a read: done when nothing in it is a finding,
// skipped when the check did not run, left otherwise.
func doctorInfoKind(items []doctorCheck) report.Kind {
	kind := report.KindDone
	for _, c := range items {
		switch {
		case doctorInfoIsFinding(c):
			return report.KindLeft
		case c.Skipped:
			kind = report.KindSkipped
		}
	}
	return kind
}

// doctorUpdateUnfixed opens the fix line of a project-wide update finding the
// update has already had its turn at.
const doctorUpdateUnfixed = "fugaro update did not fix this: "

// doctorMarkUpdateUnfixed marks the project-wide update findings that
// `fugaro update` has already run for: the required-CLI stamp, which update
// raises to the release it ran, is read and is at least this binary's version.
// They leave the update block and carry the manual command (D4493): the one the
// check carries, else its short's. An unread stamp, a dev build and the
// machine-local findings keep the class's line: unknown is not older.
// The copy is the screen's; --json keeps the check.
func doctorMarkUpdateUnfixed(checks []doctorCheck, stamp versionstamp.Result) []doctorCheck {
	if !stamp.Found || stamp.Origin == versionstamp.OriginNone || !updatecheck.AtOrBelow(Version, stamp.Stamp.Min) {
		return checks
	}
	out := slices.Clone(checks)
	for i, c := range out {
		if !slices.Contains(doctorProjectUpdateIDs, c.ID) || !doctorIsUpdateWork(c) {
			continue
		}
		cmd := doctorRun(c.fixCommand)
		if s, ok := doctorShortFor(c.ID); cmd == "" && ok {
			cmd = s.fix
		}
		if cmd != "" {
			out[i].ownFix = true
			out[i].Fix = doctorUpdateUnfixed + cmd
		}
	}
	return out
}

// doctorLogPath is the log of this doctor run, and nothing when the root's log
// is another command's: `troubleshoot` runs doctor inside its own invocation.
func doctorLogPath() string {
	s := activeInvocationSink.Load()
	if s == nil {
		return ""
	}
	p := s.log.Path()
	if !strings.HasPrefix(filepath.Base(p), "doctor-") {
		return ""
	}
	return p
}

// doctorSummary ends a screen that lists something: what needed nothing, the
// steps to take in the order the blocks list them, and doctor's own log.
func doctorSummary(checks, shown []doctorCheck) report.SummaryBlock {
	b := report.SummaryBlock{OtherNoun: "checks", OtherVerb: "ok", Log: doctorLogPath()}
	for _, c := range checks {
		if cl := doctorClassOf(c); !c.Skipped && (cl == "" || cl == doctorClassMeasure) {
			b.Other++
		}
	}
	todo, decisions := doctorSplit(shown)
	update, needs := doctorSplitUpdate(todo)
	add := func(t string) {
		if !slices.Contains(b.Todo, t) {
			b.Todo = append(b.Todo, t)
		}
	}
	if len(update) > 0 {
		add(doctorUpdateCommand)
	}
	for _, g := range doctorCollapse(doctorNeedsYouOrder(needs)) {
		cmd, shared := doctorGroupCommand(g.items)
		if !shared || cmd == "" {
			cmd = doctorExplain(g.key)
		}
		add(strings.TrimPrefix(cmd, doctorUpdateUnfixed))
	}
	for _, c := range doctorByID(decisions) {
		add("decide " + c.ID)
	}
	return b
}

// doctorSplit is the items by what they ask of the reader: what has to be
// done, and what is theirs to choose.
func doctorSplit(shown []doctorCheck) (todo, decisions []doctorCheck) {
	for _, c := range shown {
		if doctorClassOf(c) == doctorClassDecision {
			decisions = append(decisions, c)
			continue
		}
		todo = append(todo, c)
	}
	return todo, decisions
}

// doctorSplitUpdate splits the work by its one fix: what `fugaro update` puts
// right, and what a person does. It is the class and not the id that decides
// (doctorClassOf), so a state an update does not repair stays in the reader's
// hands whatever its id.
func doctorSplitUpdate(todo []doctorCheck) (update, needs []doctorCheck) {
	for _, c := range todo {
		if doctorIsUpdateWork(c) {
			update = append(update, c)
			continue
		}
		needs = append(needs, c)
	}
	return update, needs
}

// doctorIsUpdateWork reports whether the one command a check prints is `fugaro
// update` and nothing else, which is what the update group collapses.
//
// The class is not enough. It is the ID's, and the same ID reaches states the
// update does not repair — the version-1 policy node it refuses, the rules a
// newer binary has to deploy — and states whose command is a pair of moves it
// is only the second of (the upgrade the user runs first). Those keep their own
// line and their own command: collapsing them would print `fugaro update` to a
// reader who comes back with the warning still standing, or drop the one move
// they have to make before it.
func doctorIsUpdateWork(c doctorCheck) bool {
	return doctorClassOf(c) == doctorClassUpdate && !c.ownFix && doctorShortFix(c) == doctorUpdateCommand
}

// doctorUpdateCommand is the one command the update class prints when a check
// carries no line of its own.
const doctorUpdateCommand = "run `fugaro update`"

// doctorStyle is the colour decision for one default-view screen, made by the
// same rule every command's run makes (report.NewStyle): a terminal, colour not
// turned off (NO_COLOR, TERM=dumb). Doctor has no --no-color of its own, so the
// flag it reads nowhere is the zero value, and a pipe (a test's buffer, a
// redirect) is plain.
func doctorStyle(w io.Writer) report.Style {
	return report.NewStyle(report.Options{
		Out:        w,
		Getenv:     getenvOS,
		IsTerminal: writerIsTerminal,
	})
}

// doctorVerdictLine is the one line that says how much there is, in the run's
// alphabet: red errors, yellow warnings, and the choices beside them. It counts
// what the body lists, one per line: the update group is one line, a folded
// series is one, and an info-severity item counts as a warning — it needs the
// reader all the same, and the screen keeps one word for "needs you".
func doctorVerdictLine(s report.Style, todo, decisions []doctorCheck) string {
	errors, warnings := 0, 0
	count := func(items []doctorCheck) {
		for _, c := range items {
			if c.Severity != "warning" && c.Severity != "info" {
				errors++
				return
			}
		}
		warnings++
	}
	update, needs := doctorSplitUpdate(todo)
	if len(update) > 0 {
		count(update)
	}
	for _, g := range doctorCollapse(needs) {
		count(g.items)
	}
	var parts []string
	if errors > 0 {
		parts = append(parts, s.Mark(report.KindFailed)+" "+doctorCount(errors, "error"))
	}
	if warnings > 0 {
		parts = append(parts, s.Mark(report.KindLeft)+" "+doctorCount(warnings, "warning"))
	}
	if len(decisions) > 0 {
		parts = append(parts, s.Mark(report.KindTodo)+" "+fmt.Sprintf("%d to decide", len(decisions)))
	}
	return "fugaro doctor: " + strings.Join(parts, "  ")
}

// doctorCount is a count and its noun, pluralised.
func doctorCount(n int, noun string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, noun)
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

// printDoctorUpdate prints the one line for every finding `fugaro update` puts
// right: the ids, and the one command. The class is what makes it one line, not
// the checks: an installation with seven of them reads one line, not seven, and
// each check's own text is one flag away (--all).
func printDoctorUpdate(w io.Writer, s report.Style, items []doctorCheck) {
	fmt.Fprintln(w, s.Header("Run fugaro update"))
	ids := make([]string, 0, len(items))
	for _, c := range items {
		ids = append(ids, c.ID)
	}
	sort.Strings(ids)
	fmt.Fprintf(w, "%s — fugaro update fixes these\n", strings.Join(ids, ", "))
}

// printDoctorNeedsYou prints the findings that need a person, one head line and
// one indented command each. The orchestrator's open breaker question comes
// first — it holds every launch — then the errors, then the warnings, each by
// id; a series of one check's instances is one line with a count.
func printDoctorNeedsYou(w io.Writer, s report.Style, items []doctorCheck) {
	fmt.Fprintln(w, s.Header("Needs you"))
	for _, g := range doctorCollapse(doctorNeedsYouOrder(items)) {
		if len(g.items) == 1 {
			printDoctorItem(w, g.items[0])
			continue
		}
		fmt.Fprintln(w, doctorGroupHead(s, g))
		cmd, shared := doctorGroupCommand(g.items)
		if shared {
			printDoctorFix(w, cmd)
			continue
		}
		for i, c := range g.items {
			if i == doctorSeriesInPlace {
				fmt.Fprintf(w, "  %d more: `fugaro doctor --explain %s`\n", len(g.items)-i, g.key)
				break
			}
			label := ""
			if c.ID != g.key {
				label = c.ID + ": "
			}
			fmt.Fprintf(w, "  %s%s\n", label, doctorInstanceText(c))
		}
	}
}

// doctorSeriesInPlace is how many instances of a series whose fixes differ the
// screen prints where they are; the rest are a count.
const doctorSeriesInPlace = 5

// doctorInstanceText is what one instance of such a series says: its command,
// or the command that explains it when it has none.
func doctorInstanceText(c doctorCheck) string {
	if cmd := doctorCommandLine(c); cmd != "" {
		return cmd
	}
	return doctorExplain(c.ID)
}

// doctorExplain is the command that prints a finding's whole text: what a line
// with no command of its own sends the reader to.
func doctorExplain(id string) string {
	return "run `fugaro doctor --explain " + id + "`"
}

// printDoctorDecisions prints the choices that are the reader's, under their
// own header: both of the ways a decision can go, because a decision with one
// way is not a decision. Each choice is printed whole, on its own line, however
// long it is: a choice is a command (the two places a shadowed name can be
// stored: `fugaro secrets set` beside a gcloud secrets versions disable), and a
// command cut at the edge of a terminal is a command somebody pastes and gets
// wrong. It is the same rule the item's own command follows (doctorCommandLine
// never clips); the whole of the check text is in --all and --json either way.
func printDoctorDecisions(w io.Writer, s report.Style, items []doctorCheck) {
	fmt.Fprintln(w, s.Header("Yours to decide"))
	for _, c := range doctorByID(items) {
		fmt.Fprintln(w, doctorItemHead(s, c))
		for _, choice := range doctorChoices(doctorDecisionText(c)) {
			fmt.Fprintln(w, "  "+choice)
		}
	}
}

// doctorDecisionText is a decision's two ways, as the check words them: a
// decision is not a fix line, and each way names its own command.
func doctorDecisionText(c doctorCheck) string {
	if own := firstSentence(c.Fix); own != "" {
		return own
	}
	s, _ := doctorShortFor(c.ID)
	return doctorExpand(s.fix, c.ID)
}

// doctorByID is the items sorted by id: the order a block of choices is drawn
// in, security first.
func doctorByID(items []doctorCheck) []doctorCheck {
	out := append([]doctorCheck(nil), items...)
	sort.SliceStable(out, func(i, j int) bool {
		if si, sj := doctorIsSecurity(out[i]), doctorIsSecurity(out[j]); si != sj {
			return si
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// doctorIsSecurity is the sweep's findings and the security class: a block lists
// them before anything else in it.
func doctorIsSecurity(c doctorCheck) bool {
	return doctorHasPrefix(c.ID, doctorSecurityPrefixes) || doctorClassOf(c) == doctorClassSecurity
}

// doctorNeedsYouOrder sorts the reader's items the way the screen prints them:
// the security findings first, then the orchestrator's breaker question, then
// the errors, then the warnings (and the info-severity items beside them), each
// group by id.
func doctorNeedsYouOrder(items []doctorCheck) []doctorCheck {
	out := append([]doctorCheck(nil), items...)
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if sa, sb := doctorIsSecurity(a), doctorIsSecurity(b); sa != sb {
			return sa
		}
		if (a.ID == "orchestrator-breaker") != (b.ID == "orchestrator-breaker") {
			return a.ID == "orchestrator-breaker"
		}
		if ra, rb := doctorSeverityRank(a), doctorSeverityRank(b); ra != rb {
			return ra < rb
		}
		return a.ID < b.ID
	})
	return out
}

// doctorSeverityRank is the order the needs-you block is drawn in: errors
// first, then everything that is not an error (warnings and info alike).
func doctorSeverityRank(c doctorCheck) int {
	if c.Severity == "warning" || c.Severity == "info" {
		return 1
	}
	return 0
}

// doctorGroup is one line's worth of findings: either a single check, or a
// series of one check's instances collapsed to one line (doctorCollapse).
type doctorGroup struct {
	key   string
	items []doctorCheck
}

// doctorCollapse folds the series and the repeated rows of one check into one
// group each: `foo`, `foo-1`, `foo-2` and `foo-managed`, and three rows that
// all carry `profile-account-covered`, are one line with a count. The detail
// rows are not lost — --all and --json print every one of them. A hold stays a
// line of its own: each has its own words and its own command.
func doctorCollapse(items []doctorCheck) []doctorGroup {
	var groups []doctorGroup
	index := map[string]int{}
	for _, c := range items {
		k := doctorSeriesKey(c.ID)
		if i, ok := index[k]; ok && k != holdCheckID {
			groups[i].items = append(groups[i].items, c)
			continue
		}
		index[k] = len(groups)
		groups = append(groups, doctorGroup{key: k, items: []doctorCheck{c}})
	}
	for i := range groups {
		groups[i].items = doctorSeriesInstances(groups[i])
	}
	return groups
}

// doctorSeriesInstances are the rows a series counts, and its summary row is
// not one of them. A check that emits a row under its own id beside numbered
// ones emits it as the series' summary rather than as one more instance — the
// sweep's `runs-bucket-iam` row says "see the runs-bucket-iam-N lines" ahead of
// them (findingChecks) — and a count that took it for an instance named one
// grant, or one job account, too many. It stays in --all and --json like every
// other detail row.
func doctorSeriesInstances(g doctorGroup) []doctorCheck {
	numbered := false
	for _, c := range g.items {
		if doctorSeriesNumber(c.ID) {
			numbered = true
			break
		}
	}
	if !numbered {
		return g.items
	}
	out := make([]doctorCheck, 0, len(g.items))
	for _, c := range g.items {
		if c.ID == g.key {
			continue
		}
		out = append(out, c)
	}
	return out
}

// doctorSeriesKey is the id a series is collapsed under: its trailing `-<n>` or
// `-managed` is dropped (foo, foo-1, foo-2 and foo-managed are one series), and
// every other id is its own key. An id with no such suffix keys on itself, which
// is what folds the repeated rows of one check: doctor emits one
// profile-account-covered per profile and account, and their sentences name
// different names.
//
// An id with a short form of its own is its own key, whatever suffix it shares:
// token-signers-managed words the managed deployer's own grants, and folding it
// into the numbered signers would count it under a sentence about another
// finding.
func doctorSeriesKey(id string) string {
	if _, own := doctorShorts[id]; own {
		return id
	}
	if strings.HasSuffix(id, "-managed") {
		return strings.TrimSuffix(id, "-managed")
	}
	if doctorSeriesNumber(id) {
		return id[:strings.LastIndexByte(id, '-')]
	}
	return id
}

// doctorSeriesNumber reports whether an id is one instance of a series by its
// trailing `-<n>`, which is how doctor numbers the instances of a check
// (runs-bucket-iam-1, job-token-grant-2).
func doctorSeriesNumber(id string) bool {
	i := strings.LastIndexByte(id, '-')
	if i == -1 {
		return false
	}
	_, err := strconv.Atoi(id[i+1:])
	return err == nil
}

// doctorSeriesTitles are the one-line titles a collapsed series gets, by its
// key: the check's own sentence names one instance (a profile, a signer, a
// bucket), and a count is a sentence about the series and not the instance. A
// key not in the table falls back to the key counted.
var doctorSeriesTitles = map[string]string{
	"profile-account-covered": "%d job shapes name accounts that do not cover their repositories",
	"token-signers":           "%d signers that Fugaro does not design for can sign sign-in tokens",
	"runs-bucket-iam":         "%d grants on the runs bucket that Fugaro does not write, or one it could not read",
	"job-token-grant":         "%d job accounts whose read grant on the budget token objects is not one Fugaro writes, or could not be read",
	"image-config":            "%d jobs whose images were built from settings they no longer resolve to",
	"image-catalog":           "%d project image catalog entries with no build or smoke of what their jobs start on, or one of another definition or reference",
	"bitbucket-token-valid":   "%d stored Bitbucket tokens Bitbucket refuses, or could not be asked about",
}

// doctorGroupHead is the one head line a collapsed series prints: the mark of
// its worst severity, the key dim, and the counted title.
func doctorGroupHead(s report.Style, g doctorGroup) string {
	mark := s.Mark(doctorGroupKind(g.items))
	title := doctorSeriesTitle(g.key, len(g.items))
	return mark + " " + s.Dim(g.key) + "  " + doctorTitle(title, doctorTitleRoom(g.key)) + doctorTag(s, g.key)
}

// doctorSeriesTitle is the sentence a collapsed series prints: its tabled title
// with the count, or the key counted when it has none.
func doctorSeriesTitle(key string, n int) string {
	if t, ok := doctorSeriesTitles[key]; ok {
		return fmt.Sprintf(t, n)
	}
	return fmt.Sprintf("%d %s", n, key)
}

// doctorGroupKind is the mark a series is drawn under: an error anywhere in it
// is the one that has to be seen, and everything else is a warning.
func doctorGroupKind(items []doctorCheck) report.Kind {
	for _, c := range items {
		if doctorSeverityRank(c) == 0 {
			return report.KindFailed
		}
	}
	return report.KindLeft
}

// doctorGroupCommand is the one command under a collapsed series, and whether
// every instance shares it (the fix a series of signers prints names its own
// member, so those are printed in place instead).
func doctorGroupCommand(items []doctorCheck) (string, bool) {
	f := doctorCommandLine(items[0])
	for _, c := range items[1:] {
		if doctorCommandLine(c) != f {
			return "", false
		}
	}
	return f, true
}

// doctorSkippedCount is how many checks this run did not make.
func doctorSkippedCount(checks []doctorCheck) int {
	n := 0
	for _, c := range checks {
		if c.Skipped {
			n++
		}
	}
	return n
}

// printDoctorSkippedNotice is the line that keeps a check `--offline` did not
// run from being an unmentioned one. It is a pointer and not a total: a skipped
// check is not a finding, nothing is wrong, and the verdict above it is
// untouched — but the reader is told that the run asked fewer questions than
// the command can.
func printDoctorSkippedNotice(w io.Writer, n int, offline bool) {
	word := "checks"
	if n == 1 {
		word = "check"
	}
	by := ""
	if offline {
		by = " by `--offline`"
	}
	fmt.Fprintf(w, "%d %s not run%s: `fugaro doctor --all`\n", n, word, by)
}

// printDoctorItem prints one finding that needs a person: its mark in the run's
// alphabet, its id dim, the one-line title, and under it the one command. The
// command gets its own indented line, so neither it nor the title is ever cut
// where a person has to read them.
func printDoctorItem(w io.Writer, c doctorCheck) {
	fmt.Fprintln(w, doctorItemHead(doctorStyle(w), c))
	printDoctorFix(w, doctorCommandLine(c))
}

// printDoctorFix is a finding's `fix:` line, or nothing when it has no command.
func printDoctorFix(w io.Writer, cmd string) {
	if cmd != "" {
		fmt.Fprintln(w, "  fix: "+cmd)
	}
}

// doctorItemHead is one finding's head line: the mark of its severity, its id
// dim, and its one-line title. A title that does not fit is cut at a word and
// marked; the whole of it stays in --all and --json. A hold's line is not cut at
// a sentence, since a person's reason can end one and who, when and until stand
// after it; a long one takes the topic tag's room too.
func doctorItemHead(s report.Style, c doctorCheck) string {
	title, tag := doctorTitle(doctorShortProblem(c), doctorTitleRoom(c.ID)), doctorTag(s, c.ID)
	if c.ID == holdCheckID {
		room := doctorHeadLimit - len("! "+holdCheckID+"  ")
		title = doctorClip(c.Problem, room)
		if utf8.RuneCountInString(title+"  ["+doctorTopic(c.ID)+"]") > room {
			tag = ""
		}
	}
	return s.Mark(doctorKind(c)) + " " + s.Dim(c.ID) + "  " + title + tag
}

// doctorTopics are the topic tags, by id prefix, first match wins; an id none
// of them names is the installation's.
var doctorTopics = []struct {
	tag      string
	prefixes []string
}{
	{"orchestrator", []string{"orchestrator-", "pause-", "breaker"}},
	{"images", []string{"image-", "base-image", "catalog-", "shared-image-", "launcher-", "job-", "batch-", "cosign"}},
	{"credentials", []string{"creds", "secret", "project-secret", "provider-", "bitbucket-", "github-", "claude", "routing", "profile-account"}},
	{"repository", []string{"fugaro-yaml", "repo-", "plugin", "project-layer", "shared-config", "security-list", "reviews-"}},
}

// doctorTopic is the short tag a finding's line ends with: where to look.
func doctorTopic(id string) string {
	if doctorHasPrefix(id, doctorSecurityPrefixes) {
		return "security"
	}
	for _, t := range doctorTopics {
		if doctorHasPrefix(id, t.prefixes) {
			return t.tag
		}
	}
	return "installation"
}

// doctorTag is the dim topic tag that ends a finding's head line.
func doctorTag(s report.Style, id string) string {
	return "  " + s.Dim("["+doctorTopic(id)+"]")
}

// doctorTitleRoom is how much of a title fits on a head line beside its mark and
// its id. It never exceeds the one-sentence length the screen allows, and it
// leaves a title something to say even beside a long id.
func doctorTitleRoom(id string) int {
	room := doctorHeadLimit - (2 + len([]rune(id)) + 2) - (4 + len(doctorTopic(id)) + 2)
	if room > doctorTitleLimit {
		room = doctorTitleLimit
	}
	if room < 20 {
		room = 20
	}
	return room
}

// doctorKind is the mark a finding is drawn with: the failure's red cross for an
// error, the question's circle for a decision — the one mark the verdict line
// counts the choices with — and the yellow bang for everything else that needs a
// person without failing the run.
func doctorKind(c doctorCheck) report.Kind {
	if doctorSeverityRank(c) == 0 {
		return report.KindFailed
	}
	if doctorClassOf(c) == doctorClassDecision {
		return report.KindTodo
	}
	return report.KindLeft
}

// doctorTitle is the one-line title the default view prints: the check's first
// sentence, cut at a word and marked when it does not fit.
func doctorTitle(problem string, room int) string {
	return doctorClip(firstSentence(problem), room)
}

// doctorCommandLine is the one command under a finding: the check's own fix, or
// nothing when the check words none. A command longer than a screen line is
// printed whole and left to wrap — a command cut in half is a command somebody
// runs.
func doctorCommandLine(c doctorCheck) string {
	return doctorShortFix(c)
}

// doctorChoices splits a decision's fix into its choices. The checks word them
// as "X, or Y" — the two containers a shadowed name can be stored in, the two
// things a scope can be moved to — and each becomes its own line.
func doctorChoices(fix string) []string {
	if i := strings.Index(fix, ", or "); i != -1 {
		return []string{fix[:i], "or " + fix[i+len(", or "):]}
	}
	return []string{fix}
}

// doctorSeverityWord is what the default view calls the check. "error" is a
// check that always fails doctor (Severity is ""): the legacy word, and the one
// the message doctor exits with uses.
func doctorSeverityWord(c doctorCheck) string {
	switch c.Severity {
	case "warning":
		return "warning"
	case "info":
		return "info"
	}
	return "error"
}

// cliBelowRequiredFix is the one line the default view prints for cli-version
// and for cli-below-required, and the same words the latter carries itself: the
// newer release is not installed yet, so the upgrade comes first, and the update
// behind it is what brings the installation and the checkout to the version
// (CLAUDE.md's hard rule: those two commands are the whole upgrade). The two
// checks differ in what they ask — is a newer release available, is this binary
// below the one this project requires — and not in what repairs them.
//
// It is one string for both, and it is defined here rather than in
// doctor_required.go because a sentence that sends a reader to a command is
// pinned to its file by a checker over the whole tree
// (testdata/next_step_allow.golden, apply_enforce_test.go).
const cliBelowRequiredFix = "run `" + updatecheck.BrewCommand + "`, then `fugaro update`"

// doctorUpdateFixes is the one fix of an update-class item, per ID where the
// command needs a flag or comes after another one, and `fugaro update` plain
// otherwise. A check whose remedy is not what update does is not in the class
// at all (doctorUpdatePrefixes), because a line that names a command which
// leaves the warning standing is worse than a longer one that works.
//
// The check's own text is not lost with these: --all and --json still print
// what it says (the manual migration, the repository a publish runs in).
var doctorUpdateFixes = map[string]string{
	// The newer release is not installed yet, so the upgrade comes first; the
	// update behind it is what brings the installation and the checkout to the
	// version (CLAUDE.md's hard rule: those two commands are the whole upgrade).
	"cli-version":        cliBelowRequiredFix,
	"cli-below-required": cliBelowRequiredFix,
	// policy-vs-jobs has no line of its own, because the whole `fugaro update`
	// is its remedy: the stage list (init_stages.go) is images — the rebuild
	// the check's own text names — and then the checkout's repository stage,
	// which is what writes a job's environment. `--repo .` runs the second of
	// those and stops, so a reader who ran it would still be on the runner
	// image that predates this Fugaro, which is the state the check reports.
}

// doctorShortProblem is the one sentence the default view prints for a check.
// A check with its own short form uses it; every other one is the first
// sentence of its Problem, which is what doctor already words for a person. A
// hold's is whole: the full stop may be its reason's.
func doctorShortProblem(c doctorCheck) string {
	if c.ID == holdCheckID {
		return c.Problem
	}
	if c.ID == "secret-scope-shadowed" {
		// The names are the check's own first words, and a decision has to name
		// what it is about; the clause after them is what a shadowed name means.
		if i := strings.Index(c.Problem, ": "); i != -1 {
			return c.Problem[:i] + ": the project's copy is the one a run uses, so this repository's own copy is not read."
		}
	}
	if s, ok := doctorShortFor(c.ID); ok && s.problem != "" && !doctorOwnTitleIDs[c.ID] {
		return doctorExpand(s.problem, c.ID)
	}
	return firstSentence(c.Problem)
}

// doctorShortFix is the one fix the screen prints: "run `<command>`" with the
// values the check knows, or nothing. Never the check's prose: that stays in
// --explain and --json.
//
// An update-class item gets the class's command, because that is what the class
// is for, unless the state is not the update's work (ownFix). Every other check
// prints the command it carries itself (fixCommand), the one its own Fix names
// where its short says so (doctorOwnCommandIDs), or its short's.
func doctorShortFix(c doctorCheck) string {
	if c.ownFix && strings.HasPrefix(c.Fix, doctorUpdateUnfixed) {
		return c.Fix
	}
	if !c.ownFix && doctorClassOf(c) == doctorClassUpdate {
		if f, ok := doctorUpdateFixes[c.ID]; ok {
			return f
		}
		return doctorUpdateCommand
	}
	if c.fixCommand != "" {
		return doctorRun(c.fixCommand)
	}
	if c.ID == holdCheckID && strings.HasPrefix(c.Fix, "run `"+holdLiftCommand("")) {
		return c.Fix // with the checkout to run it in
	}
	if doctorOwnCommand(c.ID) {
		return doctorRun(doctorOneCommand(c.Fix))
	}
	s, _ := doctorShortFor(c.ID)
	return doctorExpand(s.fix, c.ID)
}

// doctorRun is a command as a fix line words it, or nothing for no command or
// one with a placeholder in it: a command with a hole is not one to paste. A
// removal of a grant, a role or an account is not printed either: a check
// words it "review before running", and --explain carries it with that caution.
func doctorRun(cmd string) string {
	if cmd == "" || doctorPlaceholder.MatchString(cmd) || doctorRemoval.MatchString(cmd) {
		return ""
	}
	return "run `" + cmd + "`"
}

// doctorRemoval is a command that takes a grant, a role or an account away.
var doctorRemoval = regexp.MustCompile(`remove-iam-policy-binding|\bdelete\b`)

// doctorPlaceholder is a value a person has to fill in: <job>, NAME, an ellipsis.
var doctorPlaceholder = regexp.MustCompile("[<>…]|\\.\\.\\.|\\b[A-Z][A-Z_]{2,}\\b")

// doctorOwnCommand reports whether a finding's command is the one in its own
// Fix: its ID is listed, or it is an instance of a listed prefix with no short
// of its own (token-signers-managed has one, and no command).
func doctorOwnCommand(id string) bool {
	for _, e := range doctorOwnCommandIDs {
		if _, exact := doctorShorts[id]; id == e || !exact && strings.HasSuffix(e, "-") && strings.HasPrefix(id, e) {
			return true
		}
	}
	return false
}

// doctorFixSpan is a backticked command in a check's Fix.
var doctorFixSpan = regexp.MustCompile("`([^`]*)`")

// doctorOneCommand is the one command a check's Fix names, or "" when it names
// none or more than one. A command is a backticked fugaro, gcloud or brew line,
// a bare "run fugaro ..." step, or a bare command that ends the Fix
// (doctorTailCommand).
func doctorOneCommand(fix string) string {
	var cmds []string
	for _, m := range doctorFixSpan.FindAllStringSubmatch(fix, -1) {
		if doctorIsCommand(m[1]) {
			cmds = append(cmds, m[1])
		}
	}
	bare := doctorFixSpan.ReplaceAllString(fix, "")
	for _, head := range slices.Compact([]string{"fugaro", selfCommand()}) {
		for range strings.Count(bare, "run "+head+" ") {
			cmds = append(cmds, "")
		}
	}
	if cmd := doctorTailCommand(bare); cmd != "" {
		cmds = append(cmds, cmd)
	}
	if len(cmds) != 1 {
		return ""
	}
	return cmds[0]
}

// doctorTailCommand is a bare command that ends a Fix after ": " or ", or "
// ("review before running: gcloud ..."), or "" when the Fix goes on past it.
// It is the first one: a later one can be text inside the first one's own
// quoted argument, such as a member name somebody chose. For the same reason a
// Fix a bare command opens has none; nothing marks where that command ends.
func doctorTailCommand(fix string) string {
	at := -1
	for _, head := range []string{"gcloud ", "fugaro ", selfCommand() + " "} {
		if strings.HasPrefix(fix, head) {
			return ""
		}
		for _, sep := range []string{": ", ", or "} {
			if i := strings.Index(fix, sep+head); i != -1 && (at == -1 || i+len(sep) < at) {
				at = i + len(sep)
			}
		}
	}
	if at == -1 {
		return ""
	}
	cmd := strings.TrimSuffix(fix[at:], ".")
	bare := doctorUnquoted(cmd)
	if strings.Contains(bare, "; ") || strings.Contains(bare, ". ") || strings.Contains(bare, ", ") {
		return ""
	}
	return cmd
}

// doctorShellQuoted is a single-quoted argument, or the escaped quote
// shellword.Quote writes between two of them.
var doctorShellQuoted = regexp.MustCompile(`\\'|'[^']*'`)

// doctorUnquoted is a command without its quoted arguments, whose punctuation
// (an IAM condition's) says nothing about where the command ends.
func doctorUnquoted(cmd string) string { return doctorShellQuoted.ReplaceAllString(cmd, "") }

// doctorIsCommand is a backticked span that is a command a person runs, not a
// value or a key the prose quotes.
func doctorIsCommand(span string) bool {
	head, _, ok := strings.Cut(span, " ")
	if !ok {
		return false
	}
	switch filepath.Base(head) {
	case "fugaro", "gcloud", "brew":
		return true
	}
	return head == selfCommand()
}

// doctorShortFor is one check's short form, by its whole ID or by the prefix
// doctor gives a per-instance check.
func doctorShortFor(id string) (doctorShort, bool) {
	if s, ok := doctorShorts[id]; ok {
		return s, true
	}
	for _, p := range doctorShortsByPrefix {
		if strings.HasPrefix(id, p.prefix) {
			return p.short, true
		}
	}
	return doctorShort{}, false
}

// doctorExpand fills a short form's %s with the instance's own name: the
// per-instance checks name a workflow in their ID and their command needs it.
func doctorExpand(s, id string) string {
	if !strings.Contains(s, "%s") {
		return s
	}
	name := id
	for _, p := range doctorShortsByPrefix {
		if strings.HasPrefix(id, p.prefix) {
			name = strings.TrimPrefix(id, p.prefix)
			break
		}
	}
	return strings.ReplaceAll(s, "%s", name)
}

// firstSentence is a check's first sentence: the default view prints one, and
// the rest is not lost (--all and --json carry the whole text).
func firstSentence(s string) string {
	if s == "" {
		return ""
	}
	if i := strings.Index(s, ". "); i != -1 {
		return s[:i+1]
	}
	return s
}

// doctorClip bounds a line to the default view's width, cutting at a word and
// marking the cut, so nothing wraps and nothing is silently lost: --all and
// --json print the whole text.
func doctorClip(s string, limit int) string {
	r := []rune(s)
	if len(r) <= limit {
		return s
	}
	cut := string(r[:limit-1])
	if i := strings.LastIndex(cut, " "); i > limit/2 {
		cut = cut[:i]
	}
	return strings.TrimRight(cut, " ") + "…"
}
