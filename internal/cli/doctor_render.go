package cli

import (
	"fmt"
	"io"
	"strings"
)

// The default view's budget. doctor prints a verdict and then only what the
// reader has to do — one sentence and one fix per item — because the owner
// pasted a full run (seven warnings, about fifteen informational lines, several
// sentences of six hundred characters) and asked who was meant to read it. The
// measurements and the audit findings are still there, behind --all; the
// security ones behind --security as well. An installation with nothing wrong
// prints one line and no pointer (the owner's rule of 2026-10-31): what doctor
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
	// doctorClassAudit is a finding the default view counts in its pointer line
	// rather than printing: the IAM and security sweep's own (an unverified
	// provider privacy setting, a bucket grant whose shape is not the one this
	// Fugaro writes), and every info check doctor has not classified at all,
	// which is the safe default — so a short output is never read as a clean
	// one, and a check added later is never hidden by omission.
	doctorClassAudit = "audit"
	// doctorClassSecurity is the one class the default view both prints and
	// counts: an item with its fix, and a count in the "N security findings"
	// pointer the screen ends with. It is for a security finding the reader
	// acts on now rather than reviews later (the owner's ruling of 2026-11-01),
	// and no check is in it today: its one member was the model key in the
	// agent's reach, which RT7 removed with the auth mode it was about. Every
	// other check lands in exactly one bucket; a check of this class is
	// deliberately in two.
	doctorClassSecurity = "security"
)

// doctorShownSecurityIDs are the security sweep's checks the default view
// prints as items and counts (doctorClassSecurity). It is a list rather than
// the whole sweep because what the class asks is whether the reader acts on
// the line now: the sweep's other findings — a grant doctor could not derive,
// a provider setting nobody can read from here — are the ones the pointer line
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
// severity, and counted in the same pointer line.
var doctorSecurityPrefixes = []string{
	"token-signers",
	"secret-readers-unexpected",
	"runs-bucket-iam",
	"launcher-jobs",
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
	"reviews-due-old":                   true,
	"secret-scope-shadowed":             true,
	"project-secret-scope-stale":        true,
	"project-secret-optional":           true,
	"provider-open-to-every-repository": true,
	"provider-secret-name":              true,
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
// finding the pointer line counts, never a measurement nobody hears about.
//
// Measured once, at an info severity: every one of these IDs also has a
// warning-or-worse line that is a finding — a stale catalog, a drift, a
// signer that is not the installation's own account, a bucket grant whose
// shape is not the one this Fugaro writes — and the severity guard in
// doctorClassOf is what keeps those in the default view.
var doctorMeasureIDs = map[string]bool{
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
	"launcher-jobs":                 true,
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
	// default), so a class that counted it would put a pointer on a screen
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
// and is counted by the pointer line since. The one fixed plugin-settings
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
	// filing one is a command the reader runs and the pointer line alone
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
	// the pointer line alone would hide a command the reader has to run before a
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
	// An unanswered breaker question holding the orchestrator, under an hour
	// old. Its severity is info until the question is older than an hour
	// (doctorOrchestratorBreaker), but the one thing to do about it is a
	// command, so it is an item and never a measurement the pointer line hides.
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
		// default view's own pointer line says how many there were.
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
		// a reader who skims the pointer still learns the sweep has something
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
		// not a finding: project-account-stored names the repositories a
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
		// pointer line, printed under --security and --all.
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
		// An info check doctor has not classified: a finding the pointer line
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
}

// doctorAuditHeld are the audit findings a view left out of its lines: the
// security sweep's, and the rest of the audit class. Only a finding
// (doctorIsFinding) is counted: the measurements are what doctor read and found
// nothing in, and a pointer to them on every clean run is how a reader learns
// to skip the line (the owner's rule of 2026-10-31: an installation with
// nothing wrong prints one line and no pointer).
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

// doctorAuditFindingCount is how many of these lines are findings: an audit
// check the reader has to know about (doctorIsFinding). The count exists for
// the verdict line, which is printed above the sweep --security prints, and may
// not call an installation ok directly above a finding of its own.
func doctorAuditFindingCount(cs []doctorCheck) int {
	n := 0
	for _, c := range cs {
		if doctorIsFinding(c) && doctorClassOf(c) == doctorClassAudit {
			n++
		}
	}
	return n
}

// doctorVisible are the checks a view prints, in the order doctor ran them: the
// items, the audit half of the security sweep when --security asked for it, and
// the audit findings the view left out, counted by kind. An audit line is never
// dropped in silence: the counts are what the pointer lines at the end of the
// default screen are made of. A doctorClassSecurity check is the one that is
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
			if security && v.security {
				auditSecurity = append(auditSecurity, c)
			}
		case class != doctorClassAudit:
			shown = append(shown, c)
			if class == doctorClassSecurity && !v.security {
				// The one class in two buckets: the item above, and the count
				// the pointer line is made of. Under --security the reader has
				// already asked for the sweep, so the count would point at the
				// flag they just passed; the item is on the screen either way.
				held.security++
			}
		case v.all:
			// printDoctorReport hands --all to printDoctorChecks whole.
		case security && v.security:
			auditSecurity = append(auditSecurity, c)
		case doctorIsFinding(c) && security:
			held.security++
		case doctorIsFinding(c):
			held.other++
		}
	}
	return shown, auditSecurity, held
}

