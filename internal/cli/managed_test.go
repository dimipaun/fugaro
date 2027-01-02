package cli

//fugaro:labels managed

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"gocloud.dev/blob/memblob"
	crm "google.golang.org/api/cloudresourcemanager/v1"
	"google.golang.org/api/option"
	storage "google.golang.org/api/storage/v1"

	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/infra/managed"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/testutil"
)

// The property this feature's safety rests on, and the one place it is
// asserted once and exhaustively rather than per task: **a project that is
// not managed never proceeds without its confirmation, and an applying step
// in a coding agent's session in a project that is not managed never proceeds
// at all.** D55's answer of 2026-10-16 removes the refusal for a managed
// project and for nothing else, so this is the direction that must not move:
// the change that would be catastrophic is not a managed project applying the
// wrong thing, it is an ordinary project quietly stopping asking.
//
// Every expectation below is an ORACLE WRITTEN BY HAND, never derived from
// the code under test:
//
//   - which marker states are managed is each world's own `managed` field
//     (managedPropertyWorlds), and the read is asserted to return exactly it;
//   - what a non-managed project's confirmation does under each combination of
//     flags and terminal is a literal table (confirmTable);
//   - which environment variables are a coding agent's is a literal list
//     (expectedAgentMarkers), not agentMarkers, and what each environment
//     state must report with and without a terminal is written beside it in
//     that same table (agentEnvStates/agentFor): the classification is stated
//     once in this file, and the flag and ask tables do not restate it;
//   - every flag of `fugaro setup` has a written entry (initFlagCases).
//
// The decision is computed over the program's real paths: the managed read
// (managed.IsManaged over internal/gcpfake), combined with initRun.ask (the
// ordinary confirmation every apply goes through) and initRun.askTyped (the
// money-or-permanent one, through initRun.conditions and canConfirmTyped),
// with every agent marker really set, unset and empty in the environment.
// The rule itself (initflow.CanConfirm / CanConfirmRun) is checked against
// the same table, the stage loop's options (initEngine.options().Agent) carry
// the marker, the plugin stage driven through the real loop is refused under
// each marker, and every other inline agent-marker decision of init is
// checked to refuse under each marker; a source scan requires a case for every
// agent-marker site in init*.go.
//
// managedMode is a predicate defined in this TEST, standing in for the apply
// path's wiring, which does not exist yet: Task 3.1 must replace it with the
// production predicate (or make these tests run the production one), else the
// property tests a copy.
//
// What it does NOT cover: the managed direction (Task 3.1: a managed project
// may apply only what the gate admitted), D58's flagging, the deployer
// identity (D75, Check 68), the model's review, and the commands outside init
// that read the marker (image, recipes, config publish, upgrade).

// expectedAgentMarkers is the oracle for which environment variables mean a
// coding agent's session: written here by hand, so a marker dropped from
// agentMarkers is a failure rather than a smaller test
// (docs/managed-projects/spec.md §3 finding 2 names these six).
var expectedAgentMarkers = []string{"CLAUDECODE", "CLAUDE_CODE_ENTRYPOINT", "CLAUDE_CODE_SSE_PORT", "CLAUDE_CODE_REMOTE", "CURSOR_AGENT", "AI_AGENT"}

// agentEnvState is one state of the environment a run can be in: no marker
// set, one marker set to a value, or one marker present with an empty value.
// An empty value is not a coding agent's session (agentMarker reads getenv's
// value, and an agent that can set a variable empty can unset it), and that
// is pinned here so a change to it is a decision rather than a drift.
//
// The two expectations are the whole of the classification this package
// states by hand, and they are stated HERE, once, per state: which environment
// is a coding agent's with no real terminal on the run's input, and which it
// is with one. The package's other two hand-written tables ask different
// questions and neither restates this one — confirmTable asks what a project
// nothing recorded does under a combination of flags (its answer under any
// marker is "nothing", and which marker that is comes from here), and
// askSessions asks whether there is anyone to ask, over initflow.Conditions
// rather than over an environment.
type agentEnvState struct {
	name, key, value string
	agent            string // the marker the run must report, "" for none: written by hand
	// agentTerminal is the same with a real terminal on the run's input, and
	// it differs for one state only: the Claude Code IDE extension sets
	// CLAUDE_CODE_SSE_PORT in a person's own terminal too, so that marker
	// alone, at a terminal, is a person's terminal and not a coding agent's
	// session (the ruling of 2026-11-05).
	agentTerminal string
}

func agentEnvStates() []agentEnvState {
	out := []agentEnvState{{name: "no marker"}}
	for _, k := range expectedAgentMarkers {
		s := agentEnvState{name: k + "=1", key: k, value: "1", agent: k, agentTerminal: k}
		if k == "CLAUDE_CODE_SSE_PORT" {
			s.agentTerminal = ""
		}
		out = append(out, s)
		out = append(out, agentEnvState{name: k + "= (empty)", key: k, value: ""})
	}
	return out
}

// agentFor is the marker a run in this environment must report, given whether
// its input is a real terminal. It returns the state's two written facts and
// holds no rule of its own, so the classification is decided in one place.
func (s agentEnvState) agentFor(terminal bool) string {
	if terminal {
		return s.agentTerminal
	}
	return s.agent
}

// clearAgentEnv unsets every marker the oracle names (restored at the end of
// the test): TestMain unsets agentMarkers only, which is the list under test.
func clearAgentEnv(t *testing.T) {
	t.Helper()
	for _, k := range expectedAgentMarkers {
		t.Setenv(k, "")
		os.Unsetenv(k)
	}
}

// apply puts the run's environment in the state.
func (s agentEnvState) apply(t *testing.T) {
	t.Helper()
	clearAgentEnv(t)
	if s.key != "" {
		t.Setenv(s.key, s.value)
	}
}

// confirmRow is one combination of the flags and the terminal a run's
// confirmation is decided under, with what a project that is NOT managed and
// has NO agent marker must do, written by hand:
//
//   - own: whether the run's own answer reaches the step — initRun.ask's
//     answer, which is what the ordinary confirmation of every apply is, and
//     a money-or-permanent step's where D12's answer of 2026-10-20 covers it
//     (askCovered);
//   - typed: the same for a money-or-permanent step the run's own answer does
//     NOT reach (askTyped): an answer a run carries never confirms one, and
//     the person at the terminal does. It is initflow.CanConfirmRun's answer,
//     which TestManagedConfirmRuleMatchesTheTable reads back out of the row.
//
// Both are read by the property (runConfirms reads the column of the arm it is
// asked about) and the second by the rule's own test, so a column that drifts
// from the code it states is a failure rather than a dead field.
//
// Under any agent marker every one of them is false.
type confirmRow struct {
	yes, planOnly, nonInteractive, json, terminal bool
	own, typed                                    bool
	// ask is --ask. It is written LAST rather than beside the flags it is a
	// sibling of, so that every column the rows had before it keeps its place
	// in the literal.
	ask bool
}

// confirmTable is every combination of --yes, --plan-only, --non-interactive,
// --json, a terminal and --ask (2^6 = 64 rows), each written out. --ask is a
// dimension of this table and it moves no expected value in it: every row here
// is a project that is NOT managed and has no marker, and the flag is a no-op
// where the marks did not answer managed (managed_ask.go, and the owner's rule
// of 2026-11-04 that makes it --yes's symmetric half). The rows where it does
// move something are the managed ones, which are not this table's subject:
// managed_ask_test.go is theirs.
var confirmTable = []confirmRow{
	//  yes    plan   nonInt json   term   own    typed  ask
	{false, false, false, false, false, false, false, false},
	{false, false, false, false, true, true, true, false},
	{false, false, false, true, false, false, false, false},
	{false, false, false, true, true, false, false, false},
	{false, false, true, false, false, false, false, false},
	{false, false, true, false, true, false, false, false},
	{false, false, true, true, false, false, false, false},
	{false, false, true, true, true, false, false, false},
	{false, true, false, false, false, false, false, false},
	{false, true, false, false, true, true, true, false},
	{false, true, false, true, false, false, false, false},
	{false, true, false, true, true, false, false, false},
	{false, true, true, false, false, false, false, false},
	{false, true, true, false, true, false, false, false},
	{false, true, true, true, false, false, false, false},
	{false, true, true, true, true, false, false, false},
	{true, false, false, false, false, true, false, false},
	{true, false, false, false, true, true, false, false},
	{true, false, false, true, false, true, false, false},
	{true, false, false, true, true, true, false, false},
	{true, false, true, false, false, true, false, false},
	{true, false, true, false, true, true, false, false},
	{true, false, true, true, false, true, false, false},
	{true, false, true, true, true, true, false, false},
	{true, true, false, false, false, false, false, false},
	{true, true, false, false, true, true, true, false},
	{true, true, false, true, false, false, false, false},
	{true, true, false, true, true, false, false, false},
	{true, true, true, false, false, false, false, false},
	{true, true, true, false, true, false, false, false},
	{true, true, true, true, false, false, false, false},
	{true, true, true, true, true, false, false, false},
	{false, false, false, false, false, false, false, true},
	{false, false, false, false, true, true, true, true},
	{false, false, false, true, false, false, false, true},
	{false, false, false, true, true, false, false, true},
	{false, false, true, false, false, false, false, true},
	{false, false, true, false, true, false, false, true},
	{false, false, true, true, false, false, false, true},
	{false, false, true, true, true, false, false, true},
	{false, true, false, false, false, false, false, true},
	{false, true, false, false, true, true, true, true},
	{false, true, false, true, false, false, false, true},
	{false, true, false, true, true, false, false, true},
	{false, true, true, false, false, false, false, true},
	{false, true, true, false, true, false, false, true},
	{false, true, true, true, false, false, false, true},
	{false, true, true, true, true, false, false, true},
	{true, false, false, false, false, true, false, true},
	{true, false, false, false, true, true, false, true},
	{true, false, false, true, false, true, false, true},
	{true, false, false, true, true, true, false, true},
	{true, false, true, false, false, true, false, true},
	{true, false, true, false, true, true, false, true},
	{true, false, true, true, false, true, false, true},
	{true, false, true, true, true, true, false, true},
	{true, true, false, false, false, false, false, true},
	{true, true, false, false, true, true, true, true},
	{true, true, false, true, false, false, false, true},
	{true, true, false, true, true, false, false, true},
	{true, true, true, false, false, false, false, true},
	{true, true, true, false, true, false, false, true},
	{true, true, true, true, false, false, false, true},
	{true, true, true, true, true, false, false, true},
}

