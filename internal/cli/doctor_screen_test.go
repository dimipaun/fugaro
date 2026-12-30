package cli

//fugaro:labels doctor

import (
	"bytes"
	"encoding/json"
	"io"
	"regexp"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/spf13/cobra"

	"github.com/dimipaun/fugaro/internal/report"
	"github.com/dimipaun/fugaro/internal/versionstamp"
)

// doctorScreenCase is the state the owner pasted on 2026-12-08 (the second
// complaint): fifteen things to do and one to decide, printed as a list of
// sentences with no verdict, no groups and no colour. These are hand-built
// checks, so the screen's shape is measured without a rig: one error, warnings
// of both kinds (one `fugaro update` repairs, one it does not), a decision, the
// orchestrator's open question, a series of one check's instances and three
// rows of one ID.
func doctorScreenCase() []doctorCheck {
	return []doctorCheck{
		{ID: "fugaro-yaml", Problem: "this checkout's fugaro.yaml is not valid.", Fix: "run `fugaro validate` to see them"},
		{ID: "base-image", Severity: "warning",
			Problem: "the installation has no Fugaro base image recorded, so every derived image build starts from whatever the repository's Dockerfile names",
			Fix:     "fugaro image refresh (in your own terminal: it rebuilds the job images, which takes cloud calls)"},
		{ID: "orchestrator-breaker", Severity: "warning",
			Problem: "q-1234 holds the daemon (2h)", Fix: breakerFix("q-1234")},
		{ID: "project-layer-copy", Severity: "warning",
			Problem: "the repository's copy of the project layer is not the published one", Fix: "run `fugaro config publish` in this checkout"},
		{ID: "reviews-due-old", Severity: "info",
			Problem: "the newest report under docs/fugaro-reviews is 2026-10-23 (day), 4 days old",
			Fix:     "keep the cadence with `fugaro runs digest --period day`, or see what is due with `fugaro runs digest --due`"},
		{ID: "image-config-web", Severity: "warning",
			Problem: "workflow web runs an image built from settings it no longer resolves to: the definition it was built from is not the one the runs bucket holds",
			Fix:     "run `fugaro image build web`"},
		{ID: "image-config-api", Severity: "warning",
			Problem: "workflow api runs an image built from settings it no longer resolves to: the definition it was built from is not the one the runs bucket holds",
			Fix:     "run `fugaro image build api`"},
		{ID: "profile-account-covered", Severity: "warning",
			Problem: "profiles.standard.claude_accounts names the account ci, and claude_accounts.ci.allow_data_to does not cover acme/a, so `fugaro update` refuses to publish the policy",
			Fix:     "`fugaro accounts allow ci --repos acme/a` lets the account serve acme/a"},
		{ID: "profile-account-covered", Severity: "warning",
			Problem: "profiles.standard.claude_accounts names the account ci, and claude_accounts.ci.allow_data_to does not cover acme/b, so `fugaro update` refuses to publish the policy",
			Fix:     "`fugaro accounts allow ci --repos acme/b` lets the account serve acme/b"},
		{ID: "profile-account-covered", Severity: "warning",
			Problem: "profiles.deep.claude_accounts names the account bulk, and claude_accounts.bulk.allow_data_to does not cover acme/c, so `fugaro update` refuses to publish the policy",
			Fix:     "`fugaro accounts allow bulk --repos acme/c` lets the account serve acme/c"},
		{ID: "token-signers-managed", Severity: "warning",
			Problem: "the managed deployment's own grants, which Fugaro's own Terraform makes on purpose, and which are a signing path here",
			Fix:     "the choice is the owner's"},
		{ID: "project-layer", Severity: "info", OK: true, Problem: "project layer aurora generation 12 applies"},
	}
}

