package cli

//fugaro:labels billing

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/billing"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/infra/managed"
	"github.com/dimipaun/fugaro/internal/rigor"
)

// billing_prompt_test.go pins the wizard's billing question, task W4.3 of
// docs/setup-wizard/implementation-plan.md and the owner's answer to D6
// (2026-10-20): at a real terminal the wizard lists the open billing accounts
// the operator can use, by number, picks by number, takes a single account as
// the default, and on none says the one clear thing about creating one in the
// console and prints today's guided line. Where the question is not asked at
// all — --non-interactive, --json, --yes, --print-vars, a coding agent's
// session — nothing is listed and the run is exactly today's run (Global
// Constraint 8, reconciliation F6). Where it *is* asked and there is no
// terminal, the answer is a value and readValue refuses it at once, naming
// --link-billing, before a single account is read (T7, D1540).
//
// The account ids here are built at run time from the test's name, never a
// literal that looks like one, and every source is a fake: no test in this
// file opens a socket to Google or runs gcloud.

// pickerAccountID is a billing account ID of the API's own shape (three groups
// of six uppercase hexadecimal digits), built from the test's name and tag.
func pickerAccountID(t *testing.T, tag string) string {
	t.Helper()
	sum := sha256.Sum256([]byte(t.Name() + "/" + tag))
	h := strings.ToUpper(hex.EncodeToString(sum[:]))
	return h[0:6] + "-" + h[6:12] + "-" + h[12:18]
}

// pickerSources points the billing question's two sources at fakes: the
// account list is the one at f, and gcloud is off PATH (and would run nothing
// if it were not). The caller gets f back to register accounts and to count
// the calls: an account list nobody asked for is no request.
func pickerSources(t *testing.T, f *gcpfake.Billing) {
	t.Helper()
	old := billingSources
	billingSources = billing.Options{
		Credentials: billing.Credentials{Endpoint: f.URL, NoAuth: true},
		Gcloud:      billing.Gcloud{LookPath: func(string) (string, error) { return "", fs.ErrNotExist }},
	}
	t.Cleanup(func() { billingSources = old })
}

// noBillingSources is pickerSources with nothing registered at all.
// firstRunEnv calls it for every first run in this package
// (init_inputs_test.go), so that a test about something else can neither list
// a real account nor run a real gcloud — this repository's CI has one on PATH.
func noBillingSources(t *testing.T) {
	t.Helper()
	pickerSources(t, gcpfake.NewBilling(t))
	// The number of the project being set up is read through Cloud Resource
	// Manager, and no test in this package may reach a cloud: the read is stubbed
	// here, answering nothing unless the test says which number it answers
	// (pickerProjectNumber). The stub reads the number when it is called rather
	// than capturing it, so a test may say so before or after pickerRun.
	old := billingProjectNumber
	billingProjectNumber = func(context.Context, string, string) (uint64, bool) { return pickerNumberRead, pickerNumberKnown }
	t.Cleanup(func() { billingProjectNumber = old })
}

// pickerRun is the wizard's first run, at (or without) a terminal, over a
// hand-built options value: a first run has no project config anywhere, so the
// wizard asks its questions, and stdin is the answers.
//
// It replaces the billing question's sources with fakes of its own (through
// firstRunEnv and noBillingSources), so a test that points them at its own
// fake calls pickerSources after this one, before gatherInputs.
func pickerRun(t *testing.T, terminal bool, stdin string, o *initOptions) (*initRun, *strings.Builder) {
	t.Helper()
	firstRunEnv(t)
	if terminal {
		fakeTerminal(t)
	}
	// The terminal these runs are at is a person's: a coding agent's session
	// (this test run's own, maybe) refuses typed confirmations, and one of the
	// tests below sets the marker again to pin that (newProjectRig clears them
	// for the same reason).
	for _, k := range agentMarkers {
		t.Setenv(k, "")
	}
	if o == nil {
		o = &initOptions{}
	}
	o.door = setupDoor.name
	out := &strings.Builder{}
	return &initRun{o: o, w: out, in: bufio.NewReader(strings.NewReader(stdin)), cmd: NewRootCmd()}, out
}

// withoutPlacement is a run's transcript with R7's placement block taken out
// (docs/location-preference): a first run says where each thing it creates
// will go before it asks the billing question, and that block is a statement
// about the mapping rather than a question or a list of accounts. Its own line
// — the intro, with the rows indented under it — goes, and what a test reads
// is what is left, so an assertion about "what the run wrote" means what it
// says without exempting the run from R7.
//
// The run's own heading goes the same way: it is printed with the first thing
// the run says and asks nothing (initRun.printRunHeader, report.Style.Header),
// so a test asking whether the wizard asked a question reads the output without
// it.
const runHeadingPrefix = "==> "

func withoutPlacement(out string) string {
	var keep []string
	skipping := false
	for _, l := range strings.Split(out, "\n") {
		switch {
		case strings.Contains(l, whereEachThingGoesIntro):
			// R7's placement block, heading and rows: the run's own reading of
			// the mapping and not a question. It is tested before the run's
			// other headings, because the block's own heading is one.
			skipping = true
		case strings.HasPrefix(l, runHeadingPrefix):
			// The run's own heading: not one of its questions.
		case skipping && strings.HasPrefix(l, "  "):
			// One of the block's own rows.
		default:
			skipping = false
			keep = append(keep, l)
		}
	}
	return strings.Join(keep, "\n")
}

// pickerAnswers is the stdin that answers the wizard's questions before the
// billing one — the GCP project (there is none to suggest here, so Enter is
// not an answer), the region (Enter), the name (Enter), the rigor mode (the
// one question with no suggestion, so a mode is typed; task W), the budget
// amount (Enter, which is the default the alert is created with; T2b of
// docs/managed-flag-ergonomics) and the bake switch (Enter, which is the
// suggestion an installation that never answers it reads as anyway; IS7) —
// with answer answering the billing question.
func pickerAnswers(answer string) string {
	return "proj-1234\n" + "\n" + "\n" + string(rigor.Pro) + "\n" + "\n" + "\n" + answer + "\n"
}

// billingListCalls is how many times the account list was asked for: the
// question lists nothing when this is zero.
func billingListCalls(f *gcpfake.Billing) int {
	n := 0
	for _, q := range f.Requests() {
		if q.Path == "/v1/billingAccounts" && q.Method == http.MethodGet {
			n++
		}
	}
	return n
}

// TestPickerOffersOpenAccountsByNumber: at a real terminal the wizard's
// billing question lists the accounts the caller can link, numbered, with the
// display name and the ID — and nothing about a closed one, which cannot be
// linked. The question says which of its two sources answered, because the two
// can disagree (D6).
func TestPickerOffersOpenAccountsByNumber(t *testing.T) {
	f := gcpfake.NewBilling(t)
	first, second := pickerAccountID(t, "one"), pickerAccountID(t, "two")
	closed := pickerAccountID(t, "closed")
	f.AddAccountNamed(first, "the operator's own account", true)
	f.AddAccountNamed(second, "a second account", true)
	f.AddAccountNamed(closed, "one that was closed", false)
	// The rows are the source's own order, and the number is the row's place
	// in it: the fake (like the API) answers in ID order, so that is the order
	// the numbers are read against.
	offered := []string{first, second}
	sort.Strings(offered)
	r, out := pickerRun(t, true, pickerAnswers("1"), nil)
	pickerSources(t, f)
	if err := r.gatherInputs(t.Context()); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if r.o.linkBilling != offered[0] {
		t.Errorf("the picked account: %q, want the first row (%q)\n%s", r.o.linkBilling, offered[0], out)
	}
	for _, want := range []string{"1)", "2)", first, second, "the operator's own account", "a second account", billing.SourceAPI.String()} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("the question does not name %q:\n%s", want, out)
		}
	}
	if strings.Contains(out.String(), closed) {
		t.Errorf("a closed account is offered, and one that is closed cannot be linked:\n%s", out)
	}
	if n := billingListCalls(f); n != 1 {
		t.Errorf("the account list was asked for %d time(s), want once", n)
	}
}