// printDoctorReport prints the human view: --all keeps doctor's long-standing
// one-line-per-check output, and the default view (and --security) print the
// verdict and then only what to do.
func printDoctorReport(w io.Writer, checks []doctorCheck, v doctorView) {
	if v.all {
		printDoctorChecks(w, checks)
		return
	}
	shown, auditSecurity, held := doctorVisible(checks, v)
	todo, decisions := doctorSplit(shown)
	switch {
	case len(shown) == 0 && held.security+held.other == 0 && doctorAuditFindingCount(auditSecurity) == 0:
		// Nothing to do, nothing left out, and nothing the sweep is about to
		// print that is a finding: the one line the owner asked for. Every
		// measurement doctor made is still in --all and --json, and a
		// measurement printed under --security is not a finding (nothing is
		// wrong in it), so the ok line stands beside it.
		fmt.Fprintln(w, "fugaro doctor: ok — everything checked is ok")
	case len(shown) == 0:
		// Nothing to do, and audit findings this view does not print — held
		// out, or printed below the verdict as the sweep --security asked for:
		// not the ok line, because a finding under it would contradict it
		// ("all fine" above "2 security findings" is the reading the owner
		// ruled out).
		fmt.Fprintln(w, "fugaro doctor: nothing to do")
	default:
		fmt.Fprintln(w, doctorVerdict(len(todo), len(decisions)))
		fmt.Fprintln(w, doctorLegend)
		for _, c := range todo {
			printDoctorItem(w, c)
		}
		if len(decisions) > 0 {
			// A decision is the owner's, not work of the same kind: it prints
			// under its own line, so a reader counting the items above is not
			// counting the choices as things to do.
			fmt.Fprintln(w, "yours to decide:")
			for _, c := range decisions {
				printDoctorItem(w, c)
			}
		}
	}
	// A reader who asked for the security sweep gets it whole: the sweep's
	// answers are long by nature (who may read which container), and a clipped
	// one answers nothing. The default view's budget is for the default view.
	for _, c := range auditSecurity {
		fmt.Fprintln(w, doctorCheckLine(c))
	}
	// The screen ends with what it did not print: an audit finding the reader
	// never hears about is an audit finding nobody acts on, and a flag is a
	// question about detail, never about whether something exists.
	if held.security > 0 {
		printDoctorSecurityNotice(w, held.security)
	}
	if held.other > 0 {
		printDoctorAuditNotice(w, held.other)
	}
	// And what this view did not ask: a skipped check is not a finding and no
	// total counts it (D946), but a screen that says "everything checked is ok"
	// over four checks it never ran leaves the reader unable to tell a check
	// that passed from one that was never made — the silent pass the classes
	// exist to prevent. The pointer names the count and sends the reader to
	// --all, which prints each one in its own words.
	if n := doctorSkippedCount(checks); n > 0 {
		printDoctorSkippedNotice(w, n)
	}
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

// doctorLegend is the line under the verdict that says what its words cost,
// because they are doctor's exit code: an error stops Fugaro until it is fixed
// and exits 1; a warning is wrong and Fugaro still runs, which is what
// --strict changes.
const doctorLegend = "an error exits 1 and stops Fugaro until it is fixed; a warning is wrong, Fugaro still runs, and `--strict` exits 1 on it too"

// doctorVerdict is the one line that says how much there is: the work, and the
// choices, because a reader of a decision is not being handed a task.
func doctorVerdict(todo, decisions int) string {
	switch {
	case todo > 0 && decisions > 0:
		return fmt.Sprintf("fugaro doctor: %d things to do, %d to decide", todo, decisions)
	case todo > 0:
		return fmt.Sprintf("fugaro doctor: %d things to do", todo)
	default:
		return fmt.Sprintf("fugaro doctor: %d to decide", decisions)
	}
}

// printDoctorSecurityNotice is the line that keeps a hidden security finding
// from being an unmentioned one: the classification is never silent, so a
// short output is never read as a clean one. The owner's correction of
// 2026-10-31 is the other half of the same rule — a finding that needs a person
// is printed, and this line is for the ones the sweep measures rather than
// finds.
func printDoctorSecurityNotice(w io.Writer, n int) {
	fmt.Fprintf(w, "%d security %s: `fugaro doctor --security`\n", n, doctorFindings(n))
}

// printDoctorAuditNotice is the same for the rest of the audit class: what
// doctor measured, and what it noticed while measuring. "more" is the word
// because the security line above it, when there is one, is the sweep's.
func printDoctorAuditNotice(w io.Writer, n int) {
	fmt.Fprintf(w, "%d more %s: `fugaro doctor --all`\n", n, doctorFindings(n))
}

// doctorFindings is the noun for a count of them.
func doctorFindings(n int) string {
	if n == 1 {
		return "finding"
	}
	return "findings"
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
func printDoctorSkippedNotice(w io.Writer, n int) {
	word := "checks"
	if n == 1 {
		word = "check"
	}
	fmt.Fprintf(w, "%d %s not run by `--offline`: `fugaro doctor --all`\n", n, word)
}

// printDoctorItem prints one item of the default view: the check's ID, the
// severity word, one sentence and the one fix. A fix that does not fit beside
// the sentence goes on its own indented line rather than being cut: a truncated
// command is a command somebody runs.
func printDoctorItem(w io.Writer, c doctorCheck) {
	head := doctorSeverityWord(c) + " " + c.ID + ": " + doctorShortProblem(c)
	fix := doctorShortFix(c)
	if fix == "" {
		fmt.Fprintln(w, doctorClip(head, doctorLineLimit))
		return
	}
	if doctorClassOf(c) == doctorClassDecision {
		// A decision names the command for each choice, and both have to
		// survive: they go on their own lines, in full, because a command cut
		// at the edge of the terminal is a command somebody runs.
		fmt.Fprintln(w, doctorClip(head, doctorLineLimit))
		for _, choice := range doctorChoices(fix) {
			fmt.Fprintln(w, "  "+choice)
		}
		return
	}
	if len([]rune(head))+1+len([]rune(fix)) <= doctorLineLimit {
		fmt.Fprintln(w, head+" "+fix)
		return
	}
	// The sentence is clipped, the fix never is: only the fix is a command,
	// and a clipped one is worse than a long line (the terminal wraps, and the
	// copy of a command that is not all there is what the clip would cost).
	fmt.Fprintln(w, doctorClip(head, doctorLineLimit))
	fmt.Fprintln(w, "  "+fix)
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
const cliBelowRequiredFix = "run `brew upgrade fugaro`, then `fugaro update`"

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
	// plugin-install's class is new (D942), and the check's own line was
	// already the right one (#1500 re-pointed it at `fugaro update`): it keeps
	// Claude Code's by-hand move beside the command, which is what a machine
	// with no claude on PATH has left — the same fallback the check's own fix
	// string and noClaudeHint name. A plain `fugaro update` would be the right
	// command and a shorter line; it would also drop the one move the reader
	// can make in a coding agent's session, where the write is refused.
	"plugin-install": "run `fugaro update`, or install it in Claude Code",

	// policy-vs-jobs has no line of its own, because the whole `fugaro update`
	// is its remedy: the stage list (init_stages.go) is images — the rebuild
	// the check's own text names — and then the checkout's repository stage,
	// which is what writes a job's environment. `--repo .` runs the second of
	// those and stops, so a reader who ran it would still be on the runner
	// image that predates this Fugaro, which is the state the check reports.
}

// doctorShortProblem is the one sentence the default view prints for a check.
// A check with its own short form uses it; every other one is the first
// sentence of its Problem, which is what doctor already words for a person.
func doctorShortProblem(c doctorCheck) string {
	if c.ID == "secret-scope-shadowed" {
		// The names are the check's own first words, and a decision has to name
		// what it is about; the clause after them is what a shadowed name means.
		if i := strings.Index(c.Problem, ": "); i != -1 {
			return c.Problem[:i] + ": the repository copy wins over the project-wide one, so the project's value never reaches here."
		}
	}
	if s, ok := doctorShortFor(c.ID); ok && s.problem != "" {
		return doctorExpand(s.problem, c.ID)
	}
	return firstSentence(c.Problem)
}

// doctorShortFix is the one fix the default view prints: the command or the one
// action, and nothing else.
//
// An update-class item gets its own command, because that is what the class is
// for. Every other check keeps the fix it words itself whenever that fix fits
// the line — the check knows its own state and doctor's text is the one the
// operator's search will find — and falls back to its short form only when it
// does not fit. That fallback is why a short fix in the table is reachable:
// none of them is written to be replaced.
func doctorShortFix(c doctorCheck) string {
	if c.ownFix {
		// The state is not `fugaro update`'s work, whatever class its ID is
		// in: the check's own first sentence is the command, and the rest of
		// its text stays where it is (--all, --json).
		if own := firstSentence(c.Fix); own != "" {
			return own
		}
	}
	if doctorClassOf(c) == doctorClassUpdate {
		if f, ok := doctorUpdateFixes[c.ID]; ok {
			return f
		}
		return "run `fugaro update`"
	}
	own := firstSentence(c.Fix)
	s, ok := doctorShortFor(c.ID)
	if own != "" && (!ok || s.fix == "" || doctorFits(c, own)) {
		return own
	}
	return doctorExpand(s.fix, c.ID)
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

// doctorFits reports whether a fix fits beside the item's own head on one line.
func doctorFits(c doctorCheck, fix string) bool {
	head := doctorSeverityWord(c) + " " + c.ID + ": " + doctorShortProblem(c)
	return len([]rune(head))+1+len([]rune(fix)) <= doctorLineLimit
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

// doctorShort is one check's short form: the sentence and the fix.
type doctorShort struct {
	problem string
	fix     string
}

// doctorShorts are the one-sentence, one-fix forms for the checks the default
// view shows. They say the same thing as the check's own text — the same state,
// the same command — in the length a person reads, and the full text is
// unchanged in --json (the check's problem and fix) and under --all.
//
// The two account checks' fixes are the commands their own fixes hand over, in
// the states those fixes cover, and both name a second form because both
// checks reach a state the first form does not fit. The default account's
// token is not project-scoped by default (config.ProjectScopeByDefault), so
// the pair that stores it says --project-wide: a bare
// `fugaro secrets set claude-oauth-token` from a checkout outside the
// project_secrets entry stores a repository copy the shared job — which mounts
// the project-wide one — never sees. And an account no profile's
// claude_accounts lists has no `accounts add` form to be the whole fix of
// (doctorAccountStore), so the mint-then-store pair stands beside the one
// command, which is what those two checks print for it.
//
// spend-drift is the entry this table must not have (spend-accuracy SA5.3):
// doctor emits it once per drifting model under the one ID, and R6 asks the
// line a reader sees to name the model and the factor it left the price
// table's band by. A form keyed by the ID alone cannot carry either — the ID
// is the same for every model — so a short sentence here would be a one-line
// stand-in that hides the two facts the line exists for, and the check keeps
// its own sentence, which the default view prints whole.
var doctorShorts = map[string]doctorShort{
	"cli-version": {"a newer Fugaro release is available.", ""},
	// The project's own stamp names a release this binary is below, so every
	// command that acts on the project is refused until it upgrades. The class's
	// line is the whole fix (the upgrade, then `fugaro update`), which is why this
	// entry carries none.
	"cli-below-required": {"this project requires a newer Fugaro release than this binary.", ""},
	// The two dead values U6b reads off every repository's default branch
	// (R15): each line's own fix is the edit that takes the value out, so the
	// entry names the file rather than carrying a fix of its own.
	"repo-plugin-pin":  {"an older Fugaro's plugin pin is still in a repository's .claude/settings.json.", ""},
	"repo-budget-mode": {"a repository's fugaro.yaml still says budget.mode: off, which is not a budget mode any more.", ""},
	// What this release's credentials service stops (KS20): the sentence keeps
	// the refusal, which is the whole reason a person has to act before the
	// upgrade, and the check's own fix is the edit, one line, so the entry
	// carries no fix of its own either.
	"claude-through-a-provider": {"a repository still pins a Claude model through a provider key, which this release refuses.", ""},
	// The login unit the daemon runs under was written from an older template,
	// and `fugaro update` re-renders it in place (init_stages.go's unit stage),
	// so the entry carries no fix of its own: the class's command is the whole
	// fix, and `fugaro orchestrator install` is the by-hand form the check's own
	// text keeps for --all and --json.
	"orchestrator-unit": {"the login unit that runs the orchestrator daemon was written from an older template.", ""},
	// The plugin Claude Code has installed is not the version Fugaro wants:
	// the checkout's pin where it carries one, this binary's own release
	// otherwise (D942). The sentence says the version rather than the pin
	// because the pin is the rarer of the two now — nothing in the tree writes
	// one (D949) — and the line's own command, `fugaro update`, is what
	// installs the right one either way.
	"plugin-install": {"the plugin installed in Claude Code is not the version this Fugaro needs.",
		"run `fugaro update`, or install it in Claude Code"},
	"base-image": {"no Fugaro base image is recorded, so image builds start from whatever the repository names.", ""},
	// The published policy node is older than this binary. The command that
	// migrates it is the class's own (`fugaro update`, the policy stage), so
	// this entry carries no fix of its own: the delete-then-publish that does
	// the same job by hand rebuilds the node from the config, and a line that
	// offered it would be the lossy move in place of the one the update makes.
	"policy-older-than-binary": {"the published policy is older than this Fugaro, and no run applies it.", ""},
	// The deployed document is older than the one this Fugaro generates, which
	// is the whole of what the ID's states have in common: one of them is below
	// PolicyRulesVersion, where a published policy really is unreadable, and the
	// other is between PolicyRulesVersion and RulesVersion, where the policy is
	// read and enforced and only this release's own additions are missing (the
	// review finding on P2.1). The short said "so a published policy cannot be
	// read" of both, which was false of the second and is the sentence the
	// check's own Problem was rewritten to stop making; the fix line names what
	// the redeploy adds for that generation (rulesMarkerOlderText), so the short
	// stays at the fact the states share.
	"policy-rules-skew": {"the deployed budget rules are older than the generation this Fugaro deploys.", ""},
	"policy-vs-jobs":    {"the jobs run an image older than this Fugaro, so they do not read a published policy.", ""},
	"installation":      {"no Fugaro installation is configured.", "run `fugaro setup`"},
	"fugaro-yaml":       {"this checkout's fugaro.yaml is not valid.", "fix what `fugaro validate` prints"},
	"gcp-project-line":  {"this checkout's fugaro.yaml has no gcp_project: line, so a run cannot tell which project it belongs to.", "run `fugaro project repos add <owner/name>`"},
	// The node is newer than this binary, and the move is two of them: the
	// release that understands the node is not installed yet, so the upgrade
	// comes first, and the update behind it is what brings the installation and
	// the checkout to that release.
	"policy-newer-than-binary":          {"the published policy is newer than this Fugaro, so no run reads it.", "upgrade Fugaro (`brew upgrade fugaro`), then run `fugaro update`"},
	"policy-unknown-keys":               {"an unknown key in the published policy stops every reader from reading it.", "remove the key `fugaro project policy show` prints"},
	"allow-list-empty":                  {"the published policy admits no repository, so every run stops before it starts.", "run `fugaro project repos add owner/name`"},
	"project-secret-stored":             {"a secret this checkout's jobs mount has no stored version.", "run `fugaro secrets set NAME`"},
	"project-account-stored":            {"a Claude account job mounts a token the project does not store.", "run `fugaro accounts add NAME --repos OWNER/NAME --profile PROFILE` (the default account: `claude setup-token`, then `fugaro secrets set claude-oauth-token --project-wide`)"},
	"claude-accounts-stored":            {"a named Claude account of this repository has no stored token.", "run `fugaro accounts add NAME --repos OWNER/NAME --profile PROFILE` (no profile serving the account: `claude setup-token`, then `fugaro secrets set claude-oauth-token-NAME`)"},
	"project-layer-copy":                {"the repository's own copy of the project layer is not the published one.", "run `fugaro config publish` in this checkout"},
	"project-secret-extra-accessors":    {"a project-wide secret still grants a job a repository no longer holds.", "run `fugaro update` in that repository's checkout"},
	"secret-scope":                      {"which copy Fugaro resolves for each secret this checkout's jobs mount.", "run `fugaro secrets ls --json` for that container's versions"},
	"secret-scope-shadowed":             {"the repository copy wins over the project-wide one, so the project's value never reaches here.", ""},
	"project-secret-scope-stale":        {"a deployed job mounts the copy the secret's scope no longer resolves to.", ""},
	"project-secret-optional":           {"a workflow's optional key is not stored, and a run of it needs one.", "run `claude setup-token` and `fugaro secrets set anthropic-api-key`"},
	"provider-open-to-every-repository": {"a provider's key may be mounted into every repository.", "narrow it: list the repositories in its allow_data_to, then run `fugaro update` in each"},
	"provider-secret-name":              {"a provider's key is stored under a name Fugaro's convention does not give it.", "rename nothing: name a new provider's key `<provider>-api-key`"},
	// The vision warning spells the coder, the slot and every image file the
	// base branch tracks, so on a repository with more than one picture it is
	// longer than one screen line: the clip cut it where the file names are,
	// which is the one part the reader has to act on. The short form says the
	// state in one line and leaves the files to --all and --json, while the fix
	// stays the check's own: it carries the repository in a command that can be
	// pasted. Only the warning reaches the default view — the check's three ok
	// states are measurements, and --all prints their own sentence whole — so
	// this line is written for that one state.
	"vision-coder": {"the coder model cannot read an image and agent.models.vision is unset, and this repository tracks image files at its base branch.", ""},
	"billing-api":  {"the Cloud Billing API is disabled on the project, so doctor and run cannot read the billing state.", ""},
	"terraform":    {"terraform is not on the PATH.", "install terraform 1.9 or later"},
	"docker":       {"docker is not on the PATH.", "install docker"},

	// The security sweep's warnings. They are printed in the default view — a
	// warning-severity finding is never hidden — and their own sentence names a
	// member, a role and a container, which on the installations the sweep
	// exists for is longer than one screen line: the clip cut it where the names
	// are, which is the one part the reader needs. The short form says the state
	// in one line and leaves the names to --all and --json.
	//
	// The fix stays the check's own here: it carries the member's real name in a
	// command that can be pasted, and a short fix would have to leave a
	// placeholder where that name goes.
	//
	// The wording covers every state of its ID, because an ID is all the lookup
	// has and these checks report both a grant doctor could not derive and a
	// read that did not happen.
	"secret-readers-unexpected": {"a secret this checkout's jobs mount grants a reader Fugaro cannot place, or could not be read.", ""},
	// The secrets-brokering checks (B1.9), the same shape: an ID reports both a
	// state a reader has to act on and a read that did not answer, so each
	// sentence covers its ID's states and leaves the names (the repository, the
	// workflow, the service) to --all and --json. The fix stays the check's own:
	// it names the container or the repository the command needs. The two whose
	// only state is information (bundle-bitbucket-token with nothing proxied,
	// bitbucket-direct on a repository nobody proxied) are counted rather than
	// printed, so their entries are here for the warning state beside them.
	//
	// credentials-service-deployed has no entry here, and it is the one that
	// must not: it is a single ID with six states a reader has to tell apart —
	// the service not deployed, a job account of a named repository it does not
	// admit, a grant that could not be read, and the two halves of having
	// nothing to serve (an empty bundle, a newest version Secret Manager will
	// not serve) — so a sentence keyed by the ID could only be their union
	// ("not deployed, does not admit a job account, or has nothing in its
	// bundle"), which left a reader to guess which state they were in, under
	// the fix of one of them. The check words its own first sentence per state
	// instead, which is what every entry here is a shorter stand-in for.
	"secret-rotation-age":    {"a stored secret is past the rotation period or the expiry the local config records for it.", ""},
	"bundle-bitbucket-token": {"the credentials service's bundle holds no Bitbucket token, or could not be read.", ""},
	"bitbucket-token-valid":  {"Bitbucket refuses the bundle's Bitbucket token, or could not be asked about it.", ""},
	// T10's three other token lines. The per-token half of
	// bitbucket-token-valid is the prefix below: doctor emits one line per typed
	// token and the ID carries the token's name.
	"bitbucket-tokens-uncovered":  {"a proxied repository no stored Bitbucket token covers is refused before its first git call.", ""},
	"bitbucket-token-broken":      {"a stored Bitbucket token was refused with 401 and the credential state holds it as broken.", ""},
	"bitbucket-token-expiry":      {"a stored Bitbucket token's recorded expiry is near or past.", ""},
	"bitbucket-direct":            {"a job of a proxied Bitbucket repository still mounts its own token, or that could not be read.", ""},
	"launcher-jobs":               {"which Cloud Run jobs a launcher can start could not be checked.", ""},
	"launcher-jobs-public":        {"a Cloud Run job can be started by allUsers or allAuthenticatedUsers, which is anyone.", ""},
	"launcher-jobs-unread":        {"the IAM policy of some Cloud Run jobs could not be read, so whether a launcher can start them is unknown.", ""},
	"batch-launcher-iam":          {"the launchers' roles/batch.jobsEditor grant in this project is not the one Fugaro writes, or could not be read.", ""},
	"allow-list-uncovered":        {"the published policy does not admit a repository this machine's config names.", ""},
	"layer-rigor-repo-unadmitted": {"the project layer's rigor names a repository the published policy does not admit, so no run takes its level.", ""},
	"creds-broken":                {"a Claude account's token was refused, and no work routes to it until an operator clears the mark.", ""},
	"creds-unknown-state":         {"a credential mark carries a state this Fugaro does not read, so the account is held rather than available.", ""},
	"creds-rules":                 {"the deployed budget rules do not carry the credentials family this Fugaro writes, or could not be read.", ""},
	"token-signers":               {"who can sign the budget database's sign-in tokens could not be read.", ""},
	// The managed deployer's own grants, the sweep's one warning that is the
	// module's own binding: it carries no remove command, so its own sentence
	// is the one the default view must print, and the sentence above is the
	// path in the length one screen line allows.
	"token-signers-managed": {"the managed deployer can sign here: it creates fmgd- accounts of this project and grants itself the token-creator role on them.", ""},
}

// doctorShortsByPrefix are the short forms for the checks doctor emits once
// per instance (image-config-<workflow>): the instance's own name is in the
// check's text, and the full text stays in --all and --json. A %s in a short
// form is the instance's name, taken from the ID.
//
// The order is the order of the slice and not of a map, so two prefixes that
// both match an ID resolve the same way on every run: a map's iteration order
// is randomised, and a check whose sentence changed between two runs of the
// same binary would be a bug nobody could reproduce.
var doctorShortsByPrefix = []doctorPrefixShort{
	// No short fix: the check's own names the workflow, and its workflow is the
	// one thing a hand-run build needs.
	{prefix: "image-config-", short: doctorShort{problem: "its job image was built from image settings it no longer resolves to."}},
	// The catalog half of the same pair, and its own text is longer than the
	// line: it carries the entry, the definition's sha256 and the record's.
	// The fix stays the check's own either way — the entry's build, which
	// names the entry the ID does not (the ID names the workflow).
	//
	// One prefix, four states (doctor_layer.go's catalogImageChecks and
	// prebuiltSmokeChecks): an entry no build has built, one built from
	// another definition than the runs bucket holds, a prebuilt entry whose
	// reference no smoke has been recorded for, and one whose last smoke was
	// of another reference. The sentence is true of each of them, which is
	// what an ID-keyed line owes a check: an entry whose source is a prebuilt
	// image is never built, so a line that offered only a build's states
	// would name a problem the check cannot report for it at all.
	{prefix: "image-catalog-", short: doctorShort{problem: "its project image catalog entry has no build or smoke of what its jobs start on, or one of another definition or reference."}},
	// The per-token half of bitbucket-token-valid (T10): doctor emits one line
	// per typed Bitbucket token, the ID carries the token's own name, and the
	// sentence is the same for every one of them — refused, or a question
	// Bitbucket did not answer. No short fix: the check's own names the token's
	// document key, which is what `creds set` takes.
	{prefix: "bitbucket-token-valid--", short: doctorShort{problem: "Bitbucket refuses this typed Bitbucket token, or could not be asked about it."}},
	// The sweep's per-instance warnings, one for a member and one for a job
	// account: doctor numbers their IDs (runs-bucket-iam-1, job-token-grant-2,
	// token-signers-3) and their own sentence carries the whole triple, so each
	// gets the one line above and keeps its own fix — the one that names the
	// member.
	//
	// A short form is only ever reached from the default view, and the info
	// lines these prefixes also match — token-signers-owners and
	// token-signers-google-agents, the sweep's own measurements — are never
	// printed by that view: the full text is what --all and --security show
	// either way.
	{prefix: "token-signers-", short: doctorShort{problem: "somebody who is not a signer Fugaro designs for can sign sign-in tokens, or the policy could not be read."}},
	{prefix: "runs-bucket-iam-", short: doctorShort{problem: "a grant on the runs bucket that Fugaro does not write, or one it could not read."}},
	{prefix: "job-token-grant-", short: doctorShort{problem: "a job account's read grant on the budget token objects is not one Fugaro writes, or could not be read."}},
}

// doctorPrefixShort is one per-instance short form: the ID prefix doctor gives
// the check, and the form itself.
type doctorPrefixShort struct {
	prefix string
	short  doctorShort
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