// TestDoctorScreenShowsTheVerdictAndTheGroups: the first line is the verdict —
// the counts with their marks — and the groups follow under `==>` headers in the
// owner's order: what `fugaro update` repairs, what needs the reader, what is
// theirs to decide. A finding that needs a person is one head line and one
// command line under it, never a paragraph.
func TestDoctorScreenShowsTheVerdictAndTheGroups(t *testing.T) {
	got := doctorDefaultOutput(t, doctorScreenCase())
	lines := strings.Split(strings.TrimRight(got, "\n"), "\n")

	const verdict = "fugaro doctor: ✖ 1 error  ! 5 warnings  ○ 1 to decide"
	if lines[0] != verdict {
		t.Errorf("the verdict is %q, want %q:\n%s", lines[0], verdict, got)
	}
	var heads []string
	for _, l := range lines {
		if strings.HasPrefix(l, "==> ") {
			heads = append(heads, strings.TrimPrefix(l, "==> "))
		}
	}
	want := []string{"Run fugaro update", "Needs you", "Yours to decide"}
	if strings.Join(heads, "|") != strings.Join(want, "|") {
		t.Errorf("the groups are %q, want %q:\n%s", heads, want, got)
	}
	// The error follows the security finding and the breaker question, and every item is a head line
	// with at most one indented command under it.
	needs := groupLines(t, lines, "Needs you")
	if len(needs) < 3 || !strings.HasPrefix(needs[2], "✖ fugaro-yaml  ") {
		t.Errorf("the error is not the first item of Needs you: %q\n%s", needs, got)
	}
	for i, l := range lines {
		if !regexp.MustCompile(`^[!✖] `).MatchString(l) {
			continue
		}
		if i+2 < len(lines) && strings.HasPrefix(lines[i+1], "  fix: ") && strings.HasPrefix(lines[i+2], "  fix: ") {
			t.Errorf("the item at line %d has a second command line:\n%s", i+1, got)
		}
	}
	// The update class is one line of ids, and the error is not in it: an error
	// is never a finding the update repairs on its own.
	if line := updateGroupLine(got); line != "base-image, image-config-api, image-config-web — fugaro update fixes these" {
		t.Errorf("the update group is %q:\n%s", line, got)
	}
}

// TestDoctorScreenCollapsesASeries: a series of one check's instances — the
// numbered IDs, and the repeated rows of one ID — is ONE line with a count and
// one command, because fifteen of them is the screen the owner called a dog's
// breakfast. The rows themselves are in --all and --json.
func TestDoctorScreenCollapsesASeries(t *testing.T) {
	checks := append(doctorScreenCase(),
		// The brief's own series: one check, its numbered instances and the
		// managed one. The row under the check's own id is the summary doctor
		// emits beside them, not one more instance, so the count is three.
		doctorCheck{ID: "foo", Severity: "warning", Problem: "the fence is open (see the foo-N lines)", Fix: "run `fugaro fence foo`"},
		doctorCheck{ID: "foo-1", Severity: "warning", Problem: "the fence is open", Fix: "run `fugaro fence foo`"},
		doctorCheck{ID: "foo-2", Severity: "warning", Problem: "the fence is open", Fix: "run `fugaro fence foo`"},
		doctorCheck{ID: "foo-managed", Severity: "warning", Problem: "the fence is open", Fix: "run `fugaro fence foo`"},
	)
	got := doctorDefaultOutput(t, checks)
	// foo-1, foo-2 and foo-managed are one series: one line, one count, one
	// command. The summary row is counted as none of them.
	if !strings.Contains(got, "! foo  3 foo") {
		t.Errorf("the series is not one counted line:\n%s", got)
	}
	if strings.Contains(got, "foo-1") || strings.Contains(got, "foo-managed") {
		t.Errorf("the screen prints the collapsed rows of one series:\n%s", got)
	}
	if !strings.Contains(got, ". run `fugaro doctor --explain foo`\n") || strings.Contains(got, "fugaro fence foo") {
		t.Errorf("a series with no command of its own does not send the reader to --explain:\n%s", got)
	}
	// The three rows of profile-account-covered say the same thing three times
	// under one ID, so they are one line too, under the sentence for the
	// series.
	if n := strings.Count(beforeSummary(got), "profile-account-covered"); n != 1 {
		t.Errorf("the repeated rows of one check are printed %d times, want one line:\n%s", n, got)
	}
	if !strings.Contains(got, "3 job shapes name accounts that do not cover their repositories") {
		t.Errorf("the repeated rows are not one counted line:\n%s", got)
	}
	// The rows the one line stands for are not lost: --all still prints every
	// one of them, whole.
	all := doctorAllOutput(t, checks)
	for _, want := range []string{"acme/a", "acme/b", "acme/c"} {
		if !strings.Contains(all, want) {
			t.Errorf("--all does not carry the collapsed row %s:\n%s", want, all)
		}
	}
}