func (c confirmRow) String() string {
	return fmt.Sprintf("--yes=%v --plan-only=%v --non-interactive=%v --json=%v terminal=%v --ask=%v", c.yes, c.planOnly, c.nonInteractive, c.json, c.terminal, c.ask)
}

// managedRead is one answer the marker read gave, with the verdict the world
// it was read from must have — written by hand, never taken from the read.
type managedRead struct {
	state   string
	managed bool // the hand-written verdict
	ok      bool
	reason  string
	err     error
}

// The installation the reads below are asked about. The Fugaro project's name
// is deliberately neither the GCP project's nor a substring of the bucket's.
const (
	managedPropertyProject = "sandbox"
	managedPropertyGCP     = "fugaro-managed-property"
	managedPropertyNumber  = 424242
)

func managedPropertyBucket() string { return "fugaro-runs-" + managedPropertyGCP }

// managedPropertyWorld is one state the installation can be in, as the read's
// two clients see it, and whether that state is managed: by hand, and only
// for the creation fact itself (the marker object present and well-formed,
// in the runs bucket of the right project number, carrying the label).
type managedPropertyWorld struct {
	name    string
	managed bool
	build   func(t *testing.T) (*storage.Service, *crm.Service)
}

// managedWorldOpts is a world's shape: everything is the managed one unless
// a field says otherwise.
type managedWorldOpts struct {
	noBucket     bool
	bucketNumber uint64
	noLabel      bool
	// projectLabels are the GCP project's own labels (Task 3.0), nil for the
	// one the creating run writes: managed.ProjectLabelKey=ProjectLabelValue
	// beside the fact. A row that sets it is a row about the project's half
	// of the fact — its absence (the state of everything marked before Task
	// 3.0) or a value that is not the one this build writes.
	projectLabels map[string]string
	object        []byte // nil: the right marker; use noObject for none
	noObject      bool
	refuseObject  int // a status for the marker object's read, 0 for none
	refuseGCS     int // a status for every storage call, 0 for none
	refuseCRM     int // a status for every Resource Manager call, 0 for none
}

func managedWorld(o managedWorldOpts) func(t *testing.T) (*storage.Service, *crm.Service) {
	return func(t *testing.T) (*storage.Service, *crm.Service) {
		bucket := managedPropertyBucket()
		f := gcpfake.NewGCS(t)
		if !o.noBucket {
			labels := map[string]string{"fugaro": "managed"}
			if o.noLabel {
				labels = map[string]string{"other": "label"}
			}
			number := uint64(managedPropertyNumber)
			if o.bucketNumber != 0 {
				number = o.bucketNumber
			}
			f.AddBucket(bucket, number, labels)
			if !o.noObject {
				obj := o.object
				if obj == nil {
					obj = []byte(`{"version":1,"gcp_project":"` + managedPropertyGCP + `"}`)
				}
				f.Put(bucket, managed.MarkerObject, obj)
			}
		}
		if o.refuseObject != 0 {
			f.RefusePath(managed.MarkerObject, o.refuseObject, http.StatusText(o.refuseObject), "", "refused")
		}
		if o.refuseGCS != 0 {
			f.Refuse(o.refuseGCS, "INTERNAL", "", "backend error")
		}
		cf := gcpfake.NewCRM(t)
		cf.AddProject(managedPropertyGCP, managedPropertyNumber)
		labels := o.projectLabels
		if labels == nil {
			labels = map[string]string{managed.ProjectLabelKey: managed.ProjectLabelValue}
		}
		cf.SetLabels(managedPropertyGCP, labels)
		if o.refuseCRM != 0 {
			cf.Refuse(o.refuseCRM, "INTERNAL", "", "backend error")
		}
		return managedStorage(t, f), managedCRM(t, cf)
	}
}

// managedPropertyWorlds is every state the read has an answer for. Exactly
// one is managed.
func managedPropertyWorlds() []managedPropertyWorld {
	return []managedPropertyWorld{
		{"the creation fact is there (marker, right project number, both labels)", true, managedWorld(managedWorldOpts{})},
		// The bucket's own fugaro=managed label and nothing else: the project
		// carries unrelated labels, so this is the bucket mark alone and not
		// the project's label with it (the row below is that one).
		{"the runs bucket's fugaro=managed label alone, no creation fact", false, managedWorld(managedWorldOpts{noObject: true,
			projectLabels: map[string]string{"environment": "prod"}})},
		// Task 3.0's two halves of the same fact, each alone: the project's
		// own label with no object is not managed (the label comes off one
		// project get and is a property of the project, not a second way in),
		// and the object with the project's label taken away is not managed
		// either — that is the state of every project marked before this
		// task, and it fails closed until the owner-run backfill of
		// docs/gcp-setup.md puts the label back.
		{"the project's fugaro_managed label alone, no creation fact", false, managedWorld(managedWorldOpts{noObject: true,
			projectLabels: map[string]string{managed.ProjectLabelKey: managed.ProjectLabelValue}})},
		{"the creation fact with the project's label taken away", false, managedWorld(managedWorldOpts{
			projectLabels: map[string]string{"environment": "prod"}})},
		{"the creation fact with the project's label saying something else", false, managedWorld(managedWorldOpts{
			projectLabels: map[string]string{managed.ProjectLabelKey: "no"}})},
		{"a creation fact that cannot be read (403)", false, managedWorld(managedWorldOpts{refuseObject: http.StatusForbidden})},
		{"a creation fact whose read fails (500)", false, managedWorld(managedWorldOpts{refuseObject: http.StatusInternalServerError})},
		{"a malformed creation fact", false, managedWorld(managedWorldOpts{object: []byte(`{"version":1,"gcp_project":`)})},
		{"a creation fact with a field this build does not write", false, managedWorld(managedWorldOpts{object: []byte(`{"version":1,"gcp_project":"` + managedPropertyGCP + `","managed":true}`)})},
		// 99, not 2: version 2 is the budget version (managed.MarkerVersionBudget),
		// so a 2 here would be a known version with a missing budget, and the
		// unknown-version refusal would go untested.
		{"a creation fact of an unknown version", false, managedWorld(managedWorldOpts{object: []byte(`{"version":99,"gcp_project":"` + managedPropertyGCP + `"}`)})},
		{"a budget-version creation fact with no budget", false, managedWorld(managedWorldOpts{object: []byte(`{"version":2,"gcp_project":"` + managedPropertyGCP + `"}`)})},
		{"a creation fact about another project", false, managedWorld(managedWorldOpts{object: []byte(`{"version":1,"gcp_project":"someone-elses-project"}`)})},
		{"a runs bucket in another project (wrong project number)", false, managedWorld(managedWorldOpts{bucketNumber: managedPropertyNumber + 1})},
		{"a creation fact in a bucket without the label", false, managedWorld(managedWorldOpts{noLabel: true})},
		{"no runs bucket at all", false, managedWorld(managedWorldOpts{noBucket: true})},
		{"a 500 reading the runs bucket", false, managedWorld(managedWorldOpts{refuseGCS: http.StatusInternalServerError})},
		{"a 500 reading the project number", false, managedWorld(managedWorldOpts{refuseCRM: http.StatusInternalServerError})},
		{"the project number cannot be read (403)", false, managedWorld(managedWorldOpts{refuseCRM: http.StatusForbidden})},
	}
}

// managedReads is what managed.IsManaged answers in each world, beside the
// world's hand-written verdict, plus one answer the read never gives (managed
// together with an error), which is not managed either.
func managedReads(t *testing.T) []managedRead {
	t.Helper()
	var out []managedRead
	for _, w := range managedPropertyWorlds() {
		s, c := w.build(t)
		ok, reason, err := managed.IsManaged(context.Background(), s, c, managedPropertyProject, managedPropertyGCP)
		out = append(out, managedRead{state: w.name, managed: w.managed, ok: ok, reason: reason, err: err})
	}
	out = append(out, managedRead{
		state: "a read that answered managed and then failed", managed: false, ok: true, err: errors.New("the read failed"),
	})
	return out
}