// TestPickerPicksByNumberAndReasksOnNonsense: the answer is a number, and
// anything else is refused with what a number looks like rather than accepted
// or quietly taken for something.
func TestPickerPicksByNumberAndReasksOnNonsense(t *testing.T) {
	f := gcpfake.NewBilling(t)
	first, second := pickerAccountID(t, "one"), pickerAccountID(t, "two")
	f.AddAccountNamed(first, "the operator's own account", true)
	f.AddAccountNamed(second, "a second account", true)
	offered := []string{first, second}
	sort.Strings(offered)
	r, out := pickerRun(t, true, pickerAnswers("nonsense\n2"), nil)
	pickerSources(t, f)
	if err := r.gatherInputs(t.Context()); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if r.o.linkBilling != offered[1] {
		t.Errorf("the picked account: %q, want the second row (%q)\n%s", r.o.linkBilling, offered[1], out)
	}
	if !strings.Contains(out.String(), "1 to 2") {
		t.Errorf("the refusal does not say which numbers the answer may be:\n%s", out)
	}

	// Out of range is the same refusal, and three of them refuse the run
	// rather than picking something.
	r, out = pickerRun(t, true, pickerAnswers("0\n3\n9"), nil)
	pickerSources(t, f)
	if err := r.gatherInputs(t.Context()); err == nil {
		t.Errorf("three unusable answers did not refuse the run:\n%s", out)
	}
	if r.o.linkBilling != "" {
		t.Errorf("an account was picked out of no usable answer: %q", r.o.linkBilling)
	}
}

// TestPickerEnterOnSeveralAccountsAsksAgain: one account is the answer Enter
// takes (below); with more than one there is no default, and an empty line is
// no answer at all — the question asks again rather than linking an account
// nobody picked. It is the account the run links, and a link may incur
// charges, so Enter must never mean "the first one".
func TestPickerEnterOnSeveralAccountsAsksAgain(t *testing.T) {
	f := gcpfake.NewBilling(t)
	first, second := pickerAccountID(t, "one"), pickerAccountID(t, "two")
	f.AddAccountNamed(first, "the operator's own account", true)
	f.AddAccountNamed(second, "a second account", true)
	offered := []string{first, second}
	sort.Strings(offered)

	// Enter first, then the second account's number: what is linked is what
	// was picked, not what Enter would have taken.
	r, out := pickerRun(t, true, pickerAnswers("\n2"), nil)
	pickerSources(t, f)
	if err := r.gatherInputs(t.Context()); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if r.o.linkBilling != offered[1] {
		t.Errorf("Enter on a list of two left the question answered with %q, want the number typed after it (%q)\n%s", r.o.linkBilling, offered[1], out)
	}
	if n := strings.Count(out.String(), "a number from 1 to 2, or none to link none now"); n < 2 {
		t.Errorf("the empty answer was taken as an answer: the question was shown %d time(s), want it asked again\n%s", n, out)
	}
	if strings.Contains(out.String(), "[1]") {
		t.Errorf("the question offers a default it does not have — with two accounts there is nothing for Enter to take:\n%s", out)
	}

	// Enter with nothing after it is not an answer either: the run is refused
	// with nothing linked, rather than linked to the first account.
	r, out = pickerRun(t, true, pickerAnswers("\n\n\n"), nil)
	pickerSources(t, f)
	if err := r.gatherInputs(t.Context()); err == nil {
		t.Errorf("three empty answers answered the question:\n%s", out)
	}
	if r.o.linkBilling != "" {
		t.Errorf("an account was linked out of an empty answer: %q", r.o.linkBilling)
	}
}

// TestPickerSingleAccountIsTheDefault: one account is the answer Enter takes,
// so an operator with one account types nothing.
func TestPickerSingleAccountIsTheDefault(t *testing.T) {
	f := gcpfake.NewBilling(t)
	only := pickerAccountID(t, "only")
	f.AddAccountNamed(only, "the operator's own account", true)
	r, out := pickerRun(t, true, pickerAnswers(""), nil)
	pickerSources(t, f)
	if err := r.gatherInputs(t.Context()); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if r.o.linkBilling != only {
		t.Errorf("Enter did not take the single account: %q, want %q\n%s", r.o.linkBilling, only, out)
	}
	if !strings.Contains(out.String(), "the operator's own account (") {
		t.Errorf("the question does not show the single account as the default:\n%s", out)
	}
}

// TestPickerEndedInputLinksNothing: the same run as the default test with the
// input ending at the billing question instead of an empty line there. An input
// that ends is a question nobody answered, so the run stops with nothing linked
// rather than linking the only account the operator was shown (T7, D1540: the
// suggestion is what Enter takes, and only a person may take it).
func TestPickerEndedInputLinksNothing(t *testing.T) {
	f := gcpfake.NewBilling(t)
	only := pickerAccountID(t, "only")
	f.AddAccountNamed(only, "the operator's own account", true)
	r, out := pickerRun(t, true, "proj-1234\n\n\n", nil)
	pickerSources(t, f)
	err := r.gatherInputs(t.Context())
	if err == nil || ExitCode(err) != ExitUserError {
		t.Fatalf("ended input: exit %d, %v\n%s", ExitCode(err), err, out)
	}
	if !strings.Contains(err.Error(), "the input ended") {
		t.Errorf("the refusal does not say the input ended: %v", err)
	}
	if r.o.linkBilling != "" {
		t.Errorf("an ended input linked %q, want nothing\n%s", r.o.linkBilling, out)
	}
}

// TestPickerNoAccountsNamesTheConsoleAndTheGuidedLine: a source answered and
// there is nothing to offer — no account at all, or only closed ones. The
// question says the one clear thing about an account that does not exist yet
// and prints today's guided line, and records nothing, so the run links
// nothing and is otherwise exactly today's run.
func TestPickerNoAccountsNamesTheConsoleAndTheGuidedLine(t *testing.T) {
	f := gcpfake.NewBilling(t)
	f.AddAccountNamed(pickerAccountID(t, "closed"), "one that was closed", false)
	r, out := pickerRun(t, true, pickerAnswers(""), nil)
	pickerSources(t, f)
	if err := r.gatherInputs(t.Context()); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if r.o.linkBilling != "" {
		t.Errorf("an account was recorded with none to offer: %q", r.o.linkBilling)
	}
	if !strings.Contains(out.String(), "console.cloud.google.com/billing") {
		t.Errorf("the question does not name the console:\n%s", out)
	}
	if want := billing.Guided("proj-1234"); !strings.Contains(out.String(), want) {
		t.Errorf("the question does not print today's guided line %q:\n%s", want, out)
	}
}

// TestPickerNoneLinksNothing: an operator who wants to link no account now is
// not trapped at the question. The answer `none` records nothing and leaves
// today's guided line, exactly as the empty list does, and the rest of the run
// is unchanged.
func TestPickerNoneLinksNothing(t *testing.T) {
	f := gcpfake.NewBilling(t)
	f.AddAccountNamed(pickerAccountID(t, "one"), "the operator's own account", true)
	f.AddAccountNamed(pickerAccountID(t, "two"), "a second account", true)
	r, out := pickerRun(t, true, pickerAnswers(billingNoAccount), nil)
	pickerSources(t, f)
	if err := r.gatherInputs(t.Context()); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if r.o.linkBilling != "" {
		t.Errorf("the answer %q recorded the account %q\n%s", billingNoAccount, r.o.linkBilling, out)
	}
	if want := billing.Guided("proj-1234"); !strings.Contains(out.String(), want) {
		t.Errorf("the answer %q does not leave today's guided line %q:\n%s", billingNoAccount, want, out)
	}
}

// TestPickerNeverRunsUnderJSON: --json is a document whose reader is a script,
// and it is the first of the four conditions canType() names. Nothing is
// listed, no account reaches the output, and the run is today's run — the same
// refusal, in the same words.
func TestPickerNeverRunsUnderJSON(t *testing.T) {
	f := gcpfake.NewBilling(t)
	acct := pickerAccountID(t, "one")
	f.AddAccountNamed(acct, "the operator's own account", true)

	// Every other input comes from the flags, so the run is past the questions
	// that would refuse it: the only thing between this run and the account
	// list is the condition under test.
	r, out := pickerRun(t, true, "", &initOptions{asJSON: true, createProject: true, name: "aurora",
		cloud: cloudOptions{gcpProject: "proj-1234", region: defaultRegion}, rigor: string(rigor.Pro)})
	pickerSources(t, f)
	if err := r.gatherInputs(t.Context()); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if rest := strings.TrimSpace(withoutPlacement(out.String())); rest != "" {
		t.Errorf("--json is a document, and the wizard wrote a question into it:\n%s", rest)
	}
	if r.o.linkBilling != "" || billingListCalls(f) != 0 {
		t.Errorf("the picker ran under --json: linkBilling %q, %d list call(s)\n%s", r.o.linkBilling, billingListCalls(f), out)
	}
}