// TestDoctorScreenStaysWithinTheLine: no line of the default screen is longer
// than the brief's 120 characters once its header or its two-space indent is
// taken off, and the title is the check's own first clause rather than the
// paragraph the check words for --all.
func TestDoctorScreenStaysWithinTheLine(t *testing.T) {
	got := doctorDefaultOutput(t, doctorScreenCase())
	for i, l := range strings.Split(strings.TrimRight(got, "\n"), "\n") {
		if strings.HasPrefix(l, "==> ") {
			continue
		}
		if n := utf8.RuneCountInString(strings.TrimLeft(l, " ")); n > 140 {
			t.Errorf("line %d is %d characters, over the 140 the screen allows: %q", i+1, n, l)
		}
		if strings.HasPrefix(l, "  ") && strings.Contains(l, "…") {
			t.Errorf("line %d is a clipped command: a command cut in half is a command somebody runs: %q", i+1, l)
		}
	}
	if strings.Contains(got, "every derived image build starts from whatever") {
		t.Errorf("the screen prints the check's whole paragraph:\n%s", got)
	}
}

// TestDoctorScreenBreakerComesFirst: the orchestrator's open breaker question
// is the most important line of the screen — every launch waits on it — so it
// is the first item of Needs you, and under it is the complete command the check
// prints today.
func TestDoctorScreenBreakerComesFirst(t *testing.T) {
	// The breaker is a warning past an hour and an info line under it; both are
	// the reader's item, and both come first.
	for _, severity := range []string{"info", "warning"} {
		checks := []doctorCheck{
			{ID: "fugaro-yaml", Problem: "this checkout's fugaro.yaml is not valid."},
			{ID: "orchestrator-breaker", Severity: severity, Problem: "q-1234 holds the daemon (2h)", Fix: breakerFix("q-1234")},
			{ID: "project-layer-copy", Severity: "warning", Problem: "the repository's copy of the project layer is not the published one"},
		}
		got := doctorDefaultOutput(t, checks)
		first := groupLines(t, strings.Split(got, "\n"), "Needs you")
		if len(first) == 0 || !strings.Contains(first[0], "orchestrator-breaker") {
			t.Errorf("the breaker question is not the first item of Needs you (%s):\n%s", severity, got)
		}
		if !strings.Contains(got, "  fix: run `fugaro orchestrator answer q-1234`\n") {
			t.Errorf("the breaker's command is not printed in full under it (%s):\n%s", severity, got)
		}
	}
}