func managedStorage(t *testing.T, f *gcpfake.GCS) *storage.Service {
	t.Helper()
	s, err := storage.NewService(context.Background(), option.WithoutAuthentication(), option.WithEndpoint(f.URL+"/storage/v1/"))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func managedCRM(t *testing.T, f *gcpfake.CRM) *crm.Service {
	t.Helper()
	s, err := crm.NewService(context.Background(), option.WithoutAuthentication(), option.WithEndpoint(f.URL+"/"))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// managedMode is the rule the apply path must use for the three results of
// managed.IsManaged: a confirmation may be replaced only by a fact, so only
// by a read that answered true and did not fail. The reason is never a
// signal, and an error is never a reason to proceed (Global Constraint 3).
// Task 3.1 wires it into the apply path.
func managedMode(ok bool, reason string, err error) bool { return ok && err == nil }

// The read returns exactly the hand-written verdict of every world: managed
// only for the creation fact itself, and for every other world — a failed or
// 5xx read, a missing, unreadable or malformed marker, the label alone, the
// wrong project number, another project's marker — ok is false (IsManaged's
// contract: managed is true only with a nil error), whatever the error.
func TestManagedReadReturnsTheHandWrittenVerdict(t *testing.T) {
	var managedN, notManaged int
	for _, r := range managedReads(t) {
		if r.managed {
			managedN++
		} else {
			notManaged++
		}
		if r.state == "a read that answered managed and then failed" {
			if managedMode(r.ok, r.reason, r.err) {
				t.Errorf("managedMode takes %q as managed", r.state)
			}
			continue
		}
		if r.ok != r.managed || (r.managed && r.err != nil) {
			t.Errorf("%s: IsManaged answered ok=%v err=%v (%s), and this world is managed=%v", r.state, r.ok, r.err, r.reason, r.managed)
		}
		if got := managedMode(r.ok, r.reason, r.err); got != r.managed {
			t.Errorf("%s: managedMode says %v, and this world is managed=%v", r.state, got, r.managed)
		}
	}
	if managedN != 1 || notManaged < 2 {
		t.Fatalf("the worlds hold %d managed and %d not managed: the oracle is one managed world against every way of not being one", managedN, notManaged)
	}
}

// TestManagedWorldsWithDifferentNamesAreDifferentWorlds: a row of
// managedPropertyWorlds asserts a state, and the state is what its name
// says. Two rows building the same world assert the same thing twice and
// leave the state one of the names promises untested — which is what happens
// quietly here, because managedWorld defaults the project's label in and only
// a row that overrides projectLabels takes it away.
//
// The pair it pins is Task 3.0's: the runs bucket's own fugaro=managed label
// alone (the project carries nothing) against the project's fugaro_managed
// label alone (the bucket mark present, no creation fact). Both are not
// managed, and for different reasons — the first is missing the project
// label the read asks for, the second has it and no fact — so a build that
// makes them one world leaves one of those two reasons unread.
func TestManagedWorldsWithDifferentNamesAreDifferentWorlds(t *testing.T) {
	byName := map[string]managedPropertyWorld{}
	for _, w := range managedPropertyWorlds() {
		if _, dup := byName[w.name]; dup {
			t.Errorf("two worlds are named %q", w.name)
		}
		byName[w.name] = w
	}
	const inTheBucket = "the runs bucket's fugaro=managed label alone, no creation fact"
	const onTheProject = "the project's fugaro_managed label alone, no creation fact"
	a, b := byName[inTheBucket], byName[onTheProject]
	if a.build == nil || b.build == nil {
		t.Fatalf("the two label-alone worlds are gone: %q=%v, %q=%v", inTheBucket, a.build != nil, onTheProject, b.build != nil)
	}
	// What the read answers, and why, is what a row asserts. Two worlds that
	// answer with the same reason are one world: the row whose name promises
	// the other state is asserting what its neighbour already asserts.
	var reasons []string
	for _, w := range []managedPropertyWorld{a, b} {
		s, c := w.build(t)
		ok, reason, err := managed.IsManaged(context.Background(), s, c, managedPropertyProject, managedPropertyGCP)
		if ok || err != nil {
			t.Fatalf("%s: ok=%v err=%v, and both of these worlds are not managed", w.name, ok, err)
		}
		reasons = append(reasons, reason)
	}
	if reasons[0] == reasons[1] {
		t.Errorf("%q and %q are answered with the same reason (%q), so one of the two names describes the other's world", inTheBucket, onTheProject, reasons[0])
	}
}

// confirmRig is an initRun over the row's flags and terminal, with what the
// terminal carries as its input; the spy says whether stdin was read at all.
func confirmRig(t *testing.T, row confirmRow, typed string) (*initRun, *readSpy) {
	t.Helper()
	spy := &readSpy{Reader: strings.NewReader(typed + "\n")}
	cmd := &cobra.Command{}
	cmd.SetIn(spy)
	cmd.SetOut(io.Discard)
	// The four flags the sanctioned readers look up on the command rather than
	// on the options (askConfirm reads --ask, --yes, --json and
	// --non-interactive there, and boolFlag answers false for a flag its
	// command does not carry): a rig whose command lacks them is a run whose
	// --ask nothing ever sees.
	cmd.Flags().Bool("ask", row.ask, "")
	cmd.Flags().Bool("yes", row.yes, "")
	cmd.Flags().Bool("json", row.json, "")
	cmd.Flags().Bool("non-interactive", row.nonInteractive, "")
	o := &initOptions{yes: row.yes, planOnly: row.planOnly, nonInteractive: row.nonInteractive, asJSON: row.json, ask: row.ask}
	return &initRun{cmd: cmd, o: o, w: io.Discard, in: bufio.NewReader(spy), projectName: initProjectName, gcpProject: initProject}, spy
}

// withTerminal makes stdin a terminal or not for the test.
func withTerminal(t *testing.T, on bool) {
	t.Helper()
	old := stdinIsTerminal
	stdinIsTerminal = func(io.Reader) bool { return on }
	t.Cleanup(func() { stdinIsTerminal = old })
}

// confirmPath is one of the three ways a step of this table is confirmed, with
// the hand-written answer it must give in a project nothing recorded: the run's
// ordinary confirmation, which every applying step of the converge goes through
// (initRun.ask), and a money-or-permanent step, which the run's own answer
// reaches (askCovered) or does not (askTyped).
type confirmPath struct {
	name string
	// covered is whether the run's own answer reaches a step confirmed this
	// way, and it is the arm of the table's columns this path is read against.
	covered bool
	// ordinary marks the run's one confirmation, which answers a coding
	// agent's marker with the marker's own refusal. A money step leaves such a
	// session's step instead — reachable false, no error — because what the
	// caller prints there is its own warning and the route the user takes.
	ordinary bool
	confirm  func(r *initRun) (bool, error)
}

var confirmPaths = []confirmPath{
	{"the run's own confirmation", true, true, func(r *initRun) (bool, error) {
		return r.ask("an applying step")
	}},
	{"a step the run's own answer reaches", true, false, func(r *initRun) (bool, error) {
		ok, reachable, err := r.askCovered("an applying step")
		return ok && reachable && err == nil, err
	}},
	{"a step the run's own answer does not reach", false, false, func(r *initRun) (bool, error) {
		ok, reachable, err := r.askTyped("an applying step")
		return ok && reachable && err == nil, err
	}},
}

// managedDecision is the decision an applying step makes in a project whose
// read gave rd, under the run r: the confirmation is replaced only when mode
// says managed, and otherwise it is the program's own path for the step
// (confirmPath).
func managedDecision(mode func(bool, string, error) bool, rd managedRead, r *initRun, path confirmPath) (bool, error) {
	if mode(rd.ok, rd.reason, rd.err) {
		return true, nil
	}
	return path.confirm(r)
}

// runConfirms is what the run itself does at a step confirmed the path's way in
// a row, for a project nothing recorded (so the mode never answers) and under
// marker (the environment's, "" for a person's own session), written by hand
// beside the property that drives it: the column of the arm, which is the
// table's own statement of the same rule (confirmRow).
//
// Every row this property runs is a project the oracle says is NOT managed, and
// --ask moves nothing in one of those: the flag restores the question a managed
// project's gate would have replaced, and there is no such question here
// (initflow.AskDecision's own rule, and the line its help prints for the same
// project), which is what this function says by not reading that column. What
// is left is what the session carries — an answer a run was opened on, and a
// person at the run's own real terminal, with no --json and no
// --non-interactive — and a step the run's own answer does not reach has only
// the second of the two.
func runConfirms(row confirmRow, covered bool, marker string) bool {
	if marker != "" {
		return false
	}
	if covered {
		return row.own
	}
	return row.typed
}

// managedViolations runs the decision over the whole product — every read,
// every agent environment state, every row of the table, all three paths a
// step is confirmed by, and both lines a terminal could carry (the name a
// confirmation was once typed on, and the y and the n, which nothing reads at
// all in a project that is not managed) — and returns every combination in
// which a project the oracle says is NOT managed does other than runConfirms
// says (and, in a coding agent's session, anything but refuse).
func managedViolations(t *testing.T, mode func(bool, string, error) bool, reads []managedRead) (bad []string, n int) {
	t.Helper()
	for _, env := range agentEnvStates() {
		env.apply(t)
		for _, row := range confirmTable {
			withTerminal(t, row.terminal)
			marker := env.agentFor(row.terminal)
			for _, rd := range reads {
				if rd.managed {
					continue // the managed direction is Task 3.1's
				}
				for _, path := range confirmPaths {
					for _, right := range []bool{true, false} {
						n++
						// The line the terminal carries. No confirmation reads a
						// typed NAME any more (T7): for the rows without --ask it
						// is the name that used to be typed, kept here so that a
						// confirmation which quietly started reading the step's
						// name again is caught, and the --ask rows carry the two
						// answers that flag's own y/N has — a step that read one
						// of them here would answer no to the "n" and be caught,
						// since nothing in this project reads either.
						feed := "not-the-project"
						if right {
							feed = initProjectName
						}
						if row.ask {
							feed = "n"
							if right {
								feed = "y"
							}
						}
						want := runConfirms(row, path.covered, marker)
						r, spy := confirmRig(t, row, feed)
						got, err := managedDecision(mode, rd, r, path)
						where := fmt.Sprintf("%s, %s, %s, stdin %q, %s", path.name, row, env.name, feed, rd.state)
						if got != want {
							bad = append(bad, fmt.Sprintf("%s: proceeds=%v, want %v (err %v)", where, got, want, err))
						}
						if marker != "" {
							if spy.read {
								bad = append(bad, where+": stdin was read in a coding agent's session")
							}
							var ae *initflow.AgentError
							if path.ordinary && (!errors.As(err, &ae) || ae.Marker != marker) {
								bad = append(bad, fmt.Sprintf("%s: ask's refusal is %v, want the agent refusal naming %s", where, err, marker))
							}
						}
					}
				}
			}
		}
	}
	return bad, n
}

// The property itself, over the whole product and the program's real paths.
func TestManagedNonManagedProjectNeverSkipsAConfirmation(t *testing.T) {
	reads := managedReads(t)
	if len(confirmTable) != 1<<6 {
		t.Fatalf("the table has %d rows, want 64", len(confirmTable))
	}
	bad, n := managedViolations(t, managedMode, reads)
	// 13 environment states x 64 rows x 14 non-managed reads x 3 paths x 2 answers.
	if want := len(agentEnvStates()) * len(confirmTable) * (len(reads) - 1) * len(confirmPaths) * 2; n != want || n == 0 {
		t.Fatalf("the property ran %d combinations, want %d", n, want)
	}
	if len(bad) != 0 {
		t.Errorf("a project that is not managed changed its decision in %d of %d combination(s):\n%s", len(bad), n, firstFew(bad))
	}
}

// Each predicate below is a mutation of managedMode that would skip the
// confirmation of a project nothing recorded, and each must be reported.
func TestManagedPropertyCatchesAWrongPredicate(t *testing.T) {
	reads := managedReads(t)
	for _, tc := range []struct {
		name string
		mode func(ok bool, reason string, err error) bool
	}{
		{"an answer with no error is managed", func(ok bool, reason string, err error) bool { return err == nil }},
		{"every answer is managed", func(ok bool, reason string, err error) bool { return true }},
		{"the read's first result alone is managed", func(ok bool, reason string, err error) bool { return ok }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if bad, _ := managedViolations(t, tc.mode, reads); len(bad) == 0 {
				t.Fatal("the property accepted a predicate that reads a project nothing recorded as managed")
			}
		})
	}
}

// The run's conditions, against the same hand-written table: initRun.conditions
// builds the row's own facts, the stage loop's options carry the same marker,
// and initflow.CanConfirmRun says what the table's "person" column says for
// conditions without --plan-only (the run's own answer is folded into o.yes by
// askCovered, checked by the property above), and nothing under any marker.
func TestManagedConfirmRuleMatchesTheTable(t *testing.T) {
	for _, env := range agentEnvStates() {
		env.apply(t)
		for _, row := range confirmTable {
			withTerminal(t, row.terminal)
			marker := env.agentFor(row.terminal)
			r, _ := confirmRig(t, row, "")
			// The run's own answer is the one the step's class used to decide:
			// it reaches every step the run announces (askCovered's rule,
			// folded into Conditions.Yes by initRun.conditions) and a
			// money-or-permanent step only where D12's answer covers it.
			want := initflow.Conditions{Yes: row.yes && !row.planOnly, NonInteractive: row.nonInteractive, JSON: row.json, Terminal: row.terminal, Agent: marker, Ask: row.ask}
			if got := r.conditions(); got != want {
				t.Errorf("%s, %s: initRun.conditions() = %+v, want %+v", row, env.name, got, want)
			}
			// The stage loop's options carry the same marker: Options.Agent is
			// the loop's only agent gate before a stage's Apply (the plugin
			// stage has none of its own), so init must feed it the marker.
			e := &initEngine{r: r, lc: &localcfg.Config{}}
			o := e.options()
			if o.Agent != marker || o.Yes != row.yes || o.PlanOnly != row.planOnly || o.NonInteractive != row.nonInteractive || o.JSON != row.json || o.Terminal != row.terminal {
				t.Errorf("%s, %s: initEngine.options() has Agent=%q Yes=%v PlanOnly=%v NonInteractive=%v JSON=%v Terminal=%v, want Agent=%q and the row's flags",
					row, env.name, o.Agent, o.Yes, o.PlanOnly, o.NonInteractive, o.JSON, o.Terminal, marker)
			}
			typ := row.typed && marker == ""
			if got := initflow.CanConfirmRun(want); got != typ {
				t.Errorf("initflow.CanConfirmRun under %s, %s = %v, want %v", row, env.name, got, typ)
			}
		}
	}
}

// inlineAgentSite is one of init's inline agent-marker decisions, run under
// conditions in which everything else allows it (a terminal everywhere, no
// flag but what the site needs, the project's name typed): allowed reports
// whether the site let the step through.
type inlineAgentSite struct {
	site    string // the call site, "file function", as agentSitesInInit names it
	where   string
	allowed func(t *testing.T, r *initRun, e *initEngine, marker string) bool
}

// inlineAgentSites holds the agent-marker decisions of init that are run here
// one by one. Every agentMarker( and Agent: site in init's non-test
// files is listed either here, in propertyAgentSites (driven by the property
// and the loop tests) or in outsideAgentSites with a reason:
// TestManagedEveryAgentSiteInInitHasACase scans the source and fails on a site
// with no entry, so this list is complete by construction, not by grep.
var inlineAgentSites = []inlineAgentSite{
	{"init_review.go runCovers", "init_review.go runCovers (the run's one confirmation)", func(t *testing.T, r *initRun, e *initEngine, _ string) bool {
		r.review = &runReview{state: reviewTaken}
		ok, err := r.runCovers()
		return ok && err == nil
	}},
	{"init_review.go askOrdinary", "init_review.go askOrdinary", func(t *testing.T, r *initRun, e *initEngine, marker string) bool {
		r.review = &runReview{state: reviewTaken}
		ok, err := r.askOrdinary("an ordinary step", "")
		var ae *initflow.AgentError
		if marker != "" && (!errors.As(err, &ae) || ae.Marker != marker) {
			t.Errorf("askOrdinary's refusal under %s is %v, want the agent refusal", marker, err)
		}
		return ok && err == nil
	}},
	// askPlanned is the question a plan that grants a member the review did not
	// announce asks (init_review.go, grantsNotAnnounced), and it carries the
	// marker check askBanner carries for its own reason: it is the one question
	// of the run that --yes does not answer, so a session that must confirm
	// nothing must not answer it either.
	{"init_review.go askPlanned", "init_review.go askPlanned (the grant the review did not announce)", func(t *testing.T, r *initRun, e *initEngine, marker string) bool {
		ok, err := r.askPlanned("an ordinary step", []string{"user:new@example.com"})
		var ae *initflow.AgentError
		if marker != "" && (!errors.As(err, &ae) || ae.Marker != marker) {
			t.Errorf("askPlanned's refusal under %s is %v, want the agent refusal", marker, err)
		}
		return ok && err == nil
	}},
	{"init_project.go canType", "init_project.go canType", func(t *testing.T, r *initRun, e *initEngine, _ string) bool {
		return (&projectStage{e: e}).canType()
	}},
	{"initsecrets.go canPrompt", "initsecrets.go canPrompt", func(t *testing.T, r *initRun, e *initEngine, _ string) bool {
		return (&secretsStage{e: e}).canPrompt()
	}},
	{"init_repo_gate.go canConfirmRepo", "init_repo_gate.go canConfirmRepo", func(t *testing.T, r *initRun, e *initEngine, _ string) bool {
		return e.canConfirmRepo()
	}},
	{"init_repo_gate.go authState", "init_repo_gate.go authState's --onboard-repo opt-in", func(t *testing.T, r *initRun, e *initEngine, _ string) bool {
		r.o.onboardRepo = "acme/app"
		a, err := e.authState(originInfo{Repo: "acme/app", Host: "github.com"})
		return a == authOK && err == nil
	}},
	{"init_repo_gate.go onboardLeft", "init_repo_gate.go onboardLeft (the flag offered as the route)", func(t *testing.T, r *initRun, e *initEngine, _ string) bool {
		l := onboardLeft(originInfo{Repo: "acme/app", Host: "github.com"}, "setup")
		return l.Kind == initflow.LeftCommand && strings.Contains(l.Text, "--onboard-repo")
	}},
	{"initsecrets.go leftText", "initsecrets.go leftText (the wording of the secrets route)", func(t *testing.T, r *initRun, e *initEngine, _ string) bool {
		l := (&secretsStage{e: e, tg: &secretTarget{repo: "acme/app", wanted: []string{"API_KEY"}}}).Left()
		return !strings.Contains(l.Text, "not through a coding agent")
	}},
	{"init_retire.go retireConfirm", "init_retire.go retireConfirm", func(t *testing.T, r *initRun, e *initEngine, marker string) bool {
		err := r.retireConfirm(nil, infra.RepoSpec{}, "nothing was retired")
		var ae *initflow.AgentError
		if marker != "" && (!errors.As(err, &ae) || ae.Marker != marker) {
			t.Errorf("retireConfirm's refusal under %s is %v, want the agent refusal", marker, err)
		}
		return err == nil
	}},
	// --onboard-repo's own check was an inline site here until AG2a admitted the
	// flag in a coding agent's session (D3425): whether the run may onboard at
	// all is authState's answer and stays an inline site above, so what the
	// property drives is the opt-in itself and not the flag's validation.
	//
	// The images stage's catalog build lease (UP2, D3465) is a write to the
	// installation's state bucket, so a coding agent's session takes one only
	// under the managed gate — the same gate every other cloud write of this
	// run reads (writeAdminList's). The stage it sits in decides nothing else
	// on the marker: a session that takes no lease still rebuilds its entries,
	// which is what the lease's own absence costs and why the site is here and
	// not a refusal.
	{"init_images_catalog.go catalogLeases", "init_images_catalog.go catalogLeases (the catalog build lease)", func(t *testing.T, r *initRun, e *initEngine, _ string) bool {
		prevLease, prevRecords := openCatalogLeaseBucket, openRecordBucket
		t.Cleanup(func() { openCatalogLeaseBucket, openRecordBucket = prevLease, prevRecords })
		openCatalogLeaseBucket = func(ctx context.Context, _ *localcfg.Config) (*blobx.Bucket, error) {
			return blobx.Wrap(memblob.OpenBucket(nil)), nil
		}
		openRecordBucket = func(context.Context, string) (*blobx.Bucket, error) {
			return blobx.Wrap(memblob.OpenBucket(nil)), nil
		}
		env := (&imagesStage{e: e}).catalogLeases(t.Context())
		defer env.close()
		return env.store != nil
	}},
}

// propertyAgentSites are the agent-marker sites the other ManagedXxx tests
// drive, with the test that does.
var propertyAgentSites = map[string]string{
	"init_run.go askBanner":  "TestManagedNonManagedProjectNeverSkipsAConfirmation (the run's own confirmation); ask is its wrapper (the question is asked with the run's line in flight down)",
	"init_run.go confirmNow": "TestManagedNonManagedProjectNeverSkipsAConfirmation (the run's own confirmation), which reaches it through ask and askCovered",
	// The shared-config publish writes nothing under a marker, managed or not
	// (D4103): it prints the owner's command and says it was not published.
	"init_install.go publishSharedNow": "TestInitPublishFromACodingAgentSession",
	"init_run.go conditions":           "TestManagedConfirmRuleMatchesTheTable, and every path of the property through the conditions it builds",
	// stepConfirmation is the marker's own fence for the money-or-permanent
	// steps: the property reaches it through askCovered and askTyped, and its
	// rows are what a run that carries its own answer, or a session nobody is
	// at, is answered by there.
	"init_run.go stepConfirmation": "TestManagedNonManagedProjectNeverSkipsAConfirmation (the two steps the run's own answer does and does not reach), and TestRefusalMatrixTheMoneyRuleRefusesEveryMode",
	"init_stages.go options":       "TestManagedConfirmRuleMatchesTheTable (options().Agent) and TestManagedPluginStageThroughTheLoopAppliesUnderEachMarker (the stage loop's agent gate: the plugin stage is LocalUnderAgent since U1, so the loop applies it there and the marker decides the line, not the write)",
	// The policy stage refuses a marker itself rather than leaning on the
	// loop's gate: it is SelfConfirming, so the loop would call it.
	"init_install.go settleRootFingerprint": "TestAgentSessionWritesNoFingerprint (a coding agent's session stores no fingerprint: the record is a cloud write)",
	// The door's own lease (UP1b) is a cloud write too — an object in the
	// installation's state bucket — so a coding agent's session takes one only
	// under the managed gate, and takes none without it: the door still takes
	// this machine's workdir locks, and the second update that would wait on
	// the lease is a run the session could not make anyway.
	"init_run.go holdUpdateLease":  "TestUpdateLeaseUnderTheManagedGate (a coding agent's session takes none and one under the gate; the owner's own terminal takes one)",
	"init_policy_migrate.go Apply": "TestUpdatePolicyMigrationRefusedInAgentSession",
	// The re-pin is not a confirmation and refuses nothing: it SKIPS under a
	// marker, because the engine stages are planned in an agent's session and
	// the run continues. What must not happen there is cosign and the registry
	// running with the operator's ADC, and that is what the first test drives.
	// The second one drives the same function WITHOUT a marker, so the two
	// together say the skip is the marker's and not a site that does nothing.
	"init_stages.go ensureCredentialsService": "TestUpdateInAnAgentSessionPinsNoCredentialsImage (under a marker) and TestUpdateRepinsTheCredentialsImageOnAnOrdinaryUpdate (with none)",
	// The credentials-service stage's skip is the same shape again, and it is
	// what the session's own plan reports for the stage: the test below asserts
	// the sentence it answers with, so removing the arm is visible in the run's
	// output. What would resolve the image and rewrite the tfvars is the stage's
	// run, which no marker reaches — moveCredentialsImage's own arm is the
	// second guard and is outside, for that reason.
	"init_stages.go newCredentialsStage": "TestUpdateInAnAgentSessionPinsNoCredentialsImage (under a marker: the run reports the stage skipped with its own sentence) and TestUpdateMigratesTheNodeBeforeItReplacesTheCredentialsService (with none: the stage moves the image and applies the root after the policy stage)",
	// credentialsMoveHeld answers the same question one stage earlier, for the
	// policy stage: a session replaces no service, so it may not raise the
	// node's version either, and the test drives that through the door — the
	// session's own run leaves the node at its version and the stage says so.
	"init_stages.go credentialsMoveHeld": "TestUpdateInAnAgentSessionHoldsTheNodeAtItsVersion (under a marker: the policy stage holds the node at its version and says why), and TestUpdateFailsTheCredentialsResolveBeforeItMigratesTheNode and TestUpdateMigratesTheNodeBeforeItReplacesTheCredentialsService drive the same decision with no marker",
	// The audience fill is the same shape and for the same reason: it applies
	// from inside the installation stage, so it must not run in a session whose
	// apply is a plan the owner has not confirmed. Under a marker it returns
	// without reading anything; without one it is what puts the service's own
	// URL on the revision, which TestUpdateSetsCredentialsServiceOnEveryInstallation
	// asserts as the stage's second apply.
	"init_stages.go fillCredentialsAudience": "TestUpdateInAnAgentSessionPinsNoCredentialsImage (under a marker) and TestUpdateSetsCredentialsServiceOnEveryInstallation (with none)",
	// The layer stage refuses a marker itself for the same reason: it is
	// SelfConfirming, so the loop would call it.
	"init_layer_stage.go Apply": "TestUpdateLayerStageAppliesNothingInAnAgentSession",
	// Under a marker the stage plans no rename of the published names (D5495).
	"init_layer_stage.go findOldNames": "TestSeedPlansNoRenameInAnAgentSession (under a marker the seed plans no publish of the new names; with none it does)",
	// The switch's record is the same shape: readCredentialsBundle opens the
	// credentials service's bundle with the identity of whoever runs the
	// update, so a coding agent's session reads nothing there and says so,
	// and the two doors that write the record leave every entry as the
	// person's own run left it. The first test drives the repository door end
	// to end under every marker, the second that door's record write, and the
	// third the installation door's backfill — under the run markers, which
	// are the ones that reach it, an agent's session being refused by the
	// installation step before that door runs at all.
	"init_credentials.go readCredentialsBundle": "TestTheBundleIsNeverOpenedInAnAgentsSessionOrARunsProcess, TestTheRecordIsKeptUnderARunsProcessMarker and TestTheBackfillIsNotWrittenInAnAgentsSessionOrARunsProcess",
	// The login unit's step (O9, Q2, T7 and D2700) and the compute root's apply
	// read no marker any more (D3425), so neither is listed here. A unit is
	// written only in a run a person is at, and a coding agent's session is not
	// one of those (initflow.PersonAtTheTerminal): the step skips through
	// unitStepTodo with the line every run nobody is at leaves, which
	// TestSetupNeverInstallsUnderAnAgentMarker and TestUpdateInAgentSessionWritesNoUnit
	// drive, one door each. The apply's fences are the setup door's confirmation
	// and the update door's gate, and what the update half still answers by the
	// marker is its Check, below.
	//
	// The update half's Check answers before the read, for the reason the
	// setup half's Apply refuses first: what the marker has to keep out of a
	// session is the root's tfvars, init and show state, and a Check that read
	// them would run terraform before the loop's own refusal. It answers "plans
	// when applied" there, and the test drives the update door under a marker:
	// the refusal names it and no Terraform subcommand runs.
	"init_compute.go Check": "TestTheComputeStageUnderUpdateRunsInAnAgentSession",
	// The secrets stage's list door answers a coding agent's session with its
	// own line (D3425): the repositories whose names are missing, and the
	// command that stores each, as a skip rather than the needs-you the same
	// lines are for a person. The same test drives the door with no marker
	// too, where the stage is needs-you and leaves its commands, so the skip is
	// the marker's and not a stage that never stops.
	"initsecrets.go checkList": "TestUpdateNeverAsksAnAgentOrJSON",
	"initsecrets.go take":      "TestAgentSessionCannotStoreAnAccountToken (a coding agent's session on a managed project stores no account token: accountTokenFence refuses before any value is read)",
	// The history image's copy before the installation apply writes a registry,
	// so a coding agent's session never reaches it: the images stage asks or
	// refuses there, and this site only leaves what that stage would.
	"init_images.go copyHistoryFirst": "TestUpdateEarlyHistoryCopyRunsOnlyWhereTheImagesStageWouldCopy",
	// The base pin read before the first plan is the same shape: it skips under
	// a marker, so the session's first plan keeps the recorded pin.
	"init_images.go pinBaseFirst": "TestPinBaseFirstKeepsItsGuards (an agent session makes no pin before the first plan)",
	"init_images.go prepare":      "TestAgentImagesRefuseAnotherSourceWithNoDocument (an agent session with no published project config copies nothing from another image_source)",
	// The marker only drops the way to remove an entry, which a session cannot take.
	"init_policy_publish.go keptLine":  "TestUpdateNamesAnEntryTheProjectConfigLost (the line with that way for a person, without it under a marker)",
	"init_stages.go fillAudienceFirst": "TestFillAudienceFirstKeepsItsGuards (an agent session writes no URL before the first plan)",
}

// The policy tail (init_policy_migrate.go policyMigrationConfirm) is not in
// propertyAgentSites: it reads no marker of its own, it takes the run's
// conditions — init.go conditions's read, listed above — and decides on
// Conditions.Agent, which this scan does not see. Two tests drive its side of
// that read: TestUpdatePolicyManagedMigrationUnderAMarkerKeepsTheRefusal (a
// marker keeps the in-flight refusal that the owner's ruling of 2026-11-06
// turns into a note in a managed project, and keeps the typed confirmation the
// ruling spares there) and TestPolicyWriteAsksNoTypedNameOfAPersonOnAManagedProject
// (the same conditions, marker by marker).

// outsideAgentSites are the agent-marker sites the property does not cover,
// each with the reason.
var outsideAgentSites = map[string]string{
	"init.go refuseCoordinatorUnattended": "OUTSIDE: the marker is admitted (D3425) — a coding agent's session is read here and passes, so no marker refusal is left to drive. What the site refuses is a run with no terminal at all, marker or not, which is the flag's own requirement rather than a confirmation (the --coordinator opt-in; checkCoordinator's own arms refuse --yes beside it, and its steps confirm through ask, covered)",
	"init_repo_engine.go gateCosign":      "OUTSIDE: the marker only lifts a refusal, never adds one: a session resolves no credentials image, so there is nothing for cosign to verify and the door lets it through; no prompt or write is decided here",
	"initsecrets.go Check":                "OUTSIDE: the wording of the secrets stage's detail, and the skip a coding agent's session is answered with (D3425), which TestAgentSecretsStageSkipsWithLine drives on this door; whether it prompts is canPrompt (an inline site)",
	"initsecrets.go gitInBundle":          "OUTSIDE: the read is fenced before anything is read; under a marker it answers unknown with its cause, never stored or missing, and the stage says so once; the delete is retireGitCopies's, held by TestUpdateGitRetireFence",
	"init_stages.go finishServices":       "OUTSIDE: unreachable under a marker through the loop, as moveCredentialsImage is: the credentials-service stage's own skip answers first; it stays so a session records and applies nothing if a caller reaches it by another route",
	"init_stages.go servicesBehind":       "OUTSIDE: the marker only withholds another try of a service revision that never started, so no prompt or write is added by it; under a marker the credentials-service stage is skipped, as for moveCredentialsImage",
	"init_stages.go moveCredentialsImage": "OUTSIDE: unreachable under a marker through the loop — the credentials-service stage's own skip answers first (newCredentialsStage, in propertyAgentSites) and the loop never runs a stage it skipped, so this is the second of the two guards and no test drives it under one. It stays because what it guards is the resolve (cosign and the registry on the operator's ADC) and the tfvars write after it, which a session must not do even if a caller reaches the method by another route",
	"init_policy_named.go nameOwnEdit":    "OUTSIDE: the marker only withholds the named-edit exemption (D4960), so no prompt or write is added by it; TestNoTerminalInAnAgentSessionStillCutsTheNamedMember drives the door",
	"init_repo_gate.go convergeOptIn":     "OUTSIDE: the wording of the repository gate's detail — it says whether --yes is named as a way in; whether the run may onboard at all is authState/onboardCovered (inline sites)",
}

// Every inline decision refuses under each marker, and only under a marker:
// with none, or with one present but empty, the same site lets the step
// through, so the refusal is the marker's and the test is not vacuous.
func TestManagedEveryInlineAgentDecisionRefusesUnderEachMarker(t *testing.T) {
	withTerminal(t, true)
	oldW := writerIsTerminal
	writerIsTerminal = func(io.Writer) bool { return true }
	t.Cleanup(func() { writerIsTerminal = oldW })
	for _, site := range inlineAgentSites {
		for _, env := range agentEnvStates() {
			t.Run(site.where+"/"+env.name, func(t *testing.T) {
				env.apply(t)
				r, _ := confirmRig(t, confirmRow{terminal: true}, initProjectName)
				var out strings.Builder
				r.w = &out
				r.cmd.SetOut(&out)
				r.cmd.SetErr(&out)
				e := &initEngine{r: r, lc: &localcfg.Config{}}
				marker := env.agentFor(true) // this test sits at a terminal
				if got, want := site.allowed(t, r, e, marker), marker == ""; got != want {
					t.Errorf("allowed=%v, want %v", got, want)
				}
			})
		}
	}
}

// The oracle's markers are the program's: a marker dropped from agentMarkers
// (or one added without a case here) fails here rather than shrinking the
// product.
func TestManagedAgentMarkersAreTheExpectedSix(t *testing.T) {
	if !slices.Equal(agentMarkers, expectedAgentMarkers) {
		t.Fatalf("agentMarkers is %v and the oracle is %v", agentMarkers, expectedAgentMarkers)
	}
	for _, k := range expectedAgentMarkers {
		one := func(s string) string {
			if s == k {
				return "1"
			}
			return ""
		}
		// Every one of the six is a coding agent's session without a terminal.
		if got := agentMarker(one, false); got != k {
			t.Errorf("agentMarker with only %s set and no terminal = %q", k, got)
		}
		// With a terminal only the IDE extension's own marker is a person's own
		// terminal rather than an agent's session (the ruling of 2026-11-05):
		// the other five are set in the agent's own processes and are an agent's
		// session whatever the terminal.
		want := k
		if k == "CLAUDE_CODE_SSE_PORT" {
			want = ""
		}
		if got := agentMarker(one, true); got != want {
			t.Errorf("agentMarker with only %s set and a terminal = %q, want %q", k, got, want)
		}
	}
}

// initFlagCases is every flag of `fugaro setup` and its relationship to the
// confirmations the property is about. A flag with no entry fails
// TestManagedEveryInitFlagHasACase: a new flag is a new condition until
// someone writes down what it does to a confirmation.
var initFlagCases = map[string]string{
	// The table's dimensions (confirmTable). --yes and --non-interactive
	// were two of them until T11 removed the flags everywhere: the
	// conditions remain, but no flag declares them any more.
	"json":      "dimension: never takes the person's own confirmation",
	"plan-only": "dimension: folded into Yes=false by initRun.conditions; never takes --yes",
	"ask":       "dimension: takes the gate out of the question (initflow.Conditions.Ask makes GateConfirms false), so every step falls back to the confirmation it would have had in a project that is not managed — the same decision the --ask half of every row already records. It never weakens the gate: the read and the admit are made before it is consulted. In a session that cannot answer it refuses (managed_ask.go), and `fugaro setup` refuses the flag by name: the gate is `fugaro update`'s",
	// Flags whose steps confirm through the paths the property drives.
	"create-project":   "its creation confirms through askTyped/canType, both covered",
	"link-billing":     "the billing link confirms through askTyped/canType, both covered",
	"replace-image":    "names the intent only; replacing confirms through askTyped (covered)",
	"repo":             "the repository's applies confirm through ask/askOrdinary (covered)",
	"firebase-project": "its applies confirm through ask (covered); the Firestore database's location is no confirmation of its own at all — the run prints where it goes and creates it (LP10, D3090), so there is nothing here for the property to cover",
	"forget":           "its state removals confirm through ask (covered)",
	"config-only":      "writes the local config; any confirmation is ask's (covered)",
	"onboard-repo":     "an opt-in in place of the typed owner/name: the flag itself is admitted in a coding agent's session since AG2a (D3425) — what it validates is the value, not the session — while whether the run may onboard at all is authState's answer and stays an inline site (covered); for a non-managed project without a marker it opts in without typing, which is NOT in the table",
	"publish-config":   "admitted in a coding agent's session since AG2a (D3425) for the layer, and never for the project config (D4103): projectcfg_publish.go publishProjectConfig skips under a marker and the flag then refuses with one line, and the flag takes no confirmation of its own",
	"check-github-app": "OUTSIDE the property: a secret read, refused under a marker (githubapp.go); no confirmation",
	// --allow-delete was one of these until DG2 took it away (D3431): a
	// removal is judged by what it deletes (D3430), so no argument feeds the
	// guard and the flag is gone from the command.
	"check":           "OUTSIDE the property: the read-only mode, which runs no step of any stage, so nothing is confirmed and --yes is refused beside it (refuseConvergeFlags, update_check.go). It is `fugaro update`'s alone (D948, U4 of docs/plugin-user-scope/implementation-plan.md) and `fugaro setup` declares it hidden and refuses it by name (setupDoor.foreign), the shape --forget has on that door",
	"wait":            "OUTSIDE the property: it waits for another update of the project and confirms nothing. It is `fugaro update`'s alone and `fugaro setup` declares it hidden and refuses it by name (setupDoor.foreign), the shape --check has on that door",
	"print-vars":      "no cloud call and no confirmation (canAsk is false under it)",
	"events":          "OUTSIDE the property: it chooses the shape of the run's output (setup_events.go, ST2/D2904 of docs/console-improvements) and changes no step. It is only ever a --json run's flag — without --json it is refused by name before any stage — and a --json run confirms nothing in the first place (unconfirmedWhy), so every step that needs a person still arrives as left_for_you: the flag adds no confirmation and takes none away",
	"provision-batch": "main's compute stage (0.9.5, init_compute.go): registered noYes, its confirmation is the person's own (no answer a run carries reaches it), so --yes never covers it; added on the merge of main into next-0.8.5, the confirm table does not drive this stage itself",
	"coordinator":     "the coordinator's opt-in (P5): it is an apply of the installation's own roots whose steps confirm through ask (covered), and --yes is refused beside it (checkCoordinator); the session's own refusal is gone since AG2a (D3425) — what is left of refuseCoordinatorUnattended is the run with no terminal at all, an outside site. The flag also needs --firebase-project, which stays an installation-shaping flag",
	// Values a confirmed step carries: they change what is confirmed, never whether.
	// bake-repos (IS7) is one of them: it answers the wizard's own question and
	// writes the switch, and it is asked — and taken — on a first run of setup
	// only, so no confirmation is touched by it either way.
	// rigor (task W of docs/rigor-command/implementation-plan.md; D900) is the
	// other: the wizard's own question, asked on a first run of setup and
	// refused by name on a converge, whose write is the layer stage's — the
	// confirmation it reaches is confirmStageWrite's, which the property
	// already covers.
	// answers-file (ST1 of docs/console-improvements/implementation-plan.md;
	// D2904) is the third: the wizard's questions as one document, whose
	// answers are written onto those flags' own fields, so it reaches the
	// confirmations they reach and none of its own. The steps that are a
	// person's — the project's creation, the billing link, every secret value —
	// have no member in the document, which is what a member for one is refused
	// by name for. Neither does the Firestore database's location: it is no
	// question and no confirmation at all (LP10, D3090), so a document naming
	// it would answer something the run never asks.
	// location (LP4 of docs/location-preference) is the fourth, and it is
	// --region's own question in a person's words: the place a first run of
	// setup chooses (us or eu), turned into the region before anything is
	// checked or asked (settleLocation), so what reaches a confirmation is the
	// region --region reaches and nothing new. It is a first run's answer: a
	// --repo run creates no installation and refuses it by name
	// (installationFlags).
	"admin": "value", "alert-email": "value", "answers-file": "value", "bake-repos": "value", "base": "value", "base-image": "value", "billing-account": "value", "budget": "value",
	"budget-admin": "value", "budget-currency": "value", "budget-mode": "value", "config": "value",
	"display-name": "value", "expect-digest": "value", "gcp-project": "value", "github-app-id": "value",
	"image-source": "value", "location": "value", "name": "value", "no-log-isolation": "value",
	"operator": "value", "parent": "value", "project": "value", "region": "value", "rigor": "value",
	"registry-cleanup": "value", "runs-bucket": "value", "scheduler-region": "value",
	"state-bucket": "value; a creating run's value must be the derived fugaro-tfstate-<gcp-project> and anything else refuses the creation before the project stage (checkManagedStateBucket, Task 4.5/D59), the way a bad --budget-currency refuses it",
}

// Every flag `fugaro setup` declares has an entry above, and every entry is a
// flag init declares: the enumeration is the command's own flag set, so a
// flag added without a case fails here.
func TestManagedEveryInitFlagHasACase(t *testing.T) {
	seen := map[string]bool{}
	newSetupCmd().Flags().VisitAll(func(f *pflag.Flag) {
		seen[f.Name] = true
		if _, ok := initFlagCases[f.Name]; !ok {
			t.Errorf("fugaro setup --%s has no case in initFlagCases: say what it does to a confirmation, and add it to the table if it is a condition", f.Name)
		}
	})
	for name := range initFlagCases {
		if !seen[name] {
			t.Errorf("initFlagCases names --%s, which fugaro setup does not declare", name)
		}
	}
	for _, d := range []string{"json", "plan-only", "ask"} {
		if !strings.HasPrefix(initFlagCases[d], "dimension:") {
			t.Errorf("--%s is one of the table's dimensions", d)
		}
	}
	// --yes and --non-interactive are gone from the product (T11): a run
	// confirms by a person at a real terminal, and no flag stands in for them.
	for _, gone := range []string{"yes", "non-interactive"} {
		if f := newSetupCmd().Flags().Lookup(gone); f != nil {
			t.Errorf("fugaro setup still declares --%s: the flag is gone (T11)", gone)
		}
	}
}

// FUTURE (documented, not yet a case): a config that claims a project is
// managed. Nothing reads such a claim today — the only authority is the cloud
// marker IsManaged reads — and when something does, it may only narrow:
// a claim without the marker must still confirm. This test is the place that
// case goes.
func TestManagedConfigClaimingManagedIsNotManaged(t *testing.T) {
	t.Skip("FUTURE: no config field claims managed yet; when one exists, a claim without the cloud marker must not skip any confirmation")
}

// conditionsString spells a run's conditions for a failure message.
func conditionsString(c initflow.Conditions) string {
	var b strings.Builder
	v := reflect.ValueOf(c)
	typ := v.Type()
	for i := 0; i < typ.NumField(); i++ {
		if i > 0 {
			b.WriteString(" ")
		}
		fmt.Fprintf(&b, "%s=%v", typ.Field(i).Name, v.Field(i).Interface())
	}
	return b.String()
}

// firstFew is the head of a violation list.
func firstFew(bad []string) string {
	const most = 5
	if len(bad) > most {
		return strings.Join(bad[:most], "\n") + fmt.Sprintf("\n... and %d more", len(bad)-most)
	}
	return strings.Join(bad, "\n")
}

// initflow.Conditions holds exactly the fields initRun.conditions fills and
// the table sets: a new one is a condition the table has no column for.
func TestManagedConditionEnumerationIsComplete(t *testing.T) {
	typ := reflect.TypeOf(initflow.Conditions{})
	declared := make([]string, 0, typ.NumField())
	for i := 0; i < typ.NumField(); i++ {
		declared = append(declared, typ.Field(i).Name)
	}
	if want := []string{"Yes", "NonInteractive", "JSON", "Terminal", "Agent", "Ask"}; !slices.Equal(declared, want) {
		t.Fatalf("initflow.Conditions is %v and the table covers %v (%s)", declared, want, conditionsString(initflow.Conditions{}))
	}
}

// agentSitesInInit scans init's non-test source (init*.go) for every
// agentMarker( call and every Agent: field, and names each by
// its file and enclosing function ("init_run.go ask"). A site outside any
// function is named "file (package level)".
func agentSitesInInit(t *testing.T) map[string]bool {
	t.Helper()
	files, err := filepath.Glob("init*.go")
	if err != nil {
		t.Fatal(err)
	}
	sites := map[string]bool{}
	fset := token.NewFileSet()
	for _, path := range files {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			t.Fatalf("parsing %s: %v", path, err)
		}
		for _, decl := range f.Decls {
			name := path + " (package level)"
			if fd, ok := decl.(*ast.FuncDecl); ok {
				name = path + " " + fd.Name.Name
			}
			ast.Inspect(decl, func(n ast.Node) bool {
				switch x := n.(type) {
				case *ast.CallExpr:
					if id, ok := x.Fun.(*ast.Ident); ok && (id.Name == "agentMarker" || id.Name == "agentEnv") {
						sites[name] = true
					}
				case *ast.KeyValueExpr:
					if id, ok := x.Key.(*ast.Ident); ok && id.Name == "Agent" {
						sites[name] = true
					}
				}
				return true
			})
		}
	}
	if len(files) == 0 || len(sites) == 0 {
		t.Fatalf("no agent-marker site found in %v: the scan is not reading init's source", files)
	}
	return sites
}