// TestPickerNeverRunsNonInteractive: --non-interactive is a run nobody answers,
// and it is the second of the four conditions.
func TestPickerNeverRunsNonInteractive(t *testing.T) {
	f := gcpfake.NewBilling(t)
	acct := pickerAccountID(t, "one")
	f.AddAccountNamed(acct, "the operator's own account", true)

	r, out := pickerRun(t, true, "", &initOptions{nonInteractive: true, createProject: true, name: "aurora",
		cloud: cloudOptions{gcpProject: "proj-1234", region: defaultRegion}, rigor: string(rigor.Pro)})
	pickerSources(t, f)
	if err := r.gatherInputs(t.Context()); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if rest := strings.TrimSpace(withoutPlacement(out.String())); rest != "" {
		t.Errorf("--non-interactive is a run nobody answers, and the wizard asked something:\n%s", rest)
	}
	if r.o.linkBilling != "" || billingListCalls(f) != 0 {
		t.Errorf("the picker ran with --non-interactive: %q, %d list call(s)\n%s", r.o.linkBilling, billingListCalls(f), out)
	}
}

// TestPickerNeverRunsInAnAgentSession: a coding agent's session is the third
// condition, and the one the wizard's other questions do not share — a
// person's own IDE terminal can carry the marker too (the Claude Code
// extension sets CLAUDE_CODE_SSE_PORT), so the run still asks for the inputs
// it cannot proceed without. What it must not do is list the operator's
// accounts: that answer is about to be read out of a transcript.
func TestPickerNeverRunsInAnAgentSession(t *testing.T) {
	f := gcpfake.NewBilling(t)
	acct := pickerAccountID(t, "one")
	f.AddAccountNamed(acct, "the operator's own account", true)
	r, out := pickerRun(t, true, pickerAnswers("1"), nil)
	pickerSources(t, f)
	// After pickerRun, which clears them for a person's terminal: this is the
	// same run with the marker set.
	t.Setenv(agentMarkers[0], "1")
	if err := r.gatherInputs(t.Context()); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !strings.Contains(out.String(), askedPrompt("--gcp-project")) {
		t.Errorf("the run asks nothing at all, and only the billing question is an agent's to refuse:\n%s", out)
	}
	if r.o.linkBilling != "" || billingListCalls(f) != 0 || strings.Contains(out.String(), acct) {
		t.Errorf("the picker ran in an agent session: %q, %d list call(s)\n%s", r.o.linkBilling, billingListCalls(f), out)
	}
}

// TestBillingChoiceFailsAtOnceWithoutATerminal: the answer is a value, and a
// value is read at a terminal and nowhere else (T7, D1540). Here the question
// is asked — this run's flags leave it unanswered and nothing about the
// session says it asks nothing — and the run is refused at once, in the
// sentence that names the flag supplying the same value, rather than waiting
// on a person who is not there or quietly linking nothing. The refusal comes
// before any account is read: the operator's own account list is not a thing a
// run nobody can answer has any business reading.
func TestBillingChoiceFailsAtOnceWithoutATerminal(t *testing.T) {
	f := gcpfake.NewBilling(t)
	acct := pickerAccountID(t, "one")
	f.AddAccountNamed(acct, "the operator's own account", true)

	r, out := pickerRun(t, false, "", &initOptions{createProject: true, name: "aurora",
		cloud: cloudOptions{gcpProject: "proj-1234", region: defaultRegion}, rigor: string(rigor.Pro)})
	pickerSources(t, f)
	err := r.gatherInputs(t.Context())
	if err == nil {
		t.Fatalf("a run with no terminal answered its own billing question:\n%s", out)
	}
	if ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "--link-billing") {
		t.Errorf("exit %d, %v: the refusal does not name the flag that answers it", ExitCode(err), err)
	}
	if rest := strings.TrimSpace(withoutPlacement(out.String())); rest != "" {
		t.Errorf("a pipe is no terminal, and the wizard wrote something besides R7's placement block into it:\n%s", rest)
	}
	if r.o.linkBilling != "" || billingListCalls(f) != 0 {
		t.Errorf("the picker ran without a terminal: %q, %d list call(s)\n%s", r.o.linkBilling, billingListCalls(f), out)
	}
}

// TestPickerNeverRunsWhereNothingIsCreated: the question is asked only where
// its answer is one this run acts on. A first run with --config-only creates
// no project (settleCreation), so a --link-billing this run recorded would
// reach no link at all: a person who answered it would have been asked
// something the run then ignored. Nothing is listed, and the account they have
// is not the run's to read either.
func TestPickerNeverRunsWhereNothingIsCreated(t *testing.T) {
	f := gcpfake.NewBilling(t)
	acct := pickerAccountID(t, "one")
	f.AddAccountNamed(acct, "the operator's own account", true)

	r, out := pickerRun(t, true, "proj-1234\n"+"\n"+"1\n", &initOptions{configOnly: true})
	pickerSources(t, f)
	if err := r.gatherInputs(t.Context()); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if r.o.createProject {
		t.Fatalf("a --config-only run recorded a creation:\n%s", out)
	}
	if r.o.linkBilling != "" || billingListCalls(f) != 0 || strings.Contains(out.String(), acct) {
		t.Errorf("the picker ran on a run that creates nothing: %q, %d list call(s)\n%s", r.o.linkBilling, billingListCalls(f), out)
	}
}

// TestPickerNeverReplacesALinkBillingAlreadyGiven: --link-billing is the flag
// that answers this question without a terminal (and the documented way to
// link billing to a project this run did not create). A run that passed it has
// answered: the question is not asked, nothing is listed, and the account the
// operator named is the one the run keeps.
func TestPickerNeverReplacesALinkBillingAlreadyGiven(t *testing.T) {
	f := gcpfake.NewBilling(t)
	other := pickerAccountID(t, "other")
	f.AddAccountNamed(other, "another account", true)

	given := pickerAccountID(t, "given")
	r, out := pickerRun(t, true, pickerAnswers("1"), &initOptions{linkBilling: given})
	pickerSources(t, f)
	if err := r.gatherInputs(t.Context()); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if r.o.linkBilling != given {
		t.Errorf("the account the run was given became %q, want %q\n%s", r.o.linkBilling, given, out)
	}
	if billingListCalls(f) != 0 || strings.Contains(out.String(), other) {
		t.Errorf("the question listed the accounts, and --link-billing had answered it: %d call(s)\n%s", billingListCalls(f), out)
	}
}

// TestPickerNeverRunsUnderYes: --yes is a run that wants no question answered,
// so the wizard's other questions are not asked either (canAsk), and neither
// is this one. Linking billing under --yes stays what it is today:
// --link-billing on the command line, with its own typed confirmation, which
// --yes never covers.
func TestPickerNeverRunsUnderYes(t *testing.T) {
	f := gcpfake.NewBilling(t)
	acct := pickerAccountID(t, "one")
	f.AddAccountNamed(acct, "the operator's own account", true)

	o := &initOptions{yes: true, createProject: true, name: "aurora",
		cloud: cloudOptions{gcpProject: "proj-1234", region: defaultRegion}, rigor: string(rigor.Pro)}
	r, out := pickerRun(t, true, "", o)
	pickerSources(t, f)
	if err := r.gatherInputs(t.Context()); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if rest := strings.TrimSpace(withoutPlacement(out.String())); rest != "" {
		t.Errorf("--yes wants no question answered, and the wizard asked one:\n%s", rest)
	}
	if r.o.linkBilling != "" || billingListCalls(f) != 0 {
		t.Errorf("the picker ran under --yes: %q, %d list call(s)\n%s", r.o.linkBilling, billingListCalls(f), out)
	}
}