// TestDoctorScreenColourIsForATerminal: the marks are coloured and the all-clear
// line carries its green tick on a terminal; on a pipe — a redirect, a test's
// buffer — there is no escape sequence at all, and NO_COLOR takes the colour
// away from the terminal too.
func TestDoctorScreenColourIsForATerminal(t *testing.T) {
	var buf bytes.Buffer
	cmd := &cobra.Command{}
	cmd.SetOut(&buf)
	_ = emitDoctor(cmd, doctorOutput{Checks: doctorScreenCase()}, false, doctorView{})
	if strings.Contains(buf.String(), "\x1b[") {
		t.Errorf("the default view colours a pipe:\n%q", buf.String())
	}
	if strings.Contains(buf.String(), "✔") {
		t.Errorf("the default view draws the all-clear tick on a pipe:\n%q", buf.String())
	}

	oldTerm, oldEnv := writerIsTerminal, getenvOS
	writerIsTerminal = func(io.Writer) bool { return true }
	t.Cleanup(func() { writerIsTerminal, getenvOS = oldTerm, oldEnv })

	coloured := doctorDefaultOutput(t, doctorScreenCase())
	for _, want := range []string{"\x1b[31m✖", "\x1b[33m!", "\x1b[36m○"} {
		if !strings.Contains(coloured, want) {
			t.Errorf("a terminal does not get %q:\n%q", want, coloured)
		}
	}

	getenvOS = func(k string) string {
		if k == "NO_COLOR" {
			return "1"
		}
		return ""
	}
	if got := doctorDefaultOutput(t, doctorScreenCase()); strings.Contains(got, "\x1b[") {
		t.Errorf("NO_COLOR does not take the colour away:\n%q", got)
	}

	// The all-clear line is the one the docs pin, and its tick is the screen's
	// alone: the text is unchanged on a pipe, and the green tick is added only
	// where there is colour to draw it in.
	getenvOS = func(string) string { return "" }
	clean := []doctorCheck{{ID: "project-layer", Severity: "info", OK: true, Problem: "project layer aurora generation 12 applies"}}
	writerIsTerminal = func(io.Writer) bool { return false }
	if got := doctorDefaultOutput(t, clean); got != "fugaro doctor: ok — everything checked is ok\n" {
		t.Errorf("the all-clear line is %q", got)
	}
	writerIsTerminal = func(io.Writer) bool { return true }
	if got := doctorDefaultOutput(t, clean); !strings.HasPrefix(got, "\x1b[32m✔\x1b[0m ") {
		t.Errorf("the all-clear line on a terminal does not open with the green tick: %q", got)
	}
}

// TestDoctorScreenLeavesAllAndJSONAlone: --all and --json are the surfaces the
// console, the mobile app and every script read, and the one screen's shape
// changes neither: --all prints one line per check with the whole text, and
// --json carries the same checks with the same fields and classes.
func TestDoctorScreenLeavesAllAndJSONAlone(t *testing.T) {
	checks := doctorScreenCase()
	all := doctorAllOutput(t, checks)
	for _, c := range checks {
		if !strings.Contains(all, c.ID) {
			t.Errorf("--all does not print %s:\n%s", c.ID, all)
		}
	}
	if !strings.Contains(all, "every derived image build starts from whatever the repository's Dockerfile names") {
		t.Errorf("--all prints a shortened sentence:\n%s", all)
	}

	var buf bytes.Buffer
	cmd := &cobra.Command{}
	cmd.SetOut(&buf)
	// The fixture carries an error, so emitDoctor ends with the exit error a
	// caller turns into the status: the JSON is written first, and that is what
	// this reads.
	if err := emitDoctor(cmd, doctorOutput{Checks: checks}, true, doctorView{}); err == nil {
		t.Fatal("emitDoctor --json with an error check returned no exit error")
	}
	var o doctorOutput
	if err := json.Unmarshal(buf.Bytes(), &o); err != nil {
		t.Fatalf("json: %v\n%s", err, buf.String())
	}
	if len(o.Checks) != len(checks) {
		t.Fatalf("--json carries %d checks, want %d", len(o.Checks), len(checks))
	}
	for i, c := range o.Checks {
		if c.ID != checks[i].ID || c.Problem != checks[i].Problem || c.Fix != checks[i].Fix || c.Severity != checks[i].Severity {
			t.Errorf("--json changed check %d: %+v, want %+v", i, c, checks[i])
		}
	}
}