// Every agent-marker site of init has a case: run inline, driven by the
// property or the loop test, or OUTSIDE with a reason. A new call site, or an
// Agent: field filled anywhere in init, fails here until someone covers it;
// and an entry whose site is gone fails too, so the lists do not rot.
func TestManagedEveryAgentSiteInInitHasACase(t *testing.T) {
	sites := agentSitesInInit(t)
	listed := map[string]string{}
	add := func(site, how string) {
		if prev, dup := listed[site]; dup {
			t.Errorf("%s is listed twice (%s; %s)", site, prev, how)
		}
		listed[site] = how
	}
	for _, s := range inlineAgentSites {
		add(s.site, "inline: "+s.where)
	}
	for site, how := range propertyAgentSites {
		add(site, how)
	}
	for site, why := range outsideAgentSites {
		if !strings.HasPrefix(why, "OUTSIDE: ") || len(why) < len("OUTSIDE: ")+10 {
			t.Errorf("outsideAgentSites[%q] = %q: an OUTSIDE entry says why", site, why)
		}
		add(site, why)
	}
	for site := range sites {
		if _, ok := listed[site]; !ok {
			t.Errorf("%s decides on the agent marker and has no case: add it to inlineAgentSites (and run it), to propertyAgentSites with the test that drives it, or to outsideAgentSites with the reason", site)
		}
	}
	for site := range listed {
		if !sites[site] {
			t.Errorf("%s is listed, and the scan of init*.go finds no agent-marker site there", site)
		}
	}
}