// TestPickerNeverRunsUnderPrintVars: --print-vars makes stdout the Terraform
// variables and nothing else, so the account list must not be able to reach it.
// It is the one condition of the seven asksBilling names that canType() does
// not already cover — a person's terminal with --print-vars still passes all
// four of those (it is not --non-interactive, not --json, not an agent's
// session, and stdin is a terminal) — which is why the question names the flag
// itself beside --yes.
func TestPickerNeverRunsUnderPrintVars(t *testing.T) {
	f := gcpfake.NewBilling(t)
	acct := pickerAccountID(t, "one")
	f.AddAccountNamed(acct, "the operator's own account", true)

	// Every other input comes from the flags, so the run is past the questions
	// that would refuse it: the only thing between this run and the account
	// list is the condition under test.
	r, out := pickerRun(t, true, "", &initOptions{printVars: true, name: "aurora",
		cloud: cloudOptions{gcpProject: "proj-1234", region: defaultRegion}})
	pickerSources(t, f)
	if err := r.gatherInputs(t.Context()); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if out.Len() != 0 {
		t.Errorf("--print-vars makes stdout the variables alone, and the wizard wrote a question into it:\n%s", out)
	}
	if r.o.linkBilling != "" || billingListCalls(f) != 0 {
		t.Errorf("the picker ran under --print-vars: linkBilling %q, %d list call(s)\n%s", r.o.linkBilling, billingListCalls(f), out)
	}
}

// TestPickerNoSourceSaysSoAndRecordsNothing: the API refused and gcloud is not
// on PATH (W4.2's fallback), so there is nothing to offer. The question says
// that in one line and records nothing; the run falls back to today's text,
// which the project stage prints with the guided line (F6).
//
// The line is value-free — no account, no project, no API message, not even
// the refusal's own words, which can name a project, a permission or an
// account — and it is what tells a run that could not read the list apart from
// a run with no picker at all: Check 111 records which source answered, and
// here the answer is neither.
func TestPickerNoSourceSaysSoAndRecordsNothing(t *testing.T) {
	f := gcpfake.NewBilling(t)
	acct := pickerAccountID(t, "one")
	f.AddAccountNamed(acct, "the operator's own account", true)
	f.RefusePath("/v1/billingAccounts", http.StatusForbidden, "PERMISSION_DENIED", "IAM_PERMISSION_DENIED", "The caller does not have permission")
	r, out := pickerRun(t, true, pickerAnswers(""), nil)
	pickerSources(t, f) // a refusing API and no gcloud on PATH
	if err := r.gatherInputs(t.Context()); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if r.o.linkBilling != "" {
		t.Errorf("an account was recorded with no source answering: %q", r.o.linkBilling)
	}
	if !strings.Contains(out.String(), "could not be listed") {
		t.Errorf("the question does not say the accounts could not be listed, so the operator cannot tell this run from one with no picker at all:\n%s", out)
	}
	// Value-free: nothing of the answer that could not be read is repeated.
	// Read without R7's placement block, which is the run's own reading of the
	// mapping and not part of the question: the nearest Realtime Database's
	// line names `asia-southeast1)` quite innocently, and that is not a
	// numbered list.
	asked := withoutPlacement(out.String())
	for _, leak := range []string{
		acct,
		"the operator's own account",
		"billingAccounts/",
		"proj-1234",                           // the project being set up
		"The caller does not have permission", // the API's own words
		"1)",                                  // a numbered list
	} {
		if strings.Contains(asked, leak) {
			t.Errorf("the line about the unreadable list carries %q:\n%s", leak, out)
		}
	}
}

// TestPickerSaysWhichSourceAnswered: the two sources can disagree — gcloud
// asks with its own account and its own project — so the question says which
// one answered (D6(i)). The API is preferred, and gcloud is asked only when
// the API could not answer (W4.2).
func TestPickerSaysWhichSourceAnswered(t *testing.T) {
	t.Run("the Cloud Billing API", func(t *testing.T) {
		f := gcpfake.NewBilling(t)
		acct := pickerAccountID(t, "one")
		f.AddAccountNamed(acct, "the operator's own account", true)
		r, out := pickerRun(t, true, pickerAnswers("1"), nil)
		pickerSources(t, f)
		if err := r.gatherInputs(t.Context()); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		if !strings.Contains(out.String(), billing.SourceAPI.String()) {
			t.Errorf("the question does not say the Cloud Billing API answered:\n%s", out)
		}
	})

	t.Run("gcloud", func(t *testing.T) {
		f := gcpfake.NewBilling(t)
		f.RefusePath("/v1/billingAccounts", http.StatusForbidden, "PERMISSION_DENIED", "IAM_PERMISSION_DENIED", "The caller does not have permission")
		acct := pickerAccountID(t, "gcloud")
		r, out := pickerRun(t, true, pickerAnswers("1"), nil)
		old := billingSources
		billingSources = billing.Options{
			Credentials: billing.Credentials{Endpoint: f.URL, NoAuth: true},
			Gcloud: billing.Gcloud{
				LookPath: func(file string) (string, error) { return "/usr/bin/" + file, nil },
				Run: func(context.Context, ...string) ([]byte, error) {
					// The columns gcloud's table has, with a name short
					// enough that the OPEN cell lines up with its header.
					return []byte(fmt.Sprintf("%-22s%-34s%-7s%s\n%-22s%-34s%-7s%s\n",
						"ACCOUNT_ID", "NAME", "OPEN", "MASTER_ACCOUNT_ID",
						acct, "own account", "True", "")), nil
				},
			},
		}
		t.Cleanup(func() { billingSources = old })
		if err := r.gatherInputs(t.Context()); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		if r.o.linkBilling != acct {
			t.Errorf("the picked account: %q, want the one gcloud listed (%q)\n%s", r.o.linkBilling, acct, out)
		}
		if !strings.Contains(out.String(), billing.SourceGcloud.String()) {
			t.Errorf("the question does not say gcloud answered:\n%s", out)
		}
	})
}

// TestPickerOutputHasNoAccountUnderJSON: the run under --json is a document
// whose reader is a script. Nothing about an account reaches it — not in the
// object, not on stderr — and the list is not asked for at all (Global
// Constraint 8).
func TestPickerOutputHasNoAccountUnderJSON(t *testing.T) {
	acct := pickerAccountID(t, "one")
	full := gcpfake.NewBilling(t)
	full.AddAccountNamed(acct, "the operator's own account", true)

	// Two runs of one command, in one environment, that differ in nothing but
	// the accounts the question would have listed: with the picker out of the
	// way, the document and the refusal are the same bytes.
	firstRunEnv(t)
	run := func(f *gcpfake.Billing) (string, string, error) {
		pickerSources(t, f)
		return executeStdin(t, "", "setup", "--json")
	}
	withAcct, withErrOut, withErr := run(full)
	without, withoutErrOut, withoutErr := run(gcpfake.NewBilling(t))
	if withAcct != without || withErrOut != withoutErrOut {
		t.Errorf("--json's output changed with the account list, and nothing may be listed there:\n%s\n---\n%s", withAcct, without)
	}
	if (withErr == nil) != (withoutErr == nil) {
		t.Errorf("the run's outcome changed with the account list: %v, %v", withErr, withoutErr)
	}
	for _, got := range []string{withAcct, withErrOut} {
		if strings.Contains(got, acct) {
			t.Errorf("an account is printed under --json:\n%s", got)
		}
	}
	if billingListCalls(full) != 0 {
		t.Errorf("the account list was asked for under --json: %d call(s)", billingListCalls(full))
	}
}

// TestPickerStillLinksThroughTheStageConfirmation: what the question records is
// --link-billing's own field, so the account still goes through the project
// stage's banner before anything is linked: the pick is not a shortcut past it,
// and the account the flag names — not a line left on stdin — is the one the
// link is made to (T7, docs/no-prompt-policy: nothing is typed under the
// banner).
func TestPickerStillLinksThroughTheStageConfirmation(t *testing.T) {
	picked := pickerAccountID(t, "picked")

	t.Run("the picked account", func(t *testing.T) {
		r := newProjectRig(t)
		r.bill.AddAccountNamed(picked, "the operator's own account", true)
		out, _, _ := r.run(t, true, "", "--create-project", "--link-billing", picked)
		if !strings.Contains(out, "⚠ CONFIRM: this LINKS billing account "+picked) {
			t.Errorf("the picked account did not go through the stage's own banner:\n%s", out)
		}
		if links := r.bill.Links(); len(links) != 1 || links[0].Account != picked {
			t.Errorf("links %v, want the one account the flag named", links)
		}
	})

	t.Run("another account on stdin", func(t *testing.T) {
		r := newProjectRig(t)
		r.bill.AddAccountNamed(picked, "the operator's own account", true)
		// The line is the account a person might type out of habit: it is not
		// read for the link, so the flag's account is the one linked.
		out, _, _ := r.run(t, true, billingAcc+"\n", "--create-project", "--link-billing", picked)
		if links := r.bill.Links(); len(links) != 1 || links[0].Account != picked {
			t.Errorf("links %v, want the flag's own account and not the line on stdin\n%s", links, out)
		}
	})
}