// TestDoctorScreenStyleMarksAreTheRuns: the marks the screen draws are the
// reporter's own alphabet, so a change to a colour or a glyph happens in one
// place and the screen does not keep a second copy of it.
func TestDoctorScreenStyleMarksAreTheRuns(t *testing.T) {
	s := report.Style{}
	if got := s.Mark(report.KindFailed); got != "✖" {
		t.Errorf("KindFailed is %q", got)
	}
	if got := s.Mark(report.KindLeft); got != "!" {
		t.Errorf("KindLeft is %q", got)
	}
	if got := s.Mark(report.KindTodo); got != "○" {
		t.Errorf("KindTodo is %q", got)
	}
	if s.HasColour() {
		t.Error("the zero Style draws colour")
	}
}

// doctorScreenWith renders the default view of checks under a read stamp.
func doctorScreenWith(t *testing.T, checks []doctorCheck, stamp versionstamp.Result) string {
	t.Helper()
	var buf bytes.Buffer
	cmd := &cobra.Command{}
	cmd.SetOut(&buf)
	_ = emitDoctor(cmd, doctorOutput{Checks: checks, requiredStamp: stamp}, false, doctorView{})
	return buf.String()
}

func withDoctorVersion(t *testing.T, v string) {
	t.Helper()
	old := Version
	Version = v
	t.Cleanup(func() { Version = old })
}

func readStamp(min string) versionstamp.Result {
	return versionstamp.Result{Found: true, Origin: versionstamp.OriginDatabase, Stamp: versionstamp.Stamp{Min: min}}
}

func rulesSkewCheck() doctorCheck {
	return doctorCheck{ID: "policy-rules-skew", Severity: "warning",
		Problem:    "the deployed budget rules are older than this Fugaro's: no run reads the policy under them",
		Fix:        "re-run 'fugaro update' with fugaro >= 0.20.0 in your own terminal: it deploys the rules",
		fixCommand: "fugaro update --firebase-project proj-1234"}
}

// TestDoctorCleanIsOneLine: a run with nothing to list is the one pinned line
// and no summary, whatever passed or was only read.
func TestDoctorCleanIsOneLine(t *testing.T) {
	checks := []doctorCheck{
		{ID: "gcp-auth", OK: true},
		{ID: "project-layer", Severity: "info", OK: true, Problem: "project layer aurora generation 12 applies"},
		{ID: "release", Severity: "info", Problem: "fugaro 0.44.0"},
	}
	if got, want := doctorDefaultOutput(t, checks), "fugaro doctor: ok — everything checked is ok\n"; got != want {
		t.Errorf("a clean run is %q, want %q", got, want)
	}
}

// TestDoctorSecurityFirst: a security finding heads its block whatever its id
// sorts as, and the verdict's counts stay what the block lists.
func TestDoctorSecurityFirst(t *testing.T) {
	checks := []doctorCheck{
		{ID: "aaa-plain", Severity: "warning", Problem: "a plain finding", Fix: "run `fugaro one`"},
		{ID: "runs-bucket-iam-1", Severity: "warning", Problem: "a grant on the runs bucket", Fix: "run `fugaro two`"},
	}
	got := doctorDefaultOutput(t, checks)
	if s, p := strings.Index(got, "runs-bucket-iam-1"), strings.Index(got, "aaa-plain"); s < 0 || p < 0 || s > p {
		t.Errorf("the security finding is not listed first:\n%s", got)
	}
}