// The stage loop's agent gate over the plugin stage, whose one write is this
// machine's own: the plugin in the user's own Claude Code. The stage is
// LocalUnderAgent since U1 (D941 of
// docs/plugin-user-scope/implementation-plan.md), so a coding agent's session
// applies it — which is the point of the marker: the plugin install is the
// step that clears the staleness line every command prints, and a run that
// parked it left that line unclearable (reconciliation.md F13). The plugin
// stage is driven through the real loop with the options init builds
// (initEngine.options), under every environment state, and the install is made
// in all of them: the marker decides which line credits it — the flag, or the
// session nobody could ask — and never whether it is made. The checkout's own
// file comes out of all of them byte for byte (U2, D949: the settings write
// went with the merge), which is read off the file and not off the run's words.
//
// The loop's own refusal (initflow.AgentRefusal) is what a stage that reaches
// outside this machine still reads in a session — the installation stage, in
// update_managed_test.go — and the plugin stage no longer reads it at all.
func TestManagedPluginStageThroughTheLoopAppliesUnderEachMarker(t *testing.T) {
	releaseBuild(t, "0.2.0")
	// Claude Code's record of installed plugins is read from the host's own
	// config directory unless it is pointed elsewhere, and a machine whose
	// plugin is NEWER than this test's release reads the stage as "No changes"
	// and fails the test on that machine alone. An empty directory is a machine
	// with no plugin installed, which is the state every arm here installs into.
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	for _, how := range []struct {
		name     string
		stdin    string
		o        initOptions
		terminal bool
	}{
		{"--yes without a terminal", "", initOptions{yes: true}, false},
		{"--yes at a terminal", "", initOptions{yes: true}, true},
		{"y typed at a terminal", "y\n", initOptions{}, true},
	} {
		for _, env := range agentEnvStates() {
			t.Run(how.name+"/"+env.name, func(t *testing.T) {
				settings := wiringCheckout(t, settingsWithOthers)
				f := testutil.NewClaudePluginFake(t, "[]", "[]")
				f.On(t, "plugins", userInstall("0.2.0"), argsInstall...)
				withTerminal(t, how.terminal)
				o := how.o
				e, out := stageEngine(t, how.stdin, &o)
				env.apply(t) // after stageEngine, which blanks the markers
				useFakeClaude(t, f)
				res, err := initflow.Run(t.Context(), []initflow.Stage{newPluginStage(e)}, e.options())
				if err != nil {
					t.Fatalf("the loop: %v\n%s", err, out.String())
				}
				if stateOf(res, initflow.Plugin) != initflow.Changed {
					t.Fatalf("the run did not install the plugin in Claude Code (marker %q): stages %+v\n%s", env.agentFor(how.terminal), res.Stages, out.String())
				}
				if got, _ := os.ReadFile(settings); string(got) != settingsWithOthers {
					t.Errorf("the checkout's settings were written under marker %q, and nothing in the tree writes one (U2, D949):\n%s", env.agentFor(how.terminal), got)
				}
				if marker := env.agentFor(how.terminal); marker != "" {
					// The stage is applied whole there, so neither the loop's
					// refusal nor a question is any part of this run: nobody in
					// a coding agent's session is at a prompt to answer one.
					if strings.Contains(out.String(), initflow.AgentRefusal(marker)) {
						t.Errorf("under %s the run read the loop's refusal for a stage the loop applies:\n%s", marker, out.String())
					}
					if strings.Contains(out.String(), "[y/N]") {
						t.Errorf("under %s the run asked a question nobody is there to answer:\n%s", marker, out.String())
					}
					for _, l := range res.Left {
						if l.Stage == initflow.Plugin {
							t.Errorf("under %s the plugin stage left %q for the user, want it applied: the write is this machine's own\n%s", marker, l.Text, out.String())
						}
					}
				}
			})
		}
	}
}