// TestPickerStoresNothing: the account picked is --link-billing's field and
// nothing else. The question keeps no list between runs (a second run asks
// again), writes no file, and the local config a run writes with an account
// picked is byte-identical to the one it writes with none: localcfg.Config has
// no field for a billing account, and the write path reads none (D6: what is
// picked is not stored anywhere but where it is today).
func TestPickerStoresNothing(t *testing.T) {
	f := gcpfake.NewBilling(t)
	picked := pickerAccountID(t, "picked")
	f.AddAccountNamed(picked, "the operator's own account", true)

	// The same stdin twice: once where a source answers (the picker runs), and
	// once where neither source answers (it does not, and the run is today's).
	// The two options values must differ in the account and in nothing else.
	//
	// What the question may leave behind is watched in the two places a Go run
	// can leave it: the filesystem — the whole root a first run is given, HOME
	// and every XDG root and the working directory under it, so a file written
	// anywhere this run may write is seen — and stderr. The account list is
	// the run's own stdout and nowhere else: not a file, not stderr.
	asked := func(seam func(*testing.T)) (*initOptions, string) {
		t.Helper()
		root := firstRunEnv(t)
		fakeTerminal(t)
		seam(t)
		before := filesUnder(t, root)
		// stderr is captured outside that root, so the capture is not itself a
		// file the snapshot below would report as the run's own writing.
		errFile, err := os.Create(filepath.Join(t.TempDir(), "stderr"))
		if err != nil {
			t.Fatal(err)
		}
		oldErr := os.Stderr
		os.Stderr = errFile
		t.Cleanup(func() { os.Stderr = oldErr }) // a panic in the run must not leave the test binary's stderr pointed at a closed file
		o := &initOptions{door: setupDoor.name}
		r := &initRun{o: o, w: &strings.Builder{}, in: bufio.NewReader(strings.NewReader(pickerAnswers("1"))), cmd: NewRootCmd()}
		gerr := r.gatherInputs(t.Context())
		os.Stderr = oldErr
		if err := errFile.Close(); err != nil {
			t.Fatal(err)
		}
		if gerr != nil {
			t.Fatal(gerr)
		}
		got := filesUnder(t, root)
		if !reflect.DeepEqual(before, got) {
			t.Errorf("the question wrote under the run's own root (%s): %v, want %v", root, got, before)
		}
		for _, p := range got {
			b, rerr := os.ReadFile(filepath.Join(root, p))
			if rerr != nil {
				continue
			}
			if strings.Contains(string(b), picked) || strings.Contains(string(b), "billingAccounts/") {
				t.Errorf("%s carries the account list the question read", p)
			}
		}
		captured, err := os.ReadFile(errFile.Name())
		if err != nil {
			t.Fatal(err)
		}
		return o, string(captured)
	}
	answered, errOut := asked(func(t *testing.T) { pickerSources(t, f) })
	control, controlErr := asked(noBillingSources)
	for _, out := range []string{errOut, controlErr} {
		for _, leak := range []string{picked, "the operator's own account", "billingAccounts/", "1)"} {
			if strings.Contains(out, leak) {
				t.Errorf("the account list reached stderr (%q):\n%s", leak, out)
			}
		}
	}
	if answered.linkBilling != picked {
		t.Fatalf("the picker recorded %q, want %q", answered.linkBilling, picked)
	}
	// The pick carries exactly one thing with it (T2b of
	// docs/managed-flag-ergonomics; D2216, settleBudget): the account the
	// project's budget alert is on is the account the run linked, and a run
	// that linked none carries no budget block into the installation, which the
	// module's own validation refuses without an account — the amount either run
	// went on with stays on its fields, which is where the creation fact reads
	// it (T2a). Both are this question's doing, and neither is the account list
	// kept anywhere.
	if answered.billingAccount != picked || answered.budget != managed.DefaultBudgetAmount || answered.budgetCurrency != managed.DefaultBudgetCurrency {
		t.Errorf("the account the pick linked is not the budget's own: %q, budget %d %s", answered.billingAccount, answered.budget, answered.budgetCurrency)
	}
	if control.billingAccount != "" || control.creationBudgetAccount() != "" {
		t.Errorf("a run whose question linked nothing has the alert's account %q: no budget block is carried without one", control.billingAccount)
	}
	if control.budget != managed.DefaultBudgetAmount || control.budgetCurrency != managed.DefaultBudgetCurrency {
		t.Errorf("a run whose question linked nothing went on with %d %s, want the default %d %s: the creation fact records the budget of every creating run (T2a)",
			control.budget, control.budgetCurrency, managed.DefaultBudgetAmount, managed.DefaultBudgetCurrency)
	}
	got, want := *answered, *control
	for _, o := range []*initOptions{&got, &want} {
		o.linkBilling, o.billingAccount, o.budget, o.budgetCurrency = "", "", 0, ""
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("the question changed more than --link-billing:\n%+v\nwant\n%+v", got, want)
	}

	// A second question lists again: nothing is kept between runs.
	if second, _ := asked(func(t *testing.T) { pickerSources(t, f) }); second.linkBilling != picked {
		t.Errorf("the second run's answer: %q, want %q", second.linkBilling, picked)
	}
	if n := billingListCalls(f); n != 2 {
		t.Errorf("the account list was asked for %d time(s) in all, want 2: the list is not kept", n)
	}

	// And the config written does not depend on the answer: localcfg has no
	// field for a billing account.
	dir := t.TempDir()
	write := func(account string) string {
		t.Helper()
		r := &initRun{o: &initOptions{planOnly: true, linkBilling: account}, w: &strings.Builder{},
			in: bufio.NewReader(strings.NewReader("")), cmd: NewRootCmd()}
		lc, err := newProjectConfig("aurora", "proj-1234", "us-east5")
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(dir, "fugaro-"+strings.ReplaceAll(account, "-", "")+".yaml")
		if err := r.writeConfig(t.Context(), lc, infra.InstallationSpec{StateBucket: "fugaro-state-proj-1234"},
			infra.InstallationOutputs{}, path, nil, true); err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	with, without := write(picked), write("")
	if with != without {
		t.Errorf("the local config changed with the account picked:\n%s\nwant\n%s", with, without)
	}
	if strings.Contains(with, picked) {
		t.Errorf("the account reached the local config:\n%s", with)
	}
}

// filesUnder is every path under root, sorted: what a run wrote is the
// difference between two of these.
func filesUnder(t *testing.T, root string) []string {
	t.Helper()
	var out []string
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err == nil {
			out = append(out, strings.TrimPrefix(p, root))
		}
		return nil
	})
	sort.Strings(out)
	return out
}

// The rest of this file is D3 (task W4.4): the Cloud Billing API being off on
// the credentials' quota project. The API's own answer says which project that
// is, and the wizard does one of two things with it — offers to turn the API on
// in the project being set up, behind a typed confirmation that --yes never
// covers, or refuses and names the line to run elsewhere and who to ask — and
// neither of them replaces the fallback (W4.2) or today's guided line (F6).

// pickerNumber is the number Google's own answers name for the project this run
// sets up (proj-1234), and it is the number the Service Usage fake's consumer
// carries by default. The API names the project it is refusing by number and the
// wizard's answer for the project is an ID, so every test here that wants the
// two to be read as the same project has to say both.
const pickerNumber = uint64(123456789012)

// pickerQuotaOther is the credentials' quota project in D3's second case, as
// Google names it: another project's *number*, which is not the number above.
// It is a number on purpose — an ID-shaped consumer would make D3's second case
// pass for the wrong reason, since the bug the number comparison exists to stop
// is exactly a comparison of two different spellings of the same project.
const pickerQuotaOther = "999999999999"

// pickerNumberRead and pickerNumberKnown are what the stubbed read of the
// project's number answers (billingProjectNumber, the seam the wizard reads it
// through, because the wizard's questions run before it builds a client of its
// own). Their zero value is "unreadable", which is D3's create case — a project
// a run is creating does not exist yet — and is what every test that says
// nothing about the number gets.
var (
	pickerNumberRead  uint64
	pickerNumberKnown bool
)