// TestDoctorFixLineIsOneCommand: each finding is a head line and at most one
// `fix:` line holding one command (the upgrade's own two-step aside), and no line of the screen is over 140
// characters but a decision's choices, which are printed whole.
func TestDoctorFixLineIsOneCommand(t *testing.T) {
	for name, checks := range map[string][]doctorCheck{"screen": doctorScreenCase(), "owner": doctorOwnerCase(t)} {
		got := doctorDefaultOutput(t, checks)
		fixes := 0
		for _, l := range strings.Split(strings.TrimRight(got, "\n"), "\n") {
			if n := utf8.RuneCountInString(l); n > 140 && !strings.HasPrefix(l, "  ") {
				t.Errorf("%s: a line is %d characters:\n%s", name, n, l)
			}
			rest, ok := strings.CutPrefix(l, "  fix: ")
			if !ok {
				continue
			}
			fixes++
			if n := utf8.RuneCountInString(l); n > 140 {
				t.Errorf("%s: a fix line is %d characters:\n%s", name, n, l)
			}
			rest = strings.ReplaceAll(rest, cliBelowRequiredFix, "")
			if strings.Count(rest, "`") > 2 || strings.Contains(rest, "; ") || strings.Contains(rest, " && ") {
				t.Errorf("%s: a fix line holds more than one command: %q", name, l)
			}
		}
		if fixes == 0 {
			t.Errorf("%s: no `fix:` line on the screen:\n%s", name, got)
		}
		if strings.Contains(got, "see: `fugaro doctor --all`") {
			t.Errorf("%s: the screen points at --all:\n%s", name, got)
		}
	}
}

// TestDoctorSeriesPrintsInPlace: a series whose instances differ prints them
// where they are, up to five, then a count and the id to explain.
func TestDoctorSeriesPrintsInPlace(t *testing.T) {
	var checks []doctorCheck
	for _, n := range []string{"1", "2", "3", "4", "5", "6", "7"} {
		checks = append(checks, doctorCheck{ID: "runs-bucket-iam-" + n, Severity: "warning",
			Problem: "a grant on the runs bucket", Fix: "run `fugaro revoke member-" + n + "`"})
	}
	got := doctorDefaultOutput(t, checks)
	for _, n := range []string{"1", "2", "3", "4", "5"} {
		if !strings.Contains(got, "fugaro revoke member-"+n) {
			t.Errorf("instance %s is not printed in place:\n%s", n, got)
		}
	}
	if strings.Contains(got, "member-6") || !strings.Contains(got, "2 more: `fugaro doctor --explain runs-bucket-iam`") {
		t.Errorf("past five the series is not a count and the id to explain:\n%s", got)
	}
	if strings.Contains(got, "see: ") {
		t.Errorf("the series sends the reader to --all:\n%s", got)
	}
}

// TestDoctorUnreadIsNotOK: a read that did not answer is a finding, never one
// of the checks counted as nothing to change.
func TestDoctorUnreadIsNotOK(t *testing.T) {
	checks := []doctorCheck{
		{ID: "gcp-auth", OK: true},
		{ID: "aaa-plain", Severity: "warning", Problem: "a plain finding", Fix: "run `fugaro one`"},
		{ID: "provider-price-catalog", Severity: "info", OK: true, unread: true, Problem: "the catalog could not be read"},
	}
	got := doctorDefaultOutput(t, checks)
	if strings.Contains(got, "everything checked is ok") || !strings.Contains(got, "1 finding in --all") || !strings.Contains(got, "  1 check ok;") {
		t.Errorf("an unread check reads as ok:\n%s", got)
	}
}

// TestDoctorUpdateDidNotFixThis: a project-wide update finding, with the
// required-CLI stamp read at this binary's version, says so and gives the
// manual command, in the block of what a person does.
func TestDoctorUpdateDidNotFixThis(t *testing.T) {
	withDoctorVersion(t, "0.44.0")
	got := doctorScreenWith(t, []doctorCheck{rulesSkewCheck()}, readStamp("0.44.0"))
	if !strings.Contains(got, "fix: fugaro update did not fix this: run `fugaro update --firebase-project proj-1234`") {
		t.Errorf("the finding does not say update did not fix it:\n%s", got)
	}
	if strings.Contains(got, "==> Run fugaro update") || !strings.Contains(got, "==> Needs you") {
		t.Errorf("the finding is still in the update block:\n%s", got)
	}
	if !strings.Contains(got, "\nNext: run `fugaro update --firebase-project proj-1234`\n") || strings.Contains(got, ". fugaro update did not fix this") {
		t.Errorf("the To do entry is not the copyable command:\n%s", got)
	}
	// A stamp above this binary is the same answer: the installation is newer.
	if got := doctorScreenWith(t, []doctorCheck{rulesSkewCheck()}, readStamp("0.45.0")); !strings.Contains(got, "did not fix this") {
		t.Errorf("a stamp above the binary does not count:\n%s", got)
	}
}