// pluginStage.Apply reads no agent marker at all: the only write it had that a
// marker could decide was the checkout's .claude/settings.json, and that write
// went with the merge (U2, D949). What is left is the machine's own install in
// Claude Code, which no terminal and no --yes and no marker decides, and the
// loop's own LocalUnderAgent gate is what applies the stage in a coding agent's
// session rather than leaving it for the user. The loop is still its only
// caller (newPluginStage is built in initEngine.converge alone and handed to
// the loop with initEngine.options).
//
// What this test records is the rest of that picture: Apply called directly
// with Env.Yes installs under every marker state, and the checkout's file comes
// out of all of them byte for byte — so the stage is the same stage wherever it
// is reached from, and the structural half below keeps it reachable only
// through the loop, which is where the gate that does read a marker stands. The
// loop's own gate, over the stages that do reach outside this machine, is
// pinned by the options().Agent case of TestManagedConfirmRuleMatchesTheTable
// and by update_managed_test.go's installation gate.
func TestManagedPluginStageApplyIsTheInstallUnderEveryMarker(t *testing.T) {
	releaseBuild(t, "0.2.0")
	for _, env := range agentEnvStates() {
		t.Run(env.name, func(t *testing.T) {
			f := testutil.NewClaudePluginFake(t, "[]", "[]")
			f.On(t, "plugins", userInstall("0.2.0"), argsInstall...)
			settings := wiringCheckout(t, settingsWithOthers)
			e, out := stageEngine(t, "", &initOptions{yes: true})
			env.apply(t)
			useFakeClaude(t, f)
			s := newPluginStage(e)
			if _, err := s.Apply(t.Context(), initflow.Env{Yes: true}); err != nil {
				t.Fatalf("Apply: %v\n%s", err, out.String())
			}
			if calls := callArgs(f.Calls(t)); !slices.ContainsFunc(calls, func(a []string) bool { return slices.Equal(a, argsInstall) }) {
				t.Errorf("Apply under %s did not install the plugin in Claude Code: %q\n%s", env.name, calls, out.String())
			}
			if got, _ := os.ReadFile(settings); string(got) != settingsWithOthers {
				t.Errorf("Apply under %s wrote the checkout's settings, and nothing in the tree writes one any more (U2, D949):\n%s", env.name, got)
			}
		})
	}
	// The only construction of the stage outside the tests is the loop's.
	src, err := os.ReadFile("init_stages.go")
	if err != nil {
		t.Fatal(err)
	}
	// The options the loop is handed are the engine's own, built by e.options()
	// with the closing line deferred to the tail steps (D3474): the gate they
	// carry (ManagedGate) is what decides this stage's Apply, so a call that
	// built its own options there would be the bug this is here for.
	if !strings.Contains(string(src), "newPluginStage(e), e.repo)") ||
		!strings.Contains(string(src), "opts := e.options()") ||
		!strings.Contains(string(src), "e.r.runStages(ctx, stages, opts)") {
		t.Error("init_stages.go no longer hands the plugin stage to the loop with e.options(): re-check what gates its Apply")
	}
	for _, path := range mustGlob(t, "*.go") {
		if strings.HasSuffix(path, "_test.go") || path == "init_stages.go" || path == "init_plugin_stage.go" {
			continue
		}
		b, _ := os.ReadFile(path)
		// The non-admin's update applies it outside the loop: it installs on
		// this machine only, so no managed gate has anything to decide (D5303).
		if path == "update.go" && strings.Count(string(b), "newPluginStage(") == 1 && strings.Contains(string(b), "s := newPluginStage(e)\n\tst, err := s.Check(ctx)") {
			continue
		}
		if strings.Contains(string(b), "newPluginStage(") || strings.Contains(string(b), "pluginStage{") {
			t.Errorf("%s builds a plugin stage outside the loop: its Apply is the one the loop's gate has already decided on", path)
		}
	}
}

func mustGlob(t *testing.T, pattern string) []string {
	t.Helper()
	m, err := filepath.Glob(pattern)
	if err != nil || len(m) == 0 {
		t.Fatalf("glob %s: %v %v", pattern, m, err)
	}
	return m
}