// pickerProjectNumber says which number the run reads for the project it is
// setting up.
func pickerProjectNumber(t *testing.T, n uint64) {
	t.Helper()
	read, known := pickerNumberRead, pickerNumberKnown
	pickerNumberRead, pickerNumberKnown = n, true
	t.Cleanup(func() { pickerNumberRead, pickerNumberKnown = read, known })
}

// pickerDisabledOnThisProject is D3's first case set up, in the shape Google
// answers it: the API off on the project this run is setting up, named by its
// number, with the run's own read of that number stubbed to the same one.
func pickerDisabledOnThisProject(t *testing.T, f *gcpfake.Billing) *gcpfake.ServiceUsage {
	t.Helper()
	pickerProjectNumber(t, pickerNumber)
	return pickerDisabledOn(t, f, "projects/"+strconv.FormatUint(pickerNumber, 10))
}

// pickerBillingAPI is the API these tests turn off: the one the account list
// needs, spelled as Google spells it. It is the test's own copy on purpose — a
// test that turned off whatever name the code happens to use would pass on any
// name at all, and the enable's own argv is compared with internal/billing's
// line below, which is what pins the two spellings together.
const pickerBillingAPI = "cloudbilling.googleapis.com"

// pickerDisabledOn turns the Cloud Billing API off on the billing fake, with
// consumer as the credentials' quota project: the state D3's three cases start
// from. It is internal/billing's own way of setting the state up (its tests use
// the same fake), and the returned Service Usage fake is where "was anything
// enabled" is read — an enable of this API on that endpoint turns it back on.
func pickerDisabledOn(t *testing.T, f *gcpfake.Billing, consumer string) *gcpfake.ServiceUsage {
	t.Helper()
	su := gcpfake.NewServiceUsage(t)
	su.Consumer = consumer
	su.Disable(pickerBillingAPI, f.Server)
	return su
}

// pickerEnableLine is the enable line internal/billing's own ErrDisabled
// carries for the state f is in. Both D3's refusal and the argv the wizard runs
// are that line, so the tests below cannot pass on a line the cli invented.
func pickerEnableLine(t *testing.T, f *gcpfake.Billing) string {
	t.Helper()
	_, err := billing.List(context.Background(), billing.Credentials{Endpoint: f.URL, NoAuth: true})
	var e *billing.ErrDisabled
	if !errors.As(err, &e) {
		t.Fatalf("the fake is not answering SERVICE_DISABLED: %v", err)
	}
	return e.EnableCommand
}

// pickerGcloudRunner is the wizard's gcloud as these tests have it: present on
// PATH, its billing list maimed by hand — the shape Check 111's wrapper has, so
// that the API being off is what the question answers — and every other command
// recorded rather than run. It returns the recorded argvs, which is where
// "enables nothing" and "runs this exact line" are both read.
func pickerGcloudRunner(t *testing.T, f *gcpfake.Billing) *[][]string {
	t.Helper()
	ran := &[][]string{}
	old := billingSources
	billingSources = billing.Options{
		Credentials: billing.Credentials{Endpoint: f.URL, NoAuth: true},
		Gcloud: billing.Gcloud{
			LookPath: func(file string) (string, error) { return "/usr/bin/" + file, nil },
			Run: func(_ context.Context, args ...string) ([]byte, error) {
				*ran = append(*ran, append([]string{}, args...))
				if len(args) > 0 && args[0] == "billing" {
					return nil, errors.New("gcloud: billing accounts list is unavailable in this run")
				}
				return nil, nil
			},
		},
	}
	t.Cleanup(func() { billingSources = old })
	return ran
}

// pickerGcloudEnabler is pickerGcloudRunner with a gcloud that really enables
// the service when the wizard runs the enable line. Check 111's wrapper maims
// only `billing accounts` — "so the wizard's own gcloud calls keep working" —
// and a gcloud that answered success without enabling anything would leave the
// list exactly as unreadable as it was, which is not the state the second read
// exists for. The enable is the call gcloud makes, the same one
// internal/infra's EnableService sends (POST
// /v1/projects/<project>/services/<service>:enable), sent to the Service Usage
// fake that has the API off, so that the fake answers the list again.
func pickerGcloudEnabler(t *testing.T, f *gcpfake.Billing, su *gcpfake.ServiceUsage) *[][]string {
	t.Helper()
	ran := &[][]string{}
	old := billingSources
	billingSources = billing.Options{
		Credentials: billing.Credentials{Endpoint: f.URL, NoAuth: true},
		Gcloud: billing.Gcloud{
			LookPath: func(file string) (string, error) { return "/usr/bin/" + file, nil },
			Run: func(_ context.Context, args ...string) ([]byte, error) {
				*ran = append(*ran, append([]string{}, args...))
				if len(args) > 0 && args[0] == "billing" {
					return nil, errors.New("gcloud: billing accounts list is unavailable in this run")
				}
				if len(args) == 0 || args[0] != "services" {
					return nil, nil
				}
				var project string
				for i, a := range args {
					if a == "--project" && i+1 < len(args) {
						project = args[i+1]
					}
				}
				resp, err := http.Post(su.URL+"/v1/projects/"+project+"/services/"+pickerBillingAPI+":enable", "application/json", nil)
				if err != nil {
					return nil, err
				}
				defer resp.Body.Close()
				if resp.StatusCode != http.StatusOK {
					return nil, fmt.Errorf("gcloud: the enable answered %s", resp.Status)
				}
				return nil, nil
			},
		},
	}
	t.Cleanup(func() { billingSources = old })
	return ran
}

// pickerEnableArgv is the argv the enable line names: the line without the
// binary's own name, which is how the wizard runs it.
func pickerEnableArgv(t *testing.T, f *gcpfake.Billing) []string {
	t.Helper()
	return strings.Fields(strings.TrimPrefix(pickerEnableLine(t, f), billing.GcloudBin+" "))
}

// pickerEnables is the enables among what the wizard ran: the fallback's own
// list call is a command too, and "nothing was enabled" is about the one that
// turns an API on.
func pickerEnables(ran *[][]string) [][]string {
	var out [][]string
	for _, args := range *ran {
		if len(args) > 0 && args[0] == "services" {
			out = append(out, args)
		}
	}
	return out
}

// TestRefusalWhenTheQuotaProjectIsAnotherProject: D3's second case, and the
// red step of W4.4. The credentials' quota project is not the project this run
// sets up, so the API being off there is not this run's to fix: it refuses —
// naming the quota project, the exact line to run there and who to ask — and
// enables nothing anywhere. An API turned on on a project none of the run's
// answers named is exactly the surprise F8's refusals exist to prevent, and the
// operator still gets the fallback (W4.2) or today's guided line (F6).
func TestRefusalWhenTheQuotaProjectIsAnotherProject(t *testing.T) {
	f := gcpfake.NewBilling(t)
	su := pickerDisabledOn(t, f, "projects/"+pickerQuotaOther)
	// The run can read the number of the project it is setting up, and it is not
	// the one the API named: it knows the two differ, and says so.
	pickerProjectNumber(t, pickerNumber)
	r, out := pickerRun(t, true, pickerAnswers(""), nil)
	ran := pickerGcloudRunner(t, f)
	if err := r.gatherInputs(t.Context()); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	line := pickerEnableLine(t, f)
	if !strings.Contains(out.String(), line) {
		t.Errorf("the refusal does not carry the exact line %q:\n%s", line, out)
	}
	if !strings.Contains(out.String(), pickerQuotaOther) {
		t.Errorf("the refusal does not name the quota project %q:\n%s", pickerQuotaOther, out)
	}
	if !strings.Contains(strings.ToLower(out.String()), "ask an owner") {
		t.Errorf("the refusal does not say who to ask:\n%s", out)
	}
	// The two were told apart as numbers (Google names the quota project by
	// number, and proj-1234 is the ID): the refusal may say the quota project is
	// not this run's only because it read the number it is compared against.
	if !strings.Contains(out.String(), "is not the project this run is setting up") {
		t.Errorf("the refusal does not say the quota project is another one:\n%s", out)
	}
	if strings.Contains(out.String(), "CONFIRM") {
		t.Errorf("an API on another project was offered for enabling:\n%s", out)
	}
	if len(pickerEnables(ran)) != 0 || len(su.Enables()) != 0 {
		t.Errorf("the refusal enabled something: gcloud %v, Service Usage %v", pickerEnables(ran), su.Enables())
	}
	if su.Enabled(pickerBillingAPI) {
		t.Errorf("%s is enabled in the quota project after a refusal", pickerBillingAPI)
	}
	if r.o.linkBilling != "" {
		t.Errorf("the refusal recorded an account: %q", r.o.linkBilling)
	}
}