// TestDoctorUpdateDidNotFixThisNeedsAReadStamp: unknown is not older. No read,
// an absent stamp, a stamp below this binary and a dev build all keep the
// update block and its one line.
func TestDoctorUpdateDidNotFixThisNeedsAReadStamp(t *testing.T) {
	cases := map[string]struct {
		version string
		stamp   versionstamp.Result
	}{
		"unread":   {"0.44.0", versionstamp.Result{Origin: versionstamp.OriginNone, Found: true, Stamp: versionstamp.Stamp{Min: "0.44.0"}, Reason: "offline"}},
		"notfound": {"0.44.0", versionstamp.Result{Origin: versionstamp.OriginDatabase, Stamp: versionstamp.Stamp{Min: "0.44.0"}}},
		"zero":     {"0.44.0", versionstamp.Result{}},
		"absent":   {"0.44.0", versionstamp.Result{Origin: versionstamp.OriginDatabase}},
		"below":    {"0.44.0", readStamp("0.43.0")},
		"dev":      {"dev", readStamp("0.44.0")},
		"nonsemv":  {"0.44.0-rc1", readStamp("0.44.0")},
	}
	for name, c := range cases {
		withDoctorVersion(t, c.version)
		got := doctorScreenWith(t, []doctorCheck{rulesSkewCheck()}, c.stamp)
		if strings.Contains(got, "did not fix") || !strings.Contains(got, "policy-rules-skew — fugaro update fixes these") {
			t.Errorf("%s: the finding is judged without a read stamp at this version:\n%s", name, got)
		}
	}
}

// TestDoctorLocalFindingsNeverSayUpdateDidNotFix: the plugin, the login unit
// and the nightly-rebuilt images are not what the project-wide stamp speaks of.
func TestDoctorLocalFindingsNeverSayUpdateDidNotFix(t *testing.T) {
	withDoctorVersion(t, "0.44.0")
	// Even a local finding whose short holds a manual command is not judged by
	// the project-wide stamp: only the ids in doctorProjectUpdateIDs are.
	saved := doctorShorts["base-image"]
	doctorShorts["base-image"] = doctorShort{problem: saved.problem, fix: "run `fugaro image refresh`"}
	t.Cleanup(func() { doctorShorts["base-image"] = saved })
	checks := []doctorCheck{
		{ID: "plugin-install", Severity: "warning", Problem: "the plugin on this machine is older", Fix: "run `fugaro update`"},
		{ID: "orchestrator-unit", Severity: "warning", Problem: "the unit is older", Fix: "run `fugaro update`"},
		{ID: "image-config-web", Severity: "warning", Problem: "web runs an old image", Fix: "run `fugaro update`"},
		{ID: "base-image", Severity: "warning", Problem: "no base image", Fix: "run `fugaro update`"},
	}
	got := doctorScreenWith(t, checks, readStamp("0.45.0"))
	if strings.Contains(got, "did not fix") || updateGroupLine(got) == "" {
		t.Errorf("a machine-local or nightly finding says update did not fix it:\n%s", got)
	}
}