// TestEnableOfferedOnlyWhenTheQuotaProjectIsTheProject: D3's first case. The
// API is off on the project this run is setting up, which is the one project
// the offer may name: the wizard asks, in one typed confirmation naming the
// project and the API, and only that answer turns the API on. Where the quota
// project is another one there is no offer at all (the refusal above).
func TestEnableOfferedOnlyWhenTheQuotaProjectIsTheProject(t *testing.T) {
	t.Run("the project being set up", func(t *testing.T) {
		f := gcpfake.NewBilling(t)
		pickerDisabledOnThisProject(t, f)
		r, out := pickerRun(t, true, pickerAnswers("proj-1234"), nil)
		ran := pickerGcloudRunner(t, f)
		if err := r.gatherInputs(t.Context()); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		if !strings.Contains(out.String(), "CONFIRM") {
			t.Fatalf("the API being off on the project being set up was not offered:\n%s", out)
		}
		for _, want := range []string{pickerBillingAPI, "proj-1234"} {
			if !strings.Contains(out.String(), want) {
				t.Errorf("the offer does not name %q:\n%s", want, out)
			}
		}
		// The two spellings of the project are what this subtest is about: the
		// line internal/billing carries names it the way Google's answer did — by
		// number — and the run enables it under the ID the operator typed and the
		// banners print, the one spelling the run has validated (infra.ValidProjectID
		// is what billingEnableArgs rests on). So the fixture is asserted first,
		// and then the argv the wizard ran, exactly.
		if line := pickerEnableLine(t, f); !strings.Contains(line, strconv.FormatUint(pickerNumber, 10)) {
			t.Fatalf("this is not the state the subtest is about: internal/billing's line %q does not name the project by number", line)
		}
		want := []string{"services", "enable", pickerBillingAPI, "--project", "proj-1234"}
		if got := pickerEnables(ran); len(got) != 1 || !reflect.DeepEqual(got[0], want) {
			t.Errorf("the enable the wizard ran: %v, want %v (the API and the project it named)", got, want)
		}
	})

	t.Run("the project named by its ID", func(t *testing.T) {
		// The consumer is Google's to spell, and Google spells it by number
		// (above); internal/infra reads the same field as this project's too when
		// it is the ID, and this is where that reading is kept: an answer that
		// names the project being set up is the project being set up, whichever
		// of the two spellings it used. Nothing here stubs the number, so an
		// implementation that compares numbers alone fails this subtest.
		f := gcpfake.NewBilling(t)
		pickerDisabledOn(t, f, "projects/proj-1234")
		r, out := pickerRun(t, true, pickerAnswers("proj-1234"), nil)
		ran := pickerGcloudRunner(t, f)
		if err := r.gatherInputs(t.Context()); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		if !strings.Contains(out.String(), "CONFIRM") {
			t.Fatalf("an answer naming the project by its ID was not read as this project:\n%s", out)
		}
		// Here the two spellings coincide, so the wizard's argv is pinned against
		// internal/billing's own line: a run that invented a command, or ran it
		// on another project, fails.
		want, got := pickerEnableArgv(t, f), pickerEnables(ran)
		if len(got) != 1 || !reflect.DeepEqual(got[0], want) {
			t.Errorf("the enable the wizard ran: %v, want %v (the line internal/billing carries)", got, want)
		}
	})

	t.Run("another project", func(t *testing.T) {
		f := gcpfake.NewBilling(t)
		pickerDisabledOn(t, f, "projects/"+pickerQuotaOther)
		pickerProjectNumber(t, pickerNumber)
		r, out := pickerRun(t, true, pickerAnswers("proj-1234"), nil)
		ran := pickerGcloudRunner(t, f)
		if err := r.gatherInputs(t.Context()); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		if strings.Contains(out.String(), "CONFIRM") || len(pickerEnables(ran)) != 0 {
			t.Errorf("the offer was made for another project's API (ran %v):\n%s", pickerEnables(ran), out)
		}
	})
}

// TestTheEnableIsFollowedByTheListItMadeReadable: the enable a typed answer runs
// is not there for its own sake — it is what makes the account list readable —
// so the run asks the API once more, and the accounts that answer reach the
// question. The operator who typed the project's ID gets the list the enable
// made available rather than the guided line, and the enable the wizard ran is
// the one the Service Usage fake records: this pins the second read, and that it
// is a read of something the enable changed.
func TestTheEnableIsFollowedByTheListItMadeReadable(t *testing.T) {
	f := gcpfake.NewBilling(t)
	acct := pickerAccountID(t, "after-enable")
	f.AddAccountNamed(acct, "the operator's own account", true)
	su := pickerDisabledOnThisProject(t, f)
	r, out := pickerRun(t, true, pickerAnswers("proj-1234\n1"), nil)
	// The typed answer first, then the question the second read's list is
	// answered at: one account, so it is the default Enter takes, and "1" is
	// typed here to say which reading is which.
	ran := pickerGcloudEnabler(t, f, su)
	if err := r.gatherInputs(t.Context()); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if got := pickerEnables(ran); len(got) != 1 {
		t.Fatalf("the API was not enabled: %v\n%s", got, out)
	}
	if !su.Enabled(pickerBillingAPI) {
		t.Errorf("the enable the wizard ran did not reach the Service Usage fake (enables %v)", su.Enables())
	}
	// Read before the helper below, which asks internal/billing for the enable
	// line (one more read of the same fake): this counts what the run asked for.
	// Twice is the whole point — the read that found the API off, and the read
	// the enable made answer.
	asked := billingListCalls(f)
	if asked != 2 {
		t.Errorf("the account list was asked for %d time(s) after an enable, want twice", asked)
	}
	if r.o.linkBilling != acct {
		t.Errorf("the account the second read listed did not reach the question: linkBilling %q, want %q\n%s", r.o.linkBilling, acct, out)
	}
	if !strings.Contains(out.String(), acct) {
		t.Errorf("the account the enable made answer is not offered:\n%s", out)
	}
}

// TestRefusalWhenTheProjectsNumberCannotBeRead: D3's third reading, and the one
// the number comparison makes out of the create case. The API is off on a quota
// project named by number, and the number of the project this run is setting up
// cannot be read — it does not exist yet, because the run is creating it
// (friction log #4) — so the run cannot tell the two apart. It refuses: nothing
// is offered, nothing is enabled anywhere, and the operator gets the line and who
// to ask. What it must not do is offer the enable on a project it has not
// identified, and what it must not say either is that the quota project is
// another one: it has not established that.
func TestRefusalWhenTheProjectsNumberCannotBeRead(t *testing.T) {
	f := gcpfake.NewBilling(t)
	// The consumer is the number of proj-1234 itself, and the run still cannot
	// read that number: this is the state a create run is in, and the refusal is
	// what failing closed looks like.
	su := pickerDisabledOn(t, f, "projects/"+strconv.FormatUint(pickerNumber, 10))
	r, out := pickerRun(t, true, pickerAnswers("proj-1234"), nil)
	ran := pickerGcloudRunner(t, f)
	if err := r.gatherInputs(t.Context()); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if strings.Contains(out.String(), "CONFIRM") {
		t.Errorf("an enable was offered for a project the run could not identify:\n%s", out)
	}
	if len(pickerEnables(ran)) != 0 || len(su.Enables()) != 0 || su.Enabled(pickerBillingAPI) {
		t.Errorf("the run enabled something it could not name: gcloud %v, Service Usage %v, enabled %v",
			pickerEnables(ran), su.Enables(), su.Enabled(pickerBillingAPI))
	}
	if !strings.Contains(out.String(), "could not read the number") {
		t.Errorf("the refusal does not say what it could not read:\n%s", out)
	}
	if strings.Contains(out.String(), "is not the project this run is setting up") {
		t.Errorf("the refusal claims the two projects differ, which it has not established:\n%s", out)
	}
	if !strings.Contains(strings.ToLower(out.String()), "ask an owner") {
		t.Errorf("the refusal does not say who to ask:\n%s", out)
	}
	// Read before the line below, which asks internal/billing for the enable line
	// itself (one more read of the same fake).
	asked := billingListCalls(f)
	if !strings.Contains(out.String(), pickerEnableLine(t, f)) {
		t.Errorf("the refusal left no line to run instead:\n%s", out)
	}
	if asked != 1 {
		t.Errorf("the run asked for the account list %d time(s), want once: nothing was enabled, so there is nothing new to read", asked)
	}
}