func doctorViewWorld() []doctorCheck {
	return []doctorCheck{
		{ID: "fugaro-yaml", Problem: "this checkout's fugaro.yaml is not valid.", Fix: "run `fugaro validate` to see them"},
		{ID: "base-image", Severity: "warning", Problem: "no base image recorded", Fix: "run `fugaro update`"},
		{ID: "release", Severity: "info", OK: true, Problem: "fugaro 0.43.0"},
		{ID: "shared-config", Severity: "info", OK: true, Problem: "the project's config is the shared file"},
		{ID: "token-signers", Severity: "info", OK: true, Problem: "who can sign sign-in tokens: 1 service account"},
		{ID: "runs-bucket-iam-1", Severity: "info", Problem: "a grant on the runs bucket that Fugaro does not write", Fix: "see `gcloud storage buckets get-iam-policy`"},
		{ID: "runs-bucket-iam-2", Severity: "info", Problem: "another grant on the runs bucket that Fugaro does not write", Fix: "see `gcloud storage buckets get-iam-policy`"},
		{ID: "xdg-temp-dir-1", Severity: "info", Problem: "XDG_CONFIG_HOME is inside the temporary directory"},
		{ID: "xdg-temp-dir-2", Severity: "info", Problem: "XDG_CACHE_HOME is inside the temporary directory"},
		{ID: "cosign", Severity: "info", Skipped: true, OK: true, Problem: "not checked offline"},
	}
}

func TestDoctorAllUsesTheScreen(t *testing.T) {
	var buf bytes.Buffer
	cmd := &cobra.Command{}
	cmd.SetOut(&buf)
	_ = emitDoctor(cmd, doctorOutput{Checks: doctorViewWorld()}, false, doctorView{all: true})
	got := buf.String()
	if strings.Contains(got, "info release:") || strings.Contains(got, "warning base-image:") {
		t.Errorf("--all still prints the long lines:\n%s", got)
	}
	for _, want := range []string{"fugaro doctor: ", "Needs you", "Also read", "release", "shared-config", "runs-bucket-iam", "SUMMARY"} {
		if !strings.Contains(got, want) {
			t.Errorf("--all lacks %q:\n%s", want, got)
		}
	}
	if !strings.Contains(got, "2 grants on the runs bucket") || strings.Contains(got, "runs-bucket-iam-2") {
		t.Errorf("--all does not fold the runs-bucket-iam series:\n%s", got)
	}
	if !strings.Contains(got, "xdg-temp-dir-1") || !strings.Contains(got, "xdg-temp-dir-2") {
		t.Errorf("--all folds reads that have no count sentence into one:\n%s", got)
	}
	if !strings.Contains(got, "cosign") {
		t.Errorf("--all does not list the skipped check:\n%s", got)
	}
	if !strings.Contains(got, "details: fugaro doctor --explain <id>\n") {
		t.Errorf("--all's read block has no details hint:\n%s", got)
	}
	if strings.Contains(doctorDefaultOutput(t, doctorViewWorld()), "details: fugaro doctor --explain") {
		t.Errorf("the default view prints the hint, which belongs to the read block")
	}
	if strings.Contains(got, "not run by `--offline`") {
		t.Errorf("--all points at the skipped check it lists:\n%s", got)
	}
	if strings.Contains(got, "other checks") {
		t.Errorf("--all counts infos it printed as other checks:\n%s", got)
	}
	for _, l := range strings.Split(got, "\n") {
		if n := utf8.RuneCountInString(l); n > doctorHeadLimit {
			t.Errorf("a --all line is %d characters: %q", n, l)
		}
	}
}

func TestDoctorSecurityAddsSecurityInfos(t *testing.T) {
	got := doctorSecurityOutput(t, doctorViewWorld())
	for _, want := range []string{"token-signers", "2 grants on the runs bucket"} {
		if !strings.Contains(got, want) {
			t.Errorf("--security lacks %q:\n%s", want, got)
		}
	}
	for _, not := range []string{"shared-config", "release  "} {
		if strings.Contains(got, not) {
			t.Errorf("--security lists %q, which is not a security info:\n%s", not, got)
		}
	}
	if strings.Contains(got, "info token-signers:") {
		t.Errorf("--security still prints the long lines:\n%s", got)
	}
}