// TestEnablingIsTheRunsOwnConfirmationAndNothingStandsInForIt: the offer is one
// of the run's own confirmations, like the project stage's banners — a person
// at the terminal reads the note naming the project and the API and the enable
// runs, with nothing typed for it (T7, docs/no-prompt-policy) — and no flag
// carries it: a run that carries its own answer asked for no question, so it is
// not offered the enable at all (asksBilling), and nothing about a project
// changes there.
func TestEnablingIsTheRunsOwnConfirmationAndNothingStandsInForIt(t *testing.T) {
	t.Run("a person at the terminal", func(t *testing.T) {
		// The line on stdin is what a person might type out of habit: nothing
		// of it reaches the offer, which enables the API whatever it says.
		for _, answer := range []string{"", "yes", "proj-12345"} {
			f := gcpfake.NewBilling(t)
			pickerDisabledOnThisProject(t, f)
			r, out := pickerRun(t, true, pickerAnswers(answer), nil)
			ran := pickerGcloudRunner(t, f)
			if err := r.gatherInputs(t.Context()); err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			if !strings.Contains(out.String(), "CONFIRM") {
				t.Errorf("the answer %q was not shown the note the enable is confirmed under:\n%s", answer, out)
			}
			if got := pickerEnables(ran); len(got) != 1 {
				t.Errorf("the answer %q enabled the API %d time(s), want once with nothing typed: %v\n%s", answer, len(got), got, out)
			}
		}
	})

	t.Run("a run that carries its own answer", func(t *testing.T) {
		f := gcpfake.NewBilling(t)
		pickerDisabledOnThisProject(t, f)
		o := &initOptions{yes: true, createProject: true, name: "aurora",
			cloud: cloudOptions{gcpProject: "proj-1234", region: defaultRegion}, rigor: string(rigor.Pro)}
		r, out := pickerRun(t, true, "", o)
		ran := pickerGcloudRunner(t, f)
		if err := r.gatherInputs(t.Context()); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		if rest := strings.TrimSpace(withoutPlacement(out.String())); rest != "" {
			t.Errorf("a run that carries its own answer wants no question asked, and the wizard asked one:\n%s", rest)
		}
		if len(pickerEnables(ran)) != 0 {
			t.Errorf("a run that carries its own answer enabled the API: %v", pickerEnables(ran))
		}
	})
}

// TestNothingIsEnabledWithoutAnAnswer: the enable is the run's own command, so
// what it does not have is a way to be half-run. A gcloud that is not on PATH —
// or an enable that fails — leaves the project exactly as it was, with the line
// to run by hand in front of the operator, and the API's state is not asked for
// a second time: no answer changed it.
func TestNothingIsEnabledWithoutAnAnswer(t *testing.T) {
	t.Run("gcloud is not on PATH", func(t *testing.T) {
		f := gcpfake.NewBilling(t)
		pickerDisabledOnThisProject(t, f)
		r, out := pickerRun(t, true, pickerAnswers("proj-1234"), nil)
		ran := &[][]string{}
		old := billingSources
		billingSources = billing.Options{
			Credentials: billing.Credentials{Endpoint: f.URL, NoAuth: true},
			Gcloud: billing.Gcloud{
				LookPath: func(string) (string, error) { return "", fs.ErrNotExist },
				Run: func(_ context.Context, args ...string) ([]byte, error) {
					*ran = append(*ran, append([]string{}, args...))
					return nil, nil
				},
			},
		}
		t.Cleanup(func() { billingSources = old })
		if err := r.gatherInputs(t.Context()); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		if len(*ran) != 0 {
			t.Errorf("a run without gcloud ran %v", *ran)
		}
		if len(pickerEnables(ran)) != 0 {
			t.Errorf("a run without gcloud enabled the API: %v", pickerEnables(ran))
		}
		if !strings.Contains(out.String(), pickerEnableLine(t, f)) {
			t.Errorf("the run without gcloud left no line to run instead:\n%s", out)
		}
	})

	t.Run("the enable fails", func(t *testing.T) {
		f := gcpfake.NewBilling(t)
		pickerDisabledOnThisProject(t, f)
		r, out := pickerRun(t, true, pickerAnswers("proj-1234"), nil)
		old := billingSources
		billingSources = billing.Options{
			Credentials: billing.Credentials{Endpoint: f.URL, NoAuth: true},
			Gcloud: billing.Gcloud{
				LookPath: func(file string) (string, error) { return "/usr/bin/" + file, nil },
				Run: func(ctx context.Context, args ...string) ([]byte, error) {
					if d, ok := ctx.Deadline(); args[0] == "services" && (!ok || time.Until(d) < 2*time.Minute) {
						t.Errorf("the enable's deadline is %v, set %v: a slow enable would be killed", time.Until(d), ok)
					}
					return nil, errors.New("gcloud: PERMISSION_DENIED")
				},
			},
		}
		t.Cleanup(func() { billingSources = old })
		if err := r.gatherInputs(t.Context()); err != nil {
			t.Fatalf("a failed enable ended the run: %v\n%s", err, out)
		}
		if !strings.Contains(out.String(), "PERMISSION_DENIED") {
			t.Errorf("the failed enable is not reported:\n%s", out)
		}
		// The enable did not answer, so the API's state is unknown: the list is
		// asked for once (the read that found the API off), and the operator
		// keeps the line to run by hand rather than a second read of the same
		// answer.
		if n := billingListCalls(f); n != 1 {
			t.Errorf("the account list was asked for %d time(s) after a failed enable, want once", n)
		}
	})
}

// TestThePickerStillWorksWithNoAPI: the API being off is not the run failing.
// Where the fallback answers (W4.2), the question lists the accounts it gives
// and the picker works — nothing is offered for enabling, because nothing needs
// it — and the API's state is the state it was.
func TestThePickerStillWorksWithNoAPI(t *testing.T) {
	f := gcpfake.NewBilling(t)
	su := pickerDisabledOnThisProject(t, f)
	acct := pickerAccountID(t, "gcloud")
	r, out := pickerRun(t, true, pickerAnswers("1"), nil)
	old := billingSources
	billingSources = billing.Options{
		Credentials: billing.Credentials{Endpoint: f.URL, NoAuth: true},
		Gcloud: billing.Gcloud{
			LookPath: func(file string) (string, error) { return "/usr/bin/" + file, nil },
			Run: func(context.Context, ...string) ([]byte, error) {
				return []byte(fmt.Sprintf("%-22s%-34s%-7s%s\n%-22s%-34s%-7s%s\n",
					"ACCOUNT_ID", "NAME", "OPEN", "MASTER_ACCOUNT_ID",
					acct, "own account", "True", "")), nil
			},
		},
	}
	t.Cleanup(func() { billingSources = old })
	if err := r.gatherInputs(t.Context()); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if r.o.linkBilling != acct {
		t.Errorf("the picked account: %q, want the one gcloud listed (%q)\n%s", r.o.linkBilling, acct, out)
	}
	if !strings.Contains(out.String(), billing.SourceGcloud.String()) {
		t.Errorf("the question does not say gcloud answered:\n%s", out)
	}
	if strings.Contains(out.String(), "CONFIRM") {
		t.Errorf("an API the fallback made unnecessary was offered for enabling:\n%s", out)
	}
	if len(su.Enables()) != 0 || su.Enabled(pickerBillingAPI) {
		t.Errorf("the API's state changed: enables %v, enabled %v", su.Enables(), su.Enabled(pickerBillingAPI))
	}
}

// TestThePickerAndTheStagePrintTheSameGuidedLine: the line the question leaves
// when it cannot offer an account is the line the project stage prints as the
// user's to do — one line, in one place (W4.2's billing.Guided), so a
// rewording cannot leave the two disagreeing.
func TestThePickerAndTheStagePrintTheSameGuidedLine(t *testing.T) {
	e := &initEngine{r: &initRun{o: &initOptions{cloud: cloudOptions{gcpProject: "proj-1234"}}, w: &strings.Builder{},
		in: bufio.NewReader(strings.NewReader("")), cmd: NewRootCmd()}}
	if got, want := newProjectStage(e).guided(), billing.Guided("proj-1234"); got != want {
		t.Errorf("the stage's guided line is %q, and the question leaves %q: they are one line", got, want)
	}
}
